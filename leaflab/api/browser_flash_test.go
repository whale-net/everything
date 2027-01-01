package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// browserFlashTestStore is a browserFlashStore and browserFlashImageReader
// layered over fakeRepository's user table.
type browserFlashTestStore struct {
	*fakeRepository

	releaseRow   FirmwareReleaseRow
	releaseParts []FirmwareFlashPartRow
	releaseFound bool
	releaseErr   error
	seenChip     string
	seenFlash    string

	part      FirmwareFlashPartRow
	partFound bool
	partErr   error

	board      BrowserFlashBoardRow
	boardFound bool
	boardErr   error

	checkIn      BrowserFlashCheckInRow
	checkInFound bool
	checkInErr   error
	checkInCalls int
	checkInSince time.Time

	objects map[string][]byte
	readErr error
}

func (s *browserFlashTestStore) NewestBrowserFlashRelease(_ context.Context, chipType, flashSize string) (FirmwareReleaseRow, []FirmwareFlashPartRow, bool, error) {
	s.seenChip, s.seenFlash = chipType, flashSize
	return s.releaseRow, s.releaseParts, s.releaseFound, s.releaseErr
}

func (s *browserFlashTestStore) BrowserFlashReleasePart(_ context.Context, _ int64, _ string) (FirmwareFlashPartRow, bool, error) {
	return s.part, s.partFound, s.partErr
}

func (s *browserFlashTestStore) BrowserFlashBoard(_ context.Context, _ string) (BrowserFlashBoardRow, bool, error) {
	return s.board, s.boardFound, s.boardErr
}

func (s *browserFlashTestStore) BrowserFlashCheckIn(_ context.Context, _ string, since time.Time) (BrowserFlashCheckInRow, bool, error) {
	s.checkInCalls++
	s.checkInSince = since
	return s.checkIn, s.checkInFound, s.checkInErr
}

func (s *browserFlashTestStore) ReadReleaseObject(_ context.Context, key string) ([]byte, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	data, ok := s.objects[key]
	if !ok {
		return nil, errors.New("missing object " + key)
	}
	return data, nil
}

func browserFlashTestPart(name string, offset int64) (FirmwareFlashPartRow, []byte) {
	data := []byte("browser-flash-" + name)
	sum := sha256.Sum256(data)
	return FirmwareFlashPartRow{
		Name:      name,
		Offset:    offset,
		Size:      int64(len(data)),
		SHA256:    hex.EncodeToString(sum[:]),
		ObjectKey: "leaflab/flash/" + name + ".bin",
	}, data
}

func browserFlashTestReleaseParts() ([]FirmwareFlashPartRow, map[string][]byte) {
	names := []string{"bootloader", "partitions", "otadata", "app"}
	parts := make([]FirmwareFlashPartRow, 0, len(names))
	objects := map[string][]byte{}
	for i, name := range names {
		part, data := browserFlashTestPart(name, int64(i+1)*0x1000)
		parts = append(parts, part)
		objects[part.ObjectKey] = data
	}
	return parts, objects
}

func newBrowserFlashTestServer(t *testing.T) (*browserFlashTestStore, *LeafLabAPIServer) {
	t.Helper()
	store := &browserFlashTestStore{
		fakeRepository: newFakeRepository(),
		objects:        map[string][]byte{},
	}
	store.users["owner-sub"] = 1
	store.users["other-sub"] = 2
	srv := NewLeafLabAPIServer(store, &fakePublisher{}, slog.Default()).WithBrowserFlashImages(store)
	return store, srv
}

func TestBrowserFlashRPCs_AreSignedInUserReadsOnly(t *testing.T) {
	for _, name := range []string{
		"GetBrowserFlashRelease", "GetBrowserFlashPart", "CheckBrowserFlashBoard", "GetBrowserFlashCheckIn",
	} {
		full := "/leaflab.api.v1.LeafLabAPI/" + name
		assert.True(t, authenticatedMethods[full], name)
		assert.Equal(t, accessRead, methodAccess[full], name)
		assert.False(t, apiTokenMethods[full], name+" must refuse API tokens")
	}

	_, srv := newBrowserFlashTestServer(t)
	calls := map[string]func(context.Context) error{
		"GetBrowserFlashRelease": func(ctx context.Context) error {
			_, err := srv.GetBrowserFlashRelease(ctx, &pb.GetBrowserFlashReleaseRequest{ChipType: "esp32", FlashSize: "4MB"})
			return err
		},
		"GetBrowserFlashPart": func(ctx context.Context) error {
			_, err := srv.GetBrowserFlashPart(ctx, &pb.GetBrowserFlashPartRequest{ReleaseId: 1, PartName: "app"})
			return err
		},
		"CheckBrowserFlashBoard": func(ctx context.Context) error {
			_, err := srv.CheckBrowserFlashBoard(ctx, &pb.CheckBrowserFlashBoardRequest{DeviceId: "leaflab-001122334455"})
			return err
		},
		"GetBrowserFlashCheckIn": func(ctx context.Context) error {
			_, err := srv.GetBrowserFlashCheckIn(ctx, &pb.GetBrowserFlashCheckInRequest{DeviceId: "leaflab-001122334455"})
			return err
		},
	}
	for name, call := range calls {
		assert.Equal(t, codes.Unauthenticated, status.Code(call(context.Background())), name)
	}
}

func TestGetBrowserFlashRelease_ServesNewestCompleteRelease(t *testing.T) {
	store, srv := newBrowserFlashTestServer(t)
	parts, _ := browserFlashTestReleaseParts()
	store.releaseRow = FirmwareReleaseRow{
		ReleaseID: 7,
		FirmwareReleaseInput: FirmwareReleaseInput{
			BuildNumber: 42, Chip: "esp32", FlashSize: "4MB",
		},
	}
	store.releaseParts = parts
	store.releaseFound = true

	resp, err := srv.GetBrowserFlashRelease(claimsCtx("owner-sub"),
		&pb.GetBrowserFlashReleaseRequest{ChipType: " esp32 ", FlashSize: "4MB "})
	require.NoError(t, err)
	assert.Equal(t, int64(42), resp.GetBuildNumber())
	assert.Equal(t, int64(7), resp.GetReleaseId())
	assert.Equal(t, pb.BrowserFlashReleaseRefusal_BROWSER_FLASH_RELEASE_REFUSAL_UNSPECIFIED, resp.GetRefusalReason())
	require.Len(t, resp.GetParts(), len(parts))
	for i, part := range parts {
		got := resp.GetParts()[i]
		assert.Equal(t, part.Name, got.GetName())
		assert.Equal(t, part.Offset, got.GetOffset())
		assert.Equal(t, part.Size, got.GetSize())
		assert.Equal(t, part.SHA256, got.GetSha256())
	}
	assert.Equal(t, "esp32", store.seenChip)
	assert.Equal(t, "4MB", store.seenFlash)
}

func TestGetBrowserFlashRelease_RefusalsAndValidation(t *testing.T) {
	store, srv := newBrowserFlashTestServer(t)
	ctx := claimsCtx("owner-sub")

	for name, req := range map[string]*pb.GetBrowserFlashReleaseRequest{
		"no chip":  {ChipType: "", FlashSize: "4MB"},
		"no flash": {ChipType: "esp32", FlashSize: "  "},
	} {
		_, err := srv.GetBrowserFlashRelease(ctx, req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), name)
	}

	cases := []struct {
		name    string
		err     error
		found   bool
		refusal pb.BrowserFlashReleaseRefusal
	}{
		{
			name:    "no complete release",
			err:     ErrBrowserFlashNoCompleteRelease,
			refusal: pb.BrowserFlashReleaseRefusal_BROWSER_FLASH_RELEASE_REFUSAL_NO_COMPLETE_RELEASE,
		},
		{
			name:    "incompatible chip",
			err:     ErrBrowserFlashIncompatibleChip,
			refusal: pb.BrowserFlashReleaseRefusal_BROWSER_FLASH_RELEASE_REFUSAL_INCOMPATIBLE_CHIP,
		},
		{
			name:    "not found",
			found:   false,
			refusal: pb.BrowserFlashReleaseRefusal_BROWSER_FLASH_RELEASE_REFUSAL_NO_COMPLETE_RELEASE,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store.releaseErr, store.releaseFound = tc.err, tc.found
			resp, err := srv.GetBrowserFlashRelease(ctx,
				&pb.GetBrowserFlashReleaseRequest{ChipType: "esp32", FlashSize: "4MB"})
			require.NoError(t, err)
			assert.Equal(t, tc.refusal, resp.GetRefusalReason())
			assert.Zero(t, resp.GetBuildNumber())
			assert.Zero(t, resp.GetReleaseId())
			assert.Empty(t, resp.GetParts())
		})
	}

	store.releaseErr, store.releaseFound = errors.New("boom"), false
	_, err := srv.GetBrowserFlashRelease(ctx, &pb.GetBrowserFlashReleaseRequest{ChipType: "esp32", FlashSize: "4MB"})
	assert.Equal(t, codes.Internal, status.Code(err))

	plain := NewLeafLabAPIServer(newFakeRepository(), &fakePublisher{}, slog.Default())
	_, err = plain.GetBrowserFlashRelease(ctx, &pb.GetBrowserFlashReleaseRequest{ChipType: "esp32", FlashSize: "4MB"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestGetBrowserFlashPart_ServesVerifiedBytes(t *testing.T) {
	store, srv := newBrowserFlashTestServer(t)
	part, data := browserFlashTestPart("app", 0x10000)
	store.part, store.partFound = part, true
	store.objects[part.ObjectKey] = data

	resp, err := srv.GetBrowserFlashPart(claimsCtx("owner-sub"),
		&pb.GetBrowserFlashPartRequest{ReleaseId: 7, PartName: " app "})
	require.NoError(t, err)
	assert.Equal(t, data, resp.GetData())
}

func TestGetBrowserFlashPart_RefusalsAndStoredMismatch(t *testing.T) {
	store, srv := newBrowserFlashTestServer(t)
	ctx := claimsCtx("owner-sub")
	part, data := browserFlashTestPart("app", 0x10000)
	store.part, store.partFound = part, true
	store.objects[part.ObjectKey] = data

	for name, req := range map[string]*pb.GetBrowserFlashPartRequest{
		"no release": {ReleaseId: 0, PartName: "app"},
		"no part":    {ReleaseId: 7, PartName: "  "},
	} {
		_, err := srv.GetBrowserFlashPart(ctx, req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), name)
	}

	store.partFound = false
	_, err := srv.GetBrowserFlashPart(ctx, &pb.GetBrowserFlashPartRequest{ReleaseId: 7, PartName: "app"})
	assert.Equal(t, codes.NotFound, status.Code(err))

	store.partFound = true
	store.partErr = errors.New("boom")
	_, err = srv.GetBrowserFlashPart(ctx, &pb.GetBrowserFlashPartRequest{ReleaseId: 7, PartName: "app"})
	assert.Equal(t, codes.Internal, status.Code(err))
	store.partErr = nil

	plain := NewLeafLabAPIServer(store, &fakePublisher{}, slog.Default())
	_, err = plain.GetBrowserFlashPart(ctx, &pb.GetBrowserFlashPartRequest{ReleaseId: 7, PartName: "app"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))

	wrongDigest := part
	wrongDigest.SHA256 = strings.Repeat("0", 64)
	store.part = wrongDigest
	_, err = srv.GetBrowserFlashPart(ctx, &pb.GetBrowserFlashPartRequest{ReleaseId: 7, PartName: "app"})
	assert.Equal(t, codes.Internal, status.Code(err))

	wrongSize := part
	wrongSize.Size = part.Size + 1
	store.part = wrongSize
	_, err = srv.GetBrowserFlashPart(ctx, &pb.GetBrowserFlashPartRequest{ReleaseId: 7, PartName: "app"})
	assert.Equal(t, codes.Internal, status.Code(err))

	store.part = part
	store.readErr = errors.New("s3 down")
	_, err = srv.GetBrowserFlashPart(ctx, &pb.GetBrowserFlashPartRequest{ReleaseId: 7, PartName: "app"})
	assert.Equal(t, codes.Unavailable, status.Code(err))
}

func TestCheckBrowserFlashBoard_OwnershipAndNoOtherOwnerLeak(t *testing.T) {
	store, srv := newBrowserFlashTestServer(t)
	ctx := claimsCtx("owner-sub")
	callerID, otherID := int64(1), int64(2)

	store.boardFound = false
	resp, err := srv.CheckBrowserFlashBoard(ctx, &pb.CheckBrowserFlashBoardRequest{DeviceId: "leaflab-001122334455"})
	require.NoError(t, err)
	assert.False(t, resp.GetKnown())
	assert.Equal(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_NONE, resp.GetOwnership())
	assert.Empty(t, resp.GetDisplayName())
	assert.False(t, resp.GetHasCurrentOwnerAndValidCredential())

	store.board = BrowserFlashBoardRow{BoardID: 10, DisplayName: "Fern"}
	store.boardFound = true
	resp, err = srv.CheckBrowserFlashBoard(ctx, &pb.CheckBrowserFlashBoardRequest{DeviceId: "leaflab-001122334455"})
	require.NoError(t, err)
	assert.True(t, resp.GetKnown())
	assert.Equal(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_UNOWNED, resp.GetOwnership())
	assert.Empty(t, resp.GetDisplayName(), "an unowned board's name must not leak")
	assert.False(t, resp.GetHasCurrentOwnerAndValidCredential())

	store.owners[10] = callerID
	store.board = BrowserFlashBoardRow{
		BoardID: 10, DisplayName: "Fern",
		OwnerUserID: &callerID, HasCurrentOwnerAndValidCredential: true,
	}
	resp, err = srv.CheckBrowserFlashBoard(ctx, &pb.CheckBrowserFlashBoardRequest{DeviceId: "leaflab-001122334455"})
	require.NoError(t, err)
	assert.Equal(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_CALLER, resp.GetOwnership())
	assert.Equal(t, "Fern", resp.GetDisplayName())
	assert.True(t, resp.GetHasCurrentOwnerAndValidCredential())

	store.owners[11] = otherID
	store.board = BrowserFlashBoardRow{
		BoardID: 11, DisplayName: "Secret Fern",
		OwnerUserID: &otherID, HasCurrentOwnerAndValidCredential: true,
	}
	resp, err = srv.CheckBrowserFlashBoard(ctx, &pb.CheckBrowserFlashBoardRequest{DeviceId: "leaflab-001122334455"})
	require.NoError(t, err)
	assert.True(t, resp.GetKnown())
	assert.Equal(t, pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_OTHER, resp.GetOwnership())
	assert.Empty(t, resp.GetDisplayName(), "another owner's board name must not leak")
	assert.False(t, resp.GetHasCurrentOwnerAndValidCredential(), "another owner's credential state must not leak")

	_, err = srv.CheckBrowserFlashBoard(ctx, &pb.CheckBrowserFlashBoardRequest{DeviceId: "  "})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	store.boardErr = errors.New("boom")
	_, err = srv.CheckBrowserFlashBoard(ctx, &pb.CheckBrowserFlashBoardRequest{DeviceId: "leaflab-001122334455"})
	assert.Equal(t, codes.Internal, status.Code(err))
}

func TestGetBrowserFlashCheckIn_OnlyCurrentOwnerFromOwnershipStart(t *testing.T) {
	const callerID, otherID, boardID = int64(1), int64(2), int64(10)
	ownedSince := time.Unix(1_700_000_000, 0).UTC()
	reportedAt := ownedSince.Add(time.Hour)

	// newCase returns a server whose device resolves to the given board owner
	// and history window; the check-in fake always has a report.
	newCase := func(t *testing.T, owner *int64, historyFrom time.Time) (*browserFlashTestStore, *LeafLabAPIServer) {
		t.Helper()
		store, srv := newBrowserFlashTestServer(t)
		store.board = BrowserFlashBoardRow{BoardID: boardID, OwnerUserID: owner, HasCurrentOwnerAndValidCredential: true}
		store.boardFound = true
		if owner != nil {
			store.owners[boardID] = *owner
		}
		if !historyFrom.IsZero() {
			store.historyFrom[boardID] = historyFrom
		}
		store.checkIn = BrowserFlashCheckInRow{BuildNumber: 42, ReportedAt: reportedAt}
		store.checkInFound = true
		return store, srv
	}
	checkIn := func(t *testing.T, srv *LeafLabAPIServer, since time.Time) *pb.GetBrowserFlashCheckInResponse {
		t.Helper()
		req := &pb.GetBrowserFlashCheckInRequest{DeviceId: "leaflab-001122334455"}
		if !since.IsZero() {
			req.Since = timestamppb.New(since)
		}
		resp, err := srv.GetBrowserFlashCheckIn(claimsCtx("owner-sub"), req)
		require.NoError(t, err)
		return resp
	}
	callerOwner, otherOwner := callerID, otherID

	t.Run("unknown device", func(t *testing.T) {
		store, srv := newBrowserFlashTestServer(t)
		store.boardFound = false
		store.checkInFound = true
		assert.False(t, checkIn(t, srv, time.Unix(0, 0)).GetReported())
		assert.Zero(t, store.checkInCalls)
	})

	t.Run("unowned board reports nothing and is not read", func(t *testing.T) {
		store, srv := newCase(t, nil, time.Time{})
		assert.False(t, checkIn(t, srv, time.Unix(0, 0)).GetReported())
		assert.Zero(t, store.checkInCalls, "an unowned board's reports must not be read")
	})

	t.Run("another owner's board, including one handed over from the caller", func(t *testing.T) {
		store, srv := newCase(t, &otherOwner, ownedSince)
		assert.False(t, checkIn(t, srv, time.Unix(0, 0)).GetReported())
		assert.Zero(t, store.checkInCalls, "another owner's board reports must not be read")
	})

	t.Run("full-history owner reads from the requested time", func(t *testing.T) {
		store, srv := newCase(t, &callerOwner, time.Time{})
		since := time.Unix(1_699_999_000, 0).UTC()
		resp := checkIn(t, srv, since)
		assert.True(t, resp.GetReported())
		assert.Equal(t, int64(42), resp.GetBuildNumber())
		assert.True(t, reportedAt.Equal(resp.GetReportedAt().AsTime()))
		assert.Equal(t, 1, store.checkInCalls)
		assert.True(t, since.Equal(store.checkInSince))
	})

	t.Run("owner's query is clamped to the start of the ownership", func(t *testing.T) {
		store, srv := newCase(t, &callerOwner, ownedSince)
		resp := checkIn(t, srv, ownedSince.Add(-time.Hour))
		assert.True(t, resp.GetReported())
		assert.Equal(t, 1, store.checkInCalls)
		assert.True(t, ownedSince.Equal(store.checkInSince), "since must not reach before the ownership")
	})

	t.Run("a later since is passed through unchanged", func(t *testing.T) {
		store, srv := newCase(t, &callerOwner, ownedSince)
		since := ownedSince.Add(time.Minute)
		checkIn(t, srv, since)
		assert.True(t, since.Equal(store.checkInSince))
	})

	t.Run("no report after since", func(t *testing.T) {
		store, srv := newCase(t, &callerOwner, time.Time{})
		store.checkInFound = false
		assert.False(t, checkIn(t, srv, time.Unix(0, 0)).GetReported())
	})

	t.Run("repository error is internal", func(t *testing.T) {
		store, srv := newCase(t, &callerOwner, time.Time{})
		store.checkInErr = errors.New("boom")
		_, err := srv.GetBrowserFlashCheckIn(claimsCtx("owner-sub"),
			&pb.GetBrowserFlashCheckInRequest{DeviceId: "leaflab-001122334455"})
		assert.Equal(t, codes.Internal, status.Code(err))
	})

	t.Run("blank device id is invalid", func(t *testing.T) {
		_, srv := newCase(t, &callerOwner, time.Time{})
		_, err := srv.GetBrowserFlashCheckIn(claimsCtx("owner-sub"), &pb.GetBrowserFlashCheckInRequest{DeviceId: ""})
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})
}
