package setuphelp

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

func testSetupHelpConfig(enabled bool) Config {
	return Config{
		Enabled:           enabled,
		WhagentAddress:    "whagent-net-api:9090",
		AgentID:           "leaflab-setup-help",
		ClientID:          "leaflab-ui",
		ClientSecret:      "super-secret-client-secret",
		TokenURL:          "https://keycloak.example/token",
		DailyMessageLimit: 200,
	}
}

func testSetupHelpUser() User {
	return User{
		LeafLabUserID: 11,
		OIDCIssuer:    "https://keycloak.example/realms/leaflab",
		OIDCSub:       "user-sub-11",
	}
}

func newSetupHelpTestService(cfg Config, rpc *fakeWhagent, logs *bytes.Buffer) *Service {
	var logger *slog.Logger
	if logs != nil {
		logger = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	var client *WhagentClient
	if rpc != nil {
		client = &WhagentClient{rpc: rpc}
	}
	return NewService(cfg, nil, client, logger)
}

func TestSetupHelpOffMeansNoWhagentCallAndNoTurn(t *testing.T) {
	fake := newFakeWhagent()
	svc := newSetupHelpTestService(testSetupHelpConfig(false), fake, nil)
	ctx := context.Background()
	user := testSetupHelpUser()

	res, err := svc.Send(ctx, user, "hello")
	if err != nil {
		t.Fatalf("Send err = %v", err)
	}
	if res.Outcome != SendOff || res.Reason != causeFeatureOff {
		t.Fatalf("Send = %+v, want off/%s", res, causeFeatureOff)
	}

	avail, err := svc.Availability(ctx, user)
	if err != nil {
		t.Fatalf("Availability err = %v", err)
	}
	if avail.State != AvailabilityOff || avail.Reason != causeFeatureOff {
		t.Fatalf("Availability = %+v, want off", avail)
	}

	convo, err := svc.Conversation(ctx, user)
	if err != nil {
		t.Fatalf("Conversation err = %v", err)
	}
	if len(convo.Messages) != 0 || convo.TurnState != TurnStateComplete {
		t.Fatalf("Conversation = %+v, want empty complete", convo)
	}

	if calls := fake.callNames(); len(calls) != 0 {
		t.Fatalf("whagent calls while off = %v, want none", calls)
	}
}

func TestSetupHelpNoLinkedIdentityStartsNoSession(t *testing.T) {
	cases := map[string]User{
		"unresolved leaf lab user": {LeafLabUserID: 0, OIDCIssuer: "https://issuer", OIDCSub: "sub-1"},
		"missing issuer":           {LeafLabUserID: 4, OIDCSub: "sub-1"},
		"missing sub":              {LeafLabUserID: 4, OIDCIssuer: "https://issuer"},
	}
	for name, user := range cases {
		t.Run(name, func(t *testing.T) {
			fake := newFakeWhagent()
			svc := newSetupHelpTestService(testSetupHelpConfig(true), fake, nil)
			ctx := context.Background()

			res, err := svc.Send(ctx, user, "hello")
			if err != nil {
				t.Fatalf("Send err = %v", err)
			}
			if res.Outcome != SendUnavailable || res.Reason != causeMissingIdentity {
				t.Fatalf("Send = %+v, want unavailable/%s", res, causeMissingIdentity)
			}

			avail, err := svc.Availability(ctx, user)
			if err != nil {
				t.Fatalf("Availability err = %v", err)
			}
			if avail.State != AvailabilityUnavailable || avail.Reason != causeMissingIdentity {
				t.Fatalf("Availability = %+v, want unavailable/%s", avail, causeMissingIdentity)
			}

			if _, err := svc.Conversation(ctx, user); err == nil {
				t.Fatalf("Conversation succeeded, want error")
			}
			if calls := fake.callNames(); len(calls) != 0 {
				t.Fatalf("whagent calls for identity-less user = %v, want none", calls)
			}
		})
	}
}

func TestSetupHelpMisconfiguredIsUnavailableWithOperatorSignal(t *testing.T) {
	fake := newFakeWhagent()
	cfg := testSetupHelpConfig(true)
	cfg.AgentID = ""
	var logs bytes.Buffer
	svc := newSetupHelpTestService(cfg, fake, &logs)
	ctx := context.Background()
	user := testSetupHelpUser()

	res, err := svc.Send(ctx, user, "secret user message")
	if err != nil {
		t.Fatalf("Send err = %v", err)
	}
	if res.Outcome != SendUnavailable || res.Reason != causeMisconfigured {
		t.Fatalf("Send = %+v, want unavailable/%s", res, causeMisconfigured)
	}
	if calls := fake.callNames(); len(calls) != 0 {
		t.Fatalf("whagent calls = %v, want none", calls)
	}
	out := logs.String()
	if !strings.Contains(out, causeMisconfigured) {
		t.Fatalf("log missing cause %s: %s", causeMisconfigured, out)
	}
	if strings.Contains(out, "secret user message") || strings.Contains(out, cfg.ClientSecret) {
		t.Fatalf("log leaked message text or client secret: %s", out)
	}
}

func TestSetupHelpLogsCarryCauseWithoutMessageTextOrSecrets(t *testing.T) {
	fake := newFakeWhagent()
	cfg := testSetupHelpConfig(true)
	var logs bytes.Buffer
	svc := newSetupHelpTestService(cfg, fake, &logs)
	ctx := context.Background()

	const messageText = "my board secret wifi attempt"
	user := User{LeafLabUserID: 9, OIDCIssuer: "https://issuer"}
	if _, err := svc.Send(ctx, user, messageText); err != nil {
		t.Fatalf("Send err = %v", err)
	}
	out := logs.String()
	if !strings.Contains(out, causeMissingIdentity) {
		t.Fatalf("log missing cause %s: %s", causeMissingIdentity, out)
	}
	if strings.Contains(out, messageText) || strings.Contains(out, cfg.ClientSecret) {
		t.Fatalf("log leaked message text or client secret: %s", out)
	}
}

func TestSetupHelpClassifyWhagentError(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		wantCode  codes.Code
		wantCause string
		unavail   bool
	}{
		{"unavailable", status.Error(codes.Unavailable, "connection refused"), codes.Unavailable, causeUnreachable, true},
		{"deadline", context.DeadlineExceeded, codes.DeadlineExceeded, causeUnreachable, true},
		{"canceled", context.Canceled, codes.Canceled, causeCanceled, true},
		{"unauthenticated", status.Error(codes.Unauthenticated, "invalid token"), codes.Unauthenticated, causeAuthFailed, true},
		{"missing role", status.Error(codes.PermissionDenied, "caller lacks required role whagent-leaflab-setup-help"), codes.PermissionDenied, causeMissingRole, true},
		{"not allowlisted", status.Error(codes.PermissionDenied, "client is not in WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS allowlist"), codes.PermissionDenied, causeNotAllowlisted, true},
		{"on behalf of denied", status.Error(codes.PermissionDenied, "on_behalf_of is not permitted"), codes.PermissionDenied, causeNotAllowlisted, true},
		{"permission denied", status.Error(codes.PermissionDenied, "nope"), codes.PermissionDenied, causePermissionDenied, true},
		{"not found", status.Error(codes.NotFound, "no such session"), codes.NotFound, causeSessionNotFound, false},
		{"invalid argument", status.Error(codes.InvalidArgument, "bad subject"), codes.InvalidArgument, causeInvalidRequest, false},
		{"failed precondition", status.Error(codes.FailedPrecondition, "agent missing"), codes.FailedPrecondition, causeFailedPrecondition, false},
		{"resource exhausted", status.Error(codes.ResourceExhausted, "quota"), codes.ResourceExhausted, causeQuotaExhausted, false},
		{"unknown dial", status.Error(codes.Unknown, "dial tcp: connection refused"), codes.Unknown, causeUnreachable, false},
		{"unknown other", status.Error(codes.Unknown, "something broke"), codes.Unknown, causeWhagentError, false},
		{"missing identity sentinel", ErrMissingIdentity, codes.InvalidArgument, causeMissingIdentity, false},
		{"not configured sentinel", ErrNotConfigured, codes.FailedPrecondition, causeMisconfigured, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, cause := classifyWhagentError(tc.err)
			if code != tc.wantCode || cause != tc.wantCause {
				t.Fatalf("classify = (%v, %q), want (%v, %q)", code, cause, tc.wantCode, tc.wantCause)
			}
			if isUnavailableCode(code) != tc.unavail {
				t.Fatalf("isUnavailableCode(%v) = %v, want %v", code, isUnavailableCode(code), tc.unavail)
			}
		})
	}
}

func TestSetupHelpIsTerminalStateCoversFinishedAndExpired(t *testing.T) {
	terminal := map[string]whagentpb.SessionState{
		"DONE":    whagentpb.SessionState_SESSION_STATE_DONE,
		"STOPPED": whagentpb.SessionState_SESSION_STATE_STOPPED,
		"FAILED":  whagentpb.SessionState_SESSION_STATE_FAILED,
		"CAPPED":  whagentpb.SessionState_SESSION_STATE_CAPPED,
		"EXPIRED": whagentpb.SessionState_SESSION_STATE_EXPIRED,
	}
	for name, state := range terminal {
		if !isTerminalState(state) {
			t.Fatalf("%s not terminal", name)
		}
	}
	if isTerminalState(whagentpb.SessionState_SESSION_STATE_RUNNING) ||
		isTerminalState(whagentpb.SessionState_SESSION_STATE_AWAITING_INPUT) {
		t.Fatalf("running/awaiting reported terminal")
	}
}

func TestSetupHelpNewServiceAppliesFiniteLimitDefault(t *testing.T) {
	svc := NewService(Config{Enabled: true, DailyMessageLimit: 0}, nil, nil, nil)
	if svc.cfg.DailyMessageLimit != DefaultDailyMessageLimit {
		t.Fatalf("DailyMessageLimit = %d, want %d", svc.cfg.DailyMessageLimit, DefaultDailyMessageLimit)
	}
	svc = NewService(Config{Enabled: true, DailyMessageLimit: -1}, nil, nil, nil)
	if svc.cfg.DailyMessageLimit != DefaultDailyMessageLimit {
		t.Fatalf("DailyMessageLimit = %d, want %d", svc.cfg.DailyMessageLimit, DefaultDailyMessageLimit)
	}
}
