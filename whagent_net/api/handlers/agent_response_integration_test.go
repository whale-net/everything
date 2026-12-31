//go:build integration

package handlers_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

func arI32(v int32) *int32 { return &v }

func arStringSchema() *pb.ResponseSchema {
	return &pb.ResponseSchema{Root: &pb.ResponseField{
		Type:       pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
		EnumValues: []string{"ok", "retry"},
		MinLength:  arI32(2),
		MaxLength:  arI32(5),
	}}
}

func arObjectSchema() *pb.ResponseSchema {
	return &pb.ResponseSchema{Root: &pb.ResponseField{
		Type:             pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
		Required:         true,
		ExtraFieldPolicy: pb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT,
		Fields: []*pb.ResponseField{
			{
				Name: "answer", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, Required: true,
				EnumValues: []string{"ok", "retry"}, MinLength: arI32(2), MaxLength: arI32(5),
			},
			{
				Name: "count", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER, Nullable: true,
				MinValue: strPtr2("1"), MaxValue: strPtr2("10"),
			},
			{
				Name: "ratio", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_NUMBER, Nullable: true,
				MinValue: strPtr2("0.5"), MaxValue: strPtr2("1.5"),
			},
			{Name: "ok", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN},
			{
				Name: "tags", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
				MinItems: arI32(1), MaxItems: arI32(3),
				Items: &pb.ResponseField{
					Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, MinLength: arI32(1),
				},
			},
			{
				Name: "child", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
				ExtraFieldPolicy: pb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_ALLOW,
				Fields: []*pb.ResponseField{
					{Name: "x", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
				},
			},
		},
	}}
}

func arSettings(schema *pb.ResponseSchema, limit *int32) *pb.ResponseSettings {
	return &pb.ResponseSettings{Schema: schema, AttemptLimit: limit}
}

// arChain builds a single-child chain whose leaf sits at depth, counting the
// root field as depth 1.
func arChain(depth int) *pb.ResponseSchema {
	field := &pb.ResponseField{Name: "leaf", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING}
	for i := 1; i < depth; i++ {
		field = &pb.ResponseField{
			Name: "next", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Fields: []*pb.ResponseField{field},
		}
	}
	field.Name = ""
	return &pb.ResponseSchema{Root: field}
}

func arWide(children int) *pb.ResponseSchema {
	fields := make([]*pb.ResponseField, children)
	for i := range fields {
		fields[i] = &pb.ResponseField{
			Name: fmt.Sprintf("f%d", i),
			Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
		}
	}
	return &pb.ResponseSchema{Root: &pb.ResponseField{
		Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT, Fields: fields,
	}}
}

func arCreateReq(agentID string, settings *pb.ResponseSettings) *pb.CreateAgentRequest {
	return &pb.CreateAgentRequest{
		AgentId: agentID, Model: "model-v1", ToolSet: `[{"server_url":"https://mcp.example.com/x"}]`,
		MaxTurns: 9, MaxCostUsd: 3.5, MaxToolIterations: 6, ToolLoadingMode: "search",
		Scope: "sc", SystemPrompt: "be nice", ResponseSettings: settings,
	}
}

func arUpdateReq(agentID string, settings *pb.ResponseSettings) *pb.UpdateAgentRequest {
	return &pb.UpdateAgentRequest{
		AgentId: agentID, Model: "model-v2", ToolSet: `[{"server_url":"https://mcp.example.com/x"}]`,
		MaxTurns: 9, MaxCostUsd: 3.5, MaxToolIterations: 6, ToolLoadingMode: "search",
		Scope: "sc", SystemPrompt: "be nice", ResponseSettings: settings,
	}
}

func TestAgentResponseSettings_API_RoundTripReplaceClear(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	ctx := context.Background()
	admin := ctxAs(humanClaims("u", testAdminRole))
	reader := ctxAs(humanClaims("u"))

	settings := arSettings(arObjectSchema(), arI32(4))
	created, err := srv.CreateAgent(admin, arCreateReq("ar-roundtrip", settings))
	require.NoError(t, err)
	assert.True(t, proto.Equal(settings, created.GetCurrent().GetResponseSettings()))

	got, err := srv.GetAgent(reader, &pb.GetAgentRequest{AgentId: "ar-roundtrip"})
	require.NoError(t, err)
	assert.True(t, proto.Equal(settings, got.GetCurrent().GetResponseSettings()))

	listed, err := srv.ListAgents(reader, &pb.ListAgentsRequest{})
	require.NoError(t, err)
	var found *pb.AgentDefinition
	for _, a := range listed.GetAgents() {
		if a.GetAgentId() == "ar-roundtrip" {
			found = a
		}
	}
	require.NotNil(t, found)
	assert.True(t, proto.Equal(settings, found.GetResponseSettings()))

	// Reading, editing an unrelated field, and resaving preserves both settings.
	resave := arUpdateReq("ar-roundtrip", got.GetCurrent().GetResponseSettings())
	resave.SystemPrompt = "updated prompt"
	resaved, err := srv.UpdateAgent(admin, resave)
	require.NoError(t, err)
	assert.Equal(t, "updated prompt", resaved.GetCurrent().GetSystemPrompt())
	assert.True(t, proto.Equal(settings, resaved.GetCurrent().GetResponseSettings()))
	stored, err := store.AgentDefinitions().GetCurrent(ctx, "ar-roundtrip")
	require.NoError(t, err)
	require.NotNil(t, stored.ResponseSettings)
	assert.True(t, proto.Equal(settings, stored.ResponseSettings))

	// Independent replacement: schema only clears the limit, limit only clears the schema.
	schemaOnly := arSettings(arStringSchema(), nil)
	upd, err := srv.UpdateAgent(admin, arUpdateReq("ar-roundtrip", schemaOnly))
	require.NoError(t, err)
	assert.True(t, proto.Equal(schemaOnly, upd.GetCurrent().GetResponseSettings()))

	limitOnly := arSettings(nil, arI32(7))
	upd, err = srv.UpdateAgent(admin, arUpdateReq("ar-roundtrip", limitOnly))
	require.NoError(t, err)
	assert.True(t, proto.Equal(limitOnly, upd.GetCurrent().GetResponseSettings()))

	// Omitted settings clear both.
	upd, err = srv.UpdateAgent(admin, arUpdateReq("ar-roundtrip", nil))
	require.NoError(t, err)
	assert.Nil(t, upd.GetCurrent().GetResponseSettings())

	// An explicit empty bundle also clears both.
	upd, err = srv.UpdateAgent(admin, arUpdateReq("ar-roundtrip", &pb.ResponseSettings{}))
	require.NoError(t, err)
	assert.Nil(t, upd.GetCurrent().GetResponseSettings())

	// A retired definition still carries its settings.
	limit9 := arSettings(nil, arI32(9))
	_, err = srv.UpdateAgent(admin, arUpdateReq("ar-roundtrip", limit9))
	require.NoError(t, err)
	retired, err := srv.RetireAgent(admin, &pb.RetireAgentRequest{AgentId: "ar-roundtrip"})
	require.NoError(t, err)
	assert.True(t, proto.Equal(limit9, retired.GetDefinition().GetResponseSettings()))

	history, err := srv.GetAgent(admin, &pb.GetAgentRequest{AgentId: "ar-roundtrip", IncludeHistory: true})
	require.NoError(t, err)
	require.Len(t, history.GetHistory(), 7)
	assert.True(t, proto.Equal(settings, history.History[0].GetResponseSettings()))
	assert.True(t, proto.Equal(settings, history.History[1].GetResponseSettings()))
	assert.True(t, proto.Equal(schemaOnly, history.History[2].GetResponseSettings()))
	assert.True(t, proto.Equal(limitOnly, history.History[3].GetResponseSettings()))
	assert.Nil(t, history.History[4].GetResponseSettings())
	assert.Nil(t, history.History[5].GetResponseSettings())
	assert.True(t, proto.Equal(limit9, history.History[6].GetResponseSettings()))

	// Legacy clients that never send response_settings keep working.
	legacy, err := srv.CreateAgent(admin, arCreateReq("ar-legacy", nil))
	require.NoError(t, err)
	assert.Nil(t, legacy.GetCurrent().GetResponseSettings())
	legacyGot, err := srv.GetAgent(reader, &pb.GetAgentRequest{AgentId: "ar-legacy"})
	require.NoError(t, err)
	assert.Nil(t, legacyGot.GetCurrent().GetResponseSettings())
}

func TestAgentResponseSettings_API_BoundariesAccepted(t *testing.T) {
	srv, _, _ := newAgentsServer(t, testAdminRole)
	admin := ctxAs(humanClaims("u", testAdminRole))
	accepted := []struct {
		name     string
		settings *pb.ResponseSettings
	}{
		{"limit_one", arSettings(nil, arI32(1))},
		{"limit_ten", arSettings(nil, arI32(10))},
		{"depth_sixteen", arSettings(arChain(16), nil)},
		{"nodes_256", arSettings(arWide(255), nil)},
	}
	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			created, err := srv.CreateAgent(admin, arCreateReq("ar-accept-"+tc.name, tc.settings))
			require.NoError(t, err)
			assert.True(t, proto.Equal(tc.settings, created.GetCurrent().GetResponseSettings()))
		})
	}
}

func TestAgentResponseSettings_API_InvalidRejectedBeforeWrite(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	admin := ctxAs(humanClaims("u", testAdminRole))
	ctx := context.Background()

	invalid := []struct {
		name       string
		settings   *pb.ResponseSettings
		wantPath   string
		wantReason string
	}{
		{"limit_zero", arSettings(nil, arI32(0)), "attemptLimit", "between 1 and 10"},
		{"limit_eleven", arSettings(nil, arI32(11)), "attemptLimit", "between 1 and 10"},
		{"limit_negative", arSettings(nil, arI32(-1)), "attemptLimit", "between 1 and 10"},
		{"missing_type", arSettings(&pb.ResponseSchema{Root: &pb.ResponseField{}}, nil), "root.type", "missing field type"},
		{"unsupported_type", arSettings(&pb.ResponseSchema{Root: &pb.ResponseField{Type: pb.ResponseFieldType(99)}}, nil), "root.type", "unsupported field type"},
		{"duplicate_fields", arSettings(&pb.ResponseSchema{Root: &pb.ResponseField{
			Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Fields: []*pb.ResponseField{
				{Name: "dup", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
				{Name: "dup", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
			},
		}}, nil), "root.dup", "duplicate field name"},
		{"min_exceeds_max_length", arSettings(&pb.ResponseSchema{Root: &pb.ResponseField{
			Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING, MinLength: arI32(5), MaxLength: arI32(2),
		}}, nil), "root.maxLength", "minimum length exceeds maximum length"},
		{"min_exceeds_max_items", arSettings(&pb.ResponseSchema{Root: &pb.ResponseField{
			Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY, MinItems: arI32(3), MaxItems: arI32(2),
			Items: &pb.ResponseField{Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
		}}, nil), "root.maxItems", "minimum items exceeds maximum items"},
		{"min_exceeds_max_value", arSettings(&pb.ResponseSchema{Root: &pb.ResponseField{
			Type:     pb.ResponseFieldType_RESPONSE_FIELD_TYPE_INTEGER,
			MinValue: strPtr2("2"), MaxValue: strPtr2("1"),
		}}, nil), "root.maxValue", "minimum value exceeds maximum value"},
		{"inapplicable_boolean_length", arSettings(&pb.ResponseSchema{Root: &pb.ResponseField{
			Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN, MinLength: arI32(1),
		}}, nil), "root.minLength", "not applicable to boolean"},
		{"inapplicable_string_items", arSettings(&pb.ResponseSchema{Root: &pb.ResponseField{
			Type:  pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			Items: &pb.ResponseField{Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
		}}, nil), "root.items", "not applicable to string"},
		{"inapplicable_array_policy", arSettings(&pb.ResponseSchema{Root: &pb.ResponseField{
			Type:             pb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
			ExtraFieldPolicy: pb.ResponseExtraFieldPolicy_RESPONSE_EXTRA_FIELD_POLICY_REJECT,
			Items:            &pb.ResponseField{Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
		}}, nil), "root.extraFieldPolicy", "not applicable to array"},
		{"missing_items", arSettings(&pb.ResponseSchema{Root: &pb.ResponseField{
			Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_ARRAY,
		}}, nil), "root.items", "missing item schema"},
		{"enum_outside_length", arSettings(&pb.ResponseSchema{Root: &pb.ResponseField{
			Type:       pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			EnumValues: []string{"ab"}, MinLength: arI32(3),
		}}, nil), "root.enumValues", "enum values do not satisfy length constraints"},
		{"missing_root", arSettings(&pb.ResponseSchema{}, nil), "root", "missing root field"},
		{"depth_seventeen", arSettings(arChain(17), nil), "root.next", "exceeds 16 levels"},
		{"nodes_257", arSettings(arWide(256), nil), "root.f255", "exceeds 256 nodes"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			agentID := "ar-reject-create-" + tc.name
			_, err := srv.CreateAgent(admin, arCreateReq(agentID, tc.settings))
			require.Error(t, err)
			require.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
			msg := status.Convert(err).Message()
			assert.Contains(t, msg, tc.wantPath)
			assert.Contains(t, msg, tc.wantReason)
			cur, gerr := store.AgentDefinitions().GetCurrent(ctx, agentID)
			require.NoError(t, gerr)
			assert.Nil(t, cur, "failed create must not write a row")
			hist, herr := store.AgentDefinitions().History(ctx, agentID)
			require.NoError(t, herr)
			assert.Empty(t, hist)

			updID := "ar-reject-update-" + tc.name
			seedServiceTestAgent(t, ctx, store, updID, nil)
			before, gerr := store.AgentDefinitions().GetCurrent(ctx, updID)
			require.NoError(t, gerr)
			_, err = srv.UpdateAgent(admin, arUpdateReq(updID, tc.settings))
			require.Error(t, err)
			require.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
			msg = status.Convert(err).Message()
			assert.Contains(t, msg, tc.wantPath)
			assert.Contains(t, msg, tc.wantReason)
			after, gerr := store.AgentDefinitions().GetCurrent(ctx, updID)
			require.NoError(t, gerr)
			assert.Equal(t, before.ID, after.ID, "failed update must not supersede")
			assert.Nil(t, after.ValidTo)
			hist, herr = store.AgentDefinitions().History(ctx, updID)
			require.NoError(t, herr)
			assert.Len(t, hist, 1)
		})
	}

	// Auth is enforced with settings present, and denied calls write nothing.
	nonAdmin := ctxAs(humanClaims("u", "other-role"))
	_, err := srv.CreateAgent(nonAdmin, arCreateReq("ar-auth-create", arSettings(arObjectSchema(), arI32(4))))
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	cur, gerr := store.AgentDefinitions().GetCurrent(ctx, "ar-auth-create")
	require.NoError(t, gerr)
	assert.Nil(t, cur)

	seedServiceTestAgent(t, ctx, store, "ar-auth-update", nil)
	_, err = srv.UpdateAgent(nonAdmin, arUpdateReq("ar-auth-update", arSettings(arObjectSchema(), arI32(4))))
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	hist, herr := store.AgentDefinitions().History(ctx, "ar-auth-update")
	require.NoError(t, herr)
	assert.Len(t, hist, 1)
}

func TestAgentResponseSettings_GetSessionPinnedRevisionSettings(t *testing.T) {
	srv, store, _ := newAgentsServer(t, testAdminRole)
	ctx := context.Background()
	admin := ctxAs(humanClaims("u", testAdminRole))
	reader := ctxAs(humanClaims("reader"))

	v1Settings := arSettings(arObjectSchema(), arI32(4))
	v1, err := srv.CreateAgent(admin, arCreateReq("ar-pinned", v1Settings))
	require.NoError(t, err)
	v1ID := v1.GetCurrent().GetId()
	require.NotEmpty(t, v1ID)

	sess1 := createSession(t, ctx, store, devSubject, session.StatusRunning)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess1.SessionID, mustUUID(t, v1ID)))

	v2Settings := arSettings(arStringSchema(), nil)
	v2, err := srv.UpdateAgent(admin, arUpdateReq("ar-pinned", v2Settings))
	require.NoError(t, err)
	sess2 := createSession(t, ctx, store, devSubject, session.StatusRunning)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess2.SessionID, mustUUID(t, v2.GetCurrent().GetId())))

	v3Settings := arSettings(nil, arI32(9))
	v3, err := srv.UpdateAgent(admin, arUpdateReq("ar-pinned", v3Settings))
	require.NoError(t, err)
	sess3 := createSession(t, ctx, store, devSubject, session.StatusRunning)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess3.SessionID, mustUUID(t, v3.GetCurrent().GetId())))

	v4, err := srv.UpdateAgent(admin, arUpdateReq("ar-pinned", nil))
	require.NoError(t, err)
	sess4 := createSession(t, ctx, store, devSubject, session.StatusRunning)
	require.NoError(t, store.AgentDefinitions().AssignToSession(ctx, sess4.SessionID, mustUUID(t, v4.GetCurrent().GetId())))

	legacy := createSession(t, ctx, store, devSubject, session.StatusRunning)

	readSettings := func(sessID string) *pb.ResponseSettings {
		t.Helper()
		resp, err := srv.GetSession(reader, &pb.GetSessionRequest{SessionId: sessID})
		require.NoError(t, err)
		return resp.GetSession().GetResponseSettings()
	}

	assert.True(t, proto.Equal(v1Settings, readSettings(sess1.SessionID.String())),
		"old session must keep its pinned revision's settings after later revisions")
	assert.True(t, proto.Equal(v2Settings, readSettings(sess2.SessionID.String())))
	assert.True(t, proto.Equal(v3Settings, readSettings(sess3.SessionID.String())))
	assert.Nil(t, readSettings(sess4.SessionID.String()), "session on cleared revision must see no settings")
	assert.Nil(t, readSettings(legacy.SessionID.String()), "legacy session without assignment must stay unset")
}
