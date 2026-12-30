//go:build integration

package session_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/session"
)

func TestArtifactStore_PutGetList(t *testing.T) {
	ctx := context.Background()
	client := startArchiveMinIO(ctx, t)

	baseStore, db := newStore(t)
	s := session.New(db.Pool, nil, session.WithS3(client))

	sess := createTestSession(t, ctx, baseStore)
	otherSess := createTestSession(t, ctx, baseStore)

	ev, err := baseStore.Transcript().Append(ctx, sess.SessionID, 0, "tool.result", json.RawMessage(`{"ok":true}`))
	require.NoError(t, err)

	payload1 := []byte("large tool output payload")
	sum1 := sha256.Sum256(payload1)
	ref1, err := s.Artifacts().PutArtifact(ctx, session.PutArtifactInput{
		SessionID:   sess.SessionID,
		EventID:     &ev.EventID,
		VirtualPath: "/in/tool_output.txt",
		ContentType: "text/plain",
		Data:        payload1,
	})
	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, ref1.ID)
	assert.Equal(t, sess.SessionID, ref1.SessionID)
	require.NotNil(t, ref1.EventID)
	assert.Equal(t, ev.EventID, *ref1.EventID)
	assert.Equal(t, "/in/tool_output.txt", ref1.VirtualPath)
	assert.Equal(t, archiveTestBucket, ref1.S3Bucket)
	assert.Equal(t, session.ArtifactObjectKey(sess.SessionID, ref1.ID), ref1.S3Key)
	assert.Equal(t, "text/plain", ref1.ContentType)
	assert.Equal(t, int64(len(payload1)), ref1.SizeBytes)
	assert.Equal(t, hex.EncodeToString(sum1[:]), ref1.SHA256)
	assert.False(t, ref1.CreatedAt.IsZero())

	// Second artifact omits EventID and ContentType to verify nullable FK and default content type.
	payload2 := []byte{0x00, 0x01, 0x02, 0x03}
	ref2, err := s.Artifacts().PutArtifact(ctx, session.PutArtifactInput{
		SessionID:   sess.SessionID,
		VirtualPath: "/out/result.bin",
		Data:        payload2,
	})
	require.NoError(t, err)
	assert.Nil(t, ref2.EventID)
	assert.Equal(t, "application/octet-stream", ref2.ContentType)
	assert.Equal(t, int64(len(payload2)), ref2.SizeBytes)

	gotRef, gotData, err := s.Artifacts().GetArtifact(ctx, sess.SessionID, ref1.ID)
	require.NoError(t, err)
	assert.Equal(t, ref1.ID, gotRef.ID)
	assert.Equal(t, payload1, gotData)

	// ListSessionArtifacts must work without S3 configured (no blob downloads).
	hotOnly := session.New(db.Pool, nil)
	refs, err := hotOnly.Artifacts().ListSessionArtifacts(ctx, sess.SessionID)
	require.NoError(t, err)
	require.Len(t, refs, 2)
	assert.Equal(t, ref1.ID, refs[0].ID)
	assert.Equal(t, ref2.ID, refs[1].ID)

	emptyRefs, err := hotOnly.Artifacts().ListSessionArtifacts(ctx, otherSess.SessionID)
	require.NoError(t, err)
	assert.Empty(t, emptyRefs)

	// Wrong session scope and unknown artifact ID both return pgx.ErrNoRows.
	_, _, err = s.Artifacts().GetArtifact(ctx, otherSess.SessionID, ref1.ID)
	require.ErrorIs(t, err, pgx.ErrNoRows)

	_, _, err = s.Artifacts().GetArtifact(ctx, sess.SessionID, uuid.New())
	require.ErrorIs(t, err, pgx.ErrNoRows)
}

func TestArtifactStore_PutArtifact_CoexistsWithTranscriptArchive(t *testing.T) {
	ctx := context.Background()
	client := startArchiveMinIO(ctx, t)

	baseStore, db := newStore(t)
	s := session.New(db.Pool, nil, session.WithS3(client))
	sess := createTestSession(t, ctx, baseStore)

	evs := appendFixtureEvents(t, ctx, baseStore, sess.SessionID, 2)
	uploadArchiveObject(t, ctx, client, sess.SessionID, evs)
	require.NoError(t, baseStore.Archive().Put(ctx, session.ArchiveIndex{
		SessionID:  sess.SessionID,
		S3Bucket:   archiveTestBucket,
		S3Key:      archiveObjectKey(sess.SessionID),
		EventCount: int64(len(evs)),
		MinSeq:     evs[0].Seq,
		MaxSeq:     evs[len(evs)-1].Seq,
	}))
	deleteHotRows(t, ctx, db, sess.SessionID, -1)

	body := []byte("artifact body")
	ref, err := s.Artifacts().PutArtifact(ctx, session.PutArtifactInput{
		SessionID:   sess.SessionID,
		VirtualPath: "/out/summary.txt",
		ContentType: "text/plain",
		Data:        body,
	})
	require.NoError(t, err)

	gotEvs, err := s.Transcript().Read(ctx, sess.SessionID, 0, archiveTestReadLimit)
	require.NoError(t, err)
	assertEventsEqual(t, evs, gotEvs)

	_, gotBody, err := s.Artifacts().GetArtifact(ctx, sess.SessionID, ref.ID)
	require.NoError(t, err)
	assert.Equal(t, body, gotBody)
}

func TestArtifactStore_PutArtifact_DeletesS3ObjectOnInsertFailure(t *testing.T) {
	ctx := context.Background()
	client := startArchiveMinIO(ctx, t)

	_, db := newStore(t)
	s := session.New(db.Pool, nil, session.WithS3(client))

	missingSessionID := uuid.New()
	artifactID := uuid.New()
	_, err := s.Artifacts().PutArtifact(ctx, session.PutArtifactInput{
		ID:          artifactID,
		SessionID:   missingSessionID,
		VirtualPath: "/out/orphan.txt",
		Data:        []byte("should be cleaned up"),
	})
	require.Error(t, err)

	_, err = client.Download(ctx, session.ArtifactObjectKey(missingSessionID, artifactID))
	require.Error(t, err, "uploaded object should be deleted after metadata insert failure")
}
