// Package secretscheck captures everything a service emits to its logs and
// traces so a test can prove planted device secrets never appear in it.
package secretscheck

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// Capture records slog output and finished spans for the life of a test.
type Capture struct {
	mu    sync.Mutex
	logs  bytes.Buffer
	spans *tracetest.SpanRecorder
}

// syncWriter serialises writes from concurrent handlers.
type syncWriter struct{ c *Capture }

func (w syncWriter) Write(p []byte) (int, error) {
	w.c.mu.Lock()
	defer w.c.mu.Unlock()
	return w.c.logs.Write(p)
}

// Install routes the default slog logger (used by logging.Get) and the global
// tracer provider (used by otelhttp, otelgrpc and otelpgx) into the capture.
// Call it before building any instrumented server, client or pool.
func Install(t *testing.T) *Capture {
	t.Helper()
	c := &Capture{spans: tracetest.NewSpanRecorder()}
	prevLog := slog.Default()
	prevTP := otel.GetTracerProvider()
	slog.SetDefault(slog.New(slog.NewJSONHandler(syncWriter{c}, &slog.HandlerOptions{Level: slog.LevelDebug})))
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(c.spans)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		slog.SetDefault(prevLog)
		otel.SetTracerProvider(prevTP)
	})
	return c
}

// Logs returns every log line captured so far.
func (c *Capture) Logs() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.logs.String()
}

// Traces renders every finished span: name, status, attributes, and events.
func (c *Capture) Traces() string {
	var b strings.Builder
	for _, s := range c.spans.Ended() {
		fmt.Fprintf(&b, "span %q status=%v %q\n", s.Name(), s.Status().Code, s.Status().Description)
		for _, a := range s.Attributes() {
			fmt.Fprintf(&b, "  attr %s=%s\n", a.Key, a.Value.Emit())
		}
		for _, e := range s.Events() {
			fmt.Fprintf(&b, "  event %q\n", e.Name)
			for _, a := range e.Attributes {
				fmt.Fprintf(&b, "    attr %s=%s\n", a.Key, a.Value.Emit())
			}
		}
	}
	return b.String()
}

// SpanCount is the number of finished spans captured.
func (c *Capture) SpanCount() int { return len(c.spans.Ended()) }

// Secret is a planted value and the kind it stands for.
type Secret struct{ Kind, Value string }

// AssertNoLeaks fails the test for every secret found in the captured logs
// or traces, and for output that is suspiciously empty (a capture that saw
// nothing proves nothing).
func (c *Capture) AssertNoLeaks(t *testing.T, secrets ...Secret) {
	t.Helper()
	logs, traces := c.Logs(), c.Traces()
	if logs == "" && c.SpanCount() == 0 {
		t.Fatalf("captured no logs and no spans; the check is not observing the service")
	}
	for _, s := range secrets {
		if s.Value == "" {
			t.Fatalf("planted %s secret is empty", s.Kind)
		}
		if strings.Contains(logs, s.Value) {
			t.Errorf("%s secret leaked into logs", s.Kind)
		}
		if strings.Contains(traces, s.Value) {
			t.Errorf("%s secret leaked into trace spans", s.Kind)
		}
	}
}
