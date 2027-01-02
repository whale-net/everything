package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// Browser flash reads what the UI needs to install a release over USB serial.

// BrowserFlashBoardRow is what CheckBrowserFlashBoard knows about a device.
type BrowserFlashBoardRow struct {
	BoardID                           int64
	DisplayName                       string
	OwnerUserID                       *int64
	HasCurrentOwnerAndValidCredential bool
}

// BrowserFlashCheckInRow is a board's newest firmware report after a time.
type BrowserFlashCheckInRow struct {
	BuildNumber int64
	ReportedAt  time.Time
}

// browserFlashStore is the storage behind the browser flash RPCs.
type browserFlashStore interface {
	// NewestBrowserFlashRelease returns the newest release in the promoted
	// view, not withdrawn, with a complete flash set matching chip and size.
	NewestBrowserFlashRelease(ctx context.Context, chipType, flashSize string) (FirmwareReleaseRow, []FirmwareFlashPartRow, bool, error)
	// BrowserFlashReleasePart returns one part of an eligible release.
	BrowserFlashReleasePart(ctx context.Context, releaseID int64, partName string) (FirmwareFlashPartRow, bool, error)
	// BrowserFlashBoard returns the board for device_id; found=false when
	// LeafLab has never seen it.
	BrowserFlashBoard(ctx context.Context, deviceID string) (BrowserFlashBoardRow, bool, error)
	// BrowserFlashCheckIn returns the board's newest report after since.
	BrowserFlashCheckIn(ctx context.Context, deviceID string, since time.Time) (BrowserFlashCheckInRow, bool, error)
}

// browserFlashImageReader reads the bytes of a stored release part.
type browserFlashImageReader interface {
	ReadReleaseObject(ctx context.Context, key string) ([]byte, error)
}

func (s *LeafLabAPIServer) GetBrowserFlashRelease(ctx context.Context, req *pb.GetBrowserFlashReleaseRequest) (*pb.GetBrowserFlashReleaseResponse, error) {
	if _, err := s.callerUserIDForRead(ctx); err != nil {
		return nil, err
	}
	if s.browserFlash == nil {
		return nil, status.Error(codes.FailedPrecondition, "browser flash is not configured")
	}
	chipType := strings.TrimSpace(req.GetChipType())
	flashSize := strings.TrimSpace(req.GetFlashSize())
	if chipType == "" || flashSize == "" {
		return nil, status.Error(codes.InvalidArgument, "chip_type and flash_size are required")
	}
	row, parts, found, err := s.browserFlash.NewestBrowserFlashRelease(ctx, chipType, flashSize)
	switch {
	case errors.Is(err, ErrBrowserFlashNoCompleteRelease):
		return &pb.GetBrowserFlashReleaseResponse{
			RefusalReason: pb.BrowserFlashReleaseRefusal_BROWSER_FLASH_RELEASE_REFUSAL_NO_COMPLETE_RELEASE,
		}, nil
	case errors.Is(err, ErrBrowserFlashIncompatibleChip):
		return &pb.GetBrowserFlashReleaseResponse{
			RefusalReason: pb.BrowserFlashReleaseRefusal_BROWSER_FLASH_RELEASE_REFUSAL_INCOMPATIBLE_CHIP,
		}, nil
	case err != nil:
		s.logger.Error("browser flash release lookup failed", "chip_type", chipType, "flash_size", flashSize, "error", err)
		return nil, status.Error(codes.Internal, "browser flash release lookup failed")
	}
	if !found {
		return &pb.GetBrowserFlashReleaseResponse{
			RefusalReason: pb.BrowserFlashReleaseRefusal_BROWSER_FLASH_RELEASE_REFUSAL_NO_COMPLETE_RELEASE,
		}, nil
	}
	resp := &pb.GetBrowserFlashReleaseResponse{
		BuildNumber: row.BuildNumber,
		ReleaseId:   row.ReleaseID,
		Parts:       make([]*pb.BrowserFlashPart, 0, len(parts)),
	}
	for _, part := range parts {
		resp.Parts = append(resp.Parts, &pb.BrowserFlashPart{
			Name:   part.Name,
			Offset: part.Offset,
			Size:   part.Size,
			Sha256: part.SHA256,
		})
	}
	return resp, nil
}

func (s *LeafLabAPIServer) GetBrowserFlashPart(ctx context.Context, req *pb.GetBrowserFlashPartRequest) (*pb.GetBrowserFlashPartResponse, error) {
	if _, err := s.callerUserIDForRead(ctx); err != nil {
		return nil, err
	}
	if s.browserFlash == nil {
		return nil, status.Error(codes.FailedPrecondition, "browser flash is not configured")
	}
	partName := strings.TrimSpace(req.GetPartName())
	if req.GetReleaseId() <= 0 || partName == "" {
		return nil, status.Error(codes.InvalidArgument, "release_id and part_name are required")
	}
	part, found, err := s.browserFlash.BrowserFlashReleasePart(ctx, req.GetReleaseId(), partName)
	if err != nil {
		s.logger.Error("browser flash part lookup failed", "release_id", req.GetReleaseId(), "part", partName, "error", err)
		return nil, status.Error(codes.Internal, "browser flash part lookup failed")
	}
	if !found {
		return nil, status.Error(codes.NotFound, "browser flash part not found")
	}
	if s.browserFlashImages == nil {
		return nil, status.Error(codes.FailedPrecondition, "firmware storage is not configured (FIRMWARE_S3_BUCKET); see leaflab/api/ENV.md")
	}
	data, err := s.browserFlashImages.ReadReleaseObject(ctx, part.ObjectKey)
	if err != nil {
		s.logger.Error("read browser flash part failed", "release_id", req.GetReleaseId(), "part", partName, "error", err)
		return nil, status.Error(codes.Unavailable, "reading the flash part failed")
	}
	if int64(len(data)) != part.Size {
		s.logger.Error("stored browser flash part size mismatch", "release_id", req.GetReleaseId(), "part", partName,
			"got", len(data), "want", part.Size)
		return nil, status.Error(codes.Internal, "stored flash part does not match its recorded size")
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != part.SHA256 {
		s.logger.Error("stored browser flash part digest mismatch", "release_id", req.GetReleaseId(), "part", partName)
		return nil, status.Error(codes.Internal, "stored flash part does not match its recorded digest")
	}
	return &pb.GetBrowserFlashPartResponse{Data: data}, nil
}

func (s *LeafLabAPIServer) CheckBrowserFlashBoard(ctx context.Context, req *pb.CheckBrowserFlashBoardRequest) (*pb.CheckBrowserFlashBoardResponse, error) {
	callerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	if s.browserFlash == nil {
		return nil, status.Error(codes.FailedPrecondition, "browser flash is not configured")
	}
	deviceID := strings.TrimSpace(req.GetDeviceId())
	if deviceID == "" {
		return nil, status.Error(codes.InvalidArgument, "device_id is required")
	}
	row, found, err := s.browserFlash.BrowserFlashBoard(ctx, deviceID)
	if err != nil {
		s.logger.Error("browser flash board lookup failed", "device_id", deviceID, "error", err)
		return nil, status.Error(codes.Internal, "browser flash board lookup failed")
	}
	if !found {
		return &pb.CheckBrowserFlashBoardResponse{
			Known:     false,
			Ownership: pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_NONE,
		}, nil
	}
	ans, err := s.repo.Access(ctx, callerID, Thing{Kind: ThingBoard, ID: row.BoardID})
	if err != nil {
		s.logger.Error("browser flash board access check failed", "board_id", row.BoardID, "error", err)
		return nil, status.Error(codes.Internal, "browser flash board access check failed")
	}
	// Support access must not confer ownership or visibility here.
	if ans.Grant != nil && ans.Grant.Kind == GrantSupport {
		ans = AccessAnswer{}
	}
	// A household member helps run the board; flashing it from the web UI
	// stays with its owner and is refused before anything reaches the device.
	if ans.Grant != nil && ans.Grant.Kind == GrantHouseholdBoard {
		return nil, ownerOnlyRefusal("flash the board from the web UI")
	}
	resp := &pb.CheckBrowserFlashBoardResponse{Known: true}
	switch {
	case ans.MaySee && ans.Grant != nil && ans.Grant.Kind == GrantOwner:
		resp.Ownership = pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_CALLER
		resp.DisplayName = row.DisplayName
		resp.HasCurrentOwnerAndValidCredential = row.HasCurrentOwnerAndValidCredential
	case row.OwnerUserID == nil:
		resp.Ownership = pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_UNOWNED
	default:
		resp.Ownership = pb.BrowserFlashBoardOwnership_BROWSER_FLASH_BOARD_OWNERSHIP_OTHER
	}
	return resp, nil
}

// GetBrowserFlashCheckIn reports the board's newest check-in only while the
// caller currently owns it. Reports from before the caller's ownership began
// are never read.
func (s *LeafLabAPIServer) GetBrowserFlashCheckIn(ctx context.Context, req *pb.GetBrowserFlashCheckInRequest) (*pb.GetBrowserFlashCheckInResponse, error) {
	if _, err := s.callerUserIDForRead(ctx); err != nil {
		return nil, err
	}
	if s.browserFlash == nil {
		return nil, status.Error(codes.FailedPrecondition, "browser flash is not configured")
	}
	deviceID := strings.TrimSpace(req.GetDeviceId())
	if deviceID == "" {
		return nil, status.Error(codes.InvalidArgument, "device_id is required")
	}
	board, found, err := s.browserFlash.BrowserFlashBoard(ctx, deviceID)
	if err != nil {
		s.logger.Error("browser flash board lookup failed", "device_id", deviceID, "error", err)
		return nil, status.Error(codes.Internal, "browser flash board lookup failed")
	}
	if !found {
		return &pb.GetBrowserFlashCheckInResponse{}, nil
	}
	v, err := s.visibleBoard(ctx, board.BoardID)
	if status.Code(err) == codes.NotFound {
		return &pb.GetBrowserFlashCheckInResponse{}, nil
	}
	if err != nil {
		return nil, err
	}
	if v.Shared || v.Support {
		return &pb.GetBrowserFlashCheckInResponse{}, nil
	}
	row, reported, err := s.browserFlash.BrowserFlashCheckIn(ctx, deviceID, v.Clamp(req.GetSince().AsTime()))
	if err != nil {
		s.logger.Error("browser flash check-in lookup failed", "device_id", deviceID, "error", err)
		return nil, status.Error(codes.Internal, "browser flash check-in lookup failed")
	}
	if !reported {
		return &pb.GetBrowserFlashCheckInResponse{}, nil
	}
	return &pb.GetBrowserFlashCheckInResponse{
		Reported:    true,
		BuildNumber: row.BuildNumber,
		ReportedAt:  timestamppb.New(row.ReportedAt),
	}, nil
}
