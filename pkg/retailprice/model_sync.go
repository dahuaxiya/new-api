package retailprice

import (
	"slices"
	"strconv"
)

// SupplyPrice 保存上次核验的分档。空档位是撤价标记，防止回退到无关的官方价格。
type SupplyPrice struct {
	Checked int64  `json:"checked"`
	Tiers   []Tier `json:"tiers"`
}

// ModelSyncState 将模型清单与单价绑定到同一条线路，随改绑一起清除。
type ModelSyncState struct {
	Source         string                 `json:"price_source,omitempty"`
	Group          string                 `json:"price_group,omitempty"`
	Prices         map[string]SupplyPrice `json:"prices,omitempty"`
	Missing        []string               `json:"missing,omitempty"`
	Paused         []string               `json:"paused,omitempty"`
	Pending        []string               `json:"pending,omitempty"`
	Failure        string                 `json:"failure,omitempty"`
	PendingReasons map[string]string      `json:"pending_reasons,omitempty"`
	Failed         bool                   `json:"failed,omitempty"`
}

// SyncID isolates observations for local groups sharing one credential.
func (b GroupBinding) SyncID() string { return strconv.Itoa(b.ChannelID) + ":" + b.LocalGroup }

// ApplyModelList updates only the generated group product. Existing tariffs, permissions and aliases
// belong to the operator. Empty or failed reads never count as evidence that a model disappeared.
// The returned public names must be added to channel abilities in the same transaction.
func (b *Book) ApplyModelList(binding GroupBinding, upstream []string, mapping map[string]string, now int64) []string {
	return b.ApplyPricedModelList(binding, upstream, mapping, now, "", nil)
}

// ApplyPricedModelList 仅发布当前凭据确实能访问的模型。价格读取失败时调用方传空清单，
// 保留上次完整观察；成功读取后，无法定价的新增模型会在下一轮自动重试。
func (b *Book) ApplyPricedModelList(binding GroupBinding, upstream []string, mapping map[string]string, now int64, source string, tariffs map[string][]Tier) []string {
	if !binding.FollowModels {
		return nil
	}
	if b.ModelSync == nil {
		b.ModelSync = map[string]ModelSyncState{}
	}
	key := binding.SyncID()
	old := b.ModelSync[key]
	state := ModelSyncState{Source: old.Source, Group: old.Group, Prices: old.Prices}

	present := map[string]bool{}
	for _, id := range upstream {
		present[id] = true
	}
	prices := map[string]Model{}
	builtIn := map[string]Model{}
	existing := map[string]bool{}
	for _, m := range OfficialModels() {
		builtIn[m.ID] = m
		prices[m.ID] = m
	}
	for _, m := range b.Models {
		prices[m.ID] = m
		existing[m.ID] = true
	}
	id := OfficialProductID(binding.LocalGroup)
	p := Product{ID: id, Name: binding.LocalGroup, BindingGroup: binding.LocalGroup, Public: true}
	// 已迁移的公开组可能保留手工商品 ID。优先使用它，避免同步时生成另一件同名商品。
	pi := slices.IndexFunc(b.Products, func(v Product) bool {
		return v.Public && v.RateSourceChannelID != 0 && v.BindingGroup == binding.LocalGroup
	})
	if pi < 0 {
		pi = slices.IndexFunc(b.Products, func(v Product) bool { return v.ID == id })
	}
	if pi >= 0 {
		p = b.Products[pi]
	}
	// Never upgrade legacy private access or a renamed/custom product by inference.
	if p.BindingGroup != binding.LocalGroup {
		old.Failed = true
		b.ModelSync[key] = old
		return nil
	}
	ri := slices.IndexFunc(p.Routes, func(v Route) bool { return v.ChannelID == binding.ChannelID })
	// 已独立配置路由的组只自动更新已选线路的模型。
	if p.RateSourceChannelID != 0 && ri < 0 {
		return nil
	}
	if len(upstream) == 0 {
		old.Failed = true
		b.ModelSync[key] = old
		return nil
	}
	route := Route{ChannelID: binding.ChannelID, Models: map[string]string{}}
	if ri >= 0 {
		route = p.Routes[ri]
	}
	// 先更新存量单价，再判断路由是否已存在，否则已上架的模型永远收不到调价。
	if source != "" {
		state.Source, state.Group, state.Prices = source, binding.UpstreamGroup, map[string]SupplyPrice{}
		if old.Source == source && old.Group == binding.UpstreamGroup {
			for name, price := range old.Prices {
				// 首次缺失不能续期，也不能提前撤价。保留原核验时间，仍受有效期限制。
				if route.Models[name] == name {
					state.Prices[name] = price
				}
			}
		}
		for _, name := range upstream {
			m, known := prices[name]
			_, special := b.XingTariffs[p.ID][name]
			if special || (known && ((m.Kind != "" && m.Kind != "text") || m.OfficialModel != name)) || (ChannelMapping{values: mapping}).Target(name) != name || (route.Models[name] != "" && route.Models[name] != name) {
				continue
			}
			tiers := tariffs[name]
			if len(tiers) == 0 {
				if _, tracked := state.Prices[name]; tracked {
					state.Prices[name] = SupplyPrice{}
					state.Pending = append(state.Pending, name)
				}
				continue
			}
			// 新目录项只提供模型身份和本站限额。实际报价必须重新匹配分组快照，不能跨站借价。
			if !known {
				m = Model{ID: name, OfficialModel: name, Kind: "text", MaxInput: 200000, MaxOutput: 32768}
			}
			m = withSupplyPrice(m, source, SupplyPrice{Checked: now, Tiers: tiers})
			prices[name] = m
			state.Prices[name] = SupplyPrice{Checked: now, Tiers: m.Tiers}
		}
	}
	recognized := map[string]bool{}
	abilities := []string{}
	for public, target := range route.Models {
		if price, ok := prices[public]; ok && price.VerifiedAt <= now && price.ValidUntil > now && present[target] {
			recognized[target] = true
		}
	}
	for _, name := range upstream {
		if recognized[name] {
			continue
		}
		m, ok := prices[name]
		target := (ChannelMapping{values: mapping}).Target(name)
		// Only new routes need an explicit supported modality. Historical routes keep their contract.
		requiresPrice := m.PriceMode == "upstream" || (source != "" && route.Models[name] == "")
		if (requiresPrice && len(state.Prices[name].Tiers) == 0) || !ok || (m.Kind != "text" && m.Kind != "image") || m.OfficialModel != name || m.VerifiedAt > now || m.ValidUntil <= now || target != name || (route.Models[name] != "" && route.Models[name] != name) {
			state.Pending = append(state.Pending, name)
			continue
		}
		if !existing[name] {
			// 目录自带的官方价仍可供不跟价的其他线路使用，不能用首个供应商的价格覆盖。
			if original, found := builtIn[name]; found {
				m = original
			}
			b.Models = append(b.Models, m)
			existing[name] = true
		}
		route.Models[name] = name
	}
	for public, target := range route.Models {
		// 跟价视频由独立的插件合同判断供货，不能把通用目录省略的异步任务记为失联。
		// 不在此新增能力；缺失、过期或改绑的合同仍由实时选路拒绝。
		if rule, ok := b.XingTariffs[p.ID][public]; ok && IsXingVideo(public) && rule.Channel == binding.ChannelID && rule.Group == binding.UpstreamGroup && rule.Model == target {
			continue
		}
		if present[target] {
			abilities = append(abilities, public)
			continue
		}
		state.Missing = append(state.Missing, target)
		if slices.Contains(old.Missing, target) || slices.Contains(old.Paused, target) {
			state.Paused = append(state.Paused, target)
		}
	}
	// Keep operator mappings even for paused models so a confirmed return is reversible.
	for _, list := range []*[]string{&state.Missing, &state.Paused, &state.Pending} {
		slices.Sort(*list)
		*list = slices.Compact(*list)
	}
	// 公开价表中有行但没有可用档位，表示合同不支持或有歧义；与完全缺行区分。
	if source != "" && len(state.Pending) > 0 {
		state.PendingReasons = make(map[string]string, len(state.Pending))
		for _, name := range state.Pending {
			tiers, listed := tariffs[name]
			switch {
			case !listed:
				state.PendingReasons[name] = "missing"
			case len(tiers) == 0:
				state.PendingReasons[name] = "unsupported_billing"
			default:
				state.PendingReasons[name] = "model_conflict"
			}
		}
	}
	for name := range state.Prices {
		if route.Models[name] != name {
			delete(state.Prices, name)
		}
	}
	b.ModelSync[key] = state
	if len(route.Models) > 0 {
		if ri < 0 {
			p.Routes = append(p.Routes, route)
		}
		if pi < 0 {
			b.Products = append(b.Products, p)
		} else {
			b.Products[pi] = p
		}
	}
	slices.Sort(abilities)
	return abilities
}

// withSupplyPrice 生成独立的报价副本，保留站点原有准入限额。三次轮询未能续期则停止接单。
func withSupplyPrice(m Model, source string, price SupplyPrice) Model {
	m.MaxInput = m.InputTokenLimit()
	m.PriceMode, m.Currency, m.Source = "upstream", "USD", source
	m.VerifiedAt, m.ValidUntil = price.Checked, price.Checked+1800
	m.Tiers = slices.Clone(price.Tiers)
	return m
}

// supplyTariff 只接受本组、当前站点和原始模型名一致的报价。即使存在全局目录项，
// 上游独有模型也必须有自己的有效价格；已撤价的线路不能沿用全局基价。
func (b Book) supplyTariff(p Product, route Route, m Model, now int64) (Model, bool) {
	fallback := m.PriceMode != "upstream" && m.ValidUntil > now
	binding := b.Binding(p.BindingGroup, route.ChannelID)
	if binding == nil || !binding.FollowModels || !p.Public {
		return m, fallback
	}
	state := b.ModelSync[binding.SyncID()]
	price, ok := state.Prices[m.ID]
	if !ok {
		return m, fallback
	}
	if state.Group != binding.UpstreamGroup || route.Models[m.ID] != m.ID || m.ID != m.OfficialModel || (m.Kind != "" && m.Kind != "text") || price.Checked <= 0 || price.Checked > now || now-price.Checked >= 1800 || len(price.Tiers) == 0 || len(price.Tiers) > 2 {
		return Model{}, false
	}
	origin := RateFeedOrigin(state.Source)
	if origin == "" || origin+"/api/pricing" != state.Source {
		return Model{}, false
	}
	if site := b.RateSiteByChannel[route.ChannelID]; site != 0 && RateFeedOrigin(b.SiteFeeds[site].URL) != origin {
		return Model{}, false
	}
	// 持久化快照也是输入边界，损坏的价格不能进入预扣或结算。
	last := 0
	for _, tier := range price.Tiers {
		if tier.UpTo <= last || tier.UpTo > 2000000 {
			return Model{}, false
		}
		last = tier.UpTo
		for i, raw := range tier.Prices.Values() {
			v, err := Amount(raw)
			if err != nil || (i < 2 && !v.IsPositive()) {
				return Model{}, false
			}
		}
	}
	if last < m.InputTokenLimit() {
		return Model{}, false
	}
	return withSupplyPrice(m, state.Source, price), true
}
