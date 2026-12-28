package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestProcessChannelErrorRecordsRequestedModelAndMasksMappedUpstream(t *testing.T) {
	db := setupLotteryControllerTestDB(t)
	user := &model.User{
		Username: "relay-model-visibility-user",
		Password: "password",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		AffCode:  "relay-model-visibility-user",
	}
	require.NoError(t, db.Create(user).Error)

	previousErrorLogEnabled := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLogEnabled })

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", nil)
	ctx.Set("id", user.Id)
	ctx.Set("username", user.Username)
	ctx.Set("original_model", "gpt-5.6-sol-openai-compact")
	ctx.Set("token_name", "test-token")
	ctx.Set("token_id", 17)
	ctx.Set("group", user.Group)
	ctx.Set("channel_id", 135)
	ctx.Set("channel_name", "mapped-codex")
	ctx.Set("channel_type", constant.ChannelTypeCodex)
	ctx.Set("use_channel", []string{"135"})
	common.SetContextKey(ctx, constant.ContextKeyRequestStartTime, time.Now().Add(-time.Second))
	common.SetContextKey(ctx, constant.ContextKeyIsStream, true)

	relayInfo := &relaycommon.RelayInfo{
		RequestModelName: "gpt-5.6-sol",
		OriginModelName:  "gpt-5.6-sol-openai-compact",
		ChannelMeta: &relaycommon.ChannelMeta{
			IsModelMapped:     true,
			UpstreamModelName: "gpt-5.6-terra",
		},
	}
	apiErr := types.WithOpenAIError(types.OpenAIError{
		Message: "auth_unavailable: no auth available (providers=codex, model=gpt-5.6-terra)",
		Type:    "upstream_error",
		Code:    "auth_unavailable",
	}, http.StatusServiceUnavailable)

	processRelayChannelError(ctx, types.ChannelError{ChannelId: 135}, apiErr, relayInfo)

	var errorLog model.Log
	require.NoError(t, db.Where("type = ? AND user_id = ?", model.LogTypeError, user.Id).First(&errorLog).Error)
	assert.Equal(t, "gpt-5.6-sol", errorLog.ModelName)
	assert.Equal(t, service.GenericUpstreamErrorMessage(), errorLog.Content)
	assert.NotContains(t, errorLog.Content, "model=gpt-5.6-terra")

	var other map[string]any
	require.NoError(t, common.Unmarshal([]byte(errorLog.Other), &other))
	assert.Equal(t, "gpt-5.6-sol", other["request_model_name"])
	assert.NotContains(t, other, "upstream_model_name")
	assert.NotContains(t, other, "is_model_mapped")
	adminInfo, ok := other["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, adminInfo["upstream_error"], "model=gpt-5.6-sol")
	assert.NotContains(t, adminInfo["upstream_error"], "gpt-5.6-terra")
	assert.Equal(t, "gpt-5.6-terra", adminInfo["upstream_model_name"])
	assert.Equal(t, true, adminInfo["is_model_mapped"])

	model.HideActualModelNames([]*model.Log{&errorLog})
	var hiddenOther map[string]any
	require.NoError(t, common.Unmarshal([]byte(errorLog.Other), &hiddenOther))
	assert.NotContains(t, hiddenOther, "upstream_model_name")
	assert.NotContains(t, hiddenOther, "is_model_mapped")
}

func TestGetAllLogsHidesMappedUpstreamModelWithoutActualModelPermission(t *testing.T) {
	db := setupLotteryControllerTestDB(t)
	user := &model.User{
		Username: "relay-log-visibility-user",
		Password: "password",
		Status:   common.UserStatusEnabled,
		AffCode:  "relay-log-visibility-user",
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.Log{
		UserId:    user.Id,
		Username:  user.Username,
		Type:      model.LogTypeError,
		ModelName: "gpt-5.6-sol",
		Content:   "mapped channel failed",
		Other:     `{"request_model_name":"gpt-5.6-sol","upstream_model_name":"gpt-5.6-terra","is_model_mapped":true,"admin_info":{"upstream_model_name":"gpt-5.6-terra"}}`,
		CreatedAt: common.GetTimestamp(),
	}).Error)

	callAllLogs := func(role int) string {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/log?p=1&page_size=10", nil)
		ctx.Set("id", user.Id)
		ctx.Set("role", role)
		GetAllLogs(ctx)
		return recorder.Body.String()
	}

	withoutActualModelPermission := callAllLogs(common.RoleAuthorizedAdmin)
	assert.Contains(t, withoutActualModelPermission, "gpt-5.6-sol")
	assert.NotContains(t, withoutActualModelPermission, "gpt-5.6-terra")
	assert.NotContains(t, withoutActualModelPermission, "upstream_model_name")

	rootLogs := callAllLogs(common.RoleRootUser)
	assert.Contains(t, rootLogs, "gpt-5.6-sol")
	assert.Contains(t, rootLogs, "gpt-5.6-terra")
	assert.Contains(t, rootLogs, "actual_model_name")
}

// Exercise the actual handlers, including the NDJSON path which reads each row independently.
func TestMappedModelInStructuredLogResponses(t *testing.T) {
	setupTaskPluginBindChannelTest(t)
	db := model.DB
	// The export cursor holds a connection while a permission change writes to the main DB.
	logDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := logDB.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	require.NoError(t, logDB.AutoMigrate(&model.Log{}))
	model.LOG_DB = logDB
	logSetting := operation_setting.GetLogSetting()
	enabled := logSetting.UserExportEnabled
	t.Cleanup(func() { logSetting.UserExportEnabled = enabled })
	logSetting.UserExportEnabled = true
	const public = "client-alias"
	const private = "provider-model-revision"
	user := &model.User{Username: "structured-logs", AffCode: "structured-logs", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)
	delegated := &model.User{Username: "model-viewer", AffCode: "model-viewer", Role: common.RoleAuthorizedAdmin, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(delegated).Error)
	require.NoError(t, logDB.Create(&model.Log{
		UserId: user.Id, TokenId: 43, ModelName: public, Type: model.LogTypeConsume, Content: "Model " + private, CreatedAt: common.GetTimestamp(),
		Other: `{"request_model_name":"client-alias","public_id":9007199254740993,"admin_info":{
			"upstream_error":"second-row-diagnostic","upstream_model_name":"provider-model-revision","request_plugins":[{"detail":"model provider-model-revision"}],
			"response_model":{"requested_model":"client-alias","upstream_model":"provider-model-revision","returned_model":"served-model"},
			"upstream_system_fingerprint":"fp-private","billing_model":"price-private"},
            "historical":[{"system_fingerprint":"fp-legacy","upstream_model":"legacy-upstream","returned_model":"legacy-returned","actual_model_name":"legacy-actual"}],"content_parts":[{"key":"Model {{model}}","params":{"model":"provider-model-revision"}}]}`,
	}).Error)
	// Older unmapped requests stored the snapshot in the public scope.
	require.NoError(t, logDB.Create(&model.Log{
		UserId: user.Id, TokenId: 43, ModelName: public, Type: model.LogTypeConsume, CreatedAt: common.GetTimestamp(),
		Other: `{"admin_info":{"upstream_error":"first-row-diagnostic"},"response_model":{"requested_model":"client-alias","upstream_model":"client-alias","returned_model":"client-alias-2026-11-12"}}`,
	}).Error)
	for _, tc := range []struct {
		name    string
		handler gin.HandlerFunc
		role    int
		allowed bool
	}{
		{"manager", GetAllLogs, common.RoleAuthorizedAdmin, false},
		{"admin default", GetAllLogs, common.RoleAdminUser, true},
		{"admin revoke", GetAllLogs, common.RoleAdminUser, false},
		{"admin revoke export", ExportAllLogs, common.RoleAdminUser, false},
		{"owner", GetUserLogs, common.RoleCommonUser, false},
		{"root self view", GetUserLogs, common.RoleRootUser, false},
		{"token", GetLogByKey, common.RoleCommonUser, false},
		{"manager export", ExportAllLogs, common.RoleAuthorizedAdmin, false},
		{"owner export", ExportUserLogs, common.RoleCommonUser, false},
		{"root", GetAllLogs, common.RoleRootUser, true},
		{"root export", ExportAllLogs, common.RoleRootUser, true},
		{"delegated grant", GetAllLogs, common.RoleAuthorizedAdmin, true},
		{"delegated grant export", ExportAllLogs, common.RoleAuthorizedAdmin, true},
		{"delegated revoke", GetAllLogs, common.RoleAuthorizedAdmin, false},
		{"delegated revoke export", ExportAllLogs, common.RoleAuthorizedAdmin, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/log/", nil)
			c.Set("id", user.Id)
			if strings.HasPrefix(tc.name, "delegated") || strings.HasPrefix(tc.name, "admin revoke") {
				require.NoError(t, authz.SetUserPermissionsForRole(delegated.Id, tc.role, authz.PermissionsMap{authz.ResourceUsageLog: {authz.ActionRead: true, authz.ActionExport: true, authz.ActionActualModelView: tc.allowed}}))
				c.Set("id", delegated.Id)
			}
			c.Set("role", tc.role)
			c.Set("token_id", 43)
			tc.handler(c)
			body := w.Body.String()
			require.Equal(t, http.StatusOK, w.Code)
			require.Contains(t, body, public)
			assert.Contains(t, body, "9007199254740993")
			for _, field := range []string{private, "response_model", "served-model", "client-alias-2026-11-12", "upstream_system_fingerprint", "system_fingerprint", "fp-private", "price-private", "fp-legacy", "legacy-upstream", "legacy-returned", "legacy-actual", "actual_model_name", "upstream_model_name", "upstream_model", "returned_model"} {
				if tc.allowed {
					assert.Contains(t, body, field)
				} else {
					assert.NotContains(t, body, field)
				}
			}
		})
	}

	t.Run("export checks a revoked permission before writing the next row", func(t *testing.T) {
		permissions := authz.PermissionsMap{authz.ResourceUsageLog: {
			authz.ActionRead: true, authz.ActionExport: true, authz.ActionActualModelView: true, authz.ActionUpstreamErrorView: true,
		}}
		require.NoError(t, authz.SetUserPermissionsForRole(delegated.Id, common.RoleAuthorizedAdmin, permissions))
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/log/export", nil)
		c.Set("id", delegated.Id)
		c.Set("role", common.RoleAuthorizedAdmin)
		c.Writer = &permissionRevokingExportWriter{ResponseWriter: c.Writer, revoke: func() {
			permissions[authz.ResourceUsageLog][authz.ActionActualModelView] = false
			permissions[authz.ResourceUsageLog][authz.ActionUpstreamErrorView] = false
			require.NoError(t, authz.SetUserPermissionsForRole(delegated.Id, common.RoleAuthorizedAdmin, permissions))
		}}

		ExportAllLogs(c)

		require.Equal(t, http.StatusOK, w.Code)
		lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
		require.Len(t, lines, 3)
		assert.Contains(t, lines[0], "client-alias-2026-11-12")
		assert.Contains(t, lines[0], "first-row-diagnostic")
		assert.NotContains(t, lines[1], "second-row-diagnostic")
		for _, secret := range []string{private, "served-model", "fp-private", "price-private", "fp-legacy", "legacy-upstream", "legacy-returned", "legacy-actual"} {
			assert.NotContains(t, lines[1], secret)
		}
		assert.Contains(t, lines[1], public)
		assert.Contains(t, lines[2], `"success":true`)
	})
}

type permissionRevokingExportWriter struct {
	gin.ResponseWriter
	revoke func()
}

func (w *permissionRevokingExportWriter) Write(data []byte) (int, error) {
	count, err := w.ResponseWriter.Write(data)
	if err == nil && w.revoke != nil {
		revoke := w.revoke
		w.revoke = nil
		revoke()
	}
	return count, err
}

func TestFailedTaskPresenterOnlyReceivesPublicFailure(t *testing.T) {
	task := &model.Task{TaskID: "public-id", Status: model.TaskStatusFailure, Properties: model.Properties{OriginModelName: "client-alias", UpstreamModelName: "provider-model-revision"}, PrivateData: model.TaskPrivateData{Key: "private-channel-credential"}, FailReason: "provider-model-revision failed private-channel-credential", Data: []byte(`{"model":"provider-model-revision","headers":{"private":"private-envelope"},"url":"https://cdn.example/video.mp4?download=1","error":{"code":"safe_validation","message":"provider-model-revision failed private-channel-credential, body: private-envelope","detail":{"retryable":false,"raw":"private-envelope"}}}`)}
	view, err := service.BuildTaskPluginView(task)
	require.NoError(t, err)
	assert.Equal(t, service.GenericUpstreamErrorMessage(), view.FailReason)
	projected, ok := view.Data.(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, projected, "url")
	failure, ok := projected["error"].(map[string]string)
	require.True(t, ok)
	assert.Equal(t, "upstream_service_unavailable", failure["code"])
	assert.Equal(t, view.FailReason, failure["message"])
	encoded, err := common.Marshal(view)
	require.NoError(t, err)
	for _, v := range []string{"provider-model-revision", "private-channel-credential", "private-envelope"} {
		assert.NotContains(t, string(encoded), v)
	}
	assert.Contains(t, string(task.Data), "private-envelope")
	task.FailReason = `{"error":{"detail":{"trace":"private-raw-envelope"}}}`
	view, err = service.BuildTaskPluginView(task)
	require.NoError(t, err)
	assert.Equal(t, service.GenericUpstreamErrorMessage(), view.FailReason)
}
