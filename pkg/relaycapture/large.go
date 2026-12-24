package relaycapture

import (
	"bufio"
	"bytes"
	"errors"
	json "github.com/MoeForge/moego/json"
	"github.com/QuantumNous/new-api/common"
	"github.com/shirou/gopsutil/disk"
	"io"
	"os"
	"strings"
)

// requireHeadroom checks the actual destination mount, since temporary and retained files may live on different disks.
func requireHeadroom(dir string, bytes uint64) error {
	info, err := disk.Usage(dir)
	if err != nil {
		return err
	}
	// Leave room for ordinary relay traffic, database writes and other active captures.
	if info.Free < bytes+(512<<20) {
		return errors.New("insufficient diagnostic disk space")
	}
	return nil
}

// anonymousFile is unlinked immediately so cancellation or a process crash cannot leave an unredacted file behind.
func anonymousFile() (*os.File, error) {
	if err := requireHeadroom(os.TempDir(), 0); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp("", "relay-sample-*")
	if err != nil {
		return nil, err
	}
	if err = os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// close releases the spill even when a request does not match either final capture filter.
func (p *part) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.spill != nil {
		_ = p.spill.Close()
	}
	p.closed = true
}

// emitJSON walks one JSON value without building a tree of the entire conversation. A redacted subtree is consumed but never written.
func emitJSON(d *json.Decoder, emit func(string) error, depth int) error {
	if depth > 10000 {
		return errors.New("excessive nesting")
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'), json.Delim('['):
		obj := token == json.Delim('{')
		if err = emit(string(token.(json.Delim))); err != nil {
			return err
		}
		first := true
		for d.More() {
			if !first {
				if err = emit(","); err != nil {
					return err
				}
			}
			first = false
			valueOut := emit
			if obj {
				key, err := d.Token()
				if err != nil {
					return err
				}
				s, ok := key.(string)
				if !ok {
					return errors.New("invalid JSON key")
				}
				b, _ := common.Marshal(s)
				if err = emit(string(b) + ":"); err != nil {
					return err
				}
				if credentialField.MatchString(s) {
					if err = emit(`"[redacted]"`); err != nil {
						return err
					}
					valueOut = func(string) error { return nil }
				}
			}
			if err := emitJSON(d, valueOut, depth+1); err != nil {
				return err
			}
		}
		end, err := d.Token()
		if err != nil {
			return err
		}
		return emit(string(end.(json.Delim)))
	default:
		if s, ok := token.(string); ok {
			token = credentialText.ReplaceAllString(s, "[redacted]")
		}
		b, err := common.Marshal(token)
		if err != nil {
			return err
		}
		return emit(string(b))
	}
}

// stream renders an oversized JSON body or SSE transcript incrementally into the outer JSON string.
func (p *part) stream(emit func(string) error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	if _, err := p.spill.Seek(0, 0); err != nil {
		return err
	}
	r := bufio.NewReader(p.spill)
	for {
		b, err := r.ReadByte()
		if err != nil {
			return err
		}
		if !strings.ContainsRune(" \t\r\n", rune(b)) {
			if err = r.UnreadByte(); err != nil {
				return err
			}
			break
		}
	}
	b, _ := r.Peek(1)
	if bytes.ContainsAny(b, "{[\"0123456789-tfn") {
		decoder := common.JSONTokenReader(r)
		if err := emitJSON(decoder, emit, 0); err != nil {
			return err
		}
		// Trailing garbage means the sample is incomplete; never present the first value as a complete request.
		if _, err := decoder.Token(); err != io.EOF {
			return errors.New("invalid trailing diagnostic data")
		}
		return nil
	}
	hasEvents := false
	for {
		line, err := r.ReadString('\n')
		if data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:"); ok {
			hasEvents = true
			data = strings.TrimSpace(data)
			if e := emit("data: "); e != nil {
				return e
			}
			if data == "[DONE]" {
				if e := emit(data); e != nil {
					return e
				}
			} else if e := emitJSON(common.JSONTokenReader(strings.NewReader(data)), emit, 0); e != nil {
				return e
			}
			if e := emit("\n"); e != nil {
				return e
			}
		}
		if err == io.EOF {
			if !hasEvents {
				return emit("[non-JSON body omitted]")
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// writeSample constructs a redacted private record, escaping each token as part of one JSON string for the existing detail viewer.
func (t *Trace) writeSample(file *os.File) error {
	w := bufio.NewWriter(file)
	meta, err := common.Marshal(map[string]any{"rejection": t.rejection, "upstream_status": t.upstreamStatus})
	if err != nil {
		return err
	}
	if _, err = w.Write(meta[:len(meta)-1]); err != nil {
		return err
	}
	for _, field := range []struct {
		name string
		p    *part
	}{{"request", &t.input}, {"response", &t.output}, {"upstream_request", t.upstreamIn}, {"upstream_response", t.upstreamOut}} {
		if field.p == nil {
			continue
		}
		if _, err = io.WriteString(w, `,"`+field.name+`":"`); err != nil {
			return err
		}
		emit := func(text string) error {
			for _, secret := range t.secrets {
				text = strings.ReplaceAll(text, secret, "[redacted]")
			}
			raw, e := common.Marshal(text)
			if e != nil {
				return e
			}
			_, e = w.Write(raw[1 : len(raw)-1])
			return e
		}
		if field.p.large() {
			// Record the start of this field so malformed or incomplete JSON cannot hide the other side of a failed exchange.
			if err = w.Flush(); err != nil {
				return err
			}
			start, e := file.Seek(0, io.SeekCurrent)
			if e != nil {
				return e
			}
			if err = field.p.stream(emit); err != nil {
				w.Reset(file)
				if err = file.Truncate(start); err != nil {
					return err
				}
				if _, err = file.Seek(start, io.SeekStart); err != nil {
					return err
				}
				err = emit("[unreadable or incomplete body omitted]")
			}
		} else {
			err = emit(field.p.render())
		}
		if err != nil {
			return err
		}
		if _, err = io.WriteString(w, `"`); err != nil {
			return err
		}
	}
	if _, err = io.WriteString(w, "}"); err != nil {
		return err
	}
	return w.Flush()
}

// large reports whether the writer switched from memory to temporary storage.
func (p *part) large() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.spill != nil || p.err != nil }
