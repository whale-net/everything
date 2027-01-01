package boards

import (
	"errors"
	"fmt"
)

// WiringPin is one sensor pin and the board pin it connects to.
type WiringPin struct {
	SensorPin string `yaml:"sensor_pin" json:"sensor_pin"`
	BoardPin  string `yaml:"board_pin" json:"board_pin"`
	Note      string `yaml:"note,omitempty" json:"note,omitempty"`
}

// WiringEntry is one part's pin-by-pin wiring table for a board type.
type WiringEntry struct {
	Part             string      `yaml:"part" json:"part"`
	Aliases          []string    `yaml:"aliases,omitempty" json:"aliases,omitempty"`
	UnplugFirst      string      `yaml:"unplug_first" json:"unplug_first"`
	SupplyVoltage    string      `yaml:"supply_voltage" json:"supply_voltage"`
	Pins             []WiringPin `yaml:"pins" json:"pins"`
	I2CAddress       string      `yaml:"i2c_address" json:"i2c_address"`
	AddressSelect    string      `yaml:"address_select,omitempty" json:"address_select,omitempty"`
	PullUps          string      `yaml:"pull_ups" json:"pull_ups"`
	ChipSpecificPins []WiringPin `yaml:"chip_specific_pins,omitempty" json:"chip_specific_pins,omitempty"`
}

// ErrNoWiring reports that LeafLab has no wiring entry for a requested part.
var ErrNoWiring = errors.New(NoWiringAnswer)

// NoWiringError names the board type and part that have no wiring entry.
type NoWiringError struct {
	BoardType string
	Part      string
}

func (e *NoWiringError) Error() string {
	return fmt.Sprintf("no wiring for part %q on board type %q: %s", e.Part, e.BoardType, NoWiringAnswer)
}

// Is lets errors.Is(err, ErrNoWiring) match.
func (e *NoWiringError) Is(target error) bool {
	return target == ErrNoWiring
}

var errWiringNotImplemented = errors.New("wiring lookup: not implemented")

// Wiring returns the wiring table for part on boardType, matching the part
// name and its aliases case-insensitively. A part with no entry returns
// NoWiringError and no pin assignments.
func Wiring(boardType BoardType, part string) (WiringEntry, error) {
	return WiringEntry{}, errWiringNotImplemented
}
