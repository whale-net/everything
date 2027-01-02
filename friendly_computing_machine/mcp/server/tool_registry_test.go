package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// registryProbeSecret is user-like text that must never reach a log, span, or refusal.
const registryProbeSecret = "secret-value-123"

// registryProbeSchema declares the strict input shape: name (required) and count (integer).
func registryProbeSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "object",
		Properties: map[string]*jsonschema.Schema{
			"name":  {Type: "string"},
			"count": {Type: "integer"},
		},
		Required:             []string{"name"},
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

const registryProbeTimeoutResult = "timeout: the probe did not answer; nothing was saved"

// registryProbeRig is a registry holding one probe tool, with its logs and spans captured.
type registryProbeRig struct {
	reg    *Registry
	logs   *registryProbeLog
	spans  *tracetest.InMemoryExporter
	tracer trace.Tracer
	calls  atomic.Int32
}

type registryProbeLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *registryProbeLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *registryProbeLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func newRegistryProbeRig(t *testing.T, handler func(ctx context.Context, rig *registryProbeRig) (string, error), writes bool) *registryProbeRig {
	t.Helper()
	rig := &registryProbeRig{logs: &registryProbeLog{}, spans: tracetest.NewInMemoryExporter()}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rig.spans))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	rig.tracer = tp.Tracer("registry-probe-test")
	logger := slog.New(slog.NewJSONHandler(rig.logs, nil))

	spec := ToolSpec{
		Name:        "probe_strict_inputs",
		Description: "test probe",
		InputSchema: registryProbeSchema(),
		Handler: func(ctx context.Context, _ Person, _ json.RawMessage) (string, error) {
			rig.calls.Add(1)
			return handler(ctx, rig)
		},
		TimeoutResult: registryProbeTimeoutResult,
		Writes:        writes,
	}
	reg, err := NewRegistry([]ToolSpec{spec}, logger, rig.tracer)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	rig.reg = reg
	return rig
}

// callProbe runs the probe under a parent span, as the MCP path does, and returns the text and error flag.
func (rig *registryProbeRig) callProbe(t *testing.T, args string) (string, bool) {
	t.Helper()
	ctx, parent := rig.tracer.Start(context.Background(), "registry-probe-call")
	defer parent.End()
	person := Person{SubjectIssuer: "https://keycloak.test", Subject: "probe-sub", AgentID: "agent-probe", SessionID: "sess-probe"}
	res := rig.reg.run(ctx, rig.reg.tools["probe_strict_inputs"], person, json.RawMessage(args))
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("result content is %T, want *mcp.TextContent", res.Content[0])
	}
	return text.Text, res.IsError
}

func TestToolInputRefusedWithoutCallingHandler(t *testing.T) {
	rig := newRegistryProbeRig(t, func(context.Context, *registryProbeRig) (string, error) { return "ok", nil }, true)
	bad := []struct{ name, args string }{
		{"string for integer", `{"name":"n","count":"` + registryProbeSecret + `"}`},
		{"numeric string for integer", `{"name":"n","count":"15"}`},
		{"fraction for integer", `{"name":"n","count":15.5}`},
		{"boolean for integer", `{"name":"n","count":true}`},
		{"unknown key", `{"name":"n","extra":"` + registryProbeSecret + `"}`},
		{"missing required name", `{"count":15}`},
		{"not an object", `[1,2]`},
		{"not json", `{"name":`},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			before := rig.calls.Load()
			text, isErr := rig.callProbe(t, tc.args)
			if !isErr || !strings.HasPrefix(text, outcomeInvalidInput) {
				t.Errorf("got %q (error=%v), want an invalid_input error result", text, isErr)
			}
			if strings.Contains(text, registryProbeSecret) {
				t.Errorf("refusal echoes the submitted value: %q", text)
			}
			if rig.calls.Load() != before {
				t.Error("handler ran for refused input")
			}
		})
	}
}

func TestToolValidInputReachesHandler(t *testing.T) {
	rig := newRegistryProbeRig(t, func(context.Context, *registryProbeRig) (string, error) { return "saved 15", nil }, true)
	text, isErr := rig.callProbe(t, `{"name":"n","count":15}`)
	if isErr || text != "saved 15" {
		t.Errorf("valid input: got %q (error=%v), want the handler's text", text, isErr)
	}
	if rig.calls.Load() != 1 {
		t.Errorf("handler calls = %d, want 1", rig.calls.Load())
	}
}

// A handler that ignores its deadline still gets an answer inside the 10-second budget.
func TestToolSlowHandlerAnswersWithinTenSeconds(t *testing.T) {
	rig := newRegistryProbeRig(t, func(context.Context, *registryProbeRig) (string, error) {
		time.Sleep(time.Minute)
		return "too late", nil
	}, true)

	start := time.Now()
	text, isErr := rig.callProbe(t, `{"name":"n"}`)
	elapsed := time.Since(start)

	if elapsed >= 10*time.Second {
		t.Fatalf("slow call took %v, want under 10s", elapsed)
	}
	if elapsed < ToolDeadline {
		t.Errorf("slow call answered after %v, before the %v deadline", elapsed, ToolDeadline)
	}
	if !isErr || text != registryProbeTimeoutResult {
		t.Errorf("got %q (error=%v), want the timeout result", text, isErr)
	}
}

func TestToolHandlerErrorAndPanicGiveTimeoutResult(t *testing.T) {
	cases := map[string]func(context.Context, *registryProbeRig) (string, error){
		"error": func(context.Context, *registryProbeRig) (string, error) {
			return "", errors.New("queue exploded")
		},
		"panic": func(context.Context, *registryProbeRig) (string, error) {
			panic("queue client nil deref")
		},
	}
	for name, handler := range cases {
		t.Run(name, func(t *testing.T) {
			rig := newRegistryProbeRig(t, handler, false)
			text, isErr := rig.callProbe(t, `{"name":"`+registryProbeSecret+`"}`)
			if !isErr || text != registryProbeTimeoutResult {
				t.Errorf("got %q (error=%v), want the timeout result", text, isErr)
			}
			logged := rig.logs.String()
			if !strings.Contains(logged, "tool handler failed") {
				t.Errorf("no error log for the failed handler: %s", logged)
			}
			if strings.Contains(logged, registryProbeSecret) {
				t.Errorf("error log carries the tool input: %s", logged)
			}
		})
	}
}

func TestToolSpanCarriesAttributesWithoutUserText(t *testing.T) {
	rig := newRegistryProbeRig(t, func(context.Context, *registryProbeRig) (string, error) { return "ok", nil }, true)
	rig.callProbe(t, `{"name":"n"}`)
	rig.callProbe(t, `{"name":"`+registryProbeSecret+`","count":"x"}`)

	spans := rig.spans.GetSpans()
	var call tracetest.SpanStub
	for _, s := range spans {
		if s.Name == "registry-probe-call" {
			call = s
		}
	}
	if call.Name == "" {
		t.Fatalf("no parent span exported; got %d spans", len(spans))
	}
	got := map[string]string{}
	for _, kv := range call.Attributes {
		got[string(kv.Key)] = kv.Value.Emit()
	}
	wantPairs := map[string]string{
		"mcp.tool":           "probe_strict_inputs",
		"agent.id":           "agent-probe",
		"whagent.session_id": "sess-probe",
		"mcp.writes":         "true",
	}
	for k, v := range wantPairs {
		if got[k] != v {
			t.Errorf("attribute %s = %q, want %q", k, got[k], v)
		}
	}
	for k, v := range got {
		if strings.Contains(v, registryProbeSecret) {
			t.Errorf("span attribute %s carries user text", k)
		}
	}
	// The refused call's outcome is recorded on the same span.
	if outcome := got["fcm.outcome"]; outcome != outcomeInvalidInput {
		t.Errorf("last outcome attribute = %q, want %q", outcome, outcomeInvalidInput)
	}
}

func TestNewRegistryRefusesBadSpecs(t *testing.T) {
	ok := func() ToolSpec {
		return ToolSpec{
			Name:          "probe_refusal_case",
			InputSchema:   registryProbeSchema(),
			Handler:       func(context.Context, Person, json.RawMessage) (string, error) { return "", nil },
			TimeoutResult: registryProbeTimeoutResult,
		}
	}
	cases := map[string]func(*ToolSpec){
		"reserved search_tools name": func(s *ToolSpec) { s.Name = "search_tools" },
		"empty name":                 func(s *ToolSpec) { s.Name = "" },
		"nil handler":                func(s *ToolSpec) { s.Handler = nil },
		"empty timeout result":       func(s *ToolSpec) { s.TimeoutResult = "" },
		"nil input schema":           func(s *ToolSpec) { s.InputSchema = nil },
		"additionalProperties open": func(s *ToolSpec) {
			s.InputSchema = &jsonschema.Schema{Type: "object", Properties: map[string]*jsonschema.Schema{}}
		},
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			spec := ok()
			mutate(&spec)
			if _, err := NewRegistry([]ToolSpec{spec}, logger, trace.NewNoopTracerProvider().Tracer("x")); err == nil {
				t.Error("NewRegistry accepted the spec, want refusal")
			}
		})
	}
	t.Run("duplicate name", func(t *testing.T) {
		if _, err := NewRegistry([]ToolSpec{ok(), ok()}, logger, trace.NewNoopTracerProvider().Tracer("x")); err == nil {
			t.Error("NewRegistry accepted a duplicate tool name")
		}
	})
}
