package model

import (
	"context"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"gorm.io/gorm"
)

// RetailGroupListingResult 仅返回影响数量和价表版本，不向浏览器传递用户密钥。
type RetailGroupListingResult struct {
	Keys    int   `json:"keys"`
	Version int64 `json:"version"`
}

// ReviewRetailGroupListing 仅当调用方提交了核对过的绑定数量才保存；空数量只预览。
// 复用发布与 Key 绑定的同一把锁，防止在确认过程中新增绑定却未提示管理员。
func ReviewRetailGroupListing(ctx context.Context, productID string, version int64, withdrawn bool, reviewed *int, actor int) (RetailGroupListingResult, error) {
	var result RetailGroupListingResult
	if productID == "" || len(productID) > 128 || version <= 0 || actor <= 0 || (reviewed != nil && *reviewed < 0) {
		return result, retailprice.ErrConfig
	}
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		state, err := lockRetailPriceState(tx)
		if err != nil {
			return err
		}
		if state.Version != version {
			return ErrRetailPriceConflict
		}
		var book retailprice.Book
		if common.UnmarshalJsonStr(state.Payload, &book) != nil {
			return retailprice.ErrConfig
		}
		index := slices.IndexFunc(book.Products, func(p retailprice.Product) bool { return p.ID == productID && p.Public && p.BindingGroup != "" })
		if index < 0 {
			return retailprice.ErrAccess
		}
		// 绑定存在策略 JSON 内，按行读取以兼容三个数据库；软删除和工作台临时 Key 不计入影响。
		rows, err := tx.Model(&Token{}).Select("retail_key_price_policies.payload").Joins("JOIN retail_key_price_policies ON retail_key_price_policies.token_id = tokens.id").Where("tokens.service_mode = ?", TokenServiceRetail).Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var payload string
			var policy struct {
				ProductID string `json:"product_id"`
			}
			if err := rows.Scan(&payload); err != nil {
				return err
			}
			if common.UnmarshalJsonStr(payload, &policy) != nil {
				return retailprice.ErrConfig
			}
			if policy.ProductID == productID {
				result.Keys++
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		result.Version = version
		if reviewed == nil {
			return nil
		}
		if *reviewed != result.Keys {
			return ErrRetailPriceConflict
		}
		if book.Products[index].Withdrawn == withdrawn {
			return nil
		}
		// 只修改该商品的可用性；旧价表、库存、用户 Key 和已预留的账单保持原样。
		result.Version, err = mutateRetailPriceBookIn(tx, ctx, version, actor, false, func(current *retailprice.Book) error {
			current.Products[index].Withdrawn = withdrawn
			return nil
		})
		return err
	})
	return result, err
}
