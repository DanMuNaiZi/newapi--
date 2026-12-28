package service

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/tokenkit"
)

// ResponsesUsageAccumulator owns the accounting facts for one Responses stream.
// HTTP SSE and WebSocket transports feed the same events into it, then settle
// Finish's usage through the normal text billing path, including interrupted
// streams. Observe and Finish must be called by the same stream owner.
type ResponsesUsageAccumulator struct {
	info           *relaycommon.RelayInfo
	usage          *dto.Usage
	outputText     strings.Builder
	imageCounter   relaycommon.ImageGenerationCallCounter
	imageCommitted bool
	started        bool
	finished       bool
}

func NewResponsesUsageAccumulator(info *relaycommon.RelayInfo) *ResponsesUsageAccumulator {
	return &ResponsesUsageAccumulator{info: info, usage: &dto.Usage{}}
}

// Observe feeds one decoded stream event. raw is the same event's wire bytes;
// the vendor tool-usage reader runs on it once, at the terminal event.
func (a *ResponsesUsageAccumulator) Observe(event *dto.ResponsesStreamResponse, raw []byte) {
	if a == nil || event == nil || a.finished {
		return
	}
	if event.Response != nil {
		a.info.ObserveResponseModel(event.Response.Model)
	}
	a.started = true
	ObserveResponsesOutcome(a.info, event)
	switch event.Type {
	case "response.completed", "response.done", "response.failed", "response.error", "response.incomplete", "response.cancelled", "response.canceled":
		if event.Response != nil {
			ApplyResponsesUsage(a.usage, event.Response.Usage)
			if a.outputText.Len() == 0 {
				// Some upstreams carry the output only on the terminal event.
				a.outputText.WriteString(relayconvert.ExtractOutputTextFromResponses(event.Response))
			}
		}
		// Vendor counts are cumulative on the terminal event and replace the
		// web_search_call items counted from output_item.done.
		a.info.ApplyVendorToolUsage(raw)
		if a.imageCommitted {
			return
		}
		// Images that completed before any terminal, failed ones included,
		// were delivered and stay billable; Observe still skips unfinished
		// image items.
		if event.Response != nil {
			for i := range event.Response.Output {
				a.imageCounter.Observe(&event.Response.Output[i], &i)
			}
		}
		a.imageCounter.Commit(a.info)
		a.imageCommitted = true
	case "response.output_text.delta", "response.function_call_arguments.delta",
		"response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.refusal.delta":
		// Every delta kind here is generated output that upstream bills as
		// output tokens, so all of them feed the missing-usage estimate.
		a.outputText.WriteString(event.Delta)
	case dto.ResponsesOutputTypeItemDone:
		if event.Item == nil {
			return
		}
		switch event.Item.Type {
		case dto.BuildInCallWebSearchCall, dto.BuildInCallFileSearchCall, dto.BuildInCallFunctionCall:
			a.info.CountBillableToolCall(event.Item.Type, event.Item.Name)
		case dto.ResponsesOutputTypeImageGenerationCall:
			if !a.imageCommitted {
				a.imageCounter.Observe(event.Item, event.OutputIndex)
			}
		}
	}
}

func (a *ResponsesUsageAccumulator) Finish() *dto.Usage {
	if a.finished {
		return a.usage
	}
	a.finished = true
	// A final image item can already have reached the client before the stream
	// disconnects, so completed tool usage is retained even without a terminal.
	if !a.imageCommitted {
		a.imageCounter.Commit(a.info)
		a.imageCommitted = true
	}
	if a.usage.CompletionTokens == 0 {
		if output := a.outputText.String(); output != "" {
			a.usage.CompletionTokens = tokenkit.Count(a.info.GetUpstreamModelName(), output)
		}
	}
	// Upstream bills the prompt as soon as it starts generating, so a stream
	// that produced any event but no usage still owes its input tokens unless
	// upstream reported an explicit failure.
	billsPrompt := a.usage.CompletionTokens != 0 || (a.started && !a.info.StreamStatus.ResponseFailed())
	if a.usage.PromptTokens == 0 && billsPrompt {
		a.usage.PromptTokens = a.info.GetEstimatePromptTokens()
	}
	a.usage.TotalTokens = a.usage.PromptTokens + a.usage.CompletionTokens
	if a.usage.BillingUsage != nil {
		a.usage.BillingUsage = dto.CloneBillingUsageWithEstimatedCompletion(a.usage.BillingUsage, a.usage.CompletionTokens)
	}
	return a.usage
}

// ObserveResponsesOutcome records the protocol outcome of one Responses event
// on the stream status for health classification. Only codes and types are
// kept; messages never leave the event.
func ObserveResponsesOutcome(info *relaycommon.RelayInfo, event *dto.ResponsesStreamResponse) {
	if info == nil || info.StreamStatus == nil || event == nil {
		return
	}
	var responseStatus string
	if event.Response != nil {
		_ = common.Unmarshal(event.Response.Status, &responseStatus)
	}
	switch {
	case event.Type == "error" || event.Type == "response.failed" || event.Type == "response.error" || responseStatus == "failed":
		code, errorType := event.Code, ""
		if event.Response != nil {
			if oaiErr := event.Response.GetOpenAIError(); oaiErr != nil {
				if oaiErr.Code != nil {
					code = fmt.Sprint(oaiErr.Code)
				}
				errorType = oaiErr.Type
			}
		}
		info.StreamStatus.MarkFailed(code, errorType, 0)
	case event.Type == "response.incomplete" || responseStatus == "incomplete":
		reason := ""
		if event.Response != nil && event.Response.IncompleteDetails != nil {
			reason = event.Response.IncompleteDetails.Reason
		}
		info.StreamStatus.MarkIncomplete(reason)
	case event.Type == "response.cancelled" || event.Type == "response.canceled" || responseStatus == "cancelled":
		info.StreamStatus.MarkCancelled()
	case event.Type == "response.completed" || event.Type == "response.done" || responseStatus == "completed":
		info.StreamStatus.MarkCompleted()
	}
}

func ApplyResponsesUsage(dst *dto.Usage, src *dto.Usage) {
	if dst == nil || src == nil {
		return
	}
	incoming := relayconvert.NormalizeResponsesUsage(src)
	if src.InputTokensDetails != nil {
		inputDetails := src.InputTokensDetails.Clone()
		incoming.InputTokensDetails = &inputDetails
	}
	if src.OutputTokensDetails != nil {
		incoming.CompletionTokenDetails = *src.OutputTokensDetails
	}
	incoming.PromptCacheHitTokens = src.PromptCacheHitTokens
	dto.MergeUsageNonZero(dst, incoming)
	outputDetails := dst.CompletionTokenDetails
	if outputDetails != (dto.OutputTokenDetails{}) {
		dst.OutputTokensDetails = &outputDetails
	}
}

// ResponsesStreamFailure identifies provider failures from their original protocol event.
func ResponsesStreamFailure(event *dto.ResponsesStreamResponse) *types.OpenAIError {
	if event == nil {
		return nil
	}
	explicitFailure := event.Type == "error" || event.Type == "response.failed" || event.Type == "response.error"
	switch event.Type {
	case "error", "response.failed", "response.error", "response.incomplete", "response.completed", "response.done":
	default:
		return nil
	}
	if event.Response != nil {
		if upstreamError := event.Response.GetOpenAIError(); upstreamError != nil {
			return upstreamError
		}
		var status string
		_ = common.Unmarshal(event.Response.Status, &status)
		explicitFailure = explicitFailure || status == "failed"
	}
	if !explicitFailure {
		return nil
	}
	message, code := event.Message, event.Code
	if message == "" {
		message = "upstream response failed"
	}
	if code == "" {
		code = "server_error"
	}
	return &types.OpenAIError{Type: "server_error", Code: code, Message: message}
}

// ProjectResponsesFailureEvent emits only the public error and protocol identity,
// lifecycle and usage fields. Never copy vendor diagnostic envelopes to a client.
func ProjectResponsesFailureEvent(payload []byte, upstreamModel, clientModel string, clientError types.OpenAIError) ([]byte, error) {
	var envelope map[string]common.RawMessage
	if err := common.Unmarshal(payload, &envelope); err != nil {
		return nil, err
	}
	projected := make(map[string]common.RawMessage)
	for _, k := range []string{"type", "event_id", "stream_id", "response_id"} {
		var val string
		if raw, ok := envelope[k]; ok && common.Unmarshal(raw, &val) == nil && val != "" {
			projected[k] = raw
		}
	}
	var sequence int64
	if raw, ok := envelope["sequence_number"]; ok && common.Unmarshal(raw, &sequence) == nil {
		projected["sequence_number"] = raw
	}
	if common.JsonRawMessageToString(envelope["type"]) == "error" {
		for k, v := range map[string]any{"code": clientError.Code, "message": clientError.Message, "param": clientError.Param} {
			data, err := common.Marshal(v)
			if err != nil {
				return nil, err
			}
			projected[k] = data
		}
		return common.Marshal(projected)
	}
	var upstream map[string]common.RawMessage
	if len(envelope["response"]) != 0 {
		if err := common.Unmarshal(envelope["response"], &upstream); err != nil {
			return nil, err
		}
	}
	response := make(map[string]common.RawMessage)
	for _, k := range []string{"id", "object", "status"} {
		var val string
		if raw, ok := upstream[k]; ok && common.Unmarshal(raw, &val) == nil && val != "" {
			response[k] = raw
		}
	}
	for _, k := range []string{"created_at", "completed_at"} {
		var val dto.IntValue
		if raw, ok := upstream[k]; ok && common.Unmarshal(raw, &val) == nil {
			response[k] = raw
		}
	}
	var usage *struct {
		InputTokens         int                     `json:"input_tokens"`
		OutputTokens        int                     `json:"output_tokens"`
		TotalTokens         int                     `json:"total_tokens"`
		InputTokensDetails  *dto.InputTokenDetails  `json:"input_tokens_details,omitempty"`
		OutputTokensDetails *dto.OutputTokenDetails `json:"output_tokens_details,omitempty"`
	}
	if raw, ok := upstream["usage"]; ok && common.Unmarshal(raw, &usage) == nil && usage != nil {
		data, err := common.Marshal(usage)
		if err != nil {
			return nil, err
		}
		response["usage"] = data
	}
	if upstreamModel != "" && clientModel != "" {
		data, err := common.Marshal(clientModel)
		if err != nil {
			return nil, err
		}
		response["model"] = data
	}
	data, err := common.Marshal(clientError)
	if err != nil {
		return nil, err
	}
	response["error"] = data
	projected["response"], err = common.Marshal(response)
	if err != nil {
		return nil, err
	}
	return common.Marshal(projected)
}
