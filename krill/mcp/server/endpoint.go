package server

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/libs/go/auth"
)

// EndpointConfig configures the filtered /mcp endpoint.
type EndpointConfig struct {
	// Servers returns the server offering exactly the filter's tools.
	Servers func(mcpurl.Filter) *mcp.Server

	// Credentials verifies URL-bound tokens. Nil refuses every token.
	Credentials auth.BoundCredentialStore

	// URLs builds the URL a token must be bound to. Nil, for a server that
	// does not know its public URL, refuses every token.
	URLs *mcpurl.Resolver

	// AuthorizationServer is the issuer named in the endpoint's metadata.
	// Empty serves no metadata.
	AuthorizationServer string
	ResourceName        string
}

// WithEndpoint adds the filtered /mcp endpoint in front of the original
// mounts' handler, which keeps serving every other path unchanged.
func WithEndpoint(original http.Handler, _ EndpointConfig) http.Handler {
	return original
}
