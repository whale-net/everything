package configcompose

import (
	"time"

	configpb "github.com/whale-net/everything/firmware/proto/config"
)

// HoldState is what Holds needs to know about one stored sensor.
type HoldState struct {
	// LastReadingAt is nil when the sensor has never delivered a reading.
	LastReadingAt *time.Time
	// BoardLastHeardAt is when the board was last heard from; an offline board's
	// sensors are judged as of then, not as of now.
	BoardLastHeardAt time.Time
	// PollInterval is the sensor's reporting interval; zero means the device default.
	PollInterval time.Duration
	// ChangeWaiting is true while an owner change to the sensor awaits the board,
	// including a rename the board has not yet reported.
	ChangeWaiting bool
	Retired       bool
	Rejected      bool
}

// deliveringWindow is the minimum silence after which a sensor no longer counts
// as delivering; it matches the API's "reporting" threshold.
const deliveringWindow = 10 * time.Minute

// Delivering reports whether the sensor was still producing readings when its
// board was last heard.
func Delivering(s HoldState) bool {
	if s.LastReadingAt == nil || s.Retired {
		return false
	}
	return s.BoardLastHeardAt.Sub(*s.LastReadingAt) <= max(deliveringWindow, 3*s.PollInterval)
}

// Holds reports whether a sensor holds its name, hardware position and
// capacity: only while delivering readings or with a change waiting. A retired
// or rejected sensor holds none, and a stored row alone holds nothing.
func Holds(s HoldState) bool {
	if s.Retired || s.Rejected {
		return false
	}
	return s.ChangeWaiting || Delivering(s)
}

func pollDuration(sc *configpb.SensorConfig) time.Duration {
	return time.Duration(sc.GetPollIntervalMs()) * time.Millisecond
}
