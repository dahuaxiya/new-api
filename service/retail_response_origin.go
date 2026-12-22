package service

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/samber/hot"
	"github.com/tidwall/gjson"
)

// 仅记住已发出的 Responses 的归属。进程重启或缓存淘汰后，客户端须重放完整输入。
type retailResponseOrigin struct {
	channel int
	scope   [32]byte
}

var errRetailPreviousUnavailable = errors.New("previous_response_not_found")

var retailResponseOrigins = hot.NewHotCache[string, retailResponseOrigin](hot.LRU, 8192).Build()

// 仅在显式请求存储时短期保存本地回放或 Lite 工具目录，同一条目的内容共用下面的字节预算。
const maxRetailHistory = 128 << 10

type retailSavedReply struct {
	origin      retailResponseOrigin
	input       string
	liteCatalog string
}

var retailSavedReplies = hot.NewHotCache[string, retailSavedReply](hot.LRU, 256).WithTTL(30 * time.Minute).Build()

// RetailWSHistory 只由当前连接串行处理的轮次持有。原生 WS 只记归属，HTTP 才需回放正文。
// 连接结束即释放；不使用全局缓存，也不借用 prompt_cache_key 识别连接。
type RetailWSHistory struct {
	key, stream, model, upstreamModel string
	reply                             retailSavedReply
	native                            bool
}

// Begin 为本轮提供上一轮快照。消费后立即清空，只有本轮完整完成才能再次续接。
func (h *RetailWSHistory) Begin(c *gin.Context, stream, model string) {
	if h.key != "" && h.stream == stream && h.model == model {
		c.Set("retail_ws_previous", *h)
	}
	*h = RetailWSHistory{stream: stream, model: model}
	c.Set("retail_ws_history", h)
}

// Native 表示本轮已成功登记原生上游连接；失败时调用方必须释放旧连接。
func (h *RetailWSHistory) Native() bool { return h.key != "" && h.native }

// StreamID 返回当前轮次经入口校验的流标识，禁止由渠道参数覆盖。
func (h *RetailWSHistory) StreamID() string { return h.stream }

// 现场完整请求已超过全局回放的 128 KiB。单连接只保留最后一轮，超限要求客户端重发。
const maxRetailWSHistory = 4 << 20

// retailResponseKey 以本地用户与令牌隔离共享上游返回的 ID，不接受任意长的缓存键。
func retailResponseKey(c *gin.Context, id string) string {
	user, token := c.GetInt("id"), c.GetInt("token_id")
	if user <= 0 || token <= 0 || id == "" || len(id) > 256 {
		return ""
	}
	return strconv.Itoa(user) + "/" + strconv.Itoa(token) + "/" + id
}

// BindRetailPreviousResponse 只接受本 Key 曾收到的回复，选路时仍须满足本次模型和价表授权。
func BindRetailPreviousResponse(c *gin.Context, id string) bool {
	key := retailResponseKey(c, id)
	if key == "" {
		return false
	}
	if prev, ok := c.Get("retail_ws_previous"); ok {
		if h := prev.(RetailWSHistory); h.key == key {
			c.Set("retail_previous_response", id)
			c.Set("retail_previous_origin", h.reply.origin)
			c.Set("retail_previous_history", h.reply.input)
			c.Set("retail_previous_lite_catalog", h.reply.liteCatalog)
			c.Set("retail_ws_bound", true)
			return true
		}
	}
	if saved, ok, err := retailSavedReplies.Get(key); err == nil && ok {
		c.Set("retail_previous_response", id)
		c.Set("retail_previous_origin", saved.origin)
		c.Set("retail_previous_history", saved.input)
		c.Set("retail_previous_lite_catalog", saved.liteCatalog)
		return true
	}
	origin, found, err := retailResponseOrigins.Get(key)
	if err != nil || !found {
		return false
	}
	c.Set("retail_previous_origin", origin)
	c.Set("retail_previous_response", id)
	return true
}

// checkRetailResponseOrigin 在最终请求上复核地址、渠道和实际认证凭据。只有原生
// OpenAI Responses 能记录绑定，参数改写、密钥轮换或协议转换都不能把旧引用带到别处。
func checkRetailResponseOrigin(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo, raw []byte) bool {
	// 每次尝试独立记录，不能沿用先前失败渠道留下的输入或归属。
	c.Set("retail_response_origin", nil)
	c.Set("retail_replay_candidate", "")
	c.Set("retail_lite_catalog_candidate", "")
	c.Set("retail_ws_native", false)
	previous := c.GetString("retail_previous_response")
	ref := gjson.GetBytes(raw, "previous_response_id")
	if ref.Type != gjson.Null && (ref.Type != gjson.String || ref.Str != previous) {
		return false
	}
	if c.Request.URL.Path != "/v1/responses" || !strings.HasSuffix(req.URL.Path, "/responses") ||
		info.ChannelType != constant.ChannelTypeOpenAI || req.Header.Get("Authorization") == "" || len(info.HeadersOverride) != 0 || len(info.RuntimeHeadersOverride) != 0 {
		return previous == ""
	}
	// 不持久化凭据。站点、认证、组织或项目变化时，要求客户端回放，不能凭渠道号复用。
	scope := strings.Join([]string{req.URL.String(), req.Header.Get("Authorization"), req.Header.Get("OpenAI-Organization"),
		req.Header.Get("OpenAI-Project"), req.Header.Get("ChatGPT-Account-Id")}, "\x00")
	value, socket := c.Get("retail_ws_history")
	localSocket := socket && (previous == "" || c.GetBool("retail_ws_bound"))
	if localSocket {
		// 原生 WS 沿用首次握手，代理或 TLS 策略变化后不能沿旧连接继续发送。
		scope += "\x00" + info.ChannelSetting.Proxy + "\x00" + strconv.FormatBool(info.ChannelSetting.TLSInsecureSkipVerify)
	}
	origin := retailResponseOrigin{channel: info.ChannelId, scope: sha256.Sum256([]byte(scope))}
	if previous != "" {
		bound, _ := c.Get("retail_previous_origin")
		// 本地回放在计费前已展开；若渠道覆盖参数又注入 ID，不能再次读取远端历史。
		local := c.GetString("retail_previous_history") != ""
		if bound != origin || (local && ref.Exists()) || (!local && ref.Str != previous) {
			return false
		}
	}
	if localSocket {
		h := value.(*RetailWSHistory)
		h.upstreamModel = strings.Clone(gjson.GetBytes(raw, "model").Str)
		// 不允许把未授权保存的历史拼到可持久化请求里；映射变化也必须重新发送完整上下文。
		noStore := c.GetBool("retail_client_no_store") && gjson.GetBytes(raw, "store").Type == gjson.False
		native := info.ChannelSetting.ResponsesWebSocketEnabled
		if previous != "" {
			prev, _ := c.Get("retail_ws_previous")
			last := prev.(RetailWSHistory)
			if !noStore || last.upstreamModel != h.upstreamModel || last.native != native {
				return false
			}
		}
		if noStore {
			h.native = native
			c.Set("retail_ws_native", native)
			c.Set("retail_response_origin", origin)
			if !native {
				c.Set("retail_replay_candidate", gjson.GetBytes(raw, "input").Raw)
			}
			if c.GetBool("retail_codex_lite") {
				catalog := gjson.GetBytes(raw, "tools").Raw
				if catalog == "" {
					catalog = "[]"
				}
				c.Set("retail_lite_catalog_candidate", catalog)
			}
			return true
		}
	}
	if c.GetBool("retail_client_no_store") {
		return true
	}
	if gjson.GetBytes(raw, "store").Type != gjson.False {
		c.Set("retail_response_origin", origin)
		if c.GetBool("retail_codex_lite") && c.GetBool("retail_client_store") && !info.ChannelOtherSettings.DisableStore && gjson.GetBytes(raw, "store").Type == gjson.True {
			// Lite 增量帧只带新增条目。只按用户明确的存储选择保存已实际发送的当前目录，沿用同 Key、供应凭据和 TTL 限制。
			catalog := gjson.GetBytes(raw, "tools").Raw
			if catalog == "" {
				catalog = "[]"
			}
			if len(catalog) <= maxRetailHistory {
				c.Set("retail_lite_catalog_candidate", catalog)
			}
		}
		input := gjson.GetBytes(raw, "input")
		// 远端引用的完整历史不可见。不能把只有最后一轮的片段当作完整会话保存。
		if c.GetBool("retail_client_store") && !info.ChannelOtherSettings.DisableStore && gjson.GetBytes(raw, "store").Type == gjson.True && !ref.Exists() && len(input.Raw) <= maxRetailHistory {
			c.Set("retail_replay_candidate", input.Raw)
		}
	}
	return true
}

// RememberRetailResponse 按上游实际存储结果登记已完成的回复。store:false 只允许当前 WS 临时续接。
func RememberRetailResponse(c *gin.Context, id string, response gjson.Result) {
	value, _ := c.Get("retail_response_origin")
	origin, ok := value.(retailResponseOrigin)
	key := retailResponseKey(c, id)
	if !ok || key == "" {
		return
	}
	catalog := c.GetString("retail_lite_catalog_candidate")
	if c.GetBool("retail_client_no_store") {
		// 即使供应商漏回 store 字段也不能落入下面的跨连接索引。
		if value, ok := c.Get("retail_ws_history"); ok {
			h := value.(*RetailWSHistory)
			h.remember(key, origin, catalog, c.GetString("retail_replay_candidate"), response)
		}
		return
	}
	if response.Get("store").Type != gjson.False {
		if catalog != "" {
			retailSavedReplies.Set(key, retailSavedReply{origin: origin, liteCatalog: catalog})
		} else {
			// 某些供货方可能重用回复 ID；新的普通响应不能继承旧回复的工具授权。
			retailSavedReplies.Delete(key)
		}
		retailResponseOrigins.Set(key, origin)
		return
	}
	if all := retailCompletedHistory(c.GetString("retail_replay_candidate"), response, maxRetailHistory); all != "" {
		if len(all)+len(catalog) > maxRetailHistory {
			// 优先保留历史，目录超出同一条目的预算时由下一轮客户端重新提供。
			catalog = ""
		}
		retailSavedReplies.Set(key, retailSavedReply{origin: origin, input: all, liteCatalog: catalog})
	}
}

// retailCompletedHistory 按顺序拼接本轮实际输入和输出。超限或缺字段时整段放弃，避免截断工具调用与结果的配对。
func retailCompletedHistory(input string, response gjson.Result, limit int) string {
	output := response.Get("output")
	if input == "" || !output.IsArray() || len(input)+len(output.Raw) > limit {
		return ""
	}
	prefix, err := joinRetailInputs("[]", common.RawMessage(input))
	if err != nil {
		return ""
	}
	all, err := joinRetailInputs(string(prefix), common.RawMessage(output.Raw))
	if err != nil || len(all) > limit {
		return ""
	}
	return string(all)
}

// remember 只接纳已完成回复。HTTP 回放必须有完整输出，不能将增量片段冒充全部历史。
func (h *RetailWSHistory) remember(key string, origin retailResponseOrigin, catalog, input string, response gjson.Result) {
	if len(catalog) > maxRetailWSHistory || response.Get("status").Str != "completed" {
		return
	}
	reply := retailSavedReply{origin: origin, liteCatalog: strings.Clone(catalog)}
	if !h.native {
		reply.input = retailCompletedHistory(input, response, maxRetailWSHistory-len(catalog))
		if reply.input == "" {
			return
		}
	}
	h.key, h.reply = key, reply
}
