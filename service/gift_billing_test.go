package service

import (
	"fmt"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestGiftBillingMatrix(t *testing.T) {
	previousRatios := ratio_setting.GroupRatio2JSONString()
	previousUsable := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousRatios))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previousUsable))
	})
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var dialector gorm.Dialector
			switch dialect {
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN unset")
				}
				dialector = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN unset")
				}
				dialector = postgres.Open(dsn)
			default:
				dialector = sqlite.Open(":memory:")
			}
			db, err := gorm.Open(dialector, &gorm.Config{})
			require.NoError(t, err)
			oldDB, oldLogDB := model.DB, model.LOG_DB
			model.DB, model.LOG_DB = db, db
			t.Cleanup(func() { model.DB, model.LOG_DB = oldDB, oldLogDB })
			common.SetDatabaseTypes(common.DatabaseType(dialect), common.DatabaseType(dialect))
			t.Cleanup(func() { common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite) })
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(10)
			if dialect == "sqlite" {
				sqlDB.SetMaxOpenConns(1)
			}
			t.Cleanup(func() { _ = sqlDB.Close() })
			require.NoError(t, db.Migrator().DropTable(&model.SandboxGiftOperation{}, &model.TokenGiftEntry{}, &model.TokenGiftCharge{}, &model.Task{}, &model.Token{}, &model.User{}, &model.UserSubscription{}, &model.Ability{}))
			require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Task{}, &model.UserSubscription{}, &model.Ability{}, &model.TokenGiftCharge{}, &model.TokenGiftEntry{}, &model.SandboxGiftOperation{}))
			// Simulate upgrading the preceding token schema with live rows and its unique key index.
			for _, column := range []string{"gift_group", "gift_quota", "gift_used_quota", "gift_generation"} {
				require.NoError(t, db.Migrator().DropColumn(&model.Token{}, column))
			}
			require.NoError(t, db.Migrator().DropColumn(&model.TokenGiftCharge{}, "gift_generation"))
			require.NoError(t, db.Table("tokens").Create(map[string]any{"user_id": 9, "key": "legacy-key", "name": "legacy"}).Error)
			for range 2 {
				require.NoError(t, db.AutoMigrate(&model.Token{}, &model.TokenGiftCharge{}, &model.TokenGiftEntry{}, &model.SandboxGiftOperation{}))
			}
			var legacy model.Token
			require.NoError(t, db.Where("name = ?", "legacy").First(&legacy).Error)
			assert.Equal(t, 0, legacy.GiftQuota)
			assert.Empty(t, legacy.GiftGroup)
			assert.Error(t, db.Create(&model.Token{Key: "legacy-key"}).Error)
			t.Run("sandbox_adjustment_is_idempotent_and_invalidates_old_refunds", func(t *testing.T) {
				token := model.Token{UserId: 9, Key: common.GetRandomString(32), GiftGroup: "gift", GiftQuota: 100}
				require.NoError(t, db.Create(&token).Error)
				charge, err := model.ReserveTokenGift("sandbox-generation-"+common.GetRandomString(8), token.Id, 80)
				require.NoError(t, err)
				balance, replayed, err := model.SetSandboxTokenGiftQuota("org-generation", "set-one", &token, token.Id, 150, "set", "root quota")
				require.NoError(t, err)
				assert.Equal(t, 150, balance)
				assert.False(t, replayed)
				balance, replayed, err = model.SetSandboxTokenGiftQuota("org-generation", "set-one", &token, token.Id, 150, "set", "root quota")
				require.NoError(t, err)
				assert.Equal(t, 150, balance)
				assert.True(t, replayed)
				_, _, err = model.SetSandboxTokenGiftQuota("org-generation", "set-one", &token, token.Id, 0, "set", "different request")
				assert.ErrorContains(t, err, "different request")
				_, _, err = model.SetSandboxTokenGiftQuota("org-generation", "clear-one", &token, token.Id, 0, "set", "clear")
				require.NoError(t, err)
				require.NoError(t, model.CloseTokenGift(charge.ID, 0, true))
				var stored model.Token
				require.NoError(t, db.First(&stored, token.Id).Error)
				assert.Zero(t, stored.GiftQuota)
				assert.Equal(t, 80, stored.GiftUsedQuota)
			})
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"gift":1,"other":2}`))
			setting.UpdateUserUsableGroupsByJSONString(`{"default":"","gift":"","other":"","auto":""}`)
			require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "allowed", ChannelId: 1, Enabled: true}).Error)
			require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "normal-only", ChannelId: 1, Enabled: true}).Error)
			require.NoError(t, db.Create(&model.Ability{Group: "gift", Model: "allowed", ChannelId: 2, Enabled: true}).Error)
			t.Run("binding", func(t *testing.T) {
				token := model.Token{Group: "default", GiftGroup: "gift"}
				require.NoError(t, ValidateTokenGiftBinding("default", &token))
				token.GiftGroup = "other"
				assert.ErrorContains(t, ValidateTokenGiftBinding("default", &token), "same effective multiplier")
				token.GiftGroup = "gift"
				require.NoError(t, db.Create(&model.Ability{Group: "gift", Model: "extra", ChannelId: 2, Enabled: true}).Error)
				assert.ErrorContains(t, ValidateTokenGiftBinding("default", &token), "subset")
				require.NoError(t, db.Where("model = ?", "extra").Delete(&model.Ability{}).Error)
			})
			for _, tc := range []struct {
				name                                 string
				wallet, limit, gift, reserve, actual int
				fail                                 bool
			}{
				{"mixed", 1000, 1000, 300, 1000, 1000, false},
				{"gift_only_zero_normal", 0, 0, 1000, 500, 700, false},
				{"actual_smaller", 1000, 1000, 300, 1000, 200, false},
				{"actual_larger", 1000, 1000, 300, 500, 1000, false},
				{"insufficient", 600, 1000, 300, 1000, 0, true},
				{"token_cap", 1000, 600, 300, 1000, 0, true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					user := model.User{AffCode: common.GetRandomString(16), Username: "gift-" + common.GetRandomString(8), Quota: tc.wallet, Group: "default", Status: common.UserStatusEnabled}
					require.NoError(t, db.Create(&user).Error)
					token := model.Token{UserId: user.Id, Key: common.GetRandomString(32), Name: tc.name, Group: "default", GiftGroup: "gift", GiftQuota: tc.gift, RemainQuota: tc.limit, ExpiredTime: -1, Status: common.TokenStatusEnabled}
					require.NoError(t, db.Create(&token).Error)
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
					c.Set("token_id", token.Id)
					c.Set("token_gift_group", token.GiftGroup)
					common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
					common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
					require.Nil(t, PrepareTokenGiftRoute(c, "allowed"))
					assert.Equal(t, "gift", c.GetString(giftRouteContextKey))
					info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, UserGroup: "default", UsingGroup: "gift", RequestId: common.GetUUID(), UserSetting: dto.UserSetting{BillingPreference: "wallet_only"}}
					session, apiErr := NewBillingSession(c, info, tc.reserve)
					if tc.fail {
						require.NotNil(t, apiErr)
						var got model.Token
						require.NoError(t, db.First(&got, token.Id).Error)
						assert.Equal(t, tc.gift, got.GiftQuota)
						return
					}
					require.Nil(t, apiErr)
					require.NoError(t, session.Settle(tc.actual))
					require.NoError(t, session.Settle(tc.actual))
					session.Refund(c)
					var got model.Token
					require.NoError(t, db.First(&got, token.Id).Error)
					var gotUser model.User
					require.NoError(t, db.First(&gotUser, user.Id).Error)
					giftUsed := min(tc.gift, tc.actual)
					normal := tc.actual - giftUsed
					assert.Equal(t, tc.gift-giftUsed, got.GiftQuota)
					assert.Equal(t, tc.limit-normal, got.RemainQuota)
					assert.Equal(t, tc.wallet-normal, gotUser.Quota)
					assert.Equal(t, giftUsed, got.GiftUsedQuota)
					assert.Equal(t, normal, got.UsedQuota)
				})
			}
			t.Run("async_task_reconcile_and_refund", func(t *testing.T) {
				user := model.User{AffCode: common.GetRandomString(16), Username: "gift-task-" + common.GetRandomString(8), Quota: 1000, Group: "default", Status: common.UserStatusEnabled}
				require.NoError(t, db.Create(&user).Error)
				token := model.Token{UserId: user.Id, Key: common.GetRandomString(32), GiftGroup: "gift", GiftQuota: 100, RemainQuota: 1000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
				require.NoError(t, db.Create(&token).Error)
				charge, err := model.ReserveTokenGift("task-gift-"+common.GetRandomString(8), token.Id, 200)
				require.NoError(t, err)
				assert.Equal(t, 100, charge.GiftQuota)
				require.NoError(t, model.CloseTokenGift(charge.ID, 100, false))
				require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("quota", 900).Error)
				require.NoError(t, db.Model(&model.Token{}).Where("id = ?", token.Id).Updates(map[string]any{"remain_quota": 900, "used_quota": 100}).Error)
				task := model.Task{TaskID: "gift-task-" + common.GetRandomString(8), UserId: user.Id, Quota: 200, Properties: model.Properties{OriginModelName: "allowed"}, PrivateData: model.TaskPrivateData{GiftChargeID: charge.ID, BillingSource: BillingSourceWallet, TokenId: token.Id}}
				require.NoError(t, db.Create(&task).Error)
				delta, normalDelta, err := model.ReconcileGiftTask(&task, 250)
				require.NoError(t, err)
				assert.Equal(t, 50, delta)
				assert.Equal(t, 50, normalDelta)
				require.NoError(t, db.First(&task, task.ID).Error)
				assert.Equal(t, 250, task.Quota)
				var storedToken model.Token
				require.NoError(t, db.First(&storedToken, token.Id).Error)
				assert.Equal(t, 850, storedToken.RemainQuota)
				assert.Equal(t, 0, storedToken.GiftQuota)
				assert.Equal(t, 100, storedToken.GiftUsedQuota)
				delta, normalDelta, err = model.ReconcileGiftTask(&task, 0)
				require.NoError(t, err)
				assert.Equal(t, -250, delta)
				assert.Equal(t, -150, normalDelta)
				require.NoError(t, db.First(&task, task.ID).Error)
				assert.Zero(t, task.Quota)
				require.NoError(t, db.First(&storedToken, token.Id).Error)
				assert.Equal(t, 1000, storedToken.RemainQuota)
				assert.Equal(t, 100, storedToken.GiftQuota)
				assert.Zero(t, storedToken.GiftUsedQuota)
				var storedUser model.User
				require.NoError(t, db.First(&storedUser, user.Id).Error)
				assert.Equal(t, 1000, storedUser.Quota)
				_, _, err = model.ReconcileGiftTask(&task, 0)
				assert.NoError(t, err)
				_, _, err = model.ReconcileGiftTask(&task, 50)
				assert.ErrorContains(t, err, "not settled")
			})
			t.Run("concurrent_isolation_refund", func(t *testing.T) {
				token := model.Token{UserId: 1, Key: common.GetRandomString(32), GiftGroup: "gift", GiftQuota: 100, RemainQuota: 1000, ExpiredTime: -1, Status: common.TokenStatusEnabled}
				require.NoError(t, db.Create(&token).Error)
				other := token
				other.Id = 0
				other.Key = common.GetRandomString(32)
				require.NoError(t, db.Create(&other).Error)
				var wg sync.WaitGroup
				results := make(chan *model.TokenGiftCharge, 10)
				errs := make(chan error, 10)
				for i := range 10 {
					wg.Go(func() {
						charge, err := model.ReserveTokenGift(fmt.Sprintf("%d-%d", token.Id, i), token.Id, 30)
						results <- charge
						errs <- err
					})
				}
				wg.Wait()
				close(results)
				close(errs)
				for err := range errs {
					require.NoError(t, err)
				}
				total := 0
				for charge := range results {
					total += charge.GiftQuota
					require.NoError(t, model.CloseTokenGift(charge.ID, 0, true))
					require.NoError(t, model.CloseTokenGift(charge.ID, 0, true))
				}
				assert.Equal(t, 100, total)
				var got model.Token
				require.NoError(t, db.First(&got, token.Id).Error)
				assert.Equal(t, 100, got.GiftQuota)
				got = model.Token{}
				require.NoError(t, db.First(&got, other.Id).Error)
				assert.Equal(t, 100, got.GiftQuota)
			})
		})
	}
}

func TestGiftRoutingAndAuthorization(t *testing.T) {
	truncate(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Ability{}, &model.TokenGiftCharge{}, &model.TokenGiftEntry{}))
	oldRatios := ratio_setting.GroupRatio2JSONString()
	oldUsable := setting.UserUsableGroups2JSONString()
	oldAuto := setting.AutoGroups2JsonString()
	oldMemory := common.MemoryCacheEnabled
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldUsable))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(oldAuto))
		common.MemoryCacheEnabled = oldMemory
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"gift":1,"other":2}`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"","gift":"","other":"","auto":""}`))
	require.NoError(t, model.DB.Where("1=1").Delete(&model.Ability{}).Error)
	for _, a := range []model.Ability{{Group: "default", Model: "allowed", ChannelId: 801, Enabled: true}, {Group: "default", Model: "normal-only", ChannelId: 801, Enabled: true}, {Group: "gift", Model: "allowed", ChannelId: 802, Enabled: true}} {
		require.NoError(t, model.DB.Create(&a).Error)
	}
	user := model.User{Username: "gift-route-user", AffCode: "gift-route-aff", Quota: 0, Status: common.UserStatusEnabled, Group: "default", Role: common.RoleCommonUser, Setting: `{"billing_preference":"wallet_only"}`}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "gift-route-key", Name: "gift-route", GiftGroup: "gift", GiftQuota: 300, Group: "default", RemainQuota: 1000, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, model.DB.Create(&token).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Set("token_id", token.Id)
	c.Set("token_gift_group", token.GiftGroup)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	denied := PrepareTokenGiftRoute(c, "normal-only")
	require.NotNil(t, denied)
	assert.Equal(t, GiftModelRechargeMessage, denied.Error())
	assert.Empty(t, c.GetString(giftRouteContextKey))
	require.NoError(t, model.DB.Model(&user).Update("quota", 1000).Error)
	require.Nil(t, PrepareTokenGiftRoute(c, "normal-only"))
	assert.Empty(t, c.GetString(giftRouteContextKey))
	assert.Equal(t, "default", common.GetContextKeyString(c, constant.ContextKeyUsingGroup))
	require.Nil(t, PrepareTokenGiftRoute(c, "allowed"))
	assert.Equal(t, "gift", common.GetContextKeyString(c, constant.ContextKeyUsingGroup))
	for _, ch := range []model.Channel{{Id: 801, Type: constant.ChannelTypeOpenAI, Name: "normal", Key: "normal-key", Group: "default", Models: "allowed,normal-only", Status: common.ChannelStatusEnabled}, {Id: 802, Type: constant.ChannelTypeOpenAI, Name: "gift", Key: "gift-key", Group: "gift", Models: "allowed", Status: common.ChannelStatusEnabled}} {
		require.NoError(t, model.DB.Create(&ch).Error)
	}
	common.MemoryCacheEnabled = true
	model.InitChannelCache()
	for retry := range 2 {
		channel, group, apiErr := SelectChannelForRequest(c, "allowed", &RetryParam{Ctx: c, TokenGroup: "auto", ModelName: "allowed", Retry: common.GetPointer(retry)})
		require.Nil(t, apiErr)
		require.NotNil(t, channel)
		assert.Equal(t, 802, channel.Id)
		assert.Equal(t, "gift", group)
	}
	assert.Error(t, model.AdjustTokenGiftQuota(token.Id, user.Id, common.RoleCommonUser, 100, "self grant"))
	require.NoError(t, model.AdjustTokenGiftQuota(token.Id, 999, common.RoleAdminUser, 50, "support grant"))
	var entries []model.TokenGiftEntry
	require.NoError(t, model.DB.Where("token_id = ? AND operation = ?", token.Id, "adjust").Find(&entries).Error)
	require.Len(t, entries, 1)
	assert.Equal(t, 999, entries[0].ActorID)
	assert.Equal(t, 350, entries[0].Balance)
	token.Status = common.TokenStatusDisabled
	require.NoError(t, model.DB.Model(&token).Update("status", token.Status).Error)
	_, err := model.ValidateUserToken(token.Key)
	require.Error(t, err)
	token.Status = common.TokenStatusEnabled
	token.ExpiredTime = common.GetTimestamp() - 1
	require.NoError(t, model.DB.Model(&token).Updates(map[string]any{"status": token.Status, "expired_time": token.ExpiredTime}).Error)
	_, err = model.ValidateUserToken(token.Key)
	require.Error(t, err)
	token.ExpiredTime = -1
	token.RemainQuota = 0
	require.NoError(t, model.DB.Model(&token).Updates(map[string]any{"status": common.TokenStatusEnabled, "expired_time": -1, "remain_quota": 0}).Error)
	_, err = model.ValidateUserToken(token.Key)
	require.NoError(t, err)
	token.Group = "auto"
	require.NoError(t, token.SetAutoGroups([]string{"default", "other"}))
	assert.ErrorContains(t, ValidateTokenGiftBinding("default", &token), "multiplier")
	require.NoError(t, token.SetAutoGroups([]string{"default"}))
	require.NoError(t, ValidateTokenGiftBinding("default", &token))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":2,"gift":1,"other":2}`))
	assert.ErrorContains(t, ValidateTokenGiftBinding("default", &token), "multiplier")
}
