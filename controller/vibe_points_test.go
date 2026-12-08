package controller

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/hostingpay"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestVibePointsWallet 从门户请求走到实际 SDK 和数据库，覆盖断线补偿、重复发起、身份绑定及钱包上限回滚。所有签名和响应仅在内存中生成。
func TestVibePointsWallet(t *testing.T) {
	f := newAlipayFixture(t)
	user, _ := setupSecurityEnrollmentTest(t)
	buyer := user.Id
	require.NoError(t, model.DB.AutoMigrate(&model.VibePointExchange{}, &model.RetailWalletMovement{}))
	require.NoError(t, model.DB.Model(&user).Update("quota", 100).Error)
	t.Setenv("SITE_MODE", "retail")
	t.Setenv("ALIPAY_VIBE_QUOTA_PER_POINT", "20")
	ps := operation_setting.GetPaymentSetting()
	oldSettings := *ps
	ps.ComplianceConfirmed = true
	ps.ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	oldClient, oldTransport := vibePointClient, http.DefaultTransport
	vibePointClient = func() (*hostingpay.Client, error) { return f.client, nil }
	t.Cleanup(func() { vibePointClient = oldClient; http.DefaultTransport = oldTransport; *ps = oldSettings })
	mode := "pending"
	calls := map[string]int{}
	var purchaseID, consumeID string
	http.DefaultTransport = alipayTestTransport(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "openapi.alipay.com", r.URL.Host)
		require.NoError(t, r.ParseForm())
		m := strings.TrimPrefix(r.Form.Get("method"), "alipay.aipay.nowpaydirect.")
		calls[m]++
		signature, e := base64.StdEncoding.DecodeString(r.Form.Get("sign"))
		require.NoError(t, e)
		digest := sha256.Sum256(alipayTestCanonical(r.Form, false))
		require.NoError(t, rsa.VerifyPKCS1v15(&f.appKey.PublicKey, crypto.SHA256, digest[:], signature))
		var biz map[string]any
		require.NoError(t, common.UnmarshalJsonStr(r.Form.Get("biz_content"), &biz))
		require.Equal(t, hostingpay.VibeProduct, biz["out_product_id"])
		out := map[string]any{"code": "10000"}
		if m != "charge.query" {
			require.Equal(t, strconv.Itoa(user.Id), biz["external_buyer_id"])
		}
		switch m {
		case "charge.query":
			out["capability_status"] = "ENABLED"
			out["billing_mode"] = "QUANTITY"
			out["quota_unit"] = "POINT"
			out["charging_options"] = []map[string]any{{"sku_id": "s1", "price": "0.02", "display_name": "2 points", "quota_amount": 2}}
		case "quota.query":
			out["quota_unit"] = "POINT"
			out["remaining"] = 5
			if mode == "count-balance" {
				out["quota_unit"] = "COUNT"
			}
		case "purchase.create":
			require.Equal(t, "s1", biz["sku_id"])
			if purchaseID == "" {
				purchaseID = biz["out_request_no"].(string)
			}
			require.Equal(t, purchaseID, biz["out_request_no"])
			out["purchase_url"] = "alipays://platformapi/startapp?appId=123"
			out["purchase_qr_code"] = "https://mobilecodec.alipay.com/show.htm?code=test"
			out["expire_time"] = "2026-12-31 10:00:00"
		case "quota.refresh", "quota.verify":
			if consumeID == "" {
				consumeID = biz["out_request_no"].(string)
			}
			require.Equal(t, consumeID, biz["out_request_no"])
			if m == "quota.verify" {
				require.Equal(t, 2.0, biz["amount"])
				require.NotEmpty(t, biz["consume_reason"])
			} else {
				require.NotContains(t, biz, "amount")
			}
			out["quota_unit"] = "POINT"
			out["consumed"] = 2
			out["remaining"] = 3
			out["consume_status"] = "SUCCEEDED"
			switch mode {
			case "pending":
				out["consume_status"] = "PROCESSING"
				delete(out, "remaining")
				delete(out, "consumed")
			case "wrong-unit":
				out["quota_unit"] = "COUNT"
			case "wrong-amount":
				out["consumed"] = 1
			case "not-found":
				if m == "quota.refresh" {
					out = map[string]any{"code": "40004", "sub_code": "CONSUME_REQUEST_NOT_FOUND"}
				}
			}
		default:
			t.Fatalf("unexpected call: %s", m)
		}
		raw, e := common.Marshal(out)
		require.NoError(t, e)
		sig := alipayTestSign(t, f.alipayKey, raw)
		if mode == "tampered" {
			sig = alipayTestSign(t, f.appKey, raw)
		}
		content := `{"` + strings.ReplaceAll(r.Form.Get("method"), ".", "_") + `_response":` + string(raw) + `,"sign":"` + sig + `"}`
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(content))}, nil
	})
	session := true
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", buyer)
		if session {
			c.Set("session_id", "test")
			c.Set("session_version", int64(1))
			c.Set("auth_version", int64(1))
		}
		c.Next()
	})
	r.GET("/wallet", VibePointWallet)
	r.POST("/buy", VibePointPurchase)
	r.POST("/redeem", VibePointRedeem)
	send := func(path, body string, ok bool) map[string]any {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var result struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
		require.Equal(t, ok, result.Success, w.Body.String())
		return result.Data
	}
	session = false
	send("/wallet", "", false)
	session = true
	wallet := send("/wallet", "", true)
	require.Equal(t, 5.0, wallet["remaining"])
	require.Len(t, wallet["options"], 1)
	id := uuid.NewString()
	buy := `{"sku_id":"s1","intent":"` + id + `","external_buyer_id":"other"}`
	for range 2 {
		require.NotEmpty(t, send("/buy", buy, true)["purchase_qr_code"])
	}
	start := `{"intent":"` + id + `","points":2,"rate":20,"external_buyer_id":"other"}`
	recover := `{"intent":"` + id + `"}`
	mode = "count-balance"
	send("/redeem", start, false)
	require.Zero(t, calls["quota.verify"])
	mode = "pending"
	require.Equal(t, "pending", send("/redeem", start, true)["status"])
	require.NotNil(t, send("/wallet", "", true)["pending"])
	send("/redeem", strings.Replace(start, id, uuid.NewString(), 1), false)
	// 同 UUID 在其他账户不能推动原单。失败的首次请求、错误单位或错误签名均不入账。
	buyer++
	require.Equal(t, "missing", send("/redeem", recover, true)["status"])
	buyer--
	for _, m := range []string{"wrong-unit", "wrong-amount", "tampered"} {
		mode = m
		require.Equal(t, "pending", send("/redeem", recover, true)["status"])
	}
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	require.Equal(t, 100, user.Quota)
	// 成功回执与钱包上限冲突时，余额、流水和终态应一起回滚。解除限制后停售也能结算。
	require.NoError(t, model.DB.Model(&user).Update("quota", common.MaxWalletQuota).Error)
	mode = "not-found"
	require.Equal(t, "pending", send("/redeem", recover, true)["status"])
	require.Equal(t, 2, calls["quota.verify"])
	require.NoError(t, model.DB.Model(&user).Update("quota", 100).Error)
	t.Setenv("ALIPAY_VIBE_QUOTA_PER_POINT", "")
	mode = "tampered" // 成功回执已落库；即使上游现在不可用也须能补入账。
	before := calls["quota.refresh"]
	require.Equal(t, "credited", send("/redeem", recover, true)["status"])
	require.Equal(t, before, calls["quota.refresh"])
	n := calls["quota.refresh"]
	require.Equal(t, "credited", send("/redeem", start, true)["status"])
	require.Equal(t, n, calls["quota.refresh"])
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	require.Equal(t, 140, user.Quota)
	var movements []model.RetailWalletMovement
	require.NoError(t, model.DB.Where("reference = ?", consumeID).Find(&movements).Error)
	require.Len(t, movements, 1)
	require.Equal(t, int64(40), movements[0].Delta)
	// 查单先抵达并明确告知未创建时，即使迟到的原 POST 到达，也不能再扣积分。
	t.Setenv("ALIPAY_VIBE_QUOTA_PER_POINT", "20")
	late := uuid.NewString()
	require.Equal(t, "missing", send("/redeem", strings.Replace(recover, id, late, 1), true)["status"])
	send("/redeem", strings.Replace(start, id, late, 1), false)
	require.Equal(t, 2, calls["quota.verify"])
}
