package controller

import (
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// TestAdminRetailWalletIsolation checks the actual wallet figures, old orders and role boundaries for two distinct owners.
func TestAdminRetailWalletIsolation(t *testing.T) {
	t.Setenv("SITE_MODE", "retail")
	actor, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.RetailCharge{}, &model.WalletPayment{}, &model.TopUp{}, &model.Redemption{}, &model.RetailWalletMovement{}))
	now := time.Now().Unix()
	old := now - 90*86400
	for _, owner := range []int{actor.Id, target.Id} {
		suffix := strconv.Itoa(owner)
		require.NoError(t, model.DB.Create(&model.RetailCharge{ID: "held-" + suffix, UserID: owner, Reserved: 32, Status: "reserved", CreatedAt: old, UpdatedAt: old}).Error)
		require.NoError(t, model.DB.Create(&model.RetailCharge{ID: "settled-" + suffix, UserID: owner, Reserved: 8, Actual: 13, Status: "settled", CreatedAt: now, UpdatedAt: now}).Error)
		require.NoError(t, model.DB.Create(&model.TopUp{UserId: owner, TradeNo: "order-" + suffix, Status: "pending", CreateTime: old}).Error)
	}
	params := gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}
	for _, view := range []string{"activity", "pending", "orders"} {
		r := adminUserRequest("GET", "/?days=1&view="+view, "", "", identity, 100, params, GetAdminRetailWalletDetails)
		require.Equal(t, 200, r.Code, r.Body.String())
		require.Contains(t, r.Header().Get("Cache-Control"), "no-store")
		if view == "orders" {
			require.Contains(t, r.Body.String(), "order-"+strconv.Itoa(target.Id))
			require.NotContains(t, r.Body.String(), "order-"+strconv.Itoa(actor.Id))
			require.Contains(t, r.Body.String(), `"total":1`)
			continue
		}
		var v struct{ Data model.RetailWalletHistory }
		require.NoError(t, common.Unmarshal(r.Body.Bytes(), &v))
		require.EqualValues(t, 32, v.Data.Pending)
		require.EqualValues(t, 13, v.Data.Today)
		require.Len(t, v.Data.Events, 1)
		e := v.Data.Events[0]
		if view == "activity" {
			require.Equal(t, "settled-"+strconv.Itoa(target.Id), e.Reference)
			require.EqualValues(t, 13, *e.Actual)
			require.EqualValues(t, 8, *e.Held)
		} else {
			require.Equal(t, "held-"+strconv.Itoa(target.Id), e.Reference)
			require.EqualValues(t, 32, *e.Held)
		}
	}
	pat := identity
	pat.SessionID = "pat:23"
	require.Equal(t, 403, adminUserRequest("GET", "/?view=orders", "", "", pat, 100, params, GetAdminRetailWalletDetails).Code)
	require.NoError(t, model.DB.Model(actor).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.DB.Model(target).Update("role", common.RoleRootUser).Error)
	require.Equal(t, 403, adminUserRequest("GET", "/?view=orders", "", "", identity, 100, params, GetAdminRetailWalletDetails).Code)
	require.Equal(t, 403, adminUserRequest("GET", "/?view=pending", "", "", identity, 1, params, GetAdminRetailWalletDetails).Code)
	t.Setenv("SITE_MODE", "hosting")
	require.Equal(t, 404, adminUserRequest("GET", "/", "", "", identity, 100, params, GetAdminRetailWalletDetails).Code)
}
