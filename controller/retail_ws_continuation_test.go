package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// setupRetailContinuation 建立只允许单一供货渠道的零售账本，使用本地测试 Key 和真实鉴权链。
func setupRetailContinuation(t *testing.T, url string, native bool) string {
	t.Helper()
	t.Setenv("SITE_MODE", "retail")
	i18n.Init()
	user, token := setupResponsesWSRequestTest(t)
	timeout, batch, groups := constant.StreamingTimeout, common.BatchUpdateEnabled, ratio_setting.GroupRatio2JSONString()
	constant.StreamingTimeout, common.BatchUpdateEnabled = 5, false
	t.Cleanup(func() {
		constant.StreamingTimeout, common.BatchUpdateEnabled = timeout, batch
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"retail":1}`))
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.GPTHostingBinding{}, &model.RetailCharge{}, &model.RetailAttempt{}, &model.RetailPriceState{}, &model.RetailPriceVersion{}, &model.RetailKeyPricePolicy{}, &model.RetailPriceBudget{}))
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	require.NoError(t, model.DB.Model(user).Update("quota", 1000000).Error)
	require.NoError(t, model.DB.Model(token).Updates(map[string]any{"remain_quota": 1000000, "service_mode": "retail"}).Error)
	ch := model.Channel{Id: 101, Name: "ws-fixture", Key: "fixture", Status: 1, Type: 1, Group: "retail", Models: "gpt-4o", BaseURL: &url, Priority: common.GetPointer(int64(10))}
	settings := ch.GetSetting()
	settings.ResponsesWebSocketEnabled = native
	ch.SetSetting(settings)
	require.NoError(t, model.DB.Create(&ch).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: ch.Id, Model: ch.Models, Group: ch.Group, Enabled: true, Priority: ch.Priority}).Error)
	cfg := filepath.Join(t.TempDir(), "retail.json")
	require.NoError(t, os.WriteFile(cfg, []byte(`{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`), 0600))
	t.Setenv("RETAIL_RELAY_CONFIG", cfg)
	raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
	require.NoError(t, err)
	var book retailprice.Book
	require.NoError(t, common.Unmarshal(raw, &book))
	now := time.Now().Unix()
	book.Models[0].VerifiedAt, book.Models[0].ValidUntil = now, now+86400
	book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
	book.Products[0].UserGroups = []string{user.Group}
	book.Products[0].Routes[0].ChannelID = ch.Id
	_, err = model.PublishRetailPriceBook(0, book, nil, user.Id)
	require.NoError(t, err)
	require.NoError(t, model.PutRetailKeyPolicy(user.Id, token.Id, 0, retailprice.KeyPolicy{ProductID: "standard", GroupCurrent: true}))
	return "Bearer sk-" + token.Key
}

// TestRetailWSContinuation 复现同连接提交工具结果，检查供货连接、上下文、跨连接隔离及逐轮结算。
func TestRetailWSContinuation(t *testing.T) {
	for _, native := range []bool{false, true} {
		t.Run(fmt.Sprintf("native_%t", native), func(t *testing.T) {
			var hits, connections atomic.Int32
			observed := make(chan string, 6)
			reply := func(body []byte) string {
				n := hits.Add(1)
				observed <- string(body)
				return fmt.Sprintf(`{"type":"response.completed","response":{"status":"completed","id":"ws_reply_%d","model":"gpt-4o","store":false,"output":[{"type":"function_call","id":"fc_%d","name":"lookup","arguments":"{}","call_id":"call_%d","status":"completed"}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`, n, n, n)
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				connections.Add(1)
				if websocket.IsWebSocketUpgrade(r) {
					ws, err := upgrader.Upgrade(w, r, nil)
					if err != nil {
						return
					}
					defer ws.Close()
					for {
						_, data, err := ws.ReadMessage()
						if err != nil {
							return
						}
						if ws.WriteMessage(websocket.TextMessage, []byte(reply(data))) != nil {
							return
						}
					}
				}
				body, _ := io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: %s\n\n", reply(body))
			}))
			defer upstream.Close()
			auth := setupRetailContinuation(t, upstream.URL, native)
			engine := gin.New()
			done := make(chan struct{}, 2)
			engine.GET("/v1/responses", middleware.TokenAuth(), func(c *gin.Context) {
				c.Set(common.RequestIdKey, common.NewRequestId())
				ResponsesWebSocket(c)
				done <- struct{}{}
			})
			server := httptest.NewServer(engine)
			defer server.Close()
			dial := func() *websocket.Conn {
				ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", http.Header{"Authorization": {auth}})
				require.NoError(t, err)
				return ws
			}
			send := func(ws *websocket.Conn, fields string) gjson.Result {
				require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"gpt-4o","store":false,"max_output_tokens":20,`+fields+`}`)))
				require.NoError(t, ws.SetReadDeadline(time.Now().Add(8*time.Second)))
				_, body, err := ws.ReadMessage()
				require.NoError(t, err)
				return gjson.ParseBytes(body)
			}
			client := dial()
			defer client.Close()
			fields := `"input":"hello"`
			for n := 1; n <= 3; n++ {
				result := send(client, fields)
				require.Equal(t, "response.completed", result.Get("type").Str, result.Raw)
				sent := gjson.Parse(<-observed)
				require.Equal(t, gjson.False, sent.Get("store").Type)
				if n > 1 {
					if native {
						require.Equal(t, fmt.Sprintf("ws_reply_%d", n-1), sent.Get("previous_response_id").Str)
						require.Len(t, sent.Get("input").Array(), 1)
						require.False(t, sent.Get("stream").Exists())
					} else {
						require.False(t, sent.Get("previous_response_id").Exists())
						items := sent.Get("input").Array()
						require.Len(t, items, 2*n-1)
						require.Equal(t, "hello", items[0].Get("content").Str)
						require.Equal(t, items[len(items)-2].Get("call_id").Str, items[len(items)-1].Get("call_id").Str)
					}
				}
				fields = fmt.Sprintf(`"previous_response_id":"ws_reply_%d","input":[{"type":"function_call_output","call_id":"call_%d","output":"OK"}]`, n, n)
			}
			client.Close()
			<-done
			other := dial()
			defer other.Close()
			rejected := send(other, fields)
			require.Equal(t, "previous_response_not_found", rejected.Get("error.code").Str, rejected.Raw)
			other.Close()
			<-done
			require.EqualValues(t, 3, hits.Load())
			if native {
				require.EqualValues(t, 1, connections.Load())
			} else {
				require.EqualValues(t, 3, connections.Load())
			}
			var charges []model.RetailCharge
			require.NoError(t, model.DB.Find(&charges).Error)
			require.Len(t, charges, 3)
			for _, charge := range charges {
				require.Equal(t, "settled", charge.Status)
			}
		})
	}
}
