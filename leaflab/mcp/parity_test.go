package main

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/apitoken"
)

// parityFirmwareRPCs are credential-callable writes that deploy firmware, so
// they are not configuration and have no MCP tool.
var parityFirmwareRPCs = []string{
	apiMethodPrefix + "RequestDevUpload",
	apiMethodPrefix + "QueueDevOffer",
}

// The write tools the server registers cover exactly the configuration actions
// leaflab-api offers to a credential.
func TestMCPWriteToolsMatchCredentialWrites(t *testing.T) {
	want := maps.Clone(apitoken.CredentialWrites)
	for _, rpc := range parityFirmwareRPCs {
		require.True(t, want[rpc], "%s is no longer a credential write; drop the exclusion", rpc)
		delete(want, rpc)
	}

	handler, err := NewMCPHandler(Config{}, &fakeLeafLabClient{},
		&fakeTokenVerifier{caller: CallerIdentity{Identity: "owner-sub", Origin: apitoken.OriginSignIn}})
	require.NoError(t, err)
	listed, err := connectWriteGate(t, handler, "ll_opaque").ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)
	require.Empty(t, listed.NextCursor, "every tool must be checked")

	registered := map[string]bool{}
	for _, tool := range listed.Tools {
		rpcs, _ := tool.Meta[writeRPCsMetaKey].([]any)
		for _, rpc := range rpcs {
			registered[rpc.(string)] = true
		}
	}

	expected := slices.Sorted(maps.Keys(want))
	assert.Equal(t, expected, slices.Sorted(maps.Keys(registered)), "registered MCP write tools")
	assert.Equal(t, expected, slices.Sorted(maps.Keys(ConfigurationRPCs)), "ConfigurationRPCs")
}
