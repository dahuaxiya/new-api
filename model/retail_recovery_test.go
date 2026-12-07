package model

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestRetailRecoveryDatabases 验证三种真实数据库上，终态凭据只能入账一次，旧日志、进行中请求与异步任务不会被错退。
func TestRetailRecoveryDatabases(t *testing.T) {
	dir := t.TempDir()
	prev := common.LogDir
	common.LogDir = &dir
	t.Cleanup(func() { common.LogDir = prev })
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useVM2APIEnrollmentDatabase(t, dialect)
			require.NoError(t, migrateDB())
			u := User{Username: "recover", AffCode: "recover", Quota: 10000}
			require.NoError(t, db.Create(&u).Error)
			token := Token{UserId: u.Id, Key: "recover", RemainQuota: 10000}
			require.NoError(t, db.Create(&token).Error)
			ch := Channel{Name: "recover"}
			require.NoError(t, db.Create(&ch).Error)
			for _, tc := range []struct {
				name, state, intent, tools, want string
				live, video, image               bool
				cost                             int
			}{
				{name: "active", state: "started", live: true, want: "skipped"}, {name: "abandoned", state: "started", want: "released"}, {name: "async", state: "started", video: true, want: "skipped"}, {name: "unknown", state: "completed", want: "skipped"}, {name: "legacy-zero", state: "interrupted", want: "settled"}, {name: "legacy-confirmed", state: "interrupted", tools: `[{"name":"web_search","count":2}]`, cost: 1500, want: "settled"}, {name: "legacy-tool", state: "interrupted", tools: `[{"name":"web_search","count":2}]`, want: "skipped"}, {name: "retry", state: "completed", intent: `{"quota":250,"receipt":{"before_rounding_cny":"0.0005"},"actual_cny":"0.0005","count_request":true}`, want: "settled", cost: 250},
				{name: "legacy-cutoff-release", state: "started", want: "released"},
				{name: "legacy-cutoff-recent", state: "started", want: "skipped"},
				{name: "legacy-cutoff-linked", state: "started", want: "skipped"},
				{name: "legacy-unlisted", state: "started", want: "skipped"},
				{name: "legacy-bill", state: "interrupted", tools: `[{"name":"web_search","count":2}]`, cost: 1500, want: "settled"},
				{name: "legacy-bill-conflict", state: "interrupted", tools: `[{"name":"web_search","count":1}]`, want: "skipped"},
				{name: "image-active", state: "started", live: true, image: true, want: "skipped"},
				{name: "image-no-terminal", state: "started", image: true, want: "skipped"},
				{name: "image-explicit-failure", state: "failed", image: true, want: "released"},
				{name: "image-measured", state: "completed", image: true, intent: `{"quota":50,"receipt":{"context":50,"input":50,"output":50,"before_rounding_cny":"0.0001"},"actual_cny":"0.0001","count_request":true}`, want: "settled", cost: 50},
				{name: "image-price-conflict", state: "completed", image: true, intent: `{"quota":50,"receipt":{"context":50,"input":51,"output":50,"before_rounding_cny":"0.0001"},"actual_cny":"0.0001","count_request":true}`, want: "skipped", cost: 50},
			} {
				t.Run(tc.name, func(t *testing.T) {
					id := uuid.NewString()
					owner, done := TrackRetailRelay(id)
					defer done()
					require.NotEmpty(t, owner)
					if !tc.live {
						done()
					}
					if tc.name == "legacy-tool" || tc.name == "legacy-zero" || tc.name == "legacy-confirmed" {
						owner = ""
						t.Setenv("RETAIL_RETIRED_RELAYS", id)
					}
					old := common.StartTime - 3600
					if tc.name == "legacy-cutoff-release" || tc.name == "legacy-cutoff-linked" || tc.name == "legacy-bill" || tc.name == "legacy-bill-conflict" {
						owner = ""
						t.Setenv("RETAIL_LEGACY_TEXT_RETIRED_BEFORE", strconv.FormatInt(old+60, 10))
					}
					if tc.name == "legacy-unlisted" || tc.name == "legacy-cutoff-recent" {
						owner = ""
					}
					if tc.name == "legacy-cutoff-recent" {
						t.Setenv("RETAIL_LEGACY_TEXT_RETIRED_BEFORE", strconv.FormatInt(old, 10))
					}
					q := retailprice.Quote{Version: 1, ActualTextUsage: true, RelayOwner: owner, WalletCNYPerUnit: "1", Model: retailprice.Model{Kind: "text"}}
					if tc.name == "legacy-cutoff-release" || tc.name == "legacy-cutoff-linked" || tc.name == "legacy-cutoff-recent" || tc.name == "legacy-unlisted" {
						q.ActualTextUsage = false
					}
					billCase := tc.name == "legacy-bill" || tc.name == "legacy-bill-conflict"
					if billCase {
						q.Model.ID = "test-text"
						q.SearchLimit = 1
					}
					if tc.name == "legacy-confirmed" {
						q.SearchLimit = 1
						q.SearchUnitCNY = "0.0015"
						t.Setenv("RETAIL_RETIRED_SEARCH_PROOFS", `{"`+id+`":2}`)
					}
					if tc.image {
						q.Model.Kind, q.ActualTextUsage, q.OutputLimit = "image", false, 1000
						q.Sale = []retailprice.Tier{{UpTo: 1000, Prices: retailprice.Prices{Input: "1", Output: "1", CacheRead: "1", CacheWrite: "1", CacheWrite1h: "1"}}}
					}
					if tc.video {
						q.Model.Kind = "video"
					}
					raw, err := json.Marshal(q)
					require.NoError(t, err)
					a := RetailAttempt{RequestID: id, ChannelID: ch.Id, State: tc.state, CreatedAt: old}
					if tc.image && tc.state == "completed" {
						a.Usage = `{"input_tokens":50,"output_tokens":50}`
					}
					if tc.state != "started" {
						a.CompletedAt = old + 1
					}
					require.NoError(t, db.Create(&a).Error)
					require.NoError(t, db.Create(&RetailPriceBudget{ID: id, Reserved: "0.0002", Spent: "0"}).Error)
					charge := RetailCharge{ID: id, UserID: u.Id, TokenID: token.Id, PriceSnapshot: string(raw), Reserved: 100, ReservedCNY: "0.0002", Status: "reserved", PricingVersion: 1, WalletCNYPerUnit: "1", BudgetID: id, CreatedAt: old, UpdatedAt: old}
					require.NoError(t, db.Create(&charge).Error)
					var pricer RetailBillPricer
					upstreamID := ""
					if tc.name == "legacy-cutoff-linked" {
						require.NoError(t, db.Create(&Log{Type: LogTypeError, RequestId: id, UpstreamRequestId: "existing-upstream"}).Error)
					}
					if billCase {
						upstreamID = id + "-upstream"
						metering, err := json.Marshal(map[string]any{id: map[string]any{"upstream_id": upstreamID, "model": q.Model.ID, "channel": ch.Id, "input": 200, "output": 0, "cache_read": 0, "searches": 2}})
						require.NoError(t, err)
						t.Setenv("RETAIL_RETIRED_TEXT_BILLS", string(metering))
						pricer = func(_ retailprice.Quote, _ RetailHistoricalBill) *RetailRecoveryIntent {
							require.Equal(t, "legacy-bill", tc.name, "conflicting evidence must not reach the pricer")
							quota := 1500
							return &RetailRecoveryIntent{Quota: &quota, Actual: "0.003", Receipt: json.RawMessage(`{"before_rounding_cny":"0.003"}`), Count: true}
						}
					}
					if tc.state != "started" && (!tc.image || tc.state == "completed") {
						ad := map[string]any{"local_count_tokens": true, "usage_billing_path": "local", "retail_calculated_quota": tc.cost}
						if tc.name == "legacy-confirmed" || billCase {
							ad["retail_calculated_quota"] = 0
						}
						o := map[string]any{"admin_info": ad, "request_path": "/v1/responses", "retail_billing_status": "pending_review"}
						if tc.image {
							ad["local_count_tokens"] = false
							o["request_path"] = "/v1/images/generations"
						}
						if tc.tools != "" {
							o["tool_surcharges"] = json.RawMessage(tc.tools)
						}
						if tc.intent != "" {
							ad["retail_settlement_intent"] = json.RawMessage(tc.intent)
						}
						b, err := json.Marshal(o)
						require.NoError(t, err)
						require.NoError(t, db.Create(&Log{Type: LogTypeConsume, UserId: u.Id, TokenId: token.Id, ChannelId: ch.Id, RequestId: id, UpstreamRequestId: upstreamID, ModelName: q.Model.ID, Other: string(b)}).Error)
					}
					// 余额已扣预留；后台只能记净差额，第二轮不改变钱包、预算或原消费日志。
					require.NoError(t, db.First(&u, u.Id).Error)
					before := u.Quota
					ctx := context.Background()
					out, err := RecoverRetailRelay(ctx, id, pricer)
					require.NoError(t, err)
					require.Equal(t, tc.want, out)
					out, err = RecoverRetailRelay(ctx, id, pricer)
					require.NoError(t, err)
					require.Equal(t, "skipped", out)
					require.NoError(t, db.First(&charge, "id = ?", id).Error)
					require.NoError(t, db.First(&u, u.Id).Error)
					if tc.want == "skipped" {
						require.Equal(t, before, u.Quota)
						require.Equal(t, "reserved", charge.Status)
						return
					}
					require.Equal(t, before+100-tc.cost, u.Quota)
					require.Equal(t, tc.cost, charge.Actual)
					if tc.want == "settled" {
						var l Log
						require.NoError(t, db.Where("request_id = ?", id).First(&l).Error)
						require.Equal(t, tc.cost, l.Quota)
						require.Contains(t, l.Other, `"retail_billing_status":"settled"`)
					}
				})
			}
		})
	}
	owner := uuid.NewString()
	path := retailOwnerMarker(owner)
	f, err := os.Create(path)
	require.NoError(t, err)
	require.True(t, tryRetailOwnerLock(f))
	require.False(t, retailRelayStopped(owner, "remote"))
	require.NoError(t, f.Close())
	require.True(t, retailRelayStopped(owner, "remote"))
	require.False(t, retailRelayStopped(uuid.NewString(), "unknown"))
}
