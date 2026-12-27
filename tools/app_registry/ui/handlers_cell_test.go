package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// strictFirmwareClient enforces the server's "<domain>/<app>" owner rule.
type strictFirmwareClient struct {
	*fakeFirmwareArtifactClient
}

func (c *strictFirmwareClient) ListFirmwareArtifacts(ctx context.Context, in *pb.ListFirmwareArtifactsRequest, opts ...grpc.CallOption) (*pb.ListFirmwareArtifactsResponse, error) {
	if d, n, ok := strings.Cut(in.GetOwner(), "/"); !ok || d == "" || n == "" || strings.Contains(n, "/") {
		return nil, status.Errorf(codes.InvalidArgument, "owner %q must be of the form <domain>/<app>", in.GetOwner())
	}
	return c.fakeFirmwareArtifactClient.ListFirmwareArtifacts(ctx, in, opts...)
}

// Hyphenated domain and name: the full name cannot be split on hyphens.
const cellOwnerFullName = "my-dom-fw-app"

func cellApp(promo *fakePromotionClient) *App {
	art := &fakeFirmwareArtifactClient{resp: &pb.ListFirmwareArtifactsResponse{Firmware: []*pb.FirmwareArtifact{
		{Artifact: &pb.Artifact{ArtifactId: "fw-1", Version: "b1"}},
		{Artifact: &pb.Artifact{ArtifactId: "fw-2", Version: "b2"}},
	}}}
	a := newPromoteTestApp(&fakeEnvironmentClient{}, &strictFirmwareClient{art}, promo)
	a.registry.App = &rsAppClient{apps: []*pb.App{{Domain: "my-dom", Name: "fw-app", FullName: cellOwnerFullName}}}
	return a
}

func cellReq(t *testing.T, h http.HandlerFunc, method string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if method == http.MethodGet {
		req = httptest.NewRequest(method, "/deployments/cell/x?"+form.Encode(), nil)
	} else {
		req = httptest.NewRequest(method, "/deployments/cell/x", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	devUserAuth(t).RequireAuthFunc(h)(w, req)
	return w
}

func cellForm(env string, extra url.Values) url.Values {
	v := url.Values{"owner": {cellOwnerFullName}, "kind": {"firmware"}, "env": {env}}
	for k, vs := range extra {
		v[k] = vs
	}
	return v
}

func assertFragment(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	body := w.Body.String()
	if w.Code != http.StatusOK || strings.Contains(body, "<html") || strings.Contains(body, "<!doctype") {
		t.Fatalf("expected an in-place fragment, got %d: %s", w.Code, body)
	}
	return body
}

func TestCellPromote_ShowIsFragmentWithBuildPicker(t *testing.T) {
	app := cellApp(&fakePromotionClient{})
	body := assertFragment(t, cellReq(t, app.handleCellPromote, http.MethodGet, cellForm("dev", nil)))
	if !strings.Contains(body, `value="fw-2" selected`) || !strings.Contains(body, `hx-post="/deployments/cell/promote"`) {
		t.Fatalf("picker/hx-post missing: %s", body)
	}
}

func TestCellPromote_RatchetFailedPreconditionRendersInCell(t *testing.T) {
	promo := &fakePromotionClient{promoteErr: status.Error(codes.FailedPrecondition, "build 1 is below the prod anti-rollback ratchet (build 5)")}
	app := cellApp(promo)
	w := cellReq(t, app.handleCellPromote, http.MethodPost, cellForm("prod", url.Values{"artifact_id": {"fw-1"}, "reason": {"r"}, "idem_key": {"k"}}))
	body := assertFragment(t, w)
	if !strings.Contains(body, "anti-rollback ratchet (build 5)") || !strings.Contains(body, `name="reason"`) {
		t.Fatalf("expected ratchet message with retry form in cell: %s", body)
	}
}

func TestCellPromote_DevBelowRatchetWarningRendersInCell(t *testing.T) {
	promo := &fakePromotionClient{promoteResp: &pb.PromoteResponse{
		Promotion:           &pb.Promotion{PromotionId: "p1", Version: "b1"},
		BelowRatchetWarning: "build 1 is below the prod anti-rollback ratchet (build 5)",
	}}
	app := cellApp(promo)
	body := assertFragment(t, cellReq(t, app.handleCellPromote, http.MethodPost, cellForm("dev", url.Values{"artifact_id": {"fw-1"}, "reason": {"r"}})))
	if !strings.Contains(body, "Promoted b1") || !strings.Contains(body, "ratchet (build 5)") {
		t.Fatalf("expected success plus warning: %s", body)
	}
}

func prodRatchetPromo() *fakePromotionClient {
	return &fakePromotionClient{
		rollbackPreviewResp: &pb.RollbackResponse{DryRun: true, Promotion: &pb.Promotion{PromotionId: "t", Version: "b2"}},
		listPromotionsResp: &pb.ListPromotionsResponse{Promotions: []*pb.Promotion{
			{EnvironmentKey: "prod", Version: "b5"},
		}},
	}
}

func TestCellRollback_ProdBelowRatchetShowsAckAndSendsIt(t *testing.T) {
	promo := prodRatchetPromo()
	app := cellApp(promo)
	body := assertFragment(t, cellReq(t, app.handleCellRollback, http.MethodGet, cellForm("prod", nil)))
	if !strings.Contains(body, "build 5") || !strings.Contains(body, `name="acknowledge_anti_rollback"`) {
		t.Fatalf("expected ratchet build and ack checkbox: %s", body)
	}
	form := cellForm("prod", url.Values{"reason": {"r"}, "idem_key": {"k"}})
	// Unacknowledged: blocked in the cell, no commit RPC.
	body = assertFragment(t, cellReq(t, app.handleCellRollback, http.MethodPost, form))
	if !strings.Contains(body, "Tick the acknowledgement") {
		t.Fatalf("expected ack prompt: %s", body)
	}
	form.Set("acknowledge_anti_rollback", "true")
	body = assertFragment(t, cellReq(t, app.handleCellRollback, http.MethodPost, form))
	var commit *pb.RollbackRequest
	for _, c := range promo.rollbackCalls {
		if !c.GetDryRun() {
			commit = c
		}
	}
	if commit == nil || !commit.GetAcknowledgeAntiRollback() || !strings.Contains(body, "Rolled back") {
		t.Fatalf("expected acknowledged commit, got %+v body %s", commit, body)
	}
}

func TestCellRollback_FailedPreconditionMessageInCell(t *testing.T) {
	promo := prodRatchetPromo()
	promo.rollbackErr = status.Error(codes.FailedPrecondition, "ratchet refused")
	app := cellApp(promo)
	body := assertFragment(t, cellReq(t, app.handleCellRollback, http.MethodPost,
		cellForm("prod", url.Values{"reason": {"r"}, "acknowledge_anti_rollback": {"true"}})))
	if !strings.Contains(body, "ratchet refused") {
		t.Fatalf("expected error in cell: %s", body)
	}
}

func TestCellPromote_FullNameOwnerIsResolvedForFirmwareRPC(t *testing.T) {
	app := cellApp(&fakePromotionClient{})
	body := assertFragment(t, cellReq(t, app.handleCellPromote, http.MethodGet, cellForm("dev", nil)))
	if strings.Contains(body, "must be of the form") || !strings.Contains(body, `value="fw-2" selected`) {
		t.Fatalf("picker should list builds for a full-name owner: %s", body)
	}
	app = cellApp(&fakePromotionClient{promoteResp: &pb.PromoteResponse{Promotion: &pb.Promotion{PromotionId: "p1", Version: "b2"}}})
	body = assertFragment(t, cellReq(t, app.handleCellPromote, http.MethodPost, cellForm("dev", url.Values{"artifact_id": {"fw-2"}, "reason": {"r"}})))
	if strings.Contains(body, "must be of the form") || !strings.Contains(body, "Promoted b2") {
		t.Fatalf("promote should succeed for a full-name owner: %s", body)
	}
}

func TestCellRollback_FullNameOwnerPassedToPromotionRPC(t *testing.T) {
	promo := &fakePromotionClient{rollbackResp: &pb.RollbackResponse{Promotion: &pb.Promotion{PromotionId: "p2", Version: "b1"}}}
	app := cellApp(promo)
	body := assertFragment(t, cellReq(t, app.handleCellRollback, http.MethodPost, cellForm("dev", url.Values{"reason": {"r"}})))
	if strings.Contains(body, "must be of the form") || len(promo.rollbackCalls) == 0 || promo.rollbackCalls[len(promo.rollbackCalls)-1].GetOwnerFullName() != cellOwnerFullName {
		t.Fatalf("rollback should send the full name: %s calls=%v", body, promo.rollbackCalls)
	}
}

func TestFirmwarePage_DeploymentsLinkOwnerFullNameLoadsBuilds(t *testing.T) {
	art := &fakeFirmwareArtifactClient{resp: &pb.ListFirmwareArtifactsResponse{Firmware: []*pb.FirmwareArtifact{{BuildNumber: 4, Artifact: &pb.Artifact{ArtifactId: "a4", Version: "b4"}}}}}
	app := &App{registry: &RegistryClient{
		Artifact:  &strictFirmwareClient{art},
		App:       &rsAppClient{apps: []*pb.App{{Domain: "my-dom", Name: "fw-app", FullName: cellOwnerFullName}}},
		Promotion: &fakeFirmwarePromoClient{},
	}}
	rec := httptest.NewRecorder()
	app.handleFirmware(rec, httptest.NewRequest(http.MethodGet, "/firmware?owner="+cellOwnerFullName, nil))
	body := rec.Body.String()
	if strings.Contains(body, "must be of the form") || !strings.Contains(body, "/firmware/download?artifact_id=a4") {
		t.Fatalf("firmware page should list builds for a full-name owner: %s", body)
	}
}
