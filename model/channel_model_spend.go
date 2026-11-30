package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrChannelModelSpendLimit = errors.New("channel model spending limit reached; retry after the next reset")

// ChannelModelSpend lives in the primary database independently of consume logs,
// log retention, batching, Redis, and individual gateway processes.
type ChannelModelSpend struct {
	ID          string `gorm:"type:varchar(64);primaryKey"`
	ChannelID   int    `gorm:"index"`
	WindowStart int64  `gorm:"bigint"`
	UsedQuota   int64  `gorm:"bigint"`
}

type ChannelModelSpendEvent struct {
	Model string
	Time  int64 // Request admission time in Unix seconds; task adjustments retain the original window.
}

func ValidateChannelModelSpendLimits(limits []dto.ChannelModelSpendLimit) error {
	if len(limits) > 0 && (common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0)) {
		return errors.New("invalid quota conversion rate for model spending limits")
	}
	if len(limits) > 100 {
		return errors.New("at most 100 model spending limits are allowed")
	}
	seen := make(map[string]bool, len(limits))
	for _, limit := range limits {
		if limit.Model == "" || strings.TrimSpace(limit.Model) != limit.Model || len(limit.Model) > 255 || seen[limit.Model] {
			return errors.New("spending limit models must be non-empty, unique, and at most 255 bytes")
		}
		seen[limit.Model] = true
		if math.IsNaN(limit.LimitUSD) || math.IsInf(limit.LimitUSD, 0) || limit.LimitUSD <= 0 || limit.LimitUSD > float64(common.MaxWalletQuota)/common.QuotaPerUnit {
			return errors.New("model spending limit must be a positive USD amount within the supported quota range")
		}
		if limit.ResetHours < 1 || limit.ResetHours > 87600 {
			return errors.New("model spending reset period must be between 1 and 87600 whole hours")
		}
		if limit.StartTime <= 0 || limit.StartTime > 253402300799 {
			return errors.New("model spending start time must be a valid positive Unix timestamp")
		}
	}
	return nil
}

func channelModelSpendWindow(channelID int, limit dto.ChannelModelSpendLimit, at int64) ChannelModelSpend {
	period := limit.ResetHours * 3600
	start := limit.StartTime + (at-limit.StartTime)/period*period
	identity := fmt.Sprintf("%d:%s:%d:%d", channelID, limit.Model, limit.StartTime, limit.ResetHours)
	return ChannelModelSpend{ID: fmt.Sprintf("%x", sha256.Sum256([]byte(identity))), ChannelID: channelID, WindowStart: start}
}

func CheckChannelModelSpend(channel *Channel, modelName string, at int64) error {
	limits := channel.GetSetting().ModelSpendLimits
	if err := ValidateChannelModelSpendLimits(limits); err != nil {
		return err // Invalid saved settings must not bypass enforcement.
	}
	for _, limit := range limits {
		if !limit.Enabled || limit.Model != modelName || at < limit.StartTime {
			continue
		}
		window := channelModelSpendWindow(channel.Id, limit, at)
		var saved ChannelModelSpend
		result := DB.Where("id = ?", window.ID).Limit(1).Find(&saved)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 || saved.WindowStart != window.WindowStart {
			return nil
		}
		// Compare exactly; limits smaller than one quota unit are still effective.
		threshold := decimal.NewFromFloat(limit.LimitUSD).Mul(decimal.NewFromFloat(common.QuotaPerUnit))
		if decimal.NewFromInt(saved.UsedQuota).GreaterThanOrEqual(threshold) {
			return ErrChannelModelSpendLimit
		}
	}
	return nil
}

// RecordChannelModelSpend uses one atomic upsert, including on first use by
// concurrent processes. Disabled rules retain their totals for later re-enabling.
func RecordChannelModelSpend(channelID int, modelName string, quota int, at int64) error {
	if quota == 0 || modelName == "" {
		return nil
	}
	channel, err := CacheGetChannel(channelID)
	if err != nil {
		return err
	}
	limits := channel.GetSetting().ModelSpendLimits
	if err := ValidateChannelModelSpendLimits(limits); err != nil {
		return err
	}
	for _, limit := range limits {
		if limit.Model != modelName || at < limit.StartTime {
			continue
		}
		window := channelModelSpendWindow(channelID, limit, at)
		return recordChannelSpendWindow(DB, window, quota)
	}
	return nil
}

func recordChannelSpendWindow(db *gorm.DB, window ChannelModelSpend, quota int) error {
	window.UsedQuota = min(math.MaxInt64/2, max(0, int64(quota)))
	// Bound accumulation without overflowing in either direction. Individual
	// request charges are already bounded by common quota conversion helpers.
	delta := int64(quota)
	const ceiling = int64(math.MaxInt64 / 2)
	column := clause.Column{Table: clause.CurrentTable, Name: "used_quota"}
	periodColumn := clause.Column{Table: clause.CurrentTable, Name: "window_start"}
	update := gorm.Expr("CASE WHEN ? < ? THEN ? WHEN ? > ? THEN ? WHEN ? > ? THEN ? WHEN ? + ? < 0 THEN 0 ELSE ? + ? END",
		periodColumn, window.WindowStart, window.UsedQuota, periodColumn, window.WindowStart, column,
		column, ceiling-max(delta, 0), ceiling, column, delta, column, delta)
	// Keep one row per rule. Late settlements/refunds from an expired period
	// never overwrite or credit the current period, even across processes.
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"used_quota":   update,
			"window_start": gorm.Expr("CASE WHEN ? < ? THEN ? ELSE ? END", periodColumn, window.WindowStart, window.WindowStart, periodColumn),
		}),
	}).Create(&window).Error
}
