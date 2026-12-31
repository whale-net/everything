//go:build integration

// ContextStore's Testing lane: exercises migration 029 and the immutable
// context_record / context_archive tables against real Postgres, plus the
// cold-tier archive against real MinIO (same startArchiveMinIO precedent as
// transcript_archive_integration_test.go).
//
// Run it explicitly (requires a working Docker daemon):
//
//	bazel test //whagent_net/session:session_integration_test --test_output=all
package session_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/migrate"
	"github.com/whale-net/everything/whagent_net/migrate/schema"
	"github.com/whale-net/everything/whagent_net/session"
)

func TestContextStore_PutRecord_VerbatimBytesAndImmutableSurface(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)
	sess := createTestSession(t, ctx, store)

	// Arbitrary bytes, including NUL and invalid UTF-8, must round-trip verbatim.
	payload := []byte{0x00, 0xff, 0xfe, 0x01, 'h', 'i', 0x00, '\n', 0x7f}
	sum := sha256.Sum256(payload)

	rec, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sess.SessionID,
		Kind:      "tool.result",
		Payload:   payload,
	})
	require.NoError(t, err)
	assert.Equal(t, sess.SessionID, rec.SessionID)
	assert.Equal(t, "tool.result", rec.Kind)
	assert.Equal(t, payload, rec.Payload)
	assert.Equal(t, int64(len(payload)), rec.ByteSize)
	assert.Equal(t, hex.EncodeToString(sum[:]), rec.SHA256)
	assert.Equal(t, uuid.Version(7), rec.ID.Version(), "record IDs must be time-ordered UUIDv7")
	assert.False(t, rec.CreatedAt.IsZero())

	got, err := store.Context().GetRecordsByIDs(ctx, sess.SessionID, []uuid.UUID{rec.ID})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, payload, got[0].Payload)
	assert.Equal(t, rec.SHA256, got[0].SHA256)

	// ContextStore exposes no update/delete mutation — immutability is the
	// entire write surface, not just a convention.
	storeType := reflect.TypeOf((*session.ContextStore)(nil)).Elem()
	for i := 0; i < storeType.NumMethod(); i++ {
		name := strings.ToLower(storeType.Method(i).Name)
		assert.NotContains(t, name, "update", "ContextStore must not expose update")
		assert.NotContains(t, name, "delete", "ContextStore must not expose delete")
	}
}

func TestContextStore_PutRecord_LinkModesExclusive(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)
	sess := createTestSession(t, ctx, store)

	parent, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sess.SessionID,
		Kind:      "ctx",
		Payload:   []byte("root"),
	})
	require.NoError(t, err)

	_, err = store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID:      sess.SessionID,
		Kind:           "ctx",
		ParentHeadID:   &parent.ID,
		ExplicitRefIDs: []uuid.UUID{parent.ID},
		Payload:        []byte("both"),
	})
	require.Error(t, err, "parent_head_id and explicit_ref_ids must be mutually exclusive")

	explicit, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID:      sess.SessionID,
		Kind:           "ctx",
		ExplicitRefIDs: []uuid.UUID{parent.ID},
		Payload:        []byte("explicit"),
	})
	require.NoError(t, err)
	require.NotNil(t, explicit.ExplicitRefIDs)
	assert.Equal(t, []uuid.UUID{parent.ID}, explicit.ExplicitRefIDs)

	got, err := store.Context().GetRecordsByIDs(ctx, sess.SessionID, []uuid.UUID{explicit.ID})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, []uuid.UUID{parent.ID}, got[0].ExplicitRefIDs)
}

func TestContextStore_GetRecordsByIDs_OrderDedupAndMissing(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)
	sess := createTestSession(t, ctx, store)
	other := createTestSession(t, ctx, store)

	ids := make([]uuid.UUID, 3)
	for i := range ids {
		rec, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
			SessionID: sess.SessionID,
			Kind:      "ctx",
			Payload:   []byte{byte(i)},
		})
		require.NoError(t, err)
		ids[i] = rec.ID
	}

	// Request order [c, a, c, b, a] must come back [c, a, b] deduplicated.
	got, err := store.Context().GetRecordsByIDs(ctx, sess.SessionID, []uuid.UUID{
		ids[2], ids[0], ids[2], ids[1], ids[0],
	})
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, []uuid.UUID{ids[2], ids[0], ids[1]}, []uuid.UUID{got[0].ID, got[1].ID, got[2].ID})

	// An unknown ID is reported, not silently omitted.
	missing := uuid.New()
	_, err = store.Context().GetRecordsByIDs(ctx, sess.SessionID, []uuid.UUID{ids[0], missing})
	var notFound *session.ErrContextNotFound
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, []uuid.UUID{missing}, notFound.MissingIDs)

	// Records are scoped to their session: another session sees them as missing.
	_, err = store.Context().GetRecordsByIDs(ctx, other.SessionID, []uuid.UUID{ids[0]})
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, []uuid.UUID{ids[0]}, notFound.MissingIDs)

	// Empty request is a clean empty result, not an error.
	empty, err := store.Context().GetRecordsByIDs(ctx, sess.SessionID, nil)
	require.NoError(t, err)
	assert.Empty(t, empty)
}

func TestContextStore_ResolveHeadChain_OrderAndLimits(t *testing.T) {
	ctx := context.Background()
	store, db := newStore(t)
	sess := createTestSession(t, ctx, store)
	other := createTestSession(t, ctx, store)

	var chain []uuid.UUID
	var parent *uuid.UUID
	for i := 0; i < 4; i++ {
		rec, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
			SessionID:    sess.SessionID,
			Kind:         "ctx",
			ParentHeadID: parent,
			Payload:      bytes.Repeat([]byte{byte(i)}, 100),
		})
		require.NoError(t, err)
		id := rec.ID
		parent = &id
		chain = append(chain, id)
	}

	// Root-first order: chain[0] (root) .. chain[3] (head).
	got, err := store.Context().ResolveHeadChain(ctx, sess.SessionID, chain[3], session.DefaultChainLimits())
	require.NoError(t, err)
	require.Len(t, got, 4)
	assert.Equal(t, chain, []uuid.UUID{got[0].ID, got[1].ID, got[2].ID, got[3].ID})
	for i, rec := range got {
		assert.Equal(t, bytes.Repeat([]byte{byte(i)}, 100), rec.Payload)
	}

	// Missing head ID.
	_, err = store.Context().ResolveHeadChain(ctx, sess.SessionID, uuid.New(), session.DefaultChainLimits())
	require.ErrorIs(t, err, session.ErrContextMissingLink)

	// A parent that lives in another session is a missing link in this one.
	crossSessionParent, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: other.SessionID,
		Kind:      "ctx",
		Payload:   []byte("elsewhere"),
	})
	require.NoError(t, err)
	dangling, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID:    other.SessionID,
		Kind:         "ctx",
		ParentHeadID: &crossSessionParent.ID,
		Payload:      []byte("child"),
	})
	require.NoError(t, err)
	_, err = store.Context().ResolveHeadChain(ctx, sess.SessionID, dangling.ID, session.DefaultChainLimits())
	require.ErrorIs(t, err, session.ErrContextMissingLink)

	// Hop limit: following one link stops the traversal.
	_, err = store.Context().ResolveHeadChain(ctx, sess.SessionID, chain[3], session.ChainLimits{MaxHops: 1})
	require.ErrorIs(t, err, session.ErrContextChainLimitExceeded)

	// Byte limit: 150 bytes permits the first record but not the second.
	_, err = store.Context().ResolveHeadChain(ctx, sess.SessionID, chain[3], session.ChainLimits{MaxBytes: 150})
	require.ErrorIs(t, err, session.ErrContextChainLimitExceeded)

	// Cycle guard: force a parent cycle directly (no public API can create one).
	root, child := chain[0], chain[1]
	_, err = db.Pool.Exec(ctx, `UPDATE context_record SET parent_head_id = $1 WHERE id = $2`, child, root)
	require.NoError(t, err)
	_, err = store.Context().ResolveHeadChain(ctx, sess.SessionID, child, session.DefaultChainLimits())
	require.ErrorIs(t, err, session.ErrContextCycle)
}

func TestContextStore_ArchiveSessionRecords_SeparateColdObject(t *testing.T) {
	ctx := context.Background()
	client := startArchiveMinIO(ctx, t)

	baseStore, db := newStore(t)
	store := session.New(db.Pool, nil, session.WithS3(client))
	sess := createTestSession(t, ctx, baseStore)

	payloadX := []byte{0x00, 0x01, 0xff, 'x'}
	payloadY := []byte("second payload")

	recX, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sess.SessionID, Kind: "ctx", Payload: payloadX,
	})
	require.NoError(t, err)
	recY, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sess.SessionID, Kind: "ctx", ParentHeadID: &recX.ID, Payload: payloadY,
	})
	require.NoError(t, err)

	require.NoError(t, store.Context().ArchiveSessionRecords(ctx, sess.SessionID))

	var bucket, key string
	var recordCount int64
	var minID, maxID uuid.UUID
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT s3_bucket, s3_key, record_count, min_id, max_id
		FROM context_archive WHERE session_id = $1
	`, sess.SessionID).Scan(&bucket, &key, &recordCount, &minID, &maxID))
	assert.Equal(t, archiveTestBucket, bucket)
	assert.Equal(t, int64(2), recordCount)
	assert.Equal(t, recX.ID, minID)
	assert.Equal(t, recY.ID, maxID)
	assert.NotEqual(t, archiveObjectKey(sess.SessionID), key, "LB1: context archive must not share the transcript archive object")

	raw, err := client.Download(ctx, key)
	require.NoError(t, err)
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	require.NoError(t, err)
	defer gz.Close()

	var lines []struct {
		ID       uuid.UUID  `json:"id"`
		Kind     string     `json:"kind"`
		ParentID *uuid.UUID `json:"parent_head_id"`
		Payload  []byte     `json:"payload"`
		ByteSize int64      `json:"byte_size"`
	}
	dec := json.NewDecoder(gz)
	for dec.More() {
		var line struct {
			ID       uuid.UUID  `json:"id"`
			Kind     string     `json:"kind"`
			ParentID *uuid.UUID `json:"parent_head_id"`
			Payload  []byte     `json:"payload"`
			ByteSize int64      `json:"byte_size"`
		}
		require.NoError(t, dec.Decode(&line))
		lines = append(lines, line)
	}
	require.Len(t, lines, 2)
	assert.Equal(t, recX.ID, lines[0].ID)
	assert.Equal(t, payloadX, lines[0].Payload, "archived payload bytes must be verbatim")
	assert.Equal(t, recY.ID, lines[1].ID)
	assert.Equal(t, payloadY, lines[1].Payload)
	require.NotNil(t, lines[1].ParentID)
	assert.Equal(t, recX.ID, *lines[1].ParentID)

	// Archiving with no S3 client configured is an explicit error.
	hotOnly := session.New(db.Pool, nil)
	err = hotOnly.Context().ArchiveSessionRecords(ctx, sess.SessionID)
	require.True(t, errors.Is(err, session.ErrContextArchiveNotConfigured))
}

// TestMigration029_ContextRecords_UpDownUp verifies migration 029 applies,
// rolls back cleanly, and re-applies -- anchored at version 29 so a later
// migration never breaks it.
func TestMigration029_ContextRecords_UpDownUp(t *testing.T) {
	ctx := context.Background()
	const contextRecordsMigration = 29
	db := dbtest.NewPostgres(ctx, t, dbtest.Options{})

	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner := migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir)
	latest, err := runner.LatestVersion()
	require.NoError(t, err)
	require.GreaterOrEqual(t, latest, uint(contextRecordsMigration))

	require.NoError(t, runner.Migrate(contextRecordsMigration))

	tableExists := func(table string) bool {
		var exists bool
		require.NoError(t, db.Pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = 'public' AND table_name = $1)
		`, table).Scan(&exists))
		return exists
	}
	indexExists := func(table, index string) bool {
		var exists bool
		require.NoError(t, db.Pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE tablename = $1 AND indexname = $2)
		`, table, index).Scan(&exists))
		return exists
	}

	assert.True(t, tableExists("context_record"))
	assert.True(t, tableExists("context_archive"))
	assert.True(t, indexExists("session_artifacts", "idx_session_artifacts_session_event"))

	// Roll back exactly one migration: 029's tables and index are gone.
	require.NoError(t, runner.Migrate(contextRecordsMigration-1))
	assert.False(t, tableExists("context_record"))
	assert.False(t, tableExists("context_archive"))
	assert.False(t, indexExists("session_artifacts", "idx_session_artifacts_session_event"))

	// Re-apply: exists again.
	require.NoError(t, runner.Migrate(contextRecordsMigration))
	assert.True(t, tableExists("context_record"))
	assert.True(t, tableExists("context_archive"))
	assert.True(t, indexExists("session_artifacts", "idx_session_artifacts_session_event"))
}
