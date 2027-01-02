package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	queueMCPTraceExportMethod = "/opentelemetry.proto.collector.trace.v1.TraceService/Export"
	queueMCPLogsExportMethod  = "/opentelemetry.proto.collector.logs.v1.LogsService/Export"
)

// queueMCPBinary resolves the built queue_mcp binary from the test's runfiles.
func queueMCPBinary(t *testing.T) string {
	t.Helper()
	for _, candidate := range []string{
		"_main/friendly_computing_machine/mcp/queue_mcp_/queue_mcp",
		"_main/friendly_computing_machine/mcp/queue_mcp",
	} {
		path, err := runfiles.Rlocation(candidate)
		if err != nil {
			continue
		}
		if st, err := os.Stat(path); err == nil && !st.IsDir() {
			return path
		}
	}
	t.Fatal("queue_mcp binary not found in runfiles")
	return ""
}

// queueMCPClosedBaseURL returns a base URL nothing is listening on, so a
// caller to it fails at once instead of waiting for a timeout.
func queueMCPClosedBaseURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return "http://" + addr
}

// queueMCPFreePort returns a localhost port free at the moment of the call.
func queueMCPFreePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	return port
}

// queueMCPBuffer is a goroutine-safe stdout/stderr sink for a child process.
type queueMCPBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *queueMCPBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *queueMCPBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// queueMCPProc is one running queue_mcp child process.
type queueMCPProc struct {
	cmd    *exec.Cmd
	base   string
	out    *queueMCPBuffer
	waitCh chan struct{}
	err    error
}

func (p *queueMCPProc) wait(timeout time.Duration) (error, bool) {
	select {
	case <-p.waitCh:
		return p.err, true
	case <-time.After(timeout):
		return nil, false
	}
}

func (p *queueMCPProc) kill() {
	select {
	case <-p.waitCh:
		return
	default:
		_ = p.cmd.Process.Kill()
		<-p.waitCh
	}
}

// startQueueMCP runs the real binary with every required setting, with the
// queue API and whagent-net's JWKS pointing at a closed port.
func startQueueMCP(t *testing.T, extraEnv map[string]string) *queueMCPProc {
	t.Helper()
	port := queueMCPFreePort(t)
	unreachable := queueMCPClosedBaseURL(t)
	env := map[string]string{
		"FCM_MCP_AUDIENCE":         "https://queue-mcp.test.example/",
		"FCM_MCP_WHAGENT_JWKS_URL": unreachable + "/.well-known/jwks.json",
		"FCM_MCP_WHAGENT_ISSUER":   "whagent-net",
		"FCM_MCP_LINK_HELP":        "Link your Slack account from the FCM web page, then try again.",
		"FCM_QUEUE_API_URL":        unreachable,
		"FCM_QUEUE_API_TOKEN":      "test-queue-token",
		"FCM_MCP_PORT":             port,
	}
	for k, v := range extraEnv {
		env[k] = v
	}
	childEnv := []string{}
	for _, k := range []string{"PATH", "HOME", "TMPDIR"} {
		if v, ok := os.LookupEnv(k); ok {
			childEnv = append(childEnv, k+"="+v)
		}
	}
	for k, v := range env {
		childEnv = append(childEnv, k+"="+v)
	}

	cmd := exec.Command(queueMCPBinary(t))
	cmd.Env = childEnv
	out := &queueMCPBuffer{}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start queue_mcp: %v", err)
	}
	proc := &queueMCPProc{cmd: cmd, base: "http://127.0.0.1:" + port, out: out, waitCh: make(chan struct{})}
	go func() {
		proc.err = cmd.Wait()
		close(proc.waitCh)
	}()
	t.Cleanup(proc.kill)
	return proc
}

// queueMCPWaitHealthy polls GET /health without a token until it answers 200.
func queueMCPWaitHealthy(t *testing.T, proc *queueMCPProc) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		select {
		case <-proc.waitCh:
			t.Fatalf("queue_mcp exited before becoming healthy: %v\nlogs:\n%s", proc.err, proc.out.String())
		default:
		}
		resp, err := http.Get(proc.base + "/health")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
			lastErr = fmt.Errorf("status %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("queue_mcp never became healthy: %v\nlogs:\n%s", lastErr, proc.out.String())
}

// /health needs no token and stays fine while the queue API and signing keys are unreachable.
func TestQueueMCPHealthAnswersWithQueueAPIAndKeysUnreachable(t *testing.T) {
	proc := startQueueMCP(t, nil)
	queueMCPWaitHealthy(t, proc)

	resp, err := http.Get(proc.base + "/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(body) != 0 {
		t.Errorf("GET /health = %d %q, want 200 with an empty body", resp.StatusCode, body)
	}

	// Every other path is gated: no token gets the one fixed refusal.
	req, err := http.NewRequest(http.MethodPost, proc.base+"/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	gated, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST / without a token: %v", err)
	}
	refusal, _ := io.ReadAll(gated.Body)
	_ = gated.Body.Close()
	if gated.StatusCode != http.StatusUnauthorized || string(refusal) != "unauthenticated" {
		t.Errorf("POST / without a token = %d %q, want 401 %q", gated.StatusCode, refusal, "unauthenticated")
	}
}

// SIGTERM lets the server finish, flush its batched spans and logs to the OTLP
// endpoint, and exit successfully.
func TestQueueMCPSIGTERMFlushesSpansAndExitsCleanly(t *testing.T) {
	collector := startQueueMCPOTLPCollector(t)
	proc := startQueueMCP(t, map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://" + collector.addr,
		// Long batch delays: nothing is exported until the server flushes on exit.
		"OTEL_BLRP_SCHEDULE_DELAY": "600000",
		"OTEL_BSP_SCHEDULE_DELAY":  "600000",
	})
	queueMCPWaitHealthy(t, proc)

	if got := collector.count(); got != 0 {
		t.Fatalf("collector received %d exports before SIGTERM, want 0", got)
	}
	if err := proc.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	err, exited := proc.wait(15 * time.Second)
	if !exited {
		proc.kill()
		t.Fatalf("queue_mcp did not exit within 15s of SIGTERM\nlogs:\n%s", proc.out.String())
	}
	if err != nil {
		t.Fatalf("queue_mcp exited with %v after SIGTERM, want success\nlogs:\n%s", err, proc.out.String())
	}
	if got := collector.methodCount(queueMCPTraceExportMethod); got == 0 {
		t.Fatalf("no spans reached the OTLP endpoint after SIGTERM; methods: %v\nlogs:\n%s",
			collector.methods(), proc.out.String())
	}
}

// queueMCPOTLPCollector is a minimal gRPC server that accepts any OTLP export
// call and answers it successfully, recording each method it saw. It needs no
// OTLP protobuf types: an empty response message is a valid OTLP response.
type queueMCPOTLPCollector struct {
	addr    string
	server  *grpc.Server
	mu      sync.Mutex
	seen    map[string]int
	exports int
}

type queueMCPRawMessage struct{ payload []byte }

type queueMCPRawCodec struct{}

func (queueMCPRawCodec) Marshal(v any) ([]byte, error) {
	m, ok := v.(*queueMCPRawMessage)
	if !ok {
		return nil, fmt.Errorf("queueMCPRawCodec: cannot marshal %T", v)
	}
	return m.payload, nil
}

func (queueMCPRawCodec) Unmarshal(data []byte, v any) error {
	m, ok := v.(*queueMCPRawMessage)
	if !ok {
		return fmt.Errorf("queueMCPRawCodec: cannot unmarshal into %T", v)
	}
	m.payload = append(m.payload[:0], data...)
	return nil
}

func (queueMCPRawCodec) Name() string { return "proto" }

func startQueueMCPOTLPCollector(t *testing.T) *queueMCPOTLPCollector {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	c := &queueMCPOTLPCollector{addr: ln.Addr().String(), seen: map[string]int{}}
	c.server = grpc.NewServer(
		grpc.ForceServerCodec(queueMCPRawCodec{}),
		grpc.UnknownServiceHandler(c.handle),
	)
	go func() { _ = c.server.Serve(ln) }()
	t.Cleanup(c.server.Stop)
	return c
}

func (c *queueMCPOTLPCollector) handle(_ any, stream grpc.ServerStream) error {
	method, ok := grpc.MethodFromServerStream(stream)
	if !ok {
		return status.Error(codes.Internal, "unknown service handler without a method")
	}
	var req queueMCPRawMessage
	if err := stream.RecvMsg(&req); err != nil {
		return err
	}
	c.mu.Lock()
	c.seen[method]++
	c.exports++
	c.mu.Unlock()
	return stream.SendMsg(&queueMCPRawMessage{})
}

func (c *queueMCPOTLPCollector) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exports
}

func (c *queueMCPOTLPCollector) methodCount(method string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seen[method]
}

func (c *queueMCPOTLPCollector) methods() map[string]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]int{}
	for k, v := range c.seen {
		out[k] = v
	}
	return out
}
