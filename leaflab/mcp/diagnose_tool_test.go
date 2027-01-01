package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

func diagnoseBoardTime(hour, minute int) *timestamppb.Timestamp {
	return timestamppb.New(time.Date(2026, 5, 1, hour, minute, 0, 0, time.UTC))
}

func newDiagnoseBoardClaimSession(t *testing.T, conn *whagentClaimRecordingConn) (*mcp.ClientSession, string) {
	t.Helper()
	captureWhagentClaimForwardedToken(t)
	key := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
	jwks := serveWhagentClaimJWKS(t, key.signer)
	token := key.mint(t, nil)
	handler := newWhagentClaimTestHandler(t, whagentClaimTestConfig(jwks.URL),
		leaflabapipb.NewLeafLabAPIClient(conn),
		&whagentClaimForbiddenVerifier{}, &whagentClaimForbiddenExchanger{})
	return connectWriteGate(t, handler, token), token
}

func diagnoseBoardFullResponses() map[string]proto.Message {
	return map[string]proto.Message{
		apiMethodPrefix + "GetBoardDetail": &leaflabapipb.GetBoardDetailResponse{
			BoardId: 3, DeviceId: "dev-1", BoardName: "porch", Online: true,
			Sensors: []*leaflabapipb.SensorDetail{
				{
					SensorId: 4, SensorName: "air", SensorTypeName: "temperature",
					ChipType:       configpb.ChipType_CHIP_TYPE_SHT3X,
					State:          leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
					ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING,
					LastHeard:      diagnoseBoardTime(12, 10),
				},
				{
					SensorId: 5, SensorName: "old", SensorTypeName: "humidity",
					ChipType:       configpb.ChipType_CHIP_TYPE_SHT3X,
					State:          leaflabapipb.SensorState_SENSOR_STATE_RETIRED,
					ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_NEVER_REPORTED,
					Disabled:       true,
				},
			},
		},
		apiMethodPrefix + "GetBoardFirmwareStatus": &leaflabapipb.GetBoardFirmwareStatusResponse{
			Reported: true, RunningBuild: 1234,
			LastUpdateResult: "rolled_back", LastUpdateReason: "image too big",
			ReportedAt: diagnoseBoardTime(12, 0), LastConnectAt: diagnoseBoardTime(12, 5),
		},
		apiMethodPrefix + "ListBoardsWithState": &leaflabapipb.ListBoardsWithStateResponse{
			Boards: []*leaflabapipb.BoardWithState{{
				BoardId: 3, DeviceId: "dev-1", BoardName: "porch", Online: true,
				ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING,
				LastReadingAt:  diagnoseBoardTime(12, 10),
			}},
		},
		apiMethodPrefix + "ListSensorChanges": &leaflabapipb.ListSensorChangesResponse{
			Changes: []*leaflabapipb.SensorChange{
				{
					ChangeId: 21, BoardId: 3, Kind: leaflabapipb.SensorChangeKind_SENSOR_CHANGE_KIND_ADD,
					ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, Status: leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_WAITING,
					SubmittedAt: diagnoseBoardTime(11, 0),
				},
				{
					ChangeId: 22, BoardId: 3, Kind: leaflabapipb.SensorChangeKind_SENSOR_CHANGE_KIND_REWIRE,
					ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, Status: leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_REJECTED,
					SubmittedAt: diagnoseBoardTime(11, 5), RejectionReason: "bus error",
				},
				{
					ChangeId: 23, BoardId: 3, Kind: leaflabapipb.SensorChangeKind_SENSOR_CHANGE_KIND_ADD,
					ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, Status: leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_LIVE,
					SubmittedAt: diagnoseBoardTime(11, 10),
				},
			},
		},
	}
}

// A whagent claim caller gets every fact diagnose_board composes, using the
// claim credential for each of the four read RPCs, and only pending or
// refused changes with their reasons.
func TestDiagnoseBoard_ClaimCallerGetsEveryFact(t *testing.T) {
	conn := &whagentClaimRecordingConn{responses: diagnoseBoardFullResponses()}
	session, token := newDiagnoseBoardClaimSession(t, conn)

	res, text := toolRPCCallTool(t, session, "diagnose_board", `{"board_id":3}`)
	require.False(t, res.IsError, text)

	require.Len(t, conn.calls, 4)
	methods := make([]string, 0, len(conn.calls))
	byMethod := map[string]toolRPCCall{}
	for _, call := range conn.calls {
		assert.Equal(t, token, call.token, "method %s must use the claim credential", call.method)
		methods = append(methods, call.method)
		byMethod[call.method] = call
	}
	slices.Sort(methods)
	assert.Equal(t, []string{
		apiMethodPrefix + "GetBoardDetail",
		apiMethodPrefix + "GetBoardFirmwareStatus",
		apiMethodPrefix + "ListBoardsWithState",
		apiMethodPrefix + "ListSensorChanges",
	}, methods)
	assert.True(t, proto.Equal(&leaflabapipb.GetBoardDetailRequest{BoardId: 3},
		byMethod[apiMethodPrefix+"GetBoardDetail"].req))
	assert.True(t, proto.Equal(&leaflabapipb.GetBoardFirmwareStatusRequest{BoardId: 3},
		byMethod[apiMethodPrefix+"GetBoardFirmwareStatus"].req))
	assert.True(t, proto.Equal(&leaflabapipb.ListBoardsWithStateRequest{},
		byMethod[apiMethodPrefix+"ListBoardsWithState"].req))
	assert.True(t, proto.Equal(&leaflabapipb.ListSensorChangesRequest{BoardId: 3},
		byMethod[apiMethodPrefix+"ListSensorChanges"].req))

	out, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"board_id":3,"device_id":"dev-1","name":"porch",
		"online":"yes","last_heard_from":"2026-05-01T12:10:00Z",
		"running_build":"1234","latest_update_result":"rolled_back","latest_update_reason":"image too big",
		"sensors":[
			{"sensor_id":4,"name":"air","sensor_type":"temperature","chip_type":"sht3x",
			 "state":"active","reporting_state":"reporting","last_reading_at":"2026-05-01T12:10:00Z","disabled":"no"},
			{"sensor_id":5,"name":"old","sensor_type":"humidity","chip_type":"sht3x",
			 "state":"retired","reporting_state":"never_reported","last_reading_at":"unavailable","disabled":"yes"}
		],
		"changes":[
			{"change_id":21,"kind":"add","chip_type":"sht3x","status":"waiting",
			 "reason":"unavailable","submitted_at":"2026-05-01T11:00:00Z"},
			{"change_id":22,"kind":"rewire","chip_type":"sht3x","status":"rejected",
			 "reason":"bus error","submitted_at":"2026-05-01T11:05:00Z"}
		]
	}`, string(out))
}

// A fact LeafLab has not recorded is unavailable, never zero or omitted.
func TestDiagnoseBoard_UnreportedFactsAreUnavailable(t *testing.T) {
	conn := &whagentClaimRecordingConn{responses: map[string]proto.Message{
		apiMethodPrefix + "GetBoardDetail": &leaflabapipb.GetBoardDetailResponse{
			BoardId: 3, DeviceId: "dev-1", BoardName: "porch",
			Sensors: []*leaflabapipb.SensorDetail{{
				SensorId: 4, SensorName: "air", SensorTypeName: "temperature",
				ChipType:       configpb.ChipType_CHIP_TYPE_SHT3X,
				ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_NEVER_REPORTED,
				State:          leaflabapipb.SensorState_SENSOR_STATE_ACTIVE,
			}},
		},
		apiMethodPrefix + "GetBoardFirmwareStatus": &leaflabapipb.GetBoardFirmwareStatusResponse{},
		apiMethodPrefix + "ListBoardsWithState": &leaflabapipb.ListBoardsWithStateResponse{
			Boards: []*leaflabapipb.BoardWithState{{
				BoardId: 3, DeviceId: "dev-1", BoardName: "porch",
				ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_NEVER_REPORTED,
			}},
		},
		apiMethodPrefix + "ListSensorChanges": &leaflabapipb.ListSensorChangesResponse{},
	}}
	session, _ := newDiagnoseBoardClaimSession(t, conn)

	res, text := toolRPCCallTool(t, session, "diagnose_board", `{"board_id":3}`)
	require.False(t, res.IsError, text)
	out, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"board_id":3,"device_id":"dev-1","name":"porch",
		"online":"unavailable","last_heard_from":"unavailable",
		"running_build":"unavailable","latest_update_result":"unavailable","latest_update_reason":"unavailable",
		"sensors":[
			{"sensor_id":4,"name":"air","sensor_type":"temperature","chip_type":"sht3x",
			 "state":"unavailable","reporting_state":"never_reported","last_reading_at":"unavailable","disabled":"unavailable"}
		],
		"changes":[]
	}`, string(out))
}

// A board the caller cannot see is an explicit not-found tool error, never an
// empty successful answer.
func TestDiagnoseBoard_UnseenBoardIsNotFound(t *testing.T) {
	conn := &toolRPCConn{err: status.Error(codes.NotFound, "board 42 not found")}
	session := newToolRPCSession(t, conn, false)

	res, text := toolRPCCallTool(t, session, "diagnose_board", `{"board_id":42}`)

	assert.True(t, res.IsError)
	assert.Equal(t, "diagnose_board: NotFound: board 42 not found", text)
	assert.Nil(t, res.StructuredContent, "a not-found board must not look like an empty board")
	require.Len(t, conn.calls, 1)
	assert.Equal(t, apiMethodPrefix+"GetBoardDetail", conn.calls[0].method)
}

// The tool description tells the agent LeafLab records no board type, and
// neither the schema nor the result carries a board type or a secret field.
func TestDiagnoseBoard_NoBoardTypeAndNoSecretFields(t *testing.T) {
	var description string
	for _, tool := range whagentClaimRegisteredTools(t) {
		if tool.Name == "diagnose_board" {
			description = tool.Description
		}
	}
	require.NotEmpty(t, description, "diagnose_board must be registered")
	assert.Contains(t, description, "records no board type")
	assert.Contains(t, description, "ask the user which board they have")

	conn := &whagentClaimRecordingConn{responses: diagnoseBoardFullResponses()}
	session, _ := newDiagnoseBoardClaimSession(t, conn)
	res, text := toolRPCCallTool(t, session, "diagnose_board", `{"board_id":3}`)
	require.False(t, res.IsError, text)

	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "board_type")

	var decoded any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	forbiddenParts := map[string]bool{
		"password": true, "secret": true, "credential": true, "token": true,
		"code": true, "pin": true, "psk": true, "wifi": true, "sticker": true,
	}
	var check func(any)
	check = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, val := range x {
				for _, part := range strings.Split(strings.ToLower(k), "_") {
					assert.False(t, forbiddenParts[part],
						"diagnose_board output field %q must not name a secret or code", k)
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
}

// A board that has reported but has no update result says none, and a report
// with no build number marks the build unavailable rather than zero.
func TestDiagnoseBoard_ReportedBoardWithNoUpdateAndNoBuild(t *testing.T) {
	conn := &whagentClaimRecordingConn{responses: map[string]proto.Message{
		apiMethodPrefix + "GetBoardDetail": &leaflabapipb.GetBoardDetailResponse{
			BoardId: 3, DeviceId: "dev-1", BoardName: "porch",
		},
		apiMethodPrefix + "GetBoardFirmwareStatus": &leaflabapipb.GetBoardFirmwareStatusResponse{
			Reported: true, ReportedAt: diagnoseBoardTime(12, 0),
		},
		apiMethodPrefix + "ListBoardsWithState": &leaflabapipb.ListBoardsWithStateResponse{
			Boards: []*leaflabapipb.BoardWithState{{
				BoardId: 3, DeviceId: "dev-1", BoardName: "porch", Online: true,
				ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING,
			}},
		},
		apiMethodPrefix + "ListSensorChanges": &leaflabapipb.ListSensorChangesResponse{},
	}}
	session, _ := newDiagnoseBoardClaimSession(t, conn)

	res, text := toolRPCCallTool(t, session, "diagnose_board", `{"board_id":3}`)
	require.False(t, res.IsError, text)
	out, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"board_id":3,"device_id":"dev-1","name":"porch",
		"online":"yes","last_heard_from":"2026-05-01T12:00:00Z",
		"running_build":"unavailable","latest_update_result":"none","latest_update_reason":"unavailable",
		"sensors":[],
		"changes":[]
	}`, string(out))
}
