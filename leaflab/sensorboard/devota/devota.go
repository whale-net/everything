// Package main is the one-command dev OTA tool for a dev-mode sensorboard:
// build, dev-sign, upload, queue the offer, nudge, then wait for the result.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"time"
)

// Offer is what the API stores for the board's next credential exchange.
type Offer struct {
	Build    int64
	SHA256   string
	Size     int64
	Location string
}

// Status is the board's latest firmware report.
type Status struct {
	Reported     bool
	RunningBuild int64
	DevOTA       bool
	Result       string // applied | rejected | download_failed | rolled_back | ""
	Reason       string
	ReportedAt   time.Time
}

// Steps are the side-effecting operations Run orchestrates.
type Steps struct {
	BuildAndSign func(ctx context.Context, build int64) ([]byte, error)
	Upload       func(ctx context.Context, key string, image []byte) error
	QueueOffer   func(ctx context.Context, o Offer) error
	Nudge        func(ctx context.Context) error
	Status       func(ctx context.Context) (Status, error)
	Now          func() time.Time
	Sleep        func(time.Duration)
}

// Options tune a run.
type Options struct {
	DeviceID     string
	Build        int64
	PollInterval time.Duration
	Timeout      time.Duration
	Out          io.Writer
}

// ObjectKey is the durable-storage key for a board's dev image.
func ObjectKey(deviceID string, build int64) string {
	return fmt.Sprintf("leaflab/firmware/dev/%s/%d.ota", deviceID, build)
}

// DefaultBuild returns a monotonically increasing build number from the clock.
func DefaultBuild(now time.Time) int64 { return now.Unix() }

// Outcome interprets a status against the nudge time. done is true once the
// board has reported after the nudge with the target build or a failure.
func Outcome(s Status, build int64, since time.Time) (done, ok bool) {
	if !s.Reported || !s.ReportedAt.After(since) {
		return false, false
	}
	if s.RunningBuild == build && (s.Result == "applied" || s.Result == "") {
		return true, true
	}
	switch s.Result {
	case "rejected", "download_failed", "rolled_back":
		return true, false
	}
	return false, false
}

// Run executes the full flow; it returns nil only when the board reports the
// new build running.
func Run(ctx context.Context, st Steps, opt Options) error {
	out := func(f string, a ...any) { fmt.Fprintf(opt.Out, f+"\n", a...) }

	out("building and signing build %d for %s", opt.Build, opt.DeviceID)
	image, err := st.BuildAndSign(ctx, opt.Build)
	if err != nil {
		return fmt.Errorf("build/sign: %w", err)
	}
	sum := sha256.Sum256(image)
	key := ObjectKey(opt.DeviceID, opt.Build)
	out("uploading %d bytes to %s", len(image), key)
	if err := st.Upload(ctx, key, image); err != nil {
		return fmt.Errorf("upload: %w", err)
	}
	if err := st.QueueOffer(ctx, Offer{Build: opt.Build, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(image)), Location: key}); err != nil {
		return fmt.Errorf("queue offer: %w", err)
	}
	out("offer queued; nudging board")
	nudgedAt := st.Now()
	if err := st.Nudge(ctx); err != nil {
		return fmt.Errorf("nudge: %w", err)
	}

	deadline := nudgedAt.Add(opt.Timeout)
	for {
		s, err := st.Status(ctx)
		if err != nil {
			return fmt.Errorf("status: %w", err)
		}
		if done, ok := Outcome(s, opt.Build, nudgedAt); done {
			out("running build: %d", s.RunningBuild)
			out("update result: %s %s", s.Result, s.Reason)
			if !ok {
				return fmt.Errorf("update did not apply: %s %s", s.Result, s.Reason)
			}
			return nil
		}
		if st.Now().After(deadline) {
			return fmt.Errorf("timed out after %s waiting for build %d (is the board in dev-update mode and online?)", opt.Timeout, opt.Build)
		}
		st.Sleep(opt.PollInterval)
	}
}

// NudgeRoutingKey is the AMQP routing key for a board's MQTT command topic
// (MQTT '/' maps to AMQP '.').
func NudgeRoutingKey(deviceID string) string {
	return "leaflab." + strings.ReplaceAll(deviceID, "/", ".") + ".command"
}
