package session

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
)

// encodeResponseSettings validates settings and serializes them for the
// agent_definition.response_settings JSONB column. A nil settings pointer
// stays SQL NULL so legacy rows and cleared revisions preserve absence.
func encodeResponseSettings(settings *whagentpb.ResponseSettings) (*string, error) {
	if settings == nil {
		return nil, nil
	}
	if err := responsecontract.ValidateSettings(settings); err != nil {
		return nil, err
	}
	raw, err := protojson.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("encode response_settings: %w", err)
	}
	encoded := string(raw)
	return &encoded, nil
}

// decodeResponseSettings parses and validates a stored response_settings
// column value. SQL NULL decodes to nil, preserving absence for legacy rows.
func decodeResponseSettings(raw *string) (*whagentpb.ResponseSettings, error) {
	if raw == nil {
		return nil, nil
	}
	settings := &whagentpb.ResponseSettings{}
	if err := protojson.Unmarshal([]byte(*raw), settings); err != nil {
		return nil, fmt.Errorf("decode response_settings: %w", err)
	}
	if err := responsecontract.ValidateSettings(settings); err != nil {
		return nil, fmt.Errorf("stored response_settings invalid: %w", err)
	}
	return settings, nil
}

// cloneResponseSettings deep-copies settings so a stored or returned
// definition never shares mutable protobuf state with its caller.
func cloneResponseSettings(settings *whagentpb.ResponseSettings) *whagentpb.ResponseSettings {
	if settings == nil {
		return nil
	}
	return proto.Clone(settings).(*whagentpb.ResponseSettings)
}

// ResponseSettingsForRevision reads the response settings pinned to one
// immutable agent_definition revision, or nil when the revision is unknown or
// carries no settings. Sessions pin a revision through
// session_agent.agent_definition_id, so this is the pinned read path.
func ResponseSettingsForRevision(ctx context.Context, defs AgentDefinitionStore, revisionID uuid.UUID) (*whagentpb.ResponseSettings, error) {
	if defs == nil {
		return nil, errors.New("response settings for revision: nil agent definition store")
	}
	return defs.ResponseSettingsForRevision(ctx, revisionID)
}

// ResponseSettingsForRevision reads the response settings pinned to one
// agent_definition revision via the Store's agent definition repository.
func (s *Store) ResponseSettingsForRevision(ctx context.Context, revisionID uuid.UUID) (*whagentpb.ResponseSettings, error) {
	return s.AgentDefinitions().ResponseSettingsForRevision(ctx, revisionID)
}

func (s agentDefinitionStore) ResponseSettingsForRevision(ctx context.Context, revisionID uuid.UUID) (*whagentpb.ResponseSettings, error) {
	var raw *string
	err := s.pool.QueryRow(ctx, `
		SELECT response_settings FROM agent_definition WHERE id = $1
	`, revisionID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get response settings for revision: %w", err)
	}
	return decodeResponseSettings(raw)
}
