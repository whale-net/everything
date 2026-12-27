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
	dl   *pb.DownloadFirmwareResponse
	reqs []*pb.ListFirmwareArtifactsRequest
}

func (f *fakeFirmwareArtifactClient) ListFirmwareArtifacts(ctx context.Context, in *pb.ListFirmwareArtifactsRequest, opts ...grpc.CallOption) (*pb.ListFirmwareArtifactsResponse, error) {
	f.reqs = append(f.reqs, in)
	return f.resp, nil
}

func (f *fakeFirmwareArtifactClient) DownloadFirmware(ctx context.Context, in *pb.DownloadFirmwareRequest, opts ...grpc.CallOption) (*pb.DownloadFirmwareResponse, error) {
	return f.dl, nil
}

type fakeFirmwarePromoClient struct {
	pb.PromotionRegistryClient
	promos []*pb.Promotion
}

func (f *fakeFirmwarePromoClient) ListPromotions(ctx context.Context, in *pb.ListPromotionsRequest, opts ...grpc.CallOption) (*pb.ListPromotionsResponse, error) {
	return &pb.ListPromotionsResponse{Promotions: f.promos}, nil
}

func serveFirmware(art *fakeFirmwareArtifactClient, target string) string {
	return serveFirmwarePromos(art, nil, target)
}

func serveFirmwarePromos(art *fakeFirmwareArtifactClient, promos []*pb.Promotion, target string) string {
	apps := &fakeAppClient{listAppsResp: &pb.ListAppsResponse{Apps: []*pb.App{{Domain: "leaflab", Name: "fw", AppType: "firmware"}}}}
	app := &App{registry: &RegistryClient{Artifact: art, App: apps, Promotion: &fakeFirmwarePromoClient{promos: promos}}}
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

func TestFirmwareList_HintAndRatchetBadge(t *testing.T) {
	art := &fakeFirmwareArtifactClient{resp: &pb.ListFirmwareArtifactsResponse{Firmware: []*pb.FirmwareArtifact{
		{Artifact: &pb.Artifact{ArtifactId: "a5"}, BuildNumber: 5},
		{Artifact: &pb.Artifact{ArtifactId: "a9"}, BuildNumber: 9},
	}}}
	promos := []*pb.Promotion{{ArtifactId: "a9", EnvironmentKey: "prod"}}
	body := serveFirmwarePromos(art, promos, "/firmware?owner=leaflab/fw")
	if !strings.Contains(body, "not promoted") {
		t.Errorf("missing built-not-promoted hint")
	}
	if !strings.Contains(body, "Below ratchet") && !strings.Contains(body, "below ratchet") {
		t.Errorf("missing below-ratchet badge")
	}
	if !strings.Contains(body, "/firmware/download?artifact_id=a5") {
		t.Errorf("missing download link")
	}
}

func TestFirmwareDownload_Redirects(t *testing.T) {
	art := &fakeFirmwareArtifactClient{dl: &pb.DownloadFirmwareResponse{Url: "https://s3.example/x?sig=1"}}
	app := &App{registry: &RegistryClient{Artifact: art}}
	rec := httptest.NewRecorder()
	app.handleFirmwareDownload(rec, httptest.NewRequest(http.MethodGet, "/firmware/download?artifact_id=a1", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "https://s3.example/x?sig=1" {
		t.Errorf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestFirmwareList_OffersOnlyFirmwareApps(t *testing.T) {
	apps := &fakeAppClient{listAppsResp: &pb.ListAppsResponse{Apps: []*pb.App{
		{Domain: "leaflab", Name: "fw", AppType: "firmware"},
		{Domain: "manmanv2", Name: "control-api", AppType: "external-api"},
		{Domain: "tools", Name: "cli", AppType: "binary"},
	}}}
	app := &App{registry: &RegistryClient{Artifact: &fakeFirmwareArtifactClient{}, App: apps, Promotion: &fakeFirmwarePromoClient{}}}
	rec := httptest.NewRecorder()
	app.handleFirmware(rec, httptest.NewRequest(http.MethodGet, "/firmware", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "leaflab/fw") {
		t.Errorf("expected firmware app leaflab/fw in picker; got %q", body)
	}
	for _, bad := range []string{"manmanv2/control-api", "tools/cli"} {
		if strings.Contains(body, bad) {
			t.Errorf("non-firmware app %s must not be offered; got %q", bad, body)
		}
	}
}
