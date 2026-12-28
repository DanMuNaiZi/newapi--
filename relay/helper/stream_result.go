package helper

import (
	"errors"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// StreamResult is passed to each dataHandler invocation, providing methods
// to record soft errors, signal fatal stops, or mark normal completion.
// StreamScannerHandler checks IsStopped() after each callback invocation.
type StreamResult struct {
	status            *relaycommon.StreamStatus
	upstreamEventType string
	stopped           bool
	done              bool
}

func newStreamResult(status *relaycommon.StreamStatus) *StreamResult {
	return &StreamResult{status: status}
}

// Error records a soft error. The stream continues processing.
// Can be called multiple times per chunk.
func (r *StreamResult) Error(err error) {
	if err == nil {
		return
	}
	r.status.RecordError(err.Error())
	var apiErr *types.NewAPIError
	if errors.As(err, &apiErr) {
		r.status.MarkFailed(string(apiErr.GetErrorCode()), apiErr.ToOpenAIError().Type, apiErr.StatusCode)
	}
}

// Stop records a fatal error and marks the stream to stop after this chunk.
func (r *StreamResult) Stop(err error) {
	r.Error(err)
	r.status.SetEndReason(relaycommon.StreamEndReasonHandlerStop, err)
	r.stopped = true
}

// Done signals that the handler has finished processing normally
// (e.g., Dify "message_end"). The stream stops after this chunk.
func (r *StreamResult) Done() {
	r.status.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	r.stopped = true
	r.done = true
}

// IsStopped returns whether Stop() or Done() was called during this chunk.
func (r *StreamResult) IsStopped() bool {
	return r.stopped
}

// reset clears the per-chunk stopped flag so the object can be reused.
func (r *StreamResult) reset() {
	r.stopped = false
}

// OpenAIStreamFailure reads the common error envelope used in chat, image and
// other OpenAI-compatible streams without decoding successful payloads.
func OpenAIStreamFailure(data string, eventNames ...string) *types.NewAPIError {
	errorValue := ojson.Get(data, "error")
	eventType := strings.ToLower(strings.TrimSpace(ojson.Get(data, "type").Str))
	isError := eventType == "error" || eventType == "upstream_error"
	for _, name := range eventNames {
		switch strings.ToLower(name) {
		case "error", "upstream_error", "response.failed", "response.error":
			isError = true
		}
	}
	if !errorValue.Exists() && !isError {
		return nil
	}
	upstream := dto.GetOpenAIError(errorValue.Value())
	if upstream == nil {
		if !isError {
			return nil
		}
		upstream = &types.OpenAIError{}
	}
	if upstream.Message == "" {
		upstream.Message = ojson.Get(data, "message").Str
	}
	if upstream.Message == "" {
		upstream.Message = data
		if upstream.Message == "" {
			upstream.Message = "upstream response stream failed"
		}
	}
	if upstream.Code == nil {
		upstream.Code = ojson.Get(data, "code").Value()
	}
	return types.WithOpenAIError(*upstream, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}

func (r *StreamResult) UpstreamEventType() string {
	return r.upstreamEventType
}

// PublicStreamFailure applies channel policy at the point a handler emits an
// in-band error. Keep the original error for stream status and diagnostics.
func PublicStreamFailure(info *relaycommon.RelayInfo, upstream *types.NewAPIError) *types.NewAPIError {
	if info.ProjectStreamFailure != nil {
		return info.ProjectStreamFailure(upstream)
	}
	var policy *service.ChannelErrorDisplayPolicy
	return policy.ClientError(info.RelayFormat, upstream)
}

// WriteStreamFailure projects and emits an in-band error in the target format.
func WriteStreamFailure(c *gin.Context, info *relaycommon.RelayInfo, upstream *types.NewAPIError) error {
	clientErr := PublicStreamFailure(info, upstream)
	if info.RelayFormat == types.RelayFormatOpenAIResponses {
		return WriteResponsesStreamError(c, clientErr)
	}
	if info.RelayFormat == types.RelayFormatClaude {
		return ClaudeData(c, dto.ClaudeResponse{Type: "error", Error: clientErr.ToClaudeError(common.UpstreamAddresses(c)...)})
	}
	return ObjectData(c, gin.H{"error": clientErr.ToOpenAIError(common.UpstreamAddresses(c)...)})
}

func WriteResponsesStreamError(c *gin.Context, clientErr *types.NewAPIError) error {
	wire := clientErr.ToOpenAIError(common.UpstreamAddresses(c)...)
	event := dto.ResponsesStreamResponse{Type: "error", Code: string(clientErr.GetErrorCode()), Message: wire.Message}
	data, err := common.Marshal(event)
	if err != nil {
		return err
	}
	return ResponseChunkData(c, event, string(data))
}
