package main

import (
	"errors"
	"time"
)

// unknownSensorWait is how long readings for an unrecorded sensor are retried
// for its manifest. It exceeds the longest retry delay, and is counted from
// the first successful lookup, so an outage does not use it up.
const unknownSensorWait = 2 * time.Minute

// errSensorNotReported is retryable: the sensor's manifest may still be coming.
var errSensorNotReported = errors.New("sensor not reported by the board yet")

type unknownSensor struct{ first, last time.Time }

// awaitsManifest reports whether a reading for an unrecorded sensor should be
// retried. A name that stays unrecorded is then dropped without retries.
func (h *MessageHandler) awaitsManifest(deviceID, sensorName string, now time.Time) bool {
	h.unknownMu.Lock()
	defer h.unknownMu.Unlock()
	key := deviceID + "/" + wireName(sensorName)
	u, ok := h.unknown[key]
	if !ok || now.Sub(u.last) > unknownSensorWait {
		u.first = now
	}
	u.last = now
	h.unknown[key] = u
	return now.Sub(u.first) < unknownSensorWait
}

func (h *MessageHandler) forgetUnknown(deviceID, sensorName string) {
	h.unknownMu.Lock()
	defer h.unknownMu.Unlock()
	delete(h.unknown, deviceID+"/"+wireName(sensorName))
}
