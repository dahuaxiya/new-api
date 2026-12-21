package retailprice_test

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// fixture loads synthetic tariffs, not a claim about any provider's official prices.
func fixture(t *testing.T) (retailprice.Book, retailprice.KeyPolicy) {
	t.Helper()
	raw, err := os.ReadFile("testdata/book.json")
	require.NoError(t, err)
	var book retailprice.Book
	require.NoError(t, common.Unmarshal(raw, &book))
	cap := retailprice.Prices{Input: "100", Output: "100", CacheRead: "100", CacheWrite: "100", CacheWrite1h: "100"}
	return book, retailprice.KeyPolicy{ProductID: "standard", AcceptFloating: true, Caps: map[string]retailprice.Prices{"gpt-4o": cap}, MaxRequestCNY: "10", DailyBudgetCNY: "10"}
}

// TestSavedFactorPrecision 验证保存倍率只限制最多三位，不给整数或短小数补零。
func TestSavedFactorPrecision(t *testing.T) {
	for input, want := range map[string]string{"1": "1", "0.6": "0.6", "1.25": "1.25", "0.123": "0.123", "0.1234": "0.123", "0.1235": "0.124", "0.9999": "1"} {
		got, err := retailprice.NormalizeFixedGroupFactor(input)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

// TestLegacyFollowQuote 验证旧组补存前后的报价精度一致，采购底价仍以原值核对。
func TestLegacyFollowQuote(t *testing.T) {
	book, key := fixture(t)
	p := &book.Products[0]
	p.Public, p.BindingGroup, p.RateSourceChannelID = true, "claude-max", 101
	book.GroupBindings = []retailprice.GroupBinding{{LocalGroup: p.BindingGroup, ChannelID: 101, UpstreamGroup: "up"}}
	book.PublicRateSync = retailprice.PublicRateSync{Enabled: true, Snapshot: &retailprice.PublicRateSnapshot{Source: "https://aixingxing.pro/api/public/rates", UpdatedAt: 1, FetchedAt: 1, Groups: []retailprice.PublicRate{{Group: "up", Multiplier: "1.1"}}}}
	book.MarginBPS = 1000
	q, err := book.MakeQuote(281, "default", key, "gpt-4o", 1, []int{101}, 2)
	require.NoError(t, err)
	require.Equal(t, "1.222", q.SaleFactorText())
	require.Equal(t, "12.22", q.Sale[0].Prices.Input)
	require.Equal(t, "1.1", q.GroupMultiplier)
	require.NoError(t, book.RefreshFollowSaleMultiplier(p))
	require.Equal(t, q.SaleFactorText(), p.FollowSaleMultiplier)
	// 零毛利时，若三位售价低于原始采购成本，该线路仍不能承接请求。
	book.MarginBPS, p.FollowSaleMultiplier = 0, ""
	book.PublicRateSync.Snapshot.Groups[0].Multiplier = "1.2224"
	_, err = book.MakeQuote(282, "default", key, "gpt-4o", 1, []int{101}, 2)
	require.ErrorIs(t, err, retailprice.ErrExpired)
	require.Equal(t, "1.222", q.SaleFactorText())
}

// TestPublicMultiplierPrecision 验证公开采购倍率经过快照读写后仍能精确比较成本，手工配置不扩精度。
func TestPublicMultiplierPrecision(t *testing.T) {
	const upstream = "0.045454545454545456"
	const source = "https://aixingxing.pro/api/public/rates"
	book, key := fixture(t)
	product := &book.Products[0]
	product.Public, product.BindingGroup, product.RateSourceChannelID = true, "local", 101
	book.GroupBindings = []retailprice.GroupBinding{{LocalGroup: "local", ChannelID: 101, UpstreamGroup: "up"}}
	book.RateSiteByChannel = map[int]int{101: 1}
	book.SiteFeeds = map[int]retailprice.SiteRateFeed{1: {URL: source, Snapshot: &retailprice.PublicRateSnapshot{
		Source: source, UpdatedAt: 1, FetchedAt: 1, Groups: []retailprice.PublicRate{{Group: "up", Multiplier: upstream}},
	}}}
	book.MarginBPS = 1000
	raw, err := common.Marshal(book)
	require.NoError(t, err)
	var restored retailprice.Book
	require.NoError(t, common.Unmarshal(raw, &restored))
	require.NoError(t, restored.ValidateBindings(2))
	quote, err := restored.MakeQuote(1, "default", key, "gpt-4o", 1, []int{101}, 2)
	require.NoError(t, err)
	require.Equal(t, upstream, quote.GroupMultiplier)
	require.Equal(t, "0.051", quote.SaleFactorText())
	// 如果先按八位小数截断采购成本，就会错误地放行这条亏损线路。
	restored.Products[0].FollowSaleMultiplier = "0.05"
	restored.SiteFeeds[1].Snapshot.Groups[0].Multiplier = "0.050000000000000001"
	_, err = restored.MakeQuote(2, "default", key, "gpt-4o", 1, []int{101}, 2)
	require.ErrorIs(t, err, retailprice.ErrExpired)
	restored.SiteFeeds[1].Snapshot.Groups[0].Multiplier = upstream + "1"
	require.ErrorIs(t, restored.ValidateBindings(2), retailprice.ErrConfig)
	_, err = retailprice.Amount(upstream)
	require.ErrorIs(t, err, retailprice.ErrConfig)
	_, err = retailprice.FixedFactor(upstream)
	require.ErrorIs(t, err, retailprice.ErrConfig)
}

// TestVideoQuoteFreezesBoundedUsage 验证视频选路、按秒预留及恢复报价的数量边界。
func TestVideoQuoteFreezesBoundedUsage(t *testing.T) {
	book, key := fixture(t)
	book.Models[0].Kind, book.Models[0].MaxOutput, book.Models[0].Tiers = "video", 0, nil
	book.Models[0].Video = &retailprice.VideoTariff{MaxDuration: 15, Prices: map[string]string{"480p": "0.4", "720p": "0.6"}}
	book.Products[0].Routes[0].Models["gpt-4o"] = "grok-imagine-video"
	key.StudioCurrent = true
	require.NoError(t, book.Validate(2))
	spec := retailprice.VideoRequest{Duration: 5, Resolution: "480p", AspectRatio: "16:9"}
	quote, err := book.MakeVideoQuote(1, "default", key, "gpt-4o", spec, []int{101}, 2)
	require.NoError(t, err)
	require.Equal(t, "grok-imagine-video", quote.VideoModel)
	require.Equal(t, "0.12", quote.VideoUnitCNY)
	require.Equal(t, "0.6", quote.ReservedCNY)
	// 上架预览须复核全部分辨率，不能因文字阶梯为空将视频误判为缺价。
	catalogQuote, tariff, err := book.MakeCatalogQuote(1, "default", key, book.Models[0], []int{101}, 2)
	require.NoError(t, err)
	require.Empty(t, catalogQuote.Sale)
	require.Equal(t, map[string]string{"480p": "0.12", "720p": "0.18"}, tariff.Prices)
	require.Equal(t, 15, tariff.MaxDuration)
	// 序列化后的冻结报价用于重启恢复，后续价表修改不能影响这一笔费用。
	raw, err := common.Marshal(quote)
	require.NoError(t, err)
	var frozen retailprice.Quote
	require.NoError(t, common.Unmarshal(raw, &frozen))
	book.Models[0].Video.Prices["480p"] = "9"
	amount, err := frozen.ChargeVideo(3)
	require.NoError(t, err)
	require.Equal(t, "0.36", amount.String())
	amount, err = frozen.ChargeVideoDuration(decimal.RequireFromString("2.709"))
	require.NoError(t, err)
	require.Equal(t, "0.32508", amount.String())
	_, err = frozen.ChargeVideoDuration(decimal.RequireFromString("5.001"))
	require.ErrorIs(t, err, retailprice.ErrUsage)
	for _, duration := range []int{-1, 0, 6, 1000000} {
		_, err = frozen.ChargeVideo(duration)
		require.ErrorIs(t, err, retailprice.ErrUsage)
	}
	_, err = frozen.Charge(1, [5]int{1, 1})
	require.ErrorIs(t, err, retailprice.ErrUsage)
	for _, spec := range []retailprice.VideoRequest{
		{Duration: 16, Resolution: "480p", AspectRatio: "16:9"},
		{Duration: 1, Resolution: "1080p", AspectRatio: "16:9"},
		{Duration: 1, Resolution: "720p", AspectRatio: "free"},
	} {
		_, err = book.MakeVideoQuote(1, "default", key, "gpt-4o", spec, []int{101}, 2)
		require.Error(t, err)
	}
	frozen.Video.Duration = 1000000
	_, err = frozen.ChargeVideo(1000000)
	require.ErrorIs(t, err, retailprice.ErrUsage)
	key.MaxRequestCNY = "0.1"
	_, err = book.MakeVideoQuote(1, "default", key, "gpt-4o", spec, []int{101}, 2)
	require.ErrorIs(t, err, retailprice.ErrBudget)
}

// TestCurrencyAndProfitFloor verifies native CNY and numeric USD have no additional FX conversion.
func TestCurrencyAndProfitFloor(t *testing.T) {
	for _, currency := range []string{"USD", "CNY"} {
		t.Run(currency, func(t *testing.T) {
			book, key := fixture(t)
			book.Models[0].Currency = currency
			book.Rates[0].ID = "ChatGPT-稳定"
			book.Products[0].Routes[0].RateID = book.Rates[0].ID
			quote, err := book.MakeQuote(1, "default", key, "gpt-4o", 20, []int{101}, 2)
			require.NoError(t, err)
			require.Equal(t, "3", quote.Sale[0].Prices.Input)
			require.Equal(t, "6", quote.Sale[0].Prices.Output)
			charge, err := quote.Charge(10, [5]int{10, 2, 0, 0, 0})
			require.NoError(t, err)
			require.Equal(t, "0.000042", charge.String())
			book.ReceiptRatio, book.FeeBPS, book.BufferBPS = "0.8", 500, 1000
			quote, err = book.MakeQuote(2, "default", key, "gpt-4o", 20, []int{101}, 2)
			require.NoError(t, err)
			require.Equal(t, "4.34210527", quote.Sale[0].Prices.Input)
		})
	}
}

// TestQuoteFailsClosed checks prices, permissions, validity, and bounded usage before billing.
func TestQuoteFailsClosed(t *testing.T) {
	book, key := fixture(t)
	quote, err := book.MakeQuote(1, "default", key, "gpt-4o", 20, []int{101}, 2)
	require.NoError(t, err)
	key.Caps["gpt-4o"] = quote.Sale[0].Prices
	book.Rates[0].Multiplier = "0.4"
	_, err = book.MakeQuote(2, "default", key, "gpt-4o", 20, []int{101}, 2)
	require.ErrorIs(t, err, retailprice.ErrCap)
	charge, err := quote.Charge(10, [5]int{10, 2, 0, 0, 0})
	require.NoError(t, err)
	require.Equal(t, "0.000042", charge.String(), "accepted quote stays frozen")
	_, err = book.MakeQuote(2, "unauthorized", key, "gpt-4o", 20, []int{101}, 2)
	require.ErrorIs(t, err, retailprice.ErrAccess)
	_, err = book.MakeQuote(2, "default", key, "gpt-4o", 20, []int{101}, 3601)
	require.ErrorIs(t, err, retailprice.ErrExpired)
	for _, counts := range [][5]int{{-1, 2, 0, 0, 0}, {10, 2000001, 0, 0, 0}, {10, 2, 11, 0, 0}} {
		_, err = quote.Charge(10, counts)
		require.ErrorIs(t, err, retailprice.ErrUsage)
	}
	book.Models[0].Tiers = nil
	require.NotPanics(t, func() {
		_, err = book.MakeQuote(2, "default", key, "gpt-4o", 20, []int{101}, 2)
		require.ErrorIs(t, err, retailprice.ErrConfig)
	})
}

// TestQuoteReservesMeasuredInput verifies a short request does not reserve the
// model's entire context while previews retain a model-wide theoretical bound.
func TestQuoteReservesMeasuredInput(t *testing.T) {
	book, key := fixture(t)
	book.Models[0].MaxOutput = 32768
	book.Models[0].Tiers = []retailprice.Tier{{
		UpTo:   1050000,
		Prices: retailprice.Prices{Input: "16", Output: "60", CacheRead: "0.8", CacheWrite: "20", CacheWrite1h: "40"},
	}}
	key.MaxRequestCNY = "999"

	full, err := book.MakeQuote(1, "default", key, "gpt-4o", 32768, []int{101}, 2)
	require.NoError(t, err)
	require.Equal(t, 1050000, full.ReservedInputTokens)
	require.Equal(t, "50.989824", full.ReservedCNY)

	measured, err := book.MakeQuote(1, "default", key, "gpt-4o", 32768, []int{101}, 2, 4445)
	require.NoError(t, err)
	require.Equal(t, 4445, measured.ReservedInputTokens)
	require.Equal(t, "0.803184", measured.ReservedCNY)
	require.Less(t, measured.ReservedCNY, full.ReservedCNY)

	charge, err := measured.Charge(4445, [5]int{4445, 762, 0, 0, 0})
	require.NoError(t, err)
	reserve, err := retailprice.Amount(measured.ReservedCNY)
	require.NoError(t, err)
	require.LessOrEqual(t, charge.Cmp(reserve), 0)

	_, err = book.MakeQuote(1, "default", key, "gpt-4o", 32768, []int{101}, 2, 1050001)
	require.ErrorIs(t, err, retailprice.ErrBudget)
}

// TestContextTiersAndRouteFloor ensures a more expensive fallback is never bought under a cheap quote.
func TestContextTiersAndRouteFloor(t *testing.T) {
	book, key := fixture(t)
	high := book.Models[0].Tiers[0]
	high.UpTo, high.Prices.Input = 2000, "30"
	book.Models[0].Tiers = append(book.Models[0].Tiers, high)
	book.Rates = append(book.Rates, retailprice.Rate{ID: "expensive", Multiplier: "0.5", VerifiedAt: 1, ValidUntil: 3601})
	book.Products[0].Routes = append(book.Products[0].Routes, retailprice.Route{ChannelID: 102, RateID: "expensive", Models: map[string]string{"gpt-4o": "gpt-4o"}})
	quote, err := book.MakeQuote(1, "default", key, "gpt-4o", 20, []int{101, 102}, 2)
	require.NoError(t, err)
	require.Equal(t, []int{101}, quote.Channels)
	amount, err := quote.Charge(1500, [5]int{1000, 2, 500, 0, 0})
	require.NoError(t, err)
	require.Equal(t, "0.009162", amount.String())
	key.Caps["gpt-4o"] = quote.Sale[0].Prices
	_, err = book.MakeQuote(1, "default", key, "gpt-4o", 20, []int{101}, 2)
	require.ErrorIs(t, err, retailprice.ErrCap, "all reachable context tiers must fit the cap")
}

// TestOfficialDraftUsesSavedBindings protects access, overrides and fixed verification expiry.
func TestOfficialDraftUsesSavedBindings(t *testing.T) {
	now := int64(1794916800) // 2026-11-17, within the checked catalog's validity.
	book := retailprice.Book{WalletCNYPerUnit: "1", ReceiptRatio: "1", MarginBPS: 2000,
		GroupBindings: []retailprice.GroupBinding{{LocalGroup: "gpt-normal", ChannelID: 101, UpstreamGroup: "test-group"}},
		PublicRateSync: retailprice.PublicRateSync{Enabled: true, Snapshot: &retailprice.PublicRateSnapshot{
			Source: "https://aixingxing.pro/api/public/rates", UpdatedAt: now, FetchedAt: now,
			Groups: []retailprice.PublicRate{{Group: "test-group", Name: "Test", Multiplier: "0.12"}}}}}
	supplies := []retailprice.CatalogSupply{
		{ID: 101, Models: "gpt-6.1-sol,gpt-image-2.6-sunburst,unknown-alias", Available: true},
		{ID: 102, Models: "gpt-6-astra", Available: true},
	}
	draft := retailprice.GenerateOfficialDraft(book, supplies, now)
	require.NoError(t, draft.Book.Validate(now))
	require.False(t, draft.Book.Enabled, "generation never opens sales")
	require.Empty(t, book.Models, "generation cannot mutate the source book")
	require.Len(t, draft.Book.Models, 2)
	require.Len(t, draft.Book.Products, 1)
	require.True(t, draft.Book.Products[0].Public)
	require.Equal(t, "gpt-normal", draft.Book.Products[0].BindingGroup)
	require.Empty(t, draft.Book.Products[0].UserGroups)
	require.Len(t, draft.Book.Products[0].Routes, 1, "unbound supply never enters a product")
	require.Equal(t, 101, draft.Book.Products[0].Routes[0].ChannelID)
	require.Equal(t, 2000, draft.Book.MarginBPS)
	require.Len(t, draft.Excluded, 1)
	require.Equal(t, "unknown-alias", draft.Excluded[0].Model)
	cap := retailprice.Prices{Input: "100", Output: "100", CacheRead: "100", CacheWrite: "100", CacheWrite1h: "100"}
	policy := retailprice.KeyPolicy{ProductID: draft.Book.Products[0].ID, AcceptFloating: true, Caps: map[string]retailprice.Prices{"gpt-6.1-sol": cap}, MaxRequestCNY: "999", DailyBudgetCNY: "999"}
	quote, err := draft.Book.MakeQuote(1, "gpt-normal", policy, "gpt-6.1-sol", 1024, []int{101}, now)
	require.NoError(t, err)
	require.Equal(t, "0.3", quote.Sale[0].Prices.Input, "upstream 0.12 and 20% margin yield 0.15 sale factor")
	require.Equal(t, "0.6", quote.Sale[1].Prices.Input, "long context cannot use the short tier")
	defaultQuote, err := draft.Book.MakeQuote(1, "default", policy, "gpt-6.1-sol", 1024, []int{101}, now)
	require.NoError(t, err)
	require.Equal(t, quote.Sale, defaultQuote.Sale, "all registered users receive the call group price")
	legacy := draft.Book
	legacy.Products = slices.Clone(draft.Book.Products)
	legacy.Products[0].Public, legacy.Products[0].BindingGroup, legacy.Products[0].UserGroups = false, "", []string{"gpt-normal"}
	_, err = legacy.MakeQuote(1, "default", policy, "gpt-6.1-sol", 1024, []int{101}, now)
	require.ErrorIs(t, err, retailprice.ErrAccess, "reading a legacy book cannot expand access")
	upgraded := retailprice.GenerateOfficialDraft(legacy, supplies, now)
	require.True(t, upgraded.Book.Products[0].Public)
	require.False(t, legacy.Products[0].Public, "draft conversion never modifies the published book")
	legacy.Products[0].UserGroups = []string{"private"}
	require.False(t, retailprice.GenerateOfficialDraft(legacy, supplies, now).Book.Products[0].Public, "custom restrictions survive generation")
	draft.Book.Models[0].Tiers[0].Prices.Input = "3"
	repeated := retailprice.GenerateOfficialDraft(draft.Book, supplies, now+60)
	require.Equal(t, draft.Book, repeated.Book, "operator overrides and existing products survive repeated generation")
	expired := retailprice.GenerateOfficialDraft(book, supplies, now+40*86400)
	require.Empty(t, expired.Book.Models, "generation does not renew the fixed verification date")
	supplies[0].Available = false
	require.Empty(t, retailprice.GenerateOfficialDraft(book, supplies, now).Book.Products, "disabled supply is not offered")
}

// TestDraftAddsSavedOfficialTariffToNewGroup reproduces a new supply group whose models
// were priced after the built-in snapshot. Only an exact, current tariff can gain a route.
func TestDraftAddsSavedOfficialTariffToNewGroup(t *testing.T) {
	now := int64(1794916800)
	price := retailprice.OfficialModels()[0]
	price.ID, price.OfficialModel = "gpt-6.2-sol", "gpt-6.2-sol"
	book := retailprice.Book{Models: []retailprice.Model{price}, GroupBindings: []retailprice.GroupBinding{
		{LocalGroup: "gpt-normal", ChannelID: 1}, {LocalGroup: "gpt-ultrafast", ChannelID: 3},
	}}
	supplies := []retailprice.CatalogSupply{{ID: 1, Models: price.ID, Available: true}, {ID: 3, Models: price.ID, Available: true}}
	draft := retailprice.GenerateOfficialDraft(book, supplies, now)
	require.Empty(t, draft.Excluded)
	require.Equal(t, book.Models, draft.Book.Models)
	require.Len(t, draft.Book.Products, 2)
	for _, p := range draft.Book.Products {
		require.Equal(t, price.ID, p.Routes[0].Models[price.ID])
	}
	// A conflicting or unreadable alias cannot create a same-name route for the second group.
	for _, mapping := range []string{`{"gpt-6.2-sol":"other"}`, `{"gpt-6.2-sol":"other","other":"gpt-6.2-sol"}`, `{`} {
		supplies[1].Mapping = mapping
		result := retailprice.GenerateOfficialDraft(book, supplies, now)
		require.Len(t, result.Book.Products, 1)
		require.Equal(t, "model_mapping_conflict", result.Excluded[0].Reason)
	}
	supplies[1].Mapping = ""
	// 管理员保存并核验的视频价表也应通过相同入口生成分组路由。
	videoBook := book
	video := price
	video.Kind, video.MaxOutput, video.Tiers = "video", 0, nil
	video.Video = &retailprice.VideoTariff{MaxDuration: 15, Prices: map[string]string{"480p": "0.1", "720p": "0.12"}}
	videoBook.Models = []retailprice.Model{video}
	videoDraft := retailprice.GenerateOfficialDraft(videoBook, supplies, now)
	require.Empty(t, videoDraft.Excluded)
	require.Len(t, videoDraft.Book.Products, 2)
	require.Equal(t, video.Video, videoDraft.Book.Models[0].Video)
	book.Models[0].OfficialModel = "other-upstream"
	require.Empty(t, retailprice.GenerateOfficialDraft(book, supplies, now).Book.Products)
	// An expired saved override also wins over a still-valid bundled tariff.
	price = retailprice.OfficialModels()[0]
	price.ValidUntil = now
	book.Models[0], supplies[0].Models = price, price.ID
	require.Empty(t, retailprice.GenerateOfficialDraft(book, supplies, now).Book.Products)
}

// TestPublicCallGroupsPinProcurement prevents account membership from changing a public group's cost.
func TestPublicCallGroupsPinProcurement(t *testing.T) {
	now := int64(1794916800)
	book := retailprice.Book{WalletCNYPerUnit: "1", ReceiptRatio: "1", MarginBPS: 2000,
		GroupBindings:  []retailprice.GroupBinding{{LocalGroup: "normal", ChannelID: 101, UpstreamGroup: "normal"}, {LocalGroup: "premium", ChannelID: 102, UpstreamGroup: "premium"}},
		PublicRateSync: retailprice.PublicRateSync{Enabled: true, Snapshot: &retailprice.PublicRateSnapshot{Source: "https://aixingxing.pro/api/public/rates", UpdatedAt: now, FetchedAt: now, Groups: []retailprice.PublicRate{{Group: "normal", Multiplier: "0.12"}, {Group: "premium", Multiplier: "0.24"}}}}}
	draft := retailprice.GenerateOfficialDraft(book, []retailprice.CatalogSupply{{ID: 101, Models: "gpt-6.1-sol", Available: true}, {ID: 102, Models: "gpt-6.1-sol", Available: true}}, now)
	require.NoError(t, draft.Book.Validate(now))
	cap := retailprice.Prices{Input: "100", Output: "100", CacheRead: "100", CacheWrite: "100", CacheWrite1h: "100"}
	for _, p := range draft.Book.Products {
		policy := retailprice.KeyPolicy{ProductID: p.ID, AcceptFloating: true, Caps: map[string]retailprice.Prices{"gpt-6.1-sol": cap}, MaxRequestCNY: "999", DailyBudgetCNY: "999"}
		for _, account := range []string{"default", "normal", "premium"} {
			q, err := draft.Book.MakeQuote(1, account, policy, "gpt-6.1-sol", 1024, []int{101, 102}, now)
			require.NoError(t, err)
			if p.BindingGroup == "normal" {
				require.Equal(t, "0.3", q.Sale[0].Prices.Input)
				require.Equal(t, []int{101}, q.Channels)
			} else {
				require.Equal(t, "0.6", q.Sale[0].Prices.Input)
				require.Equal(t, []int{102}, q.Channels)
			}
		}
		failed := draft.Book
		failed.PublicRateSync.LastError = "failed"
		_, err := failed.MakeQuote(1, "default", policy, "gpt-6.1-sol", 1024, []int{101, 102}, now)
		require.Error(t, err, "failed synchronization must not fall back to account pricing")
		q, err := draft.Book.MakeQuote(1, "default", policy, "gpt-6.1-sol", 1024, []int{101, 102}, now+86400)
		require.NoError(t, err)
		require.Equal(t, q.Model.ValidUntil, q.ValidUntil)
	}
	invalid := draft.Book
	invalid.Products = slices.Clone(draft.Book.Products)
	invalid.Products[0].BindingGroup = ""
	require.ErrorIs(t, invalid.Validate(now), retailprice.ErrConfig)
}

// TestStudioCurrentBudgets bounds automatic pricing without requiring model-by-model ceilings.
func TestStudioCurrentBudgets(t *testing.T) {
	book, policy := fixture(t)
	policy.StudioCurrent, policy.Caps = true, nil
	policy.MaxRequestCNY, policy.DailyBudgetCNY = "0.01", "50"
	quote, err := book.MakeQuote(1, "default", policy, "gpt-4o", 20, []int{101}, 2)
	require.NoError(t, err)
	require.Equal(t, 411, quote.InputLimit)
	require.Equal(t, "0.009984", quote.ReservedCNY)
	charge, err := quote.Charge(411, [5]int{111, 20, 100, 100, 100})
	require.NoError(t, err)
	reserve, err := retailprice.Amount(quote.ReservedCNY)
	require.NoError(t, err)
	require.True(t, charge.LessThanOrEqual(reserve))
	_, err = quote.Charge(412, [5]int{412, 21, 0, 0, 0})
	require.NoError(t, err, "admission limits do not truncate measured usage")
	book.Rates[0].Multiplier = "0.48"
	increased, err := book.MakeQuote(2, "default", policy, "gpt-4o", 20, []int{101}, 2)
	require.NoError(t, err)
	require.Less(t, increased.InputLimit, quote.InputLimit)
	require.Equal(t, "6", increased.Sale[0].Prices.Input)
	_, err = book.MakeQuote(2, "unauthorized", policy, "gpt-4o", 20, []int{101}, 2)
	require.ErrorIs(t, err, retailprice.ErrAccess)
	_, err = book.MakeQuote(2, "default", policy, "gpt-4o", 20, []int{101}, 3601)
	require.ErrorIs(t, err, retailprice.ErrExpired)
	// Output alone cannot fit: do not silently lower the requested output limit.
	policy.MaxRequestCNY = "0.00001"
	_, err = book.MakeQuote(2, "default", policy, "gpt-4o", 20, []int{101}, 2)
	require.ErrorIs(t, err, retailprice.ErrBudget)
	for _, invalid := range []string{"", "0", "-1", "NaN"} {
		policy.MaxRequestCNY = invalid
		require.Error(t, policy.Validate())
	}
	policy.MaxRequestCNY, policy.StudioCurrent = "5", false
	require.Error(t, policy.Validate(), "ordinary keys still require model ceilings")
}

// TestGroupCurrentPricing follows current group prices without manufacturing customer limits or consent.
func TestGroupCurrentPricing(t *testing.T) {
	book, _ := fixture(t)
	key := retailprice.KeyPolicy{ProductID: "standard", GroupCurrent: true}
	require.NoError(t, key.Validate())
	quote, err := book.MakeQuote(1, "default", key, "gpt-4o", 20, []int{101}, 2)
	require.NoError(t, err)
	require.Equal(t, "3", quote.Sale[0].Prices.Input)
	book.Rates[0].Multiplier = "1"
	raised, err := book.MakeQuote(2, "default", key, "gpt-4o", 20, []int{101}, 2)
	require.NoError(t, err)
	require.NotEqual(t, quote.Sale, raised.Sale)
	_, err = book.MakeQuote(2, "other", key, "gpt-4o", 20, []int{101}, 2)
	require.ErrorIs(t, err, retailprice.ErrAccess)
	key.MaxRequestCNY = "1"
	require.Error(t, key.Validate(), "a group selection must not silently carry a hidden customer cap")
	key.MaxRequestCNY, key.StudioCurrent = "", true
	require.Error(t, key.Validate(), "ordinary group mode cannot impersonate studio mode")
}

// TestRetailModelSync exercises an existing Key on two equivalent routes: incomplete data never
// removes availability, and withdrawing one supply does not change the price or the other supply.
func TestRetailModelSync(t *testing.T) {
	now := int64(1794916800)
	a := retailprice.GroupBinding{LocalGroup: "normal", UpstreamGroup: "up", ChannelID: 1, FollowModels: true}
	b := a
	b.ChannelID = 2
	c := a
	c.LocalGroup = "premium"
	c.FollowModels = false
	book := retailprice.Book{Enabled: true, GroupBindings: []retailprice.GroupBinding{a, b, c}, WalletCNYPerUnit: "1", ReceiptRatio: "1", MarginBPS: 2000, PublicRateSync: retailprice.PublicRateSync{Enabled: true, Snapshot: &retailprice.PublicRateSnapshot{Source: "https://aixingxing.pro/api/public/rates", FetchedAt: now, UpdatedAt: now, Groups: []retailprice.PublicRate{{Group: "up", Multiplier: "0.12"}}}}}
	const text = "gpt-6.1-sol"
	const image = "gpt-image-2"
	names := []string{text, image, "unknown-model"}
	for _, binding := range []retailprice.GroupBinding{a, b, c} {
		book.ApplyModelList(binding, names, nil, now)
	}
	require.Len(t, book.Products, 1)
	require.Equal(t, []string{"unknown-model"}, book.ModelSync[a.SyncID()].Pending)
	key := retailprice.KeyPolicy{GroupCurrent: true, ProductID: book.Products[0].ID}
	quoteCart := func() []int {
		q, err := book.MakeQuote(1, "default", key, text, 1, []int{1, 2}, now)
		require.NoError(t, err)
		require.Equal(t, "0.3", q.Sale[0].Prices.Input)
		return q.Channels
	}
	require.Equal(t, []int{1, 2}, quoteCart())
	book.ApplyModelList(a, []string{image}, nil, now)
	book.ApplyModelList(a, nil, nil, now)
	require.True(t, book.ModelSync[a.SyncID()].Failed)
	require.Equal(t, []int{1, 2}, quoteCart())
	book.ApplyModelList(a, []string{image}, nil, now)
	require.Equal(t, []int{2}, quoteCart())
	// 手动下架覆盖整个分组；恢复手动开关不会重新启用上游已暂停的线路。
	book.Products[0].WithdrawnModels = []string{text}
	book.ApplyModelList(b, names, nil, now)
	_, err := book.MakeQuote(2, "default", key, text, 1, []int{1, 2}, now)
	require.ErrorIs(t, err, retailprice.ErrAccess)
	book.Products[0].WithdrawnModels = nil
	require.Equal(t, []int{2}, quoteCart())
	book.ApplyModelList(a, names, nil, now)
	require.Equal(t, []int{1, 2}, quoteCart())
	require.Empty(t, book.ModelSync[a.SyncID()].Paused)
	// Preserve operator aliases; an expired operator price cannot be replaced by the built-in tariff.
	book.Products[0].Routes[0].Models[text] = "provider-alias"
	for i := range book.Models {
		if book.Models[i].ID == text {
			book.Models[i].ValidUntil = now
		}
	}
	book.ApplyModelList(a, []string{text, "provider-alias"}, nil, now)
	require.Equal(t, "provider-alias", book.Products[0].Routes[0].Models[text])
	require.Contains(t, book.ModelSync[a.SyncID()].Pending, text)
}

// TestImageSaleAfterRestart covers a recorded 154/1650 request and an edit at the site's selling rate.
func TestImageSaleAfterRestart(t *testing.T) {
	book, key := fixture(t)
	book.Models[0].Kind = "image"
	book.Models[0].Tiers[0].Prices = retailprice.Prices{Input: "5", Output: "30", CacheRead: "1.25", CacheWrite: "0", CacheWrite1h: "0"}
	q, err := book.MakeQuote(1, "default", key, "gpt-4o", 0, []int{101}, 2)
	require.NoError(t, err)
	raw, err := common.Marshal(q)
	require.NoError(t, err)
	var frozen retailprice.Quote
	require.NoError(t, common.Unmarshal(raw, &frozen))
	require.Equal(t, retailprice.ImageInputPrices{Input: "2.4", Cached: "0.6"}, frozen.ImageInputSale[0])
	amount, err := frozen.ChargeImage(154, [5]int{154, 1650}, 0, 0)
	require.NoError(t, err)
	require.Equal(t, "0.015081", amount.String())
	amount, err = frozen.ChargeImage(154, [5]int{54, 1650}, 80, 20)
	require.NoError(t, err)
	require.Equal(t, "0.015135", amount.String())
}

// TestReferenceImageCharge checks mixed text/image cache hits at the frozen sale rates.
func TestReferenceImageCharge(t *testing.T) {
	q := retailprice.Quote{Model: retailprice.Model{Kind: "image"}, OutputLimit: 1000, Sale: []retailprice.Tier{{UpTo: 1000, Prices: retailprice.Prices{Input: "5", Output: "30", CacheRead: "1.25", CacheWrite: "0", CacheWrite1h: "0"}}}}
	got, err := q.ChargeImage(100, [5]int{10, 1, 20, 0, 0}, 40, 30)
	require.NoError(t, err)
	require.Equal(t, "0.000485", got.String())
	if _, err = q.ChargeImage(99, [5]int{10, 1, 20, 0, 0}, 40, 30); err == nil {
		t.Fatal("inconsistent input breakdown accepted")
	}
}

// TestManagedGroupSyncKeepsCustomID checks that price-only supply cannot become callable after discovery.
func TestManagedGroupSyncKeepsCustomID(t *testing.T) {
	source := retailprice.GroupBinding{LocalGroup: "group", ChannelID: 1, UpstreamGroup: "source", FollowModels: true}
	supply := retailprice.GroupBinding{LocalGroup: "group", ChannelID: 2, UpstreamGroup: "supply", FollowModels: true}
	book := retailprice.Book{Products: []retailprice.Product{{ID: "existing-custom-id", Public: true, BindingGroup: "group", RateSourceChannelID: 1, Routes: []retailprice.Route{{ChannelID: 2, Models: map[string]string{}}}}}}
	book.ApplyModelList(source, []string{"gpt-6.1-sol"}, nil, 1794916800)
	require.Empty(t, book.ApplyModelList(source, nil, nil, 1794916800))
	require.NotContains(t, book.ModelSync, source.SyncID())
	require.Contains(t, book.ApplyModelList(supply, []string{"gpt-6.1-sol"}, nil, 1794916800), "gpt-6.1-sol")
	require.Len(t, book.Products, 1)
	require.Equal(t, "existing-custom-id", book.Products[0].ID)
	require.Len(t, book.Products[0].Routes, 1)
	require.Equal(t, 2, book.Products[0].Routes[0].ChannelID)
}

// TestGroupTextDeposit 验证暂扣只使用本次输入估算，实际结算仍计输出和缓存。
func TestGroupTextDeposit(t *testing.T) {
	book, _ := fixture(t)
	key := retailprice.KeyPolicy{ProductID: "standard", GroupCurrent: true}
	quote, err := book.MakeQuote(1, "default", key, "gpt-4o", 20, []int{101}, 2, 100)
	require.NoError(t, err)
	require.True(t, quote.EstimatedTextHold)
	require.Equal(t, "0.0003", quote.ReservedCNY)
	actual, err := quote.Charge(100, [5]int{100, 20, 0, 0, 0})
	require.NoError(t, err)
	require.Equal(t, "0.00042", actual.String())
}

// TestXingTariffQuote exercises a real cap-checked quote on either side of the Shanghai peak boundary.
func TestXingTariffQuote(t *testing.T) {
	const expr = `weekday("Asia/Shanghai") >= 1 && weekday("Asia/Shanghai") <= 5 && ((hour("Asia/Shanghai") >= 9 && hour("Asia/Shanghai") < 12) || (hour("Asia/Shanghai") >= 14 && hour("Asia/Shanghai") < 18)) && !((month("Asia/Shanghai") == 11 && day("Asia/Shanghai") >= 25 && day("Asia/Shanghai") <= 25)) ? tier("peak", p * 2 + cr * 0.04 + c * 8) : tier("off_peak", p * 1 + cr * 0.02 + c * 4)`
	const name = "deepseek-v4-pro"
	const group = "满血ds官key"
	b, k := fixture(t)
	base := time.Date(2026, 11, 30, 0, 59, 59, 0, time.UTC).Unix()
	rule, err := retailprice.ParseXingTariff(expr)
	require.NoError(t, err)
	rule.Group, rule.Model, rule.Channel, rule.Checked = group, name, 101, base
	for _, bad := range []string{expr + " + 1", strings.Replace(expr, "cr * 0.04", "cr * -1", 1), strings.Replace(expr, "<= 25", "<= 99", 1)} {
		_, e := retailprice.ParseXingTariff(bad)
		require.Error(t, e)
	}
	b.Models[0].ID = name
	b.Products[0].Public = true
	b.Products[0].BindingGroup = "ds"
	b.Products[0].RateSourceChannelID = 101
	b.Products[0].Routes[0].Models = map[string]string{name: name}
	b.GroupBindings = []retailprice.GroupBinding{{LocalGroup: "ds", ChannelID: 101, UpstreamGroup: group}}
	b.PublicRateSync = retailprice.PublicRateSync{Enabled: true, Snapshot: &retailprice.PublicRateSnapshot{Source: "https://aixingxing.pro/api/public/rates", UpdatedAt: base, FetchedAt: base, Groups: []retailprice.PublicRate{{Group: group, Multiplier: "0.55"}}}}
	b.RateSiteByChannel = map[int]int{101: 1}
	b.SiteFeeds = map[int]retailprice.SiteRateFeed{1: {URL: b.PublicRateSync.Snapshot.Source, Snapshot: b.PublicRateSync.Snapshot}}
	b.XingTariffs = map[string]map[string]retailprice.XingTariff{"standard": {name: rule}}
	k.Caps[name] = k.Caps["gpt-4o"]
	quote := func(now int64) (*retailprice.Quote, error) {
		return b.MakeQuote(2, "default", k, name, 10, []int{101}, now, 10)
	}
	// 相同模型和组名不足以证明渠道属于星行。撤销站点映射后不能跨站继续报价。
	delete(b.RateSiteByChannel, 101)
	_, e := quote(base)
	require.ErrorIs(t, e, retailprice.ErrExpired)
	b.RateSiteByChannel[101] = 1
	early, e := quote(base)
	require.NoError(t, e)
	late, e := quote(base + 1)
	require.NoError(t, e)
	require.Equal(t, "0.688", early.Sale[0].Prices.Input)
	require.Equal(t, "1.376", late.Sale[0].Prices.Input)
	require.Equal(t, "0.02752", late.Sale[0].Prices.CacheRead)
	require.Equal(t, "5.504", late.Sale[0].Prices.Output)
	// 目录必须沿用实际渠道报价；到午休时当前档位和下一次切换时间同步变化。
	periods := rule.CatalogPeriods(late, base+1)
	require.Equal(t, late.Sale[0].Prices, periods["peak"])
	require.Equal(t, early.Sale[0].Prices, periods["off_peak"])
	noon := base + 1 + 3*3600
	require.Equal(t, noon, periods["next_change"])
	require.Equal(t, false, rule.CatalogPeriods(late, noon)["is_peak"])
	require.Equal(t, noon+2*3600, rule.CatalogPeriods(late, noon)["next_change"])

	// A completed off-peak request settles at its accepted price even after the new peak quote exists.
	fee, e := early.Charge(100, [5]int{100, 5, 0, 0, 0})
	require.NoError(t, e)
	require.Equal(t, "0.00008256", fee.String())
	k.Caps[name] = retailprice.Prices{Input: "1", Output: "10", CacheRead: "1", CacheWrite: "2", CacheWrite1h: "2"}
	_, e = quote(base + 1)
	require.ErrorIs(t, e, retailprice.ErrCap)
	_, e = quote(base + retailprice.XingTariffTTL)
	require.ErrorIs(t, e, retailprice.ErrExpired)
	for _, day := range []int{25, 28} {
		now := time.Date(2026, 11, day, 2, 0, 0, 0, time.UTC).Unix()
		rule.Checked = now
		m, e := rule.Effective(b.Models[0], now)
		require.NoError(t, e)
		require.Equal(t, "1", m.Tiers[0].Prices.Input)
	}
}

// TestStandingManualRate 验证只有显式长期采购价能跨过原到期日，模型价到期仍停止接单。
func TestStandingManualRate(t *testing.T) {
	book, key := fixture(t)
	rate := &book.Rates[0]
	dayEight := rate.VerifiedAt + 8*86400
	book.Models[0].ValidUntil = dayEight + 3600
	rate.ValidUntil = rate.VerifiedAt + 7*86400
	require.NoError(t, book.Validate(dayEight))
	_, err := book.MakeQuote(1, "default", key, "gpt-4o", 1, []int{101}, dayEight)
	require.ErrorIs(t, err, retailprice.ErrExpired)
	rate.ValidUntil++
	require.Error(t, book.Validate(dayEight))
	rate.UntilChanged = true
	require.Error(t, book.Validate(dayEight))
	rate.ValidUntil = 0
	require.NoError(t, book.Validate(dayEight))
	q, err := book.MakeQuote(2, "default", key, "gpt-4o", 1, []int{101}, dayEight)
	require.NoError(t, err)
	require.Equal(t, []int{101}, q.Channels)
	require.Equal(t, book.Models[0].ValidUntil, q.ValidUntil)
	_, err = book.MakeQuote(2, "default", key, "gpt-4o", 1, []int{101}, q.ValidUntil)
	require.ErrorIs(t, err, retailprice.ErrExpired)
	rate.UntilChanged = false
	require.Error(t, book.Validate(dayEight))
}

// TestGrokVideoRecovery 复现旧基价过期且通用目录连续缺失的线上组合，并检查报价隔离与失效边界。
func TestGrokVideoRecovery(t *testing.T) {
	const name = "grok-imagine-video"
	const group = "Grok-Ultra"
	b, _ := fixture(t)
	now := time.Now().Unix()
	m := retailprice.Model{ID: name, OfficialModel: name, Kind: "video", PriceMode: "manual", Source: retailprice.XingPricingURL, Currency: "USD", VerifiedAt: now - 100, ValidUntil: now - 1, Video: &retailprice.VideoTariff{MaxDuration: 15, Prices: map[string]string{"480p": "0.09", "720p": "0.11"}}}
	b.Models = []retailprice.Model{m}
	p := &b.Products[0]
	p.Public = true
	p.BindingGroup = "grok-ultra"
	p.RateSourceChannelID = 101
	p.Routes[0].Models = map[string]string{name: name}
	bind := retailprice.GroupBinding{LocalGroup: p.BindingGroup, UpstreamGroup: group, ChannelID: 101, FollowModels: true}
	b.GroupBindings = []retailprice.GroupBinding{bind}
	b.RateSiteByChannel = map[int]int{101: 1}
	const url = "https://aixingxing.pro/api/public/rates"
	b.SiteFeeds = map[int]retailprice.SiteRateFeed{1: {URL: url, Snapshot: &retailprice.PublicRateSnapshot{Source: url, UpdatedAt: now, FetchedAt: now, Groups: []retailprice.PublicRate{{Group: group, Multiplier: "1.2"}}}}}
	b.ModelSync = map[string]retailprice.ModelSyncState{bind.SyncID(): {Paused: []string{name}, Missing: []string{name}}}
	key := retailprice.KeyPolicy{GroupCurrent: true, ProductID: p.ID}
	spec := retailprice.VideoRequest{Duration: 5, Resolution: "720p", AspectRatio: "16:9"}
	_, err := b.MakeVideoQuote(1, "default", key, name, spec, []int{101}, now)
	require.ErrorIs(t, err, retailprice.ErrExpired)
	rule := retailprice.XingTariff{Group: group, Model: name, Channel: 101, Checked: now, VideoPrices: map[string]string{"480p": "0.1", "720p": "0.12", "1080p": "0.15"}}
	b.XingTariffs = map[string]map[string]retailprice.XingTariff{p.ID: {name: rule}}
	q, err := b.MakeVideoQuote(2, "default", key, name, spec, []int{101}, now)
	require.NoError(t, err)
	require.Equal(t, "0.9", q.ReservedCNY)
	require.Equal(t, "0.11", m.Video.Prices["720p"])
	b.ApplyModelList(bind, []string{"grok-imagine-image"}, nil, now)
	require.Empty(t, b.ModelSync[bind.SyncID()].Paused)
	_, tariff, err := b.MakeCatalogQuote(2, "default", key, m, []int{101}, now)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"480p": "0.15", "720p": "0.18"}, tariff.Prices)
	rule.VideoPrices["720p"] = "0.2"
	require.Equal(t, "0.18", q.VideoUnitCNY)
	_, err = b.MakeVideoQuote(2, "default", key, name, spec, []int{101}, now+retailprice.XingTariffTTL)
	require.ErrorIs(t, err, retailprice.ErrExpired)
	p.WithdrawnModels = []string{name}
	_, err = b.MakeVideoQuote(2, "default", key, name, spec, []int{101}, now)
	require.ErrorIs(t, err, retailprice.ErrAccess)
}
