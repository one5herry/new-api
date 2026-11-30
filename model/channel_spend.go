package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const ChannelStatusReasonSpendLimit = "Channel spending limit reached"

// ChannelSpendUsage is computed for management responses, never persisted on Channel.
type ChannelSpendUsage struct {
	Enabled     bool    `json:"enabled"`
	Active      bool    `json:"active"`
	Limited     bool    `json:"limited"`
	UsedUSD     float64 `json:"used_usd"`
	LimitUSD    float64 `json:"limit_usd"`
	WindowStart int64   `json:"window_start"`
	ResetAt     int64   `json:"reset_at"`
}

type ChannelModelSpendUsage struct {
	Model      string `json:"model"`
	StartTime  int64  `json:"start_time"`
	ResetHours int64  `json:"reset_hours"`
	ChannelSpendUsage
}

func ValidateChannelSpendLimit(limit *dto.ChannelSpendLimit) error {
	if limit == nil {
		return nil
	}
	return ValidateChannelModelSpendLimits([]dto.ChannelModelSpendLimit{{
		Model: "channel", Enabled: limit.Enabled, LimitUSD: limit.LimitUSD,
		ResetHours: limit.ResetHours, StartTime: limit.StartTime,
	}})
}

func channelSpendWindow(channelID int, limit *dto.ChannelSpendLimit, at int64) ChannelModelSpend {
	// The empty model is reserved for channel totals; model rules cannot use it.
	return channelModelSpendWindow(channelID, dto.ChannelModelSpendLimit{
		StartTime: limit.StartTime, ResetHours: limit.ResetHours,
	}, max(at, limit.StartTime))
}

// AttachChannelSpendUsage batches channel and model counters for a management page.
func AttachChannelSpendUsage(channels []*Channel, at int64) error {
	ids := make([]string, 0, len(channels))
	type spendTarget struct {
		window ChannelModelSpend
		usage  *ChannelSpendUsage
		model  bool
	}
	var targets []spendTarget
	for _, channel := range channels {
		channel.SpendUsage = nil
		settings := channel.GetSetting()
		if err := ValidateChannelSpendLimit(settings.SpendLimit); err != nil {
			return err
		}
		if err := ValidateChannelModelSpendLimits(settings.ModelSpendLimits); err != nil {
			return err
		}
		if limit := settings.SpendLimit; limit != nil {
			window := channelSpendWindow(channel.Id, limit, at)
			channel.SpendUsage = &ChannelSpendUsage{
				Enabled: limit.Enabled, Active: at >= limit.StartTime,
				Limited:  channel.Status == common.ChannelStatusSpendLimited,
				LimitUSD: limit.LimitUSD, WindowStart: window.WindowStart,
				ResetAt: window.WindowStart + limit.ResetHours*3600,
			}
			targets = append(targets, spendTarget{window: window, usage: channel.SpendUsage})
			ids = append(ids, window.ID)
		}
		channel.ModelSpendUsage = make([]ChannelModelSpendUsage, len(settings.ModelSpendLimits))
		for i, limit := range settings.ModelSpendLimits {
			window := channelModelSpendWindow(channel.Id, limit, max(at, limit.StartTime))
			channel.ModelSpendUsage[i] = ChannelModelSpendUsage{
				Model: limit.Model, StartTime: limit.StartTime, ResetHours: limit.ResetHours,
				ChannelSpendUsage: ChannelSpendUsage{
					Enabled: limit.Enabled, Active: at >= limit.StartTime,
					LimitUSD: limit.LimitUSD, WindowStart: window.WindowStart,
					ResetAt: window.WindowStart + limit.ResetHours*3600,
				},
			}
			targets = append(targets, spendTarget{window: window, usage: &channel.ModelSpendUsage[i].ChannelSpendUsage, model: true})
			ids = append(ids, window.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	byID := make(map[string]ChannelModelSpend, len(ids))
	// Model rules multiply the number of counters on a page; keep IN queries
	// below parameter limits on all supported database engines.
	for offset := 0; offset < len(ids); offset += 500 {
		var counters []ChannelModelSpend
		if err := DB.Where("id IN ?", ids[offset:min(offset+500, len(ids))]).Find(&counters).Error; err != nil {
			return err
		}
		for _, counter := range counters {
			byID[counter.ID] = counter
		}
	}
	for _, target := range targets {
		if !target.usage.Active {
			continue
		}
		if counter, ok := byID[target.window.ID]; ok && counter.WindowStart == target.window.WindowStart {
			target.usage.UsedUSD = float64(counter.UsedQuota) / common.QuotaPerUnit
			if target.model {
				threshold := decimal.NewFromFloat(target.usage.LimitUSD).Mul(decimal.NewFromFloat(common.QuotaPerUnit))
				target.usage.Limited = target.usage.Enabled && decimal.NewFromInt(counter.UsedQuota).GreaterThanOrEqual(threshold)
			}
		}
	}
	return nil
}

// RecordChannelSpend counts every settled channel charge, including task adjustments.
// Admission timestamps keep late settlements and refunds in their original period.
func RecordChannelSpend(channelID, quota int, at int64) error {
	if quota == 0 {
		return nil
	}
	channel, err := CacheGetChannel(channelID)
	if err != nil || channel.GetSetting().SpendLimit == nil {
		return err
	}
	_, err = reconcileChannelSpend(channelID, quota, at, common.GetTimestamp())
	return err
}

// ReconcileChannelSpend also runs without traffic, so a disabled channel becomes
// selectable again after reset. Transactions serialize status changes with charges.
func ReconcileChannelSpend(channelID int, now int64) (bool, error) {
	return reconcileChannelSpend(channelID, 0, now, now)
}

func reconcileChannelSpend(channelID, quota int, at, now int64) (bool, error) {
	changed, limited := false, false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var channel Channel
		if err := lockForUpdate(tx).First(&channel, channelID).Error; err != nil {
			return err
		}
		limit := channel.GetSetting().SpendLimit
		if err := ValidateChannelSpendLimit(limit); err != nil {
			return err
		}
		nextStatus := channel.Status
		info := channel.GetOtherInfo()
		if limit != nil {
			if quota != 0 && at >= limit.StartTime {
				if err := recordChannelSpendWindow(tx, channelSpendWindow(channelID, limit, at), quota); err != nil {
					return err
				}
			}
			window := channelSpendWindow(channelID, limit, now)
			var counter ChannelModelSpend
			if err := tx.Where("id = ?", window.ID).Limit(1).Find(&counter).Error; err != nil {
				return err
			}
			active := limit.Enabled && now >= limit.StartTime
			threshold := decimal.NewFromFloat(limit.LimitUSD).Mul(decimal.NewFromFloat(common.QuotaPerUnit))
			exhausted := active && counter.WindowStart == window.WindowStart && decimal.NewFromInt(counter.UsedQuota).GreaterThanOrEqual(threshold)
			// Once exhausted, refunds cannot reopen the same window. A new window,
			// changed schedule, or disabling the rule releases only our own suspension.
			sameSuspension := info["spend_limit_id"] == window.ID && info["spend_limit_window"] == float64(window.WindowStart)
			limited = exhausted || (channel.Status == common.ChannelStatusSpendLimited && active && sameSuspension)
			if limited && channel.Status == common.ChannelStatusEnabled {
				nextStatus = common.ChannelStatusSpendLimited
				info["status_reason"] = ChannelStatusReasonSpendLimit
				info["spend_limit_id"] = window.ID
				info["spend_limit_window"] = window.WindowStart
			}
		}
		if channel.Status == common.ChannelStatusSpendLimited && !limited {
			nextStatus = common.ChannelStatusEnabled
			// Budget recovery must never revive exhausted multi-key credentials.
			if channel.ChannelInfo.IsMultiKey && !hasEnabledMultiKey(channel.GetKeys(), channel.ChannelInfo.MultiKeyStatusList) {
				nextStatus = common.ChannelStatusAutoDisabled
				info["status_reason"] = ChannelStatusReasonAllKeysDisabled
			} else {
				info["status_reason"] = ""
			}
			delete(info, "spend_limit_id")
			delete(info, "spend_limit_window")
		}
		if nextStatus == channel.Status {
			return nil
		}
		info["status_time"] = now
		channel.SetOtherInfo(info)
		result := tx.Model(&Channel{}).Where("id = ? AND status = ?", channelID, channel.Status).
			Updates(map[string]any{"status": nextStatus, "other_info": channel.OtherInfo})
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		if err := tx.Model(&Ability{}).Where("channel_id = ?", channelID).Update("enabled", nextStatus == common.ChannelStatusEnabled).Error; err != nil {
			return err
		}
		changed = true
		return nil
	})
	if err == nil && changed {
		InitChannelCache()
	}
	return limited, err
}
