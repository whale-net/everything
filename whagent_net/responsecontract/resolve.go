package responsecontract

import whagentpb "github.com/whale-net/everything/whagent_net/protos"

// Resolved is the effective response contract for a turn. A nil Schema means
// enforcement is disabled and ordinary text behavior applies.
type Resolved struct {
	Schema       *whagentpb.ResponseSchema
	AttemptLimit int32
}

// Resolve computes the single effective contract for one turn from pinned
// agent settings and an optional per-turn override.
func Resolve(pinned *whagentpb.ResponseSettings, override *whagentpb.TurnResponseOverride) (*Resolved, error) {
	if pinned != nil {
		if err := ValidateSettings(pinned); err != nil {
			return nil, err
		}
	}
	resolved := &Resolved{AttemptLimit: DefaultAttemptLimit}
	if pinned != nil {
		resolved.Schema = pinned.Schema
		if pinned.AttemptLimit != nil {
			resolved.AttemptLimit = *pinned.AttemptLimit
		}
	}
	if override == nil {
		return resolved, nil
	}
	switch override.Mode {
	case whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_UNSPECIFIED,
		whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT:
		if override.Schema != nil {
			return nil, violation("responseOverride.schema", "only allowed with replace mode")
		}
	case whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE:
		if override.Schema == nil {
			return nil, violation("responseOverride.schema", "replacement schema is required")
		}
		if _, err := ParseSchema(override.Schema); err != nil {
			return nil, err
		}
		resolved.Schema = override.Schema
	case whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE:
		if override.Schema != nil {
			return nil, violation("responseOverride.schema", "not allowed with disable mode")
		}
		resolved.Schema = nil
	default:
		return nil, violation("responseOverride.mode", "unsupported mode")
	}
	if override.AttemptLimit != nil {
		limit := *override.AttemptLimit
		if limit < MinAttemptLimit || limit > MaxAttemptLimit {
			return nil, violation("responseOverride.attemptLimit", "attempt limit must be between 1 and 10")
		}
		resolved.AttemptLimit = limit
	}
	return resolved, nil
}
