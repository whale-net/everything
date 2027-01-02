package server

import (
	"context"
	"encoding/json"

	"github.com/google/jsonschema-go/jsonschema"
)

// Person is the acting person, taken only from the verified whagent-net claim.
type Person struct {
	SubjectIssuer string
	Subject       string
}

// ToolHandler answers one tool call with readable text; ctx carries the call deadline.
type ToolHandler func(ctx context.Context, person Person, input json.RawMessage) (string, error)

// ToolSpec describes one MCP tool. TimeoutResult is returned when the handler
// misses its deadline or fails unexpectedly.
type ToolSpec struct {
	Name          string
	Description   string
	InputSchema   *jsonschema.Schema
	Handler       ToolHandler
	TimeoutResult string
	Writes        bool
}
