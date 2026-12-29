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
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

	// The canvas backend presents its own short-lived grant here.
	"POST /api/canvas/introspect",
	"POST /api/canvas/internal/boards",
	"GET /api/canvas/internal/boards/:id/generations",
	"GET /api/canvas/internal/boards/:id/generations/:requestId",
	"GET /api/canvas/internal/boards/:id/models",
	"POST /api/canvas/internal/boards/:id/images/generations",
	"POST /api/canvas/internal/boards/:id/images/edits",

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
}

// accessTokenHelperRoutes are declared through handlePermissionRoute outside
// channelPermissionRoutes.
var accessTokenHelperRoutes = map[string]authz.Permission{
	"GET /api/task_plugin_options":                         authz.TaskPluginBind,
	"GET /api/audit":                                       authz.AuditRead,
	"GET /api/request_plugin/instances":                    authz.TaskPluginBind,
	"POST /api/user/topup/manual-wechat/complete":          authz.UserQuota,
	"POST /api/subscription/admin/orders/:trade_no/expire": authz.SubscriptionOperate,
	"GET /api/lottery/admin/plans":                         authz.LotteryRead,
	"PATCH /api/lottery/admin/plans/:id":                   authz.LotteryWrite,
	"POST /api/lottery/admin/plans/:id/draw":               authz.LotteryOperate,
	"GET /api/public-pool/admin/reward-plans":              authz.PublicPoolWrite,
	"POST /api/referral-campaign/admin/events/:id/review":  authz.ReferralCampaignOperate,
	"PATCH /api/github-registration/whitelist/:id":         authz.OAuthWrite,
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

func TestDashboardPerfMetricsRequiresAdminReadAccess(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}, &model.PerfMetric{}, &model.CasbinRule{}, &model.AuthzRole{}))
	common.IsMasterNode = true // setupRelayRouterTestDB restores the previous setting
	require.NoError(t, authz.Init(model.DB))
	engine := gin.New()
	SetApiRouter(engine)
	for _, tc := range []struct {
		name, scope string
		role, want  int
	}{
		{"guest", "", 0, http.StatusUnauthorized},
		{"member", "log:read", common.RoleCommonUser, http.StatusForbidden},
		{"admin-profile", "profile:read", common.RoleAdminUser, http.StatusForbidden},
		{"admin-log", "log:read", common.RoleAdminUser, http.StatusOK},
		{"admin-report-denied", "log:read", common.RoleAdminUser, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/data/perf-metrics/summary", nil)
			if tc.role != 0 {
				user := model.User{Username: tc.name, AffCode: tc.name, Role: tc.role, Group: "default", Status: common.UserStatusEnabled}
				require.NoError(t, model.DB.Create(&user).Error)
				if tc.name == "admin-report-denied" {
					require.NoError(t, authz.SetUserPermissions(user.Id, authz.PermissionsMap{authz.ResourceReport: {authz.ActionRead: false}}))
				}
				suffix, err := common.GenerateRandomCharsKey(43)
				require.NoError(t, err)
				raw := model.AccessTokenPrefix + suffix
				token := model.UserAccessToken{Name: tc.name, TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
				require.NoError(t, token.SetScopes([]string{tc.scope}))
				require.NoError(t, model.CreateUserAccessToken(user.Id, &token, service.AccessTokenMaxPerUser))
				req.Header.Set("Authorization", "Bearer "+raw)
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			assert.Equal(t, tc.want, recorder.Code)
			assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
		})
	}
}

// A broad personal or management scope must never enable browser-only workflows.
func TestAccessTokenBrowserOnlyRoutesRequireLiveSession(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.UserSession{}, &model.Option{}, &model.AuditLog{}))
	require.NoError(t, model.EnsureLegacyAccessTokenRetireAt(time.Now().Unix()))
	legacy := "browser-only-legacy-root"
	root := model.User{Username: "browser-root", AffCode: "browser-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AccessToken: &legacy}
	member := model.User{Username: "browser-member", AffCode: "browser-member", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&root).Error)
	require.NoError(t, model.DB.Create(&member).Error)
	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	scoped := model.AccessTokenPrefix + suffix
	pat := model.UserAccessToken{Name: "test", TokenHash: model.AccessTokenFingerprint(scoped), TokenHint: model.AccessTokenHint(scoped)}
	require.NoError(t, pat.SetScopes([]string{"user:security", "wallet:write", "lottery:operate"}))
	require.NoError(t, model.CreateUserAccessToken(root.Id, &pat, service.AccessTokenMaxPerUser))
	engine := gin.New()
	SetApiRouter(engine)
	preview := "/api/user/" + strconv.Itoa(member.Id) + "/preview"
	for _, key := range []string{"POST /api/user/:id/preview", "POST /api/public-pool/contributions", "POST /api/lottery/results/:id/claim", "GET /api/usage-rankings"} {
		rule, declared := middleware.AccessTokenRouteRule(key)
		require.True(t, declared, key)
		assert.Equal(t, "session", rule.Kind(), key)
	}
	for _, raw := range []string{scoped, legacy} {
		for _, path := range []string{preview, "/api/public-pool/contributions", "/api/lottery/results/1/claim"} {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.Header.Set("Authorization", "Bearer "+raw)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			assert.Equal(t, http.StatusForbidden, w.Code, path)
			assert.Contains(t, w.Body.String(), `"code":"AUTH_SESSION_REQUIRED"`, path)
		}
	}
	for _, test := range []struct {
		userID, want int
	}{{member.Id, http.StatusForbidden}, {root.Id, http.StatusOK}} {
		session, err := service.CreateLoginSession(test.userID, "password", "127.0.0.1", "route-test")
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, preview, nil)
		req.Header.Set("Authorization", "Bearer "+session.AccessToken)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, test.want, w.Code, w.Body.String())
		if test.userID == root.Id {
			assert.Contains(t, w.Body.String(), `"token":`)
			_, err := model.RevokeUserSession(root.Id, session.Session.SID, "route-test")
			require.NoError(t, err)
			w = httptest.NewRecorder()
			engine.ServeHTTP(w, req.Clone(req.Context()))
			assert.Equal(t, http.StatusUnauthorized, w.Code)
		}
	}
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

func TestGlobalErrorApprovalAndPermissions(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}, &model.Channel{}, &model.ChannelErrorRecord{}, &model.CasbinRule{}, &model.AuthzRole{}, &model.Option{}, &model.SystemTask{}))
	common.IsMasterNode = true
	require.NoError(t, authz.Init(model.DB))
	engine := gin.New()
	SetApiRouter(engine)
	user := model.User{Username: "error-reviewer", AffCode: "reviewer", Role: common.RoleAuthorizedAdmin, Group: "default", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&user).Error)
	grant := func(diagnostics bool) {
		require.NoError(t, authz.SetUserPermissionsForRole(user.Id, user.Role, authz.PermissionsMap{
			authz.ResourceSystemSettings: {authz.ActionRead: true, authz.ActionWrite: true},
			authz.ResourceUsageLog:       {authz.ActionRead: true, authz.ActionUpstreamErrorView: diagnostics},
		}))
	}
	grant(true)
	newToken := func(permissions ...authz.Permission) string {
		var scopes []string
		for _, permission := range permissions {
			scopes = append(scopes, service.AccessTokenScopeOf(permission))
		}
		suffix, err := common.GenerateRandomCharsKey(43)
		require.NoError(t, err)
		raw := model.AccessTokenPrefix + suffix
		pat := model.UserAccessToken{Name: "reviewer", TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
		require.NoError(t, pat.SetScopes(scopes))
		require.NoError(t, model.CreateUserAccessToken(user.Id, &pat, service.AccessTokenMaxPerUser))
		return raw
	}
	input := model.ChannelErrorRecordInput{ChannelID: 235, RequestModel: "model-a", ErrorType: "openai_error", ErrorCode: "session_history_unverified", UpstreamStatusCode: 403, SampleMessage: "original sample"}
	record, err := model.UpsertChannelErrorRecord(input)
	require.NoError(t, err)
	key, _ := record.GroupKey()
	const path = "/api/option/upstream_errors"
	const publish = `{"mode":"sample","message":"original sample","status_code":409}`
	request := func(raw, body string, expected int) string {
		method, url := http.MethodGet, path
		if body != "" {
			method, url = http.MethodPut, path+"/"+key
		}
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+raw)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, expected, w.Code, w.Body.String())
		if expected == http.StatusOK {
			require.Contains(t, w.Body.String(), `"success":true`)
			assert.Contains(t, w.Header().Get("Cache-Control"), "no-store")
		} else {
			assert.NotContains(t, w.Body.String(), "original sample")
		}
		return w.Body.String()
	}
	settings := newToken(authz.SystemSettingsRead, authz.SystemSettingsWrite)
	reader := newToken(authz.SystemSettingsRead, authz.UsageLogUpstreamErrorView)
	editor := newToken(authz.SystemSettingsRead, authz.SystemSettingsWrite, authz.UsageLogUpstreamErrorView)
	request(settings, "", 403)
	request(settings, publish, 403)
	assert.Contains(t, request(reader, "", 200), "original sample")
	request(reader, publish, 403)
	grant(false)
	request(editor, "", 403)
	request(editor, publish, 403)
	grant(true)
	request(editor, `{"mode":"original","status_code":403,"message":"test"}`, 400)
	request(editor, `{"mode":"custom","status_code":200,"message":"test"}`, 400)
	request(editor, publish, 200)
	input.ChannelID, input.RequestModel, input.SampleMessage = 243, "model-b", "changed sample"
	_, err = model.UpsertChannelErrorRecord(input)
	require.NoError(t, err)
	request(editor, publish, 409)
	assert.Equal(t, "original sample", model.CurrentUpstreamErrorRule(key).Message)
	assert.Contains(t, request(editor, "", 200), `"channel_count":2`)
	require.NoError(t, model.DB.Where("channel_id IN ?", []int{235, 243}).Delete(&model.ChannelErrorRecord{}).Error)
	assert.Contains(t, request(editor, "", 200), `"configurable":false`)
	request(editor, `{"mode":"inherit"}`, 200)
	assert.Equal(t, "inherit", model.CurrentUpstreamErrorRule(key).Mode)
	var audit []model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", "upstream_error.display.update").Find(&audit).Error)
	require.Len(t, audit, 2)
	encoded, err := common.Marshal(audit)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "original sample")
}

func TestChannelErrorDiagnosticsRequirePermissionAndTokenScope(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}, &model.Channel{}, &model.ChannelErrorRecord{}, &model.CasbinRule{}, &model.AuthzRole{}))
	common.IsMasterNode = true
	require.NoError(t, authz.Init(model.DB))
	engine := gin.New()
	SetApiRouter(engine)
	user := model.User{Username: "channel-diagnostics", AffCode: "channel-diag", Role: common.RoleAdminUser, Group: "default", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(&user).Error)
	channel := model.Channel{Name: "diagnostic-channel", Key: "fixture"}
	require.NoError(t, model.DB.Create(&channel).Error)
	record, err := model.UpsertChannelErrorRecord(model.ChannelErrorRecordInput{ChannelID: channel.Id, SampleMessage: "internal maintenance", UpstreamStatusCode: 502, FinalStatusCode: 502})
	require.NoError(t, err)
	endpoint := "/api/channel/" + strconv.Itoa(channel.Id) + "/errors"
	for _, scoped := range []bool{false, true} {
		scopes := []string{service.AccessTokenScopeOf(authz.ChannelRead), service.AccessTokenScopeOf(authz.ChannelWrite)}
		if scoped {
			scopes = append(scopes, service.AccessTokenScopeOf(authz.UsageLogUpstreamErrorView))
		}
		suffix, err := common.GenerateRandomCharsKey(43)
		require.NoError(t, err)
		raw := model.AccessTokenPrefix + suffix
		pat := model.UserAccessToken{Name: "diagnostics", TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
		require.NoError(t, pat.SetScopes(scopes))
		require.NoError(t, model.CreateUserAccessToken(user.Id, &pat, service.AccessTokenMaxPerUser))
		for _, granted := range []bool{true, false} {
			require.NoError(t, authz.SetUserPermissions(user.Id, authz.PermissionsMap{authz.ResourceUsageLog: {authz.ActionUpstreamErrorView: granted}}))
			for _, method := range []string{http.MethodGet, http.MethodPut} {
				path := endpoint
				if method == http.MethodPut {
					path += "/" + strconv.FormatUint(uint64(record.ID), 10) + "/display"
				}
				req := httptest.NewRequest(method, path, strings.NewReader(`{"display_mode":"generic"}`))
				req.Header.Set("Authorization", "Bearer "+raw)
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				engine.ServeHTTP(w, req)
				if scoped && granted {
					require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					assert.Contains(t, w.Header().Get("Cache-Control"), "no-store")
					require.Contains(t, w.Body.String(), `"success":true`)
					if method == http.MethodGet {
						assert.Contains(t, w.Body.String(), "internal maintenance")
					}
				} else {
					assert.Equal(t, http.StatusForbidden, w.Code)
					assert.NotContains(t, w.Body.String(), "internal maintenance")
				}
			}
		}
	}
}
