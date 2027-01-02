package conformance

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	logpb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	tracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/whale-net/everything/calling/fakes"
	"github.com/whale-net/everything/calling/live"
	"github.com/whale-net/everything/calling/migrate/schema"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

const (
	privacyNumber    = "+12025550147" // North American fictional range, 555-0100 through 0199.
	privacyLocation  = "Example Bluff"
	privacyTester    = "e4f00510-df32-4606-8498-09ad43276964"
	privacyTwilioKey = "conformance-twilio-key"
	privacyAttribute = "test_phone_attribute"
	privacyServiceID = "calling-dev"
	privacyServicePW = "conformance-service-secret"
)

type privacyFixture struct {
	db       *dbtest.Postgres
	store    *store.Store
	surfaces privacySurfaces
	keycloak fakePrivacyKeycloak
	twilio   *fakes.Twilio
	whagent  *fakes.WhagentNet
	web      *http.Client
	base     string
	issuer   string
	output   bytes.Buffer
	stop     func() error
	spans    atomic.Int64
	logs     atomic.Int64
}

func newPrivacyFixture(t *testing.T) *privacyFixture {
	t.Helper()
	ctx := t.Context()
	f := &privacyFixture{}
	f.db = dbtest.NewPostgres(ctx, t, dbtest.Options{})
	f.store = store.New(f.db.Pool)
	db, err := sql.Open("pgx", f.db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, migrate.NewRunner(db, schema.Migrations, schema.Dir).Up())

	f.keycloak.surfaces = &f.surfaces
	keycloak := httptest.NewServer(http.HandlerFunc(f.keycloak.serve))
	t.Cleanup(keycloak.Close)
	f.issuer = keycloak.URL + privacyRealmPath
	f.twilio = fakes.NewTwilio()
	t.Cleanup(f.twilio.Close)

	// Intercept all requests, not only the methods the fake records.
	f.whagent = &fakes.WhagentNet{}
	f.whagent.SetSessionsPrivate(true)
	whagentAddr := servePrivacyGRPC(t, func(s *grpc.Server) {
		whagentpb.RegisterSessionServiceServer(s, f.whagent)
	}, grpc.UnaryInterceptor(f.captureWhagent))
	collectorAddr := servePrivacyGRPC(t, func(s *grpc.Server) {
		logpb.RegisterLogsServiceServer(s, privacyLogCollector{f: f})
		tracepb.RegisterTraceServiceServer(s, privacyTraceCollector{f: f})
	})

	for id, roles := range map[string]string{"operator": `["calling-operator"]`, "viewer": `["viewer"]`} {
		// Seed a signed-in session so the fixture exercises authorization without a browser login.
		_, err := f.db.Pool.Exec(ctx, `INSERT INTO ui_sessions
			(session_id, user_info, access_token, refresh_token, token_expires_at, expires_at)
			VALUES ($1, jsonb_build_object('sub', $1::text, 'roles', $2::jsonb), '', '', now() + interval '1 hour', now() + interval '1 hour')`, id, roles)
		require.NoError(t, err)
	}

	addr := reservePrivacyAddress(t)
	f.base = "http://" + addr
	f.web = &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	binary, err := runfiles.Rlocation(os.Getenv("CALLING_TEST_BINARY"))
	require.NoError(t, err)
	cmd := exec.Command(binary)
	cmd.Env = []string{
		"AUTH_MODE=oidc", "SECRET_KEY=conformance-session-secret", "PG_DATABASE_URL=" + f.db.ConnString,
		"CALLING_SERVER_ADDR=" + addr,
		"CALLING_OIDC_ISSUER=" + f.issuer,
		"CALLING_OIDC_CLIENT_ID=calling-web", "CALLING_OIDC_CLIENT_SECRET=conformance-web-secret",
		"CALLING_OIDC_REDIRECT_URI=" + f.base + "/auth/callback",
		"CALLING_KEYCLOAK_NUMBER_ATTRIBUTE=" + privacyAttribute,
		"CALLING_WHAGENT_ADDR=" + whagentAddr,
		"CALLING_WHAGENT_CLIENT_ID=" + privacyServiceID, "CALLING_WHAGENT_CLIENT_SECRET=" + privacyServicePW,
		"CALLING_TWILIO_BASE_URL=" + f.twilio.URL(), "CALLING_TWILIO_ACCOUNT_SID=AC-conformance",
		"CALLING_TWILIO_AUTH_TOKEN=" + privacyTwilioKey,
		"CALLING_AGENT_ID=conformance-agent", "CALLING_FROM_NUMBER=+12025550169",
		"CALLING_CALLBACK_BASE_URL=" + f.base, "CALLING_TWIML_URL=" + f.base + live.TwimlPath,
		"CALLING_DAILY_MAX_CALLS=20", "CALLING_DAILY_MAX_RESERVED_SECONDS=15000",
		"OTEL_EXPORTER_OTLP_ENDPOINT=" + collectorAddr,
	}
	cmd.Stdout, cmd.Stderr = &f.output, &f.output
	require.NoError(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	f.stop = sync.OnceValue(func() error {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-done:
			return err
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			return <-done
		}
	})
	t.Cleanup(func() { _ = f.stop() })
	require.Eventually(t, func() bool {
		resp, err := f.web.Get(f.base + "/health")
		if err != nil {
			return false
		}
		f.captureHTTP(resp)
		return resp.StatusCode == http.StatusOK
	}, 10*time.Second, 25*time.Millisecond, "calling did not become healthy")
	return f
}

func reservePrivacyAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	return l.Addr().String()
}

func servePrivacyGRPC(t *testing.T, register func(*grpc.Server), opts ...grpc.ServerOption) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	s := grpc.NewServer(opts...)
	register(s)
	go func() { _ = s.Serve(l) }()
	t.Cleanup(s.Stop)
	return l.Addr().String()
}

func (f *privacyFixture) request(t *testing.T, method, address, session, body, signature string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, address, strings.NewReader(body))
	require.NoError(t, err)
	if session != "" {
		req.AddCookie(&http.Cookie{Name: "calling_operator_session", Value: session})
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if signature != "" {
		req.Header.Set("X-Twilio-Signature", signature)
	}
	resp, err := f.web.Do(req)
	require.NoError(t, err)
	data, err := f.captureHTTP(resp)
	require.NoError(t, err)
	return resp.StatusCode, data
}

func (f *privacyFixture) captureHTTP(resp *http.Response) (string, error) {
	defer resp.Body.Close()
	if resp.Request != nil {
		f.surfaces.add("calling request address", resp.Request.URL.String())
	}
	f.surfaces.add("calling response headers", fmt.Sprint(resp.Header))
	body, err := io.ReadAll(resp.Body)
	f.surfaces.add("calling response body", string(body))
	return string(body), err
}

func (f *privacyFixture) captureWhagent(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	f.surfaces.add("whagent-net method and metadata", fmt.Sprint(info.FullMethod, " ", md))
	f.surfaces.message("whagent-net request", req.(proto.Message))
	return handler(ctx, req)
}

type privacyTraceCollector struct {
	tracepb.UnimplementedTraceServiceServer
	f *privacyFixture
}

func (c privacyTraceCollector) Export(_ context.Context, req *tracepb.ExportTraceServiceRequest) (*tracepb.ExportTraceServiceResponse, error) {
	c.f.surfaces.message("OTLP traces", req)
	for _, r := range req.ResourceSpans {
		for _, s := range r.ScopeSpans {
			c.f.spans.Add(int64(len(s.Spans)))
		}
	}
	return &tracepb.ExportTraceServiceResponse{}, nil
}

type privacyLogCollector struct {
	logpb.UnimplementedLogsServiceServer
	f *privacyFixture
}

func (c privacyLogCollector) Export(_ context.Context, req *logpb.ExportLogsServiceRequest) (*logpb.ExportLogsServiceResponse, error) {
	c.f.surfaces.message("OTLP logs", req)
	for _, r := range req.ResourceLogs {
		for _, s := range r.ScopeLogs {
			c.f.logs.Add(int64(len(s.LogRecords)))
		}
	}
	return &logpb.ExportLogsServiceResponse{}, nil
}

func (s *privacySurfaces) message(surface string, msg proto.Message) {
	data, _ := protojson.Marshal(msg)
	s.add(surface, string(data))
	wire, _ := proto.Marshal(msg)
	s.add(surface, string(wire))
}

const privacyRealmPath = "/auth/realms/testers"

type fakePrivacyKeycloak struct {
	surfaces *privacySurfaces
	reads    atomic.Int64
	tokens   atomic.Int64
	mode     atomic.Int32
}

const (
	privacyNumberPresent int32 = iota
	privacyReadFailure
	privacyNumberMissing
	privacyNumberMalformed
)

func (k *fakePrivacyKeycloak) serve(w http.ResponseWriter, r *http.Request) {
	k.surfaces.add("Keycloak request address", r.Host+r.URL.RequestURI())
	w.Header().Set("Content-Type", "application/json")
	issuer := "http://" + r.Host + privacyRealmPath
	switch {
	case r.Method == http.MethodGet && r.URL.RequestURI() == privacyRealmPath+"/.well-known/openid-configuration":
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": issuer, "authorization_endpoint": issuer + "/protocol/openid-connect/auth",
			"token_endpoint": issuer + "/protocol/openid-connect/token", "jwks_uri": issuer + "/protocol/openid-connect/certs",
		})
	case r.Method == http.MethodPost && r.URL.RequestURI() == privacyRealmPath+"/protocol/openid-connect/token":
		id, secret, ok := r.BasicAuth()
		if !ok || id != privacyServiceID || secret != privacyServicePW || r.PostFormValue("grant_type") != "client_credentials" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		k.tokens.Add(1)
		_, _ = io.WriteString(w, `{"access_token":"conformance-admin-read-token"}`)
	case r.Method == http.MethodGet && r.URL.RequestURI() == "/auth/admin/realms/testers/users/"+privacyTester:
		if r.Header.Get("Authorization") != "Bearer conformance-admin-read-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		k.reads.Add(1)
		attributes := map[string][]string{"unrelated": {privacyNumber}}
		switch k.mode.Load() {
		case privacyReadFailure:
			w.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprintf(w, `{"errorMessage":"could not read %s in %s"}`, privacyNumber, privacyLocation)
			return
		case privacyNumberPresent:
			attributes[privacyAttribute] = []string{privacyNumber}
		case privacyNumberMalformed:
			attributes[privacyAttribute] = []string{"(202) 555-0147"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"attributes": attributes})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *privacyFixture) postOperator(t *testing.T, path string, form url.Values) string {
	t.Helper()
	code, body := f.request(t, http.MethodPost, f.base+path, "operator", form.Encode(), "")
	require.Equal(t, http.StatusOK, code)
	return body
}
