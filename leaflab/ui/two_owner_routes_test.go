package main

// Two-owner web route checks (NFR dc293be4, NFR 28336ebb, NFR 7b8eb3b6).
// twoOwnerUIAPI answers like leaflab-api for two owners: each call sees only
// the caller's own boards, sensors and locations, and an item the caller does
// not own is codes.NotFound. The UI handlers are called directly with the
// caller carried on the request context, standing in for the forwarded token.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

const (
	twoOwnerAlpha = "owner-alpha"
	twoOwnerBravo = "owner-bravo"
)

// twoOwnerAlphaSecrets are names and ids that must never reach bravo's responses.
var twoOwnerAlphaSecrets = []string{"Alpha Shed", "Alpha Soil", "Alpha Greenhouse", "leaflab-alpha0001"}

// twoOwnerBravoSecrets are names and ids that must never reach alpha's responses.
var twoOwnerBravoSecrets = []string{"Bravo Porch", "Bravo Air", "Bravo Garden", "leaflab-bravo0002"}

type twoOwnerCallerKey struct{}

type twoOwnerBoard struct {
	device, name, owner string
}

type twoOwnerSensor struct {
	boardID  int64
	name     string
	regionID int64
}

type twoOwnerRegion struct {
	name, owner string
}

type twoOwnerUIAPI struct {
	*fakeLeafLabAPIClient

	boards       map[int64]twoOwnerBoard
	sensors      map[int64]twoOwnerSensor
	regions      map[int64]twoOwnerRegion
	nextRegionID int64

	// calls records each write the UI forwarded as "<caller> <method>".
	calls []string
}

// newTwoOwnerUIAPI seeds alpha's and bravo's boards, sensors and locations plus
// one unowned board that nobody may see.
func newTwoOwnerUIAPI() *twoOwnerUIAPI {
	return &twoOwnerUIAPI{
		fakeLeafLabAPIClient: &fakeLeafLabAPIClient{},
		boards: map[int64]twoOwnerBoard{
			1: {device: "leaflab-alpha0001", name: "Alpha Shed", owner: twoOwnerAlpha},
			2: {device: "leaflab-bravo0002", name: "Bravo Porch", owner: twoOwnerBravo},
			3: {device: "leaflab-free0003", name: "Spare Unit"},
		},
		sensors: map[int64]twoOwnerSensor{
			11: {boardID: 1, name: "Alpha Soil", regionID: 101},
			21: {boardID: 2, name: "Bravo Air", regionID: 201},
		},
		regions: map[int64]twoOwnerRegion{
			101: {name: "Alpha Greenhouse", owner: twoOwnerAlpha},
			201: {name: "Bravo Garden", owner: twoOwnerBravo},
		},
		nextRegionID: 900,
	}
}

func (f *twoOwnerUIAPI) callerOf(ctx context.Context) string {
	caller, _ := ctx.Value(twoOwnerCallerKey{}).(string)
	return caller
}

func (f *twoOwnerUIAPI) record(ctx context.Context, method string) string {
	caller := f.callerOf(ctx)
	f.calls = append(f.calls, caller+" "+method)
	return caller
}

func (f *twoOwnerUIAPI) ownsBoard(caller string, id int64) bool {
	b, ok := f.boards[id]
	return ok && b.owner != "" && b.owner == caller
}

func (f *twoOwnerUIAPI) ownsSensor(caller string, id int64) bool {
	s, ok := f.sensors[id]
	return ok && f.ownsBoard(caller, s.boardID)
}

func (f *twoOwnerUIAPI) ownsRegion(caller string, id int64) bool {
	r, ok := f.regions[id]
	return ok && r.owner == caller
}

func (f *twoOwnerUIAPI) regionNode(id int64) *leaflabapipb.RegionTreeNode {
	r := f.regions[id]
	return &leaflabapipb.RegionTreeNode{RegionId: id, Name: r.name, OwnerDisplayName: r.owner, FullPath: r.name}
}

func (f *twoOwnerUIAPI) ListBoardsWithState(ctx context.Context, _ *leaflabapipb.ListBoardsWithStateRequest, _ ...grpc.CallOption) (*leaflabapipb.ListBoardsWithStateResponse, error) {
	caller := f.callerOf(ctx)
	resp := &leaflabapipb.ListBoardsWithStateResponse{}
	for id, b := range f.boards {
		if f.ownsBoard(caller, id) {
			resp.Boards = append(resp.Boards, &leaflabapipb.BoardWithState{
				BoardId: id, DeviceId: b.device, BoardName: b.name, OwnedByCaller: true,
			})
		}
	}
	return resp, nil
}

func (f *twoOwnerUIAPI) GetBoardDetail(ctx context.Context, in *leaflabapipb.GetBoardDetailRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardDetailResponse, error) {
	caller := f.callerOf(ctx)
	id := in.GetBoardId()
	if !f.ownsBoard(caller, id) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", id)
	}
	b := f.boards[id]
	resp := &leaflabapipb.GetBoardDetailResponse{BoardId: id, DeviceId: b.device, BoardName: b.name, OwnedByCaller: true}
	for sid, s := range f.sensors {
		if s.boardID == id {
			resp.Sensors = append(resp.Sensors, &leaflabapipb.SensorDetail{SensorId: sid, SensorName: s.name})
		}
	}
	return resp, nil
}

func (f *twoOwnerUIAPI) GetBoardSensorTimeline(ctx context.Context, in *leaflabapipb.GetBoardSensorTimelineRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardSensorTimelineResponse, error) {
	if !f.ownsBoard(f.callerOf(ctx), in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	return &leaflabapipb.GetBoardSensorTimelineResponse{}, nil
}

func (f *twoOwnerUIAPI) GetBoardFirmwareStatus(ctx context.Context, in *leaflabapipb.GetBoardFirmwareStatusRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardFirmwareStatusResponse, error) {
	if !f.ownsBoard(f.callerOf(ctx), in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	return &leaflabapipb.GetBoardFirmwareStatusResponse{}, nil
}

func (f *twoOwnerUIAPI) GetBoardFirmwareHistory(ctx context.Context, in *leaflabapipb.GetBoardFirmwareHistoryRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBoardFirmwareHistoryResponse, error) {
	if !f.ownsBoard(f.callerOf(ctx), in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	return &leaflabapipb.GetBoardFirmwareHistoryResponse{}, nil
}

func (f *twoOwnerUIAPI) QueryReadings(ctx context.Context, in *leaflabapipb.QueryReadingsRequest, _ ...grpc.CallOption) (*leaflabapipb.QueryReadingsResponse, error) {
	caller := f.callerOf(ctx)
	filter := in.GetFilter()
	for _, id := range filter.GetSensorIds() {
		if !f.ownsSensor(caller, id) {
			return nil, status.Errorf(codes.NotFound, "sensor %d not found", id)
		}
	}
	for _, id := range filter.GetBoardIds() {
		if !f.ownsBoard(caller, id) {
			return nil, status.Errorf(codes.NotFound, "board %d not found", id)
		}
	}
	for _, id := range filter.GetRegionIds() {
		if !f.ownsRegion(caller, id) {
			return nil, status.Errorf(codes.NotFound, "region %d not found", id)
		}
	}
	return &leaflabapipb.QueryReadingsResponse{}, nil
}

func (f *twoOwnerUIAPI) ListSensors(ctx context.Context, _ *leaflabapipb.ListSensorsRequest, _ ...grpc.CallOption) (*leaflabapipb.ListSensorsResponse, error) {
	caller := f.callerOf(ctx)
	resp := &leaflabapipb.ListSensorsResponse{}
	for sid, s := range f.sensors {
		if !f.ownsSensor(caller, sid) {
			continue
		}
		resp.Sensors = append(resp.Sensors, &leaflabapipb.SensorSummary{
			SensorId: sid, SensorName: s.name, BoardId: s.boardID,
			BoardName: f.boards[s.boardID].name, SensorType: "soil",
		})
	}
	return resp, nil
}

func (f *twoOwnerUIAPI) GetRegionTree(ctx context.Context, in *leaflabapipb.GetRegionTreeRequest, _ ...grpc.CallOption) (*leaflabapipb.GetRegionTreeResponse, error) {
	caller := f.callerOf(ctx)
	root := in.GetRootRegionId()
	resp := &leaflabapipb.GetRegionTreeResponse{}
	if root != 0 {
		if !f.ownsRegion(caller, root) {
			return nil, status.Errorf(codes.NotFound, "region %d not found", root)
		}
		resp.Regions = []*leaflabapipb.RegionTreeNode{f.regionNode(root)}
		return resp, nil
	}
	for id := range f.regions {
		if f.ownsRegion(caller, id) {
			resp.Regions = append(resp.Regions, f.regionNode(id))
		}
	}
	return resp, nil
}

func (f *twoOwnerUIAPI) RenameBoard(ctx context.Context, in *leaflabapipb.RenameBoardRequest, _ ...grpc.CallOption) (*leaflabapipb.RenameBoardResponse, error) {
	f.record(ctx, "RenameBoard")
	if !f.ownsBoard(f.callerOf(ctx), in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	return &leaflabapipb.RenameBoardResponse{}, nil
}

func (f *twoOwnerUIAPI) ReleaseBoard(ctx context.Context, in *leaflabapipb.ReleaseBoardRequest, _ ...grpc.CallOption) (*leaflabapipb.ReleaseBoardResponse, error) {
	f.record(ctx, "ReleaseBoard")
	if !f.ownsBoard(f.callerOf(ctx), in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	return &leaflabapipb.ReleaseBoardResponse{}, nil
}

func (f *twoOwnerUIAPI) RenameSensor(ctx context.Context, in *leaflabapipb.RenameSensorRequest, _ ...grpc.CallOption) (*leaflabapipb.RenameSensorResponse, error) {
	f.record(ctx, "RenameSensor")
	if !f.ownsSensor(f.callerOf(ctx), in.GetSensorId()) {
		return nil, status.Errorf(codes.NotFound, "sensor %d not found", in.GetSensorId())
	}
	return &leaflabapipb.RenameSensorResponse{}, nil
}

func (f *twoOwnerUIAPI) PlaceSensor(ctx context.Context, in *leaflabapipb.PlaceSensorRequest, _ ...grpc.CallOption) (*leaflabapipb.PlaceSensorResponse, error) {
	caller := f.record(ctx, "PlaceSensor")
	if !f.ownsSensor(caller, in.GetSensorId()) {
		return nil, status.Errorf(codes.NotFound, "sensor %d not found", in.GetSensorId())
	}
	if !f.ownsRegion(caller, in.GetRegionId()) {
		return nil, status.Errorf(codes.NotFound, "region %d not found", in.GetRegionId())
	}
	s := f.sensors[in.GetSensorId()]
	s.regionID = in.GetRegionId()
	f.sensors[in.GetSensorId()] = s
	return &leaflabapipb.PlaceSensorResponse{}, nil
}

func (f *twoOwnerUIAPI) SetBoardRegion(ctx context.Context, in *leaflabapipb.SetBoardRegionRequest, _ ...grpc.CallOption) (*leaflabapipb.SetBoardRegionResponse, error) {
	caller := f.record(ctx, "SetBoardRegion")
	if !f.ownsBoard(caller, in.GetBoardId()) {
		return nil, status.Errorf(codes.NotFound, "board %d not found", in.GetBoardId())
	}
	if in.RegionId != nil && !f.ownsRegion(caller, *in.RegionId) {
		return nil, status.Errorf(codes.NotFound, "region %d not found", *in.RegionId)
	}
	return &leaflabapipb.SetBoardRegionResponse{}, nil
}

func (f *twoOwnerUIAPI) CreateRegion(ctx context.Context, in *leaflabapipb.CreateRegionRequest, _ ...grpc.CallOption) (*leaflabapipb.CreateRegionResponse, error) {
	caller := f.record(ctx, "CreateRegion")
	if parent := in.GetParentRegionId(); parent != 0 && !f.ownsRegion(caller, parent) {
		return nil, status.Errorf(codes.NotFound, "region %d not found", parent)
	}
	f.nextRegionID++
	f.regions[f.nextRegionID] = twoOwnerRegion{name: in.GetName(), owner: caller}
	return &leaflabapipb.CreateRegionResponse{}, nil
}

func (f *twoOwnerUIAPI) RenameRegion(ctx context.Context, in *leaflabapipb.RenameRegionRequest, _ ...grpc.CallOption) (*leaflabapipb.RenameRegionResponse, error) {
	caller := f.record(ctx, "RenameRegion")
	if !f.ownsRegion(caller, in.GetRegionId()) {
		return nil, status.Errorf(codes.NotFound, "region %d not found", in.GetRegionId())
	}
	return &leaflabapipb.RenameRegionResponse{}, nil
}

func (f *twoOwnerUIAPI) ReparentRegion(ctx context.Context, in *leaflabapipb.ReparentRegionRequest, _ ...grpc.CallOption) (*leaflabapipb.ReparentRegionResponse, error) {
	caller := f.record(ctx, "ReparentRegion")
	if !f.ownsRegion(caller, in.GetRegionId()) {
		return nil, status.Errorf(codes.NotFound, "region %d not found", in.GetRegionId())
	}
	if parent := in.GetParentRegionId(); parent != 0 && !f.ownsRegion(caller, parent) {
		return nil, status.Errorf(codes.NotFound, "region %d not found", parent)
	}
	return &leaflabapipb.ReparentRegionResponse{}, nil
}

func (f *twoOwnerUIAPI) CheckBrowserFlashBoard(ctx context.Context, in *leaflabapipb.CheckBrowserFlashBoardRequest, _ ...grpc.CallOption) (*leaflabapipb.CheckBrowserFlashBoardResponse, error) {
	caller := f.callerOf(ctx)
	resp := &leaflabapipb.CheckBrowserFlashBoardResponse{}
	for id, b := range f.boards {
		if b.device != in.GetDeviceId() {
			continue
		}
		resp.Known = true
		if f.ownsBoard(caller, id) {
			resp.DisplayName = b.name
		}
	}
	return resp, nil
}

func (f *twoOwnerUIAPI) GetBrowserFlashCheckIn(ctx context.Context, in *leaflabapipb.GetBrowserFlashCheckInRequest, _ ...grpc.CallOption) (*leaflabapipb.GetBrowserFlashCheckInResponse, error) {
	caller := f.callerOf(ctx)
	for id, b := range f.boards {
		if b.device == in.GetDeviceId() && f.ownsBoard(caller, id) {
			return &leaflabapipb.GetBrowserFlashCheckInResponse{Reported: true, BuildNumber: 4242}, nil
		}
	}
	return &leaflabapipb.GetBrowserFlashCheckInResponse{}, nil
}

// twoOwnerCall runs one handler as caller. The path values and form are set the
// way the mux would set them for the matching route.
func twoOwnerCall(t *testing.T, api *twoOwnerUIAPI, h func(*App, http.ResponseWriter, *http.Request), caller, method, target string, form url.Values, path map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return twoOwnerDo(t, api, h, caller, method, target, form, path, nil)
}

// twoOwnerCallHX is twoOwnerCall with the HTMX request header the sensor and board fragments branch on.
func twoOwnerCallHX(t *testing.T, api *twoOwnerUIAPI, h func(*App, http.ResponseWriter, *http.Request), caller, method, target string, form url.Values, path map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return twoOwnerDo(t, api, h, caller, method, target, form, path, map[string]string{"HX-Request": "true"})
}

func twoOwnerDo(t *testing.T, api *twoOwnerUIAPI, h func(*App, http.ResponseWriter, *http.Request), caller, method, target string, form url.Values, path map[string]string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for k, v := range path {
		req.SetPathValue(k, v)
	}
	req = req.WithContext(context.WithValue(req.Context(), twoOwnerCallerKey{}, caller))
	rec := httptest.NewRecorder()
	h(&App{api: &LeafLabClient{api: api}}, rec, req)
	return rec
}

// twoOwnerNoLeak fails when any secret appears in the body or redirect target.
func twoOwnerNoLeak(t *testing.T, rec *httptest.ResponseRecorder, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(rec.Body.String(), s) {
			t.Errorf("response body leaks %q: %q", s, rec.Body.String())
		}
		if strings.Contains(rec.Header().Get("Location"), s) {
			t.Errorf("redirect leaks %q: %q", s, rec.Header().Get("Location"))
		}
	}
}

// twoOwnerRefused asserts a write on another owner's item did not succeed: a 404,
// or a redirect back carrying an error, with no secret in the response.
func twoOwnerRefused(t *testing.T, rec *httptest.ResponseRecorder, secrets ...string) {
	t.Helper()
	loc := rec.Header().Get("Location")
	switch {
	case rec.Code == http.StatusNotFound:
	case rec.Code >= 300 && rec.Code < 400 && strings.Contains(loc, "error="):
	default:
		t.Fatalf("status = %d, want 404 or a redirect with error=; location %q body %q", rec.Code, loc, rec.Body.String())
	}
	twoOwnerNoLeak(t, rec, secrets...)
}

// twoOwnerAccepted asserts the owner's own write went through: no error redirect and no failure status.
func twoOwnerAccepted(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code >= 400 {
		t.Fatalf("status = %d, want success; body %q", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Header().Get("Location"), "error=") {
		t.Fatalf("owner write redirected with an error: %q", rec.Header().Get("Location"))
	}
}

func twoOwnerForwarded(t *testing.T, api *twoOwnerUIAPI, want string) {
	t.Helper()
	for _, c := range api.calls {
		if c == want {
			return
		}
	}
	t.Errorf("write %q was not forwarded to the API; calls: %v", want, api.calls)
}

// -- GET pages: owner-scoped reads ------------------------------------------

func TestTwoOwnerBoardsList_ShowsOnlyCallerBoards(t *testing.T) {
	api := newTwoOwnerUIAPI()

	rec := twoOwnerCall(t, api, (*App).handleBoards, twoOwnerBravo, http.MethodGet, "/boards", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "leaflab-bravo0002") {
		t.Errorf("bravo does not see its own board")
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerNoLeak(t, rec, "leaflab-free0003", "Spare Unit")
}

func TestTwoOwnerBoardDetail_OtherOwnerMatchesUnknownID(t *testing.T) {
	api := newTwoOwnerUIAPI()
	other := twoOwnerCall(t, api, (*App).handleBoardDetail, twoOwnerBravo, http.MethodGet, "/boards/1", nil, map[string]string{"board_id": "1"})
	unknown := twoOwnerCall(t, api, (*App).handleBoardDetail, twoOwnerBravo, http.MethodGet, "/boards/999", nil, map[string]string{"board_id": "999"})

	if other.Code != http.StatusNotFound || unknown.Code != http.StatusNotFound {
		t.Fatalf("statuses other=%d unknown=%d, want both 404", other.Code, unknown.Code)
	}
	if other.Body.String() != unknown.Body.String() {
		t.Errorf("other owner's 404 differs from unknown-id 404:\n other=%q\n unknown=%q", other.Body.String(), unknown.Body.String())
	}
	twoOwnerNoLeak(t, other, twoOwnerAlphaSecrets...)
}

func TestTwoOwnerBoardDetail_OwnerSeesOwnBoard(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleBoardDetail, twoOwnerAlpha, http.MethodGet, "/boards/1", nil, map[string]string{"board_id": "1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "leaflab-alpha0001") {
		t.Errorf("owner page does not show its own board")
	}
}

func TestTwoOwnerBoardDashboard_OtherOwnerIs404(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleBoardDashboard, twoOwnerBravo, http.MethodGet, "/boards/1/dashboard", nil, map[string]string{"board_id": "1"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
}

func TestTwoOwnerBoardTimeline_OtherOwnerIs404(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleSensorTimeline, twoOwnerBravo, http.MethodGet, "/boards/1/timeline", nil, map[string]string{"board_id": "1"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
}

func TestTwoOwnerBoardEvents_OtherOwnerIs404(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleBoardEvents, twoOwnerBravo, http.MethodGet, "/boards/1/events", nil, map[string]string{"board_id": "1"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 and no stream", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); strings.Contains(ct, "event-stream") {
		t.Errorf("other owner got an event stream: %q", ct)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
}

func TestTwoOwnerSensorHistory_OtherOwnerIs404(t *testing.T) {
	api := newTwoOwnerUIAPI()
	for name, h := range map[string]func(*App, http.ResponseWriter, *http.Request){
		"history":      (*App).handleSensorHistory,
		"history/data": (*App).handleSensorHistoryData,
	} {
		rec := twoOwnerCall(t, api, h, twoOwnerBravo, http.MethodGet, "/sensors/11/"+name+"?preset=1h", nil, map[string]string{"sensor_id": "11"})
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", name, rec.Code)
		}
		twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
	}
}

func TestTwoOwnerRegions_ListAndDetailShowOnlyOwn(t *testing.T) {
	api := newTwoOwnerUIAPI()

	list := twoOwnerCall(t, api, (*App).handleRegions, twoOwnerBravo, http.MethodGet, "/regions", nil, nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", list.Code)
	}
	if !strings.Contains(list.Body.String(), "Bravo Garden") {
		t.Errorf("bravo does not see its own location")
	}
	twoOwnerNoLeak(t, list, "Alpha Greenhouse")

	detail := twoOwnerCall(t, api, (*App).handleRegionDetail, twoOwnerBravo, http.MethodGet, "/regions/101", nil, map[string]string{"region_id": "101"})
	if detail.Code != http.StatusNotFound {
		t.Fatalf("other owner's region status = %d, want 404", detail.Code)
	}
	twoOwnerNoLeak(t, detail, twoOwnerAlphaSecrets...)
}

func TestTwoOwnerRegionDashboard_OtherOwnerIs404(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleLocationDashboard, twoOwnerBravo, http.MethodGet, "/regions/101/dashboard", nil, map[string]string{"region_id": "101"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
}

func TestTwoOwnerSensorTypes_ShowOnlyCallerSensors(t *testing.T) {
	api := newTwoOwnerUIAPI()

	dash := twoOwnerCall(t, api, (*App).handleSensorTypeDashboard, twoOwnerBravo, http.MethodGet, "/dashboards/types/soil", nil, map[string]string{"sensor_type": "soil"})
	if dash.Code != http.StatusOK {
		t.Fatalf("type dashboard status = %d, want 200", dash.Code)
	}
	twoOwnerNoLeak(t, dash, twoOwnerAlphaSecrets...)

	picker := twoOwnerCall(t, api, (*App).handleSensorTypePicker, twoOwnerBravo, http.MethodGet, "/dashboards/types", nil, nil)
	if picker.Code != http.StatusOK {
		t.Fatalf("type picker status = %d, want 200", picker.Code)
	}
	twoOwnerNoLeak(t, picker, twoOwnerAlphaSecrets...)
}

// -- Browser flash board check: minimal disclosure ------------------------

func TestTwoOwnerFlashBoard_OtherOwnersBoardHasNoName(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleBrowserFlashBoard, twoOwnerBravo, http.MethodGet, "/flash/board?device_id=leaflab-alpha0001", nil, nil)
	if rec.Code >= 500 {
		t.Fatalf("status = %d, want a non-error page", rec.Code)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
}

func TestTwoOwnerFlashCheckIn_OtherOwnersBoardHasNoBuild(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleBrowserFlashCheckIn, twoOwnerBravo, http.MethodGet, "/flash/checkin?device_id=leaflab-alpha0001", nil, nil)
	if rec.Code >= 500 {
		t.Fatalf("status = %d, want a non-error page", rec.Code)
	}
	twoOwnerNoLeak(t, rec, "4242")
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)
}

// -- POST writes: another owner's id is forwarded, then refused -----------

func TestTwoOwnerRenameBoard_OtherOwnerRefused(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleRenameBoard, twoOwnerBravo, http.MethodPost, "/boards/1/rename", url.Values{"name": {"Hijacked"}}, map[string]string{"board_id": "1"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo RenameBoard")
}

func TestTwoOwnerReleaseBoard_OtherOwnerRefusedOwnAccepted(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleReleaseBoard, twoOwnerBravo, http.MethodPost, "/boards/1/release", url.Values{"confirm": {"1"}}, map[string]string{"board_id": "1"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo ReleaseBoard")

	own := twoOwnerCall(t, api, (*App).handleReleaseBoard, twoOwnerBravo, http.MethodPost, "/boards/2/release", url.Values{"confirm": {"1"}}, map[string]string{"board_id": "2"})
	twoOwnerAccepted(t, own)
}

func TestTwoOwnerRenameSensor_OtherOwnerRefused(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCallHX(t, api, (*App).handleRenameSensor, twoOwnerBravo, http.MethodPost, "/sensors/11/rename", url.Values{"name": {"Hijacked"}, "board_id": {"1"}}, map[string]string{"sensor_id": "11"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo RenameSensor")
}

func TestTwoOwnerPlaceSensor_OwnLocationOnly(t *testing.T) {
	api := newTwoOwnerUIAPI()

	// Another owner's sensor, into bravo's own location.
	rec := twoOwnerCallHX(t, api, (*App).handlePlaceSensor, twoOwnerBravo, http.MethodPost, "/sensors/11/place", url.Values{"board_id": {"1"}, "region_id": {"201"}}, map[string]string{"sensor_id": "11"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo PlaceSensor")

	// Bravo's own sensor, into alpha's location.
	// The HTMX fragment re-renders the row with the refusal inline.
	rec = twoOwnerCallHX(t, api, (*App).handlePlaceSensor, twoOwnerBravo, http.MethodPost, "/sensors/21/place", url.Values{"board_id": {"2"}, "region_id": {"101"}}, map[string]string{"sensor_id": "21"})
	if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
		t.Fatalf("status = %d, want the row fragment with the refusal inline", rec.Code)
	}
	twoOwnerNoLeak(t, rec, twoOwnerAlphaSecrets...)

	// Bravo's own sensor, into bravo's own location.
	rec = twoOwnerCallHX(t, api, (*App).handlePlaceSensor, twoOwnerBravo, http.MethodPost, "/sensors/21/place", url.Values{"board_id": {"2"}, "region_id": {"201"}}, map[string]string{"sensor_id": "21"})
	twoOwnerAccepted(t, rec)
}

func TestTwoOwnerSetBoardRegion_OwnLocationOnly(t *testing.T) {
	api := newTwoOwnerUIAPI()

	rec := twoOwnerCall(t, api, (*App).handleSetBoardRegion, twoOwnerBravo, http.MethodPost, "/boards/1/region", url.Values{"region_id": {"201"}}, map[string]string{"board_id": "1"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo SetBoardRegion")

	rec = twoOwnerCall(t, api, (*App).handleSetBoardRegion, twoOwnerBravo, http.MethodPost, "/boards/2/region", url.Values{"region_id": {"101"}}, map[string]string{"board_id": "2"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
}

func TestTwoOwnerCreateRegion_UnderOwnOnly(t *testing.T) {
	api := newTwoOwnerUIAPI()

	rec := twoOwnerCall(t, api, (*App).handleCreateRegion, twoOwnerBravo, http.MethodPost, "/regions/create", url.Values{"name": {"Sneaky"}, "parent_region_id": {"101"}}, nil)
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo CreateRegion")

	rec = twoOwnerCall(t, api, (*App).handleCreateRegion, twoOwnerBravo, http.MethodPost, "/regions/create", url.Values{"name": {"Shed"}, "parent_region_id": {"201"}}, nil)
	twoOwnerAccepted(t, rec)
}

func TestTwoOwnerRenameRegion_OtherOwnerRefused(t *testing.T) {
	api := newTwoOwnerUIAPI()
	rec := twoOwnerCall(t, api, (*App).handleRenameRegion, twoOwnerBravo, http.MethodPost, "/regions/101/rename", url.Values{"name": {"Hijacked"}}, map[string]string{"region_id": "101"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo RenameRegion")
}

func TestTwoOwnerReparentRegion_OwnParentOnly(t *testing.T) {
	api := newTwoOwnerUIAPI()

	rec := twoOwnerCall(t, api, (*App).handleReparentRegion, twoOwnerBravo, http.MethodPost, "/regions/101/reparent", url.Values{"parent_region_id": {"0"}}, map[string]string{"region_id": "101"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
	twoOwnerForwarded(t, api, "owner-bravo ReparentRegion")

	rec = twoOwnerCall(t, api, (*App).handleReparentRegion, twoOwnerBravo, http.MethodPost, "/regions/201/reparent", url.Values{"parent_region_id": {"101"}}, map[string]string{"region_id": "201"})
	twoOwnerRefused(t, rec, twoOwnerAlphaSecrets...)
}
