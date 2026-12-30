// Package main is the one-command dev OTA tool for a dev-mode sensorboard:
// build, dev-sign, upload, queue the offer, nudge, then wait for the result.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"time"
)

// uploadContentType must match the Content-Type leaflab-api pins in the
// presigned PUT, or S3 rejects the signature.
const uploadContentType = "application/gzip"

// envelopeHeaderSize is the signed header sign_image puts before the firmware.
const envelopeHeaderSize = 160

// Offer is what the API stores for the board's next credential exchange.
type Offer struct {
	Build     int64
	SHA256    string
	Size      int64
	GitCommit string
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
	BuildAndSign  func(ctx context.Context, build int64) ([]byte, error)
	RequestUpload func(ctx context.Context, build, size int64) (uploadURL string, err error)
	PutImage      func(ctx context.Context, uploadURL string, image []byte) error
	QueueOffer    func(ctx context.Context, o Offer) error
	Status        func(ctx context.Context) (Status, error)
	Now           func() time.Time
	Sleep         func(time.Duration)
}

// Options tune a run.
type Options struct {
	DeviceID     string
	Build        int64
	GitCommit    string
	PollInterval time.Duration
	Timeout      time.Duration
	Out          io.Writer
}

// DefaultBuild returns a monotonically increasing build number from the clock.
func DefaultBuild(now time.Time) int64 { return now.Unix() }

// Outcome interprets a status against the nudge time. done is true once the
// board has reported after the nudge with the target build or a failure.
func Outcome(s Status, build int64, since time.Time) (done, ok bool) {
	if !s.Reported || !s.ReportedAt.After(since) {
		return false, false
	}
	if s.RunningBuild == build && s.Result == "applied" {
		return true, true
	}
	switch s.Result {
	case "rejected", "download_failed", "rolled_back":
		return true, false
	}
	return false, false
}

// Run executes the full flow; it returns nil only when the board reports the
// new build running. leaflab-api stores the offer and nudges the board.
func Run(ctx context.Context, st Steps, opt Options) error {
	out := func(f string, a ...any) { fmt.Fprintf(opt.Out, f+"\n", a...) }

	out("building and signing build %d for %s", opt.Build, opt.DeviceID)
	image, err := st.BuildAndSign(ctx, opt.Build)
	if err != nil {
		return fmt.Errorf("build/sign: %w", err)
	}
	if len(image) <= envelopeHeaderSize {
		return fmt.Errorf("signed image is only %d bytes", len(image))
	}
	// The board checks the offer against the firmware, not the signed file.
	payload := image[envelopeHeaderSize:]
	sum := sha256.Sum256(payload)
	size := int64(len(image))
	uploadURL, err := st.RequestUpload(ctx, opt.Build, size)
	if err != nil {
		return fmt.Errorf("request upload: %w", err)
	}
	out("uploading %d bytes", size)
	if err := st.PutImage(ctx, uploadURL, image); err != nil {
		return fmt.Errorf("upload: %w", err)
	}
	// Captured before the offer is queued: the API nudges the board during
	// QueueOffer, so only reports after this instant can be for this build.
	nudgedAt := st.Now()
	if err := st.QueueOffer(ctx, Offer{Build: opt.Build, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(payload)), GitCommit: opt.GitCommit}); err != nil {
		return fmt.Errorf("queue offer: %w", err)
	}
	out("offer queued; board nudged")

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
