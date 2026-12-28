package jsplugin

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pluginkit"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// submitEventStream is how one SSE submission is read: client, when set, is
// the client of a native route, which receives every upstream event as it
// arrives, and frameLimit bounds each event.
type submitEventStream struct {
	client     *gin.Context
	info       *relaycommon.RelayInfo
	frameLimit int64
}

// readSubmitEvents owns only SSE framing and bounded JSON state. The plugin
// interprets data, accumulates provider output and decides when it is
// complete. On a native route the client receives the event with upstream
// diagnostics projected to the channel's public message. Once one has, the client holds
// vendor output and the submission settles instead of failing. The upstream
// finished the stream when the plugin reports completion or the upstream
// closes it, and the last result settles as usual. A stream that stops any
// other way (a read error, the idle timeout or the submission deadline, a
// failed hook, invalid state or changes, a size limit) is reported stopped:
// the plugin did not see the end of the vendor's work, so its usage cannot
// lower the reserved charge, and the client's stream is cut off rather than
// closed. A result that invalid changes left half applied is never published.
func (a *TaskAdaptor) readSubmitEvents(parent context.Context, resp *http.Response, driverContext map[string]any, stream submitEventStream) (_ any, stopped bool, _ error) {
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mediaType != "text/event-stream" {
		return nil, false, fmt.Errorf("expected a text/event-stream submit response")
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	stopClose := context.AfterFunc(ctx, func() { _ = resp.Body.Close() })
	defer stopClose()
	idleTimeout := time.Duration(constant.StreamingTimeout) * time.Second
	if idleTimeout <= 0 {
		idleTimeout = 30 * time.Second
	}
	timer := time.AfterFunc(idleTimeout, func() { cancel(fmt.Errorf("task submit stream idle timeout")) })
	defer timer.Stop()

	scanner := helper.NewStreamScanner(resp.Body, int(stream.frameLimit)+1)
	hook := "parseSubmitEvent"
	var accumulated *pluginruntime.JSONState
	if pluginruntime.UsesSubmitEventDelta(a.plugin.Meta, a.plugin.Engine) {
		hook = "parseSubmitEventDelta"
		accumulated = pluginruntime.NewJSONState(maxTaskPluginPersistedJSONBytes)
	}
	var state any
	var data []string
	var eventName, lastID string
	var frame strings.Builder
	relayed, completed := false, false
	var readErr error
	frameBytes := 0
	firstLine := true
	for scanner.Scan() {
		if readErr = context.Cause(ctx); readErr != nil {
			break
		}
		timer.Reset(idleTimeout)
		line := scanner.Text()
		if firstLine {
			line = strings.TrimPrefix(line, "\ufeff")
			firstLine = false
		}
		frameBytes += len(line) + 1
		if int64(frameBytes) > stream.frameLimit {
			readErr = fmt.Errorf("task submit SSE event exceeds size limit")
			break
		}
		if stream.client != nil {
			frame.WriteString(line)
			frame.WriteByte('\n')
		}
		if line != "" {
			field, value, _ := strings.Cut(line, ":")
			value, _ = strings.CutPrefix(value, " ")
			switch field {
			case "data":
				data = append(data, value)
			case "event":
				eventName = value
			case "id":
				if !strings.ContainsRune(value, '\x00') {
					lastID = value
				}
			}
			continue
		}
		frameBytes = 0
		eventData := strings.Join(data, "\n")
		if stream.client != nil {
			relaySubmitEvent(stream.client, stream.info, frame.String(), eventName, eventData)
			frame.Reset()
			relayed = true
		}
		if len(data) == 0 {
			eventName = ""
			continue
		}
		if eventName == "" {
			eventName = "message"
		}
		event := pluginkit.SubmitEvent{Event: eventName, ID: lastID, Data: eventData}
		result, err := a.plugin.CallSubmitEvent(ctx, hook, driverContext, event, state)
		if err != nil {
			readErr = err
			break
		}
		nextState, encoded, done := result.State, result.StateJSON, result.Done
		if accumulated != nil {
			if err = accumulated.Apply(ctx, result.Changes); err != nil {
				readErr = fmt.Errorf("invalid submit stream changes: %w", err)
				accumulated, state = nil, nil
				break
			}
		}
		// Keep the exact encoded-byte limit above. Plain JSON state goes back
		// to the next event as is; codec-specific values (for example exported
		// typed arrays) retain the old normalization.
		if isPlainJSONValue(nextState, 0) {
			state = nextState
		} else {
			var decoded any
			if err = common.Unmarshal(encoded, &decoded); err != nil {
				readErr = err
				break
			}
			state = decoded
		}
		if done {
			completed = true
			break
		}
		data = nil
		eventName = ""
	}
	if !completed && readErr == nil {
		readErr = context.Cause(ctx)
	}
	if !completed && readErr == nil && scanner.Err() != nil {
		readErr = fmt.Errorf("read task submit stream: %w", scanner.Err())
	}
	result := state
	if accumulated != nil {
		var valueErr error
		if result, valueErr = accumulated.Value(); valueErr != nil && readErr == nil {
			readErr = valueErr
		}
	}
	switch {
	case readErr == nil && completed:
		return result, false, nil
	case !relayed:
		if readErr == nil {
			readErr = fmt.Errorf("task submit stream ended before the plugin reported completion")
		}
		return nil, false, readErr
	case readErr == nil:
		logger.LogDebug(stream.client, "task_plugin subsystem=adaptor event=relayed_stream_closed plugin=%q reason=eof_before_done", a.plugin.Meta.Key)
		return result, false, nil
	default:
		logger.LogWarn(stream.client, common.LogText("task plugin %s settles a relayed submit stream that stopped early at the reserved quota: %s", a.plugin.Meta.Key, readErr.Error()))
		// The client's stream is cut off rather than closed, so a downstream
		// gateway relaying it keeps its reservation too.
		_ = http.NewResponseController(stream.client.Writer).SetWriteDeadline(time.Now())
		return result, true, nil
	}
}

// relaySubmitEvent keeps the vendor framing for output events. Failed frames
// retain only the public error and known fields needed by native clients.
func relaySubmitEvent(c *gin.Context, info *relaycommon.RelayInfo, frame, eventName, data string) {
	name := strings.ToLower(strings.TrimSpace(eventName))
	kind := strings.ToLower(gjson.Get(data, "type").String())
	upstreamCode := gjson.Get(data, "code")
	upstreamError := gjson.Get(data, "error")
	status := strings.ToLower(gjson.Get(data, "status").String())
	trimmed := strings.TrimSpace(data)
	malformed := trimmed != "" && trimmed != "[DONE]" && !gjson.Valid(data)
	isFailureKind := func(value string) bool {
		return value == "error" || value == "failed" || value == "failure" ||
			strings.HasSuffix(value, ".error") || strings.HasSuffix(value, "_error") ||
			strings.HasSuffix(value, ".failed") || strings.HasSuffix(value, "_failed")
	}
	hasErrorCode := upstreamCode.Exists() && upstreamCode.Type != gjson.Null && upstreamCode.String() != "" &&
		upstreamCode.String() != "0" && !strings.EqualFold(upstreamCode.String(), "success")
	if isFailureKind(name) || isFailureKind(kind) || isFailureKind(status) || hasErrorCode ||
		(upstreamError.Exists() && upstreamError.Type != gjson.False && upstreamError.Type != gjson.Null && upstreamError.String() != "") ||
		malformed {
		code := string(types.ErrorCodeUpstreamServiceUnavailable)
		var reason string
		if !malformed && upstreamError.Type == gjson.String {
			reason = strings.TrimSpace(upstreamError.Str)
		}
		if !malformed && reason == "" {
			reason = strings.TrimSpace(gjson.Get(data, "error.code").String() + " " + gjson.Get(data, "error.message").String())
		}
		if !malformed && reason == "" {
			reason = strings.TrimSpace(upstreamCode.String() + " " + gjson.Get(data, "message").String())
		}
		message := service.ProjectTaskStreamFailure(c, info, reason)
		public := map[string]any{"error": map[string]string{"code": code, "message": message}}
		// DashScope native clients read code and message at the top level.
		if hasErrorCode || gjson.Get(data, "message").Exists() {
			public["code"], public["message"] = code, message
		}
		// Seedream clients need the image slot to identify a partial failure.
		if name == "image_generation.partial_failed" || kind == "image_generation.partial_failed" {
			public["type"] = "image_generation.partial_failed"
			if index := gjson.Get(data, "image_index"); index.Type == gjson.Number {
				public["image_index"] = index.Int()
			}
			name = "image_generation.partial_failed"
		} else {
			name = "error"
		}
		event := "event: " + name
		if name == "error" && strings.EqualFold(c.GetHeader("X-DashScope-Sse"), "enable") {
			// Legacy DashScope clients match the literal prefix without a space.
			event = "event:error"
		}
		body, _ := common.Marshal(public)
		frame = event + "\ndata: " + string(body) + "\n\n"
	}
	helper.SetEventStreamHeaders(c)
	_, _ = c.Writer.WriteString(frame)
	c.Writer.Flush()
}
