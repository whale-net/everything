package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeEnv struct {
	now      time.Time
	calls    []string
	offer    Offer
	statuses []Status
	i        int
	nudgeErr error
}

func (f *fakeEnv) steps() Steps {
	return Steps{
		BuildAndSign: func(context.Context, int64) ([]byte, error) { f.calls = append(f.calls, "build"); return []byte("img"), nil },
		Upload:       func(context.Context, string, []byte) error { f.calls = append(f.calls, "upload"); return nil },
		QueueOffer:   func(_ context.Context, o Offer) error { f.calls = append(f.calls, "queue"); f.offer = o; return nil },
		Nudge:        func(context.Context) error { f.calls = append(f.calls, "nudge"); return f.nudgeErr },
		Status: func(context.Context) (Status, error) {
			s := f.statuses[min(f.i, len(f.statuses)-1)]
			f.i++
			return s, nil
		},
		Now:   func() time.Time { return f.now },
		Sleep: func(d time.Duration) { f.now = f.now.Add(d) },
	}
}

func opts(buf *bytes.Buffer) Options {
	return Options{DeviceID: "leaflab-aa", Build: 7, PollInterval: time.Second, Timeout: time.Minute, Out: buf}
}

func TestRunAppliedAfterStaleReports(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	f := &fakeEnv{now: t0, statuses: []Status{
		{Reported: true, RunningBuild: 3, Result: "applied", ReportedAt: t0.Add(-time.Hour)},
		{Reported: true, RunningBuild: 7, Result: "applied", ReportedAt: t0.Add(5 * time.Second)},
	}}
	var buf bytes.Buffer
	require.NoError(t, Run(context.Background(), f.steps(), opts(&buf)))
	assert.Equal(t, []string{"build", "upload", "queue", "nudge"}, f.calls)
	assert.Equal(t, "leaflab/firmware/dev/leaflab-aa/7.ota", f.offer.Location)
	assert.Len(t, f.offer.SHA256, 64)
	assert.Contains(t, buf.String(), "running build: 7")
	assert.Contains(t, buf.String(), "update result: applied")
}

func TestRunReportsRejection(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	f := &fakeEnv{now: t0, statuses: []Status{{Reported: true, RunningBuild: 3, Result: "rejected", Reason: "bad signature", ReportedAt: t0.Add(time.Second)}}}
	var buf bytes.Buffer
	err := Run(context.Background(), f.steps(), opts(&buf))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad signature")
}

func TestRunTimesOut(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	f := &fakeEnv{now: t0, statuses: []Status{{Reported: true, RunningBuild: 3, Result: "applied", ReportedAt: t0.Add(-time.Hour)}}}
	var buf bytes.Buffer
	err := Run(context.Background(), f.steps(), opts(&buf))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")
}

func TestRunStopsOnNudgeError(t *testing.T) {
	f := &fakeEnv{now: time.Unix(1, 0), nudgeErr: errors.New("amqp down")}
	var buf bytes.Buffer
	assert.Error(t, Run(context.Background(), f.steps(), opts(&buf)))
}

func TestNudgeRoutingKey(t *testing.T) {
	assert.Equal(t, "leaflab.leaflab-aa.command", NudgeRoutingKey("leaflab-aa"))
}

func TestOutcomeRequiresApplied(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	at := t0.Add(time.Second)
	done, ok := Outcome(Status{Reported: true, RunningBuild: 7, Result: "", ReportedAt: at}, 7, t0)
	assert.False(t, done)
	assert.False(t, ok)
	done, ok = Outcome(Status{Reported: true, RunningBuild: 7, Result: "applied", ReportedAt: at}, 7, t0)
	assert.True(t, done)
	assert.True(t, ok)
	done, ok = Outcome(Status{Reported: true, RunningBuild: 6, Result: "applied", ReportedAt: at}, 7, t0)
	assert.False(t, done)
	assert.False(t, ok)
}
