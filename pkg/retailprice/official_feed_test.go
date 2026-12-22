package retailprice

import (
	"github.com/stretchr/testify/require"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestOfficialPromotionReview 验证促销到期只封住旧价，新价超阈值时不更新现价和有效期。
func TestOfficialPromotionReview(t *testing.T) {
	m := OfficialModels()[3]
	require.Equal(t, "gpt-5.6-sol", m.ID)
	m.PriceMode = "official"
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC).Unix()
	old := m
	applied, pending, _, until, reason := ReviewOfficialModelPrice(&m, OpenAIPriceURL, m.Tiers, now, DefaultReviewBPS)
	require.False(t, applied || pending)
	require.Zero(t, until)
	require.Equal(t, OfficialPriceReasonPromotion, reason)
	next := slices.Clone(m.Tiers)
	next[0].Prices.Input, next[0].Prices.Output = "5", "30"
	applied, pending, delta, until, reason := ReviewOfficialModelPrice(&m, OpenAIPriceURL, next, now, DefaultReviewBPS)
	require.False(t, applied)
	require.True(t, pending)
	require.Equal(t, OfficialPriceReasonReview, reason)
	require.Equal(t, 5000, delta)
	require.Equal(t, now+7*86400, until)
	require.Equal(t, old, m)
	// 包含长上下文缓存项，不能先四舍五入到阈值以内。
	next = slices.Clone(m.Tiers)
	next[1].Prices.CacheRead = "0.88000001"
	_, pending, delta, _, _ = ReviewOfficialModelPrice(&m, OpenAIPriceURL, next, now, DefaultReviewBPS)
	require.True(t, pending)
	require.Equal(t, 1001, delta)
	next[1].Prices.CacheRead = "0.88"
	applied, pending, _, _, _ = ReviewOfficialModelPrice(&m, OpenAIPriceURL, next, now, DefaultReviewBPS)
	require.True(t, applied)
	require.False(t, pending)
}

// TestOfficialStandardFeed fixes the currency, tier ordering and table boundary at the HTTP document boundary.
func TestOfficialStandardFeed(t *testing.T) {
	header := "Flagship models\nSpeed\nPrices per 1M tokens.\nStandard\n### Standard pricing data\n" + standardHeader + "\n| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n"
	row := "| gpt-6.1-sol | $2 | $10 | $0.1 | $2.5 | $5 | $4 | $15 | $0.2 | $5 | $10 |"
	doc := header + row + "\n\n| Model | Other |\n| --- | --- |\n\nShort context: ≤272K input tokens. Long context: >272K input tokens.\n"
	m := OfficialModels()[0]
	prices := ParseOfficialPrices(OpenAIPriceURL, doc)
	require.Equal(t, m.Tiers, prices[m.ID])
	for _, bad := range []string{strings.Replace(doc, "Standard pricing data", "Batch pricing data", 1), strings.Replace(doc, "Prices per 1M", "Prices per 1K", 1), strings.Replace(doc, "$0.1", "€0.1", 1), strings.Replace(doc, row, row+"\n"+row, 1)} {
		require.Empty(t, ParseOfficialPrices(OpenAIPriceURL, bad))
	}
	now := m.VerifiedAt + 3600
	require.True(t, RefreshOfficialModel(&m, OpenAIPriceURL, prices[m.ID], now))
	old := m
	require.True(t, RefreshOfficialModel(&m, OpenAIPriceURL, prices[m.ID], now+3600))
	require.Equal(t, old, m, "identical observations must not generate an audit version")
	changed := slices.Clone(prices[m.ID])
	changed[0].Prices.Input = "3"
	require.True(t, RefreshOfficialModel(&m, OpenAIPriceURL, changed, now+4000))
	require.Equal(t, "2", old.Tiers[0].Prices.Input, "accepted snapshots keep their prices")
	m.PriceMode = "manual"
	require.False(t, RefreshOfficialModel(&m, OpenAIPriceURL, prices[m.ID], now+5000))
	m.PriceMode = ""
	require.False(t, RefreshOfficialModel(&m, OpenAIPriceURL, prices[m.ID], now+5000))
	require.False(t, RefreshOfficialModel(&old, OpenAIPriceURL, nil, now+5000))
}

// TestOfficialVendorDimensions verifies Claude cache durations and image modality pairing.
// A missing footnote or duplicated modality must never renew an old price.
func TestOfficialVendorDimensions(t *testing.T) {
	note := "Cache hits and refreshes on Claude Opus 5.5 and Claude Sonnet 5.5 are priced at 0.05x the base input price."
	doc := "All prices are in USD.\n## Model pricing\nThe following table shows pricing for all Claude models:\n" + claudeHeader + "\n| :---- | :---- | :---- | :---- | :---- | :---- |\n| Claude Opus 5.5 | $4 / MTok | $5 / MTok | $8 / MTok | $0.2 / MTok<sup>2</sup> | $20 / MTok |\n\n" + note + "\ninclude the full [1M token context window](https://platform.claude.com/docs/en/build-with-claude/context-windows) at standard pricing."
	require.Equal(t, []Tier{{1000000, Prices{"4", "20", "0.2", "5", "8"}}}, ParseOfficialPrices(ClaudePriceURL, doc)["claude-opus-5-5"])
	require.Empty(t, ParseOfficialPrices(ClaudePriceURL, strings.Replace(doc, note, "new condition", 1)))
	doc = "Multimodal models\nPrices per 1M tokens unless noted.\nImages\nSpeed\nStandard\n### Grouped Pricing Table data\n" + imagesHeader + "\n| --- | --- | --- | --- | --- |\n| gpt-image-2 | Image | $8 | $30 | $2 |\n| gpt-image-2 | Text | $5 | - | $1.25 |"
	require.Equal(t, []Tier{{32000, Prices{"5", "30", "1.25", "0", "0"}}}, ParseOfficialPrices(OpenAIPriceURL, doc)["gpt-image-2"])
	require.Empty(t, ParseOfficialPrices(OpenAIPriceURL, strings.Replace(doc, "| Text |", "| Image |", 1)))
}

// TestOfficialContextAndAnchor 验证新文档的整单切档规则，并确保部分表失效不影响独立的图片表。
func TestOfficialContextAndAnchor(t *testing.T) {
	const rule = "For models and service tiers with **Long** rates, use **Short** for requests with up to 272,000 input tokens, including cached input. Above 272,000 input tokens, Long rates apply to all input and output tokens in that request."
	doc := "Flagship models\n" + rule + "\nSpeed\nPrices per 1M tokens.\nStandard\n### Standard pricing data\n" + standardHeader + "\n| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n| gpt-6.1-sol | $2 | $10 | $0.1 | $2.5 | $5 | $4 | $15 | $0.2 | $5 | $10 |\n\nMultimodal models\nPrices per 1M tokens unless noted.\n<a id=\"image-generation\"></a>\nImages\nSpeed\nStandard\n### Grouped Pricing Table data\n" + imagesHeader + "\n| --- | --- | --- | --- | --- |\n| gpt-image-2 | Image | $8 | $30 | $2 |\n| gpt-image-2 | Text | $5 | - | $1.25 |"
	feed := ParseOfficialFeed(OpenAIPriceURL, doc)
	require.Equal(t, OfficialModels()[0].Tiers, feed.Prices["gpt-6.1-sol"])
	require.Equal(t, "30", feed.Prices["gpt-image-2"][0].Prices.Output)
	broken := ParseOfficialFeed(OpenAIPriceURL, strings.Replace(doc, "272,000", "273,000", 1))
	require.True(t, broken.TextFailed)
	require.False(t, broken.ImageFailed)
	require.NotContains(t, broken.Prices, "gpt-6.1-sol")
	require.Contains(t, broken.Prices, "gpt-image-2")
}

// TestClaudeCacheNoteMembership 防止相似名称、错误倍率或调整后的脚注误给旧模型续价。
func TestClaudeCacheNoteMembership(t *testing.T) {
	doc := "All prices are in USD.\n## Model pricing\nThe following table shows pricing for all Claude models:\n" + claudeHeader + "\n| --- | --- | --- | --- | --- | --- |\n| Claude Opus 5.5 | $4 / MTok | $5 / MTok | $8 / MTok | $0.20 / MTok<sup>2</sup> | $20 / MTok |\n\n*<sup>2 Cache hits and refreshes on Claude Opus 5.6, Claude Opus 5.5, Claude Sonnet 5.6, and Claude Sonnet 5.5 are priced at 0.05x the base input price.</sup>*\ninclude the full [1M token context window](https://platform.claude.com/docs/en/build-with-claude/context-windows) at standard pricing."
	require.Contains(t, ParseOfficialPrices(ClaudePriceURL, doc), "claude-opus-5-5")
	for _, bad := range []string{strings.Replace(doc, "5.5,", "5.50,", 1), strings.Replace(doc, "0.05x", "0.5x", 1), strings.Replace(doc, "$0.20", "$0.25", 1), strings.Replace(doc, "2 Cache", "1 Cache", 1)} {
		feed := ParseOfficialFeed(ClaudePriceURL, bad)
		require.Empty(t, feed.Prices)
		require.True(t, feed.Unsupported["claude-opus-5-5"])
	}
}
