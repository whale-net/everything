package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/whale-net/everything/manmanv2/api/repository"
	"github.com/whale-net/everything/manmanv2/api/repository/postgres"
	manman "github.com/whale-net/everything/manmanv2/models"
	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeActionStore is an in-memory actionStore. Game actions are keyed by
// game id; scope load/save and session lists return canned values.
type fakeActionStore struct {
	gameActions    map[int64][]*manman.ActionDefinition
	loaded         *repository.ActionScope
	saveErr        error
	savedKey       repository.ActionScopeKey
	savedEntries   []*repository.ActionScopeEntry
	savedMeta      repository.ScopeSaveMeta
	saveCalls      int
	sessionActions []*manman.ActionDefinition
}

func (f *fakeActionStore) LoadActionScope(_ context.Context, key repository.ActionScopeKey) (*repository.ActionScope, error) {
	if f.loaded == nil {
		return &repository.ActionScope{Key: key}, nil
	}
	return f.loaded, nil
}

func (f *fakeActionStore) SaveActionScope(_ context.Context, key repository.ActionScopeKey, entries []*repository.ActionScopeEntry, meta repository.ScopeSaveMeta) (*repository.ActionScope, error) {
	f.saveCalls++
	f.savedKey, f.savedEntries, f.savedMeta = key, entries, meta
	if f.saveErr != nil {
		return nil, f.saveErr
	}
	return &repository.ActionScope{Key: key, Version: meta.ExpectedVersion + 1, Actions: entries}, nil
}

func (f *fakeActionStore) Get(_ context.Context, id int64) (*manman.ActionDefinition, []*postgres.ActionInputFieldWithOptions, error) {
	for _, list := range f.gameActions {
		for _, a := range list {
			if a.ActionID == id {
				return a, nil, nil
			}
		}
	}
	for _, a := range f.sessionActions {
		if a.ActionID == id {
			return a, nil, nil
		}
	}
	return nil, nil, errors.New("not found")
}

func (f *fakeActionStore) GetSessionActions(context.Context, int64) ([]*manman.ActionDefinition, error) {
	return f.sessionActions, nil
}

func (f *fakeActionStore) ListByLevel(_ context.Context, level string, id int64) ([]*manman.ActionDefinition, error) {
	if level != manman.ActionLevelGame {
		return nil, nil
	}
	return f.gameActions[id], nil
}

func (f *fakeActionStore) LogExecution(context.Context, *manman.ActionExecution) error { return nil }
func (f *fakeActionStore) Create(context.Context, *manman.ActionDefinition, []*manman.ActionInputField, []*manman.ActionInputOption) (int64, error) {
	return 0, nil
}
func (f *fakeActionStore) Update(context.Context, *manman.ActionDefinition, []*manman.ActionInputField, []*manman.ActionInputOption) error {
	return nil
}
func (f *fakeActionStore) Delete(context.Context, int64) error { return nil }

type fakeActionGameConfigRepo struct {
	repository.GameConfigRepository
	configs map[int64]*manman.GameConfig
}

func (f *fakeActionGameConfigRepo) Get(_ context.Context, id int64) (*manman.GameConfig, error) {
	if c, ok := f.configs[id]; ok {
		return c, nil
	}
	return nil, errors.New("no rows")
}

type fakeActionSessionRepo struct {
	repository.SessionRepository
	sessions map[int64]*manman.Session
}

func (f *fakeActionSessionRepo) Get(_ context.Context, id int64) (*manman.Session, error) {
	if s, ok := f.sessions[id]; ok {
		return s, nil
	}
	return nil, errors.New("no rows")
}

const (
	actionTestGameID   = 1
	actionTestConfigID = 10
	gameSaveID         = 100
	gameStopID         = 101
	gameKickID         = 102
)

// newActionScopeHandler builds a handler over one game with save/stop/kick
// actions and one config of that game.
func newActionScopeHandler() (*ActionHandler, *fakeActionStore) {
	store := &fakeActionStore{gameActions: map[int64][]*manman.ActionDefinition{
		actionTestGameID: {
			{ActionID: gameSaveID, DefinitionLevel: manman.ActionLevelGame, EntityID: actionTestGameID, Name: "save", CommandTemplate: "save", DisplayOrder: 0, Enabled: true},
			{ActionID: gameStopID, DefinitionLevel: manman.ActionLevelGame, EntityID: actionTestGameID, Name: "stop", CommandTemplate: "stop", DisplayOrder: 1, Enabled: true},
			{ActionID: gameKickID, DefinitionLevel: manman.ActionLevelGame, EntityID: actionTestGameID, Name: "kick", CommandTemplate: "kick", DisplayOrder: 2, Enabled: true},
		},
	}}
	gc := &fakeActionGameConfigRepo{configs: map[int64]*manman.GameConfig{actionTestConfigID: {ConfigID: actionTestConfigID, GameID: actionTestGameID}}}
	sessions := &fakeActionSessionRepo{sessions: map[int64]*manman.Session{
		7: {SessionID: 7, Status: manman.SessionStatusRunning},
	}}
	return NewActionHandler(store, sessions, nil, gc, nil), store
}

func badRequestField(t *testing.T, err error) string {
	t.Helper()
	st := status.Convert(err)
	for _, d := range st.Details() {
		if br, ok := d.(*errdetails.BadRequest); ok && len(br.FieldViolations) > 0 {
			return br.FieldViolations[0].Field
		}
	}
	t.Fatalf("no BadRequest detail on %v", err)
	return ""
}

// Override, hide and reorder at config level reach the repository as one
// entry list: overrides keep the game name, hidden and order come from the overlay.
func TestSaveActionScope_ConfigOverlayEntries(t *testing.T) {
	h, store := newActionScopeHandler()
	resp, err := h.SaveActionScope(context.Background(), &pb.SaveActionScopeRequest{
		Level: manman.ActionLevelGameConfig, EntityId: actionTestConfigID, ExpectedVersion: 3,
		OwnActions: []*pb.ActionDefinition{{Name: "announce", Label: "Announce", CommandTemplate: "say hi", DisplayOrder: 3, Enabled: true}},
		Inherited: []*pb.InheritedActionOverlay{
			{GameActionId: gameStopID, DisplayOrder: 0},
			{GameActionId: gameSaveID, DisplayOrder: 1, OverrideAction: &pb.ActionDefinition{Label: "Save!", CommandTemplate: "save-all", Enabled: true}},
			{GameActionId: gameKickID, DisplayOrder: 2, Hidden: true},
		},
	})
	if err != nil {
		t.Fatalf("SaveActionScope: %v", err)
	}
	if store.savedKey != (repository.ActionScopeKey{DefinitionLevel: manman.ActionLevelGameConfig, EntityID: actionTestConfigID}) {
		t.Errorf("key = %+v", store.savedKey)
	}
	if store.savedMeta.ExpectedVersion != 3 {
		t.Errorf("expected version = %d, want 3", store.savedMeta.ExpectedVersion)
	}
	byName := map[string]*repository.ActionScopeEntry{}
	for _, e := range store.savedEntries {
		byName[e.Action.Name] = e
	}
	if len(byName) != 4 {
		t.Fatalf("entries = %d, want 4", len(store.savedEntries))
	}
	if e := byName["save"]; e.Inherited || e.Action.CommandTemplate != "save-all" || e.Action.DisplayOrder != 1 {
		t.Errorf("override entry = %+v / %+v", e, e.Action)
	}
	if e := byName["stop"]; !e.Inherited || e.Action.ActionID != gameStopID || e.Action.DisplayOrder != 0 || e.Hidden {
		t.Errorf("stop entry = %+v / %+v", e, e.Action)
	}
	if e := byName["kick"]; !e.Inherited || !e.Hidden {
		t.Errorf("kick entry = %+v", e)
	}
	if e := byName["announce"]; e.Inherited || e.Action.CommandTemplate != "say hi" {
		t.Errorf("own entry = %+v", e)
	}

	// The response shows the override in place of its game action.
	scope := resp.GetScope()
	if scope.GetVersion() != 4 || len(scope.GetOwnActions()) != 1 || len(scope.GetInherited()) != 3 {
		t.Fatalf("scope = %v", scope)
	}
	for _, ov := range scope.GetInherited() {
		if ov.GetGameActionId() == gameSaveID {
			if ov.GetOverrideAction().GetCommandTemplate() != "save-all" || ov.GetGameAction().GetCommandTemplate() != "save" {
				t.Errorf("save overlay = %v", ov)
			}
		}
		if ov.GetGameActionId() == gameKickID && !ov.GetHidden() {
			t.Errorf("kick overlay not hidden: %v", ov)
		}
	}
}

func TestSaveActionScope_RejectsBeforeWrite(t *testing.T) {
	cases := map[string]struct {
		req       *pb.SaveActionScopeRequest
		wantField string
	}{
		"duplicate own names": {
			req: &pb.SaveActionScopeRequest{Level: manman.ActionLevelGame, EntityId: actionTestGameID, OwnActions: []*pb.ActionDefinition{
				{Name: "a", CommandTemplate: "x"}, {Name: "a", CommandTemplate: "y"},
			}},
			wantField: "own_actions[1].name",
		},
		"own action shadows game action": {
			req: &pb.SaveActionScopeRequest{Level: manman.ActionLevelGameConfig, EntityId: actionTestConfigID, OwnActions: []*pb.ActionDefinition{
				{Name: "save", CommandTemplate: "x"},
			}},
			wantField: "own_actions[0].name",
		},
		"override renamed": {
			req: &pb.SaveActionScopeRequest{Level: manman.ActionLevelGameConfig, EntityId: actionTestConfigID, Inherited: []*pb.InheritedActionOverlay{
				{GameActionId: gameSaveID, OverrideAction: &pb.ActionDefinition{Name: "other", CommandTemplate: "x"}},
			}},
			wantField: "inherited[0].override_action.name",
		},
		"unknown game action": {
			req: &pb.SaveActionScopeRequest{Level: manman.ActionLevelGameConfig, EntityId: actionTestConfigID, Inherited: []*pb.InheritedActionOverlay{
				{GameActionId: 999},
			}},
			wantField: "inherited[0].game_action_id",
		},
		"game level cannot inherit": {
			req: &pb.SaveActionScopeRequest{Level: manman.ActionLevelGame, EntityId: actionTestGameID, Inherited: []*pb.InheritedActionOverlay{
				{GameActionId: gameSaveID},
			}},
			wantField: "inherited",
		},
		"bad level": {
			req:       &pb.SaveActionScopeRequest{Level: "server_game_config", EntityId: 1},
			wantField: "level",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h, store := newActionScopeHandler()
			_, err := h.SaveActionScope(context.Background(), tc.req)
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("code = %v (%v), want InvalidArgument", status.Code(err), err)
			}
			if got := badRequestField(t, err); got != tc.wantField {
				t.Errorf("field = %q, want %q", got, tc.wantField)
			}
			if store.saveCalls != 0 {
				t.Errorf("repository called %d times, want 0", store.saveCalls)
			}
		})
	}
}

// Hiding an action used as a pre-backup step is rejected naming the volumes.
func TestSaveActionScope_PreBackupGuard(t *testing.T) {
	h, store := newActionScopeHandler()
	store.saveErr = &repository.ErrActionInUse{ActionName: "save", Volumes: []string{"world", "configs"}}
	_, err := h.SaveActionScope(context.Background(), &pb.SaveActionScopeRequest{
		Level: manman.ActionLevelGameConfig, EntityId: actionTestConfigID,
		Inherited: []*pb.InheritedActionOverlay{{GameActionId: gameStopID}, {GameActionId: gameSaveID, Hidden: true}},
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("code = %v, want InvalidArgument", status.Code(err))
	}
	msg := status.Convert(err).Message()
	if !strings.Contains(msg, "world") || !strings.Contains(msg, "configs") {
		t.Errorf("message %q does not name both volumes", msg)
	}
	if got := badRequestField(t, err); got != "inherited[1].hidden" {
		t.Errorf("field = %q, want inherited[1].hidden", got)
	}

	// Deleting an own action that is a pre-backup step points at the list.
	h, store = newActionScopeHandler()
	store.saveErr = &repository.ErrActionInUse{ActionName: "backup-prep", Volumes: []string{"world"}}
	_, err = h.SaveActionScope(context.Background(), &pb.SaveActionScopeRequest{Level: manman.ActionLevelGame, EntityId: actionTestGameID})
	if status.Code(err) != codes.InvalidArgument || badRequestField(t, err) != "own_actions" {
		t.Errorf("delete in use: %v", err)
	}
}

// A stale version is FAILED_PRECONDITION carrying the current saved scope;
// any other repository failure is UNAVAILABLE.
func TestSaveActionScope_ConflictAndFailureMapping(t *testing.T) {
	h, store := newActionScopeHandler()
	snapshot, _ := json.Marshal([]*repository.ActionScopeEntry{
		{Action: &manman.ActionDefinition{ActionID: 500, Name: "announce", CommandTemplate: "say hi"}},
	})
	savedAt := time.Unix(1700000000, 0)
	store.saveErr = &repository.ErrScopeConflict{Current: 5, SavedBy: "bob", SavedAt: savedAt, Snapshot: snapshot}
	_, err := h.SaveActionScope(context.Background(), &pb.SaveActionScopeRequest{
		Level: manman.ActionLevelGameConfig, EntityId: actionTestConfigID, ExpectedVersion: 4,
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("code = %v, want FailedPrecondition", status.Code(err))
	}
	var conflict *pb.ScopeConflict
	for _, d := range status.Convert(err).Details() {
		if c, ok := d.(*pb.ScopeConflict); ok {
			conflict = c
		}
	}
	if conflict == nil {
		t.Fatal("no ScopeConflict detail")
	}
	if conflict.GetCurrentVersion() != 5 || conflict.GetSavedBy() != "bob" || conflict.GetSavedAt() != savedAt.Unix() {
		t.Errorf("conflict = %v", conflict)
	}
	cur := conflict.GetActionScope()
	if cur == nil || len(cur.GetOwnActions()) != 1 || cur.GetOwnActions()[0].GetName() != "announce" {
		t.Errorf("current content = %v", cur)
	}

	h, store = newActionScopeHandler()
	store.saveErr = errors.New("connection reset")
	_, err = h.SaveActionScope(context.Background(), &pb.SaveActionScopeRequest{Level: manman.ActionLevelGame, EntityId: actionTestGameID})
	if status.Code(err) != codes.Unavailable {
		t.Errorf("code = %v, want Unavailable", status.Code(err))
	}

	h, store = newActionScopeHandler()
	store.saveErr = repository.ErrScopeInvalid
	_, err = h.SaveActionScope(context.Background(), &pb.SaveActionScopeRequest{Level: manman.ActionLevelGame, EntityId: actionTestGameID})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("code = %v, want InvalidArgument", status.Code(err))
	}
}

// Loading a config scope returns overrides in place of their game action,
// hidden flags, and saved display order.
func TestGetActionScope_ConfigOverlay(t *testing.T) {
	h, store := newActionScopeHandler()
	store.loaded = &repository.ActionScope{
		Key:     repository.ActionScopeKey{DefinitionLevel: manman.ActionLevelGameConfig, EntityID: actionTestConfigID},
		Version: 2,
		Actions: []*repository.ActionScopeEntry{
			{Action: &manman.ActionDefinition{ActionID: gameStopID, Name: "stop", DisplayOrder: 0}, Inherited: true},
			{Action: &manman.ActionDefinition{ActionID: 300, Name: "save", CommandTemplate: "save-all", DisplayOrder: 1}},
			{Action: &manman.ActionDefinition{ActionID: gameKickID, Name: "kick", DisplayOrder: 2}, Inherited: true, Hidden: true},
			{Action: &manman.ActionDefinition{ActionID: 301, Name: "announce", DisplayOrder: 3}},
		},
	}
	resp, err := h.GetActionScope(context.Background(), &pb.GetActionScopeRequest{Level: manman.ActionLevelGameConfig, EntityId: actionTestConfigID})
	if err != nil {
		t.Fatalf("GetActionScope: %v", err)
	}
	s := resp.GetScope()
	if s.GetVersion() != 2 || len(s.GetOwnActions()) != 1 || s.GetOwnActions()[0].GetName() != "announce" {
		t.Fatalf("scope = %v", s)
	}
	inh := s.GetInherited()
	if len(inh) != 3 {
		t.Fatalf("inherited = %d, want 3", len(inh))
	}
	wantIDs := []int64{gameStopID, gameSaveID, gameKickID}
	for i, ov := range inh {
		if ov.GetGameActionId() != wantIDs[i] || ov.GetDisplayOrder() != int32(i) {
			t.Errorf("inherited[%d] = id %d order %d", i, ov.GetGameActionId(), ov.GetDisplayOrder())
		}
	}
	if inh[1].GetOverrideAction().GetActionId() != 300 || inh[1].GetGameAction().GetActionId() != gameSaveID {
		t.Errorf("save overlay = %v", inh[1])
	}
	if !inh[2].GetHidden() || inh[0].GetHidden() {
		t.Errorf("hidden flags wrong: %v", inh)
	}

	if _, err := h.GetActionScope(context.Background(), &pb.GetActionScopeRequest{Level: manman.ActionLevelGameConfig, EntityId: 999}); status.Code(err) != codes.Internal && status.Code(err) != codes.NotFound {
		t.Errorf("unknown config code = %v", status.Code(err))
	}
}

// GetSessionActions returns the repository's effective list in its order.
func TestGetSessionActions_ReturnsEffectiveList(t *testing.T) {
	h, store := newActionScopeHandler()
	store.sessionActions = []*manman.ActionDefinition{
		{ActionID: gameStopID, Name: "stop", Enabled: true},
		{ActionID: 300, Name: "save", CommandTemplate: "save-all", Enabled: true},
		{ActionID: 301, Name: "announce", Enabled: true},
	}
	resp, err := h.GetSessionActions(context.Background(), &pb.GetSessionActionsRequest{SessionId: 7})
	if err != nil {
		t.Fatalf("GetSessionActions: %v", err)
	}
	var got []int64
	for _, a := range resp.GetActions() {
		got = append(got, a.GetActionId())
	}
	want := []int64{gameStopID, 300, 301}
	if len(got) != len(want) {
		t.Fatalf("actions = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("actions = %v, want %v", got, want)
			break
		}
	}
}
