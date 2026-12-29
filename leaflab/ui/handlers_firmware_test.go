package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// firmwareAPIFake adds the two firmware RPCs to the shared API fake.
type firmwareAPIFake struct {
	*fakeLeafLabAPIClient

	status     *leaflabapipb.GetBoardFirmwareStatusResponse
	statusErr  error
	statusReqs []*leaflabapipb.GetBoardFirmwareStatusRequest

	approveErr  error
	approveReqs []*leaflabapipb.ApproveReleaseRequest

	history     []*leaflabapipb.BoardFirmwareHistoryEntry
	historyErr  error
	historyReqs int
}

// GetBoardFirmwareHistory answers with history, or with the status fixture's
// approvable releases.
func (f *firmwareAPIFake) GetBoardFirmwareHistory(context.Context, *leaflabapipb.GetBoardFirmwareHistoryRequest, ...grpc.CallOption) (*leaflabapipb.GetBoardFirmwareHistoryResponse, error) {
	f.historyReqs++
	if f.historyErr != nil {
		return nil, f.historyErr
	}
	entries := f.history
	if entries == nil {
		for _, r := range f.status.GetApprovableReleases() {
			pending := r.GetReleaseId() == f.status.GetPendingRelease().GetReleaseId()
			e := &leaflabapipb.BoardFirmwareHistoryEntry{Release: r, Approvable: !pending}
			if pending {
				e.ApprovalState = leaflabapipb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_PENDING
			}
			entries = append(entries, e)
		}
	}
	return &leaflabapipb.GetBoardFirmwareHistoryResponse{Releases: entries}, nil
}

func (f *firmwareAPIFake) GetBoardFirmwareStatus(_ context.Context, in *leaflabapipb.GetBoardFirmwareStatusRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardFirmwareStatusResponse, error) {
	f.statusReqs = append(f.statusReqs, in)
	if f.statusErr != nil {
		return nil, f.statusErr
	}
	return f.status, nil
}

func (f *firmwareAPIFake) ApproveRelease(_ context.Context, in *leaflabapipb.ApproveReleaseRequest, _ ...grpc.CallOption) (*leaflabapipb.ApproveReleaseResponse, error) {
	f.approveReqs = append(f.approveReqs, in)
	if f.approveErr != nil {
		return nil, f.approveErr
	}
	return &leaflabapipb.ApproveReleaseResponse{}, nil
}

func firmwareRelease(id, build int64) *leaflabapipb.FirmwareRelease {
	return &leaflabapipb.FirmwareRelease{ReleaseId: id, BuildNumber: build}
}

func newFirmwareAPIFake(owned bool) *firmwareAPIFake {
	return &firmwareAPIFake{
		fakeLeafLabAPIClient: &fakeLeafLabAPIClient{boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 7, DeviceId: "leaflab-aaaaaaaaaaaa", OwnedByCaller: owned,
		}},
		status: &leaflabapipb.GetBoardFirmwareStatusResponse{
			Reported:           true,
			RunningBuild:       41,
			ApprovableReleases: []*leaflabapipb.FirmwareRelease{firmwareRelease(3, 43), firmwareRelease(2, 42)},
		},
	}
}

func firmwareApp(f *firmwareAPIFake) *App { return &App{api: &LeafLabClient{api: f}} }

func firmwarePage(t *testing.T, f *firmwareAPIFake, query string) string {
	t.Helper()
	req := newBoardDetailRequest("7")
	req.URL.RawQuery = query
	if query == "" {
		req.URL.RawQuery = "tab=history"
	}
	rec := httptest.NewRecorder()
	firmwareApp(f).handleBoardDetail(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// firmwarePanel cuts the page down to the page body: notices, tabs and tab.
func firmwarePanel(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `id="board-page"`)
	if i < 0 {
		t.Fatalf("no board page in %q", body)
	}
	return body[i:]
}

func approveRequest(boardID, releaseID string, hx bool) *http.Request {
	form := url.Values{"release_id": {releaseID}, "tab": {"history"}}
	req := httptest.NewRequest(http.MethodPost, "/boards/"+boardID+"/firmware/approve", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetPathValue("board_id", boardID)
	if hx {
		req.Header.Set("HX-Request", "true")
	}
	return req
}

func postApproval(f *firmwareAPIFake, releaseID string, hx bool) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	firmwareApp(f).handleApproveRelease(rec, approveRequest("7", releaseID, hx))
	return rec
}

func assertContains(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in %q", want, body)
		}
	}
}

func assertNotContains(t *testing.T, body string, unwanted ...string) {
	t.Helper()
	for _, s := range unwanted {
		if strings.Contains(body, s) {
			t.Errorf("did not expect %q in %q", s, body)
		}
	}
}

func TestBoardFirmwarePanel_Owner(t *testing.T) {
	f := newFirmwareAPIFake(true)
	body := firmwarePage(t, f, "")
	if len(f.statusReqs) != 1 || f.statusReqs[0].GetBoardId() != 7 {
		t.Fatalf("status requests = %v, want one for board 7", f.statusReqs)
	}
	panel := firmwarePanel(t, body)
	assertContains(t, panel, "Running build", "41", "Dev updates", "Off", "None reported",
		`hx-post="/boards/7/firmware/approve"`, `action="/boards/7/firmware/approve"`,
		`hx-target="#board-page"`, `hx-swap="outerHTML"`,
		`hx-confirm="Install build 43 on this board?`, `name="release_id" value="3"`,
		"Approve build 43", "Approve build 42")
	// One primary action: only the newest release.
	if n := strings.Count(panel, "btn-primary"); n != 1 {
		t.Errorf("btn-primary count = %d, want 1", n)
	}
	edit := firmwarePage(t, f, "tab=edit")
	if n := strings.Count(edit, `id="repair-code-panel"`); n != 1 {
		t.Errorf("repair-code-panel count = %d, want 1", n)
	}
}

func TestBoardFirmwarePanel_NonOwnerSeesNothing(t *testing.T) {
	f := newFirmwareAPIFake(false)
	body := firmwarePage(t, f, "firmware_error=planted-message")
	assertNotContains(t, body, "Build history", "/firmware/approve", "Approve build", "planted-message")
	if len(f.statusReqs) != 0 || f.historyReqs != 0 {
		t.Errorf("owner-only firmware RPCs called for a non-owner")
	}
}

func TestBoardFirmwarePanel_StatusUnavailableOrUnreported(t *testing.T) {
	f := newFirmwareAPIFake(true)
	f.statusErr = status.Error(codes.Internal, "boom")
	body := firmwarePage(t, f, "")
	assertContains(t, body, "Firmware status could not be loaded")
	assertNotContains(t, body, "Approve build")

	f = newFirmwareAPIFake(true)
	f.status = &leaflabapipb.GetBoardFirmwareStatusResponse{}
	body = firmwarePage(t, f, "")
	assertContains(t, body, "has not yet reported its build")
	assertNotContains(t, body, "Approve build", "Running build")
}

func TestBoardFirmwarePanel_ResultBadges(t *testing.T) {
	for result, want := range map[string]struct{ label, class string }{
		"applied":         {"Applied", "badge-success"},
		"rejected":        {"Rejected", "badge-error"},
		"download_failed": {"Download failed", "badge-error"},
		"rolled_back":     {"Rolled back", "badge-warning"},
	} {
		t.Run(result, func(t *testing.T) {
			f := newFirmwareAPIFake(true)
			f.status.LastUpdateResult = result
			f.status.ApprovableReleases = nil
			panel := firmwarePanel(t, firmwarePage(t, f, ""))
			assertContains(t, panel, fmt.Sprintf(`<span class="badge badge-soft %s badge-sm">%s</span>`, want.class, want.label))
			assertNotContains(t, panel, "None reported")
		})
	}
}

func TestBoardFirmwarePanel_ReasonDevModeUnknownBuild(t *testing.T) {
	f := newFirmwareAPIFake(true)
	f.status.LastUpdateResult = "rejected"
	f.status.LastUpdateReason = `bad <script>alert("sig")</script>`
	f.status.DevOta = true
	f.status.RunningBuild = 0
	panel := firmwarePanel(t, firmwarePage(t, f, ""))
	assertContains(t, panel, "bad &lt;script&gt;", ">On</span>", "Unknown")
	assertNotContains(t, panel, "<script>alert")
}

func TestBoardFirmwarePanel_PendingLeftOutOfApproveList(t *testing.T) {
	f := newFirmwareAPIFake(true)
	f.status.PendingRelease = firmwareRelease(3, 43)
	panel := firmwarePanel(t, firmwarePage(t, f, ""))
	assertContains(t, panel, "Pending", "Build 43 is approved and waiting", "Approve build 42")
	assertNotContains(t, panel, "Approve build 43", `value="3"`, "btn-primary")

	f.status.ApprovableReleases = []*leaflabapipb.FirmwareRelease{firmwareRelease(3, 43)}
	panel = firmwarePanel(t, firmwarePage(t, f, ""))
	assertContains(t, panel, "Build 43 is approved and waiting")
	assertNotContains(t, panel, "Approve build", "No releases have been published")

	f.status.PendingRelease, f.status.ApprovableReleases = nil, nil
	assertContains(t, firmwarePanel(t, firmwarePage(t, f, "")), "No releases have been published")
}

func TestHandleApproveRelease_HTMXSuccessSwapsPanel(t *testing.T) {
	f := newFirmwareAPIFake(true)
	f.status.PendingRelease = firmwareRelease(3, 43)
	rec := postApproval(f, "3", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body: %s", rec.Code, rec.Body.String())
	}
	if len(f.approveReqs) != 1 || f.approveReqs[0].GetBoardId() != 7 || f.approveReqs[0].GetReleaseId() != 3 {
		t.Fatalf("approve requests = %v, want board 7 release 3", f.approveReqs)
	}
	body := rec.Body.String()
	assertContains(t, body, `id="board-page"`, "Build 43 is approved and waiting")
	assertNotContains(t, body, "<html", "alert-warning")
}

func TestHandleApproveRelease_Refusals(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"not reported": {status.Error(codes.FailedPrecondition, "this board has not yet reported its build"),
			"this board has not yet reported its build"},
		"not newer": {status.Error(codes.FailedPrecondition, "build 5 is not newer than the board's anti-rollback mark 9"),
			"build 5 is not newer than the board's anti-rollback mark 9"},
		"hardware": {status.Error(codes.FailedPrecondition, `release hardware target "esp32c3" does not match the board's "esp32"`),
			`release hardware target "esp32c3" does not match the board's "esp32"`},
		"not owner": {status.Error(codes.PermissionDenied, "caller does not own board 7"),
			"You do not own this board."},
	} {
		// What a browser shows for the escaped message.
		escaped := strings.NewReplacer("'", "&#39;", `"`, "&#34;").Replace(tc.want)
		t.Run(name+"/htmx", func(t *testing.T) {
			f := newFirmwareAPIFake(true)
			f.approveErr = tc.err
			rec := postApproval(f, "3", true)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 so htmx swaps the refusal in", rec.Code)
			}
			assertContains(t, rec.Body.String(), `id="board-page"`, "alert-warning", escaped, "Approve build 43")
			assertNotContains(t, rec.Body.String(), "<html", "rpc error", "failed to approve release")
		})
		t.Run(name+"/redirect", func(t *testing.T) {
			f := newFirmwareAPIFake(true)
			f.approveErr = tc.err
			rec := postApproval(f, "3", false)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", rec.Code)
			}
			location, err := url.Parse(rec.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			if location.Path != "/boards/7" || location.Query().Get("tab") != "history" || location.Query().Get("firmware_error") != tc.want {
				t.Fatalf("Location = %q, want /boards/7 carrying %q", location, tc.want)
			}
			assertContains(t, firmwarePanel(t, firmwarePage(t, f, location.RawQuery)), "alert-warning", escaped)
		})
	}
}

func TestHandleApproveRelease_RedirectSuccessCarriesNoError(t *testing.T) {
	rec := postApproval(newFirmwareAPIFake(true), "3", false)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/boards/7?tab=history" {
		t.Errorf("status = %d, Location = %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestHandleApproveRelease_RefusalShownWhenStatusReloadFails(t *testing.T) {
	f := newFirmwareAPIFake(true)
	f.approveErr = status.Error(codes.FailedPrecondition, "build 5 has been withdrawn")
	f.statusErr = status.Error(codes.Unavailable, "down")
	body := postApproval(f, "3", true).Body.String()
	assertContains(t, body, "build 5 has been withdrawn", "Firmware status could not be loaded")
}

func TestHandleApproveRelease_BadInputNeverCallsAPI(t *testing.T) {
	f := newFirmwareAPIFake(true)
	for _, releaseID := range []string{"", "x", "0", "-1"} {
		if rec := postApproval(f, releaseID, true); rec.Code != http.StatusBadRequest {
			t.Errorf("release_id %q: status = %d, want 400", releaseID, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	firmwareApp(f).handleApproveRelease(rec, approveRequest("abc", "3", true))
	if rec.Code != http.StatusNotFound {
		t.Errorf("bad board_id: status = %d, want 404", rec.Code)
	}
	if len(f.approveReqs) != 0 {
		t.Errorf("approve requests = %v, want none", f.approveReqs)
	}
}

func TestHandleApproveRelease_UnauthenticatedRedirectsToLogin(t *testing.T) {
	f := newFirmwareAPIFake(true)
	f.approveErr = status.Error(codes.Unauthenticated, "expired")
	login := "/auth/login?next=%2Fboards%2F7%2Ffirmware%2Fapprove"

	rec := postApproval(f, "3", true)
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("HX-Redirect") != login {
		t.Errorf("htmx: status = %d, HX-Redirect = %q", rec.Code, rec.Header().Get("HX-Redirect"))
	}
	rec = postApproval(f, "3", false)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != login {
		t.Errorf("plain: status = %d, Location = %q", rec.Code, rec.Header().Get("Location"))
	}
}

// firmware_error is caller-controlled: it must only ever render as text.
func TestBoardFirmwarePanel_CraftedErrorIsEscaped(t *testing.T) {
	for _, payload := range []string{
		`<script>alert(1)</script>`,
		`</span></div><form action="https://evil.example"><button>Re-enter password</button></form>`,
		`"><img src=x onerror=alert(1)>`,
		`<a href="javascript:alert(1)">click to fix your board</a>`,
		`&lt;b&gt;`,
	} {
		t.Run(payload, func(t *testing.T) {
			panel := firmwarePanel(t, firmwarePage(t, newFirmwareAPIFake(true), url.Values{"firmware_error": {payload}}.Encode()))
			assertNotContains(t, panel, payload, "<script>alert", "<img src=x", `<form action="https://evil.example"`, `<a href="javascript:`)
			start := strings.Index(panel, `role="alert"`)
			if start < 0 {
				t.Fatalf("no alert in %q", panel)
			}
			alert := panel[start:]
			inner := alert[strings.Index(alert, "<span>")+len("<span>") : strings.Index(alert, "</span>")]
			if strings.ContainsAny(inner, `<>"`) {
				t.Errorf("alert text has unescaped markup: %q", inner)
			}
		})
	}
}

func TestBoardHistory_ReleaseStates(t *testing.T) {
	f := newFirmwareAPIFake(true)
	entry := func(build int64, state leaflabapipb.FirmwareApprovalState) *leaflabapipb.BoardFirmwareHistoryEntry {
		return &leaflabapipb.BoardFirmwareHistoryEntry{Release: firmwareRelease(build, build), ApprovalState: state}
	}
	running := entry(41, leaflabapipb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_INSTALLED)
	running.Running = true
	withdrawn := entry(40, leaflabapipb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_CANCELLED)
	withdrawn.Release.WithdrawnAt = timestamppb.Now()
	f.history = []*leaflabapipb.BoardFirmwareHistoryEntry{
		running, withdrawn,
		entry(39, leaflabapipb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_SUPERSEDED),
		entry(38, leaflabapipb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_UNSPECIFIED),
	}
	body := firmwarePage(t, f, "")
	assertContains(t, body, "Running", "Installed", "Cancelled", "Withdrawn", "Superseded", "Too old to install")
	assertNotContains(t, body, "Approve build")
}

// Each tab fetches only its own data, and the notices show on all of them.
func TestBoardTabs_LoadOnlyTheirOwnData(t *testing.T) {
	for tab, want := range map[string]struct{ figures, history, forest int }{
		"overview": {figures: 1},
		"history":  {history: 1},
		"edit":     {forest: 1},
	} {
		t.Run(tab, func(t *testing.T) {
			f := newFirmwareAPIFake(true)
			f.status.PendingRelease = firmwareRelease(3, 43)
			body := firmwarePage(t, f, "tab="+tab)
			assertContains(t, body, "Build 43 is approved and waiting", "Build 41")
			if len(f.queryReadingsReqs) != want.figures || f.historyReqs != want.history || len(f.regionTreeRoots) != want.forest {
				t.Errorf("figures=%d history=%d forest=%d, want %+v", len(f.queryReadingsReqs), f.historyReqs, len(f.regionTreeRoots), want)
			}
		})
	}
}
