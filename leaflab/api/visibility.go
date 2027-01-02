package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// VisibleBoard is a board the caller may see (owned, or shared view-only) and
// the history window they may read. A zero HistoryFrom means the full history
// is visible.
type VisibleBoard struct {
	BoardID     int64
	DeviceID    string
	HistoryFrom time.Time
	// OwnerDisplayName and AccessLevel name the board's owner and the
	// caller's level, carried onto read responses that include shared boards.
	OwnerDisplayName string
	AccessLevel      AccessLevel
	// Shared is true when access comes from a share (friend or household),
	// not ownership. Writes and the own-only read default both follow it.
	Shared bool
	// Household is true when access comes from a household grant, which reads
	// the board as its owner does within the current ownership (M17-04).
	Household bool
	// Support is true when access comes from an honoured support grant.
	Support bool
}

// OwnerViews reports whether the caller reads the board as its owner does
// within the current ownership: an owner, a household member or a support
// view. A friend grant sees only the board name, owner name, sensors and
// readings.
func (b VisibleBoard) OwnerViews() bool {
	return !b.Shared || b.Household
}

// HidesPlacement reports whether the caller is shown a placement as "somewhere
// not shared" rather than blank: a household member whose household has not
// also been shared the location. A friend grant is never told the placement.
func (b VisibleBoard) HidesPlacement() bool {
	return b.Shared && b.Household
}

// Sees reports whether t falls inside the caller's history window.
func (b VisibleBoard) Sees(t time.Time) bool {
	return b.HistoryFrom.IsZero() || !t.Before(b.HistoryFrom)
}

// Clamp returns the later of t and the start of the history window.
func (b VisibleBoard) Clamp(t time.Time) time.Time {
	if b.HistoryFrom.IsZero() || !t.Before(b.HistoryFrom) {
		return t
	}
	return b.HistoryFrom
}

// ClampPeriod clamps a [from, to) period to the history window. ok is false
// when the period ended at or before the window's start.
func (b VisibleBoard) ClampPeriod(from time.Time, to *time.Time) (time.Time, bool) {
	if !b.HistoryFrom.IsZero() && to != nil && !to.After(b.HistoryFrom) {
		return time.Time{}, false
	}
	return b.Clamp(from), true
}

// VisibleRegion is a region the caller may see: owned, or shared with the
// caller's household (M17-05). ParentID is nil when the parent is not also
// visible, so a region under a foreign or unshared parent reads as top level
// and never exposes the parent.
type VisibleRegion struct {
	RegionID         int64
	Name             string
	ParentID         *int64
	PathIDs          []int64
	Path             string
	OwnerDisplayName string
	// Shared is true when access comes from a household location share
	// (M17-05), not ownership. AccessLevel reports view for a shared one.
	Shared      bool
	AccessLevel AccessLevel
	// HistoryFrom is when the location entered the shared subtree: a shared
	// location's readings and placement periods start no earlier than this.
	// Zero for an owned region.
	HistoryFrom time.Time
}

// ownedRegionRow is one visible region as read from the region table, before
// its path is resolved against the caller's other visible regions.
type ownedRegionRow struct {
	RegionID         int64
	Name             string
	ParentID         *int64
	OwnerDisplayName string
	Shared           bool
	HistoryFrom      time.Time
}

// buildVisibleRegions resolves each owned region's path, walking up only
// through regions in rows. A parent absent from rows stops the walk.
func buildVisibleRegions(rows []ownedRegionRow) map[int64]VisibleRegion {
	byID := make(map[int64]ownedRegionRow, len(rows))
	for _, r := range rows {
		byID[r.RegionID] = r
	}
	out := make(map[int64]VisibleRegion, len(rows))
	for _, r := range rows {
		var ids []int64
		var names []string
		cur := r
		for range len(rows) {
			ids = append([]int64{cur.RegionID}, ids...)
			names = append([]string{cur.Name}, names...)
			if cur.ParentID == nil {
				break
			}
			parent, ok := byID[*cur.ParentID]
			if !ok {
				break
			}
			cur = parent
		}
		var parentID *int64
		if r.ParentID != nil {
			if _, ok := byID[*r.ParentID]; ok {
				pid := *r.ParentID
				parentID = &pid
			}
		}
		access := AccessChange
		if r.Shared {
			access = AccessView
		}
		out[r.RegionID] = VisibleRegion{
			RegionID:         r.RegionID,
			Name:             r.Name,
			ParentID:         parentID,
			PathIDs:          ids,
			Path:             strings.Join(names, " / "),
			OwnerDisplayName: r.OwnerDisplayName,
			Shared:           r.Shared,
			AccessLevel:      access,
			HistoryFrom:      r.HistoryFrom,
		}
	}
	return out
}

// ListVisibleBoards returns the boards userID may see (owned or shared
// view-only), keyed by board_id. userID 0 (no leaflab_user row) returns an
// empty map.
func (r *Repository) ListVisibleBoards(ctx context.Context, userID int64) (map[int64]VisibleBoard, error) {
	out := map[int64]VisibleBoard{}
	if userID == 0 {
		return out, nil
	}
	res, err := r.loadAccessResolver(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list visible boards for user %d: %w", userID, err)
	}
	for boardID, deviceID := range res.grantedBoardDeviceIDs() {
		ans := res.boardAnswer(Thing{Kind: ThingBoard, ID: boardID})
		if !ans.MaySee {
			continue
		}
		_, owned := res.boards[boardID]
		out[boardID] = VisibleBoard{
			BoardID:          boardID,
			DeviceID:         deviceID,
			HistoryFrom:      ans.Earliest,
			OwnerDisplayName: ans.OwnerDisplayName,
			AccessLevel:      ans.Level,
			Shared:           !owned,
			Household:        ans.Grant != nil && ans.Grant.Kind == GrantHouseholdBoard,
			Support:          res.supportAccessID != 0,
		}
	}
	return out, nil
}

// boardAccessLevelString renders a visible board's access level, treating an
// unset level as ownership (the historical default).
func boardAccessLevelString(v VisibleBoard) string {
	if v.AccessLevel != "" {
		return string(v.AccessLevel)
	}
	if v.Shared {
		return string(AccessView)
	}
	return string(AccessChange)
}

// scopedVisibleBoards applies the own-only default: owned boards, plus any
// shared board named explicitly by a board or sensor id, or every visible
// board when includeShared is set.
func scopedVisibleBoards(visible map[int64]VisibleBoard, includeShared bool, namedBoards, namedSensorBoards map[int64]bool) map[int64]VisibleBoard {
	if includeShared {
		return visible
	}
	out := make(map[int64]VisibleBoard, len(visible))
	for id, b := range visible {
		if !b.Shared || namedBoards[id] || namedSensorBoards[id] {
			out[id] = b
		}
	}
	return out
}

// contentOwnersForBoards names every distinct owner covered by boards.
func contentOwnersForBoards(boards map[int64]VisibleBoard) []*pb.ContentOwner {
	type ownerKey struct {
		name  string
		level string
	}
	seen := map[ownerKey]struct{}{}
	var out []*pb.ContentOwner
	for _, b := range boards {
		key := ownerKey{name: b.OwnerDisplayName, level: boardAccessLevelString(b)}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, &pb.ContentOwner{OwnerDisplayName: key.name, AccessLevel: key.level})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].GetOwnerDisplayName() != out[j].GetOwnerDisplayName() {
			return out[i].GetOwnerDisplayName() < out[j].GetOwnerDisplayName()
		}
		return out[i].GetAccessLevel() < out[j].GetAccessLevel()
	})
	return out
}

// ListVisibleRegions returns the regions userID may see -- owned regions and
// locations shared with their household (M17-05) -- keyed by region_id, with
// paths resolved through visible ancestors only. userID 0 returns an empty map.
func (r *Repository) ListVisibleRegions(ctx context.Context, userID int64) (map[int64]VisibleRegion, error) {
	if userID == 0 {
		return map[int64]VisibleRegion{}, nil
	}
	res, err := r.loadAccessResolver(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list visible regions for user %d: %w", userID, err)
	}
	owned := make([]ownedRegionRow, 0, len(res.regions)+len(res.householdLocationRegions))
	ownedIDs := make(map[int64]bool, len(res.regions))
	for regionID, g := range res.regions {
		if !res.regionAnswer(Thing{Kind: ThingRegion, ID: regionID}).MaySee {
			continue
		}
		ownedIDs[regionID] = true
		owned = append(owned, ownedRegionRow{
			RegionID:         regionID,
			Name:             g.name,
			ParentID:         g.parentID,
			OwnerDisplayName: g.ownerDisplayName,
		})
	}
	for regionID, g := range res.householdLocationRegions {
		// Owned access wins over the household location grant for the owner.
		if ownedIDs[regionID] {
			continue
		}
		if !res.householdLocationAnswer(Thing{Kind: ThingRegion, ID: regionID}).MaySee {
			continue
		}
		owned = append(owned, ownedRegionRow{
			RegionID:         regionID,
			Name:             g.name,
			ParentID:         g.parentID,
			OwnerDisplayName: g.ownerDisplayName,
			Shared:           true,
			HistoryFrom:      g.from,
		})
	}
	return buildVisibleRegions(owned), nil
}

// VisibleSensor is the caller's access to one sensor reached through a
// household location share rather than its board (M17-05): the owner's sensor
// currently placed in a shared location or one of the owner's locations
// beneath it. Limit carries the location window on its readings and placement
// periods.
type VisibleSensor struct {
	SensorID         int64
	BoardID          int64
	OwnerDisplayName string
	AccessLevel      AccessLevel
	Limit            *ReadingLimit
	// RootRegionIDs are the shared locations this sensor sits under; region
	// intervals are walked down from them over recorded tree history.
	RootRegionIDs []int64
}

// ListVisibleSensors returns the sensors userID reaches only through a
// household location share (M17-05), keyed by sensor id. Sensors on a board
// the caller may already see stay on that board's answer. userID 0 returns an
// empty map.
func (r *Repository) ListVisibleSensors(ctx context.Context, userID int64) (map[int64]VisibleSensor, error) {
	out := map[int64]VisibleSensor{}
	if userID == 0 {
		return out, nil
	}
	res, err := r.loadAccessResolver(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list visible sensors for user %d: %w", userID, err)
	}
	for sensorID, g := range res.householdLocationSensors {
		if res.boardAnswer(Thing{Kind: ThingBoard, ID: g.boardID}).MaySee {
			continue
		}
		limit := g.limit
		limit.RegionIDs = append([]int64(nil), g.limit.RegionIDs...)
		out[sensorID] = VisibleSensor{
			SensorID:         sensorID,
			BoardID:          g.boardID,
			OwnerDisplayName: g.ownerDisplayName,
			AccessLevel:      AccessView,
			Limit:            &limit,
			RootRegionIDs:    append([]int64(nil), g.rootRegionIDs...),
		}
	}
	return out, nil
}

// regionShareLeftOut reports whether a region read left out locations shared
// with the caller's household because neither include_shared nor the named
// root asked for them (M17-05).
func (s *LeafLabAPIServer) regionShareLeftOut(ctx context.Context, scope sensorReadScope, req *pb.GetRegionTreeRequest) (bool, error) {
	if req.GetIncludeShared() {
		return false, nil
	}
	if req.RootRegionId != 0 && scope.regions[req.RootRegionId].Shared {
		return false, nil
	}
	for _, r := range scope.regions {
		if r.Shared {
			return true, nil
		}
	}
	return false, nil
}

// HiddenSensorIDs returns the sensors on userID's visible boards that are
// hidden by the board's access answer. userID 0 returns an empty map.
func (r *Repository) HiddenSensorIDs(ctx context.Context, userID int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if userID == 0 {
		return out, nil
	}
	res, err := r.loadAccessResolver(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list hidden sensors for user %d: %w", userID, err)
	}
	answers := map[int64]AccessAnswer{}
	var boardIDs []int64
	add := func(boardID int64) {
		ans := res.boardAnswer(Thing{Kind: ThingBoard, ID: boardID})
		if ans.MaySee {
			answers[boardID] = ans
			boardIDs = append(boardIDs, boardID)
		}
	}
	for boardID := range res.grantedBoardDeviceIDs() {
		add(boardID)
	}
	if len(boardIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT s.sensor_id, s.board_id, srh.valid_from
		FROM sensor s
		JOIN sensor_retirement_history srh ON srh.sensor_id = s.sensor_id AND srh.valid_to IS NULL
		WHERE s.board_id = ANY($1)
	`, boardIDs)
	if err != nil {
		return nil, fmt.Errorf("list hidden sensors for user %d: %w", userID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			sensorID    int64
			boardID     int64
			retiredFrom time.Time
		)
		if err := rows.Scan(&sensorID, &boardID, &retiredFrom); err != nil {
			return nil, fmt.Errorf("scan hidden sensor row: %w", err)
		}
		if ans, ok := answers[boardID]; ok && sensorHiddenBy(ans, retiredFrom) {
			out[sensorID] = true
		}
	}
	return out, rows.Err()
}

// visibleBoard returns the board if the caller can see it. Anything else is
// NotFound, the same answer as an id that does not exist.
func (s *LeafLabAPIServer) visibleBoard(ctx context.Context, boardID int64) (VisibleBoard, error) {
	readerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return VisibleBoard{}, err
	}
	boards, err := s.repo.ListVisibleBoards(ctx, readerID)
	if err != nil {
		return VisibleBoard{}, status.Errorf(codes.Internal, "list visible boards: %v", err)
	}
	v, ok := boards[boardID]
	if !ok {
		return VisibleBoard{}, status.Errorf(codes.NotFound, "board %d not found", boardID)
	}
	return v, nil
}

// visibleSensor returns the board holding the sensor when the caller can see
// the sensor. Unknown, invisible and hidden sensors share one NotFound answer.
func (s *LeafLabAPIServer) visibleSensor(ctx context.Context, sensorID int64) (VisibleBoard, error) {
	notFound := status.Errorf(codes.NotFound, "sensor %d not found", sensorID)
	readerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return VisibleBoard{}, err
	}
	boardID, found, err := s.repo.GetBoardIDForSensor(ctx, sensorID)
	if err != nil {
		return VisibleBoard{}, status.Errorf(codes.Internal, "get board for sensor: %v", err)
	}
	if !found {
		return VisibleBoard{}, notFound
	}
	boards, err := s.repo.ListVisibleBoards(ctx, readerID)
	if err != nil {
		return VisibleBoard{}, status.Errorf(codes.Internal, "list visible boards: %v", err)
	}
	v, ok := boards[boardID]
	if !ok {
		return VisibleBoard{}, notFound
	}
	hidden, err := s.repo.HiddenSensorIDs(ctx, readerID)
	if err != nil {
		return VisibleBoard{}, status.Errorf(codes.Internal, "list hidden sensors: %v", err)
	}
	if hidden[sensorID] {
		return VisibleBoard{}, notFound
	}
	return v, nil
}

// visibleLocationSensor returns the sensor if the caller reaches it only
// through a household location share (M17-05). ok is false when it is not
// such a sensor.
func (s *LeafLabAPIServer) visibleLocationSensor(ctx context.Context, sensorID int64) (VisibleSensor, bool, error) {
	readerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return VisibleSensor{}, false, err
	}
	sensors, err := s.repo.ListVisibleSensors(ctx, readerID)
	if err != nil {
		return VisibleSensor{}, false, status.Errorf(codes.Internal, "list visible sensors: %v", err)
	}
	v, ok := sensors[sensorID]
	return v, ok, nil
}

// visibleRegion returns the region if the caller owns it, else NotFound.
func (s *LeafLabAPIServer) visibleRegion(ctx context.Context, regionID int64) (VisibleRegion, error) {
	readerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return VisibleRegion{}, err
	}
	regions, err := s.repo.ListVisibleRegions(ctx, readerID)
	if err != nil {
		return VisibleRegion{}, status.Errorf(codes.Internal, "list visible regions: %v", err)
	}
	v, ok := regions[regionID]
	if !ok || v.Shared {
		return VisibleRegion{}, status.Errorf(codes.NotFound, "region %d not found", regionID)
	}
	return v, nil
}

// filterDeviceConfigForCaller hides, from a non-full-history owner, the
// entries of earlier-retired sensors and the location ids of regions the
// caller does not own. The stored config and what the board receives are
// unchanged; this copy is for the response only.
func filterDeviceConfigForCaller(cfg *configpb.DeviceConfig, evidence []sensorConfigEvidence, hidden map[int64]bool, owned map[int64]VisibleRegion) *configpb.DeviceConfig {
	out := proto.Clone(cfg).(*configpb.DeviceConfig)
	out.Sensors = nil
	for _, sc := range cfg.GetSensors() {
		if configEntryHidden(sc, evidence, hidden) {
			continue
		}
		entry := sc
		if rid := sc.GetRegionId(); rid != 0 {
			if _, ok := owned[int64(rid)]; !ok {
				entry = proto.Clone(sc).(*configpb.SensorConfig)
				entry.RegionId = 0
			}
		}
		out.Sensors = append(out.Sensors, entry)
	}
	return out
}

// configEntryHidden reports whether a config entry belongs to a hidden sensor,
// attributing it by name in this order:
//  1. a visible sensor whose current name is the entry's, at the entry's wiring;
//  2. a visible sensor that held the name and sits at the entry's wiring, when no
//     hidden sensor was ever wired there;
//  3. a hidden sensor that ever held the name, in its history or in a pending change;
//  4. a visible sensor that ever held the name, renamed without the rename accepted.
//
// A sensor's entry is named from its name history, so an entry no sensor has
// ever held is an accepted add the board has not reported yet. It is hidden
// only when a hidden sensor sits at its wiring, which cannot be ruled out.
func configEntryHidden(sc *configpb.SensorConfig, evidence []sensorConfigEvidence, hidden map[int64]bool) bool {
	if len(hidden) == 0 {
		return false
	}
	name := sc.GetName()
	for _, ev := range evidence {
		if !hidden[ev.SensorID] && ev.CurrentName == name && ev.HasWiring && sameConfigHardware(ev.Wiring, sc) {
			return false
		}
	}
	for _, ev := range evidence {
		if !hidden[ev.SensorID] && holdsConfigName(ev, name) && sameConfigHardware(ev.Wiring, sc) && ev.HasWiring &&
			!hiddenEverWiredAt(evidence, hidden, sc) {
			return false
		}
	}
	for _, ev := range evidence {
		if hidden[ev.SensorID] && (holdsConfigName(ev, name) || holdsPendingConfigName(ev, name)) {
			return true
		}
	}
	for _, ev := range evidence {
		if !hidden[ev.SensorID] && holdsConfigName(ev, name) {
			return false
		}
	}
	for _, ev := range evidence {
		if hidden[ev.SensorID] && ev.HasWiring && sameConfigHardware(ev.Wiring, sc) {
			return true
		}
	}
	return false
}

// hiddenEverWiredAt reports whether a hidden sensor was ever at sc's hardware, or
// its past wiring is not fully recorded, so the position cannot be ruled out.
func hiddenEverWiredAt(evidence []sensorConfigEvidence, hidden map[int64]bool, sc *configpb.SensorConfig) bool {
	for _, ev := range evidence {
		if !hidden[ev.SensorID] {
			continue
		}
		if ev.WiringUnknown {
			return true
		}
		if ev.HasWiring && sameConfigHardware(ev.Wiring, sc) {
			return true
		}
		for _, w := range ev.WiringHistory {
			if sameConfigHardware(w, sc) {
				return true
			}
		}
	}
	return false
}

// holdsConfigName reports whether the sensor has ever held name.
func holdsConfigName(ev sensorConfigEvidence, name string) bool {
	for _, n := range ev.Names {
		if n == name {
			return true
		}
	}
	return false
}

// holdsPendingConfigName reports whether a name or add change on the sensor
// carried name, accepted or not. The board may have acked it without reporting it back.
func holdsPendingConfigName(ev sensorConfigEvidence, name string) bool {
	for _, n := range ev.PendingNames {
		if n == name {
			return true
		}
	}
	return false
}

// sameConfigHardware matches an inventory sensor to a config entry by bus
// address and mux path, and by sensor type unless either side leaves it unset.
func sameConfigHardware(inv configcompose.InventorySensor, sc *configpb.SensorConfig) bool {
	if inv.I2CAddress != sc.GetI2CAddress() || len(inv.MuxPath) != len(sc.GetMuxPath()) {
		return false
	}
	for i, hop := range inv.MuxPath {
		other := sc.GetMuxPath()[i]
		if hop.GetMuxAddress() != other.GetMuxAddress() || hop.GetMuxChannel() != other.GetMuxChannel() {
			return false
		}
	}
	return inv.SensorType == sc.GetSensorType() || inv.SensorType == 0 || sc.GetSensorType() == 0
}
