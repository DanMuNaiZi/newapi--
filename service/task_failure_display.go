package service

import (
	"context"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func taskFailureRecord(task *model.Task) model.ChannelErrorRecordInput {
	requestID := task.PrivateData.RequestId
	if task.PrivateData.Execution != nil && task.PrivateData.Execution.RequestID != "" {
		requestID = task.PrivateData.Execution.RequestID
	}
	requestPath := "/v1/tasks/:task_id"
	if task.Platform == "midjourney" {
		requestPath = "/mj/task/:task_id/fetch"
	}
	return model.ChannelErrorRecordInput{
		ChannelID:       task.ChannelId,
		RequestPath:     requestPath,
		RequestModel:    task.Properties.OriginModelName,
		FinalStatusCode: http.StatusBadGateway,
		ErrorType:       "task_failure",
		SampleMessage:   TaskFailureDiagnostic(task),
		RequestID:       requestID,
	}
}

// TaskFailureDiagnostic is for authorized management views only. Persisted
// provider text stays private and known secrets are still removed.
func TaskFailureDiagnostic(task *model.Task) string {
	if task == nil || task.Status != model.TaskStatusFailure {
		return ""
	}
	return projectTaskFailureReason(task, task.FailReason)
}

// RecordTaskUpstreamFailure exposes a persisted failure for administrator
// review. A read of an existing task never creates or increments a record.
func RecordTaskUpstreamFailure(ctx context.Context, task *model.Task) {
	if task == nil || task.Status != model.TaskStatusFailure || task.ChannelId <= 0 || model.DB == nil || strings.TrimSpace(task.FailReason) == "" {
		return
	}
	record := taskFailureRecord(task)
	if record.SampleMessage == "" {
		return
	}
	if _, err := model.UpsertChannelErrorRecord(record); err != nil {
		logger.LogWarn(ctx, common.LogText("Failed to aggregate channel error for task %s", task.TaskID))
	}
}

// ProjectTaskStreamFailure records an error frame without affecting the
// stream's settlement, status, or subsequent submission parsing.
func ProjectTaskStreamFailure(c *gin.Context, info *relaycommon.RelayInfo, reason string) string {
	policy := ChannelErrorDisplayPolicy{}
	if info != nil && info.ChannelMeta != nil {
		policy.Default = dto.NormalizeUpstreamErrorDisplaySettings(info.ChannelOtherSettings.UpstreamErrorDisplay)
		if info.ChannelId > 0 && model.DB != nil && reason != "" {
			knownSecrets := append(common.UpstreamAddresses(c), info.ApiKey)
			diagnostic := relaycommon.ClientVisibleErrorMessage(info, reason)
			sample := SanitizeUpstreamErrorMessage(diagnostic, knownSecrets...)
			key, _ := model.ChannelErrorRecord{ErrorType: "task_stream_failure", SampleMessage: sample}.GroupKey()
			policy.Global = model.CurrentUpstreamErrorRule(key)
			var err error
			policy.Record, err = model.UpsertChannelErrorRecord(model.ChannelErrorRecordInput{
				ChannelID: info.ChannelId, RequestPath: c.Request.URL.Path, RequestModel: info.ClientModelName(),
				FinalStatusCode: http.StatusBadGateway, ErrorType: "task_stream_failure",
				SampleMessage: sample,
				RequestID:     c.GetString(common.RequestIdKey), MultiKeyIndex: info.ChannelMultiKeyIndex,
			})
			if err != nil {
				logger.LogWarn(c, common.LogText("Failed to aggregate channel error for channel #%d", info.ChannelId))
			}
		}
	}
	return policy.publicSettings().Message
}

func channelErrorDefaults(ids []int) (map[int]*dto.UpstreamErrorDisplaySettings, error) {
	defaults := make(map[int]*dto.UpstreamErrorDisplaySettings, len(ids))
	if len(ids) == 0 {
		return defaults, nil
	}
	var channels []model.Channel
	if err := model.DB.Select("id", "settings").Where("id IN ?", ids).Find(&channels).Error; err != nil {
		return nil, err
	}
	for _, channel := range channels {
		var settings dto.ChannelOtherSettings
		if common.UnmarshalJsonStr(channel.OtherSettings, &settings) == nil {
			defaults[channel.Id] = settings.UpstreamErrorDisplay
		}
	}
	return defaults, nil
}

// TaskFailureMessages reads the current display settings and approved rules
// for a page of tasks in at most two queries. Lookup errors safely fall back
// to the default message and never fail a task query.
func TaskFailureMessages(tasks []*model.Task) map[*model.Task]string {
	messages := make(map[*model.Task]string)
	signatures := make(map[*model.Task]string)
	signatureSet := make(map[string]struct{})
	channelSet := make(map[int]struct{})
	var unresolved []*model.Task
	for _, task := range tasks {
		if task == nil || task.Status != model.TaskStatusFailure {
			continue
		}
		messages[task] = GenericUpstreamErrorMessage()
		if task.ChannelId <= 0 {
			continue
		}
		if record := taskFailureRecord(task); record.SampleMessage != "" {
			key, _ := model.ChannelErrorRecord{ErrorType: record.ErrorType, SampleMessage: record.SampleMessage}.GroupKey()
			if global := model.CurrentUpstreamErrorRule(key); global.Valid() {
				messages[task] = global.Message
				continue
			}
			signature := record.ErrorSignature()
			signatures[task] = signature
			signatureSet[signature] = struct{}{}
		}
		channelSet[task.ChannelId] = struct{}{}
		unresolved = append(unresolved, task)
	}
	if model.DB == nil || len(channelSet) == 0 {
		return messages
	}
	channelIDs := make([]int, 0, len(channelSet))
	for id := range channelSet {
		channelIDs = append(channelIDs, id)
	}
	defaults, _ := channelErrorDefaults(channelIDs)
	rules := make(map[string]*model.ChannelErrorRecord, len(signatureSet))
	if len(signatureSet) > 0 {
		keys := make([]string, 0, len(signatureSet))
		for key := range signatureSet {
			keys = append(keys, key)
		}
		if records, err := model.ChannelErrorDisplayRules(keys); err == nil {
			for i := range records {
				rules[records[i].Signature] = &records[i]
			}
		}
	}
	for _, task := range unresolved {
		policy := ChannelErrorDisplayPolicy{
			Default: dto.NormalizeUpstreamErrorDisplaySettings(defaults[task.ChannelId]),
			Record:  rules[signatures[task]],
		}
		messages[task] = policy.publicSettings().Message
	}
	return messages
}

func PublicTaskFailureMessage(task *model.Task) string {
	if task == nil || task.Status != model.TaskStatusFailure {
		return ""
	}
	return TaskFailureMessages([]*model.Task{task})[task]
}

// PublicOpenAIVideoTask gives the create and retrieve endpoints the same
// host-owned video representation for a failed task.
func PublicOpenAIVideoTask(task *model.Task) *dto.OpenAIVideo {
	video := task.ToOpenAIVideo()
	if task.Status == model.TaskStatusFailure {
		video.Error = &dto.OpenAIVideoError{
			Code:    string(types.ErrorCodeUpstreamServiceUnavailable),
			Message: PublicTaskFailureMessage(task),
		}
	}
	return video
}

// MidjourneyFailureDisplayTask maps the legacy Midjourney task to the same
// error-display input, without changing its persisted status or billing.
func MidjourneyFailureDisplayTask(task *model.Midjourney) *model.Task {
	if task == nil || (task.Status != "FAILURE" && strings.TrimSpace(task.FailReason) == "") {
		return nil
	}
	return &model.Task{
		TaskID: task.MjId, Platform: "midjourney", Status: model.TaskStatusFailure,
		FailReason: task.FailReason, ChannelId: task.ChannelId,
	}
}
