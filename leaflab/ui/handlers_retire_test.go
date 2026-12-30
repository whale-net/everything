package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

type retirePageFake struct {
	*chipPageFake
	retireErr error
	retired   []int64
}

func (f *retirePageFake) RetireSensor(_ context.Context, in *leaflabapipb.RetireSensorRequest, _ ...grpc.CallOption) (*leaflabapipb.RetireSensorResponse, error) {
	f.retired = append(f.retired, in.GetSensorId())
	if f.retireErr != nil {
		return nil, f.retireErr
	}
	f.boardDetailResp.Sensors[0].State = leaflabapipb.SensorState_SENSOR_STATE_RETIRED
	return &leaflabapipb.RetireSensorResponse{}, nil
}

const retireAction = `hx-post="/sensors/10/retire"`

func TestEditTab_RetireIsOwnerOnlyAndConfirmed(t *testing.T) {
	body := chipBoardPage(t, newChipPageFake(true), "edit")
	assert.Contains(t, body, retireAction)
	assert.Contains(t, body, `hx-confirm="Retire canopy-temp? The board stops reading it. Past readings are kept, and adding it again under its name continues its history."`)

	assert.NotContains(t, chipBoardPage(t, newChipPageFake(false), "edit"), retireAction)
}

func TestHandleRetireSensor(t *testing.T) {
	post := func(f *retirePageFake) string {
		app := &App{api: &LeafLabClient{api: f}}
		return postChipForm(t, app.handleRetireSensor, "sensor_id", "10", rewireChipValues())
	}

	f := &retirePageFake{chipPageFake: newChipPageFake(true)}
	body := post(f)
	assert.Equal(t, []int64{10}, f.retired)
	assert.Contains(t, body, `id="board-page"`)
	assert.Contains(t, body, "Retired")
	// Nothing is left to do with a retired sensor, on its row or its chip.
	assert.NotContains(t, body, retireAction)
	assert.NotContains(t, body, `hx-post="/sensors/10/rename"`)
	assert.NotContains(t, body, `hx-post="/sensors/10/rewire"`)

	refused := &retirePageFake{chipPageFake: newChipPageFake(true), retireErr: status.Error(codes.PermissionDenied, "no")}
	body = post(refused)
	assert.Contains(t, body, "You do not own this board.")
	assert.Contains(t, body, retireAction)
}
