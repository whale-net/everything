package sensorchange

// Status derives where the change stands from the board's answer, report and
// readings. A stale_version answer is never recorded, so it changes nothing.
func (r Record) Status() Status {
	switch {
	case r.Accepted != nil && !*r.Accepted:
		return StatusRejected
	case r.ReportedAt != nil && r.FirstReadingAt != nil:
		return StatusLive
	// A board reporting the sensors as requested has applied the change, even
	// if its answer has not arrived.
	case r.ReportedAt != nil:
		return StatusConfiguredNoReadings
	case r.Accepted != nil:
		return StatusAcceptedNotReported
	default:
		return StatusWaiting
	}
}
