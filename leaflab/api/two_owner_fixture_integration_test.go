//go:build integration

// Two-owner fixture for the access-inventory tests: real Postgres, the real
// migrations, the real LeafLab API server, and the real gRPC interceptor chain
// built by newGRPCServer, reached over an in-memory connection.
//
//	bazel test //leaflab/api:api_integration_test --test_arg=-test.run=TestTwoOwner --test_output=all
package main

import (
	"context"
	"log/slog"
	"net"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const (
	// twoOwnerUIClient is the web UI client, allowed to write.
	twoOwnerUIClient = "two-owner-ui"
	// twoOwnerGrantClient is the agent/export grant client, never allowed to write.
	twoOwnerGrantClient = "two-owner-grant"

	twoOwnerSubHeader = "x-two-owner-sub"
	twoOwnerAZPHeader = "x-two-owner-azp"
)

// twoOwnerCaller is one way of calling the API: a signed-in sub through a
// client (sent as headers that the test auth stand-in turns into claims), or
// a bearer API token or agent credential, which takes precedence.
type twoOwnerCaller struct {
	sub    string
	azp    string
	bearer string
}

// twoOwnerFixture holds two owners, an admin, a sign-in with no user row, and
// a board handed from ownerA to ownerB after readings were recorded.
type twoOwnerFixture struct {
	ctx    context.Context
	pool   *pgxpool.Pool
	repo   *Repository
	server *LeafLabAPIServer
	tokens *apitoken.Store
	client pb.LeafLabAPIClient
	conn   *grpc.ClientConn
	// effects counts publishes and presigns made by the handlers.
	effects *credentialScopeEffects

	ownerAID, ownerBID, adminID int64

	ownerA, ownerB, admin, noRow twoOwnerCaller
	// grantA is ownerA signed in through the grant client (agent/export path).
	grantA twoOwnerCaller
	// tokenReadA and tokenChangeA are ownerA's tokens-page credentials.
	tokenReadA, tokenChangeA twoOwnerCaller
	// agentA is ownerA's agent credential.
	agentA twoOwnerCaller

	boardA, boardB, boardHanded    int64
	sensorA, sensorB, sensorHanded int64
	regionA, regionB               int64
}

// twoOwnerCases maps an API method name to a case that exercises it. Each
// name must be a key of apiAccessRules.
var twoOwnerCases = map[string]func(*testing.T, *twoOwnerFixture){}

// TestTwoOwner_API runs every registered case on its own fresh fixture, and fails
// when a declared API method has no case.
func TestTwoOwner_API(t *testing.T) {
	var uncovered []string
	for name := range apiAccessRules {
		if _, ok := twoOwnerCases[name]; !ok {
			uncovered = append(uncovered, name)
		}
	}
	sort.Strings(uncovered)
	for _, name := range uncovered {
		t.Errorf("API method %s has no two-owner case in twoOwnerCases", name)
	}

	names := make([]string, 0, len(twoOwnerCases))
	for name := range twoOwnerCases {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			if _, ok := apiAccessRules[name]; !ok {
				t.Fatalf("two-owner case %s has no entry in apiAccessRules", name)
			}
			twoOwnerCases[name](t, newTwoOwnerFixture(t))
		})
	}
}

// as returns a context that sends c's credentials with the next call.
func (f *twoOwnerFixture) as(c twoOwnerCaller) context.Context {
	md := metadata.MD{}
	if c.bearer != "" {
		md.Set("authorization", "Bearer "+c.bearer)
	} else {
		md.Set(twoOwnerSubHeader, c.sub)
		md.Set(twoOwnerAZPHeader, c.azp)
	}
	return metadata.NewOutgoingContext(f.ctx, md)
}

// newTwoOwnerFixture builds the fixture on a fresh database and serves it
// until t finishes.
func newTwoOwnerFixture(t *testing.T) *twoOwnerFixture {
	t.Helper()
	ctx := context.Background()
	repo, pool := newTestRepository(t)
	store, err := apitoken.NewStore(ctx, pool)
	require.NoError(t, err)
	effects := &credentialScopeEffects{}
	server := NewLeafLabAPIServer(repo, effects, slog.Default()).WithDevUploads(effects)

	f := &twoOwnerFixture{ctx: ctx, pool: pool, repo: repo, server: server, tokens: store, effects: effects}

	f.ownerAID = seedLeafLabUser(t, pool, "two-owner-a")
	f.ownerBID = seedLeafLabUser(t, pool, "two-owner-b")
	f.adminID = seedLeafLabUser(t, pool, "two-owner-admin")
	boardRegionGrantAdmin(t, pool, f.adminID)
	f.ownerA = twoOwnerCaller{sub: "two-owner-a", azp: twoOwnerUIClient}
	f.ownerB = twoOwnerCaller{sub: "two-owner-b", azp: twoOwnerUIClient}
	f.admin = twoOwnerCaller{sub: "two-owner-admin", azp: twoOwnerUIClient}
	f.noRow = twoOwnerCaller{sub: "two-owner-no-row", azp: twoOwnerUIClient}
	f.grantA = twoOwnerCaller{sub: "two-owner-a", azp: twoOwnerGrantClient}

	// Owned boards, sensors, readings and locations. history_full is left unset.
	typeID := seedSensorType(t, pool, "temperature")
	f.boardA = seedBoard(t, pool, "two-owner-a-board")
	openBoardOwnerHistory(t, pool, f.boardA, f.ownerAID)
	f.sensorA = seedSensor(t, pool, f.boardA, typeID, "a-probe")
	seedReading(t, pool, f.sensorA, time.Now().Add(-time.Hour), true)
	f.boardB = seedBoard(t, pool, "two-owner-b-board")
	openBoardOwnerHistory(t, pool, f.boardB, f.ownerBID)
	f.sensorB = seedSensor(t, pool, f.boardB, typeID, "b-probe")
	seedReading(t, pool, f.sensorB, time.Now().Add(-time.Hour), true)
	f.regionA, err = repo.CreateRegion(ctx, "two-owner-a-room", nil, f.ownerAID)
	require.NoError(t, err)
	f.regionB, err = repo.CreateRegion(ctx, "two-owner-b-room", nil, f.ownerBID)
	require.NoError(t, err)

	// A board handed from ownerA to ownerB: readings from ownerA's period are
	// older than B's ownership row.
	f.boardHanded = seedBoard(t, pool, "two-owner-handed-board")
	openBoardOwnerHistory(t, pool, f.boardHanded, f.ownerAID)
	f.sensorHanded = seedSensor(t, pool, f.boardHanded, typeID, "handed-probe")
	seedReading(t, pool, f.sensorHanded, time.Now().Add(-48*time.Hour), true)
	closeBoardOwnerHistory(t, pool, f.boardHanded)
	openBoardOwnerHistory(t, pool, f.boardHanded, f.ownerBID)

	rawRead, _, err := store.MintTokensPage(ctx, f.ownerA.sub, "a-read", false)
	require.NoError(t, err)
	f.tokenReadA = twoOwnerCaller{bearer: rawRead}
	rawChange, _, err := store.MintTokensPage(ctx, f.ownerA.sub, "a-change", true)
	require.NoError(t, err)
	f.tokenChangeA = twoOwnerCaller{bearer: rawChange}
	rawAgent, _, err := store.MintNamed(ctx, f.ownerA.sub, "a-agent")
	require.NoError(t, err)
	f.agentA = twoOwnerCaller{bearer: rawAgent}

	// The real interceptor chain. The unary auth stand-in turns the sub/azp
	// headers into grpcauth claims; the production OIDC verifier is not run.
	auth := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if md, ok := metadata.FromIncomingContext(ctx); ok {
			if subs := md.Get(twoOwnerSubHeader); len(subs) > 0 {
				azp := ""
				if azps := md.Get(twoOwnerAZPHeader); len(azps) > 0 {
					azp = azps[0]
				}
				ctx = grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: subs[0], ClientID: azp})
			}
		}
		return handler(ctx, req)
	}
	grpcSrv := newGRPCServer(server, auth, twoOwnerStreamAuth, store, twoOwnerGrantClient, []string{twoOwnerUIClient})
	lis := bufconn.Listen(1 << 20)
	go func() { _ = grpcSrv.Serve(lis) }()
	t.Cleanup(grpcSrv.Stop)

	f.conn, err = grpc.NewClient("passthrough:///two-owner",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.conn.Close() })
	f.client = pb.NewLeafLabAPIClient(f.conn)
	return f
}

// TestTwoOwner_ReflectionSchemaOnly: gRPC reflection answers with no sign-in and describes the schema only.
func TestTwoOwner_ReflectionSchemaOnly(t *testing.T) {
	f := newTwoOwnerFixture(t)
	stream, err := grpc_reflection_v1.NewServerReflectionClient(f.conn).ServerReflectionInfo(f.ctx)
	require.NoError(t, err)
	defer func() { _ = stream.CloseSend() }()
	send := func(req *grpc_reflection_v1.ServerReflectionRequest) *grpc_reflection_v1.ServerReflectionResponse {
		t.Helper()
		require.NoError(t, stream.Send(req))
		resp, err := stream.Recv()
		require.NoError(t, err)
		return resp
	}

	list := send(&grpc_reflection_v1.ServerReflectionRequest{
		MessageRequest: &grpc_reflection_v1.ServerReflectionRequest_ListServices{ListServices: "*"}})
	var services []string
	for _, s := range list.GetListServicesResponse().GetService() {
		services = append(services, s.GetName())
	}
	sort.Strings(services)
	require.Equal(t, []string{
		"grpc.reflection.v1.ServerReflection",
		"grpc.reflection.v1alpha.ServerReflection",
		"leaflab.api.v1.LeafLabAPI",
	}, services)

	desc := send(&grpc_reflection_v1.ServerReflectionRequest{
		MessageRequest: &grpc_reflection_v1.ServerReflectionRequest_FileContainingSymbol{
			FileContainingSymbol: "leaflab.api.v1.LeafLabAPI"}})
	require.NotEmpty(t, desc.GetFileDescriptorResponse().GetFileDescriptorProto(), "schema is served")

	// Reflection is open; the data RPCs still need a sign-in.
	_, err = f.client.ListBoards(f.ctx, &pb.ListBoardsRequest{})
	require.Equal(t, codes.Unauthenticated, status.Code(err))
}

// twoOwnerStreamWrap carries the claims a stream auth stand-in put on the call.
type twoOwnerStreamWrap struct {
	grpc.ServerStream
	ctx context.Context
}

func (s twoOwnerStreamWrap) Context() context.Context { return s.ctx }

// twoOwnerStreamAuth is the stream analog of the unary stand-in: sub/azp headers become claims.
func twoOwnerStreamAuth(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	ctx := ss.Context()
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if subs := md.Get(twoOwnerSubHeader); len(subs) > 0 {
			azp := ""
			if azps := md.Get(twoOwnerAZPHeader); len(azps) > 0 {
				azp = azps[0]
			}
			ctx = grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: subs[0], ClientID: azp})
		}
	}
	return handler(srv, twoOwnerStreamWrap{ServerStream: ss, ctx: ctx})
}
