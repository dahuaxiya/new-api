package middleware

import (
	"io"
	"net/http"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// RetailStudioSession admits only authenticated same-origin browser requests.
// Unlike public relay CORS, wallet spending requires a trusted Origin even in local development.
func RetailStudioSession() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin, valid := requestBrowserOrigin(c.Request)
		if !common.IsRetailSite() || c.GetBool("use_access_token") || !valid || !isAllowedSessionOrigin(c.Request, origin) || c.ContentType() != "application/json" {
			abortWithOpenAiMessage(c, http.StatusForbidden, "Studio requires a same-origin session")
			return
		}
		limit := int64(256 << 10)
		// Both legacy edits and server-built vision requests carry bounded inline images.
		if c.FullPath() == "/api/retail/studio/images/edits" || service.HasStudioVision(c.Request) {
			limit = 8 << 20
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	}
}

// RetailStudioRelay resolves identity exclusively from the live login session,
// then enters the same distribution, wallet reservation and price guards as API calls.
// @param path 服务端指定的转发协议路径，不能由请求参数覆盖。
// @return 探测入口只接受模型选择，普通对话仍按原始请求计费。
func RetailStudioRelay(path string) gin.HandlerFunc {
	return func(c *gin.Context) {
		book, version, err := model.GetRetailPriceBook()
		if err != nil || !book.Enabled || version == 0 {
			abortWithOpenAiMessage(c, http.StatusForbidden, "retail_price_unavailable")
			return
		}
		productID := c.GetHeader("X-Retail-Product")
		probe := c.FullPath() == "/api/retail/studio/probe"
		if probe && (productID == "" || !prepareStudioProbe(c, book)) {
			abortWithOpenAiMessage(c, http.StatusBadRequest, "retail_invalid_probe")
			return
		}
		token, err := model.RetailStudioToken(c.GetInt("id"), productID != "", productID)
		if err != nil {
			abortWithOpenAiMessage(c, http.StatusForbidden, "retail_product_not_allowed")
			return
		}
		group, err := model.RetailTokenGroup(c.GetInt("id"), token.Id)
		if err != nil || group == "" {
			abortWithOpenAiMessage(c, http.StatusForbidden, "retail_product_not_allowed")
			return
		}
		user, err := model.GetUserCache(c.GetInt("id"))
		if err != nil || user.Status != common.UserStatusEnabled {
			abortWithOpenAiMessage(c, http.StatusForbidden, "retail_product_not_allowed")
			return
		}
		if probe {
			// 使用已校验的登录账号和商品 ID 计数，不接受客户端声明的并发数或批次标识。
			index := slices.IndexFunc(book.Products, func(product retailprice.Product) bool { return product.ID == productID })
			if index < 0 || !book.Products[index].AllowsGroup(user.Group) {
				abortWithOpenAiMessage(c, http.StatusForbidden, "retail_product_not_allowed")
				return
			}
			release := service.BeginStudioProbe(c, book.Products[index])
			if release == nil {
				// 跨页面共用名额，只有本站未发送的请求才标记为跳过，不能把供应商的 429 一并忽略。
				c.Header("X-Retail-Probe-Skipped", "busy")
				abortWithOpenAiMessage(c, http.StatusTooManyRequests, "retail_probe_busy")
				return
			}
			// 包括分发失败和客户端中断；只在整个处理链返回后唤醒等待预扣的同组请求。
			defer release()
		}
		user.WriteContext(c)
		if err := SetupContextForToken(c, token); err != nil {
			abortWithOpenAiMessage(c, http.StatusForbidden, "retail_product_not_allowed")
			return
		}
		c.Set("retail_request", true)
		c.Set("retail_studio_product", productID)
		c.Request.Header.Del("X-Retail-Product")
		common.SetContextKey(c, constant.ContextKeyUserGroup, group)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
		// Only fixed server route constants may select a relay protocol. Never take
		// an upstream URL, owner ID, channel or credential from the browser.
		c.Request.URL.Path = path
		c.Next()
	}
}

// prepareStudioProbe 只从请求读取公开模型名，其余参数由服务端固定，禁止借探测携带工具或多轮内容。
// @param c 已通过同源会话检查、尚未进入分发的请求。
// @param book 当前已校验的价表，实际可用线路仍由下游分发和预扣重新判断。
// @return 探测正文是否已同步替换到所有读取路径。
func prepareStudioProbe(c *gin.Context, book retailprice.Book) bool {
	var input struct {
		Model string `json:"model"`
	}
	if c.ShouldBindJSON(&input) != nil || input.Model == "" {
		return false
	}
	index := slices.IndexFunc(book.Models, func(price retailprice.Model) bool { return price.ID == input.Model })
	if index < 0 {
		return false
	}
	price := book.Models[index]
	if (price.Kind != "" && price.Kind != "text") || price.MaxOutput <= 0 {
		return false
	}
	raw, err := common.Marshal(gin.H{
		"model": input.Model, "stream": false, "max_tokens": min(512, price.MaxOutput),
		"messages": []gin.H{{"role": "user", "content": "Reply only with OK."}},
	})
	if err != nil {
		return false
	}
	// 分发、计费和透传渠道可能各读一次正文；不能留下任何可重放的浏览器原文。
	body, err := common.CreateBodyStorage(raw)
	if err != nil {
		return false
	}
	_ = c.Request.Body.Close()
	common.CleanupBodyStorage(c)
	c.Set(common.KeyBodyStorage, body)
	c.Set(common.KeyRequestBody, nil)
	c.Request.Body = io.NopCloser(body)
	c.Request.GetBody = body.NewReader
	c.Request.ContentLength = int64(len(raw))
	c.Request.Header.Set("Content-Length", strconv.Itoa(len(raw)))
	return true
}
