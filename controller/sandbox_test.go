package controller

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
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

type sandboxAPIResponse struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Code    string          `json:"code"`
	Data    json.RawMessage `json:"data"`
}

type sandboxOrganizationResponse struct {
	ID             int    `json:"id"`
	OrganizationID string `json:"organization_id"`
	Created        bool   `json:"created"`
	CreatedTime    int64  `json:"created_time"`
	UpdatedTime    int64  `json:"updated_time"`
}

type sandboxTokenResponse struct {
	OrganizationID        string  `json:"organization_id"`
	SandboxOrganizationID int     `json:"sandbox_organization_id"`
	RelationID            int     `json:"relation_id"`
	TokenID               int     `json:"token_id"`
	Name                  string  `json:"name"`
	Key                   string  `json:"key"`
	Group                 string  `json:"group"`
	RemainAmountUSD       float64 `json:"remain_amount_usd"`
	ExpiredTime           int64   `json:"expired_time"`
	CreatedTime           int64   `json:"created_time"`
}

type sandboxTokenSelfResponse struct {
	TokenID         int     `json:"token_id"`
	Status          int     `json:"status"`
	RemainAmountUSD float64 `json:"remain_amount_usd"`
	ExpiredTime     int64   `json:"expired_time"`
	AutoRecovered   bool    `json:"auto_recovered"`
}

type sandboxDeleteResponse struct {
	TokenID int  `json:"token_id"`
	Deleted bool `json:"deleted"`
}

type sandboxLogListResponse struct {
	Page         int                  `json:"page"`
	PageSize     int                  `json:"page_size"`
	Total        int64                `json:"total"`
	Items        []sandboxLogItem     `json:"items"`
	UsageSummary *sandboxUsageSummary `json:"usage_summary"`
}

type sandboxLogItem struct {
	RequestID        string  `json:"request_id"`
	TokenID          int     `json:"token_id"`
	TokenName        string  `json:"token_name"`
	ModelName        string  `json:"model_name"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	AmountUSD        float64 `json:"amount_usd"`
}

type sandboxUsageSummary struct {
	StartTimestamp        int64   `json:"start_timestamp"`
	EndTimestamp          int64   `json:"end_timestamp"`
	TotalRequests         int64   `json:"total_requests"`
	TotalPromptTokens     int64   `json:"total_prompt_tokens"`
	TotalCompletionTokens int64   `json:"total_completion_tokens"`
	TotalAmountUSD        float64 `json:"total_amount_usd"`
}

func setupSandboxControllerTest(t *testing.T) {
	t.Helper()

	gin.SetMode(gin.TestMode)

	originalSQLitePath := common.SQLitePath
	originalRedisEnabled := common.RedisEnabled
	originalDebugEnabled := common.DebugEnabled
	originalMasterNode := common.IsMasterNode
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalUserUsableGroups := setting.UserUsableGroups2JSONString()
	originalGroupRatio := ratio_setting.GroupRatio2JSONString()
	originalSecret := common.SandboxSecret
	common.SandboxSecret = "sandbox-test-secret"

	common.SQLitePath = filepath.Join(t.TempDir(), "sandbox-controller-test.db") + "?_busy_timeout=30000"
	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "")
	if dialect := os.Getenv("SANDBOX_TEST_DIALECT"); dialect != "" && dialect != "sqlite" {
		require.Contains(t, []string{"mysql", "postgres"}, dialect)
		_, dsn := newAuditTestDatabase(t, dialect, os.Getenv("TEST_"+strings.ToUpper(dialect)+"_DSN"))
		t.Setenv("SQL_DSN", dsn)
	}
	common.RedisEnabled = false
	common.DebugEnabled = false
	common.IsMasterNode = true

	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"sandbox":1,"sandbox-China":1}`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"default","sandbox":"sandbox","sandbox-China":"sandbox-China"}`))
	require.NoError(t, model.InitDB())
	require.NoError(t, model.InitLogDB())

	t.Cleanup(func() {
		if model.LOG_DB != nil && model.LOG_DB != model.DB {
			require.NoError(t, model.CloseDB())
		} else if model.DB != nil {
			sqlDB, err := model.DB.DB()
			require.NoError(t, err)
			require.NoError(t, sqlDB.Close())
		}
		common.SQLitePath = originalSQLitePath
		common.SandboxSecret = originalSecret
		common.RedisEnabled = originalRedisEnabled
		common.DebugEnabled = originalDebugEnabled
		common.IsMasterNode = originalMasterNode
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		model.DB = nil
		model.LOG_DB = nil
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUserUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatio))
	})
}

func newSandboxTestRouter() *gin.Engine {
	router := gin.New()

	secretRoute := router.Group("/api/sandbox")
	secretRoute.Use(middleware.SandboxSecretAuth())
	{
		secretRoute.POST("/organizations", CreateSandboxOrganization)
		secretRoute.GET("/organizations/:organization_id/token-status", middleware.DisableCache(), GetSandboxOrganizationTokenStatus)
		secretRoute.POST("/organizations/:organization_id/tokens", CreateSandboxToken)
		secretRoute.PUT("/organizations/:organization_id/tokens/:token_id/gift-quota", AdjustSandboxTokenGift)
	}

	keyControlRoute := router.Group("/api/sandbox")
	keyControlRoute.Use(middleware.SandboxSecretAuth(), middleware.SandboxTokenAuthReadOnly())
	{
		keyControlRoute.PUT("/token/self", UpdateSandboxTokenSelf)
		keyControlRoute.DELETE("/token/self", DeleteSandboxTokenSelf)
	}

	selfRoute := router.Group("/api/sandbox")
	selfRoute.Use(middleware.SandboxTokenAuthReadOnly())
	{
		selfRoute.GET("/log/self", GetSandboxLogSelf)
		selfRoute.GET("/usage/token/", middleware.DisableCache(), GetSandboxTokenUsage)
	}

	return router
}

func seedSandboxUser(t *testing.T) *model.User {
	t.Helper()

	user := &model.User{
		Username: "sandbox",
		Password: "sandbox-password",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "sandbox",
		Quota:    common.USDToQuota(100),
	}
	require.NoError(t, model.DB.Create(user).Error)
	return user
}

func performSandboxRequest(t *testing.T, router *gin.Engine, method string, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()

	var requestBody *bytes.Reader
	if body != nil {
		payload, err := common.Marshal(body)
		require.NoError(t, err)
		requestBody = bytes.NewReader(payload)
	} else {
		requestBody = bytes.NewReader(nil)
	}

	req := httptest.NewRequest(method, target, requestBody)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)
	return recorder
}

func decodeSandboxResponse(t *testing.T, recorder *httptest.ResponseRecorder) sandboxAPIResponse {
	t.Helper()

	response := sandboxAPIResponse{}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return response
}

func createSandboxOrganizationForTest(t *testing.T, router *gin.Engine, organizationID string) sandboxOrganizationResponse {
	t.Helper()

	recorder := performSandboxRequest(t, router, http.MethodPost, "/api/sandbox/organizations", gin.H{
		"organization_id": organizationID,
	}, map[string]string{
		"X-Sandbox-Secret": common.SandboxSecret,
	})
	require.Equal(t, http.StatusOK, recorder.Code)

	response := decodeSandboxResponse(t, recorder)
	require.True(t, response.Success, response.Message)

	data := sandboxOrganizationResponse{}
	require.NoError(t, common.Unmarshal(response.Data, &data))
	return data
}

func createSandboxTokenForTest(t *testing.T, router *gin.Engine, organizationID string, body any) sandboxTokenResponse {
	t.Helper()

	recorder := performSandboxRequest(
		t,
		router,
		http.MethodPost,
		fmt.Sprintf("/api/sandbox/organizations/%s/tokens", organizationID),
		body,
		map[string]string{"X-Sandbox-Secret": common.SandboxSecret},
	)
	require.Equal(t, http.StatusOK, recorder.Code)

	response := decodeSandboxResponse(t, recorder)
	require.True(t, response.Success, response.Message)

	data := sandboxTokenResponse{}
	require.NoError(t, common.Unmarshal(response.Data, &data))
	return data
}

func TestSandboxOrganizationAndTokenCreation(t *testing.T) {
	setupSandboxControllerTest(t)
	router := newSandboxTestRouter()
	sandboxUser := seedSandboxUser(t)

	organization := createSandboxOrganizationForTest(t, router, "org-123456")
	require.True(t, organization.Created)
	require.Equal(t, "org-123456", organization.OrganizationID)
	require.NotZero(t, organization.ID)

	organizationAgain := createSandboxOrganizationForTest(t, router, "org-123456")
	require.False(t, organizationAgain.Created)
	require.Equal(t, organization.ID, organizationAgain.ID)

	defaultToken := createSandboxTokenForTest(t, router, "org-123456", gin.H{})
	require.Equal(t, "org-123456", defaultToken.OrganizationID)
	require.Equal(t, "sandbox", defaultToken.Group)
	require.Equal(t, 5.0, defaultToken.RemainAmountUSD)
	require.Equal(t, int64(-1), defaultToken.ExpiredTime)
	require.Equal(t, "org-123456", defaultToken.Name)
	require.True(t, strings.HasPrefix(defaultToken.Key, "sk-"))

	tokenModel, err := model.GetTokenById(defaultToken.TokenID)
	require.NoError(t, err)
	require.Equal(t, sandboxUser.Id, tokenModel.UserId)
	require.Equal(t, "sandbox", tokenModel.Group)
	require.Equal(t, common.USDToQuota(5.0), tokenModel.RemainQuota)

	relation, err := model.GetSandboxOrgTokenByTokenID(defaultToken.TokenID)
	require.NoError(t, err)
	require.Equal(t, organization.ID, relation.SandboxOrganizationId)

	expiredTime := time.Now().Add(24 * time.Hour).Unix()
	createSandboxOrganizationForTest(t, router, "org-custom")
	customToken := createSandboxTokenForTest(t, router, "org-custom", gin.H{
		"remain_amount_usd": 8.5,
		"expired_time":      expiredTime,
	})
	require.NotEqual(t, defaultToken.TokenID, customToken.TokenID)
	require.NotEqual(t, defaultToken.Key, customToken.Key)
	require.Equal(t, 8.5, customToken.RemainAmountUSD)
	require.Equal(t, expiredTime, customToken.ExpiredTime)

	createSandboxOrganizationForTest(t, router, "org-china")
	chinaToken := createSandboxTokenForTest(t, router, "org-china", gin.H{
		"group": "sandbox-China",
	})
	require.Equal(t, "sandbox-China", chinaToken.Group)

	chinaTokenModel, err := model.GetTokenById(chinaToken.TokenID)
	require.NoError(t, err)
	require.Equal(t, "sandbox-China", chinaTokenModel.Group)

	invalidGroupRecorder := performSandboxRequest(t, router, http.MethodPost, "/api/sandbox/organizations/org-123456/tokens", gin.H{
		"group": "sandbox-US",
	}, map[string]string{
		"X-Sandbox-Secret": common.SandboxSecret,
	})
	require.Equal(t, http.StatusOK, invalidGroupRecorder.Code)

	invalidGroupResponse := decodeSandboxResponse(t, invalidGroupRecorder)
	require.False(t, invalidGroupResponse.Success)
	require.Contains(t, invalidGroupResponse.Message, "group 仅支持")

	var relationCount int64
	require.NoError(t, model.DB.Model(&model.SandboxOrgToken{}).
		Where("sandbox_organization_id = ?", organization.ID).
		Count(&relationCount).Error)
	require.Equal(t, int64(1), relationCount)
}

func TestSandboxOrganizationKeyUniqueness(t *testing.T) {
	setupSandboxControllerTest(t)
	var version string
	versionQuery := "SELECT VERSION()"
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		versionQuery = "SELECT sqlite_version()"
	}
	require.NoError(t, model.DB.Raw(versionQuery).Scan(&version).Error)
	t.Logf("database engine: %s %s", common.MainDatabaseType(), version)
	router := newSandboxTestRouter()
	user := seedSandboxUser(t)
	headers := map[string]string{"X-Sandbox-Secret": common.SandboxSecret}
	for _, organizationID := range []string{strings.Repeat("a", 64), strings.Repeat("组", 64), strings.Repeat("😀", 64)} {
		createSandboxOrganizationForTest(t, router, organizationID)
		// A normal key with the same name has no organization association.
		key, err := common.GenerateKey()
		require.NoError(t, err)
		require.NoError(t, model.DB.Create(&model.Token{UserId: user.Id, Key: key, Name: organizationID}).Error)
		data := createSandboxTokenForTest(t, router, organizationID, gin.H{"name": "caller-cannot-override"})
		assert.Equal(t, organizationID, data.Name)
		token, err := model.GetTokenById(data.TokenID)
		require.NoError(t, err)
		assert.Equal(t, organizationID, token.Name)
	}
	tooLong := performSandboxRequest(t, router, http.MethodPost, "/api/sandbox/organizations",
		gin.H{"organization_id": strings.Repeat("组", 65)}, headers)
	assert.False(t, decodeSandboxResponse(t, tooLong).Success)
	assert.Contains(t, decodeSandboxResponse(t, tooLong).Message, "64")

	for _, tc := range []struct {
		name   string
		status int
		expiry int64
		quota  int
	}{
		{"enabled", common.TokenStatusEnabled, -1, 100},
		{"disabled", common.TokenStatusDisabled, -1, 100},
		{"expired", common.TokenStatusExpired, common.GetTimestamp() - 1, 100},
		{"exhausted", common.TokenStatusExhausted, -1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			organizationID := "org-legacy-" + tc.name
			organization := createSandboxOrganizationForTest(t, router, organizationID)
			key, err := common.GenerateKey()
			require.NoError(t, err)
			legacy := model.Token{UserId: user.Id, Key: key, Name: organizationID + "-20260608153045",
				Status: tc.status, ExpiredTime: tc.expiry, RemainQuota: tc.quota,
				GiftGroup: "sandbox", GiftQuota: 17, GiftUsedQuota: 19, GiftGeneration: 23}
			require.NoError(t, model.DB.Create(&legacy).Error)
			relation := model.SandboxOrgToken{SandboxOrganizationId: organization.ID, TokenId: legacy.Id}
			require.NoError(t, relation.Insert())
			var before model.Token
			require.NoError(t, model.DB.First(&before, legacy.Id).Error)
			recorder := performSandboxRequest(t, router, http.MethodPost,
				"/api/sandbox/organizations/"+organizationID+"/tokens",
				gin.H{"remain_amount_usd": 9, "expired_time": -1, "gift_group": "sandbox"}, headers)
			require.Equal(t, http.StatusOK, recorder.Code)
			response := decodeSandboxResponse(t, recorder)
			assert.False(t, response.Success)
			assert.Equal(t, "SANDBOX_ORGANIZATION_KEY_EXISTS", response.Code)
			assert.Equal(t, model.ErrSandboxOrganizationHasToken.Error(), response.Message)
			assert.Empty(t, response.Data)
			assert.NotContains(t, recorder.Body.String(), key)
			var after model.Token
			require.NoError(t, model.DB.First(&after, legacy.Id).Error)
			assert.Equal(t, before, after, "rejecting creation must preserve all existing token fields")
			var relations []model.SandboxOrgToken
			require.NoError(t, model.DB.Unscoped().Where("sandbox_organization_id = ?", organization.ID).Find(&relations).Error)
			assert.Equal(t, []model.SandboxOrgToken{relation}, relations)
		})
	}

	organization := createSandboxOrganizationForTest(t, router, "org-legacy-many")
	var legacyKeys []model.Token
	for i := range 2 {
		key, err := common.GenerateKey()
		require.NoError(t, err)
		legacy := model.Token{UserId: user.Id, Key: key, Name: fmt.Sprintf("org-legacy-many-2026060815304%d", i),
			Group: "sandbox", Status: common.TokenStatusEnabled, ExpiredTime: -1}
		require.NoError(t, model.DB.Create(&legacy).Error)
		require.NoError(t, (&model.SandboxOrgToken{SandboxOrganizationId: organization.ID, TokenId: legacy.Id}).Insert())
		legacyKeys = append(legacyKeys, legacy)
	}
	for _, legacy := range legacyKeys {
		response := decodeSandboxResponse(t, performSandboxRequest(t, router, http.MethodPost,
			"/api/sandbox/organizations/org-legacy-many/tokens", gin.H{}, headers))
		assert.Equal(t, "SANDBOX_ORGANIZATION_KEY_EXISTS", response.Code)
		deleted := performSandboxRequest(t, router, http.MethodDelete, "/api/sandbox/token/self", nil,
			map[string]string{"X-Sandbox-Secret": common.SandboxSecret, "Authorization": "Bearer sk-" + legacy.Key})
		require.True(t, decodeSandboxResponse(t, deleted).Success)
	}
	replacement := createSandboxTokenForTest(t, router, "org-legacy-many", gin.H{})
	assert.Equal(t, "org-legacy-many", replacement.Name)
	var relations []model.SandboxOrgToken
	require.NoError(t, model.DB.Unscoped().Where("sandbox_organization_id = ?", organization.ID).Find(&relations).Error)
	assert.Len(t, relations, 3, "soft deletion must retain every historical association")
	for _, legacy := range legacyKeys {
		var retained model.Token
		require.NoError(t, model.DB.Unscoped().First(&retained, legacy.Id).Error)
		assert.True(t, retained.DeletedAt.Valid)
		assert.Equal(t, legacy.Name, retained.Name)
		assert.Equal(t, legacy.Key, retained.Key)
	}
	for _, secret := range []string{"", "wrong-secret"} {
		denied := performSandboxRequest(t, router, http.MethodPost,
			"/api/sandbox/organizations/org-legacy-many/tokens", gin.H{}, map[string]string{"X-Sandbox-Secret": secret})
		assert.Equal(t, http.StatusUnauthorized, denied.Code)
		assert.Empty(t, decodeSandboxResponse(t, denied).Code, "authentication must run before organization lookup")
	}
}

func TestSandboxOrganizationKeyCreationRollback(t *testing.T) {
	setupSandboxControllerTest(t)
	router := newSandboxTestRouter()
	seedSandboxUser(t)
	createSandboxOrganizationForTest(t, router, "org-rollback")
	callback := "sandbox_test_fail_association"
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Schema.Name == "SandboxOrgToken" {
			tx.AddError(errors.New("association write failed"))
		}
	}))
	t.Cleanup(func() { model.DB.Callback().Create().Remove(callback) })
	recorder := performSandboxRequest(t, router, http.MethodPost, "/api/sandbox/organizations/org-rollback/tokens", gin.H{},
		map[string]string{"X-Sandbox-Secret": common.SandboxSecret})
	assert.False(t, decodeSandboxResponse(t, recorder).Success)
	var tokens, relations int64
	require.NoError(t, model.DB.Unscoped().Model(&model.Token{}).Count(&tokens).Error)
	require.NoError(t, model.DB.Unscoped().Model(&model.SandboxOrgToken{}).Count(&relations).Error)
	assert.Zero(t, tokens, "failed association insert must roll back its token, including soft-deleted rows")
	assert.Zero(t, relations)
	require.NoError(t, model.DB.Callback().Create().Remove(callback))
	replacement := createSandboxTokenForTest(t, router, "org-rollback", gin.H{})
	assert.Equal(t, "org-rollback", replacement.Name)
	// A token insert failure must also leave no association and release the lock.
	other := createSandboxOrganizationForTest(t, router, "org-token-failure")
	token := &model.Token{Key: strings.TrimPrefix(replacement.Key, "sk-")}
	_, err := model.CreateSandboxOrganizationToken(other.ID, token)
	require.Error(t, err)
	require.NoError(t, model.DB.Model(&model.SandboxOrgToken{}).Where("sandbox_organization_id = ?", other.ID).Count(&relations).Error)
	assert.Zero(t, relations)
	createSandboxTokenForTest(t, router, "org-token-failure", gin.H{})
}

// This helper runs only in a separate test process. No in-process mutex or shared
// connection pool can make the parent test pass: each child opens its own pool.
func TestSandboxOrganizationKeyCreateProcess(t *testing.T) {
	dsn := os.Getenv("SANDBOX_CREATE_PROCESS_DSN")
	if dsn == "" {
		t.Skip("subprocess helper")
	}
	var driver gorm.Dialector
	switch os.Getenv("SANDBOX_CREATE_PROCESS_KIND") {
	case "mysql":
		driver = mysql.Open(dsn)
	case "postgres":
		driver = postgres.Open(dsn)
	default:
		driver = sqlite.Open(dsn)
	}
	var err error
	model.DB, err = gorm.Open(driver, &gorm.Config{})
	require.NoError(t, err)
	var organization model.SandboxOrganization
	require.NoError(t, model.DB.Where("organization_id = ?", "org-concurrent").First(&organization).Error)
	key, err := common.GenerateKey()
	require.NoError(t, err)
	token := &model.Token{UserId: 1, Key: key, ExpiredTime: -1, CreatedTime: common.GetTimestamp()}
	fmt.Println("sandbox-create-ready")
	_, err = bufio.NewReader(os.Stdin).ReadString('\n')
	require.NoError(t, err)
	fmt.Println("sandbox-create-starting")
	_, err = model.CreateSandboxOrganizationToken(organization.Id, token)
	if errors.Is(err, model.ErrSandboxOrganizationHasToken) {
		fmt.Println("sandbox-create-duplicate")
		return
	}
	require.NoError(t, err)
	fmt.Println("sandbox-create-success")
}

func TestSandboxOrganizationKeyConcurrentProcesses(t *testing.T) {
	setupSandboxControllerTest(t)
	router := newSandboxTestRouter()
	seedSandboxUser(t)
	organization := createSandboxOrganizationForTest(t, router, "org-concurrent")
	dsn, kind := os.Getenv("SQL_DSN"), os.Getenv("SANDBOX_TEST_DIALECT")
	if kind == "" || kind == "sqlite" {
		dsn, kind = common.SQLitePath, "sqlite"
	}
	var current model.Token
	for generation := range 2 {
		// Hold the organization lock until both processes reach creation. In the
		// second round, soft deletion is in flight while both creations begin.
		lock := model.DB.Begin()
		require.NoError(t, lock.Error)
		t.Cleanup(func() { lock.Rollback() })
		require.NoError(t, lock.Model(&model.SandboxOrganization{}).Where("id = ?", organization.ID).
			UpdateColumn("updated_time", gorm.Expr("updated_time")).Error)
		if generation != 0 {
			require.NoError(t, lock.Delete(&current).Error)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		t.Cleanup(cancel)
		var processes []*exec.Cmd
		var scanners []*bufio.Scanner
		var starts []io.WriteCloser
		for range 2 {
			process := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSandboxOrganizationKeyCreateProcess$", "-test.v")
			process.Env = append(os.Environ(), "SANDBOX_CREATE_PROCESS_DSN="+dsn, "SANDBOX_CREATE_PROCESS_KIND="+kind)
			stdout, err := process.StdoutPipe()
			require.NoError(t, err)
			stdin, err := process.StdinPipe()
			require.NoError(t, err)
			process.Stderr = os.Stderr
			require.NoError(t, process.Start())
			t.Cleanup(func() { _ = process.Process.Kill() })
			scanner := bufio.NewScanner(stdout)
			ready := false
			for scanner.Scan() {
				if scanner.Text() == "sandbox-create-ready" {
					ready = true
					break
				}
			}
			require.True(t, ready, "child must open its independent database connection")
			processes, scanners = append(processes, process), append(scanners, scanner)
			starts = append(starts, stdin)
		}
		for i, stdin := range starts {
			_, err := stdin.Write([]byte("\n"))
			require.NoError(t, err)
			require.NoError(t, stdin.Close())
			require.True(t, scanners[i].Scan())
			require.Equal(t, "sandbox-create-starting", scanners[i].Text())
		}
		require.NoError(t, lock.Commit().Error)
		results := map[string]int{}
		for i, process := range processes {
			for scanners[i].Scan() {
				results[scanners[i].Text()]++
			}
			require.NoError(t, scanners[i].Err())
			require.NoError(t, process.Wait())
		}
		cancel()
		assert.Equal(t, 1, results["sandbox-create-success"])
		assert.Equal(t, 1, results["sandbox-create-duplicate"])
		var tokens []model.Token
		var relations []model.SandboxOrgToken
		require.NoError(t, model.DB.Find(&tokens).Error)
		require.NoError(t, model.DB.Unscoped().Find(&relations).Error)
		require.Len(t, tokens, 1)
		require.Len(t, relations, generation+1)
		current = tokens[0]
		assert.Equal(t, "org-concurrent", current.Name)
		assert.Equal(t, current.Id, relations[generation].TokenId)
		assert.Equal(t, organization.ID, relations[generation].SandboxOrganizationId)
		var totalTokens int64
		require.NoError(t, model.DB.Unscoped().Model(&model.Token{}).Count(&totalTokens).Error)
		assert.Equal(t, int64(generation+1), totalTokens, "no orphaned or partially created token")
	}
}

func TestSandboxTokenUsage(t *testing.T) {
	setupSandboxControllerTest(t)
	router := newSandboxTestRouter()
	seedSandboxUser(t)
	createSandboxOrganizationForTest(t, router, "org-usage")
	otherToken := createSandboxTokenForTest(t, router, "org-usage", gin.H{})
	originalQuotaPerUnit := common.QuotaPerUnit
	t.Cleanup(func() { common.QuotaPerUnit = originalQuotaPerUnit })
	now := common.GetTimestamp()

	for _, tc := range []struct {
		name         string
		quotaPerUnit float64
		status       int
		expiresAt    int64
		remainQuota  int
		usedQuota    int
		availableUSD float64
		usedUSD      float64
	}{
		{"enabled", 500000, common.TokenStatusEnabled, now + 3600, 1625000, 875000, 3.25, 1.75},
		{"perpetual with custom conversion", 1000000, common.TokenStatusEnabled, -1, 3250000, 1750000, 3.25, 1.75},
		{"expired", 500000, common.TokenStatusExpired, now - 60, 625000, 375000, 1.25, 0.75},
		{"exhausted", 500000, common.TokenStatusExhausted, -1, 0, 2500000, 0, 5},
		{"disabled", 500000, common.TokenStatusDisabled, -1, 500000, 2000000, 1, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common.QuotaPerUnit = tc.quotaPerUnit
			organizationID := "org-usage-" + strings.ReplaceAll(tc.name, " ", "-")
			createSandboxOrganizationForTest(t, router, organizationID)
			tokenData := createSandboxTokenForTest(t, router, organizationID, gin.H{})
			require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenData.TokenID).
				Updates(map[string]any{
					"status": tc.status, "expired_time": tc.expiresAt,
					"remain_quota": tc.remainQuota, "used_quota": tc.usedQuota,
					"model_limits_enabled": true, "model_limits": "gpt-4o",
				}).Error)
			before, err := model.GetTokenById(tokenData.TokenID)
			require.NoError(t, err)

			// A caller-supplied token ID must not change which key is queried.
			recorder := performSandboxRequest(t, router, http.MethodGet,
				fmt.Sprintf("/api/sandbox/usage/token/?token_id=%d", otherToken.TokenID), nil,
				map[string]string{"Authorization": "Bearer " + tokenData.Key})
			require.Equal(t, http.StatusOK, recorder.Code)
			assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
			response := decodeSandboxResponse(t, recorder)
			require.True(t, response.Success, response.Message)
			var data map[string]any
			require.NoError(t, common.Unmarshal(response.Data, &data))
			expiresAt := tc.expiresAt
			if expiresAt == -1 {
				expiresAt = 0
			}
			assert.Equal(t, map[string]any{
				"gift_group": "", "gift_quota": float64(0), "gift_used_quota": float64(0),
				"gift_available_usd": float64(0), "gift_used_usd": float64(0),
				"object": "token_usage", "name": tokenData.Name,
				"total_granted_usd": tc.availableUSD + tc.usedUSD,
				"total_used_usd":    tc.usedUSD, "total_available_usd": tc.availableUSD,
				"unlimited_quota": false, "model_limits_enabled": true,
				"model_limits": map[string]any{"gpt-4o": true}, "expires_at": float64(expiresAt),
			}, data)
			after, err := model.GetTokenById(tokenData.TokenID)
			require.NoError(t, err)
			assert.Equal(t, before, after, "usage queries must not recover or modify the key")
		})
	}
}

func TestSandboxTokenUsageAccess(t *testing.T) {
	setupSandboxControllerTest(t)
	router := newSandboxTestRouter()
	user := seedSandboxUser(t)
	createSandboxOrganizationForTest(t, router, "org-usage-access")
	deletedToken := createSandboxTokenForTest(t, router, "org-usage-access", gin.H{})
	require.NoError(t, model.DeleteTokenById(deletedToken.TokenID, user.Id))
	tokenData := createSandboxTokenForTest(t, router, "org-usage-access", gin.H{})
	ordinaryToken := model.Token{
		UserId: user.Id, Key: strings.Repeat("a", 48), Status: common.TokenStatusEnabled,
		Name: "unassociated-key", ExpiredTime: -1,
	}
	require.NoError(t, model.DB.Create(&ordinaryToken).Error)

	for _, tc := range []struct {
		name       string
		headers    map[string]string
		userStatus int
		statusCode int
	}{
		{"missing key", nil, common.UserStatusEnabled, http.StatusUnauthorized},
		{"invalid key", map[string]string{"Authorization": "Bearer sk-invalid"}, common.UserStatusEnabled, http.StatusUnauthorized},
		{"secret cannot replace key", map[string]string{"X-Sandbox-Secret": common.SandboxSecret}, common.UserStatusEnabled, http.StatusUnauthorized},
		{"non-sandbox key", map[string]string{"Authorization": "Bearer sk-" + ordinaryToken.Key}, common.UserStatusEnabled, http.StatusOK},
		{"deleted key", map[string]string{"Authorization": "Bearer " + deletedToken.Key}, common.UserStatusEnabled, http.StatusUnauthorized},
		{"disabled user", map[string]string{"Authorization": "Bearer " + tokenData.Key}, common.UserStatusDisabled, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("status", tc.userStatus).Error)
			recorder := performSandboxRequest(t, router, http.MethodGet, "/api/sandbox/usage/token/", nil, tc.headers)
			require.Equal(t, tc.statusCode, recorder.Code)
			response := decodeSandboxResponse(t, recorder)
			assert.False(t, response.Success)
			assert.Empty(t, response.Data, "denied requests must not expose usage")
		})
	}
}

func TestSandboxTokenSelfLifecycleAndLogs(t *testing.T) {
	setupSandboxControllerTest(t)
	router := newSandboxTestRouter()
	sandboxUser := seedSandboxUser(t)

	organization := createSandboxOrganizationForTest(t, router, "org-log-1")
	tokenData := createSandboxTokenForTest(t, router, organization.OrganizationID, gin.H{
		"remain_amount_usd": 2.0,
		"expired_time":      time.Now().Add(2 * time.Hour).Unix(),
	})

	require.NoError(t, model.DB.Model(&model.Token{}).
		Where("id = ?", tokenData.TokenID).
		Updates(map[string]any{
			"status":       common.TokenStatusDisabled,
			"remain_quota": 0,
			"expired_time": common.GetTimestamp() - 60,
		}).Error)

	newExpiredTime := time.Now().Add(48 * time.Hour).Unix()
	updateRecorder := performSandboxRequest(t, router, http.MethodPut, "/api/sandbox/token/self", gin.H{
		"remain_amount_usd": 3.25,
		"expired_time":      newExpiredTime,
	}, map[string]string{
		"Authorization":    "Bearer " + tokenData.Key,
		"X-Sandbox-Secret": common.SandboxSecret,
	})
	require.Equal(t, http.StatusOK, updateRecorder.Code)

	updateResponse := decodeSandboxResponse(t, updateRecorder)
	require.True(t, updateResponse.Success, updateResponse.Message)

	updateData := sandboxTokenSelfResponse{}
	require.NoError(t, common.Unmarshal(updateResponse.Data, &updateData))
	require.Equal(t, tokenData.TokenID, updateData.TokenID)
	require.Equal(t, common.TokenStatusEnabled, updateData.Status)
	require.Equal(t, 3.25, updateData.RemainAmountUSD)
	require.Equal(t, newExpiredTime, updateData.ExpiredTime)
	require.True(t, updateData.AutoRecovered)

	updatedToken, err := model.GetTokenById(tokenData.TokenID)
	require.NoError(t, err)
	require.Equal(t, common.TokenStatusEnabled, updatedToken.Status)
	require.Equal(t, common.USDToQuota(3.25), updatedToken.RemainQuota)
	require.Equal(t, newExpiredTime, updatedToken.ExpiredTime)
	require.Equal(t, sandboxUser.Id, updatedToken.UserId)

	baseTime := common.GetTimestamp() - 1000
	logs := []model.Log{
		{
			UserId:           sandboxUser.Id,
			Username:         sandboxUser.Username,
			CreatedAt:        baseTime + 100,
			Type:             model.LogTypeConsume,
			TokenId:          tokenData.TokenID,
			TokenName:        updatedToken.Name,
			ModelName:        "gpt-4o-mini",
			Quota:            common.USDToQuota(0.5),
			PromptTokens:     10,
			CompletionTokens: 5,
			RequestId:        "req-1",
			Group:            "sandbox",
		},
		{
			UserId:           sandboxUser.Id,
			Username:         sandboxUser.Username,
			CreatedAt:        baseTime + 200,
			Type:             model.LogTypeConsume,
			TokenId:          tokenData.TokenID,
			TokenName:        updatedToken.Name,
			ModelName:        "gpt-4o",
			Quota:            common.USDToQuota(0.75),
			PromptTokens:     20,
			CompletionTokens: 8,
			RequestId:        "req-2",
			Group:            "sandbox",
		},
		{
			UserId:           sandboxUser.Id,
			Username:         sandboxUser.Username,
			CreatedAt:        baseTime + 300,
			Type:             model.LogTypeConsume,
			TokenId:          tokenData.TokenID,
			TokenName:        updatedToken.Name,
			ModelName:        "claude-3-5-sonnet",
			Quota:            common.USDToQuota(1.25),
			PromptTokens:     30,
			CompletionTokens: 13,
			RequestId:        "req-3",
			Group:            "sandbox",
		},
		{
			UserId:    sandboxUser.Id,
			Username:  sandboxUser.Username,
			CreatedAt: baseTime + 220,
			Type:      model.LogTypeTopup,
			TokenId:   tokenData.TokenID,
			TokenName: updatedToken.Name,
			ModelName: "ignored",
			Quota:     common.USDToQuota(9.99),
			RequestId: "req-ignore",
			Group:     "sandbox",
		},
	}
	require.NoError(t, model.LOG_DB.Create(&logs).Error)

	logRecorder := performSandboxRequest(
		t,
		router,
		http.MethodGet,
		fmt.Sprintf(
			"/api/sandbox/log/self?log_start_timestamp=%d&log_end_timestamp=%d&summary_start_timestamp=%d&summary_end_timestamp=%d&p=1&size=10",
			baseTime+150,
			baseTime+350,
			baseTime+50,
			baseTime+250,
		),
		nil,
		map[string]string{"Authorization": "Bearer " + tokenData.Key},
	)
	require.Equal(t, http.StatusOK, logRecorder.Code)

	logResponse := decodeSandboxResponse(t, logRecorder)
	require.True(t, logResponse.Success, logResponse.Message)

	logData := sandboxLogListResponse{}
	require.NoError(t, common.Unmarshal(logResponse.Data, &logData))
	require.Equal(t, 1, logData.Page)
	require.Equal(t, 10, logData.PageSize)
	require.Equal(t, int64(2), logData.Total)
	require.Len(t, logData.Items, 2)
	require.Equal(t, "req-3", logData.Items[0].RequestID)
	require.Equal(t, "req-2", logData.Items[1].RequestID)
	require.InDelta(t, 1.25, logData.Items[0].AmountUSD, 0.000001)
	require.InDelta(t, 0.75, logData.Items[1].AmountUSD, 0.000001)

	require.NotNil(t, logData.UsageSummary)
	require.Equal(t, baseTime+50, logData.UsageSummary.StartTimestamp)
	require.Equal(t, baseTime+250, logData.UsageSummary.EndTimestamp)
	require.Equal(t, int64(2), logData.UsageSummary.TotalRequests)
	require.Equal(t, int64(30), logData.UsageSummary.TotalPromptTokens)
	require.Equal(t, int64(13), logData.UsageSummary.TotalCompletionTokens)
	require.InDelta(t, 1.25, logData.UsageSummary.TotalAmountUSD, 0.000001)

	deleteRecorder := performSandboxRequest(t, router, http.MethodDelete, "/api/sandbox/token/self", nil, map[string]string{
		"Authorization":    "Bearer " + tokenData.Key,
		"X-Sandbox-Secret": common.SandboxSecret,
	})
	require.Equal(t, http.StatusOK, deleteRecorder.Code)

	deleteResponse := decodeSandboxResponse(t, deleteRecorder)
	require.True(t, deleteResponse.Success, deleteResponse.Message)

	deleteData := sandboxDeleteResponse{}
	require.NoError(t, common.Unmarshal(deleteResponse.Data, &deleteData))
	require.Equal(t, tokenData.TokenID, deleteData.TokenID)
	require.True(t, deleteData.Deleted)

	deletedToken := model.Token{}
	require.NoError(t, model.DB.Unscoped().First(&deletedToken, tokenData.TokenID).Error)
	require.True(t, deletedToken.DeletedAt.Valid)
}

func TestSandboxTokenSelfWriteRequiresSecret(t *testing.T) {
	setupSandboxControllerTest(t)
	router := newSandboxTestRouter()
	seedSandboxUser(t)
	createSandboxOrganizationForTest(t, router, "org-write-secret")
	tokenData := createSandboxTokenForTest(t, router, "org-write-secret", gin.H{})

	// An exhausted, disabled key must not be recovered or deleted without the secret.
	require.NoError(t, model.DB.Model(&model.Token{}).
		Where("id = ?", tokenData.TokenID).
		Updates(map[string]any{"status": common.TokenStatusDisabled, "remain_quota": 0}).Error)

	keyOnly := map[string]string{"Authorization": "Bearer " + tokenData.Key}
	wrongSecret := map[string]string{"Authorization": "Bearer " + tokenData.Key, "X-Sandbox-Secret": "wrong"}
	updateBody := gin.H{"remain_amount_usd": 999, "expired_time": -1}

	for _, tc := range []struct {
		name    string
		method  string
		body    any
		headers map[string]string
	}{
		{"update with key only", http.MethodPut, updateBody, keyOnly},
		{"update with wrong secret", http.MethodPut, updateBody, wrongSecret},
		{"delete with key only", http.MethodDelete, nil, keyOnly},
		{"delete with wrong secret", http.MethodDelete, nil, wrongSecret},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := performSandboxRequest(t, router, tc.method, "/api/sandbox/token/self", tc.body, tc.headers)
			require.Equal(t, http.StatusUnauthorized, recorder.Code)
			response := decodeSandboxResponse(t, recorder)
			assert.False(t, response.Success)
			assert.NotContains(t, response.Message, "wrong")

			token, err := model.GetTokenById(tokenData.TokenID)
			require.NoError(t, err)
			assert.Equal(t, common.TokenStatusDisabled, token.Status)
			assert.Zero(t, token.RemainQuota)
		})
	}

	// Read-only endpoints keep key-only authentication.
	for _, target := range []string{"/api/sandbox/usage/token/", "/api/sandbox/log/self?p=1&size=10"} {
		recorder := performSandboxRequest(t, router, http.MethodGet, target, nil, keyOnly)
		assert.Equal(t, http.StatusOK, recorder.Code, target)
	}
}

func TestSandboxGiftCompatibilityAndPermissions(t *testing.T) {
	setupSandboxControllerTest(t)
	router := newSandboxTestRouter()
	user := seedSandboxUser(t)
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"sandbox":1,"sandbox-China":1,"gift":1,"wrong-ratio":2}`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"","sandbox":"","sandbox-China":"","gift":"","wrong-ratio":""}`))
	for _, ability := range []model.Ability{
		{Group: "sandbox", Model: "allowed", ChannelId: 991, Enabled: true},
		{Group: "sandbox", Model: "normal-only", ChannelId: 991, Enabled: true},
		{Group: "gift", Model: "allowed", ChannelId: 992, Enabled: true},
	} {
		require.NoError(t, model.DB.Create(&ability).Error)
	}
	createSandboxOrganizationForTest(t, router, "org-gift")
	data := createSandboxTokenForTest(t, router, "org-gift", gin.H{"gift_group": "gift"})
	assert.Equal(t, 5.0, data.RemainAmountUSD)
	token, err := model.GetTokenById(data.TokenID)
	require.NoError(t, err)
	assert.Equal(t, "gift", token.GiftGroup)
	assert.Zero(t, token.GiftQuota)
	// Grant through the existing privileged business operation, never the
	// sandbox secret or the tenant's key. Use a real actor with the proper role.
	admin := model.User{Username: "gift-admin", AffCode: "gift-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&admin).Error)
	require.NoError(t, model.AdjustTokenGiftQuota(token.Id, admin.Id, admin.Role, common.USDToQuota(2), "sandbox test grant"))
	charge, err := model.ReserveTokenGift("sandbox-compat-charge", token.Id, common.USDToQuota(0.5))
	require.NoError(t, err)
	require.NoError(t, model.CloseTokenGift(charge.ID, 0, false))
	headers := map[string]string{"Authorization": "Bearer " + data.Key, "X-Sandbox-Secret": common.SandboxSecret}
	// The exact legacy update shape must preserve the new balances and binding.
	body := gin.H{"remain_amount_usd": 0, "expired_time": -1}
	updated := performSandboxRequest(t, router, http.MethodPut, "/api/sandbox/token/self", body, headers)
	require.Equal(t, http.StatusOK, updated.Code)
	require.True(t, decodeSandboxResponse(t, updated).Success, updated.Body.String())
	token, err = model.GetTokenById(data.TokenID)
	require.NoError(t, err)
	assert.Equal(t, "sandbox", token.Group)
	assert.Equal(t, "gift", token.GiftGroup)
	assert.Zero(t, token.RemainQuota)
	assert.Equal(t, common.USDToQuota(1.5), token.GiftQuota)
	assert.Equal(t, common.USDToQuota(0.5), token.GiftUsedQuota)
	usage := performSandboxRequest(t, router, http.MethodGet, "/api/sandbox/usage/token/?token_id=999", nil, headers)
	require.True(t, decodeSandboxResponse(t, usage).Success)
	var balances map[string]any
	require.NoError(t, common.Unmarshal(decodeSandboxResponse(t, usage).Data, &balances))
	assert.Equal(t, float64(0), balances["total_available_usd"], "legacy amount still describes the normal cap")
	assert.Equal(t, 1.5, balances["gift_available_usd"])
	assert.Equal(t, 0.5, balances["gift_used_usd"])
	assert.Equal(t, "gift", balances["gift_group"])
	log := model.Log{UserId: user.Id, TokenId: token.Id, Type: model.LogTypeConsume, CreatedAt: common.GetTimestamp(),
		Quota: common.USDToQuota(0.75), Other: `{"gift_quota":250000,"normal_quota":125000,"admin_info":{"channel_id":992},"private_key":"never-return"}`}
	require.NoError(t, model.LOG_DB.Create(&log).Error)
	logs := performSandboxRequest(t, router, http.MethodGet, "/api/sandbox/log/self", nil, headers)
	require.True(t, decodeSandboxResponse(t, logs).Success)
	var logData struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, common.Unmarshal(decodeSandboxResponse(t, logs).Data, &logData))
	require.Len(t, logData.Items, 1)
	assert.Equal(t, 0.75, logData.Items[0]["amount_usd"])
	assert.Equal(t, 0.5, logData.Items[0]["gift_amount_usd"])
	assert.Equal(t, 0.25, logData.Items[0]["normal_amount_usd"])
	assert.NotContains(t, logs.Body.String(), "channel_id")
	assert.NotContains(t, logs.Body.String(), "private_key")

	for _, tc := range []struct {
		name   string
		field  string
		value  any
		status int
	}{
		{"null binding", "gift_group", nil, http.StatusOK},
		{"numeric binding", "gift_group", 0, http.StatusOK},
		{"unauthorized group", "gift_group", "private", http.StatusOK},
		{"unequal multiplier", "gift_group", "wrong-ratio", http.StatusOK},
		{"unbind funded gift", "gift_group", "", http.StatusOK},
		{"self grant", "gift_quota", 1, http.StatusForbidden},
		{"explicit zero cannot clear", "gift_quota", 0, http.StatusForbidden},
		{"null balance", "gift_quota", nil, http.StatusForbidden},
		{"rewrite usage", "gift_used_quota", 0, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := gin.H{"remain_amount_usd": 9, "expired_time": -1, tc.field: tc.value}
			response := performSandboxRequest(t, router, http.MethodPut, "/api/sandbox/token/self", request, headers)
			assert.Equal(t, tc.status, response.Code)
			assert.False(t, decodeSandboxResponse(t, response).Success)
			after, err := model.GetTokenById(data.TokenID)
			require.NoError(t, err)
			assert.Equal(t, token, after, "invalid new fields must not partially apply the legacy update")
		})
	}
	// Model subset validation applies to creation and to the legacy write path.
	require.NoError(t, model.DB.Create(&model.Ability{Group: "gift", Model: "gift-only", ChannelId: 992, Enabled: true}).Error)
	for _, request := range []struct {
		method, path string
		body         gin.H
	}{
		{http.MethodPost, "/api/sandbox/organizations/org-gift/tokens", gin.H{"gift_group": "gift"}},
		{http.MethodPut, "/api/sandbox/token/self", body},
	} {
		response := performSandboxRequest(t, router, request.method, request.path, request.body, headers)
		assert.False(t, decodeSandboxResponse(t, response).Success)
		assert.Contains(t, decodeSandboxResponse(t, response).Message, "subset")
	}
	require.NoError(t, model.DB.Where("model = ?", "gift-only").Delete(&model.Ability{}).Error)
	for _, field := range []string{"gift_quota", "gift_used_quota"} {
		response := performSandboxRequest(t, router, http.MethodPost, "/api/sandbox/organizations/org-gift/tokens", gin.H{field: 0}, headers)
		assert.Equal(t, http.StatusForbidden, response.Code)
	}
	keyOnly := map[string]string{"Authorization": "Bearer " + data.Key}
	response := performSandboxRequest(t, router, http.MethodPut, "/api/sandbox/token/self", gin.H{"gift_group": "gift", "remain_amount_usd": 2, "expired_time": -1}, keyOnly)
	assert.Equal(t, http.StatusUnauthorized, response.Code)

	// Body/query IDs cannot redirect a self update to another tenant's key.
	createSandboxOrganizationForTest(t, router, "org-other-tenant")
	other := createSandboxTokenForTest(t, router, "org-other-tenant", gin.H{})
	body["token_id"] = other.TokenID
	body["user_id"] = admin.Id
	response = performSandboxRequest(t, router, http.MethodPut, fmt.Sprintf("/api/sandbox/token/self?token_id=%d", other.TokenID), body, headers)
	require.True(t, decodeSandboxResponse(t, response).Success)
	untouched, err := model.GetTokenById(other.TokenID)
	require.NoError(t, err)
	assert.Equal(t, common.USDToQuota(5), untouched.RemainQuota)
	assert.Equal(t, user.Id, untouched.UserId)

	// An update based on a stale snapshot cannot overwrite a concurrent gift
	// reservation; the persisted shares also survive its later async refund.
	stale, err := model.GetTokenById(token.Id)
	require.NoError(t, err)
	reserved, err := model.ReserveTokenGift("sandbox-concurrent-charge", token.Id, common.USDToQuota(1))
	require.NoError(t, err)
	require.NoError(t, stale.UpdateSandboxQuota(0, -1, nil))
	assert.Equal(t, common.USDToQuota(0.5), stale.GiftQuota)
	require.NoError(t, model.CloseTokenGift(reserved.ID, 0, true))
	after, err := model.GetTokenById(token.Id)
	require.NoError(t, err)
	assert.Equal(t, common.USDToQuota(1.5), after.GiftQuota)
	assert.Equal(t, common.USDToQuota(0.5), after.GiftUsedQuota)
	// A concurrent group edit cannot be lost through a stale sandbox write.
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Update("group", "sandbox-China").Error)
	assert.ErrorContains(t, stale.UpdateSandboxQuota(common.USDToQuota(9), -1, nil), "changed concurrently")
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Update("group", "sandbox").Error)

	// Explicit empty binding only clears a zero balance, and zero normal cap
	// remains an explicit value rather than becoming the creation default.
	require.NoError(t, model.AdjustTokenGiftQuota(token.Id, admin.Id, admin.Role, -after.GiftQuota, "remove before unbinding"))
	body["gift_group"] = ""
	response = performSandboxRequest(t, router, http.MethodPut, "/api/sandbox/token/self", body, headers)
	require.True(t, decodeSandboxResponse(t, response).Success, response.Body.String())
	after, err = model.GetTokenById(token.Id)
	require.NoError(t, err)
	assert.Empty(t, after.GiftGroup)
	assert.Zero(t, after.RemainQuota)
	assert.Equal(t, common.USDToQuota(0.5), after.GiftUsedQuota)
}

func TestSandboxGiftControlPlaneAdjustment(t *testing.T) {
	setupSandboxControllerTest(t)
	router := newSandboxTestRouter()
	seedSandboxUser(t)
	createSandboxOrganizationForTest(t, router, "org-gift-control")
	tokenData := createSandboxTokenForTest(t, router, "org-gift-control", gin.H{"gift_group": "sandbox"})
	path := fmt.Sprintf("/api/sandbox/organizations/org-gift-control/tokens/%d/gift-quota", tokenData.TokenID)
	headers := map[string]string{"X-Sandbox-Secret": common.SandboxSecret}
	request := gin.H{"operation_id": "grant-1", "mode": "set", "amount_usd": 1.25, "reason": "root normal quota"}

	grant := performSandboxRequest(t, router, http.MethodPut, path, request, headers)
	require.Equal(t, http.StatusOK, grant.Code, grant.Body.String())
	grantResponse := decodeSandboxResponse(t, grant)
	require.True(t, grantResponse.Success, grantResponse.Message)
	var grantData struct {
		BalanceQuota int     `json:"balance_quota"`
		BalanceUSD   float64 `json:"balance_usd"`
		Replayed     bool    `json:"replayed"`
	}
	require.NoError(t, common.Unmarshal(grantResponse.Data, &grantData))
	assert.Equal(t, common.USDToQuota(1.25), grantData.BalanceQuota)
	assert.Equal(t, 1.25, grantData.BalanceUSD)
	assert.False(t, grantData.Replayed)

	retry := performSandboxRequest(t, router, http.MethodPut, path, request, headers)
	require.True(t, decodeSandboxResponse(t, retry).Success)
	require.NoError(t, common.Unmarshal(decodeSandboxResponse(t, retry).Data, &grantData))
	assert.True(t, grantData.Replayed)
	assert.Equal(t, common.USDToQuota(1.25), grantData.BalanceQuota)

	conflict := gin.H{"operation_id": "grant-1", "mode": "set", "amount_usd": 9, "reason": "changed payload"}
	assert.False(t, decodeSandboxResponse(t, performSandboxRequest(t, router, http.MethodPut, path, conflict, headers)).Success)
	precision := gin.H{"operation_id": "grant-fraction", "mode": "set", "amount_usd": 0.000001, "reason": "fractional internal quota"}
	assert.False(t, decodeSandboxResponse(t, performSandboxRequest(t, router, http.MethodPut, path, precision, headers)).Success)

	charge, err := model.ReserveTokenGift("sandbox-gift-control-pending", tokenData.TokenID, common.USDToQuota(0.5))
	require.NoError(t, err)
	clear := gin.H{"operation_id": "clear-1", "mode": "set", "amount_usd": 0, "reason": "expire sandbox gift balance"}
	cleared := performSandboxRequest(t, router, http.MethodPut, path, clear, headers)
	require.True(t, decodeSandboxResponse(t, cleared).Success, cleared.Body.String())
	require.NoError(t, model.CloseTokenGift(charge.ID, 0, true))
	token, err := model.GetTokenById(tokenData.TokenID)
	require.NoError(t, err)
	assert.Zero(t, token.GiftQuota, "an old asynchronous refund must not restore cleared gift balance")

	otherOrganization := createSandboxOrganizationForTest(t, router, "org-gift-control-other")
	_ = otherOrganization
	other := createSandboxTokenForTest(t, router, "org-gift-control-other", gin.H{"gift_group": "sandbox"})
	wrongOrgPath := fmt.Sprintf("/api/sandbox/organizations/org-gift-control/tokens/%d/gift-quota", other.TokenID)
	wrongOrg := performSandboxRequest(t, router, http.MethodPut, wrongOrgPath, gin.H{"operation_id": "wrong-org", "mode": "set", "amount_usd": 1, "reason": "wrong org"}, headers)
	assert.False(t, decodeSandboxResponse(t, wrongOrg).Success)

	missingSecret := performSandboxRequest(t, router, http.MethodPut, path, gin.H{"operation_id": "no-secret", "mode": "set", "amount_usd": 1, "reason": "missing secret"}, nil)
	assert.Equal(t, http.StatusUnauthorized, missingSecret.Code)
}

func TestSandboxOrganizationTokenStatus(t *testing.T) {
	setupSandboxControllerTest(t)
	router := newSandboxTestRouter()
	user := seedSandboxUser(t)
	headers := map[string]string{"X-Sandbox-Secret": common.SandboxSecret}
	const prefix = "/api/sandbox/organizations/"
	const missingID = "00000000-0000-4000-8000-000000000099"
	empty := createSandboxOrganizationForTest(t, router, "00000000-0000-4000-8000-000000000098")
	createSandboxOrganizationForTest(t, router, "00000000-0000-4000-8000-000000000097")
	var version string
	versionQuery := "SELECT VERSION()"
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		versionQuery = "SELECT sqlite_version()"
	}
	require.NoError(t, model.DB.Raw(versionQuery).Scan(&version).Error)
	t.Logf("database engine: %s %s", common.MainDatabaseType(), version)

	type statusCase struct {
		name, key, suffix string
		status            int
		expired           int64
		quota             int
		deleted           bool
		organization      string
		tokenID           int
	}
	cases := []statusCase{
		{name: "normal", key: "fixture-normal-1234", suffix: "1234", status: common.TokenStatusEnabled, expired: -1, quota: 20},
		{name: "disabled", key: "fixture-disabled-5678", suffix: "5678", status: common.TokenStatusDisabled, expired: -1, quota: 20},
		{name: "expired", key: "fixture-expired-9012", suffix: "9012", status: common.TokenStatusExpired, expired: 1, quota: 20},
		{name: "exhausted", key: "fixture-exhausted-3456", suffix: "3456", status: common.TokenStatusExhausted, expired: -1},
		{name: "enabled but past expiry", key: "fixture-stale-status-7890", suffix: "7890", status: common.TokenStatusEnabled, expired: 1},
		{name: "deleted", key: "fixture-deleted-1111", suffix: "1111", status: common.TokenStatusEnabled, expired: -1, deleted: true},
		{name: "empty key", key: "", suffix: "", status: common.TokenStatusEnabled, expired: -1},
		{name: "short key", key: "abc", suffix: "", status: common.TokenStatusDisabled, expired: -1},
		{name: "four character key", key: "abcd", suffix: "", status: common.TokenStatusEnabled, expired: -1},
		{name: "unicode suffix", key: "fixture-组界末号", suffix: "组界末号", status: common.TokenStatusEnabled, expired: -1},
	}
	for i := range cases {
		tc := &cases[i]
		tc.organization = fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
		org := createSandboxOrganizationForTest(t, router, tc.organization)
		token := model.Token{UserId: user.Id, Key: tc.key, Name: "legacy timestamp name", Status: tc.status,
			CreatedTime: 1700000000, AccessedTime: 1700000010, ExpiredTime: tc.expired, RemainQuota: tc.quota,
			UsedQuota: 7, GiftQuota: 9, GiftUsedQuota: 3, GiftGeneration: 5, Group: "sandbox-China", ModelLimits: "private-model"}
		require.NoError(t, model.DB.Create(&token).Error)
		tc.tokenID = token.Id
		require.NoError(t, model.DB.Create(&model.SandboxOrgToken{SandboxOrganizationId: org.ID, TokenId: token.Id}).Error)
		if tc.deleted {
			require.NoError(t, model.DB.Delete(&token).Error)
		}
	}
	// A matching name is never authority; another organization's association is
	// not considered even if its token has exactly the requested name.
	for _, orgID := range []string{missingID, empty.OrganizationID, cases[0].organization} {
		key := "fixture-unrelated-" + orgID
		token := model.Token{UserId: user.Id, Key: key, Name: orgID, Status: common.TokenStatusEnabled}
		require.NoError(t, model.DB.Create(&token).Error)
		if orgID == cases[0].organization {
			require.NoError(t, model.DB.Create(&model.SandboxOrgToken{SandboxOrganizationId: empty.ID, TokenId: token.Id}).Error)
		}
	}

	// Compare persisted non-secret fields before and after all reads, including
	// quotas, gift generation, access timestamps, deletion and associations.
	var beforeTokens, afterTokens []model.Token
	var beforeOrganizations, afterOrganizations []model.SandboxOrganization
	var beforeRelations, afterRelations []model.SandboxOrgToken
	var beforeUsers, afterUsers []model.User
	require.NoError(t, model.DB.Unscoped().Omit("key").Order("id").Find(&beforeTokens).Error)
	require.NoError(t, model.DB.Unscoped().Order("id").Find(&beforeOrganizations).Error)
	require.NoError(t, model.DB.Unscoped().Order("id").Find(&beforeRelations).Error)
	require.NoError(t, model.DB.Unscoped().Omit("password", "access_token").Order("id").Find(&beforeUsers).Error)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, includeDeleted := range []bool{false, true} {
				target := prefix + tc.organization + "/token-status?include_deleted=" + strconv.FormatBool(includeDeleted)
				recorder := performSandboxRequest(t, router, http.MethodGet, target, nil, headers)
				require.Equal(t, http.StatusOK, recorder.Code)
				assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
				response := decodeSandboxResponse(t, recorder)
				require.True(t, response.Success)
				var data model.SandboxOrganizationTokenStatus
				require.NoError(t, common.Unmarshal(response.Data, &data))
				assert.Equal(t, !tc.deleted, data.Exists)
				assert.EqualValues(t, map[bool]int{true: 0, false: 1}[tc.deleted], data.UndeletedCount)
				if tc.deleted && !includeDeleted {
					assert.Empty(t, data.Items)
					assert.Zero(t, data.Total)
					continue
				}
				require.Len(t, data.Items, 1)
				item := data.Items[0]
				assert.Equal(t, tc.tokenID, item.TokenID)
				assert.Equal(t, tc.suffix, item.KeySuffix)
				require.NotNil(t, item.Status)
				assert.Equal(t, tc.status, *item.Status)
				require.NotNil(t, item.CreatedTime)
				assert.EqualValues(t, 1700000000, *item.CreatedTime)
				require.NotNil(t, item.Group)
				assert.Equal(t, "sandbox-China", *item.Group)
				assert.Equal(t, tc.deleted, item.Deleted)
				assert.False(t, item.RelationDeleted)
				assert.Equal(t, "sandbox", item.OwnerState)
				var fields map[string]any
				require.NoError(t, common.Unmarshal(response.Data, &fields))
				assert.Len(t, fields, 6)
				row := fields["items"].([]any)[0].(map[string]any)
				assert.Len(t, row, 8)
				for _, name := range []string{"token_id", "key_suffix", "status", "created_time", "group", "deleted", "relation_deleted", "owner_state"} {
					assert.Contains(t, row, name)
				}
				if tc.key != "" {
					assert.NotContains(t, recorder.Body.String(), tc.key)
				}
				assert.NotContains(t, recorder.Body.String(), common.SandboxSecret)
				assert.NotContains(t, recorder.Body.String(), "private-model")
			}
		})
	}
	for _, organizationID := range []string{missingID, "00000000-0000-4000-8000-000000000097"} {
		response := decodeSandboxResponse(t, performSandboxRequest(t, router, http.MethodGet, prefix+organizationID+"/token-status", nil, headers))
		require.True(t, response.Success)
		assert.JSONEq(t, `{"exists":false,"undeleted_count":0,"total":0,"p":1,"size":100,"items":[]}`, string(response.Data))
	}
	require.NoError(t, model.DB.Unscoped().Order("id").Find(&afterOrganizations).Error)
	assert.Equal(t, beforeOrganizations, afterOrganizations)
	require.NoError(t, model.DB.Unscoped().Omit("key").Order("id").Find(&afterTokens).Error)
	require.NoError(t, model.DB.Unscoped().Order("id").Find(&afterRelations).Error)
	require.NoError(t, model.DB.Unscoped().Omit("password", "access_token").Order("id").Find(&afterUsers).Error)
	assert.Equal(t, beforeTokens, afterTokens)
	assert.Equal(t, beforeRelations, afterRelations)
	assert.Equal(t, beforeUsers, afterUsers)

	for _, suffix := range []string{"not-a-uuid/token-status", "1/token-status", "00000000000040008000000000000001/token-status",
		cases[0].organization + "/token-status?include_deleted=yes", cases[0].organization + "/token-status?include_deleted=",
		cases[0].organization + "/token-status?p=0", cases[0].organization + "/token-status?p=1000001",
		cases[0].organization + "/token-status?size=101", cases[0].organization + "/token-status?size=no"} {
		recorder := performSandboxRequest(t, router, http.MethodGet, prefix+suffix, nil, headers)
		assert.Equal(t, http.StatusBadRequest, recorder.Code, suffix)
		assert.False(t, decodeSandboxResponse(t, recorder).Success)
	}
	// A failed database never masquerades as an absent organization. Missing or
	// wrong secrets must be rejected even with an invalid UUID and broken DB.
	originalDB := model.DB
	brokenDB, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "empty.db")), &gorm.Config{})
	require.NoError(t, err)
	model.DB = brokenDB
	defer func() { model.DB = originalDB }()
	connection, err := brokenDB.DB()
	require.NoError(t, err)
	defer connection.Close()
	for _, secret := range []string{"", "wrong-secret"} {
		for _, organizationID := range []string{cases[0].organization, missingID, "invalid"} {
			recorder := performSandboxRequest(t, router, http.MethodGet, prefix+organizationID+"/token-status", nil,
				map[string]string{"X-Sandbox-Secret": secret, "Authorization": "Bearer sk-tenant-key"})
			assert.Equal(t, http.StatusUnauthorized, recorder.Code)
			assert.JSONEq(t, `{"success":false,"message":"invalid sandbox secret"}`, recorder.Body.String())
		}
	}
	recorder := performSandboxRequest(t, router, http.MethodGet, prefix+missingID+"/token-status", nil, headers)
	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.JSONEq(t, `{"success":false,"message":"sandbox token status query failed"}`, recorder.Body.String())
}

func TestSandboxOrganizationTokenStatusHistory(t *testing.T) {
	setupSandboxControllerTest(t)
	router := newSandboxTestRouter()
	user := seedSandboxUser(t)
	organization := createSandboxOrganizationForTest(t, router, "ABCDEF00-0000-4000-8000-000000000001")
	headers := map[string]string{"X-Sandbox-Secret": common.SandboxSecret}
	other := model.User{Username: "ordinary", AffCode: "ordinary", Status: common.UserStatusEnabled}
	deletedUser := model.User{Username: "old-sandbox", AffCode: "old-sandbox", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&other).Error)
	require.NoError(t, model.DB.Create(&deletedUser).Error)
	require.NoError(t, model.DB.Delete(&deletedUser).Error)
	var ids []int
	for i, owner := range []int{user.Id, other.Id, deletedUser.Id, 987654} {
		token := model.Token{UserId: owner, Key: fmt.Sprintf("fixture-history-%d-6789", i), Status: common.TokenStatusDisabled, Name: "old-timestamp-name"}
		require.NoError(t, model.DB.Create(&token).Error)
		ids = append(ids, token.Id)
		relation := model.SandboxOrgToken{SandboxOrganizationId: organization.ID, TokenId: token.Id}
		require.NoError(t, model.DB.Create(&relation).Error)
		if i == 0 {
			require.NoError(t, model.DB.Delete(&relation).Error)
		}
		if i == 1 {
			require.NoError(t, model.DB.Delete(&token).Error)
		}
	}
	const orphanID = 999999
	require.NoError(t, model.DB.Create(&model.SandboxOrgToken{SandboxOrganizationId: organization.ID, TokenId: orphanID}).Error)
	base := "/api/sandbox/organizations/" + organization.OrganizationID + "/token-status"
	for _, includeDeleted := range []bool{false, true} {
		var returned []model.SandboxTokenStatus
		for page := 1; page <= 6; page++ {
			target := fmt.Sprintf("%s?include_deleted=%t&p=%d&size=1", base, includeDeleted, page)
			recorder := performSandboxRequest(t, router, http.MethodGet, target, nil, headers)
			require.Equal(t, http.StatusOK, recorder.Code)
			response := decodeSandboxResponse(t, recorder)
			require.True(t, response.Success)
			var data model.SandboxOrganizationTokenStatus
			require.NoError(t, common.Unmarshal(response.Data, &data))
			assert.True(t, data.Exists, "later pages still report global existence")
			assert.EqualValues(t, 3, data.UndeletedCount, "historical conflicts must remain visible on every page")
			wantTotal := int64(4)
			if includeDeleted {
				wantTotal++
			}
			assert.Equal(t, wantTotal, data.Total)
			returned = append(returned, data.Items...)
		}
		wantIDs := []int{ids[0], ids[2], ids[3], orphanID}
		wantOwners := []string{"sandbox", "deleted_user", "missing_user", "missing_token"}
		if includeDeleted {
			wantIDs = []int{ids[0], ids[1], ids[2], ids[3], orphanID}
			wantOwners = []string{"sandbox", "non_sandbox", "deleted_user", "missing_user", "missing_token"}
		}
		require.Len(t, returned, len(wantIDs))
		for i := range returned {
			assert.Equal(t, wantIDs[i], returned[i].TokenID)
			assert.Equal(t, wantOwners[i], returned[i].OwnerState)
		}
		assert.True(t, returned[0].RelationDeleted)
		orphan := returned[len(returned)-1]
		assert.Nil(t, orphan.Status)
		assert.Nil(t, orphan.CreatedTime)
		assert.Nil(t, orphan.Group)
		assert.Empty(t, orphan.KeySuffix)
	}
	// Disabled sandbox owners remain inspectable without token authentication.
	require.NoError(t, model.DB.Model(&user).Update("status", common.UserStatusDisabled).Error)
	response := decodeSandboxResponse(t, performSandboxRequest(t, router, http.MethodGet, base, nil, headers))
	var data model.SandboxOrganizationTokenStatus
	require.NoError(t, common.Unmarshal(response.Data, &data))
	assert.Equal(t, "disabled_sandbox", data.Items[0].OwnerState)
	// Deleted organizations follow the existing scoped lookup: no visible data.
	require.NoError(t, model.DB.Delete(&model.SandboxOrganization{}, organization.ID).Error)
	response = decodeSandboxResponse(t, performSandboxRequest(t, router, http.MethodGet, base+"?include_deleted=true", nil, headers))
	require.True(t, response.Success)
	require.NoError(t, common.Unmarshal(response.Data, &data))
	assert.False(t, data.Exists)
	assert.Empty(t, data.Items)
	orphanOrganization := createSandboxOrganizationForTest(t, router, "00000000-0000-4000-8000-000000000088")
	require.NoError(t, model.DB.Create(&model.SandboxOrgToken{SandboxOrganizationId: orphanOrganization.ID, TokenId: orphanID + 1}).Error)
	response = decodeSandboxResponse(t, performSandboxRequest(t, router, http.MethodGet,
		"/api/sandbox/organizations/"+orphanOrganization.OrganizationID+"/token-status", nil, headers))
	require.True(t, response.Success)
	require.NoError(t, common.Unmarshal(response.Data, &data))
	assert.False(t, data.Exists)
	assert.Zero(t, data.UndeletedCount)
	assert.EqualValues(t, 1, data.Total)
	require.Len(t, data.Items, 1)
	assert.Equal(t, "missing_token", data.Items[0].OwnerState)
}
