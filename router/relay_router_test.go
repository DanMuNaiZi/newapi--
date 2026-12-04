package router

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanvasGrantSessionAndRelayBoundary(t *testing.T) {
	for _, database := range []struct{ name, env string }{
		{name: "sqlite"},
		{name: "mysql", env: "TEST_MYSQL_DSN"},
		{name: "postgres", env: "TEST_POSTGRES_DSN"},
	} {
		t.Run(database.name, func(t *testing.T) {
			dsn := "local"
			if database.env != "" {
				dsn = os.Getenv(database.env)
				if dsn == "" {
					t.Skip(database.env + " is not configured")
				}
			}
			setupRelayRouterTestDBWithDSN(t, dsn)
			exerciseCanvasGrant(t)
		})
	}
}

func exerciseCanvasGrant(t *testing.T) {
	t.Helper()
	require.NoError(t, i18n.Init())
	require.NoError(t, model.DB.AutoMigrate(&model.UserSession{}, &model.UserAccessToken{}, &model.AuditLog{}, &model.Option{}, &model.Channel{}))
	db := model.DB
	model.DB = model.DB.Begin()
	model.LOG_DB = model.DB
	require.NoError(t, model.DB.Error)
	t.Cleanup(func() {
		require.NoError(t, model.DB.Rollback().Error)
		model.DB = db
		model.LOG_DB = db
	})
	const origin = "https://canvas.example.test"
	t.Setenv("CANVAS_ORIGIN", origin)
	owner := model.User{Username: "canvas-owner", AffCode: "canvas-owner", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
	owner.Setting = `{"accept_unset_model_ratio_model":true}`
	other := model.User{Username: "canvas-other", AffCode: "canvas-other", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
	require.NoError(t, model.DB.Create(&owner).Error)
	require.NoError(t, model.DB.Create(&other).Error)
	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	pat := model.AccessTokenPrefix + suffix
	personalToken := model.UserAccessToken{Name: "canvas test", TokenHash: model.AccessTokenFingerprint(pat), TokenHint: model.AccessTokenHint(pat)}
	require.NoError(t, personalToken.SetScopes([]string{"profile:read"}))
	require.NoError(t, model.CreateUserAccessToken(owner.Id, &personalToken, service.AccessTokenMaxPerUser))
	ownerKey := model.Token{UserId: owner.Id, Key: "canvastestownerkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	otherKey := model.Token{UserId: other.Id, Key: "canvastestotherkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, model.DB.Create(&otherKey).Error)
	ownerSession, err := service.CreateLoginSession(owner.Id, "password", "127.0.0.1", "canvas test")
	require.NoError(t, err)

	engine := gin.New()
	SetApiRouter(engine)
	SetRelayRouter(engine)
	engine.GET("/v1/canvas-test", middleware.TokenAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"user_id":           c.GetInt("id"),
			"token_id":          c.GetInt("token_id"),
			"has_grant_header":  c.GetHeader("X-Canvas-Grant") != "",
			"has_authorization": c.GetHeader("Authorization") != "",
		})
	})
	engine.GET("/other/canvas-test", middleware.TokenAuth(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	send := func(method, path, auth, grant string, extra ...string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, nil)
		if auth != "" {
			request.Header.Set("Authorization", "Bearer "+auth)
		}
		if grant != "" {
			request.Header.Add("X-Canvas-Grant", grant)
		}
		for index := 0; index < len(extra); index += 2 {
			request.Header.Add(extra[index], extra[index+1])
		}
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		return recorder
	}

	type grantResponse struct {
		Success bool `json:"success"`
		Data    struct {
			Token     string `json:"token"`
			UserID    int    `json:"user_id"`
			Origin    string `json:"origin"`
			ExpiresAt int64  `json:"expires_at"`
		} `json:"data"`
	}
	issue := func() grantResponse {
		recorder := send(http.MethodPost, "/api/user/canvas/grant", ownerSession.AccessToken, "")
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
		var result grantResponse
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
		require.True(t, result.Success)
		require.NotEmpty(t, result.Data.Token)
		assert.Equal(t, owner.Id, result.Data.UserID)
		assert.Equal(t, origin, result.Data.Origin)
		assert.InDelta(t, time.Now().Add(5*time.Minute).Unix(), result.Data.ExpiresAt, 2)
		return result
	}
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodPost, "/api/user/canvas/grant", "", "").Code)
	patResponse := send(http.MethodPost, "/api/user/canvas/grant", pat, "")
	assert.Equal(t, http.StatusForbidden, patResponse.Code)
	assert.Contains(t, patResponse.Body.String(), "AUTH_SESSION_REQUIRED")
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodPost, "/api/user/canvas/grant", ownerSession.AccessToken, "", "Authorization", "Bearer "+pat).Code)
	preview, _, err := service.IssueUserPreviewToken(owner.Id, other.Id, time.Now())
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, send(http.MethodPost, "/api/user/canvas/grant", ownerSession.AccessToken, "", "New-Api-User-Preview", preview).Code)

	for _, invalidOrigin := range []string{
		"", "http://canvas.example.test", "https://canvas.example.test/path", "https://canvas.example.test#",
		"https://user@canvas.example.test", "https://*.example.test", "https://canvas.example.test:65536", "https://.",
	} {
		t.Setenv("CANVAS_ORIGIN", invalidOrigin)
		status := send(http.MethodGet, "/api/status", "", "")
		require.Equal(t, http.StatusOK, status.Code)
		assert.NotContains(t, status.Body.String(), "canvas_origin", invalidOrigin)
	}
	assert.Equal(t, http.StatusNotFound, send(http.MethodPost, "/api/user/canvas/grant", ownerSession.AccessToken, "").Code)
	for _, validOrigin := range []string{"http://localhost:4848", "http://127.0.0.1:4848", "http://[::1]:4848", origin} {
		t.Setenv("CANVAS_ORIGIN", validOrigin)
		status := send(http.MethodGet, "/api/status", "", "")
		require.Equal(t, http.StatusOK, status.Code)
		assert.Contains(t, status.Body.String(), validOrigin)
	}

	noModel := issue().Data.Token
	require.NoError(t, model.DB.Create(&ownerKey).Error)
	channel := model.Channel{Name: "canvas-gateway", Type: 1, Key: "fixture", Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-4o"}
	require.NoError(t, model.DB.Create(&channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: "gpt-4o", ChannelId: channel.Id, Enabled: true}).Error)
	emptyGroup := model.Token{UserId: owner.Id, Key: "canvasemptygroupkey", Group: "canvas-empty", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, model.DB.Create(&emptyGroup).Error)
	limited := model.Token{UserId: owner.Id, Key: "canvaslimitedkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, ModelLimitsEnabled: true, ModelLimits: "unavailable-model"}
	require.NoError(t, model.DB.Create(&limited).Error)
	disabled := model.Token{UserId: owner.Id, Key: "canvastestdisabledkey", Status: common.TokenStatusDisabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, model.DB.Create(&disabled).Error)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/v1/models", "", noModel).Code)

	issued := issue()
	grant := issued.Data.Token
	modelList := send(http.MethodGet, "/v1/models", "", grant)
	require.Equal(t, http.StatusOK, modelList.Code)
	assert.Contains(t, modelList.Body.String(), `"id":"gpt-4o"`)
	introspection := send(http.MethodPost, "/api/canvas/introspect", grant, "")
	require.Equal(t, http.StatusOK, introspection.Code, introspection.Body.String())
	assert.Contains(t, introspection.Header().Get("Cache-Control"), "no-store")
	var inspected grantResponse
	require.NoError(t, common.Unmarshal(introspection.Body.Bytes(), &inspected))
	assert.True(t, inspected.Success)
	assert.Equal(t, issued.Data.UserID, inspected.Data.UserID)
	assert.Equal(t, issued.Data.Origin, inspected.Data.Origin)
	assert.Equal(t, issued.Data.ExpiresAt, inspected.Data.ExpiresAt)
	assert.Empty(t, inspected.Data.Token)

	got := send(http.MethodGet, "/v1/canvas-test", "", grant)
	require.Equal(t, http.StatusOK, got.Code, got.Body.String())
	assert.JSONEq(t, fmt.Sprintf(`{"user_id":%d,"token_id":%d,"has_grant_header":false,"has_authorization":false}`, owner.Id, ownerKey.Id), got.Body.String())
	for _, path := range []string{"/v1/models", "/v1beta/models"} {
		assert.Equal(t, http.StatusOK, send(http.MethodGet, path, "", grant).Code, path)
	}
	assert.Equal(t, http.StatusOK, send(http.MethodGet, "/v1/models", ownerKey.Key, "").Code)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/v1/models", grant, "").Code)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/api/user/self", grant, "").Code)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/other/canvas-test", "", grant).Code)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/v1/models", otherKey.Key, grant).Code)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/v1/models?key="+otherKey.Key, "", grant).Code)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/v1/models", "", grant, "x-api-key", otherKey.Key).Code)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/v1/models", "", grant, "X-Canvas-Grant", grant).Code)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/v1/models", "", grant, "Upgrade", "websocket").Code)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodPost, "/api/canvas/introspect", ownerSession.AccessToken, "").Code)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodPost, "/api/canvas/introspect", grant, grant).Code)

	const tokenPrefix = "canvas_grant_"
	raw, ok := strings.CutPrefix(grant, tokenPrefix)
	require.True(t, ok)
	for _, tc := range []struct {
		name   string
		field  string
		value  any
		method jwt.SigningMethod
		typ    string
	}{
		{name: "wrong audience", field: "aud", value: []string{"https://elsewhere.example.test"}},
		{name: "wrong purpose", field: "token_use", value: "access"},
		{name: "wrong type", typ: "JWT"},
		{name: "expired", field: "exp", value: time.Now().Add(-time.Second).Unix()},
		{name: "not active yet", field: "nbf", value: time.Now().Add(time.Minute).Unix()},
		{name: "unexpected algorithm", method: jwt.SigningMethodHS384},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := jwt.MapClaims{}
			_, _, err := jwt.NewParser().ParseUnverified(raw, claims)
			require.NoError(t, err)
			if tc.field != "" {
				claims[tc.field] = tc.value
			}
			method := tc.method
			if method == nil {
				method = jwt.SigningMethodHS256
			}
			signer := hmac.New(sha256.New, []byte(common.SessionSecret))
			_, err = signer.Write([]byte("new-api/auth/canvas_grant/v1"))
			require.NoError(t, err)
			fixture := jwt.NewWithClaims(method, claims)
			fixture.Header["typ"] = "canvas-grant+jwt"
			if tc.typ != "" {
				fixture.Header["typ"] = tc.typ
			}
			invalid, err := fixture.SignedString(signer.Sum(nil))
			require.NoError(t, err)
			assert.Equal(t, http.StatusUnauthorized, send(http.MethodPost, "/api/canvas/introspect", tokenPrefix+invalid, "").Code)
		})
	}
	require.NoError(t, model.DB.Model(&ownerKey).Update("allow_ips", "192.0.2.155").Error)
	assert.Equal(t, http.StatusForbidden, send(http.MethodGet, "/v1/models", "", grant).Code)
	require.NoError(t, model.DB.Model(&ownerKey).Update("allow_ips", "").Error)
	require.NoError(t, model.DB.Model(&ownerKey).Update("status", common.TokenStatusDisabled).Error)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/v1/models", "", grant).Code)
	require.NoError(t, model.DB.Model(&ownerKey).Update("status", common.TokenStatusEnabled).Error)
	require.NoError(t, model.DB.Model(&ownerKey).Update("user_id", other.Id).Error)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/v1/models", "", grant).Code)
	assert.Equal(t, http.StatusOK, send(http.MethodPost, "/api/canvas/introspect", grant, "").Code)
	revoked, err := model.RevokeUserSession(owner.Id, ownerSession.Session.SID, "canvas test logout")
	require.NoError(t, err)
	require.True(t, revoked)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodPost, "/api/canvas/introspect", grant, "").Code)
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/v1/models", "", grant).Code)
}

func TestListModelsSupportsOpenAIAndGeminiAuthentication(t *testing.T) {
	setupRelayRouterTestDB(t)

	user := model.User{
		Username: "models-user",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    100,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		UserId:         user.Id,
		Key:            "modelstestkey",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}).Error)

	engine := gin.New()
	SetRelayRouter(engine)

	tests := []struct {
		name           string
		path           string
		headerName     string
		expectedObject string
		expectedField  string
	}{
		{
			name:           "OpenAI bearer token",
			path:           "/v1/models",
			headerName:     "Authorization",
			expectedObject: "list",
			expectedField:  "data",
		},
		{
			name:          "Gemini API key header",
			path:          "/v1/models",
			headerName:    "x-goog-api-key",
			expectedField: "models",
		},
		{
			name:          "Gemini API key query",
			path:          "/v1/models?key=modelstestkey",
			expectedField: "models",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			if test.headerName != "" {
				value := "modelstestkey"
				if test.headerName == "Authorization" {
					value = "Bearer " + value
				}
				request.Header.Set(test.headerName, value)
			}

			engine.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusOK, recorder.Code)
			var payload map[string]any
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			assert.Contains(t, payload, test.expectedField)
			assert.NotContains(t, payload, "error")
			if test.expectedObject != "" {
				assert.Equal(t, test.expectedObject, payload["object"])
			}
		})
	}
}

func TestGeminiRelayHandsLongRunningPredictionToPluginRoute(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	user := model.User{Username: "veo-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{UserId: user.Id, Key: "veotestkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)

	engine := gin.New()
	SetRelayRouter(engine)
	source, err := plugins.Source("google")
	require.NoError(t, err)
	registry := jsplugin.NewRegistry()
	_, err = registry.RegisterFactory(source, jsplugin.Options{Key: "google"})
	require.NoError(t, err)
	// The plugin route authenticates as in production, then names itself.
	handlers := func(generation *jsplugin.RoutingGeneration, group jsplugin.RouteGroup) []gin.HandlerFunc {
		production := productionPluginRouteHandlers(generation, group)
		return []gin.HandlerFunc{production[0], production[1], production[2], func(c *gin.Context) {
			c.String(http.StatusOK, "plugin %s for user %d", group.Bindings[0].Plugin.Meta.Key, c.GetInt("id"))
		}}
	}
	require.NoError(t, registry.SetGenerationPreparer(newPluginGenerationBuilder(engine.Routes(), nil, handlers).prepare))
	require.Empty(t, registry.RoutingErrors())
	previousRegistry := defaultPluginDispatcher.registry
	defaultPluginDispatcher.registry = registry
	t.Cleanup(func() { defaultPluginDispatcher.registry = previousRegistry })
	engine.NoRoute(defaultPluginDispatcher.dispatch)

	for _, testCase := range []struct {
		method   string
		path     string
		toPlugin bool
	}{
		{method: http.MethodPost, path: "/v1beta/models/veo-3.1-generate-preview:predictLongRunning", toPlugin: true},
		{method: http.MethodGet, path: "/v1beta/models/veo-3.1-generate-preview/operations/task_sample", toPlugin: true},
		{method: http.MethodPost, path: "/v1beta/models/gemini-2.5-flash:generateContent"},
	} {
		t.Run(testCase.path, func(t *testing.T) {
			request := httptest.NewRequest(testCase.method, testCase.path, strings.NewReader(`{}`))
			request.Header.Set("x-goog-api-key", "veotestkey")
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)

			if testCase.toPlugin {
				assert.Equal(t, fmt.Sprintf("plugin google for user %d", user.Id), recorder.Body.String())
				return
			}
			// The relay looks for a Gemini channel serving the model; there is none.
			assert.Equal(t, http.StatusNotFound, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"code":"model_not_found"`)
		})
	}
}

func setupRelayRouterTestDB(t *testing.T) {
	t.Helper()
	setupRelayRouterTestDBWithDSN(t, "local")
}

func setupRelayRouterTestDBWithDSN(t *testing.T, dsn string) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	originalIsMasterNode := common.IsMasterNode
	originalRedisEnabled := common.RedisEnabled
	originalSQLitePath := common.SQLitePath
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalSQLDSN, hadSQLDSN := os.LookupEnv("SQL_DSN")

	common.IsMasterNode = false
	common.RedisEnabled = false
	common.SQLitePath = fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, os.Setenv("SQL_DSN", dsn))
	require.NoError(t, model.InitDB())
	model.LOG_DB = model.DB
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.Ability{}))

	t.Cleanup(func() {
		if sqlDB, err := model.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		common.IsMasterNode = originalIsMasterNode
		common.RedisEnabled = originalRedisEnabled
		common.SQLitePath = originalSQLitePath
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		if hadSQLDSN {
			require.NoError(t, os.Setenv("SQL_DSN", originalSQLDSN))
		} else {
			require.NoError(t, os.Unsetenv("SQL_DSN"))
		}
	})
}
