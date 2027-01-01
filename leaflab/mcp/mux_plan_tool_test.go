package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/boards"
)

func muxPlanWiringOutputOf(t *testing.T, res *mcp.CallToolResult) PlanMuxWiringOutput {
	t.Helper()
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var out PlanMuxWiringOutput
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func muxPlanSensorDetail(id int64, name string, chip configpb.ChipType, addr uint32, muxChannel int) *leaflabapipb.SensorDetail {
	s := &leaflabapipb.SensorDetail{
		SensorId: id, SensorName: name, ChipType: chip,
		I2CAddress: &addr, State: leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
	}
	if muxChannel >= 0 {
		s.MuxPath = []*configpb.MuxHop{{MuxAddress: 0x70, MuxChannel: uint32(muxChannel)}}
	}
	return s
}

// A claim/read-only caller plans around GetBoardDetail with its own credential
// and only the single read RPC, mapping the board's current sensors through.
func TestMuxPlanWiring_PlansAroundBoardDetailWithReadOnlyCredential(t *testing.T) {
	conn := &toolRPCConn{resp: &leaflabapipb.GetBoardDetailResponse{
		BoardId: 3,
		Sensors: []*leaflabapipb.SensorDetail{
			muxPlanSensorDetail(4, "air", configpb.ChipType_CHIP_TYPE_SHT3X, 0x44, 0),
			muxPlanSensorDetail(5, "light", configpb.ChipType_CHIP_TYPE_BH1750, 0x23, 1),
		},
	}}
	session := newToolRPCSession(t, conn, false)

	res, text := toolRPCCallTool(t, session, "plan_mux_wiring",
		`{"board_id":3,"board_type":"elegoo_esp32","parts":["SHT31-D","BH1750"]}`)
	require.False(t, res.IsError, text)

	require.Len(t, conn.calls, 1, "planning must read the board with only GetBoardDetail")
	assert.Equal(t, apiMethodPrefix+"GetBoardDetail", conn.calls[0].method)
	assert.Equal(t, toolRPCCredential, conn.calls[0].token)
	assert.True(t, proto.Equal(&leaflabapipb.GetBoardDetailRequest{BoardId: 3}, conn.calls[0].req))

	out := muxPlanWiringOutputOf(t, res)
	assert.Equal(t, int64(3), out.BoardID)
	assert.Equal(t, "elegoo_esp32", out.BoardType)
	require.NotNil(t, out.Plan.Mux)
	assert.Equal(t, uint32(0x70), out.Plan.Mux.Address)
	assert.Equal(t, "0x70", out.Plan.Mux.AddressHex)
	require.NotNil(t, out.Plan.Mux.Wiring, "the plan must include the multiplexer connections")
	assert.Equal(t, boards.MuxPart, out.Plan.Mux.Wiring.Part)
	assert.Contains(t, strings.ToLower(out.Plan.UnplugFirst), "unplug")

	require.Len(t, out.Plan.Placements, 2)
	for _, p := range out.Plan.Placements {
		assert.NotEmpty(t, p.Position)
		require.NotEmpty(t, p.MuxPath)
		assert.Equal(t, uint32(0x70), p.MuxPath[0].MuxAddress)
		require.NotNil(t, p.Wiring)
		assert.NotEmpty(t, p.Wiring.Pins)
	}
	assert.Equal(t, "SHT31-D", out.Plan.Placements[0].Part)
	assert.NotEqual(t, "channel 0", out.Plan.Placements[0].Position,
		"channel 0 already has a sensor at 0x44")
	assert.Equal(t, "BH1750", out.Plan.Placements[1].Part)
	assert.NotEqual(t, "channel 1", out.Plan.Placements[1].Position,
		"channel 1 already has a sensor at 0x23")
	assert.Empty(t, out.Plan.Moved)
	assert.Empty(t, out.Plan.Retired)
}

// Sensors on the board's root bus are mapped from the board detail without a
// mux path, so the plan moves the whole root-bus chip together and names what
// happens to its reading history.
func TestMuxPlanWiring_MovedRootBusSensorsCarryHistoryNote(t *testing.T) {
	sensors := []*leaflabapipb.SensorDetail{
		muxPlanSensorDetail(10, "temp", configpb.ChipType_CHIP_TYPE_BH1750, 0x23, -1),
		muxPlanSensorDetail(11, "humid", configpb.ChipType_CHIP_TYPE_BH1750, 0x23, -1),
	}
	for ch := 0; ch < 8; ch++ {
		sensors = append(sensors, muxPlanSensorDetail(int64(400+ch), fmt.Sprintf("light-%d", ch),
			configpb.ChipType_CHIP_TYPE_BH1750, 0x5C, ch))
	}
	conn := &toolRPCConn{resp: &leaflabapipb.GetBoardDetailResponse{BoardId: 3, Sensors: sensors}}
	session := newToolRPCSession(t, conn, false)

	res, text := toolRPCCallTool(t, session, "plan_mux_wiring",
		`{"board_id":3,"board_type":"elegoo_esp32","parts":["BH1750"]}`)
	require.False(t, res.IsError, text)
	out := muxPlanWiringOutputOf(t, res)

	require.Len(t, out.Plan.Moved, 2)
	var movedIDs []int64
	for _, m := range out.Plan.Moved {
		movedIDs = append(movedIDs, m.SensorID)
		assert.Equal(t, "main bus", m.FromPosition)
		assert.Equal(t, "channel 0", m.ToPosition)
		assert.NotEmpty(t, m.HistoryNote)
		assert.Contains(t, strings.ToLower(m.HistoryNote), "reading")
	}
	assert.ElementsMatch(t, []int64{10, 11}, movedIDs)
	require.Len(t, out.Plan.Placements, 1)
	assert.Equal(t, uint32(0x23), out.Plan.Placements[0].I2CAddress)
	assert.Equal(t, "channel 1", out.Plan.Placements[0].Position)
}

// A disabled sensor reported by the board is quiet, so the plan retires it
// when every position at the address is taken and names the history outcome.
func TestMuxPlanWiring_RetiresQuietSensorFromBoardDetail(t *testing.T) {
	var sensors []*leaflabapipb.SensorDetail
	for ch := 0; ch < 8; ch++ {
		s := muxPlanSensorDetail(int64(200+ch), fmt.Sprintf("air-%d", ch),
			configpb.ChipType_CHIP_TYPE_BH1750, 0x23, ch)
		if ch == 0 {
			s.SensorName = "old light"
			s.Disabled = true
		}
		sensors = append(sensors, s)
	}
	for ch := 0; ch < 8; ch++ {
		sensors = append(sensors, muxPlanSensorDetail(int64(300+ch), fmt.Sprintf("fresh-%d", ch),
			configpb.ChipType_CHIP_TYPE_BH1750, 0x5C, ch))
	}
	conn := &toolRPCConn{resp: &leaflabapipb.GetBoardDetailResponse{BoardId: 3, Sensors: sensors}}
	session := newToolRPCSession(t, conn, false)

	res, text := toolRPCCallTool(t, session, "plan_mux_wiring",
		`{"board_id":3,"board_type":"elegoo_esp32","parts":["BH1750"]}`)
	require.False(t, res.IsError, text)
	out := muxPlanWiringOutputOf(t, res)

	require.Len(t, out.Plan.Retired, 1)
	assert.Equal(t, int64(200), out.Plan.Retired[0].SensorID)
	assert.Equal(t, "old light", out.Plan.Retired[0].Name)
	assert.Contains(t, strings.ToLower(out.Plan.Retired[0].HistoryNote), "reading")
	require.Len(t, out.Plan.Placements, 1)
	assert.Equal(t, "channel 0", out.Plan.Placements[0].Position)
	assert.Equal(t, uint32(0x23), out.Plan.Placements[0].I2CAddress)
	assert.Empty(t, out.Plan.Moved)
}

// Missing or malformed inputs and an unsupported board type are refused before
// any board read RPC is attempted.
func TestMuxPlanWiring_InputValidationAndUnsupportedBoardTypeBeforeRPC(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     string
		wantText string
	}{
		{name: "missing board_id", args: `{}`, wantText: "missing properties"},
		{name: "missing board_type", args: `{"board_id":3}`, wantText: "missing properties"},
		{name: "missing parts", args: `{"board_id":3,"board_type":"elegoo_esp32"}`, wantText: "missing properties"},
		{name: "zero board_id", args: `{"board_id":0,"board_type":"elegoo_esp32","parts":["SHT31-D"]}`,
			wantText: "board_id is required"},
		{name: "blank board_type", args: `{"board_id":3,"board_type":"","parts":["SHT31-D"]}`,
			wantText: "board_type is required"},
		{name: "empty parts", args: `{"board_id":3,"board_type":"elegoo_esp32","parts":[]}`, wantText: "parts is required"},
		{name: "blank part", args: `{"board_id":3,"board_type":"elegoo_esp32","parts":["SHT31-D"," "]}`,
			wantText: "each part needs a name"},
		{name: "unsupported board type",
			args:     `{"board_id":3,"board_type":"unsupported_board","parts":["SHT31-D"]}`,
			wantText: "unsupported board type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &toolRPCConn{}
			session := newToolRPCSession(t, conn, false)

			res, text := toolRPCCallTool(t, session, "plan_mux_wiring", tc.args)

			require.True(t, res.IsError)
			assert.Contains(t, strings.ToLower(text), tc.wantText)
			assert.Empty(t, conn.calls, "input refusal must not reach leaflab-api")
			assert.Nil(t, res.StructuredContent)
		})
	}
}

func TestMuxPlanWiring_UnseenBoardIsNotFound(t *testing.T) {
	conn := &toolRPCConn{err: status.Error(codes.NotFound, "board 42 not found")}
	session := newToolRPCSession(t, conn, false)

	res, text := toolRPCCallTool(t, session, "plan_mux_wiring",
		`{"board_id":42,"board_type":"elegoo_esp32","parts":["SHT31-D"]}`)

	assert.True(t, res.IsError)
	assert.Equal(t, "plan_mux_wiring: NotFound: board 42 not found", text)
	assert.Nil(t, res.StructuredContent, "a not-found board must not look like an empty board")
	require.Len(t, conn.calls, 1)
	assert.Equal(t, apiMethodPrefix+"GetBoardDetail", conn.calls[0].method)
	assert.True(t, proto.Equal(&leaflabapipb.GetBoardDetailRequest{BoardId: 42}, conn.calls[0].req))
}

func TestMuxPlanWiring_UnknownPartGetsNoPinAssignments(t *testing.T) {
	conn := &toolRPCConn{resp: &leaflabapipb.GetBoardDetailResponse{BoardId: 3}}
	session := newToolRPCSession(t, conn, false)

	res, text := toolRPCCallTool(t, session, "plan_mux_wiring",
		`{"board_id":3,"board_type":"elegoo_esp32","parts":["Mystery Sensor"]}`)
	require.False(t, res.IsError, text)
	out := muxPlanWiringOutputOf(t, res)

	require.Len(t, out.Plan.Placements, 1)
	p := out.Plan.Placements[0]
	assert.Equal(t, "Mystery Sensor", p.Part)
	assert.Nil(t, p.Wiring)
	assert.Equal(t, boards.NoWiringAnswer, p.WiringAnswer)
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	lower := strings.ToLower(string(raw))
	assert.NotContains(t, lower, `"pins"`)
	assert.NotContains(t, lower, "gpio")
	assert.Contains(t, strings.ToLower(strings.Join(out.Plan.Notes, " ")), "no wiring")

	knownConn := &toolRPCConn{resp: &leaflabapipb.GetBoardDetailResponse{BoardId: 3}}
	knownSession := newToolRPCSession(t, knownConn, false)
	knownRes, knownText := toolRPCCallTool(t, knownSession, "plan_mux_wiring",
		`{"board_id":3,"board_type":"elegoo_esp32","parts":["SHT31-D"]}`)
	require.False(t, knownRes.IsError, knownText)
	known := muxPlanWiringOutputOf(t, knownRes)
	require.Len(t, known.Plan.Placements, 1)
	require.NotNil(t, known.Plan.Placements[0].Wiring)
	assert.NotEmpty(t, known.Plan.Placements[0].Wiring.Pins)
}

func TestMuxPlanWiring_IsListedAsReadOnlyToolWithOnlyPlanInputs(t *testing.T) {
	session := newToolRPCSession(t, &toolRPCConn{}, false)
	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)

	var tool *mcp.Tool
	for _, candidate := range listed.Tools {
		if candidate.Name == "plan_mux_wiring" {
			tool = candidate
			break
		}
	}
	require.NotNil(t, tool, "plan_mux_wiring must be listed")

	require.NotNil(t, tool.Annotations)
	assert.True(t, tool.Annotations.ReadOnlyHint, "plan_mux_wiring must be marked read-only")
	_, hasWriteRPCs := tool.Meta[writeRPCsMetaKey]
	assert.False(t, hasWriteRPCs, "a read tool declares no write RPCs")
	lowerDesc := strings.ToLower(tool.Description)
	assert.Contains(t, lowerDesc, "multiplexer")
	assert.Contains(t, lowerDesc, "unplug")

	schema, ok := tool.InputSchema.(map[string]any)
	require.True(t, ok, "input schema client view must be an object")
	props, ok := schema["properties"].(map[string]any)
	require.True(t, ok, "input schema must list properties")
	var names []string
	for name := range props {
		names = append(names, name)
	}
	assert.ElementsMatch(t, []string{"board_id", "board_type", "parts"}, names,
		"the plan tool accepts only the board, its type and the requested parts")
}
