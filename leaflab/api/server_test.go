package main

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/enrolment"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// TestReportingState is a table-driven test of reportingState as a pure
// function of (last-reading timestamp, now) — no database involved (see
// #1497's Testing section). It covers the boundary exactly at the
// threshold, just inside it, just outside it, and the no-reading-at-all
// case.
func TestReportingState(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name          string
		lastReadingAt *time.Time
		want          pb.ReportingState
	}{
		{
			name:          "no reading at all is never reported",
			lastReadingAt: nil,
			want:          pb.ReportingState_REPORTING_STATE_NEVER_REPORTED,
		},
		{
			name:          "just inside the threshold (9m59s ago) is reporting",
			lastReadingAt: timePtr(now.Add(-(reportingThreshold - time.Second))),
			want:          pb.ReportingState_REPORTING_STATE_REPORTING,
		},
		{
			name:          "exactly at the threshold (10m ago) is still reporting (inclusive boundary)",
			lastReadingAt: timePtr(now.Add(-reportingThreshold)),
			want:          pb.ReportingState_REPORTING_STATE_REPORTING,
		},
		{
			name:          "just outside the threshold (10m1s ago) is stale",
			lastReadingAt: timePtr(now.Add(-(reportingThreshold + time.Second))),
			want:          pb.ReportingState_REPORTING_STATE_STALE,
		},
		{
			name:          "long stale (30m ago) is stale",
			lastReadingAt: timePtr(now.Add(-30 * time.Minute)),
			want:          pb.ReportingState_REPORTING_STATE_STALE,
		},
		{
			name:          "a reading in the future (clock skew) is reporting",
			lastReadingAt: timePtr(now.Add(time.Minute)),
			want:          pb.ReportingState_REPORTING_STATE_REPORTING,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := reportingState(tt.lastReadingAt, now)
			if got != tt.want {
				t.Errorf("reportingState(%v, %v) = %v, want %v", tt.lastReadingAt, now, got, tt.want)
			}
		})
	}
}

func timePtr(t time.Time) *time.Time {
	return &t
}

// -- M2 ownership/authorization fence tests ----------------------------
//
// These call LeafLabAPIServer's methods directly against a fakeRepository/
// fakePublisher (no Postgres, no RabbitMQ), with caller identity injected
// via grpcauth.ContextWithClaims -- the same context shape the real OIDC
// interceptor (auth.go's selectiveUnaryInterceptor) would have set up by
// the time a handler runs, per grpcauth.ContextWithClaims's own doc
// comment. Interceptor-level behavior (rejecting a call with no claims at
// all) is covered separately in auth_test.go; what's under test here is
// authorizeBoardWrite and its callers once claims are already present.

// insertedConfig is one recorded InsertDeviceConfigNextVersion call.
type insertedConfig struct {
	boardID        int64
	configJSON     []byte
	resetSensorIDs []int64
}

// renamedBoard is one recorded fakeRepository.RenameBoard call.
type renamedBoard struct {
	boardID int64
	name    string
}

// publishedMessage is one recorded fakePublisher.Publish call.
type publishedMessage struct {
	exchange   string
	routingKey string
	body       interface{}
}

// fakeRepository is an in-memory repositoryStore double. Its zero value
// (via newFakeRepository) has no users, boards, or ownership rows -- every
// lookup miss returns found=false/ok=false, exactly like a fresh database
// would, so a test that forgets to seed a fixture fails as "not found"
// rather than panicking on a nil map.
type fakeRepository struct {
	sensorChanges []sensorChangeWrite
	boardChanges  []boardChangeRecord

	// users maps an OIDC subject to a leaflab_user_id. A subject absent
	// here has no leaflab_user row (LB1 -- leaflab-api never creates one).
	users map[string]int64
	// devices maps a device_id to its board_id.
	devices map[string]int64
	// owners maps a board_id to its current owner's leaflab_user_id. A
	// board_id absent here is unowned (no open board_owner_history row).
	owners map[int64]int64
	// admins is the set of leaflab_user_ids holding an open 'admin' grant --
	// a user_id absent (or present but false) here has no open admin grant,
	// exactly like a fresh leaflab_user_role table would report.
	admins map[int64]bool

	issuedCodes     []issuedCode
	enrolmentCodes  map[int64]EnrolmentCodeRow
	queuedOffers    []queuedOffer
	firmwareReports map[int64]FirmwareStatusRow
	devOfferCommits map[[2]int64]string // by board id and build
	// devOfferQueuedAt holds when each devOfferCommits entry was queued, by
	// board id and build; an absent key reads as the zero time.
	devOfferQueuedAt map[[2]int64]time.Time

	firmwareReleases map[int64]FirmwareReleaseRow
	approvals        []FirmwareApprovalRow
	// unpromoted holds release ids not promoted here; the rest are promoted.
	unpromoted  map[int64]bool
	approvalErr error

	insertedConfigs []insertedConfig
	nextVersion     int64

	// inventory and lastAccepted back ListSensorInventoryForBoard and
	// GetLatestAcceptedConfig respectively (FR8's compose inputs). Keyed by
	// board_id and device_id, matching the real Repository methods' own
	// keys. An absent key returns a nil slice/nil pointer, exactly like a
	// board with no sensors yet / no config ever pushed.
	inventory    map[int64][]configcompose.InventorySensor
	lastAccepted map[string]*configpb.DeviceConfig

	// renamedBoards records every RenameBoard(boardID, name) call, in
	// order, so a test can assert exactly what the repository received (or
	// that it received nothing at all on a denied/rejected attempt).
	renamedBoards []renamedBoard

	// Read-path fixtures, returned identically regardless of caller -- FR5
	// leaves reads unscoped by ownership, so these have no per-caller
	// variant to configure.
	boardsWithState []BoardWithReadingRow
	boardIdentity   map[int64]BoardIdentity
	sensorDetails   map[int64][]SensorDetailRow
	sensorExists    map[int64]bool
	sensorHistory   map[int64]*SensorReadingHistory

	// -- #1777: admin ownership screen (FR11-FR14) fixtures/recorders --

	// ownedBoards backs ListOwnedBoards's fixture (Testing criterion 3) --
	// populated directly rather than derived from owners/boardIdentity,
	// since ListOwnedBoards is a dedicated admin read with its own row
	// shape (OwnedBoardRow) independent of GetBoardIdentity's.
	ownedBoards []OwnedBoardRow
	// existingUsers is the set of leaflab_user_ids LeafLabUserExists
	// recognizes -- a user_id absent here is unknown, exactly like a fresh
	// leaflab_user table would report for ReassignBoardOwner's
	// unknown-new-owner check (Testing criterion 7).
	existingUsers map[int64]bool
	// userRows backs ListUsers's fixture (Testing criterion 10).
	userRows []LeafLabUserRow
	// reassignedOwners records every ReassignBoardOwner(boardID,
	// newOwnerUserID) call, in order -- proving a reassign issues exactly
	// one close-and-open (Testing criterion 4), and that a denied/rejected
	// attempt issues none at all (criteria 1, 2, 5, 6, 7).
	reassignedOwners []reassignedOwner
	// clearedOwners records every ClearBoardOwner(boardID) call, in order
	// -- proving a clear issues a close-with-no-open (Testing criterion 8),
	// and that a denied/rejected attempt issues none at all (criteria 1, 2,
	// 9).
	clearedOwners []int64
	// listOwnedBoardsCalls/listUsersCalls/getBoardIdentityCalls count calls
	// to their namesake methods -- unlike the write recorders above,
	// ListOwnedBoards/ListUsers/GetBoardIdentity have no state-mutating
	// side effect of their own to assert "untouched", so a denied caller's
	// "no repository read performed" (Testing criterion 1) is proven via
	// these counters staying at zero instead.
	listOwnedBoardsCalls  int
	listUsersCalls        int
	getBoardIdentityCalls int

	// sensorBoards maps a sensor_id to its owning board_id, backing
	// GetBoardIDForSensor -- a sensor_id absent here does not exist.
	sensorBoards map[int64]int64
	// renamedSensors records every successful RenameSensor call, in order --
	// tests assert on this to prove a refused rename (unauthorized, empty
	// name, or a name conflict) issues no write at all.
	renamedSensors []renamedSensor
	// renameConflictSensors marks sensor_ids whose RenameSensor call should
	// return ErrSensorNameConflict, standing in for a real Postgres 23505 on
	// sensor's UNIQUE(board_id, name) constraint (see repository.go's
	// ErrSensorNameConflict doc comment) without a real database.
	renameConflictSensors map[int64]bool

	// placedSensors records every successful PlaceSensor call, in order --
	// tests assert on this to prove a refused placement (unauthorized,
	// unknown sensor or region) issues no write at all.
	placedSensors []placedSensor
	// placeMissingRegions marks region_ids whose PlaceSensor call should
	// return ErrRegionNotFound, standing in for a region row that does not
	// exist (server.go maps it to codes.NotFound) without a real database.
	placeMissingRegions map[int64]bool

	// -- #2312: M3 region lifecycle (FR1-FR3, FR5) fixtures/recorders --

	// regions maps a region_id to its current-value identity -- the fake's
	// stand-in for the region table's name/parent_region_id/
	// owner_leaflab_user_id columns. A region_id absent here does not exist
	// (GetRegionIdentity returns pgx.ErrNoRows), exactly like a fresh
	// region table. The fake keeps ParentRegionID and OwnerLeaflabUserID in
	// sync on its own writes (Create/Reparent), mirroring the real
	// repository's invariant that the mirror column and the open history
	// row never diverge.
	regions map[int64]RegionIdentity
	// nextRegionID hands out region_ids for CreateRegion, BIGSERIAL-style.
	nextRegionID int64
	// createdRegions records every successful CreateRegion call, in order,
	// including the parent pointer and owner the repository received --
	// tests assert on this to prove the creating user became the owner
	// (FR1/NFR2) and that a denied call issues no write.
	createdRegions []createdRegion
	// renamedRegions records every successful RenameRegion call, in order.
	renamedRegions []renamedRegion
	// reparentedRegions records every successful ReparentRegion call, in
	// order -- proving a rejected re-parent (cycle, unknown parent, no-op)
	// issues no write at all, and an accepted one closes-and-opens exactly
	// one history row (the row bookkeeping itself is the real repository's
	// contract, covered against real Postgres by the integration tests).
	reparentedRegions []reparentedRegion
	// cycleCheckCalls counts ReparentCreatesCycle invocations -- a cycle-
	// free re-parent must still have consulted the walk (and a no-op
	// rejection must never have reached the repository at all).
	cycleCheckCalls int

	// -- #2315: SetBoardRegion (FR10 board recorded region) fixtures --

	// existingRegions is the set of region_ids RegionExists recognizes -- a
	// region_id absent here is unknown, standing in for a real region row
	// (the unknown-region check maps to codes.NotFound in server.go).
	existingRegions map[int64]bool
	// boardRegions maps a board_id to its currently recorded region_id
	// (the mirror board.region_id); a board_id absent here is unrecorded.
	boardRegions map[int64]int64
	// boardRegionNames maps a region_id to its display name, backing
	// GetCurrentBoardRegion's regionName return.
	boardRegionNames map[int64]string
	// sensorRegions backs ListSensorRegionsForBoard's fixture (the FR11
	// nudge snapshot), keyed by board_id.
	sensorRegions map[int64][]SensorRegionRow
	// setBoardRegionCalls records every successful SetBoardRegion call, in
	// order -- tests assert on this to prove a refused attempt (denied,
	// unknown region, or no-op) issues no write at all.
	setBoardRegionCalls []setBoardRegionCall

	// -- #2316: GetRegionTree (FR6) fixture --

	// regionTreeRows maps a root_region_id (0 = whole forest) to the rows
	// GetRegionTree returns for it.
	regionTreeRows map[int64][]RegionTreeRow

	// historyFrom maps a board_id to the start of its current owner's history
	// window. A board absent here has full history (zero HistoryFrom).
	historyFrom map[int64]time.Time
	// hiddenSensors is the set of sensor_ids HiddenSensorIDs reports.
	hiddenSensors map[int64]bool
}

// reassignedOwner is one recorded fakeRepository.ReassignBoardOwner call.
type reassignedOwner struct {
	boardID        int64
	newOwnerUserID int64
}

// renamedSensor is one recorded fakeRepository.RenameSensor call that
// actually wrote (a refused rename is never appended here).
type renamedSensor struct {
	sensorID int64
	name     string
}

// placedSensor is one recorded fakeRepository.PlaceSensor call that actually
// wrote (a refused placement is never appended here).
type placedSensor struct {
	sensorID int64
	regionID int64
}

// createdRegion is one recorded fakeRepository.CreateRegion call.
type createdRegion struct {
	name           string
	parentRegionID *int64
	ownerUserID    int64
}

// renamedRegion is one recorded fakeRepository.RenameRegion call.
type renamedRegion struct {
	regionID int64
	name     string
}

// reparentedRegion is one recorded fakeRepository.ReparentRegion call.
type reparentedRegion struct {
	regionID          int64
	newParentRegionID *int64
}

func newFakeRepository() *fakeRepository {
	return &fakeRepository{
		users:                 map[string]int64{},
		firmwareReports:       map[int64]FirmwareStatusRow{},
		firmwareReleases:      map[int64]FirmwareReleaseRow{},
		devices:               map[string]int64{},
		owners:                map[int64]int64{},
		admins:                map[int64]bool{},
		inventory:             map[int64][]configcompose.InventorySensor{},
		lastAccepted:          map[string]*configpb.DeviceConfig{},
		boardIdentity:         map[int64]BoardIdentity{},
		sensorDetails:         map[int64][]SensorDetailRow{},
		sensorExists:          map[int64]bool{},
		sensorHistory:         map[int64]*SensorReadingHistory{},
		existingUsers:         map[int64]bool{},
		sensorBoards:          map[int64]int64{},
		renameConflictSensors: map[int64]bool{},
		placeMissingRegions:   map[int64]bool{},
		regions:               map[int64]RegionIdentity{},
		existingRegions:       map[int64]bool{},
		boardRegions:          map[int64]int64{},
		boardRegionNames:      map[int64]string{},
		sensorRegions:         map[int64][]SensorRegionRow{},
		regionTreeRows:        map[int64][]RegionTreeRow{},
		historyFrom:           map[int64]time.Time{},
		hiddenSensors:         map[int64]bool{},
	}
}

func (f *fakeRepository) GetLeafLabUserIDBySub(_ context.Context, oidcSub string) (int64, bool, error) {
	id, ok := f.users[oidcSub]
	return id, ok, nil
}

func (f *fakeRepository) GetCurrentBoardOwner(_ context.Context, boardID int64) (int64, bool, error) {
	id, ok := f.owners[boardID]
	return id, ok, nil
}

func (f *fakeRepository) HasRole(_ context.Context, leaflabUserID int64, role string) (bool, error) {
	if role != adminRole {
		return false, nil
	}
	return f.admins[leaflabUserID], nil
}

func (f *fakeRepository) GetBoardIDForDeviceID(_ context.Context, deviceID string) (int64, bool, error) {
	id, ok := f.devices[deviceID]
	return id, ok, nil
}

func (f *fakeRepository) InsertDeviceConfigNextVersion(_ context.Context, boardID int64, configJSON []byte, resetSensorIDs []int64, _ []configcompose.DesiredChange, _ []int64) (int64, error) {
	f.nextVersion++
	f.insertedConfigs = append(f.insertedConfigs, insertedConfig{boardID: boardID, configJSON: configJSON, resetSensorIDs: resetSensorIDs})
	return f.nextVersion, nil
}

func (f *fakeRepository) GetLatestAcceptedConfig(_ context.Context, deviceID string) (*configpb.DeviceConfig, error) {
	return f.lastAccepted[deviceID], nil
}

func (f *fakeRepository) ListSensorInventoryForBoard(_ context.Context, boardID int64) ([]configcompose.InventorySensor, error) {
	return f.inventory[boardID], nil
}

// ListSensorConfigEvidenceForBoard derives evidence from f.inventory: each
// sensor's current name and wiring, with no name history.
func (f *fakeRepository) ListSensorConfigEvidenceForBoard(_ context.Context, boardID int64) ([]sensorConfigEvidence, error) {
	var out []sensorConfigEvidence
	for _, inv := range f.inventory[boardID] {
		out = append(out, sensorConfigEvidence{
			SensorID:    inv.SensorID,
			HasWiring:   true,
			Wiring:      inv,
			CurrentName: inv.Name,
			Names:       []string{inv.Name},
		})
	}
	return out, nil
}

func (f *fakeRepository) ListOpenChanges(_ context.Context, _ int64) ([]configcompose.DesiredChange, error) {
	return nil, nil
}

func (f *fakeRepository) ListHoldStates(_ context.Context, _ int64) (map[int64]configcompose.HoldState, error) {
	return nil, nil
}

func (f *fakeRepository) ListBoards(_ context.Context) ([]BoardRow, error) {
	return nil, nil
}

func (f *fakeRepository) ListBoardsWithState(_ context.Context) ([]BoardWithReadingRow, error) {
	return f.boardsWithState, nil
}

func (f *fakeRepository) GetBoardIdentity(_ context.Context, boardID int64) (BoardIdentity, error) {
	f.getBoardIdentityCalls++
	identity, ok := f.boardIdentity[boardID]
	if !ok {
		return BoardIdentity{}, pgx.ErrNoRows
	}
	return identity, nil
}

func (f *fakeRepository) RenameBoard(_ context.Context, boardID int64, name string) error {
	f.renamedBoards = append(f.renamedBoards, renamedBoard{boardID: boardID, name: name})
	return nil
}

func (f *fakeRepository) QueueDevOffer(_ context.Context, boardID, by int64, in DevOfferInput) (time.Time, error) {
	f.queuedOffers = append(f.queuedOffers, queuedOffer{boardID: boardID, by: by, in: in})
	return time.Now(), nil
}

func (f *fakeRepository) GetLatestFirmwareReport(_ context.Context, boardID int64) (FirmwareStatusRow, bool, error) {
	r, ok := f.firmwareReports[boardID]
	return r, ok, nil
}

func (f *fakeRepository) GetDevOfferCommit(_ context.Context, boardID, build int64) (string, error) {
	key := [2]int64{boardID, build}
	if !firmwareWindowSees(f, boardID, f.devOfferQueuedAt[key]) {
		return "", nil
	}
	return f.devOfferCommits[key], nil
}

// firmwareWindowSees mirrors the repository's owner-window predicate: a board
// with no historyFrom entry (or a zero one) is full-history and sees every
// row, and otherwise a row dated before the window is hidden.
func firmwareWindowSees(f *fakeRepository, boardID int64, at time.Time) bool {
	from, ok := f.historyFrom[boardID]
	return !ok || from.IsZero() || !at.Before(from)
}

func (f *fakeRepository) GetFirmwareRelease(_ context.Context, releaseID int64) (FirmwareReleaseRow, bool, error) {
	r, ok := f.firmwareReleases[releaseID]
	return r, ok, nil
}

func (f *fakeRepository) InsertFirmwareApproval(_ context.Context, boardID, releaseID, by int64) (FirmwareApprovalRow, error) {
	if f.approvalErr != nil {
		return FirmwareApprovalRow{}, f.approvalErr
	}
	row := FirmwareApprovalRow{BoardID: boardID, ReleaseID: releaseID, ApprovedBy: by, ApprovedAt: time.Now()}
	f.approvals = append(f.approvals, row)
	return row, nil
}

func (f *fakeRepository) ListLatestFirmwareReports(_ context.Context, boardIDs []int64) (map[int64]FirmwareStatusRow, error) {
	out := map[int64]FirmwareStatusRow{}
	for _, id := range boardIDs {
		if r, ok := f.firmwareReports[id]; ok {
			out[id] = r
		}
	}
	return out, nil
}

// An approval with no state is one InsertFirmwareApproval left pending.
func (f *fakeRepository) ListFirmwareApprovalsInEffect(_ context.Context, boardIDs []int64) ([]FirmwareApprovalRow, error) {
	var out []FirmwareApprovalRow
	for _, a := range f.approvals {
		if slices.Contains(boardIDs, a.BoardID) && (a.State == "" || a.State == "pending" || a.State == "installed") &&
			firmwareWindowSees(f, a.BoardID, a.ApprovedAt) {
			out = append(out, a)
		}
	}
	return out, nil
}

// GetPendingFirmwareApproval returns the board's last recorded approval within
// its history window.
func (f *fakeRepository) GetPendingFirmwareApproval(_ context.Context, boardID int64) (FirmwareApprovalRow, bool, error) {
	for i := len(f.approvals) - 1; i >= 0; i-- {
		if f.approvals[i].BoardID == boardID && firmwareWindowSees(f, boardID, f.approvals[i].ApprovedAt) {
			return f.approvals[i], true, nil
		}
	}
	return FirmwareApprovalRow{}, false, nil
}

func (f *fakeRepository) IsFirmwareReleasePromoted(_ context.Context, releaseID int64) (bool, error) {
	return !f.unpromoted[releaseID], nil
}

func (f *fakeRepository) ListPublishedFirmwareReleases(_ context.Context, hardwareTarget string, promotedOnly bool) ([]FirmwareReleaseRow, error) {
	var out []FirmwareReleaseRow
	for _, r := range f.firmwareReleases {
		if r.HardwareTarget == hardwareTarget && r.WithdrawnAt == nil && !(promotedOnly && f.unpromoted[r.ReleaseID]) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b FirmwareReleaseRow) int { return cmp.Compare(b.BuildNumber, a.BuildNumber) })
	return out, nil
}

func (f *fakeRepository) ListBoardFirmwareHistory(_ context.Context, boardID int64, hardwareTarget string) ([]BoardReleaseRow, error) {
	var out []BoardReleaseRow
	for _, r := range f.firmwareReleases {
		if r.HardwareTarget != hardwareTarget {
			continue
		}
		row := BoardReleaseRow{FirmwareReleaseRow: r, Promoted: !f.unpromoted[r.ReleaseID]}
		for _, a := range f.approvals {
			if a.BoardID == boardID && a.ReleaseID == r.ReleaseID && firmwareWindowSees(f, boardID, a.ApprovedAt) {
				state := a.State
				if state == "" {
					state = "pending"
				}
				row.ApprovalState = &state
			}
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b BoardReleaseRow) int { return cmp.Compare(b.BuildNumber, a.BuildNumber) })
	return out, nil
}

type queuedOffer struct {
	boardID, by int64
	in          DevOfferInput
}

func (f *fakeRepository) ListBoardSensorHistory(context.Context, int64) (map[int64]SensorHistory, error) {
	return nil, nil
}

func (f *fakeRepository) ListSensorDetailsForBoard(_ context.Context, boardID int64) ([]SensorDetailRow, error) {
	return f.sensorDetails[boardID], nil
}

func (f *fakeRepository) SensorExists(_ context.Context, sensorID int64) (bool, error) {
	return f.sensorExists[sensorID], nil
}

func (f *fakeRepository) GetSensorReadingHistory(_ context.Context, sensorID int64, _, _ time.Time) (*SensorReadingHistory, error) {
	h, ok := f.sensorHistory[sensorID]
	if !ok {
		return &SensorReadingHistory{}, nil
	}
	return h, nil
}

// -- #1777: admin ownership screen (FR11-FR14) repositoryStore methods --

// ListOwnedBoards returns the ownedBoards fixture verbatim -- see its field
// doc comment.
func (f *fakeRepository) ListOwnedBoards(_ context.Context) ([]OwnedBoardRow, error) {
	f.listOwnedBoardsCalls++
	return f.ownedBoards, nil
}

// ReassignBoardOwner records the call (reassignedOwners) and updates
// f.owners so a subsequent GetCurrentBoardOwner call against the
// fake reflects the new owner -- mirroring the production
// mutate-and-record shape above. server.go's ReassignBoardOwner RPC is
// responsible for the unowned-board, reassign-to-current-owner, and
// unknown-user checks before ever calling this (via GetBoardIdentity/
// LeafLabUserExists) -- this fake, like the real Repository method,
// performs the write unconditionally.
func (f *fakeRepository) ReassignBoardOwner(_ context.Context, boardID, newOwnerUserID int64) error {
	f.reassignedOwners = append(f.reassignedOwners, reassignedOwner{boardID: boardID, newOwnerUserID: newOwnerUserID})
	f.owners[boardID] = newOwnerUserID
	return nil
}

func (f *fakeRepository) ReleaseBoard(_ context.Context, boardID, _ int64) error {
	delete(f.owners, boardID)
	return nil
}

// ClearBoardOwner records the call (clearedOwners) and removes boardID from
// f.owners -- after this, GetCurrentBoardOwner/authorizeBoardWrite see the
// board as unowned, exactly like the production "absent key = unowned"
// convention (FR13 -> FR6 -> FR1 continuity, proven for real against
// Postgres by the integration test).
func (f *fakeRepository) ClearBoardOwner(_ context.Context, boardID int64) error {
	f.clearedOwners = append(f.clearedOwners, boardID)
	delete(f.owners, boardID)
	return nil
}

// LeafLabUserExists reports membership in existingUsers -- a user_id absent
// there is unknown, exactly like a fresh leaflab_user table would report.
func (f *fakeRepository) LeafLabUserExists(_ context.Context, leaflabUserID int64) (bool, error) {
	return f.existingUsers[leaflabUserID], nil
}

// ListUsers returns the userRows fixture verbatim -- see its field doc
// comment.
func (f *fakeRepository) ListUsers(_ context.Context) ([]LeafLabUserRow, error) {
	f.listUsersCalls++
	return f.userRows, nil
}

func (f *fakeRepository) GetBoardIDForSensor(_ context.Context, sensorID int64) (int64, bool, error) {
	id, ok := f.sensorBoards[sensorID]
	return id, ok, nil
}

// RenameSensor mirrors production RenameSensor's ErrSensorNameConflict
// contract closely enough for the unit-level FR4 tests: a sensor_id marked
// in renameConflictSensors refuses with no write, exactly like a real
// 23505 unique-violation would.
func (f *fakeRepository) GetBoardDeviceID(_ context.Context, boardID int64) (string, error) {
	for deviceID, id := range f.devices {
		if id == boardID {
			return deviceID, nil
		}
	}
	return "", nil
}

func (f *fakeRepository) RenameSensor(_ context.Context, sensorID int64, name string, _ []int64) error {
	if f.renameConflictSensors[sensorID] {
		return ErrSensorNameConflict
	}
	f.renamedSensors = append(f.renamedSensors, renamedSensor{sensorID: sensorID, name: name})
	return nil
}

// PlaceSensor mirrors production PlaceSensor's ErrRegionNotFound contract:
// a region_id marked in placeMissingRegions refuses with no write, exactly
// like a real missing region row would.
func (f *fakeRepository) PlaceSensor(_ context.Context, sensorID, regionID int64) error {
	if f.placeMissingRegions[regionID] {
		return ErrRegionNotFound
	}
	f.placedSensors = append(f.placedSensors, placedSensor{sensorID: sensorID, regionID: regionID})
	return nil
}

// -- #2312: M3 region lifecycle (FR1-FR3, FR5) repositoryStore methods --
// The fake mirrors the real Repository's per-method contracts at unit-test
// fidelity: GetRegionIdentity's pgx.ErrNoRows for unknown ids, CreateRegion's
// transactional region-row-plus-initial-history-row shape (collapsed here to
// one map write, since the fake has no separate history table to diverge
// from), and unconditional writes for Rename/Reparent (the handlers own
// every existence/cycle check before calling them, exactly like the real
// methods).

func (f *fakeRepository) GetRegionIdentity(_ context.Context, regionID int64) (RegionIdentity, error) {
	region, ok := f.regions[regionID]
	if !ok {
		return RegionIdentity{}, pgx.ErrNoRows
	}
	region.RegionID = regionID
	return region, nil
}

func (f *fakeRepository) CreateRegion(_ context.Context, name string, parentRegionID *int64, ownerUserID int64) (int64, error) {
	f.nextRegionID++
	regionID := f.nextRegionID
	ownerID := ownerUserID
	f.regions[regionID] = RegionIdentity{Name: name, ParentRegionID: parentRegionID, OwnerLeaflabUserID: &ownerID}
	f.createdRegions = append(f.createdRegions, createdRegion{name: name, parentRegionID: parentRegionID, ownerUserID: ownerUserID})
	return regionID, nil
}

func (f *fakeRepository) RenameRegion(_ context.Context, regionID int64, name string) error {
	f.renamedRegions = append(f.renamedRegions, renamedRegion{regionID: regionID, name: name})
	if region, ok := f.regions[regionID]; ok {
		region.Name = name
		f.regions[regionID] = region
	}
	return nil
}

func (f *fakeRepository) ReparentRegion(_ context.Context, regionID int64, newParentRegionID *int64) error {
	f.reparentedRegions = append(f.reparentedRegions, reparentedRegion{regionID: regionID, newParentRegionID: newParentRegionID})
	if region, ok := f.regions[regionID]; ok {
		region.ParentRegionID = newParentRegionID
		f.regions[regionID] = region
	}
	return nil
}

func (f *fakeRepository) ReparentCreatesCycle(_ context.Context, regionID, newParentRegionID int64) (bool, error) {
	f.cycleCheckCalls++
	// Walk the fake's current mirror pointers upward from the prospective
	// parent -- the same walk the real repository's recursive CTE performs
	// against region.parent_region_id.
	cur := newParentRegionID
	for depth := 0; depth < 1000; depth++ {
		if cur == regionID {
			return true, nil
		}
		region, ok := f.regions[cur]
		if !ok {
			return false, nil
		}
		if region.ParentRegionID == nil {
			return false, nil
		}
		cur = *region.ParentRegionID
	}
	return false, nil
}

// -- #2315: SetBoardRegion (FR10 board recorded region) stubs ----------------

// boardRegions maps a board_id to its recorded region (the mirror-column
// stand-in). A board_id absent here has no recorded region -- the absence of
// an open board_region_history row.
func (f *fakeRepository) RegionExists(_ context.Context, regionID int64) (bool, error) {
	return f.existingRegions[regionID], nil
}

func (f *fakeRepository) GetCurrentBoardRegion(_ context.Context, boardID int64) (*int64, string, error) {
	id, ok := f.boardRegions[boardID]
	if !ok {
		return nil, "", nil
	}
	return &id, f.boardRegionNames[id], nil
}

// setBoardRegionCall is one recorded fakeRepository.SetBoardRegion call
// that actually wrote -- a refused attempt (unauthorized, unknown region,
// or a no-op refusal) is never appended here, so tests can prove FR10's
// "no sensor placement writes" at the repository boundary.
type setBoardRegionCall struct {
	boardID  int64
	regionID *int64
}

func (f *fakeRepository) SetBoardRegion(_ context.Context, boardID int64, regionID *int64) error {
	if regionID != nil {
		id := *regionID
		f.boardRegions[boardID] = id
	} else {
		delete(f.boardRegions, boardID)
	}
	f.setBoardRegionCalls = append(f.setBoardRegionCalls, setBoardRegionCall{boardID: boardID, regionID: regionID})
	return nil
}

func (f *fakeRepository) ListSensorRegionsForBoard(_ context.Context, boardID int64) ([]SensorRegionRow, error) {
	return f.sensorRegions[boardID], nil
}

// -- #2316: GetRegionTree (FR6 region tree view) stub -------------------------

// regionTreeRows backs GetRegionTree's fixture: the exact rows a real
// Repository.GetRegionTree call would return (unordered, direct counts
// only) for a given root_region_id (0 = whole forest). A root_region_id
// absent here returns pgx.ErrNoRows at unit-test fidelity only when the
// test also expects the handler's GetRegionIdentity existence check to
// fire first -- the handler checks existence before calling this, so the
// fake mirrors the real method's shape without re-implementing the CTE.
func (f *fakeRepository) GetRegionTree(_ context.Context, rootRegionID int64) ([]RegionTreeRow, error) {
	return f.regionTreeRows[rootRegionID], nil
}

// -- M12a: visibility helpers (visibility.go) repositoryStore methods ---------

// Access mirrors the real owner-only access rule against the fake fixtures.
func (f *fakeRepository) Access(_ context.Context, userID int64, thing Thing) (AccessAnswer, error) {
	ans := AccessAnswer{UserID: userID, Thing: thing, Level: AccessNone}
	if userID == 0 {
		return ans, nil
	}
	ownerAnswer := func(thing Thing, from time.Time) AccessAnswer {
		a := AccessAnswer{
			UserID: userID, Thing: thing, MaySee: true, MayChange: true,
			Level: AccessChange, Disclose: allFieldClasses(),
			Grant: &GrantRef{Kind: GrantOwner},
		}
		if !from.IsZero() {
			a.Earliest = from
			a.ReadingLimit = &ReadingLimit{From: from}
		}
		return a
	}
	switch thing.Kind {
	case ThingBoard:
		if owner, ok := f.owners[thing.ID]; ok && owner == userID {
			return ownerAnswer(thing, f.historyFrom[thing.ID]), nil
		}
	case ThingSensor:
		boardID, ok := f.sensorBoards[thing.ID]
		if !ok || f.hiddenSensors[thing.ID] {
			return ans, nil
		}
		if owner, ok := f.owners[boardID]; ok && owner == userID {
			return ownerAnswer(thing, f.historyFrom[boardID]), nil
		}
	case ThingRegion:
		if region, ok := f.regions[thing.ID]; ok && region.OwnerLeaflabUserID != nil && *region.OwnerLeaflabUserID == userID {
			return ownerAnswer(thing, time.Time{}), nil
		}
	}
	return ans, nil
}

// ListVisibleBoards derives the owned boards from f.owners, with HistoryFrom
// taken from f.historyFrom (zero when absent).
func (f *fakeRepository) ListVisibleBoards(_ context.Context, userID int64) (map[int64]VisibleBoard, error) {
	out := map[int64]VisibleBoard{}
	if userID == 0 {
		return out, nil
	}
	for boardID, owner := range f.owners {
		if owner != userID {
			continue
		}
		v := VisibleBoard{BoardID: boardID, HistoryFrom: f.historyFrom[boardID]}
		for deviceID, id := range f.devices {
			if id == boardID {
				v.DeviceID = deviceID
			}
		}
		out[boardID] = v
	}
	return out, nil
}

// ListVisibleRegions derives the owned regions from f.regions and resolves
// their paths with the same builder the real repository uses.
func (f *fakeRepository) ListVisibleRegions(_ context.Context, userID int64) (map[int64]VisibleRegion, error) {
	if userID == 0 {
		return map[int64]VisibleRegion{}, nil
	}
	var owned []ownedRegionRow
	for regionID, r := range f.regions {
		if r.OwnerLeaflabUserID == nil || *r.OwnerLeaflabUserID != userID {
			continue
		}
		owned = append(owned, ownedRegionRow{RegionID: regionID, Name: r.Name, ParentID: r.ParentRegionID})
	}
	return buildVisibleRegions(owned), nil
}

// HiddenSensorIDs returns the f.hiddenSensors fixture for any non-zero caller.
func (f *fakeRepository) ListVisibleSensors(_ context.Context, _ int64) (map[int64]VisibleSensor, error) {
	return map[int64]VisibleSensor{}, nil
}

func (f *fakeRepository) HiddenSensorIDs(_ context.Context, userID int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if userID == 0 {
		return out, nil
	}
	for id := range f.hiddenSensors {
		out[id] = true
	}
	return out, nil
}

// CreateEnrolmentCode records the issue and returns a fixed fake code.
func (f *fakeRepository) CreateEnrolmentCode(_ context.Context, kind string, issuerUserID int64, boardID *int64) (enrolment.Issued, error) {
	f.issuedCodes = append(f.issuedCodes, issuedCode{kind: kind, issuer: issuerUserID, boardID: boardID})
	return enrolment.Issued{ID: int64(len(f.issuedCodes)), Code: fakeEnrolmentCode, ExpiresAt: time.Now().Add(15 * time.Minute)}, nil
}

const fakeEnrolmentCode = "ABCDE-FGHJK"

// GetEnrolmentCode serves enrolmentCodes to the user who issued the code.
func (f *fakeRepository) GetEnrolmentCode(_ context.Context, codeID, issuerUserID int64) (EnrolmentCodeRow, bool, error) {
	if i := codeID - 1; i < 0 || i >= int64(len(f.issuedCodes)) || f.issuedCodes[i].issuer != issuerUserID {
		return EnrolmentCodeRow{}, false, nil
	}
	return f.enrolmentCodes[codeID], true, nil
}

type issuedCode struct {
	kind    string
	issuer  int64
	boardID *int64
}

// fakePublisher is an in-memory configPublisher double: Publish always
// succeeds and records every call so tests can assert a denied write
// published nothing.
type fakePublisher struct {
	published []publishedMessage
}

func (f *fakePublisher) Publish(_ context.Context, exchange, routingKey string, body interface{}) error {
	f.published = append(f.published, publishedMessage{exchange: exchange, routingKey: routingKey, body: body})
	return nil
}

func newOwnershipTestServer(repo *fakeRepository, pub *fakePublisher) *LeafLabAPIServer {
	return NewLeafLabAPIServer(repo, pub, slog.Default())
}

// claimsCtx returns a context carrying grpcauth.Claims for subject, exactly
// as the real interceptor would have set it up before a fenced handler runs
// (see grpcauth.ContextWithClaims's doc comment).
func claimsCtx(subject string, roles ...string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: subject, Roles: roles})
}

// TestPushDeviceConfig_Owner_Succeeds is Testing criterion 2: the board's
// current owner can push a config to it.
func TestPushDeviceConfig_Owner_Succeeds(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.devices["device-a"] = 100
	repo.owners[100] = 1
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	resp, err := srv.PushDeviceConfig(claimsCtx("owner-sub"), &pb.PushDeviceConfigRequest{DeviceId: "device-a"})
	require.NoError(t, err)
	assert.Equal(t, uint64(1), resp.Version)
	assert.Len(t, repo.insertedConfigs, 1)
	assert.Len(t, pub.published, 1)
}

// TestPushDeviceConfig_NonOwner_PermissionDenied is Testing criterion 3: an
// authenticated caller who is not the board's owner is denied, and the
// write never reaches the DB or the publisher.
func TestPushDeviceConfig_NonOwner_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.users["other-sub"] = 2
	repo.devices["device-a"] = 100
	repo.owners[100] = 1
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	_, err := srv.PushDeviceConfig(claimsCtx("other-sub"), &pb.PushDeviceConfigRequest{DeviceId: "device-a"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Empty(t, repo.insertedConfigs)
	assert.Empty(t, pub.published)
}

// TestPushDeviceConfig_UnownedBoard_PermissionDenied is Testing criterion 4
// (FR6): an unowned board accepts no write from any signed-in caller.
func TestPushDeviceConfig_UnownedBoard_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["some-sub"] = 1
	repo.devices["device-a"] = 100
	// No repo.owners[100] entry -- unowned.
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	_, err := srv.PushDeviceConfig(claimsCtx("some-sub"), &pb.PushDeviceConfigRequest{DeviceId: "device-a"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Empty(t, repo.insertedConfigs)
	assert.Empty(t, pub.published)
}

// TestPushDeviceConfig_UnknownDeviceID_NotFound is Testing criterion 5: an
// unknown device_id is codes.NotFound and creates no board row (no more
// GetOrCreateBoard on this path).
func TestPushDeviceConfig_UnknownDeviceID_NotFound(t *testing.T) {
	repo := newFakeRepository()
	repo.users["some-sub"] = 1
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	_, err := srv.PushDeviceConfig(claimsCtx("some-sub"), &pb.PushDeviceConfigRequest{DeviceId: "unknown-device"})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.devices, "must not create a board row for an unknown device_id")
	assert.Empty(t, repo.insertedConfigs)
	assert.Empty(t, pub.published)
}

// TestPushDeviceConfig_NoLeafLabUserForSubject_PermissionDenied is Testing
// criterion 6 (LB1): an authenticated caller whose subject has no
// leaflab_user row is denied, and none is created as a side effect.
func TestPushDeviceConfig_NoLeafLabUserForSubject_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.devices["device-a"] = 100
	repo.owners[100] = 1
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	ctx := claimsCtx("unregistered-sub")
	_, err := srv.PushDeviceConfig(ctx, &pb.PushDeviceConfigRequest{DeviceId: "device-a"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))

	_, found, _ := repo.GetLeafLabUserIDBySub(ctx, "unregistered-sub")
	assert.False(t, found, "leaflab-api must never create a leaflab_user row (LB1)")
	assert.Empty(t, repo.insertedConfigs)
	assert.Empty(t, pub.published)
}

// TestPushDeviceConfig_AdminRole_NoBypass_PermissionDenied is Testing
// criterion 7 (FR5): holding the admin role grants no write access to a
// board the caller does not own -- authorizeBoardWrite consults no role
// information at all.
func TestPushDeviceConfig_AdminRole_NoBypass_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 1
	repo.users["owner-sub"] = 2
	repo.devices["device-a"] = 100
	repo.owners[100] = 2 // owned by someone else
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	_, err := srv.PushDeviceConfig(claimsCtx("admin-sub", "admin"), &pb.PushDeviceConfigRequest{DeviceId: "device-a"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Empty(t, repo.insertedConfigs)
	assert.Empty(t, pub.published)
}

// -- FR8 composition fixture builders ----------------------------------------
//
// Small local copies of leaflab/configcompose's own test builders
// (inv/cfg/nameOverride/indexByI2CAddress) -- these tests exercise
// PushDeviceConfig's handler-level wiring to ComposeDesiredSensors, not the
// pure composition function itself (that is
// leaflab/configcompose/configcompose_test.go's job), so they need the same
// small fixtures but in this package.

// noMux is a sensor directly on the root I2C bus -- see
// leaflab/configcompose/configcompose_test.go's own noMux for why an empty
// mux_path is enough for these fixtures.
var noMux []*configpb.MuxHop

func inv(i2cAddr uint32, name string, regionID *int64) configcompose.InventorySensor {
	return configcompose.InventorySensor{
		SensorID:   int64(i2cAddr),
		Name:       name,
		Unit:       "°C",
		MuxPath:    noMux,
		I2CAddress: i2cAddr,
		RegionID:   regionID,
	}
}

func cfg(i2cAddr uint32, name string) *configpb.SensorConfig {
	return &configpb.SensorConfig{
		MuxPath:    noMux,
		I2CAddress: i2cAddr,
		Name:       name,
	}
}

// nameOverride is a sparse override that sets only Name -- the shape a
// caller sends to rename one sensor without touching its other fields.
func nameOverride(i2cAddr uint32, name string) *configpb.SensorConfig {
	return &configpb.SensorConfig{
		MuxPath:    noMux,
		I2CAddress: i2cAddr,
		Name:       name,
	}
}

// indexByI2CAddress indexes a composed sensor list by i2c_address for
// assertions that care about one specific sensor's fields rather than
// output order.
func indexByI2CAddress(sensors []*configpb.SensorConfig) map[uint32]*configpb.SensorConfig {
	out := make(map[uint32]*configpb.SensorConfig, len(sensors))
	for _, s := range sensors {
		out[s.GetI2CAddress()] = s
	}
	return out
}

// TestPushDeviceConfig_PublishesComposedList_NotRawRequest is Testing
// criterion 8 (FR8): PushDeviceConfig publishes the board's full composed
// sensor list, not exactly req.Sensors -- a push that names only one sensor
// must not drop the board's other sensors from the wire payload.
func TestPushDeviceConfig_PublishesComposedList_NotRawRequest(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.devices["device-a"] = 100
	repo.owners[100] = 1
	repo.lastAccepted["device-a"] = &configpb.DeviceConfig{
		DeviceId: "device-a",
		Sensors: []*configpb.SensorConfig{
			cfg(0x10, "topsoil"),
			cfg(0x11, "canopy"),
		},
	}
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	_, err := srv.PushDeviceConfig(claimsCtx("owner-sub"), &pb.PushDeviceConfigRequest{
		DeviceId: "device-a",
		Sensors:  []*configpb.SensorConfig{nameOverride(0x11, "canopy_renamed")},
	})
	require.NoError(t, err)
	require.Len(t, pub.published, 1)

	published := &configpb.DeviceConfig{}
	require.NoError(t, proto.Unmarshal(pub.published[0].body.([]byte), published))

	require.Len(t, published.GetSensors(), 2, "the untouched sensor 0x10 must survive the push, not be dropped in favor of only the caller's supplied entry")
	byAddr := indexByI2CAddress(published.GetSensors())
	assert.Equal(t, "topsoil", byAddr[0x10].GetName())
	assert.Equal(t, "canopy_renamed", byAddr[0x11].GetName())
}

// TestPushDeviceConfig_RecordedRowMatchesPublishedPayload is Testing
// criterion 9: the device_config row inserted (InsertDeviceConfigNextVersion's
// configJSON argument) and the payload actually published to MQTT carry the
// same sensor list -- the recorded row is not silently out of sync with
// what the device receives.
func TestPushDeviceConfig_RecordedRowMatchesPublishedPayload(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.devices["device-a"] = 100
	repo.owners[100] = 1
	repo.inventory[100] = []configcompose.InventorySensor{inv(0x20, "root", nil)}
	repo.lastAccepted["device-a"] = &configpb.DeviceConfig{
		DeviceId: "device-a",
		Sensors:  []*configpb.SensorConfig{cfg(0x10, "topsoil")},
	}
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	_, err := srv.PushDeviceConfig(claimsCtx("owner-sub"), &pb.PushDeviceConfigRequest{
		DeviceId: "device-a",
		Sensors:  []*configpb.SensorConfig{nameOverride(0x10, "topsoil_renamed")},
	})
	require.NoError(t, err)
	require.Len(t, repo.insertedConfigs, 1)
	require.Len(t, pub.published, 1)

	recorded := &configpb.DeviceConfig{}
	require.NoError(t, protojson.Unmarshal(repo.insertedConfigs[0].configJSON, recorded))
	published := &configpb.DeviceConfig{}
	require.NoError(t, proto.Unmarshal(pub.published[0].body.([]byte), published))

	require.Len(t, recorded.GetSensors(), 2)
	require.Len(t, published.GetSensors(), 2)
	recordedByAddr := indexByI2CAddress(recorded.GetSensors())
	publishedByAddr := indexByI2CAddress(published.GetSensors())
	for _, addr := range []uint32{0x10, 0x20} {
		assert.True(t, proto.Equal(recordedByAddr[addr], publishedByAddr[addr]),
			"recorded row and published payload must carry the same sensor entry for 0x%x", addr)
	}
}

// -- #1775: requireAdmin (FR14 server-side gate) tests ---------------------
//
// These are the same shape as the authorizeBoardWrite fence tests above:
// LeafLabAPIServer.requireAdmin called directly against fakeRepository, with
// caller identity injected via claimsCtx. requireAdmin is not wired to any
// RPC yet (ListOwnedBoards/ReassignBoardOwner/ClearBoardOwner/ListUsers are
// still Unimplemented stubs per #1760), so it is exercised directly rather
// than through a handler -- exactly how #1763's callerUserID/
// authorizeBoardWrite were proven before PushDeviceConfig existed.

// TestRequireAdmin_NoClaims_Unauthenticated is Testing criterion 1: no
// grpcauth.Claims in ctx at all yields codes.Unauthenticated.
func TestRequireAdmin_NoClaims_Unauthenticated(t *testing.T) {
	repo := newFakeRepository()
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.requireAdmin(context.Background())
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
}

// TestRequireAdmin_NoLeafLabUserRow_PermissionDenied is Testing criterion 2:
// a signed-in caller (claims present) whose subject resolves to no
// leaflab_user row is denied, same as callerUserID's own contract (LB1).
func TestRequireAdmin_NoLeafLabUserRow_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.requireAdmin(claimsCtx("unregistered-sub"))
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

// TestRequireAdmin_NoOpenAdminGrant_PermissionDenied is Testing criterion 3:
// a signed-in caller with a leaflab_user row but no open 'admin' grant is
// denied.
func TestRequireAdmin_NoOpenAdminGrant_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["plain-sub"] = 1
	// No repo.admins[1] entry -- no open admin grant, exactly like a fresh
	// leaflab_user_role table.
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.requireAdmin(claimsCtx("plain-sub"))
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

// TestRequireAdmin_OpenAdminGrant_Succeeds is Testing criterion 4: a caller
// holding an open 'admin' grant is let through, and requireAdmin returns
// their resolved leaflab_user_id.
func TestRequireAdmin_OpenAdminGrant_Succeeds(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 7
	repo.admins[7] = true
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	gotID, err := srv.requireAdmin(claimsCtx("admin-sub"))
	require.NoError(t, err)
	assert.Equal(t, int64(7), gotID)
}

// TestRequireAdmin_ClosedAdminGrant_PermissionDenied is Testing criterion 5:
// a user whose admin grant has been closed (valid_to set) is denied -- the
// closed row does not count. HasRole's real-Postgres contract is that a
// closed row never satisfies `valid_to IS NULL` (proven against real
// Postgres by TestGrantRevokeGrant_HasRoleTrueOnlyWhileOpen in
// repository_integration_test.go); at the fakeRepository level that same
// contract collapses to "not present/false in admins", which is exactly
// what a revoke leaves behind here -- grant then revoke, then assert denial.
func TestRequireAdmin_ClosedAdminGrant_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["formerly-admin-sub"] = 3
	repo.admins[3] = true  // grant...
	delete(repo.admins, 3) // ...then revoke (valid_to set): no longer open.
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.requireAdmin(claimsCtx("formerly-admin-sub"))
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

// TestRequireAdmin_OIDCRoleClaimIgnored_PermissionDenied is Testing
// criterion 6: leaflab owns its own roles (leaflab/PRODUCT.md § Non-goals).
// A caller whose OIDC token carries Claims.Roles = ["admin"] but who holds
// no leaflab_user_role grant must still be denied -- requireAdmin consults
// only repo.HasRole, never grpcauth.Claims.Roles.
func TestRequireAdmin_OIDCRoleClaimIgnored_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["oidc-admin-sub"] = 9
	// No repo.admins[9] entry -- no leaflab_user_role grant, despite the
	// token's realm_access.roles claiming "admin".
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.requireAdmin(claimsCtx("oidc-admin-sub", "admin"))
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

// TestAuthorizeBoardWrite_AdminRole_NoBypass_PermissionDenied is Testing
// criterion 7: an admin caller is still denied by authorizeBoardWrite on a
// board they do not own -- a regression guard on FR5's no-admin-exception
// rule, exercised directly against authorizeBoardWrite (rather than through
// PushDeviceConfig, which TestPushDeviceConfig_AdminRole_NoBypass_PermissionDenied
// already covers at the handler level) to prove the helper itself, not just
// one caller of it, never consults the admin grant.
func TestAuthorizeBoardWrite_AdminRole_NoBypass_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 1
	repo.users["owner-sub"] = 2
	repo.admins[1] = true // caller genuinely holds the admin role...
	repo.owners[100] = 2  // ...but board 100 is owned by someone else.
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.authorizeBoardWrite(claimsCtx("admin-sub"), 100)
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}

// TestReads_NonOwner_SeesNothingOfAnotherOwnersBoard: an authenticated
// non-owner gets no board from ListBoardsWithState, and GetBoardDetail answers
// with the same NotFound as an unknown board_id (FR 2a027002, 7ff3f456).
func TestReads_NonOwner_SeesNothingOfAnotherOwnersBoard(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.users["other-sub"] = 2
	repo.owners[100] = 1
	repo.devices["device-a"] = 100
	repo.boardsWithState = []BoardWithReadingRow{{BoardID: 100, DeviceID: "device-a"}}
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a"}
	repo.sensorDetails[100] = []SensorDetailRow{{SensorID: 1, SensorName: "topsoil"}}

	srv := newOwnershipTestServer(repo, &fakePublisher{})

	ownerList, err := srv.ListBoardsWithState(claimsCtx("owner-sub"), &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	require.Len(t, ownerList.Boards, 1)
	nonOwnerList, err := srv.ListBoardsWithState(claimsCtx("other-sub"), &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	assert.Empty(t, nonOwnerList.Boards)

	_, err = srv.GetBoardDetail(claimsCtx("owner-sub"), &pb.GetBoardDetailRequest{BoardId: 100})
	require.NoError(t, err)
	_, foreignErr := srv.GetBoardDetail(claimsCtx("other-sub"), &pb.GetBoardDetailRequest{BoardId: 100})
	_, unknownErr := srv.GetBoardDetail(claimsCtx("other-sub"), &pb.GetBoardDetailRequest{BoardId: 999})
	assert.Equal(t, codes.NotFound, status.Code(foreignErr))
	assert.Equal(t, status.Code(unknownErr), status.Code(foreignErr))
}

// TestListBoardsWithState_And_GetBoardDetail_OwnedByCallerOnlyForOwner is
// Testing criterion 6: owned_by_caller is true for the owning user, and an
// unowned board is absent from every caller's list and NotFound on detail.
func TestListBoardsWithState_And_GetBoardDetail_OwnedByCallerOnlyForOwner(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.users["other-sub"] = 2
	ownerRow := &OwnerRow{LeafLabUserID: 1, DisplayName: "Board Owner"}

	repo.owners[100] = 1
	repo.boardsWithState = []BoardWithReadingRow{
		{BoardID: 100, DeviceID: "device-owned", Owner: ownerRow},
		{BoardID: 200, DeviceID: "device-unowned"},
	}
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-owned", Owner: ownerRow}
	repo.boardIdentity[200] = BoardIdentity{DeviceID: "device-unowned"}

	srv := newOwnershipTestServer(repo, &fakePublisher{})

	ownerList, err := srv.ListBoardsWithState(claimsCtx("owner-sub"), &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	otherList, err := srv.ListBoardsWithState(claimsCtx("other-sub"), &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)

	ownedByOwner := boardWithStateByID(ownerList.Boards, 100)
	assert.True(t, ownedByOwner.GetOwnedByCaller(), "the board's actual owner must see owned_by_caller=true")
	assert.NotNil(t, ownedByOwner.GetOwner(), "an owned board must carry its owner")
	assert.Nil(t, boardWithStateByID(ownerList.Boards, 200), "an unowned board is listed to nobody")
	assert.Empty(t, otherList.Boards, "a non-owner sees no board")

	ownerDetail, err := srv.GetBoardDetail(claimsCtx("owner-sub"), &pb.GetBoardDetailRequest{BoardId: 100})
	require.NoError(t, err)
	assert.True(t, ownerDetail.GetOwnedByCaller())

	_, err = srv.GetBoardDetail(claimsCtx("owner-sub"), &pb.GetBoardDetailRequest{BoardId: 200})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// boardWithStateByID finds the board with boardID in boards, failing loudly
// (a nil dereference downstream) if it's ever missing -- every test that
// uses this seeds every board_id it looks up.
func boardWithStateByID(boards []*pb.BoardWithState, boardID int64) *pb.BoardWithState {
	for _, b := range boards {
		if b.GetBoardId() == boardID {
			return b
		}
	}
	return nil
}

// -- RenameBoard (#1767, FR3) --------------------------------------------
//
// These exercise LeafLabAPIServer.RenameBoard directly against the same
// fakeRepository/fakePublisher doubles as the PushDeviceConfig tests
// above, asserting both the returned error/response and, via
// repo.renamedBoards and pub.published, exactly what (if anything) reached
// the repository and the publisher -- a denied or rejected call must
// write and publish nothing.

// TestRenameBoard_Owner_Succeeds is Testing criterion 1: the board's
// current owner can rename it, and the repository receives the exact
// string the caller sent.
func TestRenameBoard_Owner_Succeeds(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.owners[100] = 1
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a"}
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	resp, err := srv.RenameBoard(claimsCtx("owner-sub"), &pb.RenameBoardRequest{BoardId: 100, Name: "greenhouse"})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Len(t, repo.renamedBoards, 1)
	assert.Equal(t, renamedBoard{boardID: 100, name: "greenhouse"}, repo.renamedBoards[0])
}

// TestRenameBoard_NonOwner_PermissionDenied is Testing criterion 2: an
// authenticated caller who is not the board's owner is denied, and the
// write never reaches the repository.
func TestRenameBoard_NonOwner_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.users["other-sub"] = 2
	repo.owners[100] = 1
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a"}
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameBoard(claimsCtx("other-sub"), &pb.RenameBoardRequest{BoardId: 100, Name: "greenhouse"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Empty(t, repo.renamedBoards)
}

// TestRenameBoard_UnownedBoard_PermissionDenied is Testing criterion 3: an
// unowned board denies every renamer -- authorizeBoardWrite treats
// "unowned" identically to "owned by someone else", not as a free-for-all.
func TestRenameBoard_UnownedBoard_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["some-sub"] = 1
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a"}
	// No repo.owners[100] entry -- unowned.
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameBoard(claimsCtx("some-sub"), &pb.RenameBoardRequest{BoardId: 100, Name: "greenhouse"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Empty(t, repo.renamedBoards)
}

// TestRenameBoard_AdminRole_NoBypass_PermissionDenied is Testing criterion
// 4 (FR5): holding the admin role grants no rename access to a board the
// caller does not own -- authorizeBoardWrite consults no role information
// at all, so RenameBoard has no admin exception either.
func TestRenameBoard_AdminRole_NoBypass_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 1
	repo.users["owner-sub"] = 2
	repo.owners[100] = 2 // owned by someone else
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a"}
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameBoard(claimsCtx("admin-sub", "admin"), &pb.RenameBoardRequest{BoardId: 100, Name: "greenhouse"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Empty(t, repo.renamedBoards)
}

// TestRenameBoard_EmptyOrWhitespaceName_InvalidArgument is Testing
// criterion 5: an empty string and a whitespace-only string are both
// rejected as InvalidArgument, and neither reaches the repository.
func TestRenameBoard_EmptyOrWhitespaceName_InvalidArgument(t *testing.T) {
	for _, name := range []string{"", "   ", "\t\n"} {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			repo := newFakeRepository()
			repo.users["owner-sub"] = 1
			repo.owners[100] = 1
			repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a"}
			srv := newOwnershipTestServer(repo, &fakePublisher{})

			_, err := srv.RenameBoard(claimsCtx("owner-sub"), &pb.RenameBoardRequest{BoardId: 100, Name: name})
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
			assert.Empty(t, repo.renamedBoards)
		})
	}
}

// TestRenameBoard_UnknownBoardID_NotFound covers the RPC section's
// "Unknown board_id -> codes.NotFound" contract point: RenameBoard checks
// existence (GetBoardIdentity) before authorization, so a board_id with no
// row at all is distinguishable from an unowned one.
func TestRenameBoard_UnknownBoardID_NotFound(t *testing.T) {
	repo := newFakeRepository()
	repo.users["some-sub"] = 1
	// No repo.boardIdentity[999] entry -- unknown board_id.
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameBoard(claimsCtx("some-sub"), &pb.RenameBoardRequest{BoardId: 999, Name: "greenhouse"})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.renamedBoards)
}

// TestRenameBoard_NoLengthFormatOrUniquenessRule is Testing criterion 6: a
// very long name, a name with Unicode/punctuation/spaces, and a name equal
// to another board's existing name all succeed identically -- no length,
// format, or uniqueness rule exists on this path. The task issue's red/
// green discipline note ("add a uniqueness check and confirm this test
// goes red; remove it and confirm green") was exercised by hand against
// this test during Testing (see the Testing-phase issue comment on #1767)
// rather than left as permanent test code, since a real uniqueness check
// is explicitly a non-goal this test must keep failing forever, not a
// feature toggle to leave lying around.
func TestRenameBoard_NoLengthFormatOrUniquenessRule(t *testing.T) {
	veryLong := strings.Repeat("a", 10_000)
	unicodePunctuation := "Grow-Room #2 (北棟) — \"Alice's\" tent, row 3!"
	sameAsAnotherBoard := "duplicate-name"

	for _, tt := range []struct {
		name string
		want string
	}{
		{name: "very long name", want: veryLong},
		{name: "unicode and punctuation", want: unicodePunctuation},
		{name: "identical to another board's existing name", want: sameAsAnotherBoard},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeRepository()
			repo.users["owner-sub"] = 1
			repo.owners[100] = 1
			repo.owners[200] = 1
			repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a"}
			repo.boardIdentity[200] = BoardIdentity{DeviceID: "device-b"}
			srv := newOwnershipTestServer(repo, &fakePublisher{})

			// Board 200 already has this name (conceptually -- the fake
			// repository has no name-storage state to seed, since
			// RenameBoard only ever issues a blind UPDATE; what matters
			// here is that renaming board 100 to the same string is not
			// rejected).
			resp, err := srv.RenameBoard(claimsCtx("owner-sub"), &pb.RenameBoardRequest{BoardId: 100, Name: tt.want})
			require.NoError(t, err)
			require.NotNil(t, resp)
			require.Len(t, repo.renamedBoards, 1)
			assert.Equal(t, tt.want, repo.renamedBoards[0].name)
		})
	}
}

// TestRenameBoard_NoPublish is Testing criterion 7: a successful rename
// issues no publish -- the rename path never pushes firmware.DeviceConfig
// (board name is not part of it at all) and never touches RabbitMQ.
func TestRenameBoard_NoPublish(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.owners[100] = 1
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a"}
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	_, err := srv.RenameBoard(claimsCtx("owner-sub"), &pb.RenameBoardRequest{BoardId: 100, Name: "greenhouse"})
	require.NoError(t, err)
	assert.Empty(t, pub.published)
}

// -- #1777: admin ownership screen (FR11-FR14) RPC tests --------------------
//
// These call ListOwnedBoards/ReassignBoardOwner/ClearBoardOwner/ListUsers
// directly against fakeRepository/fakePublisher, the same shape as the
// PushDeviceConfig/RenameBoard fence tests above. requireAdmin's own
// contract (Unauthenticated with no claims, PermissionDenied with no
// leaflab_user row / no open admin grant / an OIDC-claimed-but-ungranted
// role, success with an open grant) is already proven exhaustively by the
// TestRequireAdmin_* tests above -- what's under test here is that each of
// the four RPCs actually calls requireAdmin *first*, before touching its
// own repository fixture, and each RPC's own domain logic (SCD2
// close-and-open, the unowned/current-owner/unknown-user checks) once past
// that gate.

// adminRPCCase names one of the four admin RPCs and how to invoke it, so
// TestAdminRPCs_NonAdmin_PermissionDenied_NoRepositoryAccess and
// TestAdminRPCs_NoClaims_Unauthenticated can exercise all four identically
// instead of four near-duplicate test bodies. board_id 100 / new_owner 3
// are arbitrary non-zero IDs -- what matters is that a denied caller's
// request still names a plausible target, so a bug that skipped the
// requireAdmin gate would actually attempt a real write against it.
var adminRPCCases = []struct {
	name string
	call func(srv *LeafLabAPIServer, ctx context.Context) error
}{
	{"ListOwnedBoards", func(srv *LeafLabAPIServer, ctx context.Context) error {
		_, err := srv.ListOwnedBoards(ctx, &pb.ListOwnedBoardsRequest{})
		return err
	}},
	{"ReassignBoardOwner", func(srv *LeafLabAPIServer, ctx context.Context) error {
		_, err := srv.ReassignBoardOwner(ctx, &pb.ReassignBoardOwnerRequest{BoardId: 100, NewOwnerLeaflabUserId: 3})
		return err
	}},
	{"ClearBoardOwner", func(srv *LeafLabAPIServer, ctx context.Context) error {
		_, err := srv.ClearBoardOwner(ctx, &pb.ClearBoardOwnerRequest{BoardId: 100})
		return err
	}},
	{"ListUsers", func(srv *LeafLabAPIServer, ctx context.Context) error {
		_, err := srv.ListUsers(ctx, &pb.ListUsersRequest{})
		return err
	}},
}

// TestAdminRPCs_NonAdmin_PermissionDenied_NoRepositoryAccess is Testing
// criterion 1: a signed-in caller with no open admin grant is denied by all
// four RPCs, and none of them ever reaches its own repository read or
// write -- board 100 stays owned by user 2 throughout (a bypass would show
// up as a reassign/clear write, or as GetBoardIdentity/ListOwnedBoards/
// ListUsers being called at all).
func TestAdminRPCs_NonAdmin_PermissionDenied_NoRepositoryAccess(t *testing.T) {
	for _, tt := range adminRPCCases {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeRepository()
			repo.users["plain-sub"] = 1
			// No repo.admins[1] entry -- signed in, not admin.
			repo.owners[100] = 2
			repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a", Owner: &OwnerRow{LeafLabUserID: 2}}
			repo.existingUsers[3] = true
			repo.ownedBoards = []OwnedBoardRow{{BoardID: 100, DeviceID: "device-a", Owner: OwnerRow{LeafLabUserID: 2}}}
			repo.userRows = []LeafLabUserRow{{LeafLabUserID: 2, DisplayName: "Someone"}}
			srv := newOwnershipTestServer(repo, &fakePublisher{})

			err := tt.call(srv, claimsCtx("plain-sub"))
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Empty(t, repo.reassignedOwners, "%s: denied caller must issue no reassign write", tt.name)
			assert.Empty(t, repo.clearedOwners, "%s: denied caller must issue no clear write", tt.name)
			assert.Zero(t, repo.listOwnedBoardsCalls, "%s: denied caller must issue no ListOwnedBoards read", tt.name)
			assert.Zero(t, repo.listUsersCalls, "%s: denied caller must issue no ListUsers read", tt.name)
			assert.Zero(t, repo.getBoardIdentityCalls, "%s: denied caller must issue no GetBoardIdentity read", tt.name)
		})
	}
}

// -- RenameSensor (#1770, FR4) -------------------------------------------
//
// These exercise LeafLabAPIServer.RenameSensor directly against the same
// fakeRepository/fakePublisher doubles as RenameBoard's tests above,
// asserting both the returned error/response and, via repo.renamedSensors
// and pub.published, exactly what (if anything) reached the repository and
// the publisher -- a denied or rejected call must write and publish
// nothing.

// TestRenameSensor_Owner_Succeeds is Testing criterion 1: the sensor's
// board's current owner can rename it, and the repository receives the
// exact string the caller sent.
func TestRenameSensor_Owner_Succeeds(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.owners[100] = 1
	repo.sensorBoards[10] = 100
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	resp, err := srv.RenameSensor(claimsCtx("owner-sub"), &pb.RenameSensorRequest{SensorId: 10, Name: "soil-moisture-2"})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Len(t, repo.renamedSensors, 1)
	assert.Equal(t, renamedSensor{sensorID: 10, name: "soil-moisture-2"}, repo.renamedSensors[0])
}

// TestRenameSensor_NonOwner_PermissionDenied is Testing criterion 2: an
// authenticated caller who is not the sensor's board's owner is denied, and
// the write never reaches the repository.
func TestRenameSensor_NonOwner_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.users["other-sub"] = 2
	repo.owners[100] = 1
	repo.sensorBoards[10] = 100
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameSensor(claimsCtx("other-sub"), &pb.RenameSensorRequest{SensorId: 10, Name: "soil-moisture-2"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Empty(t, repo.renamedSensors)
}

// TestRenameSensor_UnownedBoard_PermissionDenied is Testing criterion 3: a
// sensor on an unowned board denies every renamer -- authorizeBoardWrite
// treats "unowned" identically to "owned by someone else", not as a
// free-for-all.
func TestRenameSensor_UnownedBoard_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["some-sub"] = 1
	repo.sensorBoards[10] = 100
	// No repo.owners[100] entry -- unowned.
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameSensor(claimsCtx("some-sub"), &pb.RenameSensorRequest{SensorId: 10, Name: "soil-moisture-2"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Empty(t, repo.renamedSensors)
}

// TestRenameSensor_AdminRole_NoBypass_PermissionDenied is Testing criterion
// 4 (FR5): holding the admin role grants no rename access to a sensor on a
// board the caller does not own -- authorizeBoardWrite consults no role
// information at all, so RenameSensor has no admin exception either.
func TestRenameSensor_AdminRole_NoBypass_PermissionDenied(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 1
	repo.users["owner-sub"] = 2
	repo.owners[100] = 2 // owned by someone else
	repo.sensorBoards[10] = 100
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameSensor(claimsCtx("admin-sub", "admin"), &pb.RenameSensorRequest{SensorId: 10, Name: "soil-moisture-2"})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Empty(t, repo.renamedSensors)
}

// TestRenameSensor_EmptyOrWhitespaceName_InvalidArgument is Testing
// criterion 5: an empty string and a whitespace-only string are both
// rejected as InvalidArgument, and neither reaches the repository -- nor
// even GetBoardIDForSensor, since server.go validates the name before
// resolving sensor_id -> board_id.
func TestRenameSensor_EmptyOrWhitespaceName_InvalidArgument(t *testing.T) {
	for _, name := range []string{"", "   ", "\t\n"} {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			repo := newFakeRepository()
			repo.users["owner-sub"] = 1
			repo.owners[100] = 1
			repo.sensorBoards[10] = 100
			srv := newOwnershipTestServer(repo, &fakePublisher{})

			_, err := srv.RenameSensor(claimsCtx("owner-sub"), &pb.RenameSensorRequest{SensorId: 10, Name: name})
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
			assert.Empty(t, repo.renamedSensors)
		})
	}
}

// TestAdminRPCs_NoClaims_Unauthenticated is Testing criterion 2: no
// grpcauth.Claims in ctx at all yields codes.Unauthenticated from all four
// RPCs, with no repository access either.
func TestAdminRPCs_NoClaims_Unauthenticated(t *testing.T) {
	for _, tt := range adminRPCCases {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeRepository()
			repo.owners[100] = 2
			repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a", Owner: &OwnerRow{LeafLabUserID: 2}}
			repo.existingUsers[3] = true
			srv := newOwnershipTestServer(repo, &fakePublisher{})

			err := tt.call(srv, context.Background())
			require.Error(t, err)
			assert.Equal(t, codes.Unauthenticated, status.Code(err))
			assert.Empty(t, repo.reassignedOwners, "%s: unauthenticated caller must issue no reassign write", tt.name)
			assert.Empty(t, repo.clearedOwners, "%s: unauthenticated caller must issue no clear write", tt.name)
			assert.Zero(t, repo.listOwnedBoardsCalls, "%s: unauthenticated caller must issue no ListOwnedBoards read", tt.name)
			assert.Zero(t, repo.listUsersCalls, "%s: unauthenticated caller must issue no ListUsers read", tt.name)
			assert.Zero(t, repo.getBoardIdentityCalls, "%s: unauthenticated caller must issue no GetBoardIdentity read", tt.name)
		})
	}
}

// TestListOwnedBoards_Admin_ReturnsOnlyOwnedBoardsFixture is Testing
// criterion 3: an admin caller gets back exactly what the repository's
// ListOwnedBoards returns -- which itself (per ListOwnedBoards' own INNER
// JOIN, proven separately against real Postgres) only ever contains boards
// with an open ownership row. At this fake/handler level, what's provable
// is that the RPC passes the fixture through verbatim (board_id, device_id,
// board_name, and owner identity), not that the fake is somehow filtering
// -- the "only owned boards ever appear" half of the contract is the
// repository query's job, covered at the repository/integration level.
// board_name is deliberately left "" on wire (board 100) rather than
// resolved to device_id here: boardNameOrEmpty's own doc comment says the
// device_id fallback is the UI's job (pages.boardDisplayName), not this
// RPC's -- covered by TestOwnedBoardsTable_FallsBackToDeviceIDWhenUnnamed
// in leaflab/ui/pages/admin_boards_test.go.
func TestListOwnedBoards_Admin_ReturnsOnlyOwnedBoardsFixture(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 1
	repo.admins[1] = true
	repo.ownedBoards = []OwnedBoardRow{
		{BoardID: 100, DeviceID: "device-a", Owner: OwnerRow{LeafLabUserID: 2, DisplayName: "Alice"}},
		{BoardID: 200, DeviceID: "device-b", BoardName: strPtr("greenhouse"), Owner: OwnerRow{LeafLabUserID: 3, DisplayName: "Bob"}},
	}
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	resp, err := srv.ListOwnedBoards(claimsCtx("admin-sub"), &pb.ListOwnedBoardsRequest{})
	require.NoError(t, err)
	require.Len(t, resp.GetBoards(), 2)
	assert.Equal(t, int64(100), resp.Boards[0].BoardId)
	assert.Equal(t, "device-a", resp.Boards[0].DeviceId)
	assert.Equal(t, "", resp.Boards[0].BoardName, "unnamed board's board_name is empty on the wire")
	assert.Equal(t, "Alice", resp.Boards[0].Owner.DisplayName)
	assert.Equal(t, int64(200), resp.Boards[1].BoardId)
	assert.Equal(t, "greenhouse", resp.Boards[1].BoardName)
	assert.Equal(t, "Bob", resp.Boards[1].Owner.DisplayName)
	assert.Equal(t, 1, repo.listOwnedBoardsCalls)
}

// strPtr is a small helper for *string fixture fields (OwnedBoardRow.BoardName).
func strPtr(s string) *string { return &s }

// TestReassignBoardOwner_Admin_OwnedBoard_Succeeds is Testing criterion 4:
// an admin reassigning an owned board to a different existing user
// succeeds, and the repository receives exactly one ReassignBoardOwner call
// (the repository method itself is proven to close-and-open in one
// transaction, never an in-place UPDATE, at the repository/integration
// level -- repository_integration_test.go).
func TestReassignBoardOwner_Admin_OwnedBoard_Succeeds(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 1
	repo.admins[1] = true
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a", Owner: &OwnerRow{LeafLabUserID: 2}}
	repo.existingUsers[3] = true
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.ReassignBoardOwner(claimsCtx("admin-sub"), &pb.ReassignBoardOwnerRequest{BoardId: 100, NewOwnerLeaflabUserId: 3})
	require.NoError(t, err)
	require.Len(t, repo.reassignedOwners, 1)
	assert.Equal(t, reassignedOwner{boardID: 100, newOwnerUserID: 3}, repo.reassignedOwners[0])
}

// TestReassignBoardOwner_UnownedBoard_FailedPrecondition is Testing
// criterion 5: reassigning a board with no current owner is
// codes.FailedPrecondition, and issues no repository write.
func TestReassignBoardOwner_UnownedBoard_FailedPrecondition(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 1
	repo.admins[1] = true
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a"} // Owner nil -- unowned.
	repo.existingUsers[3] = true
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.ReassignBoardOwner(claimsCtx("admin-sub"), &pb.ReassignBoardOwnerRequest{BoardId: 100, NewOwnerLeaflabUserId: 3})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Empty(t, repo.reassignedOwners)
}

// TestReassignBoardOwner_ToCurrentOwner_FailedPrecondition is Testing
// criterion 6: reassigning a board to its own current owner is
// codes.FailedPrecondition (it would otherwise churn the history with a
// zero-length interval), and issues no repository write.
func TestReassignBoardOwner_ToCurrentOwner_FailedPrecondition(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 1
	repo.admins[1] = true
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a", Owner: &OwnerRow{LeafLabUserID: 2}}
	repo.existingUsers[2] = true
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.ReassignBoardOwner(claimsCtx("admin-sub"), &pb.ReassignBoardOwnerRequest{BoardId: 100, NewOwnerLeaflabUserId: 2})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Empty(t, repo.reassignedOwners)
}

// TestReassignBoardOwner_UnknownNewOwner_NotFound is Testing criterion 7: an
// unknown new_owner_leaflab_user_id is codes.NotFound, checked via
// LeafLabUserExists before any write.
func TestReassignBoardOwner_UnknownNewOwner_NotFound(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 1
	repo.admins[1] = true
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a", Owner: &OwnerRow{LeafLabUserID: 2}}
	// No repo.existingUsers[999] entry -- unknown user.
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.ReassignBoardOwner(claimsCtx("admin-sub"), &pb.ReassignBoardOwnerRequest{BoardId: 100, NewOwnerLeaflabUserId: 999})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.reassignedOwners)
}

// TestClearBoardOwner_Admin_OwnedBoard_Succeeds is Testing criterion 8: an
// admin clearing an owned board succeeds, and the repository receives
// exactly one ClearBoardOwner call and zero reassign (open) calls -- a
// close with no re-open, per FR13.
func TestClearBoardOwner_Admin_OwnedBoard_Succeeds(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 1
	repo.admins[1] = true
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a", Owner: &OwnerRow{LeafLabUserID: 2}}
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.ClearBoardOwner(claimsCtx("admin-sub"), &pb.ClearBoardOwnerRequest{BoardId: 100})
	require.NoError(t, err)
	assert.Equal(t, []int64{100}, repo.clearedOwners)
	assert.Empty(t, repo.reassignedOwners, "clear must never open a new ownership row")
}

// TestClearBoardOwner_UnownedBoard_FailedPrecondition is Testing criterion
// 9: clearing an already-unowned board is codes.FailedPrecondition, and
// issues no repository write.
func TestClearBoardOwner_UnownedBoard_FailedPrecondition(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 1
	repo.admins[1] = true
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "device-a"} // Owner nil -- already unowned.
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.ClearBoardOwner(claimsCtx("admin-sub"), &pb.ClearBoardOwnerRequest{BoardId: 100})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Empty(t, repo.clearedOwners)
}

// TestListUsers_ResponseCarriesNoOIDCSub is Testing criterion 10 (NFR5):
// ListUsers' response carries no oidc_sub value in any field. The fixture
// deliberately sets DisplayName/PreferredUsername/Email to the string that
// would be the user's OIDC subject in a real system, then confirms none of
// LeafLabUserRow's fields (and by construction, LeafLabUserRow has no
// oidc_sub field to begin with) leak it anywhere unexpected -- and the
// marshaled wire response contains no "oidc_sub" field key at all, proving
// the leak-prevention is structural (the message has no such field),  not
// merely "this particular value happened not to appear".
func TestListUsers_ResponseCarriesNoOIDCSub(t *testing.T) {
	repo := newFakeRepository()
	repo.users["admin-sub"] = 1
	repo.admins[1] = true
	repo.userRows = []LeafLabUserRow{
		{LeafLabUserID: 2, DisplayName: "Alice", PreferredUsername: "alice", Email: "alice@example.com"},
	}
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	resp, err := srv.ListUsers(claimsCtx("admin-sub"), &pb.ListUsersRequest{})
	require.NoError(t, err)
	require.Len(t, resp.GetUsers(), 1)
	assert.Equal(t, int64(2), resp.Users[0].LeaflabUserId)
	assert.Equal(t, "Alice", resp.Users[0].DisplayName)
	assert.Equal(t, "alice", resp.Users[0].PreferredUsername)
	assert.Equal(t, "alice@example.com", resp.Users[0].Email)

	wire, err := protojson.Marshal(resp)
	require.NoError(t, err)
	assert.NotContains(t, string(wire), "oidc_sub", "LeafLabUser message must never carry an oidc_sub field")
	assert.NotContains(t, string(wire), "sub", "LeafLabUser message must never carry a raw OIDC subject claim")
}

// -- Testing criterion 11 (admin role confers no board-write access beyond
// reassign/clear) is already covered by TestPushDeviceConfig_AdminRole_
// NoBypass_PermissionDenied and TestRenameBoard_AdminRole_NoBypass_
// PermissionDenied above (both predate this task, #1775/#1497/#1767's own
// Testing phases). RenameSensor is not yet implemented (still
// codes.Unimplemented, FR4's own task) so it cannot be exercised here --
// that RPC's own admin-no-bypass coverage is that task's responsibility
// once it lands.

// TestReassignBoardOwner_RequireAdminCalledFirst_RedGreen is the task
// issue's red/green discipline check, exercised by hand and left as a
// comment rather than permanent test code (the same convention
// TestRenameBoard_NoLengthFormatOrUniquenessRule's doc comment describes):
// with requireAdmin's call temporarily removed from server.go's
// ReassignBoardOwner, TestAdminRPCs_NonAdmin_PermissionDenied_
// NoRepositoryAccess's "ReassignBoardOwner" subtest went red -- the
// non-admin caller's request succeeded (codes.OK) and
// repo.reassignedOwners gained an entry, exactly the leak FR14 exists to
// prevent. Restoring the requireAdmin call brought it back to green. See
// the Testing-phase issue comment on #1777 for the transcript.
// TestRenameSensor_UnknownSensorID_NotFound covers the RPC section's
// "Unknown sensor_id -> codes.NotFound" contract point: GetBoardIDForSensor
// returns ok=false for a sensor_id with no row at all, distinct from a
// sensor whose board happens to be unowned.
func TestRenameSensor_UnknownSensorID_NotFound(t *testing.T) {
	repo := newFakeRepository()
	repo.users["some-sub"] = 1
	// No repo.sensorBoards[999] entry -- unknown sensor_id.
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameSensor(claimsCtx("some-sub"), &pb.RenameSensorRequest{SensorId: 999, Name: "soil-moisture-2"})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.renamedSensors)
}

// TestRenameSensor_NameConflict_FailedPrecondition proves the one narrow
// exception to FR4's "no uniqueness" rule (see leaflab/DATA.md's "Sensor
// rename uniqueness" section and repository.ErrSensorNameConflict's doc
// comment): a same-board-same-name collision is mapped to
// codes.FailedPrecondition, not an unhandled 500 or a silent no-op, and
// still issues no successful-write record.
func TestRenameSensor_NameConflict_FailedPrecondition(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.owners[100] = 1
	repo.sensorBoards[10] = 100
	repo.renameConflictSensors[10] = true
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameSensor(claimsCtx("owner-sub"), &pb.RenameSensorRequest{SensorId: 10, Name: "taken-name"})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Empty(t, repo.renamedSensors)
}

// TestRenameSensor_NoPublish is Testing criteria 7 and 8: RenameSensor never
// issues a publish at all (server.go's doc comment: "This RPC deliberately
// issues no config push"), so a publish failure can never happen on this
// path (criterion 7 holds vacuously) and there is no push to check the
// composition of (criterion 8 does not apply) -- the rename is a pure
// Postgres write that never blocks on, or is undone by, RabbitMQ (LB2).
// Convergence to the device is FR9's job (#1772), not this RPC's.
func TestRenameSensor_NoPublish(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.owners[100] = 1
	repo.sensorBoards[10] = 100
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	_, err := srv.RenameSensor(claimsCtx("owner-sub"), &pb.RenameSensorRequest{SensorId: 10, Name: "soil-moisture-2"})
	require.NoError(t, err)
	assert.Empty(t, pub.published)
}

// -- M3 region lifecycle tests (FR1-FR3, FR5, NFR2, #2312) -------------------
//
// Same fence-test pattern as the M2 ownership tests above: handlers called
// directly against a fakeRepository/fakePublisher with caller identity
// injected via claimsCtx. The fake mirrors the real repository's per-method
// contracts (see the fake's M3 section); the real-SQL contracts the fake
// collapses (initial history row, SCD2 close-and-open, mirror-column sync,
// the recursive-CTE cycle walk) are covered against real Postgres by the
// integration tests in region_lifecycle_integration_test.go.

// seedFakeRegion inserts a region into the fake's in-memory region table --
// the region-lifecycle analog of seeding repo.boardIdentity directly in the
// M2 tests. parentID/ownerUserID may be 0: 0 parent = top-level, 0 owner =
// a pre-M3 legacy row with a NULL owner, which no caller owns, so
// authorizeRegionWrite answers every write to it as NotFound.
func seedFakeRegion(repo *fakeRepository, id int64, name string, parentID, ownerUserID int64) int64 {
	region := RegionIdentity{Name: name}
	if parentID != 0 {
		parent := parentID
		region.ParentRegionID = &parent
	}
	if ownerUserID != 0 {
		owner := ownerUserID
		region.OwnerLeaflabUserID = &owner
	}
	repo.regions[id] = region
	return id
}

// TestCreateRegion_SetsCallerAsOwner is FR1/NFR2: the creating user becomes
// the region's owner from the moment it exists (a new region is never left
// ownerless), the optional parent is passed through (0 = top-level, recorded
// as a nil pointer, not 0), and a pure Postgres write never publishes a
// device config (LB2).
func TestCreateRegion_SetsCallerAsOwner(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	seedFakeRegion(repo, 50, "greenhouse-a", 0, 1)
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	t.Run("top-level region records a nil parent and the caller as owner", func(t *testing.T) {
		resp, err := srv.CreateRegion(claimsCtx("owner-sub"), &pb.CreateRegionRequest{Name: "shelf-1"})
		require.NoError(t, err)
		assert.Equal(t, int64(1), resp.RegionId)
		require.Len(t, repo.createdRegions, 1)
		assert.Equal(t, createdRegion{name: "shelf-1", parentRegionID: nil, ownerUserID: 1}, repo.createdRegions[0])
		assert.Empty(t, pub.published, "a region write never publishes a device config")
	})

	t.Run("nested region records its existing parent", func(t *testing.T) {
		_, err := srv.CreateRegion(claimsCtx("owner-sub"), &pb.CreateRegionRequest{Name: "shelf-2", ParentRegionId: 50})
		require.NoError(t, err)
		require.Len(t, repo.createdRegions, 2)
		require.NotNil(t, repo.createdRegions[1].parentRegionID)
		assert.Equal(t, int64(50), *repo.createdRegions[1].parentRegionID)
		assert.Equal(t, int64(1), repo.createdRegions[1].ownerUserID, "the creating user owns the nested region too (FR1)")
	})
}

// TestCreateRegion_UnknownParent_NotFound_NoWrite: a non-zero parent_region_id
// must name an existing region (codes.NotFound otherwise), and the failed
// create must issue no write at all.
func TestCreateRegion_UnknownParent_NotFound_NoWrite(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.CreateRegion(claimsCtx("owner-sub"), &pb.CreateRegionRequest{Name: "orphan", ParentRegionId: 999})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.createdRegions)
}

// TestCreateRegion_NameValidation pins validateRegionName's contract on the
// create path: empty/whitespace rejected, names over 255 characters rejected
// (VARCHAR(255) counts characters, not bytes -- hence a 255-rune multibyte
// name is legal while a 256-rune one is not), and every rejection issues no
// write.
func TestCreateRegion_NameValidation(t *testing.T) {
	tests := []struct {
		name string
		in   string
		ok   bool
	}{
		{"empty", "", false},
		{"whitespace only", "   \t\n", false},
		{"255 multibyte runes fits VARCHAR(255)", strings.Repeat("北", 255), true},
		{"256 runes is one too many", strings.Repeat("北", 256), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeRepository()
			repo.users["owner-sub"] = 1
			srv := newOwnershipTestServer(repo, &fakePublisher{})

			resp, err := srv.CreateRegion(claimsCtx("owner-sub"), &pb.CreateRegionRequest{Name: tt.in})
			if tt.ok {
				require.NoError(t, err)
				assert.NotZero(t, resp.RegionId)
				assert.Len(t, repo.createdRegions, 1)
			} else {
				require.Error(t, err)
				assert.Equal(t, codes.InvalidArgument, status.Code(err))
				assert.Empty(t, repo.createdRegions)
			}
		})
	}
}

// TestRenameRegion_Owner_Succeeds is NFR2's happy path: the region's owner
// renames it, the repository receives exactly that write, and no publish is
// issued.
func TestRenameRegion_Owner_Succeeds(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	seedFakeRegion(repo, 10, "garden", 0, 1)
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	_, err := srv.RenameRegion(claimsCtx("owner-sub"), &pb.RenameRegionRequest{RegionId: 10, Name: "market garden"})
	require.NoError(t, err)
	require.Len(t, repo.renamedRegions, 1)
	assert.Equal(t, renamedRegion{regionID: 10, name: "market garden"}, repo.renamedRegions[0])
	assert.Empty(t, pub.published, "a region write never publishes a device config")
}

// TestRenameRegion_NonOwner_NotFound_NoWrite: a region another user owns
// answers the same NotFound as an unknown id, and the write never reaches the
// repository (FR 5b4bd98a).
func TestRenameRegion_NonOwner_NotFound_NoWrite(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.users["other-sub"] = 2
	seedFakeRegion(repo, 10, "garden", 0, 1)
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameRegion(claimsCtx("other-sub"), &pb.RenameRegionRequest{RegionId: 10, Name: "hijacked"})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, "region 10 not found", status.Convert(err).Message())
	assert.Empty(t, repo.renamedRegions)
}

// TestRenameRegion_AdminNonOwner_NotFound_NoWrite: an admin has no bypass on
// location writes (FR 3920b43f), so renaming another user's region is refused
// exactly like an unknown region.
func TestRenameRegion_AdminNonOwner_NotFound_NoWrite(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.users["admin-sub"] = 2
	repo.admins[2] = true
	seedFakeRegion(repo, 10, "garden", 0, 1)
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameRegion(claimsCtx("admin-sub", "admin"), &pb.RenameRegionRequest{RegionId: 10, Name: "admin-renamed"})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.renamedRegions)
}

// TestRenameRegion_LegacyNullOwner_NotFoundForEveryone: a pre-M3 region with
// no owner matches no caller, admins included, so it stays hidden from
// writes until an operator assigns an owner.
func TestRenameRegion_LegacyNullOwner_NotFoundForEveryone(t *testing.T) {
	repo := newFakeRepository()
	repo.users["some-sub"] = 1
	repo.users["admin-sub"] = 2
	repo.admins[2] = true
	seedFakeRegion(repo, 10, "legacy", 0, 0) // NULL owner
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameRegion(claimsCtx("some-sub"), &pb.RenameRegionRequest{RegionId: 10, Name: "no"})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))

	_, err = srv.RenameRegion(claimsCtx("admin-sub", "admin"), &pb.RenameRegionRequest{RegionId: 10, Name: "yes"})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.renamedRegions)
}

// TestRenameRegion_UnknownRegion_NotFound_NoWrite: existence is checked
// before authorization, so an unknown region_id is distinguishable from an
// unowned one (same ordering as RenameBoard).
func TestRenameRegion_UnknownRegion_NotFound_NoWrite(t *testing.T) {
	repo := newFakeRepository()
	repo.users["some-sub"] = 1
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.RenameRegion(claimsCtx("some-sub"), &pb.RenameRegionRequest{RegionId: 999, Name: "ghost"})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.renamedRegions)
}

// TestRenameRegion_EmptyName_InvalidArgument_NoWrite: name validation runs
// after authorization, and neither an empty nor a whitespace-only name
// reaches the repository.
func TestRenameRegion_EmptyName_InvalidArgument_NoWrite(t *testing.T) {
	for _, name := range []string{"", "   ", "\t\n"} {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			repo := newFakeRepository()
			repo.users["owner-sub"] = 1
			seedFakeRegion(repo, 10, "garden", 0, 1)
			srv := newOwnershipTestServer(repo, &fakePublisher{})

			_, err := srv.RenameRegion(claimsCtx("owner-sub"), &pb.RenameRegionRequest{RegionId: 10, Name: name})
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
			assert.Empty(t, repo.renamedRegions)
		})
	}
}

// TestReparentRegion_CycleRejection_SelfDescendantDeepChain is FR5's unit
// contract, over the fake's own mirror-pointer walk (the same walk the real
// repository's recursive CTE performs): re-parenting a region under itself,
// under its direct child, or under any deeper descendant is rejected with
// codes.FailedPrecondition -- never a silent cycle -- and none of the
// rejected attempts reach the repository.
//
// Fixture tree: 1 -> 2 -> 3 -> 4 -> 5 (1 is the root, 5 the deepest leaf).
func TestReparentRegion_CycleRejection_SelfDescendantDeepChain(t *testing.T) {
	tests := []struct {
		name      string
		regionID  int64
		newParent int64
	}{
		{"self", 1, 1},
		{"direct child", 1, 2},
		{"deep chain end", 1, 5},
		{"mid-chain region under its own deep descendant", 2, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeRepository()
			repo.users["owner-sub"] = 1
			seedFakeRegion(repo, 1, "root", 0, 1)
			seedFakeRegion(repo, 2, "level-2", 1, 1)
			seedFakeRegion(repo, 3, "level-3", 2, 1)
			seedFakeRegion(repo, 4, "level-4", 3, 1)
			seedFakeRegion(repo, 5, "level-5", 4, 1)
			srv := newOwnershipTestServer(repo, &fakePublisher{})

			_, err := srv.ReparentRegion(claimsCtx("owner-sub"), &pb.ReparentRegionRequest{
				RegionId:       tt.regionID,
				ParentRegionId: tt.newParent,
			})
			require.Error(t, err)
			assert.Equal(t, codes.FailedPrecondition, status.Code(err))
			assert.Empty(t, repo.reparentedRegions,
				"a cycle-rejected re-parent must issue no write at all")
		})
	}
}

// TestReparentRegion_NonCycle_Succeeds covers the FR3 happy paths: a region
// moves under an unrelated branch (the whole subtree moves with it by
// construction -- descendants' own pointers are untouched, which the fake's
// per-region map makes visible), to a new top-level home, and back to
// top-level (recorded as a nil parent, never 0). A cycle-free re-parent must
// actually consult the cycle walk (cycleCheckCalls == 1), and no publish is
// ever issued.
func TestReparentRegion_NonCycle_Succeeds(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	seedFakeRegion(repo, 1, "tree-a-root", 0, 1)
	seedFakeRegion(repo, 2, "tree-a-child", 1, 1)
	seedFakeRegion(repo, 3, "tree-b-root", 0, 1)
	seedFakeRegion(repo, 4, "tree-b-child", 3, 1)
	pub := &fakePublisher{}
	srv := newOwnershipTestServer(repo, pub)

	// tree-a-child moves under tree-b-root: unrelated branch, no cycle.
	_, err := srv.ReparentRegion(claimsCtx("owner-sub"), &pb.ReparentRegionRequest{RegionId: 2, ParentRegionId: 3})
	require.NoError(t, err)
	require.Len(t, repo.reparentedRegions, 1)
	require.NotNil(t, repo.reparentedRegions[0].newParentRegionID)
	assert.Equal(t, int64(3), *repo.reparentedRegions[0].newParentRegionID)
	assert.Equal(t, 1, repo.cycleCheckCalls, "a cycle-free re-parent must consult the ancestor walk")
	require.NotNil(t, repo.regions[2].ParentRegionID)
	assert.Equal(t, int64(3), *repo.regions[2].ParentRegionID, "the fake's mirror pointer moved with the write")
	assert.Empty(t, pub.published, "a region write never publishes a device config")

	// ...and back to top-level: recorded as a nil parent, not a 0.
	_, err = srv.ReparentRegion(claimsCtx("owner-sub"), &pb.ReparentRegionRequest{RegionId: 2})
	require.NoError(t, err)
	require.Len(t, repo.reparentedRegions, 2)
	assert.Nil(t, repo.reparentedRegions[1].newParentRegionID,
		"top-level must be recorded as a nil parent, not a pointer to 0")
}

// TestReparentRegion_NoOpRejections_NoWrite: re-parenting under the current
// parent (or a top-level region to top-level) would churn the history with a
// zero-length interval without changing anything, so both are refused like
// ReassignBoardOwner's reassign-to-current-owner -- and neither rejected
// attempt reaches the repository's write path.
func TestReparentRegion_NoOpRejections_NoWrite(t *testing.T) {
	t.Run("under current parent", func(t *testing.T) {
		repo := newFakeRepository()
		repo.users["owner-sub"] = 1
		seedFakeRegion(repo, 1, "parent", 0, 1)
		seedFakeRegion(repo, 2, "child", 1, 1)
		srv := newOwnershipTestServer(repo, &fakePublisher{})

		_, err := srv.ReparentRegion(claimsCtx("owner-sub"), &pb.ReparentRegionRequest{RegionId: 2, ParentRegionId: 1})
		require.Error(t, err)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		assert.Empty(t, repo.reparentedRegions)
	})

	t.Run("top-level to top-level", func(t *testing.T) {
		repo := newFakeRepository()
		repo.users["owner-sub"] = 1
		seedFakeRegion(repo, 1, "root", 0, 1)
		srv := newOwnershipTestServer(repo, &fakePublisher{})

		_, err := srv.ReparentRegion(claimsCtx("owner-sub"), &pb.ReparentRegionRequest{RegionId: 1})
		require.Error(t, err)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		assert.Empty(t, repo.reparentedRegions)
	})
}

// TestReparentRegion_UnknownParent_NotFound_NoWrite: a non-zero
// parent_region_id must name an existing region, checked before the cycle
// walk, and the failed re-parent issues no write.
func TestReparentRegion_UnknownParent_NotFound_NoWrite(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	seedFakeRegion(repo, 1, "root", 0, 1)
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.ReparentRegion(claimsCtx("owner-sub"), &pb.ReparentRegionRequest{RegionId: 1, ParentRegionId: 999})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.reparentedRegions)
}

// TestReparentRegion_NonOwner_NotFound_NoWrite is the re-parent path of the
// owner-only rule: a non-owner gets NotFound, no write is issued, and --
// implicitly -- the region's ownership is untouched by the failed attempt
// (re-parenting never changes ownership, FR3).
func TestReparentRegion_NonOwner_NotFound_NoWrite(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.users["other-sub"] = 2
	seedFakeRegion(repo, 1, "root", 0, 1)
	seedFakeRegion(repo, 2, "other-root", 0, 2)
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.ReparentRegion(claimsCtx("other-sub"), &pb.ReparentRegionRequest{RegionId: 1, ParentRegionId: 2})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.reparentedRegions)
	require.NotNil(t, repo.regions[1].OwnerLeaflabUserID,
		"a rejected re-parent leaves the region's ownership untouched")
	assert.Equal(t, int64(1), *repo.regions[1].OwnerLeaflabUserID)
}

// TestReparentRegion_AdminNonOwner_NotFound_NoWrite: an admin may not
// re-parent a region they do not own (FR 3920b43f).
func TestReparentRegion_AdminNonOwner_NotFound_NoWrite(t *testing.T) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.users["admin-sub"] = 2
	repo.admins[2] = true
	seedFakeRegion(repo, 1, "owner-root", 0, 1)
	seedFakeRegion(repo, 2, "admin-root", 0, 2)
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.ReparentRegion(claimsCtx("admin-sub", "admin"), &pb.ReparentRegionRequest{RegionId: 1, ParentRegionId: 2})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Empty(t, repo.reparentedRegions)
}

// -- #2316: GetRegionTree (FR6) unit tests ------------------------------------
//
// The tree is built from the caller's owned regions and counts the caller's
// visible sensors, so these use membershipFakeRepo, whose sensor fixture the
// server scopes itself.

// TestGetRegionTree_Assembly_OrderingAndCounts: a two-level tree with
// alphabetically shuffled regions verifies sibling ordering, parent-child
// attachment, only-count vs inclusive-count, and that a leaf's inclusive
// count equals its direct count.
func TestGetRegionTree_Assembly_OrderingAndCounts(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users["viewer-sub"] = 1
	repo.owners[3] = 1
	seedFakeRegion(repo.fakeRepository, 1, "zoo", 0, 1)
	seedFakeRegion(repo.fakeRepository, 2, "apple", 1, 1)
	seedFakeRegion(repo.fakeRepository, 3, "mango", 1, 1)
	repo.sensors = []SensorSummaryRow{
		{SensorID: 1, BoardID: 3, RegionID: int64Ptr(1)},
		{SensorID: 2, BoardID: 3, RegionID: int64Ptr(1)},
		{SensorID: 3, BoardID: 3, RegionID: int64Ptr(3)},
		{SensorID: 4, BoardID: 3, RegionID: int64Ptr(3)},
		{SensorID: 5, BoardID: 3, RegionID: int64Ptr(3)},
		{SensorID: 6, BoardID: 3, RegionID: int64Ptr(3)},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	resp, err := srv.GetRegionTree(claimsCtx("viewer-sub"), &pb.GetRegionTreeRequest{RootRegionId: 0})
	require.NoError(t, err)
	require.Len(t, resp.Regions, 1)

	root := resp.Regions[0]
	assert.Equal(t, int64(1), root.RegionId)
	assert.Equal(t, "zoo", root.Name)
	assert.Equal(t, int64(2), root.SensorCount)
	// inclusive = zoo(2) + apple(0) + mango(4)
	assert.Equal(t, int64(6), root.InclusiveSensorCount)

	require.Len(t, root.Children, 2)
	// Alphabetical sibling order, not row order (FR6).
	assert.Equal(t, "apple", root.Children[0].Name)
	assert.Equal(t, "mango", root.Children[1].Name)
	assert.Equal(t, int64(0), root.Children[0].SensorCount)
	assert.Equal(t, int64(0), root.Children[0].InclusiveSensorCount,
		"a leaf's inclusive count equals its own direct count")
	assert.Equal(t, int64(4), root.Children[1].SensorCount)
	assert.Equal(t, int64(4), root.Children[1].InclusiveSensorCount)
}

// TestGetRegionTree_DrillDown_SubtreeOnlyAndNotFound: a non-zero
// root_region_id returns that region as the single top node with counts
// folded over only its own subtree. A root the caller does not own, or
// an unknown one, is codes.NotFound.
func TestGetRegionTree_DrillDown_SubtreeOnlyAndNotFound(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users["viewer-sub"] = 1
	repo.owners[3] = 1
	seedFakeRegion(repo.fakeRepository, 1, "root", 0, 1)
	seedFakeRegion(repo.fakeRepository, 2, "child", 1, 1)
	seedFakeRegion(repo.fakeRepository, 5, "other-tree", 0, 1)
	seedFakeRegion(repo.fakeRepository, 7, "theirs", 0, 2)
	repo.sensors = []SensorSummaryRow{
		{SensorID: 1, BoardID: 3, RegionID: int64Ptr(1)},
		{SensorID: 2, BoardID: 3, RegionID: int64Ptr(2)},
		{SensorID: 3, BoardID: 3, RegionID: int64Ptr(2)},
		{SensorID: 4, BoardID: 3, RegionID: int64Ptr(2)},
		{SensorID: 5, BoardID: 3, RegionID: int64Ptr(5)},
		{SensorID: 6, BoardID: 3, RegionID: int64Ptr(5)},
		{SensorID: 7, BoardID: 3, RegionID: int64Ptr(5)},
		{SensorID: 8, BoardID: 3, RegionID: int64Ptr(5)},
		{SensorID: 9, BoardID: 3, RegionID: int64Ptr(5)},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	resp, err := srv.GetRegionTree(claimsCtx("viewer-sub"), &pb.GetRegionTreeRequest{RootRegionId: 1})
	require.NoError(t, err)
	require.Len(t, resp.Regions, 1)
	assert.Equal(t, "root", resp.Regions[0].Name)
	assert.Equal(t, int64(4), resp.Regions[0].InclusiveSensorCount,
		"drill-down counts fold only the drilled-into subtree")
	require.Len(t, resp.Regions[0].Children, 1)
	assert.Empty(t, resp.Regions[0].Children[0].Children,
		"the drill-down response contains only the drilled-into subtree")

	for _, root := range []int64{999, 7} {
		_, err = srv.GetRegionTree(claimsCtx("viewer-sub"), &pb.GetRegionTreeRequest{RootRegionId: root})
		require.Error(t, err, "root %d", root)
		assert.Equal(t, codes.NotFound, status.Code(err), "root %d", root)
	}
}

// Mine > Theirs > Mine2 and a sensor on another owner's board: Mine2 is a
// top-level node with no trace of Theirs, and only the caller's sensors count.
func TestGetRegionTree_OtherOwnersRegionsAndSensorsAreNotShown(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users["viewer-sub"] = 1
	repo.owners[3] = 1
	repo.owners[4] = 2
	seedFakeRegion(repo.fakeRepository, 10, "Mine", 0, 1)
	seedFakeRegion(repo.fakeRepository, 11, "Theirs", 10, 2)
	seedFakeRegion(repo.fakeRepository, 12, "Mine2", 11, 1)
	repo.sensors = []SensorSummaryRow{
		{SensorID: 20, BoardID: 3, RegionID: int64Ptr(12)},
		{SensorID: 21, BoardID: 3, RegionID: int64Ptr(11)},
		{SensorID: 22, BoardID: 4, RegionID: int64Ptr(12)},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	resp, err := srv.GetRegionTree(claimsCtx("viewer-sub"), &pb.GetRegionTreeRequest{RootRegionId: 0})
	require.NoError(t, err)
	require.Len(t, resp.Regions, 2)
	mine, mine2 := resp.Regions[0], resp.Regions[1]
	assert.Equal(t, "Mine", mine.Name)
	assert.Equal(t, "Mine", mine.FullPath)
	assert.Equal(t, int64(0), mine.InclusiveSensorCount)
	assert.Empty(t, mine.Children)
	assert.Equal(t, "Mine2", mine2.Name)
	assert.Equal(t, "Mine2", mine2.FullPath)
	assert.Equal(t, int64(1), mine2.SensorCount, "the other owner's sensor on Mine2 is not counted")
	assert.Empty(t, mine2.Children)

	drill, err := srv.GetRegionTree(claimsCtx("viewer-sub"), &pb.GetRegionTreeRequest{RootRegionId: 10})
	require.NoError(t, err)
	require.Len(t, drill.Regions, 1)
	assert.Equal(t, "Mine", drill.Regions[0].Name)
	assert.Empty(t, drill.Regions[0].Children)
}

func int64Ptr(v int64) *int64 {
	return &v
}
