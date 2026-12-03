package common

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"
)

type diagnosticKey struct{}

var diagnosticSession = os.Getenv("RESPONSES_DIAGNOSTIC_SESSION")
var diagnosticUser, _ = strconv.Atoi(os.Getenv("RESPONSES_DIAGNOSTIC_USER"))
var diagnosticHost = os.Getenv("RESPONSES_DIAGNOSTIC_HOST")
var diagnosticSink = summarySink{path: "/data/session-summary/events.jsonl", limit: 10 << 20}
var diagnosticAtom = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
var supplierRequestID = regexp.MustCompile(`(?i)request id: *([a-z0-9_-]{12,90})`)

type summarySink struct {
	mu    sync.Mutex
	path  string
	limit int64
}

type ResponsesDiagnostic struct {
	sink    *summarySink
	request string
	attempt string
}

// StartResponsesDiagnostic 只允许已认证用户的指定会话和供应商。删除启用标记即可停止接收新请求。
func StartResponsesDiagnostic(req *http.Request, user int, session, requestID string) (*http.Request, *ResponsesDiagnostic) {
	if !matchesDiagnostic(req, user, session, diagnosticUser, diagnosticSession, diagnosticHost) {
		return req, nil
	}
	if _, err := os.Stat("/run/new-api/session-summary.enabled"); err != nil {
		return req, nil
	}
	return diagnosticSink.start(req, requestID)
}

// matchesDiagnostic 同时检查账号和会话，防止其他用户复用相同客户端缓存键。
func matchesDiagnostic(req *http.Request, user int, session string, owner int, target, host string) bool {
	return target != "" && target == session && owner > 0 && owner == user && req != nil && req.URL != nil &&
		req.Method == http.MethodPost && req.URL.Scheme == "https" && host != "" && req.URL.Host == host && req.URL.Path == "/v1/responses"
}

// start 从独立的请求体副本提取白名单字段，读取失败或超过诊断限额时仍照常发出原请求。
func (s *summarySink) start(req *http.Request, requestID string) (*http.Request, *ResponsesDiagnostic) {
	d := &ResponsesDiagnostic{s, identifier(requestID), NewRequestId()}
	fields := map[string]any{"body_summary": "unavailable"}
	if req.GetBody != nil {
		if reader, err := req.GetBody(); err == nil {
			const maxBody = 16 << 20
			raw, err := io.ReadAll(io.LimitReader(reader, maxBody+1))
			_ = reader.Close()
			if len(raw) > maxBody {
				fields["body_summary"] = "size_limit"
			} else if err == nil && gjson.ValidBytes(raw) {
				fields = diagnosticRequest(gjson.ParseBytes(raw))
			}
		}
	}
	d.record("send", fields)
	return req.WithContext(context.WithValue(req.Context(), diagnosticKey{}, d)), d
}

// identifier 限制日志标识长度和字符集，排除正文、URL 和嵌套 JSON。
func identifier(s string) string {
	if diagnosticAtom.MatchString(s) {
		return s
	}
	return ""
}

// diagnosticRequest 只提取调用决策相关字段。图片计数仅检查输入内容项，工具声明单独记录。
func diagnosticRequest(j gjson.Result) map[string]any {
	tools := map[string]int{}
	imageToolModels := map[string]int{}
	j.Get("tools").ForEach(func(_, t gjson.Result) bool {
		kind := identifier(t.Get("type").Str)
		if len(tools) < 64 || tools[kind] > 0 {
			tools[kind]++
		}
		if kind == "image_generation" && len(imageToolModels) < 16 {
			imageToolModels[identifier(t.Get("model").Str)]++
		}
		return true
	})
	images := 0
	input := j.Get("input")
	if input.IsArray() {
		input.ForEach(func(_, item gjson.Result) bool {
			if item.Get("type").Str == "input_image" {
				images++
			}
			if parts := item.Get("content"); parts.IsArray() {
				parts.ForEach(func(_, part gjson.Result) bool {
					if part.Get("type").Str == "input_image" {
						images++
					}
					return true
				})
			}
			return true
		})
	}
	choice := j.Get("tool_choice")
	choiceType := choice.Str
	if choice.IsObject() {
		choiceType = choice.Get("type").Str
	}
	return map[string]any{"model": identifier(j.Get("model").Str), "tools": tools, "image_tool_models": imageToolModels,
		"tool_choice": identifier(choiceType), "tool_choice_name": identifier(choice.Get("name").Str), "input_images": images, "stream": j.Get("stream").Bool()}
}

// DiagnosticForResponse 通过实际出站请求绑定响应，避免同一会话的并发重试互相串行号。
func DiagnosticForResponse(resp *http.Response) *ResponsesDiagnostic {
	if resp == nil || resp.Request == nil {
		return nil
	}
	d, _ := resp.Request.Context().Value(diagnosticKey{}).(*ResponsesDiagnostic)
	return d
}

// HTTPResult 记录传输结果，错误正文和 HTTP 头只允许取请求号。
func (d *ResponsesDiagnostic) HTTPResult(resp *http.Response, err error) {
	if d == nil {
		return
	}
	if err != nil || resp == nil {
		d.record("transport_error", nil)
		return
	}
	d.record("headers", map[string]any{"status": resp.StatusCode, "supplier_id": identifier(resp.Header.Get(RequestIdKey)),
		"x_request_id": identifier(resp.Header.Get("X-Request-Id"))})
}

// Frame 在原始 data 行进入业务处理前抽取事件类型；上游自由文本可能含输入，仅保留已知错误短语和请求号。
func (d *ResponsesDiagnostic) Frame(line string) {
	if d == nil {
		return
	}
	data, ok := strings.CutPrefix(line, "data:")
	if !ok && line != "[DONE]" {
		return
	}
	if strings.TrimSpace(data) == "[DONE]" || line == "[DONE]" {
		d.record("done", nil)
		return
	}
	j := gjson.Parse(data)
	f := map[string]any{"event": identifier(j.Get("type").Str), "response_id": identifier(j.Get("response.id").Str),
		"model": identifier(j.Get("response.model").Str), "item_type": identifier(j.Get("item.type").Str),
		"item_name": identifier(j.Get("item.name").Str), "item_model": identifier(j.Get("item.model").Str)}
	// 部分供应商只在终帧返回工具结果，没有逐项事件；不读取结果图片或参数。
	if out := j.Get("response.output"); out.IsArray() {
		types := map[string]int{}
		out.ForEach(func(_, item gjson.Result) bool {
			kind := identifier(item.Get("type").Str)
			if len(types) < 64 || types[kind] > 0 {
				types[kind]++
			}
			if kind == "image_generation_call" {
				f["output_image_model"] = identifier(item.Get("model").Str)
			}
			return true
		})
		f["output_types"] = types
	}
	for _, path := range []string{"response.error", "error", "@this"} {
		obj := j
		if path != "@this" {
			obj = j.Get(path)
		}
		msg, code := obj.Get("message").Str, identifier(obj.Get("code").Str)
		if code == "" && msg == "" {
			continue
		}
		f["error_code"] = code
		f["error_message"] = "other"
		msg = msg[:min(len(msg), 2048)]
		if strings.Contains(strings.ToLower(msg), "upstream request failed") {
			f["error_message"] = "Upstream request failed"
		}
		if match := supplierRequestID.FindStringSubmatch(msg); len(match) == 2 {
			f["error_request_id"] = match[1]
		}
		break
	}
	d.record("sse", f)
}

// record 仅在专用目录写两份有限大小的日志。诊断失败不能改变转发或计费的结果。
func (d *ResponsesDiagnostic) record(stage string, f map[string]any) {
	if f == nil {
		f = make(map[string]any)
	}
	f["time"], f["stage"], f["request_id"], f["attempt_id"] = time.Now().UTC().Format(time.RFC3339Nano), stage, d.request, d.attempt
	b, err := Marshal(f)
	if err != nil {
		return
	}
	b = append(b, '\n')
	s := d.sink
	s.mu.Lock()
	defer s.mu.Unlock()
	if int64(len(b)) > s.limit || os.MkdirAll(filepath.Dir(s.path), 0700) != nil {
		return
	}
	if info, err := os.Stat(s.path); err == nil && info.Size()+int64(len(b)) > s.limit {
		if os.Rename(s.path, s.path+".1") != nil {
			return
		}
	} else if err != nil && !os.IsNotExist(err) {
		return
	}
	out, err := os.OpenFile(s.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		_, _ = out.Write(b)
		_ = out.Close()
	}
}
