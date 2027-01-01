package main

// Two-owner web route checks (NFR dc293be4, NFR 28336ebb, NFR 7b8eb3b6).
// twoOwnerUIAPI answers like leaflab-api for two owners: each call sees only
// the caller's own boards, sensors and locations, and an item the caller does
// not own is codes.NotFound. The UI handlers are called directly with the
// caller carried on the request context, standing in for the forwarded token.
// twoOwnerRouteCases maps every webAccessRules pattern to its case, and
// TestTwoOwnerEveryOwnRuleHasCase fails when an "own" rule has none.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

const (
	twoOwnerAlpha = "owner-alpha"
	twoOwnerBravo = "owner-bravo"
	// twoOwnerAdmin is signed in as an admin and owns no boards.
	twoOwnerAdmin = "owner-admin"

	// twoOwnerRepairCodeValue is the code alpha's repair-code request returns.
	twoOwnerRepairCodeValue = "REPAIR-ALPHA-7781"
)

// twoOwnerAlphaSecrets are names and ids that must never reach bravo's responses.
var twoOwnerAlphaSecrets = []string{"Alpha Shed", "Alpha Soil", "Alpha Greenhouse", "leaflab-alpha0001", "Alpha Owner", "alpha@two-owner.test"}

// twoOwnerBravoSecrets are names and ids that must never reach alpha's responses.
var twoOwnerBravoSecrets = []string{"Bravo Porch", "Bravo Air", "Bravo Garden", "leaflab-bravo0002", "Bravo Owner", "bravo@two-owner.test"}

type twoOwnerCallerKey struct{}

type twoOwnerBoard struct {
	device, name, owner string
}

type twoOwnerSensor struct {
	boardID  int64
	name     string
	regionID int64
}

type twoOwnerRegion struct {
	name, owner string
}

type twoOwnerUIAPI struct {
	*fakeLeafLabAPIClient

	boards       map[int64]twoOwnerBoard
	sensors      map[int64]twoOwnerSensor
	regions      map[int64]twoOwnerRegion
	nextRegionID int64
	nextSensorID int64

	// calls records each write the UI forwarded as "<caller> <method>".
	calls []string
}

// newTwoOwnerUIAPI seeds alpha's and bravo's boards, sensors and locations plus
// one unowned board that nobody may see.
func newTwoOwnerUIAPI() *twoOwnerUIAPI {
	return &twoOwnerUIAPI{
		fakeLeafLabAPIClient: &fakeLeafLabAPIClient{},
		boards: map[int64]twoOwnerBoard{
			1: {device: "leaflab-alpha0001", name: "Alpha Shed", owner: twoOwnerAlpha},
			2: {device: "leaflab-bravo0002", name: "Bravo Porch", owner: twoOwnerBravo},
			3: {device: "leaflab-free0003", name: "Spare Unit"},
		},
		sensors: map[int64]twoOwnerSensor{
			11: {boardID: 1, name: "Alpha Soil", regionID: 101},
			21: {boardID: 2, name: "Bravo Air", regionID: 201},
		},
		regions: map[int64]twoOwnerRegion{
			101: {name: "Alpha Greenhouse", owner: twoOwnerAlpha},
			201: {name: "Bravo Garden", owner: twoOwnerBravo},
		},
		nextRegionID: 900,
		nextSensorID: 100,
	}
}

func (f *twoOwnerUIAPI) callerOf(ctx context.Context) string {
	caller, _ := ctx.Value(twoOwnerCallerKey{}).(string)
	return caller
}

func (f *twoOwnerUIAPI) record(ctx context.Context, method string) string {
	caller := f.callerOf(ctx)
	f.calls = append(f.calls, caller+" "+method)
	return caller
}

func (f *twoOwnerUIAPI) ownsBoard(caller string, id int64) bool {
	b, ok := f.boards[id]
	return ok && b.owner != "" && b.owner == caller
}

func (f *twoOwnerUIAPI) ownsSensor(caller string, id int64) bool {
	s, ok := f.sensors[id]
	return ok && f.ownsBoard(caller, s.boardID)
}

func (f *twoOwnerUIAPI) ownsRegion(caller string, id int64) bool {
	r, ok := f.regions[id]
	return ok && r.owner == caller
}

func (f *twoOwnerUIAPI) regionNode(id int64) *leaflabapipb.RegionTreeNode {
	r := f.regions[id]
	return &leaflabapipb.RegionTreeNode{RegionId: id, Name: r.name, OwnerDisplayName: r.owner, FullPath: r.name}
}

// sensorIDNamed returns the id of a sensor on the board with that name, or 0.
func (f *twoOwnerUIAPI) sensorIDNamed(boardID int64, name string) int64 {
	for id, s := range f.sensors {
		if s.boardID == boardID && s.name == name {
			return id
		}
	}
	return 0
}

// twoOwnerUser is the account record the admin screens show for an owner.
func twoOwnerUser(owner string) *leaflabapipb.LeafLabUser {
	switch owner {
	case twoOwnerAlpha:
		return &leaflabapipb.LeafLabUser{LeaflabUserId: 1, DisplayName: "Alpha Owner", PreferredUsername: "alpha", Email: "alpha@two-owner.test"}
	case twoOwnerBravo:
		return &leaflabapipb.LeafLabUser{LeaflabUserId: 2, DisplayName: "Bravo Owner", PreferredUsername: "bravo", Email: "bravo@two-owner.test"}
	}
	return nil
}

// twoOwnerOwnerByUserID maps a leaflab user id back to its owner key, or "".
func twoOwnerOwnerByUserID(id int64) string {
	switch id {
	case 1:
		return twoOwnerAlpha
	case 2:
		return twoOwnerBravo
	}
	return ""
}

func (f *twoOwnerUIAPI) ListBoardsWithState(ctx context.Context, _ *leaflabapipb.ListBoardsWithStateRequest, _ ...grpc.CallOption) (*leaflabapipb.ListBoardsWithStateResponse, error) {
	caller := f.callerOf(ctx)
	resp := &leaflabapipb.ListBoardsWithStateResponse{}
	for id, b := range f.boards {
		if f.ownsBoard(caller, id) {
			resp.Boards = append(resp.Boards, &leaflabapipb.BoardWithState{
				BoardId: id, DeviceId: b.device, BoardName: b.name, OwnedByCaller: true,
			})
		}
	}
	return resp, nil
}

func (f *twoOwnerUIAPI) GetBoardDetail(ctx context.Context, in *leaflabapipb.GetBoardDetailRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardDetailResponse, error) {
	caller := f.callerOf(ctx)
	id := in.GetBoardId()
	if !f.ownsBoard(caller, id) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", id)
	}
	b := f.boards[id]
	resp := &leaflabapipb.GetBoardDetailResponse{BoardId: id, DeviceId: b.device, BoardName: b.name, OwnedByCaller: true}
	for sid, s := range f.sensors {
		if s.boardID == id {
			resp.Sensors = append(resp.Sensors, &leaflabapipb.SensorDetail{SensorId: sid, SensorName: s.name})
		}
	}
	return resp, nil
}

func (f *twoOwnerUIAPI) GetBoardSensorTimeline(ctx context.Context, in *leaflabapipb.GetBoardSensorTimelineRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardSensorTimelineResponse, error) {
	if !f.ownsBoard(f.callerOf(ctx), in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	return &leaflabapipb.GetBoardSensorTimelineResponse{}, nil
}

func (f *twoOwnerUIAPI) GetBoardFirmwareStatus(ctx context.Context, in *leaflabapipb.GetBoardFirmwareStatusRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardFirmwareStatusResponse, error) {
	if !f.ownsBoard(f.callerOf(ctx), in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	return &leaflabapipb.GetBoardFirmwareStatusResponse{}, nil
}

func (f *twoOwnerUIAPI) GetBoardFirmwareHistory(ctx context.Context, in *leaflabapipb.GetBoardFirmwareHistoryRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardFirmwareHistoryResponse, error) {
	if !f.ownsBoard(f.callerOf(ctx), in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	return &leaflabapipb.GetBoardFirmwareHistoryResponse{}, nil
}

func (f *twoOwnerUIAPI) QueryReadings(ctx context.Context, in *leaflabapipb.QueryReadingsRequest, _ ...grpc.CallOption) (*leaflabapipb.QueryReadingsResponse, error) {
	caller := f.callerOf(ctx)
	filter := in.GetFilter()
	for _, id := range filter.GetSensorIds() {
		if !f.ownsSensor(caller, id) {
			return nil, status.Errorf(codes.NotFound, "sensor %d not found", id)
		}
	}
	for _, id := range filter.GetBoardIds() {
		if !f.ownsBoard(caller, id) {
			return nil, status.Errorf(codes.NotFound, "board %d not found", id)
		}
	}
	for _, id := range filter.GetRegionIds() {
		if !f.ownsRegion(caller, id) {
			return nil, status.Errorf(codes.NotFound, "region %d not found", id)
		}
	}
	return &leaflabapipb.QueryReadingsResponse{}, nil
}

func (f *twoOwnerUIAPI) ListSensors(ctx context.Context, _ *leaflabapipb.ListSensorsRequest, _ ...grpc.CallOption) (*leaflabapipb.ListSensorsResponse, error) {
	caller := f.callerOf(ctx)
	resp := &leaflabapipb.ListSensorsResponse{}
	for sid, s := range f.sensors {
		if !f.ownsSensor(caller, sid) {
			continue
		}
		resp.Sensors = append(resp.Sensors, &leaflabapipb.SensorSummary{
			SensorId: sid, SensorName: s.name, BoardId: s.boardID,
			BoardName: f.boards[s.boardID].name, SensorType: "soil",
		})
	}
	return resp, nil
}

func (f *twoOwnerUIAPI) GetRegionTree(ctx context.Context, in *leaflabapipb.GetRegionTreeRequest, _ ...grpc.CallOption) (*leaflabapipb.GetRegionTreeResponse, error) {
	caller := f.callerOf(ctx)
	root := in.GetRootRegionId()
	resp := &leaflabapipb.GetRegionTreeResponse{}
	if root != 0 {
		if !f.ownsRegion(caller, root) {
			return nil, status.Errorf(codes.NotFound, "region %d not found", root)
		}
		resp.Regions = []*leaflabapipb.RegionTreeNode{f.regionNode(root)}
		return resp, nil
	}
	for id := range f.regions {
		if f.ownsRegion(caller, id) {
			resp.Regions = append(resp.Regions, f.regionNode(id))
		}
	}
	return resp, nil
}

func (f *twoOwnerUIAPI) ListChipTypes(context.Context, *leaflabapipb.ListChipTypesRequest, ...grpc.CallOption) (*leaflabapipb.ListChipTypesResponse, error) {
	return &leaflabapipb.ListChipTypesResponse{ChipTypes: []*leaflabapipb.ChipTypeInfo{{
		ChipType:     configpb.ChipType_CHIP_TYPE_SHT3X,
		Name:         "SHT3x",
		Measurements: []*leaflabapipb.ChipMeasurement{{SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE, Name: "Temperature", Unit: "C"}},
	}}}, nil
}

func (f *twoOwnerUIAPI) ListOwnedBoards(ctx context.Context, _ *leaflabapipb.ListOwnedBoardsRequest, _ ...grpc.CallOption) (*leaflabapipb.ListOwnedBoardsResponse, error) {
	if f.callerOf(ctx) != twoOwnerAdmin {
		return nil, status.Error(codes.PermissionDenied, "admin only")
	}
	resp := &leaflabapipb.ListOwnedBoardsResponse{}
	for id, b := range f.boards {
		if b.owner != "" {
			resp.Boards = append(resp.Boards, &leaflabapipb.OwnedBoard{BoardId: id, DeviceId: b.device, BoardName: b.name, Owner: twoOwnerUser(b.owner)})
		}
	}
	return resp, nil
}

func (f *twoOwnerUIAPI) ListUsers(ctx context.Context, _ *leaflabapipb.ListUsersRequest, _ ...grpc.CallOption) (*leaflabapipb.ListUsersResponse, error) {
	if f.callerOf(ctx) != twoOwnerAdmin {
		return nil, status.Error(codes.PermissionDenied, "admin only")
	}
	return &leaflabapipb.ListUsersResponse{Users: []*leaflabapipb.LeafLabUser{twoOwnerUser(twoOwnerAlpha), twoOwnerUser(twoOwnerBravo)}}, nil
}

func (f *twoOwnerUIAPI) ReassignBoardOwner(ctx context.Context, in *leaflabapipb.ReassignBoardOwnerRequest, _ ...grpc.CallOption) (*leaflabapipb.ReassignBoardOwnerResponse, error) {
	caller := f.record(ctx, "ReassignBoardOwner")
	if caller != twoOwnerAdmin {
		return nil, status.Error(codes.PermissionDenied, "admin only")
	}
	b, ok := f.boards[in.GetBoardId()]
	owner := twoOwnerOwnerByUserID(in.GetNewOwnerLeaflabUserId())
	if !ok || owner == "" {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	// Reassigning clears the board name.
	f.boards[in.GetBoardId()] = twoOwnerBoard{device: b.device, owner: owner}
	return &leaflabapipb.ReassignBoardOwnerResponse{}, nil
}

func (f *twoOwnerUIAPI) ClearBoardOwner(ctx context.Context, in *leaflabapipb.ClearBoardOwnerRequest, _ ...grpc.CallOption) (*leaflabapipb.ClearBoardOwnerResponse, error) {
	caller := f.record(ctx, "ClearBoardOwner")
	if caller != twoOwnerAdmin {
		return nil, status.Error(codes.PermissionDenied, "admin only")
	}
	b, ok := f.boards[in.GetBoardId()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	f.boards[in.GetBoardId()] = twoOwnerBoard{device: b.device}
	return &leaflabapipb.ClearBoardOwnerResponse{}, nil
}

func (f *twoOwnerUIAPI) CreateRepairCode(ctx context.Context, in *leaflabapipb.CreateRepairCodeRequest, _ ...grpc.CallOption) (*leaflabapipb.CreateRepairCodeResponse, error) {
	caller := f.record(ctx, "CreateRepairCode")
	if !f.ownsBoard(caller, in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	return &leaflabapipb.CreateRepairCodeResponse{Code: twoOwnerRepairCodeValue}, nil
}

func (f *twoOwnerUIAPI) ApproveRelease(ctx context.Context, in *leaflabapipb.ApproveReleaseRequest, _ ...grpc.CallOption) (*leaflabapipb.ApproveReleaseResponse, error) {
	caller := f.record(ctx, "ApproveRelease")
	if !f.ownsBoard(caller, in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	return &leaflabapipb.ApproveReleaseResponse{}, nil
}

func (f *twoOwnerUIAPI) AddSensorChip(ctx context.Context, in *leaflabapipb.AddSensorChipRequest, _ ...grpc.CallOption) (*leaflabapipb.AddSensorChipResponse, error) {
	caller := f.record(ctx, "AddSensorChip")
	if !f.ownsBoard(caller, in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	for _, s := range in.GetSensors() {
		f.nextSensorID++
		f.sensors[f.nextSensorID] = twoOwnerSensor{boardID: in.GetBoardId(), name: s.GetName(), regionID: 0}
	}
	return &leaflabapipb.AddSensorChipResponse{ChangeId: 1}, nil
}

func (f *twoOwnerUIAPI) RewireChip(ctx context.Context, in *leaflabapipb.RewireChipRequest, _ ...grpc.CallOption) (*leaflabapipb.RewireChipResponse, error) {
	caller := f.record(ctx, "RewireChip")
	if !f.ownsSensor(caller, in.GetSensorId()) {
		return nil, status.Errorf(codes.NotFound, "sensor %d not found", in.GetSensorId())
	}
	return &leaflabapipb.RewireChipResponse{ChangeId: 1}, nil
}

func (f *twoOwnerUIAPI) RetireSensor(ctx context.Context, in *leaflabapipb.RetireSensorRequest, _ ...grpc.CallOption) (*leaflabapipb.RetireSensorResponse, error) {
	caller := f.record(ctx, "RetireSensor")
	if !f.ownsSensor(caller, in.GetSensorId()) {
		return nil, status.Errorf(codes.NotFound, "sensor %d not found", in.GetSensorId())
	}
	delete(f.sensors, in.GetSensorId())
	return &leaflabapipb.RetireSensorResponse{}, nil
}

func (f *twoOwnerUIAPI) RenameBoard(ctx context.Context, in *leaflabapipb.RenameBoardRequest, _ ...grpc.CallOption) (*leaflabapipb.RenameBoardResponse, error) {
	f.record(ctx, "RenameBoard")
	if !f.ownsBoard(f.callerOf(ctx), in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	return &leaflabapipb.RenameBoardResponse{}, nil
}

func (f *twoOwnerUIAPI) ReleaseBoard(ctx context.Context, in *leaflabapipb.ReleaseBoardRequest, _ ...grpc.CallOption) (*leaflabapipb.ReleaseBoardResponse, error) {
	f.record(ctx, "ReleaseBoard")
	if !f.ownsBoard(f.callerOf(ctx), in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	return &leaflabapipb.ReleaseBoardResponse{}, nil
}

func (f *twoOwnerUIAPI) RenameSensor(ctx context.Context, in *leaflabapipb.RenameSensorRequest, _ ...grpc.CallOption) (*leaflabapipb.RenameSensorResponse, error) {
	f.record(ctx, "RenameSensor")
	if !f.ownsSensor(f.callerOf(ctx), in.GetSensorId()) {
		return nil, status.Errorf(codes.NotFound, "sensor %d not found", in.GetSensorId())
	}
	return &leaflabapipb.RenameSensorResponse{}, nil
}

func (f *twoOwnerUIAPI) PlaceSensor(ctx context.Context, in *leaflabapipb.PlaceSensorRequest, _ ...grpc.CallOption) (*leaflabapipb.PlaceSensorResponse, error) {
	caller := f.record(ctx, "PlaceSensor")
	if !f.ownsSensor(caller, in.GetSensorId()) {
		return nil, status.Errorf(codes.NotFound, "sensor %d not found", in.GetSensorId())
	}
	if !f.ownsRegion(caller, in.GetRegionId()) {
		return nil, status.Errorf(codes.NotFound, "region %d not found", in.GetRegionId())
	}
	s := f.sensors[in.GetSensorId()]
	s.regionID = in.GetRegionId()
	f.sensors[in.GetSensorId()] = s
	return &leaflabapipb.PlaceSensorResponse{}, nil
}

func (f *twoOwnerUIAPI) SetBoardRegion(ctx context.Context, in *leaflabapipb.SetBoardRegionRequest, _ ...grpc.CallOption) (*leaflabapipb.SetBoardRegionResponse, error) {
	caller := f.record(ctx, "SetBoardRegion")
	if !f.ownsBoard(caller, in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	if in.RegionId != nil && !f.ownsRegion(caller, *in.RegionId) {
		return nil, status.Errorf(codes.NotFound, "region %d not found", *in.RegionId)
	}
	return &leaflabapipb.SetBoardRegionResponse{}, nil
}

func (f *twoOwnerUIAPI) CreateRegion(ctx context.Context, in *leaflabapipb.CreateRegionRequest, _ ...grpc.CallOption) (*leaflabapipb.CreateRegionResponse, error) {
	caller := f.record(ctx, "CreateRegion")
	if parent := in.GetParentRegionId(); parent != 0 && !f.ownsRegion(caller, parent) {
		return nil, status.Errorf(codes.NotFound, "region %d not found", parent)
	}
	f.nextRegionID++
	f.regions[f.nextRegionID] = twoOwnerRegion{name: in.GetName(), owner: caller}
	return &leaflabapipb.CreateRegionResponse{}, nil
}

func (f *twoOwnerUIAPI) RenameRegion(ctx context.Context, in *leaflabapipb.RenameRegionRequest, _ ...grpc.CallOption) (*leaflabapipb.RenameRegionResponse, error) {
	caller := f.record(ctx, "RenameRegion")
	if !f.ownsRegion(caller, in.GetRegionId()) {
		return nil, status.Errorf(codes.NotFound, "region %d not found", in.GetRegionId())
	}
	return &leaflabapipb.RenameRegionResponse{}, nil
}

func (f *twoOwnerUIAPI) ReparentRegion(ctx context.Context, in *leaflabapipb.ReparentRegionRequest, _ ...grpc.CallOption) (*leaflabapipb.ReparentRegionResponse, error) {
	caller := f.record(ctx, "ReparentRegion")
	if !f.ownsRegion(caller, in.GetRegionId()) {
		return nil, status.Errorf(codes.NotFound, "region %d not found", in.GetRegionId())
	}
	if parent := in.GetParentRegionId(); parent != 0 && !f.ownsRegion(caller, parent) {
		return nil, status.Errorf(codes.NotFound, "region %d not found", parent)
	}
	return &leaflabapipb.ReparentRegionResponse{}, nil
}

func (f *twoOwnerUIAPI) CheckBrowserFlashBoard(ctx context.Context, in *leaflabapipb.CheckBrowserFlashBoardRequest, _ ...grpc.CallOption) (*leaflabapipb.CheckBrowserFlashBoardResponse, error) {
	caller := f.callerOf(ctx)
	resp := &leaflabapipb.CheckBrowserFlashBoardResponse{}
	for id, b := range f.boards {
		if b.device != in.GetDeviceId() {
			continue
		}
		resp.Known = true
		if f.ownsBoard(caller, id) {
			resp.DisplayName = b.name
		}
	}
	return resp, nil
}

func (f *twoOwnerUIAPI) GetBrowserFlashCheckIn(ctx context.Context, in *leaflabapipb.GetBrowserFlashCheckInRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBrowserFlashCheckInResponse, error) {
	caller := f.callerOf(ctx)
	for id, b := range f.boards {
		if b.device == in.GetDeviceId() && f.ownsBoard(caller, id) {
			return &leaflabapipb.GetBrowserFlashCheckInResponse{Reported: true, BuildNumber: 4242}, nil
		}
	}
	return &leaflabapipb.GetBrowserFlashCheckInResponse{}, nil
}

// twoOwnerSetupProposalFixture is alpha's pending setup-agent proposal.
func twoOwnerSetupProposalFixture() *leaflabapipb.SetupChangeProposal {
	return &leaflabapipb.SetupChangeProposal{
		ProposalId: 1,
		Kind:       leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
		BoardId:    1,
		State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
	}
}

func (f *twoOwnerUIAPI) GetSetupChangeProposal(ctx context.Context, in *leaflabapipb.GetSetupChangeProposalRequest, _ ...grpc.CallOption) (*leaflabapipb.GetSetupChangeProposalResponse, error) {
	caller := f.record(ctx, "GetSetupChangeProposal")
	if in.GetProposalId() != 1 || caller != twoOwnerAlpha {
		return nil, status.Errorf(codes.NotFound, "setup change proposal %d not found", in.GetProposalId())
	}
	return &leaflabapipb.GetSetupChangeProposalResponse{Proposal: twoOwnerSetupProposalFixture()}, nil
}

func (f *twoOwnerUIAPI) ApproveSetupChange(ctx context.Context, in *leaflabapipb.ApproveSetupChangeRequest, _ ...grpc.CallOption) (*leaflabapipb.ApproveSetupChangeResponse, error) {
	caller := f.record(ctx, "ApproveSetupChange")
	if in.GetProposalId() != 1 || caller != twoOwnerAlpha {
		return nil, status.Errorf(codes.NotFound, "setup change proposal %d not found", in.GetProposalId())
	}
	return &leaflabapipb.ApproveSetupChangeResponse{Proposal: twoOwnerSetupProposalFixture()}, nil
}

func (f *twoOwnerUIAPI) DeclineSetupChange(ctx context.Context, in *leaflabapipb.DeclineSetupChangeRequest, _ ...grpc.CallOption) (*leaflabapipb.DeclineSetupChangeResponse, error) {
	caller := f.record(ctx, "DeclineSetupChange")
	if in.GetProposalId() != 1 || caller != twoOwnerAlpha {
		return nil, status.Errorf(codes.NotFound, "setup change proposal %d not found", in.GetProposalId())
	}
	return &leaflabapipb.DeclineSetupChangeResponse{Proposal: twoOwnerSetupProposalFixture()}, nil
}

// twoOwnerCall runs one handler as caller. The path values and form are set the
// way the mux would set them for the matching route.
func twoOwnerCall(t *testing.T, api *twoOwnerUIAPI, h func(*App, http.ResponseWriter, *http.Request), caller, method, target string, form url.Values, path map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return twoOwnerDo(t, api, h, caller, method, target, form, path, nil)
}

// twoOwnerCallHX is twoOwnerCall with the HTMX request header the sensor and board fragments branch on.
func twoOwnerCallHX(t *testing.T, api *twoOwnerUIAPI, h func(*App, http.ResponseWriter, *http.Request), caller, method, target string, form url.Values, path map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return twoOwnerDo(t, api, h, caller, method, target, form, path, map[string]string{"HX-Request": "true"})
}

func twoOwnerDo(t *testing.T, api *twoOwnerUIAPI, h func(*App, http.ResponseWriter, *http.Request), caller, method, target string, form url.Values, path map[string]string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for k, v := range path {
		req.SetPathValue(k, v)
	}
	req = req.WithContext(context.WithValue(req.Context(), twoOwnerCallerKey{}, caller))
	rec := httptest.NewRecorder()
	h(&App{api: &LeafLabClient{api: api}}, rec, req)
	return rec
}

// twoOwnerNoLeak fails when any secret appears in the body or redirect target.
func twoOwnerNoLeak(t *testing.T, rec *httptest.ResponseRecorder, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(rec.Body.String(), s) {
			t.Errorf("response body leaks %q: %q", s, rec.Body.String())
		}
		if strings.Contains(rec.Header().Get("Location"), s) {
			t.Errorf("redirect leaks %q: %q", s, rec.Header().Get("Location"))
		}
	}
}

// twoOwnerRefused asserts a write on another owner's item did not succeed: a 404,
// a 403, or a redirect back carrying an error, with no secret in the response.
func twoOwnerRefused(t *testing.T, rec *httptest.ResponseRecorder, secrets ...string) {
	t.Helper()
	loc := rec.Header().Get("Location")
	switch {
	case rec.Code == http.StatusNotFound:
	case rec.Code == http.StatusForbidden:
	case rec.Code >= 300 && rec.Code < 400 && strings.Contains(loc, "error="):
	default:
		t.Fatalf("status = %d, want 404, 403 or a redirect with error=; location %q body %q", rec.Code, loc, rec.Body.String())
	}
	twoOwnerNoLeak(t, rec, secrets...)
}

// twoOwnerAccepted asserts the owner's own write went through: no error redirect and no failure status.
func twoOwnerAccepted(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code >= 400 {
		t.Fatalf("status = %d, want success; body %q", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("owner write redirected with an error: %q", rec.Header().Get("Location"))
	}
}

func twoOwnerForwarded(t *testing.T, api *twoOwnerUIAPI, want string) {
	t.Helper()
	for _, c := range api.calls {
		if c == want {
			return
		}
	}
	t.Errorf("write %q was not forwarded to the API; calls: %v", want, api.calls)
}

// -- Case functions, one per access rule ------------------------------------
//
// Each case is registered in twoOwnerRouteCases under the pattern it checks.

// GET pages: owner-scoped reads.

func twoOwnerBoardsList(t *testing.T) {
	api := newTwoOwnerUIAPI()

	rec := twoOwnerCall(t, api, (*App).handleBoards, twoOwnerBravo, http.MethodGet, "/boards", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "leaflab-bravo0002") {
		t.Errorf("bravo does not see its own board")
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerNoLeak(t, rec, "leaflab-free0003", "Spare Unit")
}

func twoOwnerBoardDetail(t *testing.T) {
	api := newTwoOwnerUIAPI()
	other := twoOwnerCall(t, api, (*App).handleBoardDetail, twoOwnerBravo, http.MethodGet, "/boards/1", nil, map[string]string{"board_id": "1"})
	unknown := twoOwnerCall(t, api, (*App).handleBoardDetail, twoOwnerBravo, http.MethodGet, "/boards/999", nil, map[string]string{"board_id": "999"})

	if other.Code != http.StatusNotFound || unknown.Code != http.StatusNotFound {
		t.Fatalf("statuses other=%d unknown=%d, want both 404", other.Code, unknown.Code)
	}
	if other.Body.String() != unknown.Body.String() {
		t.Errorf("other owner's 404 differs from unknown-id 404:\n other=%q\n unknown=%q", other.Body.String(), unknown.Body.String())
	}
	twoOwnerNoLeak(t, other, twoOwnerAlphaSecrets...)

	rec := twoOwnerCall(t, api, (*App).handleBoardDetail, twoOwnerAlpha, http.MethodGet, "/boards/1", nil, map[string]string{"board_id": "1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "leaflab-alpha0001") {
		t.Errorf("owner page does not show its own board")
	}
}

func twoOwnerBoardDashboard(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleBoardDashboard, twoOwnerBravo, http.MethodGet, "/boards/1/dashboard", nil, map[string]string{"board_id": "1"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
}

func twoOwnerBoardTimeline(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleSensorTimeline, twoOwnerBravo, http.MethodGet, "/boards/1/timeline", nil, map[string]string{"board_id": "1"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
}

func twoOwnerBoardEvents(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleBoardEvents, twoOwnerBravo, http.MethodGet, "/boards/1/events", nil, map[string]string{"board_id": "1"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 and no stream", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); strings.Contains(ct, "event-stream") {
		t.Errorf("other owner got an event stream: %q", ct)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
}

func twoOwnerSensorHistory(t *testing.T) {
	api := newTwoOwnerUIAPI()
	for name, h := range map[string]func(*App, http.ResponseWriter, *http.Request){
		"history":      (*App).handleSensorHistory,
		"history/data": (*App).handleSensorHistoryData,
	} {
		rec := twoOwnerCall(t, api, h, twoOwnerBravo, http.MethodGet, "/sensors/11/"+name+"?preset=1h", nil, map[string]string{"sensor_id": "11"})
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", name, rec.Code)
		}
		twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
	}
}

func twoOwnerRegionsPages(t *testing.T) {
	api := newTwoOwnerUIAPI()

	list := twoOwnerCall(t, api, (*App).handleRegions, twoOwnerBravo, http.MethodGet, "/regions", nil, nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", list.Code)
	}
	if !strings.Contains(list.Body.String(), "Bravo Garden") {
		t.Errorf("bravo does not see its own location")
	}
	twoOwnerNoLeak(t, list, "Alpha Greenhouse")

	detail := twoOwnerCall(t, api, (*App).handleRegionDetail, twoOwnerBravo, http.MethodGet, "/regions/101", nil, map[string]string{"region_id": "101"})
	if detail.Code != http.StatusNotFound {
		t.Fatalf("other owner's region status = %d, want 404", detail.Code)
	}
	twoOwnerNoLeak(t, detail, twoOwnerAlphaSecrets...)
}

func twoOwnerRegionDashboard(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleLocationDashboard, twoOwnerBravo, http.MethodGet, "/regions/101/dashboard", nil, map[string]string{"region_id": "101"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
}

func twoOwnerSensorTypes(t *testing.T) {
	api := newTwoOwnerUIAPI()

	dash := twoOwnerCall(t, api, (*App).handleSensorTypeDashboard, twoOwnerBravo, http.MethodGet, "/dashboards/types/soil", nil, map[string]string{"sensor_type": "soil"})
	if dash.Code != http.StatusOK {
		t.Fatalf("type dashboard status = %d, want 200", dash.Code)
	}
	twoOwnerNoLeak(t, dash, twoOwnerAlphaSecrets...)

	picker := twoOwnerCall(t, api, (*App).handleSensorTypePicker, twoOwnerBravo, http.MethodGet, "/dashboards/types", nil, nil)
	if picker.Code != http.StatusOK {
		t.Fatalf("type picker status = %d, want 200", picker.Code)
	}
	twoOwnerNoLeak(t, picker, twoOwnerAlphaSecrets...)
}

// Browser flash board check: minimal disclosure.

func twoOwnerFlashBoard(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleBrowserFlashBoard, twoOwnerBravo, http.MethodGet, "/flash/board?device_id=leaflab-alpha0001", nil, nil)
	if rec.Code >= 500 {
		t.Fatalf("status = %d, want a non-error page", rec.Code)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
}

func twoOwnerFlashCheckIn(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleBrowserFlashCheckIn, twoOwnerBravo, http.MethodGet, "/flash/checkin?device_id=leaflab-alpha0001", nil, nil)
	if rec.Code >= 500 {
		t.Fatalf("status = %d, want a non-error page", rec.Code)
	}
	twoOwnerNoLeak(t, rec, "4242")
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
}

// POST writes: another owner's id is forwarded, then refused.

func twoOwnerRepairCode(t *testing.T) {
	api := newTwoOwnerUIAPI()

	rec := twoOwnerCall(t, api, (*App).handleCreateRepairCode, twoOwnerBravo, http.MethodPost, "/boards/1/repair-code", nil, map[string]string{"board_id": "1"})
	if strings.Contains(rec.Body.String(), twoOwnerRepairCodeValue) {
		t.Errorf("bravo was issued a repair code for alpha's board: %q", rec.Body.String())
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo CreateRepairCode")

	own := twoOwnerCall(t, api, (*App).handleCreateRepairCode, twoOwnerAlpha, http.MethodPost, "/boards/1/repair-code", nil, map[string]string{"board_id": "1"})
	if !strings.Contains(own.Body.String(), twoOwnerRepairCodeValue) {
		t.Errorf("owner's repair code is not shown: %q", own.Body.String())
	}
}

func twoOwnerRenameBoard(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleRenameBoard, twoOwnerBravo, http.MethodPost, "/boards/1/rename", url.Values{"name": {"Hijacked"}}, map[string]string{"board_id": "1"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo RenameBoard")
}

func twoOwnerReleaseBoard(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleReleaseBoard, twoOwnerBravo, http.MethodPost, "/boards/1/release", url.Values{"confirm": {"1"}}, map[string]string{"board_id": "1"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo ReleaseBoard")

	own := twoOwnerCall(t, api, (*App).handleReleaseBoard, twoOwnerBravo, http.MethodPost, "/boards/2/release", url.Values{"confirm": {"1"}}, map[string]string{"board_id": "2"})
	twoOwnerAccepted(t, own)
}

func twoOwnerApproveRelease(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleApproveRelease, twoOwnerBravo, http.MethodPost, "/boards/1/firmware/approve", url.Values{"release_id": {"7"}}, map[string]string{"board_id": "1"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo ApproveRelease")

	own := twoOwnerCall(t, api, (*App).handleApproveRelease, twoOwnerAlpha, http.MethodPost, "/boards/1/firmware/approve", url.Values{"release_id": {"7"}}, map[string]string{"board_id": "1"})
	twoOwnerAccepted(t, own)
}

func twoOwnerSetBoardRegion(t *testing.T) {
	api := newTwoOwnerUIAPI()

	rec := twoOwnerCall(t, api, (*App).handleSetBoardRegion, twoOwnerBravo, http.MethodPost, "/boards/1/region", url.Values{"region_id": {"201"}}, map[string]string{"board_id": "1"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo SetBoardRegion")

	rec = twoOwnerCall(t, api, (*App).handleSetBoardRegion, twoOwnerBravo, http.MethodPost, "/boards/2/region", url.Values{"region_id": {"101"}}, map[string]string{"board_id": "2"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
}

func twoOwnerAddChip(t *testing.T) {
	api := newTwoOwnerUIAPI()
	chipForm := func(name string) url.Values {
		return url.Values{"chip_type": {"2"}, "i2c_address_2": {"69"}, "name_2_2": {name}}
	}

	// Bravo adds a chip to alpha's board: refused, and no sensor is created.
	rec := twoOwnerCallHX(t, api, (*App).handleAddChip, twoOwnerBravo, http.MethodPost, "/boards/1/chips", chipForm("Hijacked Temp"), map[string]string{"board_id": "1"})
	if rec.Code >= 500 {
		t.Fatalf("status = %d, want the refusal rendered", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "Change sent to the board") {
		t.Errorf("refused add-chip rendered a success message")
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo AddSensorChip")
	if id := api.sensorIDNamed(1, "Hijacked Temp"); id != 0 {
		t.Errorf("refused chip created sensor %d on alpha's board", id)
	}

	own := twoOwnerCallHX(t, api, (*App).handleAddChip, twoOwnerAlpha, http.MethodPost, "/boards/1/chips", chipForm("Alpha Temp"), map[string]string{"board_id": "1"})
	twoOwnerAccepted(t, own)
	if id := api.sensorIDNamed(1, "Alpha Temp"); id == 0 {
		t.Errorf("owner's chip did not create its sensor")
	}
}

func twoOwnerRewireChip(t *testing.T) {
	api := newTwoOwnerUIAPI()

	// Bravo moves alpha's sensor: the board reload finds no board, so 404.
	rec := twoOwnerCallHX(t, api, (*App).handleRewireChip, twoOwnerBravo, http.MethodPost, "/sensors/11/rewire", url.Values{"board_id": {"1"}, "i2c_address": {"70"}}, map[string]string{"sensor_id": "11"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo RewireChip")

	own := twoOwnerCall(t, api, (*App).handleRewireChip, twoOwnerAlpha, http.MethodPost, "/sensors/11/rewire", url.Values{"board_id": {"1"}, "i2c_address": {"70"}}, map[string]string{"sensor_id": "11"})
	twoOwnerAccepted(t, own)
}

func twoOwnerRenameSensor(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCallHX(t, api, (*App).handleRenameSensor, twoOwnerBravo, http.MethodPost, "/sensors/11/rename", url.Values{"name": {"Hijacked"}, "board_id": {"1"}}, map[string]string{"sensor_id": "11"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo RenameSensor")
}

func twoOwnerRetireSensor(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleRetireSensor, twoOwnerBravo, http.MethodPost, "/sensors/11/retire", url.Values{"board_id": {"1"}}, map[string]string{"sensor_id": "11"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo RetireSensor")
	if _, ok := api.sensors[11]; !ok {
		t.Fatalf("refused retire removed alpha's sensor")
	}

	own := twoOwnerCall(t, api, (*App).handleRetireSensor, twoOwnerAlpha, http.MethodPost, "/sensors/11/retire", url.Values{"board_id": {"1"}}, map[string]string{"sensor_id": "11"})
	twoOwnerAccepted(t, own)
}

func twoOwnerPlaceSensor(t *testing.T) {
	api := newTwoOwnerUIAPI()

	// Another owner's sensor, into bravo's own location.
	rec := twoOwnerCallHX(t, api, (*App).handlePlaceSensor, twoOwnerBravo, http.MethodPost, "/sensors/11/place", url.Values{"board_id": {"1"}, "region_id": {"201"}}, map[string]string{"sensor_id": "11"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo PlaceSensor")

	// Bravo's own sensor, into alpha's location.
	// The HTMX fragment re-renders the row with the refusal inline.
	rec = twoOwnerCallHX(t, api, (*App).handlePlaceSensor, twoOwnerBravo, http.MethodPost, "/sensors/21/place", url.Values{"board_id": {"2"}, "region_id": {"101"}}, map[string]string{"sensor_id": "21"})
	if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
		t.Fatalf("status = %d, want the row fragment with the refusal inline", rec.Code)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)

	// Bravo's own sensor, into bravo's own location.
	rec = twoOwnerCallHX(t, api, (*App).handlePlaceSensor, twoOwnerBravo, http.MethodPost, "/sensors/21/place", url.Values{"board_id": {"2"}, "region_id": {"201"}}, map[string]string{"sensor_id": "21"})
	twoOwnerAccepted(t, rec)
}

func twoOwnerCreateRegion(t *testing.T) {
	api := newTwoOwnerUIAPI()

	rec := twoOwnerCall(t, api, (*App).handleCreateRegion, twoOwnerBravo, http.MethodPost, "/regions/create", url.Values{"name": {"Sneaky"}, "parent_region_id": {"101"}}, nil)
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo CreateRegion")

	rec = twoOwnerCall(t, api, (*App).handleCreateRegion, twoOwnerBravo, http.MethodPost, "/regions/create", url.Values{"name": {"Shed"}, "parent_region_id": {"201"}}, nil)
	twoOwnerAccepted(t, rec)
}

func twoOwnerRenameRegion(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleRenameRegion, twoOwnerBravo, http.MethodPost, "/regions/101/rename", url.Values{"name": {"Hijacked"}}, map[string]string{"region_id": "101"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo RenameRegion")
}

func twoOwnerReparentRegion(t *testing.T) {
	api := newTwoOwnerUIAPI()

	rec := twoOwnerCall(t, api, (*App).handleReparentRegion, twoOwnerBravo, http.MethodPost, "/regions/101/reparent", url.Values{"parent_region_id": {"0"}}, map[string]string{"region_id": "101"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo ReparentRegion")

	rec = twoOwnerCall(t, api, (*App).handleReparentRegion, twoOwnerBravo, http.MethodPost, "/regions/201/reparent", url.Values{"parent_region_id": {"101"}}, map[string]string{"region_id": "201"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
}

// Admin ownership screens: admin only; other signed-in users get 403 and no owner data.

func twoOwnerAdminBoards(t *testing.T) {
	api := newTwoOwnerUIAPI()

	rec := twoOwnerCall(t, api, (*App).handleAdminBoards, twoOwnerBravo, http.MethodGet, "/admin/boards", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want 403", rec.Code)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)

	admin := twoOwnerCall(t, api, (*App).handleAdminBoards, twoOwnerAdmin, http.MethodGet, "/admin/boards", nil, nil)
	if admin.Code != http.StatusOK {
		t.Fatalf("admin status = %d, want 200", admin.Code)
	}
	if !strings.Contains(admin.Body.String(), "Alpha Shed") {
		t.Errorf("admin does not see the owned board")
	}
}

func twoOwnerAdminReassign(t *testing.T) {
	api := newTwoOwnerUIAPI()

	rec := twoOwnerCall(t, api, (*App).handleReassignBoardOwner, twoOwnerBravo, http.MethodPost, "/admin/boards/1/reassign", url.Values{"new_owner_leaflab_user_id": {"2"}}, map[string]string{"board_id": "1"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo ReassignBoardOwner")
	if owner := api.boards[1].owner; owner != twoOwnerAlpha {
		t.Errorf("non-admin reassign changed the owner to %q", owner)
	}

	own := twoOwnerCall(t, api, (*App).handleReassignBoardOwner, twoOwnerAdmin, http.MethodPost, "/admin/boards/1/reassign", url.Values{"new_owner_leaflab_user_id": {"2"}}, map[string]string{"board_id": "1"})
	twoOwnerAccepted(t, own)
	if owner := api.boards[1].owner; owner != twoOwnerBravo {
		t.Errorf("admin reassign owner = %q, want bravo", owner)
	}
}

func twoOwnerAdminClear(t *testing.T) {
	api := newTwoOwnerUIAPI()

	rec := twoOwnerCall(t, api, (*App).handleClearBoardOwner, twoOwnerBravo, http.MethodPost, "/admin/boards/1/clear", nil, map[string]string{"board_id": "1"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo ClearBoardOwner")
	if owner := api.boards[1].owner; owner != twoOwnerAlpha {
		t.Errorf("non-admin clear changed the owner to %q", owner)
	}

	own := twoOwnerCall(t, api, (*App).handleClearBoardOwner, twoOwnerAdmin, http.MethodPost, "/admin/boards/1/clear", nil, map[string]string{"board_id": "1"})
	twoOwnerAccepted(t, own)
	if owner := api.boards[1].owner; owner != "" {
		t.Errorf("admin clear left owner %q", owner)
	}
}

func twoOwnerSetupProposal(t *testing.T) {
	api := newTwoOwnerUIAPI()

	for name, caller := range map[string]string{"other user": twoOwnerBravo, "admin": twoOwnerAdmin} {
		get := twoOwnerCall(t, api, (*App).handleSetupProposalPage, caller, http.MethodGet, "/help/setup/changes/1", nil, map[string]string{"id": "1"})
		approve := twoOwnerCall(t, api, (*App).handleApproveSetupProposal, caller, http.MethodPost, "/help/setup/changes/1/approve", nil, map[string]string{"id": "1"})
		decline := twoOwnerCall(t, api, (*App).handleDeclineSetupProposal, caller, http.MethodPost, "/help/setup/changes/1/decline", nil, map[string]string{"id": "1"})
		if get.Code != http.StatusNotFound || approve.Code != http.StatusNotFound || decline.Code != http.StatusNotFound {
			t.Fatalf("%s: statuses get=%d approve=%d decline=%d, want all 404", name, get.Code, approve.Code, decline.Code)
		}
		twoOwnerNoLeak(t, get, twoOwnerAlphaSecrets...)
	}

	unknown := twoOwnerCall(t, api, (*App).handleSetupProposalPage, twoOwnerAlpha, http.MethodGet, "/help/setup/changes/999", nil, map[string]string{"id": "999"})
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("unknown proposal status = %d, want 404", unknown.Code)
	}

	own := twoOwnerCall(t, api, (*App).handleSetupProposalPage, twoOwnerAlpha, http.MethodGet, "/help/setup/changes/1", nil, map[string]string{"id": "1"})
	if own.Code != http.StatusOK {
		t.Fatalf("owner status = %d, want 200; body %s", own.Code, own.Body.String())
	}
}

// twoOwnerRouteCases maps every "own" and admin access rule to its case. A case
// may serve several patterns; TestTwoOwnerEveryOwnRuleHasCase keeps this in step
// with webAccessRules.
var twoOwnerRouteCases = map[string]func(t *testing.T){
	"/boards":                                  twoOwnerBoardsList,
	"/boards/{board_id}":                       twoOwnerBoardDetail,
	"GET /boards/{board_id}/events":            twoOwnerBoardEvents,
	"GET /boards/{board_id}/dashboard":         twoOwnerBoardDashboard,
	"GET /boards/{board_id}/timeline":          twoOwnerBoardTimeline,
	"POST /boards/{board_id}/repair-code":      twoOwnerRepairCode,
	"POST /boards/{board_id}/rename":           twoOwnerRenameBoard,
	"POST /boards/{board_id}/release":          twoOwnerReleaseBoard,
	"POST /boards/{board_id}/firmware/approve": twoOwnerApproveRelease,
	"POST /boards/{board_id}/region":           twoOwnerSetBoardRegion,
	"POST /boards/{board_id}/chips":            twoOwnerAddChip,
	"POST /sensors/{sensor_id}/rewire":         twoOwnerRewireChip,
	"POST /sensors/{sensor_id}/rename":         twoOwnerRenameSensor,
	"POST /sensors/{sensor_id}/retire":         twoOwnerRetireSensor,
	"POST /sensors/{sensor_id}/place":          twoOwnerPlaceSensor,
	"/sensors/{sensor_id}/history":             twoOwnerSensorHistory,
	"/sensors/{sensor_id}/history/data":        twoOwnerSensorHistory,
	"/regions":                                 twoOwnerRegionsPages,
	"/regions/{region_id}":                     twoOwnerRegionsPages,
	"GET /regions/{region_id}/dashboard":       twoOwnerRegionDashboard,
	"POST /regions/create":                     twoOwnerCreateRegion,
	"POST /regions/{region_id}/rename":         twoOwnerRenameRegion,
	"POST /regions/{region_id}/reparent":       twoOwnerReparentRegion,
	"GET /dashboards/types":                    twoOwnerSensorTypes,
	"GET /dashboards/types/{sensor_type}":      twoOwnerSensorTypes,
	"GET /flash/board":                         twoOwnerFlashBoard,
	"GET /flash/checkin":                       twoOwnerFlashCheckIn,
	"GET /help/setup/changes/{id}":             twoOwnerSetupProposal,
	"POST /help/setup/changes/{id}/approve":    twoOwnerSetupProposal,
	"POST /help/setup/changes/{id}/decline":    twoOwnerSetupProposal,
	"/admin/boards":                            twoOwnerAdminBoards,
	"POST /admin/boards/{board_id}/reassign":   twoOwnerAdminReassign,
	"POST /admin/boards/{board_id}/clear":      twoOwnerAdminClear,
}

// TestTwoOwnerEveryOwnRuleHasCase fails when an "own" access rule has no
// two-owner case, or a case names a pattern that has no access rule.
func TestTwoOwnerEveryOwnRuleHasCase(t *testing.T) {
	for pattern, rule := range webAccessRules {
		if rule.Group != "own" {
			continue
		}
		if _, ok := twoOwnerRouteCases[pattern]; !ok {
			t.Errorf("own access rule %q has no two-owner case", pattern)
		}
	}
	for pattern := range twoOwnerRouteCases {
		if _, ok := webAccessRules[pattern]; !ok {
			t.Errorf("two-owner case %q matches no access rule", pattern)
		}
	}
}

// TestTwoOwnerRouteCases runs every registered case as its own subtest.
func TestTwoOwnerRouteCases(t *testing.T) {
	patterns := make([]string, 0, len(twoOwnerRouteCases))
	for p := range twoOwnerRouteCases {
		patterns = append(patterns, p)
	}
	sort.Strings(patterns)
	for _, p := range patterns {
		t.Run(p, twoOwnerRouteCases[p])
	}
}

// TestTwoOwnerHandedOverBoardSensorLifecycle hands alpha's board to bravo, then
// checks that alpha is refused and that bravo can add, rename, rewire, retire
// and re-add a sensor on it.
func TestTwoOwnerHandedOverBoardSensorLifecycle(t *testing.T) {
	api := newTwoOwnerUIAPI()
	b := api.boards[1]
	b.owner = twoOwnerBravo
	api.boards[1] = b

	gone := twoOwnerCall(t, api, (*App).handleBoardDetail, twoOwnerAlpha, http.MethodGet, "/boards/1", nil, map[string]string{"board_id": "1"})
	if gone.Code != http.StatusNotFound {
		t.Fatalf("former owner board status = %d, want 404", gone.Code)
	}

	refused := twoOwnerCallHX(t, api, (*App).handleRenameSensor, twoOwnerAlpha, http.MethodPost, "/sensors/11/rename", url.Values{"name": {"Hijacked"}, "board_id": {"1"}}, map[string]string{"sensor_id": "11"})
	twoOwnerRefused(t, refused, twoOwnerBravoSecrets...)

	added := twoOwnerCallHX(t, api, (*App).handleAddChip, twoOwnerBravo, http.MethodPost, "/boards/1/chips", url.Values{"chip_type": {"2"}, "i2c_address_2": {"69"}, "name_2_2": {"Handover Temp"}}, map[string]string{"board_id": "1"})
	twoOwnerAccepted(t, added)
	newID := api.sensorIDNamed(1, "Handover Temp")
	if newID == 0 {
		t.Fatalf("new owner's chip did not create a sensor")
	}

	renamed := twoOwnerCallHX(t, api, (*App).handleRenameSensor, twoOwnerBravo, http.MethodPost, "/sensors/"+strconv.FormatInt(newID, 10)+"/rename", url.Values{"name": {"Handover Shade"}, "board_id": {"1"}}, map[string]string{"sensor_id": strconv.FormatInt(newID, 10)})
	twoOwnerAccepted(t, renamed)

	rewired := twoOwnerCall(t, api, (*App).handleRewireChip, twoOwnerBravo, http.MethodPost, "/sensors/11/rewire", url.Values{"board_id": {"1"}, "i2c_address": {"70"}}, map[string]string{"sensor_id": "11"})
	twoOwnerAccepted(t, rewired)

	retired := twoOwnerCall(t, api, (*App).handleRetireSensor, twoOwnerBravo, http.MethodPost, "/sensors/11/retire", url.Values{"board_id": {"1"}}, map[string]string{"sensor_id": "11"})
	twoOwnerAccepted(t, retired)
	if _, ok := api.sensors[11]; ok {
		t.Fatalf("retired sensor 11 is still on the board")
	}

	readded := twoOwnerCallHX(t, api, (*App).handleAddChip, twoOwnerBravo, http.MethodPost, "/boards/1/chips", url.Values{"chip_type": {"2"}, "i2c_address_2": {"69"}, "name_2_2": {"Readded Temp"}}, map[string]string{"board_id": "1"})
	twoOwnerAccepted(t, readded)
	if api.sensorIDNamed(1, "Readded Temp") == 0 {
		t.Errorf("re-added sensor is not on the handed-over board")
	}
	twoOwnerForwarded(t, api, "owner-alpha RenameSensor")
}

// Setup help conversations are scoped to the signed-in user: another user and
// an admin cannot list, read or send to someone else's conversation, even when
// they try to name it in the request.
func TestTwoOwnerSetupHelpRouteIsolation(t *testing.T) {
	fake := newSetupHelpFake()
	fake.seedConversation("setup-owner-alpha", "ALPHA QUESTION", "ALPHA PRIVATE ANSWER")
	_, mux := newSetupHelpProtectedTestMux(t, fake)
	alpha := setupHelpSessionCookie(t, "setup-owner-alpha", "alpha")
	bravo := setupHelpSessionCookie(t, "setup-owner-bravo", "bravo")
	admin := setupHelpSessionCookie(t, "setup-owner-admin", "admin")

	alphaPage := setupHelpDo(t, mux, http.MethodGet, "/help/setup", alpha, nil, false)
	if alphaPage.Code != http.StatusOK || !strings.Contains(alphaPage.Body.String(), "ALPHA PRIVATE ANSWER") {
		t.Fatalf("alpha's own page does not show alpha's conversation: status %d body %s", alphaPage.Code, alphaPage.Body.String())
	}

	for name, cookie := range map[string]*http.Cookie{"other user": bravo, "admin": admin} {
		t.Run(name+" cannot list or read", func(t *testing.T) {
			for _, target := range []string{
				"/help/setup?user_id=1&leaf_lab_user_id=1&oidc_sub=setup-owner-alpha",
				"/help/setup/turn?user_id=1&sub=setup-owner-alpha",
			} {
					rec := setupHelpDo(t, mux, http.MethodGet, target, cookie, nil, strings.Contains(target, "/turn"))
					if rec.Code != http.StatusOK {
						t.Fatalf("GET %s status = %d, want 200; body: %s", target, rec.Code, rec.Body.String())
					}
					twoOwnerNoLeak(t, rec, "ALPHA PRIVATE ANSWER", "ALPHA QUESTION")
				}
		})

		t.Run(name+" cannot send to it", func(t *testing.T) {
			rec := setupHelpDo(t, mux, http.MethodPost, "/help/setup/messages?user_id=1&sub=setup-owner-alpha", cookie,
				url.Values{
					"message":             {"MESSAGE FROM " + name},
					"user_id":             {"1"},
					"leaf_lab_user_id":    {"1"},
					"oidc_sub":            {"setup-owner-alpha"},
				}, true)
			if rec.Code != http.StatusOK {
				t.Fatalf("POST status = %d, want 200; body: %s", rec.Code, rec.Body.String())
			}
			twoOwnerNoLeak(t, rec, "ALPHA PRIVATE ANSWER", "ALPHA QUESTION")
		})
	}

	sends := fake.sent()
	if len(sends) != 2 {
		t.Fatalf("Send calls = %+v, want one for bravo and one for admin", sends)
	}
	sentFor := map[string]bool{}
	for _, send := range sends {
		sentFor[send.sub] = true
	}
	if !sentFor["setup-owner-bravo"] || !sentFor["setup-owner-admin"] || len(sentFor) != 2 {
		t.Fatalf("Send calls = %+v, want one for setup-owner-bravo and one for setup-owner-admin", sends)
	}
	for _, send := range sends {
		if strings.Contains(send.text, "ALPHA") {
			t.Errorf("Send used another user's conversation text: %+v", send)
		}
	}

	alphaAgain := setupHelpDo(t, mux, http.MethodGet, "/help/setup", alpha, nil, false)
	if alphaAgain.Code != http.StatusOK || !strings.Contains(alphaAgain.Body.String(), "ALPHA PRIVATE ANSWER") {
		t.Fatalf("alpha's conversation changed after other users' requests: status %d body %s", alphaAgain.Code, alphaAgain.Body.String())
	}
	twoOwnerNoLeak(t, alphaAgain, "MESSAGE FROM other user", "MESSAGE FROM admin")
}
