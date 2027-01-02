package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/whale-net/everything/libs/go/mcpobs"
)

// Person is the acting person, taken only from the verified whagent-net token.
// SubjectIssuer and Subject identify the person; AgentID and SessionID are
// for logs and tracing only.
type Person struct {
	SubjectIssuer string
	Subject       string
	AgentID       string
	SessionID     string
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
	// OutcomeCode reads a refusal code from the handler's text when it is not "ok".
	OutcomeCode func(text string) string
}

// ToolDeadline bounds one handler call. A handler that misses it gets
// toolCancelGrace more to stop before the call answers TimeoutResult, so
// every call returns within the 10-second budget.
const (
	ToolDeadline    = 8 * time.Second
	toolCancelGrace = time.Second
)

// reservedToolName is claimed by whagent-net for its own tool search (FR8).
const reservedToolName = "search_tools"

// Outcome codes, attached to each call's span and to refusals.
const (
	outcomeOK           = "ok"
	outcomeInvalidInput = "invalid_input"
	outcomeUnknownTool  = "unknown_tool"
	outcomeTimeout      = "timeout"
	outcomeError        = "error"
	outcomeUnauth       = "unauthenticated"
)

// personExtraKey is the TokenInfo.Extra key the verified Person is stored under.
const personExtraKey = "fcm.mcp.person"

// registeredTool is a validated ToolSpec with its schema resolved for input checks.
type registeredTool struct {
	spec   ToolSpec
	schema *jsonschema.Resolved
}

// Registry owns the server's tools: it validates each ToolSpec up front, checks
// every call's input against the declared schema, and runs the handler under
// the deadline with one span per call.
type Registry struct {
	tools  map[string]registeredTool
	logger *slog.Logger
	tracer trace.Tracer
}

// NewRegistry validates specs and returns the registry. It refuses a
// reserved, duplicate or incomplete tool, and any schema that does not
// set additionalProperties to false.
func NewRegistry(specs []ToolSpec, logger *slog.Logger, tracer trace.Tracer) (*Registry, error) {
	r := &Registry{tools: make(map[string]registeredTool, len(specs)), logger: logger, tracer: tracer}
	for _, spec := range specs {
		if err := checkSpec(spec); err != nil {
			return nil, fmt.Errorf("tool %q: %w", spec.Name, err)
		}
		if _, dup := r.tools[spec.Name]; dup {
			return nil, fmt.Errorf("tool %q: registered twice", spec.Name)
		}
		resolved, err := spec.InputSchema.Resolve(&jsonschema.ResolveOptions{})
		if err != nil {
			return nil, fmt.Errorf("tool %q: input schema: %w", spec.Name, err)
		}
		r.tools[spec.Name] = registeredTool{spec: spec, schema: resolved}
	}
	return r, nil
}

func checkSpec(spec ToolSpec) error {
	switch {
	case spec.Name == "":
		return errors.New("empty name")
	case spec.Name == reservedToolName:
		return errors.New("name is reserved by whagent-net")
	case spec.Handler == nil:
		return errors.New("nil handler")
	case spec.TimeoutResult == "":
		return errors.New("empty timeout result")
	case spec.InputSchema == nil:
		return errors.New("nil input schema")
	case !isFalseSchema(spec.InputSchema.AdditionalProperties):
		return errors.New("input schema must set additionalProperties to false")
	}
	return nil
}

// isFalseSchema reports whether s is the JSON Schema `false` (jsonschema-go
// encodes it as not: {}).
func isFalseSchema(s *jsonschema.Schema) bool {
	return s != nil && s.Not != nil && reflect.DeepEqual(*s.Not, jsonschema.Schema{})
}

// Install adds every registered tool to srv, and the middleware that answers
// an unknown tool name with an ordinary result rather than a protocol error.
func (r *Registry) Install(srv *mcp.Server) {
	for name, t := range r.tools {
		srv.AddTool(&mcp.Tool{Name: name, Description: t.spec.Description, InputSchema: t.spec.InputSchema}, r.handle(t))
	}
	srv.AddReceivingMiddleware(r.unknownToolMiddleware)
}

func (r *Registry) unknownToolMiddleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if !ok || method != "tools/call" {
			return next(ctx, method, req)
		}
		if _, known := r.tools[call.Params.Name]; known {
			return next(ctx, method, req)
		}
		return textResult("no tool by that name on this server", true), nil
	}
}

// handle adapts one tool to the SDK's handler type. It never returns a Go
// error: every outcome is an ordinary result the model can read.
func (r *Registry) handle(t registeredTool) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		person, ok := personFrom(req)
		if !ok {
			return textResult(outcomeUnauth+": no verified whagent-net credential", true), nil
		}
		result, _, _ := mcpobs.InstrumentToolCall(ctx, r.tracer, r.logger, t.spec.Name, mcpobs.RequestHeader(req), nil,
			func(ctx context.Context) (*mcp.CallToolResult, struct{}, error) {
				return r.run(ctx, t, person, req.Params.Arguments), struct{}{}, nil
			})
		return result, nil
	}
}

// run validates input, runs the handler under the deadline, and maps every
// failure to an ordinary result.
func (r *Registry) run(ctx context.Context, t registeredTool, person Person, args json.RawMessage) *mcp.CallToolResult {
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.String("mcp.tool", t.spec.Name),
		attribute.String("agent.id", person.AgentID),
		attribute.String("whagent.session_id", person.SessionID),
		attribute.Bool("mcp.writes", t.spec.Writes),
	)

	input, err := checkInput(args, t.schema)
	if err != nil {
		span.SetAttributes(attribute.String("fcm.outcome", outcomeInvalidInput))
		r.logger.InfoContext(ctx, "tool input refused", "tool", t.spec.Name, "outcome", outcomeInvalidInput)
		return textResult(outcomeInvalidInput+": input does not match "+t.spec.Name+"'s schema; nothing was written", true)
	}

	type outcome struct {
		text string
		err  error
	}
	runCtx, cancel := context.WithTimeout(ctx, ToolDeadline)
	defer cancel()
	done := make(chan outcome, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- outcome{err: fmt.Errorf("handler panic: %v", p)}
			}
		}()
		text, err := t.spec.Handler(runCtx, person, input)
		done <- outcome{text: text, err: err}
	}()

	select {
	case o := <-done:
		if o.err != nil {
			r.logger.ErrorContext(ctx, "tool handler failed", "tool", t.spec.Name, "error", o.err.Error())
			span.SetAttributes(attribute.String("fcm.outcome", outcomeError))
			return textResult(t.spec.TimeoutResult, true)
		}
		code := outcomeOK
		if t.spec.OutcomeCode != nil {
			if c := t.spec.OutcomeCode(o.text); c != "" {
				code = c
			}
		}
		span.SetAttributes(attribute.String("fcm.outcome", code))
		return textResult(o.text, false)
	case <-runCtx.Done():
		cancel()
		// Give the handler a moment to stop, so nothing keeps running after the answer.
		select {
		case <-done:
		case <-time.After(toolCancelGrace):
		}
		r.logger.WarnContext(ctx, "tool deadline reached", "tool", t.spec.Name, "writes", t.spec.Writes)
		span.SetAttributes(attribute.String("fcm.outcome", outcomeTimeout))
		return textResult(t.spec.TimeoutResult, true)
	}
}

// checkInput decodes args and checks them against schema. A missing body is
// an empty object. The returned bytes are what the handler receives.
func checkInput(args json.RawMessage, schema *jsonschema.Resolved) (json.RawMessage, error) {
	raw := bytes.TrimSpace(args)
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	var instance any
	if err := json.Unmarshal(raw, &instance); err != nil {
		return nil, err
	}
	if err := schema.Validate(instance); err != nil {
		return nil, err
	}
	return raw, nil
}

func personFrom(req *mcp.CallToolRequest) (Person, bool) {
	if req.Extra == nil || req.Extra.TokenInfo == nil {
		return Person{}, false
	}
	person, ok := req.Extra.TokenInfo.Extra[personExtraKey].(Person)
	return person, ok
}

func textResult(text string, isError bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
		IsError: isError,
	}
}
