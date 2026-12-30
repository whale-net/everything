package main

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/leaflab/apitoken"
)

const apiMethodPrefix = "/leaflab.api.v1.LeafLabAPI/"

// ConfigurationRPCs are the only changes this endpoint may offer: board,
// sensor and location configuration. It is narrower than
// apitoken.CredentialWrites, which also allows firmware dev offers.
var ConfigurationRPCs = map[string]bool{
	apiMethodPrefix + "PushDeviceConfig": true,
	apiMethodPrefix + "RenameBoard":      true,
	apiMethodPrefix + "SetBoardRegion":   true,
	apiMethodPrefix + "RenameSensor":     true,
	apiMethodPrefix + "RetireSensor":     true,
	apiMethodPrefix + "PlaceSensor":      true,
	apiMethodPrefix + "CreateRegion":     true,
	apiMethodPrefix + "RenameRegion":     true,
	apiMethodPrefix + "ReparentRegion":   true,

	apiMethodPrefix + "AddSensorChip":       true,
	apiMethodPrefix + "RewireChip":          true,
	apiMethodPrefix + "CreateEnrolmentCode": true,
	apiMethodPrefix + "CreateRepairCode":    true,
}

// writeRPCsMetaKey is the tool metadata key listing a write tool's RPCs.
const writeRPCsMetaKey = "leaflab/rpcs"

const noChangeAccessMsg = "this credential does not have change access; " +
	"its owner can grant it to this agent in the LeafLab web UI"

type rawCredentialKey struct{}

// withRawCredential keeps the caller's opaque credential for writes.
func withRawCredential(ctx context.Context, raw string) context.Context {
	return context.WithValue(ctx, rawCredentialKey{}, raw)
}

// writeContext refuses a caller without change access, and otherwise makes
// leaflab-api calls carry the opaque credential itself, so the API checks its
// change access and owner. Reads keep the grant token.
func writeContext(ctx context.Context) (context.Context, error) {
	caller, ok := CallerFromContext(ctx)
	if !ok || !caller.HasChangeAccess || !apitoken.CanHoldChangeAccess(caller.Origin) {
		return nil, errors.New(noChangeAccessMsg)
	}
	raw, _ := ctx.Value(rawCredentialKey{}).(string)
	if raw == "" {
		return nil, errors.New("no credential to forward for this change")
	}
	return withUserToken(ctx, raw), nil
}

// AddWriteTool registers a tool that changes something through the given
// leaflab-api RPCs. Every tool that changes anything must be registered here:
// handler runs only for a credential with change access. It panics unless
// rpcs is non-empty and within ConfigurationRPCs.
func AddWriteTool[In, Out any](srv *mcp.Server, tool *mcp.Tool, handler mcp.ToolHandlerFor[In, Out], rpcs ...string) {
	if len(rpcs) == 0 {
		panic(fmt.Sprintf("leaflab-mcp: write tool %q names no RPC", tool.Name))
	}
	for _, rpc := range rpcs {
		if !ConfigurationRPCs[rpc] {
			panic(fmt.Sprintf("leaflab-mcp: write tool %q: %s is not board, sensor or location configuration", tool.Name, rpc))
		}
	}

	t := *tool
	annotations := mcp.ToolAnnotations{}
	if t.Annotations != nil {
		annotations = *t.Annotations
	}
	annotations.ReadOnlyHint = false
	t.Annotations = &annotations
	t.Meta = maps.Clone(t.Meta)
	if t.Meta == nil {
		t.Meta = mcp.Meta{}
	}
	t.Meta[writeRPCsMetaKey] = rpcs

	mcp.AddTool(srv, &t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		writeCtx, err := writeContext(ctx)
		if err != nil {
			var zero Out
			return nil, zero, err
		}
		return handler(writeCtx, req, in)
	})
}
