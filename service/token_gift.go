package service

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"net/http"
	"slices"
)

const GiftModelRechargeMessage = "赠金不允许使用该模型，请先充值"
const giftRouteContextKey = "token_gift_route_group"

// ValidateTokenGiftBinding uses the effective user-specific ratios, including
// every currently selectable Auto candidate, and current enabled abilities.
func ValidateTokenGiftBinding(userGroup string, token *model.Token) error {
	if token.GiftGroup == "" {
		return nil
	}
	if !IsUserSelectableGroup(userGroup, token.GiftGroup) {
		return common.NewMessage("Gift group is unavailable or unauthorized")
	}
	groups := []string{token.Group}
	if token.Group == "" {
		groups = []string{userGroup}
	}
	if token.Group == "auto" {
		configured, err := token.GetAutoGroups()
		if err != nil {
			return err
		}
		if len(configured) > 0 {
			groups = FilterUserTokenAutoGroups(userGroup, configured)
		} else {
			groups = GetUserAutoGroup(userGroup)
		}
	}
	if len(groups) == 0 {
		return common.NewMessage("No normal group is available for this gift binding")
	}
	for _, group := range groups {
		if !IsUserSelectableGroup(userGroup, group) {
			return common.NewMessage("Normal group is unavailable or unauthorized")
		}
		if GetUserGroupRatio(userGroup, group) != GetUserGroupRatio(userGroup, token.GiftGroup) {
			return common.NewMessage("Gift group and normal group must have the same effective multiplier")
		}
	}
	groupModels, err := model.GetEnabledModelsByGroups(append(slices.Clone(groups), token.GiftGroup))
	if err != nil {
		return err
	}
	var normalModels []string
	for _, group := range groups {
		normalModels = append(normalModels, groupModels[group]...)
	}
	for _, name := range groupModels[token.GiftGroup] {
		if !slices.Contains(normalModels, name) {
			return common.NewMessage("Gift group models must be a subset of normal group models")
		}
	}
	return nil
}

// PrepareTokenGiftRoute runs after ordinary token/IP/model authorization and
// freezes the serving group for all retries of this request.
func PrepareTokenGiftRoute(c *gin.Context, modelName string) *types.NewAPIError {
	if c.GetString(giftRouteContextKey) != "" || c.GetInt("token_id") <= 0 || c.GetString("token_gift_group") == "" || modelName == "" {
		return nil
	}
	token, err := model.GetTokenById(c.GetInt("token_id"))
	if err != nil {
		return types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
	}
	if token.GiftGroup == "" || token.GiftQuota <= 0 {
		return nil
	}
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	fail := func(err error) *types.NewAPIError {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	if err := ValidateTokenGiftBinding(userGroup, token); err != nil {
		return fail(err)
	}
	normalGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	normalGroups := []string{normalGroup}
	if normalGroup == "auto" {
		normalGroups = GetRequestAutoGroups(c, userGroup, modelName)
	}
	groupModels, err := model.GetEnabledModelsByGroups(append(slices.Clone(normalGroups), token.GiftGroup))
	if err != nil {
		return types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
	}
	var normalModels []string
	for _, group := range normalGroups {
		normalModels = append(normalModels, groupModels[group]...)
	}
	if !slices.Contains(normalModels, modelName) {
		return nil
	}
	if slices.Contains(groupModels[token.GiftGroup], modelName) {
		c.Set(giftRouteContextKey, token.GiftGroup)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, token.GiftGroup)
		common.SetContextKey(c, constant.ContextKeyAutoGroup, token.GiftGroup)
		return nil
	}
	// Preserve the exact model-specific error when neither wallet nor permitted
	// subscription can fund the normal part. The token's own cap still applies.
	normalAvailable := token.UnlimitedQuota || token.RemainQuota > 0
	if normalAvailable {
		user, dbErr := model.GetUserById(token.UserId, false)
		if dbErr != nil {
			return types.NewError(dbErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		pref := common.NormalizeBillingPreference(user.GetSetting().BillingPreference)
		wallet, dbErr := model.GetUserQuota(token.UserId, false)
		if dbErr != nil {
			return types.NewError(dbErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		normalAvailable = pref != "subscription_only" && wallet > 0
		if pref != "wallet_only" {
			var subscriptions []model.UserSubscription
			if dbErr := model.DB.Where("user_id = ? AND status = ? AND end_time > ?", token.UserId, "active", common.GetTimestamp()).Find(&subscriptions).Error; dbErr != nil {
				return types.NewError(dbErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
			}
			subAvailable := false
			allowWallet := len(subscriptions) == 0
			for _, sub := range subscriptions {
				allowWallet = allowWallet || sub.AllowWalletOverflow
			}
			for _, sub := range subscriptions {
				if sub.AmountTotal <= 0 || sub.AmountUsed < sub.AmountTotal {
					subAvailable = true
					break
				}
			}
			if pref == "subscription_only" {
				normalAvailable = subAvailable
			} else if pref == "subscription_first" {
				normalAvailable = subAvailable || allowWallet && wallet > 0
			} else {
				normalAvailable = normalAvailable || subAvailable
			}
		}
	}
	if !normalAvailable {
		return fail(errors.New(GiftModelRechargeMessage))
	}
	return nil
}
