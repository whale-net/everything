package main

import (
	"context"
	"sort"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/ui/viewdata"
)

const (
	firmwareProdEnv = "prod"
	// firmwareMaxPages bounds the build-history walk.
	firmwareMaxPages = 50
)

// firmwareOwner maps a deployments-grid owner full name ("<domain>-<app>") to
// the "<domain>/<app>" form every firmware RPC requires, via the app record
// (never by splitting on hyphens). An owner already in that form passes through.
func firmwareOwner(ctx context.Context, registry *RegistryClient, owner string) (string, error) {
	if strings.Contains(owner, "/") {
		return owner, nil
	}
	resp, err := registry.App.GetApp(ctx, &pb.GetAppRequest{FullName: owner})
	if err != nil {
		return "", err
	}
	a := resp.GetApp()
	if a.GetDomain() == "" || a.GetName() == "" {
		return "", status.Errorf(codes.NotFound, "app %q not found", owner)
	}
	return a.GetDomain() + "/" + a.GetName(), nil
}

// buildFirmwareRows returns every recorded build for owner ("<domain>/<app>"),
// newest first, each annotated with its promotion status.
func (app *App) buildFirmwareRows(ctx context.Context, owner string) ([]*viewdata.FirmwareBuildRow, error) {
	owner, err := firmwareOwner(ctx, app.registry, owner)
	if err != nil {
		return nil, err
	}
	var all []*pb.FirmwareArtifact
	token := ""
	for i := 0; i < firmwareMaxPages; i++ {
		resp, err := app.registry.Artifact.ListFirmwareArtifacts(ctx, &pb.ListFirmwareArtifactsRequest{Owner: owner, PageToken: token})
		if err != nil {
			return nil, err
		}
		all = append(all, resp.GetFirmware()...)
		token = resp.GetNextPageToken()
		if token == "" {
			break
		}
	}

	var promos []*pb.Promotion
	token = ""
	for i := 0; i < firmwareMaxPages; i++ {
		resp, err := app.registry.Promotion.ListPromotions(ctx, &pb.ListPromotionsRequest{
			OwnerFullName:  strings.Replace(owner, "/", "-", 1),
			IncludeHistory: true,
			Page:           &pb.PageRequest{PageToken: token},
		})
		if err != nil {
			return nil, err
		}
		promos = append(promos, resp.GetPromotions()...)
		token = resp.GetPage().GetNextPageToken()
		if token == "" {
			break
		}
	}
	return annotateFirmware(all, promos), nil
}

// annotateFirmware derives per-build promotion status. The prod ratchet is the
// highest build ever promoted to prod, closed rows included.
func annotateFirmware(builds []*pb.FirmwareArtifact, promos []*pb.Promotion) []*viewdata.FirmwareBuildRow {
	buildByArtifact := make(map[string]int64, len(builds))
	for _, b := range builds {
		buildByArtifact[b.GetArtifact().GetArtifactId()] = b.GetBuildNumber()
	}
	everPromoted := map[int64]bool{}
	currentEnvs := map[int64][]string{}
	ackedBy := map[int64]string{}
	var ratchet int64
	for _, p := range promos {
		n, ok := buildByArtifact[p.GetArtifactId()]
		if !ok {
			continue
		}
		everPromoted[n] = true
		if p.GetValidTo() == 0 {
			currentEnvs[n] = append(currentEnvs[n], p.GetEnvironmentKey())
		}
		if p.GetEnvironmentKey() == firmwareProdEnv {
			if n > ratchet {
				ratchet = n
			}
			if p.GetAntiRollbackAcknowledged() {
				ackedBy[n] = p.GetAntiRollbackAcknowledgedBy()
			}
		}
	}

	rows := make([]*viewdata.FirmwareBuildRow, 0, len(builds))
	for _, b := range builds {
		n := b.GetBuildNumber()
		envs := currentEnvs[n]
		sort.Strings(envs)
		row := &viewdata.FirmwareBuildRow{
			Firmware:     b,
			PromotedEnvs: envs,
			NotPromoted:  !everPromoted[n],
			AckedBy:      ackedBy[n],
		}
		if ratchet > 0 && n < ratchet {
			row.BelowRatchet = true
			row.RatchetBuild = ratchet
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return rows[i].Firmware.GetBuildNumber() > rows[j].Firmware.GetBuildNumber()
	})
	return rows
}
