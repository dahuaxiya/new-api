package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// SiteSSOAssertion 是通过已认证 TLS 后通道取得的身份声明，不是可转交的 bearer token。
type SiteSSOAssertion struct {
	Issuer      string `json:"issuer"`
	Audience    string `json:"audience"`
	GrantID     int64  `json:"grant_id"`
	Subject     int    `json:"subject"`
	DisplayName string `json:"display_name"`
	Verified    bool   `json:"verified"`
	ExpiresAt   int64  `json:"expires_at"`
}

var siteSSOHTTPClient = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}

// SiteSSOEmailReport 只用于管理员查看，不能作为登录声明或本地解绑凭据。
type SiteSSOEmailReport struct {
	Issuer   string  `json:"issuer"`
	Audience string  `json:"audience"`
	Subject  string  `json:"subject"`
	Email    *string `json:"email"`
}

// AdminSiteSSOEmail 在管理员权限检查后按本站身份声明读源站邮箱。
// 返回值依次为邮箱和是否应展示统一账号字段；nil 表示查询失败，空字符串才表示未绑定。
func AdminSiteSSOEmail(ctx context.Context, userID int) (*string, bool) {
	cfg := common.SiteSSO()
	if cfg == nil || !cfg.Consumer {
		return nil, false
	}
	subject, err := model.SiteSSOEmailSubject(userID)
	if err != nil {
		return nil, true
	}
	if subject == "" {
		return nil, false
	}
	// 身份源不可用时仍需允许管理员查看本站资料，不让可选字段阻塞整个抽屉。
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	resp, err := postSiteSSO(ctx, cfg, "email", map[string]string{"subject": subject})
	if err != nil {
		return nil, true
	}
	defer resp.Body.Close()
	var report SiteSSOEmailReport
	if resp.StatusCode != http.StatusOK || common.DecodeJson(io.LimitReader(resp.Body, 4096), &report) != nil ||
		report.Issuer != cfg.IssuerID || report.Audience != cfg.ClientID || report.Subject != subject {
		return nil, true
	}
	return report.Email, true
}

// RequestSiteSSO 只请求运维固定的身份源；禁止跟随重定向，避免客户端凭据发给其他主机。
// @param ctx 请求取消上下文。
// @param action 固定的 exchange 或 session 操作。
// @param payload 不包含客户端密钥的请求数据。
// @return 核验签发者、受众、有效期后的声明；失败时不返回部分身份。
func RequestSiteSSO(ctx context.Context, action string, payload any) (*SiteSSOAssertion, error) {
	cfg := common.SiteSSO()
	if cfg == nil || !cfg.Consumer || (action != "exchange" && action != "session") {
		return nil, ErrAuthTokenInvalid
	}
	response, err := postSiteSSO(ctx, cfg, action, payload)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, ErrLoginSessionRevoked
	}
	var assertion SiteSSOAssertion
	if err = common.DecodeJson(io.LimitReader(response.Body, 8192), &assertion); err != nil {
		return nil, ErrAuthTokenInvalid
	}
	if assertion.Issuer != cfg.IssuerID || assertion.Audience != cfg.ClientID || assertion.GrantID <= 0 || assertion.Subject <= 0 || assertion.ExpiresAt <= time.Now().Unix() {
		return nil, ErrAuthTokenInvalid
	}
	return &assertion, nil
}

// postSiteSSO sends a server-selected operation to the configured issuer; callers own the response body.
func postSiteSSO(ctx context.Context, cfg *common.SiteSSOConfig, action string, payload any) (*http.Response, error) {
	body, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.IssuerURL+"/api/site-sso/"+action, bytes.NewReader(body))
	if err != nil {
		return nil, ErrAuthTokenInvalid
	}
	req.SetBasicAuth(cfg.ClientID, cfg.ClientSecret)
	req.Header.Set("Content-Type", "application/json")
	response, err := siteSSOHTTPClient.Do(req)
	if err != nil {
		return nil, errors.New("unified account service is unavailable")
	}
	return response, nil
}

// logoutIssuerSession ends the originating session before local credentials are discarded.
// A missing acknowledgement leaves the browser able to retry the same idempotent request.
func logoutIssuerSession(ctx context.Context, s *model.UserSession) error {
	if s.LoginMethod != model.SiteSSOProvider && s.FederatedIdentity == "" {
		return nil
	}
	cfg := common.SiteSSO()
	var grant SiteSSOAssertion
	if cfg == nil || !cfg.Consumer || common.UnmarshalJsonStr(s.FederatedIdentity, &grant) != nil || grant.Issuer != cfg.IssuerID || grant.Audience != cfg.ClientID || grant.GrantID <= 0 {
		return ErrAuthTokenInvalid
	}
	response, err := postSiteSSO(ctx, cfg, "logout", map[string]int64{"grant_id": grant.GrantID})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		return errors.New("unified logout was not acknowledged")
	}
	return nil
}

// ValidateFederatedSession 对统一登录的每次管理请求和续期重新校验源会话，普通本地会话不受影响。
// @param session 本站已核验的服务端会话。
// @return 源站改密、禁用、退出或不可达均拒绝；不缓存肯定结果造成撤销延迟。
func ValidateFederatedSession(session *model.UserSession) error {
	if session.FederatedIdentity == "" {
		if session.LoginMethod == model.SiteSSOProvider {
			return ErrAuthTokenInvalid
		}
		return nil
	}
	var expected SiteSSOAssertion
	cfg := common.SiteSSO()
	if cfg == nil || !cfg.Consumer || common.UnmarshalJsonStr(session.FederatedIdentity, &expected) != nil || expected.Issuer != cfg.IssuerID || expected.Audience != cfg.ClientID {
		return ErrAuthTokenInvalid
	}
	actual, err := RequestSiteSSO(context.Background(), "session", map[string]any{"grant_id": expected.GrantID})
	if err != nil {
		return err
	}
	if actual.Subject != expected.Subject || actual.GrantID != expected.GrantID {
		return ErrAuthTokenInvalid
	}
	return nil
}

// CreateFederatedLoginSession 建立本站独立会话，并记录不可省略的源授权引用。
// @param ctx 当前回调生命周期，核对旧授权不应比浏览器请求活得更久。
// @param userID 本站用户 ID，已通过唯一声明表解析。
// @param assertion 已校验的源站声明。
// @param ip 当前请求来源。
// @param userAgent 浏览器标识，仅用于审计。
// @return 本站签名的会话；最长不超过源授权有效期。
func CreateFederatedLoginSession(ctx context.Context, userID int, assertion *SiteSSOAssertion, ip, userAgent string) (*AuthBundle, error) {
	if assertion == nil {
		return nil, ErrAuthTokenInvalid
	}
	bundle, err := createLoginSession(userID, 0, model.SiteSSOProvider, ip, userAgent, assertion)
	if !errors.Is(err, model.ErrUserSessionLimit) {
		return bundle, err
	}
	// A full account is not grounds to evict its oldest device. Probe only sessions belonging
	// to this account and to the same fresh, successfully exchanged issuer identity.
	cfg := common.SiteSSO()
	if cfg == nil || !cfg.Consumer || assertion.Verified || assertion.Issuer != cfg.IssuerID || assertion.Audience != cfg.ClientID || assertion.Subject <= 0 || assertion.GrantID <= 0 {
		return nil, err
	}
	candidates, queryErr := model.ListFederatedCapacityCandidates(userID)
	if queryErr != nil {
		return nil, queryErr
	}
	byGrant := make(map[int64][]string, len(candidates))
	var ids []int64
	for _, candidate := range candidates {
		var old SiteSSOAssertion
		if common.UnmarshalJsonStr(candidate.FederatedIdentity, &old) != nil || old.Verified || old.Issuer != assertion.Issuer || old.Audience != assertion.Audience || old.Subject != assertion.Subject || old.GrantID <= 0 || old.GrantID == assertion.GrantID {
			continue
		}
		if _, found := byGrant[old.GrantID]; !found {
			ids = append(ids, old.GrantID)
		}
		byGrant[old.GrantID] = append(byGrant[old.GrantID], candidate.SID)
	}
	if len(ids) == 0 {
		return nil, err
	}
	nonce, nonceErr := common.GenerateRandomCharsKey(43)
	if nonceErr != nil {
		return nil, nonceErr
	}
	response, probeErr := postSiteSSO(ctx, cfg, "grant-status", model.SiteSSOGrantCheck{Subject: assertion.Subject, GrantIDs: ids, Nonce: nonce})
	if probeErr != nil {
		return nil, probeErr
	}
	defer response.Body.Close()
	var report model.SiteSSOGrantReport
	// Older issuers, bad client credentials, database failures, and proxy error bodies are not
	// proof of revocation. Verify the whole authenticated reply before touching the first SID.
	if response.StatusCode != http.StatusOK {
		return nil, err
	}
	const maxReportBytes = 8192
	body, readErr := io.ReadAll(io.LimitReader(response.Body, maxReportBytes+1))
	if readErr != nil || len(body) > maxReportBytes || common.Unmarshal(body, &report) != nil || report.Nonce != nonce || report.Subject != assertion.Subject || report.Issuer != cfg.IssuerID || report.Audience != cfg.ClientID || len(report.Gone) == 0 {
		return nil, err
	}
	seen := make(map[int64]bool, len(report.Gone))
	for _, id := range report.Gone {
		if len(byGrant[id]) == 0 || seen[id] {
			return nil, err
		}
		seen[id] = true
	}
	for _, id := range report.Gone {
		for _, sid := range byGrant[id] {
			// Revoke locally only. Federated logout would also terminate the source device.
			if _, revokeErr := model.RevokeUserSession(userID, sid, "sso_grant_gone"); revokeErr != nil {
				return nil, revokeErr
			}
		}
	}
	return createLoginSession(userID, 0, model.SiteSSOProvider, ip, userAgent, assertion)
}
