package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/whagent"
)

// endpointPath is the one endpoint that offers every krill tool, narrowed by
// the URL's filter. Unlike the mounts below it, it accepts only a token bound
// to the exact URL requested.
const endpointPath = "/mcp"

// endpointMetadataPath is where RFC 9728 places endpointPath's metadata.
const endpointMetadataPath = auth.ProtectedResourceMetadataPath + endpointPath

// EndpointConfig configures the filtered /mcp endpoint.
type EndpointConfig struct {
	// Servers returns the server offering exactly the filter's tools.
	Servers func(mcpurl.Filter) *mcp.Server

	// Credentials verifies URL-bound tokens. Nil refuses every opaque token.
	Credentials auth.BoundCredentialStore

	// Whagent verifies whagent-net's agent tokens. Nil refuses every JWT.
	// WhagentIssuer is the issuer whose JWTs reach it; empty sends it every
	// JWT, and it still accepts only its own issuer's.
	Whagent       *whagent.Verifier
	WhagentIssuer string

	// URLs builds the URL a token must be bound to. Nil, for a server that
	// does not know its public URL, refuses every token.
	URLs *mcpurl.Resolver

	// AuthorizationServer is the issuer named in the endpoint's metadata.
	// Empty serves no metadata.
	AuthorizationServer string
	ResourceName        string
}

// WithEndpoint adds the filtered /mcp endpoint and its protected-resource
// metadata in front of the original mounts' handler, which keeps serving
// every other path unchanged.
func WithEndpoint(original http.Handler, cfg EndpointConfig) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", original)
	mux.HandleFunc(endpointPath, cfg.serveMCP)
	if cfg.hasMetadata() {
		mux.HandleFunc(endpointMetadataPath, cfg.serveMetadata)
	}
	return mux
}

func (cfg EndpointConfig) hasMetadata() bool {
	return cfg.URLs != nil && cfg.AuthorizationServer != ""
}

func (cfg EndpointConfig) serveMCP(w http.ResponseWriter, r *http.Request) {
	// An invalid filter comes back with the unfiltered zero Filter, so the
	// error must be handled before f is used.
	f, err := mcpurl.ParseFilter(r.URL.RawQuery)
	if err != nil {
		http.Error(w, "invalid /mcp URL: "+err.Error(), http.StatusBadRequest)
		return
	}
	trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("krill.mcp.filter", f.Query()))

	opts := &sdkauth.RequireBearerTokenOptions{AllowMissingExpiration: true}
	if cfg.hasMetadata() {
		opts.ResourceMetadataURL = cfg.publicBase() + endpointMetadataPath + writtenQuery(r)
	}
	h := refuseSessionID(cfg.toolsHandler(f))
	if isWhagentShapedToken(bearerToken(r)) {
		// An agent's persona comes from the door it used, not from a credential.
		sdkauth.RequireBearerToken(cfg.agentVerifier(f), opts)(h).ServeHTTP(w, r)
		return
	}
	sdkauth.RequireBearerToken(cfg.verifier(f), opts)(personaGated(h)).ServeHTTP(w, r)
}

// verifier accepts only an opaque token bound to exactly f's canonical URL.
// JWTs go to agentVerifier instead.
func (cfg EndpointConfig) verifier(f mcpurl.Filter) sdkauth.TokenVerifier {
	if cfg.URLs == nil || cfg.Credentials == nil {
		return func(context.Context, string, *http.Request) (*sdkauth.TokenInfo, error) {
			return nil, errEndpointUnavailable
		}
	}
	return auth.BoundTokenVerifier(cfg.Credentials, cfg.URLs.Canonical(f))
}

// agentVerifier accepts only a whagent-net token whose single audience names
// f's URL, in any spelling mcpurl treats as the same.
func (cfg EndpointConfig) agentVerifier(f mcpurl.Filter) sdkauth.TokenVerifier {
	return func(ctx context.Context, token string, r *http.Request) (*sdkauth.TokenInfo, error) {
		if cfg.URLs == nil || cfg.Whagent == nil {
			return nil, errEndpointUnavailable
		}
		if cfg.WhagentIssuer != "" && peekIssuer(token) != cfg.WhagentIssuer {
			return nil, errWhagentTokenInvalid
		}
		audience, ok := peekSoleAudience(token)
		if !ok {
			return nil, errWhagentTokenInvalid
		}
		target, err := cfg.URLs.Resolve(audience)
		if err != nil || target.Kind != mcpurl.KindBound || target.URL != cfg.URLs.Canonical(f) {
			return nil, errWhagentTokenInvalid
		}
		// Nothing above is trusted until the signature over this same
		// audience has been verified.
		return whagentTokenVerifier(WhagentAuthConfig{Verifier: cfg.Whagent, Audience: audience})(ctx, token, r)
	}
}

var errEndpointUnavailable = fmt.Errorf("mcp: this server accepts no tokens at %s: %w", endpointPath, sdkauth.ErrInvalidToken)

func (cfg EndpointConfig) toolsHandler(f mcpurl.Filter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mcpHandlerFor(cfg.Servers(f)).ServeHTTP(w, r)
	})
}

// refuseSessionID refuses any request naming an MCP session. The endpoint is
// stateless and issues no session ids, so one can only come from another URL.
func refuseSessionID(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("Mcp-Session-Id")) > 0 {
			http.Error(w, "unknown MCP session: this endpoint issues no session ids", http.StatusNotFound)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// serveMetadata serves RFC 9728 metadata for the /mcp URL with this
// request's query.
func (cfg EndpointConfig) serveMetadata(w http.ResponseWriter, r *http.Request) {
	if _, err := mcpurl.ParseFilter(r.URL.RawQuery); err != nil {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		http.Error(w, "invalid /mcp URL: "+err.Error(), http.StatusBadRequest)
		return
	}
	auth.NewProtectedResourceMetadataHandler(auth.ProtectedResourceMetadataConfig{
		Resource:            cfg.publicBase() + endpointPath + writtenQuery(r),
		AuthorizationServer: cfg.AuthorizationServer,
		ResourceName:        cfg.ResourceName,
	}).ServeHTTP(w, r)
}

func (cfg EndpointConfig) publicBase() string {
	return strings.TrimSuffix(cfg.URLs.Canonical(mcpurl.Filter{}), endpointPath)
}

// writtenQuery returns r's query as the client spelled it, with its "?":
// clients compare the metadata's resource with the URL they used. Call it
// only after ParseFilter accepted the query, which leaves nothing but slugs,
// separators and percent-escapes, all safe in a URL and a quoted header.
func writtenQuery(r *http.Request) string {
	if r.URL.RawQuery == "" && !r.URL.ForceQuery {
		return ""
	}
	return "?" + r.URL.RawQuery
}
