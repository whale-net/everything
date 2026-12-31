package main

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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

func (s *LeafLabAPIServer) GetBrowserFlashRelease(ctx context.Context, req *pb.GetBrowserFlashReleaseRequest) (*pb.GetBrowserFlashReleaseResponse, error) {
	if _, err := s.callerUserIDForRead(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "browser flash release lookup is not supported yet")
}

func (s *LeafLabAPIServer) GetBrowserFlashPart(ctx context.Context, req *pb.GetBrowserFlashPartRequest) (*pb.GetBrowserFlashPartResponse, error) {
	if _, err := s.callerUserIDForRead(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "browser flash part download is not supported yet")
}

func (s *LeafLabAPIServer) CheckBrowserFlashBoard(ctx context.Context, req *pb.CheckBrowserFlashBoardRequest) (*pb.CheckBrowserFlashBoardResponse, error) {
	if _, err := s.callerUserIDForRead(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "browser flash board check is not supported yet")
}

func (s *LeafLabAPIServer) GetBrowserFlashCheckIn(ctx context.Context, req *pb.GetBrowserFlashCheckInRequest) (*pb.GetBrowserFlashCheckInResponse, error) {
	if _, err := s.callerUserIDForRead(ctx); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unimplemented, "browser flash check-in lookup is not supported yet")
}
