package server

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// annotationsMutatingTools are the only tools allowed to change registry state.
var annotationsMutatingTools = map[string]bool{
	TriggerReleaseToolName: true,
	PromoteToolName:        true,
	RollbackToolName:       true,
}

// listAnnotatedTools returns every tool from tools/list over a real HTTP session.
func listAnnotatedTools(t *testing.T) []*mcp.Tool {
	t.Helper()
	h := newHarness(t)
	url := h.httpServer(t, fakeVerifier{"tok-annotations": {Subject: "annotations"}})
	cs, err := connectHTTP(url, "tok-annotations")
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cs.Close()
	var tools []*mcp.Tool
	params := &mcp.ListToolsParams{}
	for {
		res, err := cs.ListTools(context.Background(), params)
		if err != nil {
			t.Fatalf("tools/list: %v", err)
		}
		tools = append(tools, res.Tools...)
		if res.NextCursor == "" {
			return tools
		}
		params = &mcp.ListToolsParams{Cursor: res.NextCursor}
	}
}

func TestEveryToolAnnotatedReadOnlyOrDestructive(t *testing.T) {
	tools := listAnnotatedTools(t)
	seen := map[string]bool{}
	for _, tool := range tools {
		seen[tool.Name] = true
		a := tool.Annotations
		if a == nil {
			t.Errorf("%s: no annotations", tool.Name)
			continue
		}
		if annotationsMutatingTools[tool.Name] {
			if a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint {
				t.Errorf("%s: want readOnlyHint=false destructiveHint=true, got readOnly=%v destructive=%v",
					tool.Name, a.ReadOnlyHint, a.DestructiveHint)
			}
			continue
		}
		if !a.ReadOnlyHint {
			t.Errorf("%s: want readOnlyHint=true", tool.Name)
		}
	}
	for name := range annotationsMutatingTools {
		if !seen[name] {
			t.Errorf("mutating tool %s missing from tools/list", name)
		}
	}
}

func TestRollbackKindSchemaListsFirmware(t *testing.T) {
	for _, tool := range listAnnotatedTools(t) {
		if tool.Name != RollbackToolName {
			continue
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("rollback input schema has type %T", tool.InputSchema)
		}
		props, _ := schema["properties"].(map[string]any)
		kind, _ := props["kind"].(map[string]any)
		if desc, _ := kind["description"].(string); desc != "artifact kind for owner_full_name: image, chart, binary or firmware" {
			t.Errorf("rollback kind description = %q", desc)
		}
		return
	}
	t.Fatal("rollback missing from tools/list")
}
