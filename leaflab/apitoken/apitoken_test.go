package apitoken

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/whale-net/everything/libs/go/auth"
)

type stubCredentialStore struct {
	cred auth.Credential
	err  error
}

func (s stubCredentialStore) Mint(context.Context, string) (string, auth.Credential, error) {
	return "", auth.Credential{}, nil
}

func (s stubCredentialStore) Verify(context.Context, string) (string, auth.Credential, error) {
	if s.err != nil {
		return "", auth.Credential{}, s.err
	}
	return s.cred.Identity, s.cred, nil
}

func (s stubCredentialStore) Revoke(context.Context, uuid.UUID, string) error {
	return nil
}

func (s stubCredentialStore) List(context.Context, string) ([]auth.Credential, error) {
	return nil, nil
}

func TestIsAPIToken_OpaqueVersusJWT(t *testing.T) {
	cases := []struct {
		name   string
		bearer string
		want   bool
	}{
		{"empty", "", false},
		{"hex token", "9f2c0a4e7b1d3c5e8f0a2b4c6d8e0f1a2b3c4d5e6f708192a3b4c5d6e7f80910", true},
		{"jwt", "aaa.bbb.ccc", false},
		{"two segments", "aaa.bbb", true},
		{"empty segment", "aaa..ccc", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsAPIToken(tc.bearer); got != tc.want {
				t.Fatalf("IsAPIToken(%q) = %v, want %v", tc.bearer, got, tc.want)
			}
		})
	}
}

func TestVerifyWithOrigin(t *testing.T) {
	id := uuid.New()
	cases := []struct {
		name    string
		origin  string
		allowed []string
		storeEr error
		wantErr error
	}{
		{
			name:    "accepts matching origin",
			origin:  OriginSignIn,
			allowed: []string{OriginSignIn},
		},
		{
			name:    "accepts one of several allowed origins",
			origin:  OriginNamed,
			allowed: []string{OriginNamed, OriginSelfServe},
		},
		{
			name:    "rejects empty/NULL origin",
			origin:  "",
			allowed: []string{OriginSignIn, OriginNamed, OriginSelfServe},
			wantErr: ErrWrongOrigin,
		},
		{
			name:    "rejects non-matching origin",
			origin:  OriginNamed,
			allowed: []string{OriginSignIn},
			wantErr: ErrWrongOrigin,
		},
		{
			name:    "rejects when allowed list is empty",
			origin:  OriginSignIn,
			allowed: nil,
			wantErr: ErrWrongOrigin,
		},
		{
			name:    "propagates store error",
			origin:  OriginSignIn,
			allowed: []string{OriginSignIn},
			storeEr: auth.ErrInvalidCredential,
			wantErr: auth.ErrInvalidCredential,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := stubCredentialStore{
				cred: auth.Credential{ID: id, Identity: "user-sub", Origin: tc.origin},
				err:  tc.storeEr,
			}
			gotID, gotCred, err := VerifyWithOrigin(context.Background(), store, "opaque-raw", tc.allowed)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				if gotID != "" {
					t.Errorf("got identity %q on error, want empty", gotID)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotID != "user-sub" || gotCred.ID != id || gotCred.Origin != tc.origin {
				t.Fatalf("got (%q, %+v), want identity user-sub, id %v, origin %q", gotID, gotCred, id, tc.origin)
			}
		})
	}
}
