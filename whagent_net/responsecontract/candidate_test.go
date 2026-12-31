package responsecontract

import (
	"strings"
	"testing"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

const (
	candTypeObject  = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT
	candTypeArray   = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY
	candTypeString  = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING
	candTypeInteger = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER
	candTypeNumber  = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER
	candTypeBoolean = whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN
	candAllowExtra  = whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW
	candRejectExtra = whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT
)

func candI32(v int32) *int32   { return &v }
func candStr(v string) *string { return &v }

func candSchema(root *whagentpb.ResponseField) *whagentpb.ResponseSchema {
	return &whagentpb.ResponseSchema{Root: root}
}

func candObject(fields ...*whagentpb.ResponseField) *whagentpb.ResponseField {
	return &whagentpb.ResponseField{Type: candTypeObject, Fields: fields}
}

func candElementary() *whagentpb.ResponseSchema {
	return candSchema(candObject(
		&whagentpb.ResponseField{Name: "text", Type: candTypeString, Required: true},
		&whagentpb.ResponseField{Name: "integer", Type: candTypeInteger, Required: true},
		&whagentpb.ResponseField{Name: "number", Type: candTypeNumber, Required: true},
		&whagentpb.ResponseField{Name: "flag", Type: candTypeBoolean, Required: true},
	))
}

func candAssertValid(t *testing.T, schema *whagentpb.ResponseSchema, raw string) string {
	t.Helper()
	got, v := ValidateCandidate(schema, raw)
	if v != nil {
		t.Fatalf("expected valid candidate %q, got violation %s: %s", raw, v.Path, v.Reason)
	}
	if got != raw {
		t.Fatalf("expected raw preserved, got %q want %q", got, raw)
	}
	return got
}

func candAssertViolation(t *testing.T, schema *whagentpb.ResponseSchema, raw, wantPath, wantReason string) *Violation {
	t.Helper()
	got, v := ValidateCandidate(schema, raw)
	if v == nil {
		t.Fatalf("expected violation for %q, got valid %q", raw, got)
	}
	if got != "" {
		t.Fatalf("expected empty return on violation, got %q", got)
	}
	if v.Path != wantPath || v.Reason != wantReason {
		t.Fatalf("violation for %q = %s: %s, want %s: %s", raw, v.Path, v.Reason, wantPath, wantReason)
	}
	return v
}

func candAssertRejected(t *testing.T, schema *whagentpb.ResponseSchema, raw string) *Violation {
	t.Helper()
	got, v := ValidateCandidate(schema, raw)
	if v == nil {
		t.Fatalf("expected rejection for %q, got valid %q", raw, got)
	}
	if got != "" {
		t.Fatalf("expected empty return on rejection, got %q", got)
	}
	return v
}

func TestCandidatePrimitiveTypesRoundTrip(t *testing.T) {
	schema := candElementary()
	raw := `{"text":"hello","integer":-42,"number":3.5,"flag":true}`
	candAssertValid(t, schema, raw)

	// Ordering, whitespace and escaped content are preserved verbatim.
	raw = `{ "flag" : false , "number" : 1e2 , "integer" : 0 , "text" : "\u00e9" }  `
	candAssertValid(t, schema, raw)
}

func TestCandidateRejectsEveryPrimitiveTypeMismatch(t *testing.T) {
	schema := candElementary()
	cases := []struct {
		name string
		raw  string
		path string
	}{
		{"string given array", `{"text":["x"],"integer":1,"number":1,"flag":true}`, "root.text"},
		{"string given number", `{"text":1,"integer":1,"number":1,"flag":true}`, "root.text"},
		{"string given bool", `{"text":true,"integer":1,"number":1,"flag":true}`, "root.text"},
		{"integer given string", `{"text":"a","integer":"1","number":1,"flag":true}`, "root.integer"},
		{"integer given bool", `{"text":"a","integer":true,"number":1,"flag":true}`, "root.integer"},
		{"integer given fraction", `{"text":"a","integer":1.5,"number":1,"flag":true}`, "root.integer"},
		{"number given string", `{"text":"a","integer":1,"number":"1","flag":true}`, "root.number"},
		{"boolean given number", `{"text":"a","integer":1,"number":1,"flag":1}`, "root.flag"},
		{"boolean given string", `{"text":"a","integer":1,"number":1,"flag":"true"}`, "root.flag"},
		{"object where scalar expected", `{"text":{},"integer":1,"number":1,"flag":true}`, "root.text"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := candAssertRejected(t, schema, tc.raw)
			if v.Path != tc.path {
				t.Fatalf("path = %q want %q", v.Path, tc.path)
			}
		})
	}
}

func TestCandidateRequiredOptionalAndNullability(t *testing.T) {
	schema := candSchema(candObject(
		&whagentpb.ResponseField{Name: "required", Type: candTypeString, Required: true},
		&whagentpb.ResponseField{Name: "optional", Type: candTypeString},
		&whagentpb.ResponseField{Name: "nullable", Type: candTypeString, Nullable: true},
		&whagentpb.ResponseField{Name: "requiredNullable", Type: candTypeString, Required: true, Nullable: true},
	))

	// Optional and nullable omitted is fine; explicit null requires nullability.
	candAssertValid(t, schema, `{"required":"x","requiredNullable":"y"}`)
	candAssertValid(t, schema, `{"required":"x","nullable":null,"requiredNullable":null}`)
	candAssertValid(t, schema, `{"required":"x","optional":"v","nullable":"v","requiredNullable":"v"}`)

	// Missing required field is reported at its path.
	candAssertViolation(t, schema, `{"optional":"v"}`, "root.required", "missing required field")
	candAssertViolation(t, schema, `{"required":"x"}`, "root.requiredNullable", "missing required field")

	// Explicit null on a non-nullable node fails.
	candAssertViolation(t, schema, `{"required":null,"requiredNullable":"y"}`, "root.required", "null not allowed")
	candAssertViolation(t, schema, `{"required":"x","optional":null,"requiredNullable":"y"}`, "root.optional", "null not allowed")
}

func TestCandidateNullableRoot(t *testing.T) {
	nullable := candSchema(&whagentpb.ResponseField{Type: candTypeString, Nullable: true})
	candAssertValid(t, nullable, `null`)
	candAssertValid(t, nullable, `"value"`)

	nonNullable := candSchema(&whagentpb.ResponseField{Type: candTypeString})
	candAssertViolation(t, nonNullable, `null`, "root", "null not allowed")
}

func TestCandidateNestedObjectsAndArrays(t *testing.T) {
	schema := candSchema(candObject(
		&whagentpb.ResponseField{
			Name:     "groups",
			Type:     candTypeArray,
			Required: true,
			MinItems: candI32(1),
			MaxItems: candI32(2),
			Items: &whagentpb.ResponseField{
				Type: candTypeObject,
				Fields: []*whagentpb.ResponseField{
					{Name: "name", Type: candTypeString, Required: true, MinLength: candI32(1)},
					{
						Name: "values",
						Type: candTypeArray,
						Items: &whagentpb.ResponseField{
							Type: candTypeInteger,
						},
					},
					{Name: "note", Type: candTypeString, Nullable: true},
				},
			},
		},
	))

	candAssertValid(t, schema, `{"groups":[{"name":"a","values":[1,2,3],"note":null}]}`)
	candAssertValid(t, schema, `{"groups":[{"name":"a","values":[]},{"name":"b"}]}`)

	candAssertViolation(t, schema, `{"groups":[{"name":"a","values":[1,"x"]}]}`, "root.groups[0].values[1]", "expected integer")
	candAssertViolation(t, schema, `{"groups":[{"values":[1]}]}`, "root.groups[0].name", "missing required field")
	candAssertViolation(t, schema, `{"groups":[{"name":""}]}`, "root.groups[0].name", "string too short")
	candAssertViolation(t, schema, `{"groups":[{"name":"a","values":[null]}]}`, "root.groups[0].values[0]", "null not allowed")
	candAssertViolation(t, schema, `{"groups":[]}`, "root.groups", "too few items")
	candAssertViolation(t, schema, `{"groups":[{"name":"a"},{"name":"b"},{"name":"c"}]}`, "root.groups", "too many items")
	candAssertViolation(t, schema, `{"groups":{}}`, "root.groups", "expected array")
	candAssertViolation(t, schema, `{"groups":[[]]}`, "root.groups[0]", "expected object")
}

func TestCandidateStringEnumAndLength(t *testing.T) {
	schema := candSchema(candObject(
		&whagentpb.ResponseField{Name: "mode", Type: candTypeString, Required: true, EnumValues: []string{"on", "off", "é日"}},
	))
	candAssertValid(t, schema, `{"mode":"on"}`)
	candAssertValid(t, schema, `{"mode":"é日"}`)
	// Escaped spelling of the same logical value matches the enum.
	candAssertValid(t, schema, `{"mode":"\u00e9\u65e5"}`)
	candAssertViolation(t, schema, `{"mode":"ON"}`, "root.mode", "value not in enum")
	candAssertViolation(t, schema, `{"mode":""}`, "root.mode", "value not in enum")

	lengthSchema := candSchema(candObject(
		&whagentpb.ResponseField{
			Name:      "label",
			Type:      candTypeString,
			Required:  true,
			MinLength: candI32(1),
			MaxLength: candI32(3),
		},
	))
	// Character count, not byte count: three multi-byte runes fit.
	candAssertValid(t, lengthSchema, `{"label":"a"}`)
	candAssertValid(t, lengthSchema, `{"label":"aé日"}`)
	candAssertValid(t, lengthSchema, `{"label":"😀😀😀"}`)
	candAssertViolation(t, lengthSchema, `{"label":""}`, "root.label", "string too short")
	candAssertViolation(t, lengthSchema, `{"label":"abcd"}`, "root.label", "string too long")
	candAssertViolation(t, lengthSchema, `{"label":"😀😀😀😀"}`, "root.label", "string too long")
}

func TestCandidateNumericPrecisionAndBoundaries(t *testing.T) {
	schema := candSchema(candObject(
		&whagentpb.ResponseField{
			Name:     "big",
			Type:     candTypeInteger,
			Required: true,
			MinValue: candStr("-9007199254740993"),
			MaxValue: candStr("9007199254740993"),
		},
		&whagentpb.ResponseField{
			Name:     "precise",
			Type:     candTypeNumber,
			Required: true,
			MinValue: candStr("-1.000000000000000000000000001"),
			MaxValue: candStr("1e3"),
		},
	))

	// Exact integers beyond float64 precision stay exact on both sides.
	candAssertValid(t, schema, `{"big":9007199254740993,"precise":1000}`)
	candAssertValid(t, schema, `{"big":-9007199254740993,"precise":1e3}`)
	candAssertViolation(t, schema, `{"big":9007199254740994,"precise":0}`, "root.big", "number above maximum")
	candAssertViolation(t, schema, `{"big":-9007199254740994,"precise":0}`, "root.big", "number below minimum")

	// Exact decimal comparison at both boundaries with immediate neighbors.
	candAssertValid(t, schema, `{"big":0,"precise":-1.000000000000000000000000001}`)
	candAssertValid(t, schema, `{"big":0,"precise":999.9999999999999999999999999}`)
	candAssertViolation(t, schema, `{"big":0,"precise":-1.000000000000000000000000002}`, "root.precise", "number below minimum")
	candAssertViolation(t, schema, `{"big":0,"precise":1000.000000000000000000000001}`, "root.precise", "number above maximum")

	// Inclusive bounds with a zero width pair.
	edge := candSchema(candObject(
		&whagentpb.ResponseField{Name: "n", Type: candTypeInteger, Required: true, MinValue: candStr("0"), MaxValue: candStr("2")},
	))
	candAssertValid(t, edge, `{"n":0}`)
	candAssertValid(t, edge, `{"n":1}`)
	candAssertValid(t, edge, `{"n":2}`)
	candAssertViolation(t, edge, `{"n":-1}`, "root.n", "number below minimum")
	candAssertViolation(t, edge, `{"n":3}`, "root.n", "number above maximum")

	only := candSchema(candObject(
		&whagentpb.ResponseField{Name: "n", Type: candTypeNumber, Required: true, MinValue: candStr("0")},
	))
	candAssertValid(t, only, `{"n":0}`)
	candAssertValid(t, only, `{"n":0.0001}`)
	candAssertViolation(t, only, `{"n":-0.0001}`, "root.n", "number below minimum")
}

func TestCandidateArrayItemBoundaries(t *testing.T) {
	schema := candSchema(candObject(
		&whagentpb.ResponseField{
			Name:     "items",
			Type:     candTypeArray,
			Required: true,
			MinItems: candI32(1),
			MaxItems: candI32(2),
			Items:    &whagentpb.ResponseField{Type: candTypeBoolean},
		},
	))
	candAssertValid(t, schema, `{"items":[true]}`)
	candAssertValid(t, schema, `{"items":[true,false]}`)
	candAssertViolation(t, schema, `{"items":[]}`, "root.items", "too few items")
	candAssertViolation(t, schema, `{"items":[true,false,true]}`, "root.items", "too many items")
	candAssertViolation(t, schema, `{"items":[true,"false"]}`, "root.items[1]", "expected boolean")
}

func TestCandidateExtraFieldPolicies(t *testing.T) {
	reject := candSchema(&whagentpb.ResponseField{
		Type:             candTypeObject,
		ExtraFieldPolicy: candRejectExtra,
		Fields:           []*whagentpb.ResponseField{{Name: "name", Type: candTypeString, Required: true}},
	})
	candAssertValid(t, reject, `{"name":"x"}`)
	candAssertViolation(t, reject, `{"name":"x","extra":1}`, "root", "undeclared field")

	allow := candSchema(&whagentpb.ResponseField{
		Type:             candTypeObject,
		ExtraFieldPolicy: candAllowExtra,
		Fields:           []*whagentpb.ResponseField{{Name: "name", Type: candTypeString, Required: true}},
	})
	candAssertValid(t, allow, `{"name":"x"}`)
	candAssertValid(t, allow, `{"name":"x","extra":1,"nested":{"a":[1,2,{"b":null}]}}`)
	candAssertViolation(t, allow, `{"name":"x","extra":1,"extra":2}`, "root", "duplicate field")
	candAssertViolation(t, allow, `{"name":"x","extra":{"a":1,"a":2}}`, "root", "duplicate field")
	candAssertViolation(t, allow, `{"name":"x","extra":}`, "root", "malformed JSON")
	candAssertViolation(t, allow, `{"extra":1}`, "root.name", "missing required field")

	// Undeclared fields are still parsed strictly even when allowed.
	candAssertRejected(t, allow, `{"name":"x","extra":NaN}`)
}

func TestCandidateRejectsDuplicateKeysAtEveryLevel(t *testing.T) {
	schema := candSchema(candObject(
		&whagentpb.ResponseField{
			Name:     "inner",
			Type:     candTypeObject,
			Required: true,
			Fields: []*whagentpb.ResponseField{
				{Name: "value", Type: candTypeString, Required: true},
			},
		},
	))
	candAssertValid(t, schema, `{"inner":{"value":"a"}}`)
	candAssertViolation(t, schema, `{"inner":{"value":"a","value":"b"}}`, "root.inner.value", "duplicate field")
	candAssertViolation(t, schema, `{"inner":{"value":"a"},"inner":{"value":"b"}}`, "root.inner", "duplicate field")

	// Escaped spellings collapse to the same key and are caught as duplicates.
	candAssertViolation(t, schema, `{"inner":{"value":"a"},"\u0069nner":{"value":"b"}}`, "root.inner", "duplicate field")
	candAssertViolation(t, schema, `{"inner":{"value":"a","\u0076alue":"b"}}`, "root.inner.value", "duplicate field")

	// Duplicate keys nested inside an allowed extra value are caught too.
	allow := candSchema(&whagentpb.ResponseField{
		Type:             candTypeObject,
		ExtraFieldPolicy: candAllowExtra,
		Fields:           []*whagentpb.ResponseField{{Name: "name", Type: candTypeString}},
	})
	candAssertViolation(t, allow, `{"name":"x","deep":{"list":[{"k":1,"\u006b":2}]}}`, "root", "duplicate field")
}

func TestCandidateRejectsMalformedRootAndTrailingContent(t *testing.T) {
	schema := candSchema(candObject(
		&whagentpb.ResponseField{Name: "name", Type: candTypeString},
	))

	malformed := []string{
		``,
		`   `,
		`{`,
		`[`,
		`}`,
		`tru`,
		`{"name":}`,
		`{"name":"x",}`,
		`{name:"x"}`,
		`{'name':'x'}`,
		`{"name":`,
		`[]`,
		`"a string"`,
		`123`,
		`true`,
	}
	for _, raw := range malformed {
		t.Run("malformed "+raw, func(t *testing.T) {
			v := candAssertRejected(t, schema, raw)
			if v.Path != "root" {
				t.Fatalf("path = %q want root", v.Path)
			}
		})
	}

	trailing := []string{
		`{"name":"x"} {"name":"y"}`,
		`{"name":"x"} 1`,
		`{"name":"x"} ,`,
		`{"name":"x"}}}}`,
	}
	for _, raw := range trailing {
		t.Run("trailing "+raw, func(t *testing.T) {
			v := candAssertRejected(t, schema, raw)
			if v.Path != "root" {
				t.Fatalf("path = %q want root", v.Path)
			}
		})
	}
	candAssertViolation(t, schema, `{"name":"x"} {"name":"y"}`, "root", "trailing content")
	candAssertViolation(t, schema, `{"name":"x"} 1`, "root", "trailing content")

	prose := []string{
		`Here is the answer: {"name":"x"}`,
		"```json\n{\"name\":\"x\"}\n```",
		`{"name":"x"}` + "\nthanks",
		`Sure! ` + `"value"`,
	}
	for _, raw := range prose {
		t.Run("prose "+raw, func(t *testing.T) {
			if v := candAssertRejected(t, schema, raw); v.Path != "root" {
				t.Fatalf("path = %q want root", v.Path)
			}
		})
	}
}

func TestCandidateRejectsNonJSONNumbers(t *testing.T) {
	schema := candSchema(candObject(
		&whagentpb.ResponseField{Name: "n", Type: candTypeNumber},
	))
	bad := []string{
		`{"n":NaN}`,
		`{"n":Infinity}`,
		`{"n":-Infinity}`,
		`{"n":+1}`,
		`{"n":01}`,
		`{"n":.5}`,
		`{"n":1.}`,
		`{"n":0x10}`,
		`{"n":1e}`,
		`{"n":1_000}`,
		`{"n":"1"}`,
		`{"n":null}`,
	}
	for _, raw := range bad {
		t.Run(raw, func(t *testing.T) {
			candAssertRejected(t, schema, raw)
		})
	}

	// Every legal JSON number spelling is accepted unchanged.
	for _, raw := range []string{
		`{"n":0}`,
		`{"n":-0}`,
		`{"n":1e2}`,
		`{"n":-1.5e-2}`,
		`{"n":0.0}`,
	} {
		t.Run("legal "+raw, func(t *testing.T) {
			candAssertValid(t, schema, raw)
		})
	}
}

func TestCandidateNeverCoercesAcrossTypes(t *testing.T) {
	schema := candElementary()
	// Each value is numerically or textually suggestive of the target type.
	cases := []string{
		`{"text":1,"integer":"1","number":"1","flag":true}`,
		`{"text":true,"integer":1,"number":1,"flag":"true"}`,
		`{"text":"1","integer":1,"number":1,"flag":0}`,
	}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			candAssertRejected(t, schema, raw)
		})
	}
}

func TestCandidateNilSchemaRejected(t *testing.T) {
	if _, v := ValidateCandidate(nil, `{}`); v == nil {
		t.Fatal("expected violation for nil schema")
	}
	if _, v := ValidateCandidate(&whagentpb.ResponseSchema{}, `{}`); v == nil {
		t.Fatal("expected violation for missing root")
	}
}

func TestCandidateViolationsRedactCandidateContent(t *testing.T) {
	schema := candSchema(&whagentpb.ResponseField{
		Type:             candTypeObject,
		ExtraFieldPolicy: candRejectExtra,
		Fields: []*whagentpb.ResponseField{
			{Name: "name", Type: candTypeString, Required: true, MinLength: candI32(4), MaxLength: candI32(8)},
			{Name: "code", Type: candTypeInteger, Required: true, MinValue: candStr("100"), MaxValue: candStr("200")},
			{Name: "mode", Type: candTypeString, EnumValues: []string{"alpha", "beta"}},
		},
	})

	canaries := []string{
		`{"name":"SecretName","code":150}`,
		`{"name":"abz","code":150}`,
		`{"name":"VeryLongSecret","code":150}`,
		`{"name":"okname","code":150,"secretExtraKey":"secretValue"}`,
		`{"name":"okname","code":99}`,
		`{"name":"okname","code":250}`,
		`{"name":"okname","code":150,"mode":"SECRETMODE"}`,
		`{"name":"okname","code":"SECRETNUM"}`,
		`{"name":"okname","code":150,"junk":{"SECRETKEY":1,"SECRETKEY":2}}`,
	}
	forbidden := []string{
		"SecretName", "VeryLongSecret", "secretExtraKey", "secretValue",
		"SECRETMODE", "SECRETNUM", "SECRETKEY", "99", "250", "150", "abz",
	}

	for _, raw := range canaries {
		t.Run(raw, func(t *testing.T) {
			v := candAssertRejected(t, schema, raw)
			msg := v.Path + ": " + v.Reason + " | " + v.Error()
			for _, leaked := range forbidden {
				// Paths may legitimately name declared schema fields (e.g. code).
				if strings.Contains(v.Reason, leaked) {
					t.Fatalf("reason leaked candidate content %q: %q", leaked, v.Reason)
				}
				if leaked == "99" || leaked == "250" || leaked == "150" {
					if strings.Contains(v.Path, leaked) {
						t.Fatalf("path leaked numeric value %q: %q", leaked, v.Path)
					}
					continue
				}
				if strings.Contains(msg, leaked) {
					t.Fatalf("violation leaked candidate content %q: %q", leaked, msg)
				}
			}
			if !strings.HasPrefix(v.Path, "root") {
				t.Fatalf("path %q must start at root", v.Path)
			}
		})
	}
}
