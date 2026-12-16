package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"net/http"
	"strconv"
	"strings"
)

func validateTokenGift(c *gin.Context, token *model.Token) bool {
	if token.GiftQuota != 0 || token.GiftUsedQuota != 0 {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Use the administrator gift adjustment action to change gift credit"))
		return false
	}
	if token.GiftGroup == "" {
		return true
	}
	group, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	if err := service.ValidateTokenGiftBinding(group, token); err != nil {
		common.ApiError(c, err)
		return false
	}
	return true
}

func GetTokenGiftEntries(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	page := common.GetPageQuery(c)
	var entries []model.TokenGiftEntry
	query := model.DB.Model(&model.TokenGiftEntry{}).Where("token_id = ?", token.Id)
	var count int64
	if err := query.Count(&count).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	if err := query.Order("id desc").Limit(page.GetPageSize()).Offset(page.GetStartIdx()).Find(&entries).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	page.SetTotal(int(count))
	page.SetItems(entries)
	common.ApiSuccess(c, page)
}

// AdjustTokenGift is additionally protected by AdminAuth at the route. The
// model enforces actor/target roles even when called without router middleware.
func AdjustTokenGift(c *gin.Context) {
	var input struct {
		TokenID int    `json:"token_id"`
		Delta   int    `json:"delta"`
		Reason  string `json:"reason"`
	}
	if c.GetInt("role") < common.RoleAdminUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"))
		return
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		common.ApiError(c, err)
		return
	}
	err := model.AdjustTokenGiftQuota(input.TokenID, c.GetInt("id"), c.GetInt("role"), input.Delta, strings.TrimSpace(input.Reason))
	model.RecordAuditLog(c, model.AuditLog{UserId: c.GetInt("id"), Username: c.GetString("username"), ActorRole: c.GetInt("role"), Category: model.AuditCategoryOperation, Action: "token.gift_adjust", Content: "API token gift credit adjustment", Success: err == nil, Other: model.AuditOther{Op: &model.AuditOperation{Action: "token.gift_adjust", Params: model.AuditFields{"id": input.TokenID, "delta": input.Delta, "reason": strings.TrimSpace(input.Reason)}}}})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func GetTokenGiftConfig(c *gin.Context) {
	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	groupNames := []string{}
	for name := range service.GetUserUsableGroups(userGroup) {
		if service.IsUserSelectableGroup(userGroup, name) {
			groupNames = append(groupNames, name)
		}
	}
	models, err := model.GetEnabledModelsByGroups(groupNames)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	groups := map[string]any{}
	for name := range service.GetUserUsableGroups(userGroup) {
		if service.IsUserSelectableGroup(userGroup, name) {
			groups[name] = gin.H{"ratio": service.GetUserGroupRatio(userGroup, name), "models": models[name]}
		}
	}
	common.ApiSuccess(c, gin.H{"groups": groups, "user_group": userGroup})
}
