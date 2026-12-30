package sensorchange

import "fmt"

// EventsExchange is the topic exchange leaflab-processor publishes BoardEvents
// to. Events are hints to re-read through the API and may repeat.
const EventsExchange = "leaflab-events"

// BoardEventKind says what changed on a board.
type BoardEventKind string

const (
	// EventChangeStatus: a submitted change's status may have moved.
	EventChangeStatus BoardEventKind = "change_status"
	// EventSensorReport: the board reports a new or changed set of sensors.
	EventSensorReport BoardEventKind = "sensor_report"
	// EventFirstReading: a sensor's first reading since it was last reported.
	EventFirstReading BoardEventKind = "first_reading"
)

// BoardEvent is the JSON body of an event.
type BoardEvent struct {
	BoardID int64          `json:"board_id"`
	Kind    BoardEventKind `json:"kind"`
}

// BoardEventTopic is the routing key of one board's events.
func BoardEventTopic(boardID int64) string {
	return fmt.Sprintf("board.%d", boardID)
}
