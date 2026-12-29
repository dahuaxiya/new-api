package controller

import (
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const retailPublicCatalogGroup = "default"

// GetRetailModelTokenLimits 返回零售文本模型的现行限制，供模型管理页按模型名关联。
// @param c 超级管理员的请求上下文，非零售站点不提供此配置。
func GetRetailModelTokenLimits(c *gin.Context) {
	if !common.IsRetailSite() {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	book, version, err := model.GetRetailPriceBook()
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	rows := make([]gin.H, 0, len(book.Models))
	for _, m := range book.Models {
		if m.Kind == "" || m.Kind == "text" {
			rows = append(rows, gin.H{
				"id": m.ID, "max_input": m.MaxInput, "max_output": m.MaxOutput,
				"default_input": m.Tiers[len(m.Tiers)-1].UpTo,
			})
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"version": version, "models": rows}})
}

// PutRetailModelTokenLimits 保存单个模型的限制；没有提供的字段不能被误当作重置。
// @param c 通过管理员鉴权和来源校验的请求上下文。
func PutRetailModelTokenLimits(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input struct {
		Model           string `json:"model"`
		ExpectedVersion int64  `json:"expected_version"`
		MaxInput        *int   `json:"max_input"`
		MaxOutput       *int   `json:"max_output"`
	}
	if !common.IsRetailSite() || c.ShouldBindJSON(&input) != nil || input.MaxInput == nil || input.MaxOutput == nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	version, err := model.SaveRetailModelTokenLimits(c.Request.Context(), input.Model, input.ExpectedVersion, *input.MaxInput, *input.MaxOutput, c.GetInt("id"))
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"version": version}})
}

// RetailGroupListing 在单组上下架之前以同一接口核对版本和绑定数量，不修改账号分组。
func RetailGroupListing(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input struct {
		ProductID    string `json:"product_id"`
		Version      int64  `json:"expected_version"`
		Withdrawn    *bool  `json:"withdrawn"`
		ReviewedKeys *int   `json:"reviewed_keys"`
	}
	if c.ShouldBindJSON(&input) != nil || input.Withdrawn == nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	result, err := model.ReviewRetailGroupListing(c.Request.Context(), input.ProductID, input.Version, *input.Withdrawn, input.ReviewedKeys, c.GetInt("id"))
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

// DeleteRetailGroup 先预览影响数量，确认后按原版本删除已下架的调用分组。
func DeleteRetailGroup(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input struct {
		ProductID    string `json:"product_id"`
		Version      int64  `json:"expected_version"`
		ReviewedKeys *int   `json:"reviewed_keys"`
	}
	if !common.IsRetailSite() || c.ShouldBindJSON(&input) != nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	result, err := model.ReviewRetailGroupDeletion(c.Request.Context(), input.ProductID, input.Version, input.ReviewedKeys, c.GetInt("id"))
	switch err {
	case nil:
		c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
	case model.ErrRetailGroupStillListed:
		common.ApiError(c, common.NewMessage("Withdraw the group before deleting it"))
	case model.ErrRetailGroupHasKeys:
		common.ApiError(c, common.NewMessage("Move the bound API Keys to another group before deleting"))
	case model.ErrRetailGroupShared:
		common.ApiError(c, common.NewMessage("Another product still uses this group's supply bindings"))
	case model.ErrRetailGroupLastProduct:
		common.ApiError(c, common.NewMessage("The pricing book must retain at least one product"))
	default:
		retailPricingManagementError(c, err)
	}
}

// GetRetailPricingAdmin 返回管理员的正式价表、账号分组和同一版本的售价倍率；不改动价表或权限。
// @param c 已通过 root 校验的管理请求，探测并发仅在响应副本中补全默认值。
func GetRetailPricingAdmin(c *gin.Context) {
	// 先读任务再读价表，避免恰好跨过任务完成时刻时把旧价表当作这次同步结果。
	var syncStatus gin.H
	if common.IsRetailSite() {
		if task, err := model.GetLatestSystemTask("retail_official_prices"); err == nil && task != nil {
			syncStatus = gin.H{"id": task.TaskID, "status": task.Status, "updated_at": task.UpdatedAt}
			var report map[string][]string
			if common.UnmarshalJsonStr(task.Result, &report) == nil && report != nil {
				syncStatus["counts"] = gin.H{"verified": len(report["verified"]), "pending": len(report["pending"]),
					"manual": len(report["manual"]), "unverified": len(report["unverified"])}
			}
			// 任务错误可能含数据库或网络细节，管理页只返回分类。
			if task.Status == model.SystemTaskStatusFailed {
				syncStatus["reason"] = "sync_failed"
				if len(report[retailprice.OfficialPriceReasonParse]) > 0 {
					syncStatus["reason"] = retailprice.OfficialPriceReasonParse
				} else if len(report[retailprice.OfficialPriceReasonUnavailable]) > 0 {
					syncStatus["reason"] = retailprice.OfficialPriceReasonUnavailable
				}
			}
		}
	}
	book, version, err := model.GetRetailPriceBook()
	if err != nil {
		common.ApiError(c, common.NewMessage("Unable to load retail pricing"))
		return
	}
	var user model.User
	if err := model.DB.Select("group").First(&user, c.GetInt("id")).Error; err != nil {
		retailPricingManagementError(c, retailprice.ErrAccess)
		return
	}
	for index := range book.Products {
		book.Products[index].ProbeConcurrency = book.Products[index].ProbeLimit()
	}
	data := gin.H{"book": book, "version": version, "server_time": time.Now().Unix(), "account_group": user.Group}
	// 管理页预览两种顺序，保留原价表给 JSON 编辑器，避免保存价格时改变发布顺序。
	data["display_product_ids"] = retailDisplayIDs(book)
	defaults := book
	defaults.GroupDisplayOrder = nil
	data["default_product_ids"] = retailDisplayIDs(defaults)
	if common.IsRetailSite() {
		data["model_tariff_choices"] = retailTariffChoices(book)
		data["official_price_task"] = syncStatus
		factors, factorErr := model.RetailGroupSaleMultipliers(book)
		if factorErr != nil {
			// 无法核实来源时保留配置入口；库错误不应进入管理接口的响应。
			common.SysError("failed to read retail sale multiplier sources")
		}
		data["sale_multipliers"] = factors
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
}

// retailDisplayIDs 仅供管理员目录使用，普通用户只能读取过滤后的产品。
func retailDisplayIDs(book retailprice.Book) []string {
	ids := make([]string, 0, len(book.Products))
	for _, p := range book.OrderedProducts() {
		ids = append(ids, p.ID)
	}
	return ids
}

// PutRetailProbeConcurrency 为单个分组保存探测并发，不能通过此入口提交整张价表。
// @param c 已通过 root 会话、来源校验和写限流的请求。
func PutRetailProbeConcurrency(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input struct {
		ExpectedVersion int64  `json:"expected_version"`
		ProductID       string `json:"product_id"`
		Concurrency     int    `json:"probe_concurrency"`
	}
	if !common.IsRetailSite() || c.ShouldBindJSON(&input) != nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	// 蓝绿交接期间旧实例仍可能写入不含此字段的快照，等任务所有权转移后再允许修改。
	if os.Getenv("RETAIL_SLOT") != "" && !common.OwnsScheduledTasks() {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Please try again later."))
		return
	}
	version, err := model.SaveRetailProbeConcurrency(c.Request.Context(), input.ExpectedVersion, c.GetInt("id"), input.ProductID, input.Concurrency)
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"version": version}})
}

// PutRetailModelListing 仅允许 root 显式指定上下架方向，避免缺字段时默认重新开售。
// @param c 已通过 root 权限和请求来源校验的上下文；蓝绿交接完成前不允许写入。
func PutRetailModelListing(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	var input struct {
		ExpectedVersion int64    `json:"expected_version"`
		ProductID       string   `json:"product_id"`
		Models          []string `json:"models"`
		Withdrawn       *bool    `json:"withdrawn"`
	}
	if !common.IsRetailSite() || c.ShouldBindJSON(&input) != nil || input.Withdrawn == nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	// 切流后、任务交接前，旧实例可以同步价表且无法保留新字段。等旧进程退出再写入。
	if os.Getenv("RETAIL_SLOT") != "" && !common.OwnsScheduledTasks() {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Please try again later."))
		return
	}
	version, err := model.SaveRetailModelListing(c.Request.Context(), input.ExpectedVersion, c.GetInt("id"), input.ProductID, input.Models, *input.Withdrawn)
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"version": version}})
}

// PutRetailGroupOrder 按管理员打开排序面板时的版本保存，忽略请求中无关的定价和路由字段。
func PutRetailGroupOrder(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
	var input struct {
		ExpectedVersion int64    `json:"expected_version"`
		Order           []string `json:"group_display_order"`
	}
	if !common.IsRetailSite() || c.ShouldBindJSON(&input) != nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	version, err := model.SaveRetailGroupOrder(c.Request.Context(), input.ExpectedVersion, c.GetInt("id"), input.Order)
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"version": version}})
}

// SetRetailOfficialPriceReviewThreshold saves an administrator-reviewed price movement limit.
// @param c Authenticated root request with the current price-book version and threshold.
func SetRetailOfficialPriceReviewThreshold(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input struct {
		ExpectedVersion int64 `json:"expected_version"`
		ThresholdBPS    int64 `json:"threshold_bps"`
	}
	if !common.IsRetailSite() || c.ShouldBindJSON(&input) != nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	version, err := model.SetRetailOfficialPriceReviewThreshold(c.Request.Context(), input.ExpectedVersion, input.ThresholdBPS, c.GetInt("id"))
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"version": version}})
}

// SetRetailModelPrice applies a reviewed base tariff independently of per-group upstream overrides.
// @param c Authenticated root request bound to the price-book version and observation timestamp.
func SetRetailModelPrice(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
	var input model.RetailModelPriceEdit
	if !common.IsRetailSite() || c.ShouldBindJSON(&input) != nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	version, err := model.SetRetailModelPrice(c.Request.Context(), input, c.GetInt("id"))
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"version": version}})
}

// SyncRetailOfficialPrices enqueues the fixed-source worker without accepting URL or price input.
// @param c Authenticated root request on the retail site.
func SyncRetailOfficialPrices(c *gin.Context) {
	if !common.IsRetailSite() {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	book, _, err := model.GetRetailPriceBook()
	if err != nil || !book.Enabled {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	task, _, err := service.EnqueueSystemTask("retail_official_prices", nil)
	if err != nil {
		common.ApiError(c, common.NewMessage("Unable to start official price sync"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": task.TaskID})
}

// GenerateRetailOfficialDraft builds a version-bound proposal from enrolled supplies and saved bindings.
// It cannot edit the database, fetch arbitrary URLs, expose credentials or consent to spending.
func GenerateRetailOfficialDraft(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input struct {
		ExpectedVersion int64 `json:"expected_version"`
	}
	if c.ShouldBindJSON(&input) != nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	book, version, err := model.GetRetailPriceBook()
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	if version != input.ExpectedVersion {
		retailPricingManagementError(c, model.ErrRetailPriceConflict)
		return
	}
	channels, err := model.RetailBindingChannels()
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	supplies := make([]retailprice.CatalogSupply, 0, len(channels))
	for _, channel := range channels {
		supplies = append(supplies, retailprice.CatalogSupply{ID: channel.ID, Models: channel.Models, Mapping: channel.ModelMapping, Available: channel.HasKey && channel.Status == common.ChannelStatusEnabled})
	}
	draft := retailprice.GenerateOfficialDraft(book, supplies, time.Now().Unix())
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"version": version, "book": draft.Book, "excluded": draft.Excluded}})
}

// PutRetailPricingAdmin publishes a complete reviewed book with optimistic concurrency protection.
func PutRetailPricingAdmin(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var input struct {
		ExpectedVersion int64            `json:"expected_version"`
		Book            retailprice.Book `json:"book"`
	}
	if c.ShouldBindJSON(&input) != nil {
		common.ApiError(c, common.NewMessage("Retail pricing configuration is invalid"))
		return
	}
	// Empty disabled state remains valid for saving bindings during initial setup,
	// but the publish endpoint must not present it as a usable catalog release.
	if len(input.Book.Models) == 0 || len(input.Book.Products) == 0 {
		common.ApiError(c, common.NewMessage("Cannot publish an empty price book. Generate official prices and routes first."))
		return
	}
	version, err := model.PublishRetailPriceBook(input.ExpectedVersion, input.Book, nil, c.GetInt("id"))
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true, "data": gin.H{"version": version}})
}

// ImportRetailRates replaces only procurement multipliers; official tariffs and sales policy remain immutable in prior versions.
func ImportRetailRates(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10)
	var input struct {
		ExpectedVersion int64              `json:"expected_version"`
		Rates           []retailprice.Rate `json:"rates"`
	}
	if c.ShouldBindJSON(&input) != nil || input.Rates == nil {
		common.ApiError(c, common.NewMessage("Retail pricing configuration is invalid"))
		return
	}
	version, err := model.PublishRetailPriceBook(input.ExpectedVersion, retailprice.Book{}, input.Rates, c.GetInt("id"))
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true, "data": gin.H{"version": version}})
}

// PreviewRetailPricing computes CNY selling schedules without publishing or granting any customer access.
func PreviewRetailPricing(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var input struct {
		Book retailprice.Book `json:"book"`
	}
	if c.ShouldBindJSON(&input) != nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	// Publication preserves server-managed mappings; preview must use the same
	// source so an older browser draft cannot show a manual price for a bound route.
	current, _, err := model.GetQuotableRetailPriceBook()
	input.Book.UnavailableRateChannels = current.UnavailableRateChannels
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	input.Book.SiteFeeds, input.Book.RateSiteByChannel = current.SiteFeeds, current.RateSiteByChannel
	input.Book.GroupBindings, input.Book.PublicRateSync = current.GroupBindings, current.PublicRateSync
	// Match publication: catalog edits cannot replace independently saved following economics.
	input.Book.XingTariffs = current.XingTariffs
	input.Book.ModelSync = current.ModelSync
	input.Book.SalePolicyManaged = current.SalePolicyManaged
	if current.SalePolicyManaged || (len(current.GroupBindings) > 0 && current.ReceiptRatio != "") {
		input.Book.ReceiptRatio, input.Book.MarginBPS, input.Book.FeeBPS, input.Book.BufferBPS = current.ReceiptRatio, current.MarginBPS, current.FeeBPS, current.BufferBPS
	}
	if input.Book.Validate(time.Now().Unix()) != nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	targets, err := model.RetailDisplayTargets()
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	rows := []gin.H{}
	for _, product := range input.Book.OrderedProducts() {
		for _, official := range input.Book.Models {
			ceiling := retailprice.Prices{Input: "99999999", Output: "99999999", CacheRead: "99999999", CacheWrite: "99999999", CacheWrite1h: "99999999"}
			policy := retailprice.KeyPolicy{ProductID: product.ID, AcceptFloating: true, Caps: map[string]retailprice.Prices{official.ID: ceiling}, MaxRequestCNY: "99999999", DailyBudgetCNY: "99999999"}
			// Public products need no account allowlist; validation pins their cost binding explicitly.
			group := product.BindingGroup
			if !product.Public {
				group = product.UserGroups[0]
			}
			quote, video, err := input.Book.MakeCatalogQuote(0, group, policy, official, targets.Eligible(product, official.ID), time.Now().Unix())
			if err != nil {
				rows = append(rows, gin.H{"product": product.Name, "model": official.ID, "available": false})
				continue
			}
			rows = append(rows, gin.H{"product": product.Name, "model": official.ID, "available": true, "tiers": quote.Sale, "video": video, "valid_until": quote.ValidUntil})
		}
	}
	c.JSON(200, gin.H{"success": true, "data": rows})
}

// retailPricingManagementError maps internal failure reasons to stable translated management messages.
func retailPricingManagementError(c *gin.Context, err error) {
	message := "Retail pricing configuration is invalid"
	switch err {
	case model.ErrRetailPriceConflict:
		message = "Retail pricing changed. Reload before saving."
	case retailprice.ErrAccess:
		message = "This product or API key is not available to this account"
	}
	common.ApiError(c, common.NewMessage(message))
}

// GetRetailKeyPricing checks ownership even for an unconfigured policy; numeric IDs grant no authority.
func GetRetailKeyPricing(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		retailPricingManagementError(c, retailprice.ErrAccess)
		return
	}
	policy, revision, err := model.GetRetailKeyPolicy(c.GetInt("id"), id)
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true, "data": gin.H{"policy": policy, "revision": revision}})
}

// PutRetailKeyPricing saves a call group at current site prices, or a legacy explicit policy.
// The owner comes only from the authenticated session; revisions prevent concurrent group switches from overwriting each other.
func PutRetailKeyPricing(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		retailPricingManagementError(c, retailprice.ErrAccess)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10)
	var input struct {
		ExpectedRevision int64                  `json:"expected_revision"`
		Policy           *retailprice.KeyPolicy `json:"policy"`
		ProductID        *string                `json:"product_id"`
	}
	if c.ShouldBindJSON(&input) != nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	if input.ProductID != nil {
		if input.Policy != nil {
			retailPricingManagementError(c, retailprice.ErrConfig)
			return
		}
		input.Policy = &retailprice.KeyPolicy{ProductID: *input.ProductID, GroupCurrent: true}
	}
	if input.Policy == nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	if err := model.PutRetailKeyPolicy(c.GetInt("id"), id, input.ExpectedRevision, *input.Policy); err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true})
}

// GetPublicRetailCatalog publishes the default account group's selling prices regardless of session or query parameters.
func GetPublicRetailCatalog(c *gin.Context) {
	writeRetailCatalog(c, retailPublicCatalogGroup, nil, false)
}

// GetRetailCatalog reads the authenticated account group for key configuration and studio model selection.
func GetRetailCatalog(c *gin.Context) {
	var user model.User
	if err := model.DB.Select("id", "group").First(&user, c.GetInt("id")).Error; err != nil {
		retailPricingManagementError(c, retailprice.ErrAccess)
		return
	}
	writeRetailCatalog(c, user.Group, nil, true)
}

// retailCapabilities is only serialized by the admin handler. Public caches must never store route details.
type retailCapabilities struct {
	ImageModels []string           `json:"image_models"`
	Routes      map[string][]gin.H `json:"routes"`
	Kinds       map[string]string  `json:"kinds"`
	MetadataIDs map[string]int     `json:"metadata_ids"`
}

// GetModelCapabilities exposes the bundled model defaults and all configured Chat routes, including private groups.
// AdminAuth is required even when a caller already has access to the public price list.
func GetModelCapabilities(c *gin.Context) {
	if !common.IsRetailSite() {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	details := &retailCapabilities{ImageModels: service.RetailChatImageCatalog(), Routes: make(map[string][]gin.H), Kinds: make(map[string]string), MetadataIDs: make(map[string]int)}
	writeRetailCatalog(c, retailPublicCatalogGroup, details, false)
}

// writeRetailCatalog 按服务端确定的账号组生成销售目录，返回报价时刻供管理页核对有效期。
// @param c 公开目录或登录用户的请求，响应不包含采购资料。
// @param group 由服务端确定的账号组。
// @param details 仅管理员入口传入；公开和用户目录始终传 nil，不能通过 URL 参数开启。
// @param includeProbes 仅登录用户目录需要探测参数，不能根据查询参数或账号组名推断。
func writeRetailCatalog(c *gin.Context, group string, details *retailCapabilities, includeProbes bool) {
	book, version, err := model.GetQuotableRetailPriceBook()
	if err != nil {
		common.ApiError(c, common.NewMessage("Unable to load retail pricing"))
		return
	}
	products := []gin.H{}
	if version == 0 {
		// 尚未发布价表时，仍允许管理员查询内置清单。
		if details != nil {
			c.JSON(200, gin.H{"success": true, "data": details})
			return
		}
		c.JSON(200, gin.H{"success": true, "data": gin.H{"enabled": false, "version": version, "products": products, "display_order_applied": true}})
		return
	}
	targets, err := model.RetailDisplayTargets()
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	imageModes, channels, err := retailCatalogChatImageModes(targets)
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	// 同一份目录跨整点生成时也要使用同一个计价时刻。
	now := time.Now().Unix()
	if details != nil {
		// 管理员需要看到所有受全局型号开关影响的配置；公开目录仍只按请求账号组生成。
		if err := details.loadRoutes(book, version, now, targets, imageModes, channels); err != nil {
			retailPricingManagementError(c, err)
			return
		}
		c.JSON(200, gin.H{"success": true, "data": details})
		return
	}
	for _, p := range book.OrderedProducts() {
		if !p.AllowsGroup(group) {
			continue
		}
		models := []gin.H{}
		for _, official := range book.Models {
			// 没有可用线路时报价一定失败；先筛掉这些组合，避免反复校验整本价表。
			// 对外仍保留空分组，剩下的模型走完整报价校验，不复用其他用户的报价。
			eligible := targets.Eligible(p, official.ID)
			if len(eligible) == 0 {
				continue
			}
			quote, video, quoteErr := book.MakeCatalogQuote(version, group, catalogDisplayPolicy(p.ID, official.ID), official, eligible, now)
			if quoteErr != nil {
				continue
			}
			var imageInput string
			if official.Kind == "" || official.Kind == "text" {
				imageRoutes := 0
				for _, channelID := range quote.Channels {
					mapped := targets[official.ID][channelID]
					allowed, _ := channels[channelID].decision(official.ID, mapped, imageModes[mapped])
					if allowed {
						imageRoutes++
					}
				}
				// A mixed group cannot promise that the selected route will accept the image.
				switch {
				case imageRoutes == 0:
					imageInput = "unsupported"
				case imageRoutes == len(quote.Channels):
					imageInput = "supported"
				default:
					imageInput = "partial"
				}
			}
			sale, base := quote.Sale, quote.Model.Tiers
			// 前端共用模型目录，视频没有 Token 阶梯也必须保持数组契约。
			if sale == nil {
				sale = []retailprice.Tier{}
			}
			if base == nil {
				base = []retailprice.Tier{}
			}
			// Use the same quote for both columns. Only publish the effective sale factor;
			// the underlying route multiplier, fees and procurement data stay private.
			offer := gin.H{
				"id": official.ID, "kind": official.Kind, "official_model": official.OfficialModel,
				"currency": "CNY", "tiers": sale, "video": video, "sale_factor": quote.SaleFactorText(),
				"base_price":  gin.H{"currency": quote.Model.Currency, "tiers": base, "official": quote.Model.PriceMode == "official", "video": quote.Model.Video},
				"valid_until": quote.ValidUntil, "max_input": quote.Model.InputTokenLimit(), "max_output": official.MaxOutput,
				"reference_image": official.Kind == "image" && service.RetailReferenceModel(official.ID),
			}
			if imageInput != "" {
				offer["chat_image_input"] = imageInput
			}
			// 视频按秒报价，没有高峰时段；误发分时表会让客户端展示空的 Token 单价。
			if rule, ok := book.XingTariffs[p.ID][official.ID]; ok && video == nil {
				offer["periods"] = rule.CatalogPeriods(quote, now)
			}
			models = append(models, offer)
		}
		product := gin.H{"id": p.ID, "name": p.Name, "icon": p.Icon, "models": models}
		// 公开价目表只展示售价；登录用户只能取得自己有权调用的商品的并发参数。
		if includeProbes {
			product["probe_concurrency"] = p.ProbeLimit()
		}
		products = append(products, product)
	}
	c.JSON(200, gin.H{"success": true, "data": gin.H{"enabled": book.Enabled, "version": version, "server_time": now, "products": products, "display_order_applied": true}})
}

// catalogDisplayPolicy 仅用于目录展示，不能用展示上限代替客户同意的扣费上限。
func catalogDisplayPolicy(productID, modelID string) retailprice.KeyPolicy {
	ceiling := retailprice.Prices{Input: "99999999", Output: "99999999", CacheRead: "99999999", CacheWrite: "99999999", CacheWrite1h: "99999999"}
	return retailprice.KeyPolicy{ProductID: productID, AcceptFloating: true, Caps: map[string]retailprice.Prices{modelID: ceiling}, MaxRequestCNY: "99999999", DailyBudgetCNY: "99999999"}
}

type chatCatalogChannel struct {
	channel model.Channel
	legacy  []string
}

// decision 将型号策略与出站协议取交集，手动允许也不能绕过路径限制。
func (ch chatCatalogChannel) decision(requested, mapped string, mode model.ChatImageMode) (bool, string) {
	allowed, source := service.RetailChatImageDecision(mapped, mode, ch.legacy)
	if allowed && !service.RetailChatImageProtocol(ch.channel, requested, mapped) {
		return false, "protocol"
	}
	return allowed, source
}

// retailCatalogChatImageModes 批量读取判断所需的字段，不把地址、渠道设置或鉴权参数放入响应。
func retailCatalogChatImageModes(targets model.RetailRouteTargets) (map[string]model.ChatImageMode, map[int]chatCatalogChannel, error) {
	names := make(map[string]struct{})
	ids := make(map[int]struct{})
	for _, routes := range targets {
		for id, mapped := range routes {
			names[mapped] = struct{}{}
			ids[id] = struct{}{}
		}
	}
	modes, err := model.ModelChatImageModes(slices.Collect(maps.Keys(names)))
	if err != nil {
		return nil, nil, err
	}
	legacy := make(map[int]chatCatalogChannel)
	if len(ids) == 0 {
		return modes, legacy, nil
	}
	var channels []model.Channel
	if err := model.DB.Select("id", "setting", "type", "base_url", "settings").Where("id IN ?", slices.Collect(maps.Keys(ids))).Find(&channels).Error; err != nil {
		return nil, nil, err
	}
	for _, ch := range channels {
		var setting dto.ChannelSettings
		// The catalog is read-only. Unlike Channel.GetSetting, it must never repair malformed stored JSON.
		entry := chatCatalogChannel{channel: ch}
		if ch.Setting != nil && common.UnmarshalJsonStr(*ch.Setting, &setting) == nil {
			entry.legacy = setting.RetailChatImageModels
		}
		legacy[ch.Id] = entry
	}
	return modes, legacy, nil
}

// loadRoutes 仅供模型管理员使用。枚举价表中已配置的映射，包括停用、下架或暂时无法报价的引用。
// 路由判定以每个账号组的真实报价为准；不可用线路只标记未参与选路，不推断其协议或模型能力。
func (d *retailCapabilities) loadRoutes(book retailprice.Book, version, now int64, targets model.RetailRouteTargets, modes map[string]model.ChatImageMode, channels map[int]chatCatalogChannel) error {
	names := map[string]bool{}
	for _, item := range book.Models {
		d.Kinds[item.ID] = item.Kind
	}
	for _, p := range book.Products {
		groups := p.UserGroups
		// 公开商品强制绑定采购身份，所有账号共用选路。旧版私有商品则必须按账号组分别计算。
		if p.Public {
			groups = []string{retailPublicCatalogGroup}
		}
		for _, item := range book.Models {
			if item.Kind != "" && item.Kind != "text" {
				continue
			}
			eligible := targets.Eligible(p, item.ID)
			for _, group := range groups {
				var active []int
				if book.Enabled && p.AllowsGroup(group) && len(eligible) > 0 {
					quote, _, err := book.MakeCatalogQuote(version, group, catalogDisplayPolicy(p.ID, item.ID), item, eligible, now)
					if err == nil {
						active = quote.Channels
					}
				}
				for _, route := range p.Routes {
					mapped := route.Models[item.ID]
					if mapped == "" {
						continue
					}
					names[mapped] = true
					allowed, source := false, "inactive"
					if slices.Contains(active, route.ChannelID) {
						allowed, source = channels[route.ChannelID].decision(item.ID, mapped, modes[mapped])
					}
					d.Routes[item.ID] = append(d.Routes[item.ID], gin.H{
						"group_id": p.ID, "group": p.Name, "public": p.Public, "account_group": group, "channel_id": route.ChannelID,
						"upstream": mapped, "allowed": allowed, "source": source,
					})
				}
			}
		}
	}
	// 跳转必须按精确型号定位，不能误编辑同名模式规则；不存在的记录由管理员确认后才新建。
	keys := slices.Collect(maps.Keys(names))
	for start := 0; start < len(keys); start += 500 {
		var rows []model.Model
		if err := model.DB.Select("id", "model_name").Where("name_rule = ? AND model_name IN ?", model.NameRuleExact, keys[start:min(start+500, len(keys))]).Order("id").Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			if names[row.ModelName] && d.MetadataIDs[row.ModelName] == 0 {
				d.MetadataIDs[row.ModelName] = row.Id
			}
		}
	}
	return nil
}
