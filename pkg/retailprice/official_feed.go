package retailprice

import (
	"regexp"
	"slices"
	"strings"

	"github.com/shopspring/decimal"
)

const (
	OpenAIPriceURL = "https://developers.openai.com/api/docs/pricing.md"
	ClaudePriceURL = "https://platform.claude.com/docs/en/about-claude/pricing.md"
)

const (
	OfficialPriceReasonManual      = "manual"
	OfficialPriceReasonMissing     = "missing"
	OfficialPriceReasonSource      = "source_mismatch"
	OfficialPriceReasonStructure   = "structure_changed"
	OfficialPriceReasonReview      = "review_required"
	OfficialPriceReasonUnverified  = "unverified"
	OfficialPriceReasonParse       = "parse_failed"
	OfficialPriceReasonUnsupported = "unsupported_billing"
	OfficialPriceReasonUnavailable = "source_unavailable"
	OfficialPriceReasonPromotion   = "promotion_ended"
	DefaultReviewBPS               = 1000
)

const standardHeader = "| Model | Short context input | Short context output | Short context cached input | Short context 30m write | Short context 12h write | Long context input | Long context output | Long context cached input | Long context 30m write | Long context 12h write |"
const imagesHeader = "| Model | Modality | Input | Output | Cached input |"
const claudeHeader = "| Model | Base input tokens | 5m cache writes | 1h cache writes | Cache hits and refreshes | Output tokens |"

var claudeName = regexp.MustCompile(`^Claude (Opus|Sonnet|Fable) ([0-9]+(\.[0-9]+)?)$`)

// 只接受完整的模型列表与已知缓存倍率，不能因脚注编号未变就沿用旧规则。
var cacheNote = regexp.MustCompile(`^(?:\*<sup>([12]) )?Cache hits and refreshes on (Claude [A-Za-z]+ [0-9.]+(?:(?:, |, and | and )Claude [A-Za-z]+ [0-9.]+)*) are priced at (0\.025|0\.05)x the base input price\.(?:</sup>\*)?$`)
var noteSeparator = regexp.MustCompile(`, and |, | and `)
var claudeUSD = regexp.MustCompile(`^\$([0-9.]+) / MTok(?:<sup>([123])</sup>)?$`)

// officialTable requires one exact standard section and header. Reading stops at the end
// of that table so Batch, Fast or a new adjacent table cannot fill a missing price.
func officialTable(doc, section, header string) [][]string {
	marker := section + "\n" + header + "\n"
	if strings.Count(doc, marker) != 1 {
		return nil
	}
	_, rows, _ := strings.Cut(doc, marker)
	divider, rows, _ := strings.Cut(rows, "\n")
	if strings.Trim(divider, "|:- ") != "" || strings.Count(divider, "|") != strings.Count(header, "|") {
		return nil
	}
	var result [][]string
	for line := range strings.SplitSeq(rows, "\n") {
		if !strings.HasPrefix(line, "|") {
			break
		}
		if !strings.HasSuffix(line, "|") || strings.Count(line, "|") != strings.Count(header, "|") {
			return nil
		}
		cells := strings.Split(line[1:len(line)-1], "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		result = append(result, cells)
	}
	return result
}

// moneyColumns refuses missing prices, rounding and unknown footnotes. A zero rate must
// have an explicit, independently supported billing meaning (e.g. no cache writes on image output).
func moneyColumns(cells []string, claudeModel, doc string) []string {
	values := make([]string, 0, len(cells))
	for column, cell := range cells {
		raw, ok := strings.CutPrefix(cell, "$")
		if claudeModel != "" {
			match := claudeUSD.FindStringSubmatch(cell)
			if match == nil {
				return nil
			}
			raw = match[1]
			// A reused footnote number is not evidence that the previous condition still applies.
			switch match[2] {
			case "1", "2":
				if column != 3 {
					return nil
				}
				ok = false
				for line := range strings.SplitSeq(doc, "\n") {
					note := cacheNote.FindStringSubmatch(line)
					if note == nil || !slices.Contains(noteSeparator.Split(note[2], -1), claudeModel) {
						continue
					}
					// 同一模型出现两次或缓存列与脚注倍率不符，都不能自动续价。
					if ok || (note[1] != "" && note[1] != match[2]) || (match[2] == "1") != (note[3] == "0.025") {
						return nil
					}
					input, _ := Amount(values[0])
					ratio, _ := Amount(note[3])
					price, err := Amount(raw)
					ok = err == nil && input.Mul(ratio).Equal(price)
					if !ok {
						return nil
					}
				}
			case "3":
				ok = claudeModel == "Claude Sonnet 5" && (column == 0 || column == 4) && strings.Contains(doc, "The $2/$10 per million input/output token pricing for Claude Sonnet 5, announced at launch as introductory pricing through August 31, 2026, is now the standard price.")
			}
		}
		n, err := Amount(raw)
		if !ok || err != nil || !n.IsPositive() {
			return nil
		}
		values = append(values, n.String())
	}
	return values
}

// ParseOfficialPrices reads only standard USD tariffs that match established retail billing
// dimensions. Downstream enrollment independently checks ID, provenance, kind and tier bounds.
func ParseOfficialPrices(url, raw string) map[string][]Tier {
	return ParseOfficialFeed(url, raw).Prices
}

// OfficialFeed 将文档结构异常与表内不支持的行分开，防止图片成功掩盖文本表失效。
type OfficialFeed struct {
	Prices                  map[string][]Tier
	Unsupported             map[string]bool
	TextFailed, ImageFailed bool
}

// ParseOfficialFeed 独立核验各标准价表，异常分区不能借用其他服务等级或相邻表续价。
func ParseOfficialFeed(url, raw string) OfficialFeed {
	feed := OfficialFeed{Prices: map[string][]Tier{}, Unsupported: map[string]bool{}, TextFailed: true, ImageFailed: url == OpenAIPriceURL}
	var lines []string
	for l := range strings.SplitSeq(raw, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		} else if len(lines) > 0 && strings.HasPrefix(lines[len(lines)-1], "|") {
			// A blank line separates adjacent Markdown tables, even when the next header also starts with a pipe.
			lines = append(lines, "")
		}
	}
	doc := "\n" + strings.Join(lines, "\n") + "\n"
	result := feed.Prices
	var rows [][]string
	switch url {
	case ClaudePriceURL:
		if !strings.Contains(doc, "All prices are in USD.") || !strings.Contains(doc, "include the full [1M token context window](https://platform.claude.com/docs/en/build-with-claude/context-windows) at standard pricing.") {
			return feed
		}
		rows = officialTable(doc, "\n## Model pricing\nThe following table shows pricing for all Claude models:", claudeHeader)
	case OpenAIPriceURL:
		parseImagePrices(doc, &feed)
		// 新版把边界移入 Flagship 段落。只接受整单切档、含缓存的 272K 规则。
		const rule = "For models and service tiers with **Long** rates, use **Short** for requests with up to 272,000 input tokens, including cached input. Above 272,000 input tokens, Long rates apply to all input and output tokens in that request."
		section := "\nFlagship models\n"
		if strings.Contains(doc, section+rule+"\n") {
			section += rule + "\n"
		} else if !strings.Contains(doc, "\nShort context: ≤272K input tokens. Long context: >272K input tokens.\n") {
			return feed
		}
		rows = officialTable(doc, section+"Speed\nPrices per 1M tokens.\nStandard\n### Standard pricing data", standardHeader)
	default:
		return feed
	}
	feed.TextFailed = len(rows) == 0
	seen := map[string]bool{}
	for _, row := range rows {
		id := row[0]
		claudeModel := ""
		if url == ClaudePriceURL {
			if !claudeName.MatchString(id) {
				continue
			}
			claudeModel = id
			id = strings.ToLower(strings.NewReplacer(" ", "-", ".", "-").Replace(id))
		}
		if seen[id] {
			feed.Unsupported[id] = true
			delete(result, id)
			continue
		}
		seen[id] = true
		a := moneyColumns(row[1:], claudeModel, doc)
		if a == nil {
			feed.Unsupported[id] = true
			continue
		}
		if url == ClaudePriceURL {
			result[id] = []Tier{{1000000, Prices{a[0], a[4], a[3], a[1], a[2]}}}
			continue
		}
		result[id] = []Tier{{272000, pricesFromValues(a[:5])}, {1050000, pricesFromValues(a[5:])}}
	}
	return feed
}

// parseImagePrices maps the existing text-prompt image contract only when both modalities
// occur exactly once. Image input, edits and text output need a separate usage contract.
func parseImagePrices(doc string, feed *OfficialFeed) {
	// 只忽略展示锚点，保留计量单位、服务等级和表头校验。
	doc = strings.ReplaceAll(doc, "\n<a id=\"image-generation\"></a>\n", "\n")
	pairs := map[string][][]string{}
	for _, row := range officialTable(doc, "\nMultimodal models\nPrices per 1M tokens unless noted.\nImages\nSpeed\nStandard\n### Grouped Pricing Table data", imagesHeader) {
		pairs[row[0]] = append(pairs[row[0]], row)
	}
	feed.ImageFailed = len(pairs) == 0
	for id, pair := range pairs {
		feed.Unsupported[id] = true
		if len(pair) != 2 {
			continue
		}
		im, txt := pair[0], pair[1]
		if im[1] == "Text" {
			im, txt = txt, im
		}
		if im[1] != "Image" || txt[1] != "Text" || txt[3] != "-" {
			continue
		}
		a := moneyColumns([]string{txt[2], im[3], txt[4], im[2], im[4]}, "", doc)
		if a != nil {
			delete(feed.Unsupported, id)
			feed.Prices[id] = []Tier{{32000, Prices{a[0], a[1], a[2], "0", "0"}}}
		}
	}
}

// OfficialPriceChangeBPS reports the largest absolute percentage change across all
// billing dimensions. A changed tier boundary is not comparable and requires manual review.
func OfficialPriceChangeBPS(current, latest []Tier) (int, bool) {
	if len(current) == 0 || len(current) != len(latest) {
		return 0, false
	}
	largest := decimal.Zero
	for i, oldTier := range current {
		if oldTier.UpTo != latest[i].UpTo {
			return 0, false
		}
		oldPrices, newPrices := oldTier.Prices.Values(), latest[i].Prices.Values()
		for j, oldRaw := range oldPrices {
			oldValue, oldErr := Amount(oldRaw)
			newValue, newErr := Amount(newPrices[j])
			if oldErr != nil || newErr != nil {
				return 0, false
			}
			if oldValue.IsZero() {
				if !newValue.IsZero() {
					// 免费项开始收费没有有限的涨幅，不能被百分比阈值自动放行。
					return 0, false
				}
				continue
			}
			// 先乘基点再向上取整，极小的超限也需要复核。
			change := newValue.Sub(oldValue).Abs().Shift(4).DivRound(oldValue, 24)
			if change.GreaterThan(largest) {
				largest = change
			}
		}
	}
	if largest.GreaterThan(decimal.NewFromInt(1000000)) {
		return 0, false
	}
	return int(largest.RoundCeil(0).IntPart()), true
}

// ReviewOfficialModelPrice applies an exact official match below the configured threshold
// and returns a review candidate above it; it never extends a price using an expired promo date.
func ReviewOfficialModelPrice(m *Model, url string, tiers []Tier, now int64, thresholdBPS int) (applied, pending bool, changeBPS int, validUntil int64, reason string) {
	if m == nil {
		return false, false, 0, 0, OfficialPriceReasonSource
	}
	if len(tiers) == 0 {
		return false, false, 0, 0, OfficialPriceReasonMissing
	}
	if m.PriceMode == "upstream" || m.ID != m.OfficialModel || m.Currency != "USD" || m.Kind == "video" ||
		strings.HasPrefix(m.ID, "claude-") != (url == ClaudePriceURL) ||
		((m.Kind == "image") != strings.HasPrefix(m.ID, "gpt-image-")) {
		return false, false, 0, 0, OfficialPriceReasonSource
	}
	if url == ClaudePriceURL {
		if m.Source != "https://claude.com/pricing" && m.Source != url {
			return false, false, 0, 0, OfficialPriceReasonSource
		}
	} else if url != OpenAIPriceURL || (m.Source != url &&
		m.Source != "https://developers.openai.com/api/docs/pricing" &&
		m.Source != "https://developers.openai.com/api/docs/models/"+m.ID) {
		return false, false, 0, 0, OfficialPriceReasonSource
	}
	changeBPS, comparable := OfficialPriceChangeBPS(m.Tiers, tiers)
	if !comparable {
		return false, false, 0, 0, OfficialPriceReasonStructure
	}
	equal := changeBPS == 0
	if m.VerifiedAt > now {
		return false, false, changeBPS, 0, OfficialPriceReasonSource
	}
	validUntil = now + 7*86400
	// 促销截止时间只约束已核实的旧价，不能永久封禁同名模型的新标准价。
	if m.ID == "gpt-5.6-sol" {
		for _, promo := range OfficialModels() {
			if promo.ID != m.ID {
				continue
			}
			if delta, ok := OfficialPriceChangeBPS(promo.Tiers, tiers); ok && delta == 0 {
				validUntil = min(validUntil, promo.ValidUntil)
				if validUntil <= now {
					return false, false, changeBPS, 0, OfficialPriceReasonPromotion
				}
			}
		}
	}
	if validUntil <= now {
		return false, false, changeBPS, 0, OfficialPriceReasonSource
	}
	if m.PriceMode == "manual" {
		return false, false, changeBPS, validUntil, OfficialPriceReasonManual
	}
	if m.PriceMode == "" && !equal {
		return false, true, changeBPS, validUntil, OfficialPriceReasonUnverified
	}
	if !equal && changeBPS > thresholdBPS {
		return false, true, changeBPS, validUntil, OfficialPriceReasonReview
	}
	// 重复抓取只更新检查记录，不重置正在使用的核验时间和到期日。
	// 提前两天续价，避免正常轮询期间反复产生临期提醒。
	if equal && m.PriceMode == "official" && m.ValidUntil > now+2*86400 && m.ValidUntil <= validUntil {
		return true, false, 0, validUntil, ""
	}
	m.PriceMode, m.Tiers, m.VerifiedAt, m.ValidUntil = "official", slices.Clone(tiers), now, validUntil
	return true, false, changeBPS, validUntil, ""
}

// RefreshOfficialModel keeps the legacy feed-worker contract for callers that do not
// need review metadata. New scheduling paths use ReviewOfficialModelPrice directly.
func RefreshOfficialModel(m *Model, url string, tiers []Tier, now int64) bool {
	applied, _, _, _, _ := ReviewOfficialModelPrice(m, url, tiers, now, 1000000)
	return applied
}
