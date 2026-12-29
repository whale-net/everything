package main

// exportColumns defines the canonical column order shared identically by both
// CSV and Parquet exports.
var exportColumns = []string{
	"recorded_at",
	"value",
	"unit",
	"sensor_type",
	"sensor_id",
	"sensor_name",
	"board_id",
	"board_name",
	"location_path",
	"placement_inferred",
	"owner_display_name",
	"is_invalid",
}

type exportRowWriter interface {
	WriteRow(row ExportRow) error
	Close() error
}
