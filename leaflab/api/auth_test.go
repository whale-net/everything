package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// allAuthenticatedMethods returns every key of authenticatedMethods
// (auth.go), sorted so subtest output is stable. M2 closed the fence
// (NFR1): every RPC in api.proto is in this map, so unlike M1's auth_test.go
// there is no separate "open methods" list -- these tests are table-driven
// directly over the map itself, so a newly added RPC that is not fenced
// fails here without anyone having to remember to add it to a second,
// hand-maintained list.
func allAuthenticatedMethods() []string {
	methods := make([]string, 0, len(authenticatedMethods))
	for m := range authenticatedMethods {
		methods = append(methods, m)
	}
	return methods
}

// reachedHandler returns a grpc.UnaryHandler and a pointer to a bool that
// flips to true iff the handler runs, so tests can assert a call did or did
// not reach the RPC implementation.
func reachedHandler() (grpc.UnaryHandler, *bool) {
	reached := false
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		reached = true
		return "ok", nil
	}
	return handler, &reached
}

// fakeServerStream is a minimal grpc.ServerStream whose only implemented
// method is Context -- the only method selectiveStreamInterceptor,
// grpcauth's stream interceptor, and requireClaimsStream call in these
// tests. Mirrors grpcauth's own wrappedStream shape.
type fakeServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (f *fakeServerStream) Context() context.Context { return f.ctx }

// --- Fake OIDC issuer -------------------------------------------------
//
// grpcauth.NewServerInterceptors(AuthModeOIDC) fetches a real OIDC discovery
// document at construction time (via oidc.NewProvider), so exercising OIDC
// mode -- including the audience check inside go-oidc's verifier -- needs a
// real HTTP issuer to talk to. fakeOIDCIssuer serves the minimal discovery
// document and JWKS endpoint go-oidc requires, signed with an ephemeral
// ECDSA key generated per test. This mirrors the testIssuer pattern in
// go-oidc's own oidc_test.go (TestVerifierAlg).
type fakeOIDCIssuer struct {
	baseURL string
	jwk     jose.JSONWebKey
}

func (f *fakeOIDCIssuer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		_ = json.NewEncoder(w).Encode(struct {
			Issuer  string   `json:"issuer"`
			JWKSURI string   `json:"jwks_uri"`
			Algs    []string `json:"id_token_signing_alg_values_supported"`
		}{
			Issuer:  f.baseURL,
			JWKSURI: f.baseURL + "/keys",
			Algs:    []string{"ES256"},
		})
	case "/keys":
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{f.jwk}})
	default:
		http.NotFound(w, r)
	}
}

// newFakeOIDCServer starts a fakeOIDCIssuer and returns it along with the
// ECDSA private key tokens must be signed with to verify against it.
func newFakeOIDCServer(t *testing.T) (*httptest.Server, *ecdsa.PrivateKey) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating signing key: %v", err)
	}
	issuer := &fakeOIDCIssuer{
		jwk: jose.JSONWebKey{Algorithm: "ES256", Key: priv.Public(), Use: "sign"},
	}
	srv := httptest.NewServer(issuer)
	t.Cleanup(srv.Close)
	issuer.baseURL = srv.URL
	return srv, priv
}

// signToken mints a signed, one-hour-valid JWT for the given issuer,
// audience, and subject using priv (from newFakeOIDCServer).
func signToken(t *testing.T, priv *ecdsa.PrivateKey, issuer, audience, subject string) string {
	t.Helper()
	return signTokenWithAzp(t, priv, issuer, audience, subject, "", nil)
}

// signTokenWithAzp mints a signed, one-hour-valid JWT with optional azp and
// Keycloak-shaped realm_access.roles claims.
func signTokenWithAzp(t *testing.T, priv *ecdsa.PrivateKey, issuer, audience, subject, azp string, roles []string) string {
	t.Helper()
	now := time.Now()
	claims := map[string]interface{}{
		"iss": issuer,
		"sub": subject,
		"aud": audience,
		"exp": now.Add(time.Hour).Unix(),
		"iat": now.Add(-time.Minute).Unix(),
	}
	if azp != "" {
		claims["azp"] = azp
	}
	if len(roles) > 0 {
		claims["realm_access"] = map[string]interface{}{"roles": roles}
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshaling claims: %v", err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: priv}, nil)
	if err != nil {
		t.Fatalf("creating signer: %v", err)
	}
	jws, err := signer.Sign(payload)
	if err != nil {
		t.Fatalf("signing token: %v", err)
	}
	raw, err := jws.CompactSerialize()
	if err != nil {
		t.Fatalf("serializing token: %v", err)
	}
	return raw
}

// --- allowlist membership -------------------------------------------------

// TestAuthenticatedMethods_PlaceSensorAndSetBoardRegionPresent is #2403's
// direct regression guard: PlaceSensor and SetBoardRegion were added to
// api.proto and server.go for M3 placement (FR7, FR9, FR10, FR11) but never
// joined authenticatedMethods, so both RPCs silently skipped the grpcauth
// interceptor and always returned Unauthenticated. Table-driven so a future
// write RPC missing from the map fails the same way, without hand-maintaining
// a parallel list.
func TestAuthenticatedMethods_PlaceSensorAndSetBoardRegionPresent(t *testing.T) {
	tests := []struct {
		method string
	}{
		{"/leaflab.api.v1.LeafLabAPI/PlaceSensor"},
		{"/leaflab.api.v1.LeafLabAPI/SetBoardRegion"},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			if !authenticatedMethods[tt.method] {
				t.Fatalf("%s is missing from authenticatedMethods -- it will skip the grpcauth interceptor and always return Unauthenticated", tt.method)
			}
		})
	}
}

// TestAuthenticatedMethods_CoversEveryServiceRPC fails for any RPC of the
// LeafLabAPI service that is missing from authenticatedMethods, so a new RPC
// cannot skip auth by omission. It also fails for any map entry that names
// no RPC, so renames surface here. Method names come from a registered
// grpc.Server's service info (GetServiceInfo includes streams), since the
// generated service descriptor is unexported.
func TestAuthenticatedMethods_CoversEveryServiceRPC(t *testing.T) {
	gs := grpc.NewServer()
	defer gs.Stop()
	pb.RegisterLeafLabAPIServer(gs, &pb.UnimplementedLeafLabAPIServer{})

	known := make(map[string]bool)
	var names []string
	for svc, info := range gs.GetServiceInfo() {
		for _, m := range info.Methods {
			full := "/" + svc + "/" + m.Name
			known[full] = true
			names = append(names, full)
		}
	}
	sort.Strings(names)

	for _, method := range names {
		t.Run(method, func(t *testing.T) {
			if !authenticatedMethods[method] {
				t.Fatalf("%s is missing from authenticatedMethods -- it would reach its handler unauthenticated", method)
			}
		})
	}

	stale := allAuthenticatedMethods()
	sort.Strings(stale)
	for _, method := range stale {
		t.Run("allowlist/"+method, func(t *testing.T) {
			if !known[method] {
				t.Fatalf("authenticatedMethods lists %s, which is not an RPC of the LeafLabAPI service", method)
			}
		})
	}
}

// --- GRPC_AUTH_MODE=none -----------------------------------------------

// TestSelectiveUnary_AuthModeNone_EveryRPCSucceedsWithoutCredential proves
// the Tilt/integration-test default: with no OIDC config at all, every RPC
// in authenticatedMethods reaches its handler with no credential supplied
// (grpcauth always injects dev claims in AuthModeNone).
func TestSelectiveUnary_AuthModeNone_EveryRPCSucceedsWithoutCredential(t *testing.T) {
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode: grpcauth.AuthModeNone,
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveUnaryInterceptor(unaryAuth, nil)

	for _, method := range allAuthenticatedMethods() {
		t.Run(method, func(t *testing.T) {
			handler, reached := reachedHandler()
			_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !*reached {
				t.Fatal("expected handler to be reached")
			}
		})
	}
}

// TestAllowWriteClient_AuthModeNoneDevClaim covers the local Tilt wiring:
// AuthModeNone dev claims carry no azp. An empty allowlist (main.go none-mode
// default) must exempt writes, while a configured allowlist must refuse the
// same dev claim because its azp is empty.
func TestAllowWriteClient_AuthModeNoneDevClaim(t *testing.T) {
	devClaims := &grpcauth.Claims{Subject: "dev-user", Roles: []string{"admin"}}
	cases := []struct {
		name      string
		allowed   map[string]bool
		wantAllow bool
	}{
		{"empty allowlist allows dev claim", writeClientSet(nil), true},
		{"configured allowlist refuses dev claim without azp", writeClientSet([]string{"leaflab-ui-local"}), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := allowWriteClient(devClaims, tc.allowed); got != tc.wantAllow {
				t.Fatalf("allowWriteClient = %v, want %v", got, tc.wantAllow)
			}
		})
	}
}

// TestSelectiveUnary_AuthModeNoneDevClaim_WriteAllowlist proves the full
// interceptor path under AuthModeNone: with no write-client list every write
// RPC reaches its handler, while a set list refuses writes from the dev claim
// (no azp) with PermissionDenied and leaves reads unaffected.
func TestSelectiveUnary_AuthModeNoneDevClaim_WriteAllowlist(t *testing.T) {
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode: grpcauth.AuthModeNone,
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	const writeMethod = "/leaflab.api.v1.LeafLabAPI/ShareBoard"
	const readMethod = "/leaflab.api.v1.LeafLabAPI/ListBoards"

	t.Run("empty allowlist allows write", func(t *testing.T) {
		interceptor := selectiveUnaryInterceptor(unaryAuth, nil)
		handler, reached := reachedHandler()
		_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: writeMethod}, handler)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !*reached {
			t.Fatal("expected write handler to be reached")
		}
	})

	t.Run("configured allowlist refuses write", func(t *testing.T) {
		interceptor := selectiveUnaryInterceptor(unaryAuth, nil, "leaflab-ui-local")
		handler, reached := reachedHandler()
		_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: writeMethod}, handler)
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("want PermissionDenied, got %v", err)
		}
		if *reached {
			t.Fatal("write handler must not be reached")
		}

		readHandler, readReached := reachedHandler()
		_, err = interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: readMethod}, readHandler)
		if err != nil {
			t.Fatalf("read RPC unexpected error: %v", err)
		}
		if !*readReached {
			t.Fatal("read handler should be reached")
		}
	})
}

// TestSelectiveUnary_AuthModeNone_DevWebClientKnob proves the local dev knob
// stamps the declared web client id onto AuthModeNone dev claims only, so
// support access works locally without widening OIDC or credentialed callers.
func TestSelectiveUnary_AuthModeNone_DevWebClientKnob(t *testing.T) {
	const devWebClient = "leaflab-ui-local"
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode: grpcauth.AuthModeNone,
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	collect := func(interceptor grpc.UnaryServerInterceptor, ctx context.Context, method string) (*grpcauth.Claims, error) {
		var got *grpcauth.Claims
		handler := func(ctx context.Context, _ interface{}) (interface{}, error) {
			got, _ = grpcauth.ClaimsFromContext(ctx)
			return "ok", nil
		}
		_, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
		return got, err
	}
	const writeMethod = "/leaflab.api.v1.LeafLabAPI/StartSupportAccess"
	const readMethod = "/leaflab.api.v1.LeafLabAPI/ListBoards"

	t.Run("no bearer dev claim carries declared web client", func(t *testing.T) {
		t.Setenv("GRPC_WEB_CLIENT_ID", devWebClient)
		t.Setenv("GRPC_GRANT_CLIENT_ID", "")
		t.Setenv(devWebClientEnv, devWebClient)
		interceptor := selectiveUnaryInterceptorWithClaims(unaryAuth, nil, nil, grpcauth.AuthModeNone, devWebClient)
		got, err := collect(interceptor, context.Background(), writeMethod)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || got.ClientID != devWebClient {
			t.Fatalf("claims = %+v, want ClientID %q", got, devWebClient)
		}
		if !IsWebUISignIn(got) {
			t.Fatal("declared dev web claim must be a web UI sign-in")
		}
	})

	t.Run("knob unset keeps dev claims without azp", func(t *testing.T) {
		t.Setenv("GRPC_WEB_CLIENT_ID", devWebClient)
		t.Setenv("GRPC_GRANT_CLIENT_ID", "")
		t.Setenv(devWebClientEnv, "")
		interceptor := selectiveUnaryInterceptorWithClaims(unaryAuth, nil, nil, grpcauth.AuthModeNone)
		got, err := collect(interceptor, context.Background(), readMethod)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || got.ClientID != "" {
			t.Fatalf("claims = %+v, want empty ClientID", got)
		}
		if IsWebUISignIn(got) {
			t.Fatal("dev claim without declared knob must not be a web UI sign-in")
		}
	})

	t.Run("dev bearer carries declared web client", func(t *testing.T) {
		t.Setenv("GRPC_WEB_CLIENT_ID", devWebClient)
		t.Setenv("GRPC_GRANT_CLIENT_ID", "")
		t.Setenv(devWebClientEnv, devWebClient)
		interceptor := selectiveUnaryInterceptorWithClaims(unaryAuth, nil, nil, grpcauth.AuthModeNone, devWebClient)
		got, err := collect(interceptor, devBearerCtx(devBearerForSubject("dev-friend")), writeMethod)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || got.Subject != "dev-friend" || got.ClientID != devWebClient {
			t.Fatalf("claims = %+v, want dev-friend with ClientID %q", got, devWebClient)
		}
	})

	t.Run("non-dev bearer is not stamped", func(t *testing.T) {
		t.Setenv("GRPC_WEB_CLIENT_ID", devWebClient)
		t.Setenv("GRPC_GRANT_CLIENT_ID", "")
		t.Setenv(devWebClientEnv, devWebClient)
		interceptor := selectiveUnaryInterceptorWithClaims(unaryAuth, nil, nil, grpcauth.AuthModeNone)
		ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer a.b.c"))
		got, err := collect(interceptor, ctx, readMethod)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || got.ClientID != "" {
			t.Fatalf("claims = %+v, non-dev bearer must not get the dev azp", got)
		}
	})
}

// --- OIDC mode, no token -------------------------------------------------

// TestSelectiveUnary_OIDCMode_NoToken_EveryMethodRejected is this task's
// Testing criterion 1: every method in authenticatedMethods rejects an
// anonymous (no-token) call with codes.Unauthenticated under AuthModeOIDC --
// table-driven directly over the map, so a newly added RPC that forgets to
// join the map is caught the moment it's added to api.proto and registered,
// without anyone updating a second list here. grpcauth's own interceptor
// lets a no-token call proceed with no error and no claims; requireClaims
// (auth.go) is what turns that into Unauthenticated.
func TestSelectiveUnary_OIDCMode_NoToken_EveryMethodRejected(t *testing.T) {
	srv, _ := newFakeOIDCServer(t)
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: srv.URL,
		ClientID:  "leaflab-api",
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveUnaryInterceptor(unaryAuth, nil)

	for _, method := range allAuthenticatedMethods() {
		t.Run(method, func(t *testing.T) {
			handler, reached := reachedHandler()
			_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("expected Unauthenticated for no-token call, got %v", err)
			}
			if *reached {
				t.Fatal("handler must not be reached without a credential")
			}
		})
	}
}

// TestSelectiveUnary_OIDCMode_QueryReadingsNoToken_Unauthenticated pins the
// reading query's sign-in requirement: an anonymous QueryReadings call is
// rejected before reaching its handler.
func TestSelectiveUnary_OIDCMode_QueryReadingsNoToken_Unauthenticated(t *testing.T) {
	srv, _ := newFakeOIDCServer(t)
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: srv.URL,
		ClientID:  "leaflab-api",
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveUnaryInterceptor(unaryAuth, nil)

	handler, reached := reachedHandler()
	_, err = interceptor(context.Background(), nil,
		&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/QueryReadings"}, handler)
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated for anonymous QueryReadings, got %v", err)
	}
	if *reached {
		t.Fatal("handler must not be reached without a credential")
	}
}

// TestSelectiveUnary_OIDCMode_UserSettingsNoToken_Unauthenticated pins the
// sign-in requirement for GetUserSettings and SetUserTimeZone.
func TestSelectiveUnary_OIDCMode_UserSettingsNoToken_Unauthenticated(t *testing.T) {
	srv, _ := newFakeOIDCServer(t)
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: srv.URL,
		ClientID:  "leaflab-api",
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveUnaryInterceptor(unaryAuth, nil)

	for _, method := range []string{
		"/leaflab.api.v1.LeafLabAPI/GetUserSettings",
		"/leaflab.api.v1.LeafLabAPI/SetUserTimeZone",
	} {
		t.Run(method, func(t *testing.T) {
			handler, reached := reachedHandler()
			_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("expected Unauthenticated for anonymous %s, got %v", method, err)
			}
			if *reached {
				t.Fatal("handler must not be reached without a credential")
			}
		})
	}
}

// --- OIDC mode, wrong-audience token -------------------------------------

// TestSelectiveUnary_OIDCMode_WrongAudience_EveryMethodRejected proves a
// token minted for a different client (e.g. the UI's client) is rejected at
// every fenced RPC, exercising the real audience check inside go-oidc's
// verifier end-to-end against a live (fake) issuer.
func TestSelectiveUnary_OIDCMode_WrongAudience_EveryMethodRejected(t *testing.T) {
	srv, priv := newFakeOIDCServer(t)
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: srv.URL,
		ClientID:  "leaflab-api",
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveUnaryInterceptor(unaryAuth, nil)

	token := signToken(t, priv, srv.URL, "leaflab-ui", "user-1")
	md := metadata.Pairs("authorization", "Bearer "+token)

	for _, method := range allAuthenticatedMethods() {
		t.Run(method, func(t *testing.T) {
			ctx := metadata.NewIncomingContext(context.Background(), md)
			handler, reached := reachedHandler()
			_, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("expected Unauthenticated for wrong-audience token, got %v", err)
			}
			if *reached {
				t.Fatal("handler must not be reached for a wrong-audience token")
			}
		})
	}
}

// --- OIDC mode, valid token -----------------------------------------------

// TestSelectiveUnary_OIDCMode_ValidToken_EveryMethodReachesHandlerWithClaims
// proves a token issued for the API's own audience reaches every fenced
// RPC's handler, with grpcauth.ClaimsFromContext yielding the caller's
// subject -- the "this is what an authenticated call looks like" case.
func TestSelectiveUnary_OIDCMode_ValidToken_EveryMethodReachesHandlerWithClaims(t *testing.T) {
	srv, priv := newFakeOIDCServer(t)
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: srv.URL,
		ClientID:  "leaflab-api",
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveUnaryInterceptor(unaryAuth, nil)

	token := signToken(t, priv, srv.URL, "leaflab-api", "user-42")
	md := metadata.Pairs("authorization", "Bearer "+token)

	for _, method := range allAuthenticatedMethods() {
		t.Run(method, func(t *testing.T) {
			ctx := metadata.NewIncomingContext(context.Background(), md)
			var gotSubject string
			var reached bool
			handler := func(ctx context.Context, req interface{}) (interface{}, error) {
				reached = true
				claims, ok := grpcauth.ClaimsFromContext(ctx)
				if !ok {
					t.Fatal("expected claims in context")
				}
				gotSubject = claims.Subject
				return "ok", nil
			}
			_, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
			if err != nil {
				t.Fatalf("unexpected error for valid token: %v", err)
			}
			if !reached {
				t.Fatal("expected handler to be reached")
			}
			if gotSubject != "user-42" {
				t.Errorf("got subject %q, want %q", gotSubject, "user-42")
			}
		})
	}
}

// --- Stream interceptor parity -------------------------------------------
//
// None of the RPCs stream today, but selectiveStreamInterceptor and
// requireClaimsStream are shipped code (auth.go documents them as a
// drop-in for a future streaming RPC); this pins the same rejection
// behavior as the unary tests above for one representative fenced method.
func TestSelectiveStream_OIDCMode_NoToken_Rejected(t *testing.T) {
	srv, _ := newFakeOIDCServer(t)
	_, streamAuth, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: srv.URL,
		ClientID:  "leaflab-api",
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveStreamInterceptor(streamAuth, nil)

	methods := allAuthenticatedMethods()
	if len(methods) == 0 {
		t.Fatal("authenticatedMethods must not be empty")
	}
	fenced := methods[0]

	reached := false
	handler := func(srv interface{}, ss grpc.ServerStream) error {
		reached = true
		return nil
	}
	ss := &fakeServerStream{ctx: context.Background()}
	err = interceptor(nil, ss, &grpc.StreamServerInfo{FullMethod: fenced}, handler)
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated, got %v", err)
	}
	if reached {
		t.Fatal("handler must not be reached without a credential")
	}
}

// --- methodAccess & closed-by-default tests (M10c 49ac6728) --------------

// TestMethodAccess_CoversEveryServiceRPC walks the full protobuf service
// descriptor (api.proto) and fails if any RPC lacks either an explicit
// read/write classification in methodAccess or an explicit public/auth
// declaration. Also fails for stale entries in methodAccess.
func TestMethodAccess_CoversEveryServiceRPC(t *testing.T) {
	services := pb.File_leaflab_api_proto_api_proto.Services()
	if services.Len() == 0 {
		t.Fatal("expected at least one service in api.proto descriptor")
	}

	known := make(map[string]bool)
	var names []string
	for i := 0; i < services.Len(); i++ {
		svc := services.Get(i)
		methods := svc.Methods()
		for j := 0; j < methods.Len(); j++ {
			m := methods.Get(j)
			full := "/" + string(svc.FullName()) + "/" + string(m.Name())
			known[full] = true
			names = append(names, full)
		}
	}
	sort.Strings(names)

	for _, method := range names {
		t.Run(method, func(t *testing.T) {
			kind, ok := methodAccess[method]
			if !ok || (kind != accessRead && kind != accessWrite) {
				t.Fatalf("%s lacks explicit accessRead or accessWrite classification in methodAccess (got %v, ok=%v)", method, kind, ok)
			}
			_, declaredPublic := publicMethods[method]
			if !declaredPublic && !authenticatedMethods[method] {
				t.Fatalf("%s lacks explicit publicMethods or authenticatedMethods declaration", method)
			}
			if publicMethods[method] {
				t.Fatalf("%s is declared public; LeafLabAPI RPCs must be closed by default", method)
			}
		})
	}

	var classified []string
	for method := range methodAccess {
		classified = append(classified, method)
	}
	sort.Strings(classified)
	for _, method := range classified {
		t.Run("methodAccess/"+method, func(t *testing.T) {
			if !known[method] {
				t.Fatalf("methodAccess lists %s, which is not an RPC in api.proto", method)
			}
		})
	}
}

func TestIsWriteMethod_UnclassifiedTreatedAsWrite(t *testing.T) {
	const unclassified = "/leaflab.api.v1.LeafLabAPI/UnclassifiedFutureRPC"
	if _, ok := methodAccess[unclassified]; ok {
		t.Fatalf("%s must not be in methodAccess", unclassified)
	}
	if !isWriteMethod(unclassified) {
		t.Fatalf("unclassified RPC %s must be treated as write", unclassified)
	}

	srv, priv := newFakeOIDCServer(t)
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: srv.URL,
		ClientID:  "leaflab-api",
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveUnaryInterceptor(unaryAuth, nil, "leaflab-ui")

	token := signTokenWithAzp(t, priv, srv.URL, "leaflab-api", "user-1", "read-only-client", []string{"admin"})
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+token))
	handler, reached := reachedHandler()
	_, err = interceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: unclassified}, handler)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied for unclassified RPC from non-listed azp, got %v", err)
	}
	if *reached {
		t.Fatal("handler must not be reached")
	}
}

func TestSelectiveUnary_OIDCMode_UnlistedMethodClosedByDefault(t *testing.T) {
	const unlisted = "/leaflab.api.v1.LeafLabAPI/BrandNewUnlistedRPC"
	if publicMethods[unlisted] || authenticatedMethods[unlisted] {
		t.Fatalf("%s must not be in publicMethods or authenticatedMethods", unlisted)
	}

	srv, _ := newFakeOIDCServer(t)
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: srv.URL,
		ClientID:  "leaflab-api",
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveUnaryInterceptor(unaryAuth, nil, "leaflab-ui")

	handler, reached := reachedHandler()
	_, err = interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: unlisted}, handler)
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated for unlisted RPC without token, got %v", err)
	}
	if *reached {
		t.Fatal("handler must not be reached without a credential")
	}
}

func TestSelectiveUnary_OIDCMode_WriteClientIDs(t *testing.T) {
	srv, priv := newFakeOIDCServer(t)
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: srv.URL,
		ClientID:  "leaflab-api",
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveUnaryInterceptor(unaryAuth, nil, "leaflab-ui")

	nonListedToken := signTokenWithAzp(t, priv, srv.URL, "leaflab-api", "user-admin", "notebook-client", []string{"admin"})
	listedToken := signTokenWithAzp(t, priv, srv.URL, "leaflab-api", "user-ui", "leaflab-ui", nil)
	noAzpToken := signTokenWithAzp(t, priv, srv.URL, "leaflab-api", "user-no-azp", "", []string{"admin"})

	var methods []string
	for m := range methodAccess {
		methods = append(methods, m)
	}
	sort.Strings(methods)

	for _, method := range methods {
		kind := methodAccess[method]
		t.Run("non-listed-azp/"+method, func(t *testing.T) {
			ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+nonListedToken))
			handler, reached := reachedHandler()
			_, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
			if kind == accessWrite {
				if status.Code(err) != codes.PermissionDenied {
					t.Fatalf("write RPC %s with non-listed azp (even admin): want PermissionDenied, got %v", method, err)
				}
				if *reached {
					t.Fatalf("write handler %s must not be reached", method)
				}
				return
			}
			if err != nil {
				t.Fatalf("read RPC %s with non-listed azp: unexpected error %v", method, err)
			}
			if !*reached {
				t.Fatalf("read handler %s should be reached", method)
			}
		})

		t.Run("listed-azp/"+method, func(t *testing.T) {
			ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+listedToken))
			handler, reached := reachedHandler()
			_, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
			if err != nil {
				t.Fatalf("RPC %s with listed azp: unexpected error %v", method, err)
			}
			if !*reached {
				t.Fatalf("handler %s should be reached", method)
			}
		})

		t.Run("missing-azp/"+method, func(t *testing.T) {
			ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+noAzpToken))
			handler, reached := reachedHandler()
			_, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
			if kind == accessWrite {
				if status.Code(err) != codes.PermissionDenied {
					t.Fatalf("write RPC %s with missing azp: want PermissionDenied, got %v", method, err)
				}
				if *reached {
					t.Fatalf("write handler %s must not be reached", method)
				}
				return
			}
			if err != nil {
				t.Fatalf("read RPC %s with missing azp: unexpected error %v", method, err)
			}
			if !*reached {
				t.Fatalf("read handler %s should be reached", method)
			}
		})
	}
}

func TestSelectiveStream_OIDCMode_ReflectionPublicAndWriteClientEnforcement(t *testing.T) {
	srv, priv := newFakeOIDCServer(t)
	_, streamAuth, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: srv.URL,
		ClientID:  "leaflab-api",
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveStreamInterceptor(streamAuth, nil, "leaflab-ui")

	for _, reflMethod := range []string{
		"/grpc.reflection.v1alpha.ServerReflection/ServerReflectionInfo",
		"/grpc.reflection.v1.ServerReflection/ServerReflectionInfo",
	} {
		t.Run("reflection/"+reflMethod, func(t *testing.T) {
			reached := false
			err := interceptor(nil, &fakeServerStream{ctx: context.Background()},
				&grpc.StreamServerInfo{FullMethod: reflMethod},
				func(srv interface{}, ss grpc.ServerStream) error {
					reached = true
					return nil
				})
			if err != nil {
				t.Fatalf("reflection %s should stay reachable without auth, got %v", reflMethod, err)
			}
			if !reached {
				t.Fatalf("reflection %s handler was not reached", reflMethod)
			}
		})
	}

	nonListedToken := signTokenWithAzp(t, priv, srv.URL, "leaflab-api", "user-1", "notebook-client", []string{"admin"})
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+nonListedToken))

	t.Run("non-listed-azp-write-stream-denied", func(t *testing.T) {
		reached := false
		err := interceptor(nil, &fakeServerStream{ctx: ctx},
			&grpc.StreamServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/PushDeviceConfig"},
			func(srv interface{}, ss grpc.ServerStream) error {
				reached = true
				return nil
			})
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("want PermissionDenied, got %v", err)
		}
		if reached {
			t.Fatal("handler must not be reached")
		}
	})

	t.Run("non-listed-azp-read-stream-allowed", func(t *testing.T) {
		reached := false
		err := interceptor(nil, &fakeServerStream{ctx: ctx},
			&grpc.StreamServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ListBoards"},
			func(srv interface{}, ss grpc.ServerStream) error {
				reached = true
				return nil
			})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !reached {
			t.Fatal("handler should be reached")
		}
	})
}

func TestParseWriteClientIDs(t *testing.T) {
	tests := []struct {
		raw  string
		want []string
	}{
		{"", nil},
		{"   ", nil},
		{", ,", nil},
		{"leaflab-ui", []string{"leaflab-ui"}},
		{" leaflab-ui , leaflab-cli , ", []string{"leaflab-ui", "leaflab-cli"}},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got := parseWriteClientIDs(tt.raw)
			if len(got) != len(tt.want) {
				t.Fatalf("parseWriteClientIDs(%q) = %v, want %v", tt.raw, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("parseWriteClientIDs(%q)[%d] = %q, want %q", tt.raw, i, got[i], tt.want[i])
				}
			}
		})
	}
}

// --- htmxauth dev bearer under GRPC_AUTH_MODE=none (M15-12) ---------------

// devBearerForSubject is the bearer leaflab-ui attaches under AUTH_MODE=none
// when a non-default dev user is selected.
func devBearerForSubject(sub string) string {
	return "htmxauth-dev:" + base64.RawURLEncoding.EncodeToString([]byte(sub))
}

// devBearerCtx builds an incoming context with the dev bearer as authorization.
func devBearerCtx(bearer string) context.Context {
	return metadata.NewIncomingContext(context.Background(),
		metadata.Pairs("authorization", "Bearer "+bearer))
}

func TestSelectiveUnary_AuthModeNone_DevBearerSelectsSeededSubject(t *testing.T) {
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode: grpcauth.AuthModeNone,
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveUnaryInterceptorWithClaims(unaryAuth, nil, nil, grpcauth.AuthModeNone)

	for _, method := range []string{
		"/leaflab.api.v1.LeafLabAPI/ListBoards",
		"/leaflab.api.v1.LeafLabAPI/RenameBoard",
	} {
		t.Run(method, func(t *testing.T) {
			var got *grpcauth.Claims
			reached := false
			handler := func(ctx context.Context, _ interface{}) (interface{}, error) {
				reached = true
				got, _ = grpcauth.ClaimsFromContext(ctx)
				return "ok", nil
			}
			_, err := interceptor(devBearerCtx(devBearerForSubject("dev-friend")), nil,
				&grpc.UnaryServerInfo{FullMethod: method}, handler)
			if err != nil {
				t.Fatalf("unexpected error for dev-friend bearer: %v", err)
			}
			if !reached {
				t.Fatal("expected handler to be reached")
			}
			if got == nil || got.Subject != "dev-friend" {
				t.Fatalf("claims subject = %+v, want dev-friend", got)
			}
		})
	}
}

func TestSelectiveUnary_AuthModeNone_DevBearerUnknownSubjectRefused(t *testing.T) {
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode: grpcauth.AuthModeNone,
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveUnaryInterceptorWithClaims(unaryAuth, nil, nil, grpcauth.AuthModeNone)

	for _, bearer := range []string{
		devBearerForSubject("mallory"),
		devBearerForSubject(""),
		"htmxauth-dev:not-base64!!",
	} {
		t.Run(bearer, func(t *testing.T) {
			handler, reached := reachedHandler()
			_, err := interceptor(devBearerCtx(bearer), nil,
				&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ListBoards"}, handler)
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("expected Unauthenticated, got %v", err)
			}
			if *reached {
				t.Fatal("handler must not be reached for unknown dev subject")
			}
		})
	}
}

func TestSelectiveStream_AuthModeNone_DevBearerSelectsSeededSubject(t *testing.T) {
	_, streamAuth, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode: grpcauth.AuthModeNone,
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveStreamInterceptorWithClaims(streamAuth, nil, nil, grpcauth.AuthModeNone)

	var got *grpcauth.Claims
	reached := false
	handler := func(_ interface{}, ss grpc.ServerStream) error {
		reached = true
		got, _ = grpcauth.ClaimsFromContext(ss.Context())
		return nil
	}
	ss := &fakeServerStream{ctx: devBearerCtx(devBearerForSubject("dev-friend"))}
	err = interceptor(nil, ss,
		&grpc.StreamServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ListBoards"}, handler)
	if err != nil {
		t.Fatalf("unexpected error for dev-friend stream bearer: %v", err)
	}
	if !reached {
		t.Fatal("expected stream handler to be reached")
	}
	if got == nil || got.Subject != "dev-friend" {
		t.Fatalf("stream claims subject = %+v, want dev-friend", got)
	}
}

func TestSelectiveStream_AuthModeNone_DevBearerUnknownSubjectRefused(t *testing.T) {
	_, streamAuth, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode: grpcauth.AuthModeNone,
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	interceptor := selectiveStreamInterceptorWithClaims(streamAuth, nil, nil, grpcauth.AuthModeNone)

	reached := false
	handler := func(_ interface{}, _ grpc.ServerStream) error {
		reached = true
		return nil
	}
	ss := &fakeServerStream{ctx: devBearerCtx(devBearerForSubject("mallory"))}
	err = interceptor(nil, ss,
		&grpc.StreamServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ListBoards"}, handler)
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated, got %v", err)
	}
	if reached {
		t.Fatal("stream handler must not be reached for unknown dev subject")
	}
}

// TestSelectiveStream_AuthModeNone_DevWebClientKnob proves the stream path
// stamps the declared dev web client onto AuthModeNone dev claims the same way
// the unary path does, and leaves them without an azp when the knob is unset.
func TestSelectiveStream_AuthModeNone_DevWebClientKnob(t *testing.T) {
	const devWebClient = "leaflab-ui-local"
	_, streamAuth, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode: grpcauth.AuthModeNone,
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	collect := func(interceptor grpc.StreamServerInterceptor, ctx context.Context) (*grpcauth.Claims, error) {
		var got *grpcauth.Claims
		handler := func(_ interface{}, ss grpc.ServerStream) error {
			got, _ = grpcauth.ClaimsFromContext(ss.Context())
			return nil
		}
		err := interceptor(nil, &fakeServerStream{ctx: ctx},
			&grpc.StreamServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ListBoards"}, handler)
		return got, err
	}

	t.Run("no bearer dev claim carries declared web client", func(t *testing.T) {
		t.Setenv("GRPC_WEB_CLIENT_ID", devWebClient)
		t.Setenv("GRPC_GRANT_CLIENT_ID", "")
		t.Setenv(devWebClientEnv, devWebClient)
		interceptor := selectiveStreamInterceptorWithClaims(streamAuth, nil, nil, grpcauth.AuthModeNone, devWebClient)
		got, err := collect(interceptor, context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || got.ClientID != devWebClient {
			t.Fatalf("claims = %+v, want ClientID %q", got, devWebClient)
		}
		if !IsWebUISignIn(got) {
			t.Fatal("declared dev web stream claim must be a web UI sign-in")
		}
	})

	t.Run("dev bearer carries declared web client", func(t *testing.T) {
		t.Setenv("GRPC_WEB_CLIENT_ID", devWebClient)
		t.Setenv("GRPC_GRANT_CLIENT_ID", "")
		t.Setenv(devWebClientEnv, devWebClient)
		interceptor := selectiveStreamInterceptorWithClaims(streamAuth, nil, nil, grpcauth.AuthModeNone, devWebClient)
		got, err := collect(interceptor, devBearerCtx(devBearerForSubject("dev-friend")))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || got.Subject != "dev-friend" || got.ClientID != devWebClient {
			t.Fatalf("claims = %+v, want dev-friend with ClientID %q", got, devWebClient)
		}
	})

	t.Run("knob unset keeps dev claims without azp", func(t *testing.T) {
		t.Setenv("GRPC_WEB_CLIENT_ID", devWebClient)
		t.Setenv("GRPC_GRANT_CLIENT_ID", "")
		t.Setenv(devWebClientEnv, "")
		interceptor := selectiveStreamInterceptorWithClaims(streamAuth, nil, nil, grpcauth.AuthModeNone)
		got, err := collect(interceptor, context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || got.ClientID != "" {
			t.Fatalf("claims = %+v, want empty ClientID", got)
		}
		if IsWebUISignIn(got) {
			t.Fatal("dev stream claim without declared knob must not be a web UI sign-in")
		}
	})
}

// TestSelective_AuthModeOIDC_DevBearerStillTreatedAsAPIToken pins that under
// OIDC the htmxauth-dev bearer is not resolved to dev claims: unary treats it
// as an API token and streams keep refusing it as one.
func TestSelective_AuthModeOIDC_DevBearerStillTreatedAsAPIToken(t *testing.T) {
	unaryInterceptor := selectiveUnaryInterceptorWithClaims(oidcMustNotRun(t), nil, nil, grpcauth.AuthModeOIDC)
	handler, reached := reachedHandler()
	_, err := unaryInterceptor(devBearerCtx(devBearerForSubject("dev-friend")), nil,
		&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ListBoards"}, handler)
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unary OIDC dev bearer: expected Unauthenticated, got %v", err)
	}
	if *reached {
		t.Fatal("handler must not be reached on OIDC dev bearer")
	}

	streamInterceptor := selectiveStreamInterceptorWithClaims(streamAuthMustNotRun(t), nil, nil, grpcauth.AuthModeOIDC)
	streamReached := false
	streamHandler := func(_ interface{}, _ grpc.ServerStream) error {
		streamReached = true
		return nil
	}
	err = streamInterceptor(nil,
		&fakeServerStream{ctx: devBearerCtx(devBearerForSubject("dev-friend"))},
		&grpc.StreamServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ListBoards"}, streamHandler)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("stream OIDC dev bearer: expected PermissionDenied, got %v", err)
	}
	if streamReached {
		t.Fatal("stream handler must not be reached on OIDC dev bearer")
	}
}
