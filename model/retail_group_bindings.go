package model

import (
	"context"
	"errors"
	"maps"
	"net/url"

	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/retail_setting"
	"gorm.io/gorm"
)

// RetailBindingChannel exposes only safe operator labels, never a channel credential.
type RetailBindingChannel struct {
	LibraryID          int    `json:"library_id,omitempty"`
	credentialStamp    string // Keyed concurrency token; never returned as an individual channel field.
	AllowNewCredential bool   `json:"allow_new_credential"`
	ModelSyncSupported bool   `json:"model_sync_supported"`
	ID                 int    `json:"id"`
	Name               string `json:"name"`
	SiteID             int    `json:"site_id"`
	BaseURL            string `json:"base_url"`
	Type               int    `json:"type"`
	Models             string `json:"models"`
	HasKey             bool   `json:"has_key"`
	Status             int    `json:"status"`
	ModelMapping       string `json:"-"` // Internal only: used to compare published and actual upstream model IDs.
}

// RetailBindingChannels lists explicitly authorized Xingxing reseller credentials.
// A matching hostname alone does not enroll a customer-owned or unapproved channel.
func RetailBindingChannels() ([]RetailBindingChannel, error) {
	return retailBindingChannels(DB)
}

// retailBindingChannels uses the caller transaction so newly created groups participate in the same save.
func retailBindingChannels(db *gorm.DB) ([]RetailBindingChannel, error) {
	cfg, err := RetailSupplyConfig(db)
	if err != nil {
		return nil, err
	}
	ids := []int{}
	for _, supply := range cfg.Supplies {
		if supply.Kind == "reseller" {
			ids = append(ids, supply.ChannelID)
		}
	}
	var channels []Channel
	if len(ids) > 0 {
		if err := db.Select("id", "name", "base_url", "type", "group", "retail_site_id", "models", "key", "retail_key_id", "retail_key_target", "channel_info", "status", "model_mapping").Where("id IN ?", ids).Find(&channels).Error; err != nil {
			return nil, err
		}
	}
	owners, err := retailKeyOwners(db, channels)
	if err != nil {
		return nil, err
	}
	result := []RetailBindingChannel{}
	for _, channel := range channels {
		if channel.BaseURL == nil {
			continue
		}
		endpoint, err := url.Parse(*channel.BaseURL)
		if err != nil || endpoint.Scheme != "https" || endpoint.Host != "aixingxing.pro" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || (endpoint.Path != "" && endpoint.Path != "/" && endpoint.Path != "/v1") {
			continue
		}
		// Dedicated customer groups must never become public procurement via this editor.
		groups := strings.Split(channel.Group, ",")
		if !slices.Contains(groups, cfg.Group) || slices.ContainsFunc(groups, func(group string) bool { return strings.HasPrefix(group, "acct_") }) {
			continue
		}
		siteID := channel.RetailSiteID
		if siteID == 0 {
			siteID = channel.Id
		}
		result = append(result, RetailBindingChannel{LibraryID: channel.RetailKeyID, ID: channel.Id, Name: channel.Name, SiteID: siteID, BaseURL: channel.GetBaseURL(), Type: channel.Type, Models: channel.Models, HasKey: channel.hasSupplyKey(owners), Status: channel.Status, ModelMapping: channel.GetModelMapping()})
	}
	return result, nil
}

// RetailRouteChannels exposes eligible supply credentials without their keys.
func RetailRouteChannels(db *gorm.DB, group string) ([]RetailBindingChannel, error) {
	ids, err := retailSupplyIDsIn(db, group)
	if err != nil {
		return nil, err
	}
	var channels []Channel
	if err := db.Where("id IN ?", ids).Order("id").Find(&channels).Error; err != nil {
		return nil, err
	}
	owners, err := retailKeyOwners(db, channels)
	if err != nil {
		return nil, err
	}
	out := []RetailBindingChannel{}
	for _, ch := range channels {
		// A pooled channel cannot guarantee that every credential has the selected upstream tariff.
		if !validRetailSupplySite(ch, group) || !ch.hasSupplyKey(owners) || ch.ChannelInfo.IsMultiKey || strings.ContainsAny(ch.Key, "\r\n") {
			continue
		}
		siteID := ch.RetailSiteID
		if siteID == 0 {
			siteID = ch.Id
		}
		out = append(out, RetailBindingChannel{ID: ch.Id, SiteID: siteID, Name: ch.Name, BaseURL: ch.GetBaseURL(), Type: ch.Type, Models: ch.Models, HasKey: true, Status: ch.Status, ModelMapping: ch.GetModelMapping()})
	}
	return out, nil
}

// registerRetailGroupRate fixes one manual tariff identity for a supplier group across all local products.
// Call inside a price-book transaction. Change the referenced rate's amount to reprice every consumer.
func registerRetailGroupRate(book *retailprice.Book, site int, group, rate string) error {
	if previous := book.SiteGroupRates[site][group]; previous != "" && previous != rate {
		return ErrRetailGroupRateConflict
	}
	if book.SiteGroupRates == nil {
		book.SiteGroupRates = make(map[int]map[string]string)
	}
	if book.SiteGroupRates[site] == nil {
		book.SiteGroupRates[site] = make(map[string]string)
	}
	book.SiteGroupRates[site][group] = rate
	return nil
}

// validateRetailGroupRates enforces procurement ownership for full-book imports as well as group edits.
// Historical routes without a registered upstream group retain their original manual tariff.
func validateRetailGroupRates(tx *gorm.DB, book *retailprice.Book) error {
	groups := book.RegisteredGroups()
	manual := map[int][]string{}
	for _, p := range book.Products {
		for _, r := range p.Routes {
			if book.RateSiteByChannel[r.ChannelID] == 0 && r.RateID != "" && groups[r.ChannelID] != "" && book.Binding(p.BindingGroup, r.ChannelID) == nil {
				manual[r.ChannelID] = append(manual[r.ChannelID], r.RateID)
			}
		}
	}
	if len(manual) == 0 {
		return nil
	}
	var channels []Channel
	if err := tx.Select("id", "retail_site_id").Where("id IN ?", slices.Collect(maps.Keys(manual))).Find(&channels).Error; err != nil {
		return err
	}
	if len(channels) != len(manual) {
		return retailprice.ErrConfig
	}
	for _, ch := range channels {
		site := ch.RetailSiteID
		if site == 0 {
			site = ch.Id
		}
		for _, rate := range manual[ch.Id] {
			if err := registerRetailGroupRate(book, site, groups[ch.Id], rate); err != nil {
				return err
			}
		}
	}
	return nil
}

// mutateRetailPriceBook serializes operator edits and feed updates with request admission.
// A timestamp-only renewal keeps the price version and avoids a full audit copy every minute.
func mutateRetailPriceBook(ctx context.Context, expected int64, actorID int, renewal bool, edit func(*retailprice.Book) error) (int64, error) {
	return mutateRetailPriceBookIn(DB, ctx, expected, actorID, renewal, edit)
}

// mutateRetailPriceBookIn 在同一事务里发布价格和凭据变更；续期仅在实质定价变化时推进版本。
func mutateRetailPriceBookIn(db *gorm.DB, ctx context.Context, expected int64, actorID int, renewal bool, edit func(*retailprice.Book) error) (int64, error) {
	if expected < 0 || actorID < 0 {
		return 0, retailprice.ErrConfig
	}
	var version int64
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		state, err := lockRetailPriceState(tx)
		if err != nil {
			return err
		}
		if state.Version != expected {
			return ErrRetailPriceConflict
		}
		var book retailprice.Book
		if common.UnmarshalJsonStr(state.Payload, &book) != nil {
			return retailprice.ErrConfig
		}
		oldChecks := book.OfficialPriceChecks
		oldObservations := maps.Clone(book.ModelSync)
		oldFactors := map[string]string{}
		for _, p := range book.Products {
			oldFactors[p.ID] = p.FollowSaleMultiplier
		}
		oldTariffs := cloneXingTariffs(book.XingTariffs)
		oldSync := book.PublicRateSync
		oldFeeds := maps.Clone(book.SiteFeeds)
		oldSites := maps.Clone(book.RateSiteByChannel)
		if err := edit(&book); err != nil {
			return err
		}
		now := time.Now().Unix()
		// 续期回调只修改倍率与来源归属，不提交商品或线路。已撤销的旧供应商不能阻止其他站点跟价。
		if !renewal {
			if err := validateRetailGroupRates(tx, &book); err != nil {
				return err
			}
			cfg, err := RetailSupplyConfig(tx)
			if err != nil {
				return err
			}
			for _, product := range book.Products {
				for _, route := range product.Routes {
					if !slices.ContainsFunc(cfg.Supplies, func(s retail_setting.Supply) bool { return s.ChannelID == route.ChannelID }) {
						return retailprice.ErrAccess
					}
				}
			}
		}
		// 跟价和改绑与新报价在同一版本提交。旧组只在自己的上游快照更新时补存倍率。
		factorChanged := false
		for i := range book.Products {
			p := &book.Products[i]
			if p.FollowSaleMultiplier == "" {
				if !renewal || !p.Public || p.Withdrawn || p.RateSourceChannelID == 0 || p.FixedSaleMultiplier != "" {
					continue
				}
				// 成功读取会替换整份快照；失败、暂停和其他站点的续期不能替这个组锁价。
				before, after := oldSync.Snapshot, book.PublicRateSync.Snapshot
				if site := book.RateSiteByChannel[p.RateSourceChannelID]; site != 0 {
					oldFeed, nextFeed := oldFeeds[site], book.SiteFeeds[site]
					if oldFeed.Follow && !nextFeed.Follow {
						continue // 暂停跟价只是冻结已有快照，不代表成功重新取价。
					}
					before, after = oldFeed.Snapshot, nextFeed.Snapshot
				}
				if after == nil || after == before {
					continue
				}
			}
			if err := book.RefreshFollowSaleMultiplier(p); err != nil {
				// 上游故障时保留历史快照；旧组无法生成有效倍率时仍拒绝报价，但不阻塞其他组续期。
				if errors.Is(err, retailprice.ErrExpired) || (p.FollowSaleMultiplier == "" && errors.Is(err, retailprice.ErrConfig)) {
					continue
				}
				return err
			}
			factorChanged = factorChanged || oldFactors[p.ID] != p.FollowSaleMultiplier
		}
		if err := book.Validate(now); err != nil {
			return err
		}
		payload, err := common.Marshal(book)
		if err != nil || len(payload) > 1<<20 {
			return retailprice.ErrConfig
		}
		version = state.Version
		if string(payload) == state.Payload {
			return nil
		}
		// 仅取回时间或发布时刻变化时续期，避免让正在编辑的表单每分钟失效。
		samePrices := renewal && !factorChanged && sameXingTariffs(oldTariffs, book.XingTariffs) && sameSyncTariff(oldSync, book.PublicRateSync) && maps.Equal(oldSites, book.RateSiteByChannel) && maps.EqualFunc(oldFeeds, book.SiteFeeds, func(a, b retailprice.SiteRateFeed) bool {
			return a.URL == b.URL && sameSyncTariff(retailprice.PublicRateSync{Enabled: a.Follow, LastError: a.LastError, Snapshot: a.Snapshot}, retailprice.PublicRateSync{Enabled: b.Follow, LastError: b.LastError, Snapshot: b.Snapshot})
		})
		// 官网任务只替换核验记录时不写入价格历史。完整比对其余字段，
		// 防止把同时发生的基价、有效期或倍率变化误判为普通检查。
		if actorID == 0 && !renewal && !samePrices {
			withoutChecks := book
			withoutChecks.OfficialPriceChecks = oldChecks
			// 同价续期只延长新请求的有效期。对比副本只还原时间，任何单价、暂停或撤价变化仍推进版本。
			withoutChecks.ModelSync = maps.Clone(book.ModelSync)
			for id, observation := range withoutChecks.ModelSync {
				observation.Prices = maps.Clone(observation.Prices)
				for name, price := range observation.Prices {
					old := oldObservations[id].Prices[name]
					if old.Checked > 0 && price.Checked > 0 && now-old.Checked < 1800 {
						price.Checked = old.Checked
						observation.Prices[name] = price
					}
				}
				withoutChecks.ModelSync[id] = observation
			}
			prior, err := common.Marshal(withoutChecks)
			if err != nil {
				return err
			}
			samePrices = string(prior) == state.Payload
		}
		if !samePrices {
			version++
			if err := tx.Create(&RetailPriceVersion{Version: version, Payload: string(payload), ActorID: actorID, CreatedAt: now}).Error; err != nil {
				return err
			}
		}
		// A renewal changes freshness only. Accepted requests already carry their own
		// immutable expiry and sale schedule; no earlier quote gains a longer lifetime.
		return tx.Model(state).Updates(map[string]any{"version": version, "payload": string(payload)}).Error
	})
	return version, err
}

// sameSyncTariff 忽略成功续期的时间戳，但错误恢复、组清单或倍率变化必须产生新版本。
func sameSyncTariff(a, b retailprice.PublicRateSync) bool {
	if a.Enabled != b.Enabled || a.LastError != b.LastError {
		return false
	}
	if a.Snapshot == nil || b.Snapshot == nil {
		return a.Snapshot == b.Snapshot
	}
	return a.Snapshot.Source == b.Snapshot.Source && slices.Equal(a.Snapshot.Groups, b.Snapshot.Groups)
}

// SaveRetailGroupBindings atomically saves mappings, consent and optional resale economics.
// Catalogs, request admission and wallet units remain unchanged before and after first publication.
// Unknown groups and credentials are rejected server-side. Removing a route in use requires first
// removing that route from its product, so deletion cannot restore an obsolete manual cost.
func SaveRetailGroupBindings(ctx context.Context, expected int64, bindings []retailprice.GroupBinding, enabled bool, snapshot *retailprice.PublicRateSnapshot, actorID int, policy ...retailprice.SalePolicy) (int64, error) {
	return saveRetailGroupBindingsIn(DB, ctx, expected, bindings, enabled, snapshot, actorID, policy...)
}

// saveRetailGroupBindingsIn validates route ownership alongside credential edits. Existing site-specific
// bindings can change their model-sync preference without granting the legacy editor control of their Keys.
func saveRetailGroupBindingsIn(db *gorm.DB, ctx context.Context, expected int64, bindings []retailprice.GroupBinding, enabled bool, snapshot *retailprice.PublicRateSnapshot, actorID int, policy ...retailprice.SalePolicy) (int64, error) {
	if actorID <= 0 || len(policy) > 1 {
		return 0, retailprice.ErrConfig
	}
	channels, err := retailBindingChannels(db)
	if err != nil {
		return 0, err
	}
	localGroups := ratio_setting.GetGroupRatioCopy()
	return mutateRetailPriceBookIn(db, ctx, expected, actorID, false, func(book *retailprice.Book) error {
		// Seed from the old routes before replacing them, including the last route being removed.
		// Published call groups can be created independently of legacy account ratio groups.
		for _, product := range book.Products {
			if product.Public {
				localGroups[product.BindingGroup] = 1
			}
		}
		groups := book.RegisteredGroups()
		var syncChannels []RetailBindingChannel
		// 旧供货编辑器只管理星行。保留其无法展示的外站绑定，避免只改毛利时丢失线路。
		for _, old := range book.GroupBindings {
			if book.RateSiteByChannel[old.ChannelID] != 0 && !slices.ContainsFunc(channels, func(c RetailBindingChannel) bool { return c.ID == old.ChannelID }) && !slices.ContainsFunc(bindings, func(b retailprice.GroupBinding) bool {
				return b.ChannelID == old.ChannelID && b.LocalGroup == old.LocalGroup
			}) {
				bindings = append(bindings, old)
			}
		}
		if slices.ContainsFunc(bindings, func(b retailprice.GroupBinding) bool {
			old := book.Binding(b.LocalGroup, b.ChannelID)
			return b.FollowModels && (old == nil || !old.FollowModels || old.UpstreamGroup != b.UpstreamGroup)
		}) {
			// Resolve all opt-ins once; unrelated price edits and opting out do not need the upstream Keys.
			syncChannels, err = RetailRateSiteChannels(db)
			if err != nil {
				return err
			}
		}
		for index, binding := range bindings {
			// 价表可保留旧线路，但已登记库存的采购组只能由库存编辑器修改。
			if pos := slices.IndexFunc(channels, func(ch RetailBindingChannel) bool { return ch.ID == binding.ChannelID }); pos >= 0 && channels[pos].LibraryID > 0 {
				var key RetailUpstreamKey
				if err := db.Select("id", "owner_site_id", "upstream_group").First(&key, channels[pos].LibraryID).Error; err != nil {
					return err
				}
				if key.OwnerSiteID != channels[pos].SiteID {
					return retailprice.ErrAccess
				}
				if key.UpstreamGroup != "" {
					if binding.UpstreamGroup != "" && binding.UpstreamGroup != key.UpstreamGroup {
						return retailprice.ErrConfig
					}
					binding.UpstreamGroup = key.UpstreamGroup
					bindings[index] = binding
				}
			}
			if group := groups[binding.ChannelID]; group != "" && group != binding.UpstreamGroup {
				return retailprice.ErrConfig
			}
			groups[binding.ChannelID] = binding.UpstreamGroup
			old := book.Binding(binding.LocalGroup, binding.ChannelID)
			site := book.RateSiteByChannel[binding.ChannelID]
			if binding.FollowModels && (old == nil || !old.FollowModels || old.UpstreamGroup != binding.UpstreamGroup) {
				// 开启时核实凭据归属；停用线路可预设开关，撤销开关也不应依赖站点仍然在线。
				if !slices.ContainsFunc(syncChannels, func(ch RetailBindingChannel) bool {
					return ch.ID == binding.ChannelID && ch.ModelSyncSupported && (site == 0 || ch.SiteID == site)
				}) {
					return retailprice.ErrAccess
				}
			}
			// A change of consent does not reassign a saved site's upstream group or require a new tariff.
			if site != 0 && old != nil && old.UpstreamGroup == binding.UpstreamGroup {
				continue
			}
			if _, ok := localGroups[binding.LocalGroup]; !ok {
				return retailprice.ErrAccess
			}
			if !slices.ContainsFunc(channels, func(ch RetailBindingChannel) bool { return ch.ID == binding.ChannelID }) {
				return retailprice.ErrAccess
			}
			ch := channels[slices.IndexFunc(channels, func(c RetailBindingChannel) bool { return c.ID == binding.ChannelID })]
			groupSnapshot := snapshot
			if feed, ok := book.SiteFeeds[ch.SiteID]; ok {
				book.RateSiteByChannel[binding.ChannelID] = ch.SiteID
				groupSnapshot = feed.Snapshot
			}
			if groupSnapshot == nil || !slices.ContainsFunc(groupSnapshot.Groups, func(rate retailprice.PublicRate) bool { return rate.Group == binding.UpstreamGroup }) {
				return retailprice.ErrConfig
			}
		}
		for _, previous := range book.GroupBindings {
			if slices.Contains(bindings, previous) {
				continue
			}
			// Reassigning the same pair is intentional and versioned; deleting an in-use
			// binding is refused rather than silently switching it back to manual pricing.
			if slices.ContainsFunc(bindings, func(next retailprice.GroupBinding) bool {
				return next.LocalGroup == previous.LocalGroup && next.ChannelID == previous.ChannelID
			}) {
				continue
			}
			for _, product := range book.Products {
				// Public products buy through their pinned group. Legacy private products use the caller's allowed group.
				if product.BindingGroup != previous.LocalGroup && (product.BindingGroup != "" || !slices.Contains(product.UserGroups, previous.LocalGroup)) {
					continue
				}
				if product.RateSourceChannelID == previous.ChannelID || slices.ContainsFunc(product.Routes, func(route retailprice.Route) bool { return route.ChannelID == previous.ChannelID }) {
					return retailprice.ErrAccess
				}
			}
		}
		// An absent policy preserves older consoles. Explicit values must be validated
		// even for an empty book, whose catalog validation permits initial setup.
		if len(policy) == 1 {
			if err := policy[0].Validate(); err != nil {
				return err
			}
			book.ReceiptRatio = policy[0].ReceiptRatio
			book.MarginBPS, book.FeeBPS, book.BufferBPS = policy[0].MarginBPS, policy[0].FeeBPS, policy[0].BufferBPS
			book.SalePolicyManaged = true
		}
		// Only uninterrupted automatic following inherits observations. Manual overrides and a fresh opt-in start without old pauses.
		for _, old := range book.GroupBindings {
			if !slices.ContainsFunc(bindings, func(next retailprice.GroupBinding) bool {
				return old.LocalGroup == next.LocalGroup && old.ChannelID == next.ChannelID && old.UpstreamGroup == next.UpstreamGroup && old.FollowModels && next.FollowModels
			}) {
				delete(book.ModelSync, old.SyncID())
			}
		}
		book.CredentialGroups = groups
		book.GroupBindings = bindings
		book.PublicRateSync = retailprice.PublicRateSync{Enabled: enabled, Snapshot: snapshot}
		if enabled {
			for _, binding := range bindings {
				if book.RateSiteByChannel[binding.ChannelID] != 0 {
					continue
				} // 逐站快照的失败状态由该站的独立开关和任务管理。
				if _, err := book.BoundRate(binding); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// SyncRetailGroupRates applies a complete feed or marks it unavailable; operator edits win version conflicts.
// A failed read retains the old values for diagnostics only, never for new procurement.
func SyncRetailGroupRates(ctx context.Context, expected int64, snapshot *retailprice.PublicRateSnapshot, failed bool) (int64, error) {
	return mutateRetailPriceBook(ctx, expected, 0, true, func(book *retailprice.Book) error {
		if !book.PublicRateSync.Enabled || len(book.GroupBindings) == 0 {
			return retailprice.ErrAccess
		}
		if failed {
			book.PublicRateSync.LastError = "Unable to read upstream public multipliers"
			return nil
		}
		if snapshot == nil {
			return retailprice.ErrConfig
		}
		previous := book.PublicRateSync.Snapshot
		// A delayed response must not roll a newer snapshot back, including when its prices match.
		if previous != nil && (snapshot.FetchedAt < previous.FetchedAt || snapshot.UpdatedAt < previous.UpdatedAt) {
			return ErrRetailPriceConflict
		}
		book.PublicRateSync.Snapshot = snapshot
		book.PublicRateSync.LastError = ""
		return nil
	})
}
