package sensorchange

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestRecordStatus(t *testing.T) {
	now := time.Now()
	yes, no := true, false
	for name, tc := range map[string]struct {
		rec  Record
		want Status
	}{
		"unanswered":                 {Record{}, StatusWaiting},
		"rejected":                   {Record{Accepted: &no}, StatusRejected},
		"rejected then reported":     {Record{Accepted: &no, ReportedAt: &now, FirstReadingAt: &now}, StatusRejected},
		"accepted, not reported":     {Record{Accepted: &yes}, StatusAcceptedNotReported},
		"reported, no reading since": {Record{Accepted: &yes, ReportedAt: &now}, StatusConfiguredNoReadings},
		"reported before the answer": {Record{ReportedAt: &now}, StatusConfiguredNoReadings},
		"reported and read":          {Record{Accepted: &yes, ReportedAt: &now, FirstReadingAt: &now}, StatusLive},
		"read but never reported":    {Record{Accepted: &yes, FirstReadingAt: &now}, StatusAcceptedNotReported},
	} {
		assert.Equal(t, tc.want, tc.rec.Status(), name)
	}
}
