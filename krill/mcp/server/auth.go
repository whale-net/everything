// Caller authorization for krill's MCP surface. Every tool call is authorized
// by persona (Swarm Operator, Reader or Agent), never by individual identity.
// A credential carries the persona krill/ui resolved from the signer's
// verified Keycloak realm roles at mint time (roles.go).
package server

import (
	"context"
	"fmt"
	"net/http"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/krill/caller"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/whagent"
)

// logger is this package's shared logger.
var logger = logging.Get("krill/mcp/server")

// Persona is one of NFR1's three authorization personas -- the unit every
// tool call in this package is authorized against, never an individual
// caller identity (krill/PRODUCT.md's Personas section: Swarm Operator,
// Requirement Contributor, Agent).
type Persona string

const (
	// PersonaSwarmOperator is the admin persona, resolved from
	// KRILL_ROLE_OPERATOR; see RoleConfig.ResolvePersona.
	PersonaSwarmOperator Persona = "swarm_operator"

	// PersonaReader may call read tools only. Resolved from
	// KRILL_ROLE_READER; see RoleConfig.ResolvePersona.
	PersonaReader Persona = "reader"

	// PersonaRequirementContributor is reserved for when C12 (M2) gives
	// this persona its own unmediated path into krill (see this file's
	// doc comment) -- no code path produces it yet, and no registration
	// admits it.
	PersonaRequirementContributor Persona = "requirement_contributor"

	// PersonaAgent is every caller authenticated by a whagent-net claim. A
	// claim never carries a human profile. /mcp does not accept claims yet.
	PersonaAgent Persona = "agent"
)

// personaContextKey is the context.Value key withPersona/PersonaFromContext
// share.
type personaContextKey struct{}

// PersonaFromContext returns the Persona PersonaMiddleware resolved for the
// current call, or "" if none has been resolved.
func PersonaFromContext(ctx context.Context) Persona {
	persona, _ := ctx.Value(personaContextKey{}).(Persona)
	return persona
}

// withPersona returns a context carrying persona, for PersonaFromContext
// to read back.
func withPersona(ctx context.Context, persona Persona) context.Context {
	return context.WithValue(ctx, personaContextKey{}, persona)
}

// PersonaMiddleware is the mcp.Middleware every request passes through
// (wired in server.New): it resolves the persona the credential row
// recorded at mint time, carried on TokenInfo.Extra by libs/go/auth's
// TokenVerifier. A credential with no recorded persona (minted before
// personas existed) or an unrecognized one is rejected here and next is
// never invoked -- there is no default persona.
//
// A TokenInfo that instead carries a verified whagent-net claim is an agent
// acting for someone else (krill/caller records both subjects).
func PersonaMiddleware() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			extra := req.GetExtra()
			if extra == nil || extra.TokenInfo == nil || extra.TokenInfo.UserID == "" {
				logger.WarnContext(ctx, "mcp call rejected: no caller credential resolved", "method", method)
				return nil, fmt.Errorf("unauthenticated: no caller credential resolved")
			}

			if _, ok := extra.TokenInfo.Extra[caller.WhagentClaimExtraKey].(*whagent.Claim); ok {
				return next(withPersona(ctx, PersonaAgent), method, req)
			}
			persona, ok := credentialPersona(extra.TokenInfo)
			if !ok {
				logger.WarnContext(ctx, "mcp call rejected: credential carries no recognized persona", "method", method)
				return nil, fmt.Errorf("forbidden: credential carries no persona")
			}
			return next(withPersona(ctx, persona), method, req)
		}
	}
}

// credentialPersona reads the persona a verified credential recorded at
// mint time. ok is false for a missing or unrecognized value.
func credentialPersona(info *sdkauth.TokenInfo) (Persona, bool) {
	raw, _ := info.Extra[auth.TokenInfoPersonaKey].(string)
	switch p := Persona(raw); p {
	case PersonaSwarmOperator, PersonaReader:
		return p, true
	}
	return "", false
}

// forbiddenNoPersona is the 403 body for a credential with no recognized
// persona: authenticated, but not authorized for anything.
const forbiddenNoPersona = `{"error":"forbidden","error_description":"credential carries no persona; sign in again"}`

// personaGated wraps h so a verified credential with no recognized persona
// is refused 403 before any MCP handling.
func personaGated(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := sdkauth.TokenInfoFromContext(r.Context())
		if info == nil {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		if _, ok := credentialPersona(info); !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(forbiddenNoPersona))
			return
		}
		h.ServeHTTP(w, r)
	})
}
