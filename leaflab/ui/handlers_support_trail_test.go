package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// supportTrailFakeAPI answers the owner's support trail RPCs, recording
// whether the list handler marked the trail opened.
type supportTrailFakeAPI struct {
	*fakeLeafLabAPIClient

	trailResp  *leaflabapipb.ListSupportTrailResponse
	trailErr   error
	noticeResp *leaflabapipb.GetSupportNoticeResponse
	noticeErr  error
	markResp   *leaflabapipb.MarkSupportTrailOpenedResponse
	markErr    error
	markCalls  int
}

func (f *supportTrailFakeAPI) ListSupportTrail(context.Context, *leaflabapipb.ListSupportTrailRequest, ...grpc.CallOption) (*leaflabapipb.ListSupportTrailResponse, error) {
	if f.trailErr != nil {
		return nil, f.trailErr
	}
	if f.trailResp == nil {
		return &leaflabapipb.ListSupportTrailResponse{}, nil
	}
	return f.trailResp, nil
}

func (f *supportTrailFakeAPI) GetSupportNotice(context.Context, *leaflabapipb.GetSupportNoticeRequest, ...grpc.CallOption) (*leaflabapipb.GetSupportNoticeResponse, error) {
	if f.noticeErr != nil {
		return nil, f.noticeErr
	}
	if f.noticeResp == nil {
		return &leaflabapipb.GetSupportNoticeResponse{}, nil
	}
	return f.noticeResp, nil
}

// GetSupportNotice lets the shared fake answer the layout notice check every
// signed-in page now makes; tests that care override it via supportTrailFakeAPI.
func (f *fakeLeafLabAPIClient) GetSupportNotice(context.Context, *leaflabapipb.GetSupportNoticeRequest, ...grpc.CallOption) (*leaflabapipb.GetSupportNoticeResponse, error) {
	return &leaflabapipb.GetSupportNoticeResponse{}, nil
}

// The fakes that embed the generated client directly need the same no-notice
// default so page handlers calling supportNotice never hit a nil interface.
func (f *boardDashboardFakeAPIClient) GetSupportNotice(context.Context, *leaflabapipb.GetSupportNoticeRequest, ...grpc.CallOption) (*leaflabapipb.GetSupportNoticeResponse, error) {
	return &leaflabapipb.GetSupportNoticeResponse{}, nil
}

func (f *locationDashboardFakeAPIClient) GetSupportNotice(context.Context, *leaflabapipb.GetSupportNoticeRequest, ...grpc.CallOption) (*leaflabapipb.GetSupportNoticeResponse, error) {
	return &leaflabapipb.GetSupportNoticeResponse{}, nil
}

func (f *fakeCodeClient) GetSupportNotice(context.Context, *leaflabapipb.GetSupportNoticeRequest, ...grpc.CallOption) (*leaflabapipb.GetSupportNoticeResponse, error) {
	return &leaflabapipb.GetSupportNoticeResponse{}, nil
}

func (f *releaseBoardFake) GetSupportNotice(context.Context, *leaflabapipb.GetSupportNoticeRequest, ...grpc.CallOption) (*leaflabapipb.GetSupportNoticeResponse, error) {
	return &leaflabapipb.GetSupportNoticeResponse{}, nil
}

func (f *overlayFakeAPIClient) GetSupportNotice(context.Context, *leaflabapipb.GetSupportNoticeRequest, ...grpc.CallOption) (*leaflabapipb.GetSupportNoticeResponse, error) {
	return &leaflabapipb.GetSupportNoticeResponse{}, nil
}

func (f *setupProposalHandlerFake) GetSupportNotice(context.Context, *leaflabapipb.GetSupportNoticeRequest, ...grpc.CallOption) (*leaflabapipb.GetSupportNoticeResponse, error) {
	return &leaflabapipb.GetSupportNoticeResponse{}, nil
}

func (f *sharingHandlerFake) GetSupportNotice(context.Context, *leaflabapipb.GetSupportNoticeRequest, ...grpc.CallOption) (*leaflabapipb.GetSupportNoticeResponse, error) {
	return &leaflabapipb.GetSupportNoticeResponse{}, nil
}

func (f *recipientSharedBoardFake) GetSupportNotice(context.Context, *leaflabapipb.GetSupportNoticeRequest, ...grpc.CallOption) (*leaflabapipb.GetSupportNoticeResponse, error) {
	return &leaflabapipb.GetSupportNoticeResponse{}, nil
}

func (f *supportTrailFakeAPI) MarkSupportTrailOpened(context.Context, *leaflabapipb.MarkSupportTrailOpenedRequest, ...grpc.CallOption) (*leaflabapipb.MarkSupportTrailOpenedResponse, error) {
	f.markCalls++
	if f.markErr != nil {
		return nil, f.markErr
	}
	if f.markResp == nil {
		return &leaflabapipb.MarkSupportTrailOpenedResponse{}, nil
	}
	return f.markResp, nil
}

func supportTrailAccess(id int64, adminName, reason string, startedAt time.Time, endedAt *time.Time) *leaflabapipb.SupportAccess {
	sa := &leaflabapipb.SupportAccess{
		SupportAccessId:   id,
		AdminUserId:       3,
		AdminDisplayName:  adminName,
		TargetUserId:      7,
		TargetDisplayName: "Owner",
		Reason:            reason,
		StartedAt:         timestamppb.New(startedAt),
		ExpiresAt:         timestamppb.New(startedAt.Add(60 * time.Minute)),
	}
	if endedAt != nil {
		sa.EndedAt = timestamppb.New(*endedAt)
	}
	return sa
}

func TestBuildSupportTrailItemsListsViewsAndEmptyAccesses(t *testing.T) {
	loc := time.FixedZone("TEST", 5*3600)
	started := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	now := started.Add(20 * time.Minute)
	ended := started.Add(15 * time.Minute)
	viewed := started.Add(2 * time.Minute)

	entries := []*leaflabapipb.SupportTrailEntry{
		{
			SupportAccess: supportTrailAccess(21, "Ada Admin", "follow-up", started, nil),
			Views: []*leaflabapipb.SupportAccessView{
				{ViewKind: leaflabapipb.SupportViewKind_SUPPORT_VIEW_KIND_SENSOR, ItemId: 1, Name: "New Sensor", ViewedAt: timestamppb.New(viewed)},
				{ViewKind: leaflabapipb.SupportViewKind_SUPPORT_VIEW_KIND_BOARD, ItemId: 2, Name: "Kept Board", ViewedAt: timestamppb.New(viewed)},
				{ViewKind: leaflabapipb.SupportViewKind_SUPPORT_VIEW_KIND_SENSOR, ItemId: 3, Name: "Second Sensor", ViewedAt: timestamppb.New(viewed)},
				{ViewKind: leaflabapipb.SupportViewKind_SUPPORT_VIEW_KIND_LOCATION, ItemId: 4, Name: "Shed", ViewedAt: timestamppb.New(viewed)},
			},
		},
		{
			SupportAccess: supportTrailAccess(20, "", "diagnose", started, &ended),
		},
	}

	items := buildSupportTrailItems(entries, loc, now)
	require.Len(t, items, 2)

	assert.Equal(t, "Ada Admin", items[0].AdminName)
	assert.Equal(t, "follow-up", items[0].Reason)
	assert.Equal(t, "Wed 1 Apr 2026 14:00 TEST", items[0].Started)
	assert.Equal(t, "Ends Wed 1 Apr 2026 15:00 TEST", items[0].Ended)
	require.Len(t, items[0].Groups, 3)
	assert.Equal(t, "Boards", items[0].Groups[0].Label)
	assert.Equal(t, []string{"Kept Board"}, items[0].Groups[0].Names)
	assert.Equal(t, "Sensors", items[0].Groups[1].Label)
	assert.Equal(t, []string{"New Sensor", "Second Sensor"}, items[0].Groups[1].Names)
	assert.Equal(t, "Locations", items[0].Groups[2].Label)
	assert.Equal(t, []string{"Shed"}, items[0].Groups[2].Names)

	assert.Equal(t, "An admin", items[1].AdminName, "an empty admin name falls back to a plain label")
	assert.Equal(t, "Ended Wed 1 Apr 2026 14:15 TEST", items[1].Ended)
	assert.Empty(t, items[1].Groups, "an access with nothing viewed stays in the list")
}

func TestHandleSupportTrailRendersNewestFirstInOwnerTimeZone(t *testing.T) {
	started := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	newer := started.Add(time.Hour)
	fake := &supportTrailFakeAPI{
		fakeLeafLabAPIClient: &fakeLeafLabAPIClient{
			userSettingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "Asia/Kathmandu"},
		},
		trailResp: &leaflabapipb.ListSupportTrailResponse{
			Entries: []*leaflabapipb.SupportTrailEntry{
				{
					SupportAccess: supportTrailAccess(21, "Newest Admin", "follow-up", newer, nil),
					Views: []*leaflabapipb.SupportAccessView{
						{ViewKind: leaflabapipb.SupportViewKind_SUPPORT_VIEW_KIND_BOARD, ItemId: 1, Name: "Kept Board", ViewedAt: timestamppb.New(newer)},
					},
				},
				{
					SupportAccess: supportTrailAccess(20, "Older Admin", "diagnose", started, nil),
				},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSupportTrail(rec, httptest.NewRequest(http.MethodGet, "/support-trail", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Newest Admin", "follow-up", "Kept Board",
		"Older Admin", "diagnose", "Nothing was viewed.",
		"Wed 1 Apr 2026 14:45 +0545", // 09:00 UTC + 5:45
		"An admin could look but could not change anything.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in the rendered page", want)
		}
	}
	newerIdx := strings.Index(body, "Newest Admin")
	olderIdx := strings.Index(body, "Older Admin")
	if newerIdx < 0 || olderIdx < 0 || newerIdx > olderIdx {
		t.Errorf("newest access should render first (newer at %d, older at %d)", newerIdx, olderIdx)
	}
	assert.Equal(t, 1, fake.markCalls, "opening the list marks the trail opened")
}

func TestHandleSupportTrailShowsEmptyState(t *testing.T) {
	fake := &supportTrailFakeAPI{fakeLeafLabAPIClient: &fakeLeafLabAPIClient{}}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSupportTrail(rec, httptest.NewRequest(http.MethodGet, "/support-trail", nil))

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "No admin has viewed your content.")
	assert.Equal(t, 1, fake.markCalls)
}

func TestHandleSupportTrailLoadFailureRendersErrorWithoutMarkingOpened(t *testing.T) {
	fake := &supportTrailFakeAPI{
		fakeLeafLabAPIClient: &fakeLeafLabAPIClient{},
		trailErr:             status.Error(codes.Internal, "boom"),
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleSupportTrail(rec, httptest.NewRequest(http.MethodGet, "/support-trail", nil))

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Failed to load your support trail.")
	assert.Zero(t, fake.markCalls, "a failed load must not clear the notice")
}

func TestSupportNoticeReportsActiveAccessAndIgnoresFailure(t *testing.T) {
	now := time.Now()
	started := now.Add(-10 * time.Minute)

	active := &supportTrailFakeAPI{
		fakeLeafLabAPIClient: &fakeLeafLabAPIClient{
			userSettingsResp: &leaflabapipb.GetUserSettingsResponse{TimeZone: "UTC"},
		},
		noticeResp: &leaflabapipb.GetSupportNoticeResponse{
			HasNotice: true,
			Entries: []*leaflabapipb.SupportTrailEntry{
				{SupportAccess: supportTrailAccess(1, "Admin", "look", started, nil)},
			},
		},
	}
	notice := (&App{api: &LeafLabClient{api: active}}).supportNotice(context.Background())
	require.NotNil(t, notice)
	assert.True(t, notice.Active)
	assert.NotEmpty(t, notice.EndsAt)

	endedAt := now.Add(-time.Minute)
	ended := &supportTrailFakeAPI{
		fakeLeafLabAPIClient: &fakeLeafLabAPIClient{},
		noticeResp: &leaflabapipb.GetSupportNoticeResponse{
			HasNotice: true,
			Entries: []*leaflabapipb.SupportTrailEntry{
				{SupportAccess: supportTrailAccess(1, "Admin", "look", started, &endedAt)},
			},
		},
	}
	notice = (&App{api: &LeafLabClient{api: ended}}).supportNotice(context.Background())
	require.NotNil(t, notice)
	assert.False(t, notice.Active)

	none := &supportTrailFakeAPI{fakeLeafLabAPIClient: &fakeLeafLabAPIClient{}}
	assert.Nil(t, (&App{api: &LeafLabClient{api: none}}).supportNotice(context.Background()))

	failing := &supportTrailFakeAPI{
		fakeLeafLabAPIClient: &fakeLeafLabAPIClient{},
		noticeErr:            status.Error(codes.Internal, "notice down"),
	}
	assert.Nil(t, (&App{api: &LeafLabClient{api: failing}}).supportNotice(context.Background()),
		"a notice failure is swallowed")
}

func TestHomeShowsSupportNoticeAndSurvivesItsFailure(t *testing.T) {
	now := time.Now()
	started := now.Add(-10 * time.Minute)
	fake := &supportTrailFakeAPI{
		fakeLeafLabAPIClient: &fakeLeafLabAPIClient{},
		noticeResp: &leaflabapipb.GetSupportNoticeResponse{
			HasNotice: true,
			Entries: []*leaflabapipb.SupportTrailEntry{
				{SupportAccess: supportTrailAccess(1, "Admin", "look", started, nil)},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleHome(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	for _, want := range []string{
		`href="/support-trail"`,
		"An admin looked at your content and could change nothing.",
		"This support access is ongoing",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in the rendered home page", want)
		}
	}

	failing := &supportTrailFakeAPI{
		fakeLeafLabAPIClient: &fakeLeafLabAPIClient{},
		noticeErr:            status.Error(codes.Internal, "notice down"),
	}
	app = &App{api: &LeafLabClient{api: failing}}
	rec = httptest.NewRecorder()
	app.handleHome(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "alert-info", "no notice when loading it fails")
}
