package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
)

// turnResponseOverride is the MCP JSON shape of pb.TurnResponseOverride. The
// replacement schema uses the same rooted shape as response_settings.
type turnResponseOverride struct {
	Mode         *string              `json:"mode,omitempty" jsonschema:"inherit, replace or disable; omit to inherit the pinned contract"`
	Schema       *agentResponseSchema `json:"schema,omitempty" jsonschema:"Replacement schema, required with replace mode and forbidden otherwise"`
	AttemptLimit *int32               `json:"attempt_limit,omitempty" jsonschema:"Attempt limit override, 1 to 10; omit to inherit the pinned limit or default"`
}

// UnmarshalJSON accepts snake_case and proto camelCase spellings, rejecting
// duplicate or unknown keys before any RPC is attempted.
func (o *turnResponseOverride) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	raw, err := decodeStrictJSONObject(data, "response_override")
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(raw))
	for key, val := range raw {
		normalized := normalizeResponseKey(key)
		if seen[normalized] {
			return fmt.Errorf("response_override.%s: duplicate field", key)
		}
		seen[normalized] = true
		switch normalized {
		case "mode":
			if bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
				o.Mode = nil
				continue
			}
			var mode string
			if err := json.Unmarshal(val, &mode); err != nil {
				return fmt.Errorf("response_override.%s: must be a mode string", key)
			}
			o.Mode = &mode
		case "schema":
			if bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
				o.Schema = nil
				continue
			}
			schema, err := decodeTurnResponseSchema(val)
			if err != nil {
				return err
			}
			o.Schema = schema
		case "attemptlimit":
			var limit int32
			if err := json.Unmarshal(val, &limit); err != nil {
				return fmt.Errorf("response_override.%s: must be an integer", key)
			}
			o.AttemptLimit = &limit
		default:
			return fmt.Errorf("response_override.%s: unknown field", key)
		}
	}
	return nil
}

// decodeTurnResponseSchema strictly decodes the schema wrapper object,
// rejecting unknown or duplicate keys rather than silently ignoring them.
func decodeTurnResponseSchema(raw json.RawMessage) (*agentResponseSchema, error) {
	object, err := decodeStrictJSONObject(raw, "response_override.schema")
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(object))
	out := &agentResponseSchema{}
	for key, val := range object {
		normalized := normalizeResponseKey(key)
		if seen[normalized] {
			return nil, fmt.Errorf("response_override.schema.%s: duplicate field", key)
		}
		seen[normalized] = true
		switch normalized {
		case "root":
			if bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
				out.Root = nil
				continue
			}
			var root map[string]any
			if err := json.Unmarshal(val, &root); err != nil {
				return nil, fmt.Errorf("response_override.schema.%s: must be a field definition object", key)
			}
			out.Root = root
		default:
			return nil, fmt.Errorf("response_override.schema.%s: unknown field", key)
		}
	}
	return out, nil
}

// decodeStrictJSONObject decodes exactly one JSON object and rejects duplicate
// keys (including aliases that normalize to the same key).
func decodeStrictJSONObject(data []byte, path string) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, fmt.Errorf("%s: must be an object", path)
	}
	out := make(map[string]json.RawMessage)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("%s: invalid object key", path)
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("%s.%s: duplicate field", path, key)
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, fmt.Errorf("%s.%s: %w", path, key, err)
		}
		out[key] = val
	}
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("%s: trailing value", path)
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

// toProto converts the JSON shape to the protobuf override, preserving absent
// values so precedence matches responsecontract.Resolve exactly.
func (o *turnResponseOverride) toProto() (*pb.TurnResponseOverride, error) {
	if o == nil {
		return nil, nil
	}
	out := &pb.TurnResponseOverride{
		Mode:         turnResponseModeFromJSON(o.Mode),
		AttemptLimit: o.AttemptLimit,
	}
	if o.Schema != nil {
		root, err := responseFieldFromMap(o.Schema.Root, "root")
		if err != nil {
			return nil, fmt.Errorf("response_override: %w", err)
		}
		out.Schema = &pb.ResponseSchema{Root: root}
	}
	if out.Mode == pb.TurnResponseMode_TURN_RESPONSE_MODE_UNSPECIFIED && out.Schema == nil && out.AttemptLimit == nil {
		return nil, nil
	}
	return out, nil
}

func (o *turnResponseOverride) validatedProto() (*pb.TurnResponseOverride, error) {
	out, err := o.toProto()
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, nil
	}
	if _, err := responsecontract.Resolve(nil, out); err != nil {
		return nil, fmt.Errorf("response_override: %w", err)
	}
	return out, nil
}

func turnResponseModeFromJSON(mode *string) pb.TurnResponseMode {
	if mode == nil {
		return pb.TurnResponseMode_TURN_RESPONSE_MODE_UNSPECIFIED
	}
	switch normalizeResponseKey(*mode) {
	case "", "unspecified", "turnresponsemodeunspecified":
		return pb.TurnResponseMode_TURN_RESPONSE_MODE_UNSPECIFIED
	case "inherit", "turnresponsemodeinherit":
		return pb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT
	case "replace", "turnresponsemodereplace":
		return pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE
	case "disable", "turnresponsemodedisable":
		return pb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE
	default:
		return pb.TurnResponseMode(99)
	}
}

// turnResponseProgressOutput is the MCP result shape of pb.ResponseProgress.
type turnResponseProgressOutput struct {
	Attempt      int32 `json:"attempt" jsonschema:"Current correction attempt number"`
	AttemptLimit int32 `json:"attempt_limit" jsonschema:"Effective attempt limit for the turn"`
}

// turnResponseFailureOutput is the MCP result shape of pb.ResponseFailure.
type turnResponseFailureOutput struct {
	Code         string `json:"code" jsonschema:"Stable failure code distinct from configuration and runtime errors"`
	AttemptsUsed int32  `json:"attempts_used" jsonschema:"Attempts consumed"`
	AttemptLimit int32  `json:"attempt_limit" jsonschema:"Effective attempt limit"`
	Path         string `json:"path" jsonschema:"Offending schema path, or root for malformed JSON"`
	Reason       string `json:"reason" jsonschema:"Safe failure reason without rejected content"`
}

// turnResponseOutcomeOutput is the MCP result shape of pb.ResponseOutcome.
type turnResponseOutcomeOutput struct {
	AcceptedJSON *string                    `json:"accepted_json,omitempty" jsonschema:"The first validated JSON answer, absent on failure"`
	Failure      *turnResponseFailureOutput `json:"failure,omitempty" jsonschema:"Structured exhaustion failure, absent on success"`
}

func turnResponseProgressOutputFromProto(p *pb.ResponseProgress) *turnResponseProgressOutput {
	if p == nil {
		return nil
	}
	return &turnResponseProgressOutput{Attempt: p.GetAttempt(), AttemptLimit: p.GetAttemptLimit()}
}

func turnResponseOutcomeOutputFromProto(o *pb.ResponseOutcome) *turnResponseOutcomeOutput {
	if o == nil {
		return nil
	}
	switch outcome := o.GetOutcome().(type) {
	case *pb.ResponseOutcome_AcceptedJson:
		accepted := outcome.AcceptedJson
		return &turnResponseOutcomeOutput{AcceptedJSON: &accepted}
	case *pb.ResponseOutcome_Failure:
		f := outcome.Failure
		if f == nil {
			return nil
		}
		return &turnResponseOutcomeOutput{Failure: &turnResponseFailureOutput{
			Code:         f.GetCode(),
			AttemptsUsed: f.GetAttemptsUsed(),
			AttemptLimit: f.GetAttemptLimit(),
			Path:         f.GetPath(),
			Reason:       f.GetReason(),
		}}
	default:
		return nil
	}
}
