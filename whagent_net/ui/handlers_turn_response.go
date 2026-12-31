package main

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/whale-net/everything/libs/go/logging"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
	"github.com/whale-net/everything/whagent_net/ui/components"
)

// pinnedResponseSettingsFromView rebuilds the pinned ResponseSettings from
// the session's GetSession-backed view -- never from the agent's latest
// definition.
func pinnedResponseSettingsFromView(view components.SessionView) (*whagentpb.ResponseSettings, error) {
	if !view.PinnedSchema && !view.PinnedHasLimit {
		return nil, nil
	}
	settings := &whagentpb.ResponseSettings{}
	if view.PinnedSchema {
		schema, err := responseSchemaFromJSON(view.PinnedSchemaJSON)
		if err != nil {
			return nil, err
		}
		settings.Schema = schema
	}
	if view.PinnedHasLimit {
		limit := view.PinnedLimit
		settings.AttemptLimit = &limit
	}
	return settings, nil
}

// buildTurnResponseControls parses the composer's one-turn response inputs
// against the session's pinned settings through the shared Resolve rule.
// Returned override is nil when the form is invalid or carries no override.
func buildTurnResponseControls(sessionID string, view components.SessionView, mode, schemaJSON, limitText string) (components.TurnResponseControlsData, *whagentpb.TurnResponseOverride) {
	normMode := strings.ToLower(strings.TrimSpace(mode))
	if normMode == "" {
		normMode = "inherit"
	}
	data := components.TurnResponseControlsData{
		SessionID:      sessionID,
		AgentID:        view.AgentID,
		PinnedSchema:   view.PinnedSchema,
		PinnedLimit:    view.PinnedLimit,
		PinnedHasLimit: view.PinnedHasLimit,
		PinnedDefault:  responsecontract.DefaultAttemptLimit,
		Mode:           normMode,
		SchemaJSON:     schemaJSON,
		AttemptLimit:   strings.TrimSpace(limitText),
		PreviewMode:    normMode,
		PreviewLimit:   responsecontract.DefaultAttemptLimit,
	}

	pinned, pinnedErr := pinnedResponseSettingsFromView(view)
	if pinnedErr != nil {
		data.PreviewError = pinnedErr.Error()
		return data, nil
	}

	hasError := false
	var limitPtr *int32
	if data.AttemptLimit != "" {
		n, err := strconv.ParseInt(data.AttemptLimit, 10, 32)
		if err != nil {
			data.LimitError = "attemptLimit: must be a whole number"
			hasError = true
		} else {
			n32 := int32(n)
			limitPtr = &n32
		}
	}

	var override *whagentpb.TurnResponseOverride
	switch normMode {
	case "inherit":
		if limitPtr != nil {
			override = &whagentpb.TurnResponseOverride{
				Mode:         whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT,
				AttemptLimit: limitPtr,
			}
		}
	case "replace":
		var schema *whagentpb.ResponseSchema
		if strings.TrimSpace(schemaJSON) == "" {
			data.SchemaError = "responseOverride.schema: replacement schema is required"
			hasError = true
		} else if parsed, err := responseSchemaFromJSON(schemaJSON); err != nil {
			data.SchemaError = err.Error()
			hasError = true
		} else {
			schema = parsed
		}
		override = &whagentpb.TurnResponseOverride{
			Mode:         whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
			Schema:       schema,
			AttemptLimit: limitPtr,
		}
	case "disable":
		override = &whagentpb.TurnResponseOverride{
			Mode:         whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE,
			AttemptLimit: limitPtr,
		}
	default:
		data.PreviewError = "responseOverride.mode: unsupported mode"
		hasError = true
	}

	if hasError || pinnedErr != nil {
		// Keep showing the pinned effective preview while the error stays
		// inline and all unsaved inputs remain verbatim.
		if pinned != nil {
			resolved, _ := responsecontract.Resolve(pinned, nil)
			if resolved != nil {
				data.PreviewEnforced = resolved.Schema != nil
				data.PreviewLimit = resolved.AttemptLimit
			}
		}
		return data, nil
	}

	resolved, err := responsecontract.Resolve(pinned, override)
	if err != nil {
		data.PreviewError = err.Error()
		return data, nil
	}
	data.PreviewEnforced = resolved.Schema != nil
	data.PreviewLimit = resolved.AttemptLimit
	return data, override
}

func initialTurnResponseControls(sessionID string, view components.SessionView) components.TurnResponseControlsData {
	data, _ := buildTurnResponseControls(sessionID, view, "inherit", "", "")
	return data
}

func formTurnResponseArgs(r *http.Request) (mode, schema, limit string) {
	return r.FormValue("response_mode"), r.FormValue("response_schema"), r.FormValue("response_attempt_limit")
}

// handleTurnResponsePreview is POST /sessions/{id}/turns/preview: re-renders
// the one-turn response controls with the effective mode and attempt limit
// computed from the pinned GetSession settings, without sending a turn.
func (app *App) handleTurnResponsePreview(w http.ResponseWriter, r *http.Request) {
	logger := logging.Get("main")
	ctx := r.Context()

	sessionID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid session id", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	sessionView, ok := app.controlSessionOwner(w, r, sessionID)
	if !ok {
		return
	}

	mode, schema, limit := formTurnResponseArgs(r)
	data, _ := buildTurnResponseControls(sessionID.String(), sessionView, mode, schema, limit)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := components.TurnResponseControls(data).Render(ctx, w); err != nil {
		logger.Error("failed to render turn response controls", "session_id", sessionID, "error", err)
	}
}
