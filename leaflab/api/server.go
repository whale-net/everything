package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/enrolment"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// maxHistoryRangeDays is the longest range GetSensorReadingHistory will serve
// (FR8); enforcing it server-side is what makes the UI's own cap honest.
const maxHistoryRangeDays = 30

// validDeviceID allows alphanumeric, hyphens, and underscores.
// Excludes MQTT wildcard characters (+, #) and path separators (/, .).
var validDeviceID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func validateDeviceID(id string) error {
	if id == "" {
		return fmt.Errorf("device_id is required")
	}
	if !validDeviceID.MatchString(id) {
		return fmt.Errorf("device_id %q contains invalid characters: only a-z, A-Z, 0-9, - and _ are allowed", id)
	}
	return nil
}

const mqttExchange = "amq.topic"

// reportingThreshold is the fixed recency threshold behind ReportingState
// (FR5): a board is REPORTING if its most recent sensor_reading.recorded_at
// is within this window, STALE if it has readings older than this, and
// NEVER_REPORTED if it has none at all. Shared with the board-detail path
// (per-sensor state); not configurable per board/sensor and not exposed on
// the request or response.
const reportingThreshold = 10 * time.Minute

// adminRole is the one leaflab-local role this milestone uses (FR10). Roles
// are free text in leaflab_user_role; this constant is just this file's
// single point of truth for the string, not a closed enum in the schema.
const adminRole = "admin"

// repositoryStore is the subset of *Repository's methods LeafLabAPIServer
// calls, extracted so tests can substitute an in-memory fake (no Postgres)
// while production code keeps passing the real *Repository straight
// through -- *Repository already satisfies this interface, no adapter
// needed.
type repositoryStore interface {
	GetLeafLabUserIDBySub(ctx context.Context, oidcSub string) (int64, bool, error)
	GetCurrentBoardOwner(ctx context.Context, boardID int64) (int64, bool, error)
	Access(ctx context.Context, userID int64, thing Thing) (AccessAnswer, error)
	HasRole(ctx context.Context, leaflabUserID int64, role string) (bool, error)
	GetBoardIDForDeviceID(ctx context.Context, deviceID string) (int64, bool, error)
	InsertDeviceConfigNextVersion(ctx context.Context, boardID int64, configJSON []byte, resetSensorIDs []int64, changes []configcompose.DesiredChange, retireSensorIDs []int64) (int64, error)
	ListOpenChanges(ctx context.Context, boardID int64) ([]configcompose.DesiredChange, error)
	ListHoldStates(ctx context.Context, boardID int64) (map[int64]configcompose.HoldState, error)
	GetLatestAcceptedConfig(ctx context.Context, deviceID string) (*configpb.DeviceConfig, error)
	ListSensorInventoryForBoard(ctx context.Context, boardID int64) ([]configcompose.InventorySensor, error)
	ListSensorConfigEvidenceForBoard(ctx context.Context, boardID int64) ([]sensorConfigEvidence, error)
	ListBoards(ctx context.Context) ([]BoardRow, error)
	ListBoardsWithState(ctx context.Context) ([]BoardWithReadingRow, error)
	GetBoardIdentity(ctx context.Context, boardID int64) (BoardIdentity, error)
	QueueDevOffer(ctx context.Context, boardID, queuedByUserID int64, in DevOfferInput) (time.Time, error)
	GetLatestFirmwareReport(ctx context.Context, boardID int64) (FirmwareStatusRow, bool, error)
	GetDevOfferCommit(ctx context.Context, boardID, build int64) (string, error)
	GetFirmwareRelease(ctx context.Context, releaseID int64) (FirmwareReleaseRow, bool, error)
	InsertFirmwareApproval(ctx context.Context, boardID, releaseID, approvedByUserID int64) (FirmwareApprovalRow, error)
	GetPendingFirmwareApproval(ctx context.Context, boardID int64) (FirmwareApprovalRow, bool, error)
	ListPublishedFirmwareReleases(ctx context.Context, hardwareTarget string, promotedOnly bool) ([]FirmwareReleaseRow, error)
	IsFirmwareReleasePromoted(ctx context.Context, releaseID int64) (bool, error)
	ListBoardFirmwareHistory(ctx context.Context, boardID int64, hardwareTarget string) ([]BoardReleaseRow, error)
	ListLatestFirmwareReports(ctx context.Context, boardIDs []int64) (map[int64]FirmwareStatusRow, error)
	ListFirmwareApprovalsInEffect(ctx context.Context, boardIDs []int64) ([]FirmwareApprovalRow, error)
	RenameBoard(ctx context.Context, boardID int64, name string) error
	ListSensorDetailsForBoard(ctx context.Context, boardID int64) ([]SensorDetailRow, error)
	SensorExists(ctx context.Context, sensorID int64) (bool, error)
	// ListBoardSensorHistory is the recorded history of each of a board's
	// sensors, by sensor_id.
	ListBoardSensorHistory(ctx context.Context, boardID int64) (map[int64]SensorHistory, error)
	GetSensorReadingHistory(ctx context.Context, sensorID int64, from, to time.Time) (*SensorReadingHistory, error)
	// The following five methods back the admin ownership screen (#1777:
	// FR11-FR14) -- ListOwnedBoards, ReassignBoardOwner, ClearBoardOwner,
	// LeafLabUserExists, and ListUsers.
	ListOwnedBoards(ctx context.Context) ([]OwnedBoardRow, error)
	ReassignBoardOwner(ctx context.Context, boardID, newOwnerUserID int64) error
	ClearBoardOwner(ctx context.Context, boardID int64) error
	ReleaseBoard(ctx context.Context, boardID, ownerUserID int64) error
	LeafLabUserExists(ctx context.Context, leaflabUserID int64) (bool, error)
	ListUsers(ctx context.Context) ([]LeafLabUserRow, error)
	// GetBoardIDForSensor resolves sensor_id -> board_id so RenameSensor
	// (FR4) and PlaceSensor (FR7) can authorize the write via
	// authorizeBoardWrite before touching sensor_name_history or placement.
	GetBoardIDForSensor(ctx context.Context, sensorID int64) (int64, bool, error)
	// ListVisibleBoards, ListVisibleRegions and HiddenSensorIDs back the
	// shared visibility helpers in visibility.go (M12a: owner-only reads).
	ListVisibleBoards(ctx context.Context, userID int64) (map[int64]VisibleBoard, error)
	ListVisibleRegions(ctx context.Context, userID int64) (map[int64]VisibleRegion, error)
	ListVisibleSensors(ctx context.Context, userID int64) (map[int64]VisibleSensor, error)
	HiddenSensorIDs(ctx context.Context, userID int64) (map[int64]bool, error)
	// RenameSensor is RenameSensor's own write path (FR4) -- SCD2
	// close-and-open plus the NFR4 counter reset, one transaction; see
	// repository.go's doc comment.
	RenameSensor(ctx context.Context, sensorID int64, name string, retireSensorIDs []int64) error
	// GetBoardDeviceID returns the device_id of a board.
	GetBoardDeviceID(ctx context.Context, boardID int64) (string, error)
	// PlaceSensor is PlaceSensor's own write path (FR7, NFR4) -- SCD2
	// close-and-open on sensor_region_history plus the sensor.region_id
	// mirror, one transaction; the sole placement writer. See
	// repository.go's doc comment.
	PlaceSensor(ctx context.Context, sensorID, regionID int64) error
	// The following five methods back the M3 region lifecycle RPCs (#2312:
	// FR1-FR3, FR5) -- GetRegionIdentity (existence/ownership reads and the
	// parent-existence check), CreateRegion (region row + initial open
	// region_parent_history row, one transaction), RenameRegion,
	// ReparentRegion (SCD2 close-and-open + mirror update, one
	// transaction), and ReparentCreatesCycle (FR5's ancestor walk).
	GetRegionIdentity(ctx context.Context, regionID int64) (RegionIdentity, error)
	CreateRegion(ctx context.Context, name string, parentRegionID *int64, ownerUserID int64) (int64, error)
	RenameRegion(ctx context.Context, regionID int64, name string) error
	ReparentRegion(ctx context.Context, regionID int64, newParentRegionID *int64) error
	ReparentCreatesCycle(ctx context.Context, regionID, newParentRegionID int64) (bool, error)
	// The following four methods back SetBoardRegion (#2315: FR10 board
	// recorded region, bookkeeping only). GetCurrentBoardRegion is the no-op
	// check; SetBoardRegion is the write path; ListSensorRegionsForBoard is
	// the read-only FR11 nudge snapshot in the response.
	RegionExists(ctx context.Context, regionID int64) (bool, error)
	GetCurrentBoardRegion(ctx context.Context, boardID int64) (*int64, string, error)
	SetBoardRegion(ctx context.Context, boardID int64, regionID *int64) error
	ListSensorRegionsForBoard(ctx context.Context, boardID int64) ([]SensorRegionRow, error)
	// GetRegionTree backs GetRegionTree (#2316: FR6 tree view with
	// drill-down). Read-only; see repository.GetRegionTree.
	GetRegionTree(ctx context.Context, rootRegionID int64) ([]RegionTreeRow, error)
	// CreateEnrolmentCode stores a new code's hash and returns the plaintext
	// (shown once) and its expiry. boardID is set only for kind "repair".
	CreateEnrolmentCode(ctx context.Context, kind string, issuerUserID int64, boardID *int64) (enrolment.Issued, error)
	GetEnrolmentCode(ctx context.Context, codeID, issuerUserID int64) (EnrolmentCodeRow, bool, error)
	readingQueryStore
	userSettingsStore
	setupAgentSettingsStore
	membershipStore
	exportStore
	sensorChangeStore
	boardChangeStore
}

// configPublisher is the one *rmq.Publisher method PushDeviceConfig calls,
// extracted for the same reason as repositoryStore: *rmq.Publisher
// satisfies it as-is (see libs/go/rmq/publisher.go's Publish signature).
type configPublisher interface {
	Publish(ctx context.Context, exchange, routingKey string, body interface{}) error
}

// devUploadPresigner presigns a PUT for a dev image key. main.go supplies the
// S3-backed implementation; nil means dev uploads are unavailable.
type devUploadPresigner interface {
	PresignPut(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// devUploadTTL bounds how long a presigned dev image PUT stays valid.
const devUploadTTL = 15 * time.Minute

type LeafLabAPIServer struct {
	pb.UnimplementedLeafLabAPIServer
	repo               repositoryStore
	publisher          configPublisher
	devUploads         devUploadPresigner
	releases           *firmwareReleaseDeps
	browserFlash       browserFlashStore
	browserFlashImages browserFlashImageReader
	grantClientID      string
	logger             *slog.Logger
	now                func() time.Time
	exportSemOnce      sync.Once
	exportSem          chan struct{}
	setupProposalLocks sync.Map
	boardWriteLocks    sync.Map
}

// WithDevUploads enables RequestDevUpload. Without it the RPC returns
// FailedPrecondition.
func (s *LeafLabAPIServer) WithDevUploads(p devUploadPresigner) *LeafLabAPIServer {
	s.devUploads = p
	return s
}

// WithBrowserFlashImages enables GetBrowserFlashPart. Without it the RPC
// returns FailedPrecondition.
func (s *LeafLabAPIServer) WithBrowserFlashImages(r browserFlashImageReader) *LeafLabAPIServer {
	s.browserFlashImages = r
	return s
}

func NewLeafLabAPIServer(repo repositoryStore, publisher configPublisher, logger *slog.Logger) *LeafLabAPIServer {
	s := &LeafLabAPIServer{
		repo:      repo,
		publisher: publisher,
		logger:    logger,
		now:       time.Now,
	}
	if store, ok := repo.(browserFlashStore); ok {
		s.browserFlash = store
	}
	return s
}

// -- M2 ownership/authorization helpers --------------------------------------

// callerUserID resolves the authenticated caller (via grpcauth.Claims in
// ctx) to a leaflab_user_id. Returns codes.Unauthenticated when no claims
// are present, and codes.PermissionDenied when the claims' subject resolves
// to no leaflab_user row (leaflab-api never creates one -- LB1).
//
// This applies identically in AuthModeNone: grpcauth always injects dev
// claims there (Subject "dev-user"), so a local/Tilt caller is denied here
// exactly like an OIDC caller would be, until dev-user has a leaflab_user
// row -- see leaflab/README.md's local-dev claim step.
func (s *LeafLabAPIServer) callerUserID(ctx context.Context) (int64, error) {
	claims, ok := grpcauth.ClaimsFromContext(ctx)
	if !ok {
		return 0, status.Error(codes.Unauthenticated, "authentication required")
	}

	userID, found, err := s.repo.GetLeafLabUserIDBySub(ctx, claims.Subject)
	if err != nil {
		return 0, status.Errorf(codes.Internal, "resolve caller identity: %v", err)
	}
	if !found {
		return 0, status.Errorf(codes.PermissionDenied,
			"no leaflab_user found for subject %q -- sign in to leaflab-ui at least once (this never happens automatically; see leaflab/README.md's local-dev claim step)",
			claims.Subject)
	}
	return userID, nil
}

// callerUserIDForRead resolves the caller's leaflab_user_id for computing
// owned_by_caller on a read RPC (ListBoardsWithState, GetBoardDetail).
// Unlike callerUserID (used to authorize a write), a caller with no
// leaflab_user row is not an error here: such a caller owns nothing, so the
// visibility helpers return empty sets and every read comes back empty. Returning
// (0, nil) is enough, since leaflab_user_id is
// BIGSERIAL starting at 1 and can never legitimately equal 0.
//
// A claim caller with no leaflab_user row is an explicit error instead, so an
// unlinked identity never looks like an empty account.
func (s *LeafLabAPIServer) callerUserIDForRead(ctx context.Context) (int64, error) {
	claims, ok := grpcauth.ClaimsFromContext(ctx)
	if !ok {
		return 0, status.Error(codes.Unauthenticated, "authentication required")
	}

	userID, found, err := s.repo.GetLeafLabUserIDBySub(ctx, claims.Subject)
	if err != nil {
		return 0, status.Errorf(codes.Internal, "resolve caller identity: %v", err)
	}
	if !found {
		if _, isClaim := claimCallerFromContext(ctx); isClaim {
			return 0, status.Errorf(codes.PermissionDenied,
				"no leaflab_user found for subject %q -- sign in to leaflab-ui at least once to create your LeafLab account",
				claims.Subject)
		}
		return 0, nil
	}
	return userID, nil
}

// ownerToProto converts an *OwnerRow to the wire LeafLabUser message, or nil
// when the board is unowned. Never sets a field derived from oidc_sub (NFR5)
// -- OwnerRow itself carries no such field to begin with.
func ownerToProto(o *OwnerRow) *pb.LeafLabUser {
	if o == nil {
		return nil
	}
	return &pb.LeafLabUser{
		LeaflabUserId:     o.LeafLabUserID,
		DisplayName:       o.DisplayName,
		PreferredUsername: o.PreferredUsername,
		Email:             o.Email,
	}
}

// boardNameOrEmpty renders a *string board name (nil when unnamed) as the
// wire's empty-string convention (api.proto: "board_name is empty when the
// board has no name -- the UI falls back to device_id").
func boardNameOrEmpty(name *string) string {
	if name == nil {
		return ""
	}
	return *name
}

// authorizeBoardWrite returns nil iff the caller may change boardID: its
// current owner, or a current household member the board is shared with
// (M17-07 help-run set). Returns codes.PermissionDenied both for a different
// owner AND for an unowned board (FR6). Consults no role information: FR5 has
// no admin exception here. Owner-only actions go through authorizeBoardOwner.
func (s *LeafLabAPIServer) authorizeBoardWrite(ctx context.Context, boardID int64) (callerUserID int64, err error) {
	callerUserID, err = s.callerUserID(ctx)
	if err != nil {
		return 0, err
	}

	ans, err := s.repo.Access(ctx, callerUserID, Thing{Kind: ThingBoard, ID: boardID})
	if err != nil {
		return 0, status.Errorf(codes.Internal, "check board access: %v", err)
	}
	if ans.MayChange {
		return callerUserID, nil
	}
	// Only the refusal wording distinguishes an unowned board from another owner's.
	_, owned, err := s.repo.GetCurrentBoardOwner(ctx, boardID)
	if err != nil {
		return 0, status.Errorf(codes.Internal, "get board owner: %v", err)
	}
	if !owned {
		return 0, status.Errorf(codes.PermissionDenied, "board %d is unowned -- claim it before writing to it", boardID)
	}
	return 0, status.Error(codes.PermissionDenied, "caller does not own this board")
}

// requireAdmin resolves the caller and returns codes.PermissionDenied unless
// they hold an open 'admin' grant in leaflab_user_role (FR14). This is the
// only thing the admin role grants in this milestone: it gates
// ListOwnedBoards, ReassignBoardOwner, ClearBoardOwner, and ListUsers.
// authorizeBoardWrite deliberately never calls this -- FR5 has no admin
// exception, and admin write access to a board it does not own (beyond
// reassign/clear) is out of scope.
//
// Reads leaflab_user_role exclusively; grpcauth.Claims.Roles (OIDC
// realm_access.roles) is never consulted here -- leaflab owns its own roles
// (see leaflab/PRODUCT.md section Non-goals).
func (s *LeafLabAPIServer) requireAdmin(ctx context.Context) (callerUserID int64, err error) {
	if _, isClaim := claimCallerFromContext(ctx); isClaim {
		return 0, status.Error(codes.PermissionDenied, "the setup agent has no admin access; use LeafLab's pages instead")
	}
	callerUserID, err = s.callerUserID(ctx)
	if err != nil {
		return 0, err
	}

	isAdmin, err := s.repo.HasRole(ctx, callerUserID, adminRole)
	if err != nil {
		return 0, status.Errorf(codes.Internal, "check admin role: %v", err)
	}
	if !isAdmin {
		return 0, status.Error(codes.PermissionDenied, "caller does not hold the admin role")
	}
	return callerUserID, nil
}

// authorizeRegionWrite returns nil iff the caller owns the region. A region
// the caller does not own gets the same NotFound as an unknown region_id, so
// a non-owner learns nothing about it, and admins get no bypass (FR
// 5b4bd98a, 3920b43f). A region with a NULL owner matches no caller and is
// NotFound too. Handlers resolve existence first via GetRegionIdentity.
// Re-parenting never changes ownership, so the verdict is the same for every
// write on a given region.
func (s *LeafLabAPIServer) authorizeRegionWrite(ctx context.Context, region RegionIdentity) error {
	callerUserID, err := s.callerUserID(ctx)
	if err != nil {
		return err
	}

	ans, err := s.repo.Access(ctx, callerUserID, Thing{Kind: ThingRegion, ID: region.RegionID})
	if err != nil {
		return status.Errorf(codes.Internal, "check region access: %v", err)
	}
	if ans.MayChange {
		return nil
	}
	return status.Errorf(codes.NotFound, "region %d not found", region.RegionID)
}

// validateRegionName enforces the one rule region.name's column
// (VARCHAR(255), 001_initial_schema.up.sql) plus the M2 name-validation
// precedent put on region names: non-empty after trimming, and at most 255
// *characters* (Postgres counts VARCHAR length in characters, not bytes --
// hence the rune count, not a byte count). No uniqueness rule across
// regions (matches RenameBoard's decided non-goal; two sibling regions may
// share a name).
func validateRegionName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("name must not be empty")
	}
	if utf8.RuneCountInString(name) > maxRegionNameLen {
		return fmt.Errorf("name must be at most %d characters", maxRegionNameLen)
	}
	return nil
}

func (s *LeafLabAPIServer) PushDeviceConfig(ctx context.Context, req *pb.PushDeviceConfigRequest) (*pb.PushDeviceConfigResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := validateDeviceID(req.DeviceId); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	boardID, ok, err := s.repo.GetBoardIDForDeviceID(ctx, req.DeviceId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "board lookup: %v", err)
	}
	if !ok {
		return nil, status.Errorf(codes.NotFound, "device %q not registered", req.DeviceId)
	}

	if err := s.authorizeSensorChange(ctx, boardID); err != nil {
		return nil, err
	}
	defer s.lockBoardWrite(boardID)()

	// Compose the board's full desired sensor list: what LeafLab already wants
	// of the board, plus what this push changes about it.
	input, err := s.composeInput(ctx, boardID, req.DeviceId)
	if err != nil {
		return nil, err
	}
	sub, err := pushSubmission(input, req)
	if err != nil {
		return nil, err
	}
	consent, err := ValidateSensorChange(input, sub)
	if err != nil {
		return nil, err
	}
	changes := consent.Changes
	composedSensors := configcompose.Compose(consent.Input)

	// Build the proto with a placeholder version; we need configJSON for the
	// atomic insert that returns the real version, so marshal without version first.
	cfgProto := &configpb.DeviceConfig{
		DeviceId: req.DeviceId,
		Sensors:  composedSensors,
	}
	configJSON, err := protojson.Marshal(cfgProto)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "protojson marshal: %v", err)
	}

	// NFR4 "Reset": an explicit push re-arms FR9's auto-convergence for
	// exactly the sensors the caller named, same as a fresh FR4 rename does.
	resetSensorIDs := configcompose.TouchedSensorIDs(input.Inventory, req.Sensors)
	for _, identified := range req.IdentifiedSensors {
		resetSensorIDs = append(resetSensorIDs, identified.GetSensorId())
	}

	// Atomically assign version and record the pending push before publishing.
	// This ensures the DB row always exists before the device can ack.
	version, err := s.repo.InsertDeviceConfigNextVersion(ctx, boardID, configJSON, resetSensorIDs, changes, consent.RetireIDs())
	if err != nil {
		return nil, status.Errorf(codes.Internal, "record config push: %v", err)
	}

	// Record the sensor changes and retirements first and the push itself
	// last, so the board's last change reads as the push that carried them.
	recs, err := s.writeSensorChangeRecords(ctx, boardID, input, consent)
	if err != nil {
		return nil, err
	}
	recs = append(recs, boardConfigPushChange(boardID, version))
	if err := s.recordBoardChanges(ctx, recs...); err != nil {
		return nil, err
	}

	// Re-marshal with the real version for the wire payload.
	cfgProto.Version = uint64(version)
	if err := s.publishDeviceConfig(ctx, cfgProto); err != nil {
		// Row is in DB but publish failed — device never received the push.
		// The row stays accepted=FALSE, which is correct: no ack will arrive.
		return nil, status.Errorf(codes.Internal, "publish config: %v", err)
	}

	s.logger.Info("device config pushed",
		"device_id", req.DeviceId,
		"version", version,
		"sensors", len(composedSensors),
		"override_sensors", len(req.Sensors),
		"identified_sensors", len(req.IdentifiedSensors),
		"retired_sensor_ids", consent.RetireIDs())

	return &pb.PushDeviceConfigResponse{Version: uint64(version)}, nil
}

// publishDeviceConfig sends a versioned config to its board.
func (s *LeafLabAPIServer) publishDeviceConfig(ctx context.Context, cfg *configpb.DeviceConfig) error {
	wire, err := configcompose.EncodeForBoard(cfg)
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	// MQTT '/' → AMQP '.'; device_id should not contain '/' but sanitize to be safe.
	routingKey := fmt.Sprintf("leaflab.%s.config", strings.ReplaceAll(cfg.GetDeviceId(), "/", "."))
	return s.publisher.Publish(ctx, mqttExchange, routingKey, wire)
}

func (s *LeafLabAPIServer) GetDeviceConfig(ctx context.Context, req *pb.GetDeviceConfigRequest) (*pb.GetDeviceConfigResponse, error) {
	if err := validateDeviceID(req.DeviceId); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	// An unknown device and one the caller does not own get the same answer.
	boardID, known, err := s.repo.GetBoardIDForDeviceID(ctx, req.DeviceId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get board for device: %v", err)
	}
	if !known {
		return &pb.GetDeviceConfigResponse{Found: false}, nil
	}
	v, err := s.visibleBoard(ctx, boardID)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return &pb.GetDeviceConfigResponse{Found: false}, nil
		}
		return nil, err
	}
	if !v.OwnerViews() {
		return &pb.GetDeviceConfigResponse{Found: false}, nil
	}
	supportReq, supportActive, err := s.resolveSupportForRequest(ctx)
	if err != nil {
		return nil, err
	}
	if supportActive {
		bv, err := s.supportBoardView(ctx, boardID, req.DeviceId)
		if err != nil {
			return nil, err
		}
		if err := s.recordSupportViews(ctx, supportReq, bv); err != nil {
			return nil, err
		}
	}

	cfg, err := s.repo.GetLatestAcceptedConfig(ctx, req.DeviceId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get config: %v", err)
	}
	if cfg == nil {
		s.logger.Info("device config requested — none accepted yet", "device_id", req.DeviceId)
		return &pb.GetDeviceConfigResponse{Found: false}, nil
	}
	readerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	evidence, err := s.repo.ListSensorConfigEvidenceForBoard(ctx, boardID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list sensor config evidence: %v", err)
	}
	owned, err := s.repo.ListVisibleRegions(ctx, readerID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list visible regions: %v", err)
	}
	hidden, err := s.repo.HiddenSensorIDs(ctx, readerID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list hidden sensors: %v", err)
	}
	cfg = filterDeviceConfigForCaller(cfg, evidence, hidden, owned)
	if supportActive {
		views := make([]supportView, 0, len(cfg.GetSensors()))
		for _, sc := range cfg.GetSensors() {
			for _, ev := range evidence {
				if hidden[ev.SensorID] || ev.CurrentName != sc.GetName() {
					continue
				}
				views = append(views, supportView{Kind: SupportViewSensor, ItemID: ev.SensorID, Name: sc.GetName()})
				break
			}
		}
		if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
			return nil, err
		}
	}

	s.logger.Info("device config requested", "device_id", req.DeviceId, "version", cfg.Version)
	return &pb.GetDeviceConfigResponse{Config: cfg, Found: true}, nil
}

func (s *LeafLabAPIServer) ListBoards(ctx context.Context, req *pb.ListBoardsRequest) (*pb.ListBoardsResponse, error) {
	callerUserID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	supportReq, supportActive, err := s.resolveSupportRead(ctx, callerUserID)
	if err != nil {
		return nil, err
	}
	visible, err := s.repo.ListVisibleBoards(ctx, callerUserID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list visible boards: %v", err)
	}
	ids := make([]int64, 0, len(visible))
	for id := range visible {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	includeShared := req.GetIncludeShared()
	boards := make([]*pb.BoardInfo, 0, len(ids))
	sharedLeftOut := false
	for _, id := range ids {
		v := visible[id]
		if v.Shared && !includeShared {
			sharedLeftOut = true
			continue
		}
		boards = append(boards, &pb.BoardInfo{
			DeviceId:         v.DeviceID,
			BoardId:          v.BoardID,
			OwnerDisplayName: v.OwnerDisplayName,
			AccessLevel:      boardAccessLevelString(v),
		})
	}
	if supportActive {
		views := make([]supportView, 0, len(boards))
		for _, b := range boards {
			bv, err := s.supportBoardView(ctx, b.BoardId, b.DeviceId)
			if err != nil {
				return nil, err
			}
			views = append(views, bv)
		}
		if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
			return nil, err
		}
	}
	s.logger.Info("boards listed", "count", len(boards))
	return &pb.ListBoardsResponse{Boards: boards, SharedLeftOut: sharedLeftOut}, nil
}

// historyWindowTime returns t, or nil when t falls before the caller's history
// window on the board. A nil t stays nil.
func historyWindowTime(v VisibleBoard, t *time.Time) *time.Time {
	if t == nil || !v.Sees(*t) {
		return nil
	}
	return t
}

// boardOnline reports whether the board is connected or recently heard from.
func boardOnline(lastHeard *time.Time, now time.Time) bool {
	return lastHeard != nil && now.Sub(*lastHeard) <= reportingThreshold
}

// ListBoardsWithState returns the caller's own boards with a reporting state
// derived from sensor_reading recency (FR5), plus board_name, owned_by_caller
// and owner. Boards the caller does not own are omitted for every caller,
// admins included. A reading or last-heard time before the caller's history
// window does not count, and a recorded region the caller does not own is blank.
func (s *LeafLabAPIServer) ListBoardsWithState(ctx context.Context, req *pb.ListBoardsWithStateRequest) (*pb.ListBoardsWithStateResponse, error) {
	callerUserID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	supportReq, supportActive, err := s.resolveSupportRead(ctx, callerUserID)
	if err != nil {
		return nil, err
	}

	visible, err := s.repo.ListVisibleBoards(ctx, callerUserID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list visible boards: %v", err)
	}
	regions, err := s.repo.ListVisibleRegions(ctx, callerUserID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list visible regions: %v", err)
	}
	rows, err := s.repo.ListBoardsWithState(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list boards with state: %v", err)
	}
	hidden, err := s.repo.HiddenSensorIDs(ctx, callerUserID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list hidden sensors: %v", err)
	}

	includeShared := req.GetIncludeShared()
	now := time.Now()
	boards := make([]*pb.BoardWithState, 0, len(visible))
	sharedLeftOut := false
	for _, r := range rows {
		v, ok := visible[r.BoardID]
		if !ok {
			continue
		}
		if v.Shared && !includeShared {
			sharedLeftOut = true
			continue
		}
		lastReadingAt := historyWindowTime(v, r.LastReadingAt)
		lastHeardAt := historyWindowTime(v, r.LastHeardAt)
		ownerDisplayName := v.OwnerDisplayName
		if ownerDisplayName == "" && !v.Shared && r.Owner != nil {
			ownerDisplayName = r.Owner.DisplayName
		}
		var owner *pb.LeafLabUser
		if !v.Shared && !v.Support {
			owner = ownerToProto(r.Owner)
		}
		bw := &pb.BoardWithState{
			BoardId:          r.BoardID,
			DeviceId:         r.DeviceID,
			ReportingState:   reportingState(lastReadingAt, now),
			BoardName:        boardNameOrEmpty(r.BoardName),
			Owner:            owner,
			OwnedByCaller:    r.Owner != nil && r.Owner.LeafLabUserID == callerUserID,
			Online:           boardOnline(lastHeardAt, now),
			OwnerDisplayName: ownerDisplayName,
			AccessLevel:      boardAccessLevelString(v),
		}
		if lastReadingAt != nil {
			bw.LastReadingAt = timestamppb.New(*lastReadingAt)
		}
		if r.RecordedRegionID != nil {
			if _, owned := regions[*r.RecordedRegionID]; owned {
				bw.RecordedRegionId = r.RecordedRegionID
				bw.RecordedRegionName = r.RecordedRegionName
			} else if v.HidesPlacement() {
				bw.PlacedSomewhereNotShared = true
			}
		}
		bw.LastChange, err = s.boardLatestChange(ctx, r.BoardID, v, hidden)
		if err != nil {
			return nil, err
		}
		boards = append(boards, bw)
	}

	s.flagBoardsNeedingApproval(ctx, boards)

	// caller_is_admin is presentation-only (see the field's proto doc) --
	// this RPC itself has no auth requirement (FR4: no owner filtering), so
	// an unresolved caller (no claims, or no leaflab_user row yet) simply
	// yields false rather than failing the whole listing.
	callerIsAdmin := false
	if _, isClaim := claimCallerFromContext(ctx); !isClaim {
		if callerUserID, err := s.callerUserID(ctx); err == nil {
			callerIsAdmin, err = s.repo.HasRole(ctx, callerUserID, adminRole)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "check admin role: %v", err)
			}
		}
	}

	if supportActive {
		views := make([]supportView, 0, len(boards))
		for _, b := range boards {
			name := b.BoardName
			if name == "" {
				name = b.DeviceId
			}
			views = append(views, supportView{Kind: SupportViewBoard, ItemID: b.BoardId, Name: name})
		}
		if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
			return nil, err
		}
	}
	s.logger.Info("boards with state listed", "count", len(boards))
	return &pb.ListBoardsWithStateResponse{Boards: boards, CallerIsAdmin: callerIsAdmin, SharedLeftOut: sharedLeftOut}, nil
}

// GetBoardDetail returns a board's identity plus every visible sensor recorded
// for it, each with its own reporting state and (when present) most recent
// reading (FR6, FR7). A board the caller does not own gets the same NotFound
// as an unknown board_id. Sensors retired before the caller's ownership are
// omitted, and readings or regions outside the caller's view are withheld.
//
// Non-blocking by design: a stale or never-reported sensor is a normal row
// in the response, not an error, and a board with zero sensors returns an
// OK response with an empty sensor list.
func (s *LeafLabAPIServer) GetBoardDetail(ctx context.Context, req *pb.GetBoardDetailRequest) (*pb.GetBoardDetailResponse, error) {
	callerUserID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	supportReq, supportActive, err := s.resolveSupportRead(ctx, callerUserID)
	if err != nil {
		return nil, err
	}

	visible, err := s.visibleBoard(ctx, req.BoardId)
	if err != nil {
		return nil, err
	}

	identity, err := s.repo.GetBoardIdentity(ctx, req.BoardId)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "board %d not found", req.BoardId)
		}
		return nil, status.Errorf(codes.Internal, "get board identity: %v", err)
	}

	rows, err := s.repo.ListSensorDetailsForBoard(ctx, req.BoardId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list sensor details: %v", err)
	}

	hidden, err := s.repo.HiddenSensorIDs(ctx, callerUserID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list hidden sensors: %v", err)
	}
	regions, err := s.repo.ListVisibleRegions(ctx, callerUserID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list visible regions: %v", err)
	}

	disabled, err := s.disabledSensorIDs(ctx, req.BoardId, identity.DeviceID)
	if err != nil {
		return nil, err
	}

	lastChange, recentChanges, err := s.boardChangesForDetail(ctx, req.BoardId, visible, hidden)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	sensors := make([]*pb.SensorDetail, 0, len(rows))
	lastHeard := historyWindowTime(visible, identity.LastSeenAt)
	for _, r := range rows {
		if hidden[r.SensorID] {
			continue
		}
		latestAt := historyWindowTime(visible, r.LatestRecordedAt)
		if latestAt != nil && (lastHeard == nil || latestAt.After(*lastHeard)) {
			lastHeard = latestAt
		}
		sd := &pb.SensorDetail{
			SensorId:       r.SensorID,
			SensorName:     r.SensorName,
			Unit:           r.Unit,
			SensorTypeName: r.SensorTypeName,
			ReportingState: reportingState(latestAt, now),
			State:          SensorStateOf(r.Retired, r.MissingFromReport),
			LastHeard:      lastHeardProto(latestAt),
			Disabled:       disabled[r.SensorID],
		}
		if latestAt != nil {
			sd.LatestReading = &pb.LatestReading{
				Value:      *r.LatestValue,
				RecordedAt: timestamppb.New(*latestAt),
				Valid:      *r.LatestValid,
			}
		}
		if r.RegionID != nil {
			if _, owned := regions[*r.RegionID]; owned {
				sd.RegionId = r.RegionID
				sd.RegionName = r.RegionName
			} else if visible.HidesPlacement() {
				sd.PlacedSomewhereNotShared = true
			}
		}
		if visible.OwnerViews() {
			sd.ChipType = configcompose.ChipTypeFromName(r.ChipName)
			sd.I2CAddress = r.I2CAddress
			sd.MuxPath = r.MuxPath
		} else {
			sd.Disabled = false
		}
		sensors = append(sensors, sd)
	}

	var recordedRegionID *int64
	recordedRegionName := ""
	placedElsewhere := false
	if identity.RecordedRegionID != nil {
		if _, owned := regions[*identity.RecordedRegionID]; owned {
			recordedRegionID = identity.RecordedRegionID
			recordedRegionName = identity.RecordedRegionName
		} else if visible.HidesPlacement() {
			placedElsewhere = true
		}
	}

	ownerDisplayName := visible.OwnerDisplayName
	if ownerDisplayName == "" && !visible.Shared && identity.Owner != nil {
		ownerDisplayName = identity.Owner.DisplayName
	}
	var owner *pb.LeafLabUser
	if !visible.Shared && !visible.Support {
		owner = ownerToProto(identity.Owner)
	}
	if supportActive {
		views := make([]supportView, 0, 1+len(sensors))
		bv := supportView{Kind: SupportViewBoard, ItemID: req.BoardId, Name: boardNameOrEmpty(identity.BoardName)}
		if bv.Name == "" {
			bv.Name = identity.DeviceID
		}
		views = append(views, bv)
		for _, sd := range sensors {
			views = append(views, supportView{Kind: SupportViewSensor, ItemID: sd.SensorId, Name: sd.SensorName})
		}
		if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
			return nil, err
		}
	}
	s.logger.Info("board detail listed", "board_id", req.BoardId, "sensor_count", len(sensors))
	return &pb.GetBoardDetailResponse{
		BoardId:                  req.BoardId,
		DeviceId:                 identity.DeviceID,
		Sensors:                  sensors,
		BoardName:                boardNameOrEmpty(identity.BoardName),
		Owner:                    owner,
		OwnedByCaller:            identity.Owner != nil && identity.Owner.LeafLabUserID == callerUserID,
		RecordedRegionId:         recordedRegionID,
		RecordedRegionName:       recordedRegionName,
		Online:                   boardOnline(lastHeard, now),
		OwnerDisplayName:         ownerDisplayName,
		AccessLevel:              boardAccessLevelString(visible),
		PlacedSomewhereNotShared: placedElsewhere,
		LastChange:               lastChange,
		RecentChanges:            recentChanges,
	}, nil
}

// reportingState derives a ReportingState purely from a board's most recent
// reading timestamp (nil if it has none) and the current time. Kept as a
// pure function, independent of the repository/DB, so the threshold boundary
// is unit-testable without a database.
//
// The boundary is inclusive of "reporting": a reading recorded exactly
// reportingThreshold ago is still within "the last 10 minutes" per the
// ReportingState proto doc, not yet stale.
func reportingState(lastReadingAt *time.Time, now time.Time) pb.ReportingState {
	if lastReadingAt == nil {
		return pb.ReportingState_REPORTING_STATE_NEVER_REPORTED
	}
	if now.Sub(*lastReadingAt) <= reportingThreshold {
		return pb.ReportingState_REPORTING_STATE_REPORTING
	}
	return pb.ReportingState_REPORTING_STATE_STALE
}

// GetSensorReadingHistory returns one sensor's raw reading history over an
// absolute time range, subject to the point cap and invalid-reading
// accounting (FR9); an empty range is not an error (FR10).
func (s *LeafLabAPIServer) GetSensorReadingHistory(ctx context.Context, req *pb.GetSensorReadingHistoryRequest) (*pb.GetSensorReadingHistoryResponse, error) {
	if req.From == nil || req.To == nil {
		return nil, status.Error(codes.InvalidArgument, "from and to are required")
	}
	from := req.From.AsTime()
	to := req.To.AsTime()

	if !to.After(from) {
		return nil, status.Error(codes.InvalidArgument, "to must be after from")
	}
	if to.Sub(from) > maxHistoryRangeDays*24*time.Hour {
		return nil, status.Errorf(codes.InvalidArgument, "range must not exceed %d days", maxHistoryRangeDays)
	}

	v, err := s.visibleSensor(ctx, req.SensorId)
	if err != nil {
		loc, ok, locErr := s.visibleLocationSensor(ctx, req.SensorId)
		if locErr != nil {
			return nil, locErr
		}
		if ok {
			return s.locationSensorReadingHistory(ctx, req, loc, from, to)
		}
		return nil, err
	}
	supportReq, supportActive, err := s.resolveSupportForRequest(ctx)
	if err != nil {
		return nil, err
	}
	if supportActive {
		if err := s.recordSupportViews(ctx, supportReq, s.supportSensorView(ctx, req.SensorId, "")); err != nil {
			return nil, err
		}
	}
	from = v.Clamp(from)
	if !to.After(from) {
		return &pb.GetSensorReadingHistoryResponse{
			Points:           []*pb.ReadingPoint{},
			PointCap:         historyPointCap,
			OwnerDisplayName: v.OwnerDisplayName,
			AccessLevel:      boardAccessLevelString(v),
		}, nil
	}

	history, err := s.repo.GetSensorReadingHistory(ctx, req.SensorId, from, to)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get sensor reading history: %v", err)
	}

	resp := &pb.GetSensorReadingHistoryResponse{
		Points:               make([]*pb.ReadingPoint, 0, len(history.Points)),
		Capped:               history.Capped,
		PointCap:             historyPointCap,
		ExcludedInvalidCount: history.ExcludedInvalidCount,
		OwnerDisplayName:     v.OwnerDisplayName,
		AccessLevel:          boardAccessLevelString(v),
	}
	for _, p := range history.Points {
		resp.Points = append(resp.Points, &pb.ReadingPoint{
			RecordedAt: timestamppb.New(p.RecordedAt),
			Value:      p.Value,
		})
	}
	if history.Capped {
		resp.CoveredFrom = timestamppb.New(history.CoveredFrom)
		resp.CoveredTo = timestamppb.New(history.CoveredTo)
		s.logger.Warn("sensor reading history capped — requested range exceeds point cap",
			"sensor_id", req.SensorId,
			"point_cap", historyPointCap,
			"covered_from", history.CoveredFrom,
			"covered_to", history.CoveredTo,
			"requested_from", from,
			"requested_to", to,
		)
	}
	s.logger.Info("sensor reading history served",
		"sensor_id", req.SensorId,
		"points", len(history.Points),
		"excluded_invalid", history.ExcludedInvalidCount,
		"capped", history.Capped,
	)
	return resp, nil
}

// locationSensorReadingHistory serves GetSensorReadingHistory for a sensor the
// caller reaches only through a household location share (M17-05): only
// readings recorded inside the shared location subtree within the ownership
// and share window, never inferred-history matches.
func (s *LeafLabAPIServer) locationSensorReadingHistory(ctx context.Context, req *pb.GetSensorReadingHistoryRequest, vs VisibleSensor, from, to time.Time) (*pb.GetSensorReadingHistoryResponse, error) {
	from, to, ok := windowBounds(from, to, vs.Limit)
	resp := &pb.GetSensorReadingHistoryResponse{
		Points:           []*pb.ReadingPoint{},
		PointCap:         historyPointCap,
		OwnerDisplayName: vs.OwnerDisplayName,
		AccessLevel:      string(AccessView),
	}
	if !ok {
		return resp, nil
	}
	intervals, err := s.repo.QueryRegionIntervals(ctx, vs.RootRegionIDs, vs.Limit.RegionIDs, from, to)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "query location region intervals: %v", err)
	}
	intervals = limitRegionIntervals(intervals, vs.Limit)
	if len(intervals) == 0 {
		return resp, nil
	}
	points, err := s.repo.RawReadingsInRegions(ctx, req.SensorId, from, to, intervals)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get sensor reading history: %v", err)
	}
	invalid, err := s.repo.CountInvalidReadingsInRegions(ctx, req.SensorId, from, to, intervals)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get sensor reading history: %v", err)
	}
	capped := len(points) > historyPointCap
	if capped {
		points = points[len(points)-historyPointCap:]
	}
	resp.Capped = capped
	resp.ExcludedInvalidCount = invalid
	resp.Points = make([]*pb.ReadingPoint, 0, len(points))
	for _, p := range points {
		resp.Points = append(resp.Points, &pb.ReadingPoint{
			RecordedAt: timestamppb.New(p.RecordedAt),
			Value:      p.Value,
		})
	}
	if capped && len(points) > 0 {
		resp.CoveredFrom = timestamppb.New(points[0].RecordedAt)
		resp.CoveredTo = timestamppb.New(points[len(points)-1].RecordedAt)
	}
	return resp, nil
}

// CreateEnrolmentCode issues a one-time enrolment code to any signed-in user.
// The code is returned in the response only; it is never logged.
func (s *LeafLabAPIServer) CreateEnrolmentCode(ctx context.Context, _ *pb.CreateEnrolmentCodeRequest) (*pb.CreateEnrolmentCodeResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	callerUserID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	issued, err := s.repo.CreateEnrolmentCode(ctx, enrolment.KindEnrol, callerUserID, nil)
	if err != nil {
		return nil, status.Error(codes.Internal, "create enrolment code failed")
	}
	s.logger.Info("enrolment code issued", "leaflab_user_id", callerUserID, "kind", enrolment.KindEnrol)
	return &pb.CreateEnrolmentCodeResponse{Code: issued.Code, ExpiresAt: timestamppb.New(issued.ExpiresAt), CodeId: issued.ID}, nil
}

// CreateRepairCode issues a re-pair code for a board the caller currently
// owns; any other caller (including for an unowned board) is refused.
func (s *LeafLabAPIServer) CreateRepairCode(ctx context.Context, req *pb.CreateRepairCodeRequest) (*pb.CreateRepairCodeResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if _, err := s.repo.GetBoardIdentity(ctx, req.BoardId); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "board %d not found", req.BoardId)
		}
		return nil, status.Errorf(codes.Internal, "get board identity: %v", err)
	}
	callerUserID, err := s.authorizeBoardOwner(ctx, req.BoardId, "create a repair code")
	if err != nil {
		return nil, err
	}
	boardID := req.BoardId
	issued, err := s.repo.CreateEnrolmentCode(ctx, enrolment.KindRepair, callerUserID, &boardID)
	if err != nil {
		return nil, status.Error(codes.Internal, "create re-pair code failed")
	}
	s.logger.Info("re-pair code issued", "leaflab_user_id", callerUserID, "board_id", boardID, "kind", enrolment.KindRepair)
	return &pb.CreateRepairCodeResponse{Code: issued.Code, ExpiresAt: timestamppb.New(issued.ExpiresAt), CodeId: issued.ID}, nil
}

// devOfferObjectKey is the storage key for a board's dev build. Derived only
// server-side, so a caller cannot choose where an image lands.
func devOfferObjectKey(deviceID string, build int64) string {
	return fmt.Sprintf("leaflab/firmware/dev/%s/%d.ota", deviceID, build)
}

// devOfferNudgeRoutingKey is the AMQP routing key for a board's MQTT command
// topic (MQTT '/' maps to AMQP '.').
func devOfferNudgeRoutingKey(deviceID string) string {
	return fmt.Sprintf("leaflab.%s.command", strings.ReplaceAll(deviceID, "/", "."))
}

// RequestDevUpload returns a short-lived presigned PUT for a dev image for a
// board the caller owns. The URL is never logged.
func (s *LeafLabAPIServer) RequestDevUpload(ctx context.Context, req *pb.RequestDevUploadRequest) (*pb.RequestDevUploadResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.requireExistingBoard(ctx, req.BoardId); err != nil {
		return nil, err
	}
	callerUserID, err := s.authorizeBoardOwner(ctx, req.BoardId, "request a development build upload")
	if err != nil {
		return nil, err
	}
	if req.Build <= 0 || req.Size <= 0 {
		return nil, status.Error(codes.InvalidArgument, "build and size must be positive")
	}
	if s.devUploads == nil {
		return nil, status.Error(codes.FailedPrecondition, "dev uploads are not configured on this server")
	}
	identity, err := s.repo.GetBoardIdentity(ctx, req.BoardId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get board identity: %v", err)
	}
	url, err := s.devUploads.PresignPut(ctx, devOfferObjectKey(identity.DeviceID, req.Build), devUploadTTL)
	if err != nil {
		s.logger.Error("presign dev upload failed", "board_id", req.BoardId, "build", req.Build, "error", err)
		return nil, status.Error(codes.Internal, "presign dev upload failed")
	}
	s.logger.Info("dev upload url issued", "leaflab_user_id", callerUserID, "board_id", req.BoardId, "build", req.Build)
	return &pb.RequestDevUploadResponse{UploadUrl: url}, nil
}

// QueueDevOffer queues a dev firmware offer for a board the caller owns,
// superseding any earlier one, then nudges the board to check now. The
// storage key is derived here; the request's location is ignored. A failed
// nudge is logged and does not fail the call: the board picks the offer up
// at its next credential exchange.
func (s *LeafLabAPIServer) QueueDevOffer(ctx context.Context, req *pb.QueueDevOfferRequest) (*pb.QueueDevOfferResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.requireExistingBoard(ctx, req.BoardId); err != nil {
		return nil, err
	}
	callerUserID, err := s.authorizeBoardOwner(ctx, req.BoardId, "queue a development build")
	if err != nil {
		return nil, err
	}
	if req.Build <= 0 || req.Size <= 0 || !sha256Hex.MatchString(req.Sha256) {
		return nil, status.Error(codes.InvalidArgument, "build and size must be positive, sha256 64 hex chars")
	}
	identity, err := s.repo.GetBoardIdentity(ctx, req.BoardId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get board identity: %v", err)
	}
	queuedAt, err := s.repo.QueueDevOffer(ctx, req.BoardId, callerUserID, DevOfferInput{
		Build:     req.Build,
		SHA256:    strings.ToLower(req.Sha256),
		Size:      req.Size,
		Location:  devOfferObjectKey(identity.DeviceID, req.Build),
		GitCommit: strings.TrimSpace(req.GitCommit),
	})
	if err != nil {
		return nil, status.Error(codes.Internal, "queue dev offer failed")
	}
	s.logger.Info("dev offer queued", "leaflab_user_id", callerUserID, "board_id", req.BoardId, "build", req.Build)
	if err := s.publisher.Publish(ctx, mqttExchange, devOfferNudgeRoutingKey(identity.DeviceID), []byte("ota_check")); err != nil {
		s.logger.Warn("dev offer nudge failed; board picks it up at next credential exchange", "board_id", req.BoardId, "error", err)
	}
	return &pb.QueueDevOfferResponse{QueuedAt: timestamppb.New(queuedAt)}, nil
}

// currentFirmwareReport returns the board's newest firmware report when the
// caller's ownership saw it. An older report counts as never reported.
func (s *LeafLabAPIServer) currentFirmwareReport(ctx context.Context, v VisibleBoard) (FirmwareStatusRow, bool, error) {
	row, found, err := s.repo.GetLatestFirmwareReport(ctx, v.BoardID)
	if err != nil || !found || !v.Sees(row.ReportedAt) {
		return FirmwareStatusRow{}, false, err
	}
	return row, true, nil
}

// GetBoardFirmwareStatus returns an owned board's latest firmware report, as
// seen from the current ownership. Any other caller gets NotFound.
func (s *LeafLabAPIServer) GetBoardFirmwareStatus(ctx context.Context, req *pb.GetBoardFirmwareStatusRequest) (*pb.GetBoardFirmwareStatusResponse, error) {
	v, err := s.visibleBoard(ctx, req.BoardId)
	if err != nil {
		return nil, err
	}
	if !v.OwnerViews() {
		return nil, status.Errorf(codes.NotFound, "board %d not found", req.BoardId)
	}
	supportReq, supportActive, err := s.resolveSupportForRequest(ctx)
	if err != nil {
		return nil, err
	}
	if supportActive {
		bv, err := s.supportBoardView(ctx, req.BoardId)
		if err != nil {
			return nil, err
		}
		if err := s.recordSupportViews(ctx, supportReq, bv); err != nil {
			return nil, err
		}
	}
	row, found, err := s.currentFirmwareReport(ctx, v)
	if err != nil {
		return nil, status.Error(codes.Internal, "get firmware status failed")
	}
	if !found {
		return &pb.GetBoardFirmwareStatusResponse{}, nil
	}
	resp := &pb.GetBoardFirmwareStatusResponse{
		Reported:   true,
		DevOta:     row.DevOTA,
		LoginKind:  row.LoginKind,
		ReportedAt: timestamppb.New(row.ReportedAt),
	}
	if row.RunningBuild != nil {
		resp.RunningBuild = *row.RunningBuild
	}
	if row.LastUpdateResult != nil {
		resp.LastUpdateResult = *row.LastUpdateResult
	}
	if row.LastUpdateReason != nil {
		resp.LastUpdateReason = *row.LastUpdateReason
	}
	if row.LastConnectAt != nil {
		resp.LastConnectAt = timestamppb.New(*row.LastConnectAt)
	}
	if err := s.fillDevBuild(ctx, req.BoardId, row, resp); err != nil {
		s.logger.Error("check board dev build failed", "board_id", req.BoardId, "error", err)
		return nil, status.Error(codes.Internal, "get firmware status failed")
	}
	if err := s.fillFirmwareReleases(ctx, req.BoardId, row, resp); err != nil {
		s.logger.Error("get board firmware releases failed", "board_id", req.BoardId, "error", err)
		return nil, status.Error(codes.Internal, "get firmware status failed")
	}
	return resp, nil
}

var firmwareApprovalStates = map[string]pb.FirmwareApprovalState{
	"pending":    pb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_PENDING,
	"installed":  pb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_INSTALLED,
	"superseded": pb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_SUPERSEDED,
	"cancelled":  pb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_CANCELLED,
}

// GetBoardFirmwareHistory lists the releases for an owned board's reported
// hardware target. Without dev updates, only releases promoted here are listed,
// plus any the board runs or has an approval for from its current ownership.
// Any other caller gets NotFound.
func (s *LeafLabAPIServer) GetBoardFirmwareHistory(ctx context.Context, req *pb.GetBoardFirmwareHistoryRequest) (*pb.GetBoardFirmwareHistoryResponse, error) {
	v, err := s.visibleBoard(ctx, req.BoardId)
	if err != nil {
		return nil, err
	}
	if !v.OwnerViews() {
		return nil, status.Errorf(codes.NotFound, "board %d not found", req.BoardId)
	}
	supportReq, supportActive, err := s.resolveSupportForRequest(ctx)
	if err != nil {
		return nil, err
	}
	if supportActive {
		bv, err := s.supportBoardView(ctx, req.BoardId)
		if err != nil {
			return nil, err
		}
		if err := s.recordSupportViews(ctx, supportReq, bv); err != nil {
			return nil, err
		}
	}
	report, reported, err := s.currentFirmwareReport(ctx, v)
	if err != nil {
		s.logger.Error("get firmware report failed", "board_id", req.BoardId, "error", err)
		return nil, status.Error(codes.Internal, "get firmware history failed")
	}
	resp := &pb.GetBoardFirmwareHistoryResponse{}
	if !reported || report.HardwareTarget == nil {
		return resp, nil
	}
	rows, err := s.repo.ListBoardFirmwareHistory(ctx, req.BoardId, *report.HardwareTarget)
	if err != nil {
		s.logger.Error("list firmware history failed", "board_id", req.BoardId, "error", err)
		return nil, status.Error(codes.Internal, "get firmware history failed")
	}
	for _, row := range rows {
		running := report.RunningBuild != nil && *report.RunningBuild == row.BuildNumber
		promoted := report.DevOTA || row.Promoted
		if !promoted && !running && row.ApprovalState == nil {
			continue
		}
		entry := &pb.BoardFirmwareHistoryEntry{
			Release: firmwareReleasePB(row.FirmwareReleaseRow),
			Running: running,
		}
		if row.ApprovalState != nil {
			entry.ApprovalState = firmwareApprovalStates[*row.ApprovalState]
		}
		if row.ApprovalChanged != nil {
			entry.ApprovalChangedAt = timestamppb.New(*row.ApprovalChanged)
		}
		entry.Approvable = promoted && !entry.Running &&
			entry.ApprovalState != pb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_PENDING &&
			checkApprovable(row.FirmwareReleaseRow, report, true) == nil
		resp.Releases = append(resp.Releases, entry)
	}
	return resp, nil
}

// fillDevBuild marks a running build that was never a published release for the
// board's hardware, with its source commit when a dev offer recorded one.
func (s *LeafLabAPIServer) fillDevBuild(ctx context.Context, boardID int64, report FirmwareStatusRow, resp *pb.GetBoardFirmwareStatusResponse) error {
	if report.RunningBuild != nil && report.HardwareTarget != nil {
		// A withdrawn release was still published; promotion does not matter either.
		releases, err := s.repo.ListBoardFirmwareHistory(ctx, boardID, *report.HardwareTarget)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(releases, func(r BoardReleaseRow) bool { return r.BuildNumber == *report.RunningBuild }) {
			return nil
		}
	}
	resp.DevBuild = true
	if report.RunningBuild == nil {
		return nil
	}
	commit, err := s.repo.GetDevOfferCommit(ctx, boardID, *report.RunningBuild)
	if err != nil {
		return err
	}
	resp.DevBuildCommit = commit
	return nil
}

// fillFirmwareReleases sets the board's pending release and the releases that
// ApproveRelease would accept against its latest report.
func (s *LeafLabAPIServer) fillFirmwareReleases(ctx context.Context, boardID int64, report FirmwareStatusRow, resp *pb.GetBoardFirmwareStatusResponse) error {
	approval, pending, err := s.repo.GetPendingFirmwareApproval(ctx, boardID)
	if err != nil {
		return err
	}
	if pending {
		release, found, err := s.repo.GetFirmwareRelease(ctx, approval.ReleaseID)
		if err != nil {
			return err
		}
		if found {
			resp.PendingRelease = firmwareReleasePB(release)
			if !report.DevOTA {
				promoted, err := s.repo.IsFirmwareReleasePromoted(ctx, release.ReleaseID)
				if err != nil {
					return err
				}
				resp.PendingReleaseOnHold = !promoted
			}
		}
	}
	if report.HardwareTarget == nil {
		return nil
	}
	releases, err := s.repo.ListPublishedFirmwareReleases(ctx, *report.HardwareTarget, !report.DevOTA)
	if err != nil {
		return err
	}
	for _, release := range releases {
		if checkApprovable(release, report, true) == nil {
			resp.ApprovableReleases = append(resp.ApprovableReleases, firmwareReleasePB(release))
		}
	}
	needed, err := s.approvalNeededReleases(ctx, map[int64]FirmwareStatusRow{boardID: report})
	if err != nil {
		return err
	}
	if release, ok := needed[boardID]; ok {
		resp.ApprovalNeededRelease = firmwareReleasePB(release)
	}
	return nil
}

// flagBoardsNeedingApproval marks the caller's boards that need a release
// approved. Firmware data is owner-only, so other boards are never marked, and
// a report from before the current ownership does not count. A lookup failure
// leaves the list unmarked.
func (s *LeafLabAPIServer) flagBoardsNeedingApproval(ctx context.Context, boards []*pb.BoardWithState) {
	var owned []int64
	for _, b := range boards {
		if b.OwnedByCaller {
			owned = append(owned, b.BoardId)
		}
	}
	if len(owned) == 0 {
		return
	}
	callerUserID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		s.logger.Warn("listing boards without firmware approval notices", "error", err)
		return
	}
	visible, err := s.repo.ListVisibleBoards(ctx, callerUserID)
	if err != nil {
		s.logger.Warn("listing boards without firmware approval notices", "error", err)
		return
	}
	reports, err := s.repo.ListLatestFirmwareReports(ctx, owned)
	if err != nil {
		s.logger.Warn("listing boards without firmware approval notices", "error", err)
		return
	}
	for boardID, report := range reports {
		if v, ok := visible[boardID]; !ok || !v.Sees(report.ReportedAt) {
			delete(reports, boardID)
		}
	}
	needed, err := s.approvalNeededReleases(ctx, reports)
	if err != nil {
		s.logger.Warn("listing boards without firmware approval notices", "error", err)
		return
	}
	for _, b := range boards {
		_, b.NeedsFirmwareApproval = needed[b.BoardId]
	}
}

// approvalNeededReleases returns, for each board that needs one, the release to
// approve to keep working: the newest approvable release whose trust-anchor
// marker differs from the board's reported one, unless already pending or
// installed. Queries per hardware target and
// dev-update mode, never per board.
func (s *LeafLabAPIServer) approvalNeededReleases(ctx context.Context, reports map[int64]FirmwareStatusRow) (map[int64]FirmwareReleaseRow, error) {
	type listing struct {
		target       string
		promotedOnly bool
	}
	published := map[listing][]FirmwareReleaseRow{}
	needed := map[int64]FirmwareReleaseRow{}
	for boardID, report := range reports {
		if report.HardwareTarget == nil || report.TrustAnchorMarker == nil {
			continue
		}
		key := listing{target: *report.HardwareTarget, promotedOnly: !report.DevOTA}
		releases, listed := published[key]
		if !listed {
			var err error
			releases, err = s.repo.ListPublishedFirmwareReleases(ctx, key.target, key.promotedOnly)
			if err != nil {
				return nil, err
			}
			published[key] = releases
		}
		for _, release := range releases {
			if release.TrustAnchorMarker != *report.TrustAnchorMarker && checkApprovable(release, report, true) == nil {
				needed[boardID] = release
				break
			}
		}
	}
	if len(needed) == 0 {
		return needed, nil
	}
	approvals, err := s.repo.ListFirmwareApprovalsInEffect(ctx, slices.Collect(maps.Keys(needed)))
	if err != nil {
		return nil, err
	}
	for _, a := range approvals {
		if needed[a.BoardID].ReleaseID == a.ReleaseID {
			delete(needed, a.BoardID)
		}
	}
	return needed, nil
}

// ApproveRelease records the owner's approval of a release for one board,
// superseding any pending one, then nudges the board to check now. There is
// no admin bypass. A report from before the current ownership does not count,
// so the owner must wait for a report of their own. A failed nudge is logged
// and does not fail the call.
func (s *LeafLabAPIServer) ApproveRelease(ctx context.Context, req *pb.ApproveReleaseRequest) (*pb.ApproveReleaseResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.requireExistingBoard(ctx, req.BoardId); err != nil {
		return nil, err
	}
	callerUserID, err := s.authorizeBoardOwner(ctx, req.BoardId, "approve a firmware release")
	if err != nil {
		return nil, err
	}
	v, err := s.visibleBoard(ctx, req.BoardId)
	if err != nil {
		return nil, err
	}
	release, found, err := s.repo.GetFirmwareRelease(ctx, req.ReleaseId)
	if err != nil {
		s.logger.Error("get firmware release failed", "release_id", req.ReleaseId, "error", err)
		return nil, status.Error(codes.Internal, "approve release failed")
	}
	if !found {
		return nil, status.Errorf(codes.NotFound, "release %d not found", req.ReleaseId)
	}
	report, reported, err := s.currentFirmwareReport(ctx, v)
	if err != nil {
		s.logger.Error("get firmware report failed", "board_id", req.BoardId, "error", err)
		return nil, status.Error(codes.Internal, "approve release failed")
	}
	if err := checkApprovable(release, report, reported); err != nil {
		return nil, err
	}
	if !report.DevOTA {
		promoted, err := s.repo.IsFirmwareReleasePromoted(ctx, req.ReleaseId)
		if err != nil {
			s.logger.Error("check release promotion failed", "release_id", req.ReleaseId, "error", err)
			return nil, status.Error(codes.Internal, "approve release failed")
		}
		if !promoted {
			return nil, status.Errorf(codes.FailedPrecondition, "build %d is not promoted to this environment", release.BuildNumber)
		}
	}
	identity, err := s.repo.GetBoardIdentity(ctx, req.BoardId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get board identity: %v", err)
	}
	approval, err := s.repo.InsertFirmwareApproval(ctx, req.BoardId, req.ReleaseId, callerUserID)
	if errors.Is(err, ErrFirmwareReleaseWithdrawn) {
		return nil, errReleaseWithdrawn(release.BuildNumber)
	}
	if errors.Is(err, ErrNotBoardOwner) {
		return nil, status.Error(codes.PermissionDenied, "caller does not own this board")
	}
	if err != nil {
		s.logger.Error("insert firmware approval failed", "board_id", req.BoardId, "release_id", req.ReleaseId, "error", err)
		return nil, status.Error(codes.Internal, "approve release failed")
	}
	s.logger.Info("firmware release approved", "leaflab_user_id", callerUserID, "board_id", req.BoardId,
		"release_id", req.ReleaseId, "build", release.BuildNumber)
	if err := s.publisher.Publish(ctx, mqttExchange, devOfferNudgeRoutingKey(identity.DeviceID), []byte("ota_check")); err != nil {
		s.logger.Warn("approval nudge failed; board picks it up at next credential exchange", "board_id", req.BoardId, "error", err)
	}
	return &pb.ApproveReleaseResponse{Release: firmwareReleasePB(release), ApprovedAt: timestamppb.New(approval.ApprovedAt)}, nil
}

func errReleaseWithdrawn(build int64) error {
	return status.Errorf(codes.FailedPrecondition, "build %d has been withdrawn", build)
}

// checkApprovable refuses, with a distinct message per check, a release the
// board's latest report shows it cannot install.
func checkApprovable(release FirmwareReleaseRow, report FirmwareStatusRow, reported bool) error {
	if !reported || report.HardwareTarget == nil {
		return status.Error(codes.FailedPrecondition, "this board has not yet reported its build")
	}
	if release.WithdrawnAt != nil {
		return errReleaseWithdrawn(release.BuildNumber)
	}
	// A zero mark is stored as NULL.
	var mark int64
	if report.AntiRollbackMark != nil {
		mark = *report.AntiRollbackMark
	}
	if release.BuildNumber <= mark {
		return status.Errorf(codes.FailedPrecondition,
			"build %d is not newer than the board's anti-rollback mark %d", release.BuildNumber, mark)
	}
	if release.HardwareTarget != *report.HardwareTarget {
		return status.Errorf(codes.FailedPrecondition,
			"release hardware target %q does not match the board's %q", release.HardwareTarget, *report.HardwareTarget)
	}
	return nil
}

func (s *LeafLabAPIServer) requireExistingBoard(ctx context.Context, boardID int64) error {
	if _, err := s.repo.GetBoardIdentity(ctx, boardID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return status.Errorf(codes.NotFound, "board %d not found", boardID)
		}
		return status.Errorf(codes.Internal, "get board identity: %v", err)
	}
	return nil
}

var sha256Hex = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// RenameBoard renames a board the calling user owns (FR3). The write goes
// straight to Postgres: it is never gated on the board being online and
// never waits on a device round-trip (LB2) -- an offline board's name
// changes immediately, and no config push happens on this path (board name
// is not part of firmware.DeviceConfig at all).
//
// Existence is checked first (GetBoardIdentity, NotFound on
// pgx.ErrNoRows) -- this must precede authorizeBoardWrite, not follow it:
// authorizeBoardWrite's owned=false covers both "board exists but is
// unowned" and "board_id does not exist" identically (PermissionDenied), so
// checking existence afterward would never be reached for a genuinely
// unknown board_id. So a write caller learns that another user's board
// exists (PermissionDenied) while an unknown id is NotFound; reads answer
// both as NotFound.
//
// Validation is non-empty only (empty or whitespace-only -> InvalidArgument):
// no length limit, no character-set restriction, and no uniqueness check
// across boards -- a decided non-goal for this milestone, not a deferral.
func (s *LeafLabAPIServer) RenameBoard(ctx context.Context, req *pb.RenameBoardRequest) (*pb.RenameBoardResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	identity, err := s.repo.GetBoardIdentity(ctx, req.BoardId)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "board %d not found", req.BoardId)
		}
		return nil, status.Errorf(codes.Internal, "get board identity: %v", err)
	}

	callerUserID, err := s.authorizeBoardWrite(ctx, req.BoardId)
	if err != nil {
		return nil, err
	}
	defer s.lockBoardWrite(req.BoardId)()
	// Read the previous name under the lock so a concurrent rename is recorded.
	if fresh, ferr := s.repo.GetBoardIdentity(ctx, req.BoardId); ferr == nil {
		identity = fresh
	}

	if strings.TrimSpace(req.Name) == "" {
		return nil, status.Error(codes.InvalidArgument, "name must not be empty")
	}

	if err := s.repo.RenameBoard(ctx, req.BoardId, req.Name); err != nil {
		return nil, status.Errorf(codes.Internal, "rename board: %v", err)
	}

	if err := s.recordBoardChange(ctx, boardRenameChange(req.BoardId, boardNameOrEmpty(identity.BoardName), req.Name, callerUserID)); err != nil {
		return nil, err
	}

	s.logger.Info("board renamed", "board_id", req.BoardId, "name", req.Name)
	return &pb.RenameBoardResponse{}, nil
}

// composeInput reads what LeafLab currently wants of a board. Errors are gRPC
// statuses.
func (s *LeafLabAPIServer) composeInput(ctx context.Context, boardID int64, deviceID string) (configcompose.ComposeInput, error) {
	var in configcompose.ComposeInput
	inventory, err := s.repo.ListSensorInventoryForBoard(ctx, boardID)
	if err != nil {
		return in, status.Errorf(codes.Internal, "list sensor inventory: %v", err)
	}
	lastAccepted, err := s.repo.GetLatestAcceptedConfig(ctx, deviceID)
	if err != nil {
		return in, status.Errorf(codes.Internal, "get latest accepted config: %v", err)
	}
	openChanges, err := s.repo.ListOpenChanges(ctx, boardID)
	if err != nil {
		return in, status.Errorf(codes.Internal, "list open changes: %v", err)
	}
	holds, err := s.repo.ListHoldStates(ctx, boardID)
	if err != nil {
		return in, status.Errorf(codes.Internal, "list hold states: %v", err)
	}
	return configcompose.ComposeInput{
		Inventory:    inventory,
		LastAccepted: lastAccepted.GetSensors(),
		Changes:      openChanges,
		Holds:        holds,
	}, nil
}

// retireConsentError refuses a change, naming the sensors it would retire.
func retireConsentError(retire []configcompose.Retirement) error {
	detail := &pb.RetireConsentRequired{}
	names := make([]string, len(retire))
	for i, r := range retire {
		names[i] = fmt.Sprintf("%q (sensor %d)", r.Name, r.SensorID)
		detail.Sensors = append(detail.Sensors, &pb.SensorToRetire{SensorId: r.SensorID, Name: r.Name, Need: string(r.Need)})
	}
	st := status.Newf(codes.FailedPrecondition,
		"this change retires sensors delivering no readings: %s; resubmit with their ids in retire_sensor_ids to agree",
		strings.Join(names, ", "))
	withDetail, err := st.WithDetails(detail)
	if err != nil {
		return st.Err()
	}
	return withDetail.Err()
}

// RenameSensor renames a sensor via the sensor_name_history SCD2 table
// (FR4). Resolves sensor_id -> board_id (GetBoardIDForSensor) then
// authorizeSensorChange: the board's current owner, or a current household
// member the board is shared with (M17-07), may rename it. An unowned board
// is codes.PermissionDenied identically to a non-owner (FR5/FR6 -- no admin
// exception here).
//
// Non-empty validation only (FR4) -- no length limit, no uniqueness check
// beyond the one narrow same-board-same-name collision
// repository.RenameSensor's ErrSensorNameConflict documents.
//
// Writes directly to Postgres and never waits on, or is gated by, a device
// round trip (LB2): the rename is visible on the very next GetBoardDetail
// regardless of whether the board is online. This RPC deliberately issues
// no config push -- leaflab-processor's handleManifest may transiently
// revert sensor.name from a stale device reconnect until the device is
// told about the rename; that is expected, unmodified existing behavior
// (see this task's issue § "Interaction with manifest ingest"), converged
// by FR9's corrective push (#1772), not by this RPC.
func (s *LeafLabAPIServer) RenameSensor(ctx context.Context, req *pb.RenameSensorRequest) (*pb.RenameSensorResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Name) == "" {
		return nil, status.Error(codes.InvalidArgument, "name must not be empty")
	}

	boardID, ok, err := s.repo.GetBoardIDForSensor(ctx, req.SensorId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get board for sensor: %v", err)
	}
	if !ok {
		return nil, status.Errorf(codes.NotFound, "sensor %d not found", req.SensorId)
	}

	if err := s.authorizeSensorChange(ctx, boardID); err != nil {
		return nil, err
	}
	defer s.lockBoardWrite(boardID)()

	deviceID, err := s.repo.GetBoardDeviceID(ctx, boardID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get device for board: %v", err)
	}
	input, err := s.composeInput(ctx, boardID, deviceID)
	if err != nil {
		return nil, err
	}
	consent, err := ValidateSensorChange(input, renameSubmission(req))
	if err != nil {
		return nil, err
	}

	if err := s.repo.RenameSensor(ctx, req.SensorId, req.Name, consent.RetireIDs()); err != nil {
		if errors.Is(err, ErrSensorNameConflict) {
			return nil, status.Errorf(codes.FailedPrecondition,
				"sensor name %q is already used by another sensor on this board", req.Name)
		}
		return nil, status.Errorf(codes.Internal, "rename sensor: %v", err)
	}

	recs, err := s.writeSensorChangeRecords(ctx, boardID, input, consent)
	if err != nil {
		return nil, err
	}
	if err := s.recordBoardChanges(ctx, recs...); err != nil {
		return nil, err
	}

	s.logger.Info("sensor renamed", "sensor_id", req.SensorId, "board_id", boardID, "retired_sensor_ids", consent.RetireIDs())
	return &pb.RenameSensorResponse{}, nil
}

// PlaceSensor places a sensor in a region (FR7). Resolves sensor_id ->
// board_id (GetBoardIDForSensor) then authorizeBoardWrite: the sensor's
// board's current owner, or a current household member the board is shared
// with (M17-07), may place it. A member may place only into the owner's
// locations shared with the household, and never moves a hidden placement.
// An unowned board is codes.PermissionDenied identically to a non-owner
// (FR5/FR6 -- no admin exception here).
//
// The region must be one the caller owns (FR 5b4bd98a); otherwise NotFound.
// Writes directly to Postgres and never waits on, or is gated by, a device
// round trip (LB2): the placement is visible on the very next GetBoardDetail
// and stamps every subsequent reading, regardless of whether the board is
// online. This RPC deliberately issues no config push -- a DeviceConfig
// carrying region_id stays on the wire (the device ignores it, NFR3) but
// its ack never writes placement (NFR4): PlaceSensor is the sole writer of
// sensor.region_id / sensor_region_history.
func (s *LeafLabAPIServer) PlaceSensor(ctx context.Context, req *pb.PlaceSensorRequest) (*pb.PlaceSensorResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if req.RegionId <= 0 {
		return nil, status.Error(codes.InvalidArgument, "region_id must identify an existing region")
	}

	boardID, ok, err := s.repo.GetBoardIDForSensor(ctx, req.SensorId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get board for sensor: %v", err)
	}
	if !ok {
		return nil, status.Errorf(codes.NotFound, "sensor %d not found", req.SensorId)
	}

	callerUserID, err := s.authorizeBoardWrite(ctx, boardID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeBoardPlacementRegion(ctx, callerUserID, boardID, req.RegionId); err != nil {
		return nil, err
	}
	defer s.lockBoardWrite(boardID)()

	sensorName, currentRegionID, err := s.sensorPlacement(ctx, boardID, req.SensorId)
	if err != nil {
		return nil, err
	}
	if err := s.refuseHiddenMemberPlacement(ctx, callerUserID, boardID, currentRegionID,
		"move a sensor placed in a location not shared with the household"); err != nil {
		return nil, err
	}

	if err := s.repo.PlaceSensor(ctx, req.SensorId, req.RegionId); err != nil {
		if errors.Is(err, ErrRegionNotFound) {
			return nil, status.Errorf(codes.NotFound, "region %d not found", req.RegionId)
		}
		if errors.Is(err, ErrSensorNotFound) {
			return nil, status.Errorf(codes.NotFound, "sensor %d not found", req.SensorId)
		}
		return nil, status.Errorf(codes.Internal, "place sensor: %v", err)
	}

	// Placing a sensor in the region it already occupies writes nothing, so
	// there is no change to record.
	if currentRegionID == nil || *currentRegionID != req.RegionId {
		rec := boardSensorPlacementChange(boardID, req.SensorId, sensorName, currentRegionID, req.RegionId)
		if err := s.recordBoardChange(ctx, rec); err != nil {
			return nil, err
		}
	}

	s.logger.Info("sensor placed", "sensor_id", req.SensorId, "region_id", req.RegionId, "board_id", boardID)
	return &pb.PlaceSensorResponse{}, nil
}

// ListOwnedBoards returns every currently-owned board and its owner (FR11).
// requireAdmin runs first, before any repository access (FR14) -- a
// non-admin caller never reaches s.repo.ListOwnedBoards.
func (s *LeafLabAPIServer) ListOwnedBoards(ctx context.Context, _ *pb.ListOwnedBoardsRequest) (*pb.ListOwnedBoardsResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if _, err := s.requireAdmin(ctx); err != nil {
		return nil, err
	}

	rows, err := s.repo.ListOwnedBoards(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list owned boards: %v", err)
	}

	boards := make([]*pb.OwnedBoard, 0, len(rows))
	for _, r := range rows {
		boards = append(boards, &pb.OwnedBoard{
			BoardId:   r.BoardID,
			DeviceId:  r.DeviceID,
			BoardName: boardNameOrEmpty(r.BoardName),
			Owner:     ownerToProto(&r.Owner),
		})
	}

	s.logger.Info("owned boards listed", "count", len(boards))
	return &pb.ListOwnedBoardsResponse{Boards: boards}, nil
}

// ReassignBoardOwner closes boardID's open ownership row and opens one for
// req.NewOwnerLeaflabUserId, in one transaction (FR12: SCD2 close-and-open,
// AGENTS.md section SCD2). requireAdmin runs first, before any repository
// access (FR14).
//
// GetBoardIdentity doubles as both the unknown-board_id check (NotFound)
// and the current-owner read this RPC needs anyway -- one query rather
// than two. bi.Owner == nil means unowned (FailedPrecondition: nothing to
// reassign); a nil Owner also means "no history row to close", so this
// never calls the repository with an unowned board_id. Reassigning to the
// current owner is FailedPrecondition too (it would otherwise churn the
// history with a zero-length interval); an unknown new owner is NotFound,
// checked via LeafLabUserExists before the write.
func (s *LeafLabAPIServer) ReassignBoardOwner(ctx context.Context, req *pb.ReassignBoardOwnerRequest) (*pb.ReassignBoardOwnerResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if _, err := s.requireAdmin(ctx); err != nil {
		return nil, err
	}

	bi, err := s.repo.GetBoardIdentity(ctx, req.BoardId)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "board %d not found", req.BoardId)
		}
		return nil, status.Errorf(codes.Internal, "get board identity: %v", err)
	}
	if bi.Owner == nil {
		return nil, status.Errorf(codes.FailedPrecondition, "board %d is unowned -- there is no owner to reassign", req.BoardId)
	}
	if bi.Owner.LeafLabUserID == req.NewOwnerLeaflabUserId {
		return nil, status.Errorf(codes.FailedPrecondition, "board %d is already owned by user %d", req.BoardId, req.NewOwnerLeaflabUserId)
	}

	exists, err := s.repo.LeafLabUserExists(ctx, req.NewOwnerLeaflabUserId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "check new owner exists: %v", err)
	}
	if !exists {
		return nil, status.Errorf(codes.NotFound, "user %d not found", req.NewOwnerLeaflabUserId)
	}

	previousOwnerID := bi.Owner.LeafLabUserID
	if err := s.repo.ReassignBoardOwner(ctx, req.BoardId, req.NewOwnerLeaflabUserId); err != nil {
		return nil, status.Errorf(codes.Internal, "reassign board owner: %v", err)
	}

	s.logger.Info("board owner reassigned",
		"board_id", req.BoardId,
		"previous_owner_leaflab_user_id", previousOwnerID,
		"new_owner_leaflab_user_id", req.NewOwnerLeaflabUserId)
	return &pb.ReassignBoardOwnerResponse{}, nil
}

// ClearBoardOwner closes boardID's open ownership row and opens none
// (FR13: SCD2 close, no re-open). requireAdmin runs first, before any
// repository access (FR14). After this returns, the board behaves exactly
// as any other unowned board (FR6): open to claim by any signed-in user
// (FR13 -> FR6 -> FR1 continuity), closed to every other write.
//
// GetBoardIdentity doubles as the unknown-board_id check (NotFound) and
// the current-owner read used for the log line; bi.Owner == nil is
// FailedPrecondition (already unowned, nothing to clear) -- the repository
// is never called for an unowned board_id.
func (s *LeafLabAPIServer) ClearBoardOwner(ctx context.Context, req *pb.ClearBoardOwnerRequest) (*pb.ClearBoardOwnerResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if _, err := s.requireAdmin(ctx); err != nil {
		return nil, err
	}

	bi, err := s.repo.GetBoardIdentity(ctx, req.BoardId)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "board %d not found", req.BoardId)
		}
		return nil, status.Errorf(codes.Internal, "get board identity: %v", err)
	}
	if bi.Owner == nil {
		return nil, status.Errorf(codes.FailedPrecondition, "board %d is already unowned", req.BoardId)
	}

	previousOwnerID := bi.Owner.LeafLabUserID
	if err := s.repo.ClearBoardOwner(ctx, req.BoardId); err != nil {
		return nil, status.Errorf(codes.Internal, "clear board owner: %v", err)
	}

	s.logger.Info("board owner cleared", "board_id", req.BoardId, "previous_owner_leaflab_user_id", previousOwnerID)
	return &pb.ClearBoardOwnerResponse{}, nil
}

// ReleaseBoard ends the caller's ownership of a board and revokes its device
// credential. Owner only, with no admin bypass (admins use ClearBoardOwner).
func (s *LeafLabAPIServer) ReleaseBoard(ctx context.Context, req *pb.ReleaseBoardRequest) (*pb.ReleaseBoardResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.requireExistingBoard(ctx, req.BoardId); err != nil {
		return nil, err
	}
	callerUserID, err := s.authorizeBoardOwner(ctx, req.BoardId, "release the board")
	if err != nil {
		return nil, err
	}
	if err := s.repo.ReleaseBoard(ctx, req.BoardId, callerUserID); err != nil {
		if errors.Is(err, ErrNotBoardOwner) {
			return nil, status.Error(codes.PermissionDenied, "caller does not own this board")
		}
		s.logger.Error("release board failed", "board_id", req.BoardId, "error", err)
		return nil, status.Error(codes.Internal, "release board failed")
	}
	s.logger.Info("board released", "board_id", req.BoardId, "previous_owner_leaflab_user_id", callerUserID)
	return &pb.ReleaseBoardResponse{}, nil
}

// ListUsers returns every leaflab_user row, the admin reassign picker's
// candidate list (FR11, FR12). requireAdmin runs first, before any
// repository access (FR14). Never returns oidc_sub (NFR5) --
// LeafLabUserRow carries no such field to begin with, so there is nothing
// to strip here.
func (s *LeafLabAPIServer) ListUsers(ctx context.Context, _ *pb.ListUsersRequest) (*pb.ListUsersResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if _, err := s.requireAdmin(ctx); err != nil {
		return nil, err
	}

	rows, err := s.repo.ListUsers(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list users: %v", err)
	}

	users := make([]*pb.LeafLabUser, 0, len(rows))
	for _, r := range rows {
		users = append(users, &pb.LeafLabUser{
			LeaflabUserId:     r.LeafLabUserID,
			DisplayName:       r.DisplayName,
			PreferredUsername: r.PreferredUsername,
			Email:             r.Email,
		})
	}

	s.logger.Info("users listed", "count", len(users))
	return &pb.ListUsersResponse{Users: users}, nil
}

// -- M3 region lifecycle (FR1-FR3, FR5, NFR2) --------------------------------

// CreateRegion creates a region owned by the calling user from the moment it
// exists (FR1, NFR2), with an optional parent (0 = top-level), and writes
// the region's initial open region_parent_history row in the same
// transaction as the region row itself (FR1) -- every region has at least
// one open history row from the moment it exists, never only from its first
// re-parent.
//
// No cycle is possible at creation (nothing can point at a region that does
// not exist yet), so there is deliberately no cycle check on this path. The
// parent must be a region the caller can see (visibleRegion), so another
// user's region is codes.NotFound, the same as an unknown id. Nesting under
// one of your own regions creates a region you own and edits no one else's.
// No device round trip is involved or awaited (LB2/NFR1): this is a
// pure Postgres write, visible to the next read immediately.
func (s *LeafLabAPIServer) CreateRegion(ctx context.Context, req *pb.CreateRegionRequest) (*pb.CreateRegionResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	callerUserID, err := s.callerUserID(ctx)
	if err != nil {
		return nil, err
	}

	if err := validateRegionName(req.Name); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	var parentRegionID *int64
	if req.ParentRegionId != 0 {
		if err := s.authorizeRegionParent(ctx, req.ParentRegionId); err != nil {
			return nil, err
		}
		parentRegionID = &req.ParentRegionId
	}

	regionID, err := s.repo.CreateRegion(ctx, req.Name, parentRegionID, callerUserID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "create region: %v", err)
	}

	s.logger.Info("region created",
		"region_id", regionID,
		"name", req.Name,
		"parent_region_id", req.ParentRegionId,
		"leaflab_user_id", callerUserID)
	return &pb.CreateRegionResponse{RegionId: regionID}, nil
}

// RenameRegion renames a region (FR2): forward-looking only, since names are
// current-value with no history table (repository.RenameRegion's doc
// comment) -- past readings' attribution and display are unaffected.
// Existence is checked first, then authorizeRegionWrite (owner only; a
// region the caller does not own is NotFound, same as an unknown id), then
// validation, so a denied caller's request reaches no write. Pure Postgres
// write, no device round trip (LB2/NFR1).
func (s *LeafLabAPIServer) RenameRegion(ctx context.Context, req *pb.RenameRegionRequest) (*pb.RenameRegionResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	region, err := s.repo.GetRegionIdentity(ctx, req.RegionId)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "region %d not found", req.RegionId)
		}
		return nil, status.Errorf(codes.Internal, "get region identity: %v", err)
	}

	if err := s.authorizeRegionOwner(ctx, region, "rename a location"); err != nil {
		return nil, err
	}

	if err := validateRegionName(req.Name); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	if err := s.repo.RenameRegion(ctx, req.RegionId, req.Name); err != nil {
		return nil, status.Errorf(codes.Internal, "rename region: %v", err)
	}

	s.logger.Info("region renamed", "region_id", req.RegionId, "name", req.Name)
	return &pb.RenameRegionResponse{}, nil
}

// ReparentRegion changes a region's parent (FR3), including to no parent (0
// = top-level). SCD2 close-and-open on region_parent_history plus the
// region.parent_region_id mirror update happen in the repository's single
// transaction (repository.ReparentRegion's doc comment); the region's whole
// subtree moves with it by construction, and no descendant row is touched.
//
// Ordering: existence (NotFound) -> authorization (owner only; a region the
// caller does not own is NotFound) -> new parent visible to the caller
// (NotFound) -> cycle rejection (FR5, FailedPrecondition)
// -> write. Re-parenting a region under its own current parent (or
// re-parenting a top-level region to top-level) is refused like
// ReassignBoardOwner's reassign-to-current-owner: it would churn the history
// with a zero-length interval without changing anything. Pure Postgres
// write, no device round trip (LB2/NFR1); ownership is untouched by a
// re-parent.
func (s *LeafLabAPIServer) ReparentRegion(ctx context.Context, req *pb.ReparentRegionRequest) (*pb.ReparentRegionResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	region, err := s.repo.GetRegionIdentity(ctx, req.RegionId)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "region %d not found", req.RegionId)
		}
		return nil, status.Errorf(codes.Internal, "get region identity: %v", err)
	}

	if err := s.authorizeRegionOwner(ctx, region, "move a location"); err != nil {
		return nil, err
	}

	var newParentRegionID *int64
	if req.ParentRegionId != 0 {
		if _, err := s.visibleRegion(ctx, req.ParentRegionId); err != nil {
			return nil, err
		}
		newParentRegionID = &req.ParentRegionId
	}

	// FR5: parent = self, or any descendant, is an error rather than a
	// silent cycle. The ancestor walk is a single recursive CTE round trip
	// (repository.ReparentCreatesCycle's doc comment); it also catches the
	// parent = self case, since the walk's seed row is the parent itself.
	if newParentRegionID != nil {
		createsCycle, err := s.repo.ReparentCreatesCycle(ctx, req.RegionId, *newParentRegionID)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "check re-parent for cycle: %v", err)
		}
		if createsCycle {
			return nil, status.Errorf(codes.FailedPrecondition,
				"region %d cannot be re-parented under region %d: the new parent is the region itself or one of its descendants",
				req.RegionId, *newParentRegionID)
		}
		if region.ParentRegionID != nil && *region.ParentRegionID == *newParentRegionID {
			return nil, status.Errorf(codes.FailedPrecondition,
				"region %d is already a child of region %d", req.RegionId, *newParentRegionID)
		}
	} else if region.ParentRegionID == nil {
		return nil, status.Error(codes.FailedPrecondition, "region is already top-level")
	}

	if err := s.repo.ReparentRegion(ctx, req.RegionId, newParentRegionID); err != nil {
		return nil, status.Errorf(codes.Internal, "reparent region: %v", err)
	}

	s.logger.Info("region re-parented",
		"region_id", req.RegionId,
		"previous_parent_region_id", region.ParentRegionID,
		"new_parent_region_id", newParentRegionID)
	return &pb.ReparentRegionResponse{}, nil
}

// SetBoardRegion records, changes, or clears the region a board is
// physically located in (FR10). Bookkeeping only: the write touches only
// board.region_id (mirror) and board_region_history (SCD2 close-and-open,
// one transaction -- repository.SetBoardRegion) and never touches sensor
// placement (sensor.region_id / sensor_region_history) or reading
// attribution (FR10; readings snapshot sensor.region_id, never the board's).
//
// Owner or current household member (M17-07), via authorizeBoardWrite: an
// admin gets no bypass (FR
// 3920b43f). A recorded region must be one the caller owns (FR 5b4bd98a), or
// for a member one of the owner's locations shared with the household; a
// member never changes a hidden placement. Clearing has no region to check.
//
// Existence is checked first (GetBoardIdentity, NotFound on pgx.ErrNoRows),
// so an unknown board is distinguishable from an unowned one.
//
// No-op writes are refused rather than churned (FailedPrecondition):
// recording the region the board is already recorded in, or clearing when
// no region is recorded, would otherwise add a zero-length interval to
// board_region_history. Same no-op-refusal precedent as
// ReassignBoardOwner/ClearBoardOwner; SetBoardRegionResponse carries the
// post-write state either way, so the UI's FR11 nudge fires only when the
// recorded region actually changed.
//
// The response carries the board's sensors with their current placements,
// read after the write (ListSensorRegionsForBoard). Regions the caller does
// not own are blanked (region_id and region_name), and hidden sensors are
// omitted. The FR11 nudge lives in the UI (#2318): the system never moves a
// sensor automatically (FR10).
func (s *LeafLabAPIServer) SetBoardRegion(ctx context.Context, req *pb.SetBoardRegionRequest) (*pb.SetBoardRegionResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if _, err := s.repo.GetBoardIdentity(ctx, req.BoardId); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "board %d not found", req.BoardId)
		}
		return nil, status.Errorf(codes.Internal, "get board identity: %v", err)
	}

	callerUserID, err := s.authorizeBoardWrite(ctx, req.BoardId)
	if err != nil {
		return nil, err
	}

	if req.RegionId != nil {
		if err := s.authorizeBoardPlacementRegion(ctx, callerUserID, req.BoardId, *req.RegionId); err != nil {
			return nil, err
		}
	}
	defer s.lockBoardWrite(req.BoardId)()

	currentRegionID, _, err := s.repo.GetCurrentBoardRegion(ctx, req.BoardId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get current recorded region: %v", err)
	}
	if err := s.refuseHiddenMemberPlacement(ctx, callerUserID, req.BoardId, currentRegionID,
		"change the board's location while it is in a location not shared with the household"); err != nil {
		return nil, err
	}
	if req.RegionId == nil && currentRegionID == nil {
		return nil, status.Errorf(codes.FailedPrecondition, "board %d has no recorded region", req.BoardId)
	}
	if req.RegionId != nil && currentRegionID != nil && *req.RegionId == *currentRegionID {
		return nil, status.Errorf(codes.FailedPrecondition,
			"board %d is already recorded in region %d", req.BoardId, *req.RegionId)
	}

	if err := s.repo.SetBoardRegion(ctx, req.BoardId, req.RegionId); err != nil {
		return nil, status.Errorf(codes.Internal, "set board region: %v", err)
	}

	if err := s.recordBoardChange(ctx, boardPlacementChange(req.BoardId, currentRegionID, req.RegionId, callerUserID)); err != nil {
		return nil, err
	}

	// Post-write state for the response. GetCurrentBoardRegion cannot miss
	// here for a set (the row was just committed); a clear on a board that
	// genuinely had no region is refused above, so a nil result after a
	// successful call is exactly the cleared state.
	regionID, regionName, err := s.repo.GetCurrentBoardRegion(ctx, req.BoardId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read recorded region back: %v", err)
	}
	sensorRows, err := s.repo.ListSensorRegionsForBoard(ctx, req.BoardId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list sensor regions: %v", err)
	}
	ownedRegions, err := s.repo.ListVisibleRegions(ctx, callerUserID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list visible regions: %v", err)
	}
	hidden, err := s.repo.HiddenSensorIDs(ctx, callerUserID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list hidden sensors: %v", err)
	}

	if regionID != nil {
		if _, ok := ownedRegions[*regionID]; !ok {
			regionID, regionName = nil, ""
		}
	}

	sensors := make([]*pb.BoardSensorRegion, 0, len(sensorRows))
	for _, r := range sensorRows {
		if hidden[r.SensorID] {
			continue
		}
		sensorRegionID, sensorRegionName := r.RegionID, r.RegionName
		if sensorRegionID != nil {
			if _, ok := ownedRegions[*sensorRegionID]; !ok {
				sensorRegionID, sensorRegionName = nil, ""
			}
		}
		sensors = append(sensors, &pb.BoardSensorRegion{
			SensorId:   r.SensorID,
			SensorName: r.SensorName,
			RegionId:   sensorRegionID,
			RegionName: sensorRegionName,
		})
	}

	resp := &pb.SetBoardRegionResponse{
		BoardId:    req.BoardId,
		RegionId:   regionID,
		RegionName: regionName,
		Sensors:    sensors,
	}
	if req.RegionId != nil {
		s.logger.Info("board recorded region set",
			"board_id", req.BoardId, "region_id", *req.RegionId, "sensors", len(sensors))
	} else {
		s.logger.Info("board recorded region cleared",
			"board_id", req.BoardId, "previous_region_id", currentRegionID, "sensors", len(sensors))
	}
	return resp, nil
}

// -- M3 region tree view (FR6, #2316) ----------------------------------------

// GetRegionTree returns the region tree with drill-down (FR6): the whole
// forest (root_region_id = 0) or the subtree rooted at one region, each
// node carrying the count of sensors currently placed in that region only
// and the count placed in that region or any descendant -- both from
// CURRENT placement (open sensor_region_history rows) resolved over the
// CURRENT tree (v_region_path semantics; FR4 deliberately left that view
// untouched because this is a current-state, not historical, consumer).
//
// The tree holds only regions the caller owns, with paths and parents
// resolved through owned regions (visibleRegion's rules). Each node's sensor
// count is the caller's visible sensors placed in that region. A drill-down
// root the caller does not own is NotFound. Siblings are ordered
// alphabetically by name, and no live updates: the caller re-issues the RPC.
func (s *LeafLabAPIServer) GetRegionTree(ctx context.Context, req *pb.GetRegionTreeRequest) (*pb.GetRegionTreeResponse, error) {
	scope, err := s.sensorScopeFor(ctx)
	if err != nil {
		return nil, err
	}
	supportReq, supportActive, err := s.resolveSupportRead(ctx, scope.ReaderID)
	if err != nil {
		return nil, err
	}
	if req.RootRegionId != 0 {
		if _, ok := scope.regions[req.RootRegionId]; !ok {
			return nil, status.Errorf(codes.NotFound, "region %d not found", req.RootRegionId)
		}
	}
	// Locations shared with the caller's household are listed only with
	// include_shared or a named shared location (M17-05).
	includeShared := req.GetIncludeShared()
	rootShared := req.RootRegionId != 0 && scope.regions[req.RootRegionId].Shared
	sharedLeftOut, err := s.regionShareLeftOut(ctx, scope, req)
	if err != nil {
		return nil, err
	}

	sensorRows, err := s.visibleSensorRows(ctx, scope, nil)
	if err != nil {
		return nil, err
	}
	directCounts := make(map[int64]int64)
	for _, row := range sensorRows {
		if row.RegionID != nil {
			directCounts[*row.RegionID]++
		}
	}

	// Members are the owned regions in the requested subtree (the whole
	// owned forest for root 0). A member whose parent is not a member
	// becomes a top-level node, so a drill-down root is the single top node.
	nodes := make(map[int64]*pb.RegionTreeNode, len(scope.regions))
	var roots []*pb.RegionTreeNode
	for id, r := range scope.regions {
		if r.Shared && !includeShared && !rootShared {
			continue
		}
		if req.RootRegionId != 0 && !slices.Contains(r.PathIDs, req.RootRegionId) {
			continue
		}
		nodes[id] = &pb.RegionTreeNode{
			RegionId:             id,
			Name:                 r.Name,
			SensorCount:          directCounts[id],
			InclusiveSensorCount: directCounts[id], // seed; descendant counts folded in below
			OwnerDisplayName:     r.OwnerDisplayName,
			FullPath:             r.Path,
			AccessLevel:          string(r.AccessLevel),
		}
	}
	for id, node := range nodes {
		parent, ok := nodes[safeDeref(scope.regions[id].ParentID)]
		if !ok {
			roots = append(roots, node)
			continue
		}
		parent.Children = append(parent.Children, node)
	}
	sortTreeNodes(roots)

	// Inclusive counts: fold each subtree's total up into its parent,
	// bottom-up per sibling group. The seed above put each node's own
	// direct count in InclusiveSensorCount; the fold adds descendants'.
	var foldInclusive func(node *pb.RegionTreeNode)
	foldInclusive = func(node *pb.RegionTreeNode) {
		for _, child := range node.Children {
			foldInclusive(child)
			node.InclusiveSensorCount += child.InclusiveSensorCount
		}
	}
	for _, root := range roots {
		foldInclusive(root)
	}

	if strings.TrimSpace(req.NameQuery) != "" {
		matches := filterRegionTreeByName(nodes, req.NameQuery)
		if supportActive {
			views := make([]supportView, 0, len(matches))
			for _, m := range matches {
				views = append(views, supportView{Kind: SupportViewLocation, ItemID: m.RegionId, Name: m.Name})
			}
			if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
				return nil, err
			}
		}
		s.logger.Info("region tree filtered by name",
			"root_region_id", req.RootRegionId, "regions", len(nodes), "matches", len(matches))
		return &pb.GetRegionTreeResponse{Regions: matches, SharedLeftOut: sharedLeftOut}, nil
	}

	if supportActive {
		views := make([]supportView, 0, len(nodes))
		for _, n := range nodes {
			views = append(views, supportView{Kind: SupportViewLocation, ItemID: n.RegionId, Name: n.Name})
		}
		if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
			return nil, err
		}
	}
	s.logger.Info("region tree fetched",
		"root_region_id", req.RootRegionId, "regions", len(nodes), "roots", len(roots))
	return &pb.GetRegionTreeResponse{Regions: roots, SharedLeftOut: sharedLeftOut}, nil
}

// safeDeref returns *p, or 0 when p is nil -- a nil parent_region_id
// (top-level region) must not index the node map as key 0, which no real
// region occupies (region IDs are sequence-assigned positive integers).
func safeDeref(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// sortTreeNodes sorts each sibling group alphabetically by name (FR6),
// recursively.
func sortTreeNodes(nodes []*pb.RegionTreeNode) {
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })
	for _, n := range nodes {
		sortTreeNodes(n.Children)
	}
}
