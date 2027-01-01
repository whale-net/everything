package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const (
	supportTrailTestWebClientID   = "leaflab-ui"
	supportTrailTestGrantClientID = "leaflab-agent"
)

// supportTrailFakeRepo wraps the shared fakeRepository with the trail store
// surface and records which target each trail call asked for.
type supportTrailFakeRepo struct {
	*fakeRepository

	entries        map[int64][]SupportTrailEntry
	opened         map[int64]time.Time
	listTargets    []int64
	marked         []supportTrailMarked
	listErr        error
	lastOpenedErr  error
	markErr        error
	lastOpenedHits int
}

type supportTrailMarked struct {
	userID int64
	at     time.Time
}

func newSupportTrailFakeRepo() *supportTrailFakeRepo {
	return &supportTrailFakeRepo{
		fakeRepository: newFakeRepository(),
		entries:        map[int64][]SupportTrailEntry{},
		opened:         map[int64]time.Time{},
	}
}

func (f *supportTrailFakeRepo) ListTrail(_ context.Context, targetUserID int64) ([]SupportTrailEntry, error) {
	f.listTargets = append(f.listTargets, targetUserID)
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.entries[targetUserID], nil
}

func (f *supportTrailFakeRepo) LastOpened(_ context.Context, targetUserID int64) (time.Time, bool, error) {
	f.lastOpenedHits++
	if f.lastOpenedErr != nil {
		return time.Time{}, false, f.lastOpenedErr
	}
	at, ok := f.opened[targetUserID]
	return at, ok, nil
}

func (f *supportTrailFakeRepo) MarkOpened(_ context.Context, targetUserID int64, at time.Time) error {
	if f.markErr != nil {
		return f.markErr
	}
	f.marked = append(f.marked, supportTrailMarked{userID: targetUserID, at: at})
	f.opened[targetUserID] = at
	return nil
}

func supportTrailTestEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GRPC_WEB_CLIENT_ID", supportTrailTestWebClientID)
	t.Setenv("GRPC_GRANT_CLIENT_ID", supportTrailTestGrantClientID)
}

func supportTrailWebClaims(subject string) *grpcauth.Claims {
	return &grpcauth.Claims{
		Issuer:   "https://issuer.test",
		Subject:  subject,
		ClientID: supportTrailTestWebClientID,
	}
}

func supportTrailWebCtx(subject string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), supportTrailWebClaims(subject))
}

func supportTrailEntry(id, adminID int64, reason string, startedAt time.Time, endedAt *time.Time, views ...SupportAccessView) SupportTrailEntry {
	return SupportTrailEntry{
		Access: SupportAccess{
			SupportAccessID:  id,
			AdminUserID:      adminID,
			AdminDisplayName: "Ada Admin",
			TargetUserID:     7,
			Reason:           reason,
			StartedAt:        startedAt,
			ExpiresAt:        startedAt.Add(60 * time.Minute),
			EndedAt:          endedAt,
		},
		Views: views,
	}
}

func TestSupportTrailRPCsRequireWebUISignIn(t *testing.T) {
	supportTrailTestEnv(t)
	repo := newSupportTrailFakeRepo()
	repo.users["alice"] = 7
	srv := &LeafLabAPIServer{repo: repo, now: func() time.Time { return time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC) }}

	cases := []struct {
		name   string
		claims *grpcauth.Claims
	}{
		{
			name: "api token",
			claims: &grpcauth.Claims{
				Issuer: apitoken.Issuer, Subject: "alice", ClientID: supportTrailTestWebClientID,
			},
		},
		{
			name: "grant client",
			claims: &grpcauth.Claims{
				Issuer: "https://issuer.test", Subject: "alice", ClientID: supportTrailTestGrantClientID,
			},
		},
		{
			name: "service account",
			claims: &grpcauth.Claims{
				Issuer: "https://issuer.test", Subject: "alice", ClientID: supportTrailTestWebClientID, IsServiceAccount: true,
			},
		},
		{
			name: "other azp",
			claims: &grpcauth.Claims{
				Issuer: "https://issuer.test", Subject: "alice", ClientID: "leaflab-mcp",
			},
		},
		{
			name:   "no claims",
			claims: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.claims != nil {
				ctx = grpcauth.ContextWithClaims(ctx, tc.claims)
			}

			_, err := srv.ListSupportTrail(ctx, &pb.ListSupportTrailRequest{})
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			_, err = srv.GetSupportNotice(ctx, &pb.GetSupportNoticeRequest{})
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			_, err = srv.MarkSupportTrailOpened(ctx, &pb.MarkSupportTrailOpenedRequest{})
			assert.Equal(t, codes.PermissionDenied, status.Code(err))

			assert.Empty(t, repo.listTargets, "no non-web caller reaches the store")
			assert.Empty(t, repo.marked)
		})
	}
}

func TestListSupportTrailReturnsCallersOwnTrail(t *testing.T) {
	supportTrailTestEnv(t)
	repo := newSupportTrailFakeRepo()
	repo.users["alice"] = 7
	repo.users["bob"] = 8

	started := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	ended := started.Add(10 * time.Minute)
	viewed := started.Add(2 * time.Minute)
	repo.entries[7] = []SupportTrailEntry{
		supportTrailEntry(21, 3, "follow-up", started.Add(time.Hour), nil,
			SupportAccessView{Kind: SupportViewLocation, ItemID: 30, Name: "Shed", ViewedAt: viewed}),
		supportTrailEntry(20, 3, "diagnose", started, &ended,
			SupportAccessView{Kind: SupportViewBoard, ItemID: 10, Name: "First Board", ViewedAt: viewed},
			SupportAccessView{Kind: SupportViewSensor, ItemID: 11, Name: "Temperature", ViewedAt: viewed},
		),
	}
	repo.entries[8] = []SupportTrailEntry{supportTrailEntry(99, 3, "bobs", started, nil)}
	openedAt := started.Add(30 * time.Minute)
	repo.opened[7] = openedAt

	srv := &LeafLabAPIServer{repo: repo, now: time.Now}
	resp, err := srv.ListSupportTrail(supportTrailWebCtx("alice"), &pb.ListSupportTrailRequest{})
	require.NoError(t, err)

	assert.Equal(t, []int64{7}, repo.listTargets, "only the caller's own trail is read")
	require.Len(t, resp.GetEntries(), 2)
	assert.Equal(t, int64(21), resp.GetEntries()[0].GetSupportAccess().GetSupportAccessId(), "order is preserved")
	assert.Equal(t, int64(20), resp.GetEntries()[1].GetSupportAccess().GetSupportAccessId())
	require.NotNil(t, resp.GetEntries()[1].GetSupportAccess().GetEndedAt())
	assert.Equal(t, ended, resp.GetEntries()[1].GetSupportAccess().GetEndedAt().AsTime())
	views := resp.GetEntries()[1].GetViews()
	require.Len(t, views, 2)
	assert.Equal(t, pb.SupportViewKind_SUPPORT_VIEW_KIND_BOARD, views[0].GetViewKind())
	assert.Equal(t, "First Board", views[0].GetName())
	assert.Equal(t, viewed, views[0].GetViewedAt().AsTime())
	assert.Equal(t, pb.SupportViewKind_SUPPORT_VIEW_KIND_SENSOR, views[1].GetViewKind())
	require.NotNil(t, resp.GetLastOpenedAt())
	assert.Equal(t, openedAt, resp.GetLastOpenedAt().AsTime())
}

func TestGetSupportNoticeOnlyShowsNewerAccessOrView(t *testing.T) {
	supportTrailTestEnv(t)
	repo := newSupportTrailFakeRepo()
	repo.users["alice"] = 7

	oldStart := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	openedAt := oldStart.Add(30 * time.Minute)
	repo.opened[7] = openedAt

	t.Run("no entries means no notice", func(t *testing.T) {
		srv := &LeafLabAPIServer{repo: repo, now: time.Now}
		resp, err := srv.GetSupportNotice(supportTrailWebCtx("alice"), &pb.GetSupportNoticeRequest{})
		require.NoError(t, err)
		assert.False(t, resp.GetHasNotice())
		assert.Empty(t, resp.GetEntries())
	})

	t.Run("older access already seen gives no notice", func(t *testing.T) {
		repo.entries[7] = []SupportTrailEntry{
			supportTrailEntry(1, 3, "seen", oldStart, nil,
				SupportAccessView{Kind: SupportViewBoard, ItemID: 10, Name: "Board", ViewedAt: oldStart.Add(time.Minute)}),
		}
		srv := &LeafLabAPIServer{repo: repo, now: time.Now}
		resp, err := srv.GetSupportNotice(supportTrailWebCtx("alice"), &pb.GetSupportNoticeRequest{})
		require.NoError(t, err)
		assert.False(t, resp.GetHasNotice())
		assert.Empty(t, resp.GetEntries())
	})

	t.Run("a view newer than last opening gives notice", func(t *testing.T) {
		repo.entries[7] = []SupportTrailEntry{
			supportTrailEntry(1, 3, "seen access, new view", oldStart, nil,
				SupportAccessView{Kind: SupportViewBoard, ItemID: 10, Name: "Board", ViewedAt: oldStart.Add(time.Minute)},
				SupportAccessView{Kind: SupportViewSensor, ItemID: 11, Name: "New Sensor", ViewedAt: openedAt.Add(time.Minute)},
			),
		}
		srv := &LeafLabAPIServer{repo: repo, now: time.Now}
		resp, err := srv.GetSupportNotice(supportTrailWebCtx("alice"), &pb.GetSupportNoticeRequest{})
		require.NoError(t, err)
		assert.True(t, resp.GetHasNotice())
		require.Len(t, resp.GetEntries(), 1)
		assert.Equal(t, int64(1), resp.GetEntries()[0].GetSupportAccess().GetSupportAccessId())
	})

	t.Run("a new access alongside an old one returns only the new", func(t *testing.T) {
		newStart := openedAt.Add(time.Hour)
		repo.entries[7] = []SupportTrailEntry{
			supportTrailEntry(2, 3, "new", newStart, nil),
			supportTrailEntry(1, 3, "seen", oldStart, nil),
		}
		srv := &LeafLabAPIServer{repo: repo, now: time.Now}
		resp, err := srv.GetSupportNotice(supportTrailWebCtx("alice"), &pb.GetSupportNoticeRequest{})
		require.NoError(t, err)
		assert.True(t, resp.GetHasNotice())
		require.Len(t, resp.GetEntries(), 1)
		assert.Equal(t, int64(2), resp.GetEntries()[0].GetSupportAccess().GetSupportAccessId())
	})

	t.Run("never opened means every access is new", func(t *testing.T) {
		repo.opened = map[int64]time.Time{}
		repo.entries[7] = []SupportTrailEntry{
			supportTrailEntry(1, 3, "first", oldStart, nil),
		}
		srv := &LeafLabAPIServer{repo: repo, now: time.Now}
		resp, err := srv.GetSupportNotice(supportTrailWebCtx("alice"), &pb.GetSupportNoticeRequest{})
		require.NoError(t, err)
		assert.True(t, resp.GetHasNotice())
		require.Len(t, resp.GetEntries(), 1)
		assert.Nil(t, resp.GetLastOpenedAt())
	})
}

func TestMarkSupportTrailOpenedRecordsCallerAndClearsNotice(t *testing.T) {
	supportTrailTestEnv(t)
	repo := newSupportTrailFakeRepo()
	repo.users["alice"] = 7
	repo.users["bob"] = 8
	started := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	repo.entries[7] = []SupportTrailEntry{supportTrailEntry(1, 3, "diagnose", started, nil)}
	repo.entries[8] = []SupportTrailEntry{supportTrailEntry(2, 3, "bobs", started, nil)}

	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	srv := &LeafLabAPIServer{repo: repo, now: func() time.Time { return now }}
	resp, err := srv.MarkSupportTrailOpened(supportTrailWebCtx("alice"), &pb.MarkSupportTrailOpenedRequest{})
	require.NoError(t, err)
	assert.Equal(t, now, resp.GetOpenedAt().AsTime())
	require.Len(t, repo.marked, 1)
	assert.Equal(t, int64(7), repo.marked[0].userID, "a caller can only mark their own trail")
	assert.Equal(t, now, repo.marked[0].at)

	notice, err := srv.GetSupportNotice(supportTrailWebCtx("alice"), &pb.GetSupportNoticeRequest{})
	require.NoError(t, err)
	assert.False(t, notice.GetHasNotice())
	require.NotNil(t, notice.GetLastOpenedAt())
	assert.Equal(t, now, notice.GetLastOpenedAt().AsTime())

	bobNotice, err := srv.GetSupportNotice(supportTrailWebCtx("bob"), &pb.GetSupportNoticeRequest{})
	require.NoError(t, err)
	assert.True(t, bobNotice.GetHasNotice(), "alice opening her trail does not clear bob's notice")
}

func TestSupportTrailRPCReturnsInternalWhenStoreUnavailable(t *testing.T) {
	supportTrailTestEnv(t)
	repo := newFakeRepository()
	repo.users["alice"] = 7
	srv := &LeafLabAPIServer{repo: repo, now: time.Now}

	_, err := srv.ListSupportTrail(supportTrailWebCtx("alice"), &pb.ListSupportTrailRequest{})
	assert.Equal(t, codes.Internal, status.Code(err))
	_, err = srv.GetSupportNotice(supportTrailWebCtx("alice"), &pb.GetSupportNoticeRequest{})
	assert.Equal(t, codes.Internal, status.Code(err))
	_, err = srv.MarkSupportTrailOpened(supportTrailWebCtx("alice"), &pb.MarkSupportTrailOpenedRequest{})
	assert.Equal(t, codes.Internal, status.Code(err))
}

func TestSupportTrailRPCSurfacesStoreErrors(t *testing.T) {
	supportTrailTestEnv(t)
	repo := newSupportTrailFakeRepo()
	repo.users["alice"] = 7
	repo.listErr = assert.AnError
	srv := &LeafLabAPIServer{repo: repo, now: time.Now}

	_, err := srv.ListSupportTrail(supportTrailWebCtx("alice"), &pb.ListSupportTrailRequest{})
	assert.Equal(t, codes.Internal, status.Code(err))
}

func TestSupportTrailEntryToProtoKeepsNamesAndTimes(t *testing.T) {
	started := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	viewed := started.Add(5 * time.Minute)
	out := supportTrailEntryToProto(supportTrailEntry(5, 3, "why", started, nil,
		SupportAccessView{Kind: SupportViewSensor, ItemID: 42, Name: "Kept Name", ViewedAt: viewed},
	))
	assert.Equal(t, int64(5), out.GetSupportAccess().GetSupportAccessId())
	assert.Equal(t, int64(3), out.GetSupportAccess().GetAdminUserId())
	assert.Equal(t, "why", out.GetSupportAccess().GetReason())
	assert.Equal(t, timestamppb.New(started), out.GetSupportAccess().GetStartedAt())
	assert.Nil(t, out.GetSupportAccess().GetEndedAt())
	require.Len(t, out.GetViews(), 1)
	assert.Equal(t, pb.SupportViewKind_SUPPORT_VIEW_KIND_SENSOR, out.GetViews()[0].GetViewKind())
	assert.Equal(t, int64(42), out.GetViews()[0].GetItemId())
	assert.Equal(t, "Kept Name", out.GetViews()[0].GetName())
	assert.Equal(t, viewed, out.GetViews()[0].GetViewedAt().AsTime())
}
