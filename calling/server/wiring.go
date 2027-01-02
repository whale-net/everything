package main

import (
	"context"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/whale-net/everything/calling/agentsession"
	"github.com/whale-net/everything/calling/callend"
	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/fakes"
	"github.com/whale-net/everything/calling/keycloak"
	"github.com/whale-net/everything/calling/live"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/calling/twilio"
	"github.com/whale-net/everything/calling/ui"
	"github.com/whale-net/everything/libs/go/db"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

// serverRuntime is the wired application: the operator page, Twilio callbacks
// the live relay and the ending sweep, plus the resources they own.
type serverRuntime struct {
	app       *ui.App
	callbacks *callend.Callbacks
	live      *live.Server
	ender     *callend.Service
	closes    []func()
}

// Close releases the runtime's database pool, fakes and gRPC connection.
func (r *serverRuntime) Close() {
	for i := len(r.closes) - 1; i >= 0; i-- {
		r.closes[i]()
	}
}

// unconfiguredSessions refuses sessions with whagent-net when no address is
// configured, so a start is refused with a fixed reason instead of panicking.
type unconfiguredSessions struct{}

func (unconfiguredSessions) SessionsPrivate(context.Context, string) (bool, error) {
	return false, agentsession.ErrNotConfigured
}

func (unconfiguredSessions) StartTestSession(context.Context, string, agentsession.Identity) (string, error) {
	return "", agentsession.ErrNotConfigured
}

func (unconfiguredSessions) StopSession(context.Context, string) error {
	return agentsession.ErrNotConfigured
}

// buildServerApp wires htmxauth's database-backed sessions, calling's store,
// dial and callend services, and the operator page. Every failure is
// startup-fatal: the server never serves an unwired or role-less page.
func buildServerApp(ctx context.Context, cfg serverConfig) (*serverRuntime, error) {
	var authMode htmxauth.AuthMode
	switch cfg.AuthMode {
	case "", "none":
		authMode = htmxauth.AuthModeNone
	case "oidc":
		authMode = htmxauth.AuthModeOIDC
	default:
		return nil, fmt.Errorf("invalid AUTH_MODE %q: must be 'none' or 'oidc'", cfg.AuthMode)
	}
	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("PG_DATABASE_URL is required: calling-server uses htmxauth's database-backed sessions")
	}

	var closes []func()
	closeAll := func() {
		for i := len(closes) - 1; i >= 0; i-- {
			closes[i]()
		}
	}

	pool, err := db.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("connect to calling database: %w", err)
	}
	closes = append(closes, pool.Close)

	// NewDBSessionManager probes ui_sessions so a missing migration fails
	// boot rather than the first sign-in. Both replicas share this table.
	sessionStore, err := htmxauth.NewDBSessionManager(ctx, pool, cfg.SessionSecret, sessionCookieName)
	if err != nil {
		closeAll()
		return nil, fmt.Errorf("initialize database-backed session store: %w", err)
	}
	auth, err := htmxauth.NewAuthenticatorWithDB(ctx, htmxauth.Config{
		Mode:             authMode,
		SessionSecret:    cfg.SessionSecret,
		SessionName:      sessionCookieName,
		OIDCIssuer:       cfg.OIDCIssuer,
		OIDCClientID:     cfg.OIDCClientID,
		OIDCClientSecret: cfg.OIDCClientSecret,
		OIDCRedirectURL:  cfg.OIDCRedirectURL,
	}, sessionStore)
	if err != nil {
		closeAll()
		return nil, fmt.Errorf("initialize authenticator: %w", err)
	}

	st := store.New(pool)

	twilioBaseURL := cfg.TwilioBaseURL
	twilioAccountSID := cfg.TwilioAccountSID
	twilioAuthToken := cfg.TwilioAuthToken
	if cfg.FakeTwilio {
		fakeTwilio := fakes.NewTwilio()
		closes = append(closes, fakeTwilio.Close)
		twilioBaseURL = fakeTwilio.URL()
		if twilioAccountSID == "" {
			twilioAccountSID = "AC-fake"
		}
		if twilioAuthToken == "" {
			twilioAuthToken = "fake-token"
		}
	}
	twilioClient := twilio.New(twilio.Config{
		BaseURL:    twilioBaseURL,
		AccountSID: twilioAccountSID,
		AuthToken:  twilioAuthToken,
	}, nil)

	var sessions dial.Sessions = unconfiguredSessions{}
	var numbers dial.NumberSource = keycloak.New(keycloak.Config{
		Issuer:          cfg.OIDCIssuer,
		ClientID:        cfg.WhagentClientID,
		ClientSecret:    cfg.WhagentClientSecret,
		NumberAttribute: cfg.KeycloakNumberAttribute,
	}, nil)
	switch {
	case cfg.FakeWhagent:
		fakeWhagent, err := fakes.NewWhagentNet()
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("start fake whagent-net: %w", err)
		}
		closes = append(closes, fakeWhagent.Close)
		conn, err := grpc.NewClient(fakeWhagent.Addr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("connect to fake whagent-net: %w", err)
		}
		closes = append(closes, func() { _ = conn.Close() })
		sessions = agentsession.New(conn)
		numbers = fakes.NewTesterNumbers(cfg.FakeTesterNumber)
	case cfg.WhagentAddr != "":
		client, err := agentsession.Dial(ctx, agentsession.DialConfig{
			Address:      cfg.WhagentAddr,
			AuthMode:     grpcauth.AuthMode(cfg.WhagentAuthMode),
			TokenURL:     cfg.WhagentTokenURL,
			ClientID:     cfg.WhagentClientID,
			ClientSecret: cfg.WhagentClientSecret,
		})
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("connect to whagent-net: %w", err)
		}
		closes = append(closes, func() { _ = client.Close() })
		sessions = client
	}

	dialSvc := dial.New(st, sessions, twilioClient, numbers, dial.Config{
		AgentID:         cfg.AgentID,
		FromNumber:      cfg.FromNumber,
		CallbackBaseURL: cfg.CallbackBaseURL,
		TwimlURL:        cfg.TwimlURL,
		RingSeconds:     cfg.RingSeconds,
		MaxSeconds:      cfg.MaxSeconds,
		Limits: store.DailyLimits{
			MaxCalls:           cfg.DailyMaxCalls,
			MaxReservedSeconds: cfg.DailyMaxReservedSeconds,
		},
	}, nil)

	endSvc := callend.New(st, sessions, twilioClient, callend.Config{
		PublicBaseURL: cfg.CallbackBaseURL,
	}, nil)
	checker := twilio.NewSignatureChecker(twilioAuthToken)
	callbacks := callend.NewCallbacks(endSvc, checker)
	liveServer := live.NewServer(st, endSvc, checker, live.Config{PublicBaseURL: cfg.CallbackBaseURL}, nil)

	app := ui.New(ui.Config{
		OperatorRole: cfg.OperatorRole,
		Issuer:       cfg.OIDCIssuer,
	}, ui.Deps{
		Auth:   auth,
		Store:  st,
		Dialer: dialSvc,
		Ender:  endSvc,
	})

	return &serverRuntime{
		app:       app,
		callbacks: callbacks,
		live:      liveServer,
		ender:     endSvc,
		closes:    closes,
	}, nil
}
