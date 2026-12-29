package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/retail_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrRetailPriceConflict = errors.New("retail_price_version_conflict")

// RetailPriceState is the publication/admission lock; every worker reads the same committed version.
type RetailPriceState struct {
	ID      int `gorm:"primaryKey"`
	Version int64
	Payload string `gorm:"type:text"`
}

// RetailPriceVersion preserves the official tariff and group rates used for historical quotes.
type RetailPriceVersion struct {
	Version   int64  `json:"version" gorm:"primaryKey;autoIncrement:false"`
	Payload   string `json:"-" gorm:"type:text"`
	ActorID   int    `json:"actor_id"`
	CreatedAt int64  `json:"created_at"`
}

// RetailKeyPricePolicy belongs to exactly one key; payload contains no credential material.
type RetailKeyPricePolicy struct {
	TokenID  int    `json:"token_id" gorm:"primaryKey;autoIncrement:false"`
	UserID   int    `json:"user_id" gorm:"index"`
	Revision int64  `json:"revision"`
	Payload  string `json:"-" gorm:"type:text"`
}

// RetailPriceBudget retains separate UTC-day reservations so midnight cannot erase in-flight spending.
type RetailPriceBudget struct {
	ID       string `gorm:"primaryKey;type:varchar(64)"`
	Reserved string `gorm:"type:varchar(40)"`
	Spent    string `gorm:"type:varchar(40)"`
}

// GetRetailPriceBook reads from the database rather than an eventually consistent option cache.
func GetRetailPriceBook() (retailprice.Book, int64, error) {
	var state RetailPriceState
	err := DB.First(&state, 1).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return retailprice.Book{}, 0, nil
	}
	if err != nil {
		return retailprice.Book{}, 0, err
	}
	var book retailprice.Book
	if err = common.UnmarshalJsonStr(state.Payload, &book); err != nil {
		return book, 0, retailprice.ErrConfig
	}
	if err := book.Validate(time.Now().Unix()); err != nil {
		return book, state.Version, err
	}
	return book, state.Version, nil
}

// SaveRetailModelTokenLimits 在版本锁内更新单个零售文本模型的准入配置。
// @param ctx 用于取消本次保存的请求上下文。
// @param name 零售价表中的精确模型名，不接受模型名称规则或上游别名。
// @param expected 编辑时读取的价表版本；版本冲突时不覆盖更新。
// @param input 自定义估算输入上限，零表示沿用末档边界。
// @param output 客户端可声明的最大输出 Token，必须为正整数。
// @param actorID 写入版本历史的管理员 ID，必须为正数。
// @return 保存后的价表版本，以及校验、并发冲突或存储错误。
func SaveRetailModelTokenLimits(ctx context.Context, name string, expected int64, input, output, actorID int) (int64, error) {
	if name == "" || expected <= 0 || actorID <= 0 || input < 0 || output < 1 || output > retailprice.SiteOutputLimit {
		return 0, retailprice.ErrConfig
	}
	return editRetailAdmission(ctx, expected, actorID, func(book *retailprice.Book) (bool, error) {
		i := slices.IndexFunc(book.Models, func(m retailprice.Model) bool { return m.ID == name })
		if i < 0 || (book.Models[i].Kind != "" && book.Models[i].Kind != "text") {
			return false, retailprice.ErrConfig
		}
		m := &book.Models[i]
		if m.MaxInput == input && m.MaxOutput == output {
			return false, nil
		}
		m.MaxInput, m.MaxOutput = input, output
		return true, nil
	})
}

// SaveRetailProbeConcurrency 只更新一个分组的探测调度参数，不重新计算售价或修改供货绑定。
// @param ctx 后台请求的取消上下文。
// @param expected 管理员看到的价表版本，过期时必须重新读取。
// @param actorID 已认证的操作人 ID，用于版本审计。
// @param productID 已发布商品的稳定 ID，不按可重名的展示名匹配。
// @param limit 单账号在该组的最大同时探测数，不能用零取消限制。
// @return 生效版本；重复保存不产生新版本，失败不部分更新。
func SaveRetailProbeConcurrency(ctx context.Context, expected int64, actorID int, productID string, limit int) (int64, error) {
	if expected <= 0 || actorID <= 0 || productID == "" || limit < 1 || limit > retailprice.MaxProbeConcurrency {
		return 0, retailprice.ErrConfig
	}
	return editRetailAdmission(ctx, expected, actorID, func(book *retailprice.Book) (bool, error) {
		for index := range book.Products {
			product := &book.Products[index]
			if product.ID != productID {
				continue
			}
			if product.ProbeLimit() == limit {
				return false, nil
			}
			product.ProbeConcurrency = limit
			return true, nil
		}
		return false, retailprice.ErrConfig
	})
}

// SaveRetailModelListing 在指定公开分组内批量调整模型准入。整批使用同一版本，任何无效选择都不落库。
func SaveRetailModelListing(ctx context.Context, expected int64, actorID int, productID string, names []string, withdrawn bool) (int64, error) {
	if expected <= 0 || actorID <= 0 || productID == "" || len(names) == 0 || len(names) > 500 {
		return 0, retailprice.ErrConfig
	}
	return editRetailAdmission(ctx, expected, actorID, func(book *retailprice.Book) (bool, error) {
		i := slices.IndexFunc(book.Products, func(p retailprice.Product) bool { return p.ID == productID })
		if i < 0 || !book.Products[i].Public || book.Products[i].BindingGroup == "" || book.Products[i].Withdrawn {
			return false, retailprice.ErrConfig
		}
		p := &book.Products[i]
		seen := make(map[string]bool, len(names))
		changed := false
		for _, name := range names {
			// 只允许操作路由中实际存在的公开名；不能按上游名误伤共享该映射的别名。
			if seen[name] || !slices.ContainsFunc(p.Routes, func(r retailprice.Route) bool { return r.Models[name] != "" }) {
				return false, retailprice.ErrConfig
			}
			seen[name] = true
			if withdrawn == p.ModelWithdrawn(name) {
				continue
			}
			changed = true
			if withdrawn {
				p.WithdrawnModels = append(p.WithdrawnModels, name)
			} else {
				// 只解除手动下架；上游缺失、过期和禁用线路继续由报价规则判定。
				p.WithdrawnModels = slices.DeleteFunc(p.WithdrawnModels, func(id string) bool { return id == name })
			}
		}
		slices.Sort(p.WithdrawnModels)
		return changed, nil
	})
}

// editRetailAdmission 在准入锁内修改当前快照，不依赖供货方可用，也不触发重新定价。无变化时保留版本。
func editRetailAdmission(ctx context.Context, expected int64, actorID int, edit func(*retailprice.Book) (bool, error)) (int64, error) {
	var version int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		state, err := lockRetailPriceState(tx)
		if err != nil {
			return err
		}
		if state.Version != expected {
			return ErrRetailPriceConflict
		}
		var book retailprice.Book
		if common.UnmarshalJsonStr(state.Payload, &book) != nil {
			return retailprice.ErrConfig
		}
		version = state.Version
		changed, err := edit(&book)
		if err != nil || !changed {
			return err
		}
		now := time.Now().Unix()
		if err := book.Validate(now); err != nil {
			return err
		}
		payload, err := common.Marshal(book)
		if err != nil || len(payload) > 1<<20 {
			return retailprice.ErrConfig
		}
		// 仅调整请求准入，不刷新供货倍率或官方价格。已有请求继续使用它们冻结的报价。
		version++
		if err := tx.Create(&RetailPriceVersion{Version: version, Payload: string(payload), ActorID: actorID, CreatedAt: now}).Error; err != nil {
			return err
		}
		return tx.Model(state).Updates(map[string]any{"version": version, "payload": string(payload)}).Error
	})
	return version, err
}

// lockRetailPriceState serializes publication with admission, key-policy edits and settlement.
// SQLite's write lock is acquired before reading; other dialects additionally use FOR UPDATE.
func lockRetailPriceState(tx *gorm.DB) (*RetailPriceState, error) {
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&RetailPriceState{ID: 1, Payload: `{}`}).Error; err != nil {
		return nil, err
	}
	if err := tx.Model(&RetailPriceState{}).Where("id = ?", 1).Update("version", gorm.Expr("version")).Error; err != nil {
		return nil, err
	}
	var state RetailPriceState
	if err := lockForUpdate(tx).First(&state, 1).Error; err != nil {
		return nil, err
	}
	return &state, nil
}

// SaveRetailGroupOrder 只接受当前版本的完整产品排列或用于恢复默认的空数组。
func SaveRetailGroupOrder(ctx context.Context, expected int64, actorID int, ids []string) (int64, error) {
	if ids == nil || actorID <= 0 || expected <= 0 {
		return 0, retailprice.ErrConfig
	}
	return mutateRetailPriceBook(ctx, expected, actorID, false, func(book *retailprice.Book) error {
		if len(ids) != 0 && len(ids) != len(book.Products) {
			return retailprice.ErrConfig
		}
		remaining := make(map[string]bool, len(book.Products))
		for _, p := range book.Products {
			remaining[p.ID] = true
		}
		for _, id := range ids {
			if !remaining[id] {
				return retailprice.ErrConfig
			}
			delete(remaining, id)
		}
		book.GroupDisplayOrder = slices.Clone(ids)
		return nil
	})
}

// PublishRetailPriceBook performs compare-and-swap publication and keeps an immutable audit version.
// Passing ratesOnly updates group multipliers without allowing a caller to rewrite official prices.
func PublishRetailPriceBook(expected int64, book retailprice.Book, ratesOnly []retailprice.Rate, actorID int) (int64, error) {
	if actorID <= 0 {
		return 0, retailprice.ErrConfig
	}
	return mutateRetailPriceBook(context.Background(), expected, actorID, false, func(current *retailprice.Book) error {
		if ratesOnly != nil {
			// Manual imports cannot overwrite the independently verified public feed.
			current.Rates = ratesOnly
		} else {
			// 旧版整表编辑器可能不认识上下架字段；它不能意外恢复已下架分组。
			for i := range book.Products {
				book.Products[i].Withdrawn = false
				book.Products[i].WithdrawnModels = nil
				// 探测参数有独立的版本校验入口，旧版整表导入不能清空或覆盖它。
				book.Products[i].ProbeConcurrency = 0
				// 通用导入不是分组定价入口，旧版导出缺少该字段也必须保留已保存的倍率。
				book.Products[i].FixedSaleMultiplier = ""
				book.Products[i].FollowSaleMultiplier = ""
				for _, prior := range current.Products {
					if prior.ID == book.Products[i].ID {
						book.Products[i].ProbeConcurrency = prior.ProbeConcurrency
						book.Products[i].FixedSaleMultiplier = prior.FixedSaleMultiplier
						book.Products[i].FollowSaleMultiplier = prior.FollowSaleMultiplier
						break
					}
				}
			}
			for _, prior := range current.Products {
				if prior.Withdrawn || len(prior.WithdrawnModels) > 0 {
					index := slices.IndexFunc(book.Products, func(p retailprice.Product) bool { return p.ID == prior.ID })
					if index < 0 {
						return retailprice.ErrConfig
					}
					book.Products[index].Withdrawn = prior.Withdrawn
					book.Products[index].WithdrawnModels = prior.WithdrawnModels
				}
			}
			// 排序独立保存，旧版价表编辑器和重新生成的草稿都不能重置管理员的排列。
			book.GroupDisplayOrder = current.GroupDisplayOrder
			// 通用价表只编辑价格。已绑定库存的分组必须通过分组编辑器换 Key，旧版导入也不能清空这个约束。
			for _, prior := range current.Products {
				index := slices.IndexFunc(book.Products, func(p retailprice.Product) bool { return p.ID == prior.ID })
				// 旧价表没有图标字段。已有分组只允许从分组编辑器变更或清除手选图标。
				if index >= 0 {
					book.Products[index].Icon = prior.Icon
				}
				if prior.RateSourceKeyID == 0 && !slices.ContainsFunc(prior.Routes, func(r retailprice.Route) bool { return r.LibraryID > 0 }) {
					continue
				}
				if index < 0 {
					return retailprice.ErrConfig
				}
				next := &book.Products[index]
				if next.RateSourceChannelID != prior.RateSourceChannelID || len(next.Routes) != len(prior.Routes) || next.BindingGroup != prior.BindingGroup {
					return retailprice.ErrConfig
				}
				next.RateSourceKeyID = prior.RateSourceKeyID
				for pos := range next.Routes {
					old := slices.IndexFunc(prior.Routes, func(r retailprice.Route) bool { return r.ChannelID == next.Routes[pos].ChannelID })
					if old < 0 {
						return retailprice.ErrConfig
					}
					next.Routes[pos].LibraryID = prior.Routes[old].LibraryID
				}
			}
			// Imports must never label an edited tariff as freshly verified. A deliberate
			// change of deadline or billing basis is also a manual pricing decision.
			for i := range book.Models {
				next := &book.Models[i]
				index := slices.IndexFunc(current.Models, func(m retailprice.Model) bool { return m.ID == next.ID })
				if index < 0 {
					if next.PriceMode == "official" || next.PriceMode == "upstream" {
						next.PriceMode = ""
					}
					continue
				}
				prior := current.Models[index]
				// Older export tools omit optional kind and verification metadata. A missing
				// field cannot opt an unchanged price out of automatic verification.
				if next.Kind == "" {
					next.Kind = prior.Kind
				}
				if next.VerifiedAt == 0 {
					next.VerifiedAt = prior.VerifiedAt
				}
				if next.ValidUntil == 0 {
					next.ValidUntil = prior.ValidUntil
				}
				if next.OfficialModel != prior.OfficialModel || next.Currency != prior.Currency || next.Source != prior.Source || next.Kind != prior.Kind || next.VerifiedAt != prior.VerifiedAt || next.ValidUntil != prior.ValidUntil || !slices.Equal(next.Tiers, prior.Tiers) {
					next.PriceMode = "manual"
				} else if prior.PriceMode == "manual" && next.PriceMode == "official" {
					// An explicit re-enrollment still requires a matching fresh official observation.
					next.PriceMode = ""
				} else if next.PriceMode != "manual" {
					next.PriceMode = prior.PriceMode
				}
			}
			book.XingTariffs = current.XingTariffs           // Only server-verified supplier snapshots may set model tariffs.
			book.SiteGroupRates = current.SiteGroupRates     // 价表导入沿用已登记的采购价归属。
			book.CredentialGroups = current.CredentialGroups // Only the credential editor may establish ownership.
			book.ModelSync = current.ModelSync               // Observation history is server-owned, never supplied by a price editor.
			book.SiteFeeds, book.RateSiteByChannel = current.SiteFeeds, current.RateSiteByChannel
			book.GroupBindings, book.PublicRateSync = current.GroupBindings, current.PublicRateSync
			// Review state and its threshold are server-owned; a JSON price import must not
			// approve a candidate, hide an expired source check, or weaken review policy.
			book.OfficialPriceReviewThresholdBPS = current.OfficialPriceReviewThresholdBPS
			book.OfficialPriceChecks = make(map[string]retailprice.OfficialPriceCheck, len(current.OfficialPriceChecks))
			for id, check := range current.OfficialPriceChecks {
				index := slices.IndexFunc(book.Models, func(m retailprice.Model) bool { return m.ID == id })
				if index < 0 {
					continue
				}
				next := book.Models[index]
				old := slices.IndexFunc(current.Models, func(m retailprice.Model) bool { return m.ID == id })
				// 手工重写基价、来源或模式后，旧差额已不可供确认。
				if old < 0 || next.PriceMode != current.Models[old].PriceMode || next.Source != current.Models[old].Source ||
					next.Currency != current.Models[old].Currency || next.OfficialModel != current.Models[old].OfficialModel ||
					next.Kind != current.Models[old].Kind || !slices.Equal(next.Tiers, current.Models[old].Tiers) {
					continue
				}
				book.OfficialPriceChecks[id] = check
			}
			// Once economics are saved separately, even a first catalog publication
			// must preserve them. Legacy books retain their original editing contract.
			book.SalePolicyManaged = current.SalePolicyManaged
			if current.SalePolicyManaged || (len(current.GroupBindings) > 0 && current.ReceiptRatio != "") {
				book.ReceiptRatio, book.MarginBPS, book.FeeBPS, book.BufferBPS = current.ReceiptRatio, current.MarginBPS, current.FeeBPS, current.BufferBPS
			}
			*current = book
		}
		return nil
	})
}

// retailGroupID 将产品编号映射为稳定的调用组标识，名称变化不影响绑定。
// @param productID 已发布的产品编号，合法字符不包括 @。
// @return 仅对 New API 保留值加前缀，避免与自动选组和全部分组混淆。
func retailGroupID(productID string) string {
	if productID == "auto" || productID == "all" {
		return "@" + productID
	}
	return productID
}

// RetailUserGroups 让分组目录与密钥列表按同一份已发布价表判断可见性，不依赖实时询价。
// @param userID 服务端认证的账号编号，零表示公开目录，不能视为默认账号组。
// @return 调用组标识到显示名的映射；尚未发布价表时返回空目录。
func RetailUserGroups(userID int) (map[string]string, error) {
	var owner User
	if userID > 0 {
		if err := DB.Select("id", "group").First(&owner, userID).Error; err != nil {
			return nil, err
		}
	}
	visible := make(map[string]string)
	var state RetailPriceState
	if err := DB.Select("payload").First(&state, 1).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return visible, nil
		}
		return nil, err
	}
	var catalog struct {
		Products []retailprice.Product `json:"products"`
	}
	if err := common.UnmarshalJsonStr(state.Payload, &catalog); err != nil {
		return nil, err
	}
	for _, product := range catalog.Products {
		// 公开请求不继承任何账号组的私有授权，已下架产品对两种目录都不可见。
		if userID <= 0 && !product.Public {
			continue
		}
		if product.ID != "" && product.Name != "" && product.AllowsGroup(owner.Group) {
			visible[retailGroupID(product.ID)] = product.Name
		}
	}
	return visible, nil
}

// RetailKeyGroups 按页查询当前账号零售 Key 的有效分组，托管站不产生额外查询。
// @param userID 已认证的账号，不能从请求参数中取值。
// @param tokens 已按所属账号查询的一页密钥或单条详情。
// @return 以密钥编号索引的调用组标识；缺失、已撤下或无权查看的产品不返回。
func RetailKeyGroups(userID int, tokens []*Token) (map[int]string, error) {
	if !common.IsRetailSite() || userID <= 0 {
		return nil, nil
	}
	ids := make([]int, 0, len(tokens))
	for _, token := range tokens {
		if token != nil && token.UserId == userID && token.ServiceMode == TokenServiceRetail {
			ids = append(ids, token.Id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	// 同时约束所属账号和本页 ID，避免逐把查策略或带出其他账号的旧绑定。
	var policies []RetailKeyPricePolicy
	if err := DB.Select("token_id", "payload").Where("user_id = ? AND token_id IN ?", userID, ids).Find(&policies).Error; err != nil || len(policies) == 0 {
		return nil, err
	}
	visible, err := RetailUserGroups(userID)
	if err != nil {
		return nil, err
	}
	result := make(map[int]string)
	for _, row := range policies {
		var policy retailprice.KeyPolicy
		// 单条遗留策略异常不影响同页其他 Key，也不能把工作台策略当作普通零售绑定。
		if common.UnmarshalJsonStr(row.Payload, &policy) != nil || policy.StudioCurrent {
			continue
		}
		if group := retailGroupID(policy.ProductID); visible[group] != "" {
			result[row.TokenID] = group
		}
	}
	return result, nil
}

// GetRetailKeyPolicy verifies key ownership, including for policies that have not yet been configured.
func GetRetailKeyPolicy(userID, tokenID int) (retailprice.KeyPolicy, int64, error) {
	var token Token
	if err := DB.Select("id", "user_id", "service_mode").First(&token, "id = ? AND user_id = ? AND service_mode IN ?", tokenID, userID, []string{TokenServiceRetail, TokenServiceStudio}).Error; err != nil {
		return retailprice.KeyPolicy{}, 0, retailprice.ErrAccess
	}
	var row RetailKeyPricePolicy
	err := DB.First(&row, "token_id = ? AND user_id = ?", tokenID, userID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return retailprice.KeyPolicy{}, 0, nil
	}
	if err != nil {
		return retailprice.KeyPolicy{}, 0, err
	}
	var policy retailprice.KeyPolicy
	if common.UnmarshalJsonStr(row.Payload, &policy) != nil {
		return policy, 0, retailprice.ErrConfig
	}
	if policy.StudioCurrent && token.ServiceMode != TokenServiceStudio || policy.GroupCurrent && token.ServiceMode != TokenServiceRetail {
		return policy, 0, retailprice.ErrAccess
	}
	return policy, row.Revision, nil
}

// PutRetailKeyPolicy accepts public call groups or private products allowed to the current account group.
// Token ownership, model ceilings and revision checks apply equally to public and private products.
func PutRetailKeyPolicy(userID, tokenID int, expected int64, policy retailprice.KeyPolicy) error {
	if userID <= 0 || tokenID <= 0 || expected < 0 {
		return retailprice.ErrConfig
	}
	if err := policy.Validate(); err != nil {
		return err
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		return putRetailKeyPolicy(tx, userID, tokenID, expected, policy)
	})
}

// InsertRetailTokenWithPolicy atomically creates an ordinary retail key with its validated spending policy.
// A rejected product, invalid policy or database failure rolls back the key as well; callers supply a server-owned token.
func InsertRetailTokenWithPolicy(token *Token, policy retailprice.KeyPolicy) error {
	if token == nil || token.Id != 0 || token.UserId <= 0 || token.ServiceMode != TokenServiceRetail || policy.StudioCurrent {
		return retailprice.ErrAccess
	}
	if err := policy.Validate(); err != nil {
		return err
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		// Match policy updates' price-state-first locking order. The policy validation
		// below uses this same transaction, so no unconfigured key can become visible.
		if _, err := lockRetailPriceState(tx); err != nil {
			return err
		}
		if err := tx.Create(token).Error; err != nil {
			return err
		}
		return putRetailKeyPolicy(tx, token.UserId, token.Id, 0, policy)
	})
}

// putRetailKeyPolicy 在创建或更新 Key 的事务内复核归属、版本和映射目标。调用方已校验策略格式。
func putRetailKeyPolicy(tx *gorm.DB, userID, tokenID int, expected int64, policy retailprice.KeyPolicy) error {
	state, err := lockRetailPriceState(tx)
	if err != nil {
		return err
	}
	var book retailprice.Book
	if common.UnmarshalJsonStr(state.Payload, &book) != nil {
		return retailprice.ErrConfig
	}
	var user User
	if err := tx.Select("id", "group").First(&user, userID).Error; err != nil {
		return retailprice.ErrAccess
	}
	var token Token
	if err := tx.Select("id", "service_mode").First(&token, "id = ? AND user_id = ? AND service_mode IN ?", tokenID, userID, []string{TokenServiceRetail, TokenServiceStudio}).Error; err != nil {
		return retailprice.ErrAccess
	}
	if policy.StudioCurrent && token.ServiceMode != TokenServiceStudio || policy.GroupCurrent && token.ServiceMode != TokenServiceRetail {
		return retailprice.ErrAccess
	}
	var product *retailprice.Product
	allowedModels := map[string]bool{}
	for _, p := range book.Products {
		if p.ID == policy.ProductID && p.AllowsGroup(user.Group) {
			product = &p
			for _, r := range p.Routes {
				for name := range r.Models {
					allowedModels[name] = true
				}
			}
		}
	}
	if product == nil {
		return retailprice.ErrAccess
	}
	for name := range policy.Caps {
		if !allowedModels[name] {
			return retailprice.ErrAccess
		}
	}
	var row RetailKeyPricePolicy
	err = tx.First(&row, "token_id = ?", tokenID).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if row.Revision != expected {
		return ErrRetailPriceConflict
	}
	if len(policy.ModelMappings) > 0 {
		if err := validateRetailMappingTargets(tx, book, state.Version, user.Group, *product, policy); err != nil {
			return err
		}
	}
	payload, err := common.Marshal(policy)
	if err != nil {
		return err
	}
	row = RetailKeyPricePolicy{TokenID: tokenID, UserID: userID, Revision: expected + 1, Payload: string(payload)}
	return tx.Save(&row).Error
}

// validateRetailMappingTargets 按与用户目录相同的供货和报价条件验证目标，防止保存跨组或已下架的模型。
func validateRetailMappingTargets(db *gorm.DB, book retailprice.Book, version int64, group string, product retailprice.Product, policy retailprice.KeyPolicy) error {
	if !book.Enabled {
		return retailprice.ErrExpired
	}
	if err := checkRetailRateAccess(db, &book); err != nil {
		return err
	}
	cfg, err := retail_setting.Load()
	if err != nil {
		return err
	}
	ids, err := retailSupplyIDsIn(db, cfg.Group)
	if err != nil {
		return err
	}
	// 多个旧名称可以指向同一目标。批量查询供货，每个目标只报价一次。
	names := make([]string, 0, len(policy.ModelMappings))
	for _, mapping := range policy.ModelMappings {
		if !slices.Contains(names, mapping.Target) {
			names = append(names, mapping.Target)
		}
	}
	targets, err := retailCatalogTargetsIn(db, cfg.Group, ids, names...)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	for _, name := range names {
		quote, err := book.MakeQuote(version, group, policy, name, 1, targets.Eligible(product, name), now)
		if err != nil || quote == nil || (quote.Model.Kind != "" && quote.Model.Kind != "text") {
			return retailprice.ErrAccess
		}
	}
	return nil
}

// RetailQuote constructs a customer quote from a fresh book and verified public supply candidates.
func RetailQuote(userID, tokenID int, modelName string, outputLimit int, eligible []int, productIDs ...string) (*retailprice.Quote, error) {
	return retailQuote(userID, tokenID, modelName, outputLimit, 0, nil, eligible, productIDs...)
}

// RetailQuoteWithInput includes the request's measured input size in the wallet
// reservation. Runtime relay paths must use this function so a short prompt does
// not reserve the model's entire context window.
func RetailQuoteWithInput(userID, tokenID int, modelName string, outputLimit, inputTokens int, eligible []int, productIDs ...string) (*retailprice.Quote, error) {
	if inputTokens <= 0 {
		return nil, retailprice.ErrBudget
	}
	return retailQuote(userID, tokenID, modelName, outputLimit, inputTokens, nil, eligible, productIDs...)
}

// RetailVideoQuote 在现有零售身份和供货授权下获取视频报价，不接受客户端自报价格。
func RetailVideoQuote(userID, tokenID int, modelName string, video retailprice.VideoRequest, eligible []int, product string) (*retailprice.Quote, error) {
	return retailQuote(userID, tokenID, modelName, 0, 0, &video, eligible, product)
}

// retailQuote 从当前价表和用户权限构建报价，各模态只共享授权和选路规则。
func retailQuote(userID, tokenID int, modelName string, outputLimit, inputTokens int, video *retailprice.VideoRequest, eligible []int, productIDs ...string) (*retailprice.Quote, error) {
	book, version, err := GetQuotableRetailPriceBook()
	if err != nil {
		return nil, err
	}
	if !book.Enabled {
		if version > 0 {
			return nil, retailprice.ErrExpired
		}
		return nil, nil
	}
	policy, _, err := GetRetailKeyPolicy(userID, tokenID)
	if err != nil {
		return nil, err
	}
	// The selected group belongs to this request, never a mutable shared tab preference.
	if len(productIDs) > 0 && productIDs[0] != "" {
		var token Token
		if err := DB.Select("service_mode").First(&token, "id = ? AND user_id = ?", tokenID, userID).Error; err != nil || token.ServiceMode != TokenServiceStudio {
			return nil, retailprice.ErrAccess
		}
		if !policy.StudioCurrent && policy.ProductID != productIDs[0] {
			return nil, retailprice.ErrAccess
		}
		policy.ProductID = productIDs[0]
	}
	var user User
	if err := DB.Select("id", "group", "status").First(&user, userID).Error; err != nil || user.Status != common.UserStatusEnabled {
		return nil, retailprice.ErrAccess
	}
	cfg, err := retail_setting.Load()
	if err != nil {
		return nil, err
	}
	targets, err := RetailCatalogTargets(cfg.Group, eligible, modelName)
	if err != nil {
		return nil, err
	}
	for _, p := range book.Products {
		if p.ID == policy.ProductID {
			now := time.Now().Unix()
			if video != nil {
				return book.MakeVideoQuote(version, user.Group, policy, modelName, *video, targets.Eligible(p, modelName), now)
			}
			if inputTokens > 0 {
				return book.MakeQuote(version, user.Group, policy, modelName, outputLimit, targets.Eligible(p, modelName), now, inputTokens)
			}
			return book.MakeQuote(version, user.Group, policy, modelName, outputLimit, targets.Eligible(p, modelName), now)
		}
	}
	return nil, retailprice.ErrAccess
}

// RetailCNYQuota converts a frozen RMB quote to legacy wallet units without changing historical balances.
func RetailCNYQuota(amount decimal.Decimal, walletRate string) (int, decimal.Decimal, error) {
	rate, err := retailprice.Amount(walletRate)
	if err != nil || !rate.IsPositive() || amount.IsNegative() {
		return 0, decimal.Zero, retailprice.ErrConfig
	}
	// Divide after scaling to wallet quota and retain the remainder, so even the
	// smallest positive charge reserves one quota unit rather than rounding to zero.
	units, remainder := amount.Mul(decimal.NewFromFloat(common.QuotaPerUnit)).QuoRem(rate, 0)
	if remainder.IsPositive() {
		units = units.Add(decimal.NewFromInt(1))
	}
	quota, clamp := common.QuotaFromDecimalChecked(units)
	if clamp != nil {
		return 0, decimal.Zero, retailprice.ErrBudget
	}
	actual := decimal.NewFromInt(int64(quota)).Mul(rate).Div(decimal.NewFromFloat(common.QuotaPerUnit)).RoundCeil(8)
	return quota, actual, nil
}

// ReservePricedRetailCharge 重新验证报价并按完整估价预扣；适用于必须保留预扣的调用方（例如视频任务）。
func ReservePricedRetailCharge(id string, userID, tokenID int, quote *retailprice.Quote) (int, error) {
	return ReservePricedRetailChargeWithTrust(id, userID, tokenID, quote, false)
}

// ReservePricedRetailChargeWithTrust 原子验证报价、准入和预扣；信任额度仅适用于
// 无付费工具的分组文本。allowTrust 由调用方决定，异步和其他强制预扣请求必须传 false。
// 映射请求在此事务内复核 Key 当前选择，已预留的请求仍按冻结报价结算。
func ReservePricedRetailChargeWithTrust(id string, userID, tokenID int, quote *retailprice.Quote, allowTrust bool) (int, error) {
	amount, err := retailprice.Amount(quote.ReservedCNY)
	if err != nil {
		return 0, err
	}
	quota, amount, err := RetailCNYQuota(amount, quote.WalletCNYPerUnit)
	if err != nil {
		return 0, err
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		state, err := lockRetailPriceState(tx)
		if err != nil {
			return err
		}
		if state.Version != quote.Version || quote.ValidUntil <= time.Now().Unix() {
			return ErrRetailPriceConflict
		}
		var book retailprice.Book
		if common.UnmarshalJsonStr(state.Payload, &book) != nil || !book.Enabled {
			return retailprice.ErrConfig
		}
		var row RetailKeyPricePolicy
		if err := tx.First(&row, "token_id = ? AND user_id = ?", tokenID, userID).Error; err != nil {
			return retailprice.ErrAccess
		}
		var policy retailprice.KeyPolicy
		if common.UnmarshalJsonStr(row.Payload, &policy) != nil {
			return retailprice.ErrConfig
		}
		// 策略更新和预扣共用价表锁。选路后若发生改组、改映射或撤销，旧请求不能按新策略扣款。
		if quote.MappingSource != "" && (row.Revision != quote.MappingRevision || policy.ProductID != quote.ProductID ||
			policy.MappedModel(quote.MappingSource) != quote.Model.ID) {
			return ErrRetailPriceConflict
		}
		var user User
		if err := tx.Select("id", "group", "status").First(&user, userID).Error; err != nil || user.Status != common.UserStatusEnabled {
			return retailprice.ErrAccess
		}
		var token Token
		if err := tx.Select("id", "status", "expired_time", "service_mode").First(&token, "id = ? AND user_id = ? AND service_mode IN ?", tokenID, userID, []string{TokenServiceRetail, TokenServiceStudio}).Error; err != nil || token.Status != common.TokenStatusEnabled || token.ExpiredTime != -1 && token.ExpiredTime < time.Now().Unix() {
			return retailprice.ErrAccess
		}
		if policy.GroupCurrent && token.ServiceMode != TokenServiceRetail {
			return retailprice.ErrAccess
		}
		if policy.StudioCurrent {
			if token.ServiceMode != TokenServiceStudio {
				return retailprice.ErrAccess
			}
			policy.ProductID = quote.ProductID
		}
		if err := checkRetailRateAccess(tx, &book); err != nil {
			return err
		}
		var fresh *retailprice.Quote
		if quote.Video != nil {
			fresh, err = book.MakeVideoQuote(state.Version, user.Group, policy, quote.Model.ID, *quote.Video, quote.Channels, time.Now().Unix())
		} else {
			fresh, err = book.MakeQuote(state.Version, user.Group, policy, quote.Model.ID, quote.OutputLimit, quote.Channels, time.Now().Unix(), quote.ReservedInputTokens)
		}
		if err != nil {
			return err
		}
		// 在报价与预留之间失去授权的供货方必须重新选路，避免后续沿用旧的候选集合。
		if !slices.Equal(fresh.Channels, quote.Channels) {
			return ErrRetailPriceConflict
		}
		// 视频预扣必须等于重新报价金额，防止参数与冻结金额之间发生漂移。
		if quote.Video != nil && (fresh.ReservedCNY != quote.ReservedCNY || fresh.VideoUnitCNY != quote.VideoUnitCNY || fresh.VideoModel != quote.VideoModel) {
			return ErrRetailPriceConflict
		}
		if fresh.ProductID != quote.ProductID || fresh.EstimatedTextHold != quote.EstimatedTextHold || fresh.ActualTextUsage != quote.ActualTextUsage || fresh.RequestCapCNY != quote.RequestCapCNY || fresh.DailyCapCNY != quote.DailyCapCNY {
			return retailprice.ErrAccess
		}
		// 已免预扣的旧报价不能作为另一笔请求的零估价重新使用；新请求应独立报价。
		if quota == 0 && fresh.ReservedCNY != "0" {
			return ErrRetailPriceConflict
		}
		limit, _ := retailprice.Amount(policy.MaxRequestCNY)
		if !policy.GroupCurrent && amount.GreaterThan(limit) {
			return retailprice.RequestBudget
		}
		trustEligible := allowTrust && policy.GroupCurrent && fresh.EstimatedTextHold &&
			quote.ImageToolLimit == 0 && quote.SearchLimit == 0
		if trustEligible || quota == 0 {
			trusted, err := retailAdmissionWithoutHold(tx, userID, tokenID, quota, trustEligible)
			if err != nil {
				return err
			}
			if trusted {
				quota, amount = 0, decimal.Zero
			}
		}
		// Keep the reservation ledger for settlement/refund idempotency in both modes.
		// 免预扣也保留冻结报价和零金额凭据，完成时用同一事务结算及防重。
		day := time.Now().UTC().Format("2006-01-02")
		budgetID := fmt.Sprintf("%d/%s", tokenID, day)
		budget := RetailPriceBudget{ID: budgetID, Reserved: "0", Spent: "0"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&budget).Error; err != nil {
			return err
		}
		if err := tx.First(&budget, "id = ?", budgetID).Error; err != nil {
			return err
		}
		reserved, err := retailprice.Amount(budget.Reserved)
		if err != nil {
			return err
		}
		spent, err := retailprice.Amount(budget.Spent)
		if err != nil {
			return err
		}
		daily, _ := retailprice.Amount(policy.DailyBudgetCNY)
		if !policy.GroupCurrent && reserved.Add(spent).Add(amount).GreaterThan(daily) {
			return retailprice.DailyBudget
		}
		if err := tx.Model(&budget).Update("reserved", reserved.Add(amount).String()).Error; err != nil {
			return err
		}
		frozen := *quote
		frozen.ReservedCNY = amount.String()
		payload, err := common.Marshal(&frozen)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		charge := RetailCharge{ID: id, UserID: userID, TokenID: tokenID, Reserved: quota, Status: "reserved", PriceSnapshot: string(payload), CreatedAt: now, UpdatedAt: now, PricingVersion: quote.Version, WalletCNYPerUnit: quote.WalletCNYPerUnit, ReservedCNY: amount.String(), ActualCNY: "0", BudgetID: budgetID}
		if err := tx.Create(&charge).Error; err != nil {
			return err
		}
		return reserveRetailWithBalance(tx, &charge)
	})
	invalidateRetailCaches(userID, tokenID)
	if err != nil {
		return 0, err
	}
	quote.ReservedCNY = amount.String()
	return quota, nil
}

// retailAdmissionWithoutHold 校验零预扣也必须满足的准入条件，并判断能否免预扣。
// 按扣款路径相同的顺序锁钱包和 Key；检查数据库现值，不能用认证时的缓存余额做决定。
func retailAdmissionWithoutHold(tx *gorm.DB, userID, tokenID, estimate int, allowTrust bool) (bool, error) {
	var user User
	if err := lockForUpdate(tx).Select("quota").First(&user, userID).Error; err != nil {
		return false, err
	}
	// 与原版一致：即使最终预扣为零，钱包也须为正且足以覆盖预计费用。
	if user.Quota <= 0 || user.Quota < estimate {
		return false, ErrRetailQuota
	}
	var token Token
	if err := lockForUpdate(tx).Select("remain_quota", "unlimited_quota", "status", "expired_time").
		First(&token, "id = ? AND user_id = ?", tokenID, userID).Error; err != nil {
		return false, err
	}
	if token.Status != common.TokenStatusEnabled || token.ExpiredTime != -1 && token.ExpiredTime < time.Now().Unix() {
		return false, retailprice.ErrAccess
	}
	if !token.UnlimitedQuota && token.RemainQuota <= 0 {
		return false, ErrRetailQuota
	}
	threshold := operation_setting.GetQuotaSetting().TrustQuotaUSD * common.QuotaPerUnit
	if !allowTrust || threshold <= 0 || math.IsNaN(threshold) || math.IsInf(threshold, 0) {
		return false, nil
	}
	return float64(user.Quota) > threshold && (token.UnlimitedQuota || float64(token.RemainQuota) > threshold), nil
}

// settleRetailPriceBudget releases the original day's reservation, even after midnight or a policy change.
// Caller holds the publication lock and the charge lock; retries cannot double-refund a budget.
func settleRetailPriceBudget(tx *gorm.DB, charge RetailCharge, target int) (string, error) {
	var frozen retailprice.Quote
	if target > charge.Reserved {
		// 超预留只接受下单时冻结的按实计价协议。差额扣款和预算更新同事务回滚。
		if common.UnmarshalJsonStr(charge.PriceSnapshot, &frozen) != nil || !(frozen.EstimatedTextHold || frozen.ActualTextUsage && frozen.Model.Kind == "text") {
			return "", retailprice.ErrBudget
		}
	}
	rate, err := retailprice.Amount(charge.WalletCNYPerUnit)
	if err != nil {
		return "", err
	}
	actual := decimal.NewFromInt(int64(target)).Mul(rate).Div(decimal.NewFromFloat(common.QuotaPerUnit)).RoundCeil(8)
	var budget RetailPriceBudget
	if err := tx.First(&budget, "id = ?", charge.BudgetID).Error; err != nil {
		return "", err
	}
	reserved, err := retailprice.Amount(budget.Reserved)
	if err != nil {
		return "", err
	}
	spent, err := retailprice.Amount(budget.Spent)
	if err != nil {
		return "", err
	}
	original, err := retailprice.Amount(charge.ReservedCNY)
	if err != nil || reserved.LessThan(original) {
		return "", ErrRetailSettlement
	}
	// The original reservation already passed the limits. Only supplemental debits can increase exposure.
	if target > charge.Reserved && frozen.ActualTextUsage {
		if frozen.RequestCapCNY != "" {
			cap, err := retailprice.Amount(frozen.RequestCapCNY)
			if err != nil || actual.GreaterThan(cap) {
				return "", retailprice.ErrBudget
			}
		}
		if frozen.DailyCapCNY != "" {
			cap, err := retailprice.Amount(frozen.DailyCapCNY)
			if err != nil || spent.Add(reserved.Sub(original)).Add(actual).GreaterThan(cap) {
				return "", retailprice.ErrBudget
			}
		}
	}
	if err := tx.Model(&budget).Updates(map[string]any{"reserved": reserved.Sub(original).String(), "spent": spent.Add(actual).String()}).Error; err != nil {
		return "", err
	}
	return actual.String(), nil
}

// SyncOfficialRetailPrices records source observations and only applies changes inside the
// configured review threshold. Failed feeds keep the accepted price and invalidate stale proposals.
func SyncOfficialRetailPrices(ctx context.Context, expected int64, feeds map[string]retailprice.OfficialFeed, now int64) (map[string][]string, error) {
	result := map[string][]string{"verified": {}, "pending": {}, "manual": {}, "unverified": {}}
	_, err := mutateRetailPriceBook(ctx, expected, 0, false, func(book *retailprice.Book) error {
		if !book.Enabled {
			return nil
		}
		// 本轮只保留仍在价表里的模型。失败不能让历史候选继续可确认。
		book.OfficialPriceChecks = make(map[string]retailprice.OfficialPriceCheck)
		threshold := book.OfficialPriceReviewThresholdBPS
		if threshold == 0 {
			threshold = retailprice.DefaultReviewBPS
		}
		for i := range book.Models {
			m := &book.Models[i]
			check := retailprice.OfficialPriceCheck{CheckedAt: now}
			url := retailprice.OpenAIPriceURL
			if strings.HasPrefix(m.ID, "claude-") {
				url = retailprice.ClaudePriceURL
			}
			feed, fetched := feeds[url]
			tiers := feed.Prices[m.ID]
			applied, pending, changeBPS, validUntil, reason := retailprice.ReviewOfficialModelPrice(m, url, tiers, now, threshold)
			// 单独记录分区解析失败，不能把缺表误报为模型下架。
			if len(tiers) == 0 {
				switch {
				case !fetched:
					reason = retailprice.OfficialPriceReasonUnavailable
				case (m.Kind == "image" && feed.ImageFailed) || (m.Kind != "image" && feed.TextFailed):
					reason = retailprice.OfficialPriceReasonParse
				case feed.Unsupported[m.ID]:
					reason = retailprice.OfficialPriceReasonUnsupported
				}
			}
			if validUntil > now {
				check.LatestTiers = slices.Clone(tiers)
				check.LatestVerifiedAt = now
			}
			check.LatestValidUntil = validUntil
			check.ChangeBPS = changeBPS
			check.Pending = pending
			check.Reason = reason
			book.OfficialPriceChecks[m.ID] = check
			if m.PriceMode == "manual" || m.PriceMode == "upstream" {
				result["manual"] = append(result["manual"], m.ID)
			} else if applied {
				result["verified"] = append(result["verified"], m.ID)
			} else if pending {
				result["pending"] = append(result["pending"], m.ID)
			} else {
				result["unverified"] = append(result["unverified"], m.ID)
			}
		}
		return nil
	})
	if err != nil {
		// 事务回滚时不能把内存里的计数当成成功发布的结果。
		return nil, err
	}
	return result, nil
}

// SetRetailOfficialPriceReviewThreshold saves the percentage that automatic feed changes
// may apply without a second administrator review, guarded by the current book version.
func SetRetailOfficialPriceReviewThreshold(ctx context.Context, expected, thresholdBPS int64, actorID int) (int64, error) {
	if expected <= 0 || actorID <= 0 || thresholdBPS < 1 || thresholdBPS > 10000 {
		return 0, retailprice.ErrConfig
	}
	return mutateRetailPriceBook(ctx, expected, actorID, false, func(book *retailprice.Book) error {
		book.OfficialPriceReviewThresholdBPS = int(thresholdBPS)
		return nil
	})
}

type RetailModelPriceEdit struct {
	ExpectedVersion int64              `json:"expected_version"`
	Model           string             `json:"model"`
	Mode            string             `json:"mode"`
	ObservedAt      int64              `json:"observed_at"`
	Tiers           []retailprice.Tier `json:"tiers"`
	Days            int                `json:"days"`
	VideoPrices     map[string]string  `json:"video_prices"`
}

// SetRetailModelPrice 仅修改指定模型的基础价，不改变分组跟价授权、上下文边界或供应商。
// 官网价只接受后端同一版本中的有效观测，手工价由管理员逐档确认。
func SetRetailModelPrice(ctx context.Context, edit RetailModelPriceEdit, actorID int) (int64, error) {
	expected, modelID := edit.ExpectedVersion, edit.Model
	if expected <= 0 || actorID <= 0 || modelID == "" {
		return 0, retailprice.ErrConfig
	}
	return mutateRetailPriceBook(ctx, expected, actorID, false, func(book *retailprice.Book) error {
		index := slices.IndexFunc(book.Models, func(m retailprice.Model) bool { return m.ID == modelID })
		check, exists := book.OfficialPriceChecks[modelID]
		now := time.Now().Unix()
		if index < 0 {
			return retailprice.ErrConfig
		}
		m := &book.Models[index]
		if edit.Mode == "manual" {
			if edit.Days < 1 || edit.Days > 365 || len(edit.Tiers) != len(m.Tiers) ||
				edit.ObservedAt != 0 || (m.Video == nil && len(edit.VideoPrices) != 0) {
				return retailprice.ErrConfig
			}
			for i, t := range edit.Tiers {
				if t.UpTo != m.Tiers[i].UpTo {
					return retailprice.ErrConfig
				}
				for j, raw := range t.Prices.Values() {
					price, err := retailprice.Amount(raw)
					previous, _ := retailprice.Amount(m.Tiers[i].Prices.Values()[j])
					if err != nil || (price.IsZero() && !previous.IsZero()) {
						return retailprice.ErrConfig
					}
				}
			}
			if m.Video != nil {
				if len(edit.VideoPrices) != len(m.Video.Prices) {
					return retailprice.ErrConfig
				}
				for resolution := range m.Video.Prices {
					// 只能覆盖既有分辨率；缺项、零价和超出计费精度的值均拒绝整次修改。
					price, err := retailprice.Amount(edit.VideoPrices[resolution])
					if err != nil || !price.IsPositive() {
						return retailprice.ErrConfig
					}
				}
				m.Video.Prices = edit.VideoPrices
			}
			m.PriceMode, m.Tiers, m.VerifiedAt, m.ValidUntil = "manual", edit.Tiers, now, now+int64(edit.Days)*86400
			delete(book.OfficialPriceChecks, modelID)
			return nil
		}
		if edit.Mode != "official" || !exists || (!check.Pending && check.Reason != retailprice.OfficialPriceReasonManual) ||
			edit.ObservedAt <= 0 || check.LatestVerifiedAt != edit.ObservedAt || check.LatestValidUntil <= now ||
			!slices.Equal(edit.Tiers, check.LatestTiers) || len(edit.VideoPrices) != 0 || edit.Days != 0 {
			return retailprice.ErrConfig
		}
		// 再次核对来源、模型及阶梯约束。批准只能沿用原观测的有效期。
		url := retailprice.OpenAIPriceURL
		if strings.HasPrefix(m.ID, "claude-") {
			url = retailprice.ClaudePriceURL
		}
		m.PriceMode = "official"
		applied, _, _, _, _ := retailprice.ReviewOfficialModelPrice(m, url, check.LatestTiers, check.LatestVerifiedAt, 1000000)
		if !applied {
			return retailprice.ErrConfig
		}
		m.Tiers = slices.Clone(check.LatestTiers)
		m.VerifiedAt = check.LatestVerifiedAt
		m.ValidUntil = check.LatestValidUntil
		check.Pending = false
		check.Reason = ""
		book.OfficialPriceChecks[modelID] = check
		return nil
	})
}
