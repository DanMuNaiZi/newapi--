package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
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

func TestProcessChannelErrorUsesSnapshotWithoutLeakingChannelMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousRedisEnabled := common.RedisEnabled
	previousMainDatabaseType := common.MainDatabaseType()
	previousLogDatabaseType := common.LogDatabaseType()
	previousErrorLogEnabled := constant.ErrorLogEnabled

	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Log{}, &model.ChannelErrorRecord{}, &model.Option{}, &model.SystemTask{}))
	model.DB, model.LOG_DB = database, database
	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	constant.ErrorLogEnabled = true
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled = previousRedisEnabled
		common.SetDatabaseTypes(previousMainDatabaseType, previousLogDatabaseType)
		constant.ErrorLogEnabled = previousErrorLogEnabled
		require.NoError(t, sqlDB.Close())
	})

	require.NoError(t, database.Create(&model.User{Id: 7, Username: "log-owner", Group: "default"}).Error)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Set("id", 7)
	ctx.Set("username", "log-owner")
	ctx.Set("token_name", "test-token")
	ctx.Set("token_id", 11)
	ctx.Set("original_model", "gpt-test")
	ctx.Set("group", "default")
	ctx.Set("channel_id", 202)
	ctx.Set("channel_name", "mutable-context-channel")
	ctx.Set("channel_type", 9)
	ctx.Set("use_channel", []string{"101"})
	common.SetContextKey(ctx, constant.ContextKeyRequestStartTime, time.Now().Add(-time.Second))

	channelSnapshot := types.ChannelError{
		ChannelId:   101,
		ChannelType: 1,
		ChannelName: "snapshot-channel",
		AutoBan:     false,
	}
	apiErr := types.NewOpenAIError(errors.New("upstream failed"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)

	processChannelError(ctx, channelSnapshot, apiErr, nil)

	var stored model.Log
	require.NoError(t, database.First(&stored).Error)
	assert.Equal(t, channelSnapshot.ChannelId, stored.ChannelId)
	storedOther, err := common.StrToMap(stored.Other)
	require.NoError(t, err)
	assert.Equal(t, float64(http.StatusServiceUnavailable), storedOther["status_code"])
	for _, key := range []string{"channel_id", "channel_name", "channel_type"} {
		assert.NotContains(t, storedOther, key)
	}
	adminInfo, ok := storedOther["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, []any{"101"}, adminInfo["use_channel"])
	assert.Equal(t, float64(http.StatusBadGateway), adminInfo["upstream_status_code"])
	assert.Contains(t, adminInfo["upstream_error"], "upstream failed")
	assert.Equal(t, dto.DefaultUpstreamErrorDisplayMessage, stored.Content)

	logs, total, err := model.GetUserLogs(7, model.LogFilter{Type: model.LogTypeError}, 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, logs, 1)
	assert.Equal(t, channelSnapshot.ChannelId, logs[0].ChannelId)
	assert.Empty(t, logs[0].ChannelName)
	userOther, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, userOther, "admin_info")
	for _, key := range []string{"channel_id", "channel_name", "channel_type"} {
		assert.NotContains(t, userOther, key)
	}

	// Approving one failure must not release unrelated 502s, even on the
	// same channel and model. Personal history shows what each call returned.
	records, _, err := model.GetChannelErrorRecords(model.ChannelErrorRecordQuery{ChannelID: channelSnapshot.ChannelId})
	require.NoError(t, err)
	require.Len(t, records, 1)
	const approved = "当前服务正在维护，请稍后重试"
	_, err = model.UpdateChannelErrorDisplayRule(channelSnapshot.ChannelId, records[0].ID, dto.ChannelErrorDisplayRule{
		Mode: dto.ChannelErrorDisplayModeCustom, StatusCode: http.StatusTooManyRequests, Message: approved,
	})
	require.NoError(t, err)
	policy := processRelayChannelError(ctx, channelSnapshot, apiErr, nil)
	clientErr := policy.ClientError(types.RelayFormatOpenAI, apiErr)
	assert.Equal(t, approved, clientErr.Error())
	assert.Equal(t, http.StatusTooManyRequests, clientErr.StatusCode)
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	otherErr := types.NewOpenAIError(errors.New("maintenance notice https://private.invalid/help"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)
	policy = processRelayChannelError(ctx, channelSnapshot, otherErr, nil)
	clientErr = policy.ClientError(types.RelayFormatOpenAI, otherErr)
	assert.Equal(t, dto.DefaultUpstreamErrorDisplayMessage, clientErr.Error())
	assert.Equal(t, http.StatusServiceUnavailable, clientErr.StatusCode)
	logs, _, err = model.GetUserLogs(7, model.LogFilter{Type: model.LogTypeError}, 0, 10)
	require.NoError(t, err)
	require.Len(t, logs, 3)
	assert.Equal(t, dto.DefaultUpstreamErrorDisplayMessage, logs[0].Content)
	assert.Equal(t, approved, logs[1].Content)
	assert.Equal(t, dto.DefaultUpstreamErrorDisplayMessage, logs[2].Content)
	publicLogs, err := common.Marshal(logs)
	require.NoError(t, err)
	assert.NotContains(t, string(publicLogs), "private.invalid")
	assert.NotContains(t, string(publicLogs), "upstream failed")
	key, _ := records[0].GroupKey()
	global := model.UpstreamErrorRule{Mode: "custom", StatusCode: http.StatusConflict, Message: "Please start a new session."}
	require.NoError(t, model.SaveUpstreamErrorRule(key, global))
	policy = processRelayChannelError(ctx, channelSnapshot, apiErr, nil)
	unrelated := processRelayChannelError(ctx, channelSnapshot, otherErr, nil)
	require.NoError(t, model.SaveUpstreamErrorRule(key, model.UpstreamErrorRule{Mode: "inherit"}))
	assert.Equal(t, global.Message, policy.ClientError(types.RelayFormatOpenAI, apiErr).Error(), "the response uses the same snapshot as the error log")
	assert.Equal(t, global.StatusCode, policy.ClientError(types.RelayFormatClaude, apiErr).StatusCode)
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Equal(t, dto.DefaultUpstreamErrorDisplayMessage, unrelated.ClientError(types.RelayFormatOpenAI, otherErr).Error())
	logs, _, err = model.GetUserLogs(7, model.LogFilter{Type: model.LogTypeError}, 0, 10)
	require.NoError(t, err)
	require.Len(t, logs, 5)
	assert.Equal(t, global.Message, logs[1].Content)
}

func TestLogErrorPermissionOnListExportAndToken(t *testing.T) {
	setupTaskPluginBindChannelTest(t)
	user := &model.User{Username: "error-viewer", AffCode: "error-viewer", Role: common.RoleAuthorizedAdmin, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)
	settings := operation_setting.GetLogSetting()
	previous := settings.UserExportEnabled
	settings.UserExportEnabled = true
	t.Cleanup(func() { settings.UserExportEnabled = previous })
	logs := []model.Log{
		{Type: model.LogTypeError, Content: "status_code=502, maintenance https://private.invalid/help Bearer legacy-credential", Other: `{"error_code":"private-legacy-code","content_parts":[{"key":"private-parts"}]}`},
		{Type: model.LogTypeError, Content: "legacy fallback", Other: `{"admin_info":{"upstream_error":"private-stored-diagnostic token=legacy-credential"}}`},
		{Type: model.LogTypeError, Content: "approved text", Other: `{"public_error":true,"admin_info":{"upstream_error":"private-diagnostic","upstream_model_name":"reserved-model"}}`},
		{Type: model.LogTypeRefund, Other: `{"reason":"private-refund","task_id":"kept-task-id"}`},
		{Type: model.LogTypeConsume, Other: `{"stream_status":{"end_error":"private-end","errors":["private-stream"],"error_count":1}}`},
		{Type: model.LogTypeError, Content: "private-malformed", Other: `{`},
	}
	for i := range logs {
		logs[i].UserId = user.Id
		logs[i].TokenId = 9
		logs[i].CreatedAt = common.GetTimestamp()
	}
	require.NoError(t, model.LOG_DB.Create(&logs).Error)
	scope := service.AccessTokenScopeOf(authz.UsageLogUpstreamErrorView)
	for _, tc := range []struct {
		name           string
		handler        gin.HandlerFunc
		role           int
		scopes         []string
		grant, visible bool
	}{
		{"own", GetUserLogs, common.RoleRootUser, nil, true, false},
		{"own export", ExportUserLogs, common.RoleCommonUser, nil, false, false},
		{"api token", GetLogByKey, common.RoleCommonUser, nil, false, false},
		{"ordinary admin", GetAllLogs, common.RoleAdminUser, nil, false, false},
		{"root", GetAllLogs, common.RoleRootUser, nil, false, true},
		{"pat lacks scope", GetAllLogs, common.RoleRootUser, []string{"log:read"}, false, false},
		{"delegated", GetAllLogs, common.RoleAuthorizedAdmin, nil, true, true},
		{"scoped export", ExportAllLogs, common.RoleAuthorizedAdmin, []string{scope}, true, true},
		{"revoked", GetAllLogs, common.RoleAuthorizedAdmin, []string{scope}, false, false},
		{"export revoked", ExportAllLogs, common.RoleAuthorizedAdmin, nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.role == common.RoleAuthorizedAdmin {
				require.NoError(t, authz.SetUserPermissionsForRole(user.Id, tc.role, authz.PermissionsMap{authz.ResourceUsageLog: {authz.ActionRead: true, authz.ActionExport: true, authz.ActionUpstreamErrorView: tc.grant, authz.ActionActualModelView: false}}))
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/log/", nil)
			c.Set("id", user.Id)
			c.Set("role", tc.role)
			c.Set("token_id", 9)
			if tc.scopes != nil {
				c.Set("access_token_id", 5)
				c.Set("access_token_scopes", tc.scopes)
			}
			tc.handler(c)
			body := w.Body.String()
			require.Equal(t, http.StatusOK, w.Code)
			require.Contains(t, body, "approved text")
			assert.Contains(t, body, dto.DefaultUpstreamErrorDisplayMessage)
			assert.Contains(t, body, "kept-task-id")
			assert.Contains(t, body, "error_count")
			assert.NotContains(t, body, "legacy-credential")
			if tc.visible {
				assert.Contains(t, body, "private-diagnostic")
				assert.Contains(t, body, "private-stored-diagnostic")
				assert.Contains(t, body, "private.invalid")
				if tc.role != common.RoleRootUser {
					assert.NotContains(t, body, "reserved-model")
				}
			} else {
				assert.NotContains(t, body, "private-")
				assert.NotContains(t, body, "private.invalid")
			}
		})
	}
}
