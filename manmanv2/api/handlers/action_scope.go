package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/whale-net/everything/manmanv2/api/repository"
	manman "github.com/whale-net/everything/manmanv2/models"
	pb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GetActionScope returns an owner's action list; at config level it includes
// inherited game actions with their overlay.
func (h *ActionHandler) GetActionScope(ctx context.Context, req *pb.GetActionScopeRequest) (*pb.GetActionScopeResponse, error) {
	key, err := actionScopeKeyFromProto(req.GetLevel(), req.GetEntityId())
	if err != nil {
		return nil, err
	}
	gameActions, err := h.scopeGameActions(ctx, key)
	if err != nil {
		return nil, err
	}
	scope, err := h.actionRepo.LoadActionScope(ctx, key)
	if err != nil {
		return nil, actionScopeLoadError(err)
	}
	return &pb.GetActionScopeResponse{Scope: actionScopeToProto(scope, gameActions)}, nil
}

// SaveActionScope atomically replaces an owner's action list and overlay.
func (h *ActionHandler) SaveActionScope(ctx context.Context, req *pb.SaveActionScopeRequest) (*pb.SaveActionScopeResponse, error) {
	key, err := actionScopeKeyFromProto(req.GetLevel(), req.GetEntityId())
	if err != nil {
		return nil, err
	}
	gameActions, err := h.scopeGameActions(ctx, key)
	if err != nil {
		return nil, err
	}
	entries, err := actionScopeEntriesFromProto(req, gameActions)
	if err != nil {
		return nil, err
	}
	meta := repository.ScopeSaveMeta{ExpectedVersion: req.GetExpectedVersion()}
	saved, err := h.actionRepo.SaveActionScope(ctx, key, entries, meta)
	if err != nil {
		return nil, actionScopeSaveError(err, key, gameActions, req)
	}
	return &pb.SaveActionScopeResponse{Scope: actionScopeToProto(saved, gameActions)}, nil
}

// scopeGameActions returns the game actions a config-level scope inherits,
// with their input fields; nil at game level.
func (h *ActionHandler) scopeGameActions(ctx context.Context, key repository.ActionScopeKey) ([]*repository.ActionScopeEntry, error) {
	if key.DefinitionLevel != manman.ActionLevelGameConfig {
		return nil, nil
	}
	gc, err := h.gcRepo.Get(ctx, key.EntityID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "game config %d not found", key.EntityID)
		}
		return nil, status.Errorf(codes.Internal, "failed to get game config: %v", err)
	}
	actions, err := h.actionRepo.ListByLevel(ctx, manman.ActionLevelGame, gc.GameID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to list game actions: %v", err)
	}
	entries := make([]*repository.ActionScopeEntry, 0, len(actions))
	for _, a := range actions {
		_, fields, err := h.actionRepo.Get(ctx, a.ActionID)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "failed to get game action %d: %v", a.ActionID, err)
		}
		e := &repository.ActionScopeEntry{Action: a, Inherited: true}
		for i, f := range fields {
			e.Fields = append(e.Fields, f.Field)
			for _, o := range f.Options {
				opt := *o
				opt.FieldID = int64(i)
				e.Options = append(e.Options, &opt)
			}
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// actionScopeKeyFromProto validates level and entity_id into a scope key.
func actionScopeKeyFromProto(level string, entityID int64) (repository.ActionScopeKey, error) {
	if level != manman.ActionLevelGame && level != manman.ActionLevelGameConfig {
		return repository.ActionScopeKey{}, actionScopeBadRequest("level", fmt.Sprintf("level must be %q or %q", manman.ActionLevelGame, manman.ActionLevelGameConfig))
	}
	if entityID <= 0 {
		return repository.ActionScopeKey{}, actionScopeBadRequest("entity_id", "entity_id is required")
	}
	return repository.ActionScopeKey{DefinitionLevel: level, EntityID: entityID}, nil
}

// actionScopeToProto converts a stored action scope to its wire form. A
// config action named like a game action is shown as that game action's
// override; gameActions supplies the inherited game action it replaces.
func actionScopeToProto(scope *repository.ActionScope, gameActions []*repository.ActionScopeEntry) *pb.ActionScope {
	gameByName := make(map[string]*repository.ActionScopeEntry, len(gameActions))
	for _, g := range gameActions {
		gameByName[g.Action.Name] = g
	}
	out := &pb.ActionScope{
		Level:      scope.Key.DefinitionLevel,
		EntityId:   scope.Key.EntityID,
		Version:    scope.Version,
		OwnActions: []*pb.ActionDefinition{},
		Inherited:  []*pb.InheritedActionOverlay{},
	}
	for _, e := range scope.Actions {
		switch {
		case e.Inherited:
			out.Inherited = append(out.Inherited, &pb.InheritedActionOverlay{
				GameActionId: e.Action.ActionID,
				GameAction:   actionScopeEntryToProto(e),
				Hidden:       e.Hidden,
				DisplayOrder: int32(e.Action.DisplayOrder),
			})
		case scope.Key.DefinitionLevel == manman.ActionLevelGameConfig && gameByName[e.Action.Name] != nil:
			g := gameByName[e.Action.Name]
			out.Inherited = append(out.Inherited, &pb.InheritedActionOverlay{
				GameActionId:   g.Action.ActionID,
				GameAction:     actionScopeEntryToProto(g),
				Hidden:         e.Hidden,
				OverrideAction: actionScopeEntryToProto(e),
				DisplayOrder:   int32(e.Action.DisplayOrder),
			})
		default:
			out.OwnActions = append(out.OwnActions, actionScopeEntryToProto(e))
		}
	}
	return out
}

// actionScopeEntryToProto converts one action with its inputs; options are
// nested under the field at their FieldID position.
func actionScopeEntryToProto(e *repository.ActionScopeEntry) *pb.ActionDefinition {
	var h *ActionHandler
	a := h.actionToProto(e.Action)
	for i, f := range e.Fields {
		pf := h.inputFieldToProto(f)
		for _, o := range e.Options {
			if o.FieldID != int64(i) {
				continue
			}
			po := h.inputOptionToProto(o)
			po.FieldId = f.FieldID
			pf.Options = append(pf.Options, po)
		}
		a.InputFields = append(a.InputFields, pf)
	}
	return a
}

// actionScopeEntriesFromProto converts a save request into repository
// entries, rejecting duplicate own-action names, unknown or repeated
// inherited game actions, and overrides renamed away from their game action.
func actionScopeEntriesFromProto(req *pb.SaveActionScopeRequest, gameActions []*repository.ActionScopeEntry) ([]*repository.ActionScopeEntry, error) {
	if req.GetLevel() == manman.ActionLevelGame && len(req.GetInherited()) > 0 {
		return nil, actionScopeBadRequest("inherited", "game-level actions cannot inherit")
	}
	gameByID := make(map[int64]*manman.ActionDefinition, len(gameActions))
	gameNames := make(map[string]bool, len(gameActions))
	for _, g := range gameActions {
		gameByID[g.Action.ActionID] = g.Action
		gameNames[g.Action.Name] = true
	}

	names := map[string]string{} // action name -> field that set it
	claim := func(name, field string) error {
		if name == "" {
			return actionScopeBadRequest(field, "name is required")
		}
		if prev, ok := names[name]; ok {
			return actionScopeBadRequest(field, fmt.Sprintf("action name %q is already used by %s", name, prev))
		}
		names[name] = field
		return nil
	}

	var entries []*repository.ActionScopeEntry
	for i, a := range req.GetOwnActions() {
		field := fmt.Sprintf("own_actions[%d].name", i)
		if a == nil {
			return nil, actionScopeBadRequest(fmt.Sprintf("own_actions[%d]", i), "action is required")
		}
		if gameNames[a.GetName()] {
			return nil, actionScopeBadRequest(field, fmt.Sprintf("action name %q is a game action; override it through inherited", a.GetName()))
		}
		if err := claim(a.GetName(), field); err != nil {
			return nil, err
		}
		entries = append(entries, actionScopeEntryFromProto(a))
	}

	seen := map[int64]bool{}
	for i, ov := range req.GetInherited() {
		prefix := fmt.Sprintf("inherited[%d]", i)
		if ov == nil {
			return nil, actionScopeBadRequest(prefix, "overlay is required")
		}
		g, ok := gameByID[ov.GetGameActionId()]
		if !ok {
			return nil, actionScopeBadRequest(prefix+".game_action_id", fmt.Sprintf("game action %d is not inherited by this config", ov.GetGameActionId()))
		}
		if seen[g.ActionID] {
			return nil, actionScopeBadRequest(prefix+".game_action_id", fmt.Sprintf("game action %q appears more than once", g.Name))
		}
		seen[g.ActionID] = true

		if o := ov.GetOverrideAction(); o != nil {
			if o.GetName() != "" && o.GetName() != g.Name {
				return nil, actionScopeBadRequest(prefix+".override_action.name", fmt.Sprintf("an override must keep the game action's name %q", g.Name))
			}
			if err := claim(g.Name, prefix+".override_action"); err != nil {
				return nil, err
			}
			e := actionScopeEntryFromProto(o)
			e.Action.Name = g.Name
			e.Action.DisplayOrder = int(ov.GetDisplayOrder())
			e.Hidden = ov.GetHidden()
			entries = append(entries, e)
			continue
		}
		if err := claim(g.Name, prefix); err != nil {
			return nil, err
		}
		entries = append(entries, &repository.ActionScopeEntry{
			Action:    &manman.ActionDefinition{ActionID: g.ActionID, Name: g.Name, DisplayOrder: int(ov.GetDisplayOrder())},
			Inherited: true,
			Hidden:    ov.GetHidden(),
		})
	}
	return entries, nil
}

// actionScopeEntryFromProto converts an editable action and its inputs.
// Options reference their field by 0-based position.
func actionScopeEntryFromProto(a *pb.ActionDefinition) *repository.ActionScopeEntry {
	e := &repository.ActionScopeEntry{Action: &manman.ActionDefinition{
		ActionID:             a.GetActionId(),
		Name:                 a.GetName(),
		Label:                a.GetLabel(),
		Description:          actionOptStr(a.GetDescription()),
		CommandTemplate:      a.GetCommandTemplate(),
		DisplayOrder:         int(a.GetDisplayOrder()),
		GroupName:            actionOptStr(a.GetGroupName()),
		ButtonStyle:          a.GetButtonStyle(),
		Icon:                 actionOptStr(a.GetIcon()),
		RequiresConfirmation: a.GetRequiresConfirmation(),
		ConfirmationMessage:  actionOptStr(a.GetConfirmationMessage()),
		Enabled:              a.GetEnabled(),
	}}
	for i, f := range a.GetInputFields() {
		field := &manman.ActionInputField{
			Name:         f.GetName(),
			Label:        f.GetLabel(),
			FieldType:    f.GetFieldType(),
			Required:     f.GetRequired(),
			Placeholder:  actionOptStr(f.GetPlaceholder()),
			HelpText:     actionOptStr(f.GetHelpText()),
			DefaultValue: actionOptStr(f.GetDefaultValue()),
			DisplayOrder: int(f.GetDisplayOrder()),
			Pattern:      actionOptStr(f.GetPattern()),
		}
		if v := f.GetMinValue(); v != 0 {
			field.MinValue = &v
		}
		if v := f.GetMaxValue(); v != 0 {
			field.MaxValue = &v
		}
		if v := int(f.GetMinLength()); v != 0 {
			field.MinLength = &v
		}
		if v := int(f.GetMaxLength()); v != 0 {
			field.MaxLength = &v
		}
		e.Fields = append(e.Fields, field)
		for _, o := range f.GetOptions() {
			e.Options = append(e.Options, &manman.ActionInputOption{
				FieldID:      int64(i),
				Value:        o.GetValue(),
				Label:        o.GetLabel(),
				DisplayOrder: int(o.GetDisplayOrder()),
				IsDefault:    o.GetIsDefault(),
			})
		}
	}
	return e
}

// actionOptStr maps an empty proto string to an unset column.
func actionOptStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// actionScopeLoadError maps a repository load error to a gRPC status.
func actionScopeLoadError(err error) error {
	switch {
	case errors.Is(err, repository.ErrScopeInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, pgx.ErrNoRows):
		return status.Errorf(codes.NotFound, "action scope owner not found: %v", err)
	default:
		return status.Errorf(codes.Internal, "failed to load action scope: %v", err)
	}
}

// actionScopeSaveError maps a repository save error to a gRPC status: a stale
// version is FAILED_PRECONDITION with a ScopeConflict detail, invalid input
// (including an action in use as a pre-backup step) is INVALID_ARGUMENT, and
// anything else is UNAVAILABLE since nothing was written.
func actionScopeSaveError(err error, key repository.ActionScopeKey, gameActions []*repository.ActionScopeEntry, req *pb.SaveActionScopeRequest) error {
	var conflict *repository.ErrScopeConflict
	var inUse *repository.ErrActionInUse
	switch {
	case errors.As(err, &conflict):
		detail := &pb.ScopeConflict{
			CurrentVersion: conflict.Current,
			SavedBy:        conflict.SavedBy,
			SavedAt:        conflict.SavedAt.Unix(),
		}
		var current []*repository.ActionScopeEntry
		if len(conflict.Snapshot) > 0 && json.Unmarshal(conflict.Snapshot, &current) == nil {
			detail.CurrentContent = &pb.ScopeConflict_ActionScope{ActionScope: actionScopeToProto(
				&repository.ActionScope{Key: key, Version: conflict.Current, Actions: current}, gameActions)}
		}
		st, derr := status.New(codes.FailedPrecondition, "action scope version is stale").WithDetails(detail)
		if derr != nil {
			return status.Error(codes.FailedPrecondition, conflict.Error())
		}
		return st.Err()
	case errors.As(err, &inUse):
		return actionScopeBadRequest(actionFieldByName(req, gameActions, inUse.ActionName),
			fmt.Sprintf("action %q is a pre-backup step of volume(s): %s", inUse.ActionName, strings.Join(inUse.Volumes, ", ")))
	case errors.Is(err, repository.ErrScopeInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	default:
		return status.Errorf(codes.Unavailable, "failed to save action scope: %v", err)
	}
}

// actionFieldByName returns the request field holding the action named name,
// or "own_actions" when the action was removed from the list.
func actionFieldByName(req *pb.SaveActionScopeRequest, gameActions []*repository.ActionScopeEntry, name string) string {
	for i, a := range req.GetOwnActions() {
		if a.GetName() == name {
			return fmt.Sprintf("own_actions[%d]", i)
		}
	}
	for _, g := range gameActions {
		if g.Action.Name != name {
			continue
		}
		for i, ov := range req.GetInherited() {
			if ov.GetGameActionId() == g.Action.ActionID {
				return fmt.Sprintf("inherited[%d].hidden", i)
			}
		}
	}
	return "own_actions"
}

// actionScopeBadRequest is an INVALID_ARGUMENT status naming the offending field.
func actionScopeBadRequest(field, description string) error {
	st := status.New(codes.InvalidArgument, fmt.Sprintf("%s: %s", field, description))
	withDetail, err := st.WithDetails(&errdetails.BadRequest{
		FieldViolations: []*errdetails.BadRequest_FieldViolation{{Field: field, Description: description}},
	})
	if err != nil {
		return st.Err()
	}
	return withDetail.Err()
}
