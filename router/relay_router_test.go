package router

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCanvasGrantSessionAndRelayBoundary(t *testing.T) {
	runCanvasDatabaseTests(t, exerciseCanvasGrant)
}

func TestCanvasBoardSharingPermissions(t *testing.T) {
	runCanvasDatabaseTests(t, exerciseCanvasBoardSharing)
}

func runCanvasDatabaseTests(t *testing.T, exercise func(*testing.T)) {
	t.Helper()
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
			exercise(t)
		})
	}
}

func beginCanvasTest(t *testing.T, tables ...any) {
	t.Helper()
	require.NoError(t, i18n.Init())
	require.NoError(t, model.DB.AutoMigrate(&model.UserSession{}, &model.UserAccessToken{}, &model.AuditLog{}))
	require.NoError(t, model.DB.AutoMigrate(tables...))
	db := model.DB
	model.DB = model.DB.Begin()
	model.LOG_DB = model.DB
	require.NoError(t, model.DB.Error)
	t.Cleanup(func() {
		require.NoError(t, model.DB.Rollback().Error)
		model.DB = db
		model.LOG_DB = db
	})
}

func exerciseCanvasGrant(t *testing.T) {
	t.Helper()
	beginCanvasTest(t, &model.Option{}, &model.Channel{}, &model.Task{})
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
	SetTaskPluginProtocolRouter(engine)
	source, err := plugins.Source("xai")
	require.NoError(t, err)
	registry := jsplugin.NewRegistry()
	_, err = registry.RegisterFactory(source, jsplugin.Options{Key: "xai"})
	require.NoError(t, err)
	require.NoError(t, registry.SetGenerationPreparer(newPluginGenerationBuilder(engine.Routes(), nil, productionPluginRouteHandlers).prepare))
	require.Empty(t, registry.RoutingErrors())
	previousRegistry := defaultPluginDispatcher.registry
	defaultPluginDispatcher.registry = registry
	t.Cleanup(func() { defaultPluginDispatcher.registry = previousRegistry })
	engine.NoRoute(defaultPluginDispatcher.dispatch)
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

	t.Run("explicit model token", func(t *testing.T) {
		t.Setenv("CANVAS_INTERNAL_SECRET", "local-fixture-canvas-secret-1234567890123456")
		previousSelfUseMode := operation_setting.SelfUseModeEnabled
		previousGroups := setting.UserUsableGroups2JSONString()
		previousRatios := ratio_setting.GroupRatio2JSONString()
		previousPrices, err := common.Marshal(billing_setting.GetPluginBillingExprCopy())
		require.NoError(t, err)
		t.Cleanup(func() {
			operation_setting.SelfUseModeEnabled = previousSelfUseMode
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previousGroups))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousRatios))
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.PluginBillingExprOption: string(previousPrices)}))
			require.NoError(t, model.DB.Model(&owner).Update("setting", owner.Setting).Error)
		})
		operation_setting.SelfUseModeEnabled = false
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","muse-test":"Muse"}`))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"muse-test":1,"canvas-private":1}`))
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			billing_setting.PluginBillingExprOption: `{"muse::muse-image":"tier(\"image\", u(\"image_count\") * 0.01)","muse::muse-video":"tier(\"720p\", u(\"seconds\") * 0.1)"}`,
		}))
		museSetting := `{"task_plugin_key":"muse"}`
		for _, ch := range []*model.Channel{
			{Name: "canvas-muse-video", Group: "muse-test", Models: "muse-video,muse-video-2.0"},
			{Name: "canvas-muse-image", Group: "default", Models: "muse-image"},
		} {
			ch.Type = constant.ChannelTypeTaskPlugin
			ch.Key = "fixture-muse"
			ch.Status = common.ChannelStatusEnabled
			ch.Setting = &museSetting
			require.NoError(t, model.DB.Create(ch).Error)
			require.NoError(t, ch.AddAbilities(nil))
		}

		newToken := func(name string) model.Token {
			return model.Token{UserId: owner.Id, Name: name, Key: "canvas-fixture-" + name, Group: "muse-test",
				Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
		}
		museToken := newToken("muse")
		museToken.ModelLimitsEnabled = true
		museToken.ModelLimits = "muse-video"
		require.NoError(t, model.DB.Create(&museToken).Error)

		requestGrant := func(body string) *httptest.ResponseRecorder {
			request := httptest.NewRequest(http.MethodPost, "/api/user/canvas/grant", strings.NewReader(body))
			request.Header.Set("Authorization", "Bearer "+ownerSession.AccessToken)
			request.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)
			return recorder
		}
		readToken := func(response *httptest.ResponseRecorder) string {
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			var decoded grantResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &decoded))
			require.NotEmpty(t, decoded.Data.Token)
			return decoded.Data.Token
		}
		bodyForToken := func(id int) string { return fmt.Sprintf(`{"model_token_id":%d}`, id) }
		defaultGrant := readToken(requestGrant(`{}`))
		defaultToken, err := service.ResolveCanvasRelayToken(defaultGrant)
		require.NoError(t, err)
		assert.Equal(t, ownerKey.Id, defaultToken.Id)
		_, defaultBoardToken, err := service.CanvasBoardModelToken(defaultGrant)
		require.NoError(t, err)
		assert.Equal(t, ownerKey.Id, defaultBoardToken.Id)
		response := send(http.MethodGet, "/v1/models/catalog", "", defaultGrant)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.NotContains(t, response.Body.String(), `"id":"muse-video"`)

		selectedGrant := readToken(requestGrant(bodyForToken(museToken.Id)))
		response = send(http.MethodGet, "/v1/models/catalog", "", selectedGrant)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.NotContains(t, response.Body.String(), `"id":"gpt-4o"`)
		assert.NotContains(t, response.Body.String(), `"id":"muse-video-2.0"`)
		assert.Contains(t, response.Body.String(), `"id":"muse-video"`)
		assert.Contains(t, response.Body.String(), `"available":true`)
		response = send(http.MethodGet, "/v1/canvas-test", "", selectedGrant)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.JSONEq(t, fmt.Sprintf(`{"user_id":%d,"token_id":%d,"has_grant_header":false,"has_authorization":false}`, owner.Id, museToken.Id), response.Body.String())
		// The default group's key can serve shared images. Choosing this video-only
		// key must never silently charge the default group for a shared image.
		_, boardToken, err := service.CanvasBoardModelToken(selectedGrant)
		require.NoError(t, err)
		assert.Equal(t, museToken.Id, boardToken.Id)

		t.Run("bad input", func(t *testing.T) {
			for _, body := range []string{
				`{"model_token_id":0}`, `{"model_token_id":-1}`, `{"model_token_id":null}`,
				`{"model_token_id":"1"}`, `{"model_token_id":1.5}`, `{"model_token_id":9223372036854775808}`,
				`{"model_token_id":`, `{} {}`,
			} {
				assert.Equal(t, http.StatusBadRequest, requestGrant(body).Code, body)
			}
		})
		noAccess := newToken("private-group")
		noAccess.Group = "canvas-private"
		noQuota := newToken("quota-exhausted")
		noQuota.UnlimitedQuota = false
		disabled := newToken("disabled")
		disabled.Status = common.TokenStatusDisabled
		expired := newToken("expired")
		expired.ExpiredTime = time.Now().Add(-time.Minute).Unix()
		limitedIP := newToken("ip-limited")
		limitedIP.AllowIps = common.GetPointer("192.0.2.155")
		limitedModel := newToken("model-limited")
		limitedModel.ModelLimitsEnabled = true
		limitedModel.ModelLimits = "gpt-4o"
		for _, entry := range []*model.Token{&noAccess, &noQuota, &disabled, &expired, &limitedIP, &limitedModel} {
			require.NoError(t, model.DB.Create(entry).Error)
		}
		require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Update("setting", `{"accept_unset_model_ratio_model":false}`).Error)
		unpriced := newToken("unpriced")
		unpriced.ModelLimitsEnabled = true
		unpriced.ModelLimits = "muse-video-2.0"
		require.NoError(t, model.DB.Create(&unpriced).Error)
		t.Run("unavailable gives the same response", func(t *testing.T) {
			missing := requestGrant(bodyForToken(unpriced.Id + 1000))
			require.Equal(t, http.StatusForbidden, missing.Code)
			assert.Contains(t, missing.Body.String(), "CANVAS_MODEL_TOKEN_UNAVAILABLE")
			for _, entry := range []model.Token{otherKey, noAccess, noQuota, disabled, expired, limitedIP, limitedModel, unpriced} {
				response := requestGrant(bodyForToken(entry.Id))
				if assert.Equal(t, http.StatusForbidden, response.Code, entry.Name) {
					assert.JSONEq(t, missing.Body.String(), response.Body.String(), entry.Name)
				}
			}
		})
		require.NoError(t, model.DB.Model(&museToken).Update("status", common.TokenStatusDisabled).Error)
		assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/v1/models/catalog", "", selectedGrant).Code)
	})

	const nativeVideoPath = "/v1/videos/task_canvas_owner"
	t.Run("native video query", func(t *testing.T) {
		for taskID, userID := range map[string]int{"task_canvas_owner": owner.Id, "task_canvas_other": other.Id} {
			task := model.Task{
				TaskID:     taskID,
				Platform:   constant.TaskPlatform("xai"),
				UserId:     userID,
				Status:     model.TaskStatusSuccess,
				Progress:   "100%",
				Properties: model.Properties{OriginModelName: "grok-imagine-video"},
				PrivateData: model.TaskPrivateData{
					UpstreamTaskID: "private-xai-id",
					Execution: &model.TaskExecutionSnapshot{
						RequestPath: "/v1/videos/generations",
						TaskPlugin:  &model.TaskPluginSnapshot{Key: "xai"},
					},
				},
			}
			task.SetData(map[string]any{
				"request_id": "private-xai-id",
				"status":     "done",
				"video":      map[string]any{"url": "https://cdn.example.test/fixture.mp4", "duration": 8},
			})
			require.NoError(t, model.DB.Create(&task).Error)
		}

		result := send(http.MethodGet, nativeVideoPath, "", grant)
		require.Equal(t, http.StatusOK, result.Code, result.Body.String())
		var response map[string]any
		require.NoError(t, common.Unmarshal(result.Body.Bytes(), &response))
		assert.Equal(t, "done", response["status"])
		assert.Contains(t, result.Body.String(), "https://cdn.example.test/fixture.mp4")
		assert.NotContains(t, result.Body.String(), "private-xai-id")
		otherResult := send(http.MethodGet, "/v1/videos/task_canvas_other", "", grant)
		assert.Equal(t, http.StatusBadRequest, otherResult.Code)
		assert.Contains(t, otherResult.Body.String(), "task_not_exist")
		assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, nativeVideoPath, "", "").Code)
		assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, nativeVideoPath, ownerKey.Key, grant).Code)
		assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, nativeVideoPath, "", grant, "X-Canvas-Grant", grant).Code)
		assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, "/xai"+nativeVideoPath, "", grant).Code)
		assert.Equal(t, http.StatusOK, send(http.MethodGet, nativeVideoPath, ownerKey.Key, "").Code)
	})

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
			assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, nativeVideoPath, "", tokenPrefix+invalid).Code)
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
	assert.Equal(t, http.StatusUnauthorized, send(http.MethodGet, nativeVideoPath, "", grant).Code)
}

func issueCanvasBoardGrant(t *testing.T, engine *gin.Engine, userID int) string {
	t.Helper()
	session, err := service.CreateLoginSession(userID, "password", "127.0.0.1", "fixture")
	require.NoError(t, err)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/user/canvas/grant", nil)
	req.Header.Set("Authorization", "Bearer "+session.AccessToken)
	engine.ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)
	var grant struct{ Data service.CanvasGrant }
	require.NoError(t, common.Unmarshal(rr.Body.Bytes(), &grant))
	require.NotEmpty(t, grant.Data.Token)
	return grant.Data.Token
}

func exerciseCanvasBoardSharing(t *testing.T) {
	t.Helper()
	beginCanvasTest(t, &model.CasbinRule{}, &model.AuthzRole{}, &model.CanvasBoard{}, &model.CanvasBoardMember{},
		&model.CanvasBoardGrant{}, &model.CanvasGeneration{}, &model.UserSubscription{})
	common.IsMasterNode = true
	require.NoError(t, authz.Init(model.DB))
	const internal = "local-fixture-canvas-secret-1234567890123456"
	t.Setenv("CANVAS_ORIGIN", "https://canvas.example.test")
	t.Setenv("CANVAS_INTERNAL_SECRET", internal)
	engine := gin.New()
	SetApiRouter(engine)
	users := make(map[int]model.User)
	grants := make(map[int]string)
	for _, role := range []int{common.RoleRootUser, common.RoleAdminUser, common.RoleAuthorizedAdmin, common.RoleCommonUser} {
		name := "sharing-" + strconv.Itoa(role)
		user := model.User{Username: name, AffCode: name, Role: role, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
		require.NoError(t, model.DB.Create(&user).Error)
		users[role] = user
		grants[role] = issueCanvasBoardGrant(t, engine, user.Id)
	}
	const path = "/api/canvas/internal/boards"
	request := func(role int, action model.CanvasBoardAction, want int) string {
		t.Helper()
		payload, err := common.Marshal(action)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+grants[role])
		req.Header.Set("X-Canvas-Internal-Secret", internal)
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		require.Equal(t, want, out.Code, "%s: %s", action.Action, out.Body.String())
		if want == http.StatusForbidden {
			assert.Contains(t, out.Body.String(), `"code":"CANVAS_SHARING_FORBIDDEN"`)
		}
		return out.Body.String()
	}
	const member = common.RoleCommonUser
	const delegate = common.RoleAuthorizedAdmin
	create := model.CanvasBoardAction{Action: "create", SourceProjectId: "private-project", Title: "Share"}
	request(member, create, http.StatusForbidden)
	request(delegate, create, http.StatusForbidden)
	var count int64
	require.NoError(t, model.DB.Model(&model.CanvasBoard{}).Where("source_project_id = ?", create.SourceProjectId).Count(&count).Error)
	require.Zero(t, count)
	list := model.CanvasBoardAction{Action: "list"}
	assert.Contains(t, request(member, list, http.StatusOK), `"canManageSharing":false`)
	assert.Contains(t, request(common.RoleRootUser, create, http.StatusOK), `"canManageSharing":true`)
	assert.Contains(t, request(common.RoleAdminUser, create, http.StatusOK), `"canManageSharing":true`)

	setSharing := func(allow bool) {
		t.Helper()
		require.NoError(t, authz.SetUserPermissionsForRole(users[delegate].Id, delegate, authz.PermissionsMap{
			authz.ResourceCanvas: {authz.ActionOperate: allow},
		}))
	}
	setSharing(true)
	request(delegate, model.CanvasBoardAction{Action: "admin.list"}, http.StatusForbidden)
	var created struct{ Data model.CanvasBoardView }
	require.NoError(t, common.UnmarshalJsonStr(request(delegate, create, http.StatusOK), &created))
	id := created.Data.Id
	require.NotEmpty(t, id)
	assert.False(t, created.Data.CanConfigureBilling)
	request(delegate, model.CanvasBoardAction{Action: "activate", Id: id}, http.StatusOK)
	request(delegate, model.CanvasBoardAction{Action: "billing.set", Id: id, Enabled: common.GetPointer(true)}, http.StatusNotFound)
	assert.Contains(t, request(common.RoleRootUser, model.CanvasBoardAction{Action: "admin.list"}, http.StatusOK), id)
	assert.Contains(t, request(common.RoleAdminUser, model.CanvasBoardAction{Action: "admin.resolve", Id: id}, http.StatusOK), `"board"`)
	assert.Contains(t, request(common.RoleAdminUser, model.CanvasBoardAction{Action: "admin.members.get", Id: id}, http.StatusOK), `"members"`)
	request(common.RoleAdminUser, model.CanvasBoardAction{Action: "admin.patch", Id: id, Title: "Admin Updated"}, http.StatusOK)
	request(common.RoleAdminUser, model.CanvasBoardAction{Action: "admin.billing.set", Id: id, Enabled: common.GetPointer(true)}, http.StatusOK)
	request(member, model.CanvasBoardAction{Action: "admin.list"}, http.StatusForbidden)
	members := model.CanvasBoardAction{Action: "members", Id: id}
	request(common.RoleAdminUser, members, http.StatusNotFound)
	request(common.RoleRootUser, members, http.StatusNotFound)
	assignment := model.CanvasBoardAction{Action: "member.put", Id: id, SubjectKind: "group", Subject: "default", Role: "viewer"}
	request(delegate, assignment, http.StatusOK)
	assert.Contains(t, request(member, list, http.StatusOK), `"role":"viewer"`)
	edit := model.CanvasBoardAction{Action: "patch", Id: id, Title: "Updated"}
	request(member, edit, http.StatusNotFound)
	assignment.SubjectKind, assignment.Subject, assignment.Role = "user", strconv.Itoa(users[member].Id), "editor"
	request(delegate, assignment, http.StatusOK)
	request(common.RoleAdminUser, model.CanvasBoardAction{
		Action: "admin.member.put", Id: id, SubjectKind: "user", Subject: strconv.Itoa(users[member].Id), Role: "manager",
	}, http.StatusOK)
	request(common.RoleAdminUser, model.CanvasBoardAction{
		Action: "admin.grant.put", Id: id, UserId: users[member].Id, Limit: 5000, ExpiresAt: time.Now().Unix() + 3600,
	}, http.StatusOK)
	request(common.RoleAdminUser, model.CanvasBoardAction{
		Action: "admin.grant.delete", Id: id, UserId: users[member].Id,
	}, http.StatusOK)
	request(member, edit, http.StatusOK)
	request(member, model.CanvasBoardAction{Action: "grant.self", Id: id}, http.StatusOK)
	assignment.Role = "manager"
	request(delegate, assignment, http.StatusOK)
	request(member, members, http.StatusForbidden)
	request(member, assignment, http.StatusForbidden)
	request(delegate, members, http.StatusOK)

	generation := model.CanvasGeneration{BoardId: id, ActorId: users[member].Id, RequestId: uuid.NewString(), Status: model.CanvasGenerationSettled}
	require.NoError(t, model.DB.Create(&generation).Error)
	history := func() string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path+"/"+id+"/generations", nil)
		req.Header.Set("Authorization", "Bearer "+grants[delegate])
		req.Header.Set("X-Canvas-Internal-Secret", internal)
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		require.Equal(t, http.StatusOK, out.Code)
		return out.Body.String()
	}
	assert.Contains(t, history(), generation.RequestId)
	setSharing(false)
	assert.NotContains(t, history(), generation.RequestId)
	assert.Contains(t, request(delegate, list, http.StatusOK), `"canManageSharing":false`)
	for _, action := range []string{"create", "activate", "delete", "source", "sources", "members", "member.put", "member.delete",
		"grant.put", "grant.delete", "billing.set", "generation.resolve"} {
		request(delegate, model.CanvasBoardAction{Action: action, Id: id}, http.StatusForbidden)
	}
	request(delegate, model.CanvasBoardAction{Action: "resolve", Id: id}, http.StatusOK)
	request(delegate, edit, http.StatusOK)
	var denied model.AuditLog
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND action = ?", users[delegate].Id, "canvas.board.sharing.denied").Last(&denied).Error)
	assert.Equal(t, delegate, denied.ActorRole)
	assert.Equal(t, http.StatusForbidden, denied.Status)
	assert.False(t, denied.Success)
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

func TestCanvasBoardGenerationUsesPackageThenExplicitOrdinaryConfirmation(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	ratio_setting.InitRatioSettings()
	prices := ratio_setting.ModelPrice2JSONString()
	defer func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices)) }()
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"board-fixture-image":0.01,"board-fixture-chat":0.02,"gpt-image-canvas-legacy":0.01}`))
	savedBilling := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		if strings.HasPrefix(key, "billing_setting.") {
			savedBilling[key] = value
		}
		return nil
	}))
	t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(savedBilling)) })
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"gpt-image-canvas-expression":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"gpt-image-canvas-expression":"tier(\"image\", fixed(0.02)) * image_count"}`,
	}))
	require.NoError(t, model.DB.AutoMigrate(&model.UserSession{}, &model.UserAccessToken{}, &model.AuditLog{}, &model.Log{},
		&model.Channel{}, &model.Model{}, &model.CanvasBoard{}, &model.CanvasBoardMember{}, &model.CanvasBoardGrant{}, &model.CanvasGeneration{},
		&model.CanvasBoardSessionApproval{}, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}))
	require.NoError(t, model.DB.Create(&model.Model{ModelName: "board-fixture-image", Endpoints: `["image-generation"]`}).Error)
	service.InitHttpClient()
	const site = "https://canvas.example.test"
	const internal = "local-fixture-canvas-secret-1234567890123456"
	t.Setenv("CANVAS_ORIGIN", site)
	t.Setenv("CANVAS_INTERNAL_SECRET", internal)
	owner := model.User{Username: "canvas-board-owner", AffCode: "canvas-board-owner", Group: "default", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	actor := model.User{Username: "canvas-board-editor", AffCode: "canvas-board-editor", Group: "default", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1, Quota: 999_999, Setting: "{\"billing_preference\":\"wallet_first\"}"}
	for _, user := range []*model.User{&owner, &actor} {
		require.NoError(t, model.DB.Create(user).Error)
	}
	token := model.Token{UserId: actor.Id, Name: "canvas-editor", Key: "canvasboardtokenlocalfixture", Status: common.TokenStatusExhausted, ExpiredTime: -1}
	require.NoError(t, model.DB.Create(&token).Error)
	boardResult, err := model.ApplyCanvasBoardAction(owner.Id, true, model.CanvasBoardAction{Action: "create", SourceProjectId: "board-source", Title: "Test"})
	require.NoError(t, err)
	board := boardResult.(model.CanvasBoardView)
	_, err = model.ApplyCanvasBoardAction(owner.Id, true, model.CanvasBoardAction{Action: "activate", Id: board.Id})
	require.NoError(t, err)
	_, err = model.ApplyCanvasBoardAction(owner.Id, true, model.CanvasBoardAction{Action: "member.put", Id: board.Id, SubjectKind: "group", Subject: "default", Role: "editor"})
	require.NoError(t, err)
	_, err = model.ApplyCanvasBoardAction(owner.Id, true, model.CanvasBoardAction{Action: "grant.put", Id: board.Id, UserId: actor.Id, Limit: 5000, ExpiresAt: time.Now().Unix() + 3600})
	require.NoError(t, err)
	_, err = model.ApplyCanvasBoardAction(owner.Id, true, model.CanvasBoardAction{Action: "billing.set", Id: board.Id, Enabled: common.GetPointer(true)})
	require.NoError(t, err)
	plan := model.SubscriptionPlan{Title: "Test package", UsageType: model.SubscriptionTypeCanvas, DurationUnit: "month", DurationValue: 1, TotalAmount: 20_000}
	require.NoError(t, model.DB.Create(&plan).Error)
	var sub *model.UserSubscription
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		sub, err = model.CreateUserSubscriptionFromPlanTx(tx, actor.Id, &plan, "admin")
		return err
	}))
	var providerCalls atomic.Int32
	var providerStatus atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/images/generations", r.URL.Path)
		assert.Empty(t, r.Header.Get("X-Canvas-Internal-Secret"))
		assert.Empty(t, r.Header.Get("X-Canvas-Payment-Confirmation"))
		providerCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if status := providerStatus.Load(); status != 0 {
			w.WriteHeader(int(status))
			_, _ = w.Write([]byte(`{"error":{"message":"fixture upstream refused the request"}}`))
			return
		}
		_, _ = w.Write([]byte("{\"data\":[{\"url\":\"https://images.example.test/img.png\"}]}"))
	}))
	t.Cleanup(upstream.Close)
	url := upstream.URL
	channel := model.Channel{Name: "board-img", Type: 1, Key: "local-upstream", Status: common.ChannelStatusEnabled, Group: "default",
		Models: "board-fixture-image,board-fixture-chat,gpt-image-canvas-legacy,gpt-image-canvas-expression,gpt-image-2", BaseURL: &url}
	require.NoError(t, channel.Insert())
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetApiRouter(engine)
	grant := issueCanvasBoardGrant(t, engine, actor.Id)
	modelsRequest := httptest.NewRequest(http.MethodGet, "/api/canvas/internal/boards/"+board.Id+"/models", nil)
	modelsRequest.Header.Set("Authorization", "Bearer "+grant)
	modelsRequest.Header.Set("X-Canvas-Internal-Secret", internal)
	modelsResponse := httptest.NewRecorder()
	engine.ServeHTTP(modelsResponse, modelsRequest)
	require.Equal(t, http.StatusOK, modelsResponse.Code, modelsResponse.Body.String())
	assert.Contains(t, modelsResponse.Body.String(), `"id":"board-fixture-image"`)
	assert.Contains(t, modelsResponse.Body.String(), `"id":"gpt-image-canvas-legacy"`)
	assert.NotContains(t, modelsResponse.Body.String(), `"id":"board-fixture-chat"`)
	assert.NotContains(t, modelsResponse.Body.String(), `"id":"gpt-image-canvas-expression"`)
	assert.NotContains(t, modelsResponse.Body.String(), `"id":"gpt-image-2"`)
	chatToken := model.Token{UserId: actor.Id, Name: "canvas-chat-only", Key: "canvaschatonlytokenlocalfixture", Status: common.TokenStatusEnabled,
		ExpiredTime: -1, UnlimitedQuota: true, ModelLimitsEnabled: true, ModelLimits: "board-fixture-chat"}
	require.NoError(t, model.DB.Create(&chatToken).Error)
	grant = issueCanvasBoardGrant(t, engine, actor.Id)
	ordinaryToken, err := service.ResolveCanvasRelayToken(grant)
	require.NoError(t, err)
	assert.Equal(t, chatToken.Id, ordinaryToken.Id)
	modelsRequest.Header.Set("Authorization", "Bearer "+grant)
	modelsResponse = httptest.NewRecorder()
	engine.ServeHTTP(modelsResponse, modelsRequest)
	require.Equal(t, http.StatusOK, modelsResponse.Code, modelsResponse.Body.String())
	require.Contains(t, modelsResponse.Body.String(), `"id":"board-fixture-image"`, "a newer chat-only token must not hide the user's image models from a shared board")
	request := func(grant, secret, id, confirmation, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/canvas/internal/boards/"+board.Id+"/images/generations", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+grant)
		req.Header.Set("X-Canvas-Internal-Secret", secret)
		req.Header.Set("Idempotency-Key", id)
		if confirmation != "" {
			req.Header.Set("X-Canvas-Payment-Confirmation", confirmation)
		}
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		return out
	}
	const body = `{"model":"board-fixture-image","prompt":"fixture"}`
	send := func(id, confirmation string) *httptest.ResponseRecorder {
		return request(grant, internal, id, confirmation, body)
	}
	first := uuid.NewString()
	assert.Equal(t, http.StatusNotFound, request(grant, "", first, "", body).Code)
	for _, unsupported := range []string{"board-fixture-chat", "gpt-image-canvas-expression"} {
		out := request(grant, internal, uuid.NewString(), "", fmt.Sprintf(`{"model":%q,"prompt":"fixture"}`, unsupported))
		assert.Equal(t, http.StatusBadRequest, out.Code, out.Body.String())
	}
	require.Zero(t, providerCalls.Load())
	for range 2 {
		out := send(first, "")
		require.Equal(t, 200, out.Code, out.Body.String())
		require.Contains(t, out.Body.String(), "img.png")
	}
	require.EqualValues(t, 1, providerCalls.Load())
	require.NoError(t, model.DB.First(sub, sub.Id).Error)
	assert.EqualValues(t, 5000, sub.AmountUsed)
	balance, err := model.GetUserQuota(actor.Id, true)
	require.NoError(t, err)
	assert.Equal(t, actor.Quota, balance)
	var current model.Token
	require.NoError(t, model.DB.First(&current, token.Id).Error)
	assert.Equal(t, token.RemainQuota, current.RemainQuota)
	second := uuid.NewString()
	out := send(second, "")
	require.Equal(t, 402, out.Code, out.Body.String())
	assert.EqualValues(t, 1, providerCalls.Load())
	var quote struct{ Error service.CanvasPaymentQuote }
	require.NoError(t, common.Unmarshal(out.Body.Bytes(), &quote))
	assert.Equal(t, "wallet", quote.Error.Source)
	assert.EqualValues(t, 5000, quote.Error.MaxQuota)
	require.Equal(t, http.StatusConflict, request(grant, internal, second, quote.Error.Confirmation, `{"model":"board-fixture-image","prompt":"changed"}`).Code)
	otherSession := issueCanvasBoardGrant(t, engine, actor.Id)
	out = request(otherSession, internal, second, quote.Error.Confirmation, body)
	require.Equal(t, http.StatusPaymentRequired, out.Code, out.Body.String())
	assert.EqualValues(t, 1, providerCalls.Load())
	grant = otherSession
	require.NoError(t, common.Unmarshal(out.Body.Bytes(), &quote))
	out = send(second, quote.Error.Confirmation)
	require.Equal(t, 200, out.Code, out.Body.String())
	assert.EqualValues(t, 2, providerCalls.Load())
	balance, err = model.GetUserQuota(actor.Id, true)
	require.NoError(t, err)
	assert.Equal(t, actor.Quota-5000, balance)
	assert.Equal(t, 200, send(second, quote.Error.Confirmation).Code)
	assert.EqualValues(t, 2, providerCalls.Load())
	require.NoError(t, model.DB.First(&current, token.Id).Error)
	assert.Equal(t, token.RemainQuota, current.RemainQuota)
	assert.Equal(t, token.UsedQuota, current.UsedQuota)
	var payer model.User
	require.NoError(t, model.DB.First(&payer, actor.Id).Error)
	assert.Equal(t, actor.UsedQuota, payer.UsedQuota)
	assert.Equal(t, actor.RequestCount, payer.RequestCount)
	providerStatus.Store(http.StatusBadRequest)
	walletDeclined := uuid.NewString()
	out = send(walletDeclined, "")
	require.Equal(t, http.StatusServiceUnavailable, out.Code, out.Body.String())
	balance, err = model.GetUserQuota(actor.Id, true)
	require.NoError(t, err)
	assert.Equal(t, actor.Quota-5000, balance)
	walletRow, err := model.CanvasGenerationByKey(model.DB, model.CanvasGeneration{BoardId: board.Id, ActorId: actor.Id, RequestId: walletDeclined}, false)
	require.NoError(t, err)
	assert.Equal(t, model.CanvasGenerationReleased, walletRow.Status)
	_, err = model.ApplyCanvasBoardAction(owner.Id, true, model.CanvasBoardAction{Action: "grant.put", Id: board.Id, UserId: actor.Id, Limit: 10_000, ExpiresAt: time.Now().Unix() + 3600})
	require.NoError(t, err)
	providerStatus.Store(http.StatusBadRequest)
	declined := uuid.NewString()
	out = send(declined, "")
	require.GreaterOrEqual(t, out.Code, 400, out.Body.String())
	require.NoError(t, model.DB.First(sub, sub.Id).Error)
	assert.EqualValues(t, 5000, sub.AmountUsed)
	declinedRow, err := model.CanvasGenerationByKey(model.DB, model.CanvasGeneration{BoardId: board.Id, ActorId: actor.Id, RequestId: declined}, false)
	require.NoError(t, err)
	assert.Equal(t, model.CanvasGenerationReleased, declinedRow.Status)
	providerStatus.Store(http.StatusInternalServerError)
	uncertain := uuid.NewString()
	assert.GreaterOrEqual(t, send(uncertain, "").Code, 400)
	assert.Equal(t, http.StatusConflict, send(uncertain, "").Code)
	uncertainRow, err := model.CanvasGenerationByKey(model.DB, model.CanvasGeneration{BoardId: board.Id, ActorId: actor.Id, RequestId: uncertain}, false)
	require.NoError(t, err)
	assert.Equal(t, model.CanvasGenerationReview, uncertainRow.Status)
	require.NoError(t, model.DB.First(sub, sub.Id).Error)
	assert.EqualValues(t, 10_000, sub.AmountUsed)
	assert.EqualValues(t, 5, providerCalls.Load())
	ownerGrant := issueCanvasBoardGrant(t, engine, owner.Id)
	resolve := func(credential, id, resolution string) *httptest.ResponseRecorder {
		payload, err := common.Marshal(model.CanvasBoardAction{Action: "generation.resolve", Id: board.Id, UserId: actor.Id, RequestId: id, Resolution: resolution})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/canvas/internal/boards", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+credential)
		req.Header.Set("X-Canvas-Internal-Secret", internal)
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		return out
	}
	require.Equal(t, http.StatusForbidden, resolve(grant, uncertain, "release").Code)
	out = resolve(ownerGrant, uncertain, "release")
	require.Equal(t, http.StatusOK, out.Code, out.Body.String())
	assert.Equal(t, http.StatusConflict, resolve(ownerGrant, uncertain, "release").Code)
	require.NoError(t, model.DB.First(sub, sub.Id).Error)
	assert.EqualValues(t, 5000, sub.AmountUsed)
	billableUncertain := uuid.NewString()
	assert.GreaterOrEqual(t, send(billableUncertain, "").Code, 400)
	out = resolve(ownerGrant, billableUncertain, "charge")
	require.Equal(t, http.StatusOK, out.Code, out.Body.String())
	assert.Equal(t, http.StatusConflict, send(billableUncertain, "").Code)
	chargedRow, err := model.CanvasGenerationByKey(model.DB, model.CanvasGeneration{BoardId: board.Id, ActorId: actor.Id, RequestId: billableUncertain}, false)
	require.NoError(t, err)
	assert.Equal(t, model.CanvasGenerationSettled, chargedRow.Status)
	assert.EqualValues(t, 5000, chargedRow.Quota)
	assert.Empty(t, chargedRow.Result)
	_, err = model.ApplyCanvasBoardAction(owner.Id, true, model.CanvasBoardAction{Action: "member.put", Id: board.Id, SubjectKind: "user", Subject: strconv.Itoa(actor.Id), Role: "viewer"})
	require.NoError(t, err)
	_, err = model.ApplyCanvasBoardAction(actor.Id, true, model.CanvasBoardAction{Action: "billing.set", Id: board.Id, Enabled: common.GetPointer(false)})
	assert.ErrorIs(t, err, model.ErrCanvasBoardDenied)
	assert.Equal(t, http.StatusNotFound, send(uuid.NewString(), "").Code)
	assert.EqualValues(t, 6, providerCalls.Load())
}

func TestCanvasBoardMuseTaskPluginImageSettlesGeneration(t *testing.T) {
	runCanvasDatabaseTests(t, exerciseCanvasBoardMuseTaskPluginImageSettlement)
}

func exerciseCanvasBoardMuseTaskPluginImageSettlement(t *testing.T) {
	beginCanvasTest(t, &model.Option{}, &model.SystemTask{}, &model.Log{}, &model.Channel{}, &model.Model{}, &model.CanvasBoard{},
		&model.CanvasBoardMember{}, &model.CanvasBoardGrant{}, &model.CanvasGeneration{}, &model.CanvasBoardSessionApproval{},
		&model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}, &model.Task{},
	)
	service.InitHttpClient()
	savedBilling := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		if strings.HasPrefix(key, "billing_setting.") {
			savedBilling[key] = value
		}
		return nil
	}))
	t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(savedBilling)) })
	prices, err := common.Marshal(map[string]string{
		"muse::muse-image": `tier("image", u("image_count") * 0.01)`,
	})
	require.NoError(t, err)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		billing_setting.PluginBillingExprOption: string(prices),
	}))
	const site = "https://canvas.example.test"
	const internal = "local-fixture-canvas-secret-1234567890123456"
	t.Setenv("CANVAS_ORIGIN", site)
	t.Setenv("CANVAS_INTERNAL_SECRET", internal)
	owner := model.User{Username: "muse-canvas-owner", AffCode: "muse-canvas-owner", Group: "default", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	actor := model.User{Username: "muse-canvas-editor", AffCode: "muse-canvas-editor", Group: "default", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1, Quota: 999_999, Setting: `{"billing_preference":"wallet_first"}`}
	require.NoError(t, model.DB.Create(&owner).Error)
	require.NoError(t, model.DB.Create(&actor).Error)
	token := model.Token{UserId: actor.Id, Name: "muse-canvas-editor", Key: "musecanvaspluginfixturetoken", Status: common.TokenStatusExhausted, ExpiredTime: -1}
	require.NoError(t, model.DB.Create(&token).Error)
	boardResult, err := model.ApplyCanvasBoardAction(owner.Id, true, model.CanvasBoardAction{Action: "create", SourceProjectId: "muse-board-source", Title: "Muse"})
	require.NoError(t, err)
	board := boardResult.(model.CanvasBoardView)
	_, err = model.ApplyCanvasBoardAction(owner.Id, true, model.CanvasBoardAction{Action: "activate", Id: board.Id})
	require.NoError(t, err)
	_, err = model.ApplyCanvasBoardAction(owner.Id, true, model.CanvasBoardAction{Action: "member.put", Id: board.Id, SubjectKind: "group", Subject: "default", Role: "editor"})
	require.NoError(t, err)
	_, err = model.ApplyCanvasBoardAction(owner.Id, true, model.CanvasBoardAction{Action: "grant.put", Id: board.Id, UserId: actor.Id, Limit: 5000, ExpiresAt: time.Now().Unix() + 3600})
	require.NoError(t, err)
	_, err = model.ApplyCanvasBoardAction(owner.Id, true, model.CanvasBoardAction{Action: "billing.set", Id: board.Id, Enabled: common.GetPointer(true)})
	require.NoError(t, err)
	plan := model.SubscriptionPlan{Title: "Muse canvas package", UsageType: model.SubscriptionTypeCanvas, DurationUnit: "month", DurationValue: 1, TotalAmount: 20_000}
	require.NoError(t, model.DB.Create(&plan).Error)
	require.NoError(t, model.DB.Transaction(func(tx *gorm.DB) error {
		_, err := model.CreateUserSubscriptionFromPlanTx(tx, actor.Id, &plan, "admin")
		return err
	}))
	var providerCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		providerCalls.Add(1)
		assert.Equal(t, "/v1/images/generations", r.URL.Path)
		var request map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &request))
		assert.Equal(t, "muse-image", request["model"])
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"url":"https://images.example.test/muse.png"}],"created":1710000000}`))
	}))
	t.Cleanup(upstream.Close)
	setting := `{"task_plugin_key":"muse"}`
	channel := model.Channel{
		Name: "muse-canvas-plugin", Type: constant.ChannelTypeTaskPlugin, Key: "muse-upstream-key",
		Status: common.ChannelStatusEnabled, Group: "default", Models: "muse-image",
		BaseURL: &upstream.URL, Setting: &setting,
	}
	require.NoError(t, channel.Insert())
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetApiRouter(engine)
	grant := issueCanvasBoardGrant(t, engine, actor.Id)
	modelsRequest := httptest.NewRequest(http.MethodGet, "/api/canvas/internal/boards/"+board.Id+"/models", nil)
	modelsRequest.Header.Set("Authorization", "Bearer "+grant)
	modelsRequest.Header.Set("X-Canvas-Internal-Secret", internal)
	modelsResponse := httptest.NewRecorder()
	engine.ServeHTTP(modelsResponse, modelsRequest)
	require.Equal(t, http.StatusOK, modelsResponse.Code, modelsResponse.Body.String())
	assert.Contains(t, modelsResponse.Body.String(), `"id":"muse-image"`)
	requestID := uuid.NewString()
	request := httptest.NewRequest(http.MethodPost, "/api/canvas/internal/boards/"+board.Id+"/images/generations", strings.NewReader(`{"model":"muse-image","prompt":"a cat"}`))
	request.Header.Set("Authorization", "Bearer "+grant)
	request.Header.Set("X-Canvas-Internal-Secret", internal)
	request.Header.Set("Idempotency-Key", requestID)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "muse.png")
	assert.EqualValues(t, 1, providerCalls.Load())
	row, err := model.CanvasGenerationByKey(model.DB, model.CanvasGeneration{BoardId: board.Id, ActorId: actor.Id, RequestId: requestID}, false)
	require.NoError(t, err)
	assert.Equal(t, model.CanvasGenerationSettled, row.Status)
	assert.EqualValues(t, 5000, row.Quota)
	assert.Contains(t, string(row.Result), "muse.png")
}
