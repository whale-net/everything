package browserflash

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// progressTestLog records every update a flow reports, in order.
type progressTestLog []Progress

func (l *progressTestLog) reporter() ProgressReporter {
	return func(p Progress) { *l = append(*l, p) }
}

// steps returns the step ids in first-seen order, collapsing repeats.
func (l progressTestLog) steps() []FlowStep {
	var out []FlowStep
	for _, p := range l {
		if len(out) == 0 || out[len(out)-1] != p.Step {
			out = append(out, p.Step)
		}
	}
	return out
}

// within returns the updates reported for one step.
func (l progressTestLog) within(step FlowStep) []Progress {
	var out []Progress
	for _, p := range l {
		if p.Step == step {
			out = append(out, p)
		}
	}
	return out
}

// progressTestByteFlasher reports bytes in four steps per transfer, the way the
// esptool adapter reports them in packets.
type progressTestByteFlasher struct {
	*guardTestFlasher
}

func (f progressTestByteFlasher) WriteWithProgress(ctx context.Context, address uint32, data []byte, onBytes ByteCallback) error {
	if err := f.guardTestFlasher.Write(ctx, address, data); err != nil {
		return err
	}
	n := int64(len(data))
	for i := int64(1); i <= 4; i++ {
		onBytes(n*i/4, n)
	}
	return nil
}

func (f progressTestByteFlasher) ReadWithProgress(ctx context.Context, address, length uint32, onBytes ByteCallback) ([]byte, error) {
	out, err := f.guardTestFlasher.Read(ctx, address, length)
	if err != nil {
		return nil, err
	}
	n := int64(len(out))
	for i := int64(1); i <= 4; i++ {
		onBytes(n*i/4, n)
	}
	return out, nil
}

func (f progressTestByteFlasher) VerifyWithProgress(ctx context.Context, onBytes ByteCallback) error {
	if err := f.guardTestFlasher.Verify(ctx); err != nil {
		return err
	}
	var total int64
	for _, w := range f.writes {
		total += int64(w.length)
	}
	for i := int64(1); i <= 4; i++ {
		onBytes(total*i/4, total)
	}
	return nil
}

func TestFlowStepLabelsAreWordsNotIDs(t *testing.T) {
	steps := []FlowStep{StepConnect, StepCheckBoard, StepDownloadRelease, StepEnrolmentCode,
		StepErase, StepWrite, StepVerify, StepRestart, StepCheckIn}
	seen := map[string]bool{}
	for _, s := range steps {
		label := StepLabel(s)
		if label == "" || label == "Working" {
			t.Errorf("step %q has no plain-words label", s)
		}
		if seen[label] {
			t.Errorf("step %q shares label %q with another step", s, label)
		}
		seen[label] = true
	}
	if StepLabel(FlowStep("unknown")) != "Working" {
		t.Error("unknown step must fall back to the generic label")
	}
}

func TestProgressPayloadCarriesStepLabelAndCounts(t *testing.T) {
	raw, err := ProgressPayload(Progress{Step: StepWrite, Done: 512, Total: 2048})
	if err != nil {
		t.Fatalf("ProgressPayload: %v", err)
	}
	var got struct {
		Step  string `json:"step"`
		Label string `json:"label"`
		Done  int64  `json:"done"`
		Total int64  `json:"total"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("payload is not JSON: %v", err)
	}
	if got.Step != "write" || got.Label != StepLabel(StepWrite) || got.Done != 512 || got.Total != 2048 {
		t.Fatalf("payload = %+v", got)
	}
}

func TestNewBoardFlashReportsWriteThenVerifyToCompletion(t *testing.T) {
	nvs := boardWithIdentity(t)
	blank := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	guard := WriteGuard{Allowed: true, DefaultMode: ModeNewBoard, DisplayName: "Fresh board"}

	f := progressTestByteFlasher{guardTestFlasherFor(t, nvs, blank)}
	var log progressTestLog
	res, err := RunGuardedFlashWithProgress(context.Background(), f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeNewBoard, true, log.reporter())
	if err != nil || !res.Verified {
		t.Fatalf("flash not verified: err=%v res=%+v", err, res)
	}

	// A new board with no identity in the options re-reads the identity for a
	// retry first; that read is check-board progress and is filtered here.
	var steps []FlowStep
	for _, st := range log.steps() {
		if st != StepCheckBoard {
			steps = append(steps, st)
		}
	}
	if len(steps) != 2 || steps[0] != StepWrite || steps[1] != StepVerify {
		t.Fatalf("steps = %v, want [write verify] (new board erases nothing)", log.steps())
	}
	writes := log.within(StepWrite)
	verifies := log.within(StepVerify)
	assertProgressRunsToTotal(t, "write", writes)
	assertProgressRunsToTotal(t, "verify", verifies)
	if verifies[len(verifies)-1].Total != 2*writes[len(writes)-1].Total {
		t.Errorf("verify total %d, want both read-back passes = %d", verifies[len(verifies)-1].Total, 2*writes[len(writes)-1].Total)
	}
}

func TestReenrolFlashReportsEraseWithoutBytesBeforeWrite(t *testing.T) {
	nvs := boardWithIdentity(t)
	guard := WriteGuard{Allowed: true, Existing: true, DefaultMode: ModeRoutine, DisplayName: "Kitchen"}
	f := guardTestFlasherFor(t, nvs, nil)
	var log progressTestLog
	res, err := RunGuardedFlashWithProgress(context.Background(), f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeReenrol, true, log.reporter())
	if err != nil || !res.Verified {
		t.Fatalf("re-enrol not verified: err=%v res=%+v", err, res)
	}
	steps := log.steps()
	if len(steps) < 3 || steps[0] != StepErase || steps[1] != StepWrite {
		t.Fatalf("steps = %v, want erase before write", steps)
	}
	for _, p := range log.within(StepErase) {
		if p.Total != 0 {
			t.Errorf("erase reported a byte total %d; a full erase has no measurable progress", p.Total)
		}
	}
}

func TestFailureMidWriteStopsProgressBeforeVerify(t *testing.T) {
	nvs := boardWithIdentity(t)
	blank := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	guard := WriteGuard{Allowed: true, DefaultMode: ModeNewBoard, DisplayName: "Fresh board"}

	f := progressTestByteFlasher{guardTestFlasherFor(t, nvs, blank)}
	f.failWriteAt = 2
	var log progressTestLog
	res, err := RunGuardedFlashWithProgress(context.Background(), f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeNewBoard, true, log.reporter())
	if err != nil {
		t.Fatalf("RunGuardedFlashWithProgress returned error instead of a result: %v", err)
	}
	if res.Verified {
		t.Fatal("failed write reported verified")
	}
	for _, p := range log.within(StepVerify) {
		t.Fatalf("verify progress %+v reported after a failed write", p)
	}
	writes := log.within(StepWrite)
	last := writes[len(writes)-1]
	if last.Done >= last.Total {
		t.Errorf("write progress reached %d/%d before the failure", last.Done, last.Total)
	}
}

func TestWritesWithoutByteProgressStillAdvancePerSegment(t *testing.T) {
	nvs := boardWithIdentity(t)
	blank := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	guard := WriteGuard{Allowed: true, DefaultMode: ModeNewBoard, DisplayName: "Fresh board"}

	f := guardTestFlasherFor(t, nvs, blank)
	var log progressTestLog
	if _, err := RunGuardedFlashWithProgress(context.Background(), f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeNewBoard, true, log.reporter()); err != nil {
		t.Fatalf("flash: %v", err)
	}
	assertProgressRunsToTotal(t, "write", log.within(StepWrite))
	assertProgressRunsToTotal(t, "verify", log.within(StepVerify))
}

func TestByteTrackerScalesTransfersIntoOneStep(t *testing.T) {
	var got []Progress
	report := ProgressReporter(func(p Progress) { got = append(got, p) })
	tr := newByteTracker(report, StepWrite, 300)
	tr.begin()

	first := tr.transfer(100)
	first(50, 200) // 25 of the first 100 bytes
	first(200, 200)
	tr.finish(100)

	second := tr.transfer(200)
	second(1, 2) // 100 bytes into the whole step, 200 total
	tr.finish(200)

	var done []int64
	for _, p := range got {
		done = append(done, p.Done)
	}
	// The finish(100) update repeats the 33% already reported and is dropped.
	want := []int64{0, 25, 100, 200, 300}
	if len(done) != len(want) {
		t.Fatalf("done values = %v, want %v", done, want)
	}
	for i := range want {
		if done[i] != want[i] {
			t.Fatalf("done values = %v, want %v", done, want)
		}
	}
	for _, p := range got {
		if p.Total != 300 || p.Step != StepWrite {
			t.Fatalf("update %+v does not carry the step total 300", p)
		}
	}
}

func TestByteTrackerDropsUpdatesThatDoNotMovePercent(t *testing.T) {
	var got []Progress
	tr := newByteTracker(func(p Progress) { got = append(got, p) }, StepVerify, 10000)
	cb := tr.transfer(10000)
	for i := int64(0); i <= 10000; i += 10 {
		cb(i, 10000)
	}
	if len(got) > 101 {
		t.Errorf("%d updates for a 0-100%% run, want at most one per percent", len(got))
	}
}

func TestByteTrackerWithoutReporterDoesNotPanic(t *testing.T) {
	tr := newByteTracker(nil, StepWrite, 100)
	tr.begin()
	tr.transfer(100)(50, 100)
	tr.finish(100)
}

// assertProgressRunsToTotal checks one step's updates never move backwards and
// end at their own total.
func assertProgressRunsToTotal(t *testing.T, name string, updates []Progress) {
	t.Helper()
	if len(updates) == 0 {
		t.Fatalf("%s reported no progress", name)
	}
	prev := int64(-1)
	for _, p := range updates {
		if p.Done < prev {
			t.Fatalf("%s progress went backwards: %d after %d", name, p.Done, prev)
		}
		prev = p.Done
	}
	last := updates[len(updates)-1]
	if last.Total == 0 || last.Done != last.Total {
		t.Fatalf("%s ended at %d of %d, want complete", name, last.Done, last.Total)
	}
}

func TestStallLimitsCoverEveryStepThatDoesNotWaitOnTheOwner(t *testing.T) {
	for _, s := range []FlowStep{StepConnect, StepCheckBoard, StepDownloadRelease, StepEnrolmentCode,
		StepErase, StepWrite, StepVerify, StepRestart} {
		if StallLimit(s) <= 0 {
			t.Errorf("step %q has no stall limit", s)
		}
	}
	if StallLimit(StepCheckIn) != 0 {
		t.Error("check-in polling must not have a flash stall limit")
	}
	if StallLimit(StepErase) <= StallLimit(StepWrite) {
		t.Error("a full erase reports no bytes, so its limit must exceed a write's")
	}
}

func TestSafeToUnplugIsNoOnceErasingWritingOrVerifying(t *testing.T) {
	for _, s := range []FlowStep{StepConnect, StepCheckBoard, StepDownloadRelease, StepEnrolmentCode, StepRestart} {
		if !SafeToUnplugDuring(s) {
			t.Errorf("step %q before any write must be safe to unplug", s)
		}
	}
	for _, s := range []FlowStep{StepErase, StepWrite, StepVerify} {
		if SafeToUnplugDuring(s) {
			t.Errorf("step %q began a board change; unplugging must not be called safe", s)
		}
	}
}

func TestStalledWriteNamesStepReasonAndRetry(t *testing.T) {
	r := OutcomeFor(OutcomeStalled, StepWrite, "")
	if r.Headline != "Stalled while writing the firmware" {
		t.Errorf("headline = %q", r.Headline)
	}
	if r.SafeToUnplug || !r.Retry {
		t.Errorf("stalled write: safe=%v retry=%v, want unsafe with retry", r.SafeToUnplug, r.Retry)
	}
	if !strings.Contains(r.Reason, "30 seconds") {
		t.Errorf("reason %q does not name the limit", r.Reason)
	}
	if !strings.Contains(r.WhatToTry, "Do not unplug") || !strings.HasPrefix(r.Safety, "Not safe to unplug") {
		t.Errorf("stalled write must not call unplugging safe: %+v", r)
	}
}

func TestStalledConnectAllowsUnplugAndRetry(t *testing.T) {
	r := OutcomeFor(OutcomeStalled, StepConnect, "")
	if !r.SafeToUnplug || !r.Retry || !strings.Contains(r.WhatToTry, "Unplug the board") || r.Safety != "The board is safe to unplug." {
		t.Errorf("stalled connect = %+v", r)
	}
}

func TestOutcomeSucceededSaysSafeToUnplug(t *testing.T) {
	r := OutcomeFor(OutcomeSucceeded, "", "")
	if r.Headline != "Succeeded" || !r.SafeToUnplug || r.Retry {
		t.Errorf("succeeded = %+v", r)
	}
	if r.Safety != "The board is safe to unplug." {
		t.Errorf("succeeded safety text = %q", r.Safety)
	}
}

func TestFailedRestartAfterVerifiedWriteSaysUnplugAndReplug(t *testing.T) {
	r := OutcomeFor(OutcomeSucceeded, StepRestart, "")
	if r.Headline != "Succeeded" || !strings.Contains(r.WhatToTry, "Unplug the board and plug it back in") {
		t.Errorf("restart handled by hand = %+v", r)
	}
}

func TestRefusedWithoutStepIsRefusedWithReason(t *testing.T) {
	r := OutcomeFor(OutcomeRefused, "", "This release does not fit the board.")
	if r.Headline != "Refused" || r.Reason != "This release does not fit the board." || r.Retry {
		t.Errorf("refused = %+v", r)
	}
	if OutcomeFor("bogus", StepVerify, "").Outcome != OutcomeFailed {
		t.Error("an unknown outcome must read as failed")
	}
}

func TestOutcomeReportEncodesStepLabelAndSafety(t *testing.T) {
	raw, err := json.Marshal(OutcomeFor(OutcomeFailed, StepErase, "The erase was refused."))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["step"] != "erase" || got["safe_to_unplug"] != false || got["retry"] != true {
		t.Errorf("payload = %v", got)
	}
}

// checkBoardClockFlasher reports byte progress for each read and advances a fake
// clock by chunkTime per chunk, so a read can run past the stall limit while
// every gap between updates stays under it.
type checkBoardClockFlasher struct {
	*guardTestFlasher
	now       *time.Duration
	chunkTime time.Duration
	chunks    int64
}

func (f checkBoardClockFlasher) WriteWithProgress(ctx context.Context, address uint32, data []byte, onBytes ByteCallback) error {
	return f.guardTestFlasher.Write(ctx, address, data)
}

func (f checkBoardClockFlasher) VerifyWithProgress(ctx context.Context, onBytes ByteCallback) error {
	return f.guardTestFlasher.Verify(ctx)
}

func (f checkBoardClockFlasher) ReadWithProgress(ctx context.Context, address, length uint32, onBytes ByteCallback) ([]byte, error) {
	out, err := f.guardTestFlasher.Read(ctx, address, length)
	if err != nil {
		return nil, err
	}
	n := int64(len(out))
	for i := int64(1); i <= f.chunks; i++ {
		*f.now += f.chunkTime
		onBytes(n*i/f.chunks, n)
	}
	return out, nil
}

// checkBoardSilentFlasher reads a partition in one call with no byte progress,
// taking the same fake time as checkBoardClockFlasher.
type checkBoardSilentFlasher struct {
	*guardTestFlasher
	now      *time.Duration
	readTime time.Duration
}

func (f checkBoardSilentFlasher) Read(ctx context.Context, address, length uint32) ([]byte, error) {
	*f.now += f.readTime
	return f.guardTestFlasher.Read(ctx, address, length)
}

// maxSilentGap is the longest fake-clock gap between consecutive stamps.
func maxSilentGap(stamps []time.Duration) time.Duration {
	var gap time.Duration
	for i := 1; i < len(stamps); i++ {
		if d := stamps[i] - stamps[i-1]; d > gap {
			gap = d
		}
	}
	return gap
}

func TestSlowButAdvancingCheckBoardReadDoesNotStall(t *testing.T) {
	nvs := boardWithIdentity(t)
	identity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	limit := StallLimit(StepCheckBoard)
	var now time.Duration
	f := checkBoardClockFlasher{guardTestFlasher: guardTestFlasherFor(t, nvs, identity), now: &now, chunkTime: 5 * time.Second, chunks: 8}

	var stamps []time.Duration
	report := func(p Progress) {
		if p.Step == StepCheckBoard {
			stamps = append(stamps, now)
		}
	}
	if _, _, err := ReadBoardPartitionsWithProgress(context.Background(), f, report); err != nil {
		t.Fatalf("ReadBoardPartitionsWithProgress: %v", err)
	}
	stamps = append(stamps, now)

	if now <= limit {
		t.Fatalf("fake read took %v, want it longer than the %v limit so the test covers a slow read", now, limit)
	}
	if gap := maxSilentGap(stamps); gap >= limit {
		t.Fatalf("largest gap without progress was %v, which reaches the %v stall limit", gap, limit)
	}
}

func TestSilentCheckBoardReadOfSameDurationWouldStall(t *testing.T) {
	nvs := boardWithIdentity(t)
	identity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	limit := StallLimit(StepCheckBoard)
	var now time.Duration
	f := checkBoardSilentFlasher{guardTestFlasher: guardTestFlasherFor(t, nvs, identity), now: &now, readTime: 40 * time.Second}

	var stamps []time.Duration
	report := func(p Progress) {
		if p.Step == StepCheckBoard {
			stamps = append(stamps, now)
		}
	}
	if _, _, err := ReadBoardPartitionsWithProgress(context.Background(), f, report); err != nil {
		t.Fatalf("ReadBoardPartitionsWithProgress: %v", err)
	}
	stamps = append(stamps, now)

	if gap := maxSilentGap(stamps); gap < limit {
		t.Fatalf("silent read gap %v is under the %v limit; the byte-progress path would not be needed", gap, limit)
	}
}

func TestFlowErrorNamesStepReasonAndRetry(t *testing.T) {
	r := OutcomeForFlowState("error", StepDownloadRelease, "502 from the release service")
	if r.Outcome != OutcomeFailed || r.Headline != "Failed while downloading the firmware" {
		t.Errorf("download error = %+v", r)
	}
	if r.Reason != "502 from the release service" || !r.Retry || !r.SafeToUnplug {
		t.Errorf("download error reason, retry or safety = %+v", r)
	}
}

func TestFlowErrorAtEnrolmentCodeNamesTheStep(t *testing.T) {
	r := OutcomeForFlowState("error", StepEnrolmentCode, "Could not request an enrolment code: 502")
	if r.Outcome != OutcomeFailed || r.Headline != "Failed while requesting the enrolment code" || !r.Retry {
		t.Errorf("enrolment error = %+v", r)
	}
}

func TestFlowErrorWithoutStepIsFailedAndNotSafeToUnplug(t *testing.T) {
	r := OutcomeForFlowState("error", "", "The flash did not finish.")
	if r.Outcome != OutcomeFailed || r.Headline != "Failed" || !r.Retry || r.SafeToUnplug {
		t.Errorf("unstepped error = %+v", r)
	}
}

func TestFlowRefusalsReadAsRefusedWithoutRetry(t *testing.T) {
	for _, state := range []string{"refused", "guard_refused"} {
		r := OutcomeForFlowState(state, StepCheckBoard, "This board cannot be written.")
		if r.Outcome != OutcomeRefused || r.Headline != "Refused while checking the board" || r.Retry {
			t.Errorf("%s = %+v", state, r)
		}
	}
}

// TestAdviceNamesOnlyButtonsTheOutcomePanelShows checks that failed and stalled
// advice points at "Try again", the outcome panel's button, and never at "Retry".
func TestAdviceNamesOnlyButtonsTheOutcomePanelShows(t *testing.T) {
	for _, outcome := range []Outcome{OutcomeStalled, OutcomeFailed} {
		for _, step := range []FlowStep{StepConnect, StepDownloadRelease, StepWrite} {
			r := OutcomeFor(outcome, step, "")
			if strings.Contains(r.WhatToTry, "Retry") || strings.Contains(r.WhatToTry, "retry") {
				t.Errorf("%s at %s names a Retry button that does not exist: %q", outcome, step, r.WhatToTry)
			}
			if !strings.Contains(r.WhatToTry, "Try again") {
				t.Errorf("%s at %s must name the Try again button: %q", outcome, step, r.WhatToTry)
			}
		}
	}
}

// TestRefusalHeadlineNamesItsStep checks every refusal reads "Refused while <step>".
func TestRefusalHeadlineNamesItsStep(t *testing.T) {
	for _, step := range []FlowStep{StepCheckBoard, StepDownloadRelease, StepEnrolmentCode} {
		for _, state := range []string{"refused", "guard_refused"} {
			r := OutcomeForFlowState(state, step, "This release does not fit the board.")
			if !strings.HasPrefix(r.Headline, "Refused while ") {
				t.Errorf("%s at %s headline = %q, want it to name the step", state, step, r.Headline)
			}
		}
	}
}

// TestPlainReasonsCarryNoInternalText checks the owner-facing reasons for each
// LeafLab-side failure have no package prefix, request path, query or URL.
func TestPlainReasonsCarryNoInternalText(t *testing.T) {
	cases := map[string]string{
		"release 502": PlainFailureReason("Could not look up the firmware for this board.",
			ServerStatusError{Method: "GET", Endpoint: "/flash/release?chip_type=esp32&flash_size=4MB", Status: 502}),
		"part 502": PlainFailureReason("Could not download the firmware.",
			fmt.Errorf("browserflash: fetch part %q of release 7: %w", "bootloader",
				ServerStatusError{Method: "GET", Endpoint: "/flash/part?release_id=7&part_name=bootloader", Status: 502})),
		"part digest": PlainFailureReason("Could not download the firmware.",
			fmt.Errorf("%w: part %q digest does not match the release", ErrPartCheck, "app")),
		"enrolment 502": PlainFailureReason("Could not get an enrolment code from LeafLab.",
			ServerStatusError{Method: "POST", Endpoint: "/flash/enrolment-code", Status: 502}),
		"enrolment bad body": PlainFailureReason("Could not get an enrolment code from LeafLab.", ErrBadServerResponse),
		"network":            PlainFailureReason("Could not download the firmware.", errors.New("Failed to fetch")),
		"board read":         PlainBoardReason("Could not read the board's MAC address."),
	}
	for name, reason := range cases {
		if strings.TrimSpace(reason) == "" {
			t.Errorf("%s: empty reason", name)
		}
		for _, bad := range []string{"browserflash:", "/flash/", "?", "http", "HTTP", "release_id", "part_name", "Details:"} {
			if strings.Contains(reason, bad) {
				t.Errorf("%s: reason %q contains internal text %q", name, reason, bad)
			}
		}
	}
	if got := PlainFailureReason("Could not download the firmware.", ServerStatusError{Status: 502}); !strings.Contains(got, "error 502") {
		t.Errorf("a server error should name its status in plain words: %q", got)
	}
}
