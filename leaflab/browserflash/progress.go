package browserflash

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// FlowStep identifies one stage of a browser connect or flash, so the page can
// show what is happening. Step ids are stable strings the JS renderer keys on.
type FlowStep string

const (
	StepConnect         FlowStep = "connect"
	StepCheckBoard      FlowStep = "check_board"
	StepDownloadRelease FlowStep = "download_release"
	StepEnrolmentCode   FlowStep = "enrolment_code"
	StepErase           FlowStep = "erase"
	StepWrite           FlowStep = "write"
	StepVerify          FlowStep = "verify"
	StepRestart         FlowStep = "restart"
	StepCheckIn         FlowStep = "check_in"
)

// Progress is one update from a running flow. Done and Total count bytes
// within the current step; Total is zero when the step has no measurable size.
type Progress struct {
	Step  FlowStep
	Done  int64
	Total int64
}

// ProgressReporter receives flow updates. A nil reporter discards them.
type ProgressReporter func(Progress)

// report forwards p to r when a reporter is set.
func (r ProgressReporter) report(p Progress) {
	if r != nil {
		r(p)
	}
}

// Step reports that step has begun, with no byte count.
func (r ProgressReporter) Step(step FlowStep) {
	r.report(Progress{Step: step})
}

// StepLabel is the plain-words text shown while a step runs.
func StepLabel(step FlowStep) string {
	switch step {
	case StepConnect:
		return "Connecting to the board"
	case StepCheckBoard:
		return "Checking the board"
	case StepDownloadRelease:
		return "Downloading the firmware"
	case StepEnrolmentCode:
		return "Requesting the enrolment code"
	case StepErase:
		return "Erasing the board"
	case StepWrite:
		return "Writing the firmware"
	case StepVerify:
		return "Reading back and verifying the written parts"
	case StepRestart:
		return "Restarting the board"
	case StepCheckIn:
		return "Waiting for the board to check in"
	default:
		return "Working"
	}
}

// ByteCallback reports done of total bytes within one serial transfer.
type ByteCallback func(done, total int64)

// ByteProgressFlasher is a SerialFlasher that reports bytes moved within one
// write, one read, or the verify pass over everything written. Verify reports
// cumulative bytes across all written segments.
type ByteProgressFlasher interface {
	SerialFlasher
	WriteWithProgress(ctx context.Context, address uint32, data []byte, onBytes ByteCallback) error
	ReadWithProgress(ctx context.Context, address, length uint32, onBytes ByteCallback) ([]byte, error)
	VerifyWithProgress(ctx context.Context, onBytes ByteCallback) error
}

// byteTracker turns the bytes of each transfer in one step into a single
// progress run, and drops updates that do not move the whole-percent value.
type byteTracker struct {
	report  ProgressReporter
	step    FlowStep
	total   int64
	offset  int64
	lastPct int64
}

func newByteTracker(report ProgressReporter, step FlowStep, total int64) *byteTracker {
	return &byteTracker{report: report, step: step, total: total, lastPct: -1}
}

// begin reports the step starting with nothing done.
func (t *byteTracker) begin() {
	t.emit(0)
}

// transfer returns the callback for one transfer of size bytes that starts where
// the step's completed transfers end.
func (t *byteTracker) transfer(size int64) ByteCallback {
	base := t.offset
	return func(done, total int64) {
		t.emit(base + scaleBytes(done, total, size))
	}
}

// finish marks a transfer of size bytes as complete.
func (t *byteTracker) finish(size int64) {
	t.offset += size
	t.emit(t.offset)
}

func (t *byteTracker) emit(done int64) {
	if t.report == nil {
		return
	}
	if t.total <= 0 {
		t.report(Progress{Step: t.step, Done: 0, Total: 0})
		return
	}
	if done > t.total {
		done = t.total
	}
	pct := done * 100 / t.total
	if pct == t.lastPct {
		return
	}
	t.lastPct = pct
	t.report(Progress{Step: t.step, Done: done, Total: t.total})
}

// scaleBytes maps done of total within a transfer onto its size in bytes.
func scaleBytes(done, total, size int64) int64 {
	if total <= 0 || size <= 0 || done <= 0 {
		return 0
	}
	if done >= total {
		return size
	}
	return size * done / total
}

// segmentBytes is the total size of the plan's non-empty segments.
func segmentBytes(plan WritePlan) int64 {
	var total int64
	for _, seg := range plan.Segments {
		total += int64(len(seg.Data))
	}
	return total
}

type progressPayload struct {
	Step  string `json:"step"`
	Label string `json:"label"`
	Done  int64  `json:"done"`
	Total int64  `json:"total"`
}

// ProgressPayload encodes one update as the JSON object the page renders.
func ProgressPayload(p Progress) ([]byte, error) {
	return json.Marshal(progressPayload{
		Step:  string(p.Step),
		Label: StepLabel(p.Step),
		Done:  p.Done,
		Total: p.Total,
	})
}

// StallLimit is how long a step may go without a progress update before the page
// calls it stalled. Zero means no watchdog: the check-in wait and steps that
// wait on the owner are not flash steps. A full erase reports no bytes, so it
// gets a longer limit than a transfer.
func StallLimit(step FlowStep) time.Duration {
	switch step {
	case StepConnect, StepCheckBoard, StepRestart:
		return 20 * time.Second
	case StepEnrolmentCode:
		return 30 * time.Second
	case StepDownloadRelease:
		return 60 * time.Second
	case StepErase:
		return 120 * time.Second
	case StepWrite, StepVerify:
		return 30 * time.Second
	default:
		return 0
	}
}

// SafeToUnplugDuring reports whether the board can be unplugged when step stops.
// Once an erase or write has begun the board may not run, so it is not safe to assume it does.
func SafeToUnplugDuring(step FlowStep) bool {
	switch step {
	case StepErase, StepWrite, StepVerify:
		return false
	default:
		return true
	}
}

// Outcome is how a connect or flash ended.
type Outcome string

const (
	OutcomeSucceeded Outcome = "succeeded"
	OutcomeRefused   Outcome = "refused"
	OutcomeFailed    Outcome = "failed"
	OutcomeStalled   Outcome = "stalled"
)

// OutcomeReport is the plain-words ending shown on the flash page. Step is empty
// when the ending is not tied to one step.
type OutcomeReport struct {
	Outcome      Outcome  `json:"outcome"`
	Headline     string   `json:"headline"`
	Step         FlowStep `json:"step"`
	StepLabel    string   `json:"step_label"`
	Reason       string   `json:"reason"`
	SafeToUnplug bool     `json:"safe_to_unplug"`
	Safety       string   `json:"safety"`
	WhatToTry    string   `json:"what_to_try"`
	Retry        bool     `json:"retry"`
}

// OutcomeFor builds the ending for outcome at step. reason is the owner-facing
// cause; a stall without one gets the step's time limit. Succeeded at the
// restart step means the board was written but must be restarted by hand.
func OutcomeFor(outcome Outcome, step FlowStep, reason string) OutcomeReport {
	report := OutcomeReport{Outcome: outcome, Step: step, Reason: reason}
	if step != "" {
		report.StepLabel = StepLabel(step)
	}
	name := map[Outcome]string{
		OutcomeSucceeded: "Succeeded",
		OutcomeRefused:   "Refused",
		OutcomeFailed:    "Failed",
		OutcomeStalled:   "Stalled",
	}[outcome]
	if name == "" {
		name = "Failed"
		report.Outcome = OutcomeFailed
	}
	report.Headline = name
	if step != "" && outcome != OutcomeSucceeded {
		report.Headline = name + " while " + lowerFirst(report.StepLabel)
	}

	switch report.Outcome {
	case OutcomeSucceeded:
		report.SafeToUnplug = true
		report.WhatToTry = "Wait for the board to check in below."
		if step == StepRestart {
			report.WhatToTry = "Unplug the board and plug it back in to restart it, then wait for it to check in below."
		}
	case OutcomeRefused:
		report.SafeToUnplug = true
		if report.Reason == "" {
			report.Reason = "LeafLab will not install firmware on this board."
		}
		report.WhatToTry = "Follow the reason above, then connect the board again."
	case OutcomeStalled:
		if report.Reason == "" {
			report.Reason = fmt.Sprintf("No progress for %d seconds.", int(StallLimit(step)/time.Second))
		}
		report.SafeToUnplug = step != "" && SafeToUnplugDuring(step)
		report.Retry = true
		report.WhatToTry = stalledAdvice(report.SafeToUnplug)
	default:
		if report.Reason == "" {
			report.Reason = "The step did not finish."
		}
		report.SafeToUnplug = step != "" && SafeToUnplugDuring(step)
		report.Retry = true
		report.WhatToTry = failedAdvice(report.SafeToUnplug)
	}
	report.Safety = safetyText(report.SafeToUnplug)
	return report
}

// OutcomeForFlowState is the ending for a flow result that did not finish: a
// "refused" or "guard_refused" result is refused, any other state is failed.
func OutcomeForFlowState(state string, step FlowStep, message string) OutcomeReport {
	switch state {
	case "refused", "guard_refused":
		return OutcomeFor(OutcomeRefused, step, message)
	default:
		return OutcomeFor(OutcomeFailed, step, message)
	}
}

func safetyText(safe bool) string {
	if safe {
		return "The board is safe to unplug."
	}
	return "Not safe to unplug: the board may not run until the flash is completed."
}

// The button names below are the labels on the page: "Try again" is the outcome
// panel's button and "Repeat the whole flash" is the write-failure panel's button.
func stalledAdvice(safe bool) string {
	if safe {
		return "Unplug the board, plug it back in, then press Try again."
	}
	return "Do not unplug the board yet. Press Try again to reconnect and check it. If it stalls again, unplug it, plug it back in and repeat the whole flash."
}

func failedAdvice(safe bool) string {
	if safe {
		return "Check the cable and the board, then press Try again."
	}
	return "The board may not run. Press Try again to reconnect and check it, or repeat the whole flash."
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}
