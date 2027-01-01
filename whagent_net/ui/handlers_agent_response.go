package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/logging"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
	"github.com/whale-net/everything/whagent_net/ui/components"
)

// responseFormError carries a response-contract field error so the editor can
// render it inline instead of as a page-level alert.
type responseFormError struct {
	field   string
	message string
}

func (e *responseFormError) Error() string { return e.message }

// responseFieldToJSONMap encodes a schema field in the friendly JSON shape
// shared with the MCP surface.
func responseFieldToJSONMap(f *whagentpb.ResponseField) map[string]any {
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
			fields[i] = responseFieldToJSONMap(child)
		}
		out["fields"] = fields
	}
	if f.Items != nil {
		out["items"] = responseFieldToJSONMap(f.Items)
	}
	if policy := extraFieldPolicyString(f.ExtraFieldPolicy); policy != "" {
		out["extra_field_policy"] = policy
	}
	if len(f.EnumValues) > 0 {
		values := make([]any, len(f.EnumValues))
		for i, v := range f.EnumValues {
			values[i] = v
		}
		out["enum_values"] = values
	}
	if f.MinLength != nil {
		out["min_length"] = *f.MinLength
	}
	if f.MaxLength != nil {
		out["max_length"] = *f.MaxLength
	}
	if f.MinValue != nil {
		out["min_value"] = *f.MinValue
	}
	if f.MaxValue != nil {
		out["max_value"] = *f.MaxValue
	}
	if f.MinItems != nil {
		out["min_items"] = *f.MinItems
	}
	if f.MaxItems != nil {
		out["max_items"] = *f.MaxItems
	}
	return out
}

func responseSchemaJSON(schema *whagentpb.ResponseSchema) string {
	if schema == nil || schema.Root == nil {
		return ""
	}
	raw, err := json.MarshalIndent(responseFieldToJSONMap(schema.Root), "", "  ")
	if err != nil {
		return ""
	}
	return string(raw)
}

func responseFieldTypeString(t whagentpb.ResponseFieldType) string {
	switch t {
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT:
		return "object"
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY:
		return "array"
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING:
		return "string"
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER:
		return "integer"
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER:
		return "number"
	case whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN:
		return "boolean"
	default:
		return "unspecified"
	}
}

func extraFieldPolicyString(p whagentpb.ResponseExtraFieldPolicy) string {
	switch p {
	case whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT:
		return "reject"
	case whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW:
		return "allow"
	default:
		return ""
	}
}

// responseSchemaFromJSON parses the editor's root field JSON strictly and
// validates it with the shared responsecontract rules.
func responseSchemaFromJSON(raw string) (*whagentpb.ResponseSchema, error) {
	value, err := decodeStrictJSON(raw)
	if err != nil {
		return nil, err
	}
	m, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("root: must be a field definition object")
	}
	root, err := responseFieldFromJSONMap(m, "root")
	if err != nil {
		return nil, err
	}
	schema := &whagentpb.ResponseSchema{Root: root}
	if _, err := responsecontract.ParseSchema(schema); err != nil {
		return nil, err
	}
	return schema, nil
}

func responseFieldFromJSONMap(m map[string]any, path string) (*whagentpb.ResponseField, error) {
	f := &whagentpb.ResponseField{}
	for rawKey, val := range m {
		key := normalizeResponseJSONKey(rawKey)
		if val == nil {
			continue
		}
		switch key {
		case "name":
			s, ok := val.(string)
			if !ok {
				return nil, fmt.Errorf("%s.name: must be a string", path)
			}
			f.Name = s
		case "type":
			t, err := responseFieldTypeFromJSON(val, path+".type")
			if err != nil {
				return nil, err
			}
			f.Type = t
		case "required":
			b, ok := val.(bool)
			if !ok {
				return nil, fmt.Errorf("%s.required: must be a boolean", path)
			}
			f.Required = b
		case "nullable":
			b, ok := val.(bool)
			if !ok {
				return nil, fmt.Errorf("%s.nullable: must be a boolean", path)
			}
			f.Nullable = b
		case "fields":
			fields, err := responseFieldsFromJSON(val, path+".fields")
			if err != nil {
				return nil, err
			}
			f.Fields = fields
		case "items":
			child, ok := val.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s.items: must be a field definition object", path)
			}
			item, err := responseFieldFromJSONMap(child, path+".items")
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
			return nil, fmt.Errorf("%s.%s: unknown field", path, rawKey)
		}
	}
	return f, nil
}

func responseFieldsFromJSON(val any, path string) ([]*whagentpb.ResponseField, error) {
	elements, ok := val.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: must be an array of field definitions", path)
	}
	out := make([]*whagentpb.ResponseField, 0, len(elements))
	for i, elem := range elements {
		elemPath := fmt.Sprintf("%s[%d]", path, i)
		if elem == nil {
			out = append(out, nil)
			continue
		}
		child, ok := elem.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: must be a field definition object", elemPath)
		}
		f, err := responseFieldFromJSONMap(child, elemPath)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

func responseFieldTypeFromJSON(val any, path string) (whagentpb.ResponseFieldType, error) {
	if s, ok := val.(string); ok {
		switch normalizeResponseJSONKey(s) {
		case "", "unspecified", "responsefieldtypeunspecified":
			return whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_UNSPECIFIED, nil
		case "object", "responsefieldtypeobject":
			return whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT, nil
		case "array", "responsefieldtypearray":
			return whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY, nil
		case "string", "responsefieldtypestring":
			return whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, nil
		case "integer", "responsefieldtypeinteger":
			return whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER, nil
		case "number", "responsefieldtypenumber":
			return whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER, nil
		case "boolean", "responsefieldtypeboolean":
			return whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN, nil
		default:
			return whagentpb.ResponseFieldType(99), nil
		}
	}
	n, err := int64FromJSON(val, path)
	if err != nil {
		return 0, fmt.Errorf("%s: must be a field type string or enum number", path)
	}
	return whagentpb.ResponseFieldType(n), nil
}

func extraFieldPolicyFromJSON(val any, path string) (whagentpb.ResponseExtraFieldPolicy, error) {
	if s, ok := val.(string); ok {
		switch normalizeResponseJSONKey(s) {
		case "", "unspecified", "responseextrafieldpolicyunspecified":
			return whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_UNSPECIFIED, nil
		case "reject", "responseextrafieldpolicyreject":
			return whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT, nil
		case "allow", "responseextrafieldpolicyallow":
			return whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW, nil
		default:
			return whagentpb.ResponseExtraFieldPolicy(77), nil
		}
	}
	n, err := int64FromJSON(val, path)
	if err != nil {
		return 0, fmt.Errorf("%s: must be an extra-field policy string or enum number", path)
	}
	return whagentpb.ResponseExtraFieldPolicy(n), nil
}

func int32FromJSON(val any, path string) (*int32, error) {
	n, err := int64FromJSON(val, path)
	if err != nil {
		return nil, fmt.Errorf("%s: must be an integer", path)
	}
	if n < math.MinInt32 || n > math.MaxInt32 {
		return nil, fmt.Errorf("%s: must be a 32-bit integer", path)
	}
	v := int32(n)
	return &v, nil
}

func int64FromJSON(val any, path string) (int64, error) {
	switch v := val.(type) {
	case json.Number:
		n, err := strconv.ParseInt(v.String(), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s: must be an integer", path)
		}
		return n, nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) || v < math.MinInt64 || v > math.MaxInt64 {
			return 0, fmt.Errorf("%s: must be an integer", path)
		}
		return int64(v), nil
	case int:
		return int64(v), nil
	case int32:
		return int64(v), nil
	case int64:
		return v, nil
	default:
		return 0, fmt.Errorf("%s: must be an integer", path)
	}
}

func stringSliceFromJSON(val any, path string) ([]string, error) {
	elements, ok := val.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: must be an array of strings", path)
	}
	out := make([]string, 0, len(elements))
	for i, elem := range elements {
		s, ok := elem.(string)
		if !ok {
			return nil, fmt.Errorf("%s[%d]: must be a string", path, i)
		}
		out = append(out, s)
	}
	return out, nil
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
	default:
		return nil, fmt.Errorf("%s: must be a JSON number or numeric string", path)
	}
}

func normalizeResponseJSONKey(key string) string {
	return strings.ToLower(strings.ReplaceAll(key, "_", ""))
}

// decodeStrictJSON parses exactly one JSON value using json.Number so
// numeric constraints keep their exact text, and reports syntax positions as
// line/column.
func decodeStrictJSON(raw string) (any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("line 1, column 1: empty JSON")
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, jsonSyntaxError(raw, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return nil, jsonLocationError(raw, dec.InputOffset(), "trailing content")
		}
		return nil, jsonSyntaxError(raw, err)
	}
	return value, nil
}

func jsonSyntaxError(raw string, err error) error {
	var se *json.SyntaxError
	var ute *json.UnmarshalTypeError
	offset := int64(0)
	if errors.As(err, &se) {
		offset = se.Offset
	} else if errors.As(err, &ute) {
		offset = ute.Offset
	}
	return jsonLocationError(raw, offset, err.Error())
}

func jsonLocationError(raw string, offset int64, message string) error {
	line, col := jsonLineColumn(raw, offset)
	return fmt.Errorf("line %d, column %d: %s", line, col, message)
}

func jsonLineColumn(raw string, offset int64) (int, int) {
	idx := int(offset) - 1
	if idx < 0 {
		idx = 0
	}
	if idx > len(raw) {
		idx = len(raw)
	}
	line := 1 + strings.Count(raw[:idx], "\n")
	col := idx - strings.LastIndex(raw[:idx], "\n")
	return line, col
}

// formatJSONText validates JSON syntax and re-indents it without changing
// key order or value spelling.
func formatJSONText(raw string) (string, error) {
	if _, err := decodeStrictJSON(raw); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	trimmed := strings.TrimSpace(raw)
	if err := json.Indent(&buf, []byte(trimmed), "", "  "); err != nil {
		return "", jsonSyntaxError(raw, err)
	}
	return buf.String(), nil
}

func responseSettingsFromForm(v components.AgentFormValues) (*whagentpb.ResponseSettings, error) {
	schemaText := strings.TrimSpace(v.ResponseSchema)
	limitText := strings.TrimSpace(v.ResponseAttemptLimit)
	if schemaText == "" && limitText == "" {
		return nil, nil
	}
	settings := &whagentpb.ResponseSettings{}
	if schemaText != "" {
		schema, err := responseSchemaFromJSON(schemaText)
		if err != nil {
			return nil, &responseFormError{field: "schema", message: err.Error()}
		}
		settings.Schema = schema
	}
	if limitText != "" {
		n, err := strconv.ParseInt(limitText, 10, 32)
		if err != nil {
			return nil, &responseFormError{field: "limit", message: "attemptLimit: must be a whole number"}
		}
		n32 := int32(n)
		settings.AttemptLimit = &n32
	}
	if err := responsecontract.ValidateSettings(settings); err != nil {
		field := "schema"
		if settings.Schema == nil || (settings.AttemptLimit != nil && strings.HasPrefix(err.Error(), "attemptLimit")) {
			field = "limit"
		}
		return nil, &responseFormError{field: field, message: err.Error()}
	}
	return settings, nil
}

// checkResponseSample validates sample JSON against the unsaved schema without
// saving or invoking a model.
func checkResponseSample(schema *whagentpb.ResponseSchema, sample string) error {
	if strings.TrimSpace(sample) == "" {
		return fmt.Errorf("sample JSON is required")
	}
	if _, err := decodeStrictJSON(sample); err != nil {
		return err
	}
	if _, v := responsecontract.ValidateCandidate(schema, sample); v != nil {
		return v
	}
	return nil
}

func (app *App) renderAgentEditResponse(w http.ResponseWriter, r *http.Request, data components.AgentEditPageData) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := components.AgentEditForm(data).Render(r.Context(), w); err != nil {
			logging.Get("main").Error("failed to render agent edit form", "error", err)
			http.Error(w, "Internal server error", http.StatusInternalServerError)
		}
		return
	}
	if err := RenderTempl(w, r, data.Layout.Title, components.AgentEditPage(data)); err != nil {
		logging.Get("main").Error("failed to render agent edit page", "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

func (app *App) newResponseEditData(r *http.Request, agentID string, vals components.AgentFormValues) components.AgentEditPageData {
	data := components.AgentEditPageData{
		Layout:  components.LayoutData{Title: "Edit " + agentID, Active: "Agents", User: htmxauth.GetUser(r.Context()), UserKey: app.voiceUserKey(r.Context())},
		AgentID: agentID,
		Values:  vals,
	}
	defs, err := app.modelDefinitionOptions(r)
	if err != nil {
		data.Error = "could not load model definitions"
	} else {
		data.ModelDefinitions = defs
	}
	return data
}

// handleAgentResponseFormat is POST /agents/{agent_id}/response/format.
func (app *App) handleAgentResponseFormat(w http.ResponseWriter, r *http.Request) {
	if !app.isAgentAdmin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	agentID := r.PathValue("agent_id")
	vals := agentFormFromRequest(r)
	data := app.newResponseEditData(r, agentID, vals)
	if strings.TrimSpace(vals.ResponseSchema) == "" {
		data.ResponseSchemaError = "schema JSON is empty"
	} else if formatted, err := formatJSONText(vals.ResponseSchema); err != nil {
		data.ResponseSchemaError = err.Error()
	} else {
		data.Values.ResponseSchema = formatted
		data.ResponseSchemaNotice = "Schema JSON formatted."
	}
	app.renderAgentEditResponse(w, r, data)
}

// handleAgentResponseCheck is POST /agents/{agent_id}/response/check.
func (app *App) handleAgentResponseCheck(w http.ResponseWriter, r *http.Request) {
	if !app.isAgentAdmin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	agentID := r.PathValue("agent_id")
	vals := agentFormFromRequest(r)
	data := app.newResponseEditData(r, agentID, vals)
	schemaText := strings.TrimSpace(vals.ResponseSchema)
	switch {
	case schemaText == "":
		data.ResponseSampleError = "add a response schema before checking a sample"
	default:
		schema, err := responseSchemaFromJSON(schemaText)
		if err != nil {
			data.ResponseSchemaError = err.Error()
		} else if err := checkResponseSample(schema, vals.ResponseSample); err != nil {
			data.ResponseSampleError = err.Error()
		} else {
			data.ResponseSampleNotice = "Sample JSON matches the schema."
		}
	}
	app.renderAgentEditResponse(w, r, data)
}
