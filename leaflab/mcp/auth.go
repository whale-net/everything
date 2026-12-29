package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// CallerIdentity holds the verified identity attached to an MCP request.
type CallerIdentity struct {
	Identity     string
	CredentialID string
	Origin       string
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
	return CallerIdentity{
		Identity:     identity,
		CredentialID: cred.ID.String(),
		Origin:       cred.Origin,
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

// AuthMiddleware requires a valid sign_in bearer token in the Authorization
// header, rejecting missing, invalid, URL-carried, missing-origin, and
// non-sign_in credentials before invoking next.
func AuthMiddleware(verifier TokenVerifier, logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawToken, err := apitoken.ExtractBearerFromHeader(r)
		if err != nil {
			if logger != nil {
				logger.InfoContext(r.Context(), "mcp auth rejected", "reason", apitoken.RedactToken(err.Error()))
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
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
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ctx := WithCaller(r.Context(), caller)
		ctx = grpcauth.WithUserToken(ctx, rawToken)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
