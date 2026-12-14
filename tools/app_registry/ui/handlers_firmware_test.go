package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

type fakeFirmwareArtifactClient struct {
	pb.ArtifactRegistryClient
	resp *pb.ListFirmwareArtifactsResponse
	reqs []*pb.ListFirmwareArtifactsRequest
}

func (f *fakeFirmwareArtifactClient) ListFirmwareArtifacts(ctx context.Context, in *pb.ListFirmwareArtifactsRequest, opts ...grpc.CallOption) (*pb.ListFirmwareArtifactsResponse, error) {
	f.reqs = append(f.reqs, in)
	return f.resp, nil
}

func serveFirmware(art *fakeFirmwareArtifactClient, target string) string {
	apps := &fakeAppClient{listAppsResp: &pb.ListAppsResponse{Apps: []*pb.App{{Domain: "leaflab", Name: "fw"}}}}
	app := &App{registry: &RegistryClient{Artifact: art, App: apps}}
	rec := httptest.NewRecorder()
	app.handleFirmware(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec.Body.String()
}

func TestFirmwareList_RendersProvenanceAndNoPromoteAction(t *testing.T) {
	marker := "anchor-1"
	art := &fakeFirmwareArtifactClient{resp: &pb.ListFirmwareArtifactsResponse{Firmware: []*pb.FirmwareArtifact{
		{BuildNumber: 7, GitCommit: "abcdef0123456789", Channel: "stable", KeySlotId: "slot0", HardwareTarget: "esp32s3", ImageSize: 4096, TrustAnchorMarker: &marker},
		{BuildNumber: 8, GitCommit: "1234567890abcdef", Channel: "stable", KeySlotId: "slot1", HardwareTarget: "esp32c3", ImageSize: 2048},
	}}}
	body := serveFirmware(art, "/firmware?owner=leaflab/fw")
	for _, want := range []string{"#7", "abcdef0123", "stable", "slot0", "esp32s3", "4096 B", "anchor-1", "#8", "slot1", "esp32c3", ">absent<"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	if strings.Count(body, ">absent<") != 1 {
		t.Errorf("absent marker should render once")
	}
	for _, bad := range []string{"/promote", "Promote", "Roll back", "/rollback"} {
		if strings.Contains(body, bad) {
			t.Errorf("firmware page must not offer %q", bad)
		}
	}
	if len(art.reqs) != 1 || art.reqs[0].GetOwner() != "leaflab/fw" {
		t.Errorf("unexpected requests %v", art.reqs)
	}
}

func TestFirmwareList_NoOwnerMakesNoFirmwareCall(t *testing.T) {
	art := &fakeFirmwareArtifactClient{}
	body := serveFirmware(art, "/firmware")
	if len(art.reqs) != 0 || !strings.Contains(body, "leaflab/fw") {
		t.Errorf("reqs=%v, owner option missing", art.reqs)
	}
}
