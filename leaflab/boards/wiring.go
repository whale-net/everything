package boards

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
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

// MuxPart is the multiplexer part every description must give wiring for.
const MuxPart = "TCA9548A"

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

// normalizePart compares part names and aliases ignoring case, spaces and
// punctuation, so "SHT31-D", "sht31 d" and "SHT31D" all match.
func normalizePart(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// IsMuxLayoutRequest reports whether part asks for a multiplexer layout plan
// rather than one part's wiring table. LeafLab answers such a request with
// MuxPlanningAnswer and proposes no layout.
func IsMuxLayoutRequest(part string) bool {
	p := strings.ToLower(strings.TrimSpace(part))
	if p == "" {
		return false
	}
	for _, word := range []string{"layout", "plan", "arrange", "which channel", "channel for", "channels for"} {
		if strings.Contains(p, word) {
			return true
		}
	}
	if strings.ContainsAny(p, ",;+&") {
		return true
	}
	muxMentioned := strings.Contains(p, "tca9548a") || strings.Contains(p, "mux") ||
		strings.Contains(p, "multiplexer") || strings.Contains(p, "hw-617") || strings.Contains(p, "hw617")
	if !muxMentioned {
		return false
	}
	for _, sensor := range []string{"sht", "bh1750", "ccs811", "gy-302", "gy302", "cjcmcu"} {
		if strings.Contains(p, sensor) {
			return true
		}
	}
	return false
}

// findWiring matches part against the description's wiring entries, comparing
// each part name and alias after normalizePart.
func (d Description) findWiring(part string) (WiringEntry, bool) {
	want := normalizePart(part)
	if want == "" {
		return WiringEntry{}, false
	}
	for _, entry := range d.Wiring {
		if normalizePart(entry.Part) == want {
			return entry, true
		}
		for _, alias := range entry.Aliases {
			if normalizePart(alias) == want {
				return entry, true
			}
		}
	}
	return WiringEntry{}, false
}

// Wiring returns the wiring table for part on boardType, matching the part
// name and its aliases case-insensitively. A part with no entry returns
// NoWiringError and no pin assignments.
func Wiring(boardType BoardType, part string) (WiringEntry, error) {
	c, err := Default()
	if err != nil {
		return WiringEntry{}, err
	}
	return c.Wiring(boardType, part)
}

// Wiring returns the wiring table for part on boardType from catalog c.
func (c *Catalog) Wiring(boardType BoardType, part string) (WiringEntry, error) {
	desc, err := c.GetBoardDescription(boardType)
	if err != nil {
		return WiringEntry{}, err
	}
	if entry, ok := desc.findWiring(part); ok {
		return entry, nil
	}
	return WiringEntry{}, &NoWiringError{BoardType: string(boardType), Part: part}
}
