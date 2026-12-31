package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/monty"
	pb "github.com/whale-net/everything/libs/go/monty/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

type fakeMontyConn struct {
	events []*pb.ChildEvent
	idx    int
	reqs   []*pb.ParentRequest
	closed bool
}

func (f *fakeMontyConn) Send(_ context.Context, req *pb.ParentRequest) error {
	f.reqs = append(f.reqs, req)
	return nil
}

func (f *fakeMontyConn) Recv(_ context.Context) (*pb.ChildEvent, error) {
	if f.idx >= len(f.events) {
		return nil, monty.ErrCrashed
	}
	ev := f.events[f.idx]
	f.idx++
	return ev, nil
}

func (f *fakeMontyConn) Close() error {
	f.closed = true
	return nil
}

func (f *fakeMontyConn) Alive() bool { return !f.closed }

func newFakeMontyPool(t *testing.T, events []*pb.ChildEvent) *monty.Pool {
	t.Helper()
	pool, err := monty.NewPool(monty.Config{
		NewConn: func(context.Context, *monty.Config) (monty.Conn, error) {
			return &fakeMontyConn{events: events}, nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

func okEvent() *pb.ChildEvent {
	return &pb.ChildEvent{Kind: &pb.ChildEvent_Ok{Ok: &pb.Ok{}}}
}

func strPtr(s string) *string { return &s }

func TestMontyConfigFromEnv_UnsetReturnsNil(t *testing.T) {
	t.Setenv("WHAGENT_MONTY_BIN", "")
	cfg, err := MontyConfigFromEnv()
	require.NoError(t, err)
	assert.Nil(t, cfg)
}

func TestMontyConfigFromEnv_Defaults(t *testing.T) {
	t.Setenv("WHAGENT_MONTY_BIN", "/usr/local/bin/monty")
	t.Setenv("WHAGENT_MONTY_MAX_MEMORY_BYTES", "")
	t.Setenv("WHAGENT_MONTY_MAX_FEED_DURATION", "")
	t.Setenv("WHAGENT_MONTY_MAX_SUSPENSIONS", "")

	cfg, err := MontyConfigFromEnv()
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, "/usr/local/bin/monty", cfg.Binary)
	assert.Equal(t, DefaultMontyMaxMemoryBytes, cfg.Limits.MaxMemoryBytes)
	assert.Equal(t, DefaultMontyMaxFeedDuration, cfg.Limits.MaxFeedDuration)
	assert.Equal(t, DefaultMontyMaxSuspensions, cfg.Limits.MaxSuspensions)
}

func TestMontyConfigFromEnv_ExplicitValues(t *testing.T) {
	t.Setenv("WHAGENT_MONTY_BIN", "/opt/monty")
	t.Setenv("WHAGENT_MONTY_MAX_MEMORY_BYTES", "67108864")
	t.Setenv("WHAGENT_MONTY_MAX_FEED_DURATION", "5s")
	t.Setenv("WHAGENT_MONTY_MAX_SUSPENSIONS", "42")

	cfg, err := MontyConfigFromEnv()
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, uint64(67108864), cfg.Limits.MaxMemoryBytes)
	assert.Equal(t, 5*time.Second, cfg.Limits.MaxFeedDuration)
	assert.Equal(t, 42, cfg.Limits.MaxSuspensions)
}

func TestMontyConfigFromEnv_InvalidValues(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"zero memory", map[string]string{"WHAGENT_MONTY_MAX_MEMORY_BYTES": "0"}, "WHAGENT_MONTY_MAX_MEMORY_BYTES"},
		{"bad memory", map[string]string{"WHAGENT_MONTY_MAX_MEMORY_BYTES": "abc"}, "WHAGENT_MONTY_MAX_MEMORY_BYTES"},
		{"zero duration", map[string]string{"WHAGENT_MONTY_MAX_FEED_DURATION": "0s"}, "WHAGENT_MONTY_MAX_FEED_DURATION"},
		{"bad duration", map[string]string{"WHAGENT_MONTY_MAX_FEED_DURATION": "nope"}, "WHAGENT_MONTY_MAX_FEED_DURATION"},
		{"zero suspensions", map[string]string{"WHAGENT_MONTY_MAX_SUSPENSIONS": "0"}, "WHAGENT_MONTY_MAX_SUSPENSIONS"},
		{"bad suspensions", map[string]string{"WHAGENT_MONTY_MAX_SUSPENSIONS": "xyz"}, "WHAGENT_MONTY_MAX_SUSPENSIONS"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("WHAGENT_MONTY_BIN", "/usr/local/bin/monty")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			cfg, err := MontyConfigFromEnv()
			assert.Nil(t, cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestInitializeMontyPool_NonFatalWhenUnsetOrInvalid(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Setenv("WHAGENT_MONTY_BIN", "")
	assert.Nil(t, initializeMontyPool(logger))

	t.Setenv("WHAGENT_MONTY_BIN", "/nonexistent/monty-binary")
	assert.Nil(t, initializeMontyPool(logger))
}

func TestRunPython_Guards(t *testing.T) {
	ctx := context.Background()

	// Nil store.
	_, err := (&Activities{}).RunPython(ctx, RunPythonInput{SessionID: uuid.New()})
	require.ErrorContains(t, err, "Activities.Store is nil")

	// Missing session_id.
	_, err = (&Activities{Store: &session.Store{}}).RunPython(ctx, RunPythonInput{})
	require.ErrorContains(t, err, "session_id is required")

	// Disabled Monty pool returns non-fatal IsError result.
	res, err := (&Activities{Store: &session.Store{}}).RunPython(ctx, RunPythonInput{
		SessionID: uuid.New(),
		Code:      "1+1",
	})
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Error, "WHAGENT_MONTY_BIN")
}

func mustArena(t *testing.T, vals ...any) (*pb.Arena, []uint32) {
	t.Helper()
	arena, roots, err := monty.EncodeArena(vals)
	require.NoError(t, err)
	return arena, roots
}

func TestExecuteInMonty_SuccessWithVFSAndOutputs(t *testing.T) {
	// Script reads /in/data.txt and writes /out/summary.txt via OsCall suspensions,
	// prints stdout, and returns a string value.
	valArena, valRoots := mustArena(t, "done")

	pool := newFakeMontyPool(t, []*pb.ChildEvent{
		okEvent(), // Configure
		{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 1,
			Call:   &pb.OsCall_ReadText{ReadText: "/in/data.txt"},
		}}},
		{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 2,
			Call:   &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out/summary.txt", Data: "processed"}},
		}}},
		{Kind: &pb.ChildEvent_Print{Print: &pb.Print{
			Segments: []*pb.PrintSegment{{Stream: pb.PrintStream_PRINT_STREAM_STDOUT, Text: "hello\n"}},
		}}},
		{Kind: &pb.ChildEvent_Complete{Complete: &pb.Complete{
			Value:  valRoots[0],
			Values: valArena,
		}}},
	})

	execRes, err := executeInMonty(context.Background(), pool, "run()", map[string][]byte{
		"/in/data.txt": []byte("raw input"),
	}, nil)
	require.NoError(t, err)
	assert.False(t, execRes.result.IsError)
	assert.False(t, execRes.result.Truncated)
	assert.Equal(t, "hello\n", execRes.result.Stdout)
	assert.Equal(t, "done", execRes.result.Value)
	assert.Equal(t, map[string][]byte{"/out/summary.txt": []byte("processed")}, execRes.outputs)
}

func TestExecuteInMonty_RuntimeErrorDiscardsOutputs(t *testing.T) {
	pool := newFakeMontyPool(t, []*pb.ChildEvent{
		okEvent(), // Configure
		{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 1,
			Call:   &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out/partial.txt", Data: "should not upload"}},
		}}},
		{Kind: &pb.ChildEvent_Error{Error: &pb.Error{
			Exception: &pb.RaisedException{ExcType: "ValueError", Message: strPtr("boom")},
		}}},
	})

	execRes, err := executeInMonty(context.Background(), pool, "bad()", nil, nil)
	require.NoError(t, err)
	assert.True(t, execRes.result.IsError)
	assert.Contains(t, execRes.result.Error, "boom")
	assert.Empty(t, execRes.outputs)
}

func TestExecuteInMonty_TruncatesStdoutAndValue(t *testing.T) {
	big := strings.Repeat("a", DefaultRunPythonMaxStdoutBytes+100)
	valArena, valRoots := mustArena(t, big)
	pool := newFakeMontyPool(t, []*pb.ChildEvent{
		okEvent(),
		{Kind: &pb.ChildEvent_Print{Print: &pb.Print{
			Segments: []*pb.PrintSegment{{Stream: pb.PrintStream_PRINT_STREAM_STDOUT, Text: big}},
		}}},
		{Kind: &pb.ChildEvent_Complete{Complete: &pb.Complete{
			Value:  valRoots[0],
			Values: valArena,
		}}},
	})

	execRes, err := executeInMonty(context.Background(), pool, "big()", nil, nil)
	require.NoError(t, err)
	assert.True(t, execRes.result.Truncated)
	assert.Len(t, execRes.result.Stdout, DefaultRunPythonMaxStdoutBytes)
	assert.Len(t, execRes.result.Value, DefaultRunPythonMaxStdoutBytes)
}

func TestInputVirtualPath(t *testing.T) {
	id1 := uuid.New()
	id2 := uuid.New()
	seen := map[string]struct{}{}

	assert.Equal(t, "/in/report.csv", inputVirtualPath(session.ArtifactRef{ID: id1, VirtualPath: "/in/report.csv"}, seen))
	assert.Equal(t, "/in/"+id2.String()+"/report.csv", inputVirtualPath(session.ArtifactRef{ID: id2, VirtualPath: "/out/report.csv"}, seen))

	id3 := uuid.New()
	assert.Equal(t, "/in/"+id3.String(), inputVirtualPath(session.ArtifactRef{ID: id3, VirtualPath: ""}, seen))
	id4 := uuid.New()
	assert.Equal(t, "/in/etc/passwd", inputVirtualPath(session.ArtifactRef{ID: id4, VirtualPath: "../../etc/passwd"}, seen))
}

func TestDecodeRunPythonCallArgs_ContextIDs(t *testing.T) {
	artifactID := uuid.New()
	contextID := uuid.New()

	args, err := decodeRunPythonCallArgs(fmt.Sprintf(
		`{"code":"read()","input_artifact_ids":["%s"],"input_context_ids":["%s"]}`,
		artifactID, contextID))
	require.NoError(t, err)
	assert.Equal(t, "read()", args.Code)
	assert.Equal(t, []uuid.UUID{artifactID}, args.ArtifactIDs)
	assert.Equal(t, []uuid.UUID{contextID}, args.ContextIDs)

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"context ids not array", `{"code":"1","input_context_ids":"nope"}`, "array of UUID strings"},
		{"context id entry not string", `{"code":"1","input_context_ids":[7]}`, "UUID strings"},
		{"invalid context uuid", `{"code":"1","input_context_ids":["not-a-uuid"]}`, "invalid context UUID"},
		{"duplicated raw payload field", `{"code":"1","input_data":"raw bytes"}`, "unknown argument \"input_data\""},
		{"legacy alias rejected", `{"code":"1","context_ids":["x"]}`, "unknown argument \"context_ids\""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeRunPythonCallArgs(tc.raw)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestContextRecordVirtualPath(t *testing.T) {
	id := uuid.New()
	assert.Equal(t, "/in/context/"+id.String(), contextRecordVirtualPath(id))
}

// TestExecuteInMonty_MountsContextRecordsReadOnly proves a context record
// payload is readable at /in/context/<id> and that the sandbox cannot write
// back to that mount.
func TestExecuteInMonty_MountsContextRecordsReadOnly(t *testing.T) {
	id := uuid.New()
	vpath := contextRecordVirtualPath(id)
	payload := "context record bytes"

	valArena, valRoots := mustArena(t, "done")
	conn := &fakeMontyConn{events: []*pb.ChildEvent{
		okEvent(),
		{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 1,
			Call:   &pb.OsCall_ReadText{ReadText: vpath},
		}}},
		{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 2,
			Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{
				Path: vpath,
				Data: "mutated",
			}},
		}}},
		{Kind: &pb.ChildEvent_Complete{Complete: &pb.Complete{
			Value:  valRoots[0],
			Values: valArena,
		}}},
	}}
	pool, err := monty.NewPool(monty.Config{
		NewConn: func(context.Context, *monty.Config) (monty.Conn, error) { return conn, nil },
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })

	execRes, err := executeInMonty(context.Background(), pool, "read()", map[string][]byte{
		vpath: []byte(payload),
	}, nil)
	require.NoError(t, err)
	assert.False(t, execRes.result.IsError)

	var readResume, writeResume *pb.ResumeCall
	for _, req := range conn.reqs {
		rc := req.GetResumeCall()
		if rc == nil {
			continue
		}
		switch rc.GetCallId() {
		case 1:
			readResume = rc
		case 2:
			writeResume = rc
		}
	}
	require.NotNil(t, readResume)
	require.NotNil(t, writeResume)

	got, err := monty.DecodeArena(readResume.GetValues(), []uint32{readResume.GetResult().GetReturnValue()})
	require.NoError(t, err)
	assert.Equal(t, []any{payload}, got)

	writeErr := writeResume.GetResult().GetError()
	require.NotNil(t, writeErr, "writes to the input mount must fail")
	assert.Contains(t, writeErr.GetMessage(), monty.ErrReadOnly.Error())
}

func TestFormatMontyValueAndTruncateAndContentType(t *testing.T) {
	assert.Equal(t, "plain", formatMontyValue("plain"))
	assert.Equal(t, `{"k":1}`, formatMontyValue(map[string]any{"k": 1}))
	assert.Equal(t, `{"a":1,"b":[true,"x"]}`, formatMontyValue(monty.NewDict(
		[]any{"a", "b"},
		[]any{int64(1), []any{true, "x"}},
	)))
	assert.Equal(t, `["x",2]`, formatMontyValue(monty.Tuple{"x", int64(2)}))

	s, trunc := truncateToBytes("hello", 10)
	assert.Equal(t, "hello", s)
	assert.False(t, trunc)

	s, trunc = truncateToBytes("hello world", 5)
	assert.Equal(t, "hello", s)
	assert.True(t, trunc)

	assert.Contains(t, detectArtifactContentType("/out/a.json", []byte(`{}`)), "json")
	assert.Equal(t, "application/octet-stream", detectArtifactContentType("/out/noext", nil))
}
