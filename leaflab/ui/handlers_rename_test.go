package main

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// --- handleRenameSensor (#1770: FR4) ----------------------------------------

// newRenameSensorRequest builds a "POST /sensors/{sensor_id}/rename" request
// the way the real route (main.go's setupRoutes) would populate it, with
// form-encoded "board_id"/"name" body values the way renameSensorForm
// submits them (board_id rides along as a hidden field -- see
// handlers_rename.go's handleRenameSensor doc comment).
func newRenameSensorRequest(sensorID, boardID, name string) *http.Request {
	form := url.Values{}
	form.Set("board_id", boardID)
	form.Set("name", name)
	req := httptest.NewRequest(http.MethodPost, "/sensors/"+sensorID+"/rename", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetPathValue("sensor_id", sensorID)
	return req
}

// TestHandleRenameSensor_Success_RerendersRowWithNewName is Testing
// criterion 14: a successful RenameSensor is followed by a GetBoardDetail
// re-fetch, and the re-rendered row fragment reflects the new name (from
// the fresh fetch, not the posted form value, mirroring
// TestHandleRenameBoard_Success_RerendersHeaderWithNewName's precedent).
func TestHandleRenameSensor_Success_RerendersRowWithNewName(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 7, DeviceId: "leaflab-aaaaaaaaaaaa", OwnedByCaller: true,
			Sensors: []*leaflabapipb.SensorDetail{
				{SensorId: 10, SensorName: "soil-moisture-2", ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	req := newRenameSensorRequest("10", "7", "soil-moisture-2")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	app.handleRenameSensor(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "soil-moisture-2") {
		t.Errorf("expected the new name in the rendered fragment, got %q", rec.Body.String())
	}
}

// TestHandleRenameSensor_InvalidArgument_RendersInlineMessageNot500 is
// Testing criterion 5's UI half: an empty-name rejection from leaflab-api
// renders inline in the re-rendered fragment (status 200), not a 500.
func TestHandleRenameSensor_InvalidArgument_RendersInlineMessageNot500(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		renameSensorErr: status.Error(codes.InvalidArgument, "name must not be empty"),
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 7, DeviceId: "leaflab-aaaaaaaaaaaa", OwnedByCaller: true,
			Sensors: []*leaflabapipb.SensorDetail{
				{SensorId: 10, SensorName: "old-name", ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	req := newRenameSensorRequest("10", "7", "")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	app.handleRenameSensor(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (inline error, not a 500)", rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), "Sensor name must not be empty.") {
		t.Errorf("expected the inline validation message, got %q", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "old-name") {
		t.Errorf("expected the unchanged current name to still be shown, got %q", rec.Body.String())
	}
}

// TestHandleRenameSensor_PermissionDenied_RendersInlineMessageNot500 is
// Testing criterion 2/3's UI half: a non-owner (or unowned-board) rejection
// from leaflab-api renders inline, not a 500.
func TestHandleRenameSensor_PermissionDenied_RendersInlineMessageNot500(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		renameSensorErr: status.Error(codes.PermissionDenied, "caller does not own this board"),
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 7, DeviceId: "leaflab-aaaaaaaaaaaa", OwnedByCaller: false,
			Sensors: []*leaflabapipb.SensorDetail{
				{SensorId: 10, SensorName: "old-name", ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	req := newRenameSensorRequest("10", "7", "someone-elses-sensor")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	app.handleRenameSensor(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (inline error, not a 500)", rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), "You do not own this board.") {
		t.Errorf("expected the inline permission-denied message, got %q", rec.Body.String())
	}
}

// TestHandleRenameSensor_FailedPrecondition_RendersInlineMessageNot500
// covers the same-board-same-name collision (repository.ErrSensorNameConflict,
// server.go's codes.FailedPrecondition mapping): it renders inline, not a
// 500.
func TestHandleRenameSensor_FailedPrecondition_RendersInlineMessageNot500(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		renameSensorErr: status.Error(codes.FailedPrecondition, `sensor name "taken" is already used by another sensor on this board`),
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 7, DeviceId: "leaflab-aaaaaaaaaaaa", OwnedByCaller: true,
			Sensors: []*leaflabapipb.SensorDetail{
				{SensorId: 10, SensorName: "old-name", ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	req := newRenameSensorRequest("10", "7", "taken")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	app.handleRenameSensor(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (inline error, not a 500)", rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), "Another sensor on this board already has that name.") {
		t.Errorf("expected the inline name-conflict message, got %q", rec.Body.String())
	}
}

// TestHandleRenameSensor_NotFound_RendersInlineMessageNot500 covers an
// unknown sensor_id rejection from leaflab-api: it renders inline, not a
// 500 (the sensor row itself is still found via boardDetailResp's fixture,
// since the RPC-level NotFound is independent from the row this handler is
// re-rendering).
func TestHandleRenameSensor_NotFound_RendersInlineMessageNot500(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		renameSensorErr: status.Error(codes.NotFound, "sensor 10 not found"),
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 7, DeviceId: "leaflab-aaaaaaaaaaaa", OwnedByCaller: true,
			Sensors: []*leaflabapipb.SensorDetail{
				{SensorId: 10, SensorName: "old-name", ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	req := newRenameSensorRequest("10", "7", "new-name")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	app.handleRenameSensor(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (inline error, not a 500)", rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), "Sensor not found.") {
		t.Errorf("expected the inline not-found message, got %q", rec.Body.String())
	}
}

// TestHandleRenameSensor_MalformedSensorID_NotFound proves a non-numeric
// sensor_id path segment short-circuits to a real 404 before any RPC is
// attempted.
func TestHandleRenameSensor_MalformedSensorID_NotFound(t *testing.T) {
	fake := &fakeLeafLabAPIClient{}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleRenameSensor(rec, newRenameSensorRequest("not-a-number", "7", "new-name"))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

// TestHandleRenameSensor_MalformedBoardID_NotFound proves a non-numeric
// board_id form field short-circuits to a real 404, mirroring the
// sensor_id case above -- the handler needs board_id to re-render the row
// afterward (see handlers_rename.go's doc comment).
func TestHandleRenameSensor_MalformedBoardID_NotFound(t *testing.T) {
	fake := &fakeLeafLabAPIClient{}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleRenameSensor(rec, newRenameSensorRequest("10", "not-a-number", "new-name"))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

// TestHandleRenameSensor_Unauthenticated_RedirectsToLogin mirrors
// TestHandleClaimBoard_Unauthenticated_RedirectsToLogin for the per-sensor
// rename route.
func TestHandleRenameSensor_Unauthenticated_RedirectsToLogin(t *testing.T) {
	fake := &fakeLeafLabAPIClient{renameSensorErr: status.Error(codes.Unauthenticated, "token revoked")}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleRenameSensor(rec, newRenameSensorRequest("10", "7", "new-name"))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d (redirect)", rec.Code, http.StatusSeeOther)
	}
	if got, want := rec.Header().Get("Location"), "/auth/login?next=%2Fsensors%2F10%2Frename"; got != want {
		t.Errorf("Location = %q, want %q", got, want)
	}
}

// TestHandleRenameSensor_NonHXRequest_RedirectsToBoardDetail proves a
// non-htmx POST (no HX-Request header -- renderSensorRow's no-JS fallback)
// redirects back to the board detail page instead of returning a bare row
// fragment.
func TestHandleRenameSensor_NonHXRequest_RedirectsToBoardDetail(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 7, DeviceId: "leaflab-aaaaaaaaaaaa", OwnedByCaller: true,
			Sensors: []*leaflabapipb.SensorDetail{
				{SensorId: 10, SensorName: "soil-moisture-2", ReportingState: leaflabapipb.ReportingState_REPORTING_STATE_REPORTING},
			},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	rec := httptest.NewRecorder()
	app.handleRenameSensor(rec, newRenameSensorRequest("10", "7", "soil-moisture-2"))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d (redirect)", rec.Code, http.StatusSeeOther)
	}
	if got, want := rec.Header().Get("Location"), "/boards/7?tab=edit"; got != want {
		t.Errorf("Location = %q, want %q", got, want)
	}
}

// A rename needing another sensor's name lists it, and one confirmation
// resubmits the same name with that sensor's id.
func TestHandleRenameSensor_RetireConsent_ConfirmationFlow(t *testing.T) {
	refusal, err := status.New(codes.FailedPrecondition, "retires sensors").WithDetails(&leaflabapipb.RetireConsentRequired{
		Sensors: []*leaflabapipb.SensorToRetire{{SensorId: 11, Name: "dead-probe", Need: "name"}},
	})
	if err != nil {
		t.Fatalf("WithDetails: %v", err)
	}
	fake := &fakeLeafLabAPIClient{
		renameSensorErr: refusal.Err(),
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 7, DeviceId: "leaflab-aaaaaaaaaaaa", OwnedByCaller: true,
			Sensors: []*leaflabapipb.SensorDetail{{SensorId: 10, SensorName: "old-name"}},
		},
	}
	app := &App{api: &LeafLabClient{api: fake}}

	req := newRenameSensorRequest("10", "7", "canopy")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	app.handleRenameSensor(rec, req)

	body := rec.Body.String()
	for _, want := range []string{
		"dead-probe", "Retire and rename",
		`name="retire_sensor_ids" value="11"`,
		`name="name" value="canopy"`,
		`hx-post="/sensors/10/rename"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("confirmation missing %q in %q", want, body)
		}
	}

	fake.renameSensorErr = nil
	form := url.Values{"board_id": {"7"}, "name": {"canopy"}, "retire_sensor_ids": {"11"}}
	confirm := httptest.NewRequest(http.MethodPost, "/sensors/10/rename", strings.NewReader(form.Encode()))
	confirm.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	confirm.Header.Set("HX-Request", "true")
	confirm.SetPathValue("sensor_id", "10")
	rec = httptest.NewRecorder()
	app.handleRenameSensor(rec, confirm)

	got := fake.lastRenameSensor
	if got.GetName() != "canopy" || len(got.GetRetireSensorIds()) != 1 || got.GetRetireSensorIds()[0] != 11 {
		t.Errorf("confirmed request = %v", got)
	}
	if strings.Contains(rec.Body.String(), "Retire and rename") {
		t.Errorf("confirmation still shown after success: %q", rec.Body.String())
	}
}

func retireConsentFake(t *testing.T, ownedByCaller bool, sensors ...*leaflabapipb.SensorToRetire) *fakeLeafLabAPIClient {
	t.Helper()
	refusal, err := status.New(codes.FailedPrecondition, "retires sensors").
		WithDetails(&leaflabapipb.RetireConsentRequired{Sensors: sensors})
	if err != nil {
		t.Fatalf("WithDetails: %v", err)
	}
	return &fakeLeafLabAPIClient{
		renameSensorErr: refusal.Err(),
		boardDetailResp: &leaflabapipb.GetBoardDetailResponse{
			BoardId: 7, DeviceId: "leaflab-aaaaaaaaaaaa", OwnedByCaller: ownedByCaller,
			Sensors: []*leaflabapipb.SensorDetail{{SensorId: 10, SensorName: "old-name"}},
		},
	}
}

func htmxRename(app *App, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/sensors/10/rename", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.SetPathValue("sensor_id", "10")
	rec := httptest.NewRecorder()
	app.handleRenameSensor(rec, req)
	return rec
}

// The one-click path: posting exactly what the confirmation renders applies the
// rename with every listed sensor consented.
func TestHandleRenameSensor_RetireConsent_RenderedFormCarriesWholeSubmission(t *testing.T) {
	fake := retireConsentFake(t, true,
		&leaflabapipb.SensorToRetire{SensorId: 11, Name: "dead-probe", Need: "name"},
		&leaflabapipb.SensorToRetire{SensorId: 12, Name: "dead-light", Need: "hardware"})
	app := &App{api: &LeafLabClient{api: fake}}

	body := htmxRename(app, url.Values{"board_id": {"7"}, "name": {"canopy"}}).Body.String()

	var confirmForm string
	for _, f := range regexp.MustCompile(`(?s)<form.*?</form>`).FindAllString(body, -1) {
		if strings.Contains(f, "Retire and rename") {
			confirmForm = f
		}
	}
	if confirmForm == "" {
		t.Fatalf("no confirmation form in %q", body)
	}
	for _, want := range []string{"dead-probe", "dead-light", `hx-target="#sensor-row-10"`, `hx-swap="outerHTML"`, "Cancel"} {
		if !strings.Contains(confirmForm, want) {
			t.Errorf("confirmation missing %q in %q", want, confirmForm)
		}
	}
	form := url.Values{}
	for _, m := range regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(confirmForm, -1) {
		form.Add(m[1], m[2])
	}

	fake.renameSensorErr = nil
	rec := htmxRename(app, form)

	got := fake.lastRenameSensor
	if got.GetSensorId() != 10 || got.GetName() != "canopy" || !slices.Equal(got.GetRetireSensorIds(), []int64{11, 12}) {
		t.Errorf("confirmed request = %v", got)
	}
	if strings.Contains(rec.Body.String(), "Retire and rename") {
		t.Errorf("confirmation still shown after success: %q", rec.Body.String())
	}
}

func TestHandleRenameSensor_RetireConsent_NotOfferedToNonOwner(t *testing.T) {
	fake := retireConsentFake(t, false, &leaflabapipb.SensorToRetire{SensorId: 11, Name: "dead-probe", Need: "name"})
	app := &App{api: &LeafLabClient{api: fake}}

	body := htmxRename(app, url.Values{"board_id": {"7"}, "name": {"canopy"}}).Body.String()

	if strings.Contains(body, "Retire and rename") || strings.Contains(body, "retire_sensor_ids") {
		t.Errorf("non-owner offered retirement: %q", body)
	}
}

func TestHandleRenameSensor_RetireConsent_RefusalWithoutSensorsHasNoConfirmation(t *testing.T) {
	fake := retireConsentFake(t, true)
	fake.renameSensorErr = status.Error(codes.FailedPrecondition, "name already used")
	app := &App{api: &LeafLabClient{api: fake}}

	body := htmxRename(app, url.Values{"board_id": {"7"}, "name": {"canopy"}}).Body.String()

	if strings.Contains(body, "Retire and rename") || !strings.Contains(body, "text-error") {
		t.Errorf("want inline error and no confirmation: %q", body)
	}
}

func TestHandleRenameSensor_RetireConsent_MalformedIDIsRejected(t *testing.T) {
	fake := retireConsentFake(t, true)
	app := &App{api: &LeafLabClient{api: fake}}

	rec := htmxRename(app, url.Values{"board_id": {"7"}, "name": {"canopy"}, "retire_sensor_ids": {"x"}})

	if rec.Code != http.StatusBadRequest || fake.lastRenameSensor != nil {
		t.Errorf("code = %d, request = %v", rec.Code, fake.lastRenameSensor)
	}
}

// A typed refusal is shown as the API worded it, except to a non-owner.
func TestRenameSensorErrorMessage_TypedRefusal(t *testing.T) {
	typed := func(code codes.Code, message string) error {
		st, err := status.New(code, message).WithDetails(&errdetails.ErrorInfo{Domain: "leaflab", Reason: "NAME_INVALID"})
		require.NoError(t, err)
		return st.Err()
	}
	const why = `sensor name "a.b" must not contain '.'`
	assert.Equal(t, why, renameSensorErrorMessage(typed(codes.InvalidArgument, why)))
	assert.Equal(t, why, renameSensorErrorMessage(typed(codes.FailedPrecondition, why)))
	assert.Equal(t, "You do not own this board.", renameSensorErrorMessage(typed(codes.PermissionDenied, why)))
}

// The API client wraps RPC errors; the row must still show only the API's reason.
func TestHandleRenameSensor_TypedRefusal_ShowsOnlyTheReason(t *testing.T) {
	const why = `sensor name "bad.name" must not contain '.', '/', '+' or '#'`
	rowError := regexp.MustCompile(`<span class="text-xs text-error">([^<]*)</span>`)

	for _, code := range []codes.Code{codes.InvalidArgument, codes.FailedPrecondition} {
		t.Run(code.String(), func(t *testing.T) {
			st, err := status.New(code, why).WithDetails(&errdetails.ErrorInfo{Domain: "leaflab", Reason: "NAME_INVALID"})
			require.NoError(t, err)
			fake := retireConsentFake(t, true)
			fake.renameSensorErr = st.Err()
			app := &App{api: &LeafLabClient{api: fake}}

			body := htmxRename(app, url.Values{"board_id": {"7"}, "name": {"bad.name"}}).Body.String()

			match := rowError.FindStringSubmatch(body)
			require.NotNil(t, match, "no inline error in %q", body)
			assert.Equal(t, why, html.UnescapeString(match[1]))
			assert.NotContains(t, body, "rpc error")
			assert.NotContains(t, body, "failed to rename")
		})
	}
}

// retiredRowsBoard is a board as re-read after sensors 11 and 12 were retired;
// sensor 13 was retired earlier and sensor 14 is untouched.
func retiredRowsBoard() *leaflabapipb.GetBoardDetailResponse {
	retired := leaflabapipb.SensorState_SENSOR_STATE_RETIRED
	return &leaflabapipb.GetBoardDetailResponse{
		BoardId: 7, DeviceId: "leaflab-aaaaaaaaaaaa", OwnedByCaller: true,
		Sensors: []*leaflabapipb.SensorDetail{
			{SensorId: 10, SensorName: "canopy"},
			{SensorId: 11, SensorName: "canopy", State: retired},
			{SensorId: 12, SensorName: "dead-light", State: retired},
			{SensorId: 13, SensorName: "long-gone", State: retired},
			{SensorId: 14, SensorName: "bystander"},
		},
	}
}

var sensorRowPattern = regexp.MustCompile(`(?s)<tr[^>]*\sid="sensor-row-(\d+)"[^>]*>.*?</tr>`)

func sensorRowsByID(body string) map[string]string {
	rows := map[string]string{}
	for _, m := range sensorRowPattern.FindAllStringSubmatch(body, -1) {
		rows[m[1]] = m[0]
	}
	return rows
}

// A consented rename also swaps each retired sensor's row, and no other row.
func TestHandleRenameSensor_RetireConsent_RetiredRowsSwappedInPlace(t *testing.T) {
	app := &App{api: &LeafLabClient{api: &fakeLeafLabAPIClient{boardDetailResp: retiredRowsBoard()}}}

	body := htmxRename(app, url.Values{"board_id": {"7"}, "name": {"canopy"}, "retire_sensor_ids": {"11", "12"}}).Body.String()

	rows := sensorRowsByID(body)
	require.Len(t, rows, 3, "rows in %q", body)

	require.Contains(t, rows, "10")
	assert.Contains(t, rows["10"], "<span>canopy</span>")
	assert.NotContains(t, rows["10"], "Retired")
	assert.Contains(t, rows["10"], `hx-post="/sensors/10/retire"`)
	assert.NotContains(t, rows["10"], "hx-swap-oob")

	for _, id := range []string{"11", "12"} {
		require.Contains(t, rows, id)
		assert.Contains(t, rows[id], `hx-swap-oob="true"`)
		assert.Regexp(t, `class="badge[^"]*"[^>]*>\s*Retired\s*<`, rows[id])
		assert.NotContains(t, rows[id], "/retire\"")
		assert.NotContains(t, rows[id], ">Retire</button>")
		assert.NotContains(t, rows[id], "/rename\"")
	}
}

// A rename that is refused even with consent leaves the other rows alone.
func TestHandleRenameSensor_RetireConsent_FailedConfirmSwapsNoOtherRow(t *testing.T) {
	fake := &fakeLeafLabAPIClient{
		renameSensorErr: status.Error(codes.Internal, "boom"),
		boardDetailResp: retiredRowsBoard(),
	}
	app := &App{api: &LeafLabClient{api: fake}}

	body := htmxRename(app, url.Values{"board_id": {"7"}, "name": {"canopy"}, "retire_sensor_ids": {"11", "12"}}).Body.String()

	rows := sensorRowsByID(body)
	assert.Len(t, rows, 1, "rows in %q", body)
	assert.Contains(t, rows, "10")
}
