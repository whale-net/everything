package main

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

func setupChangeClaimConfig(jwksURL string, enabled bool) Config {
	cfg := whagentClaimTestConfig(jwksURL)
	cfg.SetupAgentChangesEnabled = enabled
	return cfg
}

// newSetupChangeClaimSession serves the handler with the setup-change flag set
// to enabled, as a verified whagent-net claim caller.
func newSetupChangeClaimSession(t *testing.T, conn *whagentClaimRecordingConn, enabled bool) (*mcp.ClientSession, string) {
	t.Helper()
	captureWhagentClaimForwardedToken(t)
	key := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
	jwks := serveWhagentClaimJWKS(t, key.signer)
	token := key.mint(t, nil)
	handler := newWhagentClaimTestHandler(t, setupChangeClaimConfig(jwks.URL, enabled),
		leaflabapipb.NewLeafLabAPIClient(conn),
		&whagentClaimForbiddenVerifier{}, &whagentClaimForbiddenExchanger{})
	return connectWriteGate(t, handler, token), token
}

// setupChangeRegisteredTools lists every tool registered when the setup-change
// flag is set to enabled, using a sign-in caller so no claim gate filters them.
func setupChangeRegisteredTools(t *testing.T, enabled bool) []*mcp.Tool {
	t.Helper()
	handler := newWhagentClaimTestHandler(t, Config{SetupAgentChangesEnabled: enabled}, &fakeLeafLabClient{},
		&fakeTokenVerifier{caller: CallerIdentity{Identity: "signin-user", Origin: "sign_in"}}, nil)
	session := connectWriteGate(t, handler, "ll_signin")
	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)
	require.Empty(t, listed.NextCursor, "the test must enumerate every registered tool")
	return listed.Tools
}

func setupChangeToolNames(tools []*mcp.Tool) map[string]*mcp.Tool {
	out := map[string]*mcp.Tool{}
	for _, tool := range tools {
		out[tool.Name] = tool
	}
	return out
}

var setupChangeAllNames = []string{
	toolGetBoardConfiguration,
	toolProposeBoardChange,
	toolGetBoardChangeStatus,
}

// The env flag is off by default; setting it true enables the allowlist
// entries and loadConfig's registration flag together.
func TestSetupChangeTools_EnvFlagDefaultsOffAndGatesAllowlist(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "")
	assert.False(t, setupAgentChangesEnabled())
	assert.False(t, loadConfig().SetupAgentChangesEnabled)
	for _, name := range setupChangeAllNames {
		assert.False(t, claimToolAllowed(name), "flag off must not allow %s", name)
	}

	t.Setenv(envSetupAgentChangesEnabled, "true")
	assert.True(t, setupAgentChangesEnabled())
	assert.True(t, loadConfig().SetupAgentChangesEnabled)
	for _, name := range setupChangeAllNames {
		assert.True(t, claimToolAllowed(name), "flag on must allow %s", name)
		assert.True(t, claimSetupChangeTools[name])
	}
	// Existing write tools stay outside the claim allowlist either way.
	writes := 0
	for _, tool := range setupChangeRegisteredTools(t, false) {
		if _, isWrite := tool.Meta[writeRPCsMetaKey]; !isWrite {
			continue
		}
		writes++
		assert.False(t, claimToolAllowed(tool.Name), "write tool %s must stay unavailable", tool.Name)
	}
	require.NotZero(t, writes, "the test must check the registered write tools")
}

// Flag off: no change tool is registered or offered, and a claim caller
// calling one by name is refused pointing to LeafLab pages.
func TestSetupChangeTools_FlagOffOffersNoChangeToolsAndRefusesByName(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "")

	registered := setupChangeToolNames(whagentClaimRegisteredTools(t))
	for _, name := range setupChangeAllNames {
		_, ok := registered[name]
		assert.False(t, ok, "%s must not be registered with the flag off", name)
	}

	conn := &whagentClaimRecordingConn{}
	session, _ := newSetupChangeClaimSession(t, conn, false)
	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)
	offered := map[string]bool{}
	for _, tool := range listed.Tools {
		offered[tool.Name] = true
	}
	for _, name := range setupChangeAllNames {
		assert.False(t, offered[name], "%s must not be offered to a claim caller with the flag off", name)
	}

	for _, name := range setupChangeAllNames {
		t.Run("refuses "+name, func(t *testing.T) {
			res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
				Name: name, Arguments: map[string]any{},
			})
			if err != nil {
				assert.Contains(t, err.Error(), "use LeafLab's pages instead")
			} else {
				require.NotNil(t, res)
				assert.True(t, res.IsError)
				assert.Contains(t, whagentClaimToolText(res), "use LeafLab's pages instead")
			}
			assert.Empty(t, conn.calls, "a refused change tool must not reach leaflab-api")
		})
	}
}

// Flag on: only the three proposal tools are added; direct write tools stay
// unavailable to claim callers, checked over every registered tool.
func TestSetupChangeTools_FlagOnAddsOnlyProposalToolsForClaimCallers(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	registered := setupChangeToolNames(setupChangeRegisteredTools(t, true))

	for _, name := range setupChangeAllNames {
		tool, ok := registered[name]
		require.True(t, ok, "%s must be registered when the flag is on", name)
		assert.Nil(t, tool.Meta[writeRPCsMetaKey], "%s is a proposal tool, not a direct write", name)
	}

	conn := &whagentClaimRecordingConn{}
	session, _ := newSetupChangeClaimSession(t, conn, true)
	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)
	offered := map[string]bool{}
	for _, tool := range listed.Tools {
		offered[tool.Name] = true
	}

	expected := map[string]bool{}
	for name := range registered {
		if claimToolAllowed(name) {
			expected[name] = true
		}
	}
	assert.Equal(t, slices.Sorted(maps.Keys(expected)), slices.Sorted(maps.Keys(offered)))
	for _, name := range setupChangeAllNames {
		assert.True(t, offered[name], "%s must be offered to a claim caller with the flag on", name)
	}

	writes := 0
	for name, tool := range registered {
		if _, isWrite := tool.Meta[writeRPCsMetaKey]; !isWrite {
			continue
		}
		writes++
		assert.False(t, claimToolAllowed(name), "write tool %s must stay outside the claim allowlist", name)
		assert.False(t, offered[name], "write tool %s must stay unoffered to a claim caller", name)
		t.Run("refuses "+name, func(t *testing.T) {
			res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
				Name: name, Arguments: map[string]any{},
			})
			if err != nil {
				assert.Contains(t, err.Error(), "use LeafLab's pages instead")
			} else {
				require.NotNil(t, res)
				assert.True(t, res.IsError)
				assert.Contains(t, whagentClaimToolText(res), "use LeafLab's pages instead")
			}
			assert.Empty(t, conn.calls, "a refused write tool must not reach leaflab-api")
		})
	}
	require.NotZero(t, writes, "the test must check at least one direct write tool")
}

// A claim caller gets the board's name, location, sensors with chip, address,
// mux path and location, the plain-language offered changes, and board-only
// settings.
func TestSetupChangeTools_GetBoardConfigurationShowsBoardSensorsAndSettings(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	address := uint32(68)
	conn := &whagentClaimRecordingConn{responses: map[string]proto.Message{
		apiMethodPrefix + "GetBoardDetail": &leaflabapipb.GetBoardDetailResponse{
			BoardId: 3, DeviceId: "dev-1", BoardName: "porch", RecordedRegionName: "Shed",
			Sensors: []*leaflabapipb.SensorDetail{
				{
					SensorId: 4, SensorName: "air", ChipType: configpb.ChipType_CHIP_TYPE_SHT3X,
					I2CAddress: &address,
					MuxPath:    []*configpb.MuxHop{{MuxAddress: 112, MuxChannel: 3}},
					RegionName: "Barn",
				},
				{
					SensorId: 5, SensorName: "soil", ChipType: configpb.ChipType_CHIP_TYPE_SHT3X,
				},
			},
		},
	}}
	session, token := newSetupChangeClaimSession(t, conn, true)

	res, text := toolRPCCallTool(t, session, toolGetBoardConfiguration, `{"board_id":3}`)
	require.False(t, res.IsError, text)

	require.Len(t, conn.calls, 1)
	assert.Equal(t, apiMethodPrefix+"GetBoardDetail", conn.calls[0].method)
	assert.Equal(t, token, conn.calls[0].token)
	assert.True(t, proto.Equal(&leaflabapipb.GetBoardDetailRequest{BoardId: 3}, conn.calls[0].req))

	var out GetBoardConfigurationOutput
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &out))

	assert.Equal(t, int64(3), out.BoardID)
	assert.Equal(t, "porch", out.Name)
	assert.Equal(t, "Shed", out.Location)
	require.Len(t, out.Sensors, 2)
	assert.Equal(t, int64(4), out.Sensors[0].SensorID)
	assert.Equal(t, "air", out.Sensors[0].Name)
	assert.Equal(t, "sht3x", out.Sensors[0].ChipType)
	require.NotNil(t, out.Sensors[0].I2CAddress)
	assert.Equal(t, uint32(68), *out.Sensors[0].I2CAddress)
	assert.Equal(t, []MuxHopItem{{MuxAddress: 112, MuxChannel: 3}}, out.Sensors[0].MuxPath)
	assert.Equal(t, "Barn", out.Sensors[0].Location)
	assert.Equal(t, "soil", out.Sensors[1].Name)
	assert.Nil(t, out.Sensors[1].I2CAddress, "an unrecorded address must be absent, not zero")
	assert.Empty(t, out.Sensors[1].MuxPath)
	assert.Empty(t, out.Sensors[1].Location)

	assert.Equal(t, setupChangeOfferedChanges, out.OfferedChanges)
	for _, change := range out.OfferedChanges {
		assert.NotContains(t, change, "rename_board", "offered changes are plain language")
	}
	boardOnly, err := boardOnlySettings()
	require.NoError(t, err)
	assert.Equal(t, boardOnly, out.BoardOnlySettings)
	joined := strings.Join(out.BoardOnlySettings, "\n")
	for _, want := range []string{"Wi-Fi network", "sticker password", "BOOT button", "Flashing firmware over USB"} {
		assert.Contains(t, joined, want)
	}
	assert.Len(t, out.BoardOnlySettings, len(slices.Compact(slices.Clone(out.BoardOnlySettings))),
		"board-only settings must be deduplicated")
}

// A board the caller cannot see is an explicit not-found error, not an empty
// configuration.
func TestSetupChangeTools_GetBoardConfigurationInvisibleBoardIsNotFound(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	notFoundConn := &toolRPCConn{err: status.Error(codes.NotFound, "board 42 not found")}
	captureWhagentClaimForwardedToken(t)
	key := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
	jwks := serveWhagentClaimJWKS(t, key.signer)
	token := key.mint(t, nil)
	handler := newWhagentClaimTestHandler(t, setupChangeClaimConfig(jwks.URL, true),
		leaflabapipb.NewLeafLabAPIClient(notFoundConn),
		&whagentClaimForbiddenVerifier{}, &whagentClaimForbiddenExchanger{})
	notFoundSession := connectWriteGate(t, handler, token)

	res, text := toolRPCCallTool(t, notFoundSession, toolGetBoardConfiguration, `{"board_id":42}`)
	assert.True(t, res.IsError)
	assert.Equal(t, "get_board_configuration: NotFound: board 42 not found", text)
	assert.Nil(t, res.StructuredContent)
	require.Len(t, notFoundConn.calls, 1)
	assert.Equal(t, apiMethodPrefix+"GetBoardDetail", notFoundConn.calls[0].method)
}

// A board with no sensors, name or location still reports the offered changes
// and omits the unrecorded fields.
func TestSetupChangeTools_GetBoardConfigurationEmptyBoardOmitsUnrecordedFields(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	conn := &whagentClaimRecordingConn{responses: map[string]proto.Message{
		apiMethodPrefix + "GetBoardDetail": &leaflabapipb.GetBoardDetailResponse{BoardId: 3, DeviceId: "dev-1"},
	}}
	session, _ := newSetupChangeClaimSession(t, conn, true)

	res, text := toolRPCCallTool(t, session, toolGetBoardConfiguration, `{"board_id":3}`)
	require.False(t, res.IsError, text)
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.NotContains(t, decoded, "name")
	assert.NotContains(t, decoded, "location")
	assert.Equal(t, []any{}, decoded["sensors"])
	assert.NotEmpty(t, decoded["offered_changes"])
	assert.NotEmpty(t, decoded["board_only_settings"])
}

// Every propose_board_change kind sends exactly one matching proposal request
// and nothing is applied: only ProposeSetupChange is called, never a write RPC.
func TestSetupChangeTools_ProposeBoardChangeCarriesEachKindAndAppliesNothing(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	region := int64(9)
	cases := []struct {
		name string
		args string
		req  *leaflabapipb.ProposeSetupChangeRequest
	}{
		{
			name: "rename_board",
			args: `{"kind":"rename_board","rename_board":{"board_id":3,"name":"new"}}`,
			req: &leaflabapipb.ProposeSetupChangeRequest{Change: &leaflabapipb.ProposeSetupChangeRequest_RenameBoard{
				RenameBoard: &leaflabapipb.RenameBoardRequest{BoardId: 3, Name: "new"},
			}},
		},
		{
			name: "rename_sensor",
			args: `{"kind":"rename_sensor","rename_sensor":{"sensor_id":4,"name":"air2","retire_sensor_ids":[7]}}`,
			req: &leaflabapipb.ProposeSetupChangeRequest{Change: &leaflabapipb.ProposeSetupChangeRequest_RenameSensor{
				RenameSensor: &leaflabapipb.RenameSensorRequest{SensorId: 4, Name: "air2", RetireSensorIds: []int64{7}},
			}},
		},
		{
			name: "set_board_location",
			args: `{"kind":"set_board_location","set_board_location":{"board_id":3,"region_id":9}}`,
			req: &leaflabapipb.ProposeSetupChangeRequest{Change: &leaflabapipb.ProposeSetupChangeRequest_SetBoardLocation{
				SetBoardLocation: &leaflabapipb.SetBoardRegionRequest{BoardId: 3, RegionId: &region},
			}},
		},
		{
			name: "place_sensor",
			args: `{"kind":"place_sensor","place_sensor":{"sensor_id":4,"region_id":9}}`,
			req: &leaflabapipb.ProposeSetupChangeRequest{Change: &leaflabapipb.ProposeSetupChangeRequest_PlaceSensor{
				PlaceSensor: &leaflabapipb.PlaceSensorRequest{SensorId: 4, RegionId: 9},
			}},
		},
		{
			name: "add_sensor_chip",
			args: `{"kind":"add_sensor_chip","add_sensor_chip":{"board_id":3,"chip_type":"sht3x","i2c_address":68,` +
				`"mux":{"mux_address":112,"mux_channel":3},"sensors":[{"sensor_type":"temperature","name":"air"}],` +
				`"retire_sensor_ids":[7]}}`,
			req: &leaflabapipb.ProposeSetupChangeRequest{Change: &leaflabapipb.ProposeSetupChangeRequest_AddSensorChip{
				AddSensorChip: &leaflabapipb.AddSensorChipRequest{
					BoardId: 3, ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 68,
					Mux: &configpb.MuxHop{MuxAddress: 112, MuxChannel: 3},
					Sensors: []*leaflabapipb.ChipSensorName{
						{SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE, Name: "air"},
					},
					RetireSensorIds: []int64{7},
				},
			}},
		},
		{
			name: "rewire_chip",
			args: `{"kind":"rewire_chip","rewire_chip":{"sensor_id":4,"i2c_address":69,` +
				`"mux":{"mux_address":112,"mux_channel":4},"retire_sensor_ids":[8]}}`,
			req: &leaflabapipb.ProposeSetupChangeRequest{Change: &leaflabapipb.ProposeSetupChangeRequest_RewireChip{
				RewireChip: &leaflabapipb.RewireChipRequest{
					SensorId: 4, I2CAddress: 69,
					Mux: &configpb.MuxHop{MuxAddress: 112, MuxChannel: 4}, RetireSensorIds: []int64{8},
				},
			}},
		},
		{
			name: "retire_sensor",
			args: `{"kind":"retire_sensor","retire_sensor":{"sensor_id":4}}`,
			req: &leaflabapipb.ProposeSetupChangeRequest{Change: &leaflabapipb.ProposeSetupChangeRequest_RetireSensor{
				RetireSensor: &leaflabapipb.RetireSensorRequest{SensorId: 4},
			}},
		},
	}
	assert.Len(t, cases, len(setupChangeKinds), "every offered kind must be tested")

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &whagentClaimRecordingConn{responses: map[string]proto.Message{
				apiMethodPrefix + "ProposeSetupChange": &leaflabapipb.ProposeSetupChangeResponse{
					Proposal: &leaflabapipb.SetupChangeProposal{
						ProposalId: 77,
						State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
					},
					ApprovalUrl: "/help/setup/changes/77",
				},
			}}
			session, token := newSetupChangeClaimSession(t, conn, true)

			res, text := toolRPCCallTool(t, session, toolProposeBoardChange, tc.args)
			require.False(t, res.IsError, text)

			require.Len(t, conn.calls, 1, "a proposal must apply nothing")
			assert.Equal(t, apiMethodPrefix+"ProposeSetupChange", conn.calls[0].method)
			assert.False(t, ConfigurationRPCs[conn.calls[0].method], "a proposal must not call a direct write RPC")
			assert.Equal(t, token, conn.calls[0].token)
			assert.True(t, proto.Equal(tc.req, conn.calls[0].req), "request: got %v, want %v", conn.calls[0].req, tc.req)

			raw, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)
			assert.JSONEq(t, `{"proposal_id":77,"approval_url":"/help/setup/changes/77"}`, string(raw))
		})
	}
}

// A malformed proposal, a stray second change, or a kind naming a forbidden
// action is refused before reaching leaflab-api.
func TestSetupChangeTools_ProposeBoardChangeRefusesInvalidAndForbiddenKinds(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	cases := []struct {
		name     string
		args     string
		wantText string
	}{
		{
			name:     "missing kind",
			args:     `{"rename_board":{"board_id":3,"name":"new"}}`,
			wantText: "missing properties: [\"kind\"]",
		},
		{
			name:     "unknown kind",
			args:     `{"kind":"reassign_board_owner"}`,
			wantText: "unknown kind",
		},
		{
			name:     "kind missing its change",
			args:     `{"kind":"retire_sensor"}`,
			wantText: "kind retire_sensor requires the retire_sensor fields",
		},
		{
			name:     "two changes at once",
			args:     `{"kind":"retire_sensor","retire_sensor":{"sensor_id":4},"rename_board":{"board_id":3,"name":"new"}}`,
			wantText: "must carry only its own change",
		},
		{
			name:     "forbidden firmware action kind",
			args:     `{"kind":"import_firmware_release"}`,
			wantText: "unknown kind",
		},
		{
			name:     "forbidden credential action kind",
			args:     `{"kind":"create_repair_code"}`,
			wantText: "unknown kind",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &whagentClaimRecordingConn{}
			session, _ := newSetupChangeClaimSession(t, conn, true)

			res, text := toolRPCCallTool(t, session, toolProposeBoardChange, tc.args)
			assert.True(t, res.IsError)
			assert.Contains(t, text, tc.wantText)
			assert.Empty(t, conn.calls, "a refused proposal must not reach leaflab-api")
		})
	}
}

// When LeafLab refuses because the user's setup-agent setting is off, the
// refusal reaches the agent and says where to allow it.
func TestSetupChangeTools_ProposeBoardChangeRefusalSaysWhereToAllowIt(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	const settingOff = "the setup agent is not allowed to change your configuration; " +
		"turn on \"Allow the setup agent to change my configuration\" in LeafLab's Settings page (/settings)"

	// whagentClaimRecordingConn only merges responses; use toolRPCConn for the
	// API error path while still presenting a claim.
	captureWhagentClaimForwardedToken(t)
	key := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
	jwks := serveWhagentClaimJWKS(t, key.signer)
	token := key.mint(t, nil)
	apiConn := &toolRPCConn{err: status.Error(codes.PermissionDenied, settingOff)}
	handler := newWhagentClaimTestHandler(t, setupChangeClaimConfig(jwks.URL, true),
		leaflabapipb.NewLeafLabAPIClient(apiConn),
		&whagentClaimForbiddenVerifier{}, &whagentClaimForbiddenExchanger{})
	session := connectWriteGate(t, handler, token)

	res, text := toolRPCCallTool(t, session, toolProposeBoardChange,
		`{"kind":"rename_board","rename_board":{"board_id":3,"name":"new"}}`)
	assert.True(t, res.IsError)
	assert.Contains(t, text, "propose_board_change: PermissionDenied:")
	assert.Contains(t, text, "Allow the setup agent to change my configuration")
	assert.Contains(t, text, "/settings")
	assert.Nil(t, res.StructuredContent)
	require.Len(t, apiConn.calls, 1)
	assert.Equal(t, apiMethodPrefix+"ProposeSetupChange", apiConn.calls[0].method)

	t.Run("flag off API refusal points to LeafLab pages", func(t *testing.T) {
		apiConn := &toolRPCConn{err: status.Error(codes.PermissionDenied,
			"the setup agent is read-only; use LeafLab's pages instead")}
		handler := newWhagentClaimTestHandler(t, setupChangeClaimConfig(jwks.URL, true),
			leaflabapipb.NewLeafLabAPIClient(apiConn),
			&whagentClaimForbiddenVerifier{}, &whagentClaimForbiddenExchanger{})
		session := connectWriteGate(t, handler, token)
		res, text := toolRPCCallTool(t, session, toolProposeBoardChange,
			`{"kind":"retire_sensor","retire_sensor":{"sensor_id":4}}`)
		assert.True(t, res.IsError)
		assert.Contains(t, text, "use LeafLab's pages instead")
		require.Len(t, apiConn.calls, 1)
	})
}

// A response with no stored proposal is an explicit error, never a silent
// success.
func TestSetupChangeTools_ProposeBoardChangeRejectsMissingProposal(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	conn := &whagentClaimRecordingConn{responses: map[string]proto.Message{
		apiMethodPrefix + "ProposeSetupChange": &leaflabapipb.ProposeSetupChangeResponse{
			ApprovalUrl: "/help/setup/changes/0",
		},
	}}
	session, _ := newSetupChangeClaimSession(t, conn, true)

	res, text := toolRPCCallTool(t, session, toolProposeBoardChange,
		`{"kind":"retire_sensor","retire_sensor":{"sensor_id":4}}`)
	assert.True(t, res.IsError)
	assert.Contains(t, text, "LeafLab returned no proposal")
	assert.Nil(t, res.StructuredContent)
}

// The status tool reports awaiting approval, applied, waiting on the board, or
// refused with LeafLab's reason, and never reports a pending or waiting change
// as applied.
func TestSetupChangeTools_StatusReportsEachStateAndNeverPendingAsDone(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	cases := []struct {
		name       string
		proposal   *leaflabapipb.SetupChangeProposal
		wantStatus string
		wantReason string
		wantJSON   string
	}{
		{
			name: "pending awaits approval",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId: 77,
				State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
			},
			wantStatus: "awaiting_approval",
			wantJSON:   `{"proposal_id":77,"status":"awaiting_approval"}`,
		},
		{
			name: "approved waiting on board",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId: 77,
				State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED,
				Outcome:    leaflabapipb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_WAITING_ON_BOARD,
			},
			wantStatus: "waiting_on_board",
			wantJSON:   `{"proposal_id":77,"status":"waiting_on_board"}`,
		},
		{
			name: "approved with no outcome yet is not done",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId: 77,
				State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED,
			},
			wantStatus: "waiting_on_board",
			wantJSON:   `{"proposal_id":77,"status":"waiting_on_board"}`,
		},
		{
			name: "approved and applied",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId: 77,
				State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED,
				Outcome:    leaflabapipb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED,
			},
			wantStatus: "applied",
			wantJSON:   `{"proposal_id":77,"status":"applied"}`,
		},
		{
			name: "approved but refused with LeafLab's reason",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId:    77,
				State:         leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED,
				Outcome:       leaflabapipb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_REFUSED,
				RefusalReason: "the board rejected the address",
			},
			wantStatus: "refused",
			wantReason: "the board rejected the address",
			wantJSON:   `{"proposal_id":77,"status":"refused","refusal_reason":"the board rejected the address"}`,
		},
		{
			name: "refused proposal with reason",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId:    77,
				State:         leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED,
				RefusalReason: "the setup agent is not allowed to change your configuration",
			},
			wantStatus: "refused",
			wantReason: "the setup agent is not allowed to change your configuration",
			wantJSON:   `{"proposal_id":77,"status":"refused","refusal_reason":"the setup agent is not allowed to change your configuration"}`,
		},
		{
			name: "refused proposal without reason falls back",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId: 77,
				State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED,
			},
			wantStatus: "refused",
			wantReason: "LeafLab refused this change",
			wantJSON:   `{"proposal_id":77,"status":"refused","refusal_reason":"LeafLab refused this change"}`,
		},
		{
			name: "declined by owner",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId: 77,
				State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_DECLINED,
			},
			wantStatus: "refused",
			wantReason: "the owner declined this change",
			wantJSON:   `{"proposal_id":77,"status":"refused","refusal_reason":"the owner declined this change"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &whagentClaimRecordingConn{responses: map[string]proto.Message{
				apiMethodPrefix + "GetSetupChangeProposal": &leaflabapipb.GetSetupChangeProposalResponse{Proposal: tc.proposal},
			}}
			session, token := newSetupChangeClaimSession(t, conn, true)

			res, text := toolRPCCallTool(t, session, toolGetBoardChangeStatus, `{"proposal_id":77}`)
			require.False(t, res.IsError, text)

			require.Len(t, conn.calls, 1)
			assert.Equal(t, apiMethodPrefix+"GetSetupChangeProposal", conn.calls[0].method)
			assert.Equal(t, token, conn.calls[0].token)
			assert.True(t, proto.Equal(&leaflabapipb.GetSetupChangeProposalRequest{ProposalId: 77}, conn.calls[0].req))

			raw, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)
			assert.JSONEq(t, tc.wantJSON, string(raw))

			var out GetBoardChangeStatusOutput
			require.NoError(t, json.Unmarshal(raw, &out))
			assert.Equal(t, tc.wantStatus, out.Status)
			assert.Equal(t, tc.wantReason, out.RefusalReason)
			if tc.proposal.GetState() != leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED ||
				tc.proposal.GetOutcome() != leaflabapipb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED {
				assert.NotEqual(t, "applied", out.Status,
					"only an approved proposal with an applied outcome is reported applied")
			}
		})
	}
}

// A missing, unknown or unseen proposal is an explicit error.
func TestSetupChangeTools_StatusErrorsOnMissingOrUnknownProposal(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	t.Run("no proposal in response", func(t *testing.T) {
		conn := &whagentClaimRecordingConn{responses: map[string]proto.Message{
			apiMethodPrefix + "GetSetupChangeProposal": &leaflabapipb.GetSetupChangeProposalResponse{},
		}}
		session, _ := newSetupChangeClaimSession(t, conn, true)
		res, text := toolRPCCallTool(t, session, toolGetBoardChangeStatus, `{"proposal_id":77}`)
		assert.True(t, res.IsError)
		assert.Contains(t, text, "LeafLab returned no proposal")
	})
	t.Run("unknown state", func(t *testing.T) {
		conn := &whagentClaimRecordingConn{responses: map[string]proto.Message{
			apiMethodPrefix + "GetSetupChangeProposal": &leaflabapipb.GetSetupChangeProposalResponse{
				Proposal: &leaflabapipb.SetupChangeProposal{ProposalId: 77},
			},
		}}
		session, _ := newSetupChangeClaimSession(t, conn, true)
		res, text := toolRPCCallTool(t, session, toolGetBoardChangeStatus, `{"proposal_id":77}`)
		assert.True(t, res.IsError)
		assert.Contains(t, text, "proposal 77 has no known state")
	})
	t.Run("unseen proposal not found", func(t *testing.T) {
		conn := &toolRPCConn{err: status.Error(codes.NotFound, "setup change proposal 77 not found")}
		captureWhagentClaimForwardedToken(t)
		key := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
		jwks := serveWhagentClaimJWKS(t, key.signer)
		token := key.mint(t, nil)
		handler := newWhagentClaimTestHandler(t, setupChangeClaimConfig(jwks.URL, true),
			leaflabapipb.NewLeafLabAPIClient(conn),
			&whagentClaimForbiddenVerifier{}, &whagentClaimForbiddenExchanger{})
		session := connectWriteGate(t, handler, token)

		res, text := toolRPCCallTool(t, session, toolGetBoardChangeStatus, `{"proposal_id":77}`)
		assert.True(t, res.IsError)
		assert.Equal(t, "get_board_change_status: NotFound: setup change proposal 77 not found", text)
		assert.Nil(t, res.StructuredContent)
	})
}

// setupChangeSchemaPropertyNames collects every property key from a JSON
// schema value, at any depth.
func setupChangeSchemaPropertyNames(schema any) map[string]bool {
	names := map[string]bool{}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if props, ok := x["properties"].(map[string]any); ok {
				for k := range props {
					names[k] = true
				}
			}
			for _, val := range x {
				walk(val)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(schema)
	return names
}

// No setup-change tool schema accepts or returns a secret, code, firmware,
// ownership or credential action, and the only proposal kinds are the seven
// listed ones.
func TestSetupChangeTools_NoSecretsOrForbiddenActionsInSchemasOrOutputs(t *testing.T) {
	t.Setenv(envSetupAgentChangesEnabled, "true")
	registered := setupChangeToolNames(setupChangeRegisteredTools(t, true))
	forbiddenParts := map[string]bool{
		"password": true, "secret": true, "credential": true, "token": true,
		"code": true, "pin": true, "psk": true, "wifi": true, "sticker": true,
		"firmware": true, "owner": true, "ownership": true, "release": true,
		"enrol": true, "enrollment": true, "repair": true, "permission": true,
		"role": true, "admin": true,
	}

	for _, name := range setupChangeAllNames {
		tool, ok := registered[name]
		require.True(t, ok, "%s must be registered with the flag on", name)
		require.NotNil(t, tool.InputSchema, "%s must have an input schema", name)
		require.NotNil(t, tool.OutputSchema, "%s must have an output schema", name)
		for _, field := range []string{"input", "output"} {
			schema := tool.InputSchema
			if field == "output" {
				schema = tool.OutputSchema
			}
			for prop := range setupChangeSchemaPropertyNames(schema) {
				for _, part := range strings.Split(strings.ToLower(prop), "_") {
					assert.False(t, forbiddenParts[part],
						"%s %s field %q must not accept or return a secret, code, firmware, ownership or credential action",
						name, field, prop)
				}
			}
		}
	}

	assert.Equal(t, []string{
		"rename_board", "rename_sensor", "set_board_location", "place_sensor",
		"add_sensor_chip", "rewire_chip", "retire_sensor",
	}, setupChangeKinds)

	t.Run("get_board_configuration output names no forbidden field", func(t *testing.T) {
		conn := &whagentClaimRecordingConn{responses: map[string]proto.Message{
			apiMethodPrefix + "GetBoardDetail": &leaflabapipb.GetBoardDetailResponse{
				BoardId: 3, DeviceId: "dev-1", BoardName: "porch",
			},
		}}
		session, _ := newSetupChangeClaimSession(t, conn, true)
		res, text := toolRPCCallTool(t, session, toolGetBoardConfiguration, `{"board_id":3}`)
		require.False(t, res.IsError, text)
		raw, err := json.Marshal(res.StructuredContent)
		require.NoError(t, err)
		var decoded any
		require.NoError(t, json.Unmarshal(raw, &decoded))
		var check func(any)
		check = func(v any) {
			switch x := v.(type) {
			case map[string]any:
				for k, val := range x {
					for _, part := range strings.Split(strings.ToLower(k), "_") {
						assert.False(t, forbiddenParts[part], "output field %q must not name a forbidden action", k)
					}
					check(val)
				}
			case []any:
				for _, e := range x {
					check(e)
				}
			}
		}
		check(decoded)
	})

	t.Run("status output names no forbidden field", func(t *testing.T) {
		conn := &whagentClaimRecordingConn{responses: map[string]proto.Message{
			apiMethodPrefix + "GetSetupChangeProposal": &leaflabapipb.GetSetupChangeProposalResponse{
				Proposal: &leaflabapipb.SetupChangeProposal{
					ProposalId: 77,
					State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
				},
			},
		}}
		session, _ := newSetupChangeClaimSession(t, conn, true)
		res, text := toolRPCCallTool(t, session, toolGetBoardChangeStatus, `{"proposal_id":77}`)
		require.False(t, res.IsError, text)
		raw, err := json.Marshal(res.StructuredContent)
		require.NoError(t, err)
		var decoded any
		require.NoError(t, json.Unmarshal(raw, &decoded))
		var check func(any)
		check = func(v any) {
			switch x := v.(type) {
			case map[string]any:
				for k, val := range x {
					for _, part := range strings.Split(strings.ToLower(k), "_") {
						assert.False(t, forbiddenParts[part], "output field %q must not name a forbidden action", k)
					}
					check(val)
				}
			case []any:
				for _, e := range x {
					check(e)
				}
			}
		}
		check(decoded)
	})
}
