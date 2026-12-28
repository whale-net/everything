package server

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Registry wraps *mcp.Server so every krill tool is registered through
// RegisterRead, RegisterSideEffectRead, RegisterWrite, RegisterOpsRead or
// RegisterOpsWrite rather than mcp.AddTool directly. That one path gives
// every tool its persona check and tracing, and classifies it, which is what
// lets a read-only Registry leave out everything that is not a pure read.
type Registry struct {
	server       *mcp.Server
	readOnly     bool
	needsSession bool
}

// NewRegistry wraps srv and adds every tool registered through it.
func NewRegistry(srv *mcp.Server) *Registry {
	return &Registry{server: srv}
}

// NewReadOnlyRegistry wraps srv and adds only tools that change nothing; any
// other registration is silently left out, so the same bundles can be used.
func NewReadOnlyRegistry(srv *mcp.Server) *Registry {
	return &Registry{server: srv, readOnly: true}
}

// NeedsKrillSession reports whether any tool added so far takes a
// krill_session_id, which only init_session can mint.
func (r *Registry) NeedsKrillSession() bool { return r.needsSession }

// toolKind classifies a tool by what calling it can change.
type toolKind int

const (
	// kindUnclassified is the zero value so that a registration path which
	// forgets to classify a tool keeps it out of read-only servers.
	kindUnclassified toolKind = iota
	kindRead
	kindSideEffectRead
	kindWrite
)

// addTool is the only caller of mcp.AddTool in krill.
func addTool[In, Out any](reg *Registry, kind toolKind, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	if reg.readOnly && kind != kindRead {
		return
	}
	mcp.AddTool(reg.server, tool, h)
	reg.needsSession = reg.needsSession || takesKrillSession[In](tool)
}

// takesKrillSession reports whether tool's input schema has a
// krill_session_id property, using the schema mcp.AddTool advertises: the
// tool's own when set, otherwise the one inferred from In.
func takesKrillSession[In any](tool *mcp.Tool) bool {
	schema := tool.InputSchema
	if schema == nil {
		inferred, err := jsonschema.For[In](&jsonschema.ForOptions{})
		if err != nil {
			panic(fmt.Errorf("krill/mcp/server: input schema of %s: %w", tool.Name, err))
		}
		schema = inferred
	}
	raw, err := json.Marshal(schema)
	if err != nil {
		panic(fmt.Errorf("krill/mcp/server: input schema of %s: %w", tool.Name, err))
	}
	var object struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &object); err != nil {
		panic(fmt.Errorf("krill/mcp/server: input schema of %s: %w", tool.Name, err))
	}
	_, ok := object.Properties["krill_session_id"]
	return ok
}

// readPersonas are the personas that may call any read tool.
var readPersonas = []Persona{PersonaReader, PersonaSwarmOperator, PersonaAgent}

// RegisterRead adds a tool that changes nothing. Use RegisterSideEffectRead
// for a read that can create or change a record.
//
// Every call requires a Persona to have been resolved by PersonaMiddleware
// or WhagentPersonaMiddleware before h runs (NFR1: authorization is by persona, never individual identity), and
// admits exactly reader, operator, and agent -- there is no per-tool
// allow-list on the read side. A call with no resolved persona is rejected
// before h is ever entered. Every call -- authorized or rejected -- is
// traced and logged by instrumentToolCall (observability.go).
func RegisterRead[In, Out any](reg *Registry, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	registerRead(reg, kindRead, tool, h)
}

// RegisterSideEffectRead adds a read that can create or change a krill record
// while answering. Callers and their access are the same as RegisterRead; the
// only difference is that a read-only Registry leaves it out.
func RegisterSideEffectRead[In, Out any](reg *Registry, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	registerRead(reg, kindSideEffectRead, tool, h)
}

func registerRead[In, Out any](reg *Registry, kind toolKind, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	wrapped := func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		return instrumentToolCall(ctx, tool.Name, req, func(ctx context.Context) (*mcp.CallToolResult, Out, error) {
			var zero Out
			persona := PersonaFromContext(ctx)
			if persona == "" {
				return nil, zero, fmt.Errorf("unauthenticated: no caller persona resolved")
			}
			if !personaAllowed(persona, readPersonas) {
				return nil, zero, fmt.Errorf("forbidden: persona %q may not call %s", persona, tool.Name)
			}
			return h(ctx, req, in)
		})
	}
	addTool(reg, kind, tool, wrapped)
}

// RegisterWrite adds a write tool to whichever server reg backs, unless reg
// is read-only. Exactly like RegisterRead, every call requires a Persona to
// have been resolved before h runs.
//
// allowedPersonas is the explicit per-tool allow-list: every persona not
// named in it is rejected, and an empty list rejects every persona (fail
// closed -- a write tool never defaults to "anyone"). Reader is never
// listed. Every allow-list in this package includes PersonaSwarmOperator
// (issue #2926): an allow-list naming only PersonaAgent and/or
// PersonaRequirementContributor made the tool unreachable end-to-end from
// any mcpauth-authenticated caller, including every krill-design/krill-work
// subagent, which share the parent session's mcpauth connection and can
// never resolve PersonaAgent themselves (that persona is produced only by
// the whagent-net front door, whagent_auth.go). This is deliberately an
// allow-list per tool, not a policy engine -- nothing in this milestone
// needs more than that.
//
// This mirrors audience_score_system/mcp/server/registry.go's
// RegisterRead/RegisterWrite split in spirit -- persona gating stands in
// for that package's ChannelScoped authorization check, and this
// package's own instrumentToolCall (observability.go) mirrors that
// package's tracing/logging wrapper -- but the precedent draws one more
// distinction this function deliberately does NOT carry over:
//
//   - Idempotency (that package's WriteMutate/WriteRender split, guarded by
//     store.Idempotency/IdempotencyKeyed). No FR or NFR in this milestone
//     requires replay-safety for a write tool call, unlike
//     audience_score_system's NFR2/LB4 -- wiring an idempotency guard here
//     with nothing driving the requirement would be unused machinery, not
//     a genuine carry-over of the precedent's reasoning.
//
// Krill-session gating -- every write tool's HTTP twin requires a valid
// X-Krill-Session-Id (api/handlers/gate.go's RequireSession) -- is also
// deliberately NOT handled here. Persona is resolved once, from ctx, by
// middleware this package already owns; a krill session id is instead a
// per-call INPUT field each tool's In type carries, and validating it
// needs a store.SessionStore this package has never depended on and still
// does not (../../ARCHITECTURE.md's "the separate krill/mcp binary...
// never touches krill_session" -- corrected in place by this task to
// describe krill/mcp/tools instead, which now does). See that package's
// design.go for the one factored session check every write tool calls
// before h's mutation runs, mirroring krill/importer's own direct-to-store
// requireSession for a caller that cannot wrap itself in HTTP middleware
// either.
func RegisterWrite[In, Out any](reg *Registry, tool *mcp.Tool, allowedPersonas []Persona, h mcp.ToolHandlerFor[In, Out]) {
	wrapped := func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		return instrumentToolCall(ctx, tool.Name, req, func(ctx context.Context) (*mcp.CallToolResult, Out, error) {
			var zero Out
			persona := PersonaFromContext(ctx)
			if persona == "" {
				return nil, zero, fmt.Errorf("unauthenticated: no caller persona resolved")
			}
			if !personaAllowed(persona, allowedPersonas) {
				return nil, zero, fmt.Errorf("forbidden: persona %q may not call %s", persona, tool.Name)
			}
			return h(ctx, req, in)
		})
	}
	addTool(reg, kindWrite, tool, wrapped)
}

// personaAllowed reports whether persona appears in allowed.
func personaAllowed(persona Persona, allowed []Persona) bool {
	for _, p := range allowed {
		if p == persona {
			return true
		}
	}
	return false
}

// registerOpsGated is the persona gate RegisterOpsRead and RegisterOpsWrite
// share: exactly PersonaSwarmOperator may reach h, fixed rather than taken
// as an allow-list parameter. The check is on the tool, so it holds on any
// server the tool is registered on, not only the /mcp/ops one. Mirrors
// RegisterRead/RegisterWrite's own "no resolved persona -> unauthenticated"
// gate first.
func registerOpsGated[In, Out any](reg *Registry, kind toolKind, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	wrapped := func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		return instrumentToolCall(ctx, tool.Name, req, func(ctx context.Context) (*mcp.CallToolResult, Out, error) {
			var zero Out
			persona := PersonaFromContext(ctx)
			if persona == "" {
				return nil, zero, fmt.Errorf("unauthenticated: no caller persona resolved")
			}
			if persona != PersonaSwarmOperator {
				return nil, zero, fmt.Errorf("forbidden: persona %q may not call %s", persona, tool.Name)
			}
			return h(ctx, req, in)
		})
	}
	addTool(reg, kind, tool, wrapped)
}

// RegisterOpsRead adds a tool that changes nothing to the operator surface:
// the console queries. Unlike RegisterRead, only PersonaSwarmOperator may
// call it.
func RegisterOpsRead[In, Out any](reg *Registry, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	registerOpsGated(reg, kindRead, tool, h)
}

// RegisterOpsWrite adds a write tool to the operator surface: the operator
// task actions. Gated identically to RegisterOpsRead, and left out by a
// read-only Registry.
func RegisterOpsWrite[In, Out any](reg *Registry, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	registerOpsGated(reg, kindWrite, tool, h)
}
