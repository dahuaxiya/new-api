package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/retail_setting"

	"github.com/gin-gonic/gin"
)

// GetGroups lists channel groups and the default procurement group for new retail channels.
func GetGroups(c *gin.Context) {
	groupNames := make([]string, 0)
	for groupName := range ratio_setting.GetGroupRatioCopy() {
		groupNames = append(groupNames, groupName)
	}
	result := gin.H{"success": true, "message": "", "data": groupNames}
	if common.IsRetailSite() {
		if cfg, err := retail_setting.Load(); err == nil && cfg.Enabled {
			result["retail_supply_group"] = cfg.Group
		}
	}
	c.JSON(http.StatusOK, result)
}

// GetUserGroups 返回当前站点可选的调用组，零售站只展示销售分组，不混入采购组。
// @param c 公开目录或个人目录的请求上下文，账号只取自认证中间件。
func GetUserGroups(c *gin.Context) {
	usableGroups := make(map[string]map[string]any)
	userId := c.GetInt("id")
	if common.IsRetailSite() {
		groups, err := model.RetailUserGroups(userId)
		if err != nil {
			common.ApiError(c, common.NewMessage("Unable to load retail pricing"))
			return
		}
		for group, name := range groups {
			// 同组不同模型可能有不同售价，空倍率表示没有统一报价。
			usableGroups[group] = map[string]any{"desc": name, "ratio": ""}
		}
		common.ApiSuccess(c, usableGroups)
		return
	}
	userGroup := ""
	// /api/user/groups is public, so anonymous requests have no user id and use the public groups
	if userId := c.GetInt("id"); userId > 0 {
		userGroup, _ = model.GetUserGroup(userId, false)
	}
	userUsableGroups := service.GetUserUsableGroups(userGroup)
	for groupName, _ := range ratio_setting.GetGroupRatioCopy() {
		// UserUsableGroups contains the groups that the user can use
		if desc, ok := userUsableGroups[groupName]; ok {
			usableGroups[groupName] = map[string]any{
				"ratio": service.GetUserGroupRatio(userGroup, groupName),
				"desc":  desc,
			}
		}
	}
	if _, ok := userUsableGroups["auto"]; ok {
		usableGroups["auto"] = map[string]any{
			"ratio": "auto",
			"desc":  setting.GetUsableGroupDescription("auto"),
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    usableGroups,
	})
}
