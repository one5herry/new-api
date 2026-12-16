package service

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func NewBillingSession(c *gin.Context, info *relaycommon.RelayInfo, quota int) (*BillingSession, *types.NewAPIError) {
	if c.GetString(giftRouteContextKey) == "" || info == nil || info.IsPlayground {
		return newNormalBillingSession(c, info, quota)
	}
	normalInfo := *info
	normalInfo.ForcePreConsume = true
	normalInfo.Billing = nil
	s := &BillingSession{relayInfo: info, normalInfo: &normalInfo, giftID: common.GetUUID(), context: c}
	info.GiftChargeID = s.giftID
	if err := s.reserveGift(quota); err != nil {
		s.refundGift(c)
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	return s, nil
}

func (s *BillingSession) syncGiftInfo() {
	info := s.relayInfo
	// The historical gift debit can exceed actual usage after a generation
	// change. Relay/log fields describe final usage, not the expired reservation.
	info.GiftQuota = min(s.preConsumedQuota, s.giftReserved)
	info.NormalQuota = max(0, s.preConsumedQuota-s.giftReserved)
	info.FinalPreConsumedQuota = s.preConsumedQuota
	if s.normal != nil {
		info.BillingSource = s.normalInfo.BillingSource
		info.SubscriptionId = s.normalInfo.SubscriptionId
		info.SubscriptionPreConsumed = s.normalInfo.SubscriptionPreConsumed
		info.SubscriptionPostDelta = s.normalInfo.SubscriptionPostDelta
		info.SubscriptionAmountTotal = s.normalInfo.SubscriptionAmountTotal
		info.SubscriptionAmountUsedAfterPreConsume = s.normalInfo.SubscriptionAmountUsedAfterPreConsume
		info.SubscriptionPlanId = s.normalInfo.SubscriptionPlanId
		info.SubscriptionPlanTitle = s.normalInfo.SubscriptionPlanTitle
	} else {
		info.BillingSource = BillingSourceWallet
	}
}

func (s *BillingSession) reserveGift(target int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if target < 0 {
		return errors.New("negative gift reservation")
	}
	if s.settled || s.refunded || target <= s.preConsumedQuota && s.preConsumedQuota > 0 {
		return nil
	}
	return s.reserveGiftLocked(target)
}

func (s *BillingSession) reserveGiftLocked(target int) error {
	charge, err := model.ReserveTokenGift(s.giftID, s.relayInfo.TokenId, target)
	if err != nil {
		return err
	}
	normal := max(0, target-charge.GiftQuota)
	if normal > 0 {
		if s.normal == nil {
			var apiErr *types.NewAPIError
			s.normal, apiErr = newNormalBillingSession(s.context, s.normalInfo, normal)
			if apiErr != nil {
				_, rollbackErr := model.ReserveTokenGift(s.giftID, s.relayInfo.TokenId, s.giftReserved)
				if rollbackErr != nil {
					common.SysError("gift reserve rollback failed: " + rollbackErr.Error())
				}
				return apiErr
			}
		} else if err := s.normal.Reserve(normal); err != nil {
			_, rollbackErr := model.ReserveTokenGift(s.giftID, s.relayInfo.TokenId, s.giftReserved)
			if rollbackErr != nil {
				common.SysError("gift reserve rollback failed: " + rollbackErr.Error())
			}
			return err
		}
	}
	if s.normal != nil {
		s.normal.strictReserve = true
	}
	s.giftReserved = charge.GiftQuota
	s.preConsumedQuota = target
	s.syncGiftInfo()
	return nil
}

func (s *BillingSession) settleGift(actual int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if actual < 0 {
		return errors.New("negative gift settlement")
	}
	if s.settled {
		return nil
	}
	if s.refunded {
		return errors.New("gift session already refunded")
	}
	if !s.fundingSettled {
		if err := s.reserveGiftLocked(actual); err != nil {
			return err
		}
	}
	normal := max(0, actual-s.giftReserved)
	if !s.fundingSettled {
		if s.normal != nil {
			if err := s.normal.Settle(normal); err != nil {
				if s.normal.settled {
					s.fundingSettled = true
				}
				return err
			}
		}
		s.fundingSettled = true
	}
	if err := model.CloseTokenGift(s.giftID, normal, false); err != nil {
		return err
	}
	s.settled = true
	s.syncGiftInfo()
	return nil
}

func (s *BillingSession) refundGift(c *gin.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled || s.refunded || s.fundingSettled {
		return
	}
	if err := model.CloseTokenGift(s.giftID, 0, true); err != nil {
		common.SysError("gift refund failed: " + err.Error())
		return
	}
	if s.normal != nil {
		s.normal.Refund(c)
	}
	s.refunded = true
}
