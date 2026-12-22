package retailprice

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

// SupplyPrices 按上游分组和完整模型名索引。nil 档位表示有记录但合同不支持或不唯一。
type SupplyPrices map[string]map[string][]Tier

type supplyPriceRow struct {
	Name        string            `json:"model_name"`
	Groups      []string          `json:"enable_groups"`
	Endpoints   []string          `json:"supported_endpoint_types"`
	Quota       *int              `json:"quota_type"`
	Input       common.RawMessage `json:"model_ratio"`
	Output      common.RawMessage `json:"completion_ratio"`
	Read        common.RawMessage `json:"cache_ratio"`
	Write       common.RawMessage `json:"create_cache_ratio"`
	Image       common.RawMessage `json:"image_ratio"`
	Audio       common.RawMessage `json:"audio_ratio"`
	AudioOutput common.RawMessage `json:"audio_completion_ratio"`
	Mode        string            `json:"billing_mode"`
	Expr        string            `json:"billing_expr"`
	Plugins     common.RawMessage `json:"billing_plugin_variants"`
	Schema      common.RawMessage `json:"billing_usage_schema"`
}

// ParseSupplyPrices 只读取完整的 New API 公开价格目录，不使用目录授权模型或导入上游分组倍率。
func ParseSupplyPrices(raw []byte) (SupplyPrices, error) {
	var body struct {
		Success bool              `json:"success"`
		Data    []supplyPriceRow  `json:"data"`
		More    bool              `json:"has_more"`
		Total   *int              `json:"total"`
		Next    string            `json:"next"`
		Cursor  string            `json:"next_cursor"`
		Page    string            `json:"next_page"`
		Error   common.RawMessage `json:"error"`
	}
	if len(raw) > 4<<20 || common.Unmarshal(raw, &body) != nil || !body.Success || len(body.Data) == 0 || len(body.Data) > 5000 || (body.Total != nil && *body.Total != len(body.Data)) || body.More || body.Next != "" || body.Cursor != "" || body.Page != "" || (len(body.Error) > 0 && string(body.Error) != "null") {
		return nil, ErrConfig
	}
	out := SupplyPrices{}
	for _, r := range body.Data {
		if !idPattern.MatchString(r.Name) || len(r.Groups) > 500 {
			continue
		}
		tiers := r.textTiers()
		for _, group := range r.Groups {
			if !ValidBindingGroup(group) {
				continue
			}
			if out[group] == nil {
				out[group] = map[string][]Tier{}
			}
			// 不允许重复条目凭返回顺序覆盖价格，即使其中一条无法解析。
			if _, dup := out[group][r.Name]; dup {
				out[group][r.Name] = nil
			} else {
				out[group][r.Name] = tiers
			}
		}
	}
	if len(out) == 0 {
		return nil, ErrConfig
	}
	return out, nil
}

var supplyRatio = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})(\.[0-9]{1,18})?$`)
var nonTextName = regexp.MustCompile(`(?i)(^|[-_.:/])(image|video|asr|tts|audio|embedding|rerank|ocr)([-_.:/]|$)`)

// textTiers 将普通倍率精确换算为 USD/百万 token。插件、图像、音频不能借用占位倍率。
func (r supplyPriceRow) textTiers() []Tier {
	if r.Quota == nil || *r.Quota != 0 || len(r.Endpoints) == 0 || nonTextName.MatchString(r.Name) || len(r.Plugins)+len(r.Schema)+len(r.Image)+len(r.Audio)+len(r.AudioOutput) > 0 {
		return nil
	}
	for _, ep := range r.Endpoints {
		if !slices.Contains([]string{"openai", "anthropic", "gemini", "openai-response"}, ep) {
			return nil
		}
	}
	if r.Mode == "tiered_expr" {
		return supplyExprTiers(r.Expr)
	}
	if r.Mode != "" || r.Expr != "" {
		return nil
	}
	// 缺省缓存倍率与 New API 的读取和写入默认值一致，显式 0 不使用默认值。
	ratios := [4]decimal.Decimal{decimal.Zero, decimal.Zero, decimal.NewFromInt(1), decimal.New(125, -2)}
	for i, raw := range []common.RawMessage{r.Input, r.Output, r.Read, r.Write} {
		if len(raw) == 0 && i >= 2 {
			continue
		}
		if !supplyRatio.Match(raw) {
			return nil
		}
		v, err := decimal.NewFromString(string(raw))
		if err != nil || (i < 2 && !v.IsPositive()) {
			return nil
		}
		ratios[i] = v
	}
	input := ratios[0].Mul(decimal.NewFromInt(2))
	// 上游倍率可能是循环小数，所有乘法完成后才按价表精度取整。
	write := input.Mul(ratios[3])
	values := make([]string, 5)
	for i, v := range []decimal.Decimal{input, input.Mul(ratios[1]), input.Mul(ratios[2]), write, write.Mul(decimal.New(16, -1))} {
		values[i] = v.Round(8).String()
		if _, err := Amount(values[i]); err != nil || (v.IsPositive() && values[i] == "0") {
			return nil
		}
	}
	return []Tier{{UpTo: 2000000, Prices: pricesFromValues(values)}}
}

var supplyLength = regexp.MustCompile(`^len *(<=?) *([1-9][0-9]{0,6}) *\? *([^?:]+) *: *([^?:]+)$`)
var supplyTier = regexp.MustCompile(`^tier\("[a-zA-Z0-9_]+", *p *\* *([0-9.]+) *\+ *c *\* *([0-9.]+) *\+ *cr *\* *([0-9.]+)(?: *\+ *cc *\* *([0-9.]+))?(?: *\+ *cc1h *\* *([0-9.]+))?\)$`)

// supplyExprTiers 只识别固定字段的单档和长度双档，不执行远端表达式，也不猜测请求头分支。
func supplyExprTiers(expr string) []Tier {
	if len(expr) > 1024 {
		return nil
	}
	parts := []string{expr}
	limit := 2000000
	if match := supplyLength.FindStringSubmatch(expr); match != nil {
		limit, _ = strconv.Atoi(match[2])
		if match[1] == "<" {
			limit--
		} // 本地 UpTo 含边界。
		if limit < 1 || limit >= 2000000 {
			return nil
		}
		parts = match[3:]
	}
	var result []Tier
	for _, part := range parts {
		m := supplyTier.FindStringSubmatch(strings.TrimSpace(part))
		if m == nil {
			return nil
		}
		// 未拆出的缓存写入仍归入输入；没有独立的一小时档位时沿用普通写入价。
		if m[4] == "" {
			m[4] = m[1]
		}
		if m[5] == "" {
			m[5] = m[4]
		}
		for i, val := range m[1:] {
			v, err := Amount(val)
			if err != nil || (i < 2 && !v.IsPositive()) {
				return nil
			}
		}
		result = append(result, Tier{UpTo: limit, Prices: pricesFromValues(m[1:])})
		limit = 2000000
	}
	return result
}
