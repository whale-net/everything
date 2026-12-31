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
