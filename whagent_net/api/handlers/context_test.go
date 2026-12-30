package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/libs/go/grpcauth"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

// fakeContextSessions serves one session from GetByID for the Context API tests.
type fakeContextSessions struct {
	session.SessionStore
	sess *session.Session
}

func (f fakeContextSessions) GetByID(context.Context, uuid.UUID) (*session.Session, error) {
	return f.sess, nil
}

// fakeContextSessionStore satisfies the handlers' sessionStore seam with only
// Sessions() wired; every other accessor panics through the nil embedded
// interface, so a Context API test touching more than the session lookup fails
// loudly.
type fakeContextSessionStore struct {
	sessionStore
	sessions fakeContextSessions
}

func (f fakeContextSessionStore) Sessions() session.SessionStore { return f.sessions }

// fakeContextStore is an in-memory session.ContextStore mirroring the real
// store's first-seen order, dedup, and missing-ID reporting.
type fakeContextStore struct {
	records map[uuid.UUID]session.ContextRecord
}

func newFakeContextStore(records ...session.ContextRecord) *fakeContextStore {
	byID := make(map[uuid.UUID]session.ContextRecord, len(records))
	for _, rec := range records {
		byID[rec.ID] = rec
	}
	return &fakeContextStore{records: byID}
}

func (f *fakeContextStore) PutRecord(_ context.Context, in session.PutContextRecordInput) (session.ContextRecord, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return session.ContextRecord{}, err
	}
	sum := sha256.Sum256(in.Payload)
	rec := session.ContextRecord{
		ID:             id,
		SessionID:      in.SessionID,
		Kind:           in.Kind,
		ParentHeadID:   in.ParentHeadID,
		ExplicitRefIDs: in.ExplicitRefIDs,
		Payload:        in.Payload,
		ByteSize:       int64(len(in.Payload)),
		SHA256:         hex.EncodeToString(sum[:]),
		CreatedAt:      time.Now(),
	}
	f.records[id] = rec
	return rec, nil
}

func (f *fakeContextStore) GetRecordsByIDs(_ context.Context, sessionID uuid.UUID, ids []uuid.UUID) ([]session.ContextRecord, error) {
	seen := make(map[uuid.UUID]bool, len(ids))
	unique := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	byID := make(map[uuid.UUID]session.ContextRecord, len(unique))
	for _, id := range unique {
		if rec, ok := f.records[id]; ok && rec.SessionID == sessionID {
			byID[id] = rec
		}
	}
	var missing []uuid.UUID
	for _, id := range unique {
		if _, ok := byID[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return nil, &session.ErrContextNotFound{MissingIDs: missing}
	}
	out := make([]session.ContextRecord, 0, len(unique))
	for _, id := range unique {
		out = append(out, byID[id])
	}
	return out, nil
}

func (f *fakeContextStore) ResolveHeadChain(_ context.Context, sessionID, headID uuid.UUID, limits session.ChainLimits) ([]session.ContextRecord, error) {
	if sessionID == uuid.Nil || headID == uuid.Nil {
		return nil, status.Error(codes.InvalidArgument, "session_id and head_id are required")
	}
	visited := make(map[uuid.UUID]bool)
	var chain []session.ContextRecord
	var totalBytes int64
	hops := 0
	current := headID
	for {
		if visited[current] {
			return nil, session.ErrContextCycle
		}
		visited[current] = true
		rec, ok := f.records[current]
		if !ok || rec.SessionID != sessionID {
			return nil, session.ErrContextMissingLink
		}
		chain = append(chain, rec)
		totalBytes += rec.ByteSize
		if limits.MaxBytes > 0 && totalBytes > limits.MaxBytes {
			return nil, session.ErrContextChainLimitExceeded
		}
		if rec.ParentHeadID == nil {
			break
		}
		if limits.MaxHops > 0 && hops >= limits.MaxHops {
			return nil, session.ErrContextChainLimitExceeded
		}
		hops++
		current = *rec.ParentHeadID
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain, nil
}

func (f *fakeContextStore) ArchiveSessionRecords(context.Context, uuid.UUID) error { return nil }

func newContextTestServer(t *testing.T, records ...session.ContextRecord) (*SessionServer, uuid.UUID) {
	t.Helper()
	sessionID := uuid.New()
	srv := &SessionServer{store: fakeContextSessionStore{
		sessions: fakeContextSessions{sess: &session.Session{SessionID: sessionID}},
	}}
	srv.SetContextStore(session.NewCachingContextStore(
		newFakeContextStore(records...),
		session.NewContextCache(session.DefaultContextCacheConfig()),
	))
	srv.SetContextChainLimits(session.ChainLimits{MaxHops: 10, MaxBytes: 1024})
	return srv, sessionID
}

func contextTestClaims() context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: "context-test"})
}

func contextTestRecord(sessionID uuid.UUID, kind string, payload []byte, parent *uuid.UUID) session.ContextRecord {
	id, err := uuid.NewV7()
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(payload)
	return session.ContextRecord{
		ID:           id,
		SessionID:    sessionID,
		Kind:         kind,
		ParentHeadID: parent,
		Payload:      payload,
		ByteSize:     int64(len(payload)),
		SHA256:       hex.EncodeToString(sum[:]),
		CreatedAt:    time.Now(),
	}
}

// TestGetContextExplicitIDsPreserveOrderDedupAndVerbatimPayload proves FR3's
// explicit-ID mode: first-seen order is preserved, duplicate IDs collapse, and
// each payload is returned byte-for-byte as stored.
func TestGetContextExplicitIDsPreserveOrderDedupAndVerbatimPayload(t *testing.T) {
	sessionID := uuid.New()
	first := contextTestRecord(sessionID, "turn", []byte("alpha-payload"), nil)
	second := contextTestRecord(sessionID, "turn", []byte("beta-payload"), nil)
	srv, _ := newContextTestServer(t, first, second)

	resp, err := srv.GetContext(contextTestClaims(), &pb.GetContextRequest{
		SessionId: sessionID.String(),
		Lookup: &pb.GetContextRequest_ExplicitIds{
			ExplicitIds: &pb.ContextIDList{Ids: []string{
				second.ID.String(),
				first.ID.String(),
				second.ID.String(),
			}},
		},
	})
	require.NoError(t, err)
	require.Len(t, resp.GetRecords(), 2)
	assert.Equal(t, second.ID.String(), resp.GetRecords()[0].GetId())
	assert.Equal(t, first.ID.String(), resp.GetRecords()[1].GetId())
	assert.Equal(t, []byte("beta-payload"), resp.GetRecords()[0].GetPayload())
	assert.Equal(t, []byte("alpha-payload"), resp.GetRecords()[1].GetPayload())
	assert.Equal(t, second.SHA256, resp.GetRecords()[0].GetSha256())
}

// TestGetContextExplicitIDsMissingReturnsNotFoundListingEveryID proves a
// missing ID is never silently omitted: the RPC fails NotFound and names every
// missing UUID in the error message.
func TestGetContextExplicitIDsMissingReturnsNotFoundListingEveryID(t *testing.T) {
	sessionID := uuid.New()
	present := contextTestRecord(sessionID, "turn", []byte("payload"), nil)
	missingA := uuid.New()
	missingB := uuid.New()
	srv, _ := newContextTestServer(t, present)

	_, err := srv.GetContext(contextTestClaims(), &pb.GetContextRequest{
		SessionId: sessionID.String(),
		Lookup: &pb.GetContextRequest_ExplicitIds{
			ExplicitIds: &pb.ContextIDList{Ids: []string{
				missingA.String(), present.ID.String(), missingB.String(),
			}},
		},
	})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	msg := status.Convert(err).Message()
	assert.Contains(t, msg, missingA.String())
	assert.Contains(t, msg, missingB.String())
	assert.NotContains(t, msg, present.ID.String())
}

// TestGetContextHeadChainReturnsOldestFirst proves head-chain mode walks parent
// links iteratively and orders records oldest-first.
func TestGetContextHeadChainReturnsOldestFirst(t *testing.T) {
	sessionID := uuid.New()
	root := contextTestRecord(sessionID, "seed", []byte("root"), nil)
	mid := contextTestRecord(sessionID, "turn", []byte("mid"), &root.ID)
	head := contextTestRecord(sessionID, "turn", []byte("head"), &mid.ID)
	srv, _ := newContextTestServer(t, root, mid, head)

	resp, err := srv.GetContext(contextTestClaims(), &pb.GetContextRequest{
		SessionId: sessionID.String(),
		Lookup:    &pb.GetContextRequest_HeadId{HeadId: head.ID.String()},
	})
	require.NoError(t, err)
	require.Len(t, resp.GetRecords(), 3)
	assert.Equal(t, []string{root.ID.String(), mid.ID.String(), head.ID.String()}, []string{
		resp.GetRecords()[0].GetId(),
		resp.GetRecords()[1].GetId(),
		resp.GetRecords()[2].GetId(),
	})
	require.NotNil(t, resp.GetRecords()[1].GetParentHeadId())
	assert.Equal(t, root.ID.String(), resp.GetRecords()[1].GetParentHeadId())
}

// TestGetContextHeadChainCycleMapsFailedPrecondition proves a cycle is
// rejected with FailedPrecondition rather than looping.
func TestGetContextHeadChainCycleMapsFailedPrecondition(t *testing.T) {
	sessionID := uuid.New()
	a := contextTestRecord(sessionID, "turn", []byte("a"), nil)
	b := contextTestRecord(sessionID, "turn", []byte("b"), &a.ID)
	a.ParentHeadID = &b.ID
	srv, _ := newContextTestServer(t, a, b)

	_, err := srv.GetContext(contextTestClaims(), &pb.GetContextRequest{
		SessionId: sessionID.String(),
		Lookup:    &pb.GetContextRequest_HeadId{HeadId: a.ID.String()},
	})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "cycle")
}

// TestGetContextHeadChainHopLimitMapsResourceExhausted proves the chain bounds
// are enforced and surfaced as ResourceExhausted.
func TestGetContextHeadChainHopLimitMapsResourceExhausted(t *testing.T) {
	sessionID := uuid.New()
	root := contextTestRecord(sessionID, "seed", []byte("root"), nil)
	mid := contextTestRecord(sessionID, "turn", []byte("mid"), &root.ID)
	head := contextTestRecord(sessionID, "turn", []byte("head"), &mid.ID)
	srv, _ := newContextTestServer(t, root, mid, head)
	srv.SetContextChainLimits(session.ChainLimits{MaxHops: 1, MaxBytes: 1024})

	_, err := srv.GetContext(contextTestClaims(), &pb.GetContextRequest{
		SessionId: sessionID.String(),
		Lookup:    &pb.GetContextRequest_HeadId{HeadId: head.ID.String()},
	})
	require.Error(t, err)
	assert.Equal(t, codes.ResourceExhausted, status.Code(err))
}

// TestGetContextHeadChainMissingLinkMapsFailedPrecondition proves a dangling
// parent link is FailedPrecondition, not NotFound or a silent truncation.
func TestGetContextHeadChainMissingLinkMapsFailedPrecondition(t *testing.T) {
	sessionID := uuid.New()
	orphanParent := uuid.New()
	head := contextTestRecord(sessionID, "turn", []byte("head"), &orphanParent)
	srv, _ := newContextTestServer(t, head)

	_, err := srv.GetContext(contextTestClaims(), &pb.GetContextRequest{
		SessionId: sessionID.String(),
		Lookup:    &pb.GetContextRequest_HeadId{HeadId: head.ID.String()},
	})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
}

// TestGetContextRejectsUnauthenticatedCaller proves FR7's read authorization:
// no claims means PermissionDenied before any store access.
func TestGetContextRejectsUnauthenticatedCaller(t *testing.T) {
	sessionID := uuid.New()
	rec := contextTestRecord(sessionID, "turn", []byte("payload"), nil)
	srv, _ := newContextTestServer(t, rec)

	_, err := srv.GetContext(context.Background(), &pb.GetContextRequest{
		SessionId: sessionID.String(),
		Lookup: &pb.GetContextRequest_ExplicitIds{
			ExplicitIds: &pb.ContextIDList{Ids: []string{rec.ID.String()}},
		},
	})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

// TestGetContextRejectsInvalidArguments proves malformed UUIDs and an empty
// lookup mode are InvalidArgument.
func TestGetContextRejectsInvalidArguments(t *testing.T) {
	sessionID := uuid.New()
	srv, _ := newContextTestServer(t)

	cases := []struct {
		name string
		req  *pb.GetContextRequest
	}{
		{
			name: "bad session id",
			req: &pb.GetContextRequest{
				SessionId: "not-a-uuid",
				Lookup:    &pb.GetContextRequest_HeadId{HeadId: uuid.New().String()},
			},
		},
		{
			name: "no lookup mode",
			req:  &pb.GetContextRequest{SessionId: sessionID.String()},
		},
		{
			name: "bad explicit record id",
			req: &pb.GetContextRequest{
				SessionId: sessionID.String(),
				Lookup: &pb.GetContextRequest_ExplicitIds{
					ExplicitIds: &pb.ContextIDList{Ids: []string{"nope"}},
				},
			},
		},
		{
			name: "bad head id",
			req: &pb.GetContextRequest{
				SessionId: sessionID.String(),
				Lookup:    &pb.GetContextRequest_HeadId{HeadId: "nope"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := srv.GetContext(contextTestClaims(), tc.req)
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
		})
	}
}

// TestGetContextDoesNotServeAnotherSessionsRecord proves the session read
// boundary holds even when the shared ID-keyed cache could otherwise serve a
// record belonging to a different session.
func TestGetContextDoesNotServeAnotherSessionsRecord(t *testing.T) {
	otherSession := uuid.New()
	foreign := contextTestRecord(otherSession, "turn", []byte("foreign"), nil)
	srv, _ := newContextTestServer(t, foreign)

	_, err := srv.GetContext(contextTestClaims(), &pb.GetContextRequest{
		SessionId: uuid.New().String(),
		Lookup: &pb.GetContextRequest_ExplicitIds{
			ExplicitIds: &pb.ContextIDList{Ids: []string{foreign.ID.String()}},
		},
	})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// TestGetContextSurfaceHasNoMutatingRPCs enforces the contract's read-only
// promise: GetContext exists, and no Create/Update/Delete method is exposed on
// the service interface.
func TestGetContextSurfaceHasNoMutatingRPCs(t *testing.T) {
	iface := reflect.TypeOf((*pb.SessionServiceServer)(nil)).Elem()
	foundGetContext := false
	for i := 0; i < iface.NumMethod(); i++ {
		name := iface.Method(i).Name
		if name == "GetContext" {
			foundGetContext = true
			continue
		}
		lower := strings.ToLower(name)
		assert.False(t,
			(strings.HasPrefix(lower, "create") || strings.HasPrefix(lower, "update") || strings.HasPrefix(lower, "delete")) && strings.Contains(lower, "context"),
			"unexpected mutating context RPC on SessionService: %s", name)
	}
	assert.True(t, foundGetContext, "SessionService must expose GetContext")
}
