package hostingpay

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/smartwalle/alipay/v3"
)

const VibeProduct = "DIRECT_fb982ccdc23f36ae99d01f75971bfd4d"
const vibePrefix = "alipay.aipay.nowpaydirect."

type PointSKU struct {
	ID     string `json:"sku_id"`
	Name   string `json:"display_name"`
	Price  string `json:"price"`
	Points int    `json:"quota_amount"`
}
type PointProduct struct {
	Name    string     `json:"product_name"`
	Status  string     `json:"capability_status"`
	Mode    string     `json:"billing_mode"`
	Unit    string     `json:"quota_unit"`
	Options []PointSKU `json:"charging_options"`
}
type PointPurchase struct {
	URL     string `json:"purchase_url"`
	QR      string `json:"purchase_qr_code"`
	Expires string `json:"expire_time"`
}
type PointBalance struct {
	Unit      string `json:"quota_unit"`
	Remaining *int   `json:"remaining"`
}
type PointReceipt struct {
	Unit      string `json:"quota_unit"`
	Status    string `json:"consume_status"`
	Consumed  *int   `json:"consumed"`
	Remaining *int   `json:"remaining"`
}

// pointCall 固定商品、方法命名空间和 SDK 验签；只有已验签的业务对象能推动本地状态。
func (c *Client) pointCall(ctx context.Context, method string, buyer int, fields map[string]any, dest any) error {
	p := alipay.NewPayload(vibePrefix + method)
	p.AddBizField("out_product_id", VibeProduct)
	if buyer > 0 {
		p.AddBizField("external_buyer_id", strconv.Itoa(buyer))
	}
	for k, v := range fields {
		p.AddBizField(k, v)
	}
	return c.sdk.Request(ctx, p, dest)
}

// PointCatalog 查询实时商品能力，过滤非可消费积分的档位；管理链接从不返回浏览器。
func (c *Client) PointCatalog(ctx context.Context) (PointProduct, error) {
	var r struct {
		alipay.Error
		PointProduct
	}
	if err := c.pointCall(ctx, "charge.query", 0, nil, &r); err != nil || !r.IsSuccess() {
		return PointProduct{}, ErrPayment
	}
	if r.Mode != "QUANTITY" || r.Unit != "POINT" || r.Status != "ENABLED" {
		r.Options = nil
	}
	for _, s := range r.Options {
		cents, err := AmountCents(s.Price)
		if s.ID == "" || len(s.ID) > 64 || s.Points <= 0 || err != nil || cents <= 0 {
			return PointProduct{}, ErrPayment
		}
	}
	return r.PointProduct, nil
}

// safePointLink 只将官方收银台或支付宝小程序协议交给浏览器，不接受带用户信息或端口的链接。
func safePointLink(s string, mobile bool) bool {
	u, e := url.Parse(s)
	if e != nil || u.User != nil || u.Port() != "" || u.Host == "" {
		return false
	}
	return (u.Scheme == "https" && (u.Host == "alipay.com" || strings.HasSuffix(u.Host, ".alipay.com"))) || (mobile && u.Scheme == "alipays" && u.Host == "platformapi" && u.Path == "/startapp")
}

// BuyPoints 创建指定档位的购买入口；不凭购买链接或页面返回认定支付成功。
func (c *Client) BuyPoints(ctx context.Context, buyer int, id, sku string) (PointPurchase, error) {
	var r struct {
		alipay.Error
		PointPurchase
	}
	if buyer <= 0 || sku == "" || id == "" {
		return PointPurchase{}, ErrPayment
	}
	if e := c.pointCall(ctx, "purchase.create", buyer, map[string]any{"sku_id": sku, "out_request_no": id}, &r); e != nil || !r.IsSuccess() || !safePointLink(r.URL, true) || !safePointLink(r.QR, false) || r.Expires == "" {
		return PointPurchase{}, ErrPayment
	}
	return r.PointPurchase, nil
}

// RemainingPoints 返回受益人的实时余额；不能把缺失的余额字段当成零。
func (c *Client) RemainingPoints(ctx context.Context, buyer int) (int, error) {
	var r struct {
		alipay.Error
		PointBalance
	}
	if buyer <= 0 {
		return 0, ErrPayment
	}
	if e := c.pointCall(ctx, "quota.query", buyer, nil, &r); e != nil || !r.IsSuccess() || r.Unit != "POINT" || r.Remaining == nil || *r.Remaining < 0 {
		return 0, ErrPayment
	}
	return *r.Remaining, nil
}

// ResolvePoints 对新订单核销；恢复订单先用原请求号查结果。只有明确未找到才原号重发。
func (c *Client) ResolvePoints(ctx context.Context, buyer int, id string, amount int, reason string, existing bool) (PointReceipt, error) {
	if buyer <= 0 || id == "" || reason == "" || amount < 1 || amount > 99999999 {
		return PointReceipt{}, ErrPayment
	}
	fields := map[string]any{"out_request_no": id}
	method := "quota.verify"
	if existing {
		method = "quota.refresh"
	} else {
		fields["amount"] = amount
		fields["consume_reason"] = reason
	}
	var r struct {
		alipay.Error
		PointReceipt
	}
	e := c.pointCall(ctx, method, buyer, fields, &r)
	if e != nil {
		return PointReceipt{}, ErrPayment
	}
	if !r.IsSuccess() {
		if existing && r.SubCode == "CONSUME_REQUEST_NOT_FOUND" {
			// 查询未找到不表示可以消费另一种单位。重发前再确认商品仍在返回积分。
			if _, err := c.RemainingPoints(ctx, buyer); err != nil {
				return PointReceipt{}, err
			}
			return c.ResolvePoints(ctx, buyer, id, amount, reason, false)
		}
		if r.SubCode == "NOW_PAY_QUOTA_INSUFFICIENT" {
			return PointReceipt{Status: "FAILED"}, nil
		}
		return PointReceipt{}, ErrPayment
	}
	if r.Unit != "POINT" {
		return PointReceipt{}, ErrPayment
	}
	switch r.Status {
	case "SUCCEEDED":
		if r.Consumed == nil || *r.Consumed != amount || r.Remaining == nil || *r.Remaining < 0 {
			return PointReceipt{}, ErrPayment
		}
	case "PROCESSING", "FAILED":
	default:
		return PointReceipt{}, ErrPayment
	}
	return r.PointReceipt, nil
}
