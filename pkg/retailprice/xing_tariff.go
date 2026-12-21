package retailprice

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const XingPricingURL = "https://aixingxing.pro/api/pricing"
const XingTariffTTL = 15 * 60

// XingTariff is a verified, group-specific contract. Historical books omit this opt-in overlay.
type XingTariff struct {
	VideoPrices map[string]string `json:"video_prices,omitempty"`
	Peak        Prices            `json:"peak"`
	OffPeak     Prices            `json:"off_peak"`
	Hours       [4]int            `json:"hours"`
	Holidays    [][3]int          `json:"holidays,omitempty"`
	Channel     int               `json:"channel"`
	Group       string            `json:"group"`
	Model       string            `json:"model"`
	Checked     int64             `json:"checked"`
}

// Only the supplier's documented calendar and linear token leaves are treated as data.
// A new operator, token dimension or time zone requires review; never execute remote code.
const tz = `\("Asia/Shanghai"\)`
const hours = `\(hour` + tz + ` >= (\d{1,2}) && hour` + tz + ` < (\d{1,2})\)`
const money = `([0-9]+(?:\.[0-9]+)?)`
const leaf = `p \* ` + money + ` \+ cr \* ` + money + ` \+ c \* ` + money

var calendarHead = regexp.MustCompile(`^weekday` + tz + ` >= 1 && weekday` + tz + ` <= 5 && \(` + hours + ` \|\| ` + hours + `\)`)
var holidayPart = regexp.MustCompile(`^\(month` + tz + ` == (\d{1,2}) && day` + tz + ` >= (\d{1,2}) && day` + tz + ` <= (\d{1,2})\)$`)
var tariffLeaves = regexp.MustCompile(`^tier\("peak", ` + leaf + `\) : tier\("off_peak", ` + leaf + `\)$`)

// ParseXingTariff accepts only complete known schedules, including the supplier's own holiday exceptions.
func ParseXingTariff(expression string) (XingTariff, error) {
	var out XingTariff
	if len(expression) > 8192 {
		return out, ErrConfig
	}
	condition, branches, ok := strings.Cut(expression, " ? ")
	if !ok {
		return out, ErrConfig
	}
	h := calendarHead.FindStringSubmatch(condition)
	rates := tariffLeaves.FindStringSubmatch(branches)
	if h == nil || rates == nil {
		return out, ErrConfig
	}
	for i := range out.Hours {
		out.Hours[i], _ = strconv.Atoi(h[i+1])
	}
	a := out.Hours
	if !(a[0] < a[1] && a[1] <= a[2] && a[2] < a[3] && a[3] <= 24) {
		return out, ErrConfig
	}
	if rest := strings.TrimPrefix(condition, h[0]); rest != "" {
		if !strings.HasPrefix(rest, " && !(") || !strings.HasSuffix(rest, ")") {
			return out, ErrConfig
		}
		for part := range strings.SplitSeq(rest[len(" && !("):len(rest)-1], " || ") {
			m := holidayPart.FindStringSubmatch(part)
			if m == nil || len(out.Holidays) >= 32 {
				return out, ErrConfig
			}
			var span [3]int
			for j := range span {
				span[j], _ = strconv.Atoi(m[j+1])
			}
			if span[0] < 1 || span[0] > 12 || span[1] < 1 || span[1] > span[2] || span[2] > 31 {
				return out, ErrConfig
			}
			out.Holidays = append(out.Holidays, span)
		}
	}
	for i := 1; i < len(rates); i++ {
		d, e := Amount(rates[i])
		if e != nil || !d.IsPositive() {
			return out, ErrConfig
		}
	}
	// The upstream expression bills unspecified input classes at p, never at zero.
	out.Peak = Prices{Input: rates[1], CacheRead: rates[2], Output: rates[3], CacheWrite: rates[1], CacheWrite1h: rates[1]}
	out.OffPeak = Prices{Input: rates[4], CacheRead: rates[5], Output: rates[6], CacheWrite: rates[4], CacheWrite1h: rates[4]}
	return out, nil
}

// IsXingVideo 限定已接入工作台的异步视频协议，不把同前缀的新型号自动纳入计费。
func IsXingVideo(name string) bool {
	return name == "grok-imagine-video" || name == "grok-imagine-video-1.5"
}

// 只允许已确认的分辨率和秒数表达式。插件增加音频、图片等独立收费项时必须重新核价。
var videoExpression = regexp.MustCompile(`^u\("resolution"\) == "1080p" \? tier\("1080p", ` + money + ` \* u\("seconds"\)\) : u\("resolution"\) == "720p" \? tier\("720p", ` + money + ` \* u\("seconds"\)\) : tier\("480p", ` + money + ` \* u\("seconds"\)\)$`)

// ParseXingVideoTariff 只提取固定结构中的十进制单价，绝不执行供应商提供的表达式。
func ParseXingVideoTariff(expression string) (XingTariff, error) {
	if len(expression) > 1024 {
		return XingTariff{}, ErrConfig
	}
	match := videoExpression.FindStringSubmatch(expression)
	if match == nil {
		return XingTariff{}, ErrConfig
	}
	prices := map[string]string{}
	for i, resolution := range []string{"1080p", "720p", "480p"} {
		price, err := Amount(match[i+1])
		if err != nil || !price.IsPositive() {
			return XingTariff{}, ErrConfig
		}
		prices[resolution] = price.String()
	}
	return XingTariff{VideoPrices: prices}, nil
}

// SupportsXingTariff 校验本地定价类型，防止别名或误配的文本模型误用按秒合同。
func (m Model) SupportsXingTariff() bool {
	if IsXingVideo(m.ID) {
		return m.Kind == "video" && m.OfficialModel == m.ID && m.Video != nil
	}
	return len(m.Tiers) == 1 && (m.Kind == "" || m.Kind == "text")
}

// XingTarget returns the single priced route; do not accidentally apply one supplier's price to a backup.
func (b Book) XingTarget(p Product, name string) (int, string, string, bool) {
	if !IsXingVideo(name) && name != "deepseek-flash" && name != "deepseek-v4.1-flash" && name != "deepseek-v4-pro" {
		return 0, "", "", false
	}
	ch := p.RateSourceChannelID
	bind := b.Binding(p.BindingGroup, ch)
	if bind == nil || (IsXingVideo(name) && bind.UpstreamGroup != "Grok-Ultra") || ch <= 0 || b.UnavailableRateChannels[ch] {
		return 0, "", "", false
	}
	// 历史全站倍率不能证明渠道归属；只有绑定到星行站点的渠道可以采用这份基价。
	if site := b.RateSiteByChannel[ch]; site <= 0 || RateFeedOrigin(b.SiteFeeds[site].URL) != "https://aixingxing.pro" {
		return 0, "", "", false
	}
	for _, r := range p.Routes {
		if r.ChannelID == ch && r.Models[name] == name {
			return ch, bind.UpstreamGroup, name, true
		}
	}
	return 0, "", "", false
}

// Effective 把有效的上游合同冻结为独立报价，续期和改价不能改变在途订单。
func (s XingTariff) Effective(m Model, now int64) (Model, error) {
	if s.Checked <= 0 || s.Checked > now+30 || now >= s.Checked+XingTariffTTL || !m.SupportsXingTariff() {
		return m, ErrExpired
	}
	if m.Kind == "video" {
		if s.Model != m.ID || s.Group != "Grok-Ultra" {
			return m, ErrConfig
		}
		// 两款上游价格表达式相同，但老版不支持 1080p。只更新本地登记过的规格，保留时长限制。
		video := &VideoTariff{MaxDuration: m.Video.MaxDuration, Prices: map[string]string{}}
		for resolution := range m.Video.Prices {
			price, err := Amount(s.VideoPrices[resolution])
			if err != nil || !price.IsPositive() {
				return m, ErrConfig
			}
			video.Prices[resolution] = price.String()
		}
		m.Video = video
		m.Source, m.Currency, m.VerifiedAt, m.ValidUntil = XingPricingURL, "USD", s.Checked, s.Checked+XingTariffTTL
		return m, nil
	}
	prices := s.OffPeak
	if s.isPeak(now) {
		prices = s.Peak
	}
	for _, v := range prices.Values() {
		n, err := Amount(v)
		if err != nil || !n.IsPositive() {
			return m, ErrConfig
		}
	}
	m.Tiers = []Tier{{UpTo: m.Tiers[0].UpTo, Prices: prices}}
	m.Currency = "USD"
	m.Source = XingPricingURL
	m.PriceMode = "manual"
	m.VerifiedAt = s.Checked
	m.ValidUntil = min(s.Checked+XingTariffTTL, (now/3600+1)*3600)
	return m, nil
}

// isPeak 按供应商的北京时间日历判断请求时刻；节假日例外只适用于声明它的模型。
func (s XingTariff) isPeak(now int64) bool {
	local := time.Unix(now, 0).UTC().Add(8 * time.Hour)
	h := local.Hour()
	a := s.Hours
	return local.Weekday() >= time.Monday && local.Weekday() <= time.Friday && ((h >= a[0] && h < a[1]) || (h >= a[2] && h < a[3])) && !slices.ContainsFunc(s.Holidays, func(r [3]int) bool { return r[0] == int(local.Month()) && local.Day() >= r[1] && local.Day() <= r[2] })
}

// CatalogPeriods 只返回客户售价及生效日历。调用方须先完成同一时刻的渠道报价校验。
func (s XingTariff) CatalogPeriods(q *Quote, now int64) map[string]any {
	peak := s.isPeak(now)
	next := int64(0)
	// 供应商按整点切换。跨周末和长假继续找，全年不切换的规则用零表示。
	for hour := (now/3600 + 1) * 3600; hour <= now+366*86400; hour += 3600 {
		if s.isPeak(hour) != peak {
			next = hour
			break
		}
	}
	return map[string]any{"is_peak": peak, "hours": s.Hours, "holidays": s.Holidays, "next_change": next, "peak": q.salePrices(s.Peak), "off_peak": q.salePrices(s.OffPeak)}
}
