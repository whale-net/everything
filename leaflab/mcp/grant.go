package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcauth/grantflow"
	"github.com/whale-net/everything/libs/go/logging"
)

var errAgentAccessUnavailable = errors.New(apitoken.AgentAccessUnavailableMsg)

// unavailableExchanger refuses every caller when there is no separate agent
// login client.
type unavailableExchanger struct{}

func (unavailableExchanger) Exchange(context.Context, string) (string, *grpcauth.Claims, error) {
	return "", nil, errAgentAccessUnavailable
}

// newExchanger builds the grant exchanger from cfg. It returns nil for local
// dev without OIDC, where the caller's bearer token is forwarded unchanged.
// UIClientID is required with OIDC so the grant client can be shown to differ.
func newExchanger(ctx context.Context, cfg Config, pool *pgxpool.Pool) (TokenExchanger, error) {
	separate := apitoken.SeparateGrantClient(cfg.GrantClientID, cfg.UIClientID)
	if cfg.GRPCAuthMode != string(grpcauth.AuthModeOIDC) && cfg.OIDCIssuer == "" {
		return nil, nil
	}
	if !separate || cfg.UIClientID == "" || cfg.OIDCIssuer == "" {
		logging.Get("main").Warn("agent access disabled: needs OIDC_ISSUER, UI_OIDC_CLIENT_ID and a different GRANT_OIDC_CLIENT_ID")
		return unavailableExchanger{}, nil
	}
	components, err := grantflow.Build(ctx, grantflow.Config{
		Issuer:              cfg.OIDCIssuer,
		ClientID:            cfg.GrantClientID,
		ClientSecret:        cfg.GrantClientSecret,
		RedirectURI:         cfg.GrantRedirectURI,
		EncryptionKeySecret: cfg.GrantEncryptionKey,
	}, pool)
	if err != nil {
		return nil, fmt.Errorf("init grantflow: %w", err)
	}
	audience := cfg.GRPCOIDCClientID
	if audience == "" {
		audience = cfg.GrantClientID
	}
	verifier, err := grpcauth.NewOIDCVerifier(ctx, cfg.OIDCIssuer, audience)
	if err != nil {
		return nil, fmt.Errorf("init grant token verifier: %w", err)
	}
	return grantflow.Exchanger{
		Source:   components.Source,
		Grant:    grantflow.DefaultGrant,
		Verifier: verifier,
	}, nil
}
