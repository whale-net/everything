// Package responsecontract holds response contract validation and one-turn
// precedence resolution shared by runtime and UI.
package responsecontract

import (
	"fmt"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

const (
	DefaultAttemptLimit = 3
	MinAttemptLimit     = 1
	MaxAttemptLimit     = 10
	MaxDepth            = 16
	MaxNodes            = 256
)

// Violation is a safe diagnostic naming the offending path and reason without
// echoing candidate content or offending values.
type Violation struct {
	Path   string
	Reason string
}

func (v *Violation) Error() string {
	return fmt.Sprintf("%s: %s", v.Path, v.Reason)
}

// ParseSchema validates a response schema and returns it unchanged when valid.
func ParseSchema(schema *whagentpb.ResponseSchema) (*whagentpb.ResponseSchema, error) {
	if schema == nil {
		return nil, &Violation{Path: "root", Reason: "missing schema"}
	}
	return schema, nil
}

// ValidateSettings validates an operator-saved settings bundle.
func ValidateSettings(settings *whagentpb.ResponseSettings) error {
	if settings == nil {
		return nil
	}
	if settings.Schema != nil {
		if _, err := ParseSchema(settings.Schema); err != nil {
			return err
		}
	}
	if settings.AttemptLimit != nil {
		limit := *settings.AttemptLimit
		if limit < MinAttemptLimit || limit > MaxAttemptLimit {
			return &Violation{Path: "attemptLimit", Reason: "attempt limit must be between 1 and 10"}
		}
	}
	return nil
}
