//go:build integration

package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const releaseTestSha = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func releaseTestInput(build int64, target string) FirmwareReleaseInput {
	return FirmwareReleaseInput{
		BuildNumber:        build,
		HardwareTarget:     target,
		TrustAnchorMarker:  "marker",
		SigningKeySlot:     1,
		ImageSHA256:        releaseTestSha,
		PayloadSizeBytes:   4096,
		PayloadSHA256:      releaseTestSha,
		GitCommit:          "abc123",
		ObjectKey:          fmt.Sprintf("firmware/%s/%d.bin", target, build),
		RegistryArtifactID: fmt.Sprintf("artifact-%s-%d", target, build),
	}
}

func releaseTestInsert(t *testing.T, repo *Repository, build int64, target string) FirmwareReleaseRow {
	t.Helper()
	row, err := repo.InsertFirmwareRelease(context.Background(), releaseTestInput(build, target))
	require.NoError(t, err)
	releaseTestPromote(t, repo, row)
	return row
}

// releaseTestPromote records row as the currently promoted build.
func releaseTestPromote(t *testing.T, repo *Repository, row FirmwareReleaseRow) {
	t.Helper()
	_, err := repo.db.Exec(context.Background(), `INSERT INTO firmware_promotion
		(registry_promotion_id, registry_artifact_id, build_number, valid_from)
		VALUES ('promotion-' || $1, $1, $2, clock_timestamp())`, row.RegistryArtifactID, row.BuildNumber)
	require.NoError(t, err)
}

func releaseTestState(t *testing.T, pool *pgxpool.Pool, approvalID int64) string {
	t.Helper()
	var state string
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT state FROM firmware_release_approval WHERE firmware_release_approval_id = $1`, approvalID).Scan(&state))
	return state
}

// releaseTestAwaitBlocked waits until n backends are waiting on a lock.
func releaseTestAwaitBlocked(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var blocked int
		err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&blocked)
		return err == nil && blocked >= n
	}, 10*time.Second, 20*time.Millisecond)
}

func TestFirmwareRelease_InsertListAndMaxBuild_Integration(t *testing.T) {
	ctx := context.Background()
	repo := NewRepository(newLeafLabTestPool(t))

	newest, err := repo.MaxFirmwareBuildNumber(ctx)
	require.NoError(t, err)
	assert.Zero(t, newest)

	in := releaseTestInput(5, "esp32")
	first, err := repo.InsertFirmwareRelease(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, in, first.FirmwareReleaseInput)
	assert.Nil(t, first.WithdrawnAt)
	second := releaseTestInsert(t, repo, 7, "esp32")
	releaseTestInsert(t, repo, 8, "other")
	top := releaseTestInsert(t, repo, 9, "esp32")

	// Newer-than spans every hardware target.
	for _, build := range []int64{4, 9} {
		in := releaseTestInput(build, "third")
		_, err := repo.InsertFirmwareRelease(ctx, in)
		assert.ErrorIs(t, err, ErrFirmwareReleaseNotNewer, "build %d", build)
	}

	require.NoError(t, repo.WithdrawFirmwareRelease(ctx, top.ReleaseID, "op", "bad"))
	newest, err = repo.MaxFirmwareBuildNumber(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 9, newest, "withdrawn builds still count")
	_, err = repo.InsertFirmwareRelease(ctx, releaseTestInput(9, "third"))
	assert.ErrorIs(t, err, ErrFirmwareReleaseNotNewer)

	listed, err := repo.ListPublishedFirmwareReleases(ctx, "esp32", false)
	require.NoError(t, err)
	require.Len(t, listed, 2)
	assert.Equal(t, []int64{second.ReleaseID, first.ReleaseID}, []int64{listed[0].ReleaseID, listed[1].ReleaseID})
	listed, err = repo.ListPublishedFirmwareReleases(ctx, "third", false)
	require.NoError(t, err)
	assert.Empty(t, listed, "refused inserts record nothing")
}

// Concurrent inserts must never record a build below one already recorded.
func TestFirmwareRelease_ConcurrentInserts_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)

	run := func(builds []int64) []error {
		errs := make([]error, len(builds))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i, build := range builds {
			wg.Add(1)
			go func() {
				defer wg.Done()
				in := releaseTestInput(build, "esp32")
				in.RegistryArtifactID = fmt.Sprintf("artifact-%d-%d", build, i)
				<-start
				_, errs[i] = repo.InsertFirmwareRelease(ctx, in)
			}()
		}
		close(start)
		wg.Wait()
		return errs
	}

	same := make([]int64, 12)
	for i := range same {
		same[i] = 1
	}
	var won int
	for _, err := range run(same) {
		if err == nil {
			won++
		} else {
			assert.ErrorIs(t, err, ErrFirmwareReleaseNotNewer)
		}
	}
	assert.Equal(t, 1, won)

	for round := range 10 {
		builds := make([]int64, 12)
		for i := range builds {
			builds[i] = int64(100*(round+1) - i)
		}
		for _, err := range run(builds) {
			if err != nil {
				assert.ErrorIs(t, err, ErrFirmwareReleaseNotNewer)
			}
		}
	}
	var outOfOrder int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM (
		SELECT build_number, lag(build_number) OVER (ORDER BY firmware_release_id) AS previous
		FROM firmware_release) r WHERE build_number <= previous`).Scan(&outOfOrder))
	assert.Zero(t, outOfOrder, "a build was recorded after a newer one")
}

func TestFirmwareRelease_WithdrawCancelsPendingApprovals_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	user := migration016SeedUser(t, pool, "rel-user")
	release := releaseTestInsert(t, repo, 1, "esp32")
	other := releaseTestInsert(t, repo, 2, "esp32")

	approve := func(device string, releaseID int64) FirmwareApprovalRow {
		board := migration016SeedBoard(t, pool, device)
		row, err := repo.InsertFirmwareApproval(ctx, board, releaseID, user)
		require.NoError(t, err)
		return row
	}
	a := approve("rel-a", release.ReleaseID)
	b := approve("rel-b", release.ReleaseID)
	installed := approve("rel-c", release.ReleaseID)
	_, err := pool.Exec(ctx, `UPDATE firmware_release_approval SET state = 'installed'
		WHERE firmware_release_approval_id = $1`, installed.ApprovalID)
	require.NoError(t, err)
	unrelated := approve("rel-d", other.ReleaseID)

	require.NoError(t, repo.WithdrawFirmwareRelease(ctx, release.ReleaseID, "op", "bad build"))
	assert.Equal(t, "cancelled", releaseTestState(t, pool, a.ApprovalID))
	assert.Equal(t, "cancelled", releaseTestState(t, pool, b.ApprovalID))
	assert.Equal(t, "installed", releaseTestState(t, pool, installed.ApprovalID))
	assert.Equal(t, "pending", releaseTestState(t, pool, unrelated.ApprovalID))
	_, found, err := repo.GetPendingFirmwareApproval(ctx, a.BoardID)
	require.NoError(t, err)
	assert.False(t, found)

	// A repeat keeps the first withdrawal.
	require.NoError(t, repo.WithdrawFirmwareRelease(ctx, release.ReleaseID, "someone else", "again"))
	var by, reason string
	require.NoError(t, pool.QueryRow(ctx, `SELECT withdrawn_by, withdraw_reason FROM firmware_release
		WHERE firmware_release_id = $1`, release.ReleaseID).Scan(&by, &reason))
	assert.Equal(t, "op", by)
	assert.Equal(t, "bad build", reason)

	assert.ErrorIs(t, repo.WithdrawFirmwareRelease(ctx, 999999, "op", "x"), ErrFirmwareReleaseNotFound)
	_, err = repo.InsertFirmwareApproval(ctx, a.BoardID, release.ReleaseID, user)
	assert.ErrorIs(t, err, ErrFirmwareReleaseWithdrawn)
}

func TestFirmwareApproval_SupersedeCancelAndRefusals_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	user := migration016SeedUser(t, pool, "appr-user")
	board := migration016SeedBoard(t, pool, "appr-board")
	_, err := pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`, board, user)
	require.NoError(t, err)
	first := releaseTestInsert(t, repo, 1, "esp32")
	second := releaseTestInsert(t, repo, 2, "esp32")

	_, found, err := repo.GetPendingFirmwareApproval(ctx, board)
	require.NoError(t, err)
	assert.False(t, found)
	cancelled, err := repo.CancelFirmwareApproval(ctx, board)
	require.NoError(t, err)
	assert.False(t, cancelled)

	old, err := repo.InsertFirmwareApproval(ctx, board, first.ReleaseID, user)
	require.NoError(t, err)
	assert.Equal(t, "pending", old.State)
	assert.Equal(t, user, old.ApprovedBy)
	current, err := repo.InsertFirmwareApproval(ctx, board, second.ReleaseID, user)
	require.NoError(t, err)
	assert.Equal(t, "superseded", releaseTestState(t, pool, old.ApprovalID))
	got, found, err := repo.GetPendingFirmwareApproval(ctx, board)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, current, got)

	// A refused approval leaves the pending one in place.
	_, err = repo.InsertFirmwareApproval(ctx, board, 999999, user)
	assert.ErrorIs(t, err, ErrFirmwareReleaseNotFound)
	assert.Equal(t, "pending", releaseTestState(t, pool, current.ApprovalID))

	cancelled, err = repo.CancelFirmwareApproval(ctx, board)
	require.NoError(t, err)
	assert.True(t, cancelled)
	assert.Equal(t, "cancelled", releaseTestState(t, pool, current.ApprovalID))

	// Simultaneous approvals of one board all succeed, leaving one pending.
	errs := make([]error, 12)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = repo.InsertFirmwareApproval(ctx, board, []int64{first.ReleaseID, second.ReleaseID}[i%2], user)
		}()
	}
	wg.Wait()
	require.NoError(t, errors.Join(errs...))
	var pending int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM firmware_release_approval
		WHERE board_id = $1 AND state = 'pending'`, board).Scan(&pending))
	assert.Equal(t, 1, pending)
}

// An approval that starts while a withdrawal is uncommitted is refused.
func TestFirmwareApproval_WithdrawalInFlight_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	user := migration016SeedUser(t, pool, "race-user")
	board := migration016SeedBoard(t, pool, "race-board")
	release := releaseTestInsert(t, repo, 1, "esp32")

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once Commit succeeds
	_, err = tx.Exec(ctx, `UPDATE firmware_release SET withdrawn_at = NOW(), withdrawn_by = 'op',
		withdraw_reason = 'bad' WHERE firmware_release_id = $1`, release.ReleaseID)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		_, err := repo.InsertFirmwareApproval(ctx, board, release.ReleaseID, user)
		done <- err
	}()
	releaseTestAwaitBlocked(t, pool, 1)
	require.NoError(t, tx.Commit(ctx))
	assert.ErrorIs(t, <-done, ErrFirmwareReleaseWithdrawn)
}

// A withdrawal that starts while an approval is uncommitted waits for it and
// then cancels it.
func TestFirmwareRelease_WithdrawDuringApproval_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	user := migration016SeedUser(t, pool, "race2-user")
	board := migration016SeedBoard(t, pool, "race2-board")
	older := releaseTestInsert(t, repo, 1, "esp32")
	release := releaseTestInsert(t, repo, 2, "esp32")
	previous, err := repo.InsertFirmwareApproval(ctx, board, older.ReleaseID, user)
	require.NoError(t, err)

	// Holding the previous approval's row stalls the new approval mid-transaction.
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx) //nolint:errcheck // releases the held row
	_, err = tx.Exec(ctx, `SELECT 1 FROM firmware_release_approval
		WHERE firmware_release_approval_id = $1 FOR UPDATE`, previous.ApprovalID)
	require.NoError(t, err)

	var approval FirmwareApprovalRow
	approved := make(chan error, 1)
	go func() {
		var err error
		approval, err = repo.InsertFirmwareApproval(ctx, board, release.ReleaseID, user)
		approved <- err
	}()
	releaseTestAwaitBlocked(t, pool, 1)
	withdrawn := make(chan error, 1)
	go func() { withdrawn <- repo.WithdrawFirmwareRelease(ctx, release.ReleaseID, "op", "bad") }()
	releaseTestAwaitBlocked(t, pool, 2)
	require.NoError(t, tx.Rollback(ctx))

	require.NoError(t, <-approved)
	require.NoError(t, <-withdrawn)
	assert.Equal(t, "cancelled", releaseTestState(t, pool, approval.ApprovalID))
	assert.Equal(t, "superseded", releaseTestState(t, pool, previous.ApprovalID))
}

// The history query keeps each release's latest approval for this board only.
func TestListBoardFirmwareHistory_LatestApprovalPerRelease(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)

	var boardID, userID int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO board (device_id) VALUES ('leaflab-history') RETURNING board_id`).Scan(&boardID))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO leaflab_user (oidc_sub) VALUES ('history') RETURNING leaflab_user_id`).Scan(&userID))
	_, err := pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`, boardID, userID)
	require.NoError(t, err)
	ids := map[int]int64{}
	for _, build := range []int{1, 2} {
		var id int64
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO firmware_release (build_number, hardware_target, trust_anchor_marker,
			signing_key_slot, image_sha256, payload_size_bytes, payload_sha256, git_commit, object_key, registry_artifact_id)
			VALUES ($1, 'esp32', 'm', 0, repeat('a', 64), 1, repeat('b', 64), 'c', 'k', $2) RETURNING firmware_release_id`, build, fmt.Sprintf("art-%d", build)).Scan(&id))
		ids[build] = id
	}
	for _, state := range []string{"cancelled", "installed"} {
		_, err := pool.Exec(ctx, `INSERT INTO firmware_release_approval (board_id, firmware_release_id, approved_by_leaflab_user_id, state)
			VALUES ($1, $2, $3, $4)`, boardID, ids[1], userID, state)
		require.NoError(t, err)
	}

	rows, err := repo.ListBoardFirmwareHistory(ctx, boardID, "esp32")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.EqualValues(t, 2, rows[0].BuildNumber)
	assert.Nil(t, rows[0].ApprovalState)
	require.NotNil(t, rows[1].ApprovalState)
	assert.Equal(t, "installed", *rows[1].ApprovalState)
}

func releaseTestFlashParts() []FirmwareFlashPartRow {
	return []FirmwareFlashPartRow{
		{Name: "bootloader", Offset: 0x1000, Size: 64, SHA256: releaseTestSha, ObjectKey: "leaflab/firmware/releases/5-parts/bootloader.bin"},
		{Name: "partitions", Offset: 0x8000, Size: 48, SHA256: releaseTestSha, ObjectKey: "leaflab/firmware/releases/5-parts/partitions.bin"},
		{Name: "otadata", Offset: 0xe000, Size: 32, SHA256: releaseTestSha, ObjectKey: "leaflab/firmware/releases/5-parts/otadata.bin"},
		{Name: "app", Offset: 0x10000, Size: 4096, SHA256: releaseTestSha, ObjectKey: "leaflab/firmware/releases/5-parts/app.bin"},
	}
}

// A release and its parts are recorded together and read back ordered by offset;
// an OTA-only release has none, and recorded rows are immutable.
func TestFirmwareRelease_FlashSetInsertAndRead_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)

	in := releaseTestInput(5, "esp32")
	in.Chip = "esp32"
	in.FlashSize = "4MB"
	parts := releaseTestFlashParts()
	parts[0], parts[1] = parts[1], parts[0]
	in.FlashParts = parts
	row, err := repo.InsertFirmwareRelease(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, in, row.FirmwareReleaseInput)

	got, found, err := repo.GetFirmwareReleaseByBuild(ctx, 5)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "esp32", got.Chip)
	assert.Equal(t, "4MB", got.FlashSize)
	loaded, err := repo.GetFirmwareFlashSet(ctx, row.ReleaseID)
	require.NoError(t, err)
	require.Len(t, loaded, 4)
	for i, name := range []string{"bootloader", "partitions", "otadata", "app"} {
		assert.Equal(t, name, loaded[i].Name)
	}
	assert.Equal(t, int64(0x1000), loaded[0].Offset)
	assert.Equal(t, int64(0x10000), loaded[3].Offset)

	ota := releaseTestInsert(t, repo, 6, "esp32")
	assert.Empty(t, ota.Chip)
	assert.Empty(t, ota.FlashParts)
	none, err := repo.GetFirmwareFlashSet(ctx, ota.ReleaseID)
	require.NoError(t, err)
	assert.Empty(t, none)

	_, err = pool.Exec(ctx, `UPDATE firmware_release_flash_part SET size = 99
		WHERE firmware_release_id = $1 AND name = 'app'`, row.ReleaseID)
	assert.ErrorContains(t, err, "immutable")
	_, err = pool.Exec(ctx, `DELETE FROM firmware_release_flash_part
		WHERE firmware_release_id = $1 AND name = 'app'`, row.ReleaseID)
	assert.ErrorContains(t, err, "immutable")

	// A half-specified flash set is refused before anything lands.
	half := releaseTestInput(7, "esp32")
	half.Chip = "esp32"
	_, err = repo.InsertFirmwareRelease(ctx, half)
	assert.ErrorContains(t, err, "firmware_release_flash_set_identity")

	// A bad part rolls back the release row and every earlier part too.
	bad := releaseTestInput(8, "esp32")
	bad.Chip, bad.FlashSize = "esp32", "4MB"
	bad.FlashParts = []FirmwareFlashPartRow{
		{Name: "bootloader", Offset: 0, Size: 1, SHA256: releaseTestSha, ObjectKey: "leaflab/a.bin"},
		{Name: "app", Offset: -1, Size: 1, SHA256: releaseTestSha, ObjectKey: "leaflab/b.bin"},
	}
	_, err = repo.InsertFirmwareRelease(ctx, bad)
	assert.ErrorContains(t, err, "firmware_release_flash_part")
	_, found, err = repo.GetFirmwareReleaseByBuild(ctx, 8)
	require.NoError(t, err)
	assert.False(t, found)
	var orphanParts int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM firmware_release_flash_part p
		WHERE NOT EXISTS (SELECT 1 FROM firmware_release r WHERE r.firmware_release_id = p.firmware_release_id)`).Scan(&orphanParts))
	assert.Zero(t, orphanParts)
}
