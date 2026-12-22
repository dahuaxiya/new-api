package retailprice_test

import (
	"testing"

	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/stretchr/testify/require"
)

// TestAutomaticSupplyPrices 验证新模型免审批上架、不同组分别定价，调价不影响已冻结的报价。
func TestAutomaticSupplyPrices(t *testing.T) {
	const name = "claude-opus-5-6"
	b, _ := fixture(t)
	g := retailprice.GroupBinding{LocalGroup: "claude-max", ChannelID: 101, UpstreamGroup: "Claude-Max", FollowModels: true}
	b.GroupBindings = []retailprice.GroupBinding{g}
	b.PublicRateSync = retailprice.PublicRateSync{Enabled: true, Snapshot: &retailprice.PublicRateSnapshot{Source: "https://aixingxing.pro/api/public/rates", UpdatedAt: 1, FetchedAt: 1, Groups: []retailprice.PublicRate{{Group: g.UpstreamGroup, Multiplier: "1.1"}}}}
	b.MarginBPS = 2000
	p := &b.Products[0]
	p.Public, p.BindingGroup, p.RateSourceChannelID = true, g.LocalGroup, 101
	policy := retailprice.KeyPolicy{ProductID: p.ID, GroupCurrent: true}
	const source = "https://aixingxing.pro/api/pricing"
	catalog, err := retailprice.ParseSupplyPrices([]byte(`{"success":true,"data":[{"model_name":"claude-opus-5-6","quota_type":0,"enable_groups":["Claude-Max"],"model_ratio":2,"completion_ratio":5,"cache_ratio":0.05,"create_cache_ratio":1.25,"supported_endpoint_types":["anthropic","openai"]}]}`))
	require.NoError(t, err)
	prices := catalog[g.UpstreamGroup]
	require.Contains(t, b.ApplyPricedModelList(g, []string{name}, nil, 2, source, prices), name)
	require.Empty(t, b.ModelSync[g.SyncID()].Pending)
	q, err := b.MakeQuote(1, "default", policy, name, 10, []int{101}, 2, 100)
	require.NoError(t, err)
	require.Equal(t, retailprice.Prices{Input: "4", Output: "20", CacheRead: "0.2", CacheWrite: "5", CacheWrite1h: "8"}, q.Model.Tiers[0].Prices)
	require.Equal(t, "5.5", q.Sale[0].Prices.Input)
	other := g
	other.LocalGroup = "secondary"
	b.GroupBindings = append(b.GroupBindings, other)
	b.ApplyPricedModelList(other, []string{name}, nil, 2, source, prices)
	prices[name] = []retailprice.Tier{{UpTo: 2000000, Prices: retailprice.Prices{Input: "6", Output: "30", CacheRead: "0.3", CacheWrite: "7.5", CacheWrite1h: "12"}}}
	b.ApplyPricedModelList(g, []string{name}, nil, 3, source, prices)
	updated, err := b.MakeQuote(2, "default", policy, name, 10, []int{101}, 3, 100)
	require.NoError(t, err)
	require.Equal(t, "8.25", updated.Sale[0].Prices.Input)
	require.Equal(t, "4", q.Model.Tiers[0].Prices.Input)
	second, err := b.MakeQuote(2, "default", retailprice.KeyPolicy{ProductID: retailprice.OfficialProductID(other.LocalGroup), GroupCurrent: true}, name, 10, []int{101}, 3, 100)
	require.NoError(t, err)
	require.Equal(t, "4", second.Model.Tiers[0].Prices.Input)
	b.ApplyPricedModelList(g, nil, nil, 4, source, nil)
	_, err = b.MakeQuote(3, "default", policy, name, 10, []int{101}, 4, 100)
	require.NoError(t, err)
	_, err = b.MakeQuote(3, "default", policy, name, 10, []int{101}, 1900, 100)
	require.ErrorIs(t, err, retailprice.ErrExpired)
	b.ApplyPricedModelList(g, []string{name}, nil, 5, source, map[string][]retailprice.Tier{})
	require.Equal(t, "missing", b.ModelSync[g.SyncID()].PendingReasons[name])
	b.ApplyPricedModelList(g, []string{name}, nil, 5, source, map[string][]retailprice.Tier{name: nil})
	require.Equal(t, "unsupported_billing", b.ModelSync[g.SyncID()].PendingReasons[name])
	_, err = b.MakeQuote(4, "default", policy, name, 10, []int{101}, 5, 100)
	require.ErrorIs(t, err, retailprice.ErrExpired)
	b.Products[0].WithdrawnModels = []string{name}
	b.ApplyPricedModelList(g, []string{name}, nil, 6, source, prices)
	_, err = b.MakeQuote(5, "default", policy, name, 10, []int{101}, 6, 100)
	require.ErrorIs(t, err, retailprice.ErrAccess)
}

// TestSupplyPriceContracts 验证阶梯边界、同组歧义和不支持的计费合同不会退回占位倍率。
func TestSupplyPriceContracts(t *testing.T) {
	raw := []byte(`{"success":true,"data":[
 {"model_name":"haiku","enable_groups":["A"],"quota_type":0,"supported_endpoint_types":["anthropic"],"billing_mode":"tiered_expr","billing_expr":"len <= 100000 ? tier(\"standard\", p * 0.1 + c * 0.5 + cr * 0.01 + cc * 0.125 + cc1h * 0.2) : tier(\"long_context\", p * 0.5 + c * 2.5 + cr * 0.05 + cc * 0.625 + cc1h * 1)"},
 {"model_name":"grok","enable_groups":["A"],"quota_type":0,"supported_endpoint_types":["openai"],"billing_mode":"tiered_expr","billing_expr":"len < 200000 ? tier(\"standard\", p * 2 + c * 6 + cr * 0.5) : tier(\"long_context\", p * 4 + c * 12 + cr * 1)"},
 {"model_name":"ambiguous","enable_groups":["A","B"],"quota_type":0,"supported_endpoint_types":["openai"],"model_ratio":6.5,"completion_ratio":5.230769230769231},
 {"model_name":"ambiguous","enable_groups":["A"],"quota_type":0,"supported_endpoint_types":["openai"],"model_ratio":1,"completion_ratio":2},
 {"model_name":"special","enable_groups":["A"],"quota_type":0,"supported_endpoint_types":["openai"],"model_ratio":1,"completion_ratio":2,"billing_mode":"tiered_expr","billing_expr":"header(\"price\")"},
 {"model_name":"plugin","enable_groups":["A"],"quota_type":0,"supported_endpoint_types":["openai"],"model_ratio":1,"completion_ratio":2,"billing_plugin_variants":[{}]},
 {"model_name":"invalid","enable_groups":["A"],"quota_type":0,"supported_endpoint_types":["openai"],"model_ratio":1e99,"completion_ratio":2},
 {"model_name":"fixed","enable_groups":["A"],"quota_type":1,"supported_endpoint_types":["openai"],"model_ratio":1,"completion_ratio":2}]}`)
	for _, partial := range []string{`{"success":true,"total":2,"data":[{"model_name":"partial","enable_groups":["A"]}]}`, `{"success":true,"has_more":true,"data":[{"model_name":"partial","enable_groups":["A"]}]}`} {
		_, err := retailprice.ParseSupplyPrices([]byte(partial))
		require.Error(t, err)
	}
	catalog, err := retailprice.ParseSupplyPrices(raw)
	require.NoError(t, err)
	require.Equal(t, 100000, catalog["A"]["haiku"][0].UpTo)
	require.Equal(t, "1", catalog["A"]["haiku"][1].Prices.CacheWrite1h)
	require.Equal(t, 199999, catalog["A"]["grok"][0].UpTo)
	require.Equal(t, "68", catalog["B"]["ambiguous"][0].Prices.Output)
	for _, name := range []string{"ambiguous", "special", "plugin", "invalid", "fixed"} {
		require.Empty(t, catalog["A"][name])
	}
}

// TestSupplyRouteIsolation 验证同一商品的备用渠道只有在基价一致时才能承接报价，改绑后不能借价。
func TestSupplyRouteIsolation(t *testing.T) {
	b, _ := fixture(t)
	const name = "new-text"
	const source = "https://aixingxing.pro/api/pricing"
	primary := retailprice.GroupBinding{LocalGroup: "local", ChannelID: 101, UpstreamGroup: "up", FollowModels: true}
	backup := primary
	backup.ChannelID = 102
	b.GroupBindings = []retailprice.GroupBinding{primary, backup}
	b.PublicRateSync = retailprice.PublicRateSync{Enabled: true, Snapshot: &retailprice.PublicRateSnapshot{Source: "https://aixingxing.pro/api/public/rates", UpdatedAt: 1, FetchedAt: 1, Groups: []retailprice.PublicRate{{Group: "up", Multiplier: "1.1"}}}}
	p := &b.Products[0]
	p.Public, p.BindingGroup, p.RateSourceChannelID = true, primary.LocalGroup, 101
	p.Routes = append(p.Routes, retailprice.Route{ChannelID: 102, Models: map[string]string{}})
	key := retailprice.KeyPolicy{ProductID: p.ID, GroupCurrent: true}
	prices := map[string][]retailprice.Tier{name: {{UpTo: 2000000, Prices: retailprice.Prices{Input: "2", Output: "10", CacheRead: "1", CacheWrite: "2", CacheWrite1h: "2"}}}}
	b.ApplyPricedModelList(primary, []string{name}, nil, 2, source, prices)
	prices[name][0].Prices.Output = "50"
	b.ApplyPricedModelList(backup, []string{name}, nil, 2, source, prices)
	q, err := b.MakeQuote(1, "default", key, name, 1, []int{101, 102}, 2, 10)
	require.NoError(t, err)
	require.Equal(t, []int{101}, q.Channels)
	_, err = b.MakeQuote(1, "default", key, name, 1, []int{102}, 2, 10)
	require.ErrorIs(t, err, retailprice.ErrExpired)
	b.ApplyPricedModelList(primary, []string{name}, nil, 3, source, prices)
	q, err = b.MakeQuote(2, "default", key, name, 1, []int{101, 102}, 3, 10)
	require.NoError(t, err)
	require.Equal(t, []int{101, 102}, q.Channels)
	b.GroupBindings[0].UpstreamGroup = "changed"
	_, err = b.MakeQuote(2, "default", key, name, 1, []int{101, 102}, 3, 10)
	require.ErrorIs(t, err, retailprice.ErrExpired)
}
