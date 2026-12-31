//go:build integration

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const devCommitSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// The source commit of a board's dev offers against the real schema.
func TestGetDevOfferCommit_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)

	owner := migration016SeedUser(t, pool, "devcommit-owner")
	board := migration016SeedBoard(t, pool, "devcommit-board")
	other := migration016SeedBoard(t, pool, "devcommit-other")
	for _, id := range []int64{board, other} {
		_, err := pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`, id, owner)
		require.NoError(t, err)
	}
	offer := func(boardID, build int64, commit string) {
		t.Helper()
		_, err := repo.QueueDevOffer(ctx, boardID, owner, DevOfferInput{
			Build: build, SHA256: devCommitSHA, Size: 1, Location: "loc", GitCommit: commit,
		})
		require.NoError(t, err)
	}
	commit := func(boardID, build int64) string {
		t.Helper()
		got, err := repo.GetDevOfferCommit(ctx, boardID, build)
		require.NoError(t, err)
		return got
	}

	assert.Empty(t, commit(board, 100), "no offer")

	offer(board, 100, "first")
	offer(board, 101, "next")
	offer(other, 100, "elsewhere")
	assert.Equal(t, "first", commit(board, 100), "superseded offers still count")
	assert.Equal(t, "next", commit(board, 101))
	assert.Equal(t, "elsewhere", commit(other, 100))
	assert.Empty(t, commit(other, 101))

	offer(board, 100, "rebuilt")
	assert.Equal(t, "rebuilt", commit(board, 100), "newest offer of the build")
	offer(board, 100, "")
	assert.Empty(t, commit(board, 100), "newest offer recorded no commit")

	_, err := pool.Exec(ctx, `INSERT INTO firmware_offer
		(board_id, channel, build_number, image_sha256, size_bytes, download_location, queued_by_leaflab_user_id, git_commit)
		VALUES ($1, 'prod', 102, $2, 1, 'loc', $3, 'prod-commit')`, board, devCommitSHA, owner)
	require.NoError(t, err)
	assert.Empty(t, commit(board, 102), "only dev offers")
}
