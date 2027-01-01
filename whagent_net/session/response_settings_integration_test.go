//go:build integration

package session_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/whagent_net/migrate/schema"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
	"github.com/whale-net/everything/whagent_net/session"
)

func rsInt32(v int32) *int32 { return &v }

func rsStringSchema() *whagentpb.ResponseSchema {
	return &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type:       whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
		EnumValues: []string{"ok", "retry"},
	}}
}

func rsBooleanSchema() *whagentpb.ResponseSchema {
	return &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type:     whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN,
		Nullable: true,
	}}
}

func rsObjectSchema() *whagentpb.ResponseSchema {
	return &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type:             whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
		Required:         true,
		ExtraFieldPolicy: whagentpb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT,
		Fields:           []*whagentpb.ResponseField{{Name: "answer", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Required: true}},
	}}
}

func rsDuplicateFieldSchema() *whagentpb.ResponseSchema {
	return &whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
		Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
		Fields: []*whagentpb.ResponseField{
			{Name: "dup", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
			{Name: "dup", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
		},
	}}
}

func rsSettings(schema *whagentpb.ResponseSchema, limit *int32) *whagentpb.ResponseSettings {
	return &whagentpb.ResponseSettings{Schema: schema, AttemptLimit: limit}
}

// rsNestedSchema builds a single-child chain whose leaf sits at `depth`,
// counting the root field as depth 1.
func rsNestedSchema(depth int) *whagentpb.ResponseSchema {
	field := &whagentpb.ResponseField{Name: "leaf", Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING}
	for i := depth - 1; i > 0; i-- {
		field = &whagentpb.ResponseField{
			Name:   "next",
			Type:   whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Fields: []*whagentpb.ResponseField{field},
		}
	}
	field.Name = ""
	return &whagentpb.ResponseSchema{Root: field}
}

// rsWideObjectSchema builds one object with `children` scalar fields, so the
// total node count is children + 1 for the root.
func rsWideObjectSchema(children int) *whagentpb.ResponseSchema {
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

// TestMigration030_ResponseSettings_UpDownUp proves migration 030 adds the
// nullable response_settings column, preserves absence for legacy rows,
// applies its attempt-limit constraint, rolls back cleanly and re-applies.
func TestMigration030_ResponseSettings_UpDownUp(t *testing.T) {
	ctx := context.Background()
	const responseSettingsMigration = 30

	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	require.GreaterOrEqual(t, latest, uint(responseSettingsMigration))

	require.NoError(t, runner.Migrate(responseSettingsMigration-1))
	_, err = sqlDB.ExecContext(ctx, `
		INSERT INTO agent_definition (agent_id, model, tool_set, max_turns, max_cost_usd)
		VALUES ('legacy-response-settings', 'm', '[]', 10, 1.0)
	`)
	require.NoError(t, err)

	require.NoError(t, runner.Migrate(responseSettingsMigration))

	columnExists := func() bool {
		var exists bool
		require.NoError(t, sqlDB.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = 'public' AND table_name = 'agent_definition'
				  AND column_name = 'response_settings'
			)
		`).Scan(&exists))
		return exists
	}
	require.True(t, columnExists())

	var raw sql.NullString
	require.NoError(t, sqlDB.QueryRowContext(ctx, `
		SELECT response_settings FROM agent_definition WHERE agent_id = 'legacy-response-settings'
	`).Scan(&raw))
	assert.False(t, raw.Valid, "legacy row must keep response_settings NULL")

	// Later migrations add columns the store's queries require; migrate to
	// latest before exercising the store so this test stays anchored on 030.
	require.NoError(t, runner.Migrate(latest))

	store := session.New(db.Pool, nil)
	legacy, err := store.AgentDefinitions().GetCurrent(ctx, "legacy-response-settings")
	require.NoError(t, err)
	require.NotNil(t, legacy)
	assert.Nil(t, legacy.ResponseSettings, "legacy row must read as absent settings")

	def := newTestAgentDefinition("migrated-response-settings")
	def.ResponseSettings = rsSettings(rsObjectSchema(), rsInt32(4))
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
	got, err := store.AgentDefinitions().GetCurrent(ctx, "migrated-response-settings")
	require.NoError(t, err)
	require.NotNil(t, got.ResponseSettings)
	assert.True(t, proto.Equal(def.ResponseSettings, got.ResponseSettings))

	_, err = sqlDB.ExecContext(ctx, `
		UPDATE agent_definition SET response_settings = '{"attemptLimit": 11}'
		WHERE agent_id = 'migrated-response-settings'
	`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "23514")

	require.NoError(t, runner.Migrate(responseSettingsMigration-1))
	assert.False(t, columnExists())

	require.NoError(t, runner.Migrate(responseSettingsMigration))
	assert.True(t, columnExists())
}

// TestResponseSettingsStore_IndependentClearReplaceAndPinnedRevisions covers
// round-trip storage, independent schema/limit replacement and clearing,
// immutable previous revisions, and pinned reads by revision id.
func TestResponseSettingsStore_IndependentClearReplaceAndPinnedRevisions(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)

	schema1 := rsStringSchema()
	limit4 := rsInt32(4)
	v1 := newTestAgentDefinition("rs-independent")
	v1.ResponseSettings = rsSettings(schema1, limit4)
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, v1))

	got, err := store.AgentDefinitions().GetCurrent(ctx, "rs-independent")
	require.NoError(t, err)
	require.NotNil(t, got.ResponseSettings)
	assert.True(t, proto.Equal(v1.ResponseSettings, got.ResponseSettings))

	byID, err := store.AgentDefinitions().GetByID(ctx, v1.ID)
	require.NoError(t, err)
	require.NotNil(t, byID.ResponseSettings)
	assert.True(t, proto.Equal(v1.ResponseSettings, byID.ResponseSettings))

	pinned, err := session.ResponseSettingsForRevision(ctx, store.AgentDefinitions(), v1.ID)
	require.NoError(t, err)
	require.NotNil(t, pinned)
	assert.True(t, proto.Equal(v1.ResponseSettings, pinned))
	viaStore, err := store.ResponseSettingsForRevision(ctx, v1.ID)
	require.NoError(t, err)
	assert.True(t, proto.Equal(v1.ResponseSettings, viaStore))

	unknown, err := session.ResponseSettingsForRevision(ctx, store.AgentDefinitions(), uuid.New())
	require.NoError(t, err)
	assert.Nil(t, unknown)

	// Replace schema only: attempt limit clears independently.
	v2 := newTestAgentDefinition("rs-independent")
	v2.ResponseSettings = rsSettings(rsBooleanSchema(), nil)
	superseded, err := store.AgentDefinitions().Supersede(ctx, "rs-independent", v2)
	require.NoError(t, err)
	v2 = superseded
	require.NotNil(t, superseded.ResponseSettings)
	assert.Nil(t, superseded.ResponseSettings.AttemptLimit, "schema-only replacement must clear the limit")
	assert.True(t, proto.Equal(v2.ResponseSettings, superseded.ResponseSettings))

	oldV1, err := session.ResponseSettingsForRevision(ctx, store.AgentDefinitions(), v1.ID)
	require.NoError(t, err)
	require.NotNil(t, oldV1)
	assert.True(t, proto.Equal(rsSettings(schema1, limit4), oldV1), "superseded revision settings must stay immutable")

	// Replace limit only: schema clears independently.
	v3 := newTestAgentDefinition("rs-independent")
	v3.ResponseSettings = rsSettings(nil, rsInt32(9))
	superseded, err = store.AgentDefinitions().Supersede(ctx, "rs-independent", v3)
	require.NoError(t, err)
	v3 = superseded
	require.NotNil(t, superseded.ResponseSettings)
	assert.Nil(t, superseded.ResponseSettings.Schema, "limit-only replacement must clear the schema")
	require.NotNil(t, superseded.ResponseSettings.AttemptLimit)
	assert.Equal(t, int32(9), *superseded.ResponseSettings.AttemptLimit)

	oldV2, err := session.ResponseSettingsForRevision(ctx, store.AgentDefinitions(), v2.ID)
	require.NoError(t, err)
	require.NotNil(t, oldV2)
	assert.True(t, proto.Equal(v2.ResponseSettings, oldV2))

	// Clear both settings on a new revision.
	v4 := newTestAgentDefinition("rs-independent")
	v4.ResponseSettings = nil
	superseded, err = store.AgentDefinitions().Supersede(ctx, "rs-independent", v4)
	require.NoError(t, err)
	assert.Nil(t, superseded.ResponseSettings)
	current, err := store.AgentDefinitions().GetCurrent(ctx, "rs-independent")
	require.NoError(t, err)
	assert.Nil(t, current.ResponseSettings)

	oldV3, err := session.ResponseSettingsForRevision(ctx, store.AgentDefinitions(), v3.ID)
	require.NoError(t, err)
	require.NotNil(t, oldV3)
	assert.Equal(t, int32(9), *oldV3.AttemptLimit)
}

// TestResponseSettingsStore_OldAndNewSessionsAcrossEdits proves sessions see
// the settings of the revision they are pinned to while new sessions pick up
// the newer revision, including after settings are cleared.
func TestResponseSettingsStore_OldAndNewSessionsAcrossEdits(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)
	sess1 := createTestSession(t, ctx, store)
	sess2 := createTestSession(t, ctx, store)
	sess3 := createTestSession(t, ctx, store)

	v1Settings := rsSettings(rsStringSchema(), rsInt32(4))
	v1 := newTestAgentDefinition("rs-sessions")
	v1.ResponseSettings = v1Settings
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, v1))
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess1.SessionID, v1.ID))

	v2Settings := rsSettings(rsObjectSchema(), nil)
	v2 := newTestAgentDefinition("rs-sessions")
	v2.ResponseSettings = v2Settings
	v2, err := store.AgentDefinitions().Supersede(ctx, "rs-sessions", v2)
	require.NoError(t, err)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess2.SessionID, v2.ID))

	v3 := newTestAgentDefinition("rs-sessions")
	v3.ResponseSettings = nil
	v3, err = store.AgentDefinitions().Supersede(ctx, "rs-sessions", v3)
	require.NoError(t, err)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess3.SessionID, v3.ID))

	pinned := func(sess *session.Session) *whagentpb.ResponseSettings {
		t.Helper()
		assignment, err := store.AgentDefinitions().CurrentAssignment(ctx, sess.SessionID)
		require.NoError(t, err)
		require.NotNil(t, assignment)
		settings, err := session.ResponseSettingsForRevision(ctx, store.AgentDefinitions(), assignment.AgentDefinitionID)
		require.NoError(t, err)
		return settings
	}

	s1 := pinned(sess1)
	require.NotNil(t, s1)
	assert.True(t, proto.Equal(v1Settings, s1), "old session must retain its pinned revision's settings")
	s2 := pinned(sess2)
	require.NotNil(t, s2)
	assert.True(t, proto.Equal(v2Settings, s2), "session started on v2 must see v2 settings")
	assert.Nil(t, pinned(sess3), "session started on the cleared revision must see no settings")
}

// TestResponseSettingsStore_UnrelatedEditPreservesSettings covers a
// read-edit-resave cycle where only an unrelated field changes.
func TestResponseSettingsStore_UnrelatedEditPreservesSettings(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)

	original := rsSettings(rsObjectSchema(), rsInt32(5))
	v1 := newTestAgentDefinition("rs-unrelated-edit")
	v1.ResponseSettings = original
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, v1))

	cur, err := store.AgentDefinitions().GetCurrent(ctx, "rs-unrelated-edit")
	require.NoError(t, err)
	next := newTestAgentDefinition("rs-unrelated-edit")
	next.SystemPrompt = strPtr("updated prompt")
	next.ResponseSettings = proto.Clone(cur.ResponseSettings).(*whagentpb.ResponseSettings)

	superseded, err := store.AgentDefinitions().Supersede(ctx, "rs-unrelated-edit", next)
	require.NoError(t, err)
	require.NotNil(t, superseded.SystemPrompt)
	assert.Equal(t, "updated prompt", *superseded.SystemPrompt)
	require.NotNil(t, superseded.ResponseSettings)
	assert.True(t, proto.Equal(original, superseded.ResponseSettings))

	got, err := store.AgentDefinitions().GetCurrent(ctx, "rs-unrelated-edit")
	require.NoError(t, err)
	require.NotNil(t, got.ResponseSettings)
	assert.True(t, proto.Equal(original, got.ResponseSettings))
}

// TestResponseSettingsStore_InvalidRejectedBeforeMutation proves invalid
// settings fail with a Violation before any row is written or closed, and a
// superseding definition's settings are deep-cloned away from its caller.
func TestResponseSettingsStore_InvalidRejectedBeforeMutation(t *testing.T) {
	ctx := context.Background()
	store, db := newStore(t)

	invalidCases := []struct {
		name string
		val  *whagentpb.ResponseSettings
		path string
	}{
		{"limit_zero", rsSettings(nil, rsInt32(0)), "attemptLimit"},
		{"limit_eleven", rsSettings(nil, rsInt32(11)), "attemptLimit"},
		{"duplicate_fields", rsSettings(rsDuplicateFieldSchema(), nil), "root.dup"},
		{"missing_type", rsSettings(&whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{}}, nil), "root.type"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			def := newTestAgentDefinition("rs-invalid-" + tc.name)
			def.ResponseSettings = tc.val
			err := store.AgentDefinitions().Upsert(ctx, def)
			require.Error(t, err)
			var violation *responsecontract.Violation
			require.True(t, errors.As(err, &violation), "error must carry the offending path and reason")
			assert.Equal(t, tc.path, violation.Path)
			assert.NotEmpty(t, violation.Reason)

			var count int
			require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM agent_definition WHERE agent_id = $1`, def.AgentID).Scan(&count))
			assert.Zero(t, count, "invalid Upsert must not insert a row")
		})
	}

	valid := newTestAgentDefinition("rs-invalid-rollback")
	valid.ResponseSettings = rsSettings(rsStringSchema(), rsInt32(4))
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, valid))
	before, err := store.AgentDefinitions().GetCurrent(ctx, valid.AgentID)
	require.NoError(t, err)

	bad := newTestAgentDefinition(valid.AgentID)
	bad.ResponseSettings = rsSettings(rsDuplicateFieldSchema(), nil)
	_, err = store.AgentDefinitions().Supersede(ctx, valid.AgentID, bad)
	require.Error(t, err)
	var violation *responsecontract.Violation
	require.True(t, errors.As(err, &violation))
	assert.Equal(t, "root.dup", violation.Path)

	after, err := store.AgentDefinitions().GetCurrent(ctx, valid.AgentID)
	require.NoError(t, err)
	require.NotNil(t, after)
	assert.Equal(t, before.ID, after.ID, "invalid supersede must not close the current row")
	assert.Nil(t, after.ValidTo)
	assert.True(t, proto.Equal(before.ResponseSettings, after.ResponseSettings))
	history, err := store.AgentDefinitions().History(ctx, valid.AgentID)
	require.NoError(t, err)
	assert.Len(t, history, 1, "invalid supersede must not insert a successor row")

	validNext := newTestAgentDefinition(valid.AgentID)
	validNext.ResponseSettings = rsSettings(rsBooleanSchema(), rsInt32(6))
	superseded, err := store.AgentDefinitions().Supersede(ctx, valid.AgentID, validNext)
	require.NoError(t, err)
	require.NotNil(t, superseded.ResponseSettings)
	validNext.ResponseSettings.AttemptLimit = rsInt32(10)
	assert.Equal(t, int32(6), *superseded.ResponseSettings.AttemptLimit,
		"returned definition must not alias the caller's protobuf settings")
	stored, err := store.ResponseSettingsForRevision(ctx, superseded.ID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.Equal(t, int32(6), *stored.AttemptLimit)
}

// TestResponseSettingsStore_BoundaryAndRuleRejection pins the inclusive bounds
// (attempt limit 1/10, 16 levels, 256 nodes) and proves every rejected rule
// reports its offending path before Upsert or Register mutates a row.
func TestResponseSettingsStore_BoundaryAndRuleRejection(t *testing.T) {
	ctx := context.Background()
	store, db := newStore(t)

	accepted := []struct {
		name     string
		settings *whagentpb.ResponseSettings
	}{
		{"limit_one", rsSettings(nil, rsInt32(1))},
		{"limit_ten", rsSettings(nil, rsInt32(10))},
		{"depth_sixteen", rsSettings(rsNestedSchema(16), nil)},
		{"nodes_256", rsSettings(rsWideObjectSchema(255), nil)},
	}
	for _, tc := range accepted {
		t.Run("accept_"+tc.name, func(t *testing.T) {
			def := newTestAgentDefinition("rs-boundary-" + tc.name)
			def.ResponseSettings = tc.settings
			require.NoError(t, store.AgentDefinitions().Upsert(ctx, def))
			got, err := store.ResponseSettingsForRevision(ctx, def.ID)
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.True(t, proto.Equal(tc.settings, got))
		})
	}

	rejected := []struct {
		name     string
		settings *whagentpb.ResponseSettings
		path     string
	}{
		{"limit_negative", rsSettings(nil, rsInt32(-1)), "attemptLimit"},
		{"depth_seventeen", rsSettings(rsNestedSchema(17), nil), "root" + strings.Repeat(".next", 15) + ".leaf"},
		{"nodes_257", rsSettings(rsWideObjectSchema(256), nil), "root.f255"},
		{"min_exceeds_max_length", rsSettings(&whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:      whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			MinLength: rsInt32(5),
			MaxLength: rsInt32(2),
		}}, nil), "root.maxLength"},
		{"min_exceeds_max_items", rsSettings(&whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:     whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
			MinItems: rsInt32(3),
			MaxItems: rsInt32(2),
			Items:    &whagentpb.ResponseField{Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
		}}, nil), "root.maxItems"},
		{"min_exceeds_max_value", rsSettings(&whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:     whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER,
			MinValue: strPtr("2"),
			MaxValue: strPtr("1"),
		}}, nil), "root.maxValue"},
		{"inapplicable_array_min_length", rsSettings(&whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:      whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
			MinLength: rsInt32(1),
			Items:     &whagentpb.ResponseField{Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
		}}, nil), "root.minLength"},
		{"inapplicable_string_items", rsSettings(&whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:  whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			Items: &whagentpb.ResponseField{Type: whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
		}}, nil), "root.items"},
		{"unsupported_type", rsSettings(&whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type: whagentpb.ResponseFieldType(99),
		}}, nil), "root.type"},
		{"enum_outside_length", rsSettings(&whagentpb.ResponseSchema{Root: &whagentpb.ResponseField{
			Type:       whagentpb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			EnumValues: []string{"ab"},
			MinLength:  rsInt32(3),
		}}, nil), "root.enumValues"},
	}
	for _, tc := range rejected {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			for _, surface := range []string{"upsert", "register"} {
				agentID := "rs-reject-" + tc.name + "-" + surface
				def := newTestAgentDefinition(agentID)
				def.ResponseSettings = tc.settings
				var err error
				if surface == "upsert" {
					err = store.AgentDefinitions().Upsert(ctx, def)
				} else {
					_, err = store.AgentDefinitions().Register(ctx, def)
				}
				require.Error(t, err)
				var violation *responsecontract.Violation
				require.True(t, errors.As(err, &violation), "error must carry the offending path and reason")
				assert.Equal(t, tc.path, violation.Path)
				assert.NotEmpty(t, violation.Reason)

				var count int
				require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM agent_definition WHERE agent_id = $1`, agentID).Scan(&count))
				assert.Zero(t, count, "invalid %s must not insert a row", surface)
			}
		})
	}
}
