package responsecontract

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

func schemaI32(v int32) *int32   { return &v }
func schemaStr(v string) *string { return &v }

const (
	schemaTypeObject  = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT
	schemaTypeArray   = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY
	schemaTypeString  = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING
	schemaTypeInteger = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER
	schemaTypeNumber  = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER
	schemaTypeBoolean = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN
	schemaTypeUnset   = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_UNSPECIFIED
)

func schemaLeaf(t whagentpb.ResponseFieldType, name string) *whagentpb.ResponseField {
	return &whagentpb.ResponseField{Name: name, Type: t}
}

func schemaNestedFull() *whagentpb.ResponseSchema {
	return &whagentpb.ResponseSchema{
		Root: &whagentpb.ResponseField{
			Type:             schemaTypeObject,
			ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW,
			Fields: []*whagentpb.ResponseField{
				{
					Name:       "label",
					Type:       schemaTypeString,
					Required:   true,
					Nullable:   true,
					EnumValues: []string{"é", "日本", ""},
					MinLength:  schemaI32(0),
					MaxLength:  schemaI32(2),
				},
				{
					Name:     "count",
					Type:     schemaTypeInteger,
					Required: true,
					MinValue: schemaStr("-9007199254740993"),
					MaxValue: schemaStr("9007199254740993"),
				},
				{
					Name:     "ratio",
					Type:     schemaTypeNumber,
					Nullable: true,
					MinValue: schemaStr("-1.000000000000000000000000001"),
					MaxValue: schemaStr("1e3"),
				},
				{Name: "active", Type: schemaTypeBoolean, Required: true},
				{
					Name:     "tags",
					Type:     schemaTypeArray,
					MinItems: schemaI32(0),
					MaxItems: schemaI32(3),
					Nullable: true,
					Items:    schemaLeaf(schemaTypeString, ""),
				},
				{
					Name:             "nested",
					Type:             schemaTypeObject,
					Required:         true,
					ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT,
					Fields: []*whagentpb.ResponseField{
						{Name: "id", Type: schemaTypeString, Required: true, MinLength: schemaI32(1)},
						{
							Name: "rows",
							Type: schemaTypeArray,
							Items: &whagentpb.ResponseField{
								Type: schemaTypeObject,
								Fields: []*whagentpb.ResponseField{
									{Name: "ok", Type: schemaTypeBoolean, Required: true},
								},
							},
						},
					},
				},
			},
		},
	}
}

func TestSchemaParseValidNestedContractAndPreserveInput(t *testing.T) {
	schema := schemaNestedFull()
	got, err := ParseSchema(schema)
	if err != nil {
		t.Fatalf("ParseSchema failed: %v", err)
	}
	if got != schema {
		t.Fatalf("ParseSchema must return the input unchanged")
	}
	// Explicit zero constraints stay present rather than collapsing to omitted.
	label := schema.Root.Fields[0]
	if label.MinLength == nil || *label.MinLength != 0 {
		t.Fatalf("explicit zero min_length was not preserved: %v", label.MinLength)
	}
	tags := schema.Root.Fields[4]
	if tags.MinItems == nil || *tags.MinItems != 0 {
		t.Fatalf("explicit zero min_items was not preserved: %v", tags.MinItems)
	}
	if proto.Equal(&whagentpb.ResponseSchema{}, schema) {
		t.Fatalf("schema unexpectedly mutated to empty")
	}
}

func TestSchemaProtoJSONRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		msg  proto.Message
	}{
		{"budget_contract", schemaNestedFull()},
		{
			"settings_explicit_zero_and_limit",
			&whagentpb.ResponseSettings{
				Schema: &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
					Type:      schemaTypeString,
					MinLength: schemaI32(0),
					MaxLength: schemaI32(0),
				}},
				AttemptLimit: schemaI32(10),
			},
		},
		{
			"override_replace_limit",
			&whagentpb.TurnResponseOverride{
				Mode:         whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
				Schema:       &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{Type: schemaTypeBoolean}},
				AttemptLimit: schemaI32(1),
			},
		},
		{
			"override_disable_omitted_schema",
			&whagentpb.TurnResponseOverride{
				Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := protojson.Marshal(tc.msg)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			decoded := tc.msg.ProtoReflect().New().Interface()
			if err := protojson.Unmarshal(raw, decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if !proto.Equal(tc.msg, decoded) {
				t.Fatalf("round trip drifted:\noriginal=%v\ndecoded=%v", tc.msg, decoded)
			}
			if settings, ok := tc.msg.(*whagentpb.ResponseSettings); ok {
				if _, err := ParseSchema(settings.Schema); err != nil {
					t.Fatalf("round-tripped schema rejected: %v", err)
				}
				if err := ValidateSettings(settings); err != nil {
					t.Fatalf("round-tripped settings rejected: %v", err)
				}
			}
		})
	}
	// Explicit zero optional scalar must survive JSON even when emitted.
	settings := &whagentpb.ResponseSettings{
		Schema: &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:      schemaTypeString,
			MinLength: schemaI32(0),
		}},
	}
	raw, err := protojson.Marshal(settings)
	if err != nil {
		t.Fatalf("marshal explicit zero: %v", err)
	}
	decoded := &whagentpb.ResponseSettings{}
	if err := protojson.Unmarshal(raw, decoded); err != nil {
		t.Fatalf("unmarshal explicit zero: %v", err)
	}
	if decoded.Schema.Root.MinLength == nil || *decoded.Schema.Root.MinLength != 0 {
		t.Fatalf("explicit zero min_length lost in JSON round trip: %s", raw)
	}
}

func TestSchemaParseRejectsInvalid(t *testing.T) {
	dupFields := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeObject,
		Fields: []*whagentpb.ResponseField{
			schemaLeaf(schemaTypeString, "a"),
			schemaLeaf(schemaTypeInteger, "a"),
		},
	}}
	cases := []struct {
		name     string
		schema   *whagentpb.ResponseSchema
		wantPath string
		wantReas string
	}{
		{"nil_schema", nil, "root", "missing schema"},
		{"nil_root", &whagentpb.ResponseSchema{}, "root", "missing root field"},
		{"missing_type", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{}}, "root.type", "missing field type"},
		{"unsupported_type", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{Type: whagentpb.ResponseFieldType(99)}}, "root.type", "unsupported"},
		{"duplicate_object_fields", dupFields, "root.a", "duplicate field name"},
		{"empty_object_field_name", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:   schemaTypeObject,
			Fields: []*whagentpb.ResponseField{schemaLeaf(schemaTypeString, "")},
		}}, "root.fields[0]", "missing field name"},
		{"nil_object_field", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:   schemaTypeObject,
			Fields: []*whagentpb.ResponseField{nil},
		}}, "root.fields[0]", "missing field definition"},
		{"array_missing_items", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{Type: schemaTypeArray}}, "root.items", "missing item schema"},
		{"unknown_extra_policy", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:             schemaTypeObject,
			ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy(77),
		}}, "root.extraFieldPolicy", "unsupported extra field policy"},
		{"contradictory_lengths", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeString, MinLength: schemaI32(3), MaxLength: schemaI32(2),
		}}, "root.maxLength", "minimum length exceeds maximum length"},
		{"negative_min_length", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeString, MinLength: schemaI32(-1),
		}}, "root.minLength", "non-negative"},
		{"negative_max_length", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeString, MaxLength: schemaI32(-1),
		}}, "root.maxLength", "non-negative"},
		{"contradictory_items", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeArray, Items: schemaLeaf(schemaTypeString, ""),
			MinItems: schemaI32(2), MaxItems: schemaI32(1),
		}}, "root.maxItems", "minimum items exceeds maximum items"},
		{"negative_min_items", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeArray, Items: schemaLeaf(schemaTypeString, ""), MinItems: schemaI32(-1),
		}}, "root.minItems", "non-negative"},
		{"negative_max_items", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeArray, Items: schemaLeaf(schemaTypeString, ""), MaxItems: schemaI32(-1),
		}}, "root.maxItems", "non-negative"},
		{"contradictory_numbers", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeNumber, MinValue: schemaStr("2"), MaxValue: schemaStr("1"),
		}}, "root.maxValue", "minimum value exceeds maximum value"},
		{"contradictory_precision_numbers", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:     schemaTypeNumber,
			MinValue: schemaStr("9007199254740993"),
			MaxValue: schemaStr("9007199254740992"),
		}}, "root.maxValue", "minimum value exceeds maximum value"},
		{"integer_fractional_bound", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeInteger, MinValue: schemaStr("1.5"),
		}}, "root.minValue", "invalid number"},
		{"number_nan", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeNumber, MinValue: schemaStr("NaN"),
		}}, "root.minValue", "invalid number"},
		{"number_plus_sign", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeNumber, MaxValue: schemaStr("+1"),
		}}, "root.maxValue", "invalid number"},
		{"number_fraction_input", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeNumber, MinValue: schemaStr("1/2"),
		}}, "root.minValue", "invalid number"},
		{"number_leading_zero", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeNumber, MinValue: schemaStr("01"),
		}}, "root.minValue", "invalid number"},
		{"number_hex", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeNumber, MinValue: schemaStr("0x10"),
		}}, "root.minValue", "invalid number"},
		{"number_trailing_dot", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeNumber, MinValue: schemaStr("1."),
		}}, "root.minValue", "invalid number"},
		{"enum_length_unsatisfiable", &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeString, EnumValues: []string{"ab"}, MinLength: schemaI32(3),
		}}, "root.enumValues", "enum values do not satisfy length constraints"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseSchema(tc.schema)
			if err == nil {
				t.Fatalf("expected rejection")
			}
			v, ok := err.(*Violation)
			if !ok {
				t.Fatalf("expected *Violation, got %T: %v", err, err)
			}
			if v.Path != tc.wantPath {
				t.Fatalf("path = %q, want %q (reason=%q)", v.Path, tc.wantPath, v.Reason)
			}
			if !strings.Contains(v.Reason, tc.wantReas) {
				t.Fatalf("reason = %q, want substring %q", v.Reason, tc.wantReas)
			}
		})
	}
}

func TestSchemaRejectsInapplicableConstraintsByType(t *testing.T) {
	type constraintInjection struct {
		name   string
		path   string
		inject func(*whagentpb.ResponseField)
	}
	injections := []constraintInjection{
		{"fields", "fields", func(f *whagentpb.ResponseField) {
			f.Fields = []*whagentpb.ResponseField{schemaLeaf(schemaTypeString, "x")}
		}},
		{"items", "items", func(f *whagentpb.ResponseField) {
			f.Items = schemaLeaf(schemaTypeString, "")
		}},
		{"enum", "enumValues", func(f *whagentpb.ResponseField) { f.EnumValues = []string{"x"} }},
		{"min_length", "minLength", func(f *whagentpb.ResponseField) { f.MinLength = schemaI32(1) }},
		{"max_length", "maxLength", func(f *whagentpb.ResponseField) { f.MaxLength = schemaI32(1) }},
		{"min_value", "minValue", func(f *whagentpb.ResponseField) { f.MinValue = schemaStr("1") }},
		{"max_value", "maxValue", func(f *whagentpb.ResponseField) { f.MaxValue = schemaStr("1") }},
		{"min_items", "minItems", func(f *whagentpb.ResponseField) { f.MinItems = schemaI32(0) }},
		{"max_items", "maxItems", func(f *whagentpb.ResponseField) { f.MaxItems = schemaI32(1) }},
		{"extra_policy", "extraFieldPolicy", func(f *whagentpb.ResponseField) {
			f.ExtraFieldPolicy = whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT
		}},
	}
	applicable := map[whagentpb.ResponseFieldType]map[string]bool{
		schemaTypeObject:  {"fields": true, "extra_policy": true},
		schemaTypeArray:   {"items": true, "min_items": true, "max_items": true},
		schemaTypeString:  {"enum": true, "min_length": true, "max_length": true},
		schemaTypeInteger: {"min_value": true, "max_value": true},
		schemaTypeNumber:  {"min_value": true, "max_value": true},
		schemaTypeBoolean: {},
	}
	typeNames := map[whagentpb.ResponseFieldType]string{
		schemaTypeObject: "object", schemaTypeArray: "array", schemaTypeString: "string",
		schemaTypeInteger: "number", schemaTypeNumber: "number", schemaTypeBoolean: "boolean",
	}
	for _, typ := range []whagentpb.ResponseFieldType{
		schemaTypeObject, schemaTypeArray, schemaTypeString,
		schemaTypeInteger, schemaTypeNumber, schemaTypeBoolean,
	} {
		for _, inj := range injections {
			if applicable[typ][inj.name] {
				continue
			}
			t.Run(typeNames[typ]+"_"+inj.name, func(t *testing.T) {
				root := schemaLeaf(typ, "")
				if typ == schemaTypeArray {
					root.Items = schemaLeaf(schemaTypeString, "")
				}
				inj.inject(root)
				if typ == schemaTypeArray {
					// Leave item schema present when injecting to isolate the tested constraint.
					root.Items = schemaLeaf(schemaTypeString, "")
				}
				_, err := ParseSchema(&whagentpb.ResponseSchema{Root: root})
				if err == nil {
					t.Fatalf("expected rejection for inapplicable %s on %s", inj.name, typeNames[typ])
				}
				v, ok := err.(*Violation)
				if !ok {
					t.Fatalf("expected *Violation, got %T", err)
				}
				wantPath := "root." + inj.path
				if v.Path != wantPath {
					t.Fatalf("path = %q, want %q (reason=%q)", v.Path, wantPath, v.Reason)
				}
				if !strings.Contains(v.Reason, "not applicable") {
					t.Fatalf("reason = %q, want not applicable", v.Reason)
				}
			})
		}
	}
}

func TestSchemaUnicodeCharacterLengthConstraints(t *testing.T) {
	// "日本" has two characters but six UTF-8 bytes.
	accept := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeString, EnumValues: []string{"日本"}, MinLength: schemaI32(2), MaxLength: schemaI32(2),
	}}
	if _, err := ParseSchema(accept); err != nil {
		t.Fatalf("unicode enum matching character count rejected: %v", err)
	}
	reject := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeString, EnumValues: []string{"日本"}, MinLength: schemaI32(3),
	}}
	if _, err := ParseSchema(reject); err == nil {
		t.Fatalf("expected byte-count misunderstanding to reject")
	}
	// Emoji is a single rune (4 bytes).
	emoji := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeString, EnumValues: []string{"😀"}, MinLength: schemaI32(1), MaxLength: schemaI32(1),
	}}
	if _, err := ParseSchema(emoji); err != nil {
		t.Fatalf("emoji character count rejected: %v", err)
	}
}

func schemaBuildDepth(levels int) *whagentpb.ResponseSchema {
	// Innermost node is a boolean leaf; each enclosing node is an object.
	node := schemaLeaf(schemaTypeBoolean, "leaf")
	for i := 0; i < levels-1; i++ {
		node = &whagentpb.ResponseField{
			Name:   fmt.Sprintf("n%d", i),
			Type:   schemaTypeObject,
			Fields: []*whagentpb.ResponseField{node},
		}
	}
	node.Name = ""
	return &whagentpb.ResponseSchema{Root: node}
}

func TestSchemaDepthBoundaries(t *testing.T) {
	for _, tc := range []struct {
		levels int
		valid  bool
	}{
		{15, true}, {16, true}, {17, false},
	} {
		t.Run(fmt.Sprintf("depth_%d", tc.levels), func(t *testing.T) {
			_, err := ParseSchema(schemaBuildDepth(tc.levels))
			if tc.valid && err != nil {
				t.Fatalf("depth %d rejected: %v", tc.levels, err)
			}
			if !tc.valid {
				v, ok := err.(*Violation)
				if !ok {
					t.Fatalf("expected violation, got %v", err)
				}
				if !strings.Contains(v.Reason, "levels") {
					t.Fatalf("reason = %q, want levels error", v.Reason)
				}
			}
		})
	}
}

func schemaBuildNodes(nodes int) *whagentpb.ResponseSchema {
	// Root object plus nodes-1 leaf fields.
	root := &whagentpb.ResponseField{Type: schemaTypeObject}
	for i := 0; i < nodes-1; i++ {
		root.Fields = append(root.Fields, schemaLeaf(schemaTypeBoolean, fmt.Sprintf("f%d", i)))
	}
	return &whagentpb.ResponseSchema{Root: root}
}

func TestSchemaNodeCountBoundaries(t *testing.T) {
	for _, tc := range []struct {
		nodes int
		valid bool
	}{
		{255, true}, {256, true}, {257, false},
	} {
		t.Run(fmt.Sprintf("nodes_%d", tc.nodes), func(t *testing.T) {
			_, err := ParseSchema(schemaBuildNodes(tc.nodes))
			if tc.valid && err != nil {
				t.Fatalf("nodes %d rejected: %v", tc.nodes, err)
			}
			if !tc.valid {
				v, ok := err.(*Violation)
				if !ok {
					t.Fatalf("expected violation, got %v", err)
				}
				if !strings.Contains(v.Reason, "nodes") {
					t.Fatalf("reason = %q, want nodes error", v.Reason)
				}
				if !strings.HasPrefix(v.Path, "root.f") {
					t.Fatalf("path = %q, want offending field path", v.Path)
				}
			}
		})
	}
}

func TestSchemaNumericExactBounds(t *testing.T) {
	valid := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type:     schemaTypeInteger,
		MinValue: schemaStr("-9007199254740993"),
		MaxValue: schemaStr("1e3"),
	}}
	if _, err := ParseSchema(valid); err != nil {
		t.Fatalf("exact integer bounds rejected: %v", err)
	}
	// Adjacent large integers are distinguishable only with exact arithmetic.
	invalid := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type:     schemaTypeInteger,
		MinValue: schemaStr("9007199254740993"),
		MaxValue: schemaStr("9007199254740992"),
	}}
	if _, err := ParseSchema(invalid); err == nil {
		t.Fatalf("expected exact numeric contradiction to reject")
	}
}

func TestSchemaValidateSettings(t *testing.T) {
	if err := ValidateSettings(nil); err != nil {
		t.Fatalf("nil settings must be valid: %v", err)
	}
	if err := ValidateSettings(&whagentpb.ResponseSettings{}); err != nil {
		t.Fatalf("empty settings must be valid: %v", err)
	}
	if err := ValidateSettings(&whagentpb.ResponseSettings{AttemptLimit: schemaI32(1)}); err != nil {
		t.Fatalf("limit 1 rejected: %v", err)
	}
	if err := ValidateSettings(&whagentpb.ResponseSettings{AttemptLimit: schemaI32(2)}); err != nil {
		t.Fatalf("limit 2 rejected: %v", err)
	}
	if err := ValidateSettings(&whagentpb.ResponseSettings{AttemptLimit: schemaI32(9)}); err != nil {
		t.Fatalf("limit 9 rejected: %v", err)
	}
	if err := ValidateSettings(&whagentpb.ResponseSettings{AttemptLimit: schemaI32(10)}); err != nil {
		t.Fatalf("limit 10 rejected: %v", err)
	}
	for _, limit := range []int32{-1, 0, 11} {
		err := ValidateSettings(&whagentpb.ResponseSettings{AttemptLimit: schemaI32(limit)})
		v, ok := err.(*Violation)
		if !ok {
			t.Fatalf("limit %d: expected violation, got %v", limit, err)
		}
		if v.Path != "attemptLimit" {
			t.Fatalf("limit %d: path = %q", limit, v.Path)
		}
	}
	badSchema := &whagentpb.ResponseSettings{
		Schema: &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{Type: schemaTypeArray}},
	}
	err := ValidateSettings(badSchema)
	v, ok := err.(*Violation)
	if !ok || v.Path != "root.items" {
		t.Fatalf("invalid schema inside settings: got %v", err)
	}
}

func TestSchemaViolationsDoNotEchoValues(t *testing.T) {
	schema := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type:     schemaTypeNumber,
		MinValue: schemaStr("SECRET-VALUE"),
	}}
	_, err := ParseSchema(schema)
	if err == nil {
		t.Fatalf("expected rejection")
	}
	if strings.Contains(err.Error(), "SECRET-VALUE") {
		t.Fatalf("violation leaked offending value: %v", err)
	}
	var v *Violation
	if !errors.As(err, &v) {
		t.Fatalf("expected *Violation")
	}

	enumSchema := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type:       schemaTypeString,
		EnumValues: []string{"CONFIDENTIAL"},
		MinLength:  schemaI32(99),
	}}
	_, err = ParseSchema(enumSchema)
	if err == nil {
		t.Fatalf("expected enum rejection")
	}
	if strings.Contains(err.Error(), "CONFIDENTIAL") {
		t.Fatalf("violation leaked enum value: %v", err)
	}
}

func TestSchemaExtraFieldPolicyCombinations(t *testing.T) {
	policies := []struct {
		name   string
		policy whagentpb.ResponseExtraFieldPolicy
	}{
		{"unspecified", whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_UNSPECIFIED},
		{"reject", whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT},
		{"allow", whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW},
	}
	for _, tc := range policies {
		t.Run("object_"+tc.name, func(t *testing.T) {
			schema := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
				Type:             schemaTypeObject,
				Nullable:         true,
				ExtraFieldPolicy: tc.policy,
				Fields:           []*whagentpb.ResponseField{schemaLeaf(schemaTypeString, "a")},
			}}
			if _, err := ParseSchema(schema); err != nil {
				t.Fatalf("object with policy %s rejected: %v", tc.name, err)
			}
		})
	}

	nonObjects := []struct {
		name string
		typ  whagentpb.ResponseFieldType
	}{
		{"array", schemaTypeArray},
		{"string", schemaTypeString},
		{"integer", schemaTypeInteger},
		{"number", schemaTypeNumber},
		{"boolean", schemaTypeBoolean},
	}
	explicit := []whagentpb.ResponseExtraFieldPolicy{
		whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT,
		whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW,
	}
	for _, nt := range nonObjects {
		for _, policy := range explicit {
			t.Run(nt.name+"_"+policy.String(), func(t *testing.T) {
				root := schemaLeaf(nt.typ, "")
				if nt.typ == schemaTypeArray {
					root.Items = schemaLeaf(schemaTypeString, "")
				}
				root.ExtraFieldPolicy = policy
				_, err := ParseSchema(&whagentpb.ResponseSchema{Root: root})
				v, ok := err.(*Violation)
				if !ok {
					t.Fatalf("expected *Violation, got %v", err)
				}
				if v.Path != "root.extraFieldPolicy" || !strings.Contains(v.Reason, "not applicable") {
					t.Fatalf("unexpected violation path=%q reason=%q", v.Path, v.Reason)
				}
			})
		}
		t.Run(nt.name+"_unspecified", func(t *testing.T) {
			root := schemaLeaf(nt.typ, "")
			if nt.typ == schemaTypeArray {
				root.Items = schemaLeaf(schemaTypeString, "")
			}
			if _, err := ParseSchema(&whagentpb.ResponseSchema{Root: root}); err != nil {
				t.Fatalf("unspecified policy rejected on %s: %v", nt.name, err)
			}
		})
	}
}

func TestSchemaConstraintEqualityAndZeroBounds(t *testing.T) {
	zeroLength := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeString, MinLength: schemaI32(0), MaxLength: schemaI32(0),
	}}
	if _, err := ParseSchema(zeroLength); err != nil {
		t.Fatalf("equal zero string lengths rejected: %v", err)
	}
	if zeroLength.Root.MinLength == nil || *zeroLength.Root.MinLength != 0 ||
		zeroLength.Root.MaxLength == nil || *zeroLength.Root.MaxLength != 0 {
		t.Fatalf("explicit zero lengths were not preserved")
	}

	zeroItems := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeArray, Items: schemaLeaf(schemaTypeBoolean, ""),
		MinItems: schemaI32(0), MaxItems: schemaI32(0),
	}}
	if _, err := ParseSchema(zeroItems); err != nil {
		t.Fatalf("equal zero item counts rejected: %v", err)
	}
	if zeroItems.Root.MinItems == nil || *zeroItems.Root.MinItems != 0 ||
		zeroItems.Root.MaxItems == nil || *zeroItems.Root.MaxItems != 0 {
		t.Fatalf("explicit zero item counts were not preserved")
	}

	equalInt := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeInteger, MinValue: schemaStr("9007199254740993"), MaxValue: schemaStr("9007199254740993"),
	}}
	if _, err := ParseSchema(equalInt); err != nil {
		t.Fatalf("equal exact integer bounds rejected: %v", err)
	}
	equalNumber := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeNumber, MinValue: schemaStr("-1.50"), MaxValue: schemaStr("-1.50"),
	}}
	if _, err := ParseSchema(equalNumber); err != nil {
		t.Fatalf("equal number bounds rejected: %v", err)
	}
	fractionalInt := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeInteger, MinValue: schemaStr("1.5"), MaxValue: schemaStr("1.5"),
	}}
	if _, err := ParseSchema(fractionalInt); err == nil {
		t.Fatalf("fractional integer bound accepted")
	}

	// An enum only needs one allowed value to satisfy the length bounds.
	partialEnum := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeString, EnumValues: []string{"a", "日本", "12345"},
		MinLength: schemaI32(2), MaxLength: schemaI32(3),
	}}
	if _, err := ParseSchema(partialEnum); err != nil {
		t.Fatalf("enum with a length-satisfying value rejected: %v", err)
	}
	exactEmoji := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeString, EnumValues: []string{"😀", "日本"},
		MinLength: schemaI32(1), MaxLength: schemaI32(2),
	}}
	if _, err := ParseSchema(exactEmoji); err != nil {
		t.Fatalf("multi-rune enum bounds rejected: %v", err)
	}
}

func TestSchemaNestedDuplicateFieldsRejectedAndPreserved(t *testing.T) {
	schema := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeObject,
		Fields: []*whagentpb.ResponseField{
			{Name: "outer", Type: schemaTypeObject, Fields: []*whagentpb.ResponseField{
				schemaLeaf(schemaTypeString, "dup"),
				schemaLeaf(schemaTypeInteger, "dup"),
			}},
		},
	}}
	binary, err := proto.Marshal(schema)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded whagentpb.ResponseSchema
	if err := proto.Unmarshal(binary, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(decoded.Root.Fields[0].Fields) != 2 {
		t.Fatalf("duplicate object fields were not preserved across protobuf encoding")
	}
	_, err = ParseSchema(&decoded)
	v, ok := err.(*Violation)
	if !ok {
		t.Fatalf("expected *Violation, got %v", err)
	}
	if v.Path != "root.outer.dup" || !strings.Contains(v.Reason, "duplicate field name") {
		t.Fatalf("unexpected violation path=%q reason=%q", v.Path, v.Reason)
	}

	sameNameAcrossSiblings := &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeObject,
		Fields: []*whagentpb.ResponseField{
			{Name: "left", Type: schemaTypeObject, Fields: []*whagentpb.ResponseField{schemaLeaf(schemaTypeString, "id")}},
			{Name: "right", Type: schemaTypeObject, Fields: []*whagentpb.ResponseField{schemaLeaf(schemaTypeString, "id")}},
		},
	}}
	if _, err := ParseSchema(sameNameAcrossSiblings); err != nil {
		t.Fatalf("same field name in distinct sibling objects rejected: %v", err)
	}
}

func TestSchemaMalformedUnknownAndDuplicateJSONInput(t *testing.T) {
	validJSON := []byte(`{"root":{"type":"RESPONSE_FIELD_TYPE_OBJECT","extraFieldPolicy":"RESPONSE_EXTRA_FIELD_POLICY_REJECT","fields":[{"name":"a","type":"RESPONSE_FIELD_TYPE_STRING","nullable":true}]}}`)
	var decoded whagentpb.ResponseSchema
	if err := protojson.Unmarshal(validJSON, &decoded); err != nil {
		t.Fatalf("valid schema JSON rejected: %v", err)
	}
	if _, err := ParseSchema(&decoded); err != nil {
		t.Fatalf("valid decoded schema rejected: %v", err)
	}

	badInputs := []struct {
		name string
		raw  string
	}{
		{"malformed_json", `{"root":`},
		{"unknown_field", `{"root":{"type":"RESPONSE_FIELD_TYPE_STRING","unknownField":1}}`},
		{"unknown_enum_name", `{"root":{"type":"BOGUS_TYPE"}}`},
	}
	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			var out whagentpb.ResponseSchema
			if err := protojson.Unmarshal([]byte(tc.raw), &out); err == nil {
				t.Fatalf("expected JSON rejection")
			}
		})
	}

	dupJSON := []byte(`{"root":{"type":"RESPONSE_FIELD_TYPE_OBJECT","fields":[` +
		`{"name":"a","type":"RESPONSE_FIELD_TYPE_STRING"},` +
		`{"name":"a","type":"RESPONSE_FIELD_TYPE_STRING"}]}}`)
	var dupDecoded whagentpb.ResponseSchema
	if err := protojson.Unmarshal(dupJSON, &dupDecoded); err != nil {
		t.Fatalf("duplicate-field JSON could not be decoded for rejection: %v", err)
	}
	_, err := ParseSchema(&dupDecoded)
	v, ok := err.(*Violation)
	if !ok || v.Path != "root.a" || !strings.Contains(v.Reason, "duplicate field name") {
		t.Fatalf("duplicate-field JSON not rejected as duplicate: %v", err)
	}
}

func TestSchemaAllRootTypesNullableRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		root *whagentpb.ResponseField
	}{
		{"object", &whagentpb.ResponseField{Type: schemaTypeObject, Nullable: true, ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT, Fields: []*whagentpb.ResponseField{schemaLeaf(schemaTypeString, "a")}}},
		{"array", &whagentpb.ResponseField{Type: schemaTypeArray, Nullable: true, MinItems: schemaI32(1), MaxItems: schemaI32(2), Items: schemaLeaf(schemaTypeBoolean, "")}},
		{"string", &whagentpb.ResponseField{Type: schemaTypeString, Nullable: true, MinLength: schemaI32(1), MaxLength: schemaI32(4), EnumValues: []string{"ab"}}},
		{"integer", &whagentpb.ResponseField{Type: schemaTypeInteger, Nullable: true, MinValue: schemaStr("-5"), MaxValue: schemaStr("5")}},
		{"number", &whagentpb.ResponseField{Type: schemaTypeNumber, Nullable: true, MinValue: schemaStr("-0.5"), MaxValue: schemaStr("0.5")}},
		{"boolean", &whagentpb.ResponseField{Type: schemaTypeBoolean, Nullable: true, Required: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			schema := &whagentpb.ResponseSchema{Root: tc.root}
			raw, err := protojson.Marshal(schema)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			var decoded whagentpb.ResponseSchema
			if err := protojson.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if !proto.Equal(schema, &decoded) {
				t.Fatalf("round trip drifted: %s", raw)
			}
			if !decoded.Root.Nullable {
				t.Fatalf("nullable flag lost in round trip: %s", raw)
			}
			if _, err := ParseSchema(&decoded); err != nil {
				t.Fatalf("round-tripped schema rejected: %v", err)
			}
		})
	}
}

func TestResponseContractSurfaceProtoJSONRoundTrip(t *testing.T) {
	settings := &whagentpb.ResponseSettings{
		Schema: &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: schemaTypeObject, ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW,
			Fields: []*whagentpb.ResponseField{schemaLeaf(schemaTypeBoolean, "ok")},
		}},
		AttemptLimit: schemaI32(2),
	}
	schema := settings.Schema
	cases := []struct {
		name string
		msg  proto.Message
	}{
		{"progress", &whagentpb.ResponseProgress{Attempt: 2, AttemptLimit: 3}},
		{"failure", &whagentpb.ResponseFailure{Code: "response_validation_exhausted", AttemptsUsed: 3, AttemptLimit: 3, Path: "root", Reason: "malformed json"}},
		{"outcome_accepted", &whagentpb.ResponseOutcome{Outcome: &whagentpb.ResponseOutcome_AcceptedJson{AcceptedJson: `{"ok":true}`}}},
		{"outcome_failure", &whagentpb.ResponseOutcome{Outcome: &whagentpb.ResponseOutcome_Failure{Failure: &whagentpb.ResponseFailure{Code: "response_validation_exhausted", AttemptsUsed: 1, AttemptLimit: 1, Path: "root.ok", Reason: "expected boolean"}}}},
		{"session_settings", &whagentpb.Session{SessionId: "s1", ResponseSettings: settings}},
		{"agent_definition_settings", &whagentpb.AgentDefinition{AgentId: "a1", ResponseSettings: settings}},
		{"send_turn_override", &whagentpb.SendTurnRequest{SessionId: "s1", Input: "hi", ResponseOverride: &whagentpb.TurnResponseOverride{Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE, Schema: schema, AttemptLimit: schemaI32(1)}}},
		{"send_turn_outcome", &whagentpb.SendTurnResponse{Session: &whagentpb.Session{SessionId: "s1"}, Turn: 4, ResponseOutcome: &whagentpb.ResponseOutcome{Outcome: &whagentpb.ResponseOutcome_AcceptedJson{AcceptedJson: `{"ok":true}`}}}},
		{"transcript_progress_and_outcome", &whagentpb.TranscriptEvent{Seq: 7, Type: "response_progress", ResponseProgress: &whagentpb.ResponseProgress{Attempt: 1, AttemptLimit: 3}, ResponseOutcome: &whagentpb.ResponseOutcome{Outcome: &whagentpb.ResponseOutcome_Failure{Failure: &whagentpb.ResponseFailure{Code: "response_validation_exhausted", AttemptsUsed: 3, AttemptLimit: 3, Path: "root", Reason: "malformed json"}}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := protojson.Marshal(tc.msg)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			decoded := tc.msg.ProtoReflect().New().Interface()
			if err := protojson.Unmarshal(raw, decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if !proto.Equal(tc.msg, decoded) {
				t.Fatalf("round trip drifted: %s", raw)
			}
		})
	}
}
