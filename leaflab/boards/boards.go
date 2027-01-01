// Package boards serves LeafLab's board knowledge as looked-up data: one YAML
// description per board type under data/, loaded without touching Go code.
package boards

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

//go:embed data/*.yaml
var embeddedData embed.FS

// BoardType is the stable key for a supported board, e.g. "elegoo_esp32".
type BoardType string

// Pin is one board header pin and the function it carries.
type Pin struct {
	Name     string `yaml:"name"`
	GPIO     string `yaml:"gpio,omitempty"`
	Function string `yaml:"function,omitempty"`
}

// Step is one instruction followed by what the user should see when it worked.
type Step struct {
	Do    string `yaml:"do"`
	Check string `yaml:"check,omitempty"`
}

// Entry is a titled block of guidance used by the mode, button/LED, flashing
// and provisioning sections.
type Entry struct {
	Title   string `yaml:"title"`
	Summary string `yaml:"summary,omitempty"`
	Steps   []Step `yaml:"steps,omitempty"`
}

// Troubleshooting is one symptom with its cause and next step.
type Troubleshooting struct {
	Symptom  string   `yaml:"symptom"`
	Aliases  []string `yaml:"aliases,omitempty"`
	Cause    string   `yaml:"cause"`
	NextStep string   `yaml:"next_step"`
}

// Description is one board's looked-up knowledge, loaded from data/<file>.yaml.
type Description struct {
	Type                BoardType         `yaml:"type"`
	Name                string            `yaml:"name"`
	IdentifyingFeatures []string          `yaml:"identifying_features"`
	Pins                []Pin             `yaml:"pins"`
	ButtonLED           []Entry           `yaml:"button_led"`
	Modes               []Entry           `yaml:"modes"`
	Flashing            []Entry           `yaml:"flashing"`
	Provisioning        []Entry           `yaml:"provisioning"`
	FirstReading        []Entry           `yaml:"first_reading"`
	Troubleshooting     []Troubleshooting `yaml:"troubleshooting"`
	Wiring              []WiringEntry     `yaml:"wiring,omitempty"`
	BoardOnlySettings   []string          `yaml:"board_only_settings,omitempty"`
}

// NoWiringAnswer is the explicit answer for a board with no wiring entries.
// LeafLab never invents pin assignments.
const NoWiringAnswer = "LeafLab has no wiring for this."

// MuxPlanningAnswer points a multiplexer layout request at plan_mux_wiring,
// and keeps the refusal when that tool is not available to the caller.
const MuxPlanningAnswer = "Multiplexer layout planning is offered by the plan_mux_wiring tool: ask it for a plan for your board. If plan_mux_wiring is not available to you, say LeafLab cannot yet plan one and propose no layout."

// ErrUnsupportedBoardType reports a board type that has no description loaded.
var ErrUnsupportedBoardType = errors.New("unsupported board type")

// UnsupportedBoardTypeError names the board type that has no description.
type UnsupportedBoardTypeError struct {
	BoardType string
}

func (e *UnsupportedBoardTypeError) Error() string {
	return fmt.Sprintf("unsupported board type %q", e.BoardType)
}

// Is lets errors.Is(err, ErrUnsupportedBoardType) match.
func (e *UnsupportedBoardTypeError) Is(target error) bool {
	return target == ErrUnsupportedBoardType
}

// WiringEntries returns the board's wiring entries, or NoWiringAnswer when the
// board has none.
func (d Description) WiringEntries() ([]WiringEntry, string) {
	if len(d.Wiring) == 0 {
		return nil, NoWiringAnswer
	}
	return d.Wiring, ""
}

// ErrSymptomNotFound reports a symptom with no troubleshooting entry.
var ErrSymptomNotFound = errors.New("no troubleshooting entry for symptom")

// SymptomNotFoundError names the board type and symptom that did not match.
type SymptomNotFoundError struct {
	BoardType string
	Symptom   string
}

func (e *SymptomNotFoundError) Error() string {
	return fmt.Sprintf("no troubleshooting for symptom %q on board type %q", e.Symptom, e.BoardType)
}

// Is lets errors.Is(err, ErrSymptomNotFound) match.
func (e *SymptomNotFoundError) Is(target error) bool {
	return target == ErrSymptomNotFound
}

// Catalog holds every loaded board description keyed by its type field.
type Catalog struct {
	descriptions map[BoardType]Description
}

// Load reads every *.yaml file directly under fsys and indexes it by its type
// field. A file without a type or a duplicate type is an error.
func Load(fsys fs.FS) (*Catalog, error) {
	files, err := fs.Glob(fsys, "*.yaml")
	if err != nil {
		return nil, fmt.Errorf("list board descriptions: %w", err)
	}
	sort.Strings(files)

	catalog := &Catalog{descriptions: make(map[BoardType]Description, len(files))}
	for _, file := range files {
		data, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, fmt.Errorf("read board description %s: %w", file, err)
		}
		var desc Description
		if err := yaml.Unmarshal(data, &desc); err != nil {
			return nil, fmt.Errorf("parse board description %s: %w", file, err)
		}
		if strings.TrimSpace(string(desc.Type)) == "" {
			return nil, fmt.Errorf("board description %s is missing a type", file)
		}
		if _, dup := catalog.descriptions[desc.Type]; dup {
			return nil, fmt.Errorf("board description %s repeats board type %q", file, desc.Type)
		}
		catalog.descriptions[desc.Type] = desc
	}
	return catalog, nil
}

var (
	defaultOnce sync.Once
	defaultCat  *Catalog
	defaultErr  error
)

// Default returns the catalog built from the embedded data files.
func Default() (*Catalog, error) {
	defaultOnce.Do(func() {
		sub, err := fs.Sub(embeddedData, "data")
		if err != nil {
			defaultErr = fmt.Errorf("open embedded board data: %w", err)
			return
		}
		defaultCat, defaultErr = Load(sub)
	})
	return defaultCat, defaultErr
}

// ListBoardTypes returns every loaded board type in sorted order.
func (c *Catalog) ListBoardTypes() []BoardType {
	types := make([]BoardType, 0, len(c.descriptions))
	for t := range c.descriptions {
		types = append(types, t)
	}
	sort.Slice(types, func(i, j int) bool { return types[i] < types[j] })
	return types
}

// GetBoardDescription returns the one description for boardType. An unknown
// type returns UnsupportedBoardTypeError and no board facts.
func (c *Catalog) GetBoardDescription(boardType BoardType) (Description, error) {
	desc, ok := c.descriptions[boardType]
	if !ok {
		return Description{}, &UnsupportedBoardTypeError{BoardType: string(boardType)}
	}
	return desc, nil
}

// TroubleshootBoard returns the troubleshooting entry matching symptom on
// boardType, comparing case-insensitively against each entry's primary symptom
// and aliases.
func (c *Catalog) TroubleshootBoard(boardType BoardType, symptom string) (Troubleshooting, error) {
	desc, err := c.GetBoardDescription(boardType)
	if err != nil {
		return Troubleshooting{}, err
	}
	want := normalizeSymptom(symptom)
	for _, entry := range desc.Troubleshooting {
		if normalizeSymptom(entry.Symptom) == want {
			return entry, nil
		}
		for _, alias := range entry.Aliases {
			if normalizeSymptom(alias) == want {
				return entry, nil
			}
		}
	}
	return Troubleshooting{}, &SymptomNotFoundError{BoardType: string(boardType), Symptom: symptom}
}

func normalizeSymptom(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// ListBoardTypes returns every board type in the embedded catalog.
func ListBoardTypes() ([]BoardType, error) {
	c, err := Default()
	if err != nil {
		return nil, err
	}
	return c.ListBoardTypes(), nil
}

// GetBoardDescription returns boardType's description from the embedded catalog.
func GetBoardDescription(boardType BoardType) (Description, error) {
	c, err := Default()
	if err != nil {
		return Description{}, err
	}
	return c.GetBoardDescription(boardType)
}

// TroubleshootBoard looks up symptom on boardType in the embedded catalog.
func TroubleshootBoard(boardType BoardType, symptom string) (Troubleshooting, error) {
	c, err := Default()
	if err != nil {
		return Troubleshooting{}, err
	}
	return c.TroubleshootBoard(boardType, symptom)
}
