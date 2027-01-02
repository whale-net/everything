package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/secretscheck"
	"github.com/whale-net/everything/leaflab/sensorchange"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/whagent"
)

const (
	whagentTestIssuer     = "https://whagent-net.test"
	whagentTestAudience   = "https://leaflab-mcp.test/claim"
	whagentTestUserIssuer = "https://keycloak.test/realms/leaflab"
	whagentTestKeyID      = "whagent-test-key"
)

type whagentTestKey struct {
	priv   ed25519.PrivateKey
	pub    ed25519.PublicKey
	signer *whagent.Signer
}

func newWhagentTestKey(t *testing.T) whagentTestKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := whagent.New(priv, whagentTestIssuer, whagentTestKeyID)
	require.NoError(t, err)
	return whagentTestKey{priv: priv, pub: pub, signer: signer}
}

func (k whagentTestKey) mint(t *testing.T, req whagent.MintRequest) string {
	t.Helper()
	if req.Subject == "" {
		req.Subject = "query-user-1"
	}
	if req.SubjectIssuer == "" {
		req.SubjectIssuer = whagentTestUserIssuer
	}
	if req.Actor.Subject == "" && req.Actor.AgentID == "" {
		req.Actor = whagent.Actor{Subject: "setup-agent-actor", AgentID: "leaflab-setup-v1"}
	}
	if req.SessionID == "" {
		req.SessionID = "whagent-session-1"
	}
	if req.Audience == "" {
		req.Audience = whagentTestAudience
	}
	if req.TTL == 0 {
		req.TTL = 2 * time.Minute
	}
	token, err := k.signer.Mint(context.Background(), req)
	require.NoError(t, err)
	return token
}

func newWhagentTestAuth(t *testing.T, key whagentTestKey, issuer string) *whagentAuth {
	t.Helper()
	verifier, err := whagent.NewVerifierFromKey(key.pub, issuer)
	require.NoError(t, err)
	return &whagentAuth{
		verifier:   verifier,
		issuer:     whagentTestIssuer,
		audience:   whagentTestAudience,
		userIssuer: whagentTestUserIssuer,
	}
}

func whagentRawClaims() map[string]interface{} {
	now := time.Now()
	return map[string]interface{}{
		"iss":                whagentTestIssuer,
		"sub":                "query-user-1",
		"aud":                []string{whagentTestAudience},
		"exp":                now.Add(2 * time.Minute).Unix(),
		"iat":                now.Unix(),
		"jti":                "whagent-test-jti",
		"sub_iss":            whagentTestUserIssuer,
		"act":                map[string]string{"sub": "PLANTED-ACTOR-SECRET", "agent_id": "leaflab-setup-v1"},
		"whagent_session_id": "whagent-session-1",
	}
}

func signWhagentRawClaims(t *testing.T, priv ed25519.PrivateKey, claims map[string]interface{}) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	require.NoError(t, err)
	joseSigner, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.EdDSA, Key: priv},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", whagentTestKeyID),
	)
	require.NoError(t, err)
	jws, err := joseSigner.Sign(payload)
	require.NoError(t, err)
	raw, err := jws.CompactSerialize()
	require.NoError(t, err)
	return raw
}

func whagentBearerCtx(token string) context.Context {
	return metadata.NewIncomingContext(context.Background(),
		metadata.Pairs("authorization", "Bearer "+token))
}

func oidcMustNotRun(t *testing.T) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		t.Errorf("OIDC path ran for a whagent-net claim call to %s", info.FullMethod)
		return nil, status.Error(codes.Internal, "unexpected OIDC path")
	}
}

func streamAuthMustNotRun(t *testing.T) grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		t.Errorf("OIDC stream path ran for a whagent-net claim call to %s", info.FullMethod)
		return status.Error(codes.Internal, "unexpected OIDC stream path")
	}
}

func TestWhagentAuthConfigFromEnvAndIncompleteRefuses(t *testing.T) {
	t.Setenv(envWhagentJWKSURL, " http://whagent-net-api:8090/.well-known/jwks.json ")
	t.Setenv(envWhagentIssuer, " https://whagent-net.test ")
	t.Setenv(envWhagentAudience, " https://leaflab-mcp.test/claim ")
	t.Setenv(envUserIssuer, " https://keycloak.test/realms/leaflab ")

	cfg := whagentAuthConfigFromEnv()
	assert.Equal(t, "http://whagent-net-api:8090/.well-known/jwks.json", cfg.JWKSURL)
	assert.Equal(t, "https://whagent-net.test", cfg.Issuer)
	assert.Equal(t, "https://leaflab-mcp.test/claim", cfg.Audience)
	assert.Equal(t, "https://keycloak.test/realms/leaflab", cfg.UserIssuer)
	require.True(t, cfg.complete())

	mutations := map[string]func(*whagentAuthConfig){
		"missing jwks url": func(c *whagentAuthConfig) { c.JWKSURL = "" },
		"missing issuer":   func(c *whagentAuthConfig) { c.Issuer = "" },
		"missing audience": func(c *whagentAuthConfig) { c.Audience = "" },
		"missing user issuer": func(c *whagentAuthConfig) {
			c.UserIssuer = ""
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			incomplete := cfg
			mutate(&incomplete)
			require.False(t, incomplete.complete())
			auth, err := newWhagentAuth(context.Background(), incomplete, nil)
			require.NoError(t, err)
			assert.Nil(t, auth, "incomplete config must leave every claim refused")
		})
	}
}

func TestWhagentAuth_NewWhagentAuthVerifiesAgainstConfiguredJWKS(t *testing.T) {
	key := newWhagentTestKey(t)
	jwks, err := key.signer.JWKS()
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/jwks.json" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	t.Cleanup(server.Close)

	auth, err := newWhagentAuth(context.Background(), whagentAuthConfig{
		JWKSURL:    server.URL + "/.well-known/jwks.json",
		Issuer:     whagentTestIssuer,
		Audience:   whagentTestAudience,
		UserIssuer: whagentTestUserIssuer,
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, auth)

	token := key.mint(t, whagent.MintRequest{})
	ctx, err := auth.verifyClaimContext(context.Background(), token, claimMethodPrefix+"ListBoards")
	require.NoError(t, err)
	claim, ok := claimCallerFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, "query-user-1", claim.Subject)
	assert.Equal(t, whagentTestUserIssuer, claim.SubjectIssuer)
}

func TestWhagentClaim_ValidClaimMapsSubjectAndIgnoresActor(t *testing.T) {
	key := newWhagentTestKey(t)
	auth := newWhagentTestAuth(t, key, whagentTestIssuer)
	token := key.mint(t, whagent.MintRequest{
		Actor: whagent.Actor{Subject: "admin-actor", AgentID: "some-agent-v9"},
	})
	interceptor := selectiveUnaryInterceptorWithClaims(oidcMustNotRun(t), nil, auth, grpcauth.AuthModeOIDC)

	var gotClaim *whagent.Claim
	var gotClaims *grpcauth.Claims
	var claimOK, claimsOK bool
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		gotClaim, claimOK = claimCallerFromContext(ctx)
		gotClaims, claimsOK = grpcauth.ClaimsFromContext(ctx)
		return "ok", nil
	}
	_, err := interceptor(whagentBearerCtx(token), nil,
		&grpc.UnaryServerInfo{FullMethod: claimMethodPrefix + "ListBoards"}, handler)
	require.NoError(t, err)
	require.True(t, claimOK, "handler must see the verified claim")
	require.True(t, claimsOK, "handler must see LeafLab claims for the on-behalf-of subject")

	assert.Equal(t, "query-user-1", gotClaim.Subject)
	assert.Equal(t, "admin-actor", gotClaim.Actor.Subject)
	assert.Equal(t, whagentTestIssuer, gotClaim.Issuer)
	assert.Equal(t, whagentTestUserIssuer, gotClaims.Issuer)
	assert.Equal(t, "query-user-1", gotClaims.Subject)
	assert.Empty(t, gotClaims.Roles, "the acting agent or claim must not inject roles")
	assert.Empty(t, gotClaims.ClientID)
}

func TestWhagentAuth_UnsetConfigRefusesClaimBearer(t *testing.T) {
	oidcServer, _ := newFakeOIDCServer(t)
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: oidcServer.URL,
		ClientID:  "leaflab-api",
	})
	require.NoError(t, err)

	key := newWhagentTestKey(t)
	token := key.mint(t, whagent.MintRequest{})
	interceptor := selectiveUnaryInterceptorWithClaims(unaryAuth, nil, nil, grpcauth.AuthModeOIDC)
	handler, reached := reachedHandler()
	_, err = interceptor(whagentBearerCtx(token), nil,
		&grpc.UnaryServerInfo{FullMethod: claimMethodPrefix + "ListBoards"}, handler)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
	assert.False(t, *reached, "unset whagent config must not accept a claim")
}

func TestWhagentClaim_RefusalsAndVerificationFailuresLogAndTraceCause(t *testing.T) {
	capture := secretscheck.Install(t)
	key := newWhagentTestKey(t)
	otherKey := newWhagentTestKey(t)
	auth := newWhagentTestAuth(t, key, whagentTestIssuer)
	validToken := key.mint(t, whagent.MintRequest{})
	wrongAudienceToken := key.mint(t, whagent.MintRequest{Audience: "https://somewhere-else.test"})
	mismatchIssuerToken := key.mint(t, whagent.MintRequest{SubjectIssuer: "https://other-idp.test/realms/x"})

	expiredClaims := whagentRawClaims()
	expiredClaims["exp"] = time.Now().Add(-time.Minute).Unix()
	expiredToken := signWhagentRawClaims(t, key.priv, expiredClaims)

	missingClaims := whagentRawClaims()
	delete(missingClaims, "act")
	missingToken := signWhagentRawClaims(t, key.priv, missingClaims)

	invalidSignatureToken := signWhagentRawClaims(t, otherKey.priv, whagentRawClaims())

	failingJWKS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "jwks unavailable", http.StatusInternalServerError)
	}))
	t.Cleanup(failingJWKS.Close)
	unreachableAuth, err := newWhagentAuth(context.Background(), whagentAuthConfig{
		JWKSURL:    failingJWKS.URL,
		Issuer:     whagentTestIssuer,
		Audience:   whagentTestAudience,
		UserIssuer: whagentTestUserIssuer,
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, unreachableAuth)

	unknownIssuerAuth := newWhagentTestAuth(t, key, "https://some-other-whagent.test")

	cases := []struct {
		name      string
		auth      *whagentAuth
		token     string
		method    string
		wantCode  codes.Code
		wantCause string
		wantMsg   string
	}{
		{
			name:      "denied action",
			auth:      auth,
			token:     validToken,
			method:    claimMethodPrefix + "CreateEnrolmentCode",
			wantCode:  codes.PermissionDenied,
			wantCause: "claim_denied_action",
			wantMsg:   "use LeafLab's pages",
		},
		{
			name:      "write refused",
			auth:      auth,
			token:     validToken,
			method:    claimMethodPrefix + "RenameBoard",
			wantCode:  codes.PermissionDenied,
			wantCause: "claim_write_refused",
			wantMsg:   "use LeafLab's pages",
		},
		{
			name:      "read not allowed",
			auth:      auth,
			token:     validToken,
			method:    claimMethodPrefix + "ListUsers",
			wantCode:  codes.PermissionDenied,
			wantCause: "claim_read_not_allowed",
			wantMsg:   "use LeafLab's pages",
		},
		{
			name:      "invalid signature",
			auth:      auth,
			token:     invalidSignatureToken,
			method:    claimMethodPrefix + "ListBoards",
			wantCode:  codes.Unauthenticated,
			wantCause: "claim_invalid_signature_or_jwks_unreachable",
		},
		{
			name:      "unreachable jwks",
			auth:      unreachableAuth,
			token:     validToken,
			method:    claimMethodPrefix + "ListBoards",
			wantCode:  codes.Unauthenticated,
			wantCause: "claim_invalid_signature_or_jwks_unreachable",
		},
		{
			name:      "wrong audience",
			auth:      auth,
			token:     wrongAudienceToken,
			method:    claimMethodPrefix + "ListBoards",
			wantCode:  codes.Unauthenticated,
			wantCause: "claim_wrong_audience",
		},
		{
			name:      "expired",
			auth:      auth,
			token:     expiredToken,
			method:    claimMethodPrefix + "ListBoards",
			wantCode:  codes.Unauthenticated,
			wantCause: "claim_expired",
		},
		{
			name:      "missing field",
			auth:      auth,
			token:     missingToken,
			method:    claimMethodPrefix + "ListBoards",
			wantCode:  codes.Unauthenticated,
			wantCause: "claim_missing_field",
		},
		{
			name:      "subject issuer mismatch",
			auth:      auth,
			token:     mismatchIssuerToken,
			method:    claimMethodPrefix + "ListBoards",
			wantCode:  codes.Unauthenticated,
			wantCause: "claim_subject_issuer_mismatch",
		},
		{
			name:      "unknown issuer",
			auth:      unknownIssuerAuth,
			token:     validToken,
			method:    claimMethodPrefix + "ListBoards",
			wantCode:  codes.Unauthenticated,
			wantCause: "claim_unknown_issuer",
		},
	}

	var tokens []string
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			interceptor := selectiveUnaryInterceptorWithClaims(oidcMustNotRun(t), nil, tc.auth, grpcauth.AuthModeOIDC)
			handler, reached := reachedHandler()
			logsBefore, tracesBefore := capture.Logs(), capture.Traces()
			_, err := interceptor(whagentBearerCtx(tc.token), "PLANTED-REQUEST-ARG",
				&grpc.UnaryServerInfo{FullMethod: tc.method}, handler)
			assert.Equal(t, tc.wantCode, status.Code(err))
			assert.False(t, *reached, "refused claim must not reach the handler")
			if tc.wantMsg != "" {
				assert.Contains(t, status.Convert(err).Message(), tc.wantMsg)
			}
			assert.NotContains(t, err.Error(), tc.token, "error must not echo the token")
			tokens = append(tokens, tc.token)
			newLogs := strings.TrimPrefix(capture.Logs(), logsBefore)
			newTraces := strings.TrimPrefix(capture.Traces(), tracesBefore)
			assert.Contains(t, newLogs, tc.wantCause, "log must name the refusal cause")
			assert.Contains(t, newTraces, tc.wantCause, "trace must name the refusal cause")
		})
	}

	t.Run("stream refused", func(t *testing.T) {
		interceptor := selectiveStreamInterceptorWithClaims(streamAuthMustNotRun(t), nil, auth, grpcauth.AuthModeOIDC)
		reached := false
		logsBefore, tracesBefore := capture.Logs(), capture.Traces()
		err := interceptor(nil, &fakeServerStream{ctx: whagentBearerCtx(validToken)},
			&grpc.StreamServerInfo{FullMethod: claimMethodPrefix + "ListBoards"},
			func(srv interface{}, ss grpc.ServerStream) error {
				reached = true
				return nil
			})
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, reached)
		assert.Contains(t, strings.TrimPrefix(capture.Logs(), logsBefore), "claim_stream_refused")
		assert.Contains(t, strings.TrimPrefix(capture.Traces(), tracesBefore), "claim_stream_refused")
	})

	t.Run("not configured direct", func(t *testing.T) {
		var nilAuth *whagentAuth
		logsBefore, tracesBefore := capture.Logs(), capture.Traces()
		_, err := nilAuth.verifyClaimContext(context.Background(), validToken, claimMethodPrefix+"ListBoards")
		assert.Equal(t, codes.Unauthenticated, status.Code(err))
		assert.Contains(t, strings.TrimPrefix(capture.Logs(), logsBefore), "whagent_auth_not_configured")
		assert.Contains(t, strings.TrimPrefix(capture.Traces(), tracesBefore), "whagent_auth_not_configured")
	})

	require.Positive(t, capture.SpanCount(), "no refusal spans captured")
	logs, traces := capture.Logs(), capture.Traces()
	for _, secret := range append(tokens, "PLANTED-ACTOR-SECRET", "PLANTED-REQUEST-ARG") {
		assert.NotContains(t, logs, secret, "refusal logs must not contain tokens or claim secrets")
		assert.NotContains(t, traces, secret, "refusal traces must not contain tokens or claim secrets")
	}
}

func TestWhagentClaim_ClosedAllowlistCoversEveryServiceRPC(t *testing.T) {
	_ = secretscheck.Install(t)
	key := newWhagentTestKey(t)
	auth := newWhagentTestAuth(t, key, whagentTestIssuer)
	token := key.mint(t, whagent.MintRequest{})
	interceptor := selectiveUnaryInterceptorWithClaims(oidcMustNotRun(t), nil, auth, grpcauth.AuthModeOIDC)

	gs := grpc.NewServer()
	pb.RegisterLeafLabAPIServer(gs, &pb.UnimplementedLeafLabAPIServer{})
	defer gs.Stop()
	known := map[string]bool{}
	var methods []string
	for svc, info := range gs.GetServiceInfo() {
		for _, m := range info.Methods {
			full := "/" + svc + "/" + m.Name
			known[full] = true
			methods = append(methods, full)
		}
	}
	sort.Strings(methods)
	require.NotEmpty(t, methods)

	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			handler, reached := reachedHandler()
			_, err := interceptor(whagentBearerCtx(token), nil,
				&grpc.UnaryServerInfo{FullMethod: method}, handler)
			if claimReadMethods[method] {
				require.NoError(t, err)
				assert.True(t, *reached, "allowed read RPC should reach the handler")
				assert.Equal(t, accessRead, methodAccess[method], "claim read allowlist may only contain read RPCs")
				_, cause, refused := claimMethodRefusal(method)
				assert.False(t, refused, "allowed read method was refused: %s", cause)
				return
			}
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "every method outside the read allowlist must be refused")
			assert.False(t, *reached, "refused method must not reach the handler")
			assert.Contains(t, status.Convert(err).Message(), "LeafLab's pages",
				"every refusal must tell the caller to use LeafLab's pages")
		})
	}

	for method := range claimReadMethods {
		assert.True(t, known[method], "claimReadMethods contains %s, which is not an RPC of the LeafLabAPI service", method)
	}
	for method := range claimDeniedMethods {
		assert.True(t, known[method], "claimDeniedMethods contains %s, which is not an RPC of the LeafLabAPI service", method)
	}
	for method, kind := range methodAccess {
		if kind == accessWrite {
			assert.False(t, claimReadMethods[method], "write RPC %s must never be in the claim read allowlist", method)
		}
	}
}

func TestWhagentClaim_DeniedActionsRefusedIndependentlyOfReadWriteRule(t *testing.T) {
	_ = secretscheck.Install(t)
	key := newWhagentTestKey(t)
	auth := newWhagentTestAuth(t, key, whagentTestIssuer)
	token := key.mint(t, whagent.MintRequest{})
	interceptor := selectiveUnaryInterceptorWithClaims(oidcMustNotRun(t), nil, auth, grpcauth.AuthModeOIDC)

	denied := map[string]string{}
	for method, action := range apitoken.CredentialDenied {
		denied[method] = action
	}
	for method, action := range claimDeniedMethods {
		denied[method] = action
	}

	for method, action := range denied {
		t.Run(method, func(t *testing.T) {
			assert.False(t, claimReadMethods[method], "denied action must not be in the claim read allowlist")
			prev, had := methodAccess[method]
			methodAccess[method] = accessRead
			defer func() {
				if had {
					methodAccess[method] = prev
				} else {
					delete(methodAccess, method)
				}
			}()

			handler, reached := reachedHandler()
			_, err := interceptor(whagentBearerCtx(token), nil,
				&grpc.UnaryServerInfo{FullMethod: method}, handler)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.False(t, *reached)
			msg := status.Convert(err).Message()
			assert.Contains(t, msg, action, "refusal must name the denied action")
			assert.Contains(t, msg, "LeafLab's pages")
			_, cause, refused := claimMethodRefusal(method)
			assert.True(t, refused)
			assert.Equal(t, "claim_denied_action", cause)
		})
	}
}

func TestWhagentClaim_AllowedResponsesHaveNoSecretFields(t *testing.T) {
	services := pb.File_leaflab_api_proto_api_proto.Services()
	var svc protoreflect.ServiceDescriptor
	for i := 0; i < services.Len(); i++ {
		if string(services.Get(i).FullName()) == "leaflab.api.v1.LeafLabAPI" {
			svc = services.Get(i)
			break
		}
	}
	require.NotNil(t, svc)

	forbiddenParts := map[string]bool{
		"password": true, "secret": true, "credential": true, "token": true,
		"code": true, "pin": true, "psk": true, "wifi": true, "sticker": true,
	}
	seen := map[protoreflect.FullName]bool{}
	var checkMessage func(protoreflect.MessageDescriptor)
	checkMessage = func(msg protoreflect.MessageDescriptor) {
		if msg == nil || seen[msg.FullName()] {
			return
		}
		seen[msg.FullName()] = true
		fields := msg.Fields()
		for i := 0; i < fields.Len(); i++ {
			field := fields.Get(i)
			name := string(field.Name())
			if name != "next_page_token" {
				for _, part := range strings.Split(strings.ToLower(name), "_") {
					assert.False(t, forbiddenParts[part],
						"%s.%s field %q must not carry device passwords, credentials or codes",
						msg.FullName(), name, name)
				}
			}
			if field.Message() != nil {
				checkMessage(field.Message())
			}
		}
	}

	for method := range claimReadMethods {
		name := strings.TrimPrefix(method, claimMethodPrefix)
		md := svc.Methods().ByName(protoreflect.Name(name))
		require.NotNil(t, md, "claimReadMethods lists %s, which is not a LeafLabAPI method", name)
		checkMessage(md.Output())
	}
}

// whagentTwoOwnerRepo layers the handler-specific two-owner fixtures onto the
// query fake, which already carries distinct owners for boards 10 and 20.
type whagentTwoOwnerRepo struct {
	*queryFakeRepo
	sensorRows           []SensorSummaryRow
	sensorChanges        map[int64]sensorchange.Record
	sensorChangesByBoard map[int64][]sensorchange.Record
	wiringBySensor       map[int64][]sensorchange.WiringPeriod
	sensorHistoryByBoard map[int64]map[int64]SensorHistory
	setupProposals       map[int64]setupProposal
}

func (r *whagentTwoOwnerRepo) CreateSetupChangeProposal(_ context.Context, p setupProposal) (int64, error) {
	if r.setupProposals == nil {
		r.setupProposals = map[int64]setupProposal{}
	}
	id := int64(len(r.setupProposals) + 1)
	p.ProposalID = id
	r.setupProposals[id] = p
	return id, nil
}

func (r *whagentTwoOwnerRepo) GetSetupChangeProposal(_ context.Context, id int64) (setupProposal, bool, error) {
	p, ok := r.setupProposals[id]
	return p, ok, nil
}

func (r *whagentTwoOwnerRepo) ListSetupChangeProposals(_ context.Context, userID, boardID int64) ([]setupProposal, error) {
	var out []setupProposal
	for id := int64(1); id <= int64(len(r.setupProposals)); id++ {
		p, ok := r.setupProposals[id]
		if !ok || p.UserID != userID || (boardID != 0 && p.BoardID != boardID) {
			continue
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b setupProposal) int {
		if a.CreatedAt.Before(b.CreatedAt) {
			return 1
		}
		if a.CreatedAt.After(b.CreatedAt) {
			return -1
		}
		return int(b.ProposalID - a.ProposalID)
	})
	return out, nil
}

func (r *whagentTwoOwnerRepo) TransitionSetupChangeProposal(_ context.Context, id int64, to pb.SetupChangeProposalState, result string, changeID *int64) (bool, error) {
	p, ok := r.setupProposals[id]
	if !ok || p.State != pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING {
		return false, nil
	}
	p.State = to
	p.Result = result
	p.ResultingChangeID = changeID
	now := time.Now()
	p.DecidedAt = &now
	if to == pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED {
		p.AppliedAt = &now
	}
	r.setupProposals[id] = p
	return true, nil
}

func (r *whagentTwoOwnerRepo) ListSensors(_ context.Context, filter SensorFilter) ([]SensorSummaryRow, error) {
	out := make([]SensorSummaryRow, 0, len(r.sensorRows))
	for _, s := range r.sensorRows {
		if filter.BoardID != nil && s.BoardID != *filter.BoardID {
			continue
		}
		if filter.SensorType != nil && s.SensorType != *filter.SensorType {
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

func (r *whagentTwoOwnerRepo) GetSensorChange(_ context.Context, id int64) (sensorchange.Record, bool, error) {
	rec, ok := r.sensorChanges[id]
	return rec, ok, nil
}

func (r *whagentTwoOwnerRepo) ListSensorChanges(_ context.Context, boardID int64) ([]sensorchange.Record, error) {
	return r.sensorChangesByBoard[boardID], nil
}

func (r *whagentTwoOwnerRepo) ListSensorWiringHistory(_ context.Context, sensorID int64) ([]sensorchange.WiringPeriod, error) {
	return r.wiringBySensor[sensorID], nil
}

func (r *whagentTwoOwnerRepo) ListBoardSensorHistory(_ context.Context, boardID int64) (map[int64]SensorHistory, error) {
	return r.sensorHistoryByBoard[boardID], nil
}

func (r *whagentTwoOwnerRepo) ListSharesWithRecipient(_ context.Context, recipientUserID int64) ([]SharedWithMeRow, error) {
	out := make([]SharedWithMeRow, 0, len(r.friendBoards[recipientUserID]))
	for boardID, b := range r.friendBoards[recipientUserID] {
		out = append(out, SharedWithMeRow{
			BoardShareID: boardID, BoardID: boardID,
			OwnerDisplayName: b.OwnerDisplayName, ViewOnly: true,
		})
	}
	return out, nil
}

func (r *whagentTwoOwnerRepo) ListSharesByOwner(_ context.Context, _ int64) ([]SharedByMeRow, error) {
	return nil, nil
}

func (r *whagentTwoOwnerRepo) FindShareRecipientByEmail(_ context.Context, _ string) (shareRecipient, error) {
	return shareRecipient{}, nil
}

func (r *whagentTwoOwnerRepo) CreateBoardShare(_ context.Context, _, _, _ int64) (BoardShare, error) {
	return BoardShare{}, ErrBoardShareAlreadyOpen
}

func (r *whagentTwoOwnerRepo) EndBoardShare(_ context.Context, _, _ int64) error {
	return ErrBoardShareNotFound
}

func (r *whagentTwoOwnerRepo) BoardShareBoardID(_ context.Context, _ int64) (int64, error) {
	return 0, pgx.ErrNoRows
}

func newWhagentTwoOwnerRepo(t *testing.T) (*whagentTwoOwnerRepo, time.Time, time.Time) {
	t.Helper()
	q, from, to := queryOwnerFixture(t)
	repo := &whagentTwoOwnerRepo{queryFakeRepo: q}
	base := q.fakeRepository
	base.admins[1] = true // owner A is an admin; a claim caller still gets no admin power.

	ownerA := &OwnerRow{LeafLabUserID: 1, DisplayName: "Owner A"}
	ownerB := &OwnerRow{LeafLabUserID: 2, DisplayName: "Owner B"}
	base.owners[10], base.owners[20] = 1, 2
	base.devices["device-a"], base.devices["device-b"] = 10, 20
	base.boardsWithState = []BoardWithReadingRow{
		{BoardID: 10, DeviceID: "device-a", BoardName: strPtr("A Board"), Owner: ownerA},
		{BoardID: 20, DeviceID: "device-b", BoardName: strPtr("B Board"), Owner: ownerB},
	}
	base.boardIdentity[10] = BoardIdentity{DeviceID: "device-a", BoardName: strPtr("A Board"), Owner: ownerA}
	base.boardIdentity[20] = BoardIdentity{DeviceID: "device-b", BoardName: strPtr("B Board"), Owner: ownerB}
	base.sensorDetails[10] = []SensorDetailRow{{
		SensorID: 1, SensorName: "mine-temp", SensorTypeName: "temperature", Unit: "C",
		RegionID: ptrInt64(100), RegionName: "Mine",
	}}
	base.sensorDetails[20] = []SensorDetailRow{{
		SensorID: 2, SensorName: "theirs-hum", SensorTypeName: "humidity", Unit: "pct",
		RegionID: ptrInt64(200), RegionName: "Theirs",
	}}
	base.sensorBoards[1], base.sensorBoards[2] = 10, 20
	base.sensorHistory[1] = &SensorReadingHistory{Points: []ReadingPoint{{RecordedAt: from.Add(time.Minute), Value: 1}}}
	base.sensorHistory[2] = &SensorReadingHistory{Points: []ReadingPoint{{RecordedAt: from.Add(time.Minute), Value: 2}}}
	now := time.Now()
	base.firmwareReports[10] = FirmwareStatusRow{ReportedAt: now}
	base.firmwareReports[20] = FirmwareStatusRow{ReportedAt: now}
	q.userTimeZones[1] = "America/New_York"
	q.userTimeZones[2] = "Europe/London"

	repo.sensorRows = []SensorSummaryRow{
		{SensorID: 1, SensorName: "mine-temp", BoardID: 10, BoardName: "A Board", SensorType: "temperature", Unit: "C", RegionID: ptrInt64(100)},
		{SensorID: 2, SensorName: "theirs-hum", BoardID: 20, BoardName: "B Board", SensorType: "humidity", Unit: "pct", RegionID: ptrInt64(200)},
	}
	submitted := now.Add(-time.Minute)
	repo.sensorChanges = map[int64]sensorchange.Record{
		1: {ChangeID: 1, Submission: sensorchange.Submission{BoardID: 10, Kind: sensorchange.KindAdd}, SubmittedAt: submitted},
		2: {ChangeID: 2, Submission: sensorchange.Submission{BoardID: 20, Kind: sensorchange.KindAdd}, SubmittedAt: submitted},
	}
	repo.sensorChangesByBoard = map[int64][]sensorchange.Record{
		10: {repo.sensorChanges[1]},
		20: {repo.sensorChanges[2]},
	}
	repo.wiringBySensor = map[int64][]sensorchange.WiringPeriod{
		1: {{ValidFrom: from}},
		2: {{ValidFrom: from}},
	}
	repo.sensorHistoryByBoard = map[int64]map[int64]SensorHistory{
		10: {1: {RegisteredAt: from}},
		20: {2: {RegisteredAt: from}},
	}
	renameA, err := protojson.Marshal(&pb.RenameBoardRequest{BoardId: 10, Name: "A Board"})
	require.NoError(t, err)
	renameB, err := protojson.Marshal(&pb.RenameBoardRequest{BoardId: 20, Name: "B Board"})
	require.NoError(t, err)
	repo.setupProposals = map[int64]setupProposal{
		1: {ProposalID: 1, UserID: 1, BoardID: 10, Kind: pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD, ChangePayload: renameA, State: pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING, CreatedAt: now},
		2: {ProposalID: 2, UserID: 2, BoardID: 20, Kind: pb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD, ChangePayload: renameB, State: pb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING, CreatedAt: now},
	}
	return repo, from, to
}

func whagentClaimCtx(subject string) context.Context {
	ctx := grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{
		Issuer:  whagentTestUserIssuer,
		Subject: subject,
	})
	return withClaimCaller(ctx, &whagent.Claim{})
}

func whagentTwoOwnerReadCalls(srv *LeafLabAPIServer, from, to time.Time) map[string]func(context.Context) (interface{}, error) {
	return map[string]func(context.Context) (interface{}, error){
		"ListBoards": func(ctx context.Context) (interface{}, error) {
			return srv.ListBoards(ctx, &pb.ListBoardsRequest{})
		},
		"ListBoardsWithState": func(ctx context.Context) (interface{}, error) {
			return srv.ListBoardsWithState(ctx, &pb.ListBoardsWithStateRequest{})
		},
		"GetBoardDetail": func(ctx context.Context) (interface{}, error) {
			return srv.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: 10})
		},
		"GetSensorReadingHistory": func(ctx context.Context) (interface{}, error) {
			return srv.GetSensorReadingHistory(ctx, &pb.GetSensorReadingHistoryRequest{
				SensorId: 1, From: timestamppb.New(from), To: timestamppb.New(to),
			})
		},
		"GetBoardFirmwareStatus": func(ctx context.Context) (interface{}, error) {
			return srv.GetBoardFirmwareStatus(ctx, &pb.GetBoardFirmwareStatusRequest{BoardId: 10})
		},
		"GetRegionTree": func(ctx context.Context) (interface{}, error) {
			return srv.GetRegionTree(ctx, &pb.GetRegionTreeRequest{RootRegionId: 0})
		},
		"QueryReadings": func(ctx context.Context) (interface{}, error) {
			return srv.QueryReadings(ctx, queryOwnerReq(&pb.ReadingFilter{SensorIds: []int64{1}}, from, to))
		},
		"GetUserSettings": func(ctx context.Context) (interface{}, error) {
			return srv.GetUserSettings(ctx, &pb.GetUserSettingsRequest{})
		},
		"ListSensorTypes": func(ctx context.Context) (interface{}, error) {
			return srv.ListSensorTypes(ctx, &pb.ListSensorTypesRequest{})
		},
		"ListSensors": func(ctx context.Context) (interface{}, error) {
			return srv.ListSensors(ctx, &pb.ListSensorsRequest{})
		},
		"GetSensorChange": func(ctx context.Context) (interface{}, error) {
			return srv.GetSensorChange(ctx, &pb.GetSensorChangeRequest{ChangeId: 1})
		},
		"ListSensorChanges": func(ctx context.Context) (interface{}, error) {
			return srv.ListSensorChanges(ctx, &pb.ListSensorChangesRequest{BoardId: 10})
		},
		"ListChipTypes": func(ctx context.Context) (interface{}, error) {
			return srv.ListChipTypes(ctx, &pb.ListChipTypesRequest{})
		},
		"GetSensorWiringHistory": func(ctx context.Context) (interface{}, error) {
			return srv.GetSensorWiringHistory(ctx, &pb.GetSensorWiringHistoryRequest{SensorId: 1})
		},
		"GetBoardSensorTimeline": func(ctx context.Context) (interface{}, error) {
			return srv.GetBoardSensorTimeline(ctx, &pb.GetBoardSensorTimelineRequest{BoardId: 10})
		},
		"GetSetupChangeProposal": func(ctx context.Context) (interface{}, error) {
			return srv.GetSetupChangeProposal(ctx, &pb.GetSetupChangeProposalRequest{ProposalId: 1})
		},
		"ListSetupChangeProposals": func(ctx context.Context) (interface{}, error) {
			return srv.ListSetupChangeProposals(ctx, &pb.ListSetupChangeProposalsRequest{})
		},
		"ListShares": func(ctx context.Context) (interface{}, error) {
			return srv.ListShares(ctx, &pb.ListSharesRequest{})
		},
	}
}

func TestWhagentClaim_TwoOwnerReadAllowlist(t *testing.T) {
	repo, from, to := newWhagentTwoOwnerRepo(t)
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	calls := whagentTwoOwnerReadCalls(srv, from, to)
	require.Equal(t, len(claimReadMethods), len(calls), "every allowed read RPC needs a two-owner case")
	for method := range claimReadMethods {
		assert.Contains(t, calls, strings.TrimPrefix(method, claimMethodPrefix), "allowed read RPC has no two-owner case")
	}
	for method := range calls {
		assert.True(t, claimReadMethods[claimMethodPrefix+method], "two-owner case for a method outside the allowlist")
	}

	unlinkedCtx := whagentClaimCtx("unlinked-claim-sub")
	ownerACtx := whagentClaimCtx("query-user-1")

	for method, call := range calls {
		t.Run(method, func(t *testing.T) {
			resp, err := call(ownerACtx)
			require.NoError(t, err, "owner A's allowed read should succeed")

			msg, ok := resp.(proto.Message)
			require.True(t, ok, "handler response should be a proto message")
			raw, err := (protojson.MarshalOptions{}).Marshal(msg)
			require.NoError(t, err)
			for _, foreign := range []string{"device-b", "B Board", "theirs-hum", "Theirs", "Europe/London", "query-user-2"} {
				assert.NotContains(t, string(raw), foreign, "owner A's response must not contain owner B data")
			}

			switch method {
			case "ListBoards":
				out := resp.(*pb.ListBoardsResponse)
				require.Len(t, out.Boards, 1)
				assert.EqualValues(t, 10, out.Boards[0].BoardId)
			case "ListBoardsWithState":
				out := resp.(*pb.ListBoardsWithStateResponse)
				require.Len(t, out.Boards, 1)
				assert.EqualValues(t, 10, out.Boards[0].BoardId)
				assert.True(t, out.Boards[0].OwnedByCaller)
				assert.False(t, out.CallerIsAdmin, "an admin user's claim caller still reports caller_is_admin false")
			case "GetBoardDetail":
				out := resp.(*pb.GetBoardDetailResponse)
				assert.EqualValues(t, 10, out.BoardId)
				require.Len(t, out.Sensors, 1)
				assert.EqualValues(t, 1, out.Sensors[0].SensorId)
			case "GetSensorReadingHistory":
				out := resp.(*pb.GetSensorReadingHistoryResponse)
				require.Len(t, out.Points, 1)
				assert.EqualValues(t, 1, out.Points[0].Value)
			case "GetBoardFirmwareStatus":
				out := resp.(*pb.GetBoardFirmwareStatusResponse)
				assert.True(t, out.Reported)
			case "GetRegionTree":
				out := resp.(*pb.GetRegionTreeResponse)
				require.Len(t, out.Regions, 1)
				assert.EqualValues(t, 100, out.Regions[0].RegionId)
				assert.Equal(t, "Mine", out.Regions[0].Name)
			case "QueryReadings":
				out := resp.(*pb.QueryReadingsResponse)
				assert.Equal(t, []int64{1}, seriesSensorIDs(out))
			case "GetUserSettings":
				out := resp.(*pb.GetUserSettingsResponse)
				assert.Equal(t, "America/New_York", out.TimeZone)
			case "ListSensorTypes":
				out := resp.(*pb.ListSensorTypesResponse)
				assert.Equal(t, []string{"temperature"}, out.SensorTypes)
			case "ListSensors":
				out := resp.(*pb.ListSensorsResponse)
				require.Len(t, out.Sensors, 1)
				assert.EqualValues(t, 1, out.Sensors[0].SensorId)
			case "GetSensorChange":
				out := resp.(*pb.GetSensorChangeResponse)
				require.NotNil(t, out.Change)
				assert.EqualValues(t, 1, out.Change.ChangeId)
				assert.EqualValues(t, 10, out.Change.BoardId)
			case "ListSensorChanges":
				out := resp.(*pb.ListSensorChangesResponse)
				require.Len(t, out.Changes, 1)
				assert.EqualValues(t, 1, out.Changes[0].ChangeId)
			case "ListChipTypes":
				out := resp.(*pb.ListChipTypesResponse)
				assert.NotEmpty(t, out.ChipTypes)
			case "GetSensorWiringHistory":
				out := resp.(*pb.GetSensorWiringHistoryResponse)
				assert.NotEmpty(t, out.Periods)
			case "GetBoardSensorTimeline":
				out := resp.(*pb.GetBoardSensorTimelineResponse)
				assert.Equal(t, "device-a", out.DeviceId)
				require.Len(t, out.Sensors, 1)
				assert.EqualValues(t, 1, out.Sensors[0].SensorId)
			case "GetSetupChangeProposal":
				out := resp.(*pb.GetSetupChangeProposalResponse)
				require.NotNil(t, out.Proposal)
				assert.EqualValues(t, 1, out.Proposal.ProposalId)
				assert.EqualValues(t, 10, out.Proposal.BoardId)
			case "ListSetupChangeProposals":
				out := resp.(*pb.ListSetupChangeProposalsResponse)
				require.Len(t, out.Proposals, 1)
				assert.EqualValues(t, 1, out.Proposals[0].ProposalId)
			case "ListShares":
				out := resp.(*pb.ListSharesResponse)
				assert.Empty(t, out.SharedWithMe, "no share is granted to owner A in this fixture")
				assert.Empty(t, out.SharedByMe, "owner A has granted no share in this fixture")
			}

			unlinkedResp, err := call(unlinkedCtx)
			require.Error(t, err, "a claim with no leaflab_user row gets an explicit error, not an empty result")
			assert.Nil(t, unlinkedResp)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Contains(t, err.Error(), "no leaflab_user found")
		})
	}

	foreignCalls := map[string]func(context.Context) (interface{}, error){
		"GetBoardDetail": func(ctx context.Context) (interface{}, error) {
			return srv.GetBoardDetail(ctx, &pb.GetBoardDetailRequest{BoardId: 20})
		},
		"GetSensorReadingHistory": func(ctx context.Context) (interface{}, error) {
			return srv.GetSensorReadingHistory(ctx, &pb.GetSensorReadingHistoryRequest{
				SensorId: 2, From: timestamppb.New(from), To: timestamppb.New(to),
			})
		},
		"GetBoardFirmwareStatus": func(ctx context.Context) (interface{}, error) {
			return srv.GetBoardFirmwareStatus(ctx, &pb.GetBoardFirmwareStatusRequest{BoardId: 20})
		},
		"GetRegionTree": func(ctx context.Context) (interface{}, error) {
			return srv.GetRegionTree(ctx, &pb.GetRegionTreeRequest{RootRegionId: 200})
		},
		"QueryReadings": func(ctx context.Context) (interface{}, error) {
			return srv.QueryReadings(ctx, queryOwnerReq(&pb.ReadingFilter{SensorIds: []int64{2}}, from, to))
		},
		"ListSensors": func(ctx context.Context) (interface{}, error) {
			boardID := int64(20)
			return srv.ListSensors(ctx, &pb.ListSensorsRequest{BoardId: &boardID})
		},
		"GetSensorChange": func(ctx context.Context) (interface{}, error) {
			return srv.GetSensorChange(ctx, &pb.GetSensorChangeRequest{ChangeId: 2})
		},
		"ListSensorChanges": func(ctx context.Context) (interface{}, error) {
			return srv.ListSensorChanges(ctx, &pb.ListSensorChangesRequest{BoardId: 20})
		},
		"GetSensorWiringHistory": func(ctx context.Context) (interface{}, error) {
			return srv.GetSensorWiringHistory(ctx, &pb.GetSensorWiringHistoryRequest{SensorId: 2})
		},
		"GetBoardSensorTimeline": func(ctx context.Context) (interface{}, error) {
			return srv.GetBoardSensorTimeline(ctx, &pb.GetBoardSensorTimelineRequest{BoardId: 20})
		},
		"GetSetupChangeProposal": func(ctx context.Context) (interface{}, error) {
			return srv.GetSetupChangeProposal(ctx, &pb.GetSetupChangeProposalRequest{ProposalId: 2})
		},
	}
	for method, call := range foreignCalls {
		t.Run(method+"/foreign owner", func(t *testing.T) {
			resp, err := call(ownerACtx)
			require.Error(t, err)
			assert.Nil(t, resp)
			assert.Equal(t, codes.NotFound, status.Code(err), "a board or sensor owner A cannot see must be NotFound")
		})
	}
}

func TestWhagentClaim_AdminUserStillHasNoAdminPower(t *testing.T) {
	repo, _, _ := newWhagentTwoOwnerRepo(t)
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	ctx := whagentClaimCtx("query-user-1")

	_, err := srv.requireAdmin(ctx)
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, err.Error(), "no admin access")

	_, err = srv.ListOwnedBoards(ctx, &pb.ListOwnedBoardsRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

// A whagent claim caller acting as the board's owner can read its running
// build and latest update result through leaflab-api; another owner (and an
// admin claim caller acting as owner A) gets NotFound.
func TestWhagentClaim_BoardOwnerReadsRunningBuildAndLatestUpdateResult(t *testing.T) {
	repo, _, _ := newWhagentTwoOwnerRepo(t)
	build := int64(1234)
	result := "rolled_back"
	reason := "image too big"
	repo.firmwareReports[10] = FirmwareStatusRow{
		ReportedAt:       time.Now(),
		RunningBuild:     &build,
		LastUpdateResult: &result,
		LastUpdateReason: &reason,
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	key := newWhagentTestKey(t)
	auth := newWhagentTestAuth(t, key, whagentTestIssuer)
	token := key.mint(t, whagent.MintRequest{})
	interceptor := selectiveUnaryInterceptorWithClaims(oidcMustNotRun(t), nil, auth, grpcauth.AuthModeOIDC)
	resp, err := interceptor(whagentBearerCtx(token), &pb.GetBoardFirmwareStatusRequest{BoardId: 10},
		&grpc.UnaryServerInfo{FullMethod: claimMethodPrefix + "GetBoardFirmwareStatus"},
		func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.GetBoardFirmwareStatus(ctx, req.(*pb.GetBoardFirmwareStatusRequest))
		})
	require.NoError(t, err)
	statusResp := resp.(*pb.GetBoardFirmwareStatusResponse)
	assert.True(t, statusResp.Reported)
	assert.EqualValues(t, 1234, statusResp.RunningBuild)
	assert.Equal(t, "rolled_back", statusResp.LastUpdateResult)
	assert.Equal(t, "image too big", statusResp.LastUpdateReason)

	ownerACtx := whagentClaimCtx("query-user-1")

	_, err = srv.GetBoardFirmwareStatus(ownerACtx, &pb.GetBoardFirmwareStatusRequest{BoardId: 20})
	assert.Equal(t, codes.NotFound, status.Code(err), "owner A, even as an admin, cannot see owner B's board")

	ownerBCtx := whagentClaimCtx("query-user-2")
	_, err = srv.GetBoardFirmwareStatus(ownerBCtx, &pb.GetBoardFirmwareStatusRequest{BoardId: 10})
	assert.Equal(t, codes.NotFound, status.Code(err), "owner B cannot see owner A's board")
}
