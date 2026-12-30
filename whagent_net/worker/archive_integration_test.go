//go:build integration

// Cold context archive writer (worker archive.go) against real Postgres and
// a stub S3 endpoint: proves RunArchiveBatch writes context records to
// sessions/{session_id}/context.jsonl.gz, commits the context_archive index
// row before trimming hot rows, leaves the transcript cold object untouched
// (LB1), and retries cleanly after a crash on either side of the index
// commit.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/s3"
	"github.com/whale-net/everything/whagent_net/session"
)

// newContextArchiveStubS3 starts an HTTP stub implementing the S3 subset the
// archive writer uses (PUT/HEAD/GET), so the context archive path can be
// exercised without a container runtime.
func newContextArchiveStubS3(t *testing.T) *s3.Client {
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
			w.Header().Set("ETag", `"stub-etag"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodHead:
			data, ok := objects[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Header().Set("ETag", `"stub-etag"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			data, ok := objects[r.URL.Path]
			if !ok {
				http.Error(w, "NoSuchKey", http.StatusNotFound)
				return
			}
			w.Header().Set("ETag", `"stub-etag"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		default:
			http.Error(w, "unsupported method", http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)

	client, err := s3.NewClient(context.Background(), s3.Config{
		Bucket:    "context-archive-test-bucket",
		Region:    "us-east-1",
		Endpoint:  srv.URL,
		AccessKey: "test",
		SecretKey: "test",
	})
	require.NoError(t, err)
	return client
}

func assertContextArchiveWorkerRecordsIdentical(t *testing.T, want, got session.ContextRecord, msg string) {
	t.Helper()
	assert.Equal(t, want.ID, got.ID, msg+": ID")
	assert.Equal(t, want.SessionID, got.SessionID, msg+": SessionID")
	assert.Equal(t, want.Kind, got.Kind, msg+": Kind")
	assert.Equal(t, want.ParentHeadID, got.ParentHeadID, msg+": ParentHeadID")
	assert.Equal(t, want.ExplicitRefIDs, got.ExplicitRefIDs, msg+": ExplicitRefIDs")
	assert.Equal(t, want.Payload, got.Payload, msg+": Payload must be verbatim")
	assert.Equal(t, want.ByteSize, got.ByteSize, msg+": ByteSize")
	assert.Equal(t, want.SHA256, got.SHA256, msg+": SHA256")
	assert.True(t, want.CreatedAt.Equal(got.CreatedAt), msg+": CreatedAt")
}

// newContextArchiveEligibleSession creates a terminal session whose
// updated_at is past the archive TTL cutoff.
func newContextArchiveEligibleSession(t *testing.T, ctx context.Context, store *session.Store, db *dbtest.Postgres) *session.Session {
	t.Helper()
	sess := newTestSessionRow(t, ctx, store)
	require.NoError(t, store.Sessions().UpdateStatus(ctx, sess.SessionID, session.StatusExpired, nil))
	_, err := db.Pool.Exec(ctx, `
		UPDATE sessions SET updated_at = NOW() - interval '48 hours' WHERE session_id = $1
	`, sess.SessionID)
	require.NoError(t, err)
	return sess
}

// markTranscriptArchiveDone seeds a sentinel transcript cold object and a
// fully-trimmed transcript_archive row so only the context archive path is
// in play -- and so a byte-for-byte check proves it never rewrites
// sessions/{session_id}.jsonl.gz (LB1).
func markTranscriptArchiveDone(t *testing.T, ctx context.Context, store *session.Store, client *s3.Client, sessionID uuid.UUID) (string, []byte) {
	t.Helper()
	key := fmt.Sprintf("sessions/%s.jsonl.gz", sessionID)
	sentinel := []byte("sentinel transcript cold object -- context archiving must never rewrite this (LB1)")
	_, err := client.Upload(ctx, key, sentinel, &s3.UploadOptions{ContentType: "application/gzip"})
	require.NoError(t, err)
	require.NoError(t, store.Archive().Put(ctx, session.ArchiveIndex{
		SessionID: sessionID,
		S3Bucket:  client.GetBucket(),
		S3Key:     key,
	}))
	require.NoError(t, store.Archive().MarkHotTrimmed(ctx, sessionID))
	return key, sentinel
}

func putContextArchiveWorkerFixture(t *testing.T, ctx context.Context, store *session.Store, sessionID uuid.UUID) []session.ContextRecord {
	t.Helper()
	rootPayload := []byte{0x00, 0xff, 'r', '\n', 0x00}
	root, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sessionID,
		Kind:      "turn.input",
		Payload:   rootPayload,
	})
	require.NoError(t, err)
	child, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID:    sessionID,
		Kind:         "tool.result",
		ParentHeadID: &root.ID,
		Payload:      []byte("child payload"),
	})
	require.NoError(t, err)
	return []session.ContextRecord{root, child}
}

func assertContextArchiveHotTrimmed(t *testing.T, ctx context.Context, db *dbtest.Postgres, store *session.Store, sessionID uuid.UUID) *session.ContextArchiveIndex {
	t.Helper()
	var hotCount int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM context_record WHERE session_id = $1
	`, sessionID).Scan(&hotCount))
	assert.Zero(t, hotCount, "hot context_record rows must be trimmed after the index row commits")

	idx, err := store.ContextArchive().Get(ctx, sessionID)
	require.NoError(t, err)
	require.NotNil(t, idx, "a context_archive row must exist")
	require.NotNil(t, idx.HotTrimmedAt, "hot_trimmed_at must be stamped after the trim")
	return idx
}

// TestRunArchiveBatch_ArchivesContextRecordsSeparatelyAndTrims walks the
// happy path: the batch uploads the gzipped context archive to its sibling
// key, commits the index row, then trims hot rows and stamps hot_trimmed_at;
// the transcript cold object stays byte-for-byte untouched, and the trimmed
// records hydrate back with identical identity.
func TestRunArchiveBatch_ArchivesContextRecordsSeparatelyAndTrims(t *testing.T) {
	ctx := context.Background()
	_, db := newTestStore(t)
	s3Client := newContextArchiveStubS3(t)
	store := session.New(db.Pool, nil, session.WithS3(s3Client))
	sess := newContextArchiveEligibleSession(t, ctx, store, db)
	transcriptKey, sentinel := markTranscriptArchiveDone(t, ctx, store, s3Client, sess.SessionID)

	want := putContextArchiveWorkerFixture(t, ctx, store, sess.SessionID)
	contextKey := session.ContextArchiveObjectKey(sess.SessionID)

	a := &Activities{Store: store, S3: s3Client}
	res, err := a.RunArchiveBatch(ctx, ArchiveConfig{
		S3Bucket:      s3Client.GetBucket(),
		TranscriptTTL: time.Hour,
		BatchSize:     10,
	})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.ArchivedCount, 1)

	idx := assertContextArchiveHotTrimmed(t, ctx, db, store, sess.SessionID)
	assert.Equal(t, contextKey, idx.S3Key)
	assert.Equal(t, s3Client.GetBucket(), idx.S3Bucket)
	assert.Equal(t, int64(len(want)), idx.RecordCount)
	assert.Equal(t, want[0].ID, idx.MinID)
	assert.Equal(t, want[len(want)-1].ID, idx.MaxID)

	raw, err := s3Client.Download(ctx, contextKey)
	require.NoError(t, err)
	archived, err := session.DecodeContextArchive(raw)
	require.NoError(t, err)
	require.Len(t, archived, len(want))
	for i := range want {
		assertContextArchiveWorkerRecordsIdentical(t, want[i], archived[i], "archived context record")
	}

	// The transcript cold object is byte-for-byte untouched (LB1).
	transcriptAfter, err := s3Client.Download(ctx, transcriptKey)
	require.NoError(t, err)
	assert.Equal(t, sentinel, transcriptAfter, "sessions/{session_id}.jsonl.gz must remain untouched")

	// Cold hydration is transparent through a store with no cache.
	coldStore := session.New(db.Pool, nil, session.WithS3(s3Client))
	ids := []uuid.UUID{want[0].ID, want[1].ID}
	hydrated, err := coldStore.Context().GetRecordsByIDs(ctx, sess.SessionID, ids)
	require.NoError(t, err)
	require.Len(t, hydrated, len(want))
	for i := range want {
		assertContextArchiveWorkerRecordsIdentical(t, want[i], hydrated[i], "hydrated context record")
	}

	// A second pass is a no-op: nothing eligible, object unchanged.
	contextBytes := append([]byte(nil), raw...)
	res, err = a.RunArchiveBatch(ctx, ArchiveConfig{
		S3Bucket:      s3Client.GetBucket(),
		TranscriptTTL: time.Hour,
		BatchSize:     10,
	})
	require.NoError(t, err)
	assert.Zero(t, res.ArchivedCount)
	rawAgain, err := s3Client.Download(ctx, contextKey)
	require.NoError(t, err)
	assert.Equal(t, contextBytes, rawAgain, "a completed archive must not be re-uploaded")
}

// TestRunArchiveBatch_ResumesContextTrimAfterIndexCommitCrash simulates a
// run that uploaded the context object and committed the index row but
// crashed before trimming: the next batch trims and stamps hot_trimmed_at
// without re-uploading the committed object.
func TestRunArchiveBatch_ResumesContextTrimAfterIndexCommitCrash(t *testing.T) {
	ctx := context.Background()
	_, db := newTestStore(t)
	s3Client := newContextArchiveStubS3(t)
	store := session.New(db.Pool, nil, session.WithS3(s3Client))
	sess := newContextArchiveEligibleSession(t, ctx, store, db)
	markTranscriptArchiveDone(t, ctx, store, s3Client, sess.SessionID)

	want := putContextArchiveWorkerFixture(t, ctx, store, sess.SessionID)
	key := session.ContextArchiveObjectKey(sess.SessionID)

	records, err := store.ContextArchive().ListHotRecords(ctx, sess.SessionID)
	require.NoError(t, err)
	require.Len(t, records, len(want))
	body, err := session.EncodeContextArchive(records)
	require.NoError(t, err)
	_, err = s3Client.Upload(ctx, key, body, &s3.UploadOptions{ContentType: "application/gzip"})
	require.NoError(t, err)
	require.NoError(t, store.ContextArchive().Put(ctx, session.ContextArchiveIndex{
		SessionID:   sess.SessionID,
		S3Bucket:    s3Client.GetBucket(),
		S3Key:       key,
		RecordCount: int64(len(records)),
		MinID:       records[0].ID,
		MaxID:       records[len(records)-1].ID,
	}))
	committedBytes := append([]byte(nil), body...)

	// Sanity: the crashed state is eligible again, and hot rows are intact.
	eligible, err := store.Sessions().ListArchiveEligible(ctx, time.Now(), 10)
	require.NoError(t, err)
	assert.Contains(t, eligible, sess.SessionID, "a context_archive row without hot_trimmed_at must be retried")
	var hotCount int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM context_record WHERE session_id = $1
	`, sess.SessionID).Scan(&hotCount))
	assert.Equal(t, len(want), hotCount)

	a := &Activities{Store: store, S3: s3Client}
	_, err = a.RunArchiveBatch(ctx, ArchiveConfig{
		S3Bucket:      s3Client.GetBucket(),
		TranscriptTTL: time.Hour,
		BatchSize:     10,
	})
	require.NoError(t, err)

	assertContextArchiveHotTrimmed(t, ctx, db, store, sess.SessionID)

	afterBytes, err := s3Client.Download(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, committedBytes, afterBytes, "an already-committed context archive object must not be re-uploaded")

	coldStore := session.New(db.Pool, nil, session.WithS3(s3Client))
	hydrated, err := coldStore.Context().GetRecordsByIDs(ctx, sess.SessionID, []uuid.UUID{want[0].ID, want[1].ID})
	require.NoError(t, err)
	require.Len(t, hydrated, len(want))
	for i := range want {
		assertContextArchiveWorkerRecordsIdentical(t, want[i], hydrated[i], "hydrated context record")
	}
}

// TestRunArchiveBatch_RetriesContextArchiveUploadedBeforeIndexCrash simulates
// a run that uploaded the context object and crashed before committing the
// index row: hot rows are still intact, the session is still eligible, and
// the retry commits the index before trimming.
func TestRunArchiveBatch_RetriesContextArchiveUploadedBeforeIndexCrash(t *testing.T) {
	ctx := context.Background()
	_, db := newTestStore(t)
	s3Client := newContextArchiveStubS3(t)
	store := session.New(db.Pool, nil, session.WithS3(s3Client))
	sess := newContextArchiveEligibleSession(t, ctx, store, db)
	markTranscriptArchiveDone(t, ctx, store, s3Client, sess.SessionID)

	want := putContextArchiveWorkerFixture(t, ctx, store, sess.SessionID)
	key := session.ContextArchiveObjectKey(sess.SessionID)

	// Upload the object as a crashed run would have, without any index row.
	records, err := store.ContextArchive().ListHotRecords(ctx, sess.SessionID)
	require.NoError(t, err)
	body, err := session.EncodeContextArchive(records)
	require.NoError(t, err)
	_, err = s3Client.Upload(ctx, key, body, &s3.UploadOptions{ContentType: "application/gzip"})
	require.NoError(t, err)

	idx, err := store.ContextArchive().Get(ctx, sess.SessionID)
	require.NoError(t, err)
	require.Nil(t, idx)
	var hotCount int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM context_record WHERE session_id = $1
	`, sess.SessionID).Scan(&hotCount))
	assert.Equal(t, len(want), hotCount, "a crash before the index commit must leave hot rows intact")

	a := &Activities{Store: store, S3: s3Client}
	res, err := a.RunArchiveBatch(ctx, ArchiveConfig{
		S3Bucket:      s3Client.GetBucket(),
		TranscriptTTL: time.Hour,
		BatchSize:     10,
	})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.ArchivedCount, 1)

	idx = assertContextArchiveHotTrimmed(t, ctx, db, store, sess.SessionID)
	assert.Equal(t, key, idx.S3Key)
	assert.Equal(t, int64(len(want)), idx.RecordCount)

	raw, err := s3Client.Download(ctx, key)
	require.NoError(t, err)
	archived, err := session.DecodeContextArchive(raw)
	require.NoError(t, err)
	require.Len(t, archived, len(want))
	for i := range want {
		assertContextArchiveWorkerRecordsIdentical(t, want[i], archived[i], "archived context record")
	}

	coldStore := session.New(db.Pool, nil, session.WithS3(s3Client))
	hydrated, err := coldStore.Context().GetRecordsByIDs(ctx, sess.SessionID, []uuid.UUID{want[0].ID, want[1].ID})
	require.NoError(t, err)
	require.Len(t, hydrated, len(want))
	for i := range want {
		assertContextArchiveWorkerRecordsIdentical(t, want[i], hydrated[i], "hydrated context record")
	}
}
