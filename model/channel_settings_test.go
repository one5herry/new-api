package model

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	filterdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestChannelValidateSettingsRejectsInvalidHTTPTransport(t *testing.T) {
	tests := []struct {
		name    string
		setting dto.ChannelSettings
		wantErr string
	}{
		{
			name:    "auto with shards is valid",
			setting: dto.ChannelSettings{HTTPProtocol: "auto", HTTP2ConnectionShards: 4},
		},
		{
			name:    "http1 with shards greater than one rejected",
			setting: dto.ChannelSettings{HTTPProtocol: "http1", HTTP2ConnectionShards: 2},
			wantErr: "http2_connection_shards",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := &Channel{}
			channel.SetSetting(tt.setting)
			err := channel.ValidateSettings()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestAdvancedCustomChannelRequiresModelListRouteOnlyWhenUpdateChecksEnabled(t *testing.T) {
	inferenceRoute := dto.AdvancedCustomRoute{
		IncomingPath: "/v1/chat/completions",
		UpstreamPath: "/v1/chat/completions",
		Converter:    "none",
	}

	tests := []struct {
		name          string
		checksEnabled bool
		routes        []dto.AdvancedCustomRoute
		wantErr       string
	}{
		{
			name:   "legacy channel without discovery route remains valid",
			routes: []dto.AdvancedCustomRoute{inferenceRoute},
		},
		{
			name:          "enabled checks require discovery route",
			checksEnabled: true,
			routes:        []dto.AdvancedCustomRoute{inferenceRoute},
			wantErr:       dto.AdvancedCustomModelListPath,
		},
		{
			name:          "enabled checks accept discovery route",
			checksEnabled: true,
			routes: []dto.AdvancedCustomRoute{
				inferenceRoute,
				{
					IncomingPath: dto.AdvancedCustomModelListPath,
					UpstreamPath: dto.AdvancedCustomModelListPath,
					Converter:    "none",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := &Channel{Type: constant.ChannelTypeAdvancedCustom}
			channel.SetOtherSettings(dto.ChannelOtherSettings{
				UpstreamModelUpdateCheckEnabled: tt.checksEnabled,
				AdvancedCustom: &dto.AdvancedCustomConfig{
					Routes: tt.routes,
				},
			})

			err := channel.ValidateSettings()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestInferencePresetSettingsAndDatabaseRoundTrip(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(filepath.Join(t.TempDir(), "presets.db"))
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
			table := db.Table("inference_preset_channels").Session(&gorm.Session{})
			require.NoError(t, table.AutoMigrate(&Channel{}))
			t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable("inference_preset_channels")) })
			var version string
			if dialect == "sqlite" {
				require.NoError(t, db.Raw("select sqlite_version()").Scan(&version).Error)
			} else {
				require.NoError(t, db.Raw("select version()").Scan(&version).Error)
			}
			t.Logf("%s version: %s", dialect, version)
			for _, channelType := range []int{constant.ChannelTypeVLLM, constant.ChannelTypeSGLang} {
				t.Run(fmt.Sprint(channelType), func(t *testing.T) {
					channel := &Channel{Type: channelType, Key: "EMPTY", Name: "inference", Status: common.ChannelStatusEnabled}
					require.NoError(t, channel.ValidateSettings())
					require.NotNil(t, channel.GetOtherSettings().AdvancedCustom)
					require.NoError(t, table.Create(channel).Error)
					for range 2 {
						var loaded Channel
						require.NoError(t, table.First(&loaded, channel.Id).Error)
						assert.Equal(t, channelType, loaded.Type)
						assert.Empty(t, loaded.OtherSettings)
						defaults := loaded.GetOtherSettings().AdvancedCustom
						require.NotNil(t, defaults)
						assert.True(t, defaults.SupportsPath("/v1/messages"))
						assert.Empty(t, loaded.OtherSettings, "reading defaults must not rewrite saved settings")
						defaults.Routes[0].UpstreamPath = "/changed-locally"
						assert.Equal(t, "/v1/chat/completions", loaded.GetOtherSettings().AdvancedCustom.Routes[0].UpstreamPath)
					}
					settings := dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/chat/completions", UpstreamPath: "/custom/chat", Models: []string{"allowed"}, Auth: &dto.AdvancedCustomRouteAuth{Type: "none"}}}}}
					channel.SetOtherSettings(settings)
					require.NoError(t, channel.ValidateSettings())
					require.NoError(t, table.Save(channel).Error)
					for range 2 {
						var loaded Channel
						require.NoError(t, table.First(&loaded, channel.Id).Error)
						actual := loaded.GetOtherSettings().AdvancedCustom
						require.Equal(t, common.GetAdvancedCustomPreset(channelType), actual, "named channels must ignore editable advanced_custom overrides")
						assert.Equal(t, channel.OtherSettings, loaded.OtherSettings)
						for _, tc := range []struct {
							path, model string
							allowed     bool
						}{
							{"/v1/chat/completions", "allowed", true},
							{"/v1/chat/completions", "other", true},
							{"/v1/messages", "allowed", true},
							{"/v1/images/generations", "allowed", false},
						} {
							ok, _ := ChannelSatisfiesFilters(&loaded, tc.model, []filterdto.ChannelFilter{{Kind: filterdto.FilterRequestPath, RequestPath: tc.path}})
							assert.Equal(t, tc.allowed, ok)
						}
						endpoints := getPricingEndpointTypesForAbility(AbilityWithChannel{ChannelType: channelType, Ability: Ability{Model: "allowed", ChannelId: loaded.Id}}, map[int]*dto.AdvancedCustomConfig{loaded.Id: actual})
						expectedEndpoints := []constant.EndpointType{constant.EndpointTypeOpenAI, constant.EndpointTypeOpenAIResponse, constant.EndpointTypeAnthropic, constant.EndpointTypeEmbeddings}
						if channelType == constant.ChannelTypeSGLang {
							expectedEndpoints = append(expectedEndpoints, constant.EndpointTypeJinaRerank)
						}
						assert.ElementsMatch(t, expectedEndpoints, endpoints)
					}
				})
			}
		})
	}
}

func TestChannelModelSpendValidation(t *testing.T) {
	previousQuota := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuota })
	valid := dto.ChannelModelSpendLimit{Enabled: true, Model: "gpt-4", LimitUSD: 0.01, ResetHours: 2, StartTime: 1700000123}
	for _, tc := range []struct {
		name   string
		change func(*dto.ChannelModelSpendLimit)
	}{
		{"empty model", func(l *dto.ChannelModelSpendLimit) { l.Model = "" }},
		{"whitespace model", func(l *dto.ChannelModelSpendLimit) { l.Model = " gpt-4" }},
		{"zero amount", func(l *dto.ChannelModelSpendLimit) { l.LimitUSD = 0 }},
		{"negative amount", func(l *dto.ChannelModelSpendLimit) { l.LimitUSD = -1 }},
		{"nonfinite amount", func(l *dto.ChannelModelSpendLimit) { l.LimitUSD = math.Inf(1) }},
		{"NaN amount", func(l *dto.ChannelModelSpendLimit) { l.LimitUSD = math.NaN() }},
		{"oversized amount", func(l *dto.ChannelModelSpendLimit) { l.LimitUSD = math.MaxFloat64 }},
		{"zero period", func(l *dto.ChannelModelSpendLimit) { l.ResetHours = 0 }},
		{"overflowing period", func(l *dto.ChannelModelSpendLimit) { l.ResetHours = math.MaxInt64 }},
		{"missing start", func(l *dto.ChannelModelSpendLimit) { l.StartTime = 0 }},
		{"overflowing start", func(l *dto.ChannelModelSpendLimit) { l.StartTime = math.MaxInt64 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limit := valid
			tc.change(&limit)
			require.Error(t, ValidateChannelModelSpendLimits([]dto.ChannelModelSpendLimit{limit}))
		})
	}
	require.NoError(t, ValidateChannelModelSpendLimits(nil))
	require.NoError(t, ValidateChannelModelSpendLimits([]dto.ChannelModelSpendLimit{valid}))
	require.Error(t, ValidateChannelModelSpendLimits([]dto.ChannelModelSpendLimit{valid, valid}))
}

func TestChannelModelSpendDatabase(t *testing.T) {
	previousQuota := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuota })
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(filepath.Join(t.TempDir(), "spend.db"))
			case "mysql":
				if os.Getenv("TEST_MYSQL_DSN") == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(os.Getenv("TEST_MYSQL_DSN"))
			case "postgres":
				if os.Getenv("TEST_POSTGRES_DSN") == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.Open(os.Getenv("TEST_POSTGRES_DSN"))
			}
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "spend_limit_test_"}})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			if dialect == "sqlite" {
				sqlDB.SetMaxOpenConns(1)
			}
			previousDialect := common.MainDatabaseType()
			if dialect == "postgres" {
				common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
			} else {
				common.SetMainDatabaseType(common.DatabaseType(dialect))
			}
			t.Cleanup(func() { common.SetMainDatabaseType(previousDialect) })
			previousDB, previousCache, previousBatch := DB, common.MemoryCacheEnabled, common.BatchUpdateEnabled
			DB, common.MemoryCacheEnabled, common.BatchUpdateEnabled = db, false, false
			t.Cleanup(func() {
				DB, common.MemoryCacheEnabled, common.BatchUpdateEnabled = previousDB, previousCache, previousBatch
				require.NoError(t, db.Migrator().DropTable(&Ability{}, &ChannelModelSpend{}, &Channel{}))
				require.NoError(t, sqlDB.Close())
			})
			var version string
			versionQuery := "select version()"
			if dialect == "sqlite" {
				versionQuery = "select sqlite_version()"
			}
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("%s version: %s", dialect, version)

			// The released v1.0.0-rc.44 Channel schema is unchanged by this feature.
			// Seed a representative existing channel before adding the new table.
			require.NoError(t, db.AutoMigrate(&Channel{}))
			channel := &Channel{Name: "existing", Key: "existing-key", Models: "gpt-4,GPT-4", UsedQuota: 1234}
			require.NoError(t, db.Create(channel).Error)
			for range 2 {
				require.NoError(t, db.AutoMigrate(&ChannelModelSpend{}))
			}
			var loaded Channel
			require.NoError(t, db.First(&loaded, channel.Id).Error)
			assert.Equal(t, channel.UsedQuota, loaded.UsedQuota)
			assert.Equal(t, channel.Key, loaded.Key)

			limit := dto.ChannelModelSpendLimit{Enabled: true, Model: "gpt-4", LimitUSD: 0.01, ResetHours: 2, StartTime: 1700000123}
			channel.SetSetting(dto.ChannelSettings{ModelSpendLimits: []dto.ChannelModelSpendLimit{limit}})
			require.NoError(t, channel.ValidateSettings())
			require.NoError(t, db.Save(channel).Error)
			require.NoError(t, db.First(&loaded, channel.Id).Error)
			assert.Equal(t, limit, loaded.GetSetting().ModelSpendLimits[0])
			start := limit.StartTime
			require.NoError(t, RecordChannelModelSpend(channel.Id, limit.Model, 5000, start-1))
			require.NoError(t, CheckChannelModelSpend(channel, limit.Model, start))
			// Exact equality exhausts the limit; other models are isolated.
			UpdateChannelUsedQuota(channel.Id, 5000, ChannelModelSpendEvent{Model: limit.Model, Time: start})
			require.ErrorIs(t, CheckChannelModelSpend(channel, limit.Model, start+7199), ErrChannelModelSpendLimit)
			require.NoError(t, CheckChannelModelSpend(channel, "GPT-4", start))
			require.NoError(t, CheckChannelModelSpend(channel, limit.Model, start-1))
			require.NoError(t, CheckChannelModelSpend(channel, limit.Model, start+7200))
			other := &Channel{Name: "other", Key: "other-key", Setting: channel.Setting}
			require.NoError(t, db.Create(other).Error)
			require.NoError(t, CheckChannelModelSpend(other, limit.Model, start))
			require.NoError(t, AttachChannelSpendUsage([]*Channel{channel, other}, start))
			assert.Nil(t, channel.SpendUsage, "model-only channels do not need a total budget")
			require.Len(t, channel.ModelSpendUsage, 1)
			assert.Equal(t, limit.Model, channel.ModelSpendUsage[0].Model)
			assert.Equal(t, 0.01, channel.ModelSpendUsage[0].UsedUSD)
			assert.True(t, channel.ModelSpendUsage[0].Limited)
			assert.Equal(t, start+7200, channel.ModelSpendUsage[0].ResetAt)
			assert.Zero(t, other.ModelSpendUsage[0].UsedUSD)
			// A model scheduled for later has its own zero-valued progress.
			view := &Channel{Id: channel.Id}
			future := limit
			future.Model, future.StartTime = "GPT-4", start+100
			view.SetSetting(dto.ChannelSettings{ModelSpendLimits: []dto.ChannelModelSpendLimit{limit, future}})
			require.NoError(t, AttachChannelSpendUsage([]*Channel{view}, start))
			require.Len(t, view.ModelSpendUsage, 2)
			assert.Equal(t, 0.01, view.ModelSpendUsage[0].UsedUSD)
			assert.False(t, view.ModelSpendUsage[1].Active)
			assert.Zero(t, view.ModelSpendUsage[1].UsedUSD)
			require.NoError(t, AttachChannelSpendUsage([]*Channel{channel}, start+7200))
			assert.Zero(t, channel.ModelSpendUsage[0].UsedUSD)
			assert.False(t, channel.ModelSpendUsage[0].Limited)
			// Restart/migration cannot clear the durable counter or its unique key.
			for range 2 {
				require.NoError(t, db.AutoMigrate(&ChannelModelSpend{}))
			}
			require.ErrorIs(t, CheckChannelModelSpend(channel, limit.Model, start), ErrChannelModelSpendLimit)
			// Old task refunds must not credit the new period.
			require.NoError(t, RecordChannelModelSpend(channel.Id, limit.Model, 5000, start+7200))
			require.NoError(t, RecordChannelModelSpend(channel.Id, limit.Model, -5000, start))
			require.NoError(t, CheckChannelModelSpend(channel, limit.Model, start))
			require.ErrorIs(t, CheckChannelModelSpend(channel, limit.Model, start+7200), ErrChannelModelSpendLimit)
			// Disabling and raising the limit take effect without destroying usage.
			limit.Enabled = false
			channel.SetSetting(dto.ChannelSettings{ModelSpendLimits: []dto.ChannelModelSpendLimit{limit}})
			require.NoError(t, CheckChannelModelSpend(channel, limit.Model, start+7200))
			require.NoError(t, AttachChannelSpendUsage([]*Channel{channel}, start+7200))
			assert.Equal(t, 0.01, channel.ModelSpendUsage[0].UsedUSD)
			assert.False(t, channel.ModelSpendUsage[0].Limited)
			limit.Enabled, limit.LimitUSD = true, 0.02
			channel.SetSetting(dto.ChannelSettings{ModelSpendLimits: []dto.ChannelModelSpendLimit{limit}})
			require.NoError(t, CheckChannelModelSpend(channel, limit.Model, start+7200))
			// Concurrent first writes must add, rather than overwrite, each charge.
			var wg sync.WaitGroup
			errors := make(chan error, 8)
			for range 8 {
				wg.Go(func() { errors <- RecordChannelModelSpend(other.Id, limit.Model, 1000, start) })
			}
			wg.Wait()
			close(errors)
			for err := range errors {
				require.NoError(t, err)
			}
			window := channelModelSpendWindow(other.Id, other.GetSetting().ModelSpendLimits[0], start)
			require.NoError(t, db.First(&window, "id = ?", window.ID).Error)
			assert.EqualValues(t, 8000, window.UsedQuota)
			require.NoError(t, RecordChannelModelSpend(other.Id, limit.Model, -9000, start))
			require.NoError(t, db.First(&window, "id = ?", window.ID).Error)
			assert.Zero(t, window.UsedQuota)
			// Whole-channel limits share durable window storage and aggregate all models.
			require.NoError(t, db.AutoMigrate(&Ability{}))
			total := &Channel{Name: "total-budget", Key: "one\ntwo", Status: common.ChannelStatusEnabled}
			budget := &dto.ChannelSpendLimit{Enabled: true, LimitUSD: 0.01, ResetHours: 2, StartTime: start}
			total.SetSetting(dto.ChannelSettings{SpendLimit: budget})
			require.NoError(t, total.ValidateSettings())
			require.NoError(t, db.Create(total).Error)
			require.NoError(t, db.Create(&Ability{ChannelId: total.Id, Group: "default", Model: "gpt-4", Enabled: true}).Error)
			limited, err := reconcileChannelSpend(total.Id, 10000, start-1, start-1)
			require.NoError(t, err)
			assert.False(t, limited, "charges before the start are excluded")
			limited, err = reconcileChannelSpend(total.Id, 3000, start, start)
			require.NoError(t, err)
			assert.False(t, limited)
			limited, err = reconcileChannelSpend(total.Id, 2500, start, start)
			require.NoError(t, err)
			assert.True(t, limited, "the final request may exceed the limit")
			require.NoError(t, db.First(total, total.Id).Error)
			assert.Equal(t, common.ChannelStatusSpendLimited, total.Status)
			var ability Ability
			require.NoError(t, db.Where("channel_id = ?", total.Id).First(&ability).Error)
			assert.False(t, ability.Enabled, "limited channels must be removed from routing")
			require.NoError(t, AttachChannelSpendUsage([]*Channel{total}, start))
			assert.InDelta(t, 0.011, total.SpendUsage.UsedUSD, 0.0000001)
			assert.Equal(t, start+7200, total.SpendUsage.ResetAt)
			assert.True(t, total.SpendUsage.Limited)
			// A refund preserves this suspension, while a reset restores routing.
			limited, err = reconcileChannelSpend(total.Id, -5500, start, start+7199)
			require.NoError(t, err)
			assert.True(t, limited)
			limited, err = ReconcileChannelSpend(total.Id, start+7200)
			require.NoError(t, err)
			assert.False(t, limited)
			require.NoError(t, db.First(total, total.Id).Error)
			assert.Equal(t, common.ChannelStatusEnabled, total.Status)
			require.NoError(t, db.Where("channel_id = ?", total.Id).First(&ability).Error)
			assert.True(t, ability.Enabled)
			// Late settlements and old refunds cannot consume or credit the new window.
			_, err = reconcileChannelSpend(total.Id, 5000, start, start+7200)
			require.NoError(t, err)
			limited, err = reconcileChannelSpend(total.Id, 5000, start+7200, start+7200)
			require.NoError(t, err)
			assert.True(t, limited)
			_, err = reconcileChannelSpend(total.Id, -5000, start, start+7200)
			require.NoError(t, err)
			require.NoError(t, AttachChannelSpendUsage([]*Channel{total}, start+7200))
			assert.Equal(t, 0.01, total.SpendUsage.UsedUSD)
			// Manual and fault disabling must survive the budget reset.
			for _, status := range []int{common.ChannelStatusManuallyDisabled, common.ChannelStatusAutoDisabled} {
				require.NoError(t, db.Model(total).Update("status", status).Error)
				_, err = ReconcileChannelSpend(total.Id, start+14400)
				require.NoError(t, err)
				require.NoError(t, db.First(total, total.Id).Error)
				assert.Equal(t, status, total.Status)
			}
			// Budget reset leaves failed individual keys untouched.
			total.Status = common.ChannelStatusEnabled
			total.ChannelInfo = ChannelInfo{IsMultiKey: true, MultiKeyStatusList: map[int]int{0: common.ChannelStatusAutoDisabled}}
			require.NoError(t, db.Save(total).Error)
			limited, err = reconcileChannelSpend(total.Id, 5000, start+14400, start+14400)
			require.NoError(t, err)
			assert.True(t, limited)
			_, err = ReconcileChannelSpend(total.Id, start+21600)
			require.NoError(t, err)
			require.NoError(t, db.First(total, total.Id).Error)
			assert.Equal(t, common.ChannelStatusEnabled, total.Status)
			assert.Equal(t, common.ChannelStatusAutoDisabled, total.ChannelInfo.MultiKeyStatusList[0])
			// No available key means that budget recovery retains fault suspension.
			total.ChannelInfo.MultiKeyStatusList[1] = common.ChannelStatusAutoDisabled
			require.NoError(t, db.Save(total).Error)
			_, err = reconcileChannelSpend(total.Id, 5000, start+21600, start+21600)
			require.NoError(t, err)
			_, err = ReconcileChannelSpend(total.Id, start+28800)
			require.NoError(t, err)
			require.NoError(t, db.First(total, total.Id).Error)
			assert.Equal(t, common.ChannelStatusAutoDisabled, total.Status)
			// Concurrent charges without model metadata still contribute to the total.
			budget.StartTime = common.GetTimestamp() - 10
			total.Status, total.ChannelInfo = common.ChannelStatusEnabled, ChannelInfo{}
			total.SetSetting(dto.ChannelSettings{SpendLimit: budget})
			require.NoError(t, db.Save(total).Error)
			chargeErrors := make(chan error, 8)
			for range 8 {
				wg.Go(func() { chargeErrors <- RecordChannelSpend(total.Id, 1000, budget.StartTime) })
			}
			wg.Wait()
			close(chargeErrors)
			for err := range chargeErrors {
				require.NoError(t, err)
			}
			require.NoError(t, db.First(total, total.Id).Error)
			require.NoError(t, AttachChannelSpendUsage([]*Channel{total}, common.GetTimestamp()))
			assert.Equal(t, 0.016, total.SpendUsage.UsedUSD)
			assert.Equal(t, common.ChannelStatusSpendLimited, total.Status)
			// Total and per-model budgets coexist, matching the original model name.
			total.SetSetting(dto.ChannelSettings{SpendLimit: budget, ModelSpendLimits: []dto.ChannelModelSpendLimit{{
				Enabled: true, Model: "client-model-a", LimitUSD: 0.002, ResetHours: 2, StartTime: budget.StartTime,
			}}})
			require.NoError(t, db.Save(total).Error)
			for _, modelName := range []string{"client-model-a", "client-model-b"} {
				UpdateChannelUsedQuota(total.Id, 1000, ChannelModelSpendEvent{Model: modelName, Time: budget.StartTime})
			}
			require.ErrorIs(t, CheckChannelModelSpend(total, "client-model-a", budget.StartTime), ErrChannelModelSpendLimit)
			require.NoError(t, AttachChannelSpendUsage([]*Channel{total}, budget.StartTime))
			assert.Equal(t, 0.02, total.SpendUsage.UsedUSD)
			budget.Enabled = false
			total.SetSetting(dto.ChannelSettings{SpendLimit: budget})
			require.NoError(t, db.Save(total).Error)
			_, err = ReconcileChannelSpend(total.Id, common.GetTimestamp())
			require.NoError(t, err)
			require.NoError(t, db.First(total, total.Id).Error)
			assert.Equal(t, common.ChannelStatusEnabled, total.Status)

			// A fresh database also creates the independent table idempotently.
			require.NoError(t, db.Migrator().DropTable(&Ability{}, &ChannelModelSpend{}, &Channel{}))
			for range 2 {
				require.NoError(t, db.AutoMigrate(&Channel{}, &ChannelModelSpend{}))
			}
		})
	}
}
