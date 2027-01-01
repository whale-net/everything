// Package muxplan plans how to wire requested sensors through a board's
// multiplexer around the board's current configuration, with no two sensors
// reachable together sharing an I2C address.
package muxplan

import (
	"errors"
	"fmt"

	"github.com/whale-net/everything/leaflab/boards"
)

// MuxHop is one multiplexer position: the multiplexer's I2C address and the
// channel its sensor is plugged into.
type MuxHop struct {
	MuxAddress uint32 `json:"mux_address"`
	MuxChannel uint32 `json:"mux_channel"`
}

// Sensor is one sensor in the board's current configuration.
type Sensor struct {
	SensorID   int64    `json:"sensor_id"`
	Name       string   `json:"name"`
	ChipType   string   `json:"chip_type,omitempty"`
	I2CAddress *uint32  `json:"i2c_address,omitempty"`
	MuxPath    []MuxHop `json:"mux_path,omitempty"`
	State      string   `json:"state,omitempty"`
	Disabled   bool     `json:"disabled,omitempty"`
}

// RequestedPart is one part the user wants to add.
type RequestedPart struct {
	Part       string  `json:"part"`
	ChipType   string  `json:"chip_type,omitempty"`
	I2CAddress *uint32 `json:"i2c_address,omitempty"`
}

// Mux is the multiplexer's address and wiring connections used by the plan.
type Mux struct {
	Address    uint32              `json:"address"`
	AddressHex string              `json:"address_hex"`
	Wiring     *boards.WiringEntry `json:"wiring,omitempty"`
}

// Placement is where one requested part connects and the mux position to
// configure for it.
type Placement struct {
	Part          string              `json:"part"`
	ChipType      string              `json:"chip_type,omitempty"`
	I2CAddress    uint32              `json:"i2c_address"`
	I2CAddressHex string              `json:"i2c_address_hex"`
	MuxPath       []MuxHop            `json:"mux_path,omitempty"`
	Position      string              `json:"position" jsonschema:"main bus or channel N"`
	Wiring        *boards.WiringEntry `json:"wiring,omitempty"`
	WiringAnswer  string              `json:"wiring_answer,omitempty"`
}

// MovedSensor is an existing sensor the plan moves to a new mux position.
type MovedSensor struct {
	SensorID     int64    `json:"sensor_id"`
	Name         string   `json:"name"`
	From         []MuxHop `json:"from,omitempty"`
	To           []MuxHop `json:"to,omitempty"`
	FromPosition string   `json:"from_position"`
	ToPosition   string   `json:"to_position"`
	HistoryNote  string   `json:"history_note"`
}

// RetiredSensor is an existing sensor the plan retires to make room.
type RetiredSensor struct {
	SensorID    int64  `json:"sensor_id"`
	Name        string `json:"name"`
	HistoryNote string `json:"history_note"`
}

// Layout is the plan for the multiplexer and requested parts.
type Layout struct {
	Mux         *Mux            `json:"mux,omitempty"`
	UnplugFirst string          `json:"unplug_first"`
	Placements  []Placement     `json:"placements"`
	Moved       []MovedSensor   `json:"moved,omitempty"`
	Retired     []RetiredSensor `json:"retired,omitempty"`
	Notes       []string        `json:"notes,omitempty"`
}

// ErrCannotFit reports that the requested set cannot be fitted around the
// board's current configuration.
var ErrCannotFit = errors.New("cannot fit requested parts on this board")

// CannotFitError names why the requested set cannot be fitted.
type CannotFitError struct {
	Reason string
}

func (e *CannotFitError) Error() string {
	return fmt.Sprintf("cannot fit requested parts: %s", e.Reason)
}

// Is lets errors.Is(err, ErrCannotFit) match.
func (e *CannotFitError) Is(target error) bool {
	return target == ErrCannotFit
}

var errPlanNotImplemented = errors.New("mux wiring planning: not implemented")

// Plan plans multiplexer wiring around current for the requested parts using
// the board's wiring entries. Existing sensors are moved or retired only when
// named in the returned plan, with what happens to their reading history.
func Plan(current []Sensor, requested []RequestedPart, wiring []boards.WiringEntry) (Layout, error) {
	return Layout{}, errPlanNotImplemented
}
