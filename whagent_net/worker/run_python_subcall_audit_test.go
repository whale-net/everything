package main

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/monty"
)

func TestBoundedSubcallAudit_EmptyReturnsNil(t *testing.T) {
	assert.Nil(t, boundedSubcallAudit(nil))
	assert.Nil(t, boundedSubcallAudit([]RunPythonSubcall{}))
}

func TestBoundedSubcallAudit_PreservesRecordsWithinCap(t *testing.T) {
	in := []RunPythonSubcall{
		{Seq: 1, ToolName: "echo_probe", DurationMS: 3},
		{Seq: 2, ToolName: "echo_probe", IsError: true, DurationMS: 5, ArtifactID: "art-2"},
	}

	got := boundedSubcallAudit(in)
	assert.Equal(t, in, got, "records under the cap must be preserved verbatim in seq order")
}

func TestBoundedSubcallAudit_TruncatesAtCapPreservingSeqOrder(t *testing.T) {
	in := make([]RunPythonSubcall, MaxRunPythonSubcallAuditRecords+25)
	for i := range in {
		in[i] = RunPythonSubcall{
			Seq:        i + 1,
			ToolName:   fmt.Sprintf("tool_%d", i),
			DurationMS: int64(i),
		}
	}

	got := boundedSubcallAudit(in)
	require.Len(t, got, MaxRunPythonSubcallAuditRecords)
	assert.Equal(t, 1, got[0].Seq)
	assert.Equal(t, MaxRunPythonSubcallAuditRecords, got[len(got)-1].Seq)
	for i, rec := range got {
		require.Equal(t, i+1, rec.Seq, "seq order must be preserved")
	}
	assert.Equal(t, MaxRunPythonSubcallAuditRecords+25, len(in), "input slice must not be mutated")
}

func TestBoundedSubcallAudit_FromBridgeSubcalls(t *testing.T) {
	serverURL, _ := newRunPythonBridgeTestServer(t)
	dispatcher, sess, toolSet := newRunPythonBridgeTestFixture(t, serverURL)
	b := newRunPythonBridge(t, RunPythonToolBridgeOptions{
		Dispatcher: dispatcher,
		Session:    sess,
		ToolSet:    toolSet,
	})

	for i := 0; i < 2; i++ {
		_, err := b.HandleCall(context.Background(), &monty.Call{
			Name: MontyCallToolFunc,
			Args: []any{"echo_probe", monty.NewDict([]any{"value"}, []any{i})},
		})
		require.NoError(t, err)
	}

	got := boundedSubcallAudit(b.Subcalls())
	require.Len(t, got, 2)
	assert.Equal(t, 1, got[0].Seq)
	assert.Equal(t, 2, got[1].Seq)
	assert.Equal(t, "echo_probe", got[0].ToolName)
	assert.GreaterOrEqual(t, got[0].DurationMS, int64(0))
}

func TestToolResultPayload_SubcallAuditRoundTrip(t *testing.T) {
	t.Run("omits subcalls when empty", func(t *testing.T) {
		raw, err := json.Marshal(toolResultEventPayload{
			ToolCallID: "call-1",
			Name:       "run_python",
			Content:    "ok",
		})
		require.NoError(t, err)

		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		_, has := m["subcalls"]
		assert.False(t, has)
	})

	t.Run("carries bounded audit summary", func(t *testing.T) {
		subcalls := boundedSubcallAudit([]RunPythonSubcall{
			{Seq: 1, ToolName: "echo_probe", DurationMS: 7},
			{Seq: 2, ToolName: "echo_probe", IsError: true, DurationMS: 9, ArtifactID: "art-2"},
		})
		raw, err := json.Marshal(toolResultEventPayload{
			ToolCallID: "call-2",
			Name:       "run_python",
			Content:    "ok",
			Subcalls:   subcalls,
		})
		require.NoError(t, err)

		var payload toolResultEventPayload
		require.NoError(t, json.Unmarshal(raw, &payload))
		require.Len(t, payload.Subcalls, 2)
		assert.Equal(t, RunPythonSubcall{Seq: 1, ToolName: "echo_probe", DurationMS: 7}, payload.Subcalls[0])
		assert.Equal(t, RunPythonSubcall{
			Seq: 2, ToolName: "echo_probe", IsError: true, DurationMS: 9, ArtifactID: "art-2",
		}, payload.Subcalls[1])
	})
}

func TestRunPythonActivityOptions_TimeoutCoversMCPRoundTrips(t *testing.T) {
	// Up to DefaultMontyMaxSubcalls round-trips to remote MCP servers must fit
	// inside the activity's StartToCloseTimeout.
	assert.GreaterOrEqual(t, runPythonActivityOptions.StartToCloseTimeout, 5*time.Minute)
}
