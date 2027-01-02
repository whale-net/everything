package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/pages"
)

func (app *App) listChipTypes(ctx context.Context) ([]*leaflabapipb.ChipTypeInfo, error) {
	resp, err := app.api.ListChipTypes(ctx)
	if err != nil {
		app.log().Warn("ListChipTypes failed", "err", err)
		return nil, err
	}
	return resp.GetChipTypes(), nil
}

// loadWiringHistory fetches every sensor's wiring periods concurrently. A
// failure leaves that sensor out and is returned.
func (app *App) loadWiringHistory(ctx context.Context, sensors []*leaflabapipb.SensorDetail) (map[int64][]*leaflabapipb.WiringPeriod, error) {
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		failure error
	)
	out := make(map[int64][]*leaflabapipb.WiringPeriod, len(sensors))
	for _, s := range sensors {
		id := s.GetSensorId()
		wg.Go(func() {
			resp, err := app.api.GetSensorWiringHistory(ctx, id)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				app.log().Warn("GetSensorWiringHistory failed", "sensor_id", id, "err", err)
				failure = err
				return
			}
			out[id] = resp.GetPeriods()
		})
	}
	wg.Wait()
	return out, failure
}

// parseWiring reads the wiring picker's fields. The channel means nothing on
// the direct bus.
func parseWiring(r *http.Request, addressField string) (pages.WiringChoice, *configpb.MuxHop, error) {
	var w pages.WiringChoice
	address, err := strconv.ParseUint(r.FormValue(addressField), 10, 32)
	if err != nil {
		return w, nil, fmt.Errorf("invalid %s", addressField)
	}
	w.Address = uint32(address)
	if r.FormValue("mux_address") == "" {
		return w, nil, nil
	}
	muxAddress, err := strconv.ParseUint(r.FormValue("mux_address"), 10, 32)
	if err != nil {
		return w, nil, errors.New("invalid mux_address")
	}
	channel, err := strconv.ParseUint(r.FormValue("mux_channel"), 10, 32)
	if err != nil {
		return w, nil, errors.New("invalid mux_channel")
	}
	w.MuxAddress, w.MuxChannel = uint32(muxAddress), uint32(channel)
	return w, &configpb.MuxHop{MuxAddress: w.MuxAddress, MuxChannel: w.MuxChannel}, nil
}

// consentedRetirements returns the listed sensor ids, only when the
// confirmation button submitted the form.
func consentedRetirements(r *http.Request) ([]int64, error) {
	if r.PostFormValue("confirm_retire") != "1" {
		return nil, nil
	}
	var ids []int64
	for _, v := range r.PostForm["retire_sensor_ids"] {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, errors.New("invalid retire_sensor_ids")
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// chipFormState turns a refused add or rewire into what its form shows.
func (app *App) chipFormState(err error, boardID int64) pages.ChipFormState {
	if sensors := sensorsToRetire(err); len(sensors) > 0 {
		return pages.ChipFormState{Retire: sensors}
	}
	// errors.As keeps the API's own message; status.FromError would rewrite it.
	if refusal, ok := ownerOnlyRefusalMessage(err); ok {
		return pages.ChipFormState{Err: refusal}
	}
	var gs interface{ GRPCStatus() *status.Status }
	if errors.As(err, &gs) {
		switch st := gs.GRPCStatus(); st.Code() {
		case codes.PermissionDenied:
			return pages.ChipFormState{Err: "You do not own this board."}
		case codes.InvalidArgument, codes.FailedPrecondition, codes.NotFound:
			app.log().Info("sensor change refused", "board_id", boardID, "err", err)
			return pages.ChipFormState{Err: st.Message()}
		}
	}
	app.log().Warn("sensor change failed", "board_id", boardID, "err", err)
	return pages.ChipFormState{Err: "Could not send the change. Try again."}
}

// handleAddChip submits the add-chip form and re-renders its card.
func (app *App) handleAddChip(w http.ResponseWriter, r *http.Request) {
	boardID, err := strconv.ParseInt(r.PathValue("board_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	chipType, err := strconv.ParseInt(r.FormValue("chip_type"), 10, 32)
	if err != nil {
		http.Error(w, "invalid chip_type", http.StatusBadRequest)
		return
	}
	wiring, mux, err := parseWiring(r, fmt.Sprintf("i2c_address_%d", chipType))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	retire, err := consentedRetirements(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	form := pages.AddChipForm{
		BoardID: boardID, ChipType: configpb.ChipType(chipType), Wiring: wiring,
		Names: map[firmwarepb.SensorType]string{},
	}
	req := &leaflabapipb.AddSensorChipRequest{
		BoardId: boardID, ChipType: form.ChipType, I2CAddress: wiring.Address, Mux: mux, RetireSensorIds: retire,
	}
	form.ChipTypes, form.LoadErr = app.listChipTypes(r.Context())
	for _, chip := range form.ChipTypes {
		if chip.GetChipType() != form.ChipType {
			continue
		}
		for _, m := range chip.GetMeasurements() {
			name := strings.TrimSpace(r.FormValue(fmt.Sprintf("name_%d_%d", chipType, m.GetSensorType())))
			if name == "" {
				continue
			}
			form.Names[m.GetSensorType()] = name
			req.Sensors = append(req.Sensors, &leaflabapipb.ChipSensorName{SensorType: m.GetSensorType(), Name: name})
		}
	}

	if form.LoadErr == nil {
		if _, err := app.api.AddSensorChip(r.Context(), req); err != nil {
			if app.redirectToLoginOnUnauthenticated(w, r, err) {
				return
			}
			form.State = app.chipFormState(err, boardID)
		} else {
			form = pages.AddChipForm{BoardID: boardID, ChipTypes: form.ChipTypes, State: pages.ChipFormState{Sent: true}}
		}
	}

	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, fmt.Sprintf("/boards/%d?tab=edit", boardID), http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	if err := pages.AddChipCard(form).Render(r.Context(), w); err != nil {
		app.log().Error("failed to render add chip card", "board_id", boardID, "err", err)
	}
}

// handleRewireChip submits one chip's move form and re-renders that chip.
func (app *App) handleRewireChip(w http.ResponseWriter, r *http.Request) {
	sensorID, err := strconv.ParseInt(r.PathValue("sensor_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	boardID, err := strconv.ParseInt(r.FormValue("board_id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	wiring, mux, err := parseWiring(r, "i2c_address")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	retire, err := consentedRetirements(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	state := pages.ChipFormState{Sent: true}
	if _, err := app.api.RewireChip(r.Context(), &leaflabapipb.RewireChipRequest{
		SensorId: sensorID, I2CAddress: wiring.Address, Mux: mux, RetireSensorIds: retire,
	}); err != nil {
		if app.redirectToLoginOnUnauthenticated(w, r, err) {
			return
		}
		state = app.chipFormState(err, boardID)
	}

	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, fmt.Sprintf("/boards/%d?tab=edit", boardID), http.StatusSeeOther)
		return
	}
	detail, err := app.api.GetBoardDetail(r.Context(), boardID)
	if err != nil {
		if st, ok := status.FromError(err); ok && st.Code() == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		app.log().Warn("GetBoardDetail failed while rendering chip", "board_id", boardID, "err", err)
		http.Error(w, "Failed to reload board", http.StatusInternalServerError)
		return
	}
	chipTypes, _ := app.listChipTypes(r.Context())
	form, ok := rewireFormFor(pages.RewireChipForms(boardID, detail.GetSensors(), chipTypes), detail.GetSensors(), sensorID)
	if !ok {
		http.NotFound(w, r)
		return
	}
	form.Selected, form.State = wiring, state
	w.Header().Set("Content-Type", "text/html")
	if err := pages.RewireChip(form).Render(r.Context(), w); err != nil {
		app.log().Error("failed to render chip", "sensor_id", sensorID, "err", err)
	}
}

// rewireFormFor finds the chip carrying sensorID, keeping sensorID as its
// handle so the swap target is the element that was submitted.
func rewireFormFor(forms []pages.RewireChipForm, sensors []*leaflabapipb.SensorDetail, sensorID int64) (pages.RewireChipForm, bool) {
	var name string
	for _, s := range sensors {
		if s.GetSensorId() == sensorID {
			name = s.GetSensorName()
		}
	}
	for _, f := range forms {
		for _, n := range f.SensorNames {
			if name != "" && n == name {
				f.SensorID = sensorID
				return f, true
			}
		}
	}
	return pages.RewireChipForm{}, false
}
