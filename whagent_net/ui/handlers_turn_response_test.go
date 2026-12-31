package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// This file's Testing-lane coverage exercises preview and retained composer
// settings; the initial implementation smoke test guards pinned resolution.
func TestBuildTurnResponseControls_InheritPinnedDefaults(t *testing.T) {
	limit := int32(5)
	schema := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
	}}
	sess := &whagentpb.Session{
		AgentId: "code-review",
		ResponseSettings: &whagentpb.ResponseSettings{
			Schema:       schema,
			AttemptLimit: &limit,
		},
	}
	view := sessionToView(sess)
	data, override := buildTurnResponseControls("sess-1", view, "inherit", "", "")
	require.Nil(t, override)
	require.True(t, data.PreviewEnforced)
	require.Equal(t, int32(5), data.PreviewLimit)
	require.Equal(t, "code-review", data.AgentID)
}
