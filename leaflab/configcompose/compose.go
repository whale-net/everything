package configcompose

import (
	configpb "github.com/whale-net/everything/firmware/proto/config"
)

// ChangeField names the part of a sensor an owner change applies to.
type ChangeField string

const (
	FieldName         ChangeField = "name"
	FieldWiring       ChangeField = "wiring"
	FieldEnabled      ChangeField = "enabled"
	FieldPollInterval ChangeField = "poll_interval"
	FieldAdd          ChangeField = "add" // a sensor the board has not reported yet
)

// DesiredChange is one open, unrejected owner change.
type DesiredChange struct {
	ChangeID int64
	SensorID *int64 // nil for FieldAdd
	Field    ChangeField
	// Value holds only what Field names: name; mux_path and i2c_address;
	// enabled; poll_interval_ms; or the whole sensor for FieldAdd.
	Value    *configpb.SensorConfig
	Accepted bool
}

// ComposeInput is the desired and accepted state of one board.
type ComposeInput struct {
	Inventory    []InventorySensor
	LastAccepted []*configpb.SensorConfig
	Changes      []DesiredChange
	// Holds is keyed by sensor_id; see Holds.
	Holds map[int64]HoldState
}

// Compose builds the sensor list of every outbound config, API push and
// automatic send alike: it carries every unrejected owner change, excludes
// retired sensors, and never emits two sensors with one name or two claiming
// the same hardware for the same measurement, preferring the one that holds it.
//
// Not yet implemented.
func Compose(in ComposeInput) []*configpb.SensorConfig {
	return nil
}
