package relay

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestResponsesWSClientErrorAppliesChannelDisplayPolicyAndMappedModel(t *testing.T) {
	upstream := types.WithOpenAIError(types.OpenAIError{
		Message:  "The 'gpt-5.6-terra' model is not supported for sk-channel-secret",
		Type:     "invalid_request_error Authorization: Bearer type-secret",
		Param:    "gpt-5.6-terra token=param-secret",
		Code:     "unsupported_model",
		Metadata: []byte(`{"body":"raw-private-body"}`),
	}, http.StatusBadRequest)
	upstreamMessage := upstream.Error()

	policy := service.ChannelErrorDisplayPolicy{Default: dto.UpstreamErrorDisplaySettings{ShowDetails: true}}
	generic := policy.ClientError(types.RelayFormatOpenAIResponses, upstream)
	require.Equal(t, http.StatusServiceUnavailable, generic.StatusCode)
	require.Equal(t, dto.DefaultUpstreamErrorDisplayMessage, generic.Error())
	require.NotContains(t, generic.Error(), "gpt-5.6-terra")

	policy.Record = &model.ChannelErrorRecord{DisplayMode: dto.ChannelErrorDisplayModeOriginal}
	original := policy.ClientError(types.RelayFormatOpenAIResponses, upstream)
	require.Equal(t, http.StatusServiceUnavailable, original.StatusCode)
	require.Equal(t, dto.DefaultUpstreamErrorDisplayMessage, original.Error())
	require.NotContains(t, original.Error(), "gpt-5.6-terra")
	require.NotContains(t, original.Error(), "sk-channel-secret")
	originalWire, err := common.Marshal(original.ToOpenAIError())
	require.NoError(t, err)
	require.NotContains(t, string(originalWire), "gpt-5.6-terra")
	require.NotContains(t, string(originalWire), "type-secret")
	require.NotContains(t, string(originalWire), "param-secret")
	require.NotContains(t, string(originalWire), "raw-private-body")
	require.NotContains(t, string(originalWire), "unsupported_model")
	require.Equal(t, upstreamMessage, upstream.Error())

	policy.Record = &model.ChannelErrorRecord{
		DisplayMode:       dto.ChannelErrorDisplayModeCustom,
		DisplayStatusCode: http.StatusConflict,
		DisplayMessage:    "当前账号不支持该模型",
	}
	custom := policy.ClientError(types.RelayFormatOpenAIResponses, upstream)
	require.Equal(t, http.StatusConflict, custom.StatusCode)
	require.Equal(t, "当前账号不支持该模型", custom.Error())
}
