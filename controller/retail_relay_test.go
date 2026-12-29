package controller

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// TestRetailSupplyIsolation 验证旧 Key 不能借助分组、pin 或会话亲和绕过商业账本。
// 未设置配置保留旧路由；停售仍隔离供货；损坏配置须拒绝选路。
func TestRetailSupplyIsolation(t *testing.T) {
	i18n.Init()
	for _, scenario := range []struct {
		name, config         string
		pin, affinity, allow bool
	}{
		{"unset_legacy_unchanged", "", false, false, true},
		{"group_isolated", `{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`, false, false, false},
		{"pin_isolated", `{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`, true, false, false},
		{"affinity_isolated", `{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`, false, true, false},
		{"disabled_isolated", `{"enabled":false,"supplies":[{"channel_id":101,"kind":"reseller"}]}`, false, false, false},
		{"malformed_fails_closed", `{"enabled":`, false, false, false},
		{"disabled_invalid_fails_closed", `{"enabled":false,"supplies":[{"channel_id":0,"kind":"reseller"}]}`, false, false, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			user, token := setupResponsesWSRequestTest(t)
			t.Setenv("GPT_HOSTING_ENABLED", "false")
			t.Setenv("RETAIL_RELAY_CONFIG", "")
			if scenario.config != "" {
				path := filepath.Join(t.TempDir(), "retail.json")
				require.NoError(t, os.WriteFile(path, []byte(scenario.config), 0600))
				t.Setenv("RETAIL_RELAY_CONFIG", path)
			}
			require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}))
			channel := model.Channel{Id: 101, Name: "commercial", Type: 1, Status: 1, Key: "test-only", Group: "default", Models: "gpt-4o"}
			require.NoError(t, model.DB.Create(&channel).Error)
			require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Model: "gpt-4o", Group: "default", Enabled: true}).Error)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			c.Set("id", user.Id)
			c.Set("token_id", token.Id)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			if scenario.pin {
				service.GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: channel.Id, Source: dto.PinSourceToken})
			}
			if scenario.affinity {
				setting := operation_setting.GetChannelAffinitySetting()
				previous := *setting
				t.Cleanup(func() { *setting = previous })
				*setting = operation_setting.ChannelAffinitySetting{Enabled: true, SessionMode: "prefer", DefaultTTLSeconds: 60, Rules: []operation_setting.ChannelAffinityRule{{Name: t.Name(), ModelRegex: []string{"^gpt-4o$"}, IncludeRuleName: true, KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Test-Session"}}}}}
				c.Request.Header.Set("X-Test-Session", t.Name())
				_, _ = service.GetPreferredChannelByAffinity(c, "gpt-4o", "default")
				service.RecordChannelAffinity(c, channel.Id)
				preferred, found := service.GetPreferredChannelByAffinity(c, "gpt-4o", "default")
				require.True(t, found, "先证明亲和缓存确实命中供货，避免空缓存导致假通过")
				require.Equal(t, channel.Id, preferred)
			}
			selected, _, err := service.SelectChannelForRequest(c, "gpt-4o", &service.RetryParam{Ctx: c, TokenGroup: "default", ModelName: "gpt-4o"})
			if scenario.allow {
				require.Nil(t, err)
				require.Equal(t, channel.Id, selected.Id)
			} else {
				require.NotNil(t, err)
				require.Nil(t, selected)
			}
		})
	}
}

// TestRetailKeyModelMappings 验证编辑资料与映射同时生效或回滚，以及映射后的授权、出站、结算和日志。
func TestRetailKeyModelMappings(t *testing.T) {
	t.Setenv("SITE_MODE", "retail")
	user, token := setupResponsesWSRequestTest(t)
	oldBatch, oldLogs, oldCount := common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken
	common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken = false, true, false
	oldGroups := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken = oldBatch, oldLogs, oldCount
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroups))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"retail":1}`))
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.GPTHostingBinding{}, &model.RetailCharge{}, &model.RetailAttempt{}, &model.RetailPriceState{}, &model.RetailPriceVersion{}, &model.RetailKeyPricePolicy{}, &model.RetailPriceBudget{}, &model.Model{}, &model.Option{}))
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	require.NoError(t, model.DB.Model(user).Update("quota", 100000).Error)
	require.NoError(t, model.DB.Model(token).Updates(map[string]any{"remain_quota": 100000, "service_mode": "retail"}).Error)

	var hits atomic.Int32
	var received atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(writer, "read failed", 400)
			return
		}
		received.Store(string(body))
		index := hits.Add(1)
		name := gjson.GetBytes(body, "model").Str
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path == "/v1/chat/completions" {
			fmt.Fprintf(writer, `{"id":"chat-1","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`, name)
			return
		}
		fmt.Fprintf(writer, `{"id":"resp-%d","model":%q,"status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`, index, name)
	}))
	t.Cleanup(upstream.Close)
	channel := model.Channel{Id: 101, Name: "astra-test", Key: "test-only", Status: 1, Type: 1, Group: "retail", Models: "gpt-6.2-astra,gpt-6.3-astra,gpt-6.2-sol", BaseURL: &upstream.URL, Priority: common.GetPointer(int64(10))}
	require.NoError(t, model.DB.Create(&channel).Error)
	config := filepath.Join(t.TempDir(), "retail.json")
	require.NoError(t, os.WriteFile(config, []byte(`{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`), 0600))
	t.Setenv("RETAIL_RELAY_CONFIG", config)
	raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
	require.NoError(t, err)
	var book retailprice.Book
	require.NoError(t, common.Unmarshal(raw, &book))
	now := time.Now().Unix()
	book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
	base := book.Models[0]
	book.Models = nil
	route := &book.Products[0].Routes[0]
	route.Models = map[string]string{}
	for name := range strings.SplitSeq(channel.Models, ",") {
		require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Model: name, Group: channel.Group, Enabled: true, Priority: channel.Priority}).Error)
		base.ID, base.OfficialModel, base.VerifiedAt, base.ValidUntil = name, name, now, now+86400
		book.Models = append(book.Models, base)
		route.Models[name] = name
	}
	version, err := model.PublishRetailPriceBook(0, book, nil, user.Id)
	require.NoError(t, err)
	policy := retailprice.KeyPolicy{ProductID: "standard", GroupCurrent: true}
	require.NoError(t, model.PutRetailKeyPolicy(user.Id, token.Id, 0, policy))
	engine := gin.New()
	engine.Use(middleware.BodyStorageCleanup())
	engine.POST("/api/token/", func(ctx *gin.Context) {
		ctx.Set("id", user.Id)
		AddToken(ctx)
	})
	engine.PUT("/api/token/", func(ctx *gin.Context) {
		ctx.Set("id", user.Id)
		UpdateToken(ctx)
	})
	engine.PUT("/keys/:id", func(ctx *gin.Context) {
		ctx.Set("id", user.Id)
		PutRetailKeyPricing(ctx)
	})
	engine.GET("/keys/:id", func(ctx *gin.Context) {
		ctx.Set("id", user.Id)
		GetRetailKeyPricing(ctx)
	})
	for path, format := range map[string]types.RelayFormat{"/v1/responses": types.RelayFormatOpenAIResponses, "/v1/chat/completions": types.RelayFormatOpenAI} {
		engine.POST(path, middleware.TokenAuth(), middleware.Distribute(), func(ctx *gin.Context) {
			ctx.Set(common.RequestIdKey, ctx.GetHeader("X-Test-ID"))
			Relay(ctx, format)
		})
	}
	// 只模拟管理端的登录身份，推理请求从 Bearer 鉴权一直经过实际结算。
	activeKey := token.Key
	send := func(method, path, id, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Test-ID", id)
		request.Header.Set("Authorization", "Bearer sk-"+activeKey)
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		return recorder
	}
	const source, target = "gpt-6.2-astra", "gpt-6.3-astra"
	const body = `{"model":"gpt-6.2-astra","input":"gpt-6.2-astra","max_output_tokens":20}`
	checkRelay := func(id, path, payload, want string) string {
		t.Helper()
		before := hits.Load()
		response := send("POST", path, id, payload)
		require.Equal(t, 200, response.Code, response.Body.String())
		require.Equal(t, before+1, hits.Load())
		require.Equal(t, want, gjson.Get(received.Load().(string), "model").Str)
		var charge model.RetailCharge
		require.NoError(t, model.DB.First(&charge, "id = ?", id).Error)
		require.Equal(t, "settled", charge.Status)
		require.Equal(t, want, gjson.Get(charge.PriceSnapshot, "model.id").Str)
		var log model.Log
		require.NoError(t, model.LOG_DB.Where("request_id = ? AND type = ?", id, model.LogTypeConsume).First(&log).Error)
		require.Equal(t, want, log.ModelName)
		requested := gjson.Get(payload, "model").Str
		if requested != want {
			require.Equal(t, requested, gjson.Get(log.Other, "response_model.requested_model").Str)
			require.Equal(t, want, gjson.Get(log.Other, "response_model.upstream_model").Str)
		} else {
			require.False(t, gjson.Get(log.Other, "response_model").Exists())
		}
		return charge.PriceSnapshot
	}
	checkRelay("default", "/v1/responses", body, source)
	// 同一用户的另一把 Key 创建时就有映射，不能影响原 Key 或改变分组默认值。
	created := send("POST", "/api/token/", "", `{"name":"codex","service_mode":"retail","expired_time":-1,"unlimited_quota":true,"retail_policy":{"group_current":true,"product_id":"standard","model_mappings":[{"source":"gpt-6.2-astra","target":"gpt-6.2-sol"}]}}`)
	require.True(t, gjson.Get(created.Body.String(), "success").Bool(), created.Body.String())
	var second model.Token
	require.NoError(t, model.DB.First(&second, "user_id = ? AND name = ?", user.Id, "codex").Error)
	activeKey = second.Key
	checkRelay("created-enabled", "/v1/responses", body, "gpt-6.2-sol")
	// 编辑抽屉只发映射差量和版本，不回传分组。先验证改名，再验证同一次保存可改名并更新映射。
	edit := fmt.Sprintf(`{"id":%d,"name":"renamed","expired_time":-1,"unlimited_quota":true}`, second.Id)
	require.True(t, gjson.Get(send("PUT", "/api/token/", "", edit).Body.String(), "success").Bool())
	secondPath := "/keys/" + strconv.Itoa(second.Id)
	unchanged := send("GET", secondPath, "", "").Body.String()
	require.EqualValues(t, 1, gjson.Get(unchanged, "data.revision").Int())
	require.Equal(t, "gpt-6.2-sol", gjson.Get(unchanged, "data.policy.model_mappings.0.target").Str)
	change := fmt.Sprintf(`{"id":%d,"name":"mapped","expired_time":-1,"unlimited_quota":true,"retail_mapping_update":{"expected_revision":1,"model_mappings":[{"source":"gpt-6.2-astra","target":"gpt-6.3-astra"}]}}`, second.Id)
	updated := send("PUT", "/api/token/", "", change)
	require.True(t, gjson.Get(updated.Body.String(), "success").Bool(), updated.Body.String())
	require.Equal(t, "mapped", gjson.Get(updated.Body.String(), "data.name").Str)
	checkRelay("edit-enabled", "/v1/responses", body, target)
	// 版本冲突、无效目标、缺少规则和低于已用额度的上限都不能写入一半。
	require.NoError(t, model.DB.Model(&second).Update("used_quota", 10).Error)
	clearRules := fmt.Sprintf(`{"id":%d,"name":"cleared","expired_time":-1,"unlimited_quota":true,"retail_mapping_update":{"expected_revision":2,"model_mappings":[]}}`, second.Id)
	for _, rejected := range []string{
		strings.Replace(clearRules, `"expected_revision":2`, `"expected_revision":1`, 1),
		strings.Replace(clearRules, `[]`, `[{"source":"legacy","target":"withdrawn"}]`, 1),
		strings.Replace(clearRules, `,"model_mappings":[]`, "", 1),
		strings.Replace(clearRules, `"unlimited_quota":true`, `"unlimited_quota":false,"retail_total_quota":1`, 1),
	} {
		response := send("PUT", "/api/token/", "", rejected)
		require.Equal(t, "false", gjson.Get(response.Body.String(), "success").Raw)
	}
	require.NoError(t, model.DB.First(&second, second.Id).Error)
	require.Equal(t, "mapped", second.Name)
	require.Equal(t, target, gjson.Get(send("GET", secondPath, "", "").Body.String(), "data.policy.model_mappings.0.target").Str)
	require.True(t, gjson.Get(send("PUT", "/api/token/", "", clearRules).Body.String(), "success").Bool())
	checkRelay("edit-cleared", "/v1/responses", body, source)
	activeKey = token.Key
	checkRelay("still-disabled", "/v1/responses", body, source)
	for _, rules := range [][]retailprice.ModelMapping{
		{{Source: source, Target: source}},
		{{Source: source, Target: target}, {Source: source, Target: "gpt-6.2-sol"}},
		{{Source: "gpt-*", Target: target}},
		{{Source: source, Target: "unavailable"}},
		{{Source: source}},
		{{Target: target}},
	} {
		policy.ModelMappings = rules
		require.Error(t, model.PutRetailKeyPolicy(user.Id, token.Id, 1, policy))
	}
	policy.ModelMappings = []retailprice.ModelMapping{{Source: source, Target: target}, {Source: "legacy-client", Target: source}}
	require.Error(t, model.PutRetailKeyPolicy(user.Id+1, token.Id, 1, policy))
	keyPath := "/keys/" + strconv.Itoa(token.Id)
	saved := send("PUT", keyPath, "", `{"expected_revision":1,"policy":{"group_current":true,"product_id":"standard","model_mappings":[{"source":"gpt-6.2-astra","target":"gpt-6.3-astra"},{"source":"legacy-client","target":"gpt-6.2-astra"}]}}`)
	require.True(t, gjson.Get(saved.Body.String(), "success").Bool(), saved.Body.String())
	readback := send("GET", keyPath, "", "")
	require.JSONEq(t, `[{"source":"gpt-6.2-astra","target":"gpt-6.3-astra"},{"source":"legacy-client","target":"gpt-6.2-astra"}]`, gjson.Get(readback.Body.String(), "data.policy.model_mappings").Raw)
	require.ErrorIs(t, model.PutRetailKeyPolicy(user.Id, token.Id, 1, policy), model.ErrRetailPriceConflict)
	checkRelay("mapped", "/v1/responses", body, target)
	require.Equal(t, source, gjson.Get(received.Load().(string), "input").Str)
	checkRelay("chat", "/v1/chat/completions", `{"model":"gpt-6.2-astra","messages":[{"role":"user","content":"hi"}]}`, target)
	checkRelay("single-hop", "/v1/responses", strings.Replace(body, source, "legacy-client", 1), source)
	checkRelay("other-model", "/v1/responses", strings.Replace(body, source, "gpt-6.2-sol", 1), "gpt-6.2-sol")
	before := hits.Load()
	require.NoError(t, model.DB.Model(token).Updates(map[string]any{"model_limits_enabled": true, "model_limits": source}).Error)
	require.Equal(t, 403, send("POST", "/v1/responses", "only-source", body).Code)
	require.NoError(t, model.DB.Model(token).Update("model_limits", target).Error)
	require.Equal(t, 403, send("POST", "/v1/responses", "only-target", body).Code)
	require.NoError(t, model.DB.Model(token).Update("model_limits_enabled", false).Error)
	require.Equal(t, 400, send("POST", "/v1/responses", "duplicate", `{"model":"gpt-6.2-astra","model":"gpt-6.2-astra","input":"hi"}`).Code)
	require.Equal(t, 400, send("POST", "/v1/responses", "ambiguous", `{"model":"gpt-6.2-astra","Model":"gpt-6.2-sol","input":"hi"}`).Code)
	require.Equal(t, before, hits.Load())
	// 拆开选路与预扣，模拟在两者之间删除全部映射。直接指定目标的普通调用不受影响。
	pending, err := model.RetailQuoteWithInput(user.Id, token.Id, target, 20, 10, []int{channel.Id})
	require.NoError(t, err)
	pending.MappingSource, pending.MappingRevision = source, 2
	cleared := send("PUT", keyPath, "", `{"expected_revision":2,"product_id":"standard"}`)
	require.True(t, gjson.Get(cleared.Body.String(), "success").Bool(), cleared.Body.String())
	_, err = model.ReservePricedRetailCharge("cancelled-mapping", user.Id, token.Id, pending)
	require.ErrorIs(t, err, model.ErrRetailPriceConflict)
	checkRelay("disabled", "/v1/responses", body, source)
	// 两端单价不同也能配置，映射与直调目标冻结同一份价格。
	book.Models[1].Tiers = append([]retailprice.Tier(nil), base.Tiers...)
	book.Models[1].Tiers[0].Prices.Input = "15"
	_, err = model.PublishRetailPriceBook(version, book, nil, user.Id)
	require.NoError(t, err)
	require.NoError(t, model.PutRetailKeyPolicy(user.Id, token.Id, 3, policy))
	direct := checkRelay("direct", "/v1/responses", strings.Replace(body, source, target, 1), target)
	mapped := checkRelay("price-changed", "/v1/responses", body, target)
	require.Equal(t, "15", gjson.Get(mapped, "model.tiers.0.prices.input").Str)
	require.Equal(t, gjson.Get(direct, "sale").Raw, gjson.Get(mapped, "sale").Raw)
}

// TestRetailHTTPRelay 从客户 Key 走真实鉴权、选路、HTTP 上游和结算，覆盖三种同步协议及缺失用量。
// 图片用例同时核对映射后的模型和原图，防止只放开入站却在出站丢图。
func TestRetailHTTPRelay(t *testing.T) {
	t.Setenv("SITE_MODE", "retail")
	oldTimeout := constant.StreamingTimeout
	oldRetry := common.RetryTimes
	constant.StreamingTimeout = 10
	common.RetryTimes = 3
	t.Cleanup(func() { constant.StreamingTimeout, common.RetryTimes = oldTimeout, oldRetry })
	const reference = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="
	// 复现现场的第八条消息、第二个内容块；允许和拒绝场景发送同一张图片。
	chatImage := `{"model":"gpt-4o","max_tokens":20,"messages":[` + strings.Repeat(`{"role":"user","content":"hello"},`, 7) + `{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image_url","image_url":{"url":"` + reference + `","detail":"low"}}]}]}`
	geminiImage := strings.Replace(chatImage, strings.Repeat(`{"role":"user","content":"hello"},`, 7), `{"role":"user","content":"hello"},`, 1)
	const chatImageResult = `{"id":"chat-image","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"prompt_tokens_details":{"image_tokens":4},"completion_tokens":2,"total_tokens":12}}`
	const imageBody = `{"model":"gpt-4o","input":[{"role":"user","content":[{"type":"input_image","detail":"low","image_url":"` + reference + `"}]}],"tools":[{"type":"image_generation"}],"tool_choice":{"type":"image_generation"},"max_output_tokens":20`
	const item = `{"type":"image_generation_call","id":"ig-1","status":"completed","result":"iVBORw0KGgo="}`
	const usage = `"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}`
	const imageResponse = `{"id":"resp-image","model":"gpt-4o","status":"completed","output":[` + item + `],` + usage + `}`
	const compatBody = `{"model":"gpt-4o","input":"hello","stream":true,"tools":[{"type":"web_search","external_web_access":false}],"max_output_tokens":20}`
	const cappedBody = `{"model":"gpt-4o","input":"hello","stream":true,"tools":[{"type":"web_search","external_web_access":false}],"max_tool_calls":1,"max_output_tokens":20}`
	const claudeSearch = `{"model":"gpt-4o","input":"hello","tools":[{"type":"web_search"}],"max_output_tokens":20}`
	const claudeResult = `{"id":"msg-1","type":"message","role":"assistant","model":"gpt-4o","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2,"server_tool_use":{"web_search_requests":1}}}`
	const magpieHistory = `[{"role":"user","content":"Remember the test word."},{"type":"magpie_reasoning","content":null,"summary":[{"type":"summary_text","text":"orchid-42"}]},{"role":"user","content":"Summarize the history."}]`
	claudeSearchStream := "data: " + strings.Join([]string{
		`{"type":"message_start","message":{"id":"msg-1","type":"message","role":"assistant","model":"gpt-4o","content":[],"usage":{"input_tokens":10,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srv_1","name":"web_search","input":{"query":"orchid-42"}}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"web_search_tool_result","tool_use_id":"srv_1","content":[{"type":"web_search_result","url":"https://example.com","title":"Orchid"}]}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2,"server_tool_use":{"web_search_requests":1}}}`,
		`{"type":"message_stop"}`,
	}, "\n\ndata: ") + "\n\n"
	const progressRequest = `{"model":"gpt-4o","input":"hello","stream":true,"prompt_cache_key":"retail-thread"}`
	const meteredProgress = "data: " + `{"type":"response.in_progress","response":{"id":"resp-metered","status":"in_progress","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"cached_tokens":0}}}}` + "\n\n"
	const startedSearch = "data: " + `{"type":"response.output_item.added","output_index":0,"item":{"type":"web_search_call","id":"ws_1"}}` + "\n\n"
	const searching = "data: " + `{"type":"response.web_search_call.searching","output_index":0,"extension":"keep"}` + "\n\n"
	const searchCompleted = "data: " + `{"type":"response.web_search_call.completed","output_index":0}` + "\n\n"
	const finishedSearch = "data: " + `{"type":"response.output_item.done","output_index":0,"item":{"type":"web_search_call","status":"completed"}}` + "\n\n"
	const secondSearch = "data: " + `{"type":"response.output_item.added","output_index":1,"item":{"type":"web_search_call","id":"ws_2"}}` + "\n\n"
	const searchCreated = "data: " + `{"type":"response.created","sequence_number":4,"response":{"id":"resp-search","status":"in_progress"}}` + "\n\n"
	const twoResults = `"output":[{"type":"web_search_call","id":"ws_1","status":"completed"},{"type":"web_search_call","id":"ws_2","status":"completed"}]`
	compatDone := "data: " + `{"type":"response.completed","response":` + strings.Replace(imageResponse, item, "", 1) + "}\n\n"
	const doneItem = `{"type":"web_search_call","id":"ws_1","status":"completed"}`
	var threeSearches strings.Builder
	for index, id := range []string{"ws_1", "ws_2", "ws_3"} {
		fmt.Fprintf(&threeSearches, "data: {\"type\":\"response.output_item.added\",\"output_index\":%d,\"item\":{\"type\":\"web_search_call\",\"id\":%q}}\n\n", index, id)
		fmt.Fprintf(&threeSearches, "data: {\"type\":\"response.output_item.done\",\"output_index\":%d,\"item\":{\"type\":\"web_search_call\",\"status\":\"completed\"}}\n\n", index)
	}
	const answer = "data: " + `{"type":"response.output_text.delta","delta":"search answer"}` + "\n\n"
	// 最后只重报第三个 ID，终帧数组下标 0 不能覆盖它在增量帧中的 output_index 2。
	threeSearches.WriteString(answer + strings.Replace(compatDone, `"output":[]`, `"output":[`+strings.Replace(doneItem, "ws_1", "ws_3", 1)+`]`, 1))
	jsonSearches := strings.Replace(imageResponse, item, strings.Join([]string{doneItem, strings.Replace(doneItem, "ws_1", "ws_2", 1), strings.Replace(doneItem, "ws_1", "ws_3", 1), doneItem}, ","), 1)
	for _, priced := range []bool{false, true} {
		for _, scenario := range []struct {
			name, path, body, response string
			format                     types.RelayFormat
			channelType                int
			charged                    bool
		}{
			{"image", "/v1/images/generations", `{"model":"gpt-4o","prompt":"a tree","n":1,"size":"1024x1024","quality":"medium","output_format":"png"}`, `{"data":[{"b64_json":"iVBORw0KGgo="}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"text_tokens":10,"image_tokens":0}}}`, types.RelayFormatOpenAIImage, 1, true},
			{"image_missing_usage", "/v1/images/generations", `{"model":"gpt-4o","prompt":"a tree","n":1}`, `{"data":[{"b64_json":"iVBORw0KGgo="}]}`, types.RelayFormatOpenAIImage, 1, false},
			{"image_media_input", "/v1/images/generations", `{"model":"gpt-4o","prompt":"a tree","n":1}`, `{"data":[{"b64_json":"iVBORw0KGgo="}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"text_tokens":9,"image_tokens":1}}}`, types.RelayFormatOpenAIImage, 1, false},
			{"image_no_payload", "/v1/images/generations", `{"model":"gpt-4o","prompt":"a tree","n":1}`, `{"data":[{"revised_prompt":"tree"}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"text_tokens":10,"image_tokens":0}}}`, types.RelayFormatOpenAIImage, 1, false},
			{"chat", "/v1/chat/completions", `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":20}`, `{"id":"chat-1","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`, types.RelayFormatOpenAI, 1, true},
			{"chat_image_allowed", "/v1/chat/completions", chatImage, chatImageResult, types.RelayFormatOpenAI, 1, true},
			{"chat_image_gemini", "/v1/chat/completions", geminiImage, chatImageResult, types.RelayFormatOpenAI, 1, true},
			{"chat_image_unavailable", "/v1/chat/completions", chatImage, chatImageResult, types.RelayFormatOpenAI, 1, false},
			{"chat_image_managed_enabled", "/v1/chat/completions", chatImage, chatImageResult, types.RelayFormatOpenAI, 1, true},
			{"chat_image_managed_disabled", "/v1/chat/completions", chatImage, chatImageResult, types.RelayFormatOpenAI, 1, false},
			// Sub2API 走原生 Responses；同一工具声明要能出站，并按实际发生的搜索次数结算。
			{"tool_search_compat_sub2api_idle", "/v1/responses", compatBody, compatDone, types.RelayFormatOpenAIResponses, constant.ChannelTypeSub2API, true},
			{"tool_search_compat_sub2api_used", "/v1/responses", compatBody, startedSearch + searchCompleted + compatDone, types.RelayFormatOpenAIResponses, constant.ChannelTypeSub2API, true},
			{"tool_search_compat_idle", "/v1/responses", compatBody, compatDone, types.RelayFormatOpenAIResponses, 1, true},
			{"tool_search_claude_used", "/v1/responses", claudeSearch, claudeResult, types.RelayFormatOpenAIResponses, 14, true},
			{"tool_search_claude_stream", "/v1/responses", strings.Replace(claudeSearch, `"max_output_tokens"`, `"stream":true,"max_output_tokens"`, 1), claudeSearchStream, types.RelayFormatOpenAIResponses, 14, true},
			{"tool_search_claude_refund", "/v1/responses", claudeSearch, "", types.RelayFormatOpenAIResponses, 14, false},
			{"tool_search_claude_over_limit", "/v1/responses", claudeSearch, strings.Replace(claudeResult, `"web_search_requests":1`, `"web_search_requests":2`, 1), types.RelayFormatOpenAIResponses, 14, false},
			{"magpie_claude_history", "/v1/responses", `{"model":"gpt-4o","input":` + magpieHistory + `,"max_output_tokens":20}`, strings.Replace(claudeResult, `"web_search_requests":1`, `"web_search_requests":0`, 1), types.RelayFormatOpenAIResponses, 14, true},
			{"tool_search_claude_idle", "/v1/responses", strings.Replace(claudeSearch, `"max_output_tokens"`, `"max_tool_calls":2,"max_output_tokens"`, 1), strings.Replace(claudeResult, `"web_search_requests":1`, `"web_search_requests":0`, 1), types.RelayFormatOpenAIResponses, 14, true},
			{"tool_search_compat_used", "/v1/responses", compatBody, startedSearch + searching + searchCompleted + finishedSearch + strings.Replace(compatDone, `"output":[]`, `"output":[{"type":"web_search_call","status":"completed"}]`, 1), types.RelayFormatOpenAIResponses, 1, true},
			{"tool_search_compat_status_only", "/v1/responses", compatBody, startedSearch + searchCompleted + compatDone, types.RelayFormatOpenAIResponses, 1, true},
			{"tool_search_compat_explicit", "/v1/responses", cappedBody, compatDone, types.RelayFormatOpenAIResponses, 1, true},
			{"tool_search_compat_multi", "/v1/responses", strings.Replace(compatBody, `"stream":true`, `"stream":true,"max_tool_calls":2`, 1), startedSearch + secondSearch + strings.Replace(compatDone, `"output":[]`, twoResults, 1), types.RelayFormatOpenAIResponses, 1, true},
			{"tool_search_compat_three", "/v1/responses", compatBody, threeSearches.String(), types.RelayFormatOpenAIResponses, 1, true},
			{"tool_search_compat_unverified", "/v1/responses", compatBody, strings.Replace(threeSearches.String(), `"response.output_item.done","output_index":1`, `"response.output_item.done"`, 1), types.RelayFormatOpenAIResponses, 1, false},
			{"tool_search_compat_explicit_interrupted", "/v1/responses", cappedBody, startedSearch + secondSearch + compatDone, types.RelayFormatOpenAIResponses, 1, false},
			{"tool_search_compat_unknown_interrupted", "/v1/responses", cappedBody, searching + compatDone, types.RelayFormatOpenAIResponses, 1, false},
			{"tool_search_compat_unfinished_interrupted", "/v1/responses", cappedBody, startedSearch + compatDone, types.RelayFormatOpenAIResponses, 1, false},
			{"tool_search_compat_eof_interrupted", "/v1/responses", cappedBody, searchCreated + startedSearch, types.RelayFormatOpenAIResponses, 1, false},
			{"tool_search_compat_scope_interrupted", "/v1/responses", cappedBody, searchCreated + startedSearch + strings.Replace(searching, `"extension"`, `"response_id":"resp-other","extension"`, 1) + compatDone, types.RelayFormatOpenAIResponses, 1, false},
			{"tool_search_compat_collision_interrupted", "/v1/responses", cappedBody, startedSearch + strings.Replace(secondSearch, `"output_index":1`, `"output_index":0`, 1) + compatDone, types.RelayFormatOpenAIResponses, 1, false},
			{"tool_search_compat_invalid_interrupted", "/v1/responses", cappedBody, searchCreated + "data: {invalid\n\n" + compatDone, types.RelayFormatOpenAIResponses, 1, false},
			{"tool_search_json_three", "/v1/responses", claudeSearch, jsonSearches, types.RelayFormatOpenAIResponses, 1, true},
			{"tool_search_json_unverified", "/v1/responses", claudeSearch, strings.Replace(jsonSearches, `"id":"ws_2"`, `"id":""`, 1), types.RelayFormatOpenAIResponses, 1, false},
			{"tool_search_idle", "/v1/responses", `{"model":"gpt-4o","input":"hello","tools":[{"type":"web_search","external_web_access":false}],"max_output_tokens":20}`, strings.Replace(imageResponse, item, "", 1), types.RelayFormatOpenAIResponses, 1, true},
			{"tool_search_stream", "/v1/responses", `{"model":"gpt-4o","input":"hello","stream":true,"tools":[{"type":"web_search"}],"max_output_tokens":20}`, "data: " + `{"type":"response.output_item.done","item":{"type":"web_search_call","id":"ws_1","status":"completed"}}` + "\n\ndata: " + `{"type":"response.completed","response":` + strings.Replace(imageResponse, item, `{"type":"web_search_call","id":"ws_1","status":"completed"}`, 1) + "}\n\n", types.RelayFormatOpenAIResponses, 1, true},
			{"tool_search_used", "/v1/responses", `{"model":"gpt-4o","input":"hello","tools":[{"type":"web_search"}],"max_output_tokens":20}`, strings.Replace(imageResponse, item, `{"type":"web_search_call","id":"ws_1","status":"completed"}`, 1), types.RelayFormatOpenAIResponses, 1, true},
			{"tool_image", "/v1/responses", imageBody + "}", imageResponse, types.RelayFormatOpenAIResponses, 1, true},
			{"tool_image_tokens", "/v1/responses", imageBody + "}", strings.Replace(imageResponse, `"output_tokens":2`, `"output_tokens":3,"output_tokens_details":{"image_tokens":1}`, 1), types.RelayFormatOpenAIResponses, 1, true},
			{"tool_image_empty", "/v1/responses", imageBody + "}", strings.Replace(imageResponse, item, "", 1), types.RelayFormatOpenAIResponses, 1, true},
			{"tool_image_over", "/v1/responses", imageBody + "}", strings.Replace(imageResponse, item, item+`,{"type":"image_generation_call","id":"ig-2","result":"Ag==","status":"completed"}`, 1), types.RelayFormatOpenAIResponses, 1, false},
			{"tool_image_missing_usage", "/v1/responses", imageBody + "}", strings.Replace(imageResponse, ","+usage, "", 1), types.RelayFormatOpenAIResponses, 1, false},
			{"tool_image_meterless_interrupted", "/v1/responses", imageBody + `,"stream":true}`, "data: " + `{"type":"response.output_item.done","output_index":0,"item":` + item + "}\n\n", types.RelayFormatOpenAIResponses, 1, true},
			{"tool_image_stream", "/v1/responses", imageBody + `,"stream":true,"max_tool_calls":2}`, "data: " + `{"type":"response.output_item.done","output_index":0,"item":` + item + "}\n\ndata: " + `{"type":"response.completed","response":` + imageResponse + "}\n\n", types.RelayFormatOpenAIResponses, 1, true},
			{"responses", "/v1/responses", `{"model":"gpt-4o","input":"hello","max_output_tokens":20}`, `{"id":"resp-1","object":"response","status":"completed","model":"gpt-4o","output":[{"id":"msg-1","type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`, types.RelayFormatOpenAIResponses, 1, true},
			{"sub2api_responses", "/v1/responses", `{"model":"gpt-4o","input":"hello","max_output_tokens":20}`, `{"id":"resp-1","object":"response","status":"completed","model":"gpt-4o","output":[{"id":"msg-1","type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`, types.RelayFormatOpenAIResponses, constant.ChannelTypeSub2API, true},
			{"claude", "/v1/messages", `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":20}`, `{"id":"msg-1","type":"message","role":"assistant","model":"gpt-4o","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`, types.RelayFormatClaude, 14, true},
			{"missing_usage", "/v1/chat/completions", `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":20}`, `{"id":"chat-1","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`, types.RelayFormatOpenAI, 1, false},
			{"retry_429", "/v1/chat/completions", `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":20}`, `{"id":"chat-1","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`, types.RelayFormatOpenAI, 1, true},
			{"retry_limit", "/v1/chat/completions", `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":20}`, `{}`, types.RelayFormatOpenAI, 1, false},
			{"no_retry_500", "/v1/chat/completions", `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":20}`, `{}`, types.RelayFormatOpenAI, 1, false},
			{"responses_missing_usage", "/v1/responses", `{"model":"gpt-4o","input":"hello"}`, `{"id":"resp-1","object":"response","status":"completed","model":"gpt-4o","output":[{"type":"web_search_call","id":"search-1","status":"completed"}]}`, types.RelayFormatOpenAIResponses, 1, false},
			{"chat_stream", "/v1/chat/completions", `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":20,"stream":true}`, "data: {\"id\":\"chat-1\",\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"id\":\"chat-1\",\"model\":\"gpt-4o\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2,\"total_tokens\":12}}\n\ndata: [DONE]\n\n", types.RelayFormatOpenAI, 1, true},
			{"chat_stream_missing_usage", "/v1/chat/completions", `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":20,"stream":true}`, "data: {\"id\":\"chat-1\",\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", types.RelayFormatOpenAI, 1, false},
			{"responses_stream", "/v1/responses", `{"model":"gpt-4o","input":"hello","stream":true}`, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"OK\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-1\",\"model\":\"gpt-4o\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":2,\"total_tokens\":12}}}\n\n", types.RelayFormatOpenAIResponses, 1, true},
			{"responses_stream_interrupted", "/v1/responses", `{"model":"gpt-4o","input":"hello","stream":true}`, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"OK\"}\n\n", types.RelayFormatOpenAIResponses, 1, false},
			{"budget_output_default", "/v1/responses", `{"model":"gpt-4o","input":"hello"}`, `{"status":"completed","usage":{"input_tokens":10,"output_tokens":2248,"total_tokens":2258}}`, types.RelayFormatOpenAIResponses, 1, true},
			{"group_output_default", "/v1/responses", `{"model":"gpt-4o","input":"hello"}`, `{"status":"completed","usage":{"input_tokens":10,"output_tokens":1184,"total_tokens":1194}}`, types.RelayFormatOpenAIResponses, 1, true},
			{"group_output_explicit", "/v1/responses", `{"model":"gpt-4o","input":"hello","max_output_tokens":1024}`, `{"status":"completed","usage":{"input_tokens":10,"output_tokens":1184,"total_tokens":1194}}`, types.RelayFormatOpenAIResponses, 1, true},
			{"group_failed_without_meter", "/v1/responses", progressRequest, "data: " + `{"type":"response.failed","response":{"status":"failed"}}` + "\n\n", types.RelayFormatOpenAIResponses, 1, false},
			{"group_failed_buffered_without_meter", "/v1/responses", `{"model":"gpt-4o","input":"hello"}`, `{"status":"failed","error":{"type":"server_error"}}`, types.RelayFormatOpenAIResponses, 1, false},
			{"group_failed_buffered_with_meter", "/v1/responses", `{"model":"gpt-4o","input":"hello"}`, `{"status":"failed","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`, types.RelayFormatOpenAIResponses, 1, true},
			{"group_failed_with_usage", "/v1/responses", `{"model":"gpt-4o","input":"hello","stream":true}`, "data: " + `{"type":"response.failed","response":{"status":"failed","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}` + "\n\n", types.RelayFormatOpenAIResponses, 1, true},
			// 断流依然是执行失败。用同一套真钱包校验已实报部分、冲突、缺缓存和晚到终帧。
			{"group_failed_progress_interrupted", "/v1/responses", progressRequest, meteredProgress + meteredProgress, types.RelayFormatOpenAIResponses, 1, true},
			{"group_failed_progress_no_cache_interrupted", "/v1/responses", progressRequest, strings.Replace(meteredProgress, `,"input_tokens_details":{"cached_tokens":0}`, "", 1), types.RelayFormatOpenAIResponses, 1, false},
			{"group_failed_progress_conflict_interrupted", "/v1/responses", progressRequest, meteredProgress + strings.Replace(meteredProgress, "resp-metered", "resp-other", 1), types.RelayFormatOpenAIResponses, 1, false},
			{"group_failed_progress_regression_interrupted", "/v1/responses", progressRequest, meteredProgress + strings.NewReplacer(`"output_tokens":2`, `"output_tokens":1`, `"total_tokens":12`, `"total_tokens":11`).Replace(meteredProgress), types.RelayFormatOpenAIResponses, 1, false},
			{"group_failed_progress_final", "/v1/responses", progressRequest, meteredProgress + "data: " + `{"type":"response.failed","response":{"id":"resp-metered","status":"failed","usage":{"input_tokens":10,"output_tokens":3,"total_tokens":13}}}` + "\n\n", types.RelayFormatOpenAIResponses, 1, true},
			{"group_failed_progress_partial_final", "/v1/responses", progressRequest, meteredProgress + "data: " + `{"type":"response.failed","response":{"id":"resp-metered","status":"failed","usage":{"input_tokens":10}}}` + "\n\n", types.RelayFormatOpenAIResponses, 1, false},
			{"group_failed_partial_usage", "/v1/responses", `{"model":"gpt-4o","input":"hello","stream":true}`, "data: " + `{"type":"response.failed","response":{"status":"failed","usage":{"input_tokens":10}}}` + "\n\n", types.RelayFormatOpenAIResponses, 1, false},
			{"responses_stream_estimated", "/v1/responses", `{"model":"gpt-4o","input":"hello","stream":true}`, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"OK\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-1\",\"model\":\"gpt-4o\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":0,\"total_tokens\":10}}}\n\n", types.RelayFormatOpenAIResponses, 1, false},
			{"claude_stream", "/v1/messages", `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":20,"stream":true}`, "data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg-1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"gpt-4o\",\"content\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\ndata: {\"type\":\"message_stop\"}\n\n", types.RelayFormatClaude, 14, true},
		} {
			t.Run(fmt.Sprintf("%s/guarded_%t", scenario.name, priced), func(t *testing.T) {
				groupCase := strings.HasPrefix(scenario.name, "group_output_")
				if strings.HasPrefix(scenario.name, "chat_image_") && !priced {
					t.Skip("image capability is scoped to priced retail routes")
				}
				groupFailed := strings.HasPrefix(scenario.name, "group_failed_")
				if (groupCase || groupFailed || scenario.name == "magpie_claude_history" || scenario.name == "budget_output_default") && !priced {
					t.Skip("group pricing requires a tariff")
				}
				// 明确的零输出保留原始计数；未启用零售报价的旧路径仍沿用原测试预期。
				if priced && scenario.name == "responses_stream_estimated" {
					scenario.charged = true
				}
				imageTool := strings.HasPrefix(scenario.name, "tool_image")
				if strings.HasPrefix(scenario.name, "tool_search_") && !priced {
					t.Skip("search fee requires published retail tariff")
				}
				if (scenario.format == types.RelayFormatOpenAIImage || imageTool) && !priced {
					t.Skip("image calls require a published price contract")
				}
				i18n.Init()
				user, token := setupResponsesWSRequestTest(t)
				oldBatch, oldLogs, oldCount := common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken
				common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken = false, true, false
				t.Cleanup(func() {
					common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken = oldBatch, oldLogs, oldCount
				})
				oldModels := ratio_setting.ModelRatio2JSONString()
				t.Cleanup(func() { _ = ratio_setting.UpdateModelRatioByJSONString(oldModels) })
				require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
				oldGroups := ratio_setting.GroupRatio2JSONString()
				t.Cleanup(func() { _ = ratio_setting.UpdateGroupRatioByJSONString(oldGroups) })
				require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"retail":1}`))
				require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.GPTHostingBinding{}, &model.RetailCharge{}, &model.RetailAttempt{}, &model.RetailPriceState{}, &model.RetailPriceVersion{}, &model.RetailKeyPricePolicy{}, &model.RetailPriceBudget{}))
				require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
				require.NoError(t, model.DB.Model(user).Update("quota", 100000).Error)
				require.NoError(t, model.DB.Model(token).Updates(map[string]any{"remain_quota": 100000, "service_mode": "retail"}).Error)
				wantHits, wantStatus, wantChargeState := int32(1), 200, "settled"
				switch scenario.name {
				case "retry_429":
					wantHits = 2
				case "retry_limit":
					wantHits, wantStatus, wantChargeState = 2, 429, "refunded"
				case "no_retry_500", "tool_search_claude_refund":
					wantStatus, wantChargeState = 500, "refunded"
				}
				unmetered := scenario.name == "responses_stream_interrupted" || scenario.name == "group_failed_without_meter" || scenario.name == "group_failed_buffered_without_meter"
				if priced {
					if !scenario.charged && wantStatus == 200 && !unmetered {
						wantChargeState = "reserved"
					}
					if scenario.name == "retry_429" || scenario.name == "retry_limit" {
						wantHits, wantStatus, wantChargeState = 1, 429, "refunded"
					}
				}
				// 外部别名统一用测试价表的 gpt-4o，刻意让它既能映射到视觉模型，也能映射到纯文本模型。
				imageModel := map[string]string{
					"chat_image_allowed":          "vision-canary",
					"chat_image_gemini":           "gemini-4-neon",
					"chat_image_unavailable":      "deepseek-v4-pro",
					"chat_image_managed_enabled":  "vision-managed",
					"chat_image_managed_disabled": "gemini-4-neon",
				}[scenario.name]
				if imageModel != "" {
					require.NoError(t, model.DB.AutoMigrate(&model.Model{}, &model.Option{}))
					mode := map[string]model.ChatImageMode{
						"chat_image_managed_enabled":  model.ChatImageEnabled,
						"chat_image_managed_disabled": model.ChatImageDisabled,
					}[scenario.name]
					if mode != "" {
						require.NoError(t, (&model.Model{ModelName: imageModel, ChatImageMode: mode, Status: 1}).Insert())
					}
				}
				imageField := "messages.7.content.1"
				if scenario.name == "chat_image_gemini" {
					// 与线上失败位置一致，确认第二条消息的图片也完整经过计费和转发。
					imageField = "messages.1.content.1"
				}
				var hits atomic.Int32
				var replayBody atomic.Value
				var publishDuringCall func() error
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hit := hits.Add(1)
					if imageModel != "" {
						body, err := io.ReadAll(r.Body)
						if err != nil || gjson.GetBytes(body, imageField+".image_url.url").Str != reference || gjson.GetBytes(body, "model").Str != imageModel {
							http.Error(w, "missing original Chat image", 400)
							return
						}
					}
					if scenario.name == "magpie_claude_history" {
						raw, err := io.ReadAll(r.Body)
						if err != nil || !strings.Contains(gjson.GetBytes(raw, "messages.1.content").String(), "orchid-42") || gjson.GetBytes(raw, "messages.1.role").Str != "assistant" || bytes.Contains(raw, []byte("magpie_reasoning")) {
							http.Error(w, "missing normalized summary", 400)
							return
						}
					}
					if strings.HasPrefix(scenario.name, "tool_search_claude_") {
						raw, err := io.ReadAll(r.Body)
						limit := max(int64(1), gjson.Get(scenario.body, "max_tool_calls").Int())
						if err != nil || r.URL.Path != "/v1/messages" || gjson.GetBytes(raw, "tools.0.type").Str != "web_search_20250305" || gjson.GetBytes(raw, "tools.0.max_uses").Int() != limit || gjson.GetBytes(raw, "max_tool_calls").Exists() {
							http.Error(w, "incorrect Claude search contract", 400)
							return
						}
					}
					if groupCase {
						raw, err := io.ReadAll(r.Body)
						cap := gjson.GetBytes(raw, "max_output_tokens")
						if err != nil || cap.Exists() != (scenario.name == "group_output_explicit") || cap.Exists() && cap.Int() != 1024 {
							http.Error(w, "wrong output limit", 400)
							return
						}
					}
					if strings.HasPrefix(scenario.name, "tool_search_compat_") || strings.HasPrefix(scenario.name, "tool_search_json_") {
						raw, err := io.ReadAll(r.Body)
						cap := gjson.GetBytes(raw, "max_tool_calls")
						requestedCap := gjson.Get(scenario.body, "max_tool_calls")
						if err != nil || gjson.GetBytes(raw, "tools.0.type").Str != "web_search" || cap.Raw != requestedCap.Raw {
							http.Error(w, "unexpected tool contract", 400)
							return
						}
					}
					if imageTool {
						raw, err := io.ReadAll(r.Body)
						if err != nil || gjson.GetBytes(raw, "input.0.content.0.image_url").String() != reference || gjson.GetBytes(raw, "tool_choice.type").String() != "image_generation" {
							http.Error(w, "reference image or forced tool lost", 500)
							return
						}
						limit := int64(1)
						if scenario.name == "tool_image_stream" {
							limit = 2
						}
						if gjson.GetBytes(raw, "max_tool_calls").Int() != limit {
							http.Error(w, "tool limit differs from reservation", 500)
							return
						}
					}
					if hit >= 2 && (scenario.name == "responses" || scenario.name == "responses_stream") {
						body, readErr := io.ReadAll(r.Body)
						if readErr != nil {
							http.Error(w, "test upstream could not read replay", 500)
							return
						}
						replayBody.Store(string(body))
						if scenario.name == "responses_stream" && gjson.GetBytes(body, `tools.#(type=="tool_search").execution`).Str == "client" {
							if r.Header.Get("x-openai-internal-codex-responses-lite") != "" {
								http.Error(w, "standard supplier received a Lite header", 400)
								return
							}
							serveRetailCodexToolFixture(w, body)
							return
						}
					}
					// Publish after dispatch but before returning usage: settlement must
					// retain the accepted rate while the next request sees the increase.
					if hit == 1 && publishDuringCall != nil {
						if err := publishDuringCall(); err != nil {
							http.Error(w, "test price publication failed", 500)
							return
						}
					}
					w.Header().Set("Content-Type", "application/json")
					if scenario.name == "retry_limit" || scenario.name == "retry_429" && hit == 1 {
						w.WriteHeader(429)
						_, _ = fmt.Fprint(w, `{"error":{"message":"rate limit","type":"rate_limit_error"}}`)
						return
					}
					if scenario.name == "no_retry_500" || scenario.name == "tool_search_claude_refund" {
						w.WriteHeader(500)
						_, _ = fmt.Fprint(w, `{"error":{"message":"upstream failed","type":"server_error"}}`)
						return
					}
					if strings.Contains(scenario.body, `"stream":true`) {
						w.Header().Set("Content-Type", "text/event-stream")
					}
					response := scenario.response
					if priced && hit >= 4 {
						// 模拟高速上游接受 store:true 却明确返回 store:false，且后续只处理完整 input。
						if scenario.name == "responses_stream" && (hit == 4 || hit == 5 || hit == 6) {
							// 有些 SSE 终包只有 usage；只有含完整输出的终包能登记为可回放。
							response = strings.Replace(response, `"usage":`, `"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}],"usage":`, 1)
						}
						response = strings.ReplaceAll(response, `"id":"resp-1"`, fmt.Sprintf(`"store":false,"id":"resp-local-%d"`, hit))
					}
					_, _ = fmt.Fprint(w, response)
				}))
				t.Cleanup(upstream.Close)
				channel := model.Channel{Name: "retail-upstream", Key: "test-upstream-key", Status: 1, Type: scenario.channelType, Group: "retail", Models: "gpt-4o", BaseURL: &upstream.URL, Priority: common.GetPointer(int64(10))}
				if imageModel != "" {
					channel.ModelMapping = common.GetPointer(fmt.Sprintf(`{"gpt-4o":%q}`, imageModel))
				}
				if scenario.name == "chat_image_allowed" || scenario.name == "chat_image_managed_disabled" {
					// 原渠道补充登记的私有别名继续有效，Gemini 则不做任何渠道配置。
					setting := channel.GetSetting()
					setting.RetailChatImageModels = []string{imageModel}
					channel.SetSetting(setting)
				}
				if strings.HasPrefix(scenario.name, "tool_search_compat_") {
					setting := channel.GetSetting()
					setting.RetailSearchStreamLimit = true
					channel.SetSetting(setting)
				}
				require.NoError(t, model.DB.Create(&channel).Error)
				require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Model: "gpt-4o", Group: "retail", Enabled: true, Priority: channel.Priority}).Error)
				backup := channel
				backup.Id, backup.Priority = 0, common.GetPointer(int64(0))
				if scenario.name == "chat_image_unavailable" {
					// 备用渠道允许同名模型，不应让主渠道继承图片许可。
					setting := backup.GetSetting()
					setting.RetailChatImageModels = []string{imageModel}
					backup.SetSetting(setting)
				}
				require.NoError(t, model.DB.Create(&backup).Error)
				require.NoError(t, model.DB.Create(&model.Ability{ChannelId: backup.Id, Model: "gpt-4o", Group: "retail", Enabled: true, Priority: backup.Priority}).Error)
				// 未登记渠道即使优先级更高也不能命中，覆盖普通选路和重试的白名单约束。
				private := channel
				private.Id, private.Priority, private.BaseURL = 0, common.GetPointer(int64(100)), common.GetPointer("http://127.0.0.1:1")
				require.NoError(t, model.DB.Create(&private).Error)
				require.NoError(t, model.DB.Create(&model.Ability{ChannelId: private.Id, Model: "gpt-4o", Group: "retail", Enabled: true, Priority: private.Priority}).Error)
				cfg := filepath.Join(t.TempDir(), "retail.json")
				require.NoError(t, os.WriteFile(cfg, []byte(fmt.Sprintf(`{"enabled":true,"group":"retail","supplies":[{"channel_id":%d,"kind":"reseller"},{"channel_id":%d,"kind":"subscription"}]}`, channel.Id, backup.Id)), 0600))
				t.Setenv("RETAIL_RELAY_CONFIG", cfg)
				if priced {
					raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
					require.NoError(t, err)
					var book retailprice.Book
					require.NoError(t, common.Unmarshal(raw, &book))
					now := time.Now().Unix()
					book.Models[0].VerifiedAt, book.Models[0].ValidUntil = now, now+86400
					book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
					if scenario.format == types.RelayFormatOpenAIImage {
						book.Models[0].Kind = "image"
					}
					book.Products[0].UserGroups = []string{user.Group}
					book.Products[0].Routes[0].ChannelID = channel.Id
					if imageModel != "" {
						book.Products[0].Routes[0].Models["gpt-4o"] = imageModel
					}
					second := book.Products[0].Routes[0]
					second.ChannelID = backup.Id
					book.Products[0].Routes = append(book.Products[0].Routes, second)
					_, err = model.PublishRetailPriceBook(0, book, nil, user.Id)
					require.NoError(t, err)
					cap := retailprice.Prices{Input: "100", Output: "100", CacheRead: "100", CacheWrite: "100", CacheWrite1h: "100"}
					if scenario.name == "chat" {
						cap.Input = "4" // Accepted input price is 3; the raised price is 5 CNY / 1M.
						publishDuringCall = func() error {
							book.Rates[0].Multiplier = "0.4"
							_, err := model.PublishRetailPriceBook(1, retailprice.Book{}, book.Rates, user.Id)
							return err
						}
					}
					policy := retailprice.KeyPolicy{ProductID: "standard", AcceptFloating: true, Caps: map[string]retailprice.Prices{"gpt-4o": cap}, MaxRequestCNY: "1", DailyBudgetCNY: "1"}
					if groupCase || groupFailed {
						policy = retailprice.KeyPolicy{ProductID: "standard", GroupCurrent: true}
					}
					require.NoError(t, model.PutRetailKeyPolicy(user.Id, token.Id, 0, policy))
				}
				engine := gin.New()
				engine.Use(middleware.BodyStorageCleanup())
				var acceptedRequests atomic.Int32
				engine.POST(scenario.path, middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
					requestID := "retail-http-" + scenario.name
					if index := acceptedRequests.Add(1); index > 1 {
						requestID = fmt.Sprintf("%s-%d", requestID, index)
					}
					c.Set(common.RequestIdKey, requestID)
					common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
					Relay(c, scenario.format)
				})
				req := httptest.NewRequest("POST", scenario.path, strings.NewReader(scenario.body))
				req.Header.Set("Authorization", "Bearer sk-"+token.Key)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept-Language", "zh-CN")
				recorder := httptest.NewRecorder()
				engine.ServeHTTP(recorder, req)
				if scenario.name == "chat_image_unavailable" || scenario.name == "chat_image_managed_disabled" {
					require.Equal(t, http.StatusBadRequest, recorder.Code)
					reply := gjson.Parse(recorder.Body.String()).Get("error")
					require.Equal(t, "unsupported_parameter", reply.Get("code").Str)
					require.Equal(t, imageField, reply.Get("param").Str)
					require.Contains(t, reply.Get("message").Str, "未开放图片输入")
					require.Zero(t, hits.Load())
					var reservations int64
					require.NoError(t, model.DB.Model(&model.RetailCharge{}).Count(&reservations).Error)
					require.Zero(t, reservations)
					return
				}
				require.Equal(t, wantStatus, recorder.Code, recorder.Body.String())
				require.Equal(t, wantHits, hits.Load())
				if scenario.name == "tool_search_claude_stream" {
					require.Contains(t, recorder.Body.String(), `"type":"web_search_call"`)
					require.Contains(t, recorder.Body.String(), `response.completed`)
				}
				if strings.HasPrefix(scenario.name, "tool_search_compat_") {
					var frames []gjson.Result
					for line := range strings.SplitSeq(recorder.Body.String(), "\n") {
						if data, ok := strings.CutPrefix(line, "data: "); ok && data != "[DONE]" {
							frames = append(frames, gjson.Parse(data))
						}
					}
					require.NotEmpty(t, frames)
					last := frames[len(frames)-1]
					if strings.HasSuffix(scenario.name, "_interrupted") {
						reason := "retail_search_usage_unverified"
						if scenario.name == "tool_search_compat_explicit_interrupted" {
							reason = "max_tool_calls"
						}
						require.Equal(t, "response.incomplete", last.Get("type").Str)
						require.Equal(t, "incomplete", last.Get("response.status").Str)
						require.Equal(t, reason, last.Get("response.incomplete_details.reason").Str)
						require.Equal(t, 1, strings.Count(recorder.Body.String(), "event: response.incomplete\n"))
						require.NotContains(t, recorder.Body.String(), "response.completed")
						require.NotContains(t, recorder.Body.String(), "ws_2")
						if strings.HasPrefix(scenario.response, searchCreated) {
							require.Equal(t, "resp-search", last.Get("response.id").Str)
							require.Greater(t, last.Get("sequence_number").Int(), int64(4))
						}
					} else {
						require.Equal(t, "response.completed", last.Get("type").Str)
					}
					if scenario.name == "tool_search_compat_three" || scenario.name == "tool_search_compat_unverified" {
						require.Contains(t, recorder.Body.String(), `"id":"ws_3"`)
						require.Contains(t, recorder.Body.String(), "search answer")
						require.NotContains(t, recorder.Body.String(), "response.incomplete")
					}
					if scenario.name == "tool_search_compat_used" {
						require.Len(t, frames, 5)
						require.Equal(t, "ws_1", frames[1].Get("item_id").Str)
						require.Equal(t, "keep", frames[1].Get("extension").Str)
						require.Equal(t, "ws_1", frames[2].Get("item_id").Str)
						require.Equal(t, "ws_1", frames[3].Get("item.id").Str)
						require.Equal(t, "ws_1", last.Get("response.output.0.id").Str)
					}
				}
				var charge model.RetailCharge
				require.NoError(t, model.DB.First(&charge, "id = ?", "retail-http-"+scenario.name).Error)
				require.Equal(t, wantChargeState, charge.Status)
				if scenario.name == "tool_search_compat_three" || scenario.name == "tool_search_json_three" {
					require.EqualValues(t, 1, gjson.Get(charge.PriceSnapshot, "search_limit").Int(), "只预留一次搜索")
				}
				if strings.HasPrefix(scenario.name, "tool_search_json_") {
					require.Equal(t, "completed", gjson.Get(recorder.Body.String(), "status").Str)
					require.Contains(t, recorder.Body.String(), `"id":"ws_3"`)
				}
				if scenario.charged && wantStatus == 200 {
					expected := 18
					if priced {
						expected = 21
					}
					switch scenario.name {
					case "tool_search_compat_sub2api_used", "tool_search_compat_used", "tool_search_compat_status_only", "tool_search_used", "tool_search_stream", "tool_search_claude_used", "tool_search_claude_stream":
						expected += 1500 // 每次 0.01 乘下单时本站销售倍率 0.30。
					case "tool_search_compat_multi":
						expected += 2 * 1500
					case "tool_search_compat_three", "tool_search_json_three":
						expected += 3 * 1500
					}
					if scenario.name == "budget_output_default" {
						// 旧预算 Key 的长回复应按 2248 个实际输出结算，不能按 4096 预留全扣。
						expected = 6759
					} else if groupCase {
						expected = 3567 // 10 输入、1184 输出，按冻结价 3/6 每百万 token。
					} else if priced && scenario.name == "responses_stream_estimated" {
						expected = 15 // 只结算上游报告的 10 输入，不把本地收到的文字算作输出。
					}
					if scenario.name == "group_failed_progress_final" {
						expected = 24
					} // 终帧报告 3 个输出，不能沿用进度帧的 2 个。
					if scenario.name == "tool_image_meterless_interrupted" {
						expected = 0 // 已交付一张图片，文本没有实报用量。
					}
					if imageTool && scenario.name != "tool_image_empty" {
						// 测试价每千张 150，倍率 0.3；单张 0.045 元，对应 22500 额度。
						expected += 22500
					}
					require.Equal(t, expected, charge.Actual, "10 输入和 2 输出按冻结测试售价只结算一次")
				} else {
					require.Zero(t, charge.Actual)
				}
				require.NoError(t, model.DB.First(user, user.Id).Error)
				if wantChargeState == "reserved" {
					require.Equal(t, 100000-charge.Reserved, user.Quota)
				} else {
					require.Equal(t, 100000-charge.Actual, user.Quota)
				}
				var attempts []model.RetailAttempt
				require.NoError(t, model.DB.Where("request_id = ?", charge.ID).Order("id").Find(&attempts).Error)
				require.Len(t, attempts, int(wantHits))
				attempt := attempts[len(attempts)-1]
				if wantHits == 2 {
					require.Equal(t, "failed", attempts[0].State)
					require.Equal(t, backup.Id, attempt.ChannelID, "限流只重试备用供货渠道")
				}
				if strings.HasSuffix(scenario.name, "interrupted") {
					require.Equal(t, "interrupted", attempt.State)
				} else if wantStatus != 200 || groupFailed {
					require.Equal(t, "failed", attempt.State)
				} else {
					require.Equal(t, "completed", attempt.State)
				}
				require.Equal(t, "unknown", attempt.CostState)
				if priced && unmetered {
					var entry model.Log
					require.NoError(t, model.LOG_DB.Where("request_id = ? AND type = ?", charge.ID, model.LogTypeConsume).First(&entry).Error)
					require.Equal(t, "failed_or_interrupted_without_measured_usage", gjson.Get(entry.Other, "retail_usage_basis").String())
					require.Zero(t, entry.Quota)
				}
				if strings.HasPrefix(scenario.name, "group_failed_progress_") {
					var entry model.Log
					require.NoError(t, model.LOG_DB.Where("request_id = ? AND type = ?", charge.ID, model.LogTypeConsume).First(&entry).Error)
					require.Equal(t, charge.Actual, entry.Quota)
					require.Equal(t, "retail-thread", entry.SessionId)
					require.Equal(t, scenario.name == "group_failed_progress_interrupted", gjson.Get(entry.Other, "retail_usage_basis").String() == "upstream_progress")
				}

				if scenario.name == "image" {
					for _, extra := range []string{`,"n":2`, `,"image":"https://example.com/input.png"`, `,"quality":"ultra"`, `,"stream":true`, `,"model":"other"`} {
						bad := httptest.NewRequest("POST", scenario.path, strings.NewReader(strings.TrimSuffix(scenario.body, "}")+extra+"}"))
						bad.Header.Set("Authorization", "Bearer sk-"+token.Key)
						bad.Header.Set("Content-Type", "application/json")
						w := httptest.NewRecorder()
						engine.ServeHTTP(w, bad)
						require.GreaterOrEqual(t, w.Code, 400, w.Body.String())
						require.Equal(t, wantHits, hits.Load(), "invalid image input must not reach upstream")
					}
				}
				// 状态化上下文必须在接触上游前拒绝，不增加尝试或账单。
				req = httptest.NewRequest("POST", scenario.path, strings.NewReader(strings.TrimSuffix(scenario.body, "}")+`,"previous_response_id":"other-account"}`))
				req.Header.Set("Authorization", "Bearer sk-"+token.Key)
				req.Header.Set("Content-Type", "application/json")
				recorder = httptest.NewRecorder()
				engine.ServeHTTP(recorder, req)
				require.Equal(t, 400, recorder.Code)
				require.Equal(t, wantHits, hits.Load())
				if scenario.name == "responses" || scenario.name == "responses_stream" {
					require.Contains(t, recorder.Body.String(), "previous_response_not_found")
					// 只给服务端引用时无法核对归属，即使请求沿用同一 Key 也不能从共享账号取回历史。
					for _, extra := range []string{`"conversation":{"id":"conv_other"}`, `"input":[{"type":"item_reference","id":"item_other"}]`} {
						ref := httptest.NewRequest("POST", scenario.path, strings.NewReader(`{"model":"gpt-4o",`+extra+"}"))
						ref.Header = req.Header.Clone()
						w := httptest.NewRecorder()
						engine.ServeHTTP(w, ref)
						require.Equal(t, 400, w.Code, w.Body.String())
						require.Equal(t, wantHits, hits.Load())
					}

					// 第二轮同时带客户端保存的历史和含同名属性的函数定义；模拟上游必须收到原值。
					kind := "reasoning"
					if scenario.name == "responses_stream" {
						kind = "compaction"
					}
					replay := fmt.Sprintf(`{"model":"gpt-4o","max_output_tokens":20,"stream":%t,
						"input":[
							{"type":%q,"encrypted_content":"client-replay","summary":[]},
							{"type":"reasoning","id":"rs_empty","summary":[{"type":"summary_text","text":"Read the ticket."}]},
							{"type":"custom_tool_call","id":"ctc_1","namespace":"functions","call_id":"call_1","name":"ticket_tool","input":"ticket","status":"completed"},
							{"type":"custom_tool_call_output","call_id":"call_1","output":[{"type":"input_text","text":%q}]},
							{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"open_page","url":"https://example.com/"}},
							{"role":"user","content":[{"type":"input_text","text":"Repeat the ticket from the tool result."},{"type":"input_image","detail":"low","image_url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="}]}],
						"tools":[{"type":"namespace","name":"functions","tools":[{"type":"custom","name":"ticket_tool"}]},{"type":"function","name":"lookup","parameters":{"type":"object","properties":{"conversation":{"type":"string"}}}}]}`, scenario.name == "responses_stream", kind, uuid.NewString())
					// 同一请求重放两种旧事件。模拟供应商只应收到可计量的普通消息，本轮工具声明保持原样。
					history := `{"type":"additional_tools","role":"developer","tools":[{"type":"image_generation"}]},{"type":"image_generation_call","status":"completed","result":"PHN2Zy8+","revised_prompt":"square"},`
					wireReplay := strings.Replace(replay, `"input":[`, `"input":[`+history, 1)
					// Codex 用 null 或空串表示没有密文。下面逐项比对上游请求，验证摘要和工具历史仍完整。
					emptyCiphertext := `null`
					if scenario.name == "responses_stream" {
						emptyCiphertext = `""`
					}
					wireReplay = strings.Replace(wireReplay, `"id":"rs_empty"`, `"id":"rs_empty","encrypted_content":`+emptyCiphertext, 1)
					req = httptest.NewRequest("POST", scenario.path, strings.NewReader(wireReplay))
					req.Header.Set("Authorization", "Bearer sk-"+token.Key)
					req.Header.Set("Content-Type", "application/json")
					w := httptest.NewRecorder()
					engine.ServeHTTP(w, req)
					require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					require.EqualValues(t, 2, hits.Load())
					upstream := replayBody.Load().(string)
					require.JSONEq(t, gjson.Get(replay, "tools").Raw, gjson.Get(upstream, "tools").Raw)
					forwarded := gjson.Get(upstream, "input").Array()
					original := gjson.Get(replay, "input").Array()
					require.Len(t, forwarded, len(original)+2)
					require.Contains(t, forwarded[0].Get("content").Str, "image_generation")
					require.Contains(t, forwarded[1].Get("content").Str, "<svg/>")
					for i, item := range original {
						require.JSONEq(t, item.Raw, forwarded[i+2].Raw)
					}
					var follow model.RetailCharge
					require.NoError(t, model.DB.First(&follow, "id = ?", "retail-http-"+scenario.name+"-2").Error)
					require.Equal(t, "settled", follow.Status)
					require.Equal(t, charge.Actual, follow.Actual)
					if priced {
						// 同一 Key、同一获准渠道和凭据允许增量续聊，检查真实出站的引用及结算。
						refBody := fmt.Sprintf(`{"model":"gpt-4o","previous_response_id":"resp-1","input":"next","max_output_tokens":20,"stream":%t}`, scenario.name == "responses_stream")
						refReq := httptest.NewRequest("POST", scenario.path, strings.NewReader(refBody))
						refReq.Header = req.Header.Clone()
						w = httptest.NewRecorder()
						engine.ServeHTTP(w, refReq)
						require.Equal(t, 200, w.Code, w.Body.String())
						require.EqualValues(t, 3, hits.Load())
						require.Equal(t, "resp-1", gjson.Get(replayBody.Load().(string), "previous_response_id").String())

						// 历史搜索只作为上下文。未报价的文件搜索、未完成的动作及无报价媒体必须在触达上游前拒绝。
						for index, rejected := range []string{
							strings.Replace(replay, `"type":"custom","name":"ticket_tool"`, `"type":"file_search"`, 1),
							strings.Replace(replay, `"ws_1","status":"completed"`, `"ws_1","status":"in_progress"`, 1),
							strings.Replace(replay, `"type":"open_page"`, `"type":"unknown"`, 1),
							strings.Replace(replay, `"type":"input_text","text"`, `"type":"input_audio","audio"`, 1),
						} {
							bad := httptest.NewRequest(http.MethodPost, scenario.path, strings.NewReader(rejected))
							bad.Header = req.Header.Clone()
							denied := httptest.NewRecorder()
							engine.ServeHTTP(denied, bad)
							require.Equal(t, http.StatusBadRequest, denied.Code, denied.Body.String())
							require.Equal(t, "invalid_request_error", gjson.GetBytes(denied.Body.Bytes(), "error.type").Str)
							require.Equal(t, []string{"unsupported_parameter", "invalid_value", "invalid_value", "unsupported_parameter"}[index], gjson.GetBytes(denied.Body.Bytes(), "error.code").Str)
							require.NotEmpty(t, gjson.GetBytes(denied.Body.Bytes(), "error.param").Str)
							require.EqualValues(t, 3, hits.Load())
						}

						// 另一个 Key 即使属于同一用户名下，也不能查询本 Key 在共享账号里的历史。
						other := model.Token{UserId: user.Id, Key: common.GetUUID(), Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, ServiceMode: "retail"}
						require.NoError(t, model.DB.Create(&other).Error)
						foreign := httptest.NewRequest("POST", scenario.path, strings.NewReader(refBody))
						foreign.Header = refReq.Header.Clone()
						foreign.Header.Set("Authorization", "Bearer sk-"+other.Key)
						w = httptest.NewRecorder()
						engine.ServeHTTP(w, foreign)
						require.Equal(t, 400, w.Code, w.Body.String())
						require.Contains(t, w.Body.String(), "previous_response_not_found")
						require.EqualValues(t, 3, hits.Load())
						// 用真实 HTTP 入口发送附件，要求第二、第三轮出站均包含同一口令，且不再带远端 ID。
						ticket := uuid.NewString()
						submit := func(body, auth string) *httptest.ResponseRecorder {
							request := httptest.NewRequest(http.MethodPost, scenario.path, strings.NewReader(body))
							request.Header = refReq.Header.Clone()
							request.Header.Set("Authorization", auth)
							result := httptest.NewRecorder()
							engine.ServeHTTP(result, request)
							return result
						}
						auth := refReq.Header.Get("Authorization")
						fileBody := fmt.Sprintf(`{"model":"gpt-4o","store":true,"stream":%t,"max_output_tokens":20,"input":[{"role":"user","content":[{"type":"input_file","filename":"ticket.txt","file_data":"data:text/plain;base64,%s"}]}]}`, scenario.name == "responses_stream", base64.StdEncoding.EncodeToString([]byte(ticket)))
						w = submit(fileBody, auth)
						require.Equal(t, 200, w.Code, w.Body.String())
						require.Contains(t, replayBody.Load().(string), ticket)
						for _, id := range []string{"resp-local-4", "resp-local-5"} {
							next := strings.Replace(strings.Replace(refBody, "resp-1", id, 1), `"model"`, `"store":true,"model"`, 1)
							require.Equal(t, 400, submit(next, "Bearer sk-"+other.Key).Code)
							w = submit(next, auth)
							require.Equal(t, 200, w.Code, w.Body.String())
							require.Contains(t, replayBody.Load().(string), ticket)
							require.False(t, gjson.Get(replayBody.Load().(string), "previous_response_id").Exists())
						}
						w = submit(strings.Replace(fileBody, `"store":true`, `"store":false`, 1), auth)
						require.Equal(t, 200, w.Code, w.Body.String())
						require.Equal(t, 400, submit(strings.Replace(refBody, "resp-1", "resp-local-7", 1), auth).Code)
						if scenario.name == "responses_stream" {
							// 缺失 output 的上游终包不能产生可回放的本地 ID。
							w = submit(fileBody, auth)
							require.Equal(t, 200, w.Code, w.Body.String())
							require.Equal(t, 400, submit(strings.Replace(refBody, "resp-1", "resp-local-8", 1), auth).Code)
						}
						hitsBeforeRotation := hits.Load()
						// 渠道号不变但供货凭据已轮换，旧回复也不能发给更换后的账号。
						require.NoError(t, model.DB.Model(&channel).Update("key", "rotated-test-key").Error)
						rotated := httptest.NewRequest("POST", scenario.path, strings.NewReader(refBody))
						rotated.Header = refReq.Header.Clone()
						w = httptest.NewRecorder()
						engine.ServeHTTP(w, rotated)
						require.Equal(t, 400, w.Code, w.Body.String())
						require.Contains(t, w.Body.String(), "previous_response_not_found")
						require.Equal(t, hitsBeforeRotation, hits.Load())
					}
				}
				if priced && scenario.name == "chat" {
					// Exercise the public HTTP contract, including the selection stage
					// that runs before the relay handler reserves wallet money.
					for _, step := range []string{"cap", "accept_new_rate", "expired"} {
						if step == "accept_new_rate" {
							policy, revision, err := model.GetRetailKeyPolicy(user.Id, token.Id)
							require.NoError(t, err)
							cap := policy.Caps["gpt-4o"]
							cap.Input = "6"
							policy.Caps["gpt-4o"] = cap
							require.NoError(t, model.PutRetailKeyPolicy(user.Id, token.Id, revision, policy))
						}
						if step == "expired" {
							book, version, err := model.GetRetailPriceBook()
							require.NoError(t, err)
							book.Rates[0].VerifiedAt = time.Now().Add(-2 * time.Hour).Unix()
							book.Rates[0].ValidUntil = time.Now().Add(-time.Hour).Unix()
							_, err = model.PublishRetailPriceBook(version, retailprice.Book{}, book.Rates, user.Id)
							require.NoError(t, err)
						}
						req = httptest.NewRequest("POST", scenario.path, strings.NewReader(scenario.body))
						req.Header.Set("Authorization", "Bearer sk-"+token.Key)
						req.Header.Set("Content-Type", "application/json")
						recorder = httptest.NewRecorder()
						engine.ServeHTTP(recorder, req)
						wantQuota := 100000 - 21
						switch step {
						case "cap":
							require.Equal(t, 403, recorder.Code, recorder.Body.String())
							require.Contains(t, recorder.Body.String(), "retail_price_cap_exceeded")
							require.EqualValues(t, 1, hits.Load())
						case "accept_new_rate":
							require.Equal(t, 200, recorder.Code, recorder.Body.String())
							require.EqualValues(t, 2, hits.Load())
							wantQuota -= 35 // The second call uses 0.4 / (1 - 20%) instead of 0.24.
						case "expired":
							require.Equal(t, 403, recorder.Code, recorder.Body.String())
							require.Contains(t, recorder.Body.String(), "retail_price_expired")
							require.EqualValues(t, 2, hits.Load())
							wantQuota -= 35
						}
						require.NoError(t, model.DB.First(user, user.Id).Error)
						require.Equal(t, wantQuota, user.Quota, step)
					}
				}
				if priced && (scenario.name == "responses" || scenario.name == "responses_stream") {
					// Codex 回放的工具搜索、MCP 和子代理记录不属于可计量的标准条目，
					// 但也不能让整段历史被拒成 400。这里走真实 HTTP 入口，确认上游收到的是
					// 折叠后的普通消息，且私有载荷不会随请求外发。
					const codexSecret = "CODEX-PRIVATE-PAYLOAD"
					codexInput := `[{"role":"user","content":"go"},` +
						`{"type":"tool_search_call","call_id":"ts_1","status":"completed","arguments":{"query":"linear issues","token":"` + codexSecret + `"}},` +
						`{"type":"tool_search_output","call_id":"ts_1","status":"completed","tools":[],"output":"` + codexSecret + `"},` +
						`{"type":"mcp_call","id":"mcp_1","server_label":"linear","name":"list","arguments":"` + codexSecret + `","output":"` + codexSecret + `"},` +
						`{"type":"mcp_list_tools","id":"mcp_2","server_label":"linear","tools":[{"name":"` + codexSecret + `"}]},` +
						`{"type":"mcp_approval_request","id":"mcp_3","server_label":"linear","name":"write","approval_token":"` + codexSecret + `"},` +
						`{"type":"mcp_approval_response","approval_request_id":"mcp_3","approve":true,"approval_token":"` + codexSecret + `"},` +
						`{"type":"local_shell_call","call_id":"sh_1","status":"completed","action":{"type":"exec","command":["cat","` + codexSecret + `"]}},` +
						`{"type":"local_shell_call_output","call_id":"sh_1","output":"` + codexSecret + `"},` +
						`{"type":"agent_message","id":"am_1","content":[{"type":"input_text","text":"Child counted seven records."}],"internal_chat_message_metadata_passthrough":{"private":"` + codexSecret + `"}}]`
					codexBefore := hits.Load()
					codexReq := httptest.NewRequest("POST", scenario.path, strings.NewReader(`{"model":"gpt-4o","max_output_tokens":20,"stream":`+strconv.FormatBool(scenario.name == "responses_stream")+`,"input":`+codexInput+`}`))
					codexReq.Header.Set("Authorization", "Bearer sk-"+token.Key)
					codexReq.Header.Set("Content-Type", "application/json")
					codexRecorder := httptest.NewRecorder()
					engine.ServeHTTP(codexRecorder, codexReq)
					require.Equal(t, http.StatusOK, codexRecorder.Code, codexRecorder.Body.String())
					require.EqualValues(t, codexBefore+1, hits.Load())
					upstreamBody := replayBody.Load().(string)
					sent := gjson.Get(upstreamBody, "input").Array()
					// 逐条核对顺序、角色与正文：私有条目各折成一条 assistant 消息，原文用户消息保持不变。
					require.Len(t, sent, 10)
					require.Equal(t, "user", sent[0].Get("role").Str)
					require.Equal(t, "go", sent[0].Get("content").Str)
					wantNotes := []string{
						"Earlier Codex tool_search_call record:\ntool_search_call for linear issues",
						"Earlier Codex tool_search_output record:\ntool_search_output",
						"Earlier Codex mcp_call record:\nmcp_call list",
						"Earlier Codex mcp_list_tools record:\nmcp_list_tools linear",
						"Earlier Codex mcp_approval_request record:\nmcp_approval_request write",
						"Earlier Codex mcp_approval_response record:\nmcp_approval_response approved by the user",
						"Earlier Codex local_shell_call record:\nlocal_shell_call",
						"Earlier Codex local_shell_call_output record:\nlocal_shell_call_output",
						"Earlier Codex agent_message record:\nChild counted seven records.",
					}
					for index, want := range wantNotes {
						item := sent[index+1]
						require.False(t, item.Get("type").Exists(), "上游收到契约外条目 input.%d %q", index+1, item.Get("type").Str)
						require.Equal(t, "assistant", item.Get("role").Str)
						require.Equal(t, want, item.Get("content").Str)
					}
					require.NotContains(t, upstreamBody, codexSecret)
				}

				if priced && scenario.name == "responses_stream" {
					// 新旧目录各走三次真实鉴权、选路、报价与 SSE：发现工具，调用该工具，回传结果。
					const declaration = `[{"type":"namespace","name":"functions","description":"","tools":[{"type":"custom","name":"apply_patch"}]},{"type":"tool_search","execution":"client","parameters":{"type":"object"}}]`
					const result = `{"type":"tool_search_output","id":"tso_1","call_id":"call_fixture","status":"completed","execution":"client","tools":[{"type":"namespace","name":"mcp__wire","description":"","tools":[{"type":"function","name":"lookup_record","parameters":{"type":"object"},"defer_loading":true}]}]}`
					for _, lite := range []bool{false, true} {
						input := `{"role":"user","content":"lookup record"}`
						prefix := `"tools":` + declaration + `,`
						if lite {
							input = `{"type":"additional_tools","id":"at_fixture","role":"developer","tools":` + declaration + `},` + input
							prefix = `"reasoning":{"context":"all_turns"},"parallel_tool_calls":false,`
						}
						for step, expected := range []string{"tool_search_call", "function_call", "message"} {
							request := httptest.NewRequest("POST", scenario.path, strings.NewReader(`{"model":"gpt-4o","store":false,"stream":true,`+prefix+`"input":[`+input+`]}`))
							request.Header = req.Header.Clone()
							if lite {
								request.Header.Set("x-openai-internal-codex-responses-lite", "true")
							}
							response := httptest.NewRecorder()
							engine.ServeHTTP(response, request)
							require.Equal(t, 200, response.Code, response.Body.String())
							require.Contains(t, response.Body.String(), "event: response.completed")
							var output gjson.Result
							for line := range strings.SplitSeq(response.Body.String(), "\n") {
								if data, ok := strings.CutPrefix(line, "data: "); ok && gjson.Get(data, "type").Str == "response.output_item.done" {
									output = gjson.Get(data, "item")
								}
							}
							require.Equal(t, expected, output.Get("type").Str, response.Body.String())
							sent := gjson.Parse(replayBody.Load().(string))
							require.JSONEq(t, declaration, sent.Get("tools").Raw)
							require.Equal(t, "user", sent.Get("input.0.role").Str)
							if lite {
								require.Equal(t, gjson.False, sent.Get("parallel_tool_calls").Type)
								require.Equal(t, "all_turns", sent.Get("reasoning.context").Str)
							}
							switch step {
							case 0:
								require.Equal(t, "call_fixture", output.Get("call_id").Str)
								input += "," + output.Raw + "," + result
							case 1:
								require.JSONEq(t, result, sent.Get("input.2").Raw)
								require.Equal(t, "mcp__wire", output.Get("namespace").Str)
								require.Equal(t, "lookup_record", output.Get("name").Str)
								input += "," + output.Raw + `,{"type":"function_call_output","call_id":"call_record","output":"record found"}`
							case 2:
								require.Equal(t, "call_record", sent.Get("input.4.call_id").Str)
								require.Equal(t, "WIRE_OK", output.Get("content.0.text").Str)
							}
						}
					}
					// 模拟 Magpie 从目录补入比零售价表更大的上限。客户端收到可识别的 400，余额与出站次数保持原样。
					badBody := strings.TrimSuffix(scenario.body, "}") + `,"max_output_tokens":128000}`
					bad := httptest.NewRequest(http.MethodPost, scenario.path, strings.NewReader(badBody))
					bad.Header = req.Header.Clone()
					denied := httptest.NewRecorder()
					require.NoError(t, model.DB.First(user, user.Id).Error)
					quotaBefore, hitsBefore := user.Quota, hits.Load()
					requestID := fmt.Sprintf("retail-http-%s-%d", scenario.name, acceptedRequests.Load()+1)
					engine.ServeHTTP(denied, bad)
					require.Equal(t, http.StatusBadRequest, denied.Code, denied.Body.String())
					require.Equal(t, "max_output_tokens", gjson.Get(denied.Body.String(), "error.param").Str)
					require.Contains(t, gjson.Get(denied.Body.String(), "error.message").Str, "4096")
					require.Equal(t, hitsBefore, hits.Load())
					var count int64
					require.NoError(t, model.DB.Model(&model.RetailCharge{}).Where("id = ?", requestID).Count(&count).Error)
					require.Zero(t, count)
					require.NoError(t, model.DB.Model(&model.RetailAttempt{}).Where("request_id = ?", requestID).Count(&count).Error)
					require.Zero(t, count)
					require.NoError(t, model.DB.First(user, user.Id).Error)
					require.Equal(t, quotaBefore, user.Quota)
				}
			})
		}
	}
}

// serveRetailCodexToolFixture 模拟原生 Responses 供应商。只根据客户端实际回传的工具定义和结果推进下一轮。
func serveRetailCodexToolFixture(w http.ResponseWriter, raw []byte) {
	input := gjson.GetBytes(raw, "input")
	call := `{"type":"tool_search_call","id":"ts_wire","status":"completed","execution":"client","call_id":"call_fixture","arguments":{"query":"fixture record","limit":1}}`
	if input.Get(`#(type=="function_call_output").call_id`).Str == "call_record" {
		call = `{"type":"message","id":"msg_wire","role":"assistant","status":"completed","content":[{"type":"output_text","text":"WIRE_OK"}]}`
	} else if discovery := input.Get(`#(type=="tool_search_output")`); discovery.Exists() {
		tool := discovery.Get("tools.0")
		if discovery.Get("call_id").Str != "call_fixture" || tool.Get("tools.0.name").Str == "" {
			http.Error(w, "missing discovered tool or call ID", http.StatusBadRequest)
			return
		}
		call = `{"type":"function_call","id":"fc_wire","status":"completed","call_id":"call_record","namespace":` + tool.Get("name").Raw + `,"name":` + tool.Get("tools.0.name").Raw + `,"arguments":"{}"}`
	}
	w.Header().Set("Content-Type", "text/event-stream")
	const response = `{"id":"resp_tool","model":"gpt-4o","object":"response",`
	for _, event := range []string{
		`{"type":"response.created","response":` + response + `"status":"in_progress","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":` + call + `}`,
		`{"type":"response.output_item.done","output_index":0,"item":` + call + `}`,
		`{"type":"response.completed","response":` + response + `"status":"completed","output":[` + call + `],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`,
	} {
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", gjson.Get(event, "type").Str, event)
	}
}

// TestRetailUsageAccountIsolation 在临时零售同库中用三个独立登录会话交替查询。
// 同一分组、同一模型、同一小时必须按登录账号隔离，管理员切回个人范围也不应看到经营字段。
func TestRetailUsageAccountIsolation(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousDB, previousLog := model.DB, model.LOG_DB
	mainType, logType := common.MainDatabaseType(), common.LogDatabaseType()
	master, redis, path, secret := common.IsMasterNode, common.RedisEnabled, common.SQLitePath, common.SessionSecret
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLog
		common.SetDatabaseTypes(mainType, logType)
		common.IsMasterNode, common.RedisEnabled, common.SQLitePath, common.SessionSecret = master, redis, path, secret
	})
	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "")
	t.Setenv("SITE_MODE", "retail")
	common.IsMasterNode, common.RedisEnabled, common.SessionSecret = true, false, uuid.NewString()
	common.SQLitePath = filepath.Join(t.TempDir(), "accounts.db") + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_txlock=immediate"
	require.NoError(t, model.InitDB())
	require.NoError(t, model.InitLogDB())
	t.Cleanup(func() { require.NoError(t, model.CloseDB()) })

	engine := gin.New()
	engine.GET("/api/retail/usage-costs", middleware.UserAuth(), middleware.DisableCache(), RetailSelfUsageCosts)
	engine.GET("/api/retail/admin/usage-costs", middleware.AdminAuth(), middleware.DisableCache(), RetailUsageCosts)
	const personal = "/api/retail/usage-costs?range=all"
	const business = "/api/retail/admin/usage-costs?range=all"
	customers := []model.User{
		{Username: "cost-alice", Role: common.RoleCommonUser},
		{Username: "cost-bob", Role: common.RoleCommonUser},
		{Username: "cost-admin", Role: common.RoleAdminUser},
	}
	var sessions []string
	hour := time.Now().Unix()/3600 - 2
	amounts := []string{"1.11", "2.22", "3.33"}
	for index := range customers {
		user := &customers[index]
		user.AffCode, user.Group, user.Status, user.AuthVersion = fmt.Sprintf("cu%d", index), "default", common.UserStatusEnabled, 1
		require.NoError(t, model.DB.Create(user).Error)
		require.NoError(t, model.PublishUserAuthCache(user.Id))
		login, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "usage-test")
		require.NoError(t, err)
		sessions = append(sessions, login.AccessToken)
		// 每笔都有可核实的采购凭据，避免把原本就没有利润数据误判为隔离成功。
		attempt := model.RetailAttempt{ID: index + 1, RequestID: uuid.NewString(), ChannelID: 1, CostState: "confirmed"}
		require.NoError(t, model.DB.Create(&attempt).Error)
		require.NoError(t, model.DB.Create(&model.RetailCost{
			AttemptID: attempt.ID, ChannelID: 1, Reference: attempt.RequestID, Currency: "CNY", Kind: "attempt", AmountMinor: 10,
		}).Error)
		require.NoError(t, model.DB.Create(&model.Log{
			RequestId: attempt.RequestID,
			UserId:    user.Id, Username: user.Username, CreatedAt: hour*3600 + 5, Type: model.LogTypeConsume, ModelName: "shared",
			Other: fmt.Sprintf(`{"retail_product":"same","retail_billing_status":"settled","retail_actual_cny":"%s","retail_charge_breakdown":{"context":100}}`, amounts[index]),
		}).Error)
	}
	// 等待真实任务发布完成标记，避免仅验证尚未预热的明细路径。先停止任务再关闭临时库。
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		model.WarmRetailUsageHistory(ctx)
	}()
	t.Cleanup(func() { cancel(); <-stopped })
	require.Eventually(t, func() bool {
		var count int64
		err := model.DB.Table("retail_user_usage_hours").Where("hour = ? AND user_id = 0", hour).Count(&count).Error
		return err == nil && count == 1
	}, 5*time.Second, 10*time.Millisecond)

	request := func(account int, url string, status int) gjson.Result {
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Authorization", "Bearer "+sessions[account])
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		require.Equal(t, status, response.Code)
		if status == http.StatusOK {
			require.True(t, gjson.GetBytes(response.Body.Bytes(), "success").Bool())
		}
		return gjson.GetBytes(response.Body.Bytes(), "data.rows")
	}
	all := request(2, business, http.StatusOK)
	require.Equal(t, "6.66", all.Get("0.sales").String())
	require.EqualValues(t, 3, all.Get("0.confirmed").Int())
	require.Equal(t, "0.3", all.Get("0.cost").String())
	require.Equal(t, "6.36", all.Get("0.profit").String())
	require.Equal(t, amounts[0], request(2, business+"&user=cost-alice", http.StatusOK).Get("0.sales").String())
	// 管理员指定账号后，客户账单走账号小计，切到经营数据仍能取回同一账号的采购凭据。
	selected := business + "&user=" + strconv.Itoa(customers[0].Id)
	charges := request(2, selected+"&charges_only=true", http.StatusOK)
	require.Len(t, charges.Array(), 1)
	require.Equal(t, amounts[0], charges.Get("0.sales").String())
	for _, field := range []string{"cost", "profit", "confirmed"} {
		require.False(t, charges.Get("0."+field).Exists())
	}
	metrics := request(2, selected, http.StatusOK)
	require.Equal(t, amounts[0], metrics.Get("0.sales").String())
	require.Equal(t, "0.1", metrics.Get("0.cost").String())
	require.Equal(t, "1.01", metrics.Get("0.profit").String())
	request(2, business+"&charges_only=true", http.StatusBadRequest)
	request(2, business+"&user=cost-alice&charges_only=true", http.StatusBadRequest)
	request(2, business+"&user=0&charges_only=true", http.StatusBadRequest)
	request(1, selected+"&charges_only=true", http.StatusForbidden)
	for _, account := range []int{0, 1, 2, 1, 0} {
		rows := request(account, personal, http.StatusOK)
		require.Len(t, rows.Array(), 1)
		require.Equal(t, amounts[account], rows.Get("0.sales").String())
		require.EqualValues(t, 1, rows.Get("0.requests").Int())
		for _, field := range []string{"cost", "profit", "confirmed"} {
			require.False(t, rows.Get("0."+field).Exists())
		}
	}
	for _, account := range []int{0, 1} {
		other := customers[1-account]
		request(account, business, http.StatusForbidden)
		request(account, personal+"&user="+other.Username, http.StatusBadRequest)
		request(account, personal+"&user_id="+strconv.Itoa(other.Id), http.StatusBadRequest)
		recent := request(account, "/api/retail/usage-costs?range=24h&model=shared&group=same", http.StatusOK)
		require.Equal(t, amounts[account], recent.Get("0.sales").String())
		require.False(t, recent.Get("0.profit").Exists())
	}
}

// TestRetailAccountingBoundary 验证账务和成本查询的权限、时间边界、同秒分页与退款约束。
func TestRetailAccountingBoundary(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	oldSecure, oldOrigins := common.SessionCookieSecure, common.SessionCookieTrustedURLs
	common.SessionCookieSecure, common.SessionCookieTrustedURLs = true, nil
	t.Cleanup(func() { common.SessionCookieSecure, common.SessionCookieTrustedURLs = oldSecure, oldOrigins })
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.RetailCharge{}, &model.RetailAttempt{}, &model.RetailCost{}))
	accessToken, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	engine := gin.New()
	root := engine.Group("/api/retail/admin", middleware.RootAuth())
	root.GET("/accounting", RetailAccounting)
	engine.GET("/api/retail/admin/usage-costs", middleware.AdminAuth(), RetailUsageCosts)
	engine.GET("/api/retail/usage-costs", middleware.UserAuth(), RetailSelfUsageCosts)
	root.POST("/charges/:id/refund", middleware.SessionCookieOriginGuard(), RefundRetailReservation)
	request := func(method, path, body, origin, bearer string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://portal.test"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	path := "/api/retail/admin/accounting"
	costPath := "/api/retail/admin/usage-costs"
	require.Equal(t, 401, request("GET", costPath+"?range=all", "", "", "").Code)
	require.Equal(t, 403, request("GET", costPath+"?range=all", "", "", accessToken).Code)
	require.Equal(t, 401, request("GET", path, "", "", "").Code)
	require.Equal(t, 403, request("GET", path, "", "", accessToken).Code)
	t.Setenv("SITE_MODE", "retail")
	require.NoError(t, model.DB.AutoMigrate(&model.RetailPriceState{}))
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	selfPath := "/api/retail/usage-costs?range=all"
	require.Equal(t, 401, request("GET", selfPath, "", "", "").Code)
	entry := model.Log{UserId: user.Id, Type: model.LogTypeConsume, CreatedAt: 100, ModelName: "mine",
		Other: `{"retail_product":"p","retail_billing_status":"settled","retail_actual_cny":"1.23","retail_charge_breakdown":{"context":10}}`}
	other := entry
	other.UserId, other.ModelName = user.Id+1, "separate"
	require.NoError(t, model.LOG_DB.Create(&entry).Error)
	require.NoError(t, model.LOG_DB.Create(&other).Error)
	for _, extra := range []string{"&user=other", "&user_id=2"} {
		require.Equal(t, 400, request("GET", selfPath+extra, "", "", accessToken).Code)
	}
	personal := request("GET", selfPath, "", "", accessToken)
	require.Equal(t, 200, personal.Code, personal.Body.String())
	require.Contains(t, personal.Body.String(), `"model":"mine"`)
	for _, field := range []string{"separate", `"cost"`, `"profit"`, `"confirmed"`} {
		require.NotContains(t, personal.Body.String(), field)
	}
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	all := request("GET", costPath+"?range=all", "", "", accessToken)
	require.Contains(t, all.Body.String(), `"model":"separate"`)
	require.Contains(t, all.Body.String(), `"confirmed"`)
	require.NotContains(t, request("GET", selfPath, "", "", accessToken).Body.String(), `"confirmed"`)
	require.NoError(t, model.LOG_DB.Delete(&entry).Error)
	require.NoError(t, model.LOG_DB.Delete(&other).Error)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	for _, query := range []string{"", "?range=other", "?range=custom&start=10&end=10", "?range=custom&start=-1&end=10"} {
		require.Equal(t, 400, request("GET", costPath+query, "", "", accessToken).Code)
	}
	for _, period := range []string{"1h", "6h", "24h", "7d", "all", "custom&start=1&end=10"} {
		result := request("GET", costPath+"?range="+period, "", "", accessToken)
		require.Contains(t, result.Body.String(), `"rows":[]`, result.Body.String())
	}
	created := time.Now().Unix() - 100
	for index := range 105 {
		require.NoError(t, model.DB.Create(&model.RetailCharge{ID: fmt.Sprintf("page-%03d", index), UserID: user.Id, Status: "settled", CreatedAt: created}).Error)
	}
	var first, second struct {
		Success bool
		Data    struct {
			Charges []model.RetailCharge
			Next    struct {
				Before int64  `json:"charge_before"`
				ID     string `json:"charge_id"`
			}
		}
	}
	w := request("GET", path, "", "", accessToken)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &first))
	require.True(t, first.Success)
	require.Len(t, first.Data.Charges, 100)
	w = request("GET", fmt.Sprintf("%s?charge_before=%d&charge_id=%s", path, first.Data.Next.Before, first.Data.Next.ID), "", "", accessToken)
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &second))
	require.Len(t, second.Data.Charges, 5)
	require.Equal(t, "page-004", second.Data.Charges[0].ID)

	token := model.Token{UserId: user.Id, Key: "review-key", ServiceMode: "retail", RemainQuota: 1000, Status: 1}
	require.NoError(t, model.DB.Create(&token).Error)
	require.NoError(t, model.DB.Model(user).Update("quota", 1000).Error)
	require.NoError(t, model.ReserveRetailCharge("review-old", user.Id, token.Id, 100, "{}"))
	require.NoError(t, model.DB.Model(&model.RetailCharge{}).Where("id = ?", "review-old").Update("updated_at", time.Now().Unix()-90000).Error)
	refundPath := "/api/retail/admin/charges/review-old/refund"
	body := `{"expected_reserved":100,"reason":"已确认没有在途请求"}`
	require.Equal(t, 403, request("POST", refundPath, body, "https://foreign.test", accessToken).Code)
	w = request("POST", refundPath, strings.Replace(body, ":100", ":99", 1), "http://portal.test", accessToken)
	require.Contains(t, w.Body.String(), `"success":false`)
	w = request("POST", refundPath, body, "http://portal.test", accessToken)
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	w = request("POST", refundPath, body, "http://portal.test", accessToken)
	require.Contains(t, w.Body.String(), `"success":true`)
	require.NoError(t, model.DB.First(user, user.Id).Error)
	require.Equal(t, 1000, user.Quota, "重复审核不能重复退回余额")
}

// TestRetailSupplyOverview 验证供货视图复用路由资格、停售不冒充故障，并且不返回敏感渠道字段。
func TestRetailSupplyOverview(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.GPTHostingBinding{}))
	oldBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })
	groups := ratio_setting.GetGroupRatioCopy()
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"retail":1}`))
	t.Cleanup(func() { raw, _ := common.Marshal(groups); _ = ratio_setting.UpdateGroupRatioByJSONString(string(raw)) })
	for _, channel := range []model.Channel{
		{Id: 101, Name: "Owned", Type: 1, Status: 1, Group: "retail", Key: "secret-key", BaseURL: &[]string{"https://private-upstream.test"}[0]},
		{Id: 102, Name: "Disabled", Type: 14, Status: 2, Group: "retail", Key: "secret-key"},
		{Id: 103, Name: "Customer", Type: 1, Status: 1, Group: "retail,acct_private", Key: "secret-key"},
	} {
		require.NoError(t, model.DB.Create(&channel).Error)
	}
	path := filepath.Join(t.TempDir(), "retail.json")
	t.Setenv("RETAIL_RELAY_CONFIG", path)
	config := `{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"subscription"},{"channel_id":102,"kind":"reseller"},{"channel_id":103,"kind":"subscription"},{"channel_id":104,"kind":"reseller"}]}`
	require.NoError(t, os.WriteFile(path, []byte(config), 0600))
	token, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	r := gin.New()
	r.GET("/supplies", middleware.RootAuth(), RetailSupplies)
	request := func(auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/supplies", nil)
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	require.Equal(t, 401, request("").Code)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleCommonUser).Error)
	require.Equal(t, 403, request(token).Code)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	result := request(token)
	require.Equal(t, 200, result.Code)
	require.Contains(t, result.Body.String(), `"state":"ready"`)
	for _, status := range []string{"eligible", "disabled", "excluded", "missing"} {
		require.Contains(t, result.Body.String(), `"status":"`+status+`"`)
	}
	for _, private := range []string{"secret-key", "private-upstream", "acct_private"} {
		require.NotContains(t, result.Body.String(), private)
	}
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(config, `"enabled":true`, `"enabled":false`, 1)), 0600))
	result = request(token)
	require.Contains(t, result.Body.String(), `"state":"disabled"`)
	require.Contains(t, result.Body.String(), `"status":"not_evaluated"`)
	require.NotContains(t, result.Body.String(), `"status":"eligible"`)
	require.NoError(t, os.WriteFile(path, []byte(config), 0600))
	common.BatchUpdateEnabled = true
	require.Contains(t, request(token).Body.String(), `"state":"unsupported_runtime"`)
	require.NoError(t, os.WriteFile(path, []byte(`{`), 0600))
	require.Contains(t, request(token).Body.String(), `"success":false`)
}

// TestRetailAdminGroupMultiplier 检查分组列表只向中转站管理员返回同一版本的售价倍率，含仅定价来源。
func TestRetailAdminGroupMultiplier(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	t.Setenv("SITE_MODE", "retail")
	require.NoError(t, model.DB.AutoMigrate(&model.RetailPriceState{}))
	raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
	require.NoError(t, err)
	var book retailprice.Book
	require.NoError(t, common.Unmarshal(raw, &book))
	now := time.Now().Unix()
	book.Models[0].VerifiedAt, book.Models[0].ValidUntil = now, now+3600
	book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
	product := &book.Products[0]
	product.Public, product.BindingGroup, product.RateSourceChannelID = true, "retail", 222
	// 实际路线是 101，只有 222 的已核实倍率是本站定价来源。
	book.GroupBindings = []retailprice.GroupBinding{{LocalGroup: "retail", ChannelID: 222, UpstreamGroup: "sample"}}
	book.PublicRateSync = retailprice.PublicRateSync{Enabled: true, Snapshot: &retailprice.PublicRateSnapshot{Source: "https://aixingxing.pro/api/public/rates", UpdatedAt: now, FetchedAt: now, Groups: []retailprice.PublicRate{{Group: "sample", Multiplier: "0.45"}}}}
	payload, err := common.Marshal(book)
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.RetailPriceState{ID: 1, Version: 7, Payload: string(payload)}).Error)
	access, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	engine := gin.New()
	engine.GET("/api/retail/admin/pricing", middleware.RootAuth(), GetRetailPricingAdmin)
	read := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/retail/admin/pricing", nil)
		r.Header.Set("Authorization", "Bearer "+access)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	require.Equal(t, http.StatusForbidden, read().Code)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	response := read().Body.String()
	// 管理页与新报价统一使用三位小数；采购倍率仍保留原精度。
	require.Contains(t, response, `"sale_multipliers":{"standard":"0.563"}`)
	require.Contains(t, response, `"version":7`)
	t.Setenv("SITE_MODE", "hosting")
	host := read()
	require.Contains(t, host.Body.String(), `"success":true`)
	require.NotContains(t, host.Body.String(), "sale_multipliers")
}

// TestRetailCatalogPriceColumns verifies anonymous default-group pricing without publishing supplier details.
func TestRetailCatalogPriceColumns(t *testing.T) {
	user, _ := setupSecurityEnrollmentTest(t)
	// The isolated enrollment fixture bypasses InitDB. Initialize the dialect-specific metadata lock column
	// against this test database so Insert does not depend on an earlier suite having run first.
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	t.Setenv("SITE_MODE", "retail")
	require.NoError(t, model.DB.AutoMigrate(&model.Model{}, &model.Option{}, &model.Channel{}, &model.Ability{}, &model.GPTHostingBinding{}, &model.RetailPriceState{}, &model.RetailPriceVersion{}))
	channels := []model.Channel{
		{Id: 101, Name: "synthetic", Type: 1, Status: 1, Group: "retail", Models: "gpt-4o", Key: "test-only"},
		{Id: 102, Name: "synthetic fallback", Type: 1, Status: 1, Group: "retail", Models: "gpt-4o", Key: "test-only", ModelMapping: common.GetPointer(`{"gpt-4o":"gemini-4-neon"}`)},
	}
	for _, channel := range channels {
		require.NoError(t, model.DB.Create(&channel).Error)
		require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Model: "gpt-4o", Group: "retail", Enabled: true}).Error)
	}
	config := filepath.Join(t.TempDir(), "retail.json")
	require.NoError(t, os.WriteFile(config, []byte(`{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"},{"channel_id":102,"kind":"reseller"}]}`), 0600))
	t.Setenv("RETAIL_RELAY_CONFIG", config)
	raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
	require.NoError(t, err)
	var book retailprice.Book
	require.NoError(t, common.Unmarshal(raw, &book))
	now := time.Now().Unix()
	book.Models[0].VerifiedAt, book.Models[0].ValidUntil = now, now+86400
	book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
	book.Rates[0].Multiplier = "0.4"
	book.Products[0].Routes = append(book.Products[0].Routes, retailprice.Route{
		ChannelID: 102, RateID: book.Products[0].Routes[0].RateID, Models: map[string]string{"gpt-4o": "gemini-4-neon"},
	})
	private := book.Products[0]
	private.ID, private.Name, private.UserGroups = "vip-only", "VIP", []string{"vip"}
	book.Products = append(book.Products, private)
	other := book.Products[0]
	other.ID, other.Name = "second", "Claude"
	book.Products = append(book.Products, other)
	_, err = model.PublishRetailPriceBook(0, book, nil, user.Id)
	require.NoError(t, err)

	// 排序只允许完整排列，过期版本不能覆盖已保存的顺序。
	saveOrder := func(version int64, ids []string) bool {
		body, marshalErr := common.Marshal(gin.H{"expected_version": version, "group_display_order": ids})
		require.NoError(t, marshalErr)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("id", user.Id)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/retail/admin/pricing/group-order", strings.NewReader(string(body)))
		PutRetailGroupOrder(c)
		return gjson.Get(rec.Body.String(), "success").Bool()
	}
	require.False(t, saveOrder(1, nil))
	require.False(t, saveOrder(1, []string{"second", "standard"}))
	require.False(t, saveOrder(1, []string{"second", "second", "standard"}))
	require.False(t, saveOrder(1, []string{"second", "unknown", "standard"}))
	require.True(t, saveOrder(1, []string{"second", "vip-only", "standard"}))
	require.False(t, saveOrder(1, []string{}))

	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/retail/public/catalog?group=vip", nil)
	GetPublicRetailCatalog(ctx)
	require.True(t, gjson.Get(w.Body.String(), "success").Bool(), w.Body.String())
	require.Equal(t, 0, ctx.GetInt("id"), "catalog access must not depend on a signed-in user")
	require.NotContains(t, w.Body.String(), "vip-only")
	require.Equal(t, "second", gjson.Get(w.Body.String(), "data.products.0.id").String())
	require.Equal(t, "standard", gjson.Get(w.Body.String(), "data.products.1.id").String())
	// 旧编辑器提交完整价表时没有排序字段，不能清空独立设置。
	version, err := model.PublishRetailPriceBook(2, book, nil, user.Id)
	require.NoError(t, err)
	saved, _, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	require.Equal(t, "second", saved.OrderedProducts()[0].ID)
	require.Equal(t, book.Products, saved.Products)
	require.True(t, saveOrder(version, []string{}))
	saved, _, err = model.GetRetailPriceBook()
	require.NoError(t, err)
	require.Equal(t, "standard", saved.OrderedProducts()[0].ID)
	// The catalog returns the same published tier in native currencies and exposes
	// the effective sale factor without leaking the underlying procurement multiplier.
	offer := gjson.Get(w.Body.String(), "data.products.0.models.0")
	require.Equal(t, "USD", offer.Get("base_price.currency").String())
	require.Equal(t, "10", offer.Get("base_price.tiers.0.prices.input").String())
	require.False(t, offer.Get("base_price.official").Bool(), "historical tariffs are not marked official without verification")
	require.Equal(t, "CNY", offer.Get("currency").String())
	require.Equal(t, "5", offer.Get("tiers.0.prices.input").String())
	require.Equal(t, "0.5", offer.Get("sale_factor").String())
	require.Equal(t, "supported", offer.Get("chat_image_input").Str)
	for _, private := range []string{"vip-only", "channel_id", "multiplier", "receipt_ratio", "supplier/standard", "margin_bps", "example.com", "test-only"} {
		require.NotContains(t, w.Body.String(), private)
	}
	// The admin projection must follow the same eligible channels as the public quote, even for aliases.
	require.NotContains(t, w.Body.String(), "gemini-4-neon")
	require.NotContains(t, w.Body.String(), "image_models")
	// Read the management view after each save to ensure no tariff republish is needed.
	capabilities := func() gjson.Result {
		response := httptest.NewRecorder()
		admin, _ := gin.CreateTestContext(response)
		admin.Request = httptest.NewRequest(http.MethodGet, "/api/models/capabilities", nil)
		GetModelCapabilities(admin)
		require.NotContains(t, response.Body.String(), "test-only")
		require.NotContains(t, response.Body.String(), "private.example")
		return gjson.Get(response.Body.String(), "data")
	}
	details := capabilities()
	require.True(t, details.Get(`image_models.#(=="gemini-4-neon")`).Exists())
	routes := details.Get("routes.gpt-4o")
	require.Len(t, routes.Array(), 6)
	require.Equal(t, "vip", routes.Get(`#(group_id=="vip-only").account_group`).Str)
	require.Equal(t, "gemini-4-neon", routes.Get("#(channel_id==102).upstream").String())
	require.Equal(t, "catalog", routes.Get("#(channel_id==102).source").String())
	require.True(t, routes.Get("#(channel_id==102).allowed").Bool())
	// 同一视觉型号经过自定义路径，广场只能报部分可用；查询参数不能伪装成合法出站协议。
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 102).Updates(map[string]any{"type": constant.ChannelTypeCustom, "base_url": "https://private.example/{model}:generateContent?next=/messages"}).Error)
	rejected := capabilities().Get("routes.gpt-4o.#(channel_id==102)")
	require.Equal(t, "protocol", rejected.Get("source").Str)
	require.False(t, rejected.Get("allowed").Bool())
	mixed := httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(mixed)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/retail/public/catalog", nil)
	GetPublicRetailCatalog(ctx)
	require.Equal(t, "partial", gjson.Get(mixed.Body.String(), "data.products.0.models.0.chat_image_input").Str)
	require.NotContains(t, mixed.Body.String(), "private.example")
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 102).Update("base_url", "https://private.example/{model}/chat/completions").Error)
	// One public name maps to two capabilities; each admin change must be reflected without a price publication.
	for _, tc := range []struct{ name, expected string }{{"gpt-4o", "partial"}, {"gemini-4-neon", "unsupported"}} {
		require.NoError(t, (&model.Model{ModelName: tc.name, ChatImageMode: model.ChatImageDisabled, Status: 1}).Insert())
		changed := httptest.NewRecorder()
		ctx, _ = gin.CreateTestContext(changed)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/retail/public/catalog", nil)
		GetPublicRetailCatalog(ctx)
		require.Equal(t, tc.expected, gjson.Get(changed.Body.String(), "data.products.0.models.0.chat_image_input").Str)
		saved := capabilities().Get("routes.gpt-4o")
		require.Equal(t, "manual", saved.Get("#(channel_id==101).source").String())
		require.False(t, saved.Get("#(channel_id==101).allowed").Bool())
		require.Equal(t, tc.expected == "partial", saved.Get("#(channel_id==102).allowed").Bool())
	}
	// 最后一条可用线路被禁用时，分组仍可展示，但不能留下之前可报价的模型。
	require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id IN ?", []int{101, 102}).Update("enabled", false).Error)
	empty := httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(empty)
	ctx.Set("id", user.Id)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/retail/public/catalog?group=vip", nil)
	GetPublicRetailCatalog(ctx)
	require.True(t, gjson.Get(empty.Body.String(), "success").Bool())
	require.Equal(t, book.Products[0].ID, gjson.Get(empty.Body.String(), "data.products.0.id").String())
	require.Equal(t, "[]", gjson.Get(empty.Body.String(), "data.products.0.models").Raw)
	inactive := capabilities()
	require.Positive(t, inactive.Get("metadata_ids.gemini-4-neon").Int())
	require.Len(t, inactive.Get("routes.gpt-4o").Array(), 6)
	for _, route := range inactive.Get("routes.gpt-4o").Array() {
		require.Equal(t, "inactive", route.Get("source").Str)
		require.False(t, route.Get("allowed").Bool())
	}
}

// TestRetailModelTokenLimits 验证限额保存实际影响报价边界，并保留价格和并发保护。
func TestRetailModelTokenLimits(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	t.Setenv("SITE_MODE", "retail")
	// 与正式 HTTPS 管理台使用相同的来源校验条件，避免本地开发模式跳过校验。
	previousSecure := common.SessionCookieSecure
	common.SessionCookieSecure = true
	t.Cleanup(func() { common.SessionCookieSecure = previousSecure })
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.Channel{}, &model.Ability{}, &model.GPTHostingBinding{}, &model.RetailPriceState{}, &model.RetailPriceVersion{}, &model.RetailKeyPricePolicy{}))
	config := filepath.Join(t.TempDir(), "retail.json")
	require.NoError(t, os.WriteFile(config, []byte(`{"enabled":true,"group":"default","supplies":[{"channel_id":101,"kind":"reseller"}]}`), 0600))
	t.Setenv("RETAIL_RELAY_CONFIG", config)
	channel := model.Channel{Id: 101, Name: "synthetic", Type: 1, Status: 1, Group: "default", Models: "gpt-4o", Key: "test-only"}
	require.NoError(t, model.DB.Create(&channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: 101, Model: "gpt-4o", Group: "default", Enabled: true}).Error)
	raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
	require.NoError(t, err)
	var book retailprice.Book
	require.NoError(t, common.Unmarshal(raw, &book))
	now := time.Now().Unix()
	book.Models[0].VerifiedAt, book.Models[0].ValidUntil = now, now+86400
	book.Models[0].PriceMode = "official"
	book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
	_, err = model.PublishRetailPriceBook(0, book, nil, user.Id)
	require.NoError(t, err)
	bound, limitsVersion, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	token := model.Token{UserId: user.Id, Key: strings.Repeat("k", 48), Name: "owner", ServiceMode: model.TokenServiceRetail, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, model.DB.Create(&token).Error)
	cap := retailprice.Prices{Input: "100", Output: "100", CacheRead: "100", CacheWrite: "100", CacheWrite1h: "100"}
	policy := retailprice.KeyPolicy{ProductID: "standard", AcceptFloating: true, Caps: map[string]retailprice.Prices{"gpt-4o": cap}, MaxRequestCNY: "10", DailyBudgetCNY: "10"}
	require.NoError(t, model.PutRetailKeyPolicy(user.Id, token.Id, 0, policy))
	quote, err := model.RetailQuote(user.Id, token.Id, "gpt-4o", 20, []int{101})
	require.NoError(t, err)
	access, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	engine := gin.New()
	admin := engine.Group("/api/retail/admin", middleware.RootAuth(), middleware.DisableCache())
	admin.GET("/model-token-limits", GetRetailModelTokenLimits)
	admin.PUT("/model-token-limits", middleware.SessionCookieOriginGuard(), PutRetailModelTokenLimits)
	request := func(method, path, origin string, body any) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := common.Marshal(body)
		require.NoError(t, err)
		r := httptest.NewRequest(method, "https://example.com"+path, bytes.NewReader(payload))
		r.Header.Set("Authorization", "Bearer "+access)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	const modelLimitsPath = "/api/retail/admin/model-token-limits"
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		w := request(method, modelLimitsPath, "https://example.com", nil)
		require.Equal(t, http.StatusForbidden, w.Code, "ordinary users cannot manage model limits")
	}
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	w := request(http.MethodGet, modelLimitsPath, "https://example.com", nil)
	data := gjson.Get(w.Body.String(), "data.models.0")
	require.Equal(t, "gpt-4o", data.Get("id").String())
	require.EqualValues(t, bound.Models[0].InputTokenLimit(), data.Get("default_input").Int())
	require.EqualValues(t, 0, data.Get("max_input").Int())

	edit := gin.H{"model": "gpt-4o", "expected_version": limitsVersion, "max_input": 500, "max_output": 100}
	w = request(http.MethodPut, modelLimitsPath, "https://attacker.example", edit)
	require.Equal(t, http.StatusForbidden, w.Code)
	edit["max_input"] = bound.Models[0].InputTokenLimit() + 1
	w = request(http.MethodPut, modelLimitsPath, "https://example.com", edit)
	require.False(t, gjson.Get(w.Body.String(), "success").Bool(), w.Body.String())
	edit["max_input"] = 500
	w = request(http.MethodPut, modelLimitsPath, "https://example.com", edit)
	require.True(t, gjson.Get(w.Body.String(), "success").Bool(), w.Body.String())
	w = request(http.MethodPut, modelLimitsPath, "https://example.com", edit)
	require.False(t, gjson.Get(w.Body.String(), "success").Bool(), "stale model edits cannot replace newer limits")

	after, newVersion, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	require.Equal(t, limitsVersion+1, newVersion)
	expected := bound
	expected.Models = append([]retailprice.Model(nil), bound.Models...)
	expected.Models[0].MaxInput, expected.Models[0].MaxOutput = 500, 100
	require.Equal(t, expected, after, "saving limits must preserve price tiers, synchronization and routes")

	within, err := model.RetailQuoteWithInput(user.Id, token.Id, "gpt-4o", 100, 500, []int{101})
	require.NoError(t, err)
	require.Equal(t, quote.Sale, within.Sale)
	_, err = model.RetailQuoteWithInput(user.Id, token.Id, "gpt-4o", 100, 501, []int{101})
	require.ErrorIs(t, err, retailprice.ErrBudget)
	_, err = model.RetailQuoteWithInput(user.Id, token.Id, "gpt-4o", 101, 500, []int{101})
	var outputLimit *retailprice.OutputLimitError
	require.ErrorAs(t, err, &outputLimit)
	require.Equal(t, 100, outputLimit.MaxOutput)

	edit["expected_version"], edit["max_input"] = newVersion, 0
	w = request(http.MethodPut, modelLimitsPath, "https://example.com", edit)
	require.True(t, gjson.Get(w.Body.String(), "success").Bool(), w.Body.String())
	_, err = model.RetailQuoteWithInput(user.Id, token.Id, "gpt-4o", 100, 501, []int{101})
	require.NoError(t, err, "clearing the override restores the price-book input boundary")
}

// TestRetailModelListing 验证 root 和来源限制，以及零售 Key、模型详情和公开目录的即时一致性。
func TestRetailModelListing(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	// 独立运行时测试库跳过了 InitDB。初始化方言列名，否则查询能力表时 group 列为空，会误报上架失败。
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	t.Setenv("SITE_MODE", "retail")
	secure, cached := common.SessionCookieSecure, common.MemoryCacheEnabled
	common.SessionCookieSecure, common.MemoryCacheEnabled = true, false
	t.Cleanup(func() { common.SessionCookieSecure, common.MemoryCacheEnabled = secure, cached })
	require.NoError(t, model.DB.AutoMigrate(&model.Model{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.GPTHostingBinding{}, &model.RetailPriceState{}, &model.RetailPriceVersion{}, &model.RetailKeyPricePolicy{}))
	config := filepath.Join(t.TempDir(), "retail.json")
	require.NoError(t, os.WriteFile(config, []byte(`{"enabled":true,"group":"default","supplies":[{"channel_id":101,"kind":"reseller"}]}`), 0600))
	t.Setenv("RETAIL_RELAY_CONFIG", config)
	require.NoError(t, model.DB.Create(&model.Channel{Id: 101, Name: "synthetic", Type: 1, Status: 1, Group: "default", Models: "gpt-4o", Key: "test-only"}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: 101, Model: "gpt-4o", Group: "default", Enabled: true}).Error)
	raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
	require.NoError(t, err)
	var book retailprice.Book
	require.NoError(t, common.Unmarshal(raw, &book))
	now := time.Now().Unix()
	book.Models[0].VerifiedAt, book.Models[0].ValidUntil = now, now+86400
	book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
	book.Products[0].Public, book.Products[0].BindingGroup, book.Products[0].UserGroups = true, "standard", nil
	_, err = model.PublishRetailPriceBook(0, book, nil, user.Id)
	require.NoError(t, err)
	token := model.Token{UserId: user.Id, Key: strings.Repeat("k", 48), Name: "owner", ServiceMode: model.TokenServiceRetail, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, model.DB.Create(&token).Error)
	require.NoError(t, model.PutRetailKeyPolicy(user.Id, token.Id, 0, retailprice.KeyPolicy{ProductID: "standard", GroupCurrent: true}))
	access, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	engine := gin.New()
	const path = "/api/retail/admin/pricing/model-listing"
	engine.PUT(path, middleware.RootAuth(), middleware.SessionCookieOriginGuard(), PutRetailModelListing)
	const probePath = "/api/retail/admin/pricing/probe-concurrency"
	engine.PUT(probePath, middleware.RootAuth(), middleware.SessionCookieOriginGuard(), PutRetailProbeConcurrency)
	saveConcurrency := func(origin string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPut, "https://example.com"+probePath, strings.NewReader(`{"expected_version":3,"product_id":"standard","probe_concurrency":8}`))
		request.Header.Set("Authorization", "Bearer "+access)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Origin", origin)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		return response
	}
	update := func(origin string, withdrawn any, version int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := common.Marshal(gin.H{"expected_version": version, "product_id": "standard", "models": []string{"gpt-4o"}, "withdrawn": withdrawn})
		require.NoError(t, err)
		r := httptest.NewRequest(http.MethodPut, "https://example.com"+path, bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+access)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	const origin = "https://example.com"
	require.Equal(t, http.StatusForbidden, saveConcurrency(origin).Code)
	require.Equal(t, http.StatusForbidden, update(origin, true, 1).Code)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	require.Equal(t, http.StatusForbidden, update("https://other.example", true, 1).Code)
	require.False(t, gjson.Get(update(origin, nil, 1).Body.String(), "success").Bool())
	t.Run("standby cannot write before the old price-book writer exits", func(t *testing.T) {
		t.Setenv("RETAIL_SLOT", "green")
		master := common.IsMasterNode
		common.IsMasterNode = false
		t.Cleanup(func() { common.IsMasterNode = master })
		require.Equal(t, http.StatusServiceUnavailable, update(origin, true, 1).Code)
		saved, version, err := model.GetRetailPriceBook()
		require.NoError(t, err)
		require.EqualValues(t, 1, version)
		require.Empty(t, saved.Products[0].WithdrawnModels)
	})
	for i, withdrawn := range []bool{true, false} {
		resp := update(origin, withdrawn, i+1)
		require.True(t, gjson.Get(resp.Body.String(), "success").Bool(), resp.Body.String())
		for _, endpoint := range []string{"/v1/models", "/v1/models/gpt-4o", "/api/retail/public/catalog"} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, endpoint, nil)
			c.Set("retail_request", true)
			c.Set("id", user.Id)
			c.Set("token_id", token.Id)
			field := "data.0.id"
			switch endpoint {
			case "/v1/models":
				ListModels(c, constant.ChannelTypeOpenAI)
			case "/v1/models/gpt-4o":
				c.Params = gin.Params{{Key: "model", Value: "gpt-4o"}}
				RetrieveModel(c, constant.ChannelTypeOpenAI)
				field = "id"
				if withdrawn {
					require.Equal(t, "model_not_found", gjson.Get(w.Body.String(), "error.code").Str)
				}
			default:
				GetPublicRetailCatalog(c)
				field = "data.products.0.models.0.id"
			}
			require.Equal(t, !withdrawn, gjson.Get(w.Body.String(), field).Str == "gpt-4o", "%s: %s", endpoint, w.Body.String())
		}
	}
	require.Equal(t, http.StatusForbidden, saveConcurrency("https://other.example").Code)
	require.True(t, gjson.Get(saveConcurrency(origin).Body.String(), "success").Bool())
	require.False(t, gjson.Get(saveConcurrency(origin).Body.String(), "success").Bool())
	for _, authenticated := range []bool{false, true} {
		response := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(response)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		if authenticated {
			ctx.Set("id", user.Id)
			GetRetailCatalog(ctx)
		} else {
			GetPublicRetailCatalog(ctx)
		}
		limit := gjson.Get(response.Body.String(), "data.products.0.probe_concurrency")
		require.Equal(t, authenticated, limit.Exists(), response.Body.String())
		if authenticated {
			require.EqualValues(t, 8, limit.Int())
		}
	}
}

// TestRetailPricingManagement uses real login sessions to exercise root access, ownership, CSRF and version conflicts.
func TestRetailPricingManagement(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	t.Setenv("SITE_MODE", "retail")
	oldGroups := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { _ = ratio_setting.UpdateGroupRatioByJSONString(oldGroups) })
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"retail":1}`))
	oldSecure, oldBatch := common.SessionCookieSecure, common.BatchUpdateEnabled
	common.SessionCookieSecure, common.BatchUpdateEnabled = true, false
	t.Cleanup(func() { common.SessionCookieSecure, common.BatchUpdateEnabled = oldSecure, oldBatch })
	require.NoError(t, model.DB.AutoMigrate(&model.Model{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.GPTHostingBinding{}, &model.RetailPriceState{}, &model.RetailPriceVersion{}, &model.RetailKeyPricePolicy{}, &model.RetailPriceBudget{}, &model.RetailUpstreamKey{}))
	token := model.Token{UserId: user.Id, Key: strings.Repeat("k", 48), Name: "owner", ServiceMode: model.TokenServiceRetail, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, model.DB.Create(&token).Error)
	channel := model.Channel{Id: 101, Name: "synthetic", Type: 1, Status: 1, Group: "retail", Models: "gpt-4o", Key: "test-only"}
	require.NoError(t, model.DB.Create(&channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: 101, Model: "gpt-4o", Group: "retail", Enabled: true}).Error)
	config := filepath.Join(t.TempDir(), "retail.json")
	require.NoError(t, os.WriteFile(config, []byte(`{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`), 0600))
	t.Setenv("RETAIL_RELAY_CONFIG", config)
	raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
	require.NoError(t, err)
	var book retailprice.Book
	require.NoError(t, common.Unmarshal(raw, &book))
	now := time.Now().Unix()
	book.Models[0].VerifiedAt, book.Models[0].ValidUntil = now, now+86400
	book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
	access, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	engine := gin.New()
	admin := engine.Group("/api/retail/admin", middleware.RootAuth(), middleware.DisableCache())
	admin.GET("/pricing", GetRetailPricingAdmin)
	admin.GET("/pricing/public-rates", GetRetailPublicRates)
	admin.GET("/pricing/group-bindings", GetRetailGroupBindings)
	admin.PUT("/pricing/site-rates", middleware.SessionCookieOriginGuard(), PutRetailSiteRates)
	admin.PUT("/pricing/group-bindings", middleware.SessionCookieOriginGuard(), PutRetailGroupBindings)
	admin.POST("/pricing/group-bindings/sync", middleware.SessionCookieOriginGuard(), SyncRetailGroupBindings)
	admin.PUT("/pricing", middleware.SessionCookieOriginGuard(), PutRetailPricingAdmin)
	admin.POST("/pricing/rates", middleware.SessionCookieOriginGuard(), ImportRetailRates)
	admin.POST("/pricing/preview", middleware.SessionCookieOriginGuard(), PreviewRetailPricing)
	admin.POST("/pricing/official-draft", middleware.SessionCookieOriginGuard(), GenerateRetailOfficialDraft)
	users := engine.Group("/api/retail", middleware.UserAuth(), middleware.DisableCache())
	studio := engine.Group("/api/retail/studio", middleware.UserAuth(), middleware.RetailStudioSession())
	studio.POST("/session", OpenRetailStudio)
	studio.POST("/chat/completions", middleware.RetailStudioRelay("/v1/chat/completions"), func(c *gin.Context) {
		c.JSON(200, gin.H{"token_id": c.GetInt("token_id"), "retail": c.GetBool("retail_request")})
	})
	engine.POST("/api/token/", middleware.UserAuth(), middleware.SessionCookieOriginGuard(), AddToken)
	users.GET("/catalog", GetRetailCatalog)
	users.GET("/keys/:id/pricing", GetRetailKeyPricing)
	users.PUT("/keys/:id/pricing", middleware.SessionCookieOriginGuard(), PutRetailKeyPricing)
	request := func(method, path, origin string, body any) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := common.Marshal(body)
		require.NoError(t, err)
		r := httptest.NewRequest(method, "https://example.com"+path, bytes.NewReader(payload))
		r.Header.Set("Authorization", "Bearer "+access)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	publish := gin.H{"expected_version": 0, "book": book}
	w := request("PUT", "/api/retail/admin/pricing", "https://example.com", publish)
	require.Equal(t, http.StatusForbidden, w.Code, "regular user cannot publish tariffs")
	w = request("GET", "/api/retail/admin/pricing/public-rates", "https://example.com", nil)
	require.Equal(t, http.StatusForbidden, w.Code, "public source preview is a root-only management feature")
	w = request("POST", "/api/retail/admin/pricing/official-draft", "https://example.com", gin.H{"expected_version": 0})
	require.Equal(t, http.StatusForbidden, w.Code, "official proposals are root-only")
	for _, action := range []struct{ method, path string }{{"GET", "/api/retail/admin/pricing/group-bindings"}, {"PUT", "/api/retail/admin/pricing/group-bindings"}, {"POST", "/api/retail/admin/pricing/group-bindings/sync"}} {
		w = request(action.method, action.path, "https://example.com", gin.H{})
		require.Equal(t, http.StatusForbidden, w.Code, "binding operations require root")
	}
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	emptyPublication := request("PUT", "/api/retail/admin/pricing", "https://example.com", gin.H{"expected_version": 0, "book": retailprice.Book{}})
	require.Contains(t, emptyPublication.Body.String(), `"success":false`, "empty setup must not be reported as a published catalog")
	w = request("PUT", "/api/retail/admin/pricing", "https://attacker.example", publish)
	require.Equal(t, http.StatusForbidden, w.Code)
	w = request("PUT", "/api/retail/admin/pricing", "https://example.com", publish)
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	w = request("PUT", "/api/retail/admin/pricing", "https://example.com", publish)
	require.Contains(t, w.Body.String(), `"success":false`, "stale editor cannot overwrite publication")
	book.Rates[0].Multiplier = "0.4"
	w = request("POST", "/api/retail/admin/pricing/rates", "https://example.com", gin.H{"expected_version": 1, "rates": book.Rates})
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	stored, version, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	require.Equal(t, int64(2), version)
	require.Equal(t, book.Models, stored.Models, "rate import cannot rewrite official catalog")
	// The public feed is independent of the price book, even when it uses the same group ID.
	oldTransport := retailPublicRatesClient.Transport
	t.Cleanup(func() { retailPublicRatesClient.Transport = oldTransport })
	retailPublicRatesClient.Transport = retailPublicRatesTestTransport(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, retailPublicRatesURL, r.URL.String())
		require.Empty(t, r.Header.Get("Authorization"))
		require.Empty(t, r.Header.Get("Cookie"))
		body := `{"success":true,"server":"https://aixingxing.pro","updated_at":"2026-01-01T00:00:00Z","quota_per_unit":1,"groups":[{"group":"supplier/standard","name":"Public only","rate":0.99000001}]}`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	w = request("GET", "/api/retail/admin/pricing/public-rates?url=https://attacker.example", "https://example.com", nil)
	require.Contains(t, w.Body.String(), `"multiplier":"0.99000001"`)
	require.NotContains(t, w.Body.String(), "verified_at")
	require.NotContains(t, w.Body.String(), "quota_per_unit")
	afterRead, afterVersion, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	require.Equal(t, version, afterVersion)
	require.Equal(t, stored, afterRead, "reading must not change rates, routes, wallet conversion or enabled state")
	keyPath := fmt.Sprintf("/api/retail/keys/%d/pricing", token.Id)
	w = request("GET", keyPath, "https://example.com", nil)
	require.Contains(t, w.Body.String(), `"success":true`)
	cap := retailprice.Prices{Input: "100", Output: "100", CacheRead: "100", CacheWrite: "100", CacheWrite1h: "100"}
	policy := retailprice.KeyPolicy{ProductID: "standard", AcceptFloating: true, Caps: map[string]retailprice.Prices{"gpt-4o": cap}, MaxRequestCNY: "10", DailyBudgetCNY: "10"}
	w = request("PUT", keyPath, "https://example.com", gin.H{"expected_revision": 0, "policy": policy})
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	w = request("PUT", keyPath, "https://attacker.example", gin.H{"expected_revision": 1, "policy": policy})
	require.Equal(t, http.StatusForbidden, w.Code)
	require.NoError(t, model.DB.Model(&token).Update("user_id", user.Id+1).Error)
	for _, method := range []string{"GET", "PUT"} {
		w = request(method, keyPath, "https://example.com", gin.H{"expected_revision": 1, "policy": policy})
		require.Contains(t, w.Body.String(), `"success":false`, "even root cannot edit another user's key through the self API")
	}
	// A browser session creates one accounting identity, but never a bearer key.
	for _, origin := range []string{"", "https://attacker.example", "null"} {
		w = request("POST", "/api/retail/studio/session", origin, gin.H{})
		require.Equal(t, 403, w.Code)
	}
	w = request("POST", "/api/retail/studio/session", "https://example.com", gin.H{"user_id": user.Id + 1})
	require.Contains(t, w.Body.String(), `"success":true`)
	require.NotContains(t, w.Body.String(), `"key":`)
	studioToken, err := model.RetailStudioToken(user.Id, false)
	require.NoError(t, err)
	_, err = model.ValidateUserToken(studioToken.Key)
	require.Error(t, err, "accounting identity cannot authenticate as a bearer credential")
	w = request("POST", "/api/retail/studio/session", "https://example.com", gin.H{})
	require.Contains(t, w.Body.String(), fmt.Sprintf(`"token_id":%d`, studioToken.Id))
	_, err = model.RetailStudioToken(user.Id+1, false)
	require.Error(t, err, "client-supplied owner cannot create another account's identity")
	w = request("POST", "/api/retail/studio/chat/completions", "https://example.com", gin.H{})
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"retail":true`)
	require.NoError(t, model.DB.Model(studioToken).Update("status", common.TokenStatusDisabled).Error)
	w = request("POST", "/api/retail/studio/session", "https://example.com", gin.H{})
	require.Contains(t, w.Body.String(), fmt.Sprintf(`"token_id":%d`, studioToken.Id), "setup must not replace disabled identities")
	w = request("POST", "/api/retail/studio/chat/completions", "https://example.com", gin.H{})
	require.Equal(t, 403, w.Code)
	stored.Enabled = false
	_, err = model.PublishRetailPriceBook(2, stored, nil, user.Id)
	require.NoError(t, err)
	w = request("GET", "/api/retail/catalog", "https://example.com", nil)
	require.Contains(t, w.Body.String(), `"enabled":false`)
	require.Contains(t, w.Body.String(), `"input":"5"`)
	for _, private := range []string{"channel_id", "multiplier", "receipt_ratio", "supplier/standard", "margin_bps"} {
		require.NotContains(t, w.Body.String(), private)
	}
	// Persist via the real management route, ignoring any browser-supplied price.
	require.NoError(t, model.DB.Model(&channel).Update("base_url", "https://aixingxing.pro").Error)
	retailPublicRatesClient.Transport = retailPublicRatesTestTransport(func(r *http.Request) (*http.Response, error) {
		require.Empty(t, r.Header.Get("Authorization"))
		body := fmt.Sprintf(`{"success":true,"server":"https://aixingxing.pro","updated_at":%q,"groups":[{"group":"Pro","name":"Pro","rate":0.24}]}`, time.Now().UTC().Format(time.RFC3339))
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	bindingInput := gin.H{"expected_version": 3, "enabled": true, "sale_policy": gin.H{"receipt_ratio": "1", "margin_bps": 2000, "fee_bps": 0, "buffer_bps": 0}, "bindings": []gin.H{{"local_group": "default", "channel_id": 101, "upstream_group": "Pro", "multiplier": "0.00001"}}}
	w = request("PUT", "/api/retail/admin/pricing/group-bindings", "https://attacker.example", bindingInput)
	require.Equal(t, 403, w.Code)
	w = request("PUT", "/api/retail/admin/pricing/group-bindings", "https://example.com", bindingInput)
	// 同步接口仅接受已发布映射；先验证拒绝新绑定，再用库存发布后的状态测试同步。
	require.Contains(t, w.Body.String(), `"success":false`)
	feed, err := fetchRetailPublicRates(t.Context())
	require.NoError(t, err)
	bindings := []retailprice.GroupBinding{{LocalGroup: "default", ChannelID: 101, UpstreamGroup: "Pro"}}
	bindingVersion, err := model.SaveRetailGroupBindings(t.Context(), 3, bindings, true, feed, user.Id)
	require.NoError(t, err)
	bindingInput["expected_version"] = bindingVersion
	w = request("PUT", "/api/retail/admin/pricing/group-bindings", "https://example.com", bindingInput)
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	w = request("GET", "/api/retail/admin/pricing/group-bindings", "https://example.com", nil)
	require.Contains(t, w.Body.String(), `"local_group":"default"`)
	require.Contains(t, w.Body.String(), `"multiplier":"0.24"`)
	require.Contains(t, w.Body.String(), `"sale_policy":{"receipt_ratio":"1","margin_bps":2000,"fee_bps":0,"buffer_bps":0}`)
	require.NotContains(t, w.Body.String(), "test-only")
	bound, _, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	require.False(t, bound.Enabled, "binding must not reopen disabled sales")
	// Exercise the actual quote path, then reject a changed destination before any I/O.
	bound.Enabled = true
	_, err = model.PublishRetailPriceBook(bindingVersion+1, bound, nil, user.Id)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&token).Update("user_id", user.Id).Error)
	quote, err := model.RetailQuote(user.Id, token.Id, "gpt-4o", 20, []int{101})
	require.NoError(t, err)
	require.Equal(t, "3", quote.Sale[0].Prices.Input, "bound 0.24 cost must replace the manual 0.4 cost")
	book.MarginBPS = 0 // An old catalog draft cannot preview a different margin from publication.
	w = request("POST", "/api/retail/admin/pricing/preview", "https://example.com", gin.H{"book": book})
	require.Contains(t, w.Body.String(), `"input":"3"`, "preview must use saved bindings even when the browser has an older manual draft")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	for _, endpoint := range []string{"https://another-supplier.example/v1/chat/completions", "http://aixingxing.pro/v1/chat/completions", "https://aixingxing.pro:8443/v1/chat/completions"} {
		r, err := http.NewRequest("POST", endpoint, strings.NewReader(`{"model":"gpt-4o"}`))
		require.NoError(t, err)
		info := &relaycommon.RelayInfo{RetailQuote: quote, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 101}}
		require.ErrorIs(t, service.GuardRetailUpstream(c, r, info), retailprice.ErrAccess)
	}
	retailPublicRatesClient.Transport = retailPublicRatesTestTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 403, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader("private upstream error")), Request: r}, nil
	})
	w = request("POST", "/api/retail/admin/pricing/group-bindings/sync", "https://example.com", gin.H{"expected_version": bindingVersion + 2})
	require.Contains(t, w.Body.String(), `"success":false`)
	require.NotContains(t, w.Body.String(), "private upstream error")
	bound, _, err = model.GetRetailPriceBook()
	require.NoError(t, err)
	require.NotEmpty(t, bound.PublicRateSync.LastError)
	// 旧版整合表单不能再经由同步入口新增供货。随后通过模型层验证库存写入的原子性。
	retailPublicRatesClient.Transport = retailPublicRatesTestTransport(func(r *http.Request) (*http.Response, error) {
		body := fmt.Sprintf(`{"success":true,"server":"https://aixingxing.pro","updated_at":%q,"groups":[{"group":"Pro","name":"Pro","rate":0.24}]}`, time.Now().UTC().Format(time.RFC3339))
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	_, currentVersion, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	integrated := gin.H{
		"expected_version": currentVersion, "enabled": true,
		"bindings":    []gin.H{{"local_group": "default", "channel_id": 101, "upstream_group": "Pro"}, {"local_group": "default", "channel_id": -1, "upstream_group": "Pro"}},
		"sale_policy": gin.H{"receipt_ratio": "1", "margin_bps": 2500, "fee_bps": 0, "buffer_bps": 0},
		"supplies":    []gin.H{{"id": -1, "site_id": 101, "name": "Pro dedicated", "key": "new-group-test-only-key", "models": "gpt-4o"}},
	}
	w = request("PUT", "/api/retail/admin/pricing/group-bindings", "https://attacker.example", integrated)
	require.Equal(t, http.StatusForbidden, w.Code)
	w = request("PUT", "/api/retail/admin/pricing/group-bindings", "https://example.com", integrated)
	require.Contains(t, w.Body.String(), `"success":false`)
	require.NotContains(t, w.Body.String(), "new-group-test-only-key")
	var draft struct {
		Bindings []retailprice.GroupBinding `json:"bindings"`
		Policy   retailprice.SalePolicy     `json:"sale_policy"`
		Supplies []model.RetailSupplyEdit   `json:"supplies"`
	}
	rawDraft, err := common.Marshal(integrated)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(rawDraft, &draft))
	_, err = model.SaveRetailSupplyConfiguration(t.Context(), currentVersion, draft.Bindings, true, feed, user.Id, &draft.Policy, draft.Supplies)
	require.NoError(t, err)
	w = request("GET", "/api/retail/admin/pricing/group-bindings", "https://example.com", nil)
	require.Contains(t, w.Body.String(), `"name":"Pro dedicated"`)
	require.Contains(t, w.Body.String(), `"has_key":true`)
	require.Contains(t, w.Body.String(), `"margin_bps":2500`)
	require.NotContains(t, w.Body.String(), "new-group-test-only-key")
	w = request("PUT", "/api/retail/admin/pricing/group-bindings", "https://example.com", integrated)
	require.Contains(t, w.Body.String(), `"success":false`, "retrying a committed draft must not create another channel")
	var createdCount int64
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "Pro dedicated").Count(&createdCount).Error)
	require.EqualValues(t, 1, createdCount)
	// Generating official prices is a proposal only: preserve the committed book,
	// economics, existing manual products and credentials until explicit publication.
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 101).Update("models", "gpt-6.1-sol,gpt-image-2.6-sunburst,unknown-alias").Error)
	// Production channel edits update routing abilities along with the configured model names.
	publishedChannel, err := model.GetChannelById(101, false)
	require.NoError(t, err)
	require.NoError(t, publishedChannel.UpdateAbilities(nil))
	beforeProposal, proposalVersion, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	// Bundled tariffs have fixed expiry dates. Seed current test-only tariffs so this
	// management-flow regression does not depend on the real snapshot still being valid.
	for _, tariff := range retailprice.OfficialModels() {
		if tariff.ID == "gpt-6.1-sol" || tariff.ID == "gpt-image-2.6-sunburst" {
			tariff.VerifiedAt, tariff.ValidUntil = now, now+86400
			beforeProposal.Models = append(beforeProposal.Models, tariff)
		}
	}
	proposalVersion, err = model.PublishRetailPriceBook(proposalVersion, beforeProposal, nil, user.Id)
	require.NoError(t, err)
	beforeProposal, _, err = model.GetRetailPriceBook()
	require.NoError(t, err)
	w = request("POST", "/api/retail/admin/pricing/official-draft", "https://attacker.example", gin.H{"expected_version": proposalVersion})
	require.Equal(t, http.StatusForbidden, w.Code)
	w = request("POST", "/api/retail/admin/pricing/official-draft", "https://example.com", gin.H{"expected_version": proposalVersion - 1})
	require.Contains(t, w.Body.String(), `"success":false`)
	w = request("POST", "/api/retail/admin/pricing/official-draft", "https://example.com", gin.H{"expected_version": proposalVersion})
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	var proposal struct {
		Data struct {
			Book retailprice.Book `json:"book"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &proposal))
	require.Equal(t, beforeProposal.Models, proposal.Data.Book.Models, "drafts reuse saved tariffs without renewing their verification")
	require.Len(t, proposal.Data.Book.Products, len(beforeProposal.Products)+1)
	require.Contains(t, proposal.Data.Book.Products[len(proposal.Data.Book.Products)-1].Routes[0].Models, "gpt-6.1-sol")
	require.Contains(t, proposal.Data.Book.Products[len(proposal.Data.Book.Products)-1].Routes[0].Models, "gpt-image-2.6-sunburst")
	require.Equal(t, beforeProposal.Products[0], proposal.Data.Book.Products[0])
	require.Equal(t, beforeProposal.MarginBPS, proposal.Data.Book.MarginBPS)
	require.Contains(t, w.Body.String(), "unknown-alias")
	require.NotContains(t, w.Body.String(), "new-group-test-only-key")
	afterProposal, afterVersion, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	require.Equal(t, proposalVersion, afterVersion)
	require.Equal(t, beforeProposal, afterProposal)
	// Public call groups are shared catalog choices. Account membership remains
	// independent, while private plans and key ownership keep their restrictions.
	w = request("PUT", "/api/retail/admin/pricing", "https://example.com", gin.H{"expected_version": proposalVersion, "book": proposal.Data.Book})
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	require.NoError(t, model.DB.Model(user).Update("group", "another").Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	w = request("GET", "/api/retail/catalog", "https://example.com", nil)
	require.Contains(t, w.Body.String(), `"id":"gpt-6.1-sol"`, w.Body.String())
	require.NotContains(t, w.Body.String(), `"id":"standard"`)
	for _, privateField := range []string{"binding_group", "upstream_group", "channel_id", "user_groups"} {
		require.NotContains(t, w.Body.String(), privateField)
	}
	publicProduct := proposal.Data.Book.Products[len(proposal.Data.Book.Products)-1]
	publicPolicy := retailprice.KeyPolicy{ProductID: publicProduct.ID, AcceptFloating: true, Caps: map[string]retailprice.Prices{"gpt-6.1-sol": cap}, MaxRequestCNY: "10", DailyBudgetCNY: "10"}
	require.NoError(t, model.DB.Model(&token).Update("user_id", user.Id+1).Error)
	w = request("PUT", keyPath, "https://example.com", gin.H{"expected_revision": 1, "policy": publicPolicy})
	require.Contains(t, w.Body.String(), `"success":false`, "public access never bypasses key ownership")
	require.NoError(t, model.DB.Model(&token).Update("user_id", user.Id).Error)
	w = request("PUT", keyPath, "https://example.com", gin.H{"expected_revision": 1, "policy": publicPolicy})
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	w = request("PUT", keyPath, "https://example.com", gin.H{"expected_revision": 2, "policy": policy})
	require.Contains(t, w.Body.String(), `"success":false`, "private plan remains unavailable")
	// Creation and policy share one commit, including public access for ordinary
	// users. Forged ownership and studio-only budget semantics cannot cross this API.
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleCommonUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	createInput := gin.H{"name": "public-create", "service_mode": "retail", "unlimited_quota": true, "expired_time": -1, "retail_policy": publicPolicy, "user_id": user.Id + 1}
	w = request("POST", "/api/token/", "https://attacker.example", createInput)
	require.Equal(t, http.StatusForbidden, w.Code)
	w = request("POST", "/api/token/", "https://example.com", createInput)
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	require.NotContains(t, w.Body.String(), `"key":`, "creation must not disclose usable credentials")
	var created model.Token
	require.NoError(t, model.DB.Where("name = ?", "public-create").First(&created).Error)
	require.Equal(t, user.Id, created.UserId)
	savedPolicy, savedRevision, err := model.GetRetailKeyPolicy(user.Id, created.Id)
	require.NoError(t, err)
	require.EqualValues(t, 1, savedRevision)
	require.Equal(t, publicPolicy, savedPolicy)
	var account model.User
	require.NoError(t, model.DB.First(&account, user.Id).Error)
	require.Equal(t, "another", account.Group, "selecting a call group cannot change account membership")
	for _, scenario := range []string{"private", "unknown", "no-consent", "zero-budget", "studio", "foreign-model"} {
		t.Run("atomic-key-"+scenario, func(t *testing.T) {
			bad := publicPolicy
			switch scenario {
			case "private":
				bad.ProductID = "standard"
			case "unknown":
				bad.ProductID = "missing"
			case "no-consent":
				bad.AcceptFloating = false
			case "zero-budget":
				bad.DailyBudgetCNY = "0"
			case "studio":
				bad.StudioCurrent = true
			case "foreign-model":
				bad.Caps = map[string]retailprice.Prices{"foreign-model": cap}
			}
			var before, after int64
			require.NoError(t, model.DB.Model(&model.Token{}).Count(&before).Error)
			w = request("POST", "/api/token/", "https://example.com", gin.H{"name": "rejected-" + scenario, "service_mode": "retail", "unlimited_quota": true, "retail_policy": bad})
			require.Contains(t, w.Body.String(), `"success":false`, w.Body.String())
			require.NoError(t, model.DB.Model(&model.Token{}).Count(&after).Error)
			require.Equal(t, before, after, "rejected policy must roll back the new token")
		})
	}
	// Group-only creation and switching use the same ownership, permission and
	// optimistic-lock boundaries without requiring customer prices or budgets.
	groupInput := gin.H{"name": "group-only", "service_mode": "retail", "unlimited_quota": true, "expired_time": -1, "retail_product_id": publicProduct.ID}
	w = request("POST", "/api/token/", "https://attacker.example", groupInput)
	require.Equal(t, http.StatusForbidden, w.Code)
	w = request("POST", "/api/token/", "https://example.com", groupInput)
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	var groupKey model.Token
	require.NoError(t, model.DB.Where("name = ?", "group-only").First(&groupKey).Error)
	simple := retailprice.KeyPolicy{ProductID: publicProduct.ID, GroupCurrent: true}
	savedPolicy, savedRevision, err = model.GetRetailKeyPolicy(user.Id, groupKey.Id)
	require.NoError(t, err)
	require.Equal(t, simple, savedPolicy)
	require.EqualValues(t, 1, savedRevision)
	// Saving a group also replaces an older explicit policy in one transaction.
	w = request("PUT", keyPath, "https://example.com", gin.H{"expected_revision": 2, "product_id": publicProduct.ID})
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	savedPolicy, savedRevision, err = model.GetRetailKeyPolicy(user.Id, token.Id)
	require.NoError(t, err)
	require.Equal(t, simple, savedPolicy)
	require.EqualValues(t, 3, savedRevision)
	w = request("PUT", keyPath, "https://example.com", gin.H{"expected_revision": 2, "product_id": publicProduct.ID})
	require.Contains(t, w.Body.String(), `"success":false`, "stale group selection must not overwrite")
	w = request("PUT", keyPath, "https://attacker.example", gin.H{"expected_revision": 3, "product_id": publicProduct.ID})
	require.Equal(t, http.StatusForbidden, w.Code)
	for _, productID := range []string{"standard", "missing", ""} {
		var before, after int64
		require.NoError(t, model.DB.Model(&model.Token{}).Count(&before).Error)
		w = request("POST", "/api/token/", "https://example.com", gin.H{"name": "denied-group", "service_mode": "retail", "retail_product_id": productID})
		require.Contains(t, w.Body.String(), `"success":false`)
		require.NoError(t, model.DB.Model(&model.Token{}).Count(&after).Error)
		require.Equal(t, before, after)
		w = request("PUT", keyPath, "https://example.com", gin.H{"expected_revision": 3, "product_id": productID})
		require.Contains(t, w.Body.String(), `"success":false`)
	}
	w = request("POST", "/api/token/", "https://example.com", gin.H{"name": "mixed", "retail_product_id": publicProduct.ID, "retail_policy": publicPolicy})
	require.Contains(t, w.Body.String(), `"success":false`)
	w = request("PUT", keyPath, "https://example.com", gin.H{"expected_revision": 3, "product_id": publicProduct.ID, "policy": publicPolicy})
	require.Contains(t, w.Body.String(), `"success":false`)
	require.NoError(t, model.DB.Model(&token).Update("user_id", user.Id+1).Error)
	w = request("PUT", keyPath, "https://example.com", gin.H{"expected_revision": 3, "product_id": publicProduct.ID})
	require.Contains(t, w.Body.String(), `"success":false`)
	require.NoError(t, model.DB.Model(&token).Update("user_id", user.Id).Error)
	require.NoError(t, model.DB.First(&account, user.Id).Error)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	// The same public group must lose the model in preview, catalog and request pricing on a changed alias or a disabled Key.
	current, currentVersion, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	checkUnavailable := func() {
		t.Helper()
		preview := request("POST", "/api/retail/admin/pricing/preview", "https://example.com", gin.H{"book": current})
		var response struct {
			Success bool
			Data    []struct {
				Product, Model string
				Available      bool
			}
		}
		require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &response))
		require.True(t, response.Success, preview.Body.String())
		found := false
		for _, row := range response.Data {
			if row.Product == publicProduct.Name && row.Model == "gpt-6.1-sol" {
				found = true
				require.False(t, row.Available)
			}
		}
		require.True(t, found)
		catalog := request("GET", "/api/retail/catalog", "https://example.com", nil)
		require.Contains(t, catalog.Body.String(), `"success":true`)
		require.NotContains(t, catalog.Body.String(), `"id":"gpt-6.1-sol"`)
		_, err := model.RetailQuote(user.Id, groupKey.Id, "gpt-6.1-sol", 1, []int{101})
		require.ErrorIs(t, err, retailprice.ErrExpired)
	}
	require.NoError(t, model.DB.Model(&channel).Update("model_mapping", `{"gpt-6.1-sol":"supplier-alias"}`).Error)
	checkUnavailable()
	require.NoError(t, model.DB.Model(&channel).Update("model_mapping", "{}").Error)
	retailPublicRatesClient.Transport = retailPublicRatesTestTransport(func(*http.Request) (*http.Response, error) { return nil, io.ErrUnexpectedEOF })
	off := false
	edits := []model.RetailSupplyEdit{{ID: 101, SiteID: 101, Name: publishedChannel.Name, Models: publishedChannel.Models, Enabled: &off}}
	payload := gin.H{"expected_version": currentVersion, "bindings": current.GroupBindings, "enabled": true, "supplies": edits}
	edits[0].Name += " changed"
	w = request("PUT", "/api/retail/admin/pricing/group-bindings", "https://example.com", payload)
	require.Contains(t, w.Body.String(), `"success":false`)
	_, err = model.SuspendRetailSupplies(t.Context(), currentVersion, current.GroupBindings, true, user.Id, nil, edits)
	require.ErrorIs(t, err, model.ErrRetailMixedSupplyEdit)
	edits[0].Name = publishedChannel.Name
	// 暂停必须走独立停用路径，即使上游不可用也不能依赖同步接口。
	w = request("PUT", "/api/retail/admin/pricing/group-bindings", "https://example.com", payload)
	require.Contains(t, w.Body.String(), `"success":false`)
	_, err = model.SuspendRetailSupplies(t.Context(), currentVersion, current.GroupBindings, true, user.Id, nil, edits)
	require.NoError(t, err)
	checkUnavailable()
	after, newVersion, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	require.Equal(t, current, after)
	require.Equal(t, currentVersion+1, newVersion)
	w = request("PUT", "/api/retail/admin/pricing/group-bindings", "https://example.com", payload)
	require.Contains(t, w.Body.String(), `"success":false`)

	// 从旧版星行迁移到单站冻结时，即使接口故障也应保留同一份可信快照。后台不可继续刷新该站。
	feedPath := "/api/retail/admin/pricing/site-rates"
	requestFeed := func(version int64, follow *bool) *httptest.ResponseRecorder {
		input := gin.H{"expected_version": version, "site_id": 101, "url": retailPublicRatesURL}
		if follow != nil {
			input["follow"] = *follow
		}
		return request("PUT", feedPath, "https://example.com", input)
	}
	w = requestFeed(newVersion, &off)
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	migrated, v, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	require.False(t, migrated.SiteFeeds[101].Follow)
	require.Equal(t, migrated.PublicRateSync.Snapshot, migrated.SiteFeeds[101].Snapshot)
	require.NoError(t, syncRetailSiteRates(context.Background()))
	currentRate := "0.36"
	retailPublicRatesClient.Transport = retailPublicRatesTestTransport(func(r *http.Request) (*http.Response, error) {
		body := fmt.Sprintf(`{"success":true,"server":"https://aixingxing.pro","updated_at":%q,"groups":[{"group":"Pro","name":"Pro","rate":%s}]}`, time.Now().UTC().Format(time.RFC3339), currentRate)
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	w = requestFeed(v, nil)
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	manual, v, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	require.False(t, manual.SiteFeeds[101].Follow)
	on := true
	w = requestFeed(v, &on)
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	currentRate = "0.45"
	require.NoError(t, syncRetailSiteRates(context.Background()))
	updated, v, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	value, err := updated.BoundRate(retailprice.GroupBinding{ChannelID: 101, UpstreamGroup: "Pro"})
	require.NoError(t, err)
	require.Equal(t, "0.45", value.Multiplier)
	w = requestFeed(v, &off)
	require.Contains(t, w.Body.String(), `"success":true`, w.Body.String())
	currentRate = "0.99"
	require.NoError(t, syncRetailSiteRates(context.Background()))
	frozen, _, err := model.GetRetailPriceBook()
	require.NoError(t, err)
	require.Equal(t, "0.45", frozen.SiteFeeds[101].Snapshot.Groups[0].Multiplier)
	require.Equal(t, "another", account.Group)
	require.NoError(t, model.DB.Model(user).Update("status", common.UserStatusDisabled).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	w = request("GET", "/api/retail/admin/pricing", "https://example.com", nil)
	require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
}

type retailPublicRatesTestTransport func(*http.Request) (*http.Response, error)

// RoundTrip replaces only the HTTP boundary; authentication, validation and publication remain real.
func (f retailPublicRatesTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// TestRetailPublicRates rejects malformed snapshots as a whole, preserving exact decimals and source timestamps.
func TestRetailPublicRates(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	valid := `{"success":true,"server":"https://aixingxing.pro","updated_at":"2026-01-01T00:00:00Z","groups":[{"group":"生图","name":"生图","rate":0.05000001}]}`
	rows, updated, ok := parseRetailPublicRates([]byte(valid), now)
	require.True(t, ok)
	require.Equal(t, "0.05000001", rows[0].Multiplier)
	require.Less(t, updated, now.Unix(), "reading an old snapshot must not relabel it as newly updated")
	for _, scenario := range []struct{ name, body string }{
		{"failed", strings.Replace(valid, `"success":true`, `"success":false`, 1)},
		{"wrong_server", strings.Replace(valid, `https://aixingxing.pro`, `https://other.example`, 1)},
		{"missing_time", strings.Replace(valid, `2026-01-01T00:00:00Z`, ``, 1)},
		{"future_time", strings.Replace(valid, `2026-01-01T00:00:00Z`, `2027-01-01T00:00:00Z`, 1)},
		{"empty_group", strings.Replace(valid, `"group":"生图"`, `"group":""`, 1)},
		{"duplicate_group", strings.Replace(valid, `}]}`, `},{"group":"生图","name":"alias","rate":0.1}]}`, 1)},
		{"no_groups", `{"success":true,"server":"https://aixingxing.pro","updated_at":"2026-01-01T00:00:00Z","groups":[]}`},
		{"trailing_json", valid + `{}`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			rows, _, ok := parseRetailPublicRates([]byte(scenario.body), now)
			require.False(t, ok)
			require.Nil(t, rows)
		})
	}
	// 公开源按整站验收，生图的有效长小数不能让同一份快照中的 GPT 分组下架。
	mixed := strings.Replace(valid, "0.05000001", `0.045454545454545456},{"group":"chatgpt 10x 号池","name":"GPT","rate":0.12`, 1)
	rates, _, accepted := parseRetailPublicRates([]byte(mixed), now)
	require.True(t, accepted)
	require.Len(t, rates, 2)
	require.Equal(t, "0.045454545454545456", rates[0].Multiplier)
	require.Equal(t, "0.12", rates[1].Multiplier)
	for _, rate := range []string{"0", "-0.1", "100.000000000000000001", "null", `"0.1"`, "1e99", "0.1234567890123456789", "{}"} {
		t.Run("invalid_rate_"+rate, func(t *testing.T) {
			rows, _, ok := parseRetailPublicRates([]byte(strings.Replace(valid, "0.05000001", rate, 1)), now)
			require.False(t, ok)
			require.Nil(t, rows)
		})
	}
	oldTransport := retailPublicRatesClient.Transport
	t.Cleanup(func() { retailPublicRatesClient.Transport = oldTransport })
	for _, scenario := range []struct {
		name, contentType, body string
		status                  int
		err                     error
	}{
		{"redirect", "application/json", valid, 302, nil},
		{"upstream_403", "application/json", "private diagnostics", 403, nil},
		{"html", "text/html", "<script>alert(1)</script>", 200, nil},
		{"oversize", "application/json", strings.Repeat(" ", 256<<10) + valid, 200, nil},
		{"bad_json", "application/json", "broken", 200, nil},
		{"cancelled", "", "", 0, context.Canceled},
		{"timeout", "", "", 0, context.DeadlineExceeded},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			calls := 0
			retailPublicRatesClient.Transport = retailPublicRatesTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if scenario.err != nil {
					return nil, scenario.err
				}
				return &http.Response{StatusCode: scenario.status, Header: http.Header{"Content-Type": {scenario.contentType}, "Location": {"https://attacker.example"}}, Body: io.NopCloser(strings.NewReader(scenario.body)), Request: r}, nil
			})
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("GET", "/api/retail/admin/pricing/public-rates", nil)
			GetRetailPublicRates(c)
			require.Contains(t, w.Body.String(), `"success":false`)
			require.NotContains(t, w.Body.String(), `"data":`)
			require.NotContains(t, w.Body.String(), "private diagnostics")
			require.Equal(t, 1, calls, "no redirect or automatic retry")
		})
	}
}

// TestRetailSupplyGroupManagement verifies root/CSRF boundaries and write-only credentials.
// It uses real signed access identities; the management path never contacts a supplier.
func TestRetailSupplyGroupManagement(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	oldSecure := common.SessionCookieSecure
	common.SessionCookieSecure = true
	t.Cleanup(func() { common.SessionCookieSecure = oldSecure })
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.GPTHostingBinding{}))
	endpoint := "https://aixingxing.pro"
	require.NoError(t, model.DB.Create(&model.Channel{Id: 101, Name: "Site", Key: "parent-secret", Type: 1, BaseURL: &endpoint, Group: "retail", Status: 1}).Error)
	path := filepath.Join(t.TempDir(), "retail.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`), 0600))
	t.Setenv("RETAIL_RELAY_CONFIG", path)
	access, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	r := gin.New()
	r.POST("/groups", middleware.RootAuth(), middleware.SessionCookieOriginGuard(), CreateRetailSupplyGroup)
	r.GET("/supplies", middleware.RootAuth(), RetailSupplies)
	request := func(method, route, auth, origin, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://example.com"+route, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	payload := `{"site_id":101,"name":"Normal","key":"","models":"gpt-example","base_url":"https://ignored.example","retail_site_id":999}`
	require.Equal(t, 401, request("POST", "/groups", "", "https://example.com", payload).Code)
	require.Equal(t, 403, request("POST", "/groups", access, "https://example.com", payload).Code)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	require.Equal(t, 403, request("POST", "/groups", access, "https://attacker.example", payload).Code)
	w := request("POST", "/groups", access, "https://example.com", payload)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"success":true`)
	require.NotContains(t, w.Body.String(), "child-secret")
	var child model.Channel
	require.NoError(t, model.DB.Where("retail_site_id = ?", 101).First(&child).Error)
	require.Equal(t, endpoint, child.GetBaseURL(), "address and enrollment are derived server-side")
	w = request("GET", "/supplies", access, "https://example.com", "")
	require.Contains(t, w.Body.String(), `"site_id":101`)
	require.NotContains(t, w.Body.String(), "child-secret")
	require.NotContains(t, w.Body.String(), "parent-secret")
	w = request("POST", "/groups", access, "https://example.com", strings.Repeat(" ", 33<<10)+payload)
	require.Contains(t, w.Body.String(), `"success":false`)
}

// TestRetailStudioDirectRequests exercises first-send identity initialization, real
// routing and settlement with synthetic upstreams; no setup modal or legacy ratio is required.
func TestRetailStudioDirectRequests(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	// Initialize dialect-specific quoted columns through normal startup, using
	// the disposable fixture database and keeping its original connection alive.
	fixtureDB, master, sqlitePath := model.DB, common.IsMasterNode, common.SQLitePath
	dialect := os.Getenv("TEST_SECURITY_DIALECT")
	if dialect == "" || dialect == "sqlite" {
		var databases []struct{ File string }
		require.NoError(t, fixtureDB.Raw("PRAGMA database_list").Scan(&databases).Error)
		common.SQLitePath = databases[0].File
		t.Setenv("SQL_DSN", "local")
	} else {
		t.Setenv("SQL_DSN", os.Getenv("TEST_"+strings.ToUpper(dialect)+"_DSN"))
	}
	common.IsMasterNode = false
	require.NoError(t, model.InitDB())
	startupConnection, err := model.DB.DB()
	require.NoError(t, err)
	require.NoError(t, startupConnection.Close())
	model.DB, common.IsMasterNode, common.SQLitePath = fixtureDB, master, sqlitePath

	t.Setenv("SITE_MODE", "retail")
	oldBatch, oldLogs := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = false, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = oldBatch, oldLogs })
	oldGroups := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { _ = ratio_setting.UpdateGroupRatioByJSONString(oldGroups) })
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"gpt-normal":1}`))
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.Channel{}, &model.Ability{}, &model.GPTHostingBinding{}, &model.RetailCharge{}, &model.RetailAttempt{}, &model.RetailPriceState{}, &model.RetailPriceVersion{}, &model.RetailKeyPricePolicy{}, &model.RetailPriceBudget{}))
	require.NoError(t, model.DB.Model(user).Update("quota", 10000000).Error)
	t.Setenv("STUDIO_HISTORY_DIR", t.TempDir())
	referencePNG, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII=")
	require.NoError(t, err)
	original := append(referencePNG, bytes.Repeat([]byte{0x3a}, 9<<20)...)
	var hits atomic.Int32
	var probeBody atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("X-Retail-Product") != "" {
			t.Error("internal group header leaked upstream")
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/images/edits" {
			if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
				require.NoError(t, r.ParseMultipartForm(1<<20))
				defer r.MultipartForm.RemoveAll()
				require.Equal(t, "gpt-image-2", r.FormValue("model"))
				if r.FormValue("prompt") == "public edit" {
					// Public edits may include both reference layouts; preserve bytes and request order at the supplier.
					uploads := r.MultipartForm.File["image[]"]
					require.Len(t, uploads, 2)
					for i, part := range uploads {
						f, err := part.Open()
						require.NoError(t, err)
						data, err := io.ReadAll(f)
						f.Close()
						require.NoError(t, err)
						want := referencePNG
						if i == 1 {
							want = append(bytes.Clone(referencePNG), 1)
						}
						require.Equal(t, want, data)
					}
				} else {
					require.Equal(t, "high", r.FormValue("quality"))
					require.Equal(t, "1920x1088", r.FormValue("size"))
					file, _, err := r.FormFile("image[]")
					require.NoError(t, err)
					defer file.Close()
					data, err := io.ReadAll(file)
					require.NoError(t, err)
					require.True(t, bytes.Equal(original, data), "supplier must receive the original file")
				}
			} else {
				var body struct {
					Size              string `json:"size"`
					Quality           string `json:"quality"`
					OutputFormat      string `json:"output_format"`
					OutputCompression int    `json:"output_compression"`
					Images            []struct {
						URL string `json:"image_url"`
					} `json:"images"`
				}
				require.NoError(t, common.DecodeJson(r.Body, &body))
				require.Len(t, body.Images, 1)
				require.Contains(t, body.Images[0].URL, "data:image/png;base64,")
				require.Equal(t, "1920x1088", body.Size)
				require.Equal(t, "auto", body.Quality)
				require.Equal(t, "webp", body.OutputFormat)
				require.Equal(t, 82, body.OutputCompression)
			}
			_, _ = w.Write([]byte(`{"data":[{"b64_json":"iVBORw0KGgo="}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"text_tokens":4,"image_tokens":6,"cached_tokens":2,"cached_tokens_details":{"text_tokens":1,"image_tokens":1}}}}`))
			return
		}
		if r.URL.Path == "/v1/images/generations" {
			_, _ = w.Write([]byte(`{"data":[{"b64_json":"iVBORw0KGgo="}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"text_tokens":10,"image_tokens":0}}}`))
			return
		}
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		if gjson.GetBytes(raw, "messages.0.content").Str == "Reply only with OK." {
			probeBody.Store(string(raw))
		}
		if strings.Contains(string(raw), "Inspect upload") {
			require.Contains(t, string(raw), "data:image/png;base64,"+base64.StdEncoding.EncodeToString(referencePNG))
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: "+`{"id":"vision","model":"gpt-4o","choices":[{"index":0,"delta":{"content":"Saw image"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12,"prompt_tokens_details":{"image_tokens":8}}}`+"\n\ndata: [DONE]\n\n")
			return
		}
		_, _ = w.Write([]byte(`{"id":"studio-test","choices":[{"index":0,"message":{"role":"assistant","content":"synthetic OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`))
	}))
	t.Cleanup(upstream.Close)
	channel := model.Channel{Id: 101, Name: "local-test", Type: 1, Status: 1, Group: "retail", Models: "gpt-4o,gpt-image-2", Key: "test-only", BaseURL: &upstream.URL}
	require.NoError(t, model.DB.Create(&channel).Error)
	for _, name := range []string{"gpt-4o", "gpt-image-2"} {
		require.NoError(t, model.DB.Create(&model.Ability{ChannelId: 101, Model: name, Group: "retail", Enabled: true}).Error)
	}
	config := filepath.Join(t.TempDir(), "retail.json")
	require.NoError(t, os.WriteFile(config, []byte(`{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`), 0600))
	t.Setenv("RETAIL_RELAY_CONFIG", config)
	raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
	require.NoError(t, err)
	var book retailprice.Book
	require.NoError(t, common.Unmarshal(raw, &book))
	now := time.Now().Unix()
	book.Models[0].VerifiedAt, book.Models[0].ValidUntil = now, now+86400
	book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
	image := book.Models[0]
	image.ID, image.Kind = "gpt-image-2", "image"
	book.Models = append(book.Models, image)
	book.Products[0].Public = true
	book.Products[0].BindingGroup = "gpt-normal"
	book.Products[0].UserGroups = nil
	book.Products[0].Routes[0].Models[image.ID] = image.ID
	premium := book.Products[0]
	premium.ID, premium.Name = "premium", "Premium"
	book.Products = append(book.Products, premium)
	private := premium
	private.ID, private.Public, private.UserGroups = "private", false, []string{"vip"}
	book.Products = append(book.Products, private)
	_, err = model.PublishRetailPriceBook(0, book, nil, user.Id)
	require.NoError(t, err)
	access, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	engine := gin.New()
	// The integration fixture bypasses startup, which normally sets the SSE read timeout.
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	engine.Use(middleware.BodyStorageCleanup())
	studio := engine.Group("/api/retail/studio", middleware.UserAuth(), middleware.RetailStudioSession())
	for _, route := range []struct {
		path, relay string
		format      types.RelayFormat
	}{
		{"/chat/completions", "/v1/chat/completions", types.RelayFormatOpenAI},
		{"/probe", "/v1/chat/completions", types.RelayFormatOpenAI},
		{"/images/generations", "/v1/images/generations", types.RelayFormatOpenAIImage},
		{"/images/edits", "/v1/images/edits", types.RelayFormatOpenAIImage},
	} {
		studio.POST(route.path, middleware.RetailStudioRelay(route.relay), middleware.Distribute(), func(c *gin.Context) {
			requestID := common.NewRequestId()
			c.Set(common.RequestIdKey, requestID)
			c.Header(common.RequestIdKey, requestID)
			Relay(c, route.format)
		})
	}
	engine.POST("/api/retail/studio/runs/:id", middleware.UserAuth(), middleware.SessionCookieOriginGuard(), StartStudioRun(engine))
	engine.GET("/api/retail/studio/runs/:id", middleware.UserAuth(), GetStudioRun)
	engine.GET("/api/retail/studio/media/:id/:role", middleware.UserAuth(), ReadStudioMedia)
	engine.DELETE("/api/retail/studio/history/:id", middleware.UserAuth(), DeleteStudioHistory)
	// Sessions and Origin are real; only procurement uses the synthetic local server.
	send := func(path, product, origin, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", "https://example.com/api/retail/studio"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+access)
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Retail-Product", product)
		r.RequestURI = r.URL.RequestURI()
		r.URL.Scheme, r.URL.Host = "", ""
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	chat := `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":20}`
	w := send("/chat/completions", "standard", "https://attacker.example", chat)
	require.Equal(t, 403, w.Code)
	_, err = model.RetailStudioToken(user.Id, false)
	require.Error(t, err, "untrusted requests cannot create wallet identities")
	// 通过管理接口下架后，即便旧 Studio 页面仍保留该模型，也不能产生供应商调用或预扣。
	changeListing := func(version int64, withdrawn bool) {
		t.Helper()
		body, err := common.Marshal(gin.H{"expected_version": version, "product_id": "standard", "models": []string{"gpt-4o"}, "withdrawn": withdrawn})
		require.NoError(t, err)
		resp := httptest.NewRecorder()
		admin, _ := gin.CreateTestContext(resp)
		admin.Set("id", user.Id)
		admin.Request = httptest.NewRequest(http.MethodPut, "/api/retail/admin/pricing/model-listing", bytes.NewReader(body))
		PutRetailModelListing(admin)
		require.True(t, gjson.Get(resp.Body.String(), "success").Bool(), resp.Body.String())
	}
	changeListing(1, true)
	w = send("/chat/completions", "standard", "https://example.com", chat)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	require.Zero(t, hits.Load())
	changeListing(2, false)
	w = send("/chat/completions", "standard", "https://example.com", chat)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "synthetic OK")
	token, err := model.RetailStudioToken(user.Id, false)
	require.NoError(t, err)
	policy, revision, err := model.GetRetailKeyPolicy(user.Id, token.Id)
	require.NoError(t, err)
	require.True(t, policy.StudioCurrent)
	require.Equal(t, "5", policy.MaxRequestCNY)
	require.Equal(t, "50", policy.DailyBudgetCNY)
	// Simulate a returning user whose only saved model predates the image route.
	// The next send must succeed without opening settings or resetting spent budget.
	legacy := policy
	legacy.StudioCurrent = false
	legacy.Caps = map[string]retailprice.Prices{"gpt-4o": {Input: "1", Output: "1", CacheRead: "0", CacheWrite: "0", CacheWrite1h: "0"}}
	require.NoError(t, model.PutRetailKeyPolicy(user.Id, token.Id, revision, legacy))
	w = send("/images/generations", "premium", "https://example.com", `{"model":"gpt-image-2","prompt":"a tree","n":1,"output_format":"png"}`)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.EqualValues(t, 2, hits.Load())
	// Edits must reach the mapped supplier with the uploaded bytes and settle mixed image/text usage.
	edit := `{"model":"gpt-image-2","prompt":"paint the tree","size":"1920x1088","quality":"auto","output_format":"webp","output_compression":82,"images":[{"image_url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII="}]}`
	w = send("/images/edits", "premium", "https://example.com", edit)
	require.Equal(t, 200, w.Code, w.Body.String())
	w = send("/images/edits", "premium", "https://example.com", strings.Replace(edit, "data:image/png;base64,", "https://example.com/", 1))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Equal(t, "images", gjson.GetBytes(w.Body.Bytes(), "error.param").Str)
	after, afterRevision, err := model.GetRetailKeyPolicy(user.Id, token.Id)
	require.NoError(t, err)
	require.Equal(t, policy, after)
	require.Equal(t, revision+2, afterRevision, "saving the legacy policy and upgrading it each increment the revision once")
	revision = afterRevision
	var charges []model.RetailCharge
	require.NoError(t, model.DB.Find(&charges, "token_id = ?", token.Id).Error)
	require.Len(t, charges, 3)
	for _, charge := range charges {
		require.Equal(t, "settled", charge.Status)
		require.Positive(t, charge.Actual)
	}
	w = send("/chat/completions", "private", "https://example.com", chat)
	require.Equal(t, 403, w.Code)
	require.EqualValues(t, 3, hits.Load())
	// Existing customized limits survive subsequent sends and cannot be bypassed by group selection.
	policy.DailyBudgetCNY = "0.000001"
	require.NoError(t, model.PutRetailKeyPolicy(user.Id, token.Id, revision, policy))
	w = send("/chat/completions", "premium", "https://example.com", chat)
	require.Equal(t, 403, w.Code, w.Body.String())
	require.EqualValues(t, 3, hits.Load())
	after, _, err = model.GetRetailKeyPolicy(user.Id, token.Id)
	require.NoError(t, err)
	require.Equal(t, policy, after)
	// Reopen the budget for a real detached upload routed to the mock supplier.
	policy.DailyBudgetCNY = "50"
	_, revision, err = model.GetRetailKeyPolicy(user.Id, token.Id)
	require.NoError(t, err)
	require.NoError(t, model.PutRetailKeyPolicy(user.Id, token.Id, revision, policy))
	id := uuid.NewString()
	var upload bytes.Buffer
	form := multipart.NewWriter(&upload)
	require.NoError(t, form.WriteField("intent", fmt.Sprintf(`{"record":{"id":"%s","mode":"image","product":"premium","entries":[{"id":1,"prompt":"Edit original","model":"gpt-image-2"}]},"size":"1920x1088","quality":"high"}`, id)))
	part, err := form.CreateFormFile("image", "reference.png")
	require.NoError(t, err)
	_, err = part.Write(original)
	require.NoError(t, err)
	require.NoError(t, form.Close())
	runPath := "/api/retail/studio/runs/" + id
	call := func(method, path, contentType string, body io.Reader) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, body)
		req.Header.Set("Authorization", "Bearer "+access)
		req.Header.Set("Origin", "http://example.com")
		req.Header.Set("Content-Type", contentType)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	owner := fmt.Sprintf("?owner=%d", user.Id)
	w = call("POST", runPath+owner, form.FormDataContentType(), bytes.NewReader(upload.Bytes()))
	require.Equal(t, 202, w.Code, w.Body.String())
	var result struct {
		Record studioHistoryRecord
	}
	require.Eventually(t, func() bool {
		rec := call("GET", runPath, "", nil)
		return common.Unmarshal(rec.Body.Bytes(), &result) == nil && len(result.Record.Entries) > 0
	}, 3*time.Second, 10*time.Millisecond)
	entry := result.Record.Entries[0]
	require.Empty(t, entry.Error)
	require.Equal(t, studioMediaPrefix+id+"/reference", entry.Reference)
	require.Equal(t, studioMediaPrefix+id+"/result", entry.Image)
	require.EqualValues(t, 4, hits.Load())
	w = call("POST", runPath+owner, form.FormDataContentType(), bytes.NewReader(upload.Bytes()))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.EqualValues(t, 4, hits.Load(), "a repeated upload never reissues the paid request")
	w = call("GET", entry.Reference, "", nil)
	require.Equal(t, 200, w.Code)
	require.True(t, bytes.Equal(original, w.Body.Bytes()))
	w = call("GET", entry.Image, "", nil)
	require.Equal(t, 200, w.Code)
	require.Equal(t, []byte("\x89PNG\r\n\x1a\n"), w.Body.Bytes())
	w = call("DELETE", "/api/retail/studio/history/"+id+owner, "", nil)
	require.Equal(t, 200, w.Code)
	require.Equal(t, 404, call("GET", entry.Reference, "", nil).Code)
	_, err = os.Stat(filepath.Join(os.Getenv("STUDIO_HISTORY_DIR"), fmt.Sprint(user.Id), id+".result"))
	require.ErrorIs(t, err, os.ErrNotExist)
	// Drive the browser's multipart entry point, then continue without uploading again.
	// Both paid calls must carry the same image bytes and settle against the mock supplier.
	first := uuid.NewString()
	upload.Reset()
	form = multipart.NewWriter(&upload)
	require.NoError(t, form.WriteField("intent", fmt.Sprintf(`{"record":{"id":"%s","mode":"text","product":"standard","entries":[{"id":1,"prompt":"Inspect upload","model":"gpt-4o"}]},"maxTokens":20}`, first)))
	part, err = form.CreateFormFile("image", "clipboard.png")
	require.NoError(t, err)
	_, err = part.Write(referencePNG)
	require.NoError(t, err)
	require.NoError(t, form.Close())
	w = call("POST", "/api/retail/studio/runs/"+first+owner, form.FormDataContentType(), bytes.NewReader(upload.Bytes()))
	require.Equal(t, 202, w.Code, w.Body.String())
	readVision := func(id string) studioHistoryRecord {
		t.Helper()
		var out struct{ Record studioHistoryRecord }
		require.Eventually(t, func() bool {
			rec := call("GET", "/api/retail/studio/runs/"+id, "", nil)
			return common.Unmarshal(rec.Body.Bytes(), &out) == nil && len(out.Record.Entries) > 0
		}, 3*time.Second, 10*time.Millisecond)
		tail := out.Record.Entries[len(out.Record.Entries)-1]
		require.Empty(t, tail.Error)
		require.Contains(t, tail.Content, "Saw image")
		return out.Record
	}
	conversation := readVision(first)
	require.Equal(t, referencePNG, call("GET", conversation.Entries[0].Reference, "", nil).Body.Bytes())
	next := uuid.NewString()
	conversation.ID = next
	conversation.Entries = append(conversation.Entries, studioHistoryEntry{ID: 2, Prompt: "What color?", Model: "gpt-4o"})
	follow, err := common.Marshal(studioIntent{Record: conversation, Parent: first, MaxTokens: 20})
	require.NoError(t, err)
	w = call("POST", "/api/retail/studio/runs/"+next+owner, "application/json", bytes.NewReader(follow))
	require.Equal(t, 202, w.Code, w.Body.String())
	continued := readVision(next)
	require.Equal(t, referencePNG, call("GET", continued.Entries[0].Reference, "", nil).Body.Bytes())
	require.Equal(t, 404, call("GET", conversation.Entries[0].Reference, "", nil).Code)
	w = call("POST", "/api/retail/studio/runs/"+next+owner, "application/json", bytes.NewReader(follow))
	require.Equal(t, 200, w.Code)
	require.EqualValues(t, 6, hits.Load())
	require.NoError(t, model.DB.Find(&charges, "token_id = ?", token.Id).Error)
	require.Len(t, charges, 6)
	for _, charge := range charges {
		require.Equal(t, "settled", charge.Status)
	}
	require.Equal(t, 200, call("DELETE", "/api/retail/studio/history/"+next+owner, "", nil).Code)
	require.Equal(t, 404, call("GET", continued.Entries[0].Reference, "", nil).Code)
	ordinary := model.Token{UserId: user.Id, ServiceMode: model.TokenServiceRetail, Key: "test-ordinary", Status: 1, ExpiredTime: -1}
	require.NoError(t, model.DB.Create(&ordinary).Error)
	require.Error(t, model.PutRetailKeyPolicy(user.Id, ordinary.Id, 0, policy), "API keys cannot opt into studio-only pricing")
	// Use a separately owned bearer Key and the public middleware stack, without any studio session or group header.
	publicKey := model.Token{UserId: user.Id, Key: strings.Repeat("j", 48), ServiceMode: model.TokenServiceRetail, Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, model.InsertRetailTokenWithPolicy(&publicKey, retailprice.KeyPolicy{ProductID: "standard", GroupCurrent: true}))
	public := engine.Group("/v1/images", middleware.TokenAuth(), middleware.ModelRequestRateLimit(), middleware.RetailImageInput(), middleware.PinTaskPluginEndpoint(), middleware.PrepareTaskPluginEndpoint(), middleware.Distribute())
	for _, endpoint := range []string{"/generations", "/edits"} {
		public.POST(endpoint, func(c *gin.Context) {
			c.Set(common.RequestIdKey, common.NewRequestId())
			common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
			RelayTaskPluginEndpoint(c, func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIImage) })
		})
	}
	api := func(path, contentType string, body io.Reader) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/images/"+path, body)
		req.Header.Set("Authorization", "Bearer sk-"+publicKey.Key)
		req.Header.Set("Content-Type", contentType)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	generate := map[string]any{"model": "gpt-image-2", "prompt": "public generation"}
	payload, err := common.Marshal(generate)
	require.NoError(t, err)
	w = api("generations", "application/json", bytes.NewReader(payload))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.NotEmpty(t, gjson.Get(w.Body.String(), "data.0.b64_json").Str)
	images := [][]byte{referencePNG, append(bytes.Clone(referencePNG), 1)}
	var uploadBody bytes.Buffer
	writer := multipart.NewWriter(&uploadBody)
	require.NoError(t, writer.WriteField("model", "gpt-image-2"))
	require.NoError(t, writer.WriteField("prompt", "public edit"))
	var refs []map[string]string
	for _, data := range images {
		part, err := writer.CreateFormFile("image[]", "reference.png")
		require.NoError(t, err)
		_, err = part.Write(data)
		require.NoError(t, err)
		refs = append(refs, map[string]string{"image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)})
	}
	require.NoError(t, writer.Close())
	w = api("edits", writer.FormDataContentType(), &uploadBody)
	require.Equal(t, 200, w.Code, w.Body.String())
	generate["prompt"] = "public edit"
	generate["images"] = refs
	payload, err = common.Marshal(generate)
	require.NoError(t, err)
	w = api("edits", "application/json", bytes.NewReader(payload))
	require.Equal(t, 200, w.Code, w.Body.String())
	before := hits.Load()
	w = api("generations", "application/json", bytes.NewReader(payload))
	require.GreaterOrEqual(t, w.Code, 400)
	refs[0]["image_url"] = "https://example.invalid/image.png"
	payload, err = common.Marshal(generate)
	require.NoError(t, err)
	w = api("edits", "application/json", bytes.NewReader(payload))
	require.GreaterOrEqual(t, w.Code, 400)
	require.Equal(t, before, hits.Load())
	var publicCharges []model.RetailCharge
	require.NoError(t, model.DB.Find(&publicCharges, "token_id = ?", publicKey.Id).Error)
	require.Len(t, publicCharges, 3)
	for _, charge := range publicCharges {
		require.Equal(t, "settled", charge.Status)
		require.Positive(t, charge.Actual)
	}

	t.Run("paid probes use the studio owner and never forward client overrides", func(t *testing.T) {
		before := hits.Load()
		const trusted = "https://example.com"
		require.Equal(t, 403, send("/probe", "standard", "https://other.example", chat).Code)
		require.Equal(t, 403, send("/probe", "private", trusted, chat).Code)
		require.Equal(t, 400, send("/probe", "standard", trusted, `{"model":"gpt-image-2"}`).Code)
		// 模拟另一个标签页占用默认的单个名额，不依赖请求速度制造重叠。
		peer, _ := gin.CreateTestContext(httptest.NewRecorder())
		peer.Set("id", user.Id)
		release := service.BeginStudioProbe(peer, book.Products[0])
		require.NotNil(t, release)
		busy := send("/probe", "standard", trusted, chat)
		release()
		require.Equal(t, http.StatusTooManyRequests, busy.Code)
		require.Equal(t, "busy", busy.Header().Get("X-Retail-Probe-Skipped"))
		require.Equal(t, before, hits.Load())
		response := send("/probe", "standard", trusted, `{"model":"gpt-4o","messages":[{"role":"user","content":"ignored"}],"max_tokens":9999,"n":5,"stream":true}`)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, before+1, hits.Load())
		require.NotNil(t, probeBody.Load())
		raw := probeBody.Load().(string)
		require.EqualValues(t, 512, gjson.Get(raw, "max_tokens").Int())
		require.False(t, gjson.Get(raw, "stream").Bool())
		require.LessOrEqual(t, gjson.Get(raw, "n").Int(), int64(1))
		var charge model.RetailCharge
		require.NoError(t, model.DB.Where("id = ? AND user_id = ? AND token_id = ?", response.Header().Get(common.RequestIdKey), user.Id, token.Id).First(&charge).Error)
		require.Equal(t, "settled", charge.Status)
		require.Positive(t, charge.Actual)
		require.NoError(t, model.DB.Model(user).Update("quota", 0).Error)
		response = send("/probe", "standard", trusted, chat)
		require.Equal(t, http.StatusPaymentRequired, response.Code, response.Body.String())
		require.Equal(t, "budget", response.Header().Get("X-Retail-Probe-Skipped"))
		require.Equal(t, before+1, hits.Load())
	})
}

// TestRetailSiteRateFeedIdentity 校验不同站点不能冒充同名分组，金额保留原始小数精度。
func TestRetailSiteRateFeedIdentity(t *testing.T) {
	now := time.Now().UTC()
	body := []byte(fmt.Sprintf(`{"success":true,"server":"https://second.example","updated_at":%q,"groups":[{"group":"shared","name":"Shared","rate":0.12345678}]}`, now.Format(time.RFC3339)))
	rates, _, ok := parseRetailSiteRates(body, now, "https://second.example")
	require.True(t, ok)
	require.Equal(t, "0.12345678", rates[0].Multiplier)
	_, _, ok = parseRetailSiteRates(body, now, "https://first.example")
	require.False(t, ok)
}
