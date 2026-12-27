package model

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const SiteSSOProvider = "site-sso"
const SiteSSOCodePurpose = "site_sso_code"
const siteSSOGrantPurpose = "site_sso_grant"
const SiteSSOGrantBatchLimit = 64

// SiteSSOGrantCheck binds a bounded inspection to the identity of the newly authenticated user.
type SiteSSOGrantCheck struct {
	Subject  int     `json:"subject"`
	GrantIDs []int64 `json:"grant_ids"`
	Nonce    string  `json:"nonce"`
}

// SiteSSOGrantReport reports only definitive negatives; an absent ID is not permission to revoke it.
type SiteSSOGrantReport struct {
	Issuer   string  `json:"issuer"`
	Audience string  `json:"audience"`
	Subject  int     `json:"subject"`
	Nonce    string  `json:"nonce"`
	Gone     []int64 `json:"gone"`
}

// LogoutSiteSSOGrant ends only the issuer session recorded at code exchange. Retrying after
// a lost response must succeed even though that session is no longer valid for login.
func LogoutSiteSSOGrant(clientID string, grantID int64) error {
	if clientID == "" || grantID <= 0 {
		return ErrAuthFlowInvalid
	}
	var flow AuthFlow
	err := DB.Where("id = ? AND purpose IN ? AND provider = ? AND intent IN ? AND consumed_at IS NOT NULL", grantID, []string{SiteSSOCodePurpose, siteSSOGrantPurpose}, clientID, []string{AuthFlowIntentLogin, "revoked"}).First(&flow).Error
	if err != nil {
		return err
	}
	var grant SiteSSOGrant
	if common.UnmarshalJsonStr(flow.Payload, &grant) != nil || grant.Verified || grant.Identity.UserID <= 0 || grant.Identity.SessionID == "" {
		return ErrAuthFlowInvalid
	}
	_, err = RevokeUserSession(grant.Identity.UserID, grant.Identity.SessionID, "federated_logout")
	return err
}

// SiteSSOGrant 不携带角色和余额。身份源只证明是谁，消费站独立决定权限。
type SiteSSOGrant struct {
	Identity      AuthSessionIdentity `json:"identity"`
	Challenge     string              `json:"challenge"`
	CodeExpiresAt int64               `json:"code_expires_at"`
	Verified      bool                `json:"verified"`
}

// SiteSSOSubject 将签发者与不可复用的用户 ID 组合，用户名、邮箱变更不改变绑定。
// @param issuer 运维固定的签发者标识；迁机和换域名时保持不变。
// @param userID 签发者数据库的用户 ID。
// @return 可用于现有唯一身份声明表的稳定标识。
func SiteSSOSubject(issuer string, userID int) string {
	sum := sha256.Sum256([]byte(issuer + "\x00" + strconv.Itoa(userID)))
	return hex.EncodeToString(sum[:])
}

// SiteSSOEmailSubject 只读取当前有效的本站绑定；无绑定的本地用户不应触发跨站查询。
func SiteSSOEmailSubject(userID int) (string, error) {
	var claim ExternalIdentityClaim
	err := DB.Select("subject").Where("provider = ? AND user_id = ?", SiteSSOProvider, userID).Take(&claim).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	return claim.Subject, err
}

// siteSSOIssuedProvider 将源站签发记录与消费站登录绑定隔离，客户端更换后不可继承旧记录。
func siteSSOIssuedProvider(clientID string) string {
	sum := sha256.Sum256([]byte(clientID))
	return "issued:" + hex.EncodeToString(sum[:12])
}

// initializeSiteSSOIssuedClaims 从已成功换码的历史登录补齐源站索引。仅保留身份关联，
// 不复制邮箱、不延长会话；首次升级后即使临时授权清理，也能按原绑定查询。
func initializeSiteSSOIssuedClaims() error {
	cfg := common.SiteSSO()
	if cfg == nil || cfg.Consumer {
		return nil
	}
	provider := siteSSOIssuedProvider(cfg.ClientID)
	granted := DB.Model(&AuthFlow{}).Select("user_id").
		Where("provider = ? AND purpose IN ? AND intent = ? AND consumed_at IS NOT NULL",
			cfg.ClientID, []string{siteSSOGrantPurpose, SiteSSOCodePurpose}, AuthFlowIntentLogin)
	indexed := DB.Model(&ExternalIdentityClaim{}).Select("user_id").Where("provider = ?", provider)
	var ids []int
	if err := DB.Model(&User{}).Where("id IN (?) AND id NOT IN (?)", granted, indexed).Pluck("id", &ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		if err := ClaimExternalIdentityWithTx(DB, provider, SiteSSOSubject(cfg.IssuerID, id), id); err != nil {
			return err
		}
	}
	return nil
}

// SiteSSOEmailForClient 仅返回该客户端确实完成过统一登录的账号邮箱，源账号或索引删除后拒绝读取。
func SiteSSOEmailForClient(issuer, clientID, subject string) (string, error) {
	if issuer == "" || clientID == "" || len(subject) != sha256.Size*2 {
		return "", ErrAuthFlowInvalid
	}
	owner := DB.Model(&ExternalIdentityClaim{}).Select("user_id").
		Where("provider = ? AND subject = ?", siteSSOIssuedProvider(clientID), subject)
	var user User
	if err := DB.Select("id", "email").Where("id IN (?)", owner).Take(&user).Error; err != nil {
		return "", err
	}
	if SiteSSOSubject(issuer, user.Id) != subject {
		return "", ErrAuthFlowInvalid
	}
	return user.Email, nil
}

// ResolveSiteSSOUser 原子创建零余额普通账户；已声明的映射永远不按用户名或邮箱重绑。
// @param issuer 已校验的身份源。
// @param subjectID 身份源返回的用户 ID。
// @param displayName 仅用于展示，不作为登录或授权依据。
// @return 本站账户；并发首次进入时最多创建一个有效绑定，失败事务不留下孤儿账户。
func ResolveSiteSSOUser(issuer string, subjectID int, displayName string) (*User, error) {
	if issuer == "" || subjectID <= 0 {
		return nil, ErrAuthFlowInvalid
	}
	subject := SiteSSOSubject(issuer, subjectID)
	lookup := func() (*User, error) {
		var claim ExternalIdentityClaim
		if err := DB.Where("provider = ? AND subject = ?", SiteSSOProvider, subject).First(&claim).Error; err != nil {
			return nil, err
		}
		var user User
		err := DB.First(&user, claim.UserId).Error
		return &user, err
	}
	user, err := lookup()
	if err == nil {
		return user, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	name := []rune(displayName)
	if len(name) > 20 {
		name = name[:20]
	}
	user = &User{Username: "sso_" + subject[:16], DisplayName: string(name), Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, Quota: 0, Password: "", AffCode: "sso_" + subject[:28]}
	err = DB.Transaction(func(tx *gorm.DB) error {
		// 不调用普通注册的赠额/邀请奖励，防止切站生成新的付费资产。
		if err := tx.Create(user).Error; err != nil {
			return err
		}
		return ClaimExternalIdentityWithTx(tx, SiteSSOProvider, subject, user.Id)
	})
	if err != nil {
		// 唯一约束解决并发首次登录；仅接受已经提交的同一身份映射。
		if existing, lookupErr := lookup(); lookupErr == nil {
			return existing, nil
		}
		return nil, err
	}
	return user, nil
}

// ExchangeSiteSSOCode 在同一事务校验 PKCE、会话版本和一次性消费；合法重放撤销关联授权。
// @param code 浏览器带回的随机授权码。
// @param clientID 已认证的固定客户端。
// @param verifier 消费站服务端保存的 PKCE verifier。
// @return 授权行和身份；调用方不能把失败时返回的身份用于创建登录。
func ExchangeSiteSSOCode(code, clientID, verifier string) (*AuthFlow, *SiteSSOGrant, error) {
	var flow AuthFlow
	var grant SiteSSOGrant
	replay := false
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	err := DB.Transaction(func(tx *gorm.DB) error {
		// 先执行写语句，SQLite 的并发读事务不能可靠升级为写事务。
		// 已换码的授权只接受合法重放的撤销操作，不能被改回未消费的一次性码。
		query := tx.Model(&AuthFlow{}).Where("token_hash = ? AND purpose IN ? AND provider = ?", authFlowTokenHash(code), []string{SiteSSOCodePurpose, siteSSOGrantPurpose}, clientID)
		result := query.UpdateColumn("purpose", gorm.Expr("purpose"))
		if result.Error != nil {
			return result.Error
		}
		if err := tx.Where("token_hash = ? AND purpose IN ? AND provider = ?", authFlowTokenHash(code), []string{SiteSSOCodePurpose, siteSSOGrantPurpose}, clientID).First(&flow).Error; err != nil {
			return ErrAuthFlowInvalid
		}
		if common.UnmarshalJsonStr(flow.Payload, &grant) != nil || len(verifier) != 43 || subtle.ConstantTimeCompare([]byte(challenge), []byte(grant.Challenge)) != 1 {
			return ErrAuthFlowInvalid
		}
		if flow.ConsumedAt != nil {
			replay = true
			return tx.Model(&flow).Update("intent", "revoked").Error
		}
		if flow.Purpose != SiteSSOCodePurpose {
			return ErrAuthFlowInvalid
		}
		if grant.CodeExpiresAt <= time.Now().Unix() || !flow.ExpiresAt.After(time.Now()) {
			return ErrAuthFlowExpired
		}
		if err := ValidateAuthSessionWithTx(tx, grant.Identity); err != nil {
			return err
		}
		now := time.Now()
		updates := map[string]any{"consumed_at": now}
		if flow.Intent == AuthFlowIntentLogin && !grant.Verified {
			// 同一不可复用的 ID 原子转为长期授权。哈希只为识别重放而留存，验证操作不生成长期登录。
			updates["purpose"] = siteSSOGrantPurpose
			// 仅已验证的登录换码可建立来源索引。与换码一同提交，失败或仅二次验证不建立关系。
			if cfg := common.SiteSSO(); cfg != nil && !cfg.Consumer && cfg.ClientID == clientID {
				id := grant.Identity.UserID
				if err := ClaimExternalIdentityWithTx(tx, siteSSOIssuedProvider(clientID), SiteSSOSubject(cfg.IssuerID, id), id); err != nil {
					return err
				}
			}
		}
		return tx.Model(&flow).Updates(updates).Error
	})
	if replay && err == nil {
		err = ErrAuthFlowConsumed
	}
	return &flow, &grant, err
}

// ValidateSiteSSOGrant 每次消费站管理请求都核对授权和源会话，身份源不可用时拒绝放行。
// @param clientID 已认证的客户端。
// @param grantID 先前成功换码所得的授权行 ID。
// @return 仍有效的源身份，不能当作消费站权限。
func ValidateSiteSSOGrant(clientID string, grantID int64) (*SiteSSOGrant, error) {
	var grant SiteSSOGrant
	err := DB.Transaction(func(tx *gorm.DB) error {
		var flow AuthFlow
		if err := tx.Where("id = ? AND purpose IN ? AND provider = ? AND intent = ? AND consumed_at IS NOT NULL AND expires_at > ?", grantID, []string{siteSSOGrantPurpose, SiteSSOCodePurpose}, clientID, AuthFlowIntentLogin, time.Now()).First(&flow).Error; err != nil {
			return ErrAuthFlowInvalid
		}
		if common.UnmarshalJsonStr(flow.Payload, &grant) != nil {
			return ErrAuthFlowInvalid
		}
		return ValidateAuthSessionWithTx(tx, grant.Identity)
	})
	return &grant, err
}

// GoneSiteSSOGrants checks issuer-owned records for one authenticated consumer and subject.
// Any DB failure invalidates the entire report; inconsistent or foreign records are never reported gone.
func GoneSiteSSOGrants(clientID string, subject int, ids []int64) ([]int64, error) {
	if clientID == "" || subject <= 0 || len(ids) == 0 || len(ids) > SiteSSOGrantBatchLimit {
		return nil, ErrAuthFlowInvalid
	}
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return nil, ErrAuthFlowInvalid
		}
		seen[id] = true
	}
	gone := make([]int64, 0, len(ids))
	err := DB.Transaction(func(tx *gorm.DB) error {
		var rows []AuthFlow
		// Query by ID before checking ownership: a live record for a different client must not look like a deleted record.
		if err := tx.Where("id IN ?", ids).Find(&rows).Error; err != nil {
			return err
		}
		byID := make(map[int64]AuthFlow, len(rows))
		for _, row := range rows {
			byID[row.Id] = row
		}
		now := time.Now()
		checked := make(map[AuthSessionIdentity]bool)
		for _, id := range ids {
			row, exists := byID[id]
			if !exists {
				gone = append(gone, id)
				continue
			}
			if (row.Purpose != SiteSSOCodePurpose && row.Purpose != siteSSOGrantPurpose) || row.Provider != clientID || row.UserId != subject || row.ConsumedAt == nil {
				continue
			}
			var grant SiteSSOGrant
			if common.UnmarshalJsonStr(row.Payload, &grant) != nil || grant.Verified || grant.Identity.UserID != subject || grant.Identity.SessionID == "" || grant.Identity.SessionID != row.SessionId || grant.Identity.UserAuthVersion <= 0 || grant.Identity.SessionVersion <= 0 {
				continue
			}
			if row.Intent == "revoked" || !row.ExpiresAt.After(now) {
				gone = append(gone, id)
				continue
			}
			if row.Intent != AuthFlowIntentLogin {
				continue
			}
			// Several grants can point to the same source browser. A failed query is not a revoked browser.
			inactive, known := checked[grant.Identity]
			if !known {
				err := ValidateAuthSessionWithTx(tx, grant.Identity)
				inactive = errors.Is(err, ErrUserSessionInactive) || errors.Is(err, gorm.ErrRecordNotFound)
				if err != nil && !inactive {
					return err
				}
				checked[grant.Identity] = inactive
			}
			if inactive {
				gone = append(gone, id)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return gone, nil
}
