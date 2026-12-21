package controller

import (
	"github.com/stretchr/testify/require"
	"testing"
)

// TestMatchXingRule rejects duplicate or unsupported contracts and isolates models by their exact upstream group.
func TestMatchXingRule(t *testing.T) {
	const expr = `weekday("Asia/Shanghai") >= 1 && weekday("Asia/Shanghai") <= 5 && ((hour("Asia/Shanghai") >= 9 && hour("Asia/Shanghai") < 12) || (hour("Asia/Shanghai") >= 14 && hour("Asia/Shanghai") < 18)) ? tier("peak", p * 2 + cr * 0.04 + c * 8) : tier("off_peak", p * 1 + cr * 0.02 + c * 4)`
	row := xingRow{Name: "deepseek-flash", Groups: []string{"采购"}, Mode: "tiered_expr", Expr: expr}
	other := row
	other.Groups = []string{"同名模型的其他组"}
	other.Expr = "unrecognized"
	parsed, err := matchXingRule([]xingRow{other, row}, 8, "采购", row.Name, 100)
	require.NoError(t, err)
	require.Equal(t, 8, parsed.Channel)
	require.Equal(t, "0.04", parsed.Peak.CacheRead)
	for _, rows := range [][]xingRow{{row, row}, {other}, {}} {
		_, err = matchXingRule(rows, 8, "采购", row.Name, 100)
		require.Error(t, err)
	}
	row.Mode = "unknown"
	_, err = matchXingRule([]xingRow{row}, 8, "采购", row.Name, 100)
	require.Error(t, err)
}

// TestGrokVideoContract 只允许唯一 xAI 秒价合同，拒绝新增费用、重复报价及跨组匹配。
func TestGrokVideoContract(t *testing.T) {
	const expr = `u("resolution") == "1080p" ? tier("1080p", 0.15 * u("seconds")) : u("resolution") == "720p" ? tier("720p", 0.12 * u("seconds")) : tier("480p", 0.10 * u("seconds"))`
	v := xingVariant{Plugin: "xai", Mode: "tiered_expr", Expr: expr}
	row := xingRow{Name: "grok-imagine-video-1.5", Groups: []string{"Grok-Ultra"}, Variants: []xingVariant{v}}
	rule, err := matchXingRule([]xingRow{row}, 12, "Grok-Ultra", row.Name, 100)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"480p": "0.1", "720p": "0.12", "1080p": "0.15"}, rule.VideoPrices)
	for _, vs := range [][]xingVariant{nil, {v, v}, {{Plugin: "xai", Mode: v.Mode, Expr: expr + " + 1"}}, {{Plugin: "other", Mode: v.Mode, Expr: expr}}} {
		row.Variants = vs
		_, err = matchXingRule([]xingRow{row}, 12, "Grok-Ultra", row.Name, 100)
		require.Error(t, err)
	}
}
