package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
)

type toolRPCCall struct {
	method string
	req    proto.Message
	token  string
}

// toolRPCConn stands in for the connection to leaflab-api under the real
// generated client, recording each call and answering with resp or err.
type toolRPCConn struct {
	grpc.ClientConnInterface

	mu    sync.Mutex
	calls []toolRPCCall
	resp  proto.Message
	err   error
}

func (c *toolRPCConn) Invoke(ctx context.Context, method string, args, reply any, _ ...grpc.CallOption) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	token, _ := ctx.Value(writeGateTokenKey{}).(string)
	c.calls = append(c.calls, toolRPCCall{method: method, req: proto.Clone(args.(proto.Message)), token: token})
	if c.err != nil {
		return c.err
	}
	if c.resp != nil {
		proto.Merge(reply.(proto.Message), c.resp)
	}
	return nil
}

const toolRPCCredential = "ll_opaque_credential"

// newToolRPCSession serves the production handler, with a grant exchange, to a
// caller presenting toolRPCCredential.
func newToolRPCSession(t *testing.T, conn *toolRPCConn, changeAccess bool) *mcp.ClientSession {
	t.Helper()
	orig := withUserToken
	withUserToken = func(ctx context.Context, token string) context.Context {
		return context.WithValue(ctx, writeGateTokenKey{}, token)
	}
	t.Cleanup(func() { withUserToken = orig })

	handler, err := NewMCPHandlerWithOptions(Config{}, leaflabapipb.NewLeafLabAPIClient(conn),
		&fakeTokenVerifier{caller: CallerIdentity{Identity: "owner-sub", Origin: apitoken.OriginSignIn, HasChangeAccess: changeAccess}},
		writeGateExchanger{})
	require.NoError(t, err)
	return connectWriteGate(t, handler, toolRPCCredential)
}

func toolRPCCallTool(t *testing.T, session *mcp.ClientSession, name, args string) (*mcp.CallToolResult, string) {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: json.RawMessage(args)})
	require.NoError(t, err)
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return res, text.String()
}

type toolRPCCase struct {
	tool, args, rpc string
	req, resp       proto.Message
	out             string
}

var toolRPCTime = timestamppb.New(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))

func toolRPCWriteCases() []toolRPCCase {
	enabled := false
	region := int64(9)
	mux := &configpb.MuxHop{MuxAddress: 112, MuxChannel: 3}
	cfg := &configpb.SensorConfig{
		MuxPath: []*configpb.MuxHop{mux}, I2CAddress: 68, Name: "air", Enabled: &enabled, PollIntervalMs: 500,
		SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE, ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, RegionId: 9,
	}
	const cfgArgs = `{"mux":[{"mux_address":112,"mux_channel":3}],"i2c_address":68,"name":"air","enabled":false,` +
		`"poll_interval_ms":500,"sensor_type":"temperature","chip_type":"sht3x","region_id":9}`
	return []toolRPCCase{
		{
			tool: "push_device_config", rpc: "PushDeviceConfig",
			args: `{"device_id":"dev-1","sensors":[` + cfgArgs + `],"identified_sensors":[{"sensor_id":4,"config":` + cfgArgs + `}],"retire_sensor_ids":[7,8]}`,
			req: &leaflabapipb.PushDeviceConfigRequest{
				DeviceId: "dev-1", Sensors: []*configpb.SensorConfig{cfg},
				IdentifiedSensors: []*leaflabapipb.IdentifiedSensor{{SensorId: 4, Config: cfg}},
				RetireSensorIds:   []int64{7, 8},
			},
			resp: &leaflabapipb.PushDeviceConfigResponse{Version: 12},
			out:  `{"version":12}`,
		},
		{
			tool: "add_sensor_chip", rpc: "AddSensorChip",
			args: `{"board_id":3,"chip_type":"sht3x","i2c_address":68,"mux":{"mux_address":112,"mux_channel":3},` +
				`"sensors":[{"sensor_type":"temperature","name":"t"},{"sensor_type":"humidity","name":"h"}],"retire_sensor_ids":[7]}`,
			req: &leaflabapipb.AddSensorChipRequest{
				BoardId: 3, ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 68, Mux: mux,
				Sensors: []*leaflabapipb.ChipSensorName{
					{SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE, Name: "t"},
					{SensorType: firmwarepb.SensorType_SENSOR_TYPE_HUMIDITY, Name: "h"},
				},
				RetireSensorIds: []int64{7},
			},
			resp: &leaflabapipb.AddSensorChipResponse{ChangeId: 21},
			out:  `{"change_id":21}`,
		},
		{
			tool: "rewire_chip", rpc: "RewireChip",
			args: `{"sensor_id":4,"i2c_address":69,"mux":{"mux_address":112,"mux_channel":3},"retire_sensor_ids":[7]}`,
			req:  &leaflabapipb.RewireChipRequest{SensorId: 4, I2CAddress: 69, Mux: mux, RetireSensorIds: []int64{7}},
			resp: &leaflabapipb.RewireChipResponse{ChangeId: 22},
			out:  `{"change_id":22}`,
		},
		{
			tool: "rename_board", rpc: "RenameBoard", args: `{"board_id":3,"name":"porch"}`,
			req: &leaflabapipb.RenameBoardRequest{BoardId: 3, Name: "porch"}, out: `{"ok":true}`,
		},
		{
			tool: "rename_sensor", rpc: "RenameSensor", args: `{"sensor_id":4,"name":"soil","retire_sensor_ids":[7]}`,
			req: &leaflabapipb.RenameSensorRequest{SensorId: 4, Name: "soil", RetireSensorIds: []int64{7}}, out: `{"ok":true}`,
		},
		{
			tool: "retire_sensor", rpc: "RetireSensor", args: `{"sensor_id":4}`,
			req: &leaflabapipb.RetireSensorRequest{SensorId: 4}, out: `{"ok":true}`,
		},
		{
			tool: "place_sensor", rpc: "PlaceSensor", args: `{"sensor_id":4,"region_id":9}`,
			req: &leaflabapipb.PlaceSensorRequest{SensorId: 4, RegionId: 9}, out: `{"ok":true}`,
		},
		{
			tool: "set_board_region", rpc: "SetBoardRegion", args: `{"board_id":3,"region_id":9}`,
			req: &leaflabapipb.SetBoardRegionRequest{BoardId: 3, RegionId: &region},
			resp: &leaflabapipb.SetBoardRegionResponse{
				BoardId: 3, RegionId: &region, RegionName: "Shed",
				Sensors: []*leaflabapipb.BoardSensorRegion{{SensorId: 4, SensorName: "soil", RegionId: &region, RegionName: "Shed"}},
			},
			out: `{"board_id":3,"region_id":9,"region_name":"Shed","sensors":[{"sensor_id":4,"sensor_name":"soil","region_id":9,"region_name":"Shed"}]}`,
		},
		{
			tool: "create_location", rpc: "CreateRegion", args: `{"name":"Shed","parent_region_id":2}`,
			req:  &leaflabapipb.CreateRegionRequest{Name: "Shed", ParentRegionId: 2},
			resp: &leaflabapipb.CreateRegionResponse{RegionId: 9}, out: `{"region_id":9}`,
		},
		{
			tool: "rename_location", rpc: "RenameRegion", args: `{"region_id":9,"name":"Barn"}`,
			req: &leaflabapipb.RenameRegionRequest{RegionId: 9, Name: "Barn"}, out: `{"ok":true}`,
		},
		{
			tool: "move_location", rpc: "ReparentRegion", args: `{"region_id":9,"parent_region_id":2}`,
			req: &leaflabapipb.ReparentRegionRequest{RegionId: 9, ParentRegionId: 2}, out: `{"ok":true}`,
		},
		{
			tool: "create_enrolment_code", rpc: "CreateEnrolmentCode", args: `{}`,
			req:  &leaflabapipb.CreateEnrolmentCodeRequest{},
			resp: &leaflabapipb.CreateEnrolmentCodeResponse{Code: "ENROL-1", CodeId: 31, ExpiresAt: toolRPCTime},
			out:  `{"code":"ENROL-1","code_id":31,"expires_at":"2026-05-01T12:00:00Z"}`,
		},
		{
			tool: "create_repair_code", rpc: "CreateRepairCode", args: `{"board_id":3}`,
			req:  &leaflabapipb.CreateRepairCodeRequest{BoardId: 3},
			resp: &leaflabapipb.CreateRepairCodeResponse{Code: "REPAIR-1", CodeId: 32, ExpiresAt: toolRPCTime},
			out:  `{"code":"REPAIR-1","code_id":32,"expires_at":"2026-05-01T12:00:00Z"}`,
		},
	}
}

func toolRPCReadCases() []toolRPCCase {
	region := int64(9)
	address := uint32(68)
	board := int64(3)
	sensor := int64(4)
	mux := &configpb.MuxHop{MuxAddress: 112, MuxChannel: 3}
	change := &leaflabapipb.SensorChange{
		ChangeId: 21, BoardId: 3, Kind: leaflabapipb.SensorChangeKind_SENSOR_CHANGE_KIND_ADD,
		ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 68, Mux: mux,
		Sensors:     []*leaflabapipb.ChangeSensor{{SensorId: &sensor, SensorType: firmwarepb.SensorType_SENSOR_TYPE_HUMIDITY, Name: "h"}},
		SubmittedAt: toolRPCTime, Status: leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_REJECTED,
		RejectionReason: "bus error", BoardOffline: true, Superseded: true,
	}
	const changeOut = `{"change_id":21,"board_id":3,"kind":"add","chip_type":"sht3x","i2c_address":68,"i2c_address_hex":"0x44",` +
		`"mux":{"mux_address":112,"mux_channel":3},"sensors":[{"sensor_id":4,"sensor_type":"humidity","name":"h"}],` +
		`"submitted_at":"2026-05-01T12:00:00Z","status":"rejected","rejection_reason":"bus error","board_offline":true,"superseded":true}`
	return []toolRPCCase{
		{
			tool: "list_boards", rpc: "ListBoardsWithState", args: `{}`,
			req: &leaflabapipb.ListBoardsWithStateRequest{},
			resp: &leaflabapipb.ListBoardsWithStateResponse{Boards: []*leaflabapipb.BoardWithState{{
				BoardId: 3, DeviceId: "dev-1", BoardName: "porch", Online: true,
				ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING, LastReadingAt: toolRPCTime,
				RecordedRegionId: &region, RecordedRegionName: "Shed",
			}}},
			out: `{"boards":[{"board_id":3,"device_id":"dev-1","name":"porch","online":true,"reporting_state":"reporting",` +
				`"last_reading_at":"2026-05-01T12:00:00Z","region_id":9,"region_name":"Shed"}]}`,
		},
		{
			tool: "get_board", rpc: "GetBoardDetail", args: `{"board_id":3}`,
			req: &leaflabapipb.GetBoardDetailRequest{BoardId: 3},
			resp: &leaflabapipb.GetBoardDetailResponse{
				BoardId: 3, DeviceId: "dev-1", BoardName: "porch", Online: true, RecordedRegionId: &region, RecordedRegionName: "Shed",
				Sensors: []*leaflabapipb.SensorDetail{{
					SensorId: 4, SensorName: "h", SensorTypeName: "humidity", Unit: "%RH", ChipType: configpb.ChipType_CHIP_TYPE_SHT3X,
					I2CAddress: &address, MuxPath: []*configpb.MuxHop{mux}, RegionId: &region, RegionName: "Shed",
					ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_STALE,
					State:          leaflabapipb.SensorState_SENSOR_STATE_INACTIVE, LastHeard: toolRPCTime,
				}},
			},
			out: `{"board_id":3,"device_id":"dev-1","name":"porch","online":true,"region_id":9,"region_name":"Shed","sensors":[` +
				`{"sensor_id":4,"name":"h","sensor_type":"humidity","unit":"%RH","chip_type":"sht3x","i2c_address":68,"i2c_address_hex":"0x44",` +
				`"mux":[{"mux_address":112,"mux_channel":3}],"region_id":9,"region_name":"Shed","reporting_state":"stale",` +
				`"state":"inactive","last_heard_at":"2026-05-01T12:00:00Z","disabled":false}]}`,
		},
		{
			tool: "list_shares", rpc: "ListShares", args: `{}`,
			req: &leaflabapipb.ListSharesRequest{},
			resp: &leaflabapipb.ListSharesResponse{
				SharedWithMe: []*leaflabapipb.SharedWithMeShare{{
					BoardShareId: 11, BoardId: 3, BoardName: "porch", OwnerDisplayName: "Alice", ViewOnly: true, Since: toolRPCTime,
				}},
				SharedByMe: []*leaflabapipb.SharedByMeShare{{
					BoardShareId: 12, BoardId: 4, BoardName: "shed", RecipientDisplayName: "Bob", ViewOnly: true, Since: toolRPCTime,
				}},
			},
			out: `{"shared_with_me":[{"board_share_id":11,"board_id":3,"board_name":"porch","owner_display_name":"Alice","view_only":true,"since":"2026-05-01T12:00:00Z"}],` +
				`"shared_by_me":[{"board_share_id":12,"board_id":4,"board_name":"shed","recipient_display_name":"Bob","view_only":true,"since":"2026-05-01T12:00:00Z"}]}`,
		},
		{
			tool: "list_chip_types", rpc: "ListChipTypes", args: `{}`,
			req: &leaflabapipb.ListChipTypesRequest{},
			resp: &leaflabapipb.ListChipTypesResponse{ChipTypes: []*leaflabapipb.ChipTypeInfo{{
				ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, Name: "SHT3x", Description: "temp and humidity",
				Measurements: []*leaflabapipb.ChipMeasurement{{SensorType: firmwarepb.SensorType_SENSOR_TYPE_HUMIDITY, Unit: "%RH"}},
				Addresses:    []*leaflabapipb.ChipAddress{{I2CAddress: 68, IsDefault: true, AddrConfig: "ADDR low"}},
			}}},
			out: `{"chip_types":[{"chip_type":"sht3x","name":"SHT3x","description":"temp and humidity",` +
				`"measurements":[{"sensor_type":"humidity","unit":"%RH"}],` +
				`"addresses":[{"i2c_address":68,"i2c_address_hex":"0x44","is_default":true,"wiring":"ADDR low"}]}]}`,
		},
		{
			tool: "list_sensor_changes", rpc: "ListSensorChanges", args: `{"board_id":3}`,
			req:  &leaflabapipb.ListSensorChangesRequest{BoardId: board},
			resp: &leaflabapipb.ListSensorChangesResponse{Changes: []*leaflabapipb.SensorChange{change}},
			out:  `{"changes":[` + changeOut + `]}`,
		},
		{
			tool: "get_sensor_change", rpc: "GetSensorChange", args: `{"change_id":21}`,
			req:  &leaflabapipb.GetSensorChangeRequest{ChangeId: 21},
			resp: &leaflabapipb.GetSensorChangeResponse{Change: change},
			out:  changeOut,
		},
		{
			tool: "get_sensor_wiring_history", rpc: "GetSensorWiringHistory", args: `{"sensor_id":4}`,
			req: &leaflabapipb.GetSensorWiringHistoryRequest{SensorId: 4},
			resp: &leaflabapipb.GetSensorWiringHistoryResponse{Periods: []*leaflabapipb.WiringPeriod{
				{I2CAddress: &address, MuxPath: []*configpb.MuxHop{mux}, ValidFrom: toolRPCTime},
			}},
			out: `{"periods":[{"i2c_address":68,"i2c_address_hex":"0x44","mux":[{"mux_address":112,"mux_channel":3}],"valid_from":"2026-05-01T12:00:00Z"}]}`,
		},
		{
			tool: "get_enrolment_code_status", rpc: "GetEnrolmentCodeStatus", args: `{"code_id":31}`,
			req: &leaflabapipb.GetEnrolmentCodeStatusRequest{CodeId: 31},
			resp: &leaflabapipb.GetEnrolmentCodeStatusResponse{
				State: leaflabapipb.EnrolmentCodeState_ENROLMENT_CODE_STATE_USED, BoardId: &board, DeviceId: "dev-1",
				ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_NEVER_REPORTED,
			},
			out: `{"state":"used","board_id":3,"device_id":"dev-1","reporting_state":"never_reported"}`,
		},
	}
}

// Each tool makes exactly its one RPC with the caller's own credential, never
// the grant token, and maps the request and response fields.
func TestTools_CallTheirRPCWithCredential(t *testing.T) {
	writes, reads := toolRPCWriteCases(), toolRPCReadCases()
	for _, tc := range slices.Concat(writes, reads) {
		t.Run(tc.tool, func(t *testing.T) {
			conn := &toolRPCConn{resp: tc.resp}
			// Reads must work for a read-only credential.
			session := newToolRPCSession(t, conn, slices.ContainsFunc(writes, func(w toolRPCCase) bool { return w.tool == tc.tool }))

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			require.False(t, res.IsError, text)
			require.Len(t, conn.calls, 1)
			assert.Equal(t, apiMethodPrefix+tc.rpc, conn.calls[0].method)
			assert.Equal(t, toolRPCCredential, conn.calls[0].token)
			assert.True(t, proto.Equal(tc.req, conn.calls[0].req), "request: got %v, want %v", conn.calls[0].req, tc.req)
			out, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)
			assert.JSONEq(t, tc.out, string(out))
		})
	}

	// The tables cover every tool apart from the reading tools, and each write
	// tool's declared RPC is the one it was seen to call.
	listed, err := newToolRPCSession(t, &toolRPCConn{}, false).ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)
	want := map[string]string{}
	for _, tc := range writes {
		want[tc.tool] = fmt.Sprint([]any{apiMethodPrefix + tc.rpc})
	}
	for _, tc := range reads {
		want[tc.tool] = ""
	}
	got := map[string]string{}
	for _, tool := range listed.Tools {
		if slices.Contains([]string{
			"find_locations", "find_sensors", "reading_summary", "reading_series",
			"list_board_types", "get_board_description", "get_wiring", "troubleshoot_board",
			"diagnose_board", "plan_mux_wiring",
		}, tool.Name) {
			continue
		}
		got[tool.Name] = ""
		if rpcs, ok := tool.Meta[writeRPCsMetaKey]; ok {
			got[tool.Name] = fmt.Sprint(rpcs)
		}
	}
	assert.Equal(t, want, got)
}

func TestTools_ReadOnlyCredentialRefusedOnEveryWrite(t *testing.T) {
	conn := &toolRPCConn{}
	session := newToolRPCSession(t, conn, false)
	for _, tc := range toolRPCWriteCases() {
		res, text := toolRPCCallTool(t, session, tc.tool, tc.args)
		assert.True(t, res.IsError, tc.tool)
		assert.Equal(t, noChangeAccessMsg, text, tc.tool)
	}
	assert.Empty(t, conn.calls, "a refused write must not reach leaflab-api")
}

func TestTools_EnrolmentCodesStayOutOfSpansAndLogs(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	var logs bytes.Buffer
	prevTP, prevLog := otel.GetTracerProvider(), slog.Default()
	otel.SetTracerProvider(tp)
	// The handler takes its logger from the default when it is built.
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		slog.SetDefault(prevLog)
		_ = tp.Shutdown(context.Background())
	})

	for _, tc := range toolRPCWriteCases() {
		code, ok := tc.resp.(interface{ GetCode() string })
		if !ok {
			continue
		}
		t.Run(tc.tool, func(t *testing.T) {
			exporter.Reset()
			logs.Reset()
			session := newToolRPCSession(t, &toolRPCConn{resp: tc.resp}, true)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)
			require.False(t, res.IsError, text)
			require.Contains(t, text, code.GetCode(), "the caller gets the code")
			// Ending the session and server flushes the spans.
			require.NoError(t, session.Close())

			assert.Contains(t, logs.String(), tc.tool, "the call was logged")
			assert.NotContains(t, logs.String(), code.GetCode())
			var toolSpan bool
			for _, span := range exporter.GetSpans() {
				toolSpan = toolSpan || span.Name == "mcp.tool/"+tc.tool
				assert.NotContains(t, fmt.Sprintf("%+v", span), code.GetCode())
				for _, a := range span.Attributes {
					assert.NotContains(t, a.Value.Emit(), code.GetCode())
				}
				for _, e := range span.Events {
					for _, a := range e.Attributes {
						assert.NotContains(t, a.Value.Emit(), code.GetCode())
					}
				}
			}
			assert.True(t, toolSpan, "the call was traced")
		})
	}
}

// A leaflab-api refusal reaches the agent with its code, message, reason and
// the sensors it needs consent to retire.
func TestTools_RefusalsSurvive(t *testing.T) {
	st, err := status.New(codes.FailedPrecondition, "name is held").WithDetails(
		&errdetails.ErrorInfo{Reason: "NAME_HELD"},
		&leaflabapipb.RetireConsentRequired{Sensors: []*leaflabapipb.SensorToRetire{
			{SensorId: 7, Name: "old-temp", Need: "name"},
			{SensorId: 8, Name: "old-hum", Need: "capacity"},
		}})
	require.NoError(t, err)

	for _, tc := range slices.Concat(toolRPCWriteCases(), toolRPCReadCases()) {
		t.Run(tc.tool, func(t *testing.T) {
			session := newToolRPCSession(t, &toolRPCConn{err: st.Err()}, true)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			assert.True(t, res.IsError)
			assert.Equal(t, tc.tool+": FailedPrecondition: name is held (reason NAME_HELD); to agree, resubmit with these in retire_sensor_ids:"+
				` 7 "old-temp" (needs its name) 8 "old-hum" (needs its capacity)`, text)
		})
	}
}
