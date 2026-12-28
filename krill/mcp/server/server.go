// Package server builds krill's MCP server: the *mcp.Server that ../tools
// registers onto, the persona check every call passes (auth.go), the
// registration functions that apply it per tool (registry.go), and the
// filtered HTTP endpoint (endpoint.go). See
// ../../ARCHITECTURE/38-filtered-mcp-endpoint.md.
package server

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Implementation identifies this MCP server to connecting clients.
var Implementation = &mcp.Implementation{
	Name:    "krill-mcp",
	Version: "0.1.0",
}

// New builds an mcp.Server that resolves every caller to a Persona before any
// tool handler runs. ../tools' Catalog builds one per filter.
func New() *mcp.Server {
	srv := mcp.NewServer(Implementation, nil)
	srv.AddReceivingMiddleware(PersonaMiddleware())
	return srv
}
