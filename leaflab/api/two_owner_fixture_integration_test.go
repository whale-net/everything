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
	"strconv"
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
	// supportAccessID, when non-zero, attaches x-leaflab-support-access metadata.
	supportAccessID int64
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
	friendID, formerID          int64
	memberID, formerMemberID    int64

	ownerA, ownerB, admin, noRow twoOwnerCaller
	// friend is signed in with a verified account holding an open share on a
	// board ownerA owns; former holds a share that has ended.
	friend, former twoOwnerCaller
	// member is in ownerA's household and formerMember was in it before its
	// membership ended.
	member, formerMember twoOwnerCaller
	// grantA is ownerA signed in through the grant client (agent/export path).
	grantA twoOwnerCaller
	// tokenReadA and tokenChangeA are ownerA's tokens-page credentials.
	tokenReadA, tokenChangeA twoOwnerCaller
	// agentA is ownerA's agent credential and notebookA ownerA's notebook credential.
	agentA, notebookA twoOwnerCaller
	// friendTokenRead/Change, friendNotebook, friendAgent and friendGrant are
	// the friend's credentials in each supported transport; formerToken and
	// formerNotebook are the former grantee's still-live credentials.
	friendTokenRead, friendTokenChange, friendNotebook, friendAgent, friendGrant twoOwnerCaller
	formerToken, formerNotebook, formerGrant                                     twoOwnerCaller
	memberTokenRead, memberNotebook, memberAgent, memberGrant                    twoOwnerCaller
	formerMemberToken, formerMemberNotebook, formerMemberGrant                   twoOwnerCaller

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
	if c.supportAccessID > 0 {
		md.Set(SupportMetadataKey, strconv.FormatInt(c.supportAccessID, 10))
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
	f.friendID = seedLeafLabUser(t, pool, "two-owner-friend")
	f.formerID = seedLeafLabUser(t, pool, "two-owner-former")
	f.memberID = seedLeafLabUser(t, pool, "two-owner-member")
	f.formerMemberID = seedLeafLabUser(t, pool, "two-owner-former-member")
	boardRegionGrantAdmin(t, pool, f.adminID)
	for id, name := range map[int64]string{
		f.ownerAID: "Two Owner A", f.ownerBID: "Two Owner B", f.adminID: "Two Owner Admin",
		f.friendID: "Two Owner Friend", f.formerID: "Two Owner Former",
		f.memberID: "Two Owner Member", f.formerMemberID: "Two Owner Former Member",
	} {
		_, err := pool.Exec(ctx, `UPDATE leaflab_user SET display_name = $2, preferred_username = $2 WHERE leaflab_user_id = $1`, id, name)
		require.NoError(t, err)
	}
	f.friend = twoOwnerCaller{sub: "two-owner-friend", azp: twoOwnerUIClient}
	f.former = twoOwnerCaller{sub: "two-owner-former", azp: twoOwnerUIClient}
	f.member = twoOwnerCaller{sub: "two-owner-member", azp: twoOwnerUIClient}
	f.formerMember = twoOwnerCaller{sub: "two-owner-former-member", azp: twoOwnerUIClient}
	f.memberGrant = twoOwnerCaller{sub: "two-owner-member", azp: twoOwnerGrantClient}
	f.formerMemberGrant = twoOwnerCaller{sub: "two-owner-former-member", azp: twoOwnerGrantClient}
	f.friendGrant = twoOwnerCaller{sub: "two-owner-friend", azp: twoOwnerGrantClient}
	f.formerGrant = twoOwnerCaller{sub: "two-owner-former", azp: twoOwnerGrantClient}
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
	rawNotebook, _, err := store.MintNamed(ctx, f.ownerA.sub, "a-notebook")
	require.NoError(t, err)
	f.notebookA = twoOwnerCaller{bearer: rawNotebook}

	rawFriendRead, _, err := store.MintTokensPage(ctx, f.friend.sub, "friend-read", false)
	require.NoError(t, err)
	f.friendTokenRead = twoOwnerCaller{bearer: rawFriendRead}
	rawFriendChange, _, err := store.MintTokensPage(ctx, f.friend.sub, "friend-change", true)
	require.NoError(t, err)
	f.friendTokenChange = twoOwnerCaller{bearer: rawFriendChange}
	rawFriendNotebook, _, err := store.MintNamed(ctx, f.friend.sub, "friend-notebook")
	require.NoError(t, err)
	f.friendNotebook = twoOwnerCaller{bearer: rawFriendNotebook}
	rawFriendAgent, _, err := store.Mint(ctx, f.friend.sub)
	require.NoError(t, err)
	f.friendAgent = twoOwnerCaller{bearer: rawFriendAgent}
	rawFormerToken, _, err := store.MintTokensPage(ctx, f.former.sub, "former-token", false)
	require.NoError(t, err)
	f.formerToken = twoOwnerCaller{bearer: rawFormerToken}
	rawFormerNotebook, _, err := store.MintNamed(ctx, f.former.sub, "former-notebook")
	require.NoError(t, err)
	f.formerNotebook = twoOwnerCaller{bearer: rawFormerNotebook}
	rawMemberRead, _, err := store.MintTokensPage(ctx, f.member.sub, "member-read", false)
	require.NoError(t, err)
	f.memberTokenRead = twoOwnerCaller{bearer: rawMemberRead}
	rawMemberNotebook, _, err := store.MintNamed(ctx, f.member.sub, "member-notebook")
	require.NoError(t, err)
	f.memberNotebook = twoOwnerCaller{bearer: rawMemberNotebook}
	rawMemberAgent, _, err := store.Mint(ctx, f.member.sub)
	require.NoError(t, err)
	f.memberAgent = twoOwnerCaller{bearer: rawMemberAgent}
	rawFormerMemberToken, _, err := store.MintTokensPage(ctx, f.formerMember.sub, "former-member-token", false)
	require.NoError(t, err)
	f.formerMemberToken = twoOwnerCaller{bearer: rawFormerMemberToken}
	rawFormerMemberNotebook, _, err := store.MintNamed(ctx, f.formerMember.sub, "former-member-notebook")
	require.NoError(t, err)
	f.formerMemberNotebook = twoOwnerCaller{bearer: rawFormerMemberNotebook}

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

// twoOwnerOpenFriendShare opens a view-only friend share of boardID from
// ownerA's current ownership period and returns the share id.
func twoOwnerOpenFriendShare(t *testing.T, f *twoOwnerFixture, boardID int64) int64 {
	t.Helper()
	var historyID int64
	require.NoError(t, f.pool.QueryRow(f.ctx, `SELECT board_owner_history_id FROM board_owner_history
		WHERE board_id = $1 AND valid_to IS NULL`, boardID).Scan(&historyID))
	var shareID int64
	require.NoError(t, f.pool.QueryRow(f.ctx, `INSERT INTO board_share
		(board_id, recipient_leaflab_user_id, board_owner_history_id, created_by_leaflab_user_id)
		VALUES ($1, $2, $3, $4) RETURNING board_share_id`,
		boardID, f.friendID, historyID, f.ownerAID).Scan(&shareID))
	return shareID
}

// twoOwnerEndShare ends board share id as the owner.
func twoOwnerEndShare(t *testing.T, f *twoOwnerFixture, shareID int64) {
	t.Helper()
	_, err := f.pool.Exec(f.ctx, `UPDATE board_share SET valid_to = NOW(), ended_by_leaflab_user_id = $2
		WHERE board_share_id = $1`, shareID, f.ownerAID)
	require.NoError(t, err)
}

// twoOwnerSeedFormerShare seeds an already-ended share from ownerA to the
// former-grantee user and returns its id.
func twoOwnerSeedFormerShare(t *testing.T, f *twoOwnerFixture, boardID int64) int64 {
	t.Helper()
	var historyID int64
	require.NoError(t, f.pool.QueryRow(f.ctx, `SELECT board_owner_history_id FROM board_owner_history
		WHERE board_id = $1 AND valid_to IS NULL`, boardID).Scan(&historyID))
	var shareID int64
	require.NoError(t, f.pool.QueryRow(f.ctx, `INSERT INTO board_share
		(board_id, recipient_leaflab_user_id, board_owner_history_id, created_by_leaflab_user_id, valid_to, ended_by_leaflab_user_id)
		VALUES ($1, $2, $3, $4, NOW(), $4) RETURNING board_share_id`,
		boardID, f.formerID, historyID, f.ownerAID).Scan(&shareID))
	return shareID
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
