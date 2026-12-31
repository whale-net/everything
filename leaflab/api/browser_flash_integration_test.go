//go:build integration

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const browserFlashTestSha = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type browserFlashIntegrationImages struct {
	objects map[string][]byte
	err     error
}

func (r *browserFlashIntegrationImages) ReadReleaseObject(_ context.Context, key string) ([]byte, error) {
	if r.err != nil {
		return nil, r.err
	}
	data, ok := r.objects[key]
	if !ok {
		return nil, errors.New("missing browser flash object " + key)
	}
	return data, nil
}

type browserFlashIntegrationFixture struct {
	pool     *pgxpool.Pool
	repo     *Repository
	srv      *LeafLabAPIServer
	images   *browserFlashIntegrationImages
	promoted []FirmwareReleaseRow
}

func newBrowserFlashIntegrationFixture(t *testing.T) *browserFlashIntegrationFixture {
	t.Helper()
	pool := newLeafLabTestPool(t)
	repo := NewRepository(pool)
	images := &browserFlashIntegrationImages{objects: map[string][]byte{}}
	srv := NewLeafLabAPIServer(repo, nil, slog.Default()).WithBrowserFlashImages(images)
	return &browserFlashIntegrationFixture{pool: pool, repo: repo, srv: srv, images: images}
}

func browserFlashIntegrationParts(prefix string) ([]FirmwareFlashPartRow, map[string][]byte) {
	names := []string{"bootloader", "partitions", "otadata", "app"}
	parts := make([]FirmwareFlashPartRow, 0, len(names))
	objects := map[string][]byte{}
	for i, name := range names {
		data := []byte("browser flash " + prefix + " " + name)
		sum := sha256.Sum256(data)
		key := "firmware/" + prefix + "/" + name + ".bin"
		parts = append(parts, FirmwareFlashPartRow{
			Name:      name,
			Offset:    int64(i+1) * 0x1000,
			Size:      int64(len(data)),
			SHA256:    hex.EncodeToString(sum[:]),
			ObjectKey: key,
		})
		objects[key] = data
	}
	return parts, objects
}

func (f *browserFlashIntegrationFixture) seedRelease(t *testing.T, build int64, chip, flashSize string, parts []FirmwareFlashPartRow) FirmwareReleaseRow {
	t.Helper()
	row, err := f.repo.InsertFirmwareRelease(context.Background(), FirmwareReleaseInput{
		BuildNumber:        build,
		HardwareTarget:     "esp32",
		TrustAnchorMarker:  "browser-flash-marker",
		SigningKeySlot:     1,
		ImageSHA256:        browserFlashTestSha,
		PayloadSizeBytes:   4096,
		PayloadSHA256:      browserFlashTestSha,
		GitCommit:          "browser-flash",
		ObjectKey:          fmt.Sprintf("firmware/browser-flash/%d.bin", build),
		RegistryArtifactID: fmt.Sprintf("browser-flash-artifact-%d", build),
		Chip:               chip,
		FlashSize:          flashSize,
		FlashParts:         parts,
	})
	require.NoError(t, err)
	return row
}

// promote appends row to the environment's promotion history.
func (f *browserFlashIntegrationFixture) promote(t *testing.T, row FirmwareReleaseRow) {
	t.Helper()
	f.promoted = append(f.promoted, row)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	promos := make([]firmwarePromotion, len(f.promoted))
	for i, r := range f.promoted {
		promos[i] = firmwarePromotion{
			PromotionID: fmt.Sprintf("browser-flash-promo-%d", r.BuildNumber),
			ArtifactID:  r.RegistryArtifactID,
			BuildNumber: r.BuildNumber,
			ValidFrom:   base.Add(time.Duration(i) * time.Minute),
		}
	}
	require.NoError(t, f.repo.ReplaceFirmwarePromotions(context.Background(), promos))
}

func browserFlashSeedUser(t *testing.T, pool *pgxpool.Pool, oidcSub string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(context.Background(),
		`INSERT INTO leaflab_user (oidc_sub) VALUES ($1) RETURNING leaflab_user_id`, oidcSub).Scan(&id))
	return id
}

func browserFlashSeedBoard(t *testing.T, pool *pgxpool.Pool, deviceID string, name *string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(context.Background(),
		`INSERT INTO board (device_id, name) VALUES ($1, $2) RETURNING board_id`, deviceID, name).Scan(&id))
	return id
}

func browserFlashOpenOwner(t *testing.T, pool *pgxpool.Pool, boardID, userID int64) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`, boardID, userID)
	require.NoError(t, err)
}

func browserFlashOpenCredential(t *testing.T, pool *pgxpool.Pool, boardID int64) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`INSERT INTO device_credential (board_id, credential_hash) VALUES ($1, 'hash')`, boardID)
	require.NoError(t, err)
}

func browserFlashStringPtr(s string) *string { return &s }

func browserFlashClaimsCtx(subject string) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &grpcauth.Claims{Subject: subject})
}

func TestBrowserFlashReleaseSelection_Integration(t *testing.T) {
	ctx := context.Background()
	f := newBrowserFlashIntegrationFixture(t)

	_, _, _, err := f.repo.NewestBrowserFlashRelease(ctx, "esp32", "4MB")
	assert.ErrorIs(t, err, ErrBrowserFlashNoCompleteRelease)

	// A promoted legacy release without a flash set does not qualify.
	legacy := f.seedRelease(t, 1, "", "", nil)
	f.promote(t, legacy)
	_, _, _, err = f.repo.NewestBrowserFlashRelease(ctx, "esp32", "4MB")
	assert.ErrorIs(t, err, ErrBrowserFlashNoCompleteRelease)

	parts4, _ := browserFlashIntegrationParts("build-2")
	complete := f.seedRelease(t, 2, "esp32", "4MB", parts4)
	f.promote(t, complete)
	row, parts, found, err := f.repo.NewestBrowserFlashRelease(ctx, "esp32", "4MB")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, int64(2), row.BuildNumber)
	assert.Equal(t, complete.ReleaseID, row.ReleaseID)
	require.Len(t, parts, len(parts4))
	for i := range parts4 {
		assert.Equal(t, parts4[i], parts[i])
	}

	// Incompatible chip when a complete release exists for something else.
	parts8, _ := browserFlashIntegrationParts("build-3")
	other := f.seedRelease(t, 3, "esp32", "8MB", parts8)
	f.promote(t, other)
	_, _, _, err = f.repo.NewestBrowserFlashRelease(ctx, "esp8266", "4MB")
	assert.ErrorIs(t, err, ErrBrowserFlashIncompatibleChip)
	row, _, found, err = f.repo.NewestBrowserFlashRelease(ctx, "esp32", "8MB")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, int64(3), row.BuildNumber)
	row, _, found, err = f.repo.NewestBrowserFlashRelease(ctx, "esp32", "4MB")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, int64(2), row.BuildNumber)

	// A newer promoted complete release for the same chip/size wins.
	parts4b, _ := browserFlashIntegrationParts("build-4")
	newer := f.seedRelease(t, 4, "esp32", "4MB", parts4b)
	f.promote(t, newer)
	row, _, found, err = f.repo.NewestBrowserFlashRelease(ctx, "esp32", "4MB")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, int64(4), row.BuildNumber)

	// Withdrawing it falls back to the previous complete release.
	require.NoError(t, f.repo.WithdrawFirmwareRelease(ctx, newer.ReleaseID, "op", "bad build"))
	row, _, found, err = f.repo.NewestBrowserFlashRelease(ctx, "esp32", "4MB")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, int64(2), row.BuildNumber)

	// An unpromoted complete release is not served.
	parts16, _ := browserFlashIntegrationParts("build-5")
	_ = f.seedRelease(t, 5, "esp32", "16MB", parts16)
	_, _, _, err = f.repo.NewestBrowserFlashRelease(ctx, "esp32", "16MB")
	assert.ErrorIs(t, err, ErrBrowserFlashIncompatibleChip)

	// A promoted release with an incomplete flash set is treated as absent.
	partial := f.seedRelease(t, 6, "esp32", "16MB", parts16[:3])
	f.promote(t, partial)
	_, _, _, err = f.repo.NewestBrowserFlashRelease(ctx, "esp32", "16MB")
	assert.ErrorIs(t, err, ErrBrowserFlashIncompatibleChip)

	// A release with no chip/flash identity is not eligible even with parts.
	nameless := f.seedRelease(t, 7, "", "", parts16)
	f.promote(t, nameless)
	_, _, _, err = f.repo.NewestBrowserFlashRelease(ctx, "esp32", "16MB")
	assert.ErrorIs(t, err, ErrBrowserFlashIncompatibleChip)

	// An unpromoted newest complete release for a matching chip/size stays hidden.
	parts32, _ := browserFlashIntegrationParts("build-8")
	_ = f.seedRelease(t, 8, "esp32", "32MB", parts32)
	_, _, _, err = f.repo.NewestBrowserFlashRelease(ctx, "esp32", "32MB")
	assert.ErrorIs(t, err, ErrBrowserFlashIncompatibleChip)
}

func TestBrowserFlashRelease_NoCompleteWhenOnlyUnpromotedOrWithdrawn_Integration(t *testing.T) {
	ctx := context.Background()
	f := newBrowserFlashIntegrationFixture(t)

	parts, _ := browserFlashIntegrationParts("unpromoted")
	_ = f.seedRelease(t, 1, "esp32", "4MB", parts)
	_, _, _, err := f.repo.NewestBrowserFlashRelease(ctx, "esp32", "4MB")
	assert.ErrorIs(t, err, ErrBrowserFlashNoCompleteRelease)

	withdrawnParts, _ := browserFlashIntegrationParts("withdrawn")
	withdrawn := f.seedRelease(t, 2, "esp32", "4MB", withdrawnParts)
	f.promote(t, withdrawn)
	require.NoError(t, f.repo.WithdrawFirmwareRelease(ctx, withdrawn.ReleaseID, "op", "bad"))
	_, _, _, err = f.repo.NewestBrowserFlashRelease(ctx, "esp32", "4MB")
	assert.ErrorIs(t, err, ErrBrowserFlashNoCompleteRelease)
}

func TestBrowserFlashReleasePart_Integration(t *testing.T) {
	ctx := context.Background()
	f := newBrowserFlashIntegrationFixture(t)

	parts, _ := browserFlashIntegrationParts("eligible")
	eligible := f.seedRelease(t, 1, "esp32", "4MB", parts)
	f.promote(t, eligible)

	for _, want := range parts {
		got, found, err := f.repo.BrowserFlashReleasePart(ctx, eligible.ReleaseID, want.Name)
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, want, got)
	}

	for name, releaseID := range map[string]int64{
		"unknown part": eligible.ReleaseID,
		"unknown release": 999999,
	} {
		partName := "nvs"
		if name == "unknown release" {
			partName = "app"
		}
		_, found, err := f.repo.BrowserFlashReleasePart(ctx, releaseID, partName)
		require.NoError(t, err)
		assert.False(t, found, name)
	}

	// An unpromoted complete release's parts are not served.
	unpromotedParts, _ := browserFlashIntegrationParts("unpromoted")
	unpromoted := f.seedRelease(t, 2, "esp32", "4MB", unpromotedParts)
	_, found, err := f.repo.BrowserFlashReleasePart(ctx, unpromoted.ReleaseID, "app")
	require.NoError(t, err)
	assert.False(t, found)

	// A withdrawn release's parts are not served.
	withdrawnParts, _ := browserFlashIntegrationParts("withdrawn")
	withdrawn := f.seedRelease(t, 3, "esp32", "4MB", withdrawnParts)
	f.promote(t, withdrawn)
	require.NoError(t, f.repo.WithdrawFirmwareRelease(ctx, withdrawn.ReleaseID, "op", "bad"))
	_, found, err = f.repo.BrowserFlashReleasePart(ctx, withdrawn.ReleaseID, "app")
	require.NoError(t, err)
	assert.False(t, found)

	// A legacy release with no flash set serves no part.
	legacy := f.seedRelease(t, 4, "", "", nil)
	f.promote(t, legacy)
	_, found, err = f.repo.BrowserFlashReleasePart(ctx, legacy.ReleaseID, "app")
	require.NoError(t, err)
	assert.False(t, found)
}

func TestBrowserFlashBoard_Integration(t *testing.T) {
	ctx := context.Background()
	f := newBrowserFlashIntegrationFixture(t)
	owner := browserFlashSeedUser(t, f.pool, "browser-flash-owner")
	other := browserFlashSeedUser(t, f.pool, "browser-flash-other")

	_, found, err := f.repo.BrowserFlashBoard(ctx, "leaflab-000000000000")
	require.NoError(t, err)
	assert.False(t, found)

	// Unowned board falls back to device_id for its display name.
	unowned := browserFlashSeedBoard(t, f.pool, "leaflab-000000000001", nil)
	row, found, err := f.repo.BrowserFlashBoard(ctx, "leaflab-000000000001")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, unowned, row.BoardID)
	assert.Nil(t, row.OwnerUserID)
	assert.Equal(t, "leaflab-000000000001", row.DisplayName)
	assert.False(t, row.HasCurrentOwnerAndValidCredential)

	// Named board with an open owner and current credential.
	owned := browserFlashSeedBoard(t, f.pool, "leaflab-000000000002", browserFlashStringPtr("Fern"))
	browserFlashOpenOwner(t, f.pool, owned, owner)
	browserFlashOpenCredential(t, f.pool, owned)
	row, found, err = f.repo.BrowserFlashBoard(ctx, "leaflab-000000000002")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "Fern", row.DisplayName)
	require.NotNil(t, row.OwnerUserID)
	assert.Equal(t, owner, *row.OwnerUserID)
	assert.True(t, row.HasCurrentOwnerAndValidCredential)

	// A closed credential does not count.
	closedCred := browserFlashSeedBoard(t, f.pool, "leaflab-000000000003", browserFlashStringPtr("Closed"))
	browserFlashOpenOwner(t, f.pool, closedCred, other)
	_, err = f.pool.Exec(ctx, `INSERT INTO device_credential (board_id, credential_hash, valid_from, valid_to)
		VALUES ($1, 'hash', NOW() - interval '2 hours', NOW() - interval '1 hour')`, closedCred)
	require.NoError(t, err)
	row, found, err = f.repo.BrowserFlashBoard(ctx, "leaflab-000000000003")
	require.NoError(t, err)
	require.True(t, found)
	assert.False(t, row.HasCurrentOwnerAndValidCredential)

	// A released board has no open owner row.
	released := browserFlashSeedBoard(t, f.pool, "leaflab-000000000004", browserFlashStringPtr("Released"))
	_, err = f.pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, valid_to)
		VALUES ($1, $2, NOW() - interval '2 hours', NOW() - interval '1 hour')`, released, owner)
	require.NoError(t, err)
	row, found, err = f.repo.BrowserFlashBoard(ctx, "leaflab-000000000004")
	require.NoError(t, err)
	require.True(t, found)
	assert.Nil(t, row.OwnerUserID)
	assert.Equal(t, "Released", row.DisplayName)
	assert.False(t, row.HasCurrentOwnerAndValidCredential)
}

func TestBrowserFlashCheckIn_Integration(t *testing.T) {
	ctx := context.Background()
	f := newBrowserFlashIntegrationFixture(t)
	board := browserFlashSeedBoard(t, f.pool, "leaflab-000000000010", nil)

	_, found, err := f.repo.BrowserFlashCheckIn(ctx, "leaflab-000000000010", time.Unix(0, 0))
	require.NoError(t, err)
	assert.False(t, found)

	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	t3 := t1.Add(2 * time.Minute)
	_, err = f.pool.Exec(ctx, `INSERT INTO board_firmware_report (board_id, running_build, login_kind, reported_at)
		VALUES ($1, 5, 'own', $2)`, board, t1)
	require.NoError(t, err)
	// A newer report with no running build is skipped.
	_, err = f.pool.Exec(ctx, `INSERT INTO board_firmware_report (board_id, running_build, login_kind, reported_at)
		VALUES ($1, NULL, 'own', $2)`, board, t2)
	require.NoError(t, err)

	row, found, err := f.repo.BrowserFlashCheckIn(ctx, "leaflab-000000000010", time.Unix(0, 0))
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, int64(5), row.BuildNumber)
	assert.True(t, t1.Equal(row.ReportedAt))

	_, err = f.pool.Exec(ctx, `INSERT INTO board_firmware_report (board_id, running_build, login_kind, reported_at)
		VALUES ($1, 7, 'own', $2)`, board, t3)
	require.NoError(t, err)
	row, found, err = f.repo.BrowserFlashCheckIn(ctx, "leaflab-000000000010", t1)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, int64(7), row.BuildNumber)
	assert.True(t, t3.Equal(row.ReportedAt))

	_, found, err = f.repo.BrowserFlashCheckIn(ctx, "leaflab-000000000010", t3)
	require.NoError(t, err)
	assert.False(t, found)

	_, found, err = f.repo.BrowserFlashCheckIn(ctx, "leaflab-000000000011", time.Unix(0, 0))
	require.NoError(t, err)
	assert.False(t, found)
}

func TestBrowserFlashRPCs_Integration(t *testing.T) {
	ctx := context.Background()
	f := newBrowserFlashIntegrationFixture(t)
	ownerSub := "browser-flash-rpc-owner"
	otherSub := "browser-flash-rpc-other"
	ownerID := browserFlashSeedUser(t, f.pool, ownerSub)
	otherID := browserFlashSeedUser(t, f.pool, otherSub)

	parts, objects := browserFlashIntegrationParts("rpc-build-1")
	for key, data := range objects {
		f.images.objects[key] = data
	}
	release := f.seedRelease(t, 1, "esp32", "4MB", parts)
	f.promote(t, release)

	ownerCtx := browserFlashClaimsCtx(ownerSub)
	resp, err := f.srv.GetBrowserFlashRelease(ownerCtx,
		&pb.GetBrowserFlashReleaseRequest{ChipType: "esp32", FlashSize: "4MB"})
	require.NoError(t, err)
	assert.Equal(t, int64(1), resp.GetBuildNumber())
	assert.Equal(t, release.ReleaseID, resp.GetReleaseId())
	require.Len(t, resp.GetParts(), len(parts))
	for i, part := range parts {
		got := resp.GetParts()[i]
		assert.Equal(t, part.Name, got.GetName())
		assert.Equal(t, part.Offset, got.GetOffset())
		assert.Equal(t, part.Size, got.GetSize())
		assert.Equal(t, part.SHA256, got.GetSha256())
	}

	partResp, err := f.srv.GetBrowserFlashPart(ownerCtx,
		&pb.GetBrowserFlashPartRequest{ReleaseId: resp.GetReleaseId(), PartName: "app"})
	require.NoError(t, err)
	assert.Equal(t, objects[parts[len(parts)-1].ObjectKey], partResp.GetData())

	// Unknown board -> NONE.
	check, err := f.srv.CheckBrowserFlashBoard(ownerCtx,
		&pb.CheckBrowserFlashBoardRequest{DeviceId: "leaflab-000000000020"})
	require.NoError(t, err)
	assert.False(t, check.GetKnown())
	assert.Equal(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_NONE, check.GetOwnership())

	// Unowned board -> UNOWNED with display name, no credential.
	browserFlashSeedBoard(t, f.pool, "leaflab-000000000021", browserFlashStringPtr("Unowned Fern"))
	check, err = f.srv.CheckBrowserFlashBoard(ownerCtx,
		&pb.CheckBrowserFlashBoardRequest{DeviceId: "leaflab-000000000021"})
	require.NoError(t, err)
	assert.True(t, check.GetKnown())
	assert.Equal(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_UNOWNED, check.GetOwnership())
	assert.Empty(t, check.GetDisplayName(), "an unowned board name must not leak")
	assert.False(t, check.GetHasCurrentOwnerAndValidCredential())

	// Own board -> CALLER with its credential state.
	ownBoard := browserFlashSeedBoard(t, f.pool, "leaflab-000000000022", browserFlashStringPtr("Own Fern"))
	browserFlashOpenOwner(t, f.pool, ownBoard, ownerID)
	browserFlashOpenCredential(t, f.pool, ownBoard)
	check, err = f.srv.CheckBrowserFlashBoard(ownerCtx,
		&pb.CheckBrowserFlashBoardRequest{DeviceId: "leaflab-000000000022"})
	require.NoError(t, err)
	assert.Equal(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_CALLER, check.GetOwnership())
	assert.Equal(t, "Own Fern", check.GetDisplayName())
	assert.True(t, check.GetHasCurrentOwnerAndValidCredential())

	// Another owner's board leaks nothing in either RPC.
	otherBoard := browserFlashSeedBoard(t, f.pool, "leaflab-000000000023", browserFlashStringPtr("Other Fern"))
	browserFlashOpenOwner(t, f.pool, otherBoard, otherID)
	browserFlashOpenCredential(t, f.pool, otherBoard)
	_, err = f.pool.Exec(ctx, `INSERT INTO board_firmware_report (board_id, running_build, login_kind, reported_at)
		VALUES ($1, 1, 'own', NOW())`, otherBoard)
	require.NoError(t, err)
	check, err = f.srv.CheckBrowserFlashBoard(ownerCtx,
		&pb.CheckBrowserFlashBoardRequest{DeviceId: "leaflab-000000000023"})
	require.NoError(t, err)
	assert.True(t, check.GetKnown())
	assert.Equal(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_OTHER, check.GetOwnership())
	assert.Empty(t, check.GetDisplayName())
	assert.False(t, check.GetHasCurrentOwnerAndValidCredential())
	checkIn, err := f.srv.GetBrowserFlashCheckIn(ownerCtx, &pb.GetBrowserFlashCheckInRequest{
		DeviceId: "leaflab-000000000023", Since: timestamppb.New(time.Unix(0, 0)),
	})
	require.NoError(t, err)
	assert.False(t, checkIn.GetReported())
	assert.Zero(t, checkIn.GetBuildNumber())

	// Released board -> UNOWNED.
	releasedBoard := browserFlashSeedBoard(t, f.pool, "leaflab-000000000024", browserFlashStringPtr("Released Fern"))
	_, err = f.pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, valid_to)
		VALUES ($1, $2, NOW() - interval '2 hours', NOW() - interval '1 hour')`, releasedBoard, otherID)
	require.NoError(t, err)
	check, err = f.srv.CheckBrowserFlashBoard(ownerCtx,
		&pb.CheckBrowserFlashBoardRequest{DeviceId: "leaflab-000000000024"})
	require.NoError(t, err)
	assert.Equal(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_UNOWNED, check.GetOwnership())
	assert.Empty(t, check.GetDisplayName(), "a released board name must not leak")

	// Own board's check-in after the flash reports the build and time.
	_, err = f.pool.Exec(ctx, `INSERT INTO board_firmware_report (board_id, running_build, login_kind, reported_at)
		VALUES ($1, 1, 'own', NOW())`, ownBoard)
	require.NoError(t, err)
	checkIn, err = f.srv.GetBrowserFlashCheckIn(ownerCtx, &pb.GetBrowserFlashCheckInRequest{
		DeviceId: "leaflab-000000000022", Since: timestamppb.New(time.Now().Add(-time.Hour)),
	})
	require.NoError(t, err)
	assert.True(t, checkIn.GetReported())
	assert.Equal(t, int64(1), checkIn.GetBuildNumber())
	require.NotNil(t, checkIn.GetReportedAt())

	// An unowned board's check-in is read by nobody.
	unownedCheck := browserFlashSeedBoard(t, f.pool, "leaflab-000000000030", nil)
	_, err = f.pool.Exec(ctx, `INSERT INTO board_firmware_report (board_id, running_build, login_kind, reported_at)
		VALUES ($1, 2, 'own', NOW())`, unownedCheck)
	require.NoError(t, err)
	checkIn, err = f.srv.GetBrowserFlashCheckIn(ownerCtx, &pb.GetBrowserFlashCheckInRequest{
		DeviceId: "leaflab-000000000030", Since: timestamppb.New(time.Unix(0, 0)),
	})
	require.NoError(t, err)
	assert.False(t, checkIn.GetReported())

	// A board handed to another owner shows the former owner no check-in.
	handedOver := browserFlashSeedBoard(t, f.pool, "leaflab-000000000031", browserFlashStringPtr("Handed Fern"))
	_, err = f.pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, valid_to)
		VALUES ($1, $2, NOW() - interval '3 hours', NOW() - interval '1 hour')`, handedOver, ownerID)
	require.NoError(t, err)
	browserFlashOpenOwner(t, f.pool, handedOver, otherID)
	_, err = f.pool.Exec(ctx, `INSERT INTO board_firmware_report (board_id, running_build, login_kind, reported_at)
		VALUES ($1, 3, 'own', NOW())`, handedOver)
	require.NoError(t, err)
	checkIn, err = f.srv.GetBrowserFlashCheckIn(ownerCtx, &pb.GetBrowserFlashCheckInRequest{
		DeviceId: "leaflab-000000000031", Since: timestamppb.New(time.Unix(0, 0)),
	})
	require.NoError(t, err)
	assert.False(t, checkIn.GetReported())

	// A report from before the current ownership is not the owner's to see.
	ownedFrom := browserFlashSeedBoard(t, f.pool, "leaflab-000000000032", browserFlashStringPtr("Recent Fern"))
	_, err = f.pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id, valid_from, full_history)
		VALUES ($1, $2, NOW() - interval '1 hour', false)`, ownedFrom, ownerID)
	require.NoError(t, err)
	_, err = f.pool.Exec(ctx, `INSERT INTO board_firmware_report (board_id, running_build, login_kind, reported_at)
		VALUES ($1, 4, 'own', NOW() - interval '2 hours')`, ownedFrom)
	require.NoError(t, err)
	checkIn, err = f.srv.GetBrowserFlashCheckIn(ownerCtx, &pb.GetBrowserFlashCheckInRequest{
		DeviceId: "leaflab-000000000032", Since: timestamppb.New(time.Unix(0, 0)),
	})
	require.NoError(t, err)
	assert.False(t, checkIn.GetReported(), "a report before the ownership began must not be returned")

	// Signed-out calls are refused even with a real store.
	_, err = f.srv.GetBrowserFlashRelease(context.Background(),
		&pb.GetBrowserFlashReleaseRequest{ChipType: "esp32", FlashSize: "4MB"})
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
}
