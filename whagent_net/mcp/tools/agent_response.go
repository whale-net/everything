package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
)

// agentResponseSettings is the MCP JSON shape of pb.ResponseSettings. The
// schema root is carried as a plain JSON object so nested field definitions
// of arbitrary depth stay expressible without a recursive Go type (which the
// MCP input-schema generator rejects as a cycle).
type agentResponseSettings struct {
	Schema       *agentResponseSchema `json:"schema,omitempty" jsonschema:"Optional response JSON schema contract"`
	AttemptLimit *int32               `json:"attempt_limit,omitempty" jsonschema:"Explicit attempt limit, 1 to 10; omit for the default"`
}

// agentResponseSchema carries the rooted schema of a response contract.
type agentResponseSchema struct {
	Root map[string]any `json:"root,omitempty" jsonschema:"Root field definition of the response schema"`
}

// UnmarshalJSON accepts both the MCP snake_case and proto camelCase spellings
// of settings fields, rejecting unknown keys before any RPC is attempted.
func (s *agentResponseSettings) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("response_settings: %w", err)
	}
	for key, val := range raw {
		switch normalizeResponseKey(key) {
		case "schema":
			if bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
				s.Schema = nil
				continue
			}
			s.Schema = &agentResponseSchema{}
			if err := json.Unmarshal(val, s.Schema); err != nil {
				return fmt.Errorf("response_settings.%s: %w", key, err)
			}
		case "attemptlimit":
			var n int32
			if err := json.Unmarshal(val, &n); err != nil {
				return fmt.Errorf("response_settings.%s: must be an integer", key)
			}
			s.AttemptLimit = &n
		default:
			return fmt.Errorf("response_settings.%s: unknown field", key)
		}
	}
	return nil
}

// toProto converts the JSON shape to the protobuf contract and validates it
// with the same rules api applies, returning the offending path and reason.
func (s *agentResponseSettings) toProto() (*pb.ResponseSettings, error) {
	if s == nil {
		return nil, nil
	}
	settings := &pb.ResponseSettings{AttemptLimit: s.AttemptLimit}
	if s.Schema != nil {
		root, err := responseFieldFromMap(s.Schema.Root, "root")
		if err != nil {
			return nil, err
		}
		settings.Schema = &pb.ResponseSchema{Root: root}
	}
	if settings.Schema == nil && settings.AttemptLimit == nil {
		return nil, nil
	}
	return settings, nil
}

func (s *agentResponseSettings) validatedProto() (*pb.ResponseSettings, error) {
	settings, err := s.toProto()
	if err != nil {
		return nil, fmt.Errorf("response_settings: %w", err)
	}
	if err := responsecontract.ValidateSettings(settings); err != nil {
		return nil, fmt.Errorf("response_settings: %w", err)
	}
	return settings, nil
}

func agentResponseSettingsProto(s *agentResponseSettings) *pb.ResponseSettings {
	settings, err := s.validatedProto()
	if err != nil {
		return nil
	}
	return settings
}

// agentResponseSettingsOutput converts the stored protobuf settings into the
// MCP JSON shape, preserving absent settings as nil.
func agentResponseSettingsOutput(s *pb.ResponseSettings) *agentResponseSettings {
	if s == nil || (s.Schema == nil && s.AttemptLimit == nil) {
		return nil
	}
	out := &agentResponseSettings{}
	if s.AttemptLimit != nil {
		limit := *s.AttemptLimit
		out.AttemptLimit = &limit
	}
	if s.Schema != nil {
		out.Schema = &agentResponseSchema{Root: responseFieldToMap(s.Schema.Root)}
	}
	return out
}

func normalizeResponseKey(key string) string {
	return strings.ToLower(strings.ReplaceAll(key, "_", ""))
}

func responseFieldFromMap(m map[string]any, path string) (*pb.ResponseField, error) {
	if m == nil {
		return nil, nil
	}
	f := &pb.ResponseField{}
	for rawKey, val := range m {
		key := normalizeResponseKey(rawKey)
		if val == nil {
			continue
		}
		switch key {
		case "name":
			name, ok := val.(string)
			if !ok {
				return nil, fieldInputError(path+".name", "must be a string")
			}
			f.Name = name
		case "type":
			t, err := responseFieldTypeFromJSON(val, path+".type")
			if err != nil {
				return nil, err
			}
			f.Type = t
		case "required":
			b, ok := val.(bool)
			if !ok {
				return nil, fieldInputError(path+".required", "must be a boolean")
			}
			f.Required = b
		case "nullable":
			b, ok := val.(bool)
			if !ok {
				return nil, fieldInputError(path+".nullable", "must be a boolean")
			}
			f.Nullable = b
		case "fields":
			fields, err := responseFieldsFromJSON(val, path+".fields")
			if err != nil {
				return nil, err
			}
			f.Fields = fields
		case "items":
			child, ok := asResponseMap(val)
			if !ok {
				return nil, fieldInputError(path+".items", "must be a field definition object")
			}
			item, err := responseFieldFromMap(child, path+".items")
			if err != nil {
				return nil, err
			}
			f.Items = item
		case "extrafieldpolicy":
			policy, err := extraFieldPolicyFromJSON(val, path+".extraFieldPolicy")
			if err != nil {
				return nil, err
			}
			f.ExtraFieldPolicy = policy
		case "enumvalues":
			values, err := stringSliceFromJSON(val, path+".enumValues")
			if err != nil {
				return nil, err
			}
			f.EnumValues = values
		case "minlength":
			n, err := int32FromJSON(val, path+".minLength")
			if err != nil {
				return nil, err
			}
			f.MinLength = n
		case "maxlength":
			n, err := int32FromJSON(val, path+".maxLength")
			if err != nil {
				return nil, err
			}
			f.MaxLength = n
		case "minvalue":
			s, err := numberTextFromJSON(val, path+".minValue")
			if err != nil {
				return nil, err
			}
			f.MinValue = s
		case "maxvalue":
			s, err := numberTextFromJSON(val, path+".maxValue")
			if err != nil {
				return nil, err
			}
			f.MaxValue = s
		case "minitems":
			n, err := int32FromJSON(val, path+".minItems")
			if err != nil {
				return nil, err
			}
			f.MinItems = n
		case "maxitems":
			n, err := int32FromJSON(val, path+".maxItems")
			if err != nil {
				return nil, err
			}
			f.MaxItems = n
		default:
			return nil, fieldInputError(path+"."+rawKey, "unknown field")
		}
	}
	return f, nil
}

func responseFieldsFromJSON(val any, path string) ([]*pb.ResponseField, error) {
	var elements []any
	switch v := val.(type) {
	case []any:
		elements = v
	case []map[string]any:
		elements = make([]any, len(v))
		for i := range v {
			elements[i] = v[i]
		}
	default:
		return nil, fieldInputError(path, "must be an array of field definitions")
	}
	out := make([]*pb.ResponseField, 0, len(elements))
	for i, elem := range elements {
		elemPath := fmt.Sprintf("%s[%d]", path, i)
		if elem == nil {
			out = append(out, nil)
			continue
		}
		child, ok := asResponseMap(elem)
		if !ok {
			return nil, fieldInputError(elemPath, "must be a field definition object")
		}
		f, err := responseFieldFromMap(child, elemPath)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

func asResponseMap(v any) (map[string]any, bool) {
	switch m := v.(type) {
	case map[string]any:
		return m, true
	case map[string]string:
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[k] = val
		}
		return out, true
	default:
		return nil, false
	}
}

func responseFieldTypeFromJSON(val any, path string) (pb.ResponseFieldType, error) {
	if s, ok := val.(string); ok {
		switch normalizeResponseKey(s) {
		case "", "unspecified", "responsefieldtypeunspecified":
			return pb.ResponseFieldType_RESPONSE_FIELD_TYPE_UNSPECIFIED, nil
		case "object", "responsefieldtypeobject":
			return pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT, nil
		case "array", "responsefieldtypearray":
			return pb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY, nil
		case "string", "responsefieldtypestring":
			return pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, nil
		case "integer", "responsefieldtypeinteger":
			return pb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER, nil
		case "number", "responsefieldtypenumber":
			return pb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER, nil
		case "boolean", "responsefieldtypeboolean":
			return pb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN, nil
		default:
			return pb.ResponseFieldType(99), nil
		}
	}
	n, err := int64FromJSON(val, path)
	if err != nil {
		return 0, fieldInputError(path, "must be a field type string or enum number")
	}
	return pb.ResponseFieldType(n), nil
}

func extraFieldPolicyFromJSON(val any, path string) (pb.ResponseExtraFieldPolicy, error) {
	if s, ok := val.(string); ok {
		switch normalizeResponseKey(s) {
		case "", "unspecified", "responseextrafieldpolicyunspecified":
			return pb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_UNSPECIFIED, nil
		case "reject", "responseextrafieldpolicyreject":
			return pb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT, nil
		case "allow", "responseextrafieldpolicyallow":
			return pb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW, nil
		default:
			return pb.ResponseExtraFieldPolicy(77), nil
		}
	}
	n, err := int64FromJSON(val, path)
	if err != nil {
		return 0, fieldInputError(path, "must be an extra-field policy string or enum number")
	}
	return pb.ResponseExtraFieldPolicy(n), nil
}

func int32FromJSON(val any, path string) (*int32, error) {
	n, err := int64FromJSON(val, path)
	if err != nil {
		return nil, err
	}
	if n < math.MinInt32 || n > math.MaxInt32 {
		return nil, fieldInputError(path, "must be a 32-bit integer")
	}
	v := int32(n)
	return &v, nil
}

func int64FromJSON(val any, path string) (int64, error) {
	switch v := val.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) || v < math.MinInt64 || v > math.MaxInt64 {
			return 0, fieldInputError(path, "must be an integer")
		}
		return int64(v), nil
	case int:
		return int64(v), nil
	case int32:
		return int64(v), nil
	case int64:
		return v, nil
	case json.Number:
		n, err := strconv.ParseInt(v.String(), 10, 64)
		if err != nil {
			return 0, fieldInputError(path, "must be an integer")
		}
		return n, nil
	default:
		return 0, fieldInputError(path, "must be an integer")
	}
}

func stringSliceFromJSON(val any, path string) ([]string, error) {
	switch v := val.(type) {
	case []any:
		out := make([]string, 0, len(v))
		for i, elem := range v {
			s, ok := elem.(string)
			if !ok {
				return nil, fieldInputError(fmt.Sprintf("%s[%d]", path, i), "must be a string")
			}
			out = append(out, s)
		}
		return out, nil
	case []string:
		return v, nil
	default:
		return nil, fieldInputError(path, "must be an array of strings")
	}
}

func numberTextFromJSON(val any, path string) (*string, error) {
	switch v := val.(type) {
	case string:
		return &v, nil
	case json.Number:
		s := v.String()
		return &s, nil
	case float64:
		s := strconv.FormatFloat(v, 'g', -1, 64)
		return &s, nil
	case int:
		s := strconv.Itoa(v)
		return &s, nil
	case int32:
		s := strconv.FormatInt(int64(v), 10)
		return &s, nil
	case int64:
		s := strconv.FormatInt(v, 10)
		return &s, nil
	default:
		return nil, fieldInputError(path, "must be a JSON number or numeric string")
	}
}

func fieldInputError(path, reason string) error {
	return fmt.Errorf("%s: %s", path, reason)
}

func responseFieldToMap(f *pb.ResponseField) map[string]any {
	if f == nil {
		return nil
	}
	out := map[string]any{
		"type":     responseFieldTypeString(f.Type),
		"required": f.Required,
		"nullable": f.Nullable,
	}
	if f.Name != "" {
		out["name"] = f.Name
	}
	if len(f.Fields) > 0 {
		fields := make([]any, len(f.Fields))
		for i, child := range f.Fields {
			fields[i] = responseFieldToMap(child)
		}
		out["fields"] = fields
	}
	if f.Items != nil {
		out["items"] = responseFieldToMap(f.Items)
	}
	if policy := extraFieldPolicyString(f.ExtraFieldPolicy); policy != "" {
		out["extra_field_policy"] = policy
	}
	if len(f.EnumValues) > 0 {
		values := make([]any, len(f.EnumValues))
		for i, value := range f.EnumValues {
			values[i] = value
		}
		out["enum_values"] = values
	}
	if f.MinLength != nil {
		out["min_length"] = float64(*f.MinLength)
	}
	if f.MaxLength != nil {
		out["max_length"] = float64(*f.MaxLength)
	}
	if f.MinValue != nil {
		out["min_value"] = *f.MinValue
	}
	if f.MaxValue != nil {
		out["max_value"] = *f.MaxValue
	}
	if f.MinItems != nil {
		out["min_items"] = float64(*f.MinItems)
	}
	if f.MaxItems != nil {
		out["max_items"] = float64(*f.MaxItems)
	}
	return out
}

func responseFieldTypeString(t pb.ResponseFieldType) string {
	switch t {
	case pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT:
		return "object"
	case pb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY:
		return "array"
	case pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING:
		return "string"
	case pb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER:
		return "integer"
	case pb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER:
		return "number"
	case pb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN:
		return "boolean"
	default:
		return "unspecified"
	}
}

func extraFieldPolicyString(p pb.ResponseExtraFieldPolicy) string {
	switch p {
	case pb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT:
		return "reject"
	case pb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW:
		return "allow"
	default:
		return ""
	}
}
