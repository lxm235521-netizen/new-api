package common

import (
	"testing"

	apicommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestTaskSubmitReqParsesNumericSeconds(t *testing.T) {
	var req TaskSubmitReq
	err := apicommon.Unmarshal([]byte(`{"model":"m","seconds":10,"resolution":"768p"}`), &req)
	require.NoError(t, err)
	require.Equal(t, "10", req.Seconds)
}

func TestTaskSubmitReqParsesStringSeconds(t *testing.T) {
	var req TaskSubmitReq
	err := apicommon.Unmarshal([]byte(`{"model":"m","seconds":"10"}`), &req)
	require.NoError(t, err)
	require.Equal(t, "10", req.Seconds)
}

func TestTaskSubmitReqTracksEmptyPromptAndArrayType(t *testing.T) {
	var req TaskSubmitReq
	err := apicommon.Unmarshal([]byte(`{"model":"m","prompt":""}`), &req)
	require.NoError(t, err)
	require.True(t, req.HasPrompt())

	err = apicommon.Unmarshal([]byte(`{"model":"m","images":"not-an-array"}`), &req)
	require.ErrorContains(t, err, "images")
	require.ErrorContains(t, err, "字符串数组")
}

func TestRelayInfoGetFinalRequestRelayFormatPrefersExplicitFinal(t *testing.T) {
	info := &RelayInfo{
		RelayFormat:             types.RelayFormatOpenAI,
		RequestConversionChain:  []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatClaude},
		FinalRequestRelayFormat: types.RelayFormatOpenAIResponses,
	}

	require.Equal(t, types.RelayFormat(types.RelayFormatOpenAIResponses), info.GetFinalRequestRelayFormat())
}

func TestRelayInfoGetFinalRequestRelayFormatFallsBackToConversionChain(t *testing.T) {
	info := &RelayInfo{
		RelayFormat:            types.RelayFormatOpenAI,
		RequestConversionChain: []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatClaude},
	}

	require.Equal(t, types.RelayFormat(types.RelayFormatClaude), info.GetFinalRequestRelayFormat())
}

func TestRelayInfoGetFinalRequestRelayFormatFallsBackToRelayFormat(t *testing.T) {
	info := &RelayInfo{
		RelayFormat: types.RelayFormatGemini,
	}

	require.Equal(t, types.RelayFormat(types.RelayFormatGemini), info.GetFinalRequestRelayFormat())
}

func TestRelayInfoGetFinalRequestRelayFormatNilReceiver(t *testing.T) {
	var info *RelayInfo
	require.Equal(t, types.RelayFormat(""), info.GetFinalRequestRelayFormat())
}
