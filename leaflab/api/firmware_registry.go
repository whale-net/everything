package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/libs/go/grpcclient"
	arpb "github.com/whale-net/everything/tools/app_registry/protos"
)

// maxFirmwareImageBytes bounds a download; board app partitions are far smaller.
const maxFirmwareImageBytes = 16 << 20

// appRegistryFirmware reads builds from app-registry-api. It dials per fetch, so
// the registry being down never affects startup or other RPCs.
type appRegistryFirmware struct {
	address string
	owner   string // <domain>/<app>
	auth    grpc.DialOption
	http    *http.Client
}

func newAppRegistryFirmware(address, owner string, auth grpc.DialOption) *appRegistryFirmware {
	// A plain transport: an instrumented one would record the presigned URL.
	return &appRegistryFirmware{address: address, owner: owner, auth: auth, http: &http.Client{Timeout: 2 * time.Minute}}
}

// FetchFirmware returns gRPC status errors, none of which carry the download URL.
func (a *appRegistryFirmware) FetchFirmware(ctx context.Context, buildNumber int64) (registryFirmware, error) {
	conn, err := grpcclient.NewClient(ctx, a.address, a.auth)
	if err != nil {
		return registryFirmware{}, status.Errorf(codes.Unavailable, "connect to App Registry: %v", err)
	}
	defer conn.Close() //nolint:errcheck
	client := arpb.NewArtifactRegistryClient(conn.GetConnection())

	got, err := client.GetFirmwareArtifact(ctx, &arpb.GetFirmwareArtifactRequest{
		Key: &arpb.GetFirmwareArtifactRequest_Build{Build: &arpb.FirmwareBuildKey{Owner: a.owner, BuildNumber: buildNumber}},
	})
	if err != nil {
		return registryFirmware{}, registryError("read firmware record", err)
	}
	fw := got.GetFirmware()
	download, err := client.DownloadFirmware(ctx, &arpb.DownloadFirmwareRequest{ArtifactId: fw.GetArtifact().GetArtifactId()})
	if err != nil {
		return registryFirmware{}, registryError("request firmware download", err)
	}
	image, err := a.download(ctx, download.GetUrl())
	if err != nil {
		return registryFirmware{}, status.Errorf(codes.Unavailable, "download firmware build %d: %v", buildNumber, err)
	}
	out := registryFirmware{
		ArtifactID:        fw.GetArtifact().GetArtifactId(),
		BuildNumber:       fw.GetBuildNumber(),
		Channel:           fw.GetChannel(),
		GitCommit:         fw.GetGitCommit(),
		HardwareTarget:    fw.GetHardwareTarget(),
		TrustAnchorMarker: fw.GetTrustAnchorMarker(),
		ImageSHA256:       fw.GetImageSha256(),
		Image:             image,
		Chip:              fw.GetChip(),
		FlashSize:         fw.GetFlashSize(),
	}
	for _, p := range fw.GetFlashParts() {
		partName := p.GetName()
		dl, err := client.DownloadFirmware(ctx, &arpb.DownloadFirmwareRequest{
			ArtifactId: fw.GetArtifact().GetArtifactId(), PartName: &partName,
		})
		if err != nil {
			return registryFirmware{}, registryError("request firmware part download", err)
		}
		data, err := a.download(ctx, dl.GetUrl())
		if err != nil {
			return registryFirmware{}, status.Errorf(codes.Unavailable, "download firmware build %d part %s: %v", buildNumber, partName, err)
		}
		out.Parts = append(out.Parts, registryFirmwarePart{
			Name: p.GetName(), Offset: p.GetOffset(), Size: p.GetSize(), SHA256: p.GetSha256(), Data: data,
		})
	}
	return out, nil
}

// ListFirmwarePromotions returns the environment's promotions, newest first,
// leaving out ones still awaiting approval and failed ones.
func (a *appRegistryFirmware) ListFirmwarePromotions(ctx context.Context, environment string) ([]firmwarePromotion, error) {
	conn, err := grpcclient.NewClient(ctx, a.address, a.auth)
	if err != nil {
		return nil, fmt.Errorf("connect to App Registry: %w", err)
	}
	defer conn.Close() //nolint:errcheck
	client := arpb.NewPromotionRegistryClient(conn.GetConnection())

	var out []firmwarePromotion
	page := &arpb.PageRequest{}
	for {
		resp, err := client.ListPromotions(ctx, &arpb.ListPromotionsRequest{
			EnvironmentKey: environment,
			// Promotion history names an app <domain>-<name>.
			OwnerFullName:  strings.Replace(a.owner, "/", "-", 1),
			IncludeHistory: true,
			Page:           page,
		})
		if err != nil {
			return nil, registryError("list promotions", err)
		}
		for _, p := range resp.GetPromotions() {
			if s := p.GetState(); s == arpb.PromotionState_PROMOTION_STATE_PENDING_APPROVAL || s == arpb.PromotionState_PROMOTION_STATE_FAILED {
				continue
			}
			build, err := parseFirmwareBuild(p.GetVersion())
			if err != nil {
				return nil, err
			}
			row := firmwarePromotion{
				PromotionID: p.GetPromotionId(), ArtifactID: p.GetArtifactId(), BuildNumber: build,
				ValidFrom: time.Unix(p.GetValidFrom(), 0).UTC(),
			}
			if p.GetValidTo() != 0 {
				to := time.Unix(p.GetValidTo(), 0).UTC()
				row.ValidTo = &to
			}
			out = append(out, row)
		}
		token := resp.GetPage().GetNextPageToken()
		if token == "" {
			return out, nil
		}
		page = &arpb.PageRequest{PageToken: token}
	}
}

// registryError keeps NotFound distinct; any other failure is retryable or
// needs an operator, so it keeps the registry's code.
func registryError(what string, err error) error {
	st := status.Convert(err)
	return status.Errorf(st.Code(), "%s from App Registry: %s", what, st.Message())
}

// download never returns net/http's errors, which quote the URL.
func (a *appRegistryFirmware) download(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("registry returned an unusable download location")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Timeout() {
			return nil, errors.New("request timed out")
		}
		return nil, errors.New("request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("object store returned HTTP %d", resp.StatusCode)
	}
	image, err := io.ReadAll(io.LimitReader(resp.Body, maxFirmwareImageBytes+1))
	if err != nil {
		return nil, errors.New("reading the response failed")
	}
	if len(image) > maxFirmwareImageBytes {
		return nil, fmt.Errorf("image exceeds %d bytes", maxFirmwareImageBytes)
	}
	return image, nil
}
