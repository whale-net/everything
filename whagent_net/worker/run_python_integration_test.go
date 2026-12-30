//go:build integration

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/monty"
	pb "github.com/whale-net/everything/libs/go/monty/protos"
	"github.com/whale-net/everything/libs/go/s3"
	"github.com/whale-net/everything/whagent_net/session"
)

func newFakeS3Client(t *testing.T) (*s3.Client, map[string][]byte, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	objects := map[string][]byte{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			objects[r.URL.Path] = body
			w.Header().Set("ETag", `"fake-etag"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			data, ok := objects[r.URL.Path]
			if !ok {
				http.Error(w, "NoSuchKey", http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		default:
			http.Error(w, "unsupported method", http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)

	client, err := s3.NewClient(context.Background(), s3.Config{
		Bucket:    "test-bucket",
		Region:    "us-east-1",
		Endpoint:  srv.URL,
		AccessKey: "test",
		SecretKey: "test",
	})
	require.NoError(t, err)
	return client, objects, &mu
}

type intMontyConn struct {
	events []*pb.ChildEvent
	idx    int
	reqs   []*pb.ParentRequest
	closed bool
}

func (c *intMontyConn) Send(_ context.Context, req *pb.ParentRequest) error {
	c.reqs = append(c.reqs, req)
	return nil
}
func (c *intMontyConn) Recv(_ context.Context) (*pb.ChildEvent, error) {
	if c.idx >= len(c.events) {
		return nil, monty.ErrCrashed
	}
	ev := c.events[c.idx]
	c.idx++
	return ev, nil
}
func (c *intMontyConn) Close() error { c.closed = true; return nil }
func (c *intMontyConn) Alive() bool  { return !c.closed }

func TestRunPython_StagesArtifactUploadsOutputAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	baseStore, db := newTestStore(t)
	s3Client, _, _ := newFakeS3Client(t)
	store := session.New(db.Pool, nil, session.WithS3(s3Client))

	// Also verify migration 027 default (false) and round-trip (true).
	model := "test-model"
	defaultDef := &session.AgentDefinition{
		AgentID: "coder-default",
		Model:   &model,
		ToolSet: []session.ToolServerRef{},
	}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, defaultDef))
	gotDefault, err := store.AgentDefinitions().GetCurrent(ctx, "coder-default")
	require.NoError(t, err)
	assert.False(t, gotDefault.CodeExecution)

	enabledDef := &session.AgentDefinition{
		AgentID:       "coder-enabled",
		Model:         &model,
		ToolSet:       []session.ToolServerRef{},
		CodeExecution: true,
	}
	require.NoError(t, store.AgentDefinitions().Upsert(ctx, enabledDef))

	fetchedDef, err := store.AgentDefinitions().GetCurrent(ctx, "coder-enabled")
	require.NoError(t, err)
	assert.True(t, fetchedDef.CodeExecution)

	sess := newTestSessionRow(t, ctx, baseStore)

	inputData := []byte("col1,col2\n1,2\n")
	inRef, err := store.Artifacts().PutArtifact(ctx, session.PutArtifactInput{
		SessionID:   sess.SessionID,
		VirtualPath: "/in/data.csv",
		ContentType: "text/csv",
		Data:        inputData,
	})
	require.NoError(t, err)

	valArena, valRoots, err := monty.EncodeArena([]any{"ok"})
	require.NoError(t, err)
	outData := "rows=1"
	outSum := sha256.Sum256([]byte(outData))

	var connCalls atomic.Int32
	pool, err := monty.NewPool(monty.Config{
		NewConn: func(context.Context, *monty.Config) (monty.Conn, error) {
			connCalls.Add(1)
			return &intMontyConn{
				events: []*pb.ChildEvent{
					{Kind: &pb.ChildEvent_Ok{Ok: &pb.Ok{}}},
					{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
						CallId: 1,
						Call:   &pb.OsCall_ReadText{ReadText: "/in/data.csv"},
					}}},
					{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
						CallId: 2,
						Call:   &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out/summary.txt", Data: outData}},
					}}},
					{Kind: &pb.ChildEvent_Print{Print: &pb.Print{
						Segments: []*pb.PrintSegment{{Stream: pb.PrintStream_PRINT_STREAM_STDOUT, Text: "parsed\n"}},
					}}},
					{Kind: &pb.ChildEvent_Complete{Complete: &pb.Complete{
						Value:  valRoots[0],
						Values: valArena,
					}}},
				},
			}, nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })

	acts := &Activities{Store: store, S3: s3Client, Monty: pool}
	in := RunPythonInput{
		SessionID:        sess.SessionID,
		Turn:             1,
		CallIndex:        0,
		Code:             "process()",
		InputArtifactIDs: []uuid.UUID{inRef.ID},
	}

	res1, err := acts.RunPython(ctx, in)
	require.NoError(t, err)
	assert.False(t, res1.IsError)
	assert.Equal(t, "parsed\n", res1.Stdout)
	assert.Equal(t, "ok", res1.Value)
	require.Len(t, res1.Artifacts, 1)
	assert.Equal(t, "/out/summary.txt", res1.Artifacts[0].VirtualPath)
	assert.Equal(t, int64(len(outData)), res1.Artifacts[0].SizeBytes)
	assert.Equal(t, hex.EncodeToString(outSum[:]), res1.Artifacts[0].SHA256)
	assert.Equal(t, int32(1), connCalls.Load())

	// Verify the output artifact is persisted and readable from S3.
	gotRef, gotBytes, err := store.Artifacts().GetArtifact(ctx, sess.SessionID, res1.Artifacts[0].ID)
	require.NoError(t, err)
	assert.Equal(t, "/out/summary.txt", gotRef.VirtualPath)
	assert.Equal(t, []byte(outData), gotBytes)

	// Retry with same (session_id, turn, call_index) must replay cached outcome.
	res2, err := acts.RunPython(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, res1, res2)
	assert.Equal(t, int32(1), connCalls.Load(), "retry must not re-execute Monty")

	allRefs, err := store.Artifacts().ListSessionArtifacts(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Len(t, allRefs, 2, "retry must not create duplicate output artifacts")

	// Missing input artifact records an error outcome idempotently.
	missingID := uuid.New()
	missIn := RunPythonInput{
		SessionID:        sess.SessionID,
		Turn:             1,
		CallIndex:        1,
		Code:             "noop()",
		InputArtifactIDs: []uuid.UUID{missingID},
	}
	missRes, err := acts.RunPython(ctx, missIn)
	require.NoError(t, err)
	assert.True(t, missRes.IsError)
	assert.Contains(t, missRes.Error, missingID.String())

	missReplay, err := acts.RunPython(ctx, missIn)
	require.NoError(t, err)
	assert.Equal(t, missRes, missReplay)
	assert.Equal(t, int32(1), connCalls.Load(), "missing input must not execute Monty")
}

// TestRunPython_MountsContextRecordsVersionGated proves input_context_ids
// are resolved read-only under /in/context/<id> only once the workflow passes
// ContextRefsVersion=1, and that pre-v1 replay ignores them.
func TestRunPython_MountsContextRecordsVersionGated(t *testing.T) {
	ctx := context.Background()
	_, db := newTestStore(t)
	s3Client, _, _ := newFakeS3Client(t)
	store := session.New(db.Pool, nil, session.WithS3(s3Client))
	sess := newTestSessionRow(t, ctx, store)

	payload := []byte(`{"kind":"artifact_reference"}`)
	rec, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sess.SessionID,
		Kind:      "artifact_reference",
		Payload:   payload,
	})
	require.NoError(t, err)
	rPath := "/in/context/" + rec.ID.String()

	newPool := func(conn **intMontyConn, events []*pb.ChildEvent) *monty.Pool {
		valArena, valRoots, err := monty.EncodeArena([]any{"ok"})
		require.NoError(t, err)
		full := append(append([]*pb.ChildEvent{}, events...), &pb.ChildEvent{
			Kind: &pb.ChildEvent_Complete{Complete: &pb.Complete{Value: valRoots[0], Values: valArena}},
		})
		pool, err := monty.NewPool(monty.Config{
			NewConn: func(context.Context, *monty.Config) (monty.Conn, error) {
				c := &intMontyConn{events: full}
				*conn = c
				return c, nil
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = pool.Close() })
		return pool
	}
	resumeByCallID := func(c *intMontyConn, callID uint32) *pb.ResumeCall {
		for _, req := range c.reqs {
			if rc := req.GetResumeCall(); rc != nil && rc.GetCallId() == callID {
				return rc
			}
		}
		return nil
	}

	// v1: the record mount is readable and the sandbox cannot mutate it.
	var mountedConn *intMontyConn
	pool := newPool(&mountedConn, []*pb.ChildEvent{
		{Kind: &pb.ChildEvent_Ok{Ok: &pb.Ok{}}},
		{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 1,
			Call:   &pb.OsCall_ReadText{ReadText: rPath},
		}}},
		{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 2,
			Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{
				Path: rPath,
				Data: "mutated",
			}},
		}}},
	})
	acts := &Activities{Store: store, S3: s3Client, Monty: pool, ContextStore: store.Context()}

	mountedRes, err := acts.RunPython(ctx, RunPythonInput{
		SessionID:          sess.SessionID,
		Turn:               1,
		CallIndex:          0,
		Code:               "read()",
		InputContextIDs:    []uuid.UUID{rec.ID},
		ContextRefsVersion: 1,
	})
	require.NoError(t, err)
	assert.False(t, mountedRes.IsError)
	require.NotNil(t, mountedConn)

	readResume := resumeByCallID(mountedConn, 1)
	require.NotNil(t, readResume)
	got, err := monty.DecodeArena(readResume.GetValues(), []uint32{readResume.GetResult().GetReturnValue()})
	require.NoError(t, err)
	assert.Equal(t, []any{string(payload)}, got)

	writeResume := resumeByCallID(mountedConn, 2)
	require.NotNil(t, writeResume)
	writeErr := writeResume.GetResult().GetError()
	require.NotNil(t, writeErr, "writes to /in/context must fail")
	assert.Contains(t, writeErr.GetMessage(), monty.ErrReadOnly.Error())

	// Pre-v1 replay: ContextRefsVersion 0 leaves input_context_ids ignored.
	var legacyConn *intMontyConn
	legacyPool := newPool(&legacyConn, []*pb.ChildEvent{
		{Kind: &pb.ChildEvent_Ok{Ok: &pb.Ok{}}},
		{Kind: &pb.ChildEvent_OsCall{OsCall: &pb.OsCall{
			CallId: 1,
			Call:   &pb.OsCall_ReadText{ReadText: rPath},
		}}},
	})
	legacyActs := &Activities{Store: store, S3: s3Client, Monty: legacyPool, ContextStore: store.Context()}

	legacyRes, err := legacyActs.RunPython(ctx, RunPythonInput{
		SessionID:       sess.SessionID,
		Turn:            1,
		CallIndex:       1,
		Code:            "read()",
		InputContextIDs: []uuid.UUID{rec.ID},
	})
	require.NoError(t, err)
	assert.False(t, legacyRes.IsError)
	require.NotNil(t, legacyConn)
	legacyRead := resumeByCallID(legacyConn, 1)
	require.NotNil(t, legacyRead)
	assert.NotEmpty(t, legacyRead.GetResult().GetNotFound(), "pre-v1 runs must not mount context records")

	// v1 with an unknown id fails the call without executing Monty.
	var missingConn *intMontyConn
	missingPool := newPool(&missingConn, nil)
	missingActs := &Activities{Store: store, S3: s3Client, Monty: missingPool, ContextStore: store.Context()}
	missingID := uuid.New()
	missingRes, err := missingActs.RunPython(ctx, RunPythonInput{
		SessionID:          sess.SessionID,
		Turn:               1,
		CallIndex:          2,
		Code:               "read()",
		InputContextIDs:    []uuid.UUID{missingID},
		ContextRefsVersion: 1,
	})
	require.NoError(t, err)
	assert.True(t, missingRes.IsError)
	assert.Contains(t, missingRes.Error, missingID.String())
	assert.Nil(t, missingConn, "unknown context record must not checkout Monty")

	// v1 without a configured context store is a clear error, not a panic.
	var noStoreConn *intMontyConn
	noStorePool := newPool(&noStoreConn, nil)
	noStoreActs := &Activities{Store: store, S3: s3Client, Monty: noStorePool}
	noStoreRes, err := noStoreActs.RunPython(ctx, RunPythonInput{
		SessionID:          sess.SessionID,
		Turn:               1,
		CallIndex:          3,
		Code:               "read()",
		InputContextIDs:    []uuid.UUID{rec.ID},
		ContextRefsVersion: 1,
	})
	require.NoError(t, err)
	assert.True(t, noStoreRes.IsError)
	assert.Contains(t, noStoreRes.Error, "context store is not configured")
	assert.Nil(t, noStoreConn)
}
