package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

func TestSupportAccessWebClientValidation(t *testing.T) {
	cases := []struct {
		name      string
		web       string
		grant     string
		writeIDs  []string
		wantError string
	}{
		{"unset is off", "", "agent", nil, ""},
		{"listed web client", "ui", "agent", []string{"ui", "publisher"}, ""},
		{"unset grant client", "ui", "", []string{"ui"}, ""},
		{"same as grant client", "agent", "agent", []string{"agent"}, "must not equal GRPC_GRANT_CLIENT_ID"},
		{"not in write clients", "ui", "agent", []string{"publisher"}, "must be listed in GRPC_WRITE_CLIENT_IDS"},
		{"empty write clients", "ui", "", nil, "must be listed in GRPC_WRITE_CLIENT_IDS"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSupportWebClient(tc.web, tc.grant, tc.writeIDs)
			if tc.wantError == "" {
				assert.NoError(t, err)
				return
			}
			if assert.Error(t, err) {
				assert.Contains(t, err.Error(), tc.wantError)
			}
		})
	}
}

func TestDevWebClientValidation(t *testing.T) {
	cases := []struct {
		name      string
		dev       string
		grant     string
		writeIDs  []string
		wantError string
	}{
		{"empty is off by default", "", "agent", nil, ""},
		{"listed dev web client", "leaflab-ui-local", "agent", []string{"leaflab-ui-local"}, ""},
		{"unset grant client", "leaflab-ui-local", "", []string{"leaflab-ui-local"}, ""},
		{"same as grant client", "agent", "agent", []string{"agent"}, "must not equal GRPC_GRANT_CLIENT_ID"},
		{"not in write clients", "leaflab-ui-local", "agent", []string{"publisher"}, "must be listed in GRPC_WRITE_CLIENT_IDS"},
		{"empty write clients", "leaflab-ui-local", "", nil, "must be listed in GRPC_WRITE_CLIENT_IDS"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDevWebClient(tc.dev, tc.grant, tc.writeIDs)
			if tc.wantError == "" {
				assert.NoError(t, err)
				return
			}
			if assert.Error(t, err) {
				assert.Contains(t, err.Error(), tc.wantError)
			}
		})
	}
}

func TestDevWebClaimsStamp(t *testing.T) {
	t.Run("empty knob leaves dev claims unchanged", func(t *testing.T) {
		t.Setenv(devWebClientEnv, "")
		claims := &grpcauth.Claims{Subject: "dev-user", Roles: []string{"admin"}}
		assert.Equal(t, claims, devWebClaims(claims), "claims pointer must stay unchanged")
	})
	t.Run("set knob stamps AuthModeNone dev claims", func(t *testing.T) {
		t.Setenv(devWebClientEnv, "leaflab-ui-local")
		claims := &grpcauth.Claims{Subject: "dev-user", Roles: []string{"admin"}}
		got := devWebClaims(claims)
		assert.Equal(t, "leaflab-ui-local", got.ClientID)
		assert.Equal(t, "", claims.ClientID, "input claims must not be mutated")
	})
	t.Run("does not widen non-dev identities", func(t *testing.T) {
		t.Setenv(devWebClientEnv, "leaflab-ui-local")
		for _, claims := range []*grpcauth.Claims{
			{Issuer: apitoken.Issuer, Subject: "alice", ClientID: "leaflab-ui-local"},
			{Issuer: "https://issuer.test", Subject: "alice", ClientID: "leaflab-agent"},
			{Issuer: "https://issuer.test", Subject: "alice"},
			{Subject: "svc", IsServiceAccount: true},
			nil,
		} {
			assert.Equal(t, claims, devWebClaims(claims))
		}
	})
}

func TestIsWebUISignInSupportAccess(t *testing.T) {
	const webClientID = "leaflab-ui"
	const grantClientID = "leaflab-agent"
	cases := []struct {
		name   string
		web    string
		grant  string
		claims *grpcauth.Claims
		want   bool
	}{
		{
			name:   "human web sign in",
			web:    webClientID,
			grant:  grantClientID,
			claims: &grpcauth.Claims{Issuer: "https://issuer.test", Subject: "alice", ClientID: webClientID},
			want:   true,
		},
		{
			name:   "other azp",
			web:    webClientID,
			grant:  grantClientID,
			claims: &grpcauth.Claims{Issuer: "https://issuer.test", Subject: "alice", ClientID: "leaflab-mcp"},
		},
		{
			name:   "grant client azp",
			web:    webClientID,
			grant:  grantClientID,
			claims: &grpcauth.Claims{Issuer: "https://issuer.test", Subject: "alice", ClientID: grantClientID},
		},
		{
			name:   "api token",
			web:    webClientID,
			grant:  grantClientID,
			claims: &grpcauth.Claims{Issuer: apitoken.Issuer, Subject: "alice", ClientID: webClientID},
		},
		{
			name:   "service account",
			web:    webClientID,
			grant:  grantClientID,
			claims: &grpcauth.Claims{Issuer: "https://issuer.test", Subject: "svc", ClientID: webClientID, IsServiceAccount: true},
		},
		{
			name:   "no azp in dev mode",
			web:    webClientID,
			grant:  grantClientID,
			claims: &grpcauth.Claims{Issuer: "https://issuer.test", Subject: "alice"},
		},
		{
			name:   "env unset turns support access off",
			web:    "",
			grant:  grantClientID,
			claims: &grpcauth.Claims{Issuer: "https://issuer.test", Subject: "alice", ClientID: webClientID},
		},
		{
			name:   "web equals grant turns support access off",
			web:    grantClientID,
			grant:  grantClientID,
			claims: &grpcauth.Claims{Issuer: "https://issuer.test", Subject: "alice", ClientID: grantClientID},
		},
		{
			name:   "nil claims",
			web:    webClientID,
			grant:  grantClientID,
			claims: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GRPC_WEB_CLIENT_ID", tc.web)
			t.Setenv("GRPC_GRANT_CLIENT_ID", tc.grant)
			assert.Equal(t, tc.want, IsWebUISignIn(tc.claims))
		})
	}
}
