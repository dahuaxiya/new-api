package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/tidwall/gjson"
)

// releaseRetailTarget 解绑旧上游而不关闭客户端，允许下一轮带完整历史重新选路。
func (s *responsesWSSession) releaseRetailTarget() {
	s.connectionMu.Lock()
	target, unregister := s.target, s.unregister
	s.target, s.unregister = nil, nil
	s.connectionMu.Unlock()
	if unregister != nil {
		unregister()
	}
	if target != nil {
		_ = target.Close()
	}
}

// sendRetailWS 在零售出站核验后发送同一份正文。只替换传输层，响应继续走原来的计量、审计和结算。
func (s *responsesWSSession) sendRetailWS(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) (*http.Response, error) {
	limit := common.RequestBodyLimitBytes()
	raw, err := io.ReadAll(io.LimitReader(req.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, errors.New("responses websocket request too large")
	}
	stream := s.retailHistory.StreamID()
	event, err := buildResponsesWSCreateEvent(raw, nil, stream)
	if err != nil {
		return nil, err
	}
	target := s.getTarget()
	if !c.GetBool("retail_ws_bound") {
		// 完整输入允许重新选路，绝不能在上次握手的凭据下发送新渠道的请求。
		s.releaseRetailTarget()
		target, err = relaychannel.DialUpstreamWS(c, info, req.URL.String(), req.Header)
		if err != nil {
			return nil, err
		}
		target.SetReadLimit(8 << 20)
		if !s.setTarget(target) {
			return nil, context.Canceled
		}
		s.registerChannelClose(info.ChannelId)
	} else if target == nil {
		// 重连无法恢复 store:false 的上游状态，不在新连接上传递旧引用。
		return nil, errors.New("retail websocket continuation lost")
	}
	if err := s.writeTarget(websocket.TextMessage, event); err != nil {
		return nil, err
	}
	body := &retailWSBody{target: target, stream: stream, previous: c.GetString("retail_previous_response")}
	body.stop = context.AfterFunc(c.Request.Context(), func() { _ = target.Close() })
	return &http.Response{
		Request: req, StatusCode: http.StatusOK, ContentLength: -1, Body: body,
		Header: http.Header{"Content-Type": {"text/event-stream"}},
	}, nil
}

// retailWSBody 把单轮的 WS 消息作为 SSE 交给既有扫描器。只允许扫描器读，取消可以并发 Close。
type retailWSBody struct {
	target           *websocket.Conn
	stream, previous string
	frame            bytes.Reader
	finished         atomic.Bool
	stop             func() bool
}

// Read 只读到本轮终帧，不预读下一轮。每帧必须是单个合法 JSON 事件。
func (b *retailWSBody) Read(dst []byte) (int, error) {
	for b.frame.Len() == 0 {
		if b.finished.Load() {
			return 0, io.EOF
		}
		_, data, err := b.target.ReadMessage()
		if err != nil {
			return 0, err
		}
		if !gjson.ValidBytes(data) {
			return 0, errors.New("invalid responses websocket event")
		}
		event := gjson.ParseBytes(data)
		if lane := event.Get("stream_id"); lane.Exists() && lane.Str != b.stream {
			return 0, errors.New("unexpected responses websocket stream")
		}
		// 上一轮重复终帧不能被本轮再次计费。
		if b.previous != "" && event.Get("response.id").Str == b.previous {
			continue
		}
		switch event.Get("type").Str {
		case "":
			return 0, errors.New("missing responses websocket event type")
		case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled", "error":
			b.finished.Store(true)
		}
		// JSON 字符串中的换行必须是转义形式；原始换行仅可能是缩进，不能拆成新的 SSE 事件。
		line := append([]byte("data: "), bytes.ReplaceAll(data, []byte("\n"), nil)...)
		b.frame.Reset(append(line, '\n', '\n'))
	}
	return b.frame.Read(dst)
}

// Close 正常读完保留连接；扫描器超时或中途退出时关闭上游，解除阻塞读取。
func (b *retailWSBody) Close() error {
	b.stop()
	if !b.finished.Load() {
		return b.target.Close()
	}
	return nil
}
