package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// householdRecipientRefusal is the API's single refusal message for every bad
// recipient email; the invite form shows it verbatim.
const householdRecipientRefusal = "that email did not match one verified LeafLab account; check the email and have that person sign in on the web once"

// householdHandlerFake is a stateful stand-in for the household RPCs and the
// reads the page handlers make around them. getQueue answers GetHousehold
// call by call when a handler reads before and after a write; otherwise
// household answers every read.
type householdHandlerFake struct {
	leaflabapipb.LeafLabAPIClient

	household *leaflabapipb.GetHouseholdResponse
	getQueue  []*leaflabapipb.GetHouseholdResponse
	getErr    error
	getCalls  int

	createErr   error
	createCalls int

	inviteErr  error
	inviteReqs []string

	respondErr  error
	respondReqs []*leaflabapipb.RespondToInvitationRequest

	removeErr  error
	removeReqs []int64

	cancelErr  error
	cancelReqs []int64

	leaveErr   error
	leaveCalls int
}

func (f *householdHandlerFake) GetHousehold(context.Context, *leaflabapipb.GetHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.GetHouseholdResponse, error) {
	f.getCalls++
	if f.getErr != nil {
		return nil, f.getErr
	}
	if len(f.getQueue) > 0 {
		resp := f.getQueue[0]
		f.getQueue = f.getQueue[1:]
		return resp, nil
	}
	if f.household == nil {
		return &leaflabapipb.GetHouseholdResponse{}, nil
	}
	return f.household, nil
}

func (f *householdHandlerFake) CreateHousehold(context.Context, *leaflabapipb.CreateHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.CreateHouseholdResponse, error) {
	f.createCalls++
	if f.createErr != nil {
		return nil, f.createErr
	}
	return &leaflabapipb.CreateHouseholdResponse{HouseholdId: 9, Since: householdSince()}, nil
}

func (f *householdHandlerFake) InviteToHousehold(_ context.Context, in *leaflabapipb.InviteToHouseholdRequest, _ ...grpc.CallOption) (*leaflabapipb.InviteToHouseholdResponse, error) {
	f.inviteReqs = append(f.inviteReqs, in.GetRecipientEmail())
	if f.inviteErr != nil {
		return nil, f.inviteErr
	}
	return &leaflabapipb.InviteToHouseholdResponse{HouseholdInvitationId: 31, Since: householdSince()}, nil
}

func (f *householdHandlerFake) RespondToInvitation(_ context.Context, in *leaflabapipb.RespondToInvitationRequest, _ ...grpc.CallOption) (*leaflabapipb.RespondToInvitationResponse, error) {
	f.respondReqs = append(f.respondReqs, in)
	if f.respondErr != nil {
		return nil, f.respondErr
	}
	return &leaflabapipb.RespondToInvitationResponse{}, nil
}

func (f *householdHandlerFake) RemoveMember(_ context.Context, in *leaflabapipb.RemoveMemberRequest, _ ...grpc.CallOption) (*leaflabapipb.RemoveMemberResponse, error) {
	f.removeReqs = append(f.removeReqs, in.GetLeaflabUserId())
	if f.removeErr != nil {
		return nil, f.removeErr
	}
	return &leaflabapipb.RemoveMemberResponse{}, nil
}

func (f *householdHandlerFake) CancelInvitation(_ context.Context, in *leaflabapipb.CancelInvitationRequest, _ ...grpc.CallOption) (*leaflabapipb.CancelInvitationResponse, error) {
	f.cancelReqs = append(f.cancelReqs, in.GetHouseholdInvitationId())
	if f.cancelErr != nil {
		return nil, f.cancelErr
	}
	return &leaflabapipb.CancelInvitationResponse{}, nil
}

func (f *householdHandlerFake) LeaveHousehold(context.Context, *leaflabapipb.LeaveHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.LeaveHouseholdResponse, error) {
	f.leaveCalls++
	if f.leaveErr != nil {
		return nil, f.leaveErr
	}
	return &leaflabapipb.LeaveHouseholdResponse{}, nil
}

func (f *householdHandlerFake) GetSupportNotice(context.Context, *leaflabapipb.GetSupportNoticeRequest, ...grpc.CallOption) (*leaflabapipb.GetSupportNoticeResponse, error) {
	return &leaflabapipb.GetSupportNoticeResponse{}, nil
}

// GetHousehold lets the shared fake answer the home page's pending-invitation
// check every signed-in home render now makes; tests that care use
// householdHandlerFake.
func (f *fakeLeafLabAPIClient) GetHousehold(context.Context, *leaflabapipb.GetHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.GetHouseholdResponse, error) {
	return &leaflabapipb.GetHouseholdResponse{}, nil
}

// The fakes that embed the generated client directly need the same
// no-invitation default so page handlers calling GetHousehold never hit a nil
// interface.
func (f *boardDashboardFakeAPIClient) GetHousehold(context.Context, *leaflabapipb.GetHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.GetHouseholdResponse, error) {
	return &leaflabapipb.GetHouseholdResponse{}, nil
}

func (f *locationDashboardFakeAPIClient) GetHousehold(context.Context, *leaflabapipb.GetHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.GetHouseholdResponse, error) {
	return &leaflabapipb.GetHouseholdResponse{}, nil
}

func (f *fakeCodeClient) GetHousehold(context.Context, *leaflabapipb.GetHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.GetHouseholdResponse, error) {
	return &leaflabapipb.GetHouseholdResponse{}, nil
}

func (f *releaseBoardFake) GetHousehold(context.Context, *leaflabapipb.GetHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.GetHouseholdResponse, error) {
	return &leaflabapipb.GetHouseholdResponse{}, nil
}

func (f *overlayFakeAPIClient) GetHousehold(context.Context, *leaflabapipb.GetHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.GetHouseholdResponse, error) {
	return &leaflabapipb.GetHouseholdResponse{}, nil
}

func (f *setupProposalHandlerFake) GetHousehold(context.Context, *leaflabapipb.GetHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.GetHouseholdResponse, error) {
	return &leaflabapipb.GetHouseholdResponse{}, nil
}

func (f *sharingHandlerFake) GetHousehold(context.Context, *leaflabapipb.GetHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.GetHouseholdResponse, error) {
	if f.householdErr != nil {
		return nil, f.householdErr
	}
	if f.householdResp != nil {
		return f.householdResp, nil
	}
	return &leaflabapipb.GetHouseholdResponse{}, nil
}

func (f *recipientSharedBoardFake) GetHousehold(context.Context, *leaflabapipb.GetHouseholdRequest, ...grpc.CallOption) (*leaflabapipb.GetHouseholdResponse, error) {
	return &leaflabapipb.GetHouseholdResponse{}, nil
}

func householdSince() *timestamppb.Timestamp {
	return timestamppb.New(time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC))
}

func newHouseholdApp(fake *householdHandlerFake) *App {
	return &App{api: &LeafLabClient{api: fake}}
}

func newHouseholdPostRequest(path string, htmx bool) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, nil)
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	return req
}

func newHouseholdInviteRequest(email string, htmx bool) *http.Request {
	form := url.Values{"recipient_email": {email}}
	req := httptest.NewRequest(http.MethodPost, "/household/invitations", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	return req
}

func newHouseholdRespondRequest(action, invitationID string, htmx bool, hxTarget string) *http.Request {
	req := newHouseholdPostRequest("/household/invitations/"+invitationID+"/"+action, htmx)
	req.SetPathValue("invitation_id", invitationID)
	if hxTarget != "" {
		req.Header.Set("HX-Target", hxTarget)
	}
	return req
}

func newHouseholdMemberRemoveRequest(userID string, htmx bool) *http.Request {
	req := newHouseholdPostRequest("/household/members/"+userID+"/remove", htmx)
	req.SetPathValue("user_id", userID)
	return req
}

func newHouseholdCancelRequest(invitationID string, htmx bool) *http.Request {
	req := newHouseholdPostRequest("/household/invitations/"+invitationID+"/cancel", htmx)
	req.SetPathValue("invitation_id", invitationID)
	return req
}

func householdManagerState() *leaflabapipb.GetHouseholdResponse {
	return &leaflabapipb.GetHouseholdResponse{
		HasHousehold:       true,
		HouseholdId:        9,
		ManagerDisplayName: "Alice",
		CallerIsManager:    true,
		Members: []*leaflabapipb.HouseholdMember{
			{LeaflabUserId: 1, DisplayName: "Alice", IsManager: true, Since: householdSince()},
			{LeaflabUserId: 2, DisplayName: "Bob", IsManager: false, Since: householdSince()},
		},
		Invitations: []*leaflabapipb.HouseholdInvitation{
			{HouseholdInvitationId: 31, HouseholdId: 9, InviteeDisplayName: "Carol", InviterDisplayName: "Alice", Since: householdSince()},
		},
	}
}

func householdMemberState() *leaflabapipb.GetHouseholdResponse {
	state := householdManagerState()
	state.CallerIsManager = false
	state.Invitations = nil
	return state
}

func householdPendingInviteState() *leaflabapipb.GetHouseholdResponse {
	return &leaflabapipb.GetHouseholdResponse{
		OwnInvitation: &leaflabapipb.HouseholdInvitation{
			HouseholdInvitationId: 41,
			HouseholdId:           9,
			InviteeDisplayName:    "Bob",
			InviterDisplayName:    "Alice",
			Since:                 householdSince(),
		},
	}
}

func assertHouseholdBodyContains(t *testing.T, body string, wants []string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
}

// TestHouseholdPage_NoHouseholdOffersCreate covers the no-household empty
// state: the create form, and no member, invitation or leave sections.
func TestHouseholdPage_NoHouseholdOffersCreate(t *testing.T) {
	app := newHouseholdApp(&householdHandlerFake{})

	rec := httptest.NewRecorder()
	app.handleHousehold(rec, httptest.NewRequest(http.MethodGet, "/household", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /household status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"Start a household", `action="/household/create"`, `hx-target="#household-content"`, "Create household",
	})
	for _, unwanted := range []string{`id="household-members"`, `id="household-invitations"`, `id="household-leave"`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("no-household page must not show %q", unwanted)
		}
	}
}

// TestHouseholdPage_ManagerSeesMembersInvitationsAndDissolveWarning covers
// the manager's view: members by name with the manager badged, the pending
// invitations with cancel, the invite form, the remove control, and the
// leave danger zone warning that leaving dissolves the household.
func TestHouseholdPage_ManagerSeesMembersInvitationsAndDissolveWarning(t *testing.T) {
	app := newHouseholdApp(&householdHandlerFake{household: householdManagerState()})

	rec := httptest.NewRecorder()
	app.handleHousehold(rec, httptest.NewRequest(http.MethodGet, "/household", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"Managed by Alice.", "Alice", "Bob", "Manager", "Member", "2027-01-02",
		`action="/household/invitations/31/cancel"`, "Cancel invitation", "hx-confirm",
		"Carol", `hx-post="/household/invitations"`, `name="recipient_email"`,
		`action="/household/members/2/remove"`, "Remove",
		`action="/household/leave"`, "Leave and dissolve household",
		"Leaving dissolves the household for everyone.",
		"Leaving dissolves it and removes every member.",
	})
	if strings.Contains(body, `action="/household/members/1/remove"`) {
		t.Errorf("the manager must not have a remove control for themselves")
	}
}

// TestHouseholdPage_MemberSeesNamesAndManagerButNoManagerControls covers a
// non-manager member: names and who manages, no invite form, no pending
// invitations list, no remove controls, and the plain leave wording.
func TestHouseholdPage_MemberSeesNamesAndManagerButNoManagerControls(t *testing.T) {
	app := newHouseholdApp(&householdHandlerFake{household: householdMemberState()})

	rec := httptest.NewRecorder()
	app.handleHousehold(rec, httptest.NewRequest(http.MethodGet, "/household", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"Managed by Alice.", "Alice", "Bob", "Manager", "Member",
		`action="/household/leave"`, "Leave household",
		"Leaving ends your access to what this household has shared.",
	})
	for _, unwanted := range []string{
		`action="/household/invitations"`, `name="recipient_email"`,
		`id="household-invitations"`, "/remove", "Leaving dissolves",
	} {
		if strings.Contains(body, unwanted) {
			t.Errorf("member page must not contain %q", unwanted)
		}
	}
}

// TestHouseholdPage_InviteeSeesInviterAndAcceptOrDecline covers the invitee's
// own pending invitation on the household page: who invited them, what
// accepting means and both controls.
func TestHouseholdPage_InviteeSeesInviterAndAcceptOrDecline(t *testing.T) {
	app := newHouseholdApp(&householdHandlerFake{household: householdPendingInviteState()})

	rec := httptest.NewRecorder()
	app.handleHousehold(rec, httptest.NewRequest(http.MethodGet, "/household", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"Alice invited you to their household",
		"you see what others in the household choose to share and may help run shared boards",
		"Nothing of yours is shared unless you share it.",
		`action="/household/invitations/41/accept"`, "Accept invitation",
		`action="/household/invitations/41/decline"`, "Decline",
	})
}

// TestHouseholdPage_LoadErrorShowsAlert covers a non-Unathenticated
// GetHousehold failure: the page still renders inside the shell with an
// alert and none of the household sections.
func TestHouseholdPage_LoadErrorShowsAlert(t *testing.T) {
	app := newHouseholdApp(&householdHandlerFake{getErr: status.Error(codes.Internal, "boom")})

	rec := httptest.NewRecorder()
	app.handleHousehold(rec, httptest.NewRequest(http.MethodGet, "/household", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{"Could not load your household. Try again.", "alert-error"})
	if strings.Contains(body, `id="household-members"`) || strings.Contains(body, `id="household-create"`) {
		t.Errorf("load failure must not render the household sections")
	}
}

// TestHouseholdCreate_Success_SwapsContent covers creating a household: the
// RPC runs and the fragment carries the fresh manager state and the notice.
func TestHouseholdCreate_Success_SwapsContent(t *testing.T) {
	fake := &householdHandlerFake{household: householdManagerState()}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleCreateHousehold(rec, newHouseholdPostRequest("/household/create", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if fake.createCalls != 1 {
		t.Fatalf("CreateHousehold calls = %d, want 1", fake.createCalls)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		`id="household-content"`, "alert-success", "Household created. You manage it.",
		`id="household-members"`, "Managed by Alice.", "Leave and dissolve household",
	})
	if strings.Contains(body, "alert-error") {
		t.Errorf("successful create must not show an error")
	}
}

// TestHouseholdCreate_AlreadyInHouseholdShowsError covers the API's
// AlreadyExists refusal on create.
func TestHouseholdCreate_AlreadyInHouseholdShowsError(t *testing.T) {
	fake := &householdHandlerFake{
		household: householdManagerState(),
		createErr: status.Error(codes.AlreadyExists, "you are already in a household"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleCreateHousehold(rec, newHouseholdPostRequest("/household/create", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{"alert-error", "You are already in a household."})
	if strings.Contains(body, "alert-success") {
		t.Errorf("refused create must not show a success notice")
	}
}

// TestHouseholdCreate_NonHTMXRedirectsWithOutcome covers the no-JS form post.
func TestHouseholdCreate_NonHTMXRedirectsWithOutcome(t *testing.T) {
	rec := httptest.NewRecorder()
	newHouseholdApp(&householdHandlerFake{}).handleCreateHousehold(rec, newHouseholdPostRequest("/household/create", false))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, "/household?success=") {
		t.Errorf("Location = %q, want /household with success", got)
	}
}

// TestHouseholdInvite_SuccessShowsPendingInvitation covers the manager's
// invite happy path: the trimmed email goes to the API, the fresh pending
// invitation list shows the invitee and the notice names the address.
func TestHouseholdInvite_SuccessShowsPendingInvitation(t *testing.T) {
	fake := &householdHandlerFake{household: householdManagerState()}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleInviteToHousehold(rec, newHouseholdInviteRequest("  carol@example.com ", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if len(fake.inviteReqs) != 1 || fake.inviteReqs[0] != "carol@example.com" {
		t.Fatalf("InviteToHousehold requests = %v, want one trimmed address", fake.inviteReqs)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"alert-success", "Invitation sent to carol@example.com.",
		"Carol", `action="/household/invitations/31/cancel"`,
	})
	if strings.Contains(body, "alert-error") {
		t.Errorf("successful invite must not show an error")
	}
}

// TestHouseholdInvite_RefusalShowsSingleMessage covers the API's single
// refusal message: shown verbatim in an alert, no success notice, and the
// typed address stays in the field.
func TestHouseholdInvite_RefusalShowsSingleMessage(t *testing.T) {
	fake := &householdHandlerFake{
		household: householdManagerState(),
		inviteErr: status.Error(codes.InvalidArgument, householdRecipientRefusal),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleInviteToHousehold(rec, newHouseholdInviteRequest("nobody@example.com", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"alert-error", householdRecipientRefusal, `value="nobody@example.com"`,
	})
	if strings.Contains(body, "alert-success") {
		t.Errorf("refused invite must not show a success notice")
	}
}

// TestHouseholdInvite_AlreadyInHouseholdShowsApiMessage covers the
// AlreadyExists refusal for an invitee who already belongs to a household.
func TestHouseholdInvite_AlreadyInHouseholdShowsApiMessage(t *testing.T) {
	fake := &householdHandlerFake{
		household: householdManagerState(),
		inviteErr: status.Error(codes.AlreadyExists, "that person is already in a household"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleInviteToHousehold(rec, newHouseholdInviteRequest("carol@example.com", true))

	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{"alert-error", "that person is already in a household"})
}

// TestHouseholdInvite_EmptyEmailIsRefusedWithoutCallingApi covers an empty
// email post: inline error, no RPC.
func TestHouseholdInvite_EmptyEmailIsRefusedWithoutCallingApi(t *testing.T) {
	fake := &householdHandlerFake{household: householdManagerState()}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleInviteToHousehold(rec, newHouseholdInviteRequest("   ", true))

	if len(fake.inviteReqs) != 0 {
		t.Fatalf("InviteToHousehold must not be called for an empty email, got %v", fake.inviteReqs)
	}
	assertHouseholdBodyContains(t, rec.Body.String(), []string{
		"alert-error", "Enter the sign-in email of the person you want to invite.",
	})
}

// TestHouseholdInvite_NonHTMXRedirectsWithOutcome covers the no-JS invite:
// success carries the notice, a refusal carries the API message.
func TestHouseholdInvite_NonHTMXRedirectsWithOutcome(t *testing.T) {
	rec := httptest.NewRecorder()
	newHouseholdApp(&householdHandlerFake{}).handleInviteToHousehold(rec, newHouseholdInviteRequest("carol@example.com", false))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("success redirect status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, "/household?success=") {
		t.Errorf("success Location = %q, want /household with success", got)
	}

	rec = httptest.NewRecorder()
	refuse := &householdHandlerFake{inviteErr: status.Error(codes.InvalidArgument, householdRecipientRefusal)}
	newHouseholdApp(refuse).handleInviteToHousehold(rec, newHouseholdInviteRequest("nobody@example.com", false))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("refusal redirect status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, "/household?error=") || !strings.Contains(got, "check+the+email") {
		t.Errorf("refusal Location = %q, want /household with the refusal", got)
	}
}

// TestHouseholdPage_ShowsOutcomeFromQuery covers the no-JS redirect landing:
// the page reads the success and error messages from the query.
func TestHouseholdPage_ShowsOutcomeFromQuery(t *testing.T) {
	app := newHouseholdApp(&householdHandlerFake{household: householdMemberState()})

	rec := httptest.NewRecorder()
	app.handleHousehold(rec, httptest.NewRequest(http.MethodGet, "/household?success=Invitation+cancelled.", nil))
	assertHouseholdBodyContains(t, rec.Body.String(), []string{"alert-success", "Invitation cancelled."})

	rec = httptest.NewRecorder()
	app.handleHousehold(rec, httptest.NewRequest(http.MethodGet, "/household?error=That+invitation+is+no+longer+open.", nil))
	assertHouseholdBodyContains(t, rec.Body.String(), []string{"alert-error", "That invitation is no longer open."})
}

// TestHouseholdAccept_SwapsInHouseholdAndPrivacyNotice covers accepting on
// the household page: RespondToInvitation accepts, and the fresh content
// says the accepted member's own boards stay private until they share them.
func TestHouseholdAccept_SwapsInHouseholdAndPrivacyNotice(t *testing.T) {
	fake := &householdHandlerFake{household: householdMemberState()}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRespondToInvitation(rec, newHouseholdRespondRequest("accept", "41", true, ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if len(fake.respondReqs) != 1 {
		t.Fatalf("RespondToInvitation calls = %d, want 1", len(fake.respondReqs))
	}
	if got := fake.respondReqs[0]; got.GetHouseholdInvitationId() != 41 || !got.GetAccept() {
		t.Errorf("RespondToInvitation request = %+v, want invitation 41 accepted", got)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"alert-success", "You joined the household. Your own boards stay private until you share them.",
		`id="household-members"`, "Managed by Alice.",
	})
	if strings.Contains(body, `id="household-invitation"`) {
		t.Errorf("accepted invitation must no longer be offered")
	}
}

// TestHouseholdDecline_SwapsToCreateForm covers declining on the household
// page: RespondToInvitation declines and the fresh content offers creating a
// household again.
func TestHouseholdDecline_SwapsToCreateForm(t *testing.T) {
	fake := &householdHandlerFake{}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRespondToInvitation(rec, newHouseholdRespondRequest("decline", "41", true, ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if len(fake.respondReqs) != 1 || fake.respondReqs[0].GetAccept() {
		t.Fatalf("RespondToInvitation requests = %v, want one decline", fake.respondReqs)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"alert-success", "Invitation declined.", "Start a household", `id="household-create"`,
	})
	if strings.Contains(body, `id="household-invitation"`) {
		t.Errorf("declined invitation must no longer be offered")
	}
}

// TestHouseholdAccept_AlreadyInHouseholdShowsError covers the accept refusal
// for a caller already in another household.
func TestHouseholdAccept_AlreadyInHouseholdShowsError(t *testing.T) {
	fake := &householdHandlerFake{
		household:  householdMemberState(),
		respondErr: status.Error(codes.AlreadyExists, "you are already in a household"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRespondToInvitation(rec, newHouseholdRespondRequest("accept", "41", true, ""))

	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{"alert-error", "You are already in a household."})
	if strings.Contains(body, "alert-success") {
		t.Errorf("refused accept must not show a success notice")
	}
}

// TestHouseholdRespond_NotFoundShowsError covers answering an invitation the
// API no longer honours.
func TestHouseholdRespond_NotFoundShowsError(t *testing.T) {
	fake := &householdHandlerFake{
		respondErr: status.Error(codes.NotFound, "household invitation not found"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRespondToInvitation(rec, newHouseholdRespondRequest("accept", "41", true, ""))

	assertHouseholdBodyContains(t, rec.Body.String(), []string{"alert-error", "That invitation is no longer open."})
}

// TestHomeBanner_AcceptSwapsToJoinedOutcome covers accepting from the home
// page banner: the banner swaps for the outcome saying the new member's own
// boards stay private until they share them, with a link into the household.
func TestHomeBanner_AcceptSwapsToJoinedOutcome(t *testing.T) {
	fake := &householdHandlerFake{}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRespondToInvitation(rec, newHouseholdRespondRequest("accept", "41", true, "household-invitation-banner"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if len(fake.respondReqs) != 1 || !fake.respondReqs[0].GetAccept() {
		t.Fatalf("RespondToInvitation requests = %v, want one accept", fake.respondReqs)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		`id="household-invitation-banner"`, "You joined the household",
		"Your own boards stay private until you share them.", `href="/household"`,
	})
	if strings.Contains(body, `id="household-content"`) || strings.Contains(body, "Accept invitation") {
		t.Errorf("banner outcome must not render the household page or the pending invitation")
	}
}

// TestHomeBanner_DeclineSwapsToDeclinedOutcome covers declining from the
// home page banner.
func TestHomeBanner_DeclineSwapsToDeclinedOutcome(t *testing.T) {
	fake := &householdHandlerFake{}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRespondToInvitation(rec, newHouseholdRespondRequest("decline", "41", true, "household-invitation-banner"))

	if len(fake.respondReqs) != 1 || fake.respondReqs[0].GetAccept() {
		t.Fatalf("RespondToInvitation requests = %v, want one decline", fake.respondReqs)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{`id="household-invitation-banner"`, "Invitation declined", "You did not join the household."})
	if strings.Contains(body, "Accept invitation") {
		t.Errorf("declined outcome must not offer the pending invitation again")
	}
}

// TestHomeBanner_AcceptRefusalKeepsBannerWithError covers a refused answer
// from the home page: the still-pending invitation is re-rendered with the
// error inline so the invitee can try again.
func TestHomeBanner_AcceptRefusalKeepsBannerWithError(t *testing.T) {
	fake := &householdHandlerFake{
		household:  householdPendingInviteState(),
		respondErr: status.Error(codes.AlreadyExists, "you are already in a household"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRespondToInvitation(rec, newHouseholdRespondRequest("accept", "41", true, "household-invitation-banner"))

	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"Alice invited you to their household", "alert-error", "You are already in a household.",
		`action="/household/invitations/41/accept"`, "Accept invitation", "Decline",
	})
	if strings.Contains(body, "alert-success") {
		t.Errorf("refused accept must not show a success notice")
	}
}

// TestHouseholdRespond_NonHTMXRedirectsToHousehold covers the no-JS accept
// from either page: it lands on /household with the success notice.
func TestHouseholdRespond_NonHTMXRedirectsToHousehold(t *testing.T) {
	rec := httptest.NewRecorder()
	newHouseholdApp(&householdHandlerFake{}).handleRespondToInvitation(rec, newHouseholdRespondRequest("accept", "41", false, ""))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, "/household?success=") {
		t.Errorf("Location = %q, want /household with success", got)
	}
}

// TestHouseholdRemoveMember_RemovesAndRefreshes covers the manager removing a
// member: RemoveMember runs with that user's id and the fresh members list no
// longer offers them.
func TestHouseholdRemoveMember_RemovesAndRefreshes(t *testing.T) {
	after := householdManagerState()
	after.Members = after.Members[:1]
	fake := &householdHandlerFake{household: after}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRemoveHouseholdMember(rec, newHouseholdMemberRemoveRequest("2", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if len(fake.removeReqs) != 1 || fake.removeReqs[0] != 2 {
		t.Fatalf("RemoveMember requests = %v, want one for user 2", fake.removeReqs)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"alert-success", "Member removed from your household.", `id="household-members"`, "Alice",
	})
	if strings.Contains(body, "Bob") {
		t.Errorf("removed member must not be listed")
	}
}

// TestHouseholdRemoveMember_NotManagerShowsError covers a non-manager remove
// attempt: clear message, and the members list stays.
func TestHouseholdRemoveMember_NotManagerShowsError(t *testing.T) {
	fake := &householdHandlerFake{
		household: householdManagerState(),
		removeErr: status.Error(codes.PermissionDenied, "only the household manager can remove a member"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRemoveHouseholdMember(rec, newHouseholdMemberRemoveRequest("2", true))

	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"alert-error", "Only the household manager can remove a member.", "Bob",
	})
}

// TestHouseholdRemoveMember_ManagerCannotBeRemoved covers the API's refusal
// to remove the manager: the message says leaving dissolves the household.
func TestHouseholdRemoveMember_ManagerCannotBeRemoved(t *testing.T) {
	fake := &householdHandlerFake{
		household: householdManagerState(),
		removeErr: status.Error(codes.FailedPrecondition, "the household manager cannot be removed; the manager leaving dissolves the household"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRemoveHouseholdMember(rec, newHouseholdMemberRemoveRequest("1", true))

	assertHouseholdBodyContains(t, rec.Body.String(), []string{
		"alert-error", "The household manager cannot be removed. Leaving dissolves the household.",
	})
}

// TestHouseholdCancelInvitation_CancelsAndRefreshes covers cancelling a
// pending invitation: CancelInvitation runs with its id and the fresh pending
// list is empty.
func TestHouseholdCancelInvitation_CancelsAndRefreshes(t *testing.T) {
	after := householdManagerState()
	after.Invitations = nil
	fake := &householdHandlerFake{household: after}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleCancelHouseholdInvitation(rec, newHouseholdCancelRequest("31", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if len(fake.cancelReqs) != 1 || fake.cancelReqs[0] != 31 {
		t.Fatalf("CancelInvitation requests = %v, want one for invitation 31", fake.cancelReqs)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"alert-success", "Invitation cancelled.", "No pending invitations",
	})
	if strings.Contains(body, "Carol") {
		t.Errorf("cancelled invitation must not be listed")
	}
}

// TestHouseholdCancelInvitation_NotFoundShowsError covers cancelling an
// invitation the API no longer holds.
func TestHouseholdCancelInvitation_NotFoundShowsError(t *testing.T) {
	fake := &householdHandlerFake{
		household: householdManagerState(),
		cancelErr: status.Error(codes.NotFound, "household invitation not found"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleCancelHouseholdInvitation(rec, newHouseholdCancelRequest("31", true))

	assertHouseholdBodyContains(t, rec.Body.String(), []string{"alert-error", "That invitation is no longer open."})
}

// TestHouseholdLeave_MemberLeaves covers a non-manager leaving: LeaveHousehold
// runs and the fresh page offers creating a household again.
func TestHouseholdLeave_MemberLeaves(t *testing.T) {
	fake := &householdHandlerFake{
		getQueue: []*leaflabapipb.GetHouseholdResponse{householdMemberState(), {}},
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleLeaveHousehold(rec, newHouseholdPostRequest("/household/leave", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if fake.leaveCalls != 1 {
		t.Fatalf("LeaveHousehold calls = %d, want 1", fake.leaveCalls)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{"alert-success", "You left the household.", "Start a household"})
	if strings.Contains(body, "dissolved") {
		t.Errorf("a member leaving must not claim the household was dissolved")
	}
}

// TestHouseholdLeave_ManagerDissolvesHousehold covers the manager leaving:
// the page says the household was dissolved, and the danger zone warned
// before confirming that leaving dissolves it for everyone.
func TestHouseholdLeave_ManagerDissolvesHousehold(t *testing.T) {
	fake := &householdHandlerFake{
		getQueue: []*leaflabapipb.GetHouseholdResponse{householdManagerState(), {}},
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleLeaveHousehold(rec, newHouseholdPostRequest("/household/leave", true))

	if fake.leaveCalls != 1 {
		t.Fatalf("LeaveHousehold calls = %d, want 1", fake.leaveCalls)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{"alert-success", "The household was dissolved.", "Start a household"})
}

// TestHouseholdLeave_RefusedShowsError covers LeaveHousehold's refusal for a
// caller who is not in a household.
func TestHouseholdLeave_RefusedShowsError(t *testing.T) {
	fake := &householdHandlerFake{
		getQueue: []*leaflabapipb.GetHouseholdResponse{{}, {}},
		leaveErr: status.Error(codes.FailedPrecondition, "you are not in a household"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleLeaveHousehold(rec, newHouseholdPostRequest("/household/leave", true))

	assertHouseholdBodyContains(t, rec.Body.String(), []string{"alert-error", "You are not in a household."})
}

// TestHouseholdLeave_NonHTMXRedirectsWithOutcome covers the no-JS leave.
func TestHouseholdLeave_NonHTMXRedirectsWithOutcome(t *testing.T) {
	fake := &householdHandlerFake{getQueue: []*leaflabapipb.GetHouseholdResponse{householdMemberState(), {}}}
	rec := httptest.NewRecorder()
	newHouseholdApp(fake).handleLeaveHousehold(rec, newHouseholdPostRequest("/household/leave", false))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, "/household?success=") {
		t.Errorf("Location = %q, want /household with success", got)
	}
}

// TestHousehold_UnauthenticatedRedirectsToLogin covers an API Unauthenticated
// answer on a page read and on a write: the existing re-authenticate path.
func TestHousehold_UnauthenticatedRedirectsToLogin(t *testing.T) {
	getApp := newHouseholdApp(&householdHandlerFake{getErr: status.Error(codes.Unauthenticated, "expired")})
	rec := httptest.NewRecorder()
	getApp.handleHousehold(rec, httptest.NewRequest(http.MethodGet, "/household", nil))
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/auth/login") {
		t.Errorf("GET /household unauthenticated = %d %q, want a 303 to /auth/login", rec.Code, rec.Header().Get("Location"))
	}

	createApp := newHouseholdApp(&householdHandlerFake{createErr: status.Error(codes.Unauthenticated, "expired")})
	rec = httptest.NewRecorder()
	createApp.handleCreateHousehold(rec, newHouseholdPostRequest("/household/create", true))
	if rec.Code != http.StatusUnauthorized || !strings.HasPrefix(rec.Header().Get("HX-Redirect"), "/auth/login") {
		t.Errorf("create unauthenticated = %d %q, want HX-Redirect to /auth/login", rec.Code, rec.Header().Get("HX-Redirect"))
	}
}

// TestHousehold_MalformedIDsNotFound covers malformed path ids on every
// write that takes one.
func TestHousehold_MalformedIDsNotFound(t *testing.T) {
	app := newHouseholdApp(&householdHandlerFake{})

	cases := []struct {
		name    string
		handler func(http.ResponseWriter, *http.Request)
		req     *http.Request
	}{
		{"accept malformed", app.handleRespondToInvitation, newHouseholdRespondRequest("accept", "abc", true, "")},
		{"decline malformed", app.handleRespondToInvitation, newHouseholdRespondRequest("decline", "abc", true, "")},
		{"respond bad action", app.handleRespondToInvitation, newHouseholdRespondRequest("cancel", "41", true, "")},
		{"cancel malformed", app.handleCancelHouseholdInvitation, newHouseholdCancelRequest("abc", true)},
		{"remove malformed", app.handleRemoveHouseholdMember, newHouseholdMemberRemoveRequest("abc", true)},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		tc.handler(rec, tc.req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want %d", tc.name, rec.Code, http.StatusNotFound)
		}
	}
}

// TestHouseholdAction_RefreshFailureShowsLoadError covers a failed
// GetHousehold after a successful write: the fragment only carries the load
// alert instead of pretending the caller has no household.
func TestHouseholdAction_RefreshFailureShowsLoadError(t *testing.T) {
	fake := &householdHandlerFake{getErr: status.Error(codes.Internal, "read down")}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleCreateHousehold(rec, newHouseholdPostRequest("/household/create", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{`id="household-content"`, "Could not load your household. Try again."})
	if strings.Contains(body, `id="household-create"`) {
		t.Errorf("refresh failure must not show the no-household create form")
	}
}

// TestHomePage_InvitationBannerOnlyToInvitee covers the home page banner: a
// signed-in user with their own pending invitation sees the sender, what
// accepting means and both controls; a user with no invitation, or already in
// a household, sees no banner.
func TestHomePage_InvitationBannerOnlyToInvitee(t *testing.T) {
	invited := newHouseholdApp(&householdHandlerFake{household: householdPendingInviteState()})
	rec := httptest.NewRecorder()
	invited.handleHome(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("invitee home status = %d, want %d", rec.Code, http.StatusOK)
	}
	assertHouseholdBodyContains(t, rec.Body.String(), []string{
		`id="household-invitation-banner"`, "Alice invited you to their household",
		"you see what others in the household choose to share and may help run shared boards",
		"Nothing of yours is shared unless you share it.",
		`action="/household/invitations/41/accept"`, "Accept invitation",
		`action="/household/invitations/41/decline"`, "Decline",
	})

	for name, fake := range map[string]*householdHandlerFake{
		"no invitation": {},
		"in household":  {household: householdMemberState()},
		"load failed":   {getErr: status.Error(codes.Internal, "read down")},
	} {
		app := newHouseholdApp(fake)
		rec := httptest.NewRecorder()
		app.handleHome(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: home status = %d, want %d", name, rec.Code, http.StatusOK)
		}
		body := rec.Body.String()
		if strings.Contains(body, `id="household-invitation-banner"`) || strings.Contains(body, "invited you to their household") {
			t.Errorf("%s: home must not show an invitation banner", name)
		}
		if !strings.Contains(body, "Welcome to LeafLab") {
			t.Errorf("%s: home page still renders", name)
		}
	}
}

// TestHomeBanner_DeclineRefusalKeepsBannerWithError covers a refused decline
// from the home page: the still-pending invitation stays with the error
// inline so the invitee can answer again.
func TestHomeBanner_DeclineRefusalKeepsBannerWithError(t *testing.T) {
	fake := &householdHandlerFake{
		household:  householdPendingInviteState(),
		respondErr: status.Error(codes.NotFound, "household invitation not found"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRespondToInvitation(rec, newHouseholdRespondRequest("decline", "41", true, "household-invitation-banner"))

	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		"Alice invited you to their household", "alert-error", "That invitation is no longer open.",
		`action="/household/invitations/41/accept"`, "Accept invitation", "Decline",
	})
	if strings.Contains(body, "alert-success") {
		t.Errorf("refused decline must not show a success notice")
	}
}

// TestHomeBanner_AcceptRefusalWhenInvitationGoneShowsNotAccepted covers a
// refused accept where the fresh read no longer offers the invitation: the
// banner is replaced by the not-accepted outcome carrying the error.
func TestHomeBanner_AcceptRefusalWhenInvitationGoneShowsNotAccepted(t *testing.T) {
	fake := &householdHandlerFake{
		household:  &leaflabapipb.GetHouseholdResponse{},
		respondErr: status.Error(codes.NotFound, "household invitation not found"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRespondToInvitation(rec, newHouseholdRespondRequest("accept", "41", true, "household-invitation-banner"))

	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		`id="household-invitation-banner"`, "Invitation not accepted",
		"That invitation is no longer open.",
	})
	if strings.Contains(body, "Accept invitation") {
		t.Errorf("gone invitation must not be offered again")
	}
}

// TestHomeBanner_DeclineRefusalWhenInvitationGoneShowsNotDeclined covers the
// same fallback for a refused decline.
func TestHomeBanner_DeclineRefusalWhenInvitationGoneShowsNotDeclined(t *testing.T) {
	fake := &householdHandlerFake{
		household:  &leaflabapipb.GetHouseholdResponse{},
		respondErr: status.Error(codes.NotFound, "household invitation not found"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleRespondToInvitation(rec, newHouseholdRespondRequest("decline", "41", true, "household-invitation-banner"))

	body := rec.Body.String()
	assertHouseholdBodyContains(t, body, []string{
		`id="household-invitation-banner"`, "Invitation not declined",
		"That invitation is no longer open.",
	})
	if strings.Contains(body, "Decline") && strings.Contains(body, `action="/household/invitations/41/decline"`) {
		t.Errorf("gone invitation must not be offered again")
	}
}

// TestHouseholdCancelInvitation_NotManagerShowsError covers a non-manager
// cancel attempt: clear message, pending invitation stays listed.
func TestHouseholdCancelInvitation_NotManagerShowsError(t *testing.T) {
	fake := &householdHandlerFake{
		household: householdManagerState(),
		cancelErr: status.Error(codes.PermissionDenied, "only the household manager can cancel an invitation"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleCancelHouseholdInvitation(rec, newHouseholdCancelRequest("31", true))

	assertHouseholdBodyContains(t, rec.Body.String(), []string{
		"alert-error", "Only the household manager can cancel an invitation.", "Carol",
	})
}

// TestHouseholdCreate_UnavailableShowsError covers CreateHousehold's
// FailedPrecondition answer: households are not available right now.
func TestHouseholdCreate_UnavailableShowsError(t *testing.T) {
	fake := &householdHandlerFake{
		createErr: status.Error(codes.FailedPrecondition, "households are not available"),
	}
	app := newHouseholdApp(fake)

	rec := httptest.NewRecorder()
	app.handleCreateHousehold(rec, newHouseholdPostRequest("/household/create", true))

	assertHouseholdBodyContains(t, rec.Body.String(), []string{
		"alert-error", "Households are not available right now.",
	})
}
