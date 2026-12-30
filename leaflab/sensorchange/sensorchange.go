// Package sensorchange holds the types of submitted sensor adds and rewires,
// shared by leaflab-api, leaflab-processor and the UI.
package sensorchange

import (
	"time"

	"github.com/google/uuid"
	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
)

// Status is where a submitted change stands. It is derived, never stored.
type Status string

const (
	// StatusWaiting: the board has not answered.
	StatusWaiting Status = "waiting"
	// StatusRejected: the board refused it, with a reason.
	StatusRejected Status = "rejected"
	// StatusAcceptedNotReported: accepted, but the board does not report the
	// sensor as requested.
	StatusAcceptedNotReported Status = "accepted_not_reported"
	// StatusConfiguredNoReadings: reported as requested, no reading since.
	StatusConfiguredNoReadings Status = "configured_no_readings"
	// StatusLive: reported as requested and read since the change.
	StatusLive Status = "live"
)

// Kind is what was submitted; the values match sensor_change.kind.
type Kind string

const (
	KindAdd    Kind = "add"
	KindRewire Kind = "rewire"
)

// Sensor is one sensor of a change, as stored in sensor_change.sensors.
type Sensor struct {
	// SensorID is nil until the board has reported the sensor.
	SensorID   *int64                `json:"sensor_id,omitempty"`
	SensorType firmwarepb.SensorType `json:"-"`
	// TypeName is the sensor_type.name of SensorType.
	TypeName string `json:"sensor_type"`
	Name     string `json:"name"`
}

// Submission is what a caller asked for.
type Submission struct {
	BoardID    int64
	Kind       Kind
	ChipType   configpb.ChipType
	I2CAddress uint32
	// MuxPath is empty for the root bus.
	MuxPath           []*configpb.MuxHop
	Sensors           []Sensor
	SubmittedByUserID int64
	// CredentialID is nil for a change made in the UI.
	CredentialID *uuid.UUID
}

// Record is one sensor_change row.
type Record struct {
	ChangeID int64
	Submission
	SubmittedAt      time.Time
	FirstSentVersion *int64
	LastSentVersion  *int64
	// AnsweredAt and Accepted are nil while waiting.
	AnsweredAt     *time.Time
	Accepted       *bool
	AnswerReason   string
	ReportedAt     *time.Time
	FirstReadingAt *time.Time
	// Superseded is true when a later change replaced this one.
	Superseded bool
	// BoardLastHeardAt is when the board was last heard from or read; nil if never.
	BoardLastHeardAt *time.Time
}

// WiringPeriod is one sensor_hw_history row.
type WiringPeriod struct {
	// I2CAddress is nil when it was not recorded.
	I2CAddress *uint32
	MuxPath    []*configpb.MuxHop
	ValidFrom  time.Time
	// ValidTo is nil for the current wiring.
	ValidTo *time.Time
}
