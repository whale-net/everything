package responsecontract

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// ValidateCandidate strictly validates one JSON value against schema without
// coercion. It returns the original raw JSON on success, or a safe Violation
// that never echoes rejected candidate content.
func ValidateCandidate(schema *whagentpb.ResponseSchema, raw string) (string, *Violation) {
	if schema == nil || schema.Root == nil {
		return "", &Violation{Path: "root", Reason: "no schema"}
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if v := validateValue(dec, schema.Root, "root"); v != nil {
		return "", v
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return "", &Violation{Path: "root", Reason: "trailing content"}
		}
		return "", &Violation{Path: "root", Reason: "malformed JSON"}
	}
	return raw, nil
}

func syntaxError() *Violation {
	return &Violation{Path: "root", Reason: "malformed JSON"}
}

func validateValue(dec *json.Decoder, field *whagentpb.ResponseField, path string) *Violation {
	tok, err := dec.Token()
	if err != nil {
		return syntaxError()
	}
	if tok == nil {
		if !field.Nullable {
			return &Violation{Path: path, Reason: "null not allowed"}
		}
		return nil
	}

	switch field.Type {
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT:
		delim, ok := tok.(json.Delim)
		if !ok || delim != '{' {
			return &Violation{Path: path, Reason: "expected object"}
		}
		return validateObject(dec, field, path)
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY:
		delim, ok := tok.(json.Delim)
		if !ok || delim != '[' {
			return &Violation{Path: path, Reason: "expected array"}
		}
		return validateArray(dec, field, path)
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING:
		s, ok := tok.(string)
		if !ok {
			return &Violation{Path: path, Reason: "expected string"}
		}
		return validateString(s, field, path)
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER:
		n, ok := tok.(json.Number)
		if !ok {
			return &Violation{Path: path, Reason: "expected integer"}
		}
		return validateNumber(n.String(), field, path, true)
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER:
		n, ok := tok.(json.Number)
		if !ok {
			return &Violation{Path: path, Reason: "expected number"}
		}
		return validateNumber(n.String(), field, path, false)
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN:
		if _, ok := tok.(bool); !ok {
			return &Violation{Path: path, Reason: "expected boolean"}
		}
		return nil
	default:
		return &Violation{Path: path, Reason: "unsupported field type"}
	}
}

func validateObject(dec *json.Decoder, field *whagentpb.ResponseField, path string) *Violation {
	declared := make(map[string]*whagentpb.ResponseField, len(field.Fields))
	for _, child := range field.Fields {
		declared[child.Name] = child
	}
	seen := make(map[string]struct{})
	allowExtra := field.ExtraFieldPolicy == whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return syntaxError()
		}
		key, ok := keyTok.(string)
		if !ok {
			return syntaxError()
		}
		child, known := declared[key]
		if !known {
			if !allowExtra {
				return &Violation{Path: path, Reason: "undeclared field"}
			}
			if _, dup := seen[key]; dup {
				return &Violation{Path: path, Reason: "duplicate field"}
			}
			seen[key] = struct{}{}
			if v := validateAny(dec); v != nil {
				return v
			}
			continue
		}
		childPath := path + "." + key
		if _, dup := seen[key]; dup {
			return &Violation{Path: childPath, Reason: "duplicate field"}
		}
		seen[key] = struct{}{}
		if v := validateValue(dec, child, childPath); v != nil {
			return v
		}
	}
	if _, err := dec.Token(); err != nil {
		return syntaxError()
	}

	for _, child := range field.Fields {
		if !child.Required {
			continue
		}
		if _, present := seen[child.Name]; !present {
			return &Violation{Path: path + "." + child.Name, Reason: "missing required field"}
		}
	}
	return nil
}

func validateArray(dec *json.Decoder, field *whagentpb.ResponseField, path string) *Violation {
	var count int32
	for dec.More() {
		itemPath := fmt.Sprintf("%s[%d]", path, count)
		if v := validateValue(dec, field.Items, itemPath); v != nil {
			return v
		}
		count++
	}
	if _, err := dec.Token(); err != nil {
		return syntaxError()
	}
	if field.MinItems != nil && count < *field.MinItems {
		return &Violation{Path: path, Reason: "too few items"}
	}
	if field.MaxItems != nil && count > *field.MaxItems {
		return &Violation{Path: path, Reason: "too many items"}
	}
	return nil
}

func validateString(s string, field *whagentpb.ResponseField, path string) *Violation {
	if len(field.EnumValues) > 0 {
		allowed := false
		for _, value := range field.EnumValues {
			if s == value {
				allowed = true
				break
			}
		}
		if !allowed {
			return &Violation{Path: path, Reason: "value not in enum"}
		}
	}
	n := int32(utf8.RuneCountInString(s))
	if field.MinLength != nil && n < *field.MinLength {
		return &Violation{Path: path, Reason: "string too short"}
	}
	if field.MaxLength != nil && n > *field.MaxLength {
		return &Violation{Path: path, Reason: "string too long"}
	}
	return nil
}

func validateNumber(raw string, field *whagentpb.ResponseField, path string, integerOnly bool) *Violation {
	value, ok := parseExactNumber(raw, integerOnly)
	if !ok {
		reason := "invalid number"
		if integerOnly {
			reason = "expected integer"
		}
		return &Violation{Path: path, Reason: reason}
	}
	if field.MinValue != nil {
		minVal, ok := parseExactNumber(*field.MinValue, integerOnly)
		if ok && value.Cmp(minVal) < 0 {
			return &Violation{Path: path, Reason: "number below minimum"}
		}
	}
	if field.MaxValue != nil {
		maxVal, ok := parseExactNumber(*field.MaxValue, integerOnly)
		if ok && value.Cmp(maxVal) > 0 {
			return &Violation{Path: path, Reason: "number above maximum"}
		}
	}
	return nil
}

// validateAny consumes and syntax-checks an undeclared value while enforcing
// duplicate-key rejection at every nesting level.
func validateAny(dec *json.Decoder) *Violation {
	tok, err := dec.Token()
	if err != nil {
		return syntaxError()
	}
	if tok == nil {
		return nil
	}
	switch v := tok.(type) {
	case json.Delim:
		switch v {
		case '{':
			seen := make(map[string]struct{})
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return syntaxError()
				}
				key, ok := keyTok.(string)
				if !ok {
					return syntaxError()
				}
				if _, dup := seen[key]; dup {
					return &Violation{Path: "root", Reason: "duplicate field"}
				}
				seen[key] = struct{}{}
				if sub := validateAny(dec); sub != nil {
					return sub
				}
			}
			if _, err := dec.Token(); err != nil {
				return syntaxError()
			}
			return nil
		case '[':
			for dec.More() {
				if sub := validateAny(dec); sub != nil {
					return sub
				}
			}
			if _, err := dec.Token(); err != nil {
				return syntaxError()
			}
			return nil
		default:
			return syntaxError()
		}
	case json.Number:
		if !jsonNumberPattern.MatchString(v.String()) {
			return syntaxError()
		}
	}
	return nil
}
