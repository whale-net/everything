package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

type fakeCredStore struct {
	identity string
	cred     auth.Credential
	err      error
}

func (f *fakeCredStore) Mint(context.Context, string) (string, auth.Credential, error) {
	return "", auth.Credential{}, errors.New("not implemented")
}

func (f *fakeCredStore) Verify(context.Context, string) (string, auth.Credential, error) {
	if f.err != nil {
		return "", auth.Credential{}, f.err
	}
	return f.identity, f.cred, nil
}

func (f *fakeCredStore) Revoke(context.Context, uuid.UUID, string) error {
	return errors.New("not implemented")
}

func (f *fakeCredStore) List(context.Context, string) ([]auth.Credential, error) {
	return nil, errors.New("not implemented")
}

type fakeTokenVerifier struct {
	caller CallerIdentity
	err    error
}

func (f *fakeTokenVerifier) Verify(context.Context, string) (CallerIdentity, error) {
	if f.err != nil {
		return CallerIdentity{}, f.err
	}
	return f.caller, nil
}

func TestStoreTokenVerifier_Origins(t *testing.T) {
	credID := uuid.New()
	now := time.Now().UTC()

	t.Run("accepts sign_in origin", func(t *testing.T) {
		v := NewStoreTokenVerifier(&fakeCredStore{
			identity: "user-sub-1",
			cred: auth.Credential{
				ID:        credID,
				Origin:    apitoken.OriginSignIn,
				CreatedAt: now,
			},
		})
		caller, err := v.Verify(context.Background(), "tok-signin")
		require.NoError(t, err)
		assert.Equal(t, "user-sub-1", caller.Identity)
		assert.Equal(t, credID.String(), caller.CredentialID)
		assert.Equal(t, apitoken.OriginSignIn, caller.Origin)
	})

	t.Run("accepts old sign_in credential without age limit", func(t *testing.T) {
		v := NewStoreTokenVerifier(&fakeCredStore{
			identity: "user-sub-old",
			cred: auth.Credential{
				ID:        credID,
				Origin:    apitoken.OriginSignIn,
				CreatedAt: now.Add(-365 * 24 * time.Hour),
			},
		})
		caller, err := v.Verify(context.Background(), "tok-old")
		require.NoError(t, err)
		assert.Equal(t, "user-sub-old", caller.Identity)
	})

	for _, origin := range []string{"", apitoken.OriginNamed, apitoken.OriginSelfServe, "unknown"} {
		t.Run("rejects origin "+origin, func(t *testing.T) {
			v := NewStoreTokenVerifier(&fakeCredStore{
				identity: "user-sub-2",
				cred: auth.Credential{
					ID:     credID,
					Origin: origin,
				},
			})
			_, err := v.Verify(context.Background(), "tok-bad-origin")
			assert.ErrorIs(t, err, apitoken.ErrWrongOrigin)
		})
	}

	t.Run("rejects invalid credential", func(t *testing.T) {
		v := NewStoreTokenVerifier(&fakeCredStore{err: auth.ErrInvalidCredential})
		_, err := v.Verify(context.Background(), "tok-invalid")
		assert.ErrorIs(t, err, auth.ErrInvalidCredential)
	})
}

func TestAuthMiddleware(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			http.Error(w, "missing caller", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(caller.Identity))
	})

	cases := []struct {
		name     string
		target   string
		authHdr  string
		verifier TokenVerifier
		wantCode int
		wantBody string
	}{
		{
			name:     "missing header returns 401",
			target:   "/mcp",
			verifier: &fakeTokenVerifier{caller: CallerIdentity{Identity: "u1"}},
			wantCode: http.StatusUnauthorized,
		},
		{
			name:     "url query token returns 401",
			target:   "/mcp?token=secret",
			authHdr:  "Bearer valid-token",
			verifier: &fakeTokenVerifier{caller: CallerIdentity{Identity: "u1"}},
			wantCode: http.StatusUnauthorized,
		},
		{
			name:     "invalid token returns 401",
			target:   "/mcp",
			authHdr:  "Bearer bad-token",
			verifier: &fakeTokenVerifier{err: auth.ErrInvalidCredential},
			wantCode: http.StatusUnauthorized,
		},
		{
			name:     "wrong origin returns 403",
			target:   "/mcp",
			authHdr:  "Bearer notebook-token",
			verifier: &fakeTokenVerifier{err: apitoken.ErrWrongOrigin},
			wantCode: http.StatusForbidden,
		},
		{
			name:     "valid sign_in token succeeds",
			target:   "/mcp",
			authHdr:  "Bearer valid-token",
			verifier: &fakeTokenVerifier{caller: CallerIdentity{Identity: "user-123", Origin: apitoken.OriginSignIn}},
			wantCode: http.StatusOK,
			wantBody: "user-123",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.target, nil)
			if tc.authHdr != "" {
				req.Header.Set("Authorization", tc.authHdr)
			}
			rec := httptest.NewRecorder()
			AuthMiddleware(tc.verifier, nil, okHandler).ServeHTTP(rec, req)
			assert.Equal(t, tc.wantCode, rec.Code)
			if tc.wantBody != "" {
				assert.Equal(t, tc.wantBody, rec.Body.String())
			}
		})
	}
}

type fakeTokenExchanger struct {
	token   string
	err     error
	subject string
}

func (f *fakeTokenExchanger) Exchange(_ context.Context, subject string) (string, *grpcauth.Claims, error) {
	f.subject = subject
	if f.err != nil {
		return "", nil, f.err
	}
	return f.token, &grpcauth.Claims{Subject: subject}, nil
}

func TestAuthMiddlewareWithOptions_GrantExchangeAndChallenge(t *testing.T) {
	orig := withUserToken
	var capturedToken string
	withUserToken = func(ctx context.Context, token string) context.Context {
		capturedToken = token
		return orig(ctx, token)
	}
	t.Cleanup(func() { withUserToken = orig })

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	verifier := &fakeTokenVerifier{caller: CallerIdentity{Identity: "sub-42", CredentialID: "cred-1", Origin: apitoken.OriginSignIn}}

	t.Run("exchanges verified subject for grant JWT", func(t *testing.T) {
		capturedToken = ""
		ex := &fakeTokenExchanger{token: "grant-jwt-xyz"}
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer opaque-signin-token")
		rec := httptest.NewRecorder()

		AuthMiddlewareWithOptions(verifier, nil, AuthOptions{
			ResourceMetadataURL: "https://mcp.example/.well-known/oauth-protected-resource",
			Exchanger:           ex,
		}, okHandler).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "sub-42", ex.subject)
		assert.Equal(t, "grant-jwt-xyz", capturedToken)
	})

	t.Run("exchange failure returns 401 with resource_metadata challenge", func(t *testing.T) {
		capturedToken = ""
		ex := &fakeTokenExchanger{err: errors.New("grant revoked")}
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer opaque-signin-token")
		rec := httptest.NewRecorder()

		AuthMiddlewareWithOptions(verifier, nil, AuthOptions{
			ResourceMetadataURL: "https://mcp.example/.well-known/oauth-protected-resource",
			Exchanger:           ex,
		}, okHandler).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.Equal(t, "", capturedToken)
		assert.Equal(t, `Bearer resource_metadata="https://mcp.example/.well-known/oauth-protected-resource"`, rec.Header().Get("WWW-Authenticate"))
	})
}
