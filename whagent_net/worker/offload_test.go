package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/worker/tools"
)

func TestParseToolResultOffloadBytes(t *testing.T) {
	got, err := parseToolResultOffloadBytes("")
	require.NoError(t, err)
	assert.Equal(t, tools.DefaultToolResultOffloadBytes, got)

	got, err = parseToolResultOffloadBytes("0")
	require.NoError(t, err)
	assert.Equal(t, 0, got)

	got, err = parseToolResultOffloadBytes("4096")
	require.NoError(t, err)
	assert.Equal(t, 4096, got)

	for _, bad := range []string{"-1", "abc", "12.5"} {
		_, err := parseToolResultOffloadBytes(bad)
		require.Error(t, err, "value %q should fail", bad)
		assert.Contains(t, err.Error(), "WHAGENT_TOOL_RESULT_OFFLOAD_BYTES")
	}
}

func TestMarshalToolResultPayload_ArtifactRef(t *testing.T) {
	t.Run("omits artifact when nil", func(t *testing.T) {
		raw, err := marshalToolResultPayload(tools.Result{
			ToolCallID: "call-1",
			Name:       "read_probe",
			Content:    "small",
		})
		require.NoError(t, err)

		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		_, hasArtifact := m["artifact"]
		assert.False(t, hasArtifact)
	})

	t.Run("includes artifact metadata when present", func(t *testing.T) {
		raw, err := marshalToolResultPayload(tools.Result{
			ToolCallID: "call-2",
			Name:       "read_probe",
			Content:    "[tool result offloaded to artifact]",
			Artifact: &tools.ToolResultArtifactRef{
				ArtifactID:  "11111111-1111-1111-1111-111111111111",
				VirtualPath: "/in/tool_results/t1_c0_read_probe.json",
				SizeBytes:   25000,
				ContentType: "application/json",
			},
		})
		require.NoError(t, err)

		var payload toolResultEventPayload
		require.NoError(t, json.Unmarshal(raw, &payload))
		require.NotNil(t, payload.Artifact)
		assert.Equal(t, "11111111-1111-1111-1111-111111111111", payload.Artifact.ArtifactID)
		assert.Equal(t, "/in/tool_results/t1_c0_read_probe.json", payload.Artifact.VirtualPath)
		assert.Equal(t, int64(25000), payload.Artifact.SizeBytes)
		assert.Equal(t, "application/json", payload.Artifact.ContentType)
	})
}
