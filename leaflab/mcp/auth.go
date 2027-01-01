package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// CallerIdentity holds the verified identity attached to an MCP request.
type CallerIdentity struct {
	Identity     string
	CredentialID string
	Origin       string
	// HasChangeAccess is false for a read-only credential, which must not
	// change anything.
	HasChangeAccess bool
}

// changeAccessReader is satisfied by *apitoken.Store.
type changeAccessReader interface {
	HasChangeAccess(ctx context.Context, id uuid.UUID) (bool, error)
}

// TokenVerifier verifies a raw bearer token and enforces credential origin.
type TokenVerifier interface {
	Verify(ctx context.Context, rawToken string) (CallerIdentity, error)
}

// StoreTokenVerifier verifies opaque API tokens against a CredentialStore and
// only permits credentials issued with apitoken.OriginSignIn.
type StoreTokenVerifier struct {
	store auth.CredentialStore
}

// NewStoreTokenVerifier constructs a TokenVerifier backed by store.
func NewStoreTokenVerifier(store auth.CredentialStore) *StoreTokenVerifier {
	return &StoreTokenVerifier{store: store}
}

// Verify checks the bearer token in store and requires OriginSignIn.
func (v *StoreTokenVerifier) Verify(ctx context.Context, rawToken string) (CallerIdentity, error) {
	if v == nil || v.store == nil {
		return CallerIdentity{}, errors.New("token verifier not configured")
	}
	identity, cred, err := apitoken.VerifyWithOrigin(ctx, v.store, rawToken, []string{apitoken.OriginSignIn})
	if err != nil {
		return CallerIdentity{}, err
	}
	// A store that cannot report change access leaves the caller read-only.
	var changeAccess bool
	if reader, ok := v.store.(changeAccessReader); ok {
		if changeAccess, err = reader.HasChangeAccess(ctx, cred.ID); err != nil {
			return CallerIdentity{}, fmt.Errorf("read change access: %w", err)
		}
	}
	return CallerIdentity{
		Identity:        identity,
		CredentialID:    cred.ID.String(),
		Origin:          cred.Origin,
		HasChangeAccess: changeAccess,
	}, nil
}

type callerContextKey struct{}

// WithCaller stores the verified caller identity on ctx.
func WithCaller(ctx context.Context, caller CallerIdentity) context.Context {
	return context.WithValue(ctx, callerContextKey{}, caller)
}

// CallerFromContext returns the verified caller identity stored on ctx.
func CallerFromContext(ctx context.Context) (CallerIdentity, bool) {
	caller, ok := ctx.Value(callerContextKey{}).(CallerIdentity)
	return caller, ok
}

// TokenExchanger exchanges a verified caller subject for a short-lived
// grant-client JWT accepted by leaflab-api. Satisfied by grantflow.Exchanger.
type TokenExchanger interface {
	Exchange(ctx context.Context, subject string) (string, *grpcauth.Claims, error)
}

// AuthOptions configures optional AuthMiddleware behavior.
type AuthOptions struct {
	// ResourceMetadataURL is advertised in WWW-Authenticate Bearer challenges
	// on 401 responses when non-empty.
	ResourceMetadataURL string
	// Exchanger converts a verified caller subject into a grant-client JWT
	// before forwarding to leaflab-api. When nil, the raw bearer token is
	// forwarded unchanged (for local dev with GRPC_AUTH_MODE=none).
	Exchanger TokenExchanger
	// Whagent verifies whagent-net claims before the sign_in path. When nil,
	// claim-shaped bearers are refused.
	Whagent *whagentAuth
}

func writeUnauthorized(w http.ResponseWriter, resourceMetadataURL string) {
	writeUnauthorizedMsg(w, resourceMetadataURL, "unauthorized")
}

func writeUnauthorizedMsg(w http.ResponseWriter, resourceMetadataURL, msg string) {
	if resourceMetadataURL != "" {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+resourceMetadataURL+`"`)
	} else {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	http.Error(w, msg, http.StatusUnauthorized)
}

// AuthMiddleware requires a valid sign_in bearer token in the Authorization
// header, rejecting missing, invalid, URL-carried, missing-origin, and
// non-sign_in credentials before invoking next.
func AuthMiddleware(verifier TokenVerifier, logger *slog.Logger, next http.Handler) http.Handler {
	return AuthMiddlewareWithOptions(verifier, logger, AuthOptions{}, next)
}

var withUserToken = grpcauth.WithUserToken

// AuthMiddlewareWithOptions is AuthMiddleware with configurable
// WWW-Authenticate discovery metadata and optional grant-client JWT exchange.
func AuthMiddlewareWithOptions(verifier TokenVerifier, logger *slog.Logger, opts AuthOptions, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawToken, err := apitoken.ExtractBearerFromHeader(r)
		if err != nil {
			if logger != nil {
				logger.InfoContext(r.Context(), "mcp auth rejected", "reason", apitoken.RedactToken(err.Error()))
			}
			writeUnauthorized(w, opts.ResourceMetadataURL)
			return
		}
		if looksLikeWhagentClaim(rawToken) || (opts.Whagent != nil && opts.Whagent.isWhagentClaim(rawToken)) {
			if opts.Whagent == nil {
				logClaimSignal(r.Context(), "whagent_auth_not_configured", "")
				writeUnauthorizedMsg(w, opts.ResourceMetadataURL, "this whagent claim is not accepted here")
				return
			}
			ctx, ok := opts.Whagent.authenticate(r.Context(), rawToken)
			if !ok {
				writeUnauthorizedMsg(w, opts.ResourceMetadataURL, "invalid whagent claim")
				return
			}
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		caller, err := verifier.Verify(r.Context(), rawToken)
		if err != nil {
			if errors.Is(err, apitoken.ErrWrongOrigin) {
				if logger != nil {
					logger.InfoContext(r.Context(), "mcp auth rejected", "reason", "wrong_origin")
				}
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if logger != nil {
				logger.InfoContext(r.Context(), "mcp auth rejected", "reason", "invalid_token")
			}
			writeUnauthorized(w, opts.ResourceMetadataURL)
			return
		}
		upstreamToken := rawToken
		if opts.Exchanger != nil {
			accessToken, _, err := opts.Exchanger.Exchange(r.Context(), caller.Identity)
			if errors.Is(err, errAgentAccessUnavailable) {
				http.Error(w, apitoken.AgentAccessUnavailableMsg, http.StatusServiceUnavailable)
				return
			}
			if err != nil {
				if logger != nil {
					logger.WarnContext(r.Context(), "mcp grant exchange failed", "credential_id", caller.CredentialID, "err", apitoken.RedactToken(err.Error()))
				}
				if apitoken.NeedsConsent(err) {
					writeUnauthorizedMsg(w, opts.ResourceMetadataURL, apitoken.AgentConsentRequiredMsg)
					return
				}
				writeUnauthorized(w, opts.ResourceMetadataURL)
				return
			}
			upstreamToken = accessToken
		}
		ctx := WithCaller(r.Context(), caller)
		ctx = withRawCredential(ctx, rawToken)
		ctx = withUserToken(ctx, upstreamToken)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
