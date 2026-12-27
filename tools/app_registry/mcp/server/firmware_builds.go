package server

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// ListFirmwareBuildsToolName lists one firmware app's recorded builds,
// newest first, as the web UI firmware page does.
const ListFirmwareBuildsToolName = "list_firmware_builds"

// firmwareBuildsMaxPages bounds the registry pages one call reads.
const firmwareBuildsMaxPages = 100

type listFirmwareBuildsIn struct {
	Name   string `json:"name" jsonschema:"firmware app name exactly as list_apps returns it for an entry of kind firmware, e.g. leaflab-sensor"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous list_firmware_builds call with the same name; omit for the first page"`
}

// firmwareBuild is one recorded firmware build.
type firmwareBuild struct {
	ArtifactID     string `json:"artifact_id"`
	Version        string `json:"version"`
	BuildNumber    int64  `json:"build_number"`
	PublishedAt    int64  `json:"published_at,omitempty"`
	GitCommit      string `json:"git_commit,omitempty"`
	HardwareTarget string `json:"hardware_target,omitempty"`
	Channel        string `json:"channel,omitempty"`
	KeySlotID      string `json:"key_slot_id,omitempty"`
	ImageSHA256    string `json:"image_sha256,omitempty"`
	ImageSize      int64  `json:"image_size,omitempty"`
	State          string `json:"state,omitempty"`
}

type listFirmwareBuildsOut struct {
	Name   string          `json:"name"`
	Owner  string          `json:"owner"`
	Builds []firmwareBuild `json:"builds"`
	PageInfo
}

// firmwareBuildsFilters binds a cursor to the firmware app it lists.
type firmwareBuildsFilters struct {
	Name string `json:"name"`
}

func registerListFirmwareBuilds(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        ListFirmwareBuildsToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "List a firmware app's recorded builds, newest first (read-only). name is a kind=firmware name from list_apps. Each build's artifact_id feeds promote's artifact_id; follow next_cursor while more is true.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in listFirmwareBuildsIn) (*mcp.CallToolResult, listFirmwareBuildsOut, error) {
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, listFirmwareBuildsOut{}, err
		}
		out, err := listFirmwareBuilds(callCtx, reg, in)
		if err != nil {
			return nil, listFirmwareBuildsOut{}, err
		}
		return nil, out, nil
	})
}

// listFirmwareBuilds serves one page of the newest-first build list. The
// cursor pins the highest build number seen on the first page, so builds
// recorded mid-walk never shift later pages.
func listFirmwareBuilds(ctx context.Context, reg *RegistryClient, in listFirmwareBuildsIn) (listFirmwareBuildsOut, error) {
	filters := firmwareBuildsFilters{Name: in.Name}
	st, err := DecodeCursor(in.Cursor, ListFirmwareBuildsToolName, filters)
	if err != nil {
		return listFirmwareBuildsOut{}, err
	}
	var ceiling int64 = -1
	if st.PageToken != "" {
		ceiling, err = strconv.ParseInt(st.PageToken, 10, 64)
		if err != nil || ceiling < 0 {
			return listFirmwareBuildsOut{}, fmt.Errorf("%w: cursor does not match this result set", ErrInvalidCursor)
		}
	}

	target, err := resolveFirmwareTarget(ctx, reg, in.Name)
	if err != nil {
		return listFirmwareBuildsOut{}, err
	}
	owner := target.Domain + "/" + target.Name
	all, err := fetchFirmwareBuilds(ctx, reg, owner)
	if err != nil {
		return listFirmwareBuildsOut{}, err
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].GetBuildNumber() > all[j].GetBuildNumber() })
	if ceiling < 0 {
		ceiling = 0
		if len(all) > 0 {
			ceiling = all[0].GetBuildNumber()
		}
	}
	snapshot := all[:0:0]
	for _, b := range all {
		if b.GetBuildNumber() <= ceiling {
			snapshot = append(snapshot, b)
		}
	}
	if st.Offset > len(snapshot) {
		return listFirmwareBuildsOut{}, fmt.Errorf("%w: cursor does not match this result set", ErrInvalidCursor)
	}

	end := min(st.Offset+MCPPageSize, len(snapshot))
	out := listFirmwareBuildsOut{Name: target.OwnerFullName, Owner: owner, Builds: make([]firmwareBuild, 0, end-st.Offset)}
	for _, b := range snapshot[st.Offset:end] {
		out.Builds = append(out.Builds, firmwareBuildOf(b))
	}
	if end < len(snapshot) {
		out.More = true
		out.NextCursor = EncodeCursor(ListFirmwareBuildsToolName, filters,
			CursorState{PageToken: strconv.FormatInt(ceiling, 10), Offset: end})
	}
	return out, nil
}

// resolveFirmwareTarget resolves name as firmware; a name that exists only
// as another kind is rejected as not firmware.
func resolveFirmwareTarget(ctx context.Context, reg *RegistryClient, name string) (ResolvedTarget, error) {
	if name == "" {
		return ResolvedTarget{}, errors.New("name is required (a kind=firmware name from list_apps)")
	}
	t, err := ResolveTarget(ctx, reg, name, "firmware")
	var unknown *UnknownValueError
	if !errors.As(err, &unknown) {
		return t, err
	}
	other, oerr := ResolveTarget(ctx, reg, name, "")
	var amb *AmbiguousKindError
	switch {
	case oerr == nil:
		return ResolvedTarget{}, fmt.Errorf("%q is a %s app, not firmware; valid firmware names: %s",
			name, other.Kind, firmwareNameList(unknown.Valid))
	case errors.As(oerr, &amb):
		return ResolvedTarget{}, fmt.Errorf("%q is a %s, not firmware; valid firmware names: %s",
			name, strings.Join(amb.Kinds, " and "), firmwareNameList(unknown.Valid))
	}
	return ResolvedTarget{}, err
}

func firmwareNameList(names []string) string {
	if len(names) == 0 {
		return "(none)"
	}
	return strings.Join(names, ", ")
}

// fetchFirmwareBuilds reads every recorded build of owner ("<domain>/<app>").
func fetchFirmwareBuilds(ctx context.Context, reg *RegistryClient, owner string) ([]*pb.FirmwareArtifact, error) {
	var all []*pb.FirmwareArtifact
	token := ""
	for range firmwareBuildsMaxPages {
		resp, err := reg.Artifact.ListFirmwareArtifacts(ctx, &pb.ListFirmwareArtifactsRequest{
			Owner: owner, PageSize: MCPPageSize, PageToken: token})
		if err != nil {
			return nil, fmt.Errorf("app-registry-api ListFirmwareArtifacts(%q): %w", owner, err)
		}
		all = append(all, resp.GetFirmware()...)
		next := resp.GetNextPageToken()
		if next == "" {
			return all, nil
		}
		if next == token {
			return nil, fmt.Errorf("app-registry-api ListFirmwareArtifacts(%q): same page token %q twice", owner, next)
		}
		token = next
	}
	return nil, fmt.Errorf("app-registry-api ListFirmwareArtifacts(%q): more than %d pages", owner, firmwareBuildsMaxPages)
}

func firmwareBuildOf(b *pb.FirmwareArtifact) firmwareBuild {
	a := b.GetArtifact()
	out := firmwareBuild{
		ArtifactID:     a.GetArtifactId(),
		Version:        a.GetVersion(),
		BuildNumber:    b.GetBuildNumber(),
		PublishedAt:    a.GetPublishedAt(),
		GitCommit:      b.GetGitCommit(),
		HardwareTarget: b.GetHardwareTarget(),
		Channel:        b.GetChannel(),
		KeySlotID:      b.GetKeySlotId(),
		ImageSHA256:    b.GetImageSha256(),
		ImageSize:      b.GetImageSize(),
	}
	if s := a.GetState(); s != pb.ArtifactState_ARTIFACT_STATE_UNSPECIFIED {
		out.State = strings.ToLower(strings.TrimPrefix(s.String(), "ARTIFACT_STATE_"))
	}
	return out
}
