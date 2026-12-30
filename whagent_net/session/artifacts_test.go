package session

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/s3"
)

func TestArtifactObjectKey_FormatAndCoexistence(t *testing.T) {
	sessionID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	artifactID := uuid.MustParse("22222222-2222-2222-2222-222222222222")

	key := ArtifactObjectKey(sessionID, artifactID)
	assert.Equal(t, "sessions/11111111-1111-1111-1111-111111111111/artifacts/22222222-2222-2222-2222-222222222222", key)

	archiveKey := "sessions/" + sessionID.String() + ".jsonl.gz"
	assert.NotEqual(t, archiveKey, key)
	assert.False(t, strings.HasPrefix(archiveKey, "sessions/"+sessionID.String()+"/"))
}

func TestArtifactStore_WithoutS3_ReturnsErrNotConfigured(t *testing.T) {
	store := New(nil, nil)
	ctx := context.Background()

	_, err := store.Artifacts().PutArtifact(ctx, PutArtifactInput{
		SessionID:   uuid.New(),
		VirtualPath: "/out/report.txt",
		Data:        []byte("hello"),
	})
	require.ErrorIs(t, err, ErrArtifactStoreNotConfigured)

	_, _, err = store.Artifacts().GetArtifact(ctx, uuid.New(), uuid.New())
	require.ErrorIs(t, err, ErrArtifactStoreNotConfigured)
}

func TestArtifactStore_PutArtifact_ValidatesInput(t *testing.T) {
	store := New(nil, nil, WithS3(&s3.Client{}))
	ctx := context.Background()

	_, err := store.Artifacts().PutArtifact(ctx, PutArtifactInput{
		VirtualPath: "/out/report.txt",
		Data:        []byte("hello"),
	})
	require.ErrorContains(t, err, "session_id")

	_, err = store.Artifacts().PutArtifact(ctx, PutArtifactInput{
		SessionID: uuid.New(),
		Data:      []byte("hello"),
	})
	require.ErrorContains(t, err, "virtual_path")
}

func TestArtifactStore_LinkArtifactsToEvent_ValidatesInput(t *testing.T) {
	store := New(nil, nil)
	ctx := context.Background()

	// An empty artifact list is a no-op and must not touch the pool.
	require.NoError(t, store.Artifacts().LinkArtifactsToEvent(ctx, uuid.New(), uuid.New(), nil))

	err := store.Artifacts().LinkArtifactsToEvent(ctx, uuid.Nil, uuid.New(), []uuid.UUID{uuid.New()})
	require.ErrorContains(t, err, "session_id")

	err = store.Artifacts().LinkArtifactsToEvent(ctx, uuid.New(), uuid.Nil, []uuid.UUID{uuid.New()})
	require.ErrorContains(t, err, "event_id")
}
