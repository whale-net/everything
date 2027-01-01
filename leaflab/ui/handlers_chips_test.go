package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// chipPageFake is a board with one reporting SHT3X chip behind a mux.
type chipPageFake struct {
	*fakeLeafLabAPIClient

	addErr     error
	addReqs    []*leaflabapipb.AddSensorChipRequest
	rewireErr  error
	rewireReqs []*leaflabapipb.RewireChipRequest
}

func newChipPageFake(owned bool) *chipPageFake {
	address := uint32(0x44)
	return &chipPageFake{fakeLeafLabAPIClient: &fakeLeafLabAPIClient{
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 7, DeviceId: "leaflab-aaaaaaaaaaaa", OwnedByCaller: owned,
			Sensors: []*leaflabapipb.SensorDetail{{
				SensorId: 10, SensorName: "canopy-temp",
				ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: &address,
				MuxPath:        []*configpb.MuxHop{{MuxAddress: 0x70, MuxChannel: 3}},
				ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING,
			}},
		},
	}}
}

func (f *chipPageFake) ListChipTypes(context.Context, *leaflabapipb.ListChipTypesRequest, ...grpc.CallOption) (*leaflabapipb.ListChipTypesResponse, error) {
	return &leaflabapipb.ListChipTypesResponse{ChipTypes: []*leaflabapipb.ChipTypeInfo{{
		ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, Name: "SHT3x",
		Measurements: []*leaflabapipb.ChipMeasurement{{SensorType: firmwarepb.SensorType(1), Name: "Temperature"}},
		Addresses: []*leaflabapipb.ChipAddress{
			{I2CAddress: 0x44, IsDefault: true, AddrConfig: "ADDR=GND"},
			{I2CAddress: 0x45, AddrConfig: "ADDR=VDD"},
		},
	}}}, nil
}

func (f *chipPageFake) AddSensorChip(_ context.Context, in *leaflabapipb.AddSensorChipRequest, _ ...grpc.CallOption) (*leaflabapipb.AddSensorChipResponse, error) {
	f.addReqs = append(f.addReqs, in)
	if f.addErr != nil {
		return nil, f.addErr
	}
	return &leaflabapipb.AddSensorChipResponse{}, nil
}

func (f *chipPageFake) RewireChip(_ context.Context, in *leaflabapipb.RewireChipRequest, _ ...grpc.CallOption) (*leaflabapipb.RewireChipResponse, error) {
	f.rewireReqs = append(f.rewireReqs, in)
	if f.rewireErr != nil {
		return nil, f.rewireErr
	}
	return &leaflabapipb.RewireChipResponse{}, nil
}

func (f *chipPageFake) ListSensorChanges(context.Context, *leaflabapipb.ListSensorChangesRequest, ...grpc.CallOption) (*leaflabapipb.ListSensorChangesResponse, error) {
	return &leaflabapipb.ListSensorChangesResponse{Changes: []*leaflabapipb.SensorChange{{
		ChangeId: 1, BoardId: 7,
		Kind:     leaflabapipb.SensorChangeKind_SENSOR_CHANGE_KIND_ADD,
		ChipType: configpb.ChipType_CHIP_TYPE_SHT3X, I2CAddress: 0x45,
		Sensors:         []*leaflabapipb.ChangeSensor{{Name: "root-temp"}},
		SubmittedAt:     timestamppb.New(time.Date(2026, 3, 1, 12, 30, 0, 0, time.UTC)),
		Status:          leaflabapipb.SensorChangeStatus_SENSOR_CHANGE_STATUS_REJECTED,
		RejectionReason: "no device answered at 0x45",
		BoardOffline:    true,
	}}}, nil
}

func (f *chipPageFake) GetSensorWiringHistory(context.Context, *leaflabapipb.GetSensorWiringHistoryRequest, ...grpc.CallOption) (*leaflabapipb.GetSensorWiringHistoryResponse, error) {
	current, previous := uint32(0x44), uint32(0x45)
	moved := timestamppb.New(time.Date(2026, 2, 1, 8, 0, 0, 0, time.UTC))
	return &leaflabapipb.GetSensorWiringHistoryResponse{Periods: []*leaflabapipb.WiringPeriod{
		{I2CAddress: &current, MuxPath: []*configpb.MuxHop{{MuxAddress: 0x70, MuxChannel: 3}}, ValidFrom: moved},
		{I2CAddress: &previous, ValidFrom: timestamppb.New(time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)), ValidTo: moved},
	}}, nil
}

func (f *chipPageFake) GetBoardFirmwareStatus(context.Context, *leaflabapipb.GetBoardFirmwareStatusRequest, ...grpc.CallOption) (*leaflabapipb.GetBoardFirmwareStatusResponse, error) {
	return &leaflabapipb.GetBoardFirmwareStatusResponse{}, nil
}

func chipBoardPage(t *testing.T, fake *chipPageFake, tab string) string {
	t.Helper()
	app := &App{api: &LeafLabClient{api: fake}}
	rec := httptest.NewRecorder()
	app.handleBoardDetail(rec, newBoardTabRequest("7", tab))
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

func postChipForm(t *testing.T, handler http.HandlerFunc, pathKey, pathValue string, form url.Values) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.SetPathValue(pathKey, pathValue)
	rec := httptest.NewRecorder()
	handler(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return rec.Body.String()
}

func addChipValues() url.Values {
	id := strconv.Itoa(int(configpb.ChipType_CHIP_TYPE_SHT3X))
	return url.Values{
		"chip_type": {id}, "i2c_address_" + id: {"69"},
		"mux_address": {""}, "mux_channel": {"0"}, "name_" + id + "_1": {"root-temp"},
	}
}

func rewireChipValues() url.Values {
	return url.Values{"board_id": {"7"}, "i2c_address": {"69"}, "mux_address": {"112"}, "mux_channel": {"5"}}
}

func retireRefusal(t *testing.T) error {
	t.Helper()
	st, err := status.New(codes.FailedPrecondition, "retires sensors").WithDetails(&leaflabapipb.RetireConsentRequired{
		Sensors: []*leaflabapipb.SensorToRetire{{SensorId: 11, Name: "dead-probe", Need: "hardware"}},
	})
	require.NoError(t, err)
	return st.Err()
}

var hiddenInput = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`)

// withHiddenInputs adds what the rendered fragment would resubmit on its own.
func withHiddenInputs(body string, form url.Values) url.Values {
	out := url.Values{}
	for k, v := range form {
		out[k] = slices.Clone(v)
	}
	for _, m := range hiddenInput.FindAllStringSubmatch(body, -1) {
		if m[1] == "retire_sensor_ids" {
			out.Add(m[1], m[2])
		}
	}
	return out
}

func TestBoardPage_SensorChangesTabShowsChangesAndWiringHistory(t *testing.T) {
	body := chipBoardPage(t, newChipPageFake(true), "sensor-history")

	for _, want := range []string{
		`id="sensor-changes"`, "Add SHT3X: root-temp", "Rejected", "badge-error",
		"no device answered at 0x45", "Board offline", "2026-03-01 12:30",
		"Wiring history", "0x44", "Mux 0x70 channel 3", "since 2026-02-01 08:00",
		"0x45", "Direct", "from 2026-01-01 08:00 to 2026-02-01 08:00",
	} {
		assert.Contains(t, body, want)
	}
}

// The sent confirmation links to the sensor changes tab that tracks it.
func TestHandleAddChip_SentLinksToSensorChangesTab(t *testing.T) {
	app := &App{api: &LeafLabClient{api: newChipPageFake(true)}}

	body := postChipForm(t, app.handleAddChip, "board_id", "7", addChipValues())

	assert.Contains(t, body, "Change sent to the board")
	assert.Contains(t, body, `href="/boards/7?tab=sensor-history"`)
	assert.Contains(t, body, "Track it on Sensor changes")
}

// A retired sensor is absent from Overview but its wiring is on the changes tab.
func TestBoardPage_SensorChangesTabListsRetiredSensorWiring(t *testing.T) {
	fake := newChipPageFake(true)
	fake.boardDetailResp.Sensors[0].State = leaflabapipb.SensorState_SENSOR_STATE_RETIRED
	fake.boardDetailResp.Sensors[0].ReportingState = leaflabapipb.ReportingState_REPORTING_STATE_STALE

	assert.NotContains(t, chipBoardPage(t, fake, ""), "Wiring history")

	changes := chipBoardPage(t, fake, "sensor-history")
	assert.Contains(t, changes, "canopy-temp")
	assert.Contains(t, changes, "Wiring history")
	assert.Contains(t, changes, "Mux 0x70 channel 3")
}

func TestBoardPage_NonOwnerSensorChangesFallsBackToOverview(t *testing.T) {
	body := chipBoardPage(t, newChipPageFake(false), "sensor-history")

	for _, unwanted := range []string{`id="sensor-changes"`, "Rejected", "Wiring history", "no device answered at 0x45"} {
		assert.NotContains(t, body, unwanted)
	}
}

func TestBoardPage_NonOwnerHasNoEditControls(t *testing.T) {
	for _, tab := range []string{"", "edit"} {
		body := chipBoardPage(t, newChipPageFake(false), tab)

		for _, unwanted := range []string{`id="add-chip"`, "Rewire a chip", "/boards/7/chips", "/rewire"} {
			assert.NotContains(t, body, unwanted, "tab %q", tab)
		}
	}
}

func TestBoardPage_OwnerEditOffersKnownAddressesInHex(t *testing.T) {
	body := chipBoardPage(t, newChipPageFake(true), "edit")

	for _, want := range []string{
		`hx-post="/boards/7/chips"`, `hx-post="/sensors/10/rewire"`,
		`>0x44 (ADDR=GND, default)</option>`, `>0x45 (ADDR=VDD)</option>`,
		"Behind mux 0x70", "Name for Temperature",
	} {
		assert.Contains(t, body, want)
	}
}

func TestHandleAddChip_RefusalShowsReasonAndKeepsEntry(t *testing.T) {
	fake := newChipPageFake(true)
	fake.addErr = status.Error(codes.FailedPrecondition, `name "root-temp" is held by another sensor`)
	app := &App{api: &LeafLabClient{api: fake}}

	body := postChipForm(t, app.handleAddChip, "board_id", "7", addChipValues())

	assert.Contains(t, body, "name &#34;root-temp&#34; is held by another sensor")
	assert.Contains(t, body, `value="root-temp"`)
	assert.Regexp(t, `value="69" selected`, body)
	assert.NotContains(t, body, "Change sent to the board")
	assert.NotContains(t, body, "confirm_retire")
}

func TestHandleRewireChip_RefusalShowsReason(t *testing.T) {
	fake := newChipPageFake(true)
	fake.rewireErr = status.Error(codes.FailedPrecondition, "0x45 is already on the direct bus")
	app := &App{api: &LeafLabClient{api: fake}}

	body := postChipForm(t, app.handleRewireChip, "sensor_id", "10", rewireChipValues())

	assert.Contains(t, body, `id="rewire-chip-10"`)
	assert.Contains(t, body, "0x45 is already on the direct bus")
	assert.NotContains(t, body, "Change sent to the board")
}

func TestHandleAddChip_RetireConsent(t *testing.T) {
	fake := newChipPageFake(true)
	fake.addErr = retireRefusal(t)
	app := &App{api: &LeafLabClient{api: fake}}
	entered := addChipValues()

	body := postChipForm(t, app.handleAddChip, "board_id", "7", entered)

	for _, want := range []string{
		"dead-probe", `name="retire_sensor_ids" value="11"`,
		`name="confirm_retire" value="1"`, "Retire and add chip", `value="root-temp"`,
	} {
		assert.Contains(t, body, want)
	}
	// Enter submits the first submit button, which must not be the consent.
	assert.Less(t, strings.Index(body, ">Add chip<"), strings.Index(body, "confirm_retire"))

	// The main button carries the hidden ids but does not consent.
	resubmit := withHiddenInputs(body, entered)
	require.Equal(t, []string{"11"}, resubmit["retire_sensor_ids"])
	postChipForm(t, app.handleAddChip, "board_id", "7", resubmit)
	require.Len(t, fake.addReqs, 2)
	assert.Empty(t, fake.addReqs[1].GetRetireSensorIds())

	fake.addErr = nil
	resubmit.Set("confirm_retire", "1")
	done := postChipForm(t, app.handleAddChip, "board_id", "7", resubmit)

	require.Len(t, fake.addReqs, 3)
	got := fake.addReqs[2]
	assert.Equal(t, []int64{11}, got.GetRetireSensorIds())
	assert.Equal(t, uint32(0x45), got.GetI2CAddress())
	require.Len(t, got.GetSensors(), 1)
	assert.Equal(t, "root-temp", got.GetSensors()[0].GetName())
	assert.Contains(t, done, "Change sent to the board")
	assert.NotContains(t, done, "confirm_retire")
}

func TestHandleRewireChip_RetireConsent(t *testing.T) {
	fake := newChipPageFake(true)
	fake.rewireErr = retireRefusal(t)
	app := &App{api: &LeafLabClient{api: fake}}

	body := postChipForm(t, app.handleRewireChip, "sensor_id", "10", rewireChipValues())

	for _, want := range []string{"dead-probe", `name="retire_sensor_ids" value="11"`, "Retire and move chip"} {
		assert.Contains(t, body, want)
	}
	assert.Less(t, strings.Index(body, ">Move chip<"), strings.Index(body, "confirm_retire"))

	resubmit := withHiddenInputs(body, rewireChipValues())
	require.Equal(t, []string{"11"}, resubmit["retire_sensor_ids"])
	postChipForm(t, app.handleRewireChip, "sensor_id", "10", resubmit)
	require.Len(t, fake.rewireReqs, 2)
	assert.Empty(t, fake.rewireReqs[1].GetRetireSensorIds())

	fake.rewireErr = nil
	resubmit.Set("confirm_retire", "1")
	done := postChipForm(t, app.handleRewireChip, "sensor_id", "10", resubmit)

	require.Len(t, fake.rewireReqs, 3)
	got := fake.rewireReqs[2]
	assert.Equal(t, []int64{11}, got.GetRetireSensorIds())
	assert.Equal(t, uint32(0x45), got.GetI2CAddress())
	assert.Equal(t, uint32(5), got.GetMux().GetMuxChannel())
	assert.Contains(t, done, "Change sent to the board")
}
