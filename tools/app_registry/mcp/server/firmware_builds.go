package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ListFirmwareBuildsToolName lists one firmware app's recorded builds,
// newest first, as the web UI firmware page does.
const ListFirmwareBuildsToolName = "list_firmware_builds"

type listFirmwareBuildsIn struct {
	Name   string `json:"name" jsonschema:"firmware app name exactly as list_apps returns it for an entry of kind firmware, e.g. leaflab-sensor"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous list_firmware_builds call with the same name; omit for the first page"`
}

// firmwareBuild is one recorded firmware build.
type firmwareBuild struct {
	ArtifactID     string `json:"artifact_id"`
	Version        string `json:"version"`
	BuildNumber    int64  `json:"build_number"`
	CreatedAt      string `json:"created_at,omitempty"`
	GitCommit      string `json:"git_commit,omitempty"`
	HardwareTarget string `json:"hardware_target,omitempty"`
	Channel        string `json:"channel,omitempty"`
	KeySlotID      string `json:"key_slot_id,omitempty"`
	ImageSHA256    string `json:"image_sha256,omitempty"`
	ImageSize      int64  `json:"image_size,omitempty"`
	Promotability  string `json:"promotability,omitempty"`
}

type listFirmwareBuildsOut struct {
	Name   string          `json:"name"`
	Owner  string          `json:"owner"`
	Builds []firmwareBuild `json:"builds"`
	PageInfo
}

func registerListFirmwareBuilds(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        ListFirmwareBuildsToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "List a firmware app's recorded builds, newest first (read-only). Each build's artifact_id feeds promote's artifact_id.",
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

func listFirmwareBuilds(ctx context.Context, reg *RegistryClient, in listFirmwareBuildsIn) (listFirmwareBuildsOut, error) {
	return listFirmwareBuildsOut{}, errors.New("list_firmware_builds: not implemented")
}
