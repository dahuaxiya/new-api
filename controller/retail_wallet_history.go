package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// GetRetailWalletHistory returns only the signed-in user's ledger. The client may
// select a time window but cannot nominate the owner or request raw charge snapshots.
func GetRetailWalletHistory(c *gin.Context) {
	if !common.IsRetailSite() {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	readRetailWalletHistory(c, c.GetInt("id"))
}

// adminWalletOperator checks the site and dashboard credential before any financial query. A zero result means the response is already written.
func adminWalletOperator(c *gin.Context) int {
	c.Header("Cache-Control", "private, no-store")
	if !common.IsRetailSite() {
		c.AbortWithStatus(http.StatusNotFound)
		return 0
	}
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok || c.GetBool("use_access_token") || strings.HasPrefix(identity.SessionID, "pat:") || c.GetInt("role") < common.RoleAdminUser {
		c.AbortWithStatus(http.StatusForbidden)
		return 0
	}
	return identity.UserID
}

// GetAdminRechargeOverview lists the authorized accounts and totals, including those with no orders.
func GetAdminRechargeOverview(c *gin.Context) {
	actor := adminWalletOperator(c)
	if actor == 0 {
		return
	}
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	keyword := strings.TrimSpace(c.Query("keyword"))
	if err != nil || page < 1 || page > 1000000 || len(keyword) > 100 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	result, err := model.ReadAdminRechargeOverview(c.Request.Context(), actor, keyword, page)
	if errors.Is(err, model.ErrAdminTokenForbidden) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	common.ApiSuccess(c, result)
}

// GetAdminRechargeStream serves read-only wallet orders across all accounts visible to the signed-in administrator.
func GetAdminRechargeStream(c *gin.Context) {
	actor := adminWalletOperator(c)
	if actor == 0 {
		return
	}
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	user, trade, status := strings.TrimSpace(c.Query("user")), strings.TrimSpace(c.Query("trade")), c.Query("status")
	if err != nil || page < 1 || page > 1000000 || len([]rune(user)) > 100 || len([]rune(trade)) > 100 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	switch status {
	case "", common.TopUpStatusPending, common.TopUpStatusSuccess, common.TopUpStatusExpired, common.TopUpStatusFailed, "paid_review":
	default:
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	result, err := model.ReadAdminRechargeStream(c.Request.Context(), actor, user, trade, status, page)
	if errors.Is(err, model.ErrAdminTokenForbidden) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	common.ApiSuccess(c, result)
}

// GetAdminRetailWalletDetails 仅返回已授权目标用户的余额或充值记录，不允许退回全站查询。
func GetAdminRetailWalletDetails(c *gin.Context) {
	actor := adminWalletOperator(c)
	if actor == 0 {
		return
	}
	target, err := strconv.Atoi(c.Param("id"))
	if err != nil || target < 1 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	// Re-read the operator and the target: a stale browser role must not grant financial access.
	if err := model.AuthorizeAdminWalletRead(actor, target); err != nil {
		if errors.Is(err, model.ErrAdminTokenForbidden) {
			c.AbortWithStatus(http.StatusForbidden)
		} else {
			c.AbortWithStatus(http.StatusInternalServerError)
		}
		return
	}
	if c.Query("view") != "orders" {
		readRetailWalletHistory(c, target)
		return
	}
	page, e1 := strconv.Atoi(c.DefaultQuery("p", "1"))
	size, e2 := strconv.Atoi(c.DefaultQuery("page_size", "10"))
	kw := strings.TrimSpace(c.Query("keyword"))
	if e1 != nil || e2 != nil || page < 1 || page > 100000 || size < 1 || size > 100 || len(kw) > 100 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	readRetailTopUps(c, actor, target, kw, &common.PageInfo{Page: page, PageSize: size})
}

// readRetailTopUps 保持三种充值弹窗的分页响应一致。admin 为零时 owner 必须来自登录身份。
func readRetailTopUps(c *gin.Context, admin, owner int, keyword string, info *common.PageInfo) {
	c.Header("Cache-Control", "private, no-store")
	items, total, err := model.ReadRetailTopUps(c.Request.Context(), admin, owner, keyword, info)
	if errors.Is(err, model.ErrAdminTokenForbidden) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if err != nil {
		// 保留搜索条件的校验提示，数据库错误可能包含原始 SQL，只返回通用文案。
		if message, ok := errors.AsType[*common.Message](err); ok {
			common.ApiError(c, message)
			return
		}
		common.ApiErrorT(c, "Failed to search top-up records")
		return
	}
	info.SetItems(items)
	info.SetTotal(int(total))
	common.ApiSuccess(c, info)
}

// readRetailWalletHistory shares cursor validation and ledger arithmetic. The caller supplies an authorized owner.
func readRetailWalletHistory(c *gin.Context, owner int) {
	days, err := strconv.Atoi(c.DefaultQuery("days", "1"))
	if err != nil || (days != 1 && days != 7 && days != 30) {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	before, e1 := strconv.ParseInt(c.DefaultQuery("before", "0"), 10, 64)
	source, e2 := strconv.Atoi(c.DefaultQuery("source", "0"))
	key := c.Query("key")
	if e1 != nil || e2 != nil || before < 0 || len(key) > 255 || (before > 0 && (source < 1 || source > 5 || key == "")) {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	// 老客户端默认仍读原始流水；视图只改变呈现，不改变账本或所有者。
	view := c.DefaultQuery("view", "events")
	if view != "activity" && view != "pending" && view != "events" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	history, err := model.ReadRetailWalletView(c.Request.Context(), owner, days, time.Now(), before, source, key, view)
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	common.ApiSuccess(c, history)
}
