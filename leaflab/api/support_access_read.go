package main

import (
	"context"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// supportMethodBehaviour is what an honoured support-access request does on
// one LeafLabAPI method: served answers for the target's content, refused
// changes nothing and returns none of it, unaffected answers as if no support
// metadata were present. It mirrors the Support column of apiAccessRules.
type supportMethodBehaviour string

const (
	supportMethodServed     supportMethodBehaviour = "served"
	supportMethodRefused    supportMethodBehaviour = "refused"
	supportMethodUnaffected supportMethodBehaviour = "unaffected"
)

// supportServedMethods are the read RPCs an honoured support access answers
// for the target's current owned content.
var supportServedMethods = map[string]bool{
	"/leaflab.api.v1.LeafLabAPI/ListBoards":              true,
	"/leaflab.api.v1.LeafLabAPI/ListBoardsWithState":     true,
	"/leaflab.api.v1.LeafLabAPI/GetBoardDetail":          true,
	"/leaflab.api.v1.LeafLabAPI/ListSensors":             true,
	"/leaflab.api.v1.LeafLabAPI/ListSensorTypes":         true,
	"/leaflab.api.v1.LeafLabAPI/GetRegionTree":           true,
	"/leaflab.api.v1.LeafLabAPI/GetSensorReadingHistory": true,
	"/leaflab.api.v1.LeafLabAPI/GetDeviceConfig":         true,
	"/leaflab.api.v1.LeafLabAPI/QueryReadings":           true,
	"/leaflab.api.v1.LeafLabAPI/GetSensorWiringHistory":  true,
	"/leaflab.api.v1.LeafLabAPI/ListSensorChanges":       true,
	"/leaflab.api.v1.LeafLabAPI/GetSensorChange":         true,
	"/leaflab.api.v1.LeafLabAPI/GetBoardSensorTimeline":  true,
	"/leaflab.api.v1.LeafLabAPI/GetBoardFirmwareStatus":  true,
	"/leaflab.api.v1.LeafLabAPI/GetBoardFirmwareHistory": true,
}

// supportRefusedMethods are the RPCs an honoured support access never serves:
// every write, export, credential/code, household/share and account/settings
// route.
var supportRefusedMethods = map[string]bool{
	"/leaflab.api.v1.LeafLabAPI/ListOwnedBoards":          true,
	"/leaflab.api.v1.LeafLabAPI/ListUsers":                true,
	"/leaflab.api.v1.LeafLabAPI/GetUserSettings":          true,
	"/leaflab.api.v1.LeafLabAPI/GetSetupAgentSettings":    true,
	"/leaflab.api.v1.LeafLabAPI/GetSetupChangeProposal":   true,
	"/leaflab.api.v1.LeafLabAPI/ListSetupChangeProposals": true,
	"/leaflab.api.v1.LeafLabAPI/ShareBoard":               true,
	"/leaflab.api.v1.LeafLabAPI/EndBoardShare":            true,
	"/leaflab.api.v1.LeafLabAPI/ShareWithHousehold":       true,
	"/leaflab.api.v1.LeafLabAPI/EndHouseholdShare":        true,
	"/leaflab.api.v1.LeafLabAPI/ListShares":               true,
	"/leaflab.api.v1.LeafLabAPI/GetHousehold":             true,
	"/leaflab.api.v1.LeafLabAPI/CreateHousehold":          true,
	"/leaflab.api.v1.LeafLabAPI/InviteToHousehold":        true,
	"/leaflab.api.v1.LeafLabAPI/RespondToInvitation":      true,
	"/leaflab.api.v1.LeafLabAPI/RemoveMember":             true,
	"/leaflab.api.v1.LeafLabAPI/CancelInvitation":         true,
	"/leaflab.api.v1.LeafLabAPI/LeaveHousehold":           true,
	"/leaflab.api.v1.LeafLabAPI/ExportReadings":           true,
	"/leaflab.api.v1.LeafLabAPI/GetEnrolmentCodeStatus":   true,
	"/leaflab.api.v1.LeafLabAPI/PushDeviceConfig":         true,
	"/leaflab.api.v1.LeafLabAPI/AddSensorChip":            true,
	"/leaflab.api.v1.LeafLabAPI/RewireChip":               true,
	"/leaflab.api.v1.LeafLabAPI/RenameSensor":             true,
	"/leaflab.api.v1.LeafLabAPI/RetireSensor":             true,
	"/leaflab.api.v1.LeafLabAPI/RenameBoard":              true,
	"/leaflab.api.v1.LeafLabAPI/PlaceSensor":              true,
	"/leaflab.api.v1.LeafLabAPI/SetBoardRegion":           true,
	"/leaflab.api.v1.LeafLabAPI/CreateRegion":             true,
	"/leaflab.api.v1.LeafLabAPI/RenameRegion":             true,
	"/leaflab.api.v1.LeafLabAPI/ReparentRegion":           true,
	"/leaflab.api.v1.LeafLabAPI/CreateEnrolmentCode":      true,
	"/leaflab.api.v1.LeafLabAPI/CreateRepairCode":         true,
	"/leaflab.api.v1.LeafLabAPI/RequestDevUpload":         true,
	"/leaflab.api.v1.LeafLabAPI/QueueDevOffer":            true,
	"/leaflab.api.v1.LeafLabAPI/ApproveRelease":           true,
	"/leaflab.api.v1.LeafLabAPI/ReleaseBoard":             true,
	"/leaflab.api.v1.LeafLabAPI/ReassignBoardOwner":       true,
	"/leaflab.api.v1.LeafLabAPI/ClearBoardOwner":          true,
	"/leaflab.api.v1.LeafLabAPI/SetUserTimeZone":          true,
	"/leaflab.api.v1.LeafLabAPI/SetSetupAgentChanges":     true,
	"/leaflab.api.v1.LeafLabAPI/ProposeSetupChange":       true,
	"/leaflab.api.v1.LeafLabAPI/ApproveSetupChange":       true,
	"/leaflab.api.v1.LeafLabAPI/DeclineSetupChange":       true,
	"/leaflab.api.v1.LeafLabAPI/ImportFirmwareRelease":    true,
	"/leaflab.api.v1.LeafLabAPI/WithdrawFirmwareRelease":  true,
}

// supportMethodBehaviourFor reports how an honoured support-access request is
// handled for fullMethod. Methods in neither table are unaffected.
func supportMethodBehaviourFor(fullMethod string) supportMethodBehaviour {
	switch {
	case supportServedMethods[fullMethod]:
		return supportMethodServed
	case supportRefusedMethods[fullMethod]:
		return supportMethodRefused
	default:
		return supportMethodUnaffected
	}
}

// supportReadRequest is one honoured support access resolved for a request.
type supportReadRequest struct {
	AccessID     int64
	TargetUserID int64
}

// supportView is one item viewed under a support access, recorded before the
// request returns any of the target's data.
type supportView struct {
	Kind   SupportViewKind
	ItemID int64
	Name   string
}

// supportReadStore is the support-access persistence the resolve-and-record
// helper needs.
type supportReadStore interface {
	RecordView(ctx context.Context, accessID int64, kind SupportViewKind, itemID int64, name string) error
	supportAccessForRequest(ctx context.Context, callerID int64) (accessID, targetID int64, ok bool, err error)
}

var _ supportReadStore = (*Repository)(nil)

func (s *LeafLabAPIServer) supportReadStore() (supportReadStore, error) {
	store, ok := s.repo.(supportReadStore)
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "support access is not available")
	}
	return store, nil
}

// hasSupportMetadata reports whether ctx carries the support-access metadata
// key at all. Callers without it skip every support-access lookup.
func hasSupportMetadata(ctx context.Context) bool {
	md, ok := metadata.FromIncomingContext(ctx)
	return ok && len(md.Get(SupportMetadataKey)) > 0
}

// resolveSupportRead resolves the honoured x-leaflab-support-access metadata
// on ctx for callerID through the one access rule. ok is false when the
// request carries no honoured support access.
func (s *LeafLabAPIServer) resolveSupportRead(ctx context.Context, callerID int64) (supportReadRequest, bool, error) {
	if callerID == 0 || !hasSupportMetadata(ctx) {
		return supportReadRequest{}, false, nil
	}
	store, err := s.supportReadStore()
	if err != nil {
		return supportReadRequest{}, false, err
	}
	accessID, targetID, ok, err := store.supportAccessForRequest(ctx, callerID)
	if err != nil {
		return supportReadRequest{}, false, status.Errorf(codes.Internal, "resolve support access: %v", err)
	}
	if !ok {
		return supportReadRequest{}, false, nil
	}
	return supportReadRequest{AccessID: accessID, TargetUserID: targetID}, true, nil
}

// resolveSupportForRequest resolves the caller and then any honoured support
// access on ctx.
func (s *LeafLabAPIServer) resolveSupportForRequest(ctx context.Context) (supportReadRequest, bool, error) {
	callerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return supportReadRequest{}, false, err
	}
	return s.resolveSupportRead(ctx, callerID)
}

// honouredSupportForCall resolves an honoured support access for a call whose
// caller is already authenticated by the interceptor chain. A non-web caller
// or unlinked identity is ignored so the normal handler/refusal path runs.
func (s *LeafLabAPIServer) honouredSupportForCall(ctx context.Context) (supportReadRequest, bool, error) {
	if !hasSupportMetadata(ctx) {
		return supportReadRequest{}, false, nil
	}
	claims, ok := grpcauth.ClaimsFromContext(ctx)
	if !ok || !IsWebUISignIn(claims) {
		return supportReadRequest{}, false, nil
	}
	if _, isClaim := claimCallerFromContext(ctx); isClaim {
		return supportReadRequest{}, false, nil
	}
	callerID, found, err := s.repo.GetLeafLabUserIDBySub(ctx, claims.Subject)
	if err != nil {
		return supportReadRequest{}, false, status.Errorf(codes.Internal, "resolve caller identity: %v", err)
	}
	if !found {
		return supportReadRequest{}, false, nil
	}
	return s.resolveSupportRead(ctx, callerID)
}

// recordSupportViews records every viewed item for req BEFORE the request
// returns any data. A recording failure fails the request so none of the
// data is returned.
func (s *LeafLabAPIServer) recordSupportViews(ctx context.Context, req supportReadRequest, views ...supportView) error {
	if req.AccessID == 0 || len(views) == 0 {
		return nil
	}
	store, err := s.supportReadStore()
	if err != nil {
		return err
	}
	seen := map[supportView]bool{}
	for _, v := range views {
		if seen[v] {
			continue
		}
		seen[v] = true
		if err := store.RecordView(ctx, req.AccessID, v.Kind, v.ItemID, v.Name); err != nil {
			return status.Errorf(codes.Internal, "record support view: %v", err)
		}
	}
	return nil
}

// supportBoardView builds the recorded view for a board using its current
// name, falling back to its device id or fallbackName.
func (s *LeafLabAPIServer) supportBoardView(ctx context.Context, boardID int64, fallbackName ...string) (supportView, error) {
	name := ""
	if id, err := s.repo.GetBoardIdentity(ctx, boardID); err == nil {
		name = boardNameOrEmpty(id.BoardName)
		if name == "" {
			name = id.DeviceID
		}
	}
	if name == "" && len(fallbackName) > 0 {
		name = fallbackName[0]
	}
	return supportView{Kind: SupportViewBoard, ItemID: boardID, Name: name}, nil
}

// supportSensorView builds the recorded view for a sensor using its current
// name, falling back to fallbackName when the lookup yields none.
func (s *LeafLabAPIServer) supportSensorView(ctx context.Context, sensorID int64, fallbackName string) supportView {
	name := fallbackName
	if sensors, err := s.repo.QuerySensors(ctx, []int64{sensorID}); err == nil && len(sensors) > 0 && sensors[0].Name != "" {
		name = sensors[0].Name
	}
	return supportView{Kind: SupportViewSensor, ItemID: sensorID, Name: name}
}

// refuseSupportCall refuses a call an honoured support access may never make:
// every write, export, credential/code, share/household, account and admin
// route. A call without an honoured support access is left to the handler.
func (s *LeafLabAPIServer) refuseSupportCall(ctx context.Context) error {
	_, honoured, err := s.honouredSupportForCall(ctx)
	if err != nil {
		return err
	}
	if honoured {
		return status.Error(codes.PermissionDenied, "support access is view-only")
	}
	return nil
}

// supportAccessUnaryInterceptor refuses unary RPCs an honoured support access
// may never serve before the handler runs; every other request passes
// through unchanged.
func supportAccessUnaryInterceptor(api pb.LeafLabAPIServer) grpc.UnaryServerInterceptor {
	srv, _ := api.(*LeafLabAPIServer)
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		if srv != nil && supportMethodBehaviourFor(info.FullMethod) == supportMethodRefused {
			if err := srv.refuseSupportCall(ctx); err != nil {
				return nil, err
			}
		}
		return handler(ctx, req)
	}
}

// supportAccessStreamInterceptor is the streaming analog of
// supportAccessUnaryInterceptor.
func supportAccessStreamInterceptor(api pb.LeafLabAPIServer) grpc.StreamServerInterceptor {
	srv, _ := api.(*LeafLabAPIServer)
	return func(srvStream interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if srv != nil && supportMethodBehaviourFor(info.FullMethod) == supportMethodRefused {
			if err := srv.refuseSupportCall(ss.Context()); err != nil {
				return err
			}
		}
		return handler(srvStream, ss)
	}
}
