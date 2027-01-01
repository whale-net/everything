package boards

import (
	"errors"
	"fmt"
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

var errValidateNotImplemented = errors.New("board description validation: not implemented")

// Validate checks that description has every required section and wiring for
// every configurable chip type and the TCA9548A. A missing part returns
// IncompleteDescriptionError naming the board type and the missing part.
func Validate(description Description) error {
	return errValidateNotImplemented
}
