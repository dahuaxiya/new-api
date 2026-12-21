package model

import (
	"context"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"maps"
	"slices"
)

// WriteXingTariffs commits verified changes under the same optimistic lock as reservations.
// Renewal never adds a selection; an intervening admin edit invalidates the expected version.
func WriteXingTariffs(ctx context.Context, version int64, actor int, updates map[string]map[string]retailprice.XingTariff, removeProduct, removeModel string) (int64, error) {
	return mutateRetailPriceBook(ctx, version, actor, true, func(b *retailprice.Book) error {
		if removeProduct != "" {
			delete(b.XingTariffs[removeProduct], removeModel)
			if len(b.XingTariffs[removeProduct]) == 0 {
				delete(b.XingTariffs, removeProduct)
			}
			return nil
		}
		if b.XingTariffs == nil {
			b.XingTariffs = map[string]map[string]retailprice.XingTariff{}
		}
		for product, rows := range updates {
			i := slices.IndexFunc(b.Products, func(p retailprice.Product) bool { return p.ID == product })
			if i < 0 {
				return retailprice.ErrConfig
			}
			if b.XingTariffs[product] == nil {
				b.XingTariffs[product] = map[string]retailprice.XingTariff{}
			}
			for name, rule := range rows {
				_, exists := b.XingTariffs[product][name]
				if actor == 0 && !exists {
					return retailprice.ErrConfig
				}
				if actor != 0 {
					ch, g, m, ok := b.XingTarget(b.Products[i], name)
					if !ok || ch != rule.Channel || g != rule.Group || m != rule.Model {
						return retailprice.ErrConfig
					}
				}
				b.XingTariffs[product][name] = rule
			}
		}
		return nil
	})
}

// cloneXingTariffs copies maps before renewal; the immutable rule slices are replaced, never edited in place.
func cloneXingTariffs(src map[string]map[string]retailprice.XingTariff) map[string]map[string]retailprice.XingTariff {
	out := maps.Clone(src)
	for k, v := range src {
		out[k] = maps.Clone(v)
	}
	return out
}

// sameXingTariffs ignores only observation time; suspension, changed contract and re-enrollment advance the version.
func sameXingTariffs(a, b map[string]map[string]retailprice.XingTariff) bool {
	return maps.EqualFunc(a, b, func(x, y map[string]retailprice.XingTariff) bool {
		return maps.EqualFunc(x, y, func(s, t retailprice.XingTariff) bool {
			// 分辨率单价改变必须发布新版；仅延长核验时间不应打断表单。
			return maps.Equal(s.VideoPrices, t.VideoPrices) && s.Channel == t.Channel && s.Group == t.Group && s.Model == t.Model && s.Peak == t.Peak && s.OffPeak == t.OffPeak && s.Hours == t.Hours && (s.Checked == 0) == (t.Checked == 0) && slices.Equal(s.Holidays, t.Holidays)
		})
	})
}
