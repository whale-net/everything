package main

import (
	"context"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/whale-net/everything/libs/go/grpcclient"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// LeafLabClient wraps the leaflab-api gRPC client. Every call made through
// this client must carry the signed-in user's own access token via
// grpcauth.WithUserToken on the request context (NFR2) — see
// libs/go/htmxauth's Authenticator.WithAccessToken, which every protected
// route in main.go's setupRoutes is wrapped in.
type LeafLabClient struct {
	conn *grpcclient.Client
	api  leaflabapipb.LeafLabAPIClient
}

// NewLeafLabClient dials leaflab-api once at startup. extraOpts carries the
// grpcauth.NewUserTokenDialOption(...) dial option that forwards each
// request's user token.
func NewLeafLabClient(ctx context.Context, addr string, extraOpts ...grpc.DialOption) (*LeafLabClient, error) {
	conn, err := grpcclient.NewClient(ctx, addr, extraOpts...)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to leaflab-api: %w", err)
	}

	return &LeafLabClient{
		conn: conn,
		api:  leaflabapipb.NewLeafLabAPIClient(conn.GetConnection()),
	}, nil
}

// Close closes the gRPC connection.
func (c *LeafLabClient) Close() error {
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

// ListBoardsWithState lists every known board with its reporting state
// (FR4/FR5 of #1502's boards-list screen, handlers_boards.go), including
// boards shared view-only with the caller.
func (c *LeafLabClient) ListBoardsWithState(ctx context.Context) (*leaflabapipb.ListBoardsWithStateResponse, error) {
	resp, err := c.api.ListBoardsWithState(ctx, &leaflabapipb.ListBoardsWithStateRequest{IncludeShared: true})
	if err != nil {
		return nil, fmt.Errorf("failed to list boards: %w", err)
	}
	return resp, nil
}

// GetBoardDetail fetches one board's identity plus every sensor recorded
// for it, each with its own reporting state and (when present) most
// recent reading (FR6/FR7 of #1503's board-detail screen,
// handlers_boards.go). The error is returned wrapped with %w so a caller's
// status.FromError(err) still sees the underlying gRPC status (e.g.
// codes.NotFound for an unknown board_id, codes.Unauthenticated for a
// rejected token) -- status.FromError unwraps via errors.As.
func (c *LeafLabClient) GetBoardDetail(ctx context.Context, boardID int64) (*leaflabapipb.GetBoardDetailResponse, error) {
	resp, err := c.api.GetBoardDetail(ctx, &leaflabapipb.GetBoardDetailRequest{BoardId: boardID})
	if err != nil {
		return nil, fmt.Errorf("failed to get board detail for board %d: %w", boardID, err)
	}
	return resp, nil
}

// QueryReadings fetches labelled reading series over [from, to) via
// leaflab-api. The error is returned wrapped with %w so a caller's
// status.FromError(err) still sees the underlying gRPC status (e.g.
// codes.NotFound, codes.InvalidArgument, codes.Unauthenticated).
func (c *LeafLabClient) QueryReadings(ctx context.Context, req *leaflabapipb.QueryReadingsRequest) (*leaflabapipb.QueryReadingsResponse, error) {
	if req == nil {
		req = &leaflabapipb.QueryReadingsRequest{}
	}
	req.IncludeShared = true
	resp, err := c.api.QueryReadings(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to query readings: %w", err)
	}
	return resp, nil
}

// ExportReadings opens a server-streaming ExportReadings RPC on leaflab-api.
// The error is returned wrapped with %w so callers can inspect the underlying
// gRPC status via status.FromError(err).
func (c *LeafLabClient) ExportReadings(ctx context.Context, req *leaflabapipb.ExportReadingsRequest) (leaflabapipb.LeafLabAPI_ExportReadingsClient, error) {
	stream, err := c.api.ExportReadings(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to start readings export: %w", err)
	}
	return stream, nil
}

// RenameBoard renames a board the calling user owns (FR3).
func (c *LeafLabClient) RenameBoard(ctx context.Context, boardID int64, name string) (*leaflabapipb.RenameBoardResponse, error) {
	resp, err := c.api.RenameBoard(ctx, &leaflabapipb.RenameBoardRequest{BoardId: boardID, Name: name})
	if err != nil {
		return nil, fmt.Errorf("failed to rename board %d: %w", boardID, err)
	}
	return resp, nil
}

// GetBoardFirmwareHistory lists the releases for an owned board's hardware.
func (c *LeafLabClient) GetBoardFirmwareHistory(ctx context.Context, boardID int64) (*leaflabapipb.GetBoardFirmwareHistoryResponse, error) {
	resp, err := c.api.GetBoardFirmwareHistory(ctx, &leaflabapipb.GetBoardFirmwareHistoryRequest{BoardId: boardID})
	if err != nil {
		return nil, fmt.Errorf("failed to get firmware history for board %d: %w", boardID, err)
	}
	return resp, nil
}

// GetBoardFirmwareStatus reads an owned board's firmware report, pending
// approval and approvable releases.
func (c *LeafLabClient) GetBoardFirmwareStatus(ctx context.Context, boardID int64) (*leaflabapipb.GetBoardFirmwareStatusResponse, error) {
	resp, err := c.api.GetBoardFirmwareStatus(ctx, &leaflabapipb.GetBoardFirmwareStatusRequest{BoardId: boardID})
	if err != nil {
		return nil, fmt.Errorf("failed to get firmware status for board %d: %w", boardID, err)
	}
	return resp, nil
}

// ReleaseBoard ends the caller's ownership of a board.
func (c *LeafLabClient) ReleaseBoard(ctx context.Context, boardID int64) error {
	if _, err := c.api.ReleaseBoard(ctx, &leaflabapipb.ReleaseBoardRequest{BoardId: boardID}); err != nil {
		return fmt.Errorf("failed to release board %d: %w", boardID, err)
	}
	return nil
}

// ApproveRelease approves a published release for a board the caller owns.
func (c *LeafLabClient) ApproveRelease(ctx context.Context, boardID, releaseID int64) (*leaflabapipb.ApproveReleaseResponse, error) {
	resp, err := c.api.ApproveRelease(ctx, &leaflabapipb.ApproveReleaseRequest{BoardId: boardID, ReleaseId: releaseID})
	if err != nil {
		return nil, fmt.Errorf("failed to approve release %d for board %d: %w", releaseID, boardID, err)
	}
	return resp, nil
}

// CreateEnrolmentCode issues a one-time enrolment code for the caller.
func (c *LeafLabClient) CreateEnrolmentCode(ctx context.Context) (*leaflabapipb.CreateEnrolmentCodeResponse, error) {
	resp, err := c.api.CreateEnrolmentCode(ctx, &leaflabapipb.CreateEnrolmentCodeRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to create enrolment code: %w", err)
	}
	return resp, nil
}

// CreateRepairCode issues a one-time re-pair code for a board the caller owns.
func (c *LeafLabClient) CreateRepairCode(ctx context.Context, boardID int64) (*leaflabapipb.CreateRepairCodeResponse, error) {
	resp, err := c.api.CreateRepairCode(ctx, &leaflabapipb.CreateRepairCodeRequest{BoardId: boardID})
	if err != nil {
		return nil, fmt.Errorf("failed to create re-pair code for board %d: %w", boardID, err)
	}
	return resp, nil
}

// RenameSensor renames a sensor on a board the calling user owns (FR4).
func (c *LeafLabClient) RenameSensor(ctx context.Context, sensorID int64, name string, retireSensorIDs ...int64) (*leaflabapipb.RenameSensorResponse, error) {
	resp, err := c.api.RenameSensor(ctx, &leaflabapipb.RenameSensorRequest{SensorId: sensorID, Name: name, RetireSensorIds: retireSensorIDs})
	if err != nil {
		return nil, fmt.Errorf("failed to rename sensor %d: %w", sensorID, err)
	}
	return resp, nil
}

// ListOwnedBoards lists every currently-owned board and its current owner
// (FR11, admin ownership screen).
func (c *LeafLabClient) ListOwnedBoards(ctx context.Context) (*leaflabapipb.ListOwnedBoardsResponse, error) {
	resp, err := c.api.ListOwnedBoards(ctx, &leaflabapipb.ListOwnedBoardsRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to list owned boards: %w", err)
	}
	return resp, nil
}

// ReassignBoardOwner closes the current ownership record on a board and
// opens a new one for the given user (FR12, admin ownership screen).
func (c *LeafLabClient) ReassignBoardOwner(ctx context.Context, boardID, newOwnerLeafLabUserID int64) (*leaflabapipb.ReassignBoardOwnerResponse, error) {
	resp, err := c.api.ReassignBoardOwner(ctx, &leaflabapipb.ReassignBoardOwnerRequest{
		BoardId:               boardID,
		NewOwnerLeaflabUserId: newOwnerLeafLabUserID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to reassign owner for board %d: %w", boardID, err)
	}
	return resp, nil
}

// ClearBoardOwner closes the current ownership record on a board and opens
// none (FR13, admin ownership screen).
func (c *LeafLabClient) ClearBoardOwner(ctx context.Context, boardID int64) (*leaflabapipb.ClearBoardOwnerResponse, error) {
	resp, err := c.api.ClearBoardOwner(ctx, &leaflabapipb.ClearBoardOwnerRequest{BoardId: boardID})
	if err != nil {
		return nil, fmt.Errorf("failed to clear owner for board %d: %w", boardID, err)
	}
	return resp, nil
}

// ListUsers lists every leaflab user, the source list the admin reassign
// picker selects from (FR11, FR12).
func (c *LeafLabClient) ListUsers(ctx context.Context) (*leaflabapipb.ListUsersResponse, error) {
	resp, err := c.api.ListUsers(ctx, &leaflabapipb.ListUsersRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to list users: %w", err)
	}
	return resp, nil
}

// -- M3: region management (#2317) -------------------------------------------

// GetRegionTree fetches the region tree view (FR6): the whole forest of
// top-level regions (alphabetically ordered) when rootRegionID is 0, or the
// subtree rooted at rootRegionID alone when non-zero (drill-down). Children
// arrive alphabetically ordered; both sensor counts (here only / here or
// below) are the API's CURRENT-placement numbers, rendered verbatim -- the
// UI recomputes neither. The error is returned wrapped with %w so a caller's
// status.FromError(err) still sees the underlying gRPC status (e.g.
// codes.NotFound for an unknown root_region_id, codes.Unauthenticated for a
// rejected token).
// includeShared (M17-05) also returns the locations shared with the caller's
// household: the locations list and a household member's placement pickers use
// it, then offer only the owner's locations shared with the household
// (access_level "view").
func (c *LeafLabClient) GetRegionTree(ctx context.Context, rootRegionID int64, includeShared ...bool) (*leaflabapipb.GetRegionTreeResponse, error) {
	resp, err := c.api.GetRegionTree(ctx, &leaflabapipb.GetRegionTreeRequest{
		RootRegionId:  rootRegionID,
		IncludeShared: len(includeShared) > 0 && includeShared[0],
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get region tree (root %d): %w", rootRegionID, err)
	}
	return resp, nil
}

// CreateRegion creates a region owned by the calling user (FR1), nested
// under parentRegionID when non-zero or top-level when 0. The created
// region's ID comes back for drill-down navigation; failures (empty name,
// unknown parent) come back as gRPC statuses on the wrapped error --
// status.FromError(err) still sees them.
func (c *LeafLabClient) CreateRegion(ctx context.Context, name string, parentRegionID int64) (*leaflabapipb.CreateRegionResponse, error) {
	resp, err := c.api.CreateRegion(ctx, &leaflabapipb.CreateRegionRequest{
		Name:           name,
		ParentRegionId: parentRegionID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create region: %w", err)
	}
	return resp, nil
}

// RenameRegion renames a region the calling user owns (FR2, forward-looking
// only). Authorization is enforced server-side (NFR2); a non-owner's call
// comes back as codes.PermissionDenied on the wrapped error.
func (c *LeafLabClient) RenameRegion(ctx context.Context, regionID int64, name string) (*leaflabapipb.RenameRegionResponse, error) {
	resp, err := c.api.RenameRegion(ctx, &leaflabapipb.RenameRegionRequest{
		RegionId: regionID,
		Name:     name,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to rename region %d: %w", regionID, err)
	}
	return resp, nil
}

// ReparentRegion re-parents a region (FR3), including to top-level when
// parentRegionID is 0. A re-parent into the region itself or one of its
// descendants is rejected server-side as codes.FailedPrecondition (FR5) on
// the wrapped error -- the UI surfaces that message rather than pre-filtering
// picker options, so the API stays the single cycle-enforcement point.
func (c *LeafLabClient) ReparentRegion(ctx context.Context, regionID, parentRegionID int64) (*leaflabapipb.ReparentRegionResponse, error) {
	resp, err := c.api.ReparentRegion(ctx, &leaflabapipb.ReparentRegionRequest{
		RegionId:       regionID,
		ParentRegionId: parentRegionID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to re-parent region %d: %w", regionID, err)
	}
	return resp, nil
}

// RetireSensor retires a sensor on a board the calling user owns.
func (c *LeafLabClient) RetireSensor(ctx context.Context, sensorID int64) error {
	_, err := c.api.RetireSensor(ctx, &leaflabapipb.RetireSensorRequest{SensorId: sensorID})
	return err
}

// PlaceSensor places a sensor in a region (FR7), whether the sensor had a
// prior placement (assign) or not (move): PlaceSensor is the only placement
// write, and the API rejects unassigning outright (region_id is required,
// > 0). The write is an ordinary Postgres write (LB2): it never waits on,
// or is gated by, a device round trip, and is visible to the very next
// GetBoardDetail. Failures (unknown sensor/region, non-owner, region_id <=
// 0) come back as gRPC statuses on the wrapped error -- the direct
// errors.As GRPCStatus() extraction placementWriteErrorMessage uses (see
// handlers_boards.go) still sees the original, unrewritten status.
func (c *LeafLabClient) PlaceSensor(ctx context.Context, sensorID, regionID int64) (*leaflabapipb.PlaceSensorResponse, error) {
	resp, err := c.api.PlaceSensor(ctx, &leaflabapipb.PlaceSensorRequest{
		SensorId: sensorID,
		RegionId: regionID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to place sensor %d: %w", sensorID, err)
	}
	return resp, nil
}

// SetBoardRegion records, changes, or clears the region a board is
// physically located in (FR10). regionID nil clears the recorded region;
// there is no "region_id = 0" sentinel on the wire. Bookkeeping only
// server-side: the write never touches sensor placement or reading
// attribution (FR10) -- this UI's FR11 nudge is likewise display-only.
// The response carries the board's post-write recorded region plus every
// sensor with its current placement (the FR11 nudge input); no-op refusals
// (recording the already-recorded region, clearing an unrecorded board)
// come back as codes.FailedPrecondition on the wrapped error.
func (c *LeafLabClient) SetBoardRegion(ctx context.Context, boardID int64, regionID *int64) (*leaflabapipb.SetBoardRegionResponse, error) {
	req := &leaflabapipb.SetBoardRegionRequest{BoardId: boardID}
	if regionID != nil {
		req.RegionId = regionID
	}
	resp, err := c.api.SetBoardRegion(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to set recorded region for board %d: %w", boardID, err)
	}
	return resp, nil
}

// GetUserSettings fetches the signed-in user's saved settings (time zone).
// The error is returned wrapped with %w so callers can inspect the gRPC status.
func (c *LeafLabClient) GetUserSettings(ctx context.Context) (*leaflabapipb.GetUserSettingsResponse, error) {
	resp, err := c.api.GetUserSettings(ctx, &leaflabapipb.GetUserSettingsRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to get user settings: %w", err)
	}
	return resp, nil
}

// SetUserTimeZone sets or clears the signed-in user's saved IANA time zone.
// Passing an empty string clears the setting (defaulting back to UTC).
// The error is returned wrapped with %w so callers can inspect the gRPC status.
func (c *LeafLabClient) SetUserTimeZone(ctx context.Context, timeZone string) (*leaflabapipb.SetUserTimeZoneResponse, error) {
	resp, err := c.api.SetUserTimeZone(ctx, &leaflabapipb.SetUserTimeZoneRequest{TimeZone: timeZone})
	if err != nil {
		return nil, fmt.Errorf("failed to set user time zone: %w", err)
	}
	return resp, nil
}

// GetSetupAgentSettings fetches the signed-in user's setup-agent change setting.
func (c *LeafLabClient) GetSetupAgentSettings(ctx context.Context) (*leaflabapipb.GetSetupAgentSettingsResponse, error) {
	resp, err := c.api.GetSetupAgentSettings(ctx, &leaflabapipb.GetSetupAgentSettingsRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to get setup-agent settings: %w", err)
	}
	return resp, nil
}

// SetSetupAgentChanges sets whether the setup agent may change the signed-in
// user's configuration.
func (c *LeafLabClient) SetSetupAgentChanges(ctx context.Context, enabled bool) (*leaflabapipb.SetSetupAgentChangesResponse, error) {
	resp, err := c.api.SetSetupAgentChanges(ctx, &leaflabapipb.SetSetupAgentChangesRequest{Enabled: enabled})
	if err != nil {
		return nil, fmt.Errorf("failed to set setup-agent changes: %w", err)
	}
	return resp, nil
}

// GetSetupChangeProposal fetches one stored setup-agent change proposal for
// the signed-in user; another user's or an unknown proposal is NotFound.
func (c *LeafLabClient) GetSetupChangeProposal(ctx context.Context, proposalID int64) (*leaflabapipb.GetSetupChangeProposalResponse, error) {
	resp, err := c.api.GetSetupChangeProposal(ctx, &leaflabapipb.GetSetupChangeProposalRequest{ProposalId: proposalID})
	if err != nil {
		return nil, fmt.Errorf("failed to get setup change proposal %d: %w", proposalID, err)
	}
	return resp, nil
}

// ListSetupChangeProposals lists the signed-in user's setup-agent change proposals.
func (c *LeafLabClient) ListSetupChangeProposals(ctx context.Context) (*leaflabapipb.ListSetupChangeProposalsResponse, error) {
	resp, err := c.api.ListSetupChangeProposals(ctx, &leaflabapipb.ListSetupChangeProposalsRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to list setup change proposals: %w", err)
	}
	return resp, nil
}

// ApproveSetupChange asks LeafLab to apply a stored proposal once.
func (c *LeafLabClient) ApproveSetupChange(ctx context.Context, proposalID int64) (*leaflabapipb.ApproveSetupChangeResponse, error) {
	resp, err := c.api.ApproveSetupChange(ctx, &leaflabapipb.ApproveSetupChangeRequest{ProposalId: proposalID})
	if err != nil {
		return nil, fmt.Errorf("failed to approve setup change proposal %d: %w", proposalID, err)
	}
	return resp, nil
}

// DeclineSetupChange marks a stored proposal declined.
func (c *LeafLabClient) DeclineSetupChange(ctx context.Context, proposalID int64) (*leaflabapipb.DeclineSetupChangeResponse, error) {
	resp, err := c.api.DeclineSetupChange(ctx, &leaflabapipb.DeclineSetupChangeRequest{ProposalId: proposalID})
	if err != nil {
		return nil, fmt.Errorf("failed to decline setup change proposal %d: %w", proposalID, err)
	}
	return resp, nil
}

// ListSensorTypes lists distinct sensor type names visible to the calling user.
func (c *LeafLabClient) ListSensorTypes(ctx context.Context) (*leaflabapipb.ListSensorTypesResponse, error) {
	resp, err := c.api.ListSensorTypes(ctx, &leaflabapipb.ListSensorTypesRequest{IncludeShared: true})
	if err != nil {
		return nil, fmt.Errorf("failed to list sensor types: %w", err)
	}
	return resp, nil
}

// ListSensors lists current sensors visible to the calling user matching the
// optional region, board, or sensor type filter.
func (c *LeafLabClient) ListSensors(ctx context.Context, req *leaflabapipb.ListSensorsRequest) (*leaflabapipb.ListSensorsResponse, error) {
	if req == nil {
		req = &leaflabapipb.ListSensorsRequest{}
	}
	req.IncludeShared = true
	resp, err := c.api.ListSensors(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to list sensors: %w", err)
	}
	return resp, nil
}

// ListChipTypes lists the chips that can be added to a board.
func (c *LeafLabClient) ListChipTypes(ctx context.Context) (*leaflabapipb.ListChipTypesResponse, error) {
	resp, err := c.api.ListChipTypes(ctx, &leaflabapipb.ListChipTypesRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to list chip types: %w", err)
	}
	return resp, nil
}

// AddSensorChip adds one chip's sensors to a board the caller owns.
func (c *LeafLabClient) AddSensorChip(ctx context.Context, req *leaflabapipb.AddSensorChipRequest) (*leaflabapipb.AddSensorChipResponse, error) {
	resp, err := c.api.AddSensorChip(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to add chip to board %d: %w", req.GetBoardId(), err)
	}
	return resp, nil
}

// RewireChip moves a chip, identified by one of its sensors.
func (c *LeafLabClient) RewireChip(ctx context.Context, req *leaflabapipb.RewireChipRequest) (*leaflabapipb.RewireChipResponse, error) {
	resp, err := c.api.RewireChip(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to rewire chip of sensor %d: %w", req.GetSensorId(), err)
	}
	return resp, nil
}

// ListSensorChanges lists a board's submitted sensor changes, newest first.
func (c *LeafLabClient) ListSensorChanges(ctx context.Context, boardID int64) (*leaflabapipb.ListSensorChangesResponse, error) {
	resp, err := c.api.ListSensorChanges(ctx, &leaflabapipb.ListSensorChangesRequest{BoardId: boardID})
	if err != nil {
		return nil, fmt.Errorf("failed to list sensor changes for board %d: %w", boardID, err)
	}
	return resp, nil
}

// GetSensorWiringHistory lists a sensor's wiring periods, newest first.
func (c *LeafLabClient) GetSensorWiringHistory(ctx context.Context, sensorID int64) (*leaflabapipb.GetSensorWiringHistoryResponse, error) {
	resp, err := c.api.GetSensorWiringHistory(ctx, &leaflabapipb.GetSensorWiringHistoryRequest{SensorId: sensorID})
	if err != nil {
		return nil, fmt.Errorf("failed to get wiring history for sensor %d: %w", sensorID, err)
	}
	return resp, nil
}

// GetBoardSensorTimeline lists a board's sensors with their history periods.
func (c *LeafLabClient) GetBoardSensorTimeline(ctx context.Context, boardID int64) (*leaflabapipb.GetBoardSensorTimelineResponse, error) {
	resp, err := c.api.GetBoardSensorTimeline(ctx, &leaflabapipb.GetBoardSensorTimelineRequest{BoardId: boardID})
	if err != nil {
		return nil, fmt.Errorf("failed to get sensor timeline for board %d: %w", boardID, err)
	}
	return resp, nil
}

// GetBrowserFlashRelease returns the newest complete release for the board's
// chip type and flash size, or a refusal reason.
func (c *LeafLabClient) GetBrowserFlashRelease(ctx context.Context, chipType, flashSize string) (*leaflabapipb.GetBrowserFlashReleaseResponse, error) {
	resp, err := c.api.GetBrowserFlashRelease(ctx, &leaflabapipb.GetBrowserFlashReleaseRequest{
		ChipType:  chipType,
		FlashSize: flashSize,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get browser flash release: %w", err)
	}
	return resp, nil
}

// GetBrowserFlashPart fetches one part of a release's USB flash set.
func (c *LeafLabClient) GetBrowserFlashPart(ctx context.Context, releaseID int64, partName string) (*leaflabapipb.GetBrowserFlashPartResponse, error) {
	resp, err := c.api.GetBrowserFlashPart(ctx, &leaflabapipb.GetBrowserFlashPartRequest{
		ReleaseId: releaseID,
		PartName:  partName,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get browser flash part %s of release %d: %w", partName, releaseID, err)
	}
	return resp, nil
}

// CheckBrowserFlashBoard reports whether LeafLab knows a board and who owns it.
func (c *LeafLabClient) CheckBrowserFlashBoard(ctx context.Context, deviceID string) (*leaflabapipb.CheckBrowserFlashBoardResponse, error) {
	resp, err := c.api.CheckBrowserFlashBoard(ctx, &leaflabapipb.CheckBrowserFlashBoardRequest{DeviceId: deviceID})
	if err != nil {
		return nil, fmt.Errorf("failed to check browser flash board %s: %w", deviceID, err)
	}
	return resp, nil
}

// GetBrowserFlashCheckIn reports whether a board has checked in since a time.
func (c *LeafLabClient) GetBrowserFlashCheckIn(ctx context.Context, deviceID string, since *timestamppb.Timestamp) (*leaflabapipb.GetBrowserFlashCheckInResponse, error) {
	resp, err := c.api.GetBrowserFlashCheckIn(ctx, &leaflabapipb.GetBrowserFlashCheckInRequest{
		DeviceId: deviceID,
		Since:    since,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get browser flash check-in for %s: %w", deviceID, err)
	}
	return resp, nil
}

// ShareBoard shares one board the caller owns, view-only, with the user whose
// exact verified sign-in email matches recipientEmail.
func (c *LeafLabClient) ShareBoard(ctx context.Context, boardID int64, recipientEmail string) (*leaflabapipb.ShareBoardResponse, error) {
	resp, err := c.api.ShareBoard(ctx, &leaflabapipb.ShareBoardRequest{
		BoardId:        boardID,
		RecipientEmail: recipientEmail,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to share board %d: %w", boardID, err)
	}
	return resp, nil
}

// EndBoardShare ends one open board share: the owner withdraws it, or the
// recipient removes it.
func (c *LeafLabClient) EndBoardShare(ctx context.Context, shareID int64) (*leaflabapipb.EndBoardShareResponse, error) {
	resp, err := c.api.EndBoardShare(ctx, &leaflabapipb.EndBoardShareRequest{BoardShareId: shareID})
	if err != nil {
		return nil, fmt.Errorf("failed to end board share %d: %w", shareID, err)
	}
	return resp, nil
}

// ListShares lists both directions of the caller's board shares: shared with
// them and shared by them.
func (c *LeafLabClient) ListShares(ctx context.Context) (*leaflabapipb.ListSharesResponse, error) {
	resp, err := c.api.ListShares(ctx, &leaflabapipb.ListSharesRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to list shares: %w", err)
	}
	return resp, nil
}

// ShareBoardWithHousehold shares one board the caller owns with their own
// household (M17-04, web sign-in only).
func (c *LeafLabClient) ShareBoardWithHousehold(ctx context.Context, boardID int64) (*leaflabapipb.ShareWithHouseholdResponse, error) {
	resp, err := c.api.ShareWithHousehold(ctx, &leaflabapipb.ShareWithHouseholdRequest{
		Target: &leaflabapipb.ShareWithHouseholdRequest_BoardId{BoardId: boardID},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to share board %d with household: %w", boardID, err)
	}
	return resp, nil
}

// ShareRegionWithHousehold shares one location the caller owns with their own
// household (M17-04, web sign-in only); members get a view-only view of it.
func (c *LeafLabClient) ShareRegionWithHousehold(ctx context.Context, regionID int64) (*leaflabapipb.ShareWithHouseholdResponse, error) {
	resp, err := c.api.ShareWithHousehold(ctx, &leaflabapipb.ShareWithHouseholdRequest{
		Target: &leaflabapipb.ShareWithHouseholdRequest_RegionId{RegionId: regionID},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to share location %d with household: %w", regionID, err)
	}
	return resp, nil
}

// EndHouseholdShare withdraws one open household share the caller granted
// (M17-04, web sign-in only).
func (c *LeafLabClient) EndHouseholdShare(ctx context.Context, householdShareID int64) (*leaflabapipb.EndHouseholdShareResponse, error) {
	resp, err := c.api.EndHouseholdShare(ctx, &leaflabapipb.EndHouseholdShareRequest{HouseholdShareId: householdShareID})
	if err != nil {
		return nil, fmt.Errorf("failed to withdraw household share %d: %w", householdShareID, err)
	}
	return resp, nil
}

// CreateHousehold creates a household managed by the signed-in user (M17-02
// web sign-in only).
func (c *LeafLabClient) CreateHousehold(ctx context.Context) (*leaflabapipb.CreateHouseholdResponse, error) {
	resp, err := c.api.CreateHousehold(ctx, &leaflabapipb.CreateHouseholdRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to create household: %w", err)
	}
	return resp, nil
}

// InviteToHousehold invites one user to the manager's household by their
// exact verified sign-in email.
func (c *LeafLabClient) InviteToHousehold(ctx context.Context, recipientEmail string) (*leaflabapipb.InviteToHouseholdResponse, error) {
	resp, err := c.api.InviteToHousehold(ctx, &leaflabapipb.InviteToHouseholdRequest{RecipientEmail: recipientEmail})
	if err != nil {
		return nil, fmt.Errorf("failed to invite %q to household: %w", recipientEmail, err)
	}
	return resp, nil
}

// RespondToInvitation accepts or declines the caller's own pending household
// invitation.
func (c *LeafLabClient) RespondToInvitation(ctx context.Context, invitationID int64, accept bool) (*leaflabapipb.RespondToInvitationResponse, error) {
	resp, err := c.api.RespondToInvitation(ctx, &leaflabapipb.RespondToInvitationRequest{
		HouseholdInvitationId: invitationID,
		Accept:                accept,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to respond to household invitation %d: %w", invitationID, err)
	}
	return resp, nil
}

// RemoveMember removes one member from the caller's managed household.
func (c *LeafLabClient) RemoveMember(ctx context.Context, leaflabUserID int64) (*leaflabapipb.RemoveMemberResponse, error) {
	resp, err := c.api.RemoveMember(ctx, &leaflabapipb.RemoveMemberRequest{LeaflabUserId: leaflabUserID})
	if err != nil {
		return nil, fmt.Errorf("failed to remove household member %d: %w", leaflabUserID, err)
	}
	return resp, nil
}

// CancelInvitation cancels one pending invitation to the caller's managed
// household.
func (c *LeafLabClient) CancelInvitation(ctx context.Context, invitationID int64) (*leaflabapipb.CancelInvitationResponse, error) {
	resp, err := c.api.CancelInvitation(ctx, &leaflabapipb.CancelInvitationRequest{HouseholdInvitationId: invitationID})
	if err != nil {
		return nil, fmt.Errorf("failed to cancel household invitation %d: %w", invitationID, err)
	}
	return resp, nil
}

// LeaveHousehold leaves the caller's household; the manager leaving
// dissolves it.
func (c *LeafLabClient) LeaveHousehold(ctx context.Context) (*leaflabapipb.LeaveHouseholdResponse, error) {
	resp, err := c.api.LeaveHousehold(ctx, &leaflabapipb.LeaveHouseholdRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to leave household: %w", err)
	}
	return resp, nil
}

// GetHousehold returns the caller's household, its members and manager, or
// the caller's own pending invitation.
func (c *LeafLabClient) GetHousehold(ctx context.Context) (*leaflabapipb.GetHouseholdResponse, error) {
	resp, err := c.api.GetHousehold(ctx, &leaflabapipb.GetHouseholdRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to get household: %w", err)
	}
	return resp, nil
}

// ListSupportTrail lists the signed-in owner's own support accesses, newest
// first, with what was viewed under each.
func (c *LeafLabClient) ListSupportTrail(ctx context.Context) (*leaflabapipb.ListSupportTrailResponse, error) {
	resp, err := c.api.ListSupportTrail(ctx, &leaflabapipb.ListSupportTrailRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to list support trail: %w", err)
	}
	return resp, nil
}

// GetActiveSupportAccess returns the admin caller's active support access, if
// any.
func (c *LeafLabClient) GetActiveSupportAccess(ctx context.Context) (*leaflabapipb.GetActiveSupportAccessResponse, error) {
	resp, err := c.api.GetActiveSupportAccess(ctx, &leaflabapipb.GetActiveSupportAccessRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to get active support access: %w", err)
	}
	return resp, nil
}

// GetSupportNotice reports whether the signed-in owner has a new support
// access or view since they last opened their trail list.
func (c *LeafLabClient) GetSupportNotice(ctx context.Context) (*leaflabapipb.GetSupportNoticeResponse, error) {
	resp, err := c.api.GetSupportNotice(ctx, &leaflabapipb.GetSupportNoticeRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to get support notice: %w", err)
	}
	return resp, nil
}

// FindSupportUsers offers users by exact name, email, board name or device id.
func (c *LeafLabClient) FindSupportUsers(ctx context.Context, query string) (*leaflabapipb.FindSupportUsersResponse, error) {
	resp, err := c.api.FindSupportUsers(ctx, &leaflabapipb.FindSupportUsersRequest{Query: query})
	if err != nil {
		return nil, fmt.Errorf("failed to find support users: %w", err)
	}
	return resp, nil
}

// MarkSupportTrailOpened records that the signed-in owner opened their trail
// list, clearing the new-visit notice.
func (c *LeafLabClient) MarkSupportTrailOpened(ctx context.Context) (*leaflabapipb.MarkSupportTrailOpenedResponse, error) {
	resp, err := c.api.MarkSupportTrailOpened(ctx, &leaflabapipb.MarkSupportTrailOpenedRequest{})
	if err != nil {
		return nil, fmt.Errorf("failed to mark support trail opened: %w", err)
	}
	return resp, nil
}

// StartSupportAccess starts a 60-minute view-only support access for one user.
func (c *LeafLabClient) StartSupportAccess(ctx context.Context, targetUserID int64, reason string) (*leaflabapipb.StartSupportAccessResponse, error) {
	resp, err := c.api.StartSupportAccess(ctx, &leaflabapipb.StartSupportAccessRequest{
		TargetUserId: targetUserID,
		Reason:       reason,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to start support access: %w", err)
	}
	return resp, nil
}

// EndSupportAccess ends the admin caller's active support access early.
func (c *LeafLabClient) EndSupportAccess(ctx context.Context, accessID int64) (*leaflabapipb.EndSupportAccessResponse, error) {
	resp, err := c.api.EndSupportAccess(ctx, &leaflabapipb.EndSupportAccessRequest{SupportAccessId: accessID})
	if err != nil {
		return nil, fmt.Errorf("failed to end support access %d: %w", accessID, err)
	}
	return resp, nil
}
