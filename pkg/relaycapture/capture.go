package relaycapture

import (
	"bytes"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const maxBody = 2 << 20
const captureKey = "retail_diagnostic_capture"

type part struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	total  int64
	spill  *os.File
	err    error
	closed bool
}

// Write observes bytes without backpressure or unbounded allocation on a slow stream.
func (p *part) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.err != nil {
		return len(b), nil
	}
	previousSize := p.total
	p.total += int64(len(b))
	// Check periodically rather than per token. Exhausted diagnostic storage must not fail the client request.
	if p.total > maxBody && (previousSize <= maxBody || previousSize>>22 != p.total>>22) {
		if p.err = requireHeadroom(os.TempDir(), uint64(len(b))); p.err != nil {
			return len(b), nil
		}
	}
	if p.spill == nil && p.total > maxBody {
		p.spill, p.err = anonymousFile()
		if p.err == nil {
			_, p.err = p.spill.Write(p.buf.Bytes())
			p.buf = bytes.Buffer{}
		}
	}
	if p.err == nil {
		if p.spill != nil {
			_, p.err = p.spill.Write(b)
		} else {
			p.buf.Write(b)
		}
	}
	return len(b), nil
}

var credentialField = regexp.MustCompile(`(?i)^(?:authorization|proxy-authorization|cookie|set-cookie|api[_-]?key|x-api-key|x-goog-api-key|password|secret|client_secret|access_token|refresh_token|id_token|token|credentials?)$`)
var credentialText = regexp.MustCompile(`(?i)(?:\bBearer\s+[A-Za-z0-9_./+=-]+|\bsk-[A-Za-z0-9_-]{8,})`)

// safeJSON preserves numeric literals and object structure while removing credential fields recursively.
func safeJSON(j gjson.Result, depth int) string {
	if depth > 96 {
		return `"[depth limit]"`
	}
	if !j.IsObject() && !j.IsArray() {
		if j.Type == gjson.String {
			b, _ := common.Marshal(credentialText.ReplaceAllString(j.Str, "[redacted]"))
			return string(b)
		}
		return j.Raw
	}
	var out strings.Builder
	obj := j.IsObject()
	if obj {
		out.WriteByte('{')
	} else {
		out.WriteByte('[')
	}
	first := true
	j.ForEach(func(k, v gjson.Result) bool {
		if !first {
			out.WriteByte(',')
		}
		first = false
		if obj {
			key, _ := common.Marshal(k.Str)
			out.Write(key)
			out.WriteByte(':')
		}
		if obj && credentialField.MatchString(k.Str) {
			out.WriteString(`"[redacted]"`)
		} else {
			out.WriteString(safeJSON(v, depth+1))
		}
		return true
	})
	if obj {
		out.WriteByte('}')
	} else {
		out.WriteByte(']')
	}
	return out.String()
}

// render redacts before disk writes; opaque or partial bodies cannot safely be structurally redacted.
func (p *part) render() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.total > maxBody {
		return fmt.Sprintf("[body omitted: %d bytes exceeds %d]", p.total, maxBody)
	}
	raw := bytes.TrimSpace(p.buf.Bytes())
	if len(raw) == 0 {
		return ""
	}
	if gjson.ValidBytes(raw) {
		return safeJSON(gjson.ParseBytes(raw), 0)
	}
	var out strings.Builder
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSpace(line)
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			out.WriteString("data: [DONE]\n")
		} else if gjson.Valid(data) {
			out.WriteString("data: " + safeJSON(gjson.Parse(data), 0) + "\n")
		} else {
			out.WriteString("[invalid event omitted]\n")
		}
	}
	if out.Len() > 0 {
		return out.String()
	}
	return "[non-JSON body omitted]"
}

type Trace struct {
	store                   *Store
	policy                  *Policy
	meta                    Meta
	input, output           part
	upstreamIn, upstreamOut *part
	upstreamStatus          int
	failed                  atomic.Bool
	secrets                 []string
	rejection               string
}

// matchesSession requires an exact nonempty ID; older clients may still restrict capture to one authenticated key.
func (p *Policy) matchesSession(session string, key int) bool {
	return session != "" && p.Session == session && key > 0 && (p.SessionKey == 0 || p.SessionKey == key)
}

// Begin takes a snapshot for an authenticated turn. Session-only rules must match before using a capture slot.
func (s *Store) Begin(c *gin.Context) *Trace {
	p := s.policy.Load()
	return s.begin(c, p, c.GetString(common.UsageSessionKey))
}

// begin uses the same snapshot for admission and completion; an administrative change invalidates in-flight samples.
func (s *Store) begin(c *gin.Context, p *Policy, session string) *Trace {
	key := c.GetInt("token_id")
	if p == nil || key <= 0 || !((p.Failures && (p.FailureKey == 0 || p.FailureKey == key)) || p.matchesSession(session, key) || (p.Session != "" && p.SessionKey == key)) {
		return nil
	}
	select {
	case s.slots <- struct{}{}:
	default:
		s.skipped.Add(1)
		return nil
	}
	t := &Trace{store: s, policy: p, meta: Meta{Request: c.GetString(common.RequestIdKey), Key: key, Path: c.Request.URL.Path}}
	t.remember(c.Request)
	c.Set(captureKey, t)
	return t
}

// remember removes credentials if they are echoed by the remote service inside a JSON string.
func (t *Trace) remember(r *http.Request) {
	for _, h := range []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key", "Cookie"} {
		for _, v := range r.Header.Values(h) {
			if v != "" {
				t.secrets = append(t.secrets, v)
				if _, token, ok := strings.Cut(v, " "); ok && token != "" {
					t.secrets = append(t.secrets, token)
				}
			}
		}
	}
}

// Current retrieves only this request's trace, also on a reused WebSocket connection.
func Current(c *gin.Context) *Trace { v, _ := c.Get(captureKey); t, _ := v.(*Trace); return t }

// Frame adds one independently framed WebSocket event to the diagnostic response.
func (t *Trace) Frame(data []byte) {
	if t != nil {
		t.output.Write([]byte("data: "))
		t.output.Write(data)
		t.output.Write([]byte("\n"))
		switch gjson.GetBytes(data, "type").Str {
		case "error", "response.failed", "response.cancelled", "response.canceled", "response.incomplete":
			t.failed.Store(true)
		}
	}
}

// Failed records transport failures even when HTTP headers have already been sent.
func (t *Trace) Failed() {
	if t != nil {
		t.failed.Store(true)
	}
}

// Input snapshots an authenticated WebSocket create envelope before relay normalization.
func (t *Trace) Input(data []byte) {
	if t != nil {
		t.input.Write(data)
	}
}

// Finish saves only matched samples and rechecks the policy under the same lock as the administrator's switch.
func (t *Trace) Finish(session string, status int) {
	if t == nil {
		return
	}
	s := t.store
	defer func() { t.input.close(); t.output.close(); t.upstreamIn.close(); t.upstreamOut.close(); <-s.slots }()
	if t.policy != s.policy.Load() {
		return
	}
	t.meta.Failed = t.failed.Load() || status >= 400
	t.meta.Status = status
	t.meta.Session = session
	failure := t.meta.Failed && t.policy.Failures && (t.policy.FailureKey == 0 || t.policy.FailureKey == t.meta.Key)
	match := t.policy.matchesSession(session, t.meta.Key)
	if !failure && !match {
		return
	}
	body, err := anonymousFile()
	if err != nil {
		s.skipped.Add(1)
		return
	}
	defer body.Close()
	err = t.writeSample(body)
	if err != nil {
		s.skipped.Add(1)
		common.SysError("failed to encode diagnostic record")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.policy.Load() != t.policy {
		return
	}
	t.meta.Time = time.Now().UTC()
	t.meta.ID = fmt.Sprintf("%019d-%s.jsonl", t.meta.Time.UnixNano(), common.NewRequestId())
	for group, keep := range map[string]bool{"failures": failure, "sessions": match} {
		if keep {
			if err := s.save(group, t.meta, body); err != nil {
				s.skipped.Add(1)
				common.SysError("diagnostic write: " + err.Error())
			}
		}
	}
}

type observedBody struct {
	io.Reader
	io.Closer
}

// Upstream tracks the last HTTP attempt using tee readers so the consumer retains ownership of Close.
func (t *Trace) Upstream(req *http.Request) func(*http.Response) {
	if t == nil {
		return func(*http.Response) {}
	}
	t.remember(req)
	t.upstreamIn.close()
	t.upstreamOut.close()
	t.upstreamIn = &part{}
	t.upstreamOut = &part{}
	t.upstreamStatus = 0
	if req.Body != nil {
		req.Body = observedBody{io.TeeReader(req.Body, t.upstreamIn), req.Body}
	}
	return func(resp *http.Response) {
		if resp != nil {
			t.upstreamStatus = resp.StatusCode
			if resp.Body != nil {
				resp.Body = observedBody{io.TeeReader(resp.Body, t.upstreamOut), resp.Body}
			}
		}
	}
}

type writer struct {
	gin.ResponseWriter
	trace *Trace
}

// Unwrap preserves transport deadline control through the diagnostic wrapper.
func (w *writer) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Write mirrors only bytes accepted by the client writer.
func (w *writer) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.trace.output.Write(b[:n])
	if err != nil {
		w.trace.Failed()
	}
	return n, err
}

// WriteString handles Gin's text and SSE renderers without bypassing capture.
func (w *writer) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

// HTTP wraps authenticated POSTs only. Existing body storage is read via an independent cursor; otherwise observe the reader in place.
func HTTP(c *gin.Context) {
	if c.Request.Method != "POST" || !c.GetBool("retail_request") {
		c.Next()
		return
	}
	p := Default.policy.Load()
	key := c.GetInt("token_id")
	sessionHint := c.GetString(common.UsageSessionKey)
	// Responses sets its usage label downstream. For an ID-only rule, inspect the original
	// JSON first so unrelated requests never occupy a diagnostic slot or spool responses.
	// Restore a fresh reader even on a non-match: GetBodyStorage consumes the original body.
	if p != nil && key > 0 && p.Session != "" && p.SessionKey == 0 && sessionHint == "" &&
		!(p.Failures && (p.FailureKey == 0 || p.FailureKey == key)) &&
		(c.Request.URL.Path == "/v1/responses" || c.Request.URL.Path == "/v1/responses/compact") &&
		c.Request.Body != nil && strings.HasPrefix(c.ContentType(), "application/json") {
		if bs, err := common.GetBodyStorage(c); err == nil {
			if r, err := bs.NewReader(); err == nil {
				c.Request.Body = r
				defer r.Close()
				if body, err := bs.Bytes(); err == nil {
					if sid := gjson.GetBytes(body, "prompt_cache_key"); sid.Type == gjson.String {
						sessionHint = sid.Str
					}
				}
			}
		}
	}
	t := Default.begin(c, p, sessionHint)
	if t == nil {
		c.Next()
		return
	}
	// Capture JSON before the limiter/validator can reject it without reading it. Restore a fresh cursor for handlers that use Request.Body directly.
	if c.Request.Body != nil && strings.HasPrefix(c.ContentType(), "application/json") {
		if bs, err := common.GetBodyStorage(c); err == nil {
			if r, err := bs.NewReader(); err == nil {
				c.Request.Body = r
				defer r.Close()
			}
		}
	}
	if v, ok := c.Get(common.KeyBodyStorage); ok {
		if bs, ok := v.(common.BodyStorage); ok {
			if r, err := bs.NewReader(); err == nil {
				_, _ = io.Copy(&t.input, r)
				r.Close()
			}
		}
	} else if c.Request.Body != nil {
		c.Request.Body = observedBody{io.TeeReader(c.Request.Body, &t.input), c.Request.Body}
	}
	old := c.Writer
	c.Writer = &writer{old, t}
	defer func() {
		c.Writer = old
		session := c.GetString(common.UsageSessionKey)
		if session == "" && t.policy.matchesSession(sessionHint, key) {
			session = sessionHint
		}
		if session == "" && t.policy.Session != "" && !t.input.large() {
			sid := gjson.GetBytes(t.input.buf.Bytes(), "prompt_cache_key")
			if sid.Type == gjson.String && sid.Str == t.policy.Session {
				session = sid.Str
			}
		}
		t.Finish(session, old.Status())
	}()
	c.Next()
}

// Rejection records only a server-defined rule and schema path, alongside the diagnostic bodies.
func (t *Trace) Rejection(stage, rule, field string) {
	if t != nil {
		t.rejection = strings.Join([]string{stage, rule, field}, " · ")
	}
}
