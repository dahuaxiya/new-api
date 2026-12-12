package model

import (
	"context"
	"errors"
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

var (
	ErrRetailGroupStillListed = errors.New("retail group must be withdrawn before deletion")
	ErrRetailGroupHasKeys     = errors.New("retail group still has bound API Keys")
	ErrRetailGroupShared      = errors.New("retail group bindings are shared by another product")
	ErrRetailGroupLastProduct = errors.New("cannot delete the last retail product")
)

// ReviewRetailGroupListing 仅当调用方提交了核对过的绑定数量才保存；空数量只预览。
// 复用发布与 Key 绑定的同一把锁，防止在确认过程中新增绑定却未提示管理员。
func ReviewRetailGroupListing(ctx context.Context, productID string, version int64, withdrawn bool, reviewed *int, actor int) (RetailGroupListingResult, error) {
	return reviewRetailGroupListing(ctx, productID, version, withdrawn, false, reviewed, actor)
}

// ReviewRetailGroupDeletion 预览待删分组的现存 Key 数；确认时只删除已下架且没有现存 Key 的分组。
// 调用方须在确认时提交预览对应的价表版本和绑定数量。
func ReviewRetailGroupDeletion(ctx context.Context, productID string, version int64, reviewed *int, actor int) (RetailGroupListingResult, error) {
	return reviewRetailGroupListing(ctx, productID, version, true, true, reviewed, actor)
}

// reviewRetailGroupListing 在同一把价表锁内检查影响范围并按需提交，防止确认后新增 Key 绑定。
func reviewRetailGroupListing(ctx context.Context, productID string, version int64, withdrawn, remove bool, reviewed *int, actor int) (RetailGroupListingResult, error) {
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
		product := book.Products[index]
		if remove && !product.Withdrawn {
			return ErrRetailGroupStillListed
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
		if !remove && product.Withdrawn == withdrawn {
			return nil
		}
		if remove {
			if result.Keys != 0 {
				return ErrRetailGroupHasKeys
			}
			if len(book.Products) == 1 {
				return ErrRetailGroupLastProduct
			}
			// 绑定按调用组存储，不能在另一商品仍使用同一组时一并清理。
			if slices.ContainsFunc(book.Products, func(other retailprice.Product) bool {
				return other.ID != productID && (other.BindingGroup == product.BindingGroup ||
					(other.BindingGroup == "" && slices.Contains(other.UserGroups, product.BindingGroup)))
			}) {
				return ErrRetailGroupShared
			}
		}
		// 只修改该商品的可用性；旧价表、库存、用户 Key 和已预留的账单保持原样。
		result.Version, err = mutateRetailPriceBookIn(tx, ctx, version, actor, false, func(current *retailprice.Book) error {
			if remove {
				// 供货绑定及同步状态属于当前调用组；库存登记和共享采购价独立保留。
				current.Products = slices.Delete(current.Products, index, index+1)
				current.GroupBindings = slices.DeleteFunc(current.GroupBindings, func(binding retailprice.GroupBinding) bool {
					if binding.LocalGroup != product.BindingGroup {
						return false
					}
					delete(current.ModelSync, binding.SyncID())
					return true
				})
				if len(current.GroupBindings) == 0 {
					current.PublicRateSync.Enabled = false
				}
				delete(current.XingTariffs, productID)
				return nil
			}
			current.Products[index].Withdrawn = withdrawn
			return nil
		})
		return err
	})
	return result, err
}
