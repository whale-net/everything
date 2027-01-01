package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

const (
	setupProposalHandlerSub      = "setup-proposal-handler-user"
	setupProposalHandlerUsername = "proposal-alice"
)

// setupProposalHandlerFake is a stateful in-process stand-in for the
// LeafLabAPI slice the approval page uses. Approve/Decline transition at most
// once, mirroring LeafLab's atomic pending-to-decided guard.
type setupProposalHandlerFake struct {
	leaflabapipb.LeafLabAPIClient

	mu              sync.Mutex
	proposal        *leaflabapipb.SetupChangeProposal
	proposals       []*leaflabapipb.SetupChangeProposal
	boardDetail     *leaflabapipb.GetBoardDetailResponse
	boardDetailErr  error
	regionTree      *leaflabapipb.GetRegionTreeResponse
	regionTreeErr   error
	settingsEnabled bool
	settingsErr     error
	getErr          error
	listErr         error

	boardDetailIDs []int64
	getIDs         []int64
	approveCalls   int
	declineCalls   int
	applied        int
}

func newSetupProposalHandlerFake() *setupProposalHandlerFake {
	return &setupProposalHandlerFake{
		settingsEnabled: true,
		boardDetail: &leaflabapipb.GetBoardDetailResponse{
			BoardId:   1,
			DeviceId:  "leaflab-proposal0001",
			BoardName: "Old Shed",
		},
	}
}

func (f *setupProposalHandlerFake) pendingRename() *leaflabapipb.SetupChangeProposal {
	return &leaflabapipb.SetupChangeProposal{
		ProposalId: 1,
		Kind:       leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
		BoardId:    1,
		State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
		Change: &leaflabapipb.SetupChangeProposal_RenameBoard{
			RenameBoard: &leaflabapipb.RenameBoardRequest{BoardId: 1, Name: "New Shed"},
		},
	}
}

func (f *setupProposalHandlerFake) GetSetupChangeProposal(_ context.Context, in *leaflabapipb.GetSetupChangeProposalRequest, _ ...grpc.CallOption) (*leaflabapipb.GetSetupChangeProposalResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getIDs = append(f.getIDs, in.GetProposalId())
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.proposal == nil || f.proposal.GetProposalId() != in.GetProposalId() {
		return nil, status.Errorf(codes.NotFound, "setup change proposal %d not found", in.GetProposalId())
	}
	clone := proto.Clone(f.proposal).(*leaflabapipb.SetupChangeProposal)
	return &leaflabapipb.GetSetupChangeProposalResponse{Proposal: clone}, nil
}

func (f *setupProposalHandlerFake) ListSetupChangeProposals(_ context.Context, _ *leaflabapipb.ListSetupChangeProposalsRequest, _ ...grpc.CallOption) (*leaflabapipb.ListSetupChangeProposalsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	resp := &leaflabapipb.ListSetupChangeProposalsResponse{}
	for _, p := range f.proposals {
		resp.Proposals = append(resp.Proposals, proto.Clone(p).(*leaflabapipb.SetupChangeProposal))
	}
	return resp, nil
}

func (f *setupProposalHandlerFake) ApproveSetupChange(_ context.Context, in *leaflabapipb.ApproveSetupChangeRequest, _ ...grpc.CallOption) (*leaflabapipb.ApproveSetupChangeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.approveCalls++
	if f.proposal == nil || f.proposal.GetProposalId() != in.GetProposalId() {
		return nil, status.Errorf(codes.NotFound, "setup change proposal %d not found", in.GetProposalId())
	}
	if !f.settingsEnabled {
		if f.proposal.State == leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING {
			f.proposal.State = leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED
			f.proposal.RefusalReason = "Turn on Allow the setup agent to change my configuration on your Settings page to allow changes."
		}
		return nil, status.Error(codes.PermissionDenied, "setup agent changes are switched off")
	}
	if f.proposal.State != leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING {
		return nil, status.Errorf(codes.FailedPrecondition, "setup change proposal %d is already decided", in.GetProposalId())
	}
	f.proposal.State = leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED
	f.proposal.Outcome = leaflabapipb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED
	f.applied++
	clone := proto.Clone(f.proposal).(*leaflabapipb.SetupChangeProposal)
	return &leaflabapipb.ApproveSetupChangeResponse{Proposal: clone}, nil
}

func (f *setupProposalHandlerFake) DeclineSetupChange(_ context.Context, in *leaflabapipb.DeclineSetupChangeRequest, _ ...grpc.CallOption) (*leaflabapipb.DeclineSetupChangeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.declineCalls++
	if f.proposal == nil || f.proposal.GetProposalId() != in.GetProposalId() {
		return nil, status.Errorf(codes.NotFound, "setup change proposal %d not found", in.GetProposalId())
	}
	if f.proposal.State != leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING {
		return nil, status.Errorf(codes.FailedPrecondition, "setup change proposal %d is already decided", in.GetProposalId())
	}
	f.proposal.State = leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_DECLINED
	clone := proto.Clone(f.proposal).(*leaflabapipb.SetupChangeProposal)
	return &leaflabapipb.DeclineSetupChangeResponse{Proposal: clone}, nil
}

func (f *setupProposalHandlerFake) GetBoardDetail(_ context.Context, in *leaflabapipb.GetBoardDetailRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardDetailResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.boardDetailIDs = append(f.boardDetailIDs, in.GetBoardId())
	if f.boardDetailErr != nil {
		return nil, f.boardDetailErr
	}
	if f.boardDetail == nil {
		return &leaflabapipb.GetBoardDetailResponse{}, nil
	}
	return proto.Clone(f.boardDetail).(*leaflabapipb.GetBoardDetailResponse), nil
}

func (f *setupProposalHandlerFake) GetRegionTree(_ context.Context, _ *leaflabapipb.GetRegionTreeRequest, _ ...grpc.CallOption) (*leaflabapipb.GetRegionTreeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.regionTreeErr != nil {
		return nil, f.regionTreeErr
	}
	if f.regionTree == nil {
		return &leaflabapipb.GetRegionTreeResponse{}, nil
	}
	return f.regionTree, nil
}

func (f *setupProposalHandlerFake) GetSetupAgentSettings(_ context.Context, _ *leaflabapipb.GetSetupAgentSettingsRequest, _ ...grpc.CallOption) (*leaflabapipb.GetSetupAgentSettingsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.settingsErr != nil {
		return nil, f.settingsErr
	}
	return &leaflabapipb.GetSetupAgentSettingsResponse{SetupAgentChangesEnabled: f.settingsEnabled}, nil
}

func newSetupProposalHandlerTestApp(t *testing.T, fake *setupProposalHandlerFake) (*App, *http.ServeMux, *http.Cookie) {
	t.Helper()
	app, mux := newSetupHelpProtectedTestMux(t, newSetupHelpFake())
	app.api = &LeafLabClient{api: fake}
	cookie := setupHelpSessionCookie(t, setupProposalHandlerSub, setupProposalHandlerUsername)
	return app, mux, cookie
}

func TestSetupProposalPage_RendersStoredProposalOldAndNewValues(t *testing.T) {
	fake := newSetupProposalHandlerFake()
	fake.proposal = fake.pendingRename()
	_, mux, cookie := newSetupProposalHandlerTestApp(t, fake)

	rec := setupHelpDo(t, mux, http.MethodGet, "/help/setup/changes/1", cookie, nil, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET proposal status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Rename the board",
		"Waiting for your decision",
		"On board Old Shed",
		"Old Shed",
		"New Shed",
		`action="/help/setup/changes/1/approve"`,
		`action="/help/setup/changes/1/decline"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("proposal page missing %q:\n%s", want, body)
		}
	}
	if !slices.Equal(fake.boardDetailIDs, []int64{1}) {
		t.Errorf("board detail requested ids = %v, want [1]", fake.boardDetailIDs)
	}
	if fake.approveCalls != 0 || fake.declineCalls != 0 {
		t.Errorf("GET proposal made decisions: approve=%d decline=%d", fake.approveCalls, fake.declineCalls)
	}
}

func TestSetupProposalPage_ShowsNowUnknownWhenBoardReadFails(t *testing.T) {
	fake := newSetupProposalHandlerFake()
	fake.proposal = fake.pendingRename()
	fake.boardDetailErr = status.Error(codes.Internal, "board lookup failed")
	_, mux, cookie := newSetupProposalHandlerTestApp(t, fake)

	rec := setupHelpDo(t, mux, http.MethodGet, "/help/setup/changes/1", cookie, nil, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET proposal status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"Unknown", "New Shed"} {
		if !strings.Contains(body, want) {
			t.Errorf("proposal page missing %q when board read fails:\n%s", want, body)
		}
	}
	if strings.Contains(body, "Could not load this change proposal") {
		t.Errorf("board read failure hid the stored proposal:\n%s", body)
	}
}

func TestSetupProposalPage_ListsEveryRetiredSensor(t *testing.T) {
	fake := newSetupProposalHandlerFake()
	fake.boardDetail = &leaflabapipb.GetBoardDetailResponse{
		BoardId:   1,
		DeviceId:  "leaflab-proposal0001",
		BoardName: "Old Shed",
		Sensors: []*leaflabapipb.SensorDetail{
			{SensorId: 11, SensorName: "Old Soil"},
			{SensorId: 12, SensorName: "Old Air"},
		},
	}
	fake.proposal = &leaflabapipb.SetupChangeProposal{
		ProposalId: 1,
		Kind:       leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_ADD_SENSOR_CHIP,
		BoardId:    1,
		State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
		Change: &leaflabapipb.SetupChangeProposal_AddSensorChip{
			AddSensorChip: &leaflabapipb.AddSensorChipRequest{
				BoardId:    1,
				ChipType:   configpb.ChipType_CHIP_TYPE_SHT3X,
				I2CAddress: 0x44,
				Sensors: []*leaflabapipb.ChipSensorName{
					{SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE, Name: "Canopy Temp"},
				},
			},
		},
		RetiredSensors: []*leaflabapipb.SensorToRetire{
			{SensorId: 11, Need: "name"},
			{SensorId: 12, Need: "hardware"},
			{SensorId: 13, Need: "capacity"},
		},
	}
	_, mux, cookie := newSetupProposalHandlerTestApp(t, fake)

	rec := setupHelpDo(t, mux, http.MethodGet, "/help/setup/changes/1", cookie, nil, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET proposal status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Canopy Temp (temperature)",
		"Old Soil",
		"Its name is needed by this change.",
		"Old Air",
		"Its hardware is needed by this change.",
		"Sensor #13",
		"Its slot capacity is needed by this change.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("proposal page missing retired sensor detail %q:\n%s", want, body)
		}
	}
}

func TestSetupProposalPage_SettingOffSaysWhereToAllow(t *testing.T) {
	fake := newSetupProposalHandlerFake()
	fake.settingsEnabled = false
	fake.proposal = fake.pendingRename()
	_, mux, cookie := newSetupProposalHandlerTestApp(t, fake)

	rec := setupHelpDo(t, mux, http.MethodGet, "/help/setup/changes/1", cookie, nil, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET proposal status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="setup-proposal-setting-off"`,
		`href="/settings"`,
		"Allow the setup agent to change my configuration",
		`id="setup-proposal-decline"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("setting-off page missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `id="setup-proposal-approve"`) {
		t.Errorf("setting-off page offers Approve:\n%s", body)
	}
}

func TestSetupProposalApprove_AppliesOnceAndDecidedPageShowsResult(t *testing.T) {
	fake := newSetupProposalHandlerFake()
	fake.proposal = fake.pendingRename()
	_, mux, cookie := newSetupProposalHandlerTestApp(t, fake)

	first := setupHelpDo(t, mux, http.MethodPost, "/help/setup/changes/1/approve", cookie, nil, false)
	if first.Code != http.StatusSeeOther || first.Header().Get("Location") != "/help/setup/changes/1" {
		t.Fatalf("approve status = %d, Location = %q; want 303 to proposal page", first.Code, first.Header().Get("Location"))
	}
	if fake.approveCalls != 1 || fake.applied != 1 {
		t.Fatalf("after approve: calls = %d, applied = %d, want 1 and 1", fake.approveCalls, fake.applied)
	}

	reloaded := setupHelpDo(t, mux, http.MethodGet, "/help/setup/changes/1", cookie, nil, false)
	if reloaded.Code != http.StatusOK {
		t.Fatalf("GET decided proposal status = %d, want 200; body: %s", reloaded.Code, reloaded.Body.String())
	}
	body := reloaded.Body.String()
	for _, want := range []string{
		"Applied",
		"This change was applied to your board.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("decided page missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `id="setup-proposal-approve"`) || strings.Contains(body, `action="/help/setup/changes/1/approve"`) {
		t.Errorf("decided page still offers Approve:\n%s", body)
	}
	if fake.approveCalls != 1 || fake.applied != 1 {
		t.Errorf("reloading the decided page changed application state: calls = %d, applied = %d", fake.approveCalls, fake.applied)
	}

	second := setupHelpDo(t, mux, http.MethodPost, "/help/setup/changes/1/approve", cookie, nil, false)
	if second.Code != http.StatusSeeOther || second.Header().Get("Location") != "/help/setup/changes/1" {
		t.Fatalf("second click status = %d, Location = %q; want 303 to proposal page", second.Code, second.Header().Get("Location"))
	}
	if fake.approveCalls != 2 || fake.applied != 1 {
		t.Errorf("second click applied the change again: calls = %d, applied = %d", fake.approveCalls, fake.applied)
	}
}

func TestSetupProposalDecline_MarksDeclinedAndShowsResult(t *testing.T) {
	fake := newSetupProposalHandlerFake()
	fake.proposal = fake.pendingRename()
	_, mux, cookie := newSetupProposalHandlerTestApp(t, fake)

	rec := setupHelpDo(t, mux, http.MethodPost, "/help/setup/changes/1/decline", cookie, nil, false)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/help/setup/changes/1" {
		t.Fatalf("decline status = %d, Location = %q; want 303 to proposal page", rec.Code, rec.Header().Get("Location"))
	}
	if fake.declineCalls != 1 || fake.approveCalls != 0 || fake.applied != 0 {
		t.Fatalf("after decline: decline=%d approve=%d applied=%d", fake.declineCalls, fake.approveCalls, fake.applied)
	}

	page := setupHelpDo(t, mux, http.MethodGet, "/help/setup/changes/1", cookie, nil, false)
	body := page.Body.String()
	for _, want := range []string{"Declined", "No change was made."} {
		if !strings.Contains(body, want) {
			t.Errorf("declined page missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `id="setup-proposal-approve"`) || strings.Contains(body, `id="setup-proposal-decline"`) {
		t.Errorf("declined page still offers decision controls:\n%s", body)
	}
}

func TestSetupProposalPage_ShowsWaitingOnBoardAndRefusalReason(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(*leaflabapipb.SetupChangeProposal)
		contains []string
	}{
		{
			name: "waiting on board",
			mutate: func(p *leaflabapipb.SetupChangeProposal) {
				p.State = leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED
				p.Outcome = leaflabapipb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_WAITING_ON_BOARD
			},
			contains: []string{
				"Waiting on the board",
				"It is not done yet.",
				"The board has not answered yet. Reload this page to check again.",
			},
		},
		{
			name: "refused with reason",
			mutate: func(p *leaflabapipb.SetupChangeProposal) {
				p.State = leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED
				p.RefusalReason = "Address 0x44 is already in use on channel 1"
			},
			contains: []string{
				"Refused",
				"LeafLab refused this change.",
				"LeafLab's reason: Address 0x44 is already in use on channel 1",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newSetupProposalHandlerFake()
			fake.proposal = fake.pendingRename()
			tc.mutate(fake.proposal)
			_, mux, cookie := newSetupProposalHandlerTestApp(t, fake)

			rec := setupHelpDo(t, mux, http.MethodGet, "/help/setup/changes/1", cookie, nil, false)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET proposal status = %d, want 200; body: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			for _, want := range tc.contains {
				if !strings.Contains(body, want) {
					t.Errorf("decided page missing %q:\n%s", want, body)
				}
			}
			if strings.Contains(body, `id="setup-proposal-approve"`) || strings.Contains(body, `id="setup-proposal-decline"`) {
				t.Errorf("decided page still offers decision controls:\n%s", body)
			}
		})
	}
}

func TestSetupProposalPage_InvalidIDAndLoadErrors(t *testing.T) {
	fake := newSetupProposalHandlerFake()
	fake.proposal = fake.pendingRename()
	_, mux, cookie := newSetupProposalHandlerTestApp(t, fake)

	invalid := setupHelpDo(t, mux, http.MethodGet, "/help/setup/changes/not-a-number", cookie, nil, false)
	if invalid.Code != http.StatusNotFound {
		t.Errorf("non-numeric id status = %d, want 404", invalid.Code)
	}

	missing := setupHelpDo(t, mux, http.MethodGet, "/help/setup/changes/999", cookie, nil, false)
	if missing.Code != http.StatusNotFound {
		t.Errorf("unknown proposal status = %d, want 404", missing.Code)
	}

	fake.getErr = status.Error(codes.Internal, "proposal store unavailable")
	failed := setupHelpDo(t, mux, http.MethodGet, "/help/setup/changes/1", cookie, nil, false)
	if failed.Code != http.StatusOK {
		t.Fatalf("load-error page status = %d, want 200; body: %s", failed.Code, failed.Body.String())
	}
	body := failed.Body.String()
	if !strings.Contains(body, "Could not load this change proposal. Try again.") {
		t.Errorf("load-error page missing error notice:\n%s", body)
	}
	if strings.Contains(body, `id="setup-proposal-approve"`) || strings.Contains(body, `id="setup-proposal-decline"`) {
		t.Errorf("load-error page offers decision controls:\n%s", body)
	}
}

func TestSetupProposalDecisions_GetDoesNotApplyAndRequireSession(t *testing.T) {
	fake := newSetupProposalHandlerFake()
	fake.proposal = fake.pendingRename()
	_, mux, cookie := newSetupProposalHandlerTestApp(t, fake)

	if cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("session cookie SameSite = %v, want Lax", cookie.SameSite)
	}

	for _, path := range []string{
		"/help/setup/changes/1/approve",
		"/help/setup/changes/1/decline",
	} {
		rec := setupHelpDo(t, mux, http.MethodGet, path, cookie, nil, false)
		if rec.Header().Get("Location") == "/help/setup/changes/1" {
			t.Errorf("GET %s redirected like a decision: status = %d", path, rec.Code)
		}
	}

	anon := setupHelpDo(t, mux, http.MethodPost, "/help/setup/changes/1/approve", nil, nil, false)
	if anon.Code != http.StatusSeeOther || !strings.HasPrefix(anon.Header().Get("Location"), "/auth/login") {
		t.Errorf("unauthenticated approve status = %d, Location = %q; want 303 to login", anon.Code, anon.Header().Get("Location"))
	}
	if fake.approveCalls != 0 || fake.declineCalls != 0 || fake.applied != 0 {
		t.Errorf("unauthenticated/GET requests changed proposal state: approve=%d decline=%d applied=%d",
			fake.approveCalls, fake.declineCalls, fake.applied)
	}
	if fake.proposal.GetState() != leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING {
		t.Errorf("proposal state = %v, want pending", fake.proposal.GetState())
	}
}

func TestSetupProposalApprove_SettingOffRedirectsToWhereToAllow(t *testing.T) {
	fake := newSetupProposalHandlerFake()
	fake.settingsEnabled = false
	fake.proposal = fake.pendingRename()
	_, mux, cookie := newSetupProposalHandlerTestApp(t, fake)

	rec := setupHelpDo(t, mux, http.MethodPost, "/help/setup/changes/1/approve", cookie, nil, false)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/help/setup/changes/1" {
		t.Fatalf("approve with setting off status = %d, Location = %q", rec.Code, rec.Header().Get("Location"))
	}
	if fake.applied != 0 {
		t.Errorf("setting-off approve applied the change")
	}

	page := setupHelpDo(t, mux, http.MethodGet, "/help/setup/changes/1", cookie, nil, false)
	body := page.Body.String()
	for _, want := range []string{
		"Refused",
		"Settings page",
		`href="/settings"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("refused setting-off page missing %q:\n%s", want, body)
		}
	}
}

func TestSetupHelpPage_ListsPendingProposalsFromLeafLabNotModelText(t *testing.T) {
	backend := newSetupHelpFake()
	backend.seedConversation(setupProposalHandlerSub, "what next?",
		"Try /help/setup/changes/99 or <a href=\"/help/setup/changes/98\">this</a>")
	fake := newSetupProposalHandlerFake()
	fake.proposals = []*leaflabapipb.SetupChangeProposal{
		{
			ProposalId: 1,
			Kind:       leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
			State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
		},
		{
			ProposalId: 2,
			Kind:       leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RETIRE_SENSOR,
			State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
		},
		{
			ProposalId: 3,
			Kind:       leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_SENSOR,
			State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED,
		},
		{
			ProposalId: 4,
			Kind:       leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_ADD_SENSOR_CHIP,
			State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_DECLINED,
		},
	}
	app, mux := newSetupHelpProtectedTestMux(t, backend)
	app.api = &LeafLabClient{api: fake}
	cookie := setupHelpSessionCookie(t, setupProposalHandlerSub, setupProposalHandlerUsername)

	rec := setupHelpDo(t, mux, http.MethodGet, "/help/setup", cookie, nil, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /help/setup status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="setup-help-proposals"`,
		`href="/help/setup/changes/1"`,
		`href="/help/setup/changes/2"`,
		"Rename the board",
		"Retire a sensor",
		"Try /help/setup/changes/99",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("setup help page missing %q:\n%s", want, body)
		}
	}
	for _, unwanted := range []string{
		`href="/help/setup/changes/3"`,
		`href="/help/setup/changes/4"`,
		`href="/help/setup/changes/99"`,
		`href="/help/setup/changes/98"`,
	} {
		if strings.Contains(body, unwanted) {
			t.Errorf("setup help page contains unexpected proposal link %q:\n%s", unwanted, body)
		}
	}
}

func TestSetupHelpPage_ProposalListFailureStillServes(t *testing.T) {
	fake := newSetupProposalHandlerFake()
	fake.listErr = status.Error(codes.Internal, "proposal list unavailable")
	app, mux := newSetupHelpProtectedTestMux(t, newSetupHelpFake())
	app.api = &LeafLabClient{api: fake}
	cookie := setupHelpSessionCookie(t, setupProposalHandlerSub, setupProposalHandlerUsername)

	rec := setupHelpDo(t, mux, http.MethodGet, "/help/setup", cookie, nil, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /help/setup with proposal list failure status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `id="setup-help-proposals"`) {
		t.Errorf("failed proposal list rendered proposal section:\n%s", rec.Body.String())
	}
}
