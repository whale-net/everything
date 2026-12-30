//go:build integration

// Cold context archive writer and transparent read hydration (FR5/FR1):
// verifies exact record identity across cache, hot Postgres, and cold S3
// after hot trim, plus the index-commit-before-trim crash-safety ordering.
package session_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/session"
)

// assertContextArchiveRecordsIdentical compares want/got field by field;
// CreatedAt is compared as an instant because a cold JSON round-trip does
// not preserve the monotonic reading or Location pointer.
func assertContextArchiveRecordsIdentical(t *testing.T, want, got session.ContextRecord, msg string) {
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

func contextArchiveFixtureIDs(recs []session.ContextRecord) []uuid.UUID {
	ids := make([]uuid.UUID, len(recs))
	for i, rec := range recs {
		ids[i] = rec.ID
	}
	return ids
}

// putContextArchiveFixture writes a root record, a parent-linked child, an
// explicit-refs record, and an empty-payload record through cachedStore so
// every record is also resident in the in-process cache. It returns the
// records in creation order.
func putContextArchiveFixture(t *testing.T, ctx context.Context, cached *session.CachingContextStore, sessionID uuid.UUID) []session.ContextRecord {
	t.Helper()

	rootPayload := []byte{0x00, 0xff, 0xfe, 'r', 'o', 'o', 't', '\n', 0x00}
	root, err := cached.PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sessionID,
		Kind:      "turn.input",
		Payload:   rootPayload,
	})
	require.NoError(t, err)

	child, err := cached.PutRecord(ctx, session.PutContextRecordInput{
		SessionID:    sessionID,
		Kind:         "tool.result",
		ParentHeadID: &root.ID,
		Payload:      []byte("child payload"),
	})
	require.NoError(t, err)

	explicit, err := cached.PutRecord(ctx, session.PutContextRecordInput{
		SessionID:      sessionID,
		Kind:           "turn.input",
		ExplicitRefIDs: []uuid.UUID{root.ID, child.ID},
		Payload:        []byte("explicit refs"),
	})
	require.NoError(t, err)

	empty, err := cached.PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sessionID,
		Kind:      "turn.input",
		Payload:   nil,
	})
	require.NoError(t, err)

	return []session.ContextRecord{root, child, explicit, empty}
}

// TestContextArchive_HydrationIdentity is the task's headline Testing case:
// a record read from the cache, from hot Postgres, and from cold S3 after the
// hot rows are trimmed has identical ID, metadata, verbatim payload, and
// sha256.
func TestContextArchive_HydrationIdentity(t *testing.T) {
	ctx := context.Background()
	client := startArchiveMinIO(ctx, t)

	_, db := newStore(t)
	store := session.New(db.Pool, nil, session.WithS3(client))
	sess := createTestSession(t, ctx, store)

	cached := session.NewCachingContextStore(store.Context(), session.NewContextCache(session.DefaultContextCacheConfig()))
	want := putContextArchiveFixture(t, ctx, cached, sess.SessionID)
	ids := contextArchiveFixtureIDs(want)

	// Sanity: the fixture's payloads are distinct and checksummed.
	for i, rec := range want {
		sum := sha256.Sum256(rec.Payload)
		assert.Equal(t, hex.EncodeToString(sum[:]), rec.SHA256, "fixture[%d] sha256", i)
		assert.Equal(t, int64(len(rec.Payload)), rec.ByteSize, "fixture[%d] byte_size", i)
	}

	// Tier 1: in-process cache (populated by PutRecord write-through).
	fromCache, err := cached.GetRecordsByIDs(ctx, sess.SessionID, ids)
	require.NoError(t, err)
	require.Len(t, fromCache, len(want))
	for i := range want {
		assertContextArchiveRecordsIdentical(t, want[i], fromCache[i], "cache read")
	}
	assert.Equal(t, uint64(len(want)), cached.Cache().Stats().Hits,
		"every record must have been served from the in-process cache")

	// Tier 2: hot Postgres, bypassing the cache.
	fromHot, err := store.Context().GetRecordsByIDs(ctx, sess.SessionID, ids)
	require.NoError(t, err)
	require.Len(t, fromHot, len(want))
	for i := range want {
		assertContextArchiveRecordsIdentical(t, want[i], fromHot[i], "hot read")
	}

	// Archiving context records must not touch the transcript cold object (LB1).
	exists, err := client.Exists(ctx, archiveObjectKey(sess.SessionID))
	require.NoError(t, err)
	assert.False(t, exists, "context archiving must never write sessions/{session_id}.jsonl.gz")

	require.NoError(t, store.Context().ArchiveSessionRecords(ctx, sess.SessionID))

	// The context archive lives at its sibling key, not the transcript key.
	exists, err = client.Exists(ctx, session.ContextArchiveObjectKey(sess.SessionID))
	require.NoError(t, err)
	assert.True(t, exists, "context archive object must exist at its sibling key")
	exists, err = client.Exists(ctx, archiveObjectKey(sess.SessionID))
	require.NoError(t, err)
	assert.False(t, exists, "LB1: transcript cold object must remain untouched")

	// Trim the hot tier only after the index row is committed.
	trimmed, err := store.ContextArchive().TrimHot(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, int64(len(want)), trimmed)
	require.NoError(t, store.ContextArchive().MarkHotTrimmed(ctx, sess.SessionID))

	var hotCount int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM context_record WHERE session_id = $1
	`, sess.SessionID).Scan(&hotCount))
	assert.Zero(t, hotCount, "hot context_record rows must be trimmed")

	var hotTrimmedAt *time.Time
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT hot_trimmed_at FROM context_archive WHERE session_id = $1
	`, sess.SessionID).Scan(&hotTrimmedAt))
	require.NotNil(t, hotTrimmedAt, "context_archive.hot_trimmed_at must be stamped after trim")

	// Tier 3: cold S3 hydration through a store with an empty cache.
	coldOnly := session.New(db.Pool, nil, session.WithS3(client))
	fromCold, err := coldOnly.Context().GetRecordsByIDs(ctx, sess.SessionID, ids)
	require.NoError(t, err)
	require.Len(t, fromCold, len(want), "every archived record must hydrate transparently from S3")
	for i := range want {
		assertContextArchiveRecordsIdentical(t, want[i], fromCold[i], "cold read")
		assert.Equal(t, fromHot[i].Payload, fromCold[i].Payload)
		assert.Equal(t, fromHot[i].SHA256, fromCold[i].SHA256)
	}

	// Cache entries stay valid across the hot tier trim.
	fromCacheAfterTrim, err := cached.GetRecordsByIDs(ctx, sess.SessionID, ids)
	require.NoError(t, err)
	for i := range want {
		assertContextArchiveRecordsIdentical(t, want[i], fromCacheAfterTrim[i], "cache read after trim")
	}

	// A head-chain walk spanning hot-trimmed records hydrates from cold too.
	headID := want[1].ID // child, whose parent is the trimmed root
	chain, err := coldOnly.Context().ResolveHeadChain(ctx, sess.SessionID, headID, session.DefaultChainLimits())
	require.NoError(t, err)
	require.Len(t, chain, 2)
	assertContextArchiveRecordsIdentical(t, want[0], chain[0], "cold chain root")
	assertContextArchiveRecordsIdentical(t, want[1], chain[1], "cold chain head")

	// An ID that was never stored is still reported missing, never fabricated
	// from the cold archive.
	unknownID := uuid.New()
	_, err = coldOnly.Context().GetRecordsByIDs(ctx, sess.SessionID, []uuid.UUID{unknownID})
	var notFound *session.ErrContextNotFound
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, []uuid.UUID{unknownID}, notFound.MissingIDs)
}

// TestContextArchive_TrimHotRequiresCommittedIndex proves the
// index-commit-before-trim ordering: a crash before the context_archive row
// is committed leaves hot rows intact and the trim refused, and the retry
// after committing the index trims cleanly.
func TestContextArchive_TrimHotRequiresCommittedIndex(t *testing.T) {
	ctx := context.Background()
	client := startArchiveMinIO(ctx, t)

	_, db := newStore(t)
	store := session.New(db.Pool, nil, session.WithS3(client))
	sess := createTestSession(t, ctx, store)

	root, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sess.SessionID, Kind: "turn.input", Payload: []byte("root"),
	})
	require.NoError(t, err)
	child, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sess.SessionID, Kind: "tool.result", ParentHeadID: &root.ID, Payload: []byte("child"),
	})
	require.NoError(t, err)
	ids := []uuid.UUID{root.ID, child.ID}

	// Crash before index commit: TrimHot must refuse and leave hot rows.
	_, err = store.ContextArchive().TrimHot(ctx, sess.SessionID)
	require.ErrorIs(t, err, session.ErrNoContextArchiveIndex)
	require.Error(t, store.ContextArchive().MarkHotTrimmed(ctx, sess.SessionID),
		"marking hot-trimmed must fail while no context_archive row exists")

	var hotCount int
	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM context_record WHERE session_id = $1
	`, sess.SessionID).Scan(&hotCount))
	assert.Equal(t, 2, hotCount, "a refused trim must leave every hot row intact")

	hot, err := store.Context().GetRecordsByIDs(ctx, sess.SessionID, ids)
	require.NoError(t, err)
	require.Len(t, hot, 2, "hot rows must remain readable after a refused trim")

	// Retry: archive (idempotent, same deterministic key) and trim.
	require.NoError(t, store.Context().ArchiveSessionRecords(ctx, sess.SessionID))
	require.NoError(t, store.Context().ArchiveSessionRecords(ctx, sess.SessionID))

	idx, err := store.ContextArchive().Get(ctx, sess.SessionID)
	require.NoError(t, err)
	require.NotNil(t, idx)
	assert.Equal(t, session.ContextArchiveObjectKey(sess.SessionID), idx.S3Key)
	assert.Equal(t, int64(2), idx.RecordCount)
	assert.Equal(t, root.ID, idx.MinID)
	assert.Equal(t, child.ID, idx.MaxID)
	assert.Nil(t, idx.HotTrimmedAt)

	n, err := store.ContextArchive().TrimHot(ctx, sess.SessionID)
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
	require.NoError(t, store.ContextArchive().MarkHotTrimmed(ctx, sess.SessionID))

	require.NoError(t, db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM context_record WHERE session_id = $1
	`, sess.SessionID).Scan(&hotCount))
	assert.Zero(t, hotCount)

	// The retried object still decodes to the exact pre-trim records.
	coldOnly := session.New(db.Pool, nil, session.WithS3(client))
	cold, err := coldOnly.Context().GetRecordsByIDs(ctx, sess.SessionID, ids)
	require.NoError(t, err)
	require.Len(t, cold, 2)
	assertContextArchiveRecordsIdentical(t, root, cold[0], "retried cold root")
	assertContextArchiveRecordsIdentical(t, child, cold[1], "retried cold child")
}

// TestContextArchive_ListArchiveEligible_ContextOnlyCases proves the
// archiver selection query picks up a terminal session whose context rows
// were never archived or whose context archive committed but crashed before
// trimming, and stops selecting it once hot_trimmed_at is stamped.
func TestContextArchive_ListArchiveEligible_ContextOnlyCases(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)
	sess := createTestSession(t, ctx, store)
	require.NoError(t, store.Sessions().UpdateStatus(ctx, sess.SessionID, session.StatusExpired, nil))

	// Mark the transcript archive fully done so transcript eligibility does
	// not mask the context-only cases.
	require.NoError(t, store.Archive().Put(ctx, session.ArchiveIndex{
		SessionID: sess.SessionID,
		S3Bucket:  archiveTestBucket,
		S3Key:     archiveObjectKey(sess.SessionID),
	}))
	require.NoError(t, store.Archive().MarkHotTrimmed(ctx, sess.SessionID))

	eligible := func() []uuid.UUID {
		t.Helper()
		ids, err := store.Sessions().ListArchiveEligible(ctx, time.Now().Add(time.Hour), 100)
		require.NoError(t, err)
		return ids
	}

	assert.NotContains(t, eligible(), sess.SessionID, "no transcript or context work left")

	rec, err := store.Context().PutRecord(ctx, session.PutContextRecordInput{
		SessionID: sess.SessionID, Kind: "turn.input", Payload: []byte("hot ctx"),
	})
	require.NoError(t, err)

	assert.Contains(t, eligible(), sess.SessionID,
		"hot context rows with no context_archive row must be eligible (case c)")

	require.NoError(t, store.ContextArchive().Put(ctx, session.ContextArchiveIndex{
		SessionID:   sess.SessionID,
		S3Bucket:    archiveTestBucket,
		S3Key:       session.ContextArchiveObjectKey(sess.SessionID),
		RecordCount: 1,
		MinID:       rec.ID,
		MaxID:       rec.ID,
	}))
	assert.Contains(t, eligible(), sess.SessionID,
		"a committed context archive row without hot_trimmed_at must be eligible (case d)")

	_, err = store.ContextArchive().TrimHot(ctx, sess.SessionID)
	require.NoError(t, err)
	require.NoError(t, store.ContextArchive().MarkHotTrimmed(ctx, sess.SessionID))
	assert.NotContains(t, eligible(), sess.SessionID,
		"a fully trimmed context archive must not be selected again")
}
