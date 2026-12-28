// Per-tool-call observability. mcp/main.go's logging.Configure (tracing +
// OTLP export) and the mcpobs.NewHTTPHandler wrap around the streamable-HTTP
// handler (transport.go) already give this binary process-level
// startup/shutdown logs and a generic HTTP span per request -- but every
// MCP tool call multiplexes over that single HTTP endpoint as JSON-RPC, so
// an HTTP span alone never shows which tool ran, for which persona, or
// whether it succeeded. instrumentToolCall is the choke point that fixes
// that, mirroring audience_score_system/mcp/server/observability.go's
// precedent: RegisterRead/RegisterWrite/registerOpsGated (registry.go)
// wrap every registered tool's full call -- including the
// unauthenticated/forbidden paths they check before invoking the product
// handler -- through it, so a tool author gets tracing/logging the same
// way they already get persona authorization, by going through the
// registry rather than by remembering to add it themselves.
//
// The actual span/log/error handling is libs/go/mcpobs.InstrumentToolCall
// (shared with audience_score_system/mcp/server's identical wrapper) --
// this file only supplies this package's own caller-identity attribute
// (a resolved Persona string).
package server

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/mcpobs"
)

var tracer = logging.Tracer("krill/mcp/server")

// instrumentToolCall runs fn (a tool call already past mcp.AddTool's
// decode step) inside a trace span named after tool, and logs its outcome
// (success/failure, duration, resolved persona if any) once fn returns.
// Called from RegisterRead/RegisterWrite/registerOpsGated for every
// registered tool, so this always wraps the full call -- including the
// unauthenticated/forbidden paths those functions check before invoking
// the product handler -- not just the product handler itself.
func instrumentToolCall[Out any](ctx context.Context, toolName string, req *mcp.CallToolRequest, fn func(context.Context) (*mcp.CallToolResult, Out, error)) (*mcp.CallToolResult, Out, error) {
	ctx = context.WithValue(ctx, toolNameContextKey{}, toolName)
	return mcpobs.InstrumentToolCall(ctx, tracer, logger, toolName, mcpobs.RequestHeader(req), func(ctx context.Context) (string, string, bool) {
		if persona := PersonaFromContext(ctx); persona != "" {
			return "persona", string(persona), true
		}
		return "", "", false
	}, fn)
}

// toolNameContextKey is the context key for the name of the running tool.
type toolNameContextKey struct{}

// LogRefusedWrite reports a write the database refused in read-only mode. It
// is an ERROR because it means a tool that writes is registered as a read.
func LogRefusedWrite(ctx context.Context, err error) {
	tool, _ := ctx.Value(toolNameContextKey{}).(string)
	// Not the package logger: it is created before logging is configured, and
	// slog then relabels everything it logs as INFO.
	logging.Get("krill/mcp/server").ErrorContext(ctx, "read-only mcp tool attempted a write; the database refused it", "tool", tool, "error", err.Error())
}
