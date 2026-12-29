package main

import (
	"context"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// maxConcurrentExports caps simultaneous ExportReadings streams per leaflab-api replica.
const maxConcurrentExports = 2

// ExportRow is one raw reading row emitted by ExportReadings in either CSV or Parquet.
// OwnerDisplayName carries only display_name — never email or oidc_sub.
type ExportRow struct {
	RecordedAt        time.Time
	Value             float64
	Unit              string
	SensorType        string
	SensorID          int64
	SensorName        string
	BoardID           int64
	BoardName         string
	LocationPath      string
	PlacementInferred bool
	OwnerDisplayName  string
	IsInvalid         bool
}

type exportQueryParams struct {
	SensorIDs   []int64
	BoardIDs    []int64
	SensorTypes []string
	Regions     []regionInterval
	From        time.Time
	To          time.Time
}

type exportStore interface {
	RecordExportAudit(ctx context.Context, entry ExportAuditEntry) error
	StreamExportReadings(ctx context.Context, params exportQueryParams, emit func(ExportRow) error) error
}

// ExportReadings streams matching readings in CSV or Parquet format.
func (s *LeafLabAPIServer) ExportReadings(_ *pb.ExportReadingsRequest, _ pb.LeafLabAPI_ExportReadingsServer) error {
	return status.Error(codes.Unimplemented, "ExportReadings not yet implemented")
}
