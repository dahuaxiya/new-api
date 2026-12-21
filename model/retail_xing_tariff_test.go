package model

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/stretchr/testify/require"
)

// TestXingTariffPublication checks the saved price book across renewal, conflicting edits, normal catalog import and removal.
func TestXingTariffPublication(t *testing.T) {
	db := useVM2APIEnrollmentDatabase(t, "sqlite")
	require.NoError(t, migrateDB())
	const name = "deepseek-flash"
	const group = "采购组"
	url := "https://aixingxing.pro"
	ch := Channel{Id: 101, Name: "星行", Key: "fixture", BaseURL: &url, Type: 1, Models: name, Group: "retail", Status: 1}
	require.NoError(t, ch.Insert())
	path := filepath.Join(t.TempDir(), "retail.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`), 0600))
	t.Setenv("RETAIL_RELAY_CONFIG", path)
	raw, e := os.ReadFile("../pkg/retailprice/testdata/book.json")
	require.NoError(t, e)
	var b retailprice.Book
	require.NoError(t, common.Unmarshal(raw, &b))
	b.Models[0].ID = name
	p := &b.Products[0]
	p.Public = true
	p.BindingGroup = "deepseek"
	p.RateSourceChannelID = 101
	p.Routes[0].Models = map[string]string{name: name}
	b.GroupBindings = []retailprice.GroupBinding{{LocalGroup: "deepseek", ChannelID: 101, UpstreamGroup: group}}
	b.RateSiteByChannel = map[int]int{101: 101}
	feedURL := url + "/api/public/rates"
	b.SiteFeeds = map[int]retailprice.SiteRateFeed{101: {URL: feedURL, Snapshot: &retailprice.PublicRateSnapshot{Source: feedURL, UpdatedAt: time.Now().Unix(), FetchedAt: time.Now().Unix(), Groups: []retailprice.PublicRate{{Group: group, Multiplier: "0.55"}}}}}
	// Seed the pre-release book directly, then exercise the same transactional writers used by HTTP and the scheduler.
	raw, e = common.Marshal(b)
	require.NoError(t, e)
	require.NoError(t, db.Create(&RetailPriceState{ID: 1, Version: 1, Payload: string(raw)}).Error)
	ctx := context.Background()
	now := time.Now().Unix()
	rule := retailprice.XingTariff{Channel: 101, Group: group, Model: name, Checked: now - 60, Peak: b.Models[0].Tiers[0].Prices, OffPeak: b.Models[0].Tiers[0].Prices, Hours: [4]int{9, 12, 14, 18}}
	updates := map[string]map[string]retailprice.XingTariff{p.ID: {name: rule}}
	v, e := WriteXingTariffs(ctx, 1, 1, updates, "", "")
	require.NoError(t, e)
	require.EqualValues(t, 2, v)
	rule.Checked = now
	updates[p.ID][name] = rule
	same, e := WriteXingTariffs(ctx, v, 0, updates, "", "")
	require.NoError(t, e)
	require.Equal(t, v, same)
	rule.Peak.Input = "12"
	updates[p.ID][name] = rule
	v, e = WriteXingTariffs(ctx, same, 0, updates, "", "")
	require.NoError(t, e)
	require.EqualValues(t, 3, v)
	_, e = WriteXingTariffs(ctx, same, 1, nil, p.ID, name)
	require.ErrorIs(t, e, ErrRetailPriceConflict)
	// The generic editor can publish independent changes, but cannot erase, enroll or change the supplier overlay.
	b.XingTariffs = map[string]map[string]retailprice.XingTariff{"bogus": {name: rule}}
	b.Models[0].MaxOutput++
	v, e = PublishRetailPriceBook(v, b, nil, 1)
	require.NoError(t, e)
	saved, _, e := GetRetailPriceBook()
	require.NoError(t, e)
	require.Equal(t, updates, saved.XingTariffs)
	v, e = WriteXingTariffs(ctx, v, 1, nil, p.ID, name)
	require.NoError(t, e)
	saved, _, e = GetRetailPriceBook()
	require.NoError(t, e)
	require.Empty(t, saved.XingTariffs)
	require.Equal(t, b.Models[0].Tiers, saved.Models[0].Tiers)
	_, e = WriteXingTariffs(ctx, v, 0, updates, "", "")
	require.ErrorIs(t, e, retailprice.ErrConfig)
}

// TestVideoTariffRevision 续期可复用原价表版本，单个分辨率调价或合同失效必须改变版本。
func TestVideoTariffRevision(t *testing.T) {
	old := map[string]map[string]retailprice.XingTariff{"video": {"grok-imagine-video": {Checked: 100, VideoPrices: map[string]string{"480p": "0.1"}}}}
	next := cloneXingTariffs(old)
	rule := next["video"]["grok-imagine-video"]
	rule.Checked = 200
	next["video"]["grok-imagine-video"] = rule
	require.True(t, sameXingTariffs(old, next))
	rule.VideoPrices = map[string]string{"480p": "0.12"}
	next["video"]["grok-imagine-video"] = rule
	require.False(t, sameXingTariffs(old, next))
}
