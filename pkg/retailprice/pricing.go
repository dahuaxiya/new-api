// Package retailprice implements an explicitly CNY-denominated retail contract.
// It never changes the USD semantics of the existing billing expression engine.
package retailprice

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/shopspring/decimal"
)

// SiteOutputLimit 是零售价表和请求入口共用的上界，实际报价还要按具体模型校验。
const SiteOutputLimit = 1_000_000

var (
	ErrConfig     = errors.New("retail_price_configuration_invalid")
	ErrExpired    = errors.New("retail_price_expired")
	ErrAccess     = errors.New("retail_product_not_allowed")
	ErrCap        = errors.New("retail_price_cap_exceeded")
	ErrBudget     = errors.New("retail_budget_exceeded")
	ErrUsage      = errors.New("retail_usage_requires_review")
	amountPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})(\.[0-9]{1,8})?$`)
	iconPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}(\.Color)?$`)
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{1,100}$`)
)

// ConfigRule identifies the rejected price-book rule without retaining tariff values or supplier names.
// Error deliberately preserves the legacy public text; only diagnostic logs should use the rule.
type ConfigRule string

// Error keeps management endpoints from accidentally exposing the internal rule.
func (r ConfigRule) Error() string { return ErrConfig.Error() }

// Unwrap keeps existing configuration error handling compatible with rule-specific failures.
func (r ConfigRule) Unwrap() error { return ErrConfig }

// BudgetRule 记录拒绝请求的金额约束；旧接口仍可按 ErrBudget 识别这类拒绝。
type BudgetRule string

const (
	RequestBudget BudgetRule = "request_spending_limit"
	DailyBudget   BudgetRule = "daily_spending_limit"
)

// Error 保留已有公开错误码，不在日志中附带账户金额。
func (r BudgetRule) Error() string { return ErrBudget.Error() }

// Unwrap 让现有调用方继续用 errors.Is 匹配金额预算不足。
func (r BudgetRule) Unwrap() error { return ErrBudget }

// OutputLimitError 表示报价因请求的输出 token 超过模型上限而拒绝。
// 调用方可保留既有预算错误语义，或按请求协议提示对应字段。
type OutputLimitError struct {
	MaxOutput int
}

// Error 返回预算错误码，供沿用既有错误文案的调用方使用。
func (e *OutputLimitError) Error() string { return ErrBudget.Error() }

// Unwrap 保留既有预算错误分类，供尚未区分具体字段的调用方匹配。
func (e *OutputLimitError) Unwrap() error { return ErrBudget }

// Prices contains all supported text billing categories, in currency / 1M tokens.
// Explicit zero is different from an omitted price; empty values are rejected.
type Prices struct {
	Input        string `json:"input"`
	Output       string `json:"output"`
	CacheRead    string `json:"cache_read"`
	CacheWrite   string `json:"cache_write"`
	CacheWrite1h string `json:"cache_write_1h"`
}

// Tier applies to the whole request based on total input context, including cache.
type Tier struct {
	UpTo   int    `json:"up_to"`
	Prices Prices `json:"prices"`
}

// Model freezes an official tariff and an explicit currency; aliases must be mapped by the operator.
type Model struct {
	PriceMode string `json:"price_mode,omitempty"` // upstream 仅标记目录身份，新报价必须匹配线路快照。
	// Kind distinguishes text completion from text-only image generation. Empty preserves existing books.
	Kind          string       `json:"kind,omitempty"`
	ID            string       `json:"id"`
	OfficialModel string       `json:"official_model"`
	Currency      string       `json:"currency"`
	Source        string       `json:"source"`
	VerifiedAt    int64        `json:"verified_at"`
	ValidUntil    int64        `json:"valid_until"`
	MaxInput      int          `json:"max_input,omitempty"` // 未设置时沿用末档价格覆盖的输入范围。
	MaxOutput     int          `json:"max_output"`
	Tiers         []Tier       `json:"tiers"`
	Video         *VideoTariff `json:"video,omitempty"`
}

// OfficialPriceCheck retains the last verified source observation separately from the
// live tariff, so large changes can be reviewed without changing prices charged to users.
type OfficialPriceCheck struct {
	CheckedAt        int64  `json:"checked_at"`
	LatestVerifiedAt int64  `json:"latest_verified_at,omitempty"`
	LatestValidUntil int64  `json:"latest_valid_until,omitempty"`
	ChangeBPS        int    `json:"change_bps,omitempty"`
	Reason           string `json:"reason,omitempty"`
	Pending          bool   `json:"pending,omitempty"`
	LatestTiers      []Tier `json:"latest_tiers,omitempty"`
}

// InputTokenLimit 返回请求准入的估算输入上限；旧价表仍使用最后一档边界。
// @return 文本或图片模型的输入 Token 上限，视频及无价格档位的模型返回零。
func (m Model) InputTokenLimit() int {
	if m.MaxInput > 0 {
		return m.MaxInput
	}
	if len(m.Tiers) == 0 {
		return 0
	}
	return m.Tiers[len(m.Tiers)-1].UpTo
}

// VideoTariff 保存按分辨率计价的每秒价格，独立于 Token 阶梯。
type VideoTariff struct {
	MaxDuration int               `json:"max_duration"`
	Prices      map[string]string `json:"prices"`
}

// VideoRequest 是服务端验证并冻结的单次视频规格。
type VideoRequest struct {
	Duration    int    `json:"duration"`
	Resolution  string `json:"resolution"`
	AspectRatio string `json:"aspect_ratio"`
}

// Validate 将视频参数限制在已核实的 Grok 协议范围内，禁止未知规格参与计费。
func (v VideoRequest) Validate() error {
	if v.Duration < 1 || v.Duration > 15 || !slices.Contains([]string{"480p", "720p", "1080p"}, v.Resolution) || !slices.Contains([]string{"16:9", "9:16", "1:1", "4:3", "3:4", "3:2", "2:3"}, v.AspectRatio) {
		return ErrUsage
	}
	return nil
}

// Rate is an account-specific upstream group multiplier, imported independently of official tariffs.
type Rate struct {
	ID           string `json:"id"`
	Multiplier   string `json:"multiplier"`
	VerifiedAt   int64  `json:"verified_at"`
	ValidUntil   int64  `json:"valid_until"`
	UntilChanged bool   `json:"until_changed,omitempty"` // 仅管理员显式选用，遗漏截止时间仍视为无效。
}

// ActiveAt 判断采购倍率在指定 Unix 秒是否可用。长期报价必须显式声明且不带截止日期。
func (r Rate) ActiveAt(now int64) bool {
	if r.UntilChanged {
		return r.ValidUntil == 0
	}
	return r.ValidUntil > now
}

// Route binds one supplier group credential to a channel and an explicit upstream model name.
type Route struct {
	LibraryID int               `json:"library_id,omitempty"` // 业务上选择的库存 Key。ChannelID 供实际分发和历史结算使用。
	ChannelID int               `json:"channel_id"`
	RateID    string            `json:"rate_id"`
	Models    map[string]string `json:"models"`
}

// MaxProbeConcurrency 取单账号本地隔离测试覆盖的最大在途数，不代表供应商能承受该并发。
const MaxProbeConcurrency = 102

// Product defines independently authorized sales access and equivalent procurement routes.
type Product struct {
	Icon             string `json:"icon,omitempty"`              // Empty keeps automatic brand detection as models change.
	ProbeConcurrency int    `json:"probe_concurrency,omitempty"` // 旧版未设置时按稳定商品 ID 选择默认值。
	// 跟随定价时保存本版客户倍率；采购成本仍使用原始精度。旧组缺少此字段时，新报价按相同精度计算。
	FollowSaleMultiplier string   `json:"follow_sale_multiplier,omitempty"`
	FixedSaleMultiplier  string   `json:"fixed_sale_multiplier,omitempty"` // 留空沿用已有定价规则，采购倍率仍逐线路校验。
	Withdrawn            bool     `json:"withdrawn,omitempty"`             // 只控制该商品的新请求，不改变共享线路或账号分组。
	WithdrawnModels      []string `json:"withdrawn_models,omitempty"`      // 按公开模型名独立下架；供货消失后仍保留，避免下次同步重新开售。
	RateSourceKeyID      int      `json:"rate_source_key_id,omitempty"`
	RateSourceChannelID  int      `json:"rate_source_channel_id,omitempty"` // 旧组为 0，继续按原有报价规则。
	MarginBPS            *int     `json:"margin_bps,omitempty"`             // Nil products inherit the site margin, including every historical product.
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Public               bool     `json:"public,omitempty"`
	BindingGroup         string   `json:"binding_group,omitempty"`
	UserGroups           []string `json:"user_groups"`
	Routes               []Route  `json:"routes"`
}

// ProbeLimit 返回单账号在此分组的探测并发，不限制普通对话或一次选中的模型数。
// @return 显式设置优先；只有实测过的原始商品默认四路，重命名不能把默认值转给同名组。
func (p Product) ProbeLimit() int {
	if p.ProbeConcurrency > 0 {
		return p.ProbeConcurrency
	}
	if p.ID == OfficialProductID("gpt-normal") {
		return 4
	}
	return 1
}

// AllowsGroup checks sales access only; procurement uses BindingGroup, not the customer's account group.
// Missing public on historical books retains their explicit account-group restrictions.
func (p Product) AllowsGroup(group string) bool {
	return !p.Withdrawn && (p.Public || slices.Contains(p.UserGroups, group))
}

// ModelWithdrawn 按公开名判断手动下架，所有备用线路共用该决定，不影响同一上游的其他别名。
func (p Product) ModelWithdrawn(name string) bool {
	return slices.Contains(p.WithdrawnModels, name)
}

// RegisteredGroups returns the upstream identity independently of any customer route.
// Older books carry the same identity on their routes until the next bindings save.
func (b Book) RegisteredGroups() map[int]string {
	groups := make(map[int]string, len(b.CredentialGroups))
	for id, group := range b.CredentialGroups {
		groups[id] = group
	}
	for _, binding := range b.GroupBindings {
		if groups[binding.ChannelID] == "" {
			groups[binding.ChannelID] = binding.UpstreamGroup
		}
	}
	return groups
}

// Book stores an immutable pricing version. Wallet conversion is explicit and never a display FX rate.
type Book struct {
	OfficialPriceChecks             map[string]OfficialPriceCheck `json:"official_price_checks,omitempty"`
	OfficialPriceReviewThresholdBPS int                           `json:"official_price_review_threshold_bps,omitempty"`
	// 分组与模型双重隔离；客户端发布普通价表不能覆盖跟价授权。
	XingTariffs             map[string]map[string]XingTariff `json:"xing_model_tariffs,omitempty"`
	UnavailableRateChannels map[int]bool                     `json:"-"` // 请求时按当前供货授权计算，禁止从客户端价表导入。
	// 手工采购价按上游站点和分组登记。线路引用同一费率表项，更新金额即对所有引用生效。
	SiteFeeds         map[int]SiteRateFeed      `json:"site_rate_feeds,omitempty"`
	RateSiteByChannel map[int]int               `json:"rate_site_by_channel,omitempty"`
	SiteGroupRates    map[int]map[string]string `json:"site_group_rates,omitempty"`
	CredentialGroups  map[int]string            `json:"credential_groups,omitempty"`
	ModelSync         map[string]ModelSyncState `json:"model_sync,omitempty"`
	SalePolicyManaged bool                      `json:"sale_policy_managed,omitempty"`
	GroupBindings     []GroupBinding            `json:"group_bindings,omitempty"`
	PublicRateSync    PublicRateSync            `json:"public_rate_sync"`
	Enabled           bool                      `json:"enabled"`
	WalletCNYPerUnit  string                    `json:"wallet_cny_per_unit"`
	ReceiptRatio      string                    `json:"receipt_ratio"`
	MarginBPS         int                       `json:"margin_bps"`
	FeeBPS            int                       `json:"fee_bps"`
	BufferBPS         int                       `json:"buffer_bps"`
	Models            []Model                   `json:"models"`
	Products          []Product                 `json:"products"`
	// 仅存管理员排过序的产品 ID。保留 Products 的发布顺序供路由和恢复默认使用。
	GroupDisplayOrder []string `json:"group_display_order,omitempty"`
	Rates             []Rate   `json:"rates"`
}

// OrderedProducts 返回展示副本。已下架的 ID 自动跳过，新组跟随最后一个同类组。
func (b Book) OrderedProducts() []Product {
	official := make(map[string]string, len(b.Models))
	for _, m := range b.Models {
		official[m.ID] = m.OfficialModel
	}
	byID := make(map[string]Product, len(b.Products))
	rank := make(map[string]int, len(b.Products))
	for _, product := range b.Products {
		byID[product.ID] = product
		rank[product.ID] = productModelTypePriority(product, official)
	}
	ordered := make([]Product, 0, len(b.Products))
	seen := make(map[string]bool, len(b.Products))
	for _, id := range b.GroupDisplayOrder {
		if product, ok := byID[id]; ok && !seen[id] {
			ordered = append(ordered, product)
			seen[id] = true
		}
	}
	for _, product := range b.Products {
		if seen[product.ID] {
			continue
		}
		// 手动顺序可能已打散同类，不能对整个数组重新排序。全新类型插入第一个
		// 默认优先级更低的组之前，同类则始终按原发布顺序追加。价表最多 100 组。
		at := len(ordered)
		for i, current := range ordered {
			if rank[current.ID] == rank[product.ID] {
				at = i + 1
			} else if rank[current.ID] > rank[product.ID] && i < at {
				at = i
			}
		}
		ordered = slices.Insert(ordered, at, product)
	}
	return ordered
}

var displayFamilies = [...]string{"gpt", "claude", "gemini", "grok", "deepseek", "kimi", "glm", "qwen"}

// familyRank 兼容大小写及带中文描述的分组名，未识别的名称排在最后。
func familyRank(name string) int {
	name = strings.ToLower(name)
	for priority, family := range displayFamilies {
		if strings.Contains(name, family) {
			return priority
		}
	}
	return len(displayFamilies)
}

// productModelTypePriority 优先识别组名。通用组名按模型推断，多个系列取最小序号，避免 map 遍历顺序影响结果。
func productModelTypePriority(product Product, official map[string]string) int {
	rank := familyRank(product.Name)
	if rank < len(displayFamilies) {
		return rank
	}
	for _, route := range product.Routes {
		for id := range route.Models {
			rank = min(rank, familyRank(official[id]), familyRank(id))
		}
	}
	return rank
}

// ModelMapping 的来源是客户端实际发送的名称，目标是当前分组的公开销售模型。
type ModelMapping struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

// KeyPolicy selects a call group; legacy explicit limits remain readable for existing clients.
type KeyPolicy struct {
	// GroupCurrent uses the site's current group prices with no customer-entered
	// price ceilings or budgets. Wallet and token quota enforcement remain mandatory.
	GroupCurrent bool `json:"group_current,omitempty"`
	// 保留用户编辑的顺序，并在保存时识别同一来源的重复配置。
	ModelMappings []ModelMapping `json:"model_mappings,omitempty"`
	// StudioCurrent is restricted to session-only studio identities by the model layer.
	// It follows current prices while retaining positive per-request and daily budgets.
	StudioCurrent  bool              `json:"studio_current,omitempty"`
	ProductID      string            `json:"product_id"`
	AcceptFloating bool              `json:"accept_floating"`
	Caps           map[string]Prices `json:"caps"`
	MaxRequestCNY  string            `json:"max_request_cny"`
	DailyBudgetCNY string            `json:"daily_budget_cny"`
}

// ImageInputPrices records the two reference-image rates per million tokens at order time.
type ImageInputPrices struct {
	Input  string `json:"input"`
	Cached string `json:"cached"`
}

// Quote freezes customer prices and the wallet conversion before procurement.
type Quote struct {
	// RelayOwner 只标识执行同步请求的进程，用于识别已退出的请求，不参与定价。
	RelayOwner   string        `json:"relay_owner,omitempty"`
	Video        *VideoRequest `json:"video,omitempty"`
	VideoUnitCNY string        `json:"video_unit_cny,omitempty"`
	// VideoModel 固定首选线路的上游名称，后台恢复不再读取可能已修改的模型映射。
	VideoModel string `json:"video_model,omitempty"`
	// SaleFactor carries the quoted customer multiplier into optional tool fees without rounding it again.
	SaleFactor decimal.Decimal `json:"-"`
	// 预扣时核对映射的版本和目标，结算只使用冻结的实际模型及其价格。
	MappingRevision int64  `json:"-"`
	MappingSource   string `json:"-"`
	// GroupMultiplier is the group rate before margin and fees; tool prices use SaleFactor instead.
	GroupMultiplier string `json:"group_multiplier,omitempty"`
	// ClientOutputLimit distinguishes an explicit request from a model or budget bound on new quotes.
	ClientOutputLimit int `json:"client_output_limit,omitempty"`
	// 仅新搜索报价保存基础单价和销售倍率；旧报价不得从当前价表补算。
	SearchBaseCNY    string             `json:"search_base_cny,omitempty"`
	SearchSaleFactor string             `json:"search_sale_factor,omitempty"`
	SearchUnitCNY    string             `json:"search_unit_cny,omitempty"`
	SearchLimit      int                `json:"search_limit,omitempty"`
	ImageToolBaseCNY string             `json:"image_tool_base_cny,omitempty"` // 工具请求报价时的原价；旧报价不从现价补算。
	ImageToolUnitCNY string             `json:"image_tool_unit_cny,omitempty"`
	ImageToolLimit   int                `json:"image_tool_limit,omitempty"`
	Version          int64              `json:"version"`
	ProductID        string             `json:"product_id"`
	Model            Model              `json:"model"`
	Sale             []Tier             `json:"sale"`
	ImageInputSale   []ImageInputPrices `json:"image_input_sale,omitempty"`
	WalletCNYPerUnit string             `json:"wallet_cny_per_unit"`
	ValidUntil       int64              `json:"valid_until"`
	OutputLimit      int                `json:"output_limit"`
	// ActualTextUsage freezes the settlement contract; older orders keep the contract they accepted.
	ActualTextUsage     bool   `json:"actual_text_usage,omitempty"`
	RequestCapCNY       string `json:"request_cap_cny,omitempty"`
	DailyCapCNY         string `json:"daily_cap_cny,omitempty"`
	EstimatedTextHold   bool   `json:"estimated_text_hold,omitempty"` // 冻结结算方式，旧账单默认按原预留上限结算。
	ReservedInputTokens int    `json:"reserved_input_tokens,omitempty"`
	ReservedCNY         string `json:"reserved_cny"`
	InputLimit          int    `json:"input_limit,omitempty"`
	Channels            []int  `json:"channels"`
}

// Amount parses bounded decimal money without accepting exponents or silently rounding invalid inputs.
func Amount(raw string) (decimal.Decimal, error) {
	if !amountPattern.MatchString(raw) {
		return decimal.Zero, ErrConfig
	}
	value, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Zero, ErrConfig
	}
	return value, nil
}

// FixedFactor 只接受大于零且不超过 100 的十进制售价倍率，沿用金额字段的八位小数精度。
func FixedFactor(raw string) (decimal.Decimal, error) {
	factor, err := Amount(raw)
	if err != nil || !factor.IsPositive() || factor.GreaterThan(decimal.NewFromInt(100)) {
		return decimal.Zero, ErrConfig
	}
	return factor, nil
}

// SaleFactorText 返回冻结倍率的有效数字；不补尾零，也不重新舍入历史报价。
func (q Quote) SaleFactorText() string {
	return q.SaleFactor.String()
}

// SavedGroupFactor 接受已核实的销售倍率并四舍五入到千分位。拒绝舍入为零的售价。
func SavedGroupFactor(factor decimal.Decimal) (string, error) {
	rounded, err := roundedGroupFactor(factor)
	if err != nil {
		return "", err
	}
	return rounded.String(), nil
}

// roundedGroupFactor 是分组销售倍率的精度边界。采购成本不经此入口。
func roundedGroupFactor(factor decimal.Decimal) (decimal.Decimal, error) {
	rounded := factor.Round(3)
	if !rounded.IsPositive() || !amountPattern.MatchString(rounded.String()) {
		return decimal.Zero, ErrConfig
	}
	return rounded, nil
}

// NormalizeFixedGroupFactor 在分组写入口统一处理输入；历史快照仍可使用原始精度读取。
func NormalizeFixedGroupFactor(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	factor, err := FixedFactor(raw)
	if err != nil {
		return "", err
	}
	return SavedGroupFactor(factor)
}

// Values returns the stable ordering shared by pricing, comparison, and settlement.
func (p Prices) Values() []string {
	return []string{p.Input, p.Output, p.CacheRead, p.CacheWrite, p.CacheWrite1h}
}

// pricesFromValues preserves category identity after decimal calculations.
func pricesFromValues(v []string) Prices { return Prices{v[0], v[1], v[2], v[3], v[4]} }

// saleUnit 把已验证的基价折算成本站售价，冻结和展示共用相同的八位向上舍入规则。
func (q Quote) saleUnit(raw string) decimal.Decimal {
	base, _ := Amount(raw)
	return base.Mul(q.SaleFactor).RoundCeil(8)
}

// salePrices 把完整分时基价转成目录售价，保留缓存等各计费维度。
func (q Quote) salePrices(p Prices) Prices {
	v := p.Values()
	for i, raw := range v {
		v[i] = q.saleUnit(raw).String()
	}
	return pricesFromValues(v)
}

// Validate checks complete tariffs before publication; empty disabled configuration is allowed for first setup.
func (b Book) Validate(now int64) error {
	if err := b.ValidateBindings(now); err != nil {
		if errors.Is(err, ErrConfig) {
			return ConfigRule("book_bindings")
		}
		return err
	}
	if !b.Enabled && len(b.Models) == 0 && len(b.Products) == 0 && len(b.Rates) == 0 {
		return nil
	}
	if b.OfficialPriceReviewThresholdBPS < 0 || b.OfficialPriceReviewThresholdBPS > 10000 || len(b.OfficialPriceChecks) > 500 {
		return ConfigRule("official_price_review")
	}
	for id, check := range b.OfficialPriceChecks {
		if !idPattern.MatchString(id) || check.CheckedAt < 0 || check.CheckedAt > now+30 ||
			check.LatestVerifiedAt < 0 || check.LatestVerifiedAt > now+30 ||
			check.LatestValidUntil < 0 || check.LatestValidUntil > now+366*86400 ||
			check.ChangeBPS < 0 || check.ChangeBPS > 1000000 || len(check.Reason) > 64 ||
			len(check.LatestTiers) > 10 || (check.Pending && (len(check.LatestTiers) == 0 ||
			check.LatestVerifiedAt == 0 || check.LatestValidUntil <= check.LatestVerifiedAt)) {
			return ConfigRule("official_price_review")
		}
		last := 0
		for _, tier := range check.LatestTiers {
			if tier.UpTo <= last || tier.UpTo > 2000000 {
				return ConfigRule("official_price_review")
			}
			last = tier.UpTo
			for _, raw := range tier.Prices.Values() {
				if _, err := Amount(raw); err != nil {
					return ConfigRule("official_price_review")
				}
			}
		}
	}
	wallet, err := Amount(b.WalletCNYPerUnit)
	if err != nil || !wallet.IsPositive() {
		return ConfigRule("wallet_conversion")
	}
	receipts, err := Amount(b.ReceiptRatio)
	if err != nil || !receipts.IsPositive() || receipts.GreaterThan(decimal.NewFromInt(1)) {
		return ConfigRule("receipt_ratio")
	}
	if b.MarginBPS < 0 || b.MarginBPS > 9500 || b.FeeBPS < 0 || b.FeeBPS > 5000 || b.BufferBPS < 0 || b.BufferBPS > 10000 || len(b.Models) == 0 || len(b.Models) > 500 || len(b.Products) == 0 || len(b.Products) > 100 || len(b.GroupDisplayOrder) > 100 || len(b.Rates) > 200 {
		return ConfigRule("book_limits")
	}
	orderIDs := map[string]bool{}
	for _, id := range b.GroupDisplayOrder {
		// Unknown IDs remain valid so removing a product does not make the
		// entire price book unpublishable; OrderedProducts simply skips them.
		if !idPattern.MatchString(id) || orderIDs[id] {
			return ErrConfig
		}
		orderIDs[id] = true
	}
	models, rates, products := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, m := range b.Models {
		if m.PriceMode != "" && m.PriceMode != "official" && m.PriceMode != "manual" && m.PriceMode != "upstream" {
			return ConfigRule("model_price_mode")
		}
		if m.Kind != "" && m.Kind != "text" && m.Kind != "image" && m.Kind != "video" {
			return ConfigRule("model_kind")
		}
		u, err := url.Parse(m.Source)
		if !idPattern.MatchString(m.ID) || !idPattern.MatchString(m.OfficialModel) || models[m.ID] || (m.Currency != "USD" && m.Currency != "CNY") || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || m.VerifiedAt <= 0 || m.VerifiedAt > now+30 || m.ValidUntil <= m.VerifiedAt || m.ValidUntil-m.VerifiedAt > 366*86400 {
			return ConfigRule("model_definition")
		}
		models[m.ID] = true
		if m.Kind == "video" {
			if m.Video == nil || m.Video.MaxDuration < 1 || m.Video.MaxDuration > 15 || len(m.Video.Prices) == 0 || len(m.Video.Prices) > 3 || len(m.Tiers) != 0 || m.MaxInput != 0 || m.MaxOutput != 0 {
				return ConfigRule("video_tariff")
			}
			for resolution, raw := range m.Video.Prices {
				price, err := Amount(raw)
				if !slices.Contains([]string{"480p", "720p", "1080p"}, resolution) || err != nil || !price.IsPositive() {
					return ConfigRule("video_price")
				}
			}
			continue
		}
		if m.Video != nil || m.MaxOutput < 1 || m.MaxOutput > SiteOutputLimit || len(m.Tiers) == 0 || len(m.Tiers) > 10 {
			return ConfigRule("text_tariff")
		}
		last := 0
		for _, tier := range m.Tiers {
			if tier.UpTo <= last || tier.UpTo > 2000000 {
				return ConfigRule("tier_boundary")
			}
			last = tier.UpTo
			for _, raw := range tier.Prices.Values() {
				if _, err := Amount(raw); err != nil {
					return ConfigRule("tier_price")
				}
			}
		}
		// 输入限制可以收紧已有目录容量；不可超过价表覆盖范围，否则预扣会找不到对应价格。
		if m.MaxInput < 0 || m.MaxInput > last || (m.Kind == "image" && m.MaxInput != 0) {
			return ConfigRule("model_input_limit")
		}
	}
	for _, r := range b.Rates {
		value, err := Amount(r.Multiplier)
		// 旧格式的限时报价仍受七天限制，避免漏填截止时间时意外变为长期报价。
		validTerm := r.ValidUntil > r.VerifiedAt && r.ValidUntil-r.VerifiedAt <= 7*86400
		if r.UntilChanged {
			validTerm = r.ValidUntil == 0
		}
		// Supplier group names may contain Chinese; they are identifiers, never executable paths.
		if r.ID == "" || strings.TrimSpace(r.ID) != r.ID || len(r.ID) > 200 || strings.ContainsFunc(r.ID, unicode.IsControl) || rates[r.ID] || err != nil || !value.IsPositive() || value.GreaterThan(decimal.NewFromInt(100)) || r.VerifiedAt <= 0 || r.VerifiedAt > now+30 || !validTerm {
			return ConfigRule("rate_definition")
		}
		rates[r.ID] = true
	}
	for _, p := range b.Products {
		if p.ProbeConcurrency < 0 || p.ProbeConcurrency > MaxProbeConcurrency {
			return ErrConfig
		}
		// Only registry identifiers are accepted here, never external images or advanced icon props.
		if p.Icon != "" && !iconPattern.MatchString(p.Icon) {
			return ErrConfig
		}
		if p.FixedSaleMultiplier != "" {
			if _, err := FixedFactor(p.FixedSaleMultiplier); err != nil || !p.Public {
				return ConfigRule("product_fixed_multiplier")
			}
		}
		if raw := p.FollowSaleMultiplier; raw != "" {
			if _, err := parseSavedFollowFactor(raw); err != nil || !p.Public || p.FixedSaleMultiplier != "" || p.RateSourceChannelID == 0 {
				return ConfigRule("product_follow_multiplier")
			}
		}
		if p.MarginBPS != nil && (*p.MarginBPS < 0 || *p.MarginBPS > 9500) {
			return ConfigRule("product_margin")
		}
		if !idPattern.MatchString(p.ID) || products[p.ID] || strings.TrimSpace(p.Name) == "" || len(p.Name) > 100 || (!p.Public && len(p.UserGroups) == 0) || len(p.UserGroups) > 100 || len(p.Routes) == 0 || len(p.Routes) > 100 {
			return ConfigRule("product_definition")
		}
		// Public access must have an explicit procurement identity. Otherwise a
		// customer's account group could select a different multiplier or a stale manual rate.
		if (p.Public && p.BindingGroup == "") || (p.BindingGroup != "" && !ValidBindingGroup(p.BindingGroup)) {
			return ConfigRule("product_binding_group")
		}
		// 定价来源必须是本组明确绑定的上游分组。来源线路停用时，已核验的倍率仍可用于其他线路。
		if p.RateSourceChannelID != 0 && (!p.Public || b.Binding(p.BindingGroup, p.RateSourceChannelID) == nil) {
			return ConfigRule("product_price_source")
		}
		products[p.ID] = true
		seenChannels := map[int]bool{}
		for _, route := range p.Routes {
			if route.ChannelID <= 0 || seenChannels[route.ChannelID] || (route.RateID != "" && !rates[route.RateID]) || len(route.Models) == 0 || len(route.Models) > 500 {
				return ConfigRule("route_definition")
			}
			seenChannels[route.ChannelID] = true
			managedCost := b.RateSiteByChannel[route.ChannelID] != 0 && b.CredentialGroups[route.ChannelID] != ""
			if route.RateID == "" || (!managedCost && slices.ContainsFunc(b.GroupBindings, func(binding GroupBinding) bool { return binding.ChannelID == route.ChannelID })) {
				groups := p.UserGroups
				if p.BindingGroup != "" {
					groups = []string{p.BindingGroup}
				}
				for _, group := range groups {
					if b.Binding(group, route.ChannelID) == nil {
						return ConfigRule("route_binding")
					}
				}
			}
			for name, upstream := range route.Models {
				if !models[name] || !idPattern.MatchString(upstream) {
					return ConfigRule("route_model")
				}
			}
		}
	}
	return nil
}

// MappedModel 只匹配客户端原名一次。即使目标也是另一条规则的来源，也不递归解析。
// 未配置或不使用分组现价时返回空串，调用方保持原请求。
func (policy KeyPolicy) MappedModel(source string) string {
	if policy.GroupCurrent {
		for _, mapping := range policy.ModelMappings {
			if mapping.Source == source {
				return mapping.Target
			}
		}
	}
	return ""
}

// Validate 仅允许普通分组现价策略携带映射，防止旧策略的限价或预算被忽略。
func (p KeyPolicy) Validate() error {
	if p.GroupCurrent {
		if !idPattern.MatchString(p.ProductID) || p.StudioCurrent || p.AcceptFloating || len(p.Caps) != 0 || p.MaxRequestCNY != "" || p.DailyBudgetCNY != "" {
			return ErrConfig
		}
		if len(p.ModelMappings) > 20 {
			return ErrConfig
		}
		// 来源可为已下架的旧名称，仍须符合模型名格式。目标的实时可售性由保存事务校验。
		sources := make(map[string]bool, len(p.ModelMappings))
		for _, mapping := range p.ModelMappings {
			if !idPattern.MatchString(mapping.Source) || !idPattern.MatchString(mapping.Target) ||
				mapping.Source == mapping.Target || sources[mapping.Source] {
				return ErrConfig
			}
			sources[mapping.Source] = true
		}
		return nil
	}
	if len(p.ModelMappings) != 0 || !idPattern.MatchString(p.ProductID) || !p.AcceptFloating || (!p.StudioCurrent && len(p.Caps) == 0) || len(p.Caps) > 500 {
		return ErrConfig
	}
	for name, cap := range p.Caps {
		if !idPattern.MatchString(name) {
			return ErrConfig
		}
		for _, value := range cap.Values() {
			if _, err := Amount(value); err != nil {
				return err
			}
		}
	}
	for _, raw := range []string{p.MaxRequestCNY, p.DailyBudgetCNY} {
		v, err := Amount(raw)
		if err != nil || !v.IsPositive() {
			return ErrConfig
		}
	}
	return nil
}

// SaleFactor uses the exact procurement multiplier before applying receipts, fees, margin and buffer.
// USD numeric-as-CNY and native CNY both use their numeric official coefficients exactly once.
func (b Book) SaleFactor(multiplier string) (decimal.Decimal, error) {
	u, err := ProcurementMultiplier(multiplier)
	if err != nil {
		return decimal.Zero, err
	}
	a, err := Amount(b.ReceiptRatio)
	if err != nil {
		return decimal.Zero, err
	}
	denominator := a.Mul(decimal.NewFromInt(int64(10000 - b.FeeBPS))).Mul(decimal.NewFromInt(int64(10000 - b.MarginBPS)))
	if !denominator.IsPositive() {
		return decimal.Zero, ErrConfig
	}
	// Round the factor upward only when division has a remainder. Rounding to nearest
	// can turn a small positive cost into zero before the final tariff is rounded.
	factor, remainder := u.Mul(decimal.NewFromInt(int64(10000+b.BufferBPS))).Mul(decimal.NewFromInt(10000)).QuoRem(denominator, 24)
	if remainder.IsPositive() {
		factor = factor.Add(decimal.New(1, -24))
	}
	return factor, nil
}

// parseSavedFollowFactor 只接受至多三位小数，兼容旧的补零快照；读取时不再舍入。
func parseSavedFollowFactor(raw string) (decimal.Decimal, error) {
	factor, err := Amount(raw)
	if err != nil || !factor.IsPositive() || factor.Exponent() < -3 {
		return decimal.Zero, ErrConfig
	}
	return factor, nil
}

// AnchoredSaleFactor 读取商品指定的定价来源，并将该商品的毛利覆盖应用于价表副本。
// 管理列表与实际报价共用此入口。调用方应先核对渠道授权；来源缺失时不能用备用线路猜价。
func (b Book) AnchoredSaleFactor(product Product) (PublicRate, decimal.Decimal, error) {
	binding := b.Binding(product.BindingGroup, product.RateSourceChannelID)
	if product.RateSourceChannelID == 0 || binding == nil {
		return PublicRate{}, decimal.Zero, ErrConfig
	}
	rate, err := b.BoundRate(*binding)
	if err != nil {
		return PublicRate{}, decimal.Zero, err
	}
	// 读取已发布的客户倍率前仍需校验来源，避免失效或撤销的 Key 继续报价。
	if product.FollowSaleMultiplier != "" {
		factor, err := parseSavedFollowFactor(product.FollowSaleMultiplier)
		return rate, factor, err
	}
	if product.MarginBPS != nil {
		b.MarginBPS = *product.MarginBPS
	}
	factor, err := b.SaleFactor(rate.Multiplier)
	if err != nil {
		return rate, decimal.Zero, err
	}
	// 老分组可能没有保存客户倍率。新报价与分组保存走同一个舍入入口，历史报价不经过此处。
	factor, err = roundedGroupFactor(factor)
	return rate, factor, err
}

// RefreshFollowSaleMultiplier 从已授权的来源生成本版销售倍率，只在价表写事务中调用。
// 计算时必须忽略旧快照；失败时不覆盖原值，读取端仍须校验来源是否可用。
func (b Book) RefreshFollowSaleMultiplier(product *Product) error {
	basis := *product
	basis.FollowSaleMultiplier = ""
	_, factor, err := b.AnchoredSaleFactor(basis)
	if err != nil {
		return err
	}
	product.FollowSaleMultiplier = factor.String()
	return nil
}

// MakeQuote freezes the selected group's tariff before routing. Anchored groups
// admit all routes that can serve that tariff. Historical groups keep cheapest-route pricing.
func (b Book) MakeQuote(version int64, group string, key KeyPolicy, modelName string, outputLimit int, eligible []int, now int64, inputTokens ...int) (*Quote, error) {
	return b.makeQuote(version, group, key, modelName, outputLimit, eligible, now, nil, inputTokens...)
}

// MakeVideoQuote 按明确的视频规格报价，复用商品授权与采购选路，拒绝旧 Token 价格上限策略。
func (b Book) MakeVideoQuote(version int64, group string, key KeyPolicy, modelName string, video VideoRequest, eligible []int, now int64) (*Quote, error) {
	if video.Validate() != nil || (!key.StudioCurrent && !key.GroupCurrent) {
		return nil, ErrAccess
	}
	return b.makeQuote(version, group, key, modelName, 0, eligible, now, &video)
}

// MakeCatalogQuote 为服务端目录和上架复核生成展示报价，视频必须逐项复核全部分辨率。
// 此方法使用当前分组价，不代表用户已同意扣费，实际请求仍须调用对应的运行时报价方法。
func (b Book) MakeCatalogQuote(version int64, group string, key KeyPolicy, official Model, eligible []int, now int64) (*Quote, *VideoTariff, error) {
	if official.Kind != "video" || official.Video == nil {
		quote, err := b.MakeQuote(version, group, key, official.ID, 1, eligible, now)
		return quote, nil, err
	}
	// 目录展示只复用商品身份，不能把文字价格上限或 Studio 策略混入分组当前价策略。
	key = KeyPolicy{ProductID: key.ProductID, GroupCurrent: true}
	tariff := &VideoTariff{MaxDuration: official.Video.MaxDuration, Prices: map[string]string{}}
	var quote *Quote
	// 排序保证展示和发布摘要稳定。任一规格失败都拒绝整项预览，避免确认时漏掉价格。
	for _, resolution := range slices.Sorted(maps.Keys(official.Video.Prices)) {
		candidate, err := b.MakeVideoQuote(version, group, key, official.ID, VideoRequest{Duration: 1, Resolution: resolution, AspectRatio: "16:9"}, eligible, now)
		if err != nil {
			return nil, nil, err
		}
		quote = candidate
		tariff.Prices[resolution] = candidate.VideoUnitCNY
	}
	if quote == nil {
		return nil, nil, ErrConfig
	}
	return quote, tariff, nil
}

// makeQuote 在同一套授权与选路结果上冻结各模态价格，避免视频套用 Token 预留逻辑。
func (b Book) makeQuote(version int64, group string, key KeyPolicy, modelName string, outputLimit int, eligible []int, now int64, video *VideoRequest, inputTokens ...int) (*Quote, error) {
	// Persisted state is still an input boundary: corrupted or partially restored
	// catalogs must fail closed before indexing tiers or evaluating a cost floor.
	if err := b.Validate(now); err != nil {
		return nil, err
	}
	if err := key.Validate(); err != nil {
		return nil, ErrAccess
	}
	var product *Product
	var official *Model
	for i := range b.Products {
		if b.Products[i].ID == key.ProductID {
			product = &b.Products[i]
		}
	}
	for i := range b.Models {
		if b.Models[i].ID == modelName {
			official = &b.Models[i]
		}
	}
	// 目录与新请求统一在选路前检查；已预留请求继续用冻结的报价结算。
	if product == nil || official == nil || !product.AllowsGroup(group) || product.ModelWithdrawn(modelName) {
		return nil, ErrAccess
	}
	if (official.Kind == "video") != (video != nil) {
		return nil, ErrAccess
	}
	if video != nil && (official.Video == nil || video.Duration > official.Video.MaxDuration || official.Video.Prices[video.Resolution] == "") {
		return nil, ErrUsage
	}
	follow, following := b.XingTariffs[product.ID][modelName]
	if following {
		ch, group, id, ok := b.XingTarget(*product, modelName)
		if !ok || ch != follow.Channel || group != follow.Group || id != follow.Model {
			return nil, ErrExpired
		}
		effective, err := follow.Effective(*official, now)
		if err != nil {
			return nil, err
		}
		official = &effective
	}
	baseModel := *official
	// 有定价锚点的商品优先锁定该线路的基价。备用线路必须匹配所有分档，
	// 仅倍率相同并不能保证它的输入、输出和缓存成本相同。
	lockedBase := following
	if !following && product.RateSourceChannelID != 0 {
		for _, r := range product.Routes {
			if r.ChannelID == product.RateSourceChannelID && r.Models[modelName] != "" {
				priced, ok := b.supplyTariff(*product, r, baseModel, now)
				if !ok {
					return nil, ErrExpired
				}
				official = &priced
				lockedBase = true
				break
			}
		}
	}
	if lockedBase && official.ValidUntil <= now {
		return nil, ErrExpired
	}
	// Image APIs do not accept a completion-token limit. Reserve the operator's
	// verified maximum for one image, never the UI's text completion setting.
	if official.Kind == "image" {
		outputLimit = official.MaxOutput
	}
	cap, ok := key.Caps[modelName]
	if !ok && !key.StudioCurrent && !key.GroupCurrent {
		return nil, ErrAccess
	}
	if video == nil && outputLimit <= 0 {
		return nil, ErrBudget
	}
	if video == nil && outputLimit > official.MaxOutput {
		return nil, &OutputLimitError{MaxOutput: official.MaxOutput}
	}
	var saleFactor decimal.Decimal
	var groupMultiplier string
	expires := official.ValidUntil
	routeFloor := b
	if product.FixedSaleMultiplier != "" {
		// 手填倍率已经是最终售价。请求先锁价，再逐条检查采购成本；切换供货线路不改价。
		factor, err := FixedFactor(product.FixedSaleMultiplier)
		if err != nil {
			return nil, err
		}
		saleFactor = factor
		// 保留采购倍率供核对；工具费与模型售价都使用上面已保存的销售倍率。
		if binding := b.Binding(product.BindingGroup, product.RateSourceChannelID); binding != nil {
			if rate, err := b.BoundRate(*binding); err == nil {
				groupMultiplier = rate.Multiplier
			}
		}
		routeFloor.MarginBPS = 0
	} else if product.RateSourceChannelID != 0 {
		rate, factor, err := b.AnchoredSaleFactor(*product)
		if err != nil {
			return nil, err
		}
		groupMultiplier = rate.Multiplier // 锚定组按报价来源计费，备用线路不改客户价格。
		saleFactor = factor
		// 备用线路可牺牲目标毛利，但必须覆盖采购、手续费、折扣和成本缓冲。
		routeFloor.MarginBPS = 0
	} else if product.MarginBPS != nil {
		// 旧商品由能承接模型的线路定价，同样遵循该商品的毛利覆盖。
		routeFloor.MarginBPS = *product.MarginBPS
	}
	channels := []int{}
	// Legacy private products used account groups as binding selectors. New call
	// groups pin procurement independently so every customer gets the same group price.
	bindingGroup := group
	if product.BindingGroup != "" {
		bindingGroup = product.BindingGroup
	}
	for _, route := range product.Routes {
		// 其他渠道可能有不同采购价，不能用当前星行快照为备用线路承诺售价。
		if following && route.ChannelID != follow.Channel {
			continue
		}
		if route.Models[modelName] == "" || b.UnavailableRateChannels[route.ChannelID] || !slices.Contains(eligible, route.ChannelID) {
			continue
		}
		candidate := *official
		if !following {
			var valid bool
			candidate, valid = b.supplyTariff(*product, route, baseModel, now)
			if !valid || (lockedBase && (candidate.Currency != official.Currency || !slices.Equal(candidate.Tiers, official.Tiers))) {
				continue
			}
		}
		routeRates, rateID := b.Rates, route.RateID
		binding := b.Binding(bindingGroup, route.ChannelID)
		// 已登记归属的历史手工线路与同组的新线路共用采购价。读取快照无需重写原商品。
		if binding == nil && b.RateSiteByChannel[route.ChannelID] != 0 && b.CredentialGroups[route.ChannelID] != "" {
			binding = &GroupBinding{ChannelID: route.ChannelID, UpstreamGroup: b.CredentialGroups[route.ChannelID]}
		}
		if binding != nil {
			// 星行的通用目录可能省略异步视频。只有上面已验证同站点、同组、同渠道且仍有效的
			// 视频合同可以替代目录信号；管理员下架、渠道禁用及采购成本限制仍然生效。
			verifiedVideo := following && video != nil
			if !verifiedVideo && binding.FollowModels && slices.Contains(b.ModelSync[binding.SyncID()].Paused, route.Models[modelName]) {
				continue
			}
			// A failed refresh cannot reactivate an older manually entered multiplier.
			rate, err := b.BoundRate(*binding)
			if err != nil {
				continue
			}
			// A public multiplier has no independent deadline. The official model price
			// still bounds the resulting quote, just as it does for manual rates.
			routeRates = []Rate{{ID: rate.Group, Multiplier: rate.Multiplier, ValidUntil: candidate.ValidUntil}}
			rateID = rate.Group
		}
		for _, r := range routeRates {
			if r.ID != rateID || !r.ActiveAt(now) {
				continue
			}
			// 手工倍率可以长期使用，但冻结报价始终受官方模型价格的截止时间约束。
			deadline := candidate.ValidUntil
			if lockedBase {
				deadline = min(deadline, official.ValidUntil)
			}
			if !r.UntilChanged {
				deadline = min(deadline, r.ValidUntil)
			}
			factor, err := routeFloor.SaleFactor(r.Multiplier)
			if err != nil {
				return nil, err
			}
			if product.FixedSaleMultiplier != "" || product.RateSourceChannelID != 0 {
				if factor.LessThanOrEqual(saleFactor) {
					// 无锚点的历史组保留可用线路中最低的原始倍率供诊断。
					if product.FixedSaleMultiplier != "" && product.RateSourceChannelID == 0 {
						// 两个倍率都已通过 SaleFactor 校验；首条线路还没有可比较的历史值。
						prior, priorErr := ProcurementMultiplier(groupMultiplier)
						current, _ := ProcurementMultiplier(r.Multiplier)
						if priorErr != nil || current.LessThan(prior) {
							groupMultiplier = r.Multiplier
						}
					}
					if !lockedBase {
						official = &candidate
						expires = deadline
						lockedBase = true
					}
					channels = append(channels, route.ChannelID)
					expires = min(expires, deadline)
				}
			} else if len(channels) == 0 || factor.LessThan(saleFactor) {
				groupMultiplier = r.Multiplier
				official = &candidate
				saleFactor, channels, expires = factor, []int{route.ChannelID}, deadline
			} else if factor.Equal(saleFactor) && candidate.Currency == official.Currency && slices.Equal(candidate.Tiers, official.Tiers) {
				channels = append(channels, route.ChannelID)
				expires = min(expires, deadline)
			}
		}
	}
	if len(channels) == 0 {
		return nil, ErrExpired
	}
	quote := &Quote{SaleFactor: saleFactor, GroupMultiplier: groupMultiplier, Version: version, ProductID: product.ID, Model: *official, WalletCNYPerUnit: b.WalletCNYPerUnit, ValidUntil: expires, OutputLimit: outputLimit, Channels: channels}
	if video != nil {
		for _, route := range product.Routes {
			if route.ChannelID == channels[0] {
				quote.VideoModel = route.Models[modelName]
				break
			}
		}
		unit, _ := Amount(official.Video.Prices[video.Resolution])
		unit = unit.Mul(saleFactor).RoundCeil(8)
		reserve := unit.Mul(decimal.NewFromInt(int64(video.Duration))).RoundCeil(8)
		limit, _ := Amount(key.MaxRequestCNY)
		if !key.GroupCurrent && reserve.GreaterThan(limit) {
			return nil, RequestBudget
		}
		quote.Video, quote.VideoUnitCNY, quote.ReservedCNY = video, unit.String(), reserve.String()
		return quote, nil
	}
	maxInput, maxOutput := decimal.Zero, decimal.Zero
	for _, tier := range official.Tiers {
		values := tier.Prices.Values()
		for i, raw := range values {
			price := quote.saleUnit(raw)
			values[i] = price.String()
			limit, _ := Amount(cap.Values()[i])
			if !key.StudioCurrent && !key.GroupCurrent && price.GreaterThan(limit) {
				return nil, ErrCap
			}
			if i == 1 {
				maxOutput = decimal.Max(maxOutput, price)
			} else {
				maxInput = decimal.Max(maxInput, price)
			}
		}
		if official.Kind == "image" {
			// The supported GPT image tariff prices reference tokens at 8/5 of text tokens
			// (2/1.25 for cache). Apply the site factor before rounding either unit price.
			text, _ := Amount(tier.Prices.Input)
			cached, _ := Amount(tier.Prices.CacheRead)
			factor := decimal.New(16, -1).Mul(saleFactor)
			quote.ImageInputSale = append(quote.ImageInputSale, ImageInputPrices{text.Mul(factor).RoundCeil(8).String(), cached.Mul(factor).RoundCeil(8).String()})
		}
		quote.Sale = append(quote.Sale, Tier{UpTo: tier.UpTo, Prices: pricesFromValues(values)})
	}
	// Runtime callers pass the token count for this request. Preview and legacy callers
	// omit it and retain the model-wide bound. Using the request estimate avoids holding
	// funds for an entire million-token context when the actual prompt is only a few KB.
	// Cache write/read counters can overlap in compatible providers, so retain the
	// conservative four-category input bound at the selected context length.
	maxInputBound := official.InputTokenLimit()
	reservedInputTokens := maxInputBound
	if len(inputTokens) > 0 {
		if inputTokens[0] <= 0 || inputTokens[0] > maxInputBound {
			return nil, ErrBudget
		}
		reservedInputTokens = inputTokens[0]
	}
	inputBound := int64(reservedInputTokens)
	// 分组文本按本次可估输入所在档位暂扣，输出与缓存由上游实际用量结算。
	// 保存模型输出上限用于验证 usage；模型允许的最大输出不等于本次预计费用。
	// Older price books omit kind for text models. Mark new frozen quotes explicitly.
	if quote.Model.Kind == "" {
		quote.Model.Kind = "text"
	}
	quote.ActualTextUsage = quote.Model.Kind == "text"
	if quote.ActualTextUsage && !key.GroupCurrent {
		// A reservation is an estimate, but an explicit spending limit remains binding at settlement.
		quote.RequestCapCNY, quote.DailyCapCNY = key.MaxRequestCNY, key.DailyBudgetCNY
	}
	quote.EstimatedTextHold = key.GroupCurrent && official.Kind != "image"
	if quote.EstimatedTextHold {
		for _, tier := range quote.Sale {
			if reservedInputTokens <= tier.UpTo {
				unit, err := Amount(tier.Prices.Input)
				if err != nil {
					return nil, err
				}
				quote.ReservedInputTokens = reservedInputTokens
				quote.ReservedCNY = unit.Mul(decimal.NewFromInt(inputBound)).Shift(-6).RoundCeil(8).String()
				return quote, nil
			}
		}
		return nil, ErrBudget
	}
	reserve := maxInput.Mul(decimal.NewFromInt(inputBound * 4)).Add(maxOutput.Mul(decimal.NewFromInt(int64(outputLimit)))).Div(decimal.NewFromInt(1000000)).RoundCeil(8)
	limit, _ := Amount(key.MaxRequestCNY)
	if !key.GroupCurrent && reserve.GreaterThan(limit) {
		if !key.StudioCurrent || !maxInput.IsPositive() {
			return nil, RequestBudget
		}
		remaining := limit.Mul(decimal.NewFromInt(1000000)).Sub(maxOutput.Mul(decimal.NewFromInt(int64(outputLimit))))
		if !remaining.IsPositive() {
			return nil, RequestBudget
		}
		// The quotient is bounded by the already validated official context limit,
		// so conversion cannot overflow. Four input categories remain reserved.
		allowed := remaining.Div(maxInput.Mul(decimal.NewFromInt(4))).Floor()
		if allowed.LessThan(decimal.NewFromInt(1)) {
			return nil, RequestBudget
		}
		if allowed.LessThan(decimal.NewFromInt(inputBound)) {
			inputBound = allowed.IntPart()
		}
		quote.InputLimit = int(inputBound)
		reservedInputTokens = quote.InputLimit
		reserve = maxInput.Mul(decimal.NewFromInt(inputBound * 4)).Add(maxOutput.Mul(decimal.NewFromInt(int64(outputLimit)))).Div(decimal.NewFromInt(1000000)).RoundCeil(8)
		if reserve.GreaterThan(limit) {
			return nil, RequestBudget
		}
	}
	quote.ReservedInputTokens = reservedInputTokens
	quote.ReservedCNY = reserve.String()
	return quote, nil
}

// Charge evaluates normalized text/cache counts using the accepted CNY schedule.
// Caller must not feed provider estimates or non-text modalities into this contract.
func (q Quote) Charge(context int, counts [5]int) (decimal.Decimal, error) {
	if q.Video != nil || q.Model.Kind == "video" {
		return decimal.Zero, ErrUsage
	}
	return q.charge(context, counts, 0, 0)
}

// ChargeVideo 只接受上游确认的完成时长，超过预留规格时保留预扣并交人工核对。
func (q Quote) ChargeVideo(seconds int) (decimal.Decimal, error) {
	return q.ChargeVideoDuration(decimal.NewFromInt(int64(seconds)))
}

// ChargeVideoDuration 按上游确认的秒数结算，支持视频编辑返回的小数时长。
// 已冻结预留是硬上限，无效或超出预留的结果必须留待核账。
func (q Quote) ChargeVideoDuration(seconds decimal.Decimal) (decimal.Decimal, error) {
	if q.Video == nil || q.Video.Validate() != nil || q.Model.Kind != "video" || !seconds.IsPositive() || seconds.GreaterThan(decimal.NewFromInt(int64(q.Video.Duration))) {
		return decimal.Zero, ErrUsage
	}
	unit, err := Amount(q.VideoUnitCNY)
	if err != nil || !unit.IsPositive() {
		return decimal.Zero, ErrUsage
	}
	return unit.Mul(seconds).RoundCeil(8), nil
}

// ChargeImage prices image input separately from text using the published GPT Image ratio
// ($8/$5 uncached and $2/$1.25 cached). Apply it to the frozen sale price before rounding the total.
func (q Quote) ChargeImage(context int, counts [5]int, image, cachedImage int) (decimal.Decimal, error) {
	if q.Model.Kind != "image" || image < 0 || cachedImage < 0 || image > context || cachedImage > context-image || counts[0] != context-image-cachedImage-counts[2] || counts[3] != 0 || counts[4] != 0 {
		return decimal.Zero, ErrUsage
	}
	return q.charge(context, counts, image, cachedImage)
}

// charge prices confirmed usage using the frozen schedule. Actual text usage above the
// final threshold keeps its last rate; admission limits still apply before forwarding.
func (q Quote) charge(context int, counts [5]int, image, cachedImage int) (decimal.Decimal, error) {
	actualText := q.ActualTextUsage && q.Model.Kind == "text"
	if context < 0 || len(q.Sale) == 0 {
		return decimal.Zero, ErrUsage
	}
	if actualText {
		// Normalized input categories are disjoint. Reject provider inconsistencies before pricing them.
		if context > 2000000 || counts[1] > 2000000 {
			return decimal.Zero, ErrUsage
		}
	} else if (q.InputLimit > 0 && context > q.InputLimit) || context > q.Sale[len(q.Sale)-1].UpTo || counts[1] > q.OutputLimit {
		return decimal.Zero, ErrUsage
	}
	for i, count := range counts {
		if count < 0 || i != 1 && count > context {
			return decimal.Zero, ErrUsage
		}
	}
	if actualText && counts[0]+counts[2]+counts[3]+counts[4] != context {
		return decimal.Zero, ErrUsage
	}
	for index, tier := range q.Sale {
		if context > tier.UpTo && !(actualText && index == len(q.Sale)-1) {
			continue
		}
		total := decimal.Zero
		for i, raw := range tier.Prices.Values() {
			price, err := Amount(raw)
			if err != nil {
				return decimal.Zero, err
			}
			total = total.Add(price.Mul(decimal.NewFromInt(int64(counts[i]))))
			if i == 0 || i == 2 {
				n := image
				if i == 2 {
					n = cachedImage
				}
				if n > 0 {
					// Orders accepted before explicit reference prices retain their frozen 8/5 conversion.
					imagePrice := price.Mul(decimal.New(16, -1))
					if q.ImageInputSale != nil {
						if len(q.ImageInputSale) != len(q.Sale) {
							return decimal.Zero, ErrConfig
						}
						raw := q.ImageInputSale[index].Input
						if i == 2 {
							raw = q.ImageInputSale[index].Cached
						}
						imagePrice, err = Amount(raw)
						if err != nil {
							return decimal.Zero, err
						}
					}
					total = total.Add(imagePrice.Mul(decimal.NewFromInt(int64(n))))
				}
			}
		}
		return total.Div(decimal.NewFromInt(1000000)).RoundCeil(8), nil
	}
	return decimal.Zero, fmt.Errorf("%w: missing context tier", ErrUsage)
}
