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

// supportStartFake is a stand-in for the support access RPCs the admin page
// calls.
type supportStartFake struct {
	leaflabapipb.LeafLabAPIClient

	activeResp *leaflabapipb.GetActiveSupportAccessResponse
	activeErr  error

	findResp    *leaflabapipb.FindSupportUsersResponse
	findErr     error
	findQueries []string

	startResp *leaflabapipb.StartSupportAccessResponse
	startErr  error
	startReqs []*leaflabapipb.StartSupportAccessRequest

	endResp *leaflabapipb.EndSupportAccessResponse
	endErr  error
	endIDs  []int64
}

func (f *supportStartFake) GetActiveSupportAccess(context.Context, *leaflabapipb.GetActiveSupportAccessRequest, ...grpc.CallOption) (*leaflabapipb.GetActiveSupportAccessResponse, error) {
	if f.activeErr != nil {
		return nil, f.activeErr
	}
	if f.activeResp == nil {
		return &leaflabapipb.GetActiveSupportAccessResponse{}, nil
	}
	return f.activeResp, nil
}

func (f *supportStartFake) FindSupportUsers(_ context.Context, in *leaflabapipb.FindSupportUsersRequest, _ ...grpc.CallOption) (*leaflabapipb.FindSupportUsersResponse, error) {
	f.findQueries = append(f.findQueries, in.GetQuery())
	if f.findErr != nil {
		return nil, f.findErr
	}
	if f.findResp == nil {
		return &leaflabapipb.FindSupportUsersResponse{}, nil
	}
	return f.findResp, nil
}

func (f *supportStartFake) StartSupportAccess(_ context.Context, in *leaflabapipb.StartSupportAccessRequest, _ ...grpc.CallOption) (*leaflabapipb.StartSupportAccessResponse, error) {
	f.startReqs = append(f.startReqs, in)
	if f.startErr != nil {
		return nil, f.startErr
	}
	if f.startResp == nil {
		return &leaflabapipb.StartSupportAccessResponse{}, nil
	}
	return f.startResp, nil
}

func (f *supportStartFake) EndSupportAccess(_ context.Context, in *leaflabapipb.EndSupportAccessRequest, _ ...grpc.CallOption) (*leaflabapipb.EndSupportAccessResponse, error) {
	f.endIDs = append(f.endIDs, in.GetSupportAccessId())
	if f.endErr != nil {
		return nil, f.endErr
	}
	if f.endResp == nil {
		return &leaflabapipb.EndSupportAccessResponse{}, nil
	}
	return f.endResp, nil
}

func newSupportStartFakeApp(fake *supportStartFake) *App {
	return &App{api: &LeafLabClient{api: fake}}
}

func newSupportStartFormRequest(path, targetID, reason, confirm string) *http.Request {
	form := url.Values{}
	if targetID != "" {
		form.Set("target_user_id", targetID)
	}
	form.Set("reason", reason)
	if confirm != "" {
		form.Set("confirm", confirm)
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req
}

func supportStartActiveFixture() *leaflabapipb.SupportAccess {
	started := time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC)
	return &leaflabapipb.SupportAccess{
		SupportAccessId:   7,
		AdminUserId:       1,
		AdminDisplayName:  "Admin",
		TargetUserId:      3,
		TargetDisplayName: "Bob Jones",
		Reason:            "diagnose sensor",
		StartedAt:         timestamppb.New(started),
		ExpiresAt:         timestamppb.New(started.Add(60 * time.Minute)),
	}
}

func TestHandleSupportAccessPage_AdminShowsActiveAccess(t *testing.T) {
	fake := &supportStartFake{
		activeResp: &leaflabapipb.GetActiveSupportAccessResponse{SupportAccess: supportStartActiveFixture()},
	}
	app := newSupportStartFakeApp(fake)

	rec := httptest.NewRecorder()
	app.handleSupportAccessPage(rec, httptest.NewRequest(http.MethodGet, "/admin/support", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"Bob Jones", "diagnose sensor", "/admin/support/7/end", "End support access"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in rendered page, got %q", want, body)
		}
	}
}

func TestHandleSupportAccessPage_NonAdminNotFound(t *testing.T) {
	fake := &supportStartFake{activeErr: status.Error(codes.PermissionDenied, "caller does not hold the admin role")}
	app := newSupportStartFakeApp(fake)

	rec := httptest.NewRecorder()
	app.handleSupportAccessPage(rec, httptest.NewRequest(http.MethodGet, "/admin/support", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusNotFound, rec.Body.String())
	}
}

func TestHandleSupportAccessPage_SearchByBoardShowsUserOnly(t *testing.T) {
	fake := &supportStartFake{
		findResp: &leaflabapipb.FindSupportUsersResponse{Users: []*leaflabapipb.SupportUser{
			{LeaflabUserId: 3, DisplayName: "Bob Jones", Email: "bob@example.test"},
		}},
	}
	app := newSupportStartFakeApp(fake)

	rec := httptest.NewRecorder()
	app.handleSupportAccessPage(rec, httptest.NewRequest(http.MethodGet, "/admin/support?q=leaflab-aaaa11112222", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if len(fake.findQueries) != 1 || fake.findQueries[0] != "leaflab-aaaa11112222" {
		t.Fatalf("FindSupportUsers queries = %v, want [leaflab-aaaa11112222]", fake.findQueries)
	}
	body := rec.Body.String()
	for _, want := range []string{"Bob Jones", "bob@example.test", "next web sign-in", `value="leaflab-aaaa11112222"`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in rendered page, got %q", want, body)
		}
	}
	if strings.Contains(body, "Greenhouse") {
		t.Errorf("board name leaked into search results: %q", body)
	}
}

func TestHandleSupportAccessPage_SearchNonAdminNotFound(t *testing.T) {
	fake := &supportStartFake{findErr: status.Error(codes.PermissionDenied, "caller does not hold the admin role")}
	app := newSupportStartFakeApp(fake)

	rec := httptest.NewRecorder()
	app.handleSupportAccessPage(rec, httptest.NewRequest(http.MethodGet, "/admin/support?q=alice", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusNotFound, rec.Body.String())
	}
}

func TestHandleSupportAccessStart_SuccessRedirects(t *testing.T) {
	fake := &supportStartFake{startResp: &leaflabapipb.StartSupportAccessResponse{SupportAccess: supportStartActiveFixture()}}
	app := newSupportStartFakeApp(fake)

	rec := httptest.NewRecorder()
	app.handleSupportAccessStart(rec, newSupportStartFormRequest("/admin/support", "3", "diagnose sensor", "1"))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusSeeOther, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/admin/support?started=1" {
		t.Errorf("Location = %q, want /admin/support?started=1", loc)
	}
	if len(fake.startReqs) != 1 {
		t.Fatalf("StartSupportAccess calls = %d, want 1", len(fake.startReqs))
	}
	if got := fake.startReqs[0]; got.GetTargetUserId() != 3 || got.GetReason() != "diagnose sensor" {
		t.Errorf("StartSupportAccess request = %+v, want target 3 reason diagnose sensor", got)
	}
}

func TestHandleSupportAccessStart_NoReasonShowsErrorAndStartsNothing(t *testing.T) {
	fake := &supportStartFake{}
	app := newSupportStartFakeApp(fake)

	rec := httptest.NewRecorder()
	app.handleSupportAccessStart(rec, newSupportStartFormRequest("/admin/support", "3", "   ", "1"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "alert-success") {
		t.Errorf("no success notice may render without a reason: %q", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Enter a reason") {
		t.Errorf("expected a reason-required message, got %q", rec.Body.String())
	}
	if len(fake.startReqs) != 0 {
		t.Fatalf("StartSupportAccess calls = %d, want 0", len(fake.startReqs))
	}
}

func TestHandleSupportAccessStart_NoConfirmShowsErrorAndStartsNothing(t *testing.T) {
	fake := &supportStartFake{}
	app := newSupportStartFakeApp(fake)

	rec := httptest.NewRecorder()
	app.handleSupportAccessStart(rec, newSupportStartFormRequest("/admin/support", "3", "diagnose sensor", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "next web sign-in") {
		t.Errorf("expected the confirmation message, got %q", rec.Body.String())
	}
	if len(fake.startReqs) != 0 {
		t.Fatalf("StartSupportAccess calls = %d, want 0", len(fake.startReqs))
	}
}

func TestHandleSupportAccessStart_NonAdminNotFound(t *testing.T) {
	fake := &supportStartFake{startErr: status.Error(codes.PermissionDenied, "caller does not hold the admin role")}
	app := newSupportStartFakeApp(fake)

	rec := httptest.NewRecorder()
	app.handleSupportAccessStart(rec, newSupportStartFormRequest("/admin/support", "3", "diagnose sensor", "1"))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusNotFound, rec.Body.String())
	}
}

func TestHandleSupportAccessEnd_SuccessRedirects(t *testing.T) {
	fake := &supportStartFake{}
	app := newSupportStartFakeApp(fake)

	req := httptest.NewRequest(http.MethodPost, "/admin/support/7/end", nil)
	req.SetPathValue("id", "7")
	rec := httptest.NewRecorder()
	app.handleSupportAccessEnd(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusSeeOther, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/admin/support" {
		t.Errorf("Location = %q, want /admin/support", loc)
	}
	if len(fake.endIDs) != 1 || fake.endIDs[0] != 7 {
		t.Fatalf("EndSupportAccess ids = %v, want [7]", fake.endIDs)
	}
}

func TestHandleSupportAccessEnd_NonAdminNotFound(t *testing.T) {
	fake := &supportStartFake{endErr: status.Error(codes.PermissionDenied, "caller does not hold the admin role")}
	app := newSupportStartFakeApp(fake)

	req := httptest.NewRequest(http.MethodPost, "/admin/support/7/end", nil)
	req.SetPathValue("id", "7")
	rec := httptest.NewRecorder()
	app.handleSupportAccessEnd(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusNotFound, rec.Body.String())
	}
}
