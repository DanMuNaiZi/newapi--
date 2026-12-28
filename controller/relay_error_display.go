package controller

import (
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type channelErrorDisplayPolicy = service.ChannelErrorDisplayPolicy

// shouldProcessRelayChannelError separates failures produced by the selected
// upstream channel from failures produced locally while preparing the request.
// Local validation, billing, authentication, and configuration errors must
// keep their existing client contract and must not be recorded as channel
// health failures or hidden behind the upstream generic message.
func shouldProcessRelayChannelError(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	// Provider adapters may legitimately return an OpenAI/Claude error whose
	// machine code happens to match one of the local error constants (for
	// example, "invalid_request"). Only classify those constants as local when
	// the gateway itself created a NewAPIError envelope.
	if err.GetErrorType() != types.ErrorTypeNewAPIError {
		return true
	}

	switch err.GetErrorCode() {
	case types.ErrorCodeInvalidRequest,
		types.ErrorCodeRequestRejected, types.ErrorCodeRequestPluginFailed, types.ErrorCodeResponseRejected,
		types.ErrorCodeSensitiveWordsDetected,
		types.ErrorCodeViolationFeeGrokCSAM,
		types.ErrorCodeCountTokenFailed,
		types.ErrorCodeModelPriceError,
		types.ErrorCodeInvalidApiType,
		types.ErrorCodeJsonMarshalFailed,
		types.ErrorCodeGenRelayInfoFailed,
		types.ErrorCodeReadRequestBodyFailed,
		types.ErrorCodeConvertRequestFailed,
		types.ErrorCodeAccessDenied,
		types.ErrorCodeBadRequestBody,
		types.ErrorCodeQueryDataError,
		types.ErrorCodeUpdateDataError,
		types.ErrorCodeInsufficientUserQuota,
		types.ErrorCodePreConsumeTokenQuotaFailed,
		types.ErrorCodeChannelParamOverrideInvalid,
		types.ErrorCodeChannelHeaderOverrideInvalid,
		types.ErrorCodeChannelModelMappedError:
		return false
	default:
		return true
	}
}

func buildClientRelayError(relayFormat types.RelayFormat, _ *relaycommon.RelayInfo, upstreamErr *types.NewAPIError, policy *channelErrorDisplayPolicy) *types.NewAPIError {
	if policy == nil || upstreamErr == nil {
		return upstreamErr.ClientCopy()
	}
	return policy.ClientError(relayFormat, upstreamErr)
}

func processRelayChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) *channelErrorDisplayPolicy {
	return service.ProcessChannelError(c, channelError, err, relayInfo)
}
