package browserflash

import (
	"context"
	"encoding/json"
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
