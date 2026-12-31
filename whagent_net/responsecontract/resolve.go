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
	case whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE:
		resolved.Schema = override.Schema
	case whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE:
		resolved.Schema = nil
	default:
		return nil, &Violation{Path: "responseOverride.mode", Reason: "unsupported mode"}
	}
	if override.AttemptLimit != nil {
		resolved.AttemptLimit = *override.AttemptLimit
	}
	return resolved, nil
}
