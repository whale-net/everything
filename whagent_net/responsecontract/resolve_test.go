package responsecontract

import (
	"fmt"
	"testing"

	"google.golang.org/protobuf/proto"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

func resolveBoolSchema(nullable bool) *whagentpb.ResponseSchema {
	return &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: schemaTypeBoolean, Nullable: nullable,
	}}
}

func resolveStringSchema() *whagentpb.ResponseSchema {
	return &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{Type: schemaTypeString}}
}

func resolveI32(v int32) *int32 { return &v }

func mustResolve(t *testing.T, pinned *whagentpb.ResponseSettings, override *whagentpb.TurnResponseOverride) *Resolved {
	t.Helper()
	resolved, err := Resolve(pinned, override)
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if resolved == nil {
		t.Fatalf("Resolve returned nil without error")
	}
	if resolved.AttemptLimit < MinAttemptLimit || resolved.AttemptLimit > MaxAttemptLimit {
		t.Fatalf("resolved attempt limit out of range: %d", resolved.AttemptLimit)
	}
	return resolved
}

func TestResolvePrecedenceMatrix(t *testing.T) {
	pinnedSchema := resolveBoolSchema(true)
	replacementSchema := resolveStringSchema()
	limits := []struct {
		name string
		val  *int32
		want int32
	}{
		{"omitted", nil, DefaultAttemptLimit},
		{"one", resolveI32(1), 1},
		{"ten", resolveI32(10), 10},
	}
	pinnedSettings := []struct {
		name string
		val  *whagentpb.ResponseSettings
	}{
		{"no_pinned", nil},
		{"pinned_schema_only", &whagentpb.ResponseSettings{Schema: pinnedSchema}},
		{"pinned_schema_limit", &whagentpb.ResponseSettings{Schema: pinnedSchema, AttemptLimit: resolveI32(4)}},
		{"pinned_limit_only", &whagentpb.ResponseSettings{AttemptLimit: resolveI32(6)}},
	}

	for _, ps := range pinnedSettings {
		for _, ovLimit := range limits {
			for _, mode := range []whagentpb.TurnResponseMode{
				whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_UNSPECIFIED,
				whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT,
				whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
				whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE,
			} {
				name := ps.name + "_" + mode.String() + "_limit_" + ovLimit.name
				t.Run(name, func(t *testing.T) {
					override := &whagentpb.TurnResponseOverride{
						Mode:         mode,
						AttemptLimit: ovLimit.val,
					}
					if mode == whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE {
						override.Schema = replacementSchema
					}
					resolved := mustResolve(t, ps.val, override)

					// Schema precedence: inherit keeps pinned, replace swaps all,
					// disable clears.
					var wantSchema *whagentpb.ResponseSchema
					switch mode {
					case whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_UNSPECIFIED,
						whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT:
						if ps.val != nil {
							wantSchema = ps.val.Schema
						}
					case whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE:
						wantSchema = replacementSchema
					case whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE:
						wantSchema = nil
					}
					if resolved.Schema != wantSchema {
						t.Fatalf("schema mismatch: got %v want %v", resolved.Schema, wantSchema)
					}

					// Limit precedence: override, then pinned, then default.
					wantLimit := int32(DefaultAttemptLimit)
					if ps.val != nil && ps.val.AttemptLimit != nil {
						wantLimit = *ps.val.AttemptLimit
					}
					if ovLimit.val != nil {
						wantLimit = *ovLimit.val
					}
					if resolved.AttemptLimit != wantLimit {
						t.Fatalf("limit = %d, want %d", resolved.AttemptLimit, wantLimit)
					}
				})
			}
		}
	}
}

func TestResolveOverrideDoesNotChangeLaterTurns(t *testing.T) {
	pinned := &whagentpb.ResponseSettings{
		Schema:       resolveBoolSchema(true),
		AttemptLimit: resolveI32(4),
	}
	pinnedCopy := proto.Clone(pinned).(*whagentpb.ResponseSettings)
	override := &whagentpb.TurnResponseOverride{
		Mode:         whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
		Schema:       resolveStringSchema(),
		AttemptLimit: resolveI32(9),
	}
	overrideCopy := proto.Clone(override).(*whagentpb.TurnResponseOverride)

	first := mustResolve(t, pinned, override)
	if first.Schema != override.Schema || first.AttemptLimit != 9 {
		t.Fatalf("override not applied: %+v", first)
	}
	if !proto.Equal(pinned, pinnedCopy) || !proto.Equal(override, overrideCopy) {
		t.Fatalf("Resolve mutated its inputs")
	}
	second := mustResolve(t, pinned, nil)
	if second.Schema != pinned.Schema || second.AttemptLimit != 4 {
		t.Fatalf("override leaked into next turn: %+v", second)
	}
	disabled := mustResolve(t, pinned, &whagentpb.TurnResponseOverride{
		Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE,
	})
	third := mustResolve(t, pinned, nil)
	if third.Schema != pinned.Schema || third.AttemptLimit != 4 {
		t.Fatalf("disable leaked into next turn: %+v", third)
	}
	if disabled.Schema != nil || disabled.AttemptLimit != 4 {
		t.Fatalf("disable should clear schema only: %+v", disabled)
	}
}

func TestResolveRejectsInvalidOverridesAndPinned(t *testing.T) {
	pinned := &whagentpb.ResponseSettings{
		Schema:       resolveBoolSchema(false),
		AttemptLimit: resolveI32(3),
	}
	cases := []struct {
		name     string
		pinned   *whagentpb.ResponseSettings
		override *whagentpb.TurnResponseOverride
		wantPath string
	}{
		{
			"replace_missing_schema",
			pinned,
			&whagentpb.TurnResponseOverride{Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE},
			"responseOverride.schema",
		},
		{
			"replace_invalid_schema",
			pinned,
			&whagentpb.TurnResponseOverride{
				Mode:   whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE,
				Schema: &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{Type: schemaTypeArray}},
			},
			"root.items",
		},
		{
			"inherit_with_schema",
			pinned,
			&whagentpb.TurnResponseOverride{
				Mode:   whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT,
				Schema: resolveStringSchema(),
			},
			"responseOverride.schema",
		},
		{
			"unspecified_with_schema",
			pinned,
			&whagentpb.TurnResponseOverride{
				Mode:   whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_UNSPECIFIED,
				Schema: resolveStringSchema(),
			},
			"responseOverride.schema",
		},
		{
			"disable_with_schema",
			pinned,
			&whagentpb.TurnResponseOverride{
				Mode:   whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE,
				Schema: resolveStringSchema(),
			},
			"responseOverride.schema",
		},
		{
			"unknown_mode",
			pinned,
			&whagentpb.TurnResponseOverride{Mode: whagentpb.TurnResponseMode(99)},
			"responseOverride.mode",
		},
		{
			"limit_zero",
			pinned,
			&whagentpb.TurnResponseOverride{
				Mode:         whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT,
				AttemptLimit: resolveI32(0),
			},
			"responseOverride.attemptLimit",
		},
		{
			"limit_negative",
			nil,
			&whagentpb.TurnResponseOverride{AttemptLimit: resolveI32(-2)},
			"responseOverride.attemptLimit",
		},
		{
			"limit_eleven",
			nil,
			&whagentpb.TurnResponseOverride{AttemptLimit: resolveI32(11)},
			"responseOverride.attemptLimit",
		},
		{
			"pinned_limit_zero",
			&whagentpb.ResponseSettings{AttemptLimit: resolveI32(0)},
			nil,
			"attemptLimit",
		},
		{
			"pinned_limit_eleven",
			&whagentpb.ResponseSettings{AttemptLimit: resolveI32(11)},
			nil,
			"attemptLimit",
		},
		{
			"pinned_invalid_schema_even_when_disabled",
			&whagentpb.ResponseSettings{
				Schema: &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{Type: schemaTypeArray}},
			},
			&whagentpb.TurnResponseOverride{Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE},
			"root.items",
		},
		{
			"pinned_invalid_schema_even_when_replaced",
			&whagentpb.ResponseSettings{
				Schema: &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{Type: schemaTypeArray}},
			},
			&whagentpb.TurnResponseOverride{Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE, Schema: resolveStringSchema()},
			"root.items",
		},
		{
			"pinned_invalid_limit_even_when_overridden",
			&whagentpb.ResponseSettings{AttemptLimit: resolveI32(0)},
			&whagentpb.TurnResponseOverride{Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT, AttemptLimit: resolveI32(2)},
			"attemptLimit",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolved, err := Resolve(tc.pinned, tc.override)
			if err == nil {
				t.Fatalf("expected rejection, got %+v", resolved)
			}
			v, ok := err.(*Violation)
			if !ok {
				t.Fatalf("expected *Violation, got %T: %v", err, err)
			}
			if v.Path != tc.wantPath {
				t.Fatalf("path = %q, want %q (reason=%q)", v.Path, tc.wantPath, v.Reason)
			}
			if resolved != nil {
				t.Fatalf("expected nil result on error, got %+v", resolved)
			}
		})
	}
}

func TestResolveNoEffectiveSchemaPreservesOrdinaryBehavior(t *testing.T) {
	cases := []struct {
		name     string
		pinned   *whagentpb.ResponseSettings
		override *whagentpb.TurnResponseOverride
	}{
		{"no_pinned_no_override", nil, nil},
		{"empty_pinned", &whagentpb.ResponseSettings{}, nil},
		{"pinned_limit_only", &whagentpb.ResponseSettings{AttemptLimit: resolveI32(7)}, nil},
		{"override_inherit_from_nothing", nil, &whagentpb.TurnResponseOverride{
			Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT,
		}},
		{"override_disable_schema", &whagentpb.ResponseSettings{
			Schema: resolveBoolSchema(true), AttemptLimit: resolveI32(5),
		}, &whagentpb.TurnResponseOverride{Mode: whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolved := mustResolve(t, tc.pinned, tc.override)
			if resolved.Schema != nil {
				t.Fatalf("expected disabled enforcement (nil schema), got %v", resolved.Schema)
			}
			if tc.name == "override_disable_schema" && resolved.AttemptLimit != 5 {
				t.Fatalf("disable should keep pinned attempt limit, got %d", resolved.AttemptLimit)
			}
		})
	}
}

func TestResolveOverrideAttemptLimitBoundaries(t *testing.T) {
	pinned := &whagentpb.ResponseSettings{
		Schema:       resolveBoolSchema(false),
		AttemptLimit: resolveI32(6),
	}
	for _, limit := range []int32{0, 1, 2, 9, 10, 11} {
		t.Run(fmt.Sprintf("limit_%d", limit), func(t *testing.T) {
			resolved, err := Resolve(pinned, &whagentpb.TurnResponseOverride{
				Mode:         whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT,
				AttemptLimit: resolveI32(limit),
			})
			valid := limit >= 1 && limit <= 10
			if !valid {
				v, ok := err.(*Violation)
				if !ok || v.Path != "responseOverride.attemptLimit" {
					t.Fatalf("limit %d: expected override attemptLimit violation, got %v", limit, err)
				}
				if resolved != nil {
					t.Fatalf("limit %d: expected nil result on rejection", limit)
				}
				return
			}
			if err != nil {
				t.Fatalf("limit %d rejected: %v", limit, err)
			}
			if resolved.AttemptLimit != limit {
				t.Fatalf("limit %d resolved to %d", limit, resolved.AttemptLimit)
			}
			if resolved.Schema != pinned.Schema {
				t.Fatalf("inherit mode lost pinned schema")
			}
		})
	}
}

func TestResolveModeSchemaPresenceMatrix(t *testing.T) {
	pinned := &whagentpb.ResponseSettings{
		Schema:       resolveBoolSchema(true),
		AttemptLimit: resolveI32(6),
	}
	modes := []struct {
		name          string
		mode          whagentpb.TurnResponseMode
		requireSchema bool
	}{
		{"unspecified", whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_UNSPECIFIED, false},
		{"inherit", whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT, false},
		{"replace", whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE, true},
		{"disable", whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE, false},
	}
	for _, m := range modes {
		for _, hasSchema := range []bool{false, true} {
			name := m.name
			if hasSchema {
				name += "_with_schema"
			} else {
				name += "_without_schema"
			}
			t.Run(name, func(t *testing.T) {
				override := &whagentpb.TurnResponseOverride{Mode: m.mode}
				if hasSchema {
					override.Schema = resolveStringSchema()
				}
				resolved, err := Resolve(pinned, override)
				if hasSchema != m.requireSchema {
					v, ok := err.(*Violation)
					if !ok || v.Path != "responseOverride.schema" {
						t.Fatalf("expected schema rejection, got %v", err)
					}
					return
				}
				if err != nil {
					t.Fatalf("unexpected rejection: %v", err)
				}
				if m.mode == whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE && resolved.Schema != override.Schema {
					t.Fatalf("replace did not use replacement schema")
				}
				if m.mode == whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE && resolved.Schema != nil {
					t.Fatalf("disable left a schema")
				}
				if (m.mode == whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_UNSPECIFIED ||
					m.mode == whagentpb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT) && resolved.Schema != pinned.Schema {
					t.Fatalf("inherit did not preserve pinned schema")
				}
			})
		}
	}
}
