package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

type fakeCodeClient struct {
	leaflabapipb.LeafLabAPIClient
	err error
}

func (f *fakeCodeClient) CreateEnrolmentCode(context.Context, *leaflabapipb.CreateEnrolmentCodeRequest, ...grpc.CallOption) (*leaflabapipb.CreateEnrolmentCodeResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &leaflabapipb.CreateEnrolmentCodeResponse{Code: "ABCDE-FGHJK", ExpiresAt: timestamppb.New(time.Date(2026, 1, 1, 12, 15, 0, 0, time.UTC))}, nil
}

func (f *fakeCodeClient) CreateRepairCode(context.Context, *leaflabapipb.CreateRepairCodeRequest, ...grpc.CallOption) (*leaflabapipb.CreateRepairCodeResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &leaflabapipb.CreateRepairCodeResponse{Code: "QRSTU-VWXYZ", ExpiresAt: timestamppb.New(time.Date(2026, 1, 1, 12, 15, 0, 0, time.UTC))}, nil
}

func TestHandleCreateEnrolmentCode_ShowsCodeOnceWithExpiry(t *testing.T) {
	app := &App{api: &LeafLabClient{api: &fakeCodeClient{}}}
	rec := httptest.NewRecorder()
	app.handleCreateEnrolmentCode(rec, httptest.NewRequest(http.MethodPost, "/enrolment-codes", nil))

	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "ABCDE-FGHJK") || !strings.Contains(body, "15 minutes") || !strings.Contains(body, "12:15 UTC") {
		t.Fatalf("status %d, body: %s", rec.Code, body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("code response must be no-store")
	}
	if !strings.Contains(body, `hx-post="/enrolment-codes"`) {
		t.Errorf("panel should swap in place via hx-post: %s", body)
	}
}

func TestHandleCreateRepairCode_OwnerSucceeds(t *testing.T) {
	app := &App{api: &LeafLabClient{api: &fakeCodeClient{}}}
	req := httptest.NewRequest(http.MethodPost, "/boards/5/repair-code", nil)
	req.SetPathValue("board_id", "5")
	rec := httptest.NewRecorder()
	app.handleCreateRepairCode(rec, req)
	if !strings.Contains(rec.Body.String(), "QRSTU-VWXYZ") {
		t.Fatalf("body: %s", rec.Body.String())
	}
}

func TestHandleCreateRepairCode_NonOwnerSeesRefusalNoCode(t *testing.T) {
	app := &App{api: &LeafLabClient{api: &fakeCodeClient{err: status.Error(codes.PermissionDenied, "no")}}}
	req := httptest.NewRequest(http.MethodPost, "/boards/5/repair-code", nil)
	req.SetPathValue("board_id", "5")
	rec := httptest.NewRecorder()
	app.handleCreateRepairCode(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, "Only this board") || strings.Contains(body, "QRSTU") {
		t.Fatalf("body: %s", body)
	}
}

func TestHandleCreateRepairCode_BadBoardID_NotFound(t *testing.T) {
	app := &App{api: &LeafLabClient{api: &fakeCodeClient{}}}
	req := httptest.NewRequest(http.MethodPost, "/boards/x/repair-code", nil)
	req.SetPathValue("board_id", "x")
	rec := httptest.NewRecorder()
	app.handleCreateRepairCode(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestHandleCreateEnrolmentCode_Unauthenticated_RedirectsHX(t *testing.T) {
	app := &App{api: &LeafLabClient{api: &fakeCodeClient{err: status.Error(codes.Unauthenticated, "x")}}}
	req := httptest.NewRequest(http.MethodPost, "/enrolment-codes", nil)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	app.handleCreateEnrolmentCode(rec, req)
	if rec.Header().Get("HX-Redirect") == "" {
		t.Fatalf("expected HX-Redirect, got status %d", rec.Code)
	}
}
