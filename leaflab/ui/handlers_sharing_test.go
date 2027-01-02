package main

import (
	"context"
	"html"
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

// sharingHandlerFake is a stateful stand-in for the ListShares, ShareBoard,
// EndBoardShare and GetBoardDetail RPCs the sharing handlers use.
type sharingHandlerFake struct {
	leaflabapipb.LeafLabAPIClient

	sharedWithMe []*leaflabapipb.SharedWithMeShare
	sharedByMe   []*leaflabapipb.SharedByMeShare
	listErr      error

	shareBoardErr  error
	shareBoardReqs []*leaflabapipb.ShareBoardRequest

	endShareErr  error
	endShareReqs []*leaflabapipb.EndBoardShareRequest

	boardDetailResp *leaflabapipb.GetBoardDetailResponse
	boardDetailErr  error

	householdResp      *leaflabapipb.GetHouseholdResponse
	householdErr       error
	shareHouseholdErr  error
	shareHouseholdReqs []*leaflabapipb.ShareWithHouseholdRequest
	endHouseholdErr    error
	endHouseholdReqs   []*leaflabapipb.EndHouseholdShareRequest
	regionTreeResp     *leaflabapipb.GetRegionTreeResponse
	regionTreeErr      error
}

func (f *sharingHandlerFake) ListShares(context.Context, *leaflabapipb.ListSharesRequest, ...grpc.CallOption) (*leaflabapipb.ListSharesResponse, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return &leaflabapipb.ListSharesResponse{
		SharedWithMe: append([]*leaflabapipb.SharedWithMeShare(nil), f.sharedWithMe...),
		SharedByMe:   append([]*leaflabapipb.SharedByMeShare(nil), f.sharedByMe...),
	}, nil
}

func (f *sharingHandlerFake) ShareBoard(_ context.Context, in *leaflabapipb.ShareBoardRequest, _ ...grpc.CallOption) (*leaflabapipb.ShareBoardResponse, error) {
	f.shareBoardReqs = append(f.shareBoardReqs, in)
	if f.shareBoardErr != nil {
		return nil, f.shareBoardErr
	}
	return &leaflabapipb.ShareBoardResponse{BoardShareId: 99}, nil
}

func (f *sharingHandlerFake) EndBoardShare(_ context.Context, in *leaflabapipb.EndBoardShareRequest, _ ...grpc.CallOption) (*leaflabapipb.EndBoardShareResponse, error) {
	f.endShareReqs = append(f.endShareReqs, in)
	if f.endShareErr != nil {
		return nil, f.endShareErr
	}
	id := in.GetBoardShareId()
	f.sharedWithMe = removeSharedWithMeID(f.sharedWithMe, id)
	f.sharedByMe = removeSharedByMeID(f.sharedByMe, id)
	return &leaflabapipb.EndBoardShareResponse{}, nil
}

func (f *sharingHandlerFake) GetBoardDetail(context.Context, *leaflabapipb.GetBoardDetailRequest, ...grpc.CallOption) (*leaflabapipb.GetBoardDetailResponse, error) {
	if f.boardDetailErr != nil {
		return nil, f.boardDetailErr
	}
	return f.boardDetailResp, nil
}

func (f *sharingHandlerFake) ShareWithHousehold(_ context.Context, in *leaflabapipb.ShareWithHouseholdRequest, _ ...grpc.CallOption) (*leaflabapipb.ShareWithHouseholdResponse, error) {
	f.shareHouseholdReqs = append(f.shareHouseholdReqs, in)
	if f.shareHouseholdErr != nil {
		return nil, f.shareHouseholdErr
	}
	return &leaflabapipb.ShareWithHouseholdResponse{HouseholdShareId: 77}, nil
}

func (f *sharingHandlerFake) EndHouseholdShare(_ context.Context, in *leaflabapipb.EndHouseholdShareRequest, _ ...grpc.CallOption) (*leaflabapipb.EndHouseholdShareResponse, error) {
	f.endHouseholdReqs = append(f.endHouseholdReqs, in)
	if f.endHouseholdErr != nil {
		return nil, f.endHouseholdErr
	}
	id := in.GetHouseholdShareId()
	f.sharedWithMe = removeHouseholdSharedWithMeID(f.sharedWithMe, id)
	f.sharedByMe = removeHouseholdSharedByMeID(f.sharedByMe, id)
	return &leaflabapipb.EndHouseholdShareResponse{}, nil
}

func (f *sharingHandlerFake) GetRegionTree(_ context.Context, in *leaflabapipb.GetRegionTreeRequest, _ ...grpc.CallOption) (*leaflabapipb.GetRegionTreeResponse, error) {
	if f.regionTreeErr != nil {
		return nil, f.regionTreeErr
	}
	return f.regionTreeResp, nil
}

func removeHouseholdSharedWithMeID(rows []*leaflabapipb.SharedWithMeShare, id int64) []*leaflabapipb.SharedWithMeShare {
	out := rows[:0]
	for _, r := range rows {
		if r.GetHouseholdShareId() != id {
			out = append(out, r)
		}
	}
	return out
}

func removeHouseholdSharedByMeID(rows []*leaflabapipb.SharedByMeShare, id int64) []*leaflabapipb.SharedByMeShare {
	out := rows[:0]
	for _, r := range rows {
		if r.GetHouseholdShareId() != id {
			out = append(out, r)
		}
	}
	return out
}

func removeSharedWithMeID(rows []*leaflabapipb.SharedWithMeShare, id int64) []*leaflabapipb.SharedWithMeShare {
	out := rows[:0]
	for _, r := range rows {
		if r.GetBoardShareId() != id {
			out = append(out, r)
		}
	}
	return out
}

func removeSharedByMeID(rows []*leaflabapipb.SharedByMeShare, id int64) []*leaflabapipb.SharedByMeShare {
	out := rows[:0]
	for _, r := range rows {
		if r.GetBoardShareId() != id {
			out = append(out, r)
		}
	}
	return out
}

func newSharingApp(fake *sharingHandlerFake) *App {
	return &App{api: &LeafLabClient{api: fake}}
}

func newShareBoardRequest(boardID, email string, htmx bool) *http.Request {
	form := url.Values{"recipient_email": {email}}
	req := httptest.NewRequest(http.MethodPost, "/boards/"+boardID+"/share", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	req.SetPathValue("board_id", boardID)
	return req
}

func newEndShareRequest(action, shareID string, htmx bool) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/shares/"+shareID+"/"+action, nil)
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	req.SetPathValue("share_id", shareID)
	return req
}

func shareSince() *timestamppb.Timestamp {
	return timestamppb.New(time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC))
}

// TestHandleSharing_ListsBothDirections covers the page's happy path: both
// sections show the API's rows with links, names, view-only badges, dates and
// their in-place remove/withdraw forms.
func TestHandleSharing_ListsBothDirections(t *testing.T) {
	fake := &sharingHandlerFake{
		sharedWithMe: []*leaflabapipb.SharedWithMeShare{{
			BoardShareId: 11, BoardId: 5, BoardName: "Mint Hill",
			OwnerDisplayName: "Alice", ViewOnly: true, Since: shareSince(),
		}},
		sharedByMe: []*leaflabapipb.SharedByMeShare{{
			BoardShareId: 22, BoardId: 7, BoardName: "Garden Shed",
			RecipientDisplayName: "Bob", ViewOnly: true, Since: shareSince(),
		}},
	}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleSharing(rec, httptest.NewRequest(http.MethodGet, "/sharing", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /sharing status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="shared-with-me"`, `id="shared-by-me"`,
		"Shared with me", "Shared by me",
		"Mint Hill", "Alice", "Garden Shed", "Bob",
		"View only", "2026-05-04",
		`action="/shares/11/remove"`, `action="/shares/22/withdraw"`,
		`hx-target="#shared-with-me"`, `hx-target="#shared-by-me"`,
		"hx-confirm", "Remove", "Withdraw",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /sharing body missing %q", want)
		}
	}
}

// TestHandleSharing_ListErrorRendersAlert covers a non-Unathenticated
// ListShares failure: the page still renders inside the shell with an alert.
func TestHandleSharing_ListErrorRendersAlert(t *testing.T) {
	fake := &sharingHandlerFake{listErr: status.Error(codes.Internal, "boom")}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleSharing(rec, httptest.NewRequest(http.MethodGet, "/sharing", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), "Could not load your shares") {
		t.Errorf("expected load-error alert, got %q", rec.Body.String())
	}
}

// TestHandleShareBoard_Success_SwapsPanel covers the owner's Share action
// happy path: it calls ShareBoard with the trimmed email and returns the
// refreshed panel fragment with the success notice.
func TestHandleShareBoard_Success_SwapsPanel(t *testing.T) {
	fake := &sharingHandlerFake{boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
		BoardId: 7, DeviceId: "leaflab-0007", BoardName: "Garden Shed", OwnedByCaller: true,
	}}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleShareBoard(rec, newShareBoardRequest("7", " friend@example.com ", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if len(fake.shareBoardReqs) != 1 {
		t.Fatalf("ShareBoard calls = %d, want 1", len(fake.shareBoardReqs))
	}
	if got := fake.shareBoardReqs[0]; got.GetBoardId() != 7 || got.GetRecipientEmail() != "friend@example.com" {
		t.Errorf("ShareBoard request = %+v, want board_id 7 and trimmed email", got)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="board-share-panel"`, "alert-success",
		"Board shared view-only with friend@example.com.", "Garden Shed",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("panel fragment missing %q", want)
		}
	}
	if strings.Contains(body, "alert-error") {
		t.Errorf("successful share must not show an error, got %q", body)
	}
}

// TestHandleShareBoard_RefusalShowsSingleMessage proves the API's single
// refusal message for every bad recipient email is shown verbatim.
func TestHandleShareBoard_RefusalShowsSingleMessage(t *testing.T) {
	const refusal = "that email did not match one verified LeafLab account; check the email and have that person sign in on the web once"
	fake := &sharingHandlerFake{
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{BoardId: 7, DeviceId: "leaflab-0007", BoardName: "Garden Shed", OwnedByCaller: true},
		shareBoardErr:   status.Error(codes.InvalidArgument, refusal),
	}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleShareBoard(rec, newShareBoardRequest("7", "nobody@example.com", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "alert-error") || !strings.Contains(body, refusal) {
		t.Errorf("expected the refusal message in an error alert, got %q", body)
	}
	if strings.Contains(body, "alert-success") {
		t.Errorf("refused share must not show a success notice")
	}
}

// TestHandleShareBoard_NonOwnerRefused covers a non-owner share attempt: the
// API's PermissionDenied renders a clear owner-only message, not internal IDs.
func TestHandleShareBoard_NonOwnerRefused(t *testing.T) {
	fake := &sharingHandlerFake{
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{BoardId: 7, DeviceId: "leaflab-0007", BoardName: "Garden Shed"},
		shareBoardErr:   status.Error(codes.PermissionDenied, "caller does not own this board"),
	}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleShareBoard(rec, newShareBoardRequest("7", "friend@example.com", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Only the board&#39;s owner can share it.") && !strings.Contains(body, "Only the board's owner can share it.") {
		t.Errorf("expected the owner-only refusal, got %q", body)
	}
	if strings.Contains(body, "caller does not own") {
		t.Errorf("raw API refusal must not leak, got %q", body)
	}
}

// TestHandleShareBoard_NonHTMXRedirectsWithOutcome covers the no-JS form
// post: success and refusal both redirect back to the board page carrying
// their message in the query.
func TestHandleShareBoard_NonHTMXRedirectsWithOutcome(t *testing.T) {
	successFake := &sharingHandlerFake{}
	rec := httptest.NewRecorder()
	newSharingApp(successFake).handleShareBoard(rec, newShareBoardRequest("7", "friend@example.com", false))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("success redirect status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, "/boards/7?tab=share&share_success=") {
		t.Errorf("success Location = %q, want board page on the share tab with share_success", got)
	}

	refuseFake := &sharingHandlerFake{shareBoardErr: status.Error(codes.InvalidArgument, "check the email")}
	rec = httptest.NewRecorder()
	newSharingApp(refuseFake).handleShareBoard(rec, newShareBoardRequest("7", "nobody@example.com", false))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("refusal redirect status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, "/boards/7?tab=share&share_error=") || !strings.Contains(got, "check+the+email") {
		t.Errorf("refusal Location = %q, want board page on the share tab with share_error", got)
	}
}

// TestHandleWithdrawShare_Success_SwapsSharedByMe covers the owner ending a
// share they granted: EndBoardShare is called and the fresh "Shared by me"
// fragment no longer lists that share.
func TestHandleWithdrawShare_Success_SwapsSharedByMe(t *testing.T) {
	fake := &sharingHandlerFake{
		sharedByMe: []*leaflabapipb.SharedByMeShare{
			{BoardShareId: 22, BoardId: 7, BoardName: "Garden Shed", RecipientDisplayName: "Bob", ViewOnly: true, Since: shareSince()},
			{BoardShareId: 23, BoardId: 8, BoardName: "Orchard", RecipientDisplayName: "Carol", ViewOnly: true, Since: shareSince()},
		},
	}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleWithdrawShare(rec, newEndShareRequest("withdraw", "22", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if len(fake.endShareReqs) != 1 || fake.endShareReqs[0].GetBoardShareId() != 22 {
		t.Fatalf("EndBoardShare requests = %+v, want one for share 22", fake.endShareReqs)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="shared-by-me"`) || !strings.Contains(body, "Orchard") {
		t.Errorf("expected refreshed shared-by-me fragment with remaining row, got %q", body)
	}
	if strings.Contains(body, "/shares/22/withdraw") || strings.Contains(body, "Garden Shed") {
		t.Errorf("withdrawn share must be gone from the fragment, got %q", body)
	}
}

// TestHandleWithdrawShare_NonOwnerRefusedShowsErrorAndKeepsRows covers a
// caller trying to withdraw a share they did not grant: the API's
// PermissionDenied keeps the fresh rows and shows an inline refusal.
func TestHandleWithdrawShare_NonOwnerRefusedShowsErrorAndKeepsRows(t *testing.T) {
	fake := &sharingHandlerFake{
		sharedByMe: []*leaflabapipb.SharedByMeShare{{
			BoardShareId: 22, BoardId: 7, BoardName: "Garden Shed", RecipientDisplayName: "Bob", ViewOnly: true, Since: shareSince(),
		}},
		endShareErr: status.Error(codes.PermissionDenied, "caller does not own this share"),
	}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleWithdrawShare(rec, newEndShareRequest("withdraw", "22", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	for _, want := range []string{`id="shared-by-me"`, `alert-error`, "You cannot end this share.", "Garden Shed"} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment missing %q, got %q", want, body)
		}
	}
	if strings.Contains(body, "caller does not own") {
		t.Errorf("raw API refusal must not leak, got %q", body)
	}
}

// TestHandleRemoveShare_Success_SwapsSharedWithMe covers the recipient ending
// a share granted to them: the row is gone and the empty state appears.
func TestHandleRemoveShare_Success_SwapsSharedWithMe(t *testing.T) {
	fake := &sharingHandlerFake{
		sharedWithMe: []*leaflabapipb.SharedWithMeShare{{
			BoardShareId: 11, BoardId: 5, BoardName: "Mint Hill", OwnerDisplayName: "Alice", ViewOnly: true, Since: shareSince(),
		}},
	}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleRemoveShare(rec, newEndShareRequest("remove", "11", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if len(fake.endShareReqs) != 1 || fake.endShareReqs[0].GetBoardShareId() != 11 {
		t.Fatalf("EndBoardShare requests = %+v, want one for share 11", fake.endShareReqs)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="shared-with-me"`) || !strings.Contains(body, "Nothing is shared with you") {
		t.Errorf("expected refreshed shared-with-me empty state, got %q", body)
	}
	if strings.Contains(body, "/shares/11/remove") || strings.Contains(body, "Mint Hill") {
		t.Errorf("removed share must be gone from the fragment, got %q", body)
	}
}

// TestHandleRemoveShare_NotOwnedShowsErrorAndKeepsRows covers a caller who
// tries to remove a share that is not theirs: the API's NotFound keeps the
// fragment's fresh rows and shows an inline error.
func TestHandleRemoveShare_NotOwnedShowsErrorAndKeepsRows(t *testing.T) {
	fake := &sharingHandlerFake{
		sharedWithMe: []*leaflabapipb.SharedWithMeShare{{
			BoardShareId: 11, BoardId: 5, BoardName: "Mint Hill", OwnerDisplayName: "Alice", ViewOnly: true, Since: shareSince(),
		}},
		endShareErr: status.Error(codes.NotFound, "board share 11 not found"),
	}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleRemoveShare(rec, newEndShareRequest("remove", "11", true))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	for _, want := range []string{`id="shared-with-me"`, "alert-error", "That share is no longer open.", "Mint Hill"} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment missing %q, got %q", want, body)
		}
	}
}

// TestHandleEndShare_NonHTMXRedirectsToSharing covers the no-JS fallback for
// withdraw and remove: both redirect back to /sharing, carrying an error in
// the query when the call failed.
func TestHandleEndShare_NonHTMXRedirectsToSharing(t *testing.T) {
	rec := httptest.NewRecorder()
	newSharingApp(&sharingHandlerFake{}).handleWithdrawShare(rec, newEndShareRequest("withdraw", "22", false))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/sharing" {
		t.Errorf("withdraw redirect = %d %q, want 303 /sharing", rec.Code, rec.Header().Get("Location"))
	}

	rec = httptest.NewRecorder()
	failFake := &sharingHandlerFake{endShareErr: status.Error(codes.NotFound, "board share 11 not found")}
	newSharingApp(failFake).handleRemoveShare(rec, newEndShareRequest("remove", "11", false))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("remove failure redirect = %d, want 303", rec.Code)
	}
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, "/sharing?error=") {
		t.Errorf("remove failure Location = %q, want /sharing?error=...", got)
	}
}

// TestHandleSharing_MalformedIDsNotFound guards the path-value parse for the
// three share routes.
func TestHandleSharing_MalformedIDsNotFound(t *testing.T) {
	app := newSharingApp(&sharingHandlerFake{})

	rec := httptest.NewRecorder()
	app.handleShareBoard(rec, newShareBoardRequest("not-a-number", "friend@example.com", true))
	if rec.Code != http.StatusNotFound {
		t.Errorf("malformed board_id status = %d, want 404", rec.Code)
	}

	rec = httptest.NewRecorder()
	app.handleWithdrawShare(rec, newEndShareRequest("withdraw", "not-a-number", true))
	if rec.Code != http.StatusNotFound {
		t.Errorf("malformed share_id withdraw status = %d, want 404", rec.Code)
	}

	rec = httptest.NewRecorder()
	app.handleRemoveShare(rec, newEndShareRequest("remove", "not-a-number", true))
	if rec.Code != http.StatusNotFound {
		t.Errorf("malformed share_id remove status = %d, want 404", rec.Code)
	}
}

// --- M17-08: household shares -------------------------------------------------

// householdShareFakeRows is one open household board share and one location
// share, with the owner's own rows in "shared by me" and a member's in
// "shared with me".
func householdShareFakeRows() (withMe []*leaflabapipb.SharedWithMeShare, byMe []*leaflabapipb.SharedByMeShare) {
	withMe = []*leaflabapipb.SharedWithMeShare{{
		ShareKind:  leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD,
		TargetKind: leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_BOARD,
		TargetId:   7, TargetName: "Garden Shed", BoardId: 7, BoardName: "Garden Shed",
		OwnerDisplayName: "Alice", HouseholdShareId: 31,
		Access: leaflabapipb.SharedAccess_SHARED_ACCESS_HELP_RUN, Since: shareSince(),
	}, {
		ShareKind:  leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD,
		TargetKind: leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_LOCATION,
		TargetId:   42, TargetName: "Greenhouse",
		OwnerDisplayName: "Alice", HouseholdShareId: 32,
		Access: leaflabapipb.SharedAccess_SHARED_ACCESS_VIEW, Since: shareSince(),
	}}
	byMe = []*leaflabapipb.SharedByMeShare{{
		ShareKind:  leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD,
		TargetKind: leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_BOARD,
		TargetId:   7, TargetName: "Garden Shed", BoardId: 7, BoardName: "Garden Shed",
		SharedWithDisplayName: "Bob", HouseholdShareId: 41,
		Access: leaflabapipb.SharedAccess_SHARED_ACCESS_HELP_RUN, Since: shareSince(),
	}, {
		ShareKind:  leaflabapipb.ShareKind_SHARE_KIND_HOUSEHOLD,
		TargetKind: leaflabapipb.ShareTargetKind_SHARE_TARGET_KIND_LOCATION,
		TargetId:   42, TargetName: "Greenhouse",
		SharedWithDisplayName: "Bob", HouseholdShareId: 42,
		Access: leaflabapipb.SharedAccess_SHARED_ACCESS_VIEW, Since: shareSince(),
	}}
	return withMe, byMe
}

func newHouseholdShareWithRequest(kind, id string, htmx bool) *http.Request {
	path := "/boards/" + id + "/share/household"
	name := "board_id"
	if kind == "region" {
		path = "/regions/" + id + "/share/household"
		name = "region_id"
	}
	req := httptest.NewRequest(http.MethodPost, path, nil)
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	req.SetPathValue(name, id)
	return req
}

// TestHandleSharing_SplitsHouseholdFromFriendRows proves household shares land
// only in the household lists: a household board share shows who can help run
// it and a household location share shows view-only, neither under the friend
// lists.
func TestHandleSharing_SplitsHouseholdFromFriendRows(t *testing.T) {
	withMe, byMe := householdShareFakeRows()
	fake := &sharingHandlerFake{sharedWithMe: withMe, sharedByMe: byMe}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleSharing(rec, httptest.NewRequest(http.MethodGet, "/sharing", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="household-shared-with-me"`, `id="household-shared-by-me"`,
		"Shared with my household", "Shared with my household by me",
		"Greenhouse", "Garden Shed", "Can help run", "View only",
		`href="/regions/42"`, `action="/household-shares/42/withdraw"`,
		`hx-target="#household-shared-by-me"`, "2026-05-04",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("sharing page missing %q", want)
		}
	}
	if strings.Contains(body, `action="/shares/0/withdraw"`) {
		t.Error("household rows must not use the friend withdraw route")
	}
}

// TestHandleShareBoardWithHousehold_SwapsPanel covers the owner's household
// share action on a board: the RPC is called with the board id and the panel
// comes back showing the share is open and who can see it.
func TestHandleShareBoardWithHousehold_SwapsPanel(t *testing.T) {
	fake := &sharingHandlerFake{
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 7, DeviceId: "leaflab-0007", BoardName: "Garden Shed", OwnedByCaller: true,
		},
		householdResp: &leaflabapipb.GetHouseholdResponse{HasHousehold: true, CallerIsManager: true},
	}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleShareBoardWithHousehold(rec, newHouseholdShareWithRequest("board", "7", true))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	if len(fake.shareHouseholdReqs) != 1 || fake.shareHouseholdReqs[0].GetBoardId() != 7 {
		t.Fatalf("ShareWithHousehold requests = %v, want one for board 7", fake.shareHouseholdReqs)
	}
	body := rec.Body.String()
	for _, want := range []string{`id="board-share-panel"`, "alert-success", "Board shared with your household.", "your household"} {
		if !strings.Contains(body, want) {
			t.Errorf("panel fragment missing %q", want)
		}
	}
}

// TestHandleShareBoardWithHousehold_RefusalShowsAPIMessage proves the owner is
// told why a household share failed, including a household member's
// "belongs to the owner" refusal, without leaking internal ids.
func TestHandleShareBoardWithHousehold_RefusalShowsAPIMessage(t *testing.T) {
	const ownerOnly = "this action belongs to the owner: share the board"
	fake := &sharingHandlerFake{
		boardDetailResp:   &leaflabapipb.GetBoardDetailResponse{BoardId: 7, DeviceId: "leaflab-0007", BoardName: "Garden Shed"},
		householdResp:     &leaflabapipb.GetHouseholdResponse{HasHousehold: true},
		shareHouseholdErr: status.Error(codes.PermissionDenied, ownerOnly),
	}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleShareBoardWithHousehold(rec, newHouseholdShareWithRequest("board", "7", true))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := html.UnescapeString(rec.Body.String())
	if !strings.Contains(body, "alert-error") || !strings.Contains(body, ownerOnly) {
		t.Errorf("expected the API's belongs-to-the-owner message, got %q", body)
	}
}

// TestHandleShareRegionWithHousehold_NonHTMXRedirects proves the no-JS form
// post lands back on the location page carrying its outcome.
func TestHandleShareRegionWithHousehold_NonHTMXRedirects(t *testing.T) {
	fake := &sharingHandlerFake{}
	app := newSharingApp(fake)

	rec := httptest.NewRecorder()
	app.handleShareRegionWithHousehold(rec, newHouseholdShareWithRequest("region", "42", false))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, "/regions/42?household_share_success=") {
		t.Errorf("Location = %q, want the location page with household_share_success", got)
	}
	if len(fake.shareHouseholdReqs) != 1 || fake.shareHouseholdReqs[0].GetRegionId() != 42 {
		t.Fatalf("ShareWithHousehold requests = %v, want one for region 42", fake.shareHouseholdReqs)
	}
}

// TestHandleWithdrawHouseholdShare_SwapsItsSection covers the owner ending one
// household share: the household list is re-rendered without the withdrawn row.
func TestHandleWithdrawHouseholdShare_SwapsItsSection(t *testing.T) {
	withMe, byMe := householdShareFakeRows()
	fake := &sharingHandlerFake{sharedWithMe: withMe, sharedByMe: byMe}
	app := newSharingApp(fake)

	req := httptest.NewRequest(http.MethodPost, "/household-shares/42/withdraw", nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "household-shared-by-me")
	req.SetPathValue("share_id", "42")
	rec := httptest.NewRecorder()
	app.handleWithdrawHouseholdShare(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(fake.endHouseholdReqs) != 1 || fake.endHouseholdReqs[0].GetHouseholdShareId() != 42 {
		t.Fatalf("EndHouseholdShare requests = %v, want one for share 42", fake.endHouseholdReqs)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="household-shared-by-me"`) {
		t.Errorf("fragment missing the household list, got %q", body)
	}
	if !strings.Contains(body, "Garden Shed") {
		t.Errorf("the board share that is still open must stay listed, got %q", body)
	}
	if strings.Contains(body, `action="/household-shares/42/withdraw"`) {
		t.Errorf("the withdrawn share must be gone, got %q", body)
	}
}

// TestHandleWithdrawHouseholdShare_RendersBoardPanel proves withdrawing from
// the board Share panel re-renders that panel, back to the share button.
func TestHandleWithdrawHouseholdShare_RendersBoardPanel(t *testing.T) {
	fake := &sharingHandlerFake{
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 7, DeviceId: "leaflab-0007", BoardName: "Garden Shed", OwnedByCaller: true,
		},
		householdResp: &leaflabapipb.GetHouseholdResponse{HasHousehold: true, CallerIsManager: true},
	}
	app := newSharingApp(fake)

	form := url.Values{"board_id": {"7"}}
	req := httptest.NewRequest(http.MethodPost, "/household-shares/41/withdraw", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "board-share-panel")
	req.SetPathValue("share_id", "41")
	rec := httptest.NewRecorder()
	app.handleWithdrawHouseholdShare(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`id="board-share-panel"`, "Share with household", `action="/boards/7/share/household"`, "alert-success"} {
		if !strings.Contains(body, want) {
			t.Errorf("board panel missing %q", want)
		}
	}
}

// TestHandleWithdrawHouseholdShare_MalformedIDNotFound guards the share_id
// parse for the household withdraw route.
func TestHandleWithdrawHouseholdShare_MalformedIDNotFound(t *testing.T) {
	fake := &sharingHandlerFake{}
	req := httptest.NewRequest(http.MethodPost, "/household-shares/nope/withdraw", nil)
	req.SetPathValue("share_id", "nope")
	rec := httptest.NewRecorder()
	newSharingApp(fake).handleWithdrawHouseholdShare(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("malformed share_id status = %d, want 404", rec.Code)
	}
}
