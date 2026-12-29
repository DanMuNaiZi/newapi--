package service

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

// DecideRelayRetry is the single retry decision for relay attempts. The reason
// is recorded in the request policy decision events of the log details.
func DecideRelayRetry(c *gin.Context, err *types.NewAPIError, retryTimes int) PolicyDecision {
	if err == nil {
		return PolicyDecision{Action: "stop", Reason: "request_completed", Source: "system"}
	}
	if ShouldSkipRetryAfterChannelAffinityFailure(c) {
		source := RequestPolicy(c).SessionModeSource
		if source == "" {
			source = "session_rule"
		}
		return PolicyDecision{Action: "stop", Reason: "strict_session", Source: source}
	}
	if GetChannelConstraints(c).SuppressesRetry() {
		return PolicyDecision{Action: "stop", Reason: "pinned_channel", Source: "channel_constraint"}
	}
	if types.IsChannelError(err) {
		return PolicyDecision{Action: "retry", Reason: "channel_error", Source: "system"}
	}
	if types.IsSkipRetryError(err) {
		return PolicyDecision{Action: "stop", Reason: "non_retryable_error", Source: "system"}
	}
	if retryTimes <= 0 {
		return PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}
	}
	if isReasoningParameterError(err) {
		return PolicyDecision{Action: "retry", Reason: "reasoning_parameter_unsupported", Source: "upstream"}
	}
	code := err.StatusCode
	if code >= 200 && code < 300 {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if code < 100 || code > 599 {
		return PolicyDecision{Action: "retry", Reason: "unrecognized_status", Source: "system"}
	}
	if operation_setting.IsAlwaysSkipRetryCode(err.GetErrorCode()) || operation_setting.IsAlwaysSkipRetryStatusCode(code) {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if operation_setting.ShouldRetryByStatusCode(code) {
		return PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}
	}
	return PolicyDecision{Action: "stop", Reason: "status_not_retryable", Source: "global"}
}

// isReasoningParameterError identifies the upstream 400 responses that can be
// recovered by selecting another channel for the same public model alias.
// Generic client errors stay non-retryable so malformed requests are not sent
// to multiple upstreams.
func isReasoningParameterError(err *types.NewAPIError) bool {
	if err == nil || err.GetOriginalStatusCode() != http.StatusBadRequest || err.GetErrorType() != types.ErrorTypeOpenAIError {
		return false
	}
	openAIError, ok := err.RelayError.(types.OpenAIError)
	if !ok {
		return false
	}

	param := strings.ToLower(strings.TrimSpace(openAIError.Param))
	if param == "reasoning_effort" || param == "reasoning.effort" {
		return true
	}
	message := strings.ToLower(openAIError.Message)
	if !strings.Contains(message, "reasoning") || !strings.Contains(message, "effort") {
		return false
	}
	return strings.Contains(message, "unsupported") ||
		strings.Contains(message, "not supported") ||
		strings.Contains(message, "unrecognized") ||
		strings.Contains(message, "unknown parameter") ||
		strings.Contains(message, "invalid value")
}

func ShouldRetryRelayError(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	return DecideRelayRetry(c, openaiErr, retryTimes).Action == "retry"
}

// ChannelErrorDisplayPolicy is the snapshot for one upstream attempt. The same
// approved text is used for the wire response and the public usage log.
type ChannelErrorDisplayPolicy struct {
	Default dto.UpstreamErrorDisplaySettings
	Record  *model.ChannelErrorRecord
	Global  model.UpstreamErrorRule
}

func GenericUpstreamErrorMessage() string { return dto.DefaultUpstreamErrorDisplayMessage }

func (p *ChannelErrorDisplayPolicy) publicSettings() dto.UpstreamErrorDisplaySettings {
	if p == nil {
		return dto.NormalizeUpstreamErrorDisplaySettings(nil)
	}
	if p.Global.Valid() {
		return dto.UpstreamErrorDisplaySettings{Message: p.Global.Message, StatusCode: p.Global.StatusCode}
	}
	if record := p.Record; record != nil && record.DisplayMode == dto.ChannelErrorDisplayModeCustom {
		rule := dto.ChannelErrorDisplayRule{Mode: record.DisplayMode, StatusCode: record.DisplayStatusCode, Message: record.DisplayMessage}
		if rule.Validate() == nil {
			return dto.UpstreamErrorDisplaySettings{Message: strings.TrimSpace(rule.Message), StatusCode: rule.StatusCode}
		}
	}
	// Missing, invalid and legacy original rules must never expose a live provider message.
	return dto.NormalizeUpstreamErrorDisplaySettings(&p.Default)
}

func (p *ChannelErrorDisplayPolicy) ClientError(format types.RelayFormat, upstream *types.NewAPIError) *types.NewAPIError {
	result := upstream.ClientCopy()
	public := p.publicSettings()
	if format == types.RelayFormatClaude {
		result.SetClaudeClientError(public.Message, "upstream_error", types.ErrorCodeUpstreamServiceUnavailable, public.StatusCode)
	} else {
		result.SetOpenAIClientError(public.Message, "upstream_error", types.ErrorCodeUpstreamServiceUnavailable, public.StatusCode)
	}
	return result
}

func ProcessChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) *ChannelErrorDisplayPolicy {
	policy := &ChannelErrorDisplayPolicy{Default: dto.NormalizeUpstreamErrorDisplaySettings(nil)}
	if err == nil {
		return policy
	}
	if relayInfo != nil && relayInfo.ChannelMeta != nil {
		policy.Default = dto.NormalizeUpstreamErrorDisplaySettings(relayInfo.ChannelOtherSettings.UpstreamErrorDisplay)
	}
	upstreamURLs := common.UpstreamAddresses(c)
	clientErr := SanitizeClientUpstreamError(relayInfo, err, channelError.UsingKey)
	logger.LogError(c, common.LogText("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(clientErr.MaskSensitiveErrorWithStatusCode(upstreamURLs...))))
	if ShouldDisableChannel(err) && channelError.AutoBan {
		reason := clientErr.MaskSensitiveErrorWithStatusCode(upstreamURLs...)
		gopool.Go(func() {
			DisableChannel(channelError, reason)
		})
	}

	requestPath := ""
	if c.Request != nil && c.Request.URL != nil {
		requestPath = c.Request.URL.Path
	}
	requestModel := c.GetString("original_model")
	multiKeyIndex := 0
	secrets := []string{channelError.UsingKey}
	if relayInfo != nil {
		if relayInfo.ClientModelName() != "" {
			requestModel = relayInfo.ClientModelName()
		}
		if relayInfo.ChannelMeta != nil {
			multiKeyIndex = relayInfo.ChannelMultiKeyIndex
			secrets = append(secrets, relayInfo.ApiKey)
		}
	}
	sampleMessage := relaycommon.ClientVisibleErrorMessage(relayInfo, err.MaskSensitiveError(upstreamURLs...))
	sampleMessage = SanitizeUpstreamErrorMessage(sampleMessage, secrets...)
	errorType, errorCode := ChannelErrorAuditLabels(relayInfo, err, secrets...)
	key, _ := model.ChannelErrorRecord{UpstreamStatusCode: err.GetOriginalStatusCode(), ErrorType: errorType, ErrorCode: errorCode, SampleMessage: sampleMessage}.GroupKey()
	policy.Global = model.CurrentUpstreamErrorRule(key)
	if channelError.ChannelId > 0 && model.DB != nil {
		record, recordErr := model.UpsertChannelErrorRecord(model.ChannelErrorRecordInput{
			ChannelID:          channelError.ChannelId,
			RequestPath:        requestPath,
			RequestModel:       requestModel,
			UpstreamStatusCode: err.GetOriginalStatusCode(),
			FinalStatusCode:    err.StatusCode,
			ErrorType:          errorType,
			ErrorCode:          errorCode,
			SampleMessage:      sampleMessage,
			RequestID:          c.GetString(common.RequestIdKey),
			MultiKeyIndex:      multiKeyIndex,
		})
		if recordErr != nil {
			logger.LogWarn(c, fmt.Sprintf("failed to aggregate channel error for channel #%d: %v", channelError.ChannelId, recordErr))
		} else {
			policy.Record = record
		}
	}
	recordRelayErrorLog(c, channelError.ChannelId, err, relayInfo, policy, channelError.UsingKey)
	return policy
}

// RecordRelayErrorLog writes the error log of a failed relay request when
// error logs are on. channelId is 0 for a request that reached no channel.
func RecordRelayErrorLog(c *gin.Context, channelId int, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo, secrets ...string) {
	recordRelayErrorLog(c, channelId, err, relayInfo, nil, secrets...)
}

func recordRelayErrorLog(c *gin.Context, channelId int, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo, policy *ChannelErrorDisplayPolicy, secrets ...string) {
	if err == nil || !constant.ErrorLogEnabled || !types.IsRecordErrorLog(err) {
		return
	}
	userId := c.GetInt("id")
	tokenName := c.GetString("token_name")
	modelName := c.GetString("original_model")
	if name := relayInfo.ClientModelName(); name != "" {
		modelName = name
	}
	tokenId := c.GetInt("token_id")
	userGroup := c.GetString("group")
	other := model.NewLogOther()
	if c.Request != nil && c.Request.URL != nil {
		other.SetPublic("request_path", c.Request.URL.Path)
	}
	upstreamURLs := common.UpstreamAddresses(c)
	secrets = append(secrets, upstreamURLs...)
	clientErr := SanitizeClientUpstreamError(relayInfo, err, secrets...)
	errorType, errorCode := ChannelErrorAuditLabels(relayInfo, err, secrets...)
	diagnostic := clientErr.MaskSensitiveErrorWithStatusCode(upstreamURLs...)
	public := policy.publicSettings()
	if policy == nil && err.GetErrorType() == types.ErrorTypeNewAPIError {
		switch err.GetErrorCode() {
		case types.ErrorCodeRequestRejected, types.ErrorCodeRequestPluginFailed, types.ErrorCodeResponseRejected:
			// Local request plugin decisions have their own public contract.
			public.Message, public.StatusCode = diagnostic, err.StatusCode
		}
	}
	if diagnostic != public.Message {
		other.SetAdmin("upstream_error", diagnostic)
	}
	other.SetAdmin("error_type", errorType)
	other.SetAdmin("error_code", errorCode)
	other.SetAdmin("upstream_status_code", err.GetOriginalStatusCode())
	other.SetPublic("public_error", true)
	other.SetPublic("status_code", public.StatusCode)
	AppendRelayLogAdminInfo(c, relayInfo, other)
	appendRequestPluginRecord(relayInfo, other)
	AppendResponseModelLogInfo(relayInfo, other)
	AppendTaskPluginContextAuditInfo(c, other)
	startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	if startTime.IsZero() {
		startTime = time.Now()
	}
	useTimeSeconds := int(time.Since(startTime).Seconds())
	model.RecordErrorLog(c, userId, channelId, modelName, tokenName, public.Message, tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
}
