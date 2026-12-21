package router

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// accessTokenExemptRoutes are /api routes that never reach dashboard
// authentication, so a personal access token has no rule to satisfy there.
var accessTokenExemptRoutes = []string{
	// Anonymous pages and setup.
	"GET /api/setup",
	"POST /api/setup",
	"GET /api/status",
	"GET /api/uptime/status",
	"GET /api/notice",
	"GET /api/user-agreement",
	"GET /api/privacy-policy",
	"GET /api/about",
	"GET /api/home_page_content",
	"GET /api/ratio_config",
	"GET /api/user/groups",

	// Anonymous account entry points.
	"GET /api/verification",
	"GET /api/reset_password",
	"POST /api/user/reset",
	"POST /api/user/register",
	"GET /api/user/login/encryption-key",
	"POST /api/user/login",
	"POST /api/user/login/2fa",
	"POST /api/user/login/verify",
	"POST /api/user/login/passkey/begin",
	"POST /api/user/login/passkey/finish",
	"POST /api/user/passkey/login/begin",
	"POST /api/user/passkey/login/finish",
	"GET /api/oauth/wechat",
	"GET /api/oauth/telegram/login",
	"GET /api/oauth/telegram/bind/:flow_token",

	// Browser session cookie endpoints.
	"POST /api/user/auth/refresh",
	"POST /api/user/auth/logout",

	// Payment callbacks.
	"POST /api/stripe/webhook",
	"POST /api/creem/webhook",
	"POST /api/waffo/webhook",
	"POST /api/waffo-pancake/webhook/:env",
	"GET /api/user/epay/notify",
	"POST /api/user/epay/notify",
	"GET /api/subscription/epay/notify",
	"POST /api/subscription/epay/notify",
	"GET /api/subscription/epay/return",
	"POST /api/subscription/epay/return",

	// API key authentication (TokenAuthReadOnly).
	"GET /api/usage/token/",
	"GET /api/log/token",
	"GET /api/log/token/query",
	"GET /api/sandbox/log/self",
	"GET /api/sandbox/usage/token/",

	// API key plus dedicated sandbox shared-secret authentication.
	"PUT /api/sandbox/token/self",
	"DELETE /api/sandbox/token/self",

	// Dedicated sandbox shared-secret authentication.
	"POST /api/sandbox/organizations",
	"GET /api/sandbox/organizations/:organization_id/token-status",
	"POST /api/sandbox/organizations/:organization_id/tokens",
	"PUT /api/sandbox/organizations/:organization_id/tokens/:token_id/gift-quota",
}

// accessTokenHelperRoutes are declared through handlePermissionRoute outside
// channelPermissionRoutes.
var accessTokenHelperRoutes = map[string]authz.Permission{
	"GET /api/task_plugin_options": authz.TaskPluginBind,
	"GET /api/audit":               authz.AuditRead,
}

func newAccessTokenScopeTestEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	// A permission route that is also in the static table panics here.
	require.NotPanics(t, func() {
		SetApiRouter(engine)
		SetDashboardRouter(engine)
		SetRelayRouter(engine)
		SetTaskPluginProtocolRouter(engine)
		SetVideoRouter(engine)
		SetTaskRouter(engine)
	})
	return engine
}

func TestAccessTokenRouteRulesCoverEveryDashboardRoute(t *testing.T) {
	engine := newAccessTokenScopeTestEngine(t)
	exempt := map[string]bool{}
	for _, key := range accessTokenExemptRoutes {
		exempt[key] = true
	}
	registered := map[string]bool{}
	panel := map[string]bool{}
	for _, route := range engine.Routes() {
		if !strings.HasPrefix(route.Path, "/api/") && !strings.HasPrefix(route.Path, "/pg/") {
			continue
		}
		key := route.Method + " " + route.Path
		registered[key] = true
		if !exempt[key] {
			panel[key] = true
		}
	}
	for _, key := range accessTokenExemptRoutes {
		assert.True(t, registered[key], "exempt route %s is no longer registered", key)
	}

	declared := map[string]int{}
	for _, key := range middleware.AccessTokenRouteRuleKeys() {
		declared[key]++
	}
	for key := range panel {
		assert.Equal(t, 1, declared[key], "panel route %s must be declared exactly once", key)
	}
	for key := range declared {
		assert.True(t, panel[key], "declared route %s is not a registered panel route", key)
	}

	permissionRoutes := map[string]authz.Permission{}
	for _, route := range channelPermissionRoutes {
		permissionRoutes[route.method+" "+joinPaths("/api/channel", route.path)] = route.permission
	}
	for key, permission := range accessTokenHelperRoutes {
		permissionRoutes[key] = permission
	}
	for key, permission := range permissionRoutes {
		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, key)
		assert.Equal(t, "scope", rule.Kind(), key)
		assert.Equal(t, service.AccessTokenScopeOf(permission), rule.Scope(), key)
	}
}

func TestSandboxOrganizationTokenStatusRegisteredRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalDB, originalLogDB := model.DB, model.LOG_DB
	originalSecret, originalSessionSecret := common.SandboxSecret, common.SessionSecret
	originalRedis := common.RedisEnabled
	originalPath, originalMaster := common.SQLitePath, common.IsMasterNode
	originalMainType, originalLogType := common.MainDatabaseType(), common.LogDatabaseType()
	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "")
	common.SQLitePath = filepath.Join(t.TempDir(), "sandbox-route.db")
	common.IsMasterNode = true
	common.SandboxSecret, common.SessionSecret = "route-secret-fixture", "route-session-fixture"
	common.RedisEnabled = false
	require.NoError(t, model.InitDB())
	db := model.DB
	model.LOG_DB = db
	t.Cleanup(func() {
		model.DB, model.LOG_DB = originalDB, originalLogDB
		common.SandboxSecret, common.SessionSecret = originalSecret, originalSessionSecret
		common.RedisEnabled = originalRedis
		common.SQLitePath, common.IsMasterNode = originalPath, originalMaster
		common.SetDatabaseTypes(originalMainType, originalLogType)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, sqlDB.Close())
	})
	const organizationID = "b89d7eaa-831a-44ac-a9d4-7ef8bfcc0001"
	organization := model.SandboxOrganization{OrganizationID: organizationID}
	require.NoError(t, db.Create(&organization).Error)
	pat := model.AccessTokenPrefix + "route-pat-fixture"
	admin := model.User{Username: "route-admin", AffCode: "route-admin", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&admin).Error)
	require.NoError(t, db.Create(&model.UserAccessToken{UserId: admin.Id, Name: "route-pat", TokenHash: model.AccessTokenFingerprint(pat), Scopes: `["token:read"]`}).Error)
	token := model.Token{UserId: admin.Id, Key: "route-tenant-key-fixture", Name: organizationID, Status: common.TokenStatusDisabled}
	require.NoError(t, db.Create(&token).Error)
	require.NoError(t, db.Create(&model.SandboxOrgToken{SandboxOrganizationId: organization.Id, TokenId: token.Id}).Error)
	jwt, _, err := service.IssueAccessToken(service.AuthIdentity{UserID: admin.Id, SessionID: "admin-session-fixture", UserAuthVersion: 1, SessionVersion: 1})
	require.NoError(t, err)
	// No SQL at all may precede secret verification, including dashboard PAT
	// lookup/cache updates. Even a supplied dashboard credential is ignored.
	var queries int
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("sandbox-count-query", func(*gorm.DB) { queries++ }))
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("sandbox-count-raw", func(*gorm.DB) { queries++ }))
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("sandbox-count-row", func(*gorm.DB) { queries++ }))
	for _, callback := range []func(string, func(*gorm.DB)) error{
		db.Callback().Create().Before("gorm:create").Register,
		db.Callback().Update().Before("gorm:update").Register,
		db.Callback().Delete().Before("gorm:delete").Register,
	} {
		require.NoError(t, callback("sandbox-forbid-write", func(tx *gorm.DB) {
			t.Error("internal status lookup attempted a database write")
			tx.AddError(gorm.ErrInvalidTransaction)
		}))
	}
	engine := gin.New()
	SetApiRouter(engine)
	target := "/api/sandbox/organizations/" + organizationID + "/token-status"
	for _, credential := range []string{"", "sk-" + token.Key, pat, jwt} {
		for _, secret := range []string{"", "incorrect", common.SandboxSecret} {
			request := httptest.NewRequest(http.MethodGet, target, nil)
			if credential != "" {
				request.Header.Set("Authorization", "Bearer "+credential)
			}
			request.Header.Set("X-Sandbox-Secret", secret)
			queries = 0
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)
			if secret != common.SandboxSecret {
				assert.Equal(t, http.StatusUnauthorized, recorder.Code)
				assert.Zero(t, queries, "unauthenticated requests must not query organization or credential data")
				assert.JSONEq(t, `{"success":false,"message":"invalid sandbox secret"}`, recorder.Body.String())
				continue
			}
			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"exists":true`)
			assert.Contains(t, recorder.Body.String(), `"owner_state":"non_sandbox"`)
			assert.NotContains(t, recorder.Body.String(), token.Key)
			assert.NotContains(t, recorder.Body.String(), pat)
			assert.NotContains(t, recorder.Body.String(), jwt)
			assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
		}
	}
	common.SandboxSecret = ""
	request := httptest.NewRequest(http.MethodGet, target, nil)
	request.Header.Set("X-Sandbox-Secret", "route-secret-fixture")
	queries = 0
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.Zero(t, queries)
}

func TestAccessTokenCatalogCoversEveryPermission(t *testing.T) {
	catalog := service.AccessTokenCatalog(1, common.RoleRootUser)
	scopes := map[string]bool{}
	resources := map[string]int{}
	for _, group := range catalog {
		for _, resource := range group.Resources {
			resources[resource.Resource]++
			for _, action := range resource.Actions {
				scopes[resource.Resource+":"+action.Action] = true
			}
		}
	}
	for _, permission := range authz.AllPermissions() {
		assert.True(t, scopes[service.AccessTokenScopeOf(permission)], "root catalog lacks %s", service.AccessTokenScopeOf(permission))
	}
	for resource, count := range resources {
		assert.Equal(t, 1, count, "resource %s appears in more than one catalog entry", resource)
	}
}

func TestAccessTokenVerificationScopesAreAllListed(t *testing.T) {
	files, err := filepath.Glob("../service/*.go")
	require.NoError(t, err)
	fileSet := token.NewFileSet()
	var scopes []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fileSet, file, nil, 0)
		require.NoError(t, err)
		for _, declaration := range parsed.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.CONST {
				continue
			}
			for _, spec := range general.Specs {
				value := spec.(*ast.ValueSpec)
				for i, name := range value.Names {
					if !strings.HasPrefix(name.Name, "VerificationScope") || i >= len(value.Values) {
						continue
					}
					literal, ok := value.Values[i].(*ast.BasicLit)
					require.True(t, ok, name.Name)
					scope, err := strconv.Unquote(literal.Value)
					require.NoError(t, err)
					scopes = append(scopes, scope)
				}
			}
		}
	}
	require.NotEmpty(t, scopes)
	for _, scope := range scopes {
		_, listed := service.AccessTokenVerificationScope(scope)
		assert.True(t, listed, "verification scope %s has no access token rule", scope)
	}
}
