package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/pages"
)

// supportViewFake answers the support-view RPCs and records the outgoing
// x-leaflab-support-access metadata on every content read.
type supportViewFake struct {
	*chipPageFake

	active    *leaflabapipb.SupportAccess
	activeErr error
	boards    []*leaflabapipb.BoardWithState
	detail    *leaflabapipb.GetBoardDetailResponse
	detailErr error

	mdMu sync.Mutex
	mds  []string
}

func (f *supportViewFake) recordSupportMD(ctx context.Context) {
	md, _ := metadata.FromOutgoingContext(ctx)
	f.mdMu.Lock()
	defer f.mdMu.Unlock()
	f.mds = append(f.mds, strings.Join(md.Get(supportAccessMetadataKey), ","))
}

func (f *supportViewFake) recordedMDs() []string {
	f.mdMu.Lock()
	defer f.mdMu.Unlock()
	return append([]string(nil), f.mds...)
}

func (f *supportViewFake) GetActiveSupportAccess(context.Context, *leaflabapipb.GetActiveSupportAccessRequest, ...grpc.CallOption) (*leaflabapipb.GetActiveSupportAccessResponse, error) {
	if f.activeErr != nil {
		return nil, f.activeErr
	}
	return &leaflabapipb.GetActiveSupportAccessResponse{SupportAccess: f.active}, nil
}

func (f *supportViewFake) ListBoardsWithState(ctx context.Context, in *leaflabapipb.ListBoardsWithStateRequest, opts ...grpc.CallOption) (*leaflabapipb.ListBoardsWithStateResponse, error) {
	f.recordSupportMD(ctx)
	return f.chipPageFake.ListBoardsWithState(ctx, in, opts...)
}

func (f *supportViewFake) GetBoardDetail(ctx context.Context, in *leaflabapipb.GetBoardDetailRequest, opts ...grpc.CallOption) (*leaflabapipb.GetBoardDetailResponse, error) {
	f.recordSupportMD(ctx)
	if f.detailErr != nil {
		return nil, f.detailErr
	}
	return f.detail, nil
}

func (f *supportViewFake) QueryReadings(ctx context.Context, in *leaflabapipb.QueryReadingsRequest, opts ...grpc.CallOption) (*leaflabapipb.QueryReadingsResponse, error) {
	f.recordSupportMD(ctx)
	return f.chipPageFake.QueryReadings(ctx, in, opts...)
}

func supportViewActiveAccess(id int64, target string) *leaflabapipb.SupportAccess {
	now := time.Now().UTC()
	return &leaflabapipb.SupportAccess{
		SupportAccessId:   id,
		AdminUserId:       1,
		AdminDisplayName:  "Admin",
		TargetUserId:      9,
		TargetDisplayName: target,
		Reason:            "diagnose sensor",
		StartedAt:         timestamppb.New(now.Add(-5 * time.Minute)),
		ExpiresAt:         timestamppb.New(now.Add(55 * time.Minute)),
	}
}

func newSupportViewFake() *supportViewFake {
	return &supportViewFake{
		chipPageFake: newChipPageFake(false),
		active:       supportViewActiveAccess(7, "Bob Jones"),
		boards: []*leaflabapipb.BoardWithState{{
			BoardId:          11,
			DeviceId:         "leaflab-aaaa11112222",
			BoardName:        "Target Greenhouse",
			OwnerDisplayName: "Bob Jones",
			OwnedByCaller:    false,
			AccessLevel:      "view",
		}},
		detail: &leaflabapipb.GetBoardDetailResponse{
			BoardId:          11,
			DeviceId:         "leaflab-aaaa11112222",
			BoardName:        "Target Greenhouse",
			OwnedByCaller:    false,
			AccessLevel:      "view",
			OwnerDisplayName: "Bob Jones",
			Sensors: []*leaflabapipb.SensorDetail{{
				SensorId:       21,
				SensorName:     "current-sensor",
				ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING,
			}},
		},
	}
}

func newSupportViewApp(fake *supportViewFake) *App {
	fake.resp = &leaflabapipb.ListBoardsWithStateResponse{Boards: fake.boards}
	return &App{config: &Config{AuthMode: "none"}, api: &LeafLabClient{api: fake}}
}

func supportViewRequestFor(path string, setPathValues map[string]string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for key, value := range setPathValues {
		req.SetPathValue(key, value)
	}
	return req
}

func TestSupportViewBoards_AttachesMetadataAndShowsBannerAndEndControl(t *testing.T) {
	fake := newSupportViewFake()
	app := newSupportViewApp(fake)

	rec := httptest.NewRecorder()
	app.handleSupportViewBoards(rec, supportViewRequestFor("/support/7/boards", map[string]string{"access_id": "7"}))

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	for _, want := range []string{
		"Support view:", "Bob Jones", "View-only", "recorded for them",
		"This support access ends", "End support access", `action="/admin/support/7/end"`,
		"Target Greenhouse", `href="/support/7/boards/11"`,
	} {
		assert.Contains(t, body, want)
	}

	mds := fake.recordedMDs()
	require.NotEmpty(t, mds, "the boards read must carry support metadata")
	for _, md := range mds {
		assert.Equal(t, "7", md)
	}
}

func TestSupportViewOrdinaryPage_AttachesNoSupportMetadata(t *testing.T) {
	fake := newSupportViewFake()
	app := newSupportViewApp(fake)

	rec := httptest.NewRecorder()
	app.handleBoards(rec, httptest.NewRequest(http.MethodGet, "/boards", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "Support view:")
	mds := fake.recordedMDs()
	require.NotEmpty(t, mds)
	for _, md := range mds {
		assert.Empty(t, md, "ordinary pages never attach support metadata")
	}
}

func TestSupportView_InactiveAccessIsNotFound(t *testing.T) {
	now := time.Now().UTC()
	endedAt := now.Add(-time.Minute)
	ended := supportViewActiveAccess(7, "Bob Jones")
	ended.EndedAt = timestamppb.New(endedAt)
	expired := supportViewActiveAccess(7, "Bob Jones")
	expired.ExpiresAt = timestamppb.New(now.Add(-time.Minute))

	cases := map[string]func(*supportViewFake){
		"ended":         func(f *supportViewFake) { f.active = ended },
		"expired":       func(f *supportViewFake) { f.active = expired },
		"mismatched id": func(f *supportViewFake) { f.active = supportViewActiveAccess(8, "Bob Jones") },
		"no active":     func(f *supportViewFake) { f.active = nil },
		"role lost": func(f *supportViewFake) {
			f.activeErr = status.Error(codes.PermissionDenied, "caller does not hold the admin role")
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			fake := newSupportViewFake()
			setup(fake)
			app := newSupportViewApp(fake)

			rec := httptest.NewRecorder()
			app.handleSupportViewBoards(rec, supportViewRequestFor("/support/7/boards", map[string]string{"access_id": "7"}))

			assert.Equal(t, http.StatusNotFound, rec.Code)
			assert.NotContains(t, rec.Body.String(), "Target Greenhouse")
			assert.NotContains(t, rec.Body.String(), "Support view:")
			assert.Empty(t, fake.recordedMDs(), "no content read runs for an inactive access")
		})
	}
}

func TestSupportViewBoardDetail_OnlyCurrentOwnerContentAndNoChangeControls(t *testing.T) {
	fake := newSupportViewFake()
	app := newSupportViewApp(fake)

	rec := httptest.NewRecorder()
	app.handleSupportViewBoardDetail(rec, supportViewRequestFor("/support/7/boards/11", map[string]string{
		"access_id": "7",
		"board_id":  "11",
	}))

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	for _, want := range []string{"Support view:", "Bob Jones", "Target Greenhouse", "current-sensor"} {
		assert.Contains(t, body, want)
	}
	for _, forbidden := range []string{
		"Share this board", "Release this board", "Add a chip", "Re-pair", "tab=edit",
		"Third Party Board", "former-owner", "old-sensor", "/notebooks", "Export",
	} {
		assert.NotContains(t, body, forbidden)
	}
	mds := fake.recordedMDs()
	require.NotEmpty(t, mds)
	for _, md := range mds {
		assert.Equal(t, "7", md)
	}
}

func TestSupportViewLivePoll_AttachesMetadata(t *testing.T) {
	fake := newSupportViewFake()
	app := newSupportViewApp(fake)

	rec := httptest.NewRecorder()
	req := supportViewRequestFor("/support/7/boards/11/events", map[string]string{"access_id": "7"})
	r, _, ok := app.supportViewRequest(rec, req)
	require.True(t, ok)

	_, err := app.renderBoardLive(r, func() {}, 11, pages.TabOverview)
	require.NoError(t, err)
	mds := fake.recordedMDs()
	require.NotEmpty(t, mds)
	for _, md := range mds {
		assert.Equal(t, "7", md)
	}
}
