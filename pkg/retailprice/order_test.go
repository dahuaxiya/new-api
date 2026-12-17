package retailprice

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestOrderedProducts 验证新组自动归类、已删除组忽略、恢复默认和原发布顺序互相独立。
func TestOrderedProducts(t *testing.T) {
	book := Book{
		GroupDisplayOrder: []string{"claude", "missing", "gpt"},
		Models:            []Model{{ID: "alias", OfficialModel: "claude-sonnet"}},
		Products: []Product{
			{ID: "gemini", Name: "Gemini"},
			{ID: "gpt", Name: "gpt-normal"},
			{ID: "claude", Name: "claude-max"},
			{ID: "other", Name: "misc"},
			{ID: "new", Name: "稳定池", Routes: []Route{{Models: map[string]string{"alias": "remote"}}}},
			{ID: "newer", Name: "CLAUDE-Pro"},
		},
	}

	ordered := book.OrderedProducts()
	require.Equal(t, []string{"claude", "new", "newer", "gpt", "gemini", "other"}, productIDs(ordered))
	book.GroupDisplayOrder = nil
	require.Equal(t, []string{"gpt", "claude", "new", "newer", "gemini", "other"}, productIDs(book.OrderedProducts()))
	require.Equal(t, "gemini", book.Products[0].ID)
}

// TestValidateAllowsStaleDisplayOrderIDs 确保下架产品后仍能发布新价表。
func TestValidateAllowsStaleDisplayOrderIDs(t *testing.T) {
	book := validBookForOrderTest()
	book.GroupDisplayOrder = []string{"removed-group", book.Products[0].ID}

	require.NoError(t, book.Validate(1_700_000_000))
}

// TestValidateRejectsDuplicateDisplayOrderIDs 阻止歧义排序。
func TestValidateRejectsDuplicateDisplayOrderIDs(t *testing.T) {
	book := validBookForOrderTest()
	book.GroupDisplayOrder = []string{book.Products[0].ID, book.Products[0].ID}

	require.ErrorIs(t, book.Validate(1_700_000_000), ErrConfig)
}

// productIDs 提取展示顺序用于断言。
func productIDs(products []Product) []string {
	ids := make([]string, 0, len(products))
	for _, product := range products {
		ids = append(ids, product.ID)
	}
	return ids
}

// validBookForOrderTest 使用固定时间的合成价表，隔离实际报价有效期。
func validBookForOrderTest() Book {
	return Book{
		Enabled:          true,
		WalletCNYPerUnit: "1",
		ReceiptRatio:     "1",
		Models: []Model{{
			ID:            "gpt",
			OfficialModel: "gpt",
			Currency:      "USD",
			Source:        "https://example.com/gpt",
			VerifiedAt:    1_700_000_000,
			ValidUntil:    1_700_000_100,
			MaxOutput:     1,
			Tiers:         []Tier{{UpTo: 1, Prices: Prices{"1", "1", "1", "1", "1"}}},
		}},
		GroupBindings: []GroupBinding{{
			LocalGroup: "gpt", ChannelID: 1, UpstreamGroup: "gpt",
		}},
		Products: []Product{{
			ID:           "gpt-group",
			Name:         "gpt",
			Public:       true,
			BindingGroup: "gpt",
			Routes: []Route{{
				ChannelID: 1,
				Models:    map[string]string{"gpt": "gpt"},
			}},
		}},
	}
}

// TestProductIconKeys 仅允许图库标识，避免将外部地址或任意渲染参数当成图标。
func TestProductIconKeys(t *testing.T) {
	book := validBookForOrderTest()
	for _, name := range []string{"", "OpenAI", "Claude.Color"} {
		book.Products[0].Icon = name
		require.NoError(t, book.Validate(1_700_000_000))
	}
	for _, name := range []string{"https://example.org/icon", "Claude.Avatar", "../../icon", "Foo Bar"} {
		book.Products[0].Icon = name
		require.ErrorIs(t, book.Validate(1_700_000_000), ErrConfig)
	}
}
