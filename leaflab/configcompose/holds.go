package configcompose

import "time"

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

// Holds reports whether a sensor holds its name, hardware position and
// capacity: only while delivering readings or with a change waiting. A retired
// or rejected sensor holds none, and a stored row alone holds nothing.
//
// Not yet implemented.
func Holds(s HoldState) bool {
	return false
}
