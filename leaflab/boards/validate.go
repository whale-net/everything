package boards

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	configpb "github.com/whale-net/everything/firmware/proto/config"
)

// ErrIncompleteDescription reports a board description missing a required part.
var ErrIncompleteDescription = errors.New("incomplete board description")

// IncompleteDescriptionError names the board type and the part it is missing.
type IncompleteDescriptionError struct {
	BoardType   string
	MissingPart string
}

func (e *IncompleteDescriptionError) Error() string {
	return fmt.Sprintf("board type %q is missing %s", e.BoardType, e.MissingPart)
}

// Is lets errors.Is(err, ErrIncompleteDescription) match.
func (e *IncompleteDescriptionError) Is(target error) bool {
	return target == ErrIncompleteDescription
}

// RequiredWiringParts returns every configurable chip type from the firmware
// chip enum plus the TCA9548A multiplexer. Deriving the set from the enum
// means a chip added there without wiring fails validation.
func RequiredWiringParts() []string {
	values := make([]int32, 0, len(configpb.ChipType_name))
	for v := range configpb.ChipType_name {
		values = append(values, v)
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })

	parts := make([]string, 0, len(values)+1)
	for _, v := range values {
		if v == int32(configpb.ChipType_CHIP_TYPE_UNKNOWN) {
			continue
		}
		name := configpb.ChipType_name[v]
		if name == "" {
			continue
		}
		parts = append(parts, strings.TrimPrefix(name, "CHIP_TYPE_"))
	}
	return append(parts, MuxPart)
}

// Validate checks that description has every required section and wiring for
// every configurable chip type and the TCA9548A. A missing part returns
// IncompleteDescriptionError naming the board type and the missing part.
func Validate(description Description) error {
	boardType := string(description.Type)
	if strings.TrimSpace(boardType) == "" {
		return &IncompleteDescriptionError{BoardType: boardType, MissingPart: "board type"}
	}

	sections := []struct {
		name    string
		present bool
	}{
		{"identifying features", len(description.IdentifyingFeatures) > 0},
		{"pins", len(description.Pins) > 0},
		{"button and LED behaviour", len(description.ButtonLED) > 0},
		{"flashing", len(description.Flashing) > 0},
		{"provisioning", len(description.Provisioning) > 0},
		{"first reading", len(description.FirstReading) > 0},
		{"troubleshooting", len(description.Troubleshooting) > 0},
	}
	for _, section := range sections {
		if !section.present {
			return &IncompleteDescriptionError{BoardType: boardType, MissingPart: section.name}
		}
	}

	for _, part := range RequiredWiringParts() {
		if _, ok := description.findWiring(part); !ok {
			return &IncompleteDescriptionError{BoardType: boardType, MissingPart: "wiring for " + part}
		}
	}
	return nil
}
