package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log/global"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

// configureFresh resets global state and configures with a fresh buffer.
// Returns the buffer for inspection. The initial "logging configured"
// message is drained so tests only see their own output.
func configureFresh(t *testing.T, cfg Config) *bytes.Buffer {
	t.Helper()
	mu.Lock()
	configured = false
	mu.Unlock()

	var buf bytes.Buffer
	cfg.Writer = &buf
	Configure(cfg)

	// Drain the startup message emitted by Configure()
	buf.Reset()
	return &buf
}

func TestJSONHandler_BasicOutput(t *testing.T) {
	buf := configureFresh(t, Config{
		ServiceName: "test-app",
		Domain:      "test",
		Environment: "testing",
		Version:     "v0.1.0",
		JSONFormat:  true,
	})

	slog.Info("hello world", "key", "value")

	var m map[string]any
	err := json.Unmarshal(buf.Bytes(), &m)
	require.NoError(t, err, "output should be valid JSON")

	assert.Equal(t, "hello world", m["message"])
	assert.Equal(t, "INFO", m["severity"])
	assert.Equal(t, "test-app", m["app_name"])
	assert.Equal(t, "test", m["domain"])
	assert.Equal(t, "testing", m["environment"])
	assert.Equal(t, "v0.1.0", m["version"])
	assert.Equal(t, "value", m["key"])
	assert.Contains(t, m, "timestamp")
	assert.Contains(t, m, "source")
}

func TestJSONHandler_OmitsEmptyOptionalFields(t *testing.T) {
	buf := configureFresh(t, Config{
		ServiceName: "test-app",
		Environment: "testing",
		JSONFormat:  true,
	})

	slog.Info("msg")

	var m map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &m))

	assert.NotContains(t, m, "commit_sha")
	assert.NotContains(t, m, "pod_name")
	assert.NotContains(t, m, "namespace")
	assert.NotContains(t, m, "node_name")
}

func TestConsoleHandler_BasicOutput(t *testing.T) {
	buf := configureFresh(t, Config{
		ServiceName: "console-app",
		Environment: "dev",
		JSONFormat:  false,
	})

	slog.Info("starting up", "port", "8080")

	line := buf.String()
	assert.Contains(t, line, "[console-app]")
	assert.Contains(t, line, "INFO")
	assert.Contains(t, line, "starting up")
	assert.Contains(t, line, "port=8080")
}

func TestGet_AddsLoggerAttr(t *testing.T) {
	buf := configureFresh(t, Config{
		ServiceName: "test-app",
		JSONFormat:  true,
	})

	logger := Get("mypackage")
	logger.Info("test message")

	var m map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &m))
	assert.Equal(t, "mypackage", m["logger"])
}

func TestJSONHandler_LevelFiltering(t *testing.T) {
	buf := configureFresh(t, Config{
		ServiceName: "test-app",
		Level:       slog.LevelWarn,
		JSONFormat:  true,
	})

	slog.Info("should be filtered")
	assert.Empty(t, buf.String(), "INFO should be filtered at WARN level")

	slog.Warn("should appear")
	assert.NotEmpty(t, buf.String())
}

func TestConsoleHandler_LevelFiltering(t *testing.T) {
	buf := configureFresh(t, Config{
		ServiceName: "test-app",
		Level:       slog.LevelError,
		JSONFormat:  false,
	})

	slog.Warn("filtered")
	assert.Empty(t, buf.String())

	slog.Error("visible")
	assert.Contains(t, buf.String(), "visible")
}

func TestJSONHandler_WithAttrs(t *testing.T) {
	buf := configureFresh(t, Config{
		ServiceName: "test-app",
		JSONFormat:  true,
	})

	logger := slog.Default().With("request_id", "req-123")
	logger.Info("handling")

	var m map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &m))
	assert.Equal(t, "req-123", m["request_id"])
}

func TestApplyDefaults_FromEnv(t *testing.T) {
	t.Setenv("APP_NAME", "env-app")
	t.Setenv("APP_DOMAIN", "api")
	t.Setenv("APP_ENV", "staging")
	t.Setenv("APP_VERSION", "v2.0.0")

	cfg := Config{}
	applyDefaults(&cfg)

	assert.Equal(t, "env-app", cfg.ServiceName)
	assert.Equal(t, "api", cfg.Domain)
	assert.Equal(t, "staging", cfg.Environment)
	assert.Equal(t, "v2.0.0", cfg.Version)
}

func TestApplyDefaults_ExplicitOverridesEnv(t *testing.T) {
	t.Setenv("APP_NAME", "env-app")

	cfg := Config{ServiceName: "explicit-app"}
	applyDefaults(&cfg)

	assert.Equal(t, "explicit-app", cfg.ServiceName)
}

func TestApplyDefaults_OTELSDKDisabled(t *testing.T) {
	t.Setenv("OTEL_SDK_DISABLED", "true")

	cfg := Config{EnableOTLP: true, EnableTracing: true, EnableMetrics: true}
	applyDefaults(&cfg)

	assert.False(t, cfg.EnableOTLP, "OTEL_SDK_DISABLED should disable logs")
	assert.False(t, cfg.EnableTracing, "OTEL_SDK_DISABLED should disable tracing")
	assert.False(t, cfg.EnableMetrics, "OTEL_SDK_DISABLED should disable metrics")
}

func TestApplyDefaults_OTELSDKDisabled_CaseInsensitive(t *testing.T) {
	t.Setenv("OTEL_SDK_DISABLED", "TRUE")

	cfg := Config{EnableOTLP: true, EnableTracing: true, EnableMetrics: true}
	applyDefaults(&cfg)

	assert.False(t, cfg.EnableOTLP)
	assert.False(t, cfg.EnableTracing)
	assert.False(t, cfg.EnableMetrics)
}

func TestApplyDefaults_OTELLogsDisabled(t *testing.T) {
	t.Setenv("OTEL_LOGS_DISABLED", "true")

	cfg := Config{EnableOTLP: true, EnableTracing: true, EnableMetrics: true}
	applyDefaults(&cfg)

	assert.False(t, cfg.EnableOTLP, "OTEL_LOGS_DISABLED should disable logs")
	assert.True(t, cfg.EnableTracing, "OTEL_LOGS_DISABLED should not affect tracing")
	assert.True(t, cfg.EnableMetrics, "OTEL_LOGS_DISABLED should not affect metrics")
}

func TestApplyDefaults_OTELTracesDisabled(t *testing.T) {
	t.Setenv("OTEL_TRACES_DISABLED", "true")

	cfg := Config{EnableOTLP: true, EnableTracing: true, EnableMetrics: true}
	applyDefaults(&cfg)

	assert.True(t, cfg.EnableOTLP, "OTEL_TRACES_DISABLED should not affect logs")
	assert.False(t, cfg.EnableTracing, "OTEL_TRACES_DISABLED should disable tracing")
	assert.True(t, cfg.EnableMetrics, "OTEL_TRACES_DISABLED should not affect metrics")
}

func TestApplyDefaults_OTELMetricsDisabled(t *testing.T) {
	t.Setenv("OTEL_METRICS_DISABLED", "true")

	cfg := Config{EnableOTLP: true, EnableTracing: true, EnableMetrics: true}
	applyDefaults(&cfg)

	assert.True(t, cfg.EnableOTLP, "OTEL_METRICS_DISABLED should not affect logs")
	assert.True(t, cfg.EnableTracing, "OTEL_METRICS_DISABLED should not affect tracing")
	assert.False(t, cfg.EnableMetrics, "OTEL_METRICS_DISABLED should disable metrics")
}

func TestApplyDefaults_OTELDisabled_NotSet(t *testing.T) {
	// When env vars are not set, config values are preserved
	cfg := Config{EnableOTLP: true, EnableTracing: true, EnableMetrics: true}
	applyDefaults(&cfg)

	assert.True(t, cfg.EnableOTLP)
	assert.True(t, cfg.EnableTracing)
	assert.True(t, cfg.EnableMetrics)
}

func TestApplyDefaults_OTELDisabled_FalseValue(t *testing.T) {
	// "false" should not disable anything
	t.Setenv("OTEL_SDK_DISABLED", "false")

	cfg := Config{EnableOTLP: true, EnableTracing: true, EnableMetrics: true}
	applyDefaults(&cfg)

	assert.True(t, cfg.EnableOTLP)
	assert.True(t, cfg.EnableTracing)
	assert.True(t, cfg.EnableMetrics)
}

func TestJSONHandler_NumericAttrs(t *testing.T) {
	buf := configureFresh(t, Config{
		ServiceName: "test-app",
		JSONFormat:  true,
	})

	slog.Info("metrics", "count", 42, "ratio", 3.14, "enabled", true)

	var m map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &m))

	assert.Equal(t, float64(42), m["count"])
	assert.Equal(t, 3.14, m["ratio"])
	assert.Equal(t, true, m["enabled"])
}

func TestJSONHandler_MultipleRecords(t *testing.T) {
	buf := configureFresh(t, Config{
		ServiceName: "test-app",
		JSONFormat:  true,
	})

	slog.Info("first")
	slog.Info("second")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	assert.Len(t, lines, 2)

	var m1, m2 map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &m1))
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &m2))
	assert.Equal(t, "first", m1["message"])
	assert.Equal(t, "second", m2["message"])
}

// captureExporter is a minimal sdklog.Exporter that retains every record
// passed to Export so tests can inspect exactly what would have been sent
// to the OTLP collector.
type captureExporter struct {
	records []sdklog.Record
}

func (c *captureExporter) Export(_ context.Context, records []sdklog.Record) error {
	for _, r := range records {
		c.records = append(c.records, r.Clone())
	}
	return nil
}

func (c *captureExporter) Shutdown(context.Context) error   { return nil }
func (c *captureExporter) ForceFlush(context.Context) error { return nil }

// TestEmitOTEL_IncludesBoundAttrs is a regression test for the bug reported
// in #549: attributes attached via slog's WithAttrs — including the
// "logger" attribute every Get(name) call adds — were silently dropped
// from OTLP-exported records even though they appeared in stdout JSON.
func TestEmitOTEL_IncludesBoundAttrs(t *testing.T) {
	capture := &captureExporter{}
	provider := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(capture)))
	prev := global.GetLoggerProvider()
	global.SetLoggerProvider(provider)
	t.Cleanup(func() {
		_ = provider.Shutdown(context.Background())
		global.SetLoggerProvider(prev)
	})

	cfg := Config{ServiceName: "otel-attrs-app"}
	boundAttrs := []slog.Attr{slog.String("logger", "mypackage")}

	r := slog.NewRecord(time.Now(), slog.LevelInfo, "hello", 0)
	r.AddAttrs(slog.Int("count", 42), slog.Bool("enabled", true))

	emitOTEL(context.Background(), r, cfg, boundAttrs)

	require.Len(t, capture.records, 1)
	got := capture.records[0]
	assert.Equal(t, "hello", got.Body().AsString())

	attrs := map[string]attribute.Value{}
	got.WalkAttributes(func(kv attribute.KeyValue) bool {
		attrs[string(kv.Key)] = kv.Value
		return true
	})

	require.Contains(t, attrs, "logger", "bound attrs (e.g. from Get(name) or .With()) must reach OTLP")
	assert.Equal(t, "mypackage", attrs["logger"].AsString())

	require.Contains(t, attrs, "count")
	assert.Equal(t, int64(42), attrs["count"].AsInt64(), "attribute type should be preserved, not stringified")

	require.Contains(t, attrs, "enabled")
	assert.Equal(t, true, attrs["enabled"].AsBool())
}

func TestBuildResource_IncludesFullAttributeSet(t *testing.T) {
	res, err := buildResource(context.Background(), Config{
		ServiceName: "svc",
		Domain:      "api",
		AppType:     "internal-api",
		Version:     "v1.2.3",
		Environment: "staging",
		CommitSHA:   "abcdef1234567890",
		PodName:     "svc-abc123",
		Namespace:   "ns-dev",
		NodeName:    "node-1",
	})
	require.NoError(t, err)

	got := map[string]string{}
	for _, kv := range res.Attributes() {
		got[string(kv.Key)] = kv.Value.AsString()
	}

	assert.Equal(t, "svc", got["service.name"])
	assert.Equal(t, "api", got["service.namespace"])
	assert.Equal(t, "internal-api", got["service.type"])
	assert.Equal(t, "v1.2.3", got["service.version"])
	assert.Equal(t, "staging", got["deployment.environment"])
	assert.Equal(t, "abcdef1234567890", got["vcs.commit.id"])
	assert.Equal(t, "abcdef12", got["service.instance.id"])
	assert.Equal(t, "svc-abc123", got["k8s.pod.name"])
	assert.Equal(t, "ns-dev", got["k8s.namespace.name"])
	assert.Equal(t, "node-1", got["k8s.node.name"])
}

func TestBuildResource_OmitsEmptyOptionalFields(t *testing.T) {
	res, err := buildResource(context.Background(), Config{
		ServiceName: "svc",
		Version:     "v1",
		Environment: "dev",
	})
	require.NoError(t, err)

	present := map[string]bool{}
	for _, kv := range res.Attributes() {
		present[string(kv.Key)] = true
	}
	for _, k := range []string{
		"service.namespace", "service.type", "vcs.commit.id",
		"service.instance.id", "k8s.pod.name", "k8s.namespace.name", "k8s.node.name",
	} {
		assert.False(t, present[k], "unexpected attribute %s", k)
	}
}

func TestSlogToOTELSeverity(t *testing.T) {
	tests := []struct {
		level    slog.Level
		expected string
	}{
		{slog.LevelDebug, "DEBUG"},
		{slog.LevelInfo, "INFO"},
		{slog.LevelWarn, "WARN"},
		{slog.LevelError, "ERROR"},
	}
	for _, tt := range tests {
		sev := slogToOTELSeverity(tt.level)
		assert.Contains(t, sev.String(), tt.expected)
	}
}
