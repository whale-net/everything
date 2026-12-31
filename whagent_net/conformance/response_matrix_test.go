package conformance

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
)

//go:embed testdata/response_cases.json
var responseCasesJSON []byte

type responseRule struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Surfaces   []string `json:"surfaces"`
	Exclusions []string `json:"exclusions"`
}

type candidateCase struct {
	Name   string `json:"name"`
	Schema string `json:"schema"`
	Input  string `json:"input"`
	Valid  bool   `json:"valid"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type overrideCase struct {
	Name              string `json:"name"`
	PinnedSchema      string `json:"pinned_schema"`
	PinnedLimit       int32  `json:"pinned_limit"`
	Mode              string `json:"mode"`
	ReplacementSchema string `json:"replacement_schema"`
	OverrideLimit     int32  `json:"override_limit"`
	OverrideLimitSet  bool   `json:"override_limit_set"`
	Valid             bool   `json:"valid"`
	Enforced          bool   `json:"enforced"`
	Limit             int32  `json:"limit"`
	Path              string `json:"path"`
}

type responseFixture struct {
	SchemaVersion  string          `json:"schema_version"`
	Feature        string          `json:"feature"`
	Canary         string          `json:"canary"`
	Surfaces       []string        `json:"surfaces"`
	Rules          []responseRule  `json:"rules"`
	CandidateCases []candidateCase `json:"candidate_cases"`
	OverrideCases  []overrideCase  `json:"override_cases"`
	RuleCoverage   []ruleCoverage  `json:"rule_coverage"`
}

func loadResponseFixture(t *testing.T) responseFixture {
	t.Helper()
	var f responseFixture
	if err := json.Unmarshal(responseCasesJSON, &f); err != nil {
		t.Fatalf("parse response cases fixture: %v", err)
	}
	if f.SchemaVersion != "1" {
		t.Fatalf("unexpected fixture schema_version %q", f.SchemaVersion)
	}
	if len(f.CandidateCases) == 0 || len(f.Rules) == 0 || len(f.OverrideCases) == 0 {
		t.Fatal("response cases fixture is missing cases or rules")
	}
	return f
}

func reqRuleIDs() []string {
	return []string{
		"60d2fa14-30c9-42e6-820b-8f45fa5c410e",
		"007ba242-0289-46a5-a997-0a8668e1e4b7",
		"897c52b5-4abb-4175-8f1b-8f4233e8edc7",
		"298984b9-ba4d-44af-bcf7-eb4b0bcaa1d9",
		"8b262e30-9e25-4d20-87d8-8d0a97a7fe5d",
		"481467c9-10de-49ce-99fe-f06757a4010c",
		"1a82f611-f3d5-4a0b-8f12-e51af7d39e72",
		"84da8e42-b3a3-4b18-bdd5-582906b0431a",
		"6676cc61-0701-4012-8caa-e0697285dc4b",
		"4c5eea18-ce58-41b4-b229-8192e718562d",
		"79d98495-d6a2-459e-b8be-cd9ab8aa949e",
		"dfd2c0a0-3bc2-4d2d-84a3-346ef5e744ea",
	}
}

func i32p(v int32) *int32   { return &v }
func strp(v string) *string { return &v }

func fixtureSchemas() map[string]*whagentpb.ResponseSchema {
	t := whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT
	_ = t
	return map[string]*whagentpb.ResponseSchema{
		"nested": {Root: &whagentpb.ResponseField{
			Type:             whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW,
			Fields: []*whagentpb.ResponseField{
				{
					Name: "label", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
					Required: true, Nullable: true,
					EnumValues: []string{"é", "日本", ""},
					MinLength:  i32p(0), MaxLength: i32p(2),
				},
				{
					Name: "count", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER,
					Required: true, MinValue: strp("-9007199254740993"), MaxValue: strp("9007199254740993"),
				},
				{
					Name: "ratio", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER,
					Nullable: true, MinValue: strp("-1.000000000000000000000000001"), MaxValue: strp("1e3"),
				},
				{Name: "active", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN, Required: true},
				{
					Name: "tags", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
					Nullable: true, MinItems: i32p(0), MaxItems: i32p(3),
					Items: &whagentpb.ResponseField{Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
				},
				{
					Name: "nested", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
					Required: true, ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT,
					Fields: []*whagentpb.ResponseField{
						{Name: "id", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Required: true, MinLength: i32p(1)},
						{
							Name: "rows", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
							Items: &whagentpb.ResponseField{
								Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
								Fields: []*whagentpb.ResponseField{
									{Name: "ok", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN, Required: true},
								},
							},
						},
					},
				},
			},
		}},
		"string_length": {Root: &whagentpb.ResponseField{
			Type:      whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			MinLength: i32p(2), MaxLength: i32p(3),
		}},
		"string_enum": {Root: &whagentpb.ResponseField{
			Type:       whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			EnumValues: []string{"ok", "retry"},
		}},
		"integer_range": {Root: &whagentpb.ResponseField{
			Type:     whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER,
			MinValue: strp("-2"), MaxValue: strp("2"),
		}},
		"number_range": {Root: &whagentpb.ResponseField{
			Type:     whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER,
			MinValue: strp("1.5"), MaxValue: strp("2.5"),
		}},
		"array_count": {Root: &whagentpb.ResponseField{
			Type:     whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
			MinItems: i32p(1), MaxItems: i32p(2),
			Items: &whagentpb.ResponseField{Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
		}},
		"nullable_string": {Root: &whagentpb.ResponseField{
			Type:     whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			Nullable: true,
		}},
		"boolean": {Root: &whagentpb.ResponseField{
			Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN,
		}},
		"object_optional": {Root: &whagentpb.ResponseField{
			Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Fields: []*whagentpb.ResponseField{
				{Name: "opt", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
			},
		}},
		"object_allow": {Root: &whagentpb.ResponseField{
			Type:             whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW,
			Fields: []*whagentpb.ResponseField{
				{Name: "known", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
			},
		}},
		"object_reject": {Root: &whagentpb.ResponseField{
			Type:             whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT,
			Fields: []*whagentpb.ResponseField{
				{Name: "known", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
			},
		}},
	}
}

func chainSchema(depth int, withRootName bool) *whagentpb.ResponseSchema {
	field := &whagentpb.ResponseField{Name: "leaf", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING}
	for i := depth - 1; i > 0; i-- {
		field = &whagentpb.ResponseField{
			Name: "next", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Fields: []*whagentpb.ResponseField{field},
		}
	}
	if !withRootName {
		field.Name = ""
	}
	return &whagentpb.ResponseSchema{Root: field}
}

func wideSchema(children int) *whagentpb.ResponseSchema {
	fields := make([]*whagentpb.ResponseField, children)
	for i := range fields {
		fields[i] = &whagentpb.ResponseField{
			Name: fmt.Sprintf("f%d", i),
			Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
		}
	}
	return &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type:   whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
		Fields: fields,
	}}
}

func TestResponseContractFixture_CoversEveryRuleAndSurface(t *testing.T) {
	fixture := loadResponseFixture(t)
	allowed := map[string]bool{}
	for _, s := range fixture.Surfaces {
		allowed[s] = true
	}
	seen := map[string]bool{}
	for _, rule := range fixture.Rules {
		seen[rule.ID] = true
		if rule.Name == "" || rule.Kind == "" {
			t.Errorf("rule %s lacks name/kind", rule.ID)
		}
		if len(rule.Surfaces) == 0 {
			t.Errorf("rule %s has no surfaces", rule.ID)
		}
		for _, s := range rule.Surfaces {
			if !allowed[s] {
				t.Errorf("rule %s names unknown surface %q", rule.ID, s)
			}
		}
	}
	for _, id := range reqRuleIDs() {
		if !seen[id] {
			t.Errorf("fixture missing rule %s", id)
		}
	}
	if len(fixture.Rules) != len(reqRuleIDs()) {
		t.Errorf("fixture has %d rules, expected %d", len(fixture.Rules), len(reqRuleIDs()))
	}
}

func TestResponseContractMatrix_CandidateCasesDeterministic(t *testing.T) {
	fixture := loadResponseFixture(t)
	schemas := fixtureSchemas()
	for _, schema := range schemas {
		if _, err := responsecontract.ParseSchema(schema); err != nil {
			t.Fatalf("fixture schema invalid: %v", err)
		}
		raw, err := protojson.Marshal(schema)
		if err != nil {
			t.Fatalf("protojson marshal schema: %v", err)
		}
		roundTripped := &whagentpb.ResponseSchema{}
		if err := protojson.Unmarshal(raw, roundTripped); err != nil {
			t.Fatalf("protojson unmarshal schema: %v", err)
		}
		if !proto.Equal(schema, roundTripped) {
			t.Fatalf("schema protojson round trip drifted")
		}
	}

	canaryHit := false
	for _, tc := range fixture.CandidateCases {
		t.Run(tc.Name, func(t *testing.T) {
			schema, ok := schemas[tc.Schema]
			if !ok {
				t.Fatalf("unknown fixture schema %q", tc.Schema)
			}
			var first string
			var firstPath, firstReason string
			var firstValid bool
			for round := 0; round < 3; round++ {
				got, violation := responsecontract.ValidateCandidate(schema, tc.Input)
				valid := violation == nil
				path, reason := "", ""
				if violation != nil {
					path, reason = violation.Path, violation.Reason
				} else if got != tc.Input {
					t.Fatalf("round %d: accepted value changed from %q to %q", round, tc.Input, got)
				}
				if round == 0 {
					first, firstValid, firstPath, firstReason = got, valid, path, reason
				} else if got != first || valid != firstValid || path != firstPath || reason != firstReason {
					t.Fatalf("round %d: divergent repeat result", round)
				}
			}
			if firstValid != tc.Valid {
				t.Fatalf("valid = %v, want %v (path=%q reason=%q)", firstValid, tc.Valid, firstPath, firstReason)
			}
			if tc.Path != "" && firstPath != tc.Path {
				t.Fatalf("path = %q, want %q (reason=%q)", firstPath, tc.Path, firstReason)
			}
			if tc.Reason != "" && !strings.Contains(firstReason, tc.Reason) {
				t.Fatalf("reason = %q, want substring %q", firstReason, tc.Reason)
			}
			// Diagnostics must never echo rejected candidate content, and the
			// canary used as input must be the fixture's real canary value.
			if !tc.Valid {
				_, v := responsecontract.ValidateCandidate(schema, tc.Input)
				if v != nil {
					if fixture.Canary == "" {
						t.Fatal("fixture canary is empty")
					}
					if strings.Contains(v.Error(), fixture.Canary) || strings.Contains(v.Path, fixture.Canary) || strings.Contains(v.Reason, fixture.Canary) {
						t.Fatalf("violation leaked canary %q: %+v", fixture.Canary, v)
					}
					if strings.Contains(tc.Input, fixture.Canary) {
						canaryHit = true
					}
				}
			}
		})
	}
	if !canaryHit {
		t.Fatalf("no invalid fixture candidate actually contained the canary %q", fixture.Canary)
	}
}

func TestResponseContractMatrix_ConfigurationBoundaries(t *testing.T) {
	validCases := []struct {
		name   string
		schema *whagentpb.ResponseSchema
		limit  *int32
	}{
		{"depth_16", chainSchema(16, false), i32p(1)},
		{"depth_16_named_root", chainSchema(16, true), i32p(10)},
		{"nodes_255", wideSchema(254), i32p(3)},
		{"nodes_256", wideSchema(255), nil},
	}
	for _, tc := range validCases {
		t.Run("valid_"+tc.name, func(t *testing.T) {
			if err := responsecontract.ValidateSettings(&whagentpb.ResponseSettings{Schema: tc.schema, AttemptLimit: tc.limit}); err != nil {
				t.Fatalf("expected valid settings, got %v", err)
			}
		})
	}

	invalidCases := []struct {
		name   string
		schema *whagentpb.ResponseSchema
		limit  *int32
		path   string
	}{
		{"depth_17", chainSchema(17, false), nil, "root"},
		{"nodes_257", wideSchema(256), nil, "root.f255"},
		{"limit_0", nil, i32p(0), "attemptLimit"},
		{"limit_11", nil, i32p(11), "attemptLimit"},
		{"limit_negative", nil, i32p(-1), "attemptLimit"},
		{"missing_root", &whagentpb.ResponseSchema{}, nil, "root"},
		{"missing_type", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{}}, nil, "root.type"},
		{"unsupported_type", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{Type: whagentpb.ResponseFieldType(99)}}, nil, "root.type"},
		{"duplicate_fields", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Fields: []*whagentpb.ResponseField{
				{Name: "dup", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
				{Name: "dup", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
			},
		}}, nil, "root.dup"},
		{"inapplicable_constraint", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:      whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN,
			MinLength: i32p(1),
		}}, nil, "root.minLength"},
		{"contradictory_length", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:      whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			MinLength: i32p(5), MaxLength: i32p(2),
		}}, nil, "root.maxLength"},
		{"contradictory_items", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:     whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
			MinItems: i32p(3), MaxItems: i32p(1),
			Items: &whagentpb.ResponseField{Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
		}}, nil, "root.maxItems"},
		{"missing_array_items", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
		}}, nil, "root.items"},
		{"invalid_number_bound", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:     whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER,
			MinValue: strp("NaN"),
		}}, nil, "root.minValue"},
	}
	for _, tc := range invalidCases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			err := responsecontract.ValidateSettings(&whagentpb.ResponseSettings{Schema: tc.schema, AttemptLimit: tc.limit})
			if err == nil {
				t.Fatalf("expected error")
			}
			if !strings.Contains(err.Error(), tc.path) {
				t.Fatalf("error %q does not name path %q", err.Error(), tc.path)
			}
		})
	}
}

func TestResponseContractMatrix_PinnedSchemaAndLimitRoundTrip(t *testing.T) {
	schemas := fixtureSchemas()
	v1 := &whagentpb.ResponseSettings{Schema: schemas["nested"], AttemptLimit: i32p(4)}
	v2 := &whagentpb.ResponseSettings{Schema: schemas["boolean"], AttemptLimit: i32p(9)}

	for name, settings := range map[string]*whagentpb.ResponseSettings{"v1": v1, "v2": v2} {
		t.Run(name+"_protojson_round_trip", func(t *testing.T) {
			raw, err := protojson.Marshal(settings)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			decoded := &whagentpb.ResponseSettings{}
			if err := protojson.Unmarshal(raw, decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if !proto.Equal(settings, decoded) {
				t.Fatalf("settings drifted after round trip")
			}
			if err := responsecontract.ValidateSettings(decoded); err != nil {
				t.Fatalf("round-tripped settings invalid: %v", err)
			}
		})
	}

	// An existing session pinned to v1 resolves v1 even after v2 replaces
	// the agent's current settings; a new session pinned to v2 resolves v2.
	oldSession, err := responsecontract.Resolve(v1, nil)
	if err != nil {
		t.Fatalf("resolve old pinned revision: %v", err)
	}
	newSession, err := responsecontract.Resolve(v2, nil)
	if err != nil {
		t.Fatalf("resolve new pinned revision: %v", err)
	}
	if oldSession.AttemptLimit != 4 || oldSession.Schema.GetRoot().GetType() != whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT {
		t.Fatalf("old pinned revision drifted: %+v", oldSession)
	}
	if newSession.AttemptLimit != 9 || newSession.Schema.GetRoot().GetType() != whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN {
		t.Fatalf("new pinned revision drifted: %+v", newSession)
	}
}

func TestResponseContractMatrix_TurnSelectionPrecedence(t *testing.T) {
	fixture := loadResponseFixture(t)
	schemas := fixtureSchemas()
	for _, tc := range fixture.OverrideCases {
		t.Run(tc.Name, func(t *testing.T) {
			var pinned *whagentpb.ResponseSettings
			if tc.PinnedSchema != "" {
				pinned = &whagentpb.ResponseSettings{Schema: schemas[tc.PinnedSchema]}
				if tc.PinnedLimit > 0 {
					pinned.AttemptLimit = i32p(tc.PinnedLimit)
				}
			}
			var override *whagentpb.TurnResponseOverride
			if tc.Name != "inherit_omitted" && tc.Name != "no_pinned_no_override" {
				override = &whagentpb.TurnResponseOverride{}
				switch tc.Mode {
				case "inherit":
					override.Mode = whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT
				case "replace":
					override.Mode = whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE
				case "disable":
					override.Mode = whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE
				}
				if tc.ReplacementSchema != "" {
					override.Schema = schemas[tc.ReplacementSchema]
				}
				if tc.OverrideLimitSet || (tc.OverrideLimit != 0 && tc.Name != "inherit_limit_override" && tc.Name != "disabled_limit_override") {
					override.AttemptLimit = i32p(tc.OverrideLimit)
				}
				if tc.Name == "inherit_limit_override" || tc.Name == "disabled_limit_override" {
					override.AttemptLimit = i32p(tc.OverrideLimit)
				}
				if tc.Name == "limit_zero_rejected" {
					override.AttemptLimit = i32p(0)
				}
			}
			resolved, err := responsecontract.Resolve(pinned, override)
			if !tc.Valid {
				if err == nil {
					t.Fatalf("expected invalid override, got %+v", resolved)
				}
				if !strings.Contains(err.Error(), tc.Path) {
					t.Fatalf("error %q does not name path %q", err.Error(), tc.Path)
				}
				return
			}
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if (resolved.Schema != nil) != tc.Enforced {
				t.Fatalf("enforced = %v, want %v", resolved.Schema != nil, tc.Enforced)
			}
			if resolved.AttemptLimit != tc.Limit {
				t.Fatalf("limit = %d, want %d", resolved.AttemptLimit, tc.Limit)
			}
		})
	}
}
