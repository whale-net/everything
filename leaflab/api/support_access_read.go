package main

import (
	"context"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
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
	"/leaflab.api.v1.LeafLabAPI/ListShares":               true,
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
	SupportAccessStore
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

// resolveSupportRead resolves the honoured x-leaflab-support-access metadata
// on ctx for callerID through the one access rule. ok is false when the
// request carries no honoured support access.
func (s *LeafLabAPIServer) resolveSupportRead(ctx context.Context, callerID int64) (supportReadRequest, bool, error) {
	// TODO(M16-04): resolve through supportAccessForRequest.
	return supportReadRequest{}, false, nil
}

// recordSupportViews records every viewed item for req BEFORE the request
// returns any data. A recording failure fails the request so none of the
// data is returned.
func (s *LeafLabAPIServer) recordSupportViews(ctx context.Context, req supportReadRequest, views ...supportView) error {
	// TODO(M16-04): record each view through RecordView, failing on the first
	// error.
	return nil
}

// supportAccessUnaryInterceptor refuses unary RPCs an honoured support access
// may never serve before the handler runs; every other request passes
// through unchanged.
func supportAccessUnaryInterceptor(api pb.LeafLabAPIServer) grpc.UnaryServerInterceptor {
	_ = api
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		// TODO(M16-04): resolve the honoured support access and refuse
		// supportMethodRefused methods.
		return handler(ctx, req)
	}
}

// supportAccessStreamInterceptor is the streaming analog of
// supportAccessUnaryInterceptor.
func supportAccessStreamInterceptor(api pb.LeafLabAPIServer) grpc.StreamServerInterceptor {
	_ = api
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		// TODO(M16-04): resolve the honoured support access and refuse
		// supportMethodRefused methods.
		return handler(srv, ss)
	}
}
