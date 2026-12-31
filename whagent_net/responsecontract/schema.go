// Package responsecontract holds response contract validation and one-turn
// precedence resolution shared by runtime and UI.
package responsecontract

import (
	"fmt"
	"math/big"
	"regexp"
	"unicode/utf8"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

const (
	DefaultAttemptLimit = 3
	MinAttemptLimit     = 1
	MaxAttemptLimit     = 10
	MaxDepth            = 16
	MaxNodes            = 256
)

// Violation is a safe diagnostic naming the offending path and reason without
// echoing candidate content or offending values.
type Violation struct {
	Path   string
	Reason string
}

func (v *Violation) Error() string {
	return fmt.Sprintf("%s: %s", v.Path, v.Reason)
}

func violation(path, reason string) error {
	return &Violation{Path: path, Reason: reason}
}

// jsonNumberPattern matches the JSON number grammar exactly (RFC 8259).
var jsonNumberPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

func parseExactNumber(s string, integerOnly bool) (*big.Rat, bool) {
	if !jsonNumberPattern.MatchString(s) {
		return nil, false
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, false
	}
	if integerOnly && !r.IsInt() {
		return nil, false
	}
	return r, true
}

// ParseSchema validates a response schema and returns it unchanged when valid.
func ParseSchema(schema *whagentpb.ResponseSchema) (*whagentpb.ResponseSchema, error) {
	if schema == nil {
		return nil, violation("root", "missing schema")
	}
	if schema.Root == nil {
		return nil, violation("root", "missing root field")
	}
	w := &schemaWalker{}
	if err := w.visit(schema.Root, "root", 1); err != nil {
		return nil, err
	}
	return schema, nil
}

type schemaWalker struct {
	nodes int
}

func (w *schemaWalker) visit(f *whagentpb.ResponseField, path string, depth int) error {
	if f == nil {
		return violation(path, "missing field definition")
	}
	w.nodes++
	if w.nodes > MaxNodes {
		return violation(path, fmt.Sprintf("schema exceeds %d nodes", MaxNodes))
	}
	if depth > MaxDepth {
		return violation(path, fmt.Sprintf("schema exceeds %d levels", MaxDepth))
	}

	switch f.Type {
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT:
		return w.visitObject(f, path, depth)
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY:
		return w.visitArray(f, path, depth)
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING:
		return w.visitString(f, path)
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER:
		return w.visitNumber(f, path, true)
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER:
		return w.visitNumber(f, path, false)
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN:
		return w.visitBoolean(f, path)
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_UNSPECIFIED:
		return violation(path+".type", "missing field type")
	default:
		return violation(path+".type", "unsupported field type")
	}
}

func (w *schemaWalker) visitObject(f *whagentpb.ResponseField, path string, depth int) error {
	if f.Items != nil {
		return violation(path+".items", "not applicable to object")
	}
	if len(f.EnumValues) > 0 {
		return violation(path+".enumValues", "not applicable to object")
	}
	if f.MinLength != nil {
		return violation(path+".minLength", "not applicable to object")
	}
	if f.MaxLength != nil {
		return violation(path+".maxLength", "not applicable to object")
	}
	if f.MinValue != nil {
		return violation(path+".minValue", "not applicable to object")
	}
	if f.MaxValue != nil {
		return violation(path+".maxValue", "not applicable to object")
	}
	if f.MinItems != nil {
		return violation(path+".minItems", "not applicable to object")
	}
	if f.MaxItems != nil {
		return violation(path+".maxItems", "not applicable to object")
	}
	if err := validateExtraFieldPolicy(f, path); err != nil {
		return err
	}

	seen := make(map[string]struct{}, len(f.Fields))
	for i, child := range f.Fields {
		childPath := fmt.Sprintf("%s.fields[%d]", path, i)
		if child == nil {
			return violation(childPath, "missing field definition")
		}
		if child.Name == "" {
			return violation(childPath, "missing field name")
		}
		childPath = path + "." + child.Name
		if _, dup := seen[child.Name]; dup {
			return violation(childPath, "duplicate field name")
		}
		seen[child.Name] = struct{}{}
		if err := w.visit(child, childPath, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func validateExtraFieldPolicy(f *whagentpb.ResponseField, path string) error {
	switch f.ExtraFieldPolicy {
	case whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_UNSPECIFIED,
		whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT,
		whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW:
		return nil
	default:
		return violation(path+".extraFieldPolicy", "unsupported extra field policy")
	}
}

func (w *schemaWalker) visitArray(f *whagentpb.ResponseField, path string, depth int) error {
	if len(f.Fields) > 0 {
		return violation(path+".fields", "not applicable to array")
	}
	if len(f.EnumValues) > 0 {
		return violation(path+".enumValues", "not applicable to array")
	}
	if f.MinLength != nil {
		return violation(path+".minLength", "not applicable to array")
	}
	if f.MaxLength != nil {
		return violation(path+".maxLength", "not applicable to array")
	}
	if f.MinValue != nil {
		return violation(path+".minValue", "not applicable to array")
	}
	if f.MaxValue != nil {
		return violation(path+".maxValue", "not applicable to array")
	}
	if f.ExtraFieldPolicy != whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_UNSPECIFIED {
		return violation(path+".extraFieldPolicy", "not applicable to array")
	}
	if f.MinItems != nil && *f.MinItems < 0 {
		return violation(path+".minItems", "must be non-negative")
	}
	if f.MaxItems != nil && *f.MaxItems < 0 {
		return violation(path+".maxItems", "must be non-negative")
	}
	if f.MinItems != nil && f.MaxItems != nil && *f.MinItems > *f.MaxItems {
		return violation(path+".maxItems", "minimum items exceeds maximum items")
	}
	if f.Items == nil {
		return violation(path+".items", "missing item schema")
	}
	return w.visit(f.Items, path+"[]", depth+1)
}

func (w *schemaWalker) visitString(f *whagentpb.ResponseField, path string) error {
	if len(f.Fields) > 0 {
		return violation(path+".fields", "not applicable to string")
	}
	if f.Items != nil {
		return violation(path+".items", "not applicable to string")
	}
	if f.MinValue != nil {
		return violation(path+".minValue", "not applicable to string")
	}
	if f.MaxValue != nil {
		return violation(path+".maxValue", "not applicable to string")
	}
	if f.MinItems != nil {
		return violation(path+".minItems", "not applicable to string")
	}
	if f.MaxItems != nil {
		return violation(path+".maxItems", "not applicable to string")
	}
	if f.ExtraFieldPolicy != whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_UNSPECIFIED {
		return violation(path+".extraFieldPolicy", "not applicable to string")
	}
	if f.MinLength != nil && *f.MinLength < 0 {
		return violation(path+".minLength", "must be non-negative")
	}
	if f.MaxLength != nil && *f.MaxLength < 0 {
		return violation(path+".maxLength", "must be non-negative")
	}
	if f.MinLength != nil && f.MaxLength != nil && *f.MinLength > *f.MaxLength {
		return violation(path+".maxLength", "minimum length exceeds maximum length")
	}
	if len(f.EnumValues) > 0 && (f.MinLength != nil || f.MaxLength != nil) {
		satisfied := false
		for _, value := range f.EnumValues {
			n := int32(utf8.RuneCountInString(value))
			if f.MinLength != nil && n < *f.MinLength {
				continue
			}
			if f.MaxLength != nil && n > *f.MaxLength {
				continue
			}
			satisfied = true
			break
		}
		if !satisfied {
			return violation(path+".enumValues", "enum values do not satisfy length constraints")
		}
	}
	return nil
}

func (w *schemaWalker) visitNumber(f *whagentpb.ResponseField, path string, integerOnly bool) error {
	if len(f.Fields) > 0 {
		return violation(path+".fields", "not applicable to number")
	}
	if f.Items != nil {
		return violation(path+".items", "not applicable to number")
	}
	if len(f.EnumValues) > 0 {
		return violation(path+".enumValues", "not applicable to number")
	}
	if f.MinLength != nil {
		return violation(path+".minLength", "not applicable to number")
	}
	if f.MaxLength != nil {
		return violation(path+".maxLength", "not applicable to number")
	}
	if f.MinItems != nil {
		return violation(path+".minItems", "not applicable to number")
	}
	if f.MaxItems != nil {
		return violation(path+".maxItems", "not applicable to number")
	}
	if f.ExtraFieldPolicy != whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_UNSPECIFIED {
		return violation(path+".extraFieldPolicy", "not applicable to number")
	}

	var minVal, maxVal *big.Rat
	if f.MinValue != nil {
		v, ok := parseExactNumber(*f.MinValue, integerOnly)
		if !ok {
			return violation(path+".minValue", "invalid number")
		}
		minVal = v
	}
	if f.MaxValue != nil {
		v, ok := parseExactNumber(*f.MaxValue, integerOnly)
		if !ok {
			return violation(path+".maxValue", "invalid number")
		}
		maxVal = v
	}
	if minVal != nil && maxVal != nil && minVal.Cmp(maxVal) > 0 {
		return violation(path+".maxValue", "minimum value exceeds maximum value")
	}
	return nil
}

func (w *schemaWalker) visitBoolean(f *whagentpb.ResponseField, path string) error {
	if len(f.Fields) > 0 {
		return violation(path+".fields", "not applicable to boolean")
	}
	if f.Items != nil {
		return violation(path+".items", "not applicable to boolean")
	}
	if len(f.EnumValues) > 0 {
		return violation(path+".enumValues", "not applicable to boolean")
	}
	if f.MinLength != nil {
		return violation(path+".minLength", "not applicable to boolean")
	}
	if f.MaxLength != nil {
		return violation(path+".maxLength", "not applicable to boolean")
	}
	if f.MinValue != nil {
		return violation(path+".minValue", "not applicable to boolean")
	}
	if f.MaxValue != nil {
		return violation(path+".maxValue", "not applicable to boolean")
	}
	if f.MinItems != nil {
		return violation(path+".minItems", "not applicable to boolean")
	}
	if f.MaxItems != nil {
		return violation(path+".maxItems", "not applicable to boolean")
	}
	if f.ExtraFieldPolicy != whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_UNSPECIFIED {
		return violation(path+".extraFieldPolicy", "not applicable to boolean")
	}
	return nil
}

// ValidateSettings validates an operator-saved settings bundle.
func ValidateSettings(settings *whagentpb.ResponseSettings) error {
	if settings == nil {
		return nil
	}
	if settings.Schema != nil {
		if _, err := ParseSchema(settings.Schema); err != nil {
			return err
		}
	}
	if settings.AttemptLimit != nil {
		limit := *settings.AttemptLimit
		if limit < MinAttemptLimit || limit > MaxAttemptLimit {
			return violation("attemptLimit", "attempt limit must be between 1 and 10")
		}
	}
	return nil
}
