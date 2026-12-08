package controller

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/hostingpay"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var vibePointClient = sync.OnceValues(func() (*hostingpay.Client, error) {
	if path := os.Getenv("ALIPAY_VIBE_CONFIG"); path != "" {
		return hostingpay.Load(path)
	}
	return walletAlipayClient()
})

// vibePointSettings 只在零售站显式配置兑换比例后开放销售；历史未决单处理使用下单时绑定的商户和额度。
func vibePointSettings() (*hostingpay.Client, int) {
	if !common.IsRetailSite() {
		return nil, 0
	}
	client, err := vibePointClient()
	if err != nil || client == nil || !client.Production() {
		return nil, 0
	}
	rate, err := strconv.Atoi(os.Getenv("ALIPAY_VIBE_QUOTA_PER_POINT"))
	if err != nil || rate <= 0 || rate > common.MaxWalletQuota || common.QuotaPerUnit <= 0 || !client.Enabled() || !operation_setting.IsPaymentComplianceConfirmed() {
		return client, 0
	}
	return client, rate
}

// VibePointWallet 展示支付宝积分和本站待处理兑换，余额请求失败时不显示假零值。
func VibePointWallet(c *gin.Context) {
	identity, ok := requireBrowserSession(c)
	if !ok {
		return
	}
	client, rate := vibePointSettings()
	user := identity.UserID
	if client == nil || user <= 0 {
		common.ApiSuccess(c, gin.H{"enabled": false})
		return
	}
	c.Header("Cache-Control", "no-store")
	pending, err := model.PendingVibePointExchange(user)
	if err != nil {
		common.ApiError(c, model.ErrVibePoints)
		return
	}
	data := gin.H{"quota_per_unit": common.QuotaPerUnit, "enabled": rate > 0, "quota_per_point": rate, "pending": pending}
	if rate == 0 {
		common.ApiSuccess(c, data)
		return
	}
	product, err := client.PointCatalog(c.Request.Context())
	if err != nil {
		data["unavailable"] = true
	} else {
		data["options"] = product.Options
		data["product_name"] = product.Name
	}
	remaining, err := client.RemainingPoints(c.Request.Context(), user)
	if err == nil {
		data["remaining"] = remaining
	} else {
		data["unavailable"] = true
	}
	common.ApiSuccess(c, data)
}

// canonicalIntent 仅接受规范 UUID，重试与大小写、分隔符无关，一个意图只有一个请求号。
func canonicalIntent(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && id.String() == raw
}

// vibeRequestID 按买家隔离请求号，同一个 UUID 在不同账户不会冲突。
func vibeRequestID(prefix string, user int, intent, sku string) string {
	return fmt.Sprintf("%s%x", prefix, sha256.Sum256([]byte(fmt.Sprintf("%d:%s:%s", user, intent, sku))))
}

// VibePointPurchase 只为当前登录用户和官方可售档位生成购买链接。
func VibePointPurchase(c *gin.Context) {
	identity, ok := requireBrowserSession(c)
	if !ok {
		return
	}
	client, rate := vibePointSettings()
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input struct {
		Intent string `json:"intent"`
		SKU    string `json:"sku_id" binding:"required,max=64"`
	}
	if client == nil || rate <= 0 || identity.UserID <= 0 || c.ShouldBindJSON(&input) != nil || !canonicalIntent(input.Intent) {
		common.ApiError(c, model.ErrVibePoints)
		return
	}
	c.Header("Cache-Control", "no-store")
	product, err := client.PointCatalog(c.Request.Context())
	if err != nil {
		common.ApiError(c, model.ErrVibePoints)
		return
	}
	for _, s := range product.Options {
		if s.ID == input.SKU {
			r, err := client.BuyPoints(c.Request.Context(), identity.UserID, vibeRequestID("buy_", identity.UserID, input.Intent, s.ID), s.ID)
			if err != nil {
				common.ApiError(c, model.ErrVibePoints)
				return
			}
			common.ApiSuccess(c, r)
			return
		}
	}
	common.ApiError(c, model.ErrVibePoints)
}

// VibePointRedeem 先保存原请求号，之后只对用户自己的订单核销、查单或补入账。
func VibePointRedeem(c *gin.Context) {
	identity, ok := requireBrowserSession(c)
	if !ok {
		return
	}
	client, rate := vibePointSettings()
	user := identity.UserID
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input struct {
		Intent string `json:"intent"`
		Rate   int    `json:"rate"`
		Points int    `json:"points" binding:"omitempty,min=1,max=99999999"`
	}
	if client == nil || user <= 0 || c.ShouldBindJSON(&input) != nil || !canonicalIntent(input.Intent) {
		common.ApiError(c, model.ErrVibePoints)
		return
	}
	c.Header("Cache-Control", "no-store")
	id := vibeRequestID("VP", user, input.Intent, "")
	r, err := model.GetVibePointExchange(user, id)
	var fresh bool
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 先查原意图，费率调整或暂停销售后也能核对历史结果。单纯查单从不新建核销。
		if input.Points == 0 {
			r, err = model.CloseMissingVibePointExchange(user, id, input.Intent, client.Merchant(), hostingpay.VibeProduct)
		} else {
			if rate <= 0 || input.Rate != rate || input.Points > common.MaxWalletQuota/rate {
				common.ApiError(c, model.ErrVibePoints)
				return
			}
			// 在不可撤销的消费前验证该买家持有的是积分；不能信任上一次页面展示的单位和余额。
			remaining, readErr := client.RemainingPoints(c.Request.Context(), user)
			if readErr != nil || remaining < input.Points {
				common.ApiError(c, model.ErrVibePoints)
				return
			}
			r, fresh, err = model.StartVibePointExchange(user, id, input.Intent, client.Merchant(), hostingpay.VibeProduct, input.Points, input.Points*rate)
		}
	}
	if err == nil && r != nil && input.Points > 0 && (r.Points != input.Points || r.Quota/r.Points != input.Rate) {
		common.ApiError(c, model.ErrVibePoints)
		return
	}
	if err != nil || r == nil || r.Merchant != client.Merchant() || r.Product != hostingpay.VibeProduct {
		common.ApiError(c, model.ErrVibePoints)
		return
	}
	if r.Status == "pending" {
		// 即使浏览器断开也不把未知结果当失败；刷新时从库里取原参数，禁止换号重扣。
		if resolveVibeExchange(c.Request.Context(), client, r, fresh) == nil {
			if updated, e := model.GetVibePointExchange(user, r.ID); e == nil {
				r = updated
			}
		}
	}
	common.ApiSuccess(c, r)
}

// resolveVibeExchange 供门户和后台共用。只处理当前商户及商品的原单；超时或验签失败保留未决状态。
func resolveVibeExchange(ctx context.Context, client *hostingpay.Client, r *model.VibePointExchange, fresh bool) error {
	if r.Merchant != client.Merchant() || r.Product != hostingpay.VibeProduct || r.Status != "pending" {
		return model.ErrVibePoints
	}
	if r.Consumed != nil {
		// 已确认扣过积分，重试只能再次尝试本地入账。
		return model.FinishVibePointExchange(r.UserID, r.ID, r.Merchant, true)
	}
	receipt, err := client.ResolvePoints(ctx, r.UserID, r.ID, r.Points, r.Reason, !fresh)
	if err != nil || receipt.Status == "PROCESSING" {
		return err
	}
	if receipt.Status == "SUCCEEDED" {
		if err := model.SaveVibePointReceipt(r.UserID, r.ID, r.Merchant, *receipt.Consumed, *receipt.Remaining); err != nil {
			return err
		}
	}
	return model.FinishVibePointExchange(r.UserID, r.ID, r.Merchant, receipt.Status == "SUCCEEDED")
}
