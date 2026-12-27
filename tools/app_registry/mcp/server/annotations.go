package server

import "github.com/modelcontextprotocol/go-sdk/mcp"

// ReadOnlyAnnotations marks a tool that changes no registry or cluster state.
func ReadOnlyAnnotations() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{ReadOnlyHint: true}
}

// DestructiveAnnotations marks a mutating tool so MCP clients prompt the
// human before calling it.
func DestructiveAnnotations() *mcp.ToolAnnotations {
	destructive := true
	return &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &destructive}
}
