package controller

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/retail_setting"
	"github.com/gin-gonic/gin"
)

// GetRetailGroupBindings 返回同一版绑定、展示名和同步状态；写入仍使用原始绑定标识。
// @param c 已鉴权的超级管理员请求。
func GetRetailGroupBindings(c *gin.Context) {
	book, version, err := model.GetRetailPriceBook()
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	channels, err := model.RetailBindingChannels()
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	routingChannels := []model.RetailBindingChannel{}
	cfg, err := retail_setting.Load()
	if err == nil && cfg.Enabled {
		routingChannels, err = model.RetailRouteChannels(model.DB, cfg.Group)
	}
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	rateChannels, err := model.RetailRateSiteChannels(model.DB)
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	library, err := model.ReadRetailKeyLibrary(c.Request.Context())
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	keys := library.Keys
	if keys == nil {
		keys = []model.RetailUpstreamKey{}
	}
	groups := []string{}
	for group := range ratio_setting.GetGroupRatioCopy() {
		groups = append(groups, group)
	}
	margins := map[string]int{}
	sources := map[string]int{}
	for _, p := range book.Products {
		if p.Public && !slices.Contains(groups, p.BindingGroup) {
			groups = append(groups, p.BindingGroup)
		}
		if p.Public && p.RateSourceChannelID > 0 {
			sources[p.BindingGroup] = p.RateSourceChannelID
		}
		if p.Public && p.MarginBPS != nil {
			margins[p.BindingGroup] = *p.MarginBPS
		}
	}
	slices.Sort(groups)
	choices := retailTariffChoices(book)
	// 已上架组沿用目录顺序，其余账号组保留字母顺序。绑定数据本身仍按原顺序保存。
	var published []string
	for _, p := range book.OrderedProducts() {
		if p.Public && !slices.Contains(published, p.BindingGroup) {
			published = append(published, p.BindingGroup)
		}
	}
	groups = append(published, slices.DeleteFunc(groups, func(name string) bool {
		return slices.Contains(published, name)
	})...)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"binding_names":        model.RetailBindingNames(book),
		"model_tariff_choices": choices, "inventory_keys": keys,
		"rate_source_channels": sources, "rate_site_by_channel": book.RateSiteByChannel, "rate_channels": rateChannels, "site_feeds": book.SiteFeeds,
		"credential_groups": book.RegisteredGroups(), "version": version, "bindings": book.GroupBindings, "model_sync": book.ModelSync, "sync": book.PublicRateSync,
		"group_margins": margins, "local_groups": groups, "channels": channels, "routing_channels": routingChannels, "server_time": time.Now().Unix(),
		"sale_policy":   retailprice.SalePolicy{ReceiptRatio: book.ReceiptRatio, MarginBPS: book.MarginBPS, FeeBPS: book.FeeBPS, BufferBPS: book.BufferBPS},
		"pricing_ready": len(book.Models) > 0 && len(book.Products) > 0, "pricing_enabled": book.Enabled,
	}})
}

type retailTariffChoice struct {
	Video       bool   `json:"video,omitempty"`
	Product     string `json:"product"`
	ProductName string `json:"product_name"`
	Model       string `json:"model"`
	Enabled     bool   `json:"enabled"`
	Checked     int64  `json:"checked"`
}

// retailTariffChoices 让定价与绑定页面共用同一版本的跟价资格，失效绑定也必须可以关闭。
func retailTariffChoices(book retailprice.Book) []retailTariffChoice {
	choices := []retailTariffChoice{}
	for _, p := range book.Products {
		for _, m := range book.Models {
			rule, on := book.XingTariffs[p.ID][m.ID]
			_, _, _, ok := book.XingTarget(p, m.ID)
			if on || (ok && m.SupportsXingTariff()) {
				choices = append(choices, retailTariffChoice{Video: m.Kind == "video", Product: p.ID, ProductName: p.Name, Model: m.ID, Enabled: on, Checked: rule.Checked})
			}
		}
	}
	return choices
}

// PutRetailGroupBindings re-fetches source values rather than trusting browser-supplied multipliers.
// Disabling sync can be saved during an outage using the last verified group names.
// Credential switches and model abilities are committed with the same version guard.
func PutRetailGroupBindings(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var input struct {
		ExpectedVersion int64                      `json:"expected_version"`
		Bindings        []retailprice.GroupBinding `json:"bindings"`
		Enabled         bool                       `json:"enabled"`
		SalePolicy      *retailprice.SalePolicy    `json:"sale_policy"`
		Supplies        []model.RetailSupplyEdit   `json:"supplies"`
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
	// The supply page can edit sync settings, including model following. Only the inventory publication path may change the mapping.
	if len(input.Supplies) != 0 || len(input.Bindings) != len(book.GroupBindings) {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	seen := make(map[string]bool, len(input.Bindings))
	for _, row := range input.Bindings {
		old := book.Binding(row.LocalGroup, row.ChannelID)
		if old == nil || old.UpstreamGroup != row.UpstreamGroup || seen[row.SyncID()] {
			retailPricingManagementError(c, retailprice.ErrConfig)
			return
		}
		seen[row.SyncID()] = true
	}
	snapshot := book.PublicRateSync.Snapshot
	if slices.ContainsFunc(input.Bindings, func(b retailprice.GroupBinding) bool { return book.RateSiteByChannel[b.ChannelID] == 0 }) {
		fresh, readErr := fetchRetailPublicRates(c.Request.Context())
		if readErr != nil && (input.Enabled || snapshot == nil) {
			common.ApiError(c, readErr)
			return
		}
		if readErr == nil {
			snapshot = fresh
		}
	}
	// The model commits credentials and pricing under one transaction; existing consoles
	// omit supplies and retain their previous bindings-only semantics.
	version, err = model.SaveRetailSupplyConfiguration(c.Request.Context(), input.ExpectedVersion, input.Bindings, input.Enabled, snapshot, c.GetInt("id"), input.SalePolicy, input.Supplies)
	if err != nil {
		if err == model.ErrRetailSupplyGroupName || err == model.ErrRetailSupplyGroupKey || err == model.ErrRetailSupplyGroupIncomplete {
			common.ApiError(c, err)
		} else {
			retailPricingManagementError(c, err)
		}
		return
	}
	model.InitChannelCache()
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"version": version}})
}

// SyncRetailGroupBindings provides an explicit refresh without altering mappings or consent.
func SyncRetailGroupBindings(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	var input struct {
		ExpectedVersion int64 `json:"expected_version"`
	}
	if c.ShouldBindJSON(&input) != nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	err := syncRetailGroupBindings(c.Request.Context(), input.ExpectedVersion)
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// syncRetailGroupBindings commits a failure state before returning errors, closing bound routes immediately.
func syncRetailGroupBindings(ctx context.Context, expected int64) error {
	snapshot, readErr := fetchRetailPublicRates(ctx)
	_, err := model.SyncRetailGroupRates(ctx, expected, snapshot, readErr != nil)
	if err != nil {
		return err
	}
	return readErr
}

// retailRatesHandler uses the existing DB lease so multiple gateway processes do not race to publish feeds.
type retailRatesHandler struct{}

// Type is the stable task/lease namespace for public price synchronization.
func (retailRatesHandler) Type() string { return "retail_group_rates" }

// Enabled requires explicit saved consent and never runs on the hosting site.
func (retailRatesHandler) Enabled() bool {
	if !common.IsRetailSite() {
		return false
	}
	book, _, err := model.GetRetailPriceBook()
	return err == nil && usesLegacyRates(book)
}

// usesLegacyRates 仅在确有绑定读取旧星行报价时才轮询；逐站暂停的来源不会被旧任务继续刷新。
func usesLegacyRates(book retailprice.Book) bool {
	return book.PublicRateSync.Enabled && slices.ContainsFunc(book.GroupBindings, func(b retailprice.GroupBinding) bool { return book.RateSiteByChannel[b.ChannelID] == 0 })
}

// Interval schedules the next check for changes to the published multipliers.
func (retailRatesHandler) Interval() time.Duration { return time.Minute }

// NewPayload deliberately accepts no URLs, credentials or operator-supplied rates.
func (retailRatesHandler) NewPayload() any { return nil }

// Run honors lease cancellation and uses optimistic publication to protect concurrent binding edits.
func (h retailRatesHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	book, version, err := model.GetRetailPriceBook()
	if err == nil && (!common.IsRetailSite() || !usesLegacyRates(book)) {
		err = retailprice.ErrAccess
	}
	if err == nil {
		err = model.UpdateSystemTaskState(task.TaskID, runnerID, nil)
	}
	if err == nil {
		err = syncRetailGroupBindings(ctx, version)
	}
	status := model.SystemTaskStatusSucceeded
	if err != nil {
		status = model.SystemTaskStatusFailed
	}
	finishSystemTaskHandler(task, runnerID, status, nil, err)
}

// LaunchRetailGroup previews or atomically publishes one root-reviewed public group.
func LaunchRetailGroup(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10)
	var in model.RetailGroupLaunch
	if !common.IsRetailSite() || c.ShouldBindJSON(&in) != nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	result, err := model.LaunchRetailGroupKeys(c.Request.Context(), in, c.GetInt("id"), readRetailSiteModelList)
	if err != nil {
		switch err {
		case model.ErrRetailGroupRateConflict, model.ErrRetailGroupExists, model.ErrRetailLaunchPaused, model.ErrRetailSupplyGroupName, model.ErrRetailSupplyGroupKey, model.ErrRetailSupplyGroupIncomplete:
			common.ApiError(c, err)
		case retailprice.ErrExpired:
			common.ApiError(c, common.NewMessage("Upstream rates have expired. Sync the bound rates and preview again."))
		default:
			retailPricingManagementError(c, err)
		}
		return
	}
	if result.Applied {
		model.InitChannelCache()
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

// RenameRetailGroup 从管理员会话取操作者，只接受商品编号、原价表版本和新名称，不接受线路或价格覆盖。
func RenameRetailGroup(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var in struct {
		Version   *int64 `json:"expected_version"`
		ProductID string `json:"product_id"`
		Name      string `json:"name"`
	}
	if !common.IsRetailSite() || c.ShouldBindJSON(&in) != nil || in.Version == nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	version, err := model.RenameRetailGroup(c.Request.Context(), *in.Version, in.ProductID, in.Name, c.GetInt("id"))
	if err == model.ErrRetailGroupNameUsed {
		common.ApiError(c, err)
		return
	}
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"version": version}})
}

// SetRetailGroupFactor 只修改期望版本下指定分组的售价，必须显式传空串才能恢复自动计价。
func SetRetailGroupFactor(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input struct {
		Version   *int64                   `json:"expected_version"`
		ProductID string                   `json:"product_id"`
		Factor    *string                  `json:"fixed_sale_multiplier"`
		Follow    *model.RetailFollowPrice `json:"follow_upstream"`
	}
	if !common.IsRetailSite() || c.ShouldBindJSON(&input) != nil || input.Version == nil || input.Factor == nil {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	version, err := model.SaveRetailGroupPricing(c.Request.Context(), *input.Version, input.ProductID, *input.Factor, input.Follow, c.GetInt("id"))
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"version": version}})
}
