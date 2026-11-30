package service

import (
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/bytedance/gopkg/util/gopool"
)

var channelSpendResetOnce sync.Once

func StartChannelSpendResetTask() {
	channelSpendResetOnce.Do(func() {
		gopool.Go(func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				var channels []model.Channel
				if err := model.DB.Select("id").Where("status = ?", common.ChannelStatusSpendLimited).Find(&channels).Error; err != nil {
					common.SysError(common.LogText("failed to load spend-limited channels: %v", err))
				} else {
					for _, channel := range channels {
						if _, err := model.ReconcileChannelSpend(channel.Id, common.GetTimestamp()); err != nil {
							common.SysError(common.LogText("failed to reset channel spending limit: channel_id=%d, error=%v", channel.Id, err))
						}
					}
				}
				<-ticker.C
			}
		})
	})
}
