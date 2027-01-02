package main

// Append-only record of who changed a board (M17-06). Every board write a
// handler performs records one row naming the actor, the credential behind an
// API token or agent change, when it happened, and the previous and new
// values, detailed enough to undo by hand. Reads show the last change and a
// recent change list to the owner and household members only (FieldBoardChanges).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
)

// boardChangeKind names one kind of recorded board change.
const (
	boardChangeKindRename          = "board_rename"
	boardChangeKindSensorAdd       = "sensor_add"
	boardChangeKindSensorRewire    = "sensor_rewire"
	boardChangeKindSensorRename    = "sensor_rename"
	boardChangeKindSensorRetire    = "sensor_retire"
	boardChangeKindSensorUnretire  = "sensor_unretire"
	boardChangeKindSensorEnable    = "sensor_enable"
	boardChangeKindSensorPoll      = "sensor_poll_interval"
	boardChangeKindConfigPush      = "config_push"
	boardChangeKindBoardPlacement  = "board_placement"
	boardChangeKindSensorPlacement = "sensor_placement"
)

// boardChangeRecord is one row of board_change_log. SensorID is nil when the
// change is not about one sensor; CredentialID is nil when a signed-in web
// user made the change rather than a token or agent. PreviousValue and
// NewValue are JSON text, nil when the change has no value on that side.
type boardChangeRecord struct {
	BoardChangeLogID int64
	BoardID          int64
	ChangedAt        time.Time
	ActorUserID      int64
	// ActorDisplayName is filled on reads; display name only, never email.
	ActorDisplayName string
	CredentialID     *uuid.UUID
	ChangeKind       string
	SensorID         *int64
	// SensorName is the sensor's name: filled on writes with the name the
	// sensor had then and on reads with its current name.
	SensorName    string
	Summary       string
	PreviousValue json.RawMessage
	NewValue      json.RawMessage
}

// boardChangeStore backs board_change_log. It is a subset of *Repository.
type boardChangeStore interface {
	// InsertBoardChange appends one change and returns its id.
	InsertBoardChange(ctx context.Context, rec boardChangeRecord) (int64, error)
	// ListBoardChanges returns a board's changes newest first, at most limit
	// rows (limit <= 0 means the default).
	ListBoardChanges(ctx context.Context, boardID int64, limit int) ([]boardChangeRecord, error)
	// GetLatestBoardChange returns a board's newest change; found is false
	// when the board has none.
	GetLatestBoardChange(ctx context.Context, boardID int64) (boardChangeRecord, bool, error)
}

// boardChangeDefaultLimit bounds the recent change list returned with a
// board, and is ListBoardChanges' limit when the request leaves it unset.
const boardChangeDefaultLimit = 20

// boardChangeMaxLimit caps the recent change list and ListBoardChanges' limit.
const boardChangeMaxLimit = 100

// boardChangeName is the recorded value of a rename: {"name": "..."}.
type boardChangeName struct {
	Name string `json:"name"`
}

// boardChangeRegion is the recorded value of a placement; a nil region_id is
// the unplaced state.
type boardChangeRegion struct {
	RegionID *int64 `json:"region_id"`
}

// boardChangeRetired is the recorded value of a retire or undo-retire.
type boardChangeRetired struct {
	Retired bool `json:"retired"`
}

// boardChangeEnabled is the recorded value of enabling or disabling a sensor.
type boardChangeEnabled struct {
	Enabled bool `json:"enabled"`
}

// boardChangePollInterval is a sensor's recorded poll interval in ms.
type boardChangePollInterval struct {
	PollIntervalMs uint32 `json:"poll_interval_ms"`
}

// boardChangeMuxHop is one hop of a recorded mux_path.
type boardChangeMuxHop struct {
	MuxAddress uint32 `json:"mux_address"`
	MuxChannel uint32 `json:"mux_channel"`
}

// boardChangeWiring is a sensor's recorded wiring, with its name for an added
// sensor.
type boardChangeWiring struct {
	Name       string              `json:"name,omitempty"`
	SensorType string              `json:"sensor_type,omitempty"`
	ChipType   string              `json:"chip_type,omitempty"`
	I2CAddress uint32              `json:"i2c_address"`
	MuxPath    []boardChangeMuxHop `json:"mux_path"`
}

// boardChangeConfigPush is the recorded config push: the device_config
// version the push wrote, which holds the whole configuration sent.
type boardChangeConfigPush struct {
	Version int64 `json:"version"`
}

// boardChangeValue renders one side of a change as recorded JSON. A nil v is
// the side a change does not have, and is stored as NULL.
func boardChangeValue(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return raw
}

// nullableBoardChangeJSON renders a recorded value for its jsonb column: nil
// when the change has no value on that side.
func nullableBoardChangeJSON(raw json.RawMessage) any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	return string(trimmed)
}

// boardChangeChipTypeName renders a chip type as its catalog name.
func boardChangeChipTypeName(c configpb.ChipType) string {
	if c == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(c.String(), "CHIP_TYPE_"))
}

// boardChangeSensorTypeName renders a sensor type as its catalog name.
func boardChangeSensorTypeName(t firmwarepb.SensorType) string {
	if t == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(t.String(), "SENSOR_TYPE_"))
}

// boardChangeWiringValue renders a sensor's wiring as recorded JSON,
// including its name when withName names an added sensor.
func boardChangeWiringValue(cfg *configpb.SensorConfig, withName bool) json.RawMessage {
	wiring := boardChangeWiring{
		ChipType:   boardChangeChipTypeName(cfg.GetChipType()),
		SensorType: boardChangeSensorTypeName(cfg.GetSensorType()),
		I2CAddress: cfg.GetI2CAddress(),
		MuxPath:    make([]boardChangeMuxHop, 0, len(cfg.GetMuxPath())),
	}
	if withName {
		wiring.Name = cfg.GetName()
	}
	for _, hop := range cfg.GetMuxPath() {
		wiring.MuxPath = append(wiring.MuxPath, boardChangeMuxHop{
			MuxAddress: hop.GetMuxAddress(), MuxChannel: hop.GetMuxChannel(),
		})
	}
	return boardChangeValue(wiring)
}

// sensorEnabled reports a sensor config's effective enabled state: unset
// means enabled.
func sensorEnabled(cfg *configpb.SensorConfig) bool {
	if cfg == nil {
		return true
	}
	return cfg.Enabled == nil || cfg.GetEnabled()
}

// -- Recording -----------------------------------------------------------------

// recordBoardChange appends one change under the caller in ctx.
func (s *LeafLabAPIServer) recordBoardChange(ctx context.Context, rec boardChangeRecord) error {
	return s.recordBoardChanges(ctx, rec)
}

// recordBoardChanges appends recs to board_change_log in order, stamping the
// actor and credential from ctx once for the whole write. The actor is the
// caller, or the ActorUserID a handler already resolved; actor_credential_id
// is the token or agent credential in ctx when one authenticated the call.
func (s *LeafLabAPIServer) recordBoardChanges(ctx context.Context, recs ...boardChangeRecord) error {
	if len(recs) == 0 {
		return nil
	}
	actorUserID := recs[0].ActorUserID
	if actorUserID == 0 {
		resolved, err := s.callerUserID(ctx)
		if err != nil {
			return err
		}
		actorUserID = resolved
	}
	credentialID, hasCredential := credentialIDFromContext(ctx)
	changedAt := s.now()
	for _, rec := range recs {
		if rec.ActorUserID == 0 {
			rec.ActorUserID = actorUserID
		}
		if hasCredential {
			id := credentialID
			rec.CredentialID = &id
		}
		if rec.ChangedAt.IsZero() {
			rec.ChangedAt = changedAt
		}
		if _, err := s.repo.InsertBoardChange(ctx, rec); err != nil {
			return status.Errorf(codes.Internal, "record board change: %v", err)
		}
	}
	return nil
}

// boardRenameChange records a board's name changing.
func boardRenameChange(boardID int64, previous, next string, actorUserID int64) boardChangeRecord {
	summary := fmt.Sprintf("named board %q", next)
	if previous != "" {
		summary = fmt.Sprintf("renamed board from %q to %q", previous, next)
	}
	return boardChangeRecord{
		BoardID: boardID, ActorUserID: actorUserID, ChangeKind: boardChangeKindRename,
		Summary:       summary,
		PreviousValue: boardChangeValue(boardChangeName{Name: previous}),
		NewValue:      boardChangeValue(boardChangeName{Name: next}),
	}
}

// boardPlacementChange records a board's recorded location changing; a nil
// side is the unplaced state.
func boardPlacementChange(boardID int64, previous, next *int64, actorUserID int64) boardChangeRecord {
	var summary string
	switch {
	case next == nil && previous == nil:
		summary = "cleared the board's location"
	case next == nil:
		summary = fmt.Sprintf("cleared the board's location (was location %d)", *previous)
	case previous == nil:
		summary = fmt.Sprintf("placed the board in location %d", *next)
	default:
		summary = fmt.Sprintf("moved the board from location %d to location %d", *previous, *next)
	}
	return boardChangeRecord{
		BoardID: boardID, ActorUserID: actorUserID, ChangeKind: boardChangeKindBoardPlacement,
		Summary:       summary,
		PreviousValue: boardChangeValue(boardChangeRegion{RegionID: previous}),
		NewValue:      boardChangeValue(boardChangeRegion{RegionID: next}),
	}
}

// boardSensorPlacementChange records a sensor moving to a location; previous
// nil is the unplaced state.
func boardSensorPlacementChange(boardID, sensorID int64, sensorName string, previous *int64, next int64) boardChangeRecord {
	summary := fmt.Sprintf("placed sensor %q in location %d", sensorName, next)
	if previous != nil {
		summary = fmt.Sprintf("moved sensor %q from location %d to location %d", sensorName, *previous, next)
	}
	placed := next
	return boardChangeRecord{
		BoardID: boardID, SensorID: &sensorID, SensorName: sensorName,
		ChangeKind: boardChangeKindSensorPlacement, Summary: summary,
		PreviousValue: boardChangeValue(boardChangeRegion{RegionID: previous}),
		NewValue:      boardChangeValue(boardChangeRegion{RegionID: &placed}),
	}
}

// boardSensorChanges builds one record per sensor change a write makes: add,
// rewire, rename, enable/disable and poll interval. before is the board's
// composed sensors before the write; each change's previous value is read
// from it.
func boardSensorChanges(boardID int64, before []configcompose.ComposedSensor, changes []configcompose.DesiredChange) []boardChangeRecord {
	previous := make(map[int64]*configpb.SensorConfig, len(before))
	for _, b := range before {
		if b.SensorID != 0 {
			previous[b.SensorID] = b.Config
		}
	}
	var out []boardChangeRecord
	for _, c := range changes {
		var old *configpb.SensorConfig
		if c.SensorID != nil {
			old = previous[*c.SensorID]
		}
		rec := boardChangeRecord{BoardID: boardID}
		switch c.Field {
		case configcompose.FieldAdd:
			name := c.Value.GetName()
			rec.ChangeKind = boardChangeKindSensorAdd
			rec.SensorName = name
			rec.Summary = fmt.Sprintf("added sensor %q", name)
			rec.NewValue = boardChangeWiringValue(c.Value, true)
		case configcompose.FieldWiring:
			rec.ChangeKind = boardChangeKindSensorRewire
			rec.SensorID = c.SensorID
			rec.SensorName = old.GetName()
			rec.Summary = fmt.Sprintf("rewired sensor %q to address %d", rec.SensorName, c.Value.GetI2CAddress())
			rec.PreviousValue = boardChangeWiringValue(old, false)
			rec.NewValue = boardChangeWiringValue(c.Value, false)
		case configcompose.FieldName:
			rec.ChangeKind = boardChangeKindSensorRename
			rec.SensorID = c.SensorID
			rec.SensorName = c.Value.GetName()
			rec.Summary = fmt.Sprintf("renamed sensor %q to %q", old.GetName(), rec.SensorName)
			rec.PreviousValue = boardChangeValue(boardChangeName{Name: old.GetName()})
			rec.NewValue = boardChangeValue(boardChangeName{Name: c.Value.GetName()})
		case configcompose.FieldEnabled:
			rec.ChangeKind = boardChangeKindSensorEnable
			rec.SensorID = c.SensorID
			rec.SensorName = old.GetName()
			enabled := c.Value.GetEnabled()
			action := "disabled"
			if enabled {
				action = "enabled"
			}
			rec.Summary = fmt.Sprintf("%s sensor %q", action, rec.SensorName)
			rec.PreviousValue = boardChangeValue(boardChangeEnabled{Enabled: sensorEnabled(old)})
			rec.NewValue = boardChangeValue(boardChangeEnabled{Enabled: enabled})
		case configcompose.FieldPollInterval:
			rec.ChangeKind = boardChangeKindSensorPoll
			rec.SensorID = c.SensorID
			rec.SensorName = old.GetName()
			rec.Summary = fmt.Sprintf("set sensor %q poll interval to %d ms", rec.SensorName, c.Value.GetPollIntervalMs())
			rec.PreviousValue = boardChangeValue(boardChangePollInterval{PollIntervalMs: old.GetPollIntervalMs()})
			rec.NewValue = boardChangeValue(boardChangePollInterval{PollIntervalMs: c.Value.GetPollIntervalMs()})
		default:
			continue
		}
		out = append(out, rec)
	}
	return out
}

// boardConfigPushChange records a whole-board push and the device_config
// version it wrote.
func boardConfigPushChange(boardID, version int64) boardChangeRecord {
	return boardChangeRecord{
		BoardID: boardID, ChangeKind: boardChangeKindConfigPush,
		Summary:  fmt.Sprintf("pushed config version %d", version),
		NewValue: boardChangeValue(boardChangeConfigPush{Version: version}),
	}
}

// boardSensorNames maps each sensor of an inventory to its name.
func boardSensorNames(inventory []configcompose.InventorySensor) map[int64]string {
	names := make(map[int64]string, len(inventory))
	for _, inv := range inventory {
		names[inv.SensorID] = inv.Name
	}
	return names
}

// boardRetireChanges builds one sensor_retire record per sensor id.
func boardRetireChanges(boardID int64, ids []int64, names map[int64]string) []boardChangeRecord {
	out := make([]boardChangeRecord, 0, len(ids))
	for _, id := range ids {
		sensorID := id
		name := names[id]
		out = append(out, boardChangeRecord{
			BoardID: boardID, SensorID: &sensorID, SensorName: name,
			ChangeKind:    boardChangeKindSensorRetire,
			Summary:       fmt.Sprintf("retired sensor %q", name),
			PreviousValue: boardChangeValue(boardChangeRetired{Retired: false}),
			NewValue:      boardChangeValue(boardChangeRetired{Retired: true}),
		})
	}
	return out
}

// boardUnretireChanges builds one sensor_unretire record per sensor retired
// before the write and not retired after it: adding a sensor of a retired
// one's name brings that sensor back.
func boardUnretireChanges(boardID int64, before, after []configcompose.InventorySensor) []boardChangeRecord {
	retired := make(map[int64]bool, len(before))
	for _, inv := range before {
		retired[inv.SensorID] = inv.Retired
	}
	var out []boardChangeRecord
	for _, inv := range after {
		was, known := retired[inv.SensorID]
		if !known || !was || inv.Retired {
			continue
		}
		sensorID := inv.SensorID
		out = append(out, boardChangeRecord{
			BoardID: boardID, SensorID: &sensorID, SensorName: inv.Name,
			ChangeKind:    boardChangeKindSensorUnretire,
			Summary:       fmt.Sprintf("unretired sensor %q", inv.Name),
			PreviousValue: boardChangeValue(boardChangeRetired{Retired: true}),
			NewValue:      boardChangeValue(boardChangeRetired{Retired: false}),
		})
	}
	return out
}

// sensorRetireRecords builds the sensor_retire records for the sensors a
// write retired, naming each from the inventory or its sensor row.
func (s *LeafLabAPIServer) sensorRetireRecords(ctx context.Context, boardID int64, ids []int64, inventory []configcompose.InventorySensor) ([]boardChangeRecord, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	names := boardSensorNames(inventory)
	var missing []int64
	for _, id := range ids {
		if names[id] == "" {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		sensors, err := s.repo.QuerySensors(ctx, missing)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "query sensors: %v", err)
		}
		for _, qs := range sensors {
			names[qs.SensorID] = qs.Name
		}
	}
	return boardRetireChanges(boardID, ids, names), nil
}

// writeSensorChangeRecords builds every change record one validated sensor
// write makes: its sensor changes, the retirements its consent retired, and
// the retired sensors an add brought back. in is the board's state before the
// write.
func (s *LeafLabAPIServer) writeSensorChangeRecords(ctx context.Context, boardID int64, in configcompose.ComposeInput, consent configcompose.Consent) ([]boardChangeRecord, error) {
	before, _ := configcompose.Resolve(in)
	recs := boardSensorChanges(boardID, before, consent.Changes)
	retires, err := s.sensorRetireRecords(ctx, boardID, consent.RetireIDs(), in.Inventory)
	if err != nil {
		return nil, err
	}
	recs = append(recs, retires...)
	adds := slices.ContainsFunc(consent.Changes, func(c configcompose.DesiredChange) bool {
		return c.Field == configcompose.FieldAdd
	})
	if !adds {
		return recs, nil
	}
	after, err := s.repo.ListSensorInventoryForBoard(ctx, boardID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list sensor inventory: %v", err)
	}
	return append(recs, boardUnretireChanges(boardID, in.Inventory, after)...), nil
}

// -- Reading -------------------------------------------------------------------

// boardChangeVisibleFor reports whether a caller with board view v may read
// rec: inside their history window, and not about a hidden sensor.
func boardChangeVisibleFor(rec boardChangeRecord, v VisibleBoard, hidden map[int64]bool) bool {
	if !v.Sees(rec.ChangedAt) {
		return false
	}
	return rec.SensorID == nil || !hidden[*rec.SensorID]
}

// boardChangesForCaller keeps the changes a caller may read.
func boardChangesForCaller(records []boardChangeRecord, v VisibleBoard, hidden map[int64]bool) []boardChangeRecord {
	out := make([]boardChangeRecord, 0, len(records))
	for _, rec := range records {
		if boardChangeVisibleFor(rec, v, hidden) {
			out = append(out, rec)
		}
	}
	return out
}

// boardLatestChange returns the board's most recent change for a caller who
// sees the board as its owner does: the owner, a household member it is
// shared with or an honoured support view. A friend grant gets none.
func (s *LeafLabAPIServer) boardLatestChange(ctx context.Context, boardID int64, v VisibleBoard, hidden map[int64]bool) (*pb.BoardChange, error) {
	if !v.OwnerViews() {
		return nil, nil
	}
	latest, found, err := s.repo.GetLatestBoardChange(ctx, boardID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get latest board change: %v", err)
	}
	if !found || !boardChangeVisibleFor(latest, v, hidden) {
		return nil, nil
	}
	return boardChangeProto(latest), nil
}

// sensorPlacement returns a sensor's current name and region on the board,
// for recording a placement's previous value. An unknown sensor is blank and
// unplaced.
func (s *LeafLabAPIServer) sensorPlacement(ctx context.Context, boardID, sensorID int64) (string, *int64, error) {
	rows, err := s.repo.ListSensorRegionsForBoard(ctx, boardID)
	if err != nil {
		return "", nil, status.Errorf(codes.Internal, "list sensor regions: %v", err)
	}
	for _, row := range rows {
		if row.SensorID == sensorID {
			return row.SensorName, row.RegionID, nil
		}
	}
	return "", nil, nil
}

// boardChangesForDetail returns a board's last visible change and its recent
// changes for a caller who sees the board as its owner does. A friend grant
// sees neither.
func (s *LeafLabAPIServer) boardChangesForDetail(ctx context.Context, boardID int64, v VisibleBoard, hidden map[int64]bool) (*pb.BoardChange, []*pb.BoardChange, error) {
	if !v.OwnerViews() {
		return nil, nil, nil
	}
	records, err := s.repo.ListBoardChanges(ctx, boardID, boardChangeMaxLimit)
	if err != nil {
		return nil, nil, status.Errorf(codes.Internal, "list board changes: %v", err)
	}
	visible := boardChangesForCaller(records, v, hidden)
	if len(visible) > boardChangeDefaultLimit {
		visible = visible[:boardChangeDefaultLimit]
	}
	recent := make([]*pb.BoardChange, 0, len(visible))
	for _, rec := range visible {
		recent = append(recent, boardChangeProto(rec))
	}
	var last *pb.BoardChange
	if len(recent) > 0 {
		last = recent[0]
	}
	return last, recent, nil
}

// ListBoardChanges returns a board's recorded changes, newest first. The
// board's owner, a household member it is shared with and an honoured support
// view see them; friends, location-only viewers and everyone else get
// NotFound, the same answer as an unknown board.
func (s *LeafLabAPIServer) ListBoardChanges(ctx context.Context, req *pb.ListBoardChangesRequest) (*pb.ListBoardChangesResponse, error) {
	notFound := status.Errorf(codes.NotFound, "board %d not found", req.BoardId)
	limit := int(req.GetLimit())
	if limit < 0 {
		return nil, status.Error(codes.InvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = boardChangeDefaultLimit
	}
	if limit > boardChangeMaxLimit {
		limit = boardChangeMaxLimit
	}

	v, hidden, err := s.callerBoardReadWindow(ctx, req.BoardId)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, notFound
	}
	records, err := s.repo.ListBoardChanges(ctx, req.BoardId, boardChangeMaxLimit)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list board changes: %v", err)
	}
	visible := boardChangesForCaller(records, *v, hidden)
	if len(visible) > limit {
		visible = visible[:limit]
	}
	resp := &pb.ListBoardChangesResponse{Changes: make([]*pb.BoardChange, 0, len(visible))}
	for _, rec := range visible {
		resp.Changes = append(resp.Changes, boardChangeProto(rec))
	}

	supportReq, supportActive, err := s.resolveSupportForRequest(ctx)
	if err != nil {
		return nil, err
	}
	if supportActive {
		views := make([]supportView, 0, 1+len(resp.Changes))
		bv, err := s.supportBoardView(ctx, req.BoardId)
		if err != nil {
			return nil, err
		}
		views = append(views, bv)
		seen := map[int64]bool{}
		for _, change := range resp.Changes {
			if change.SensorId == 0 || seen[change.SensorId] {
				continue
			}
			seen[change.SensorId] = true
			views = append(views, s.supportSensorView(ctx, change.SensorId, change.SensorName))
		}
		if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

// boardChangeProto converts one stored change to its wire shape.
func boardChangeProto(rec boardChangeRecord) *pb.BoardChange {
	out := &pb.BoardChange{
		BoardChangeLogId: rec.BoardChangeLogID,
		BoardId:          rec.BoardID,
		ActorDisplayName: rec.ActorDisplayName,
		ByApiKey:         rec.CredentialID != nil,
		ChangeKind:       rec.ChangeKind,
		SensorId:         safeDeref(rec.SensorID),
		SensorName:       rec.SensorName,
		Summary:          rec.Summary,
		PreviousValue:    string(rec.PreviousValue),
		NewValue:         string(rec.NewValue),
	}
	if !rec.ChangedAt.IsZero() {
		out.ChangedAt = timestamppb.New(rec.ChangedAt)
	}
	return out
}
