package service

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func CheckChannelModelSpendLimit(c *gin.Context, channel *model.Channel, modelName string) *types.NewAPIError {
	// Fetching an already-paid task does not start billable work.
	switch c.GetInt("relay_mode") {
	case relayconstant.RelayModeVideoFetchByID, relayconstant.RelayModeMidjourneyNotify,
		relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition,
		relayconstant.RelayModeMidjourneyTaskImageSeed:
		return nil
	}
	if channel.GetSetting().SpendLimit != nil || channel.Status == common.ChannelStatusSpendLimited {
		limited, err := model.ReconcileChannelSpend(channel.Id, common.GetTimestamp())
		if err != nil {
			logger.LogError(c, common.LogText("failed to check channel spending limit: %s", err.Error()))
			return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgChannelSpendCheckFailed)), "channel_spend_check_failed", http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
		}
		if limited {
			return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgChannelSpendLimit)), "channel_spend_limit_exceeded", http.StatusTooManyRequests, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
	}
	err := model.CheckChannelModelSpend(channel, modelName, common.GetTimestamp())
	if err == nil {
		return nil
	}
	if errors.Is(err, model.ErrChannelModelSpendLimit) {
		return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgChannelModelSpendLimit)), "channel_model_spend_limit_exceeded", http.StatusTooManyRequests, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	logger.LogError(c, common.LogText("failed to check channel model spending limit: %s", err.Error()))
	return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgChannelModelSpendCheckFailed)), "channel_model_spend_check_failed", http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}
