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
