package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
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
	t.Run("omits artifacts when none", func(t *testing.T) {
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
		_, hasArtifacts := m["artifacts"]
		assert.False(t, hasArtifacts)
	})

	t.Run("normalizes legacy artifact metadata into plural artifacts", func(t *testing.T) {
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

		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		_, hasArtifact := m["artifact"]
		assert.False(t, hasArtifact, "new writes must never emit the legacy singular field")

		var payload toolResultEventPayload
		require.NoError(t, json.Unmarshal(raw, &payload))
		require.Len(t, payload.Artifacts, 1)
		assert.Equal(t, "11111111-1111-1111-1111-111111111111", payload.Artifacts[0].ArtifactID)
		assert.Equal(t, "/in/tool_results/t1_c0_read_probe.json", payload.Artifacts[0].VirtualPath)
		assert.Equal(t, int64(25000), payload.Artifacts[0].SizeBytes)
		assert.Equal(t, "application/json", payload.Artifacts[0].ContentType)
	})

	t.Run("preserves plural artifacts without emitting singular", func(t *testing.T) {
		raw, err := marshalToolResultPayload(tools.Result{
			ToolCallID: "call-3",
			Name:       tools.RunPythonName,
			Content:    "ok",
			Artifacts: []tools.ToolResultArtifactRef{
				{ArtifactID: "11111111-1111-1111-1111-111111111111", VirtualPath: "/out/a.txt", SizeBytes: 10, ContentType: "text/plain"},
				{ArtifactID: "22222222-2222-2222-2222-222222222222", VirtualPath: "/out/b.txt", SizeBytes: 20, ContentType: "text/plain"},
			},
		})
		require.NoError(t, err)

		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		_, hasArtifact := m["artifact"]
		assert.False(t, hasArtifact, "new writes must never emit the legacy singular field")

		var payload toolResultEventPayload
		require.NoError(t, json.Unmarshal(raw, &payload))
		require.Len(t, payload.Artifacts, 2)
		assert.Equal(t, "11111111-1111-1111-1111-111111111111", payload.Artifacts[0].ArtifactID)
		assert.Equal(t, "/out/a.txt", payload.Artifacts[0].VirtualPath)
		assert.Equal(t, "22222222-2222-2222-2222-222222222222", payload.Artifacts[1].ArtifactID)
		assert.Equal(t, "/out/b.txt", payload.Artifacts[1].VirtualPath)
		assert.Nil(t, payload.Artifact)
	})
}

func TestNormalizeToolResultPayload_LegacySingular(t *testing.T) {
	t.Run("folds singular artifact into plural list", func(t *testing.T) {
		var payload toolResultEventPayload
		require.NoError(t, json.Unmarshal([]byte(`{
			"tool_call_id":"call-1",
			"name":"dump_report",
			"content":"preview",
			"artifact":{"artifact_id":"11111111-1111-1111-1111-111111111111","virtual_path":"/in/tool_results/t1_c0_dump_report.json","size_bytes":42,"content_type":"application/json"}
		}`), &payload))
		require.NotNil(t, payload.Artifact)

		normalizeToolResultPayload(&payload)

		assert.Nil(t, payload.Artifact)
		require.Len(t, payload.Artifacts, 1)
		assert.Equal(t, "11111111-1111-1111-1111-111111111111", payload.Artifacts[0].ArtifactID)
		assert.Equal(t, "/in/tool_results/t1_c0_dump_report.json", payload.Artifacts[0].VirtualPath)
		assert.Equal(t, int64(42), payload.Artifacts[0].SizeBytes)
		assert.Equal(t, "application/json", payload.Artifacts[0].ContentType)
	})

	t.Run("plural list wins when both fields are present", func(t *testing.T) {
		payload := toolResultEventPayload{
			Artifact: &tools.ToolResultArtifactRef{ArtifactID: "old-id"},
			Artifacts: []tools.ToolResultArtifactRef{
				{ArtifactID: "new-id-1"},
				{ArtifactID: "new-id-2"},
			},
		}

		normalizeToolResultPayload(&payload)

		assert.Nil(t, payload.Artifact)
		require.Len(t, payload.Artifacts, 2)
		assert.Equal(t, "new-id-1", payload.Artifacts[0].ArtifactID)
		assert.Equal(t, "new-id-2", payload.Artifacts[1].ArtifactID)
	})

	t.Run("leaves empty payload untouched", func(t *testing.T) {
		payload := toolResultEventPayload{ToolCallID: "call-2", Name: "read_probe", Content: "small"}
		normalizeToolResultPayload(&payload)
		assert.Nil(t, payload.Artifact)
		assert.Empty(t, payload.Artifacts)
	})
}

func TestEventsToMessages_LegacySingularArtifactDecodes(t *testing.T) {
	ev := events.Event{
		EventID:   uuid.New(),
		SessionID: uuid.New(),
		Seq:       1,
		Turn:      1,
		Type:      toolResultEventType(0),
		Payload: json.RawMessage(`{
			"tool_call_id":"call-1",
			"name":"dump_report",
			"content":"[tool result offloaded to artifact]",
			"artifact":{"artifact_id":"11111111-1111-1111-1111-111111111111","virtual_path":"/in/tool_results/t1_c0_dump_report.json","size_bytes":42,"content_type":"application/json"}
		}`),
		CommittedAt: time.Now(),
	}

	msgs, err := eventsToMessages([]events.Event{ev})
	require.NoError(t, err, "historical singular artifact payload must decode cleanly")
	require.Len(t, msgs, 1)
	assert.Equal(t, llm.RoleTool, msgs[0].Role)
	assert.Equal(t, "call-1", msgs[0].ToolCallID)
	assert.Equal(t, "[tool result offloaded to artifact]", msgs[0].Content)
}
