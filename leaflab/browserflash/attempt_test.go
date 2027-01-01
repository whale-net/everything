package browserflash

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// attemptPage is the page-side state an abandoned attempt is checked against.
type attemptPage struct {
	abandoned bool
}

func (p *attemptPage) Current() bool { return !p.abandoned }

// attemptTestFlasher records every board operation and the ones that land
// after the page abandoned the attempt that issued them.
type attemptTestFlasher struct {
	FakeSerialFlasher
	page *attemptPage
	ops  []string
	late []string
	// abandonAfterOp abandons the page right after this many recorded ops; zero disables.
	abandonAfterOp int
}

func (f *attemptTestFlasher) record(op string) {
	if f.page.abandoned {
		f.late = append(f.late, op)
	}
	f.ops = append(f.ops, op)
	if f.abandonAfterOp > 0 && len(f.ops) == f.abandonAfterOp {
		f.page.abandoned = true
	}
}

func (f *attemptTestFlasher) Read(ctx context.Context, address, length uint32) ([]byte, error) {
	f.record("read")
	return f.FakeSerialFlasher.Read(ctx, address, length)
}

func (f *attemptTestFlasher) Write(ctx context.Context, address uint32, data []byte) error {
	f.record("write")
	return f.FakeSerialFlasher.Write(ctx, address, data)
}

func (f *attemptTestFlasher) EraseAll(ctx context.Context) error {
	f.record("erase")
	return f.FakeSerialFlasher.EraseAll(ctx)
}

func (f *attemptTestFlasher) Verify(context.Context) error {
	f.record("verify")
	return nil
}

func (f *attemptTestFlasher) ReadWithProgress(ctx context.Context, address, length uint32, _ ByteCallback) ([]byte, error) {
	return f.Read(ctx, address, length)
}

func (f *attemptTestFlasher) WriteWithProgress(ctx context.Context, address uint32, data []byte, _ ByteCallback) error {
	return f.Write(ctx, address, data)
}

func (f *attemptTestFlasher) VerifyWithProgress(ctx context.Context, _ ByteCallback) error {
	return f.Verify(ctx)
}

func newAttemptTestFlasher(t *testing.T, page *attemptPage, nvs, identity []byte) *attemptTestFlasher {
	t.Helper()
	return &attemptTestFlasher{
		FakeSerialFlasher: FakeSerialFlasher{
			ChipValue:      "esp32",
			FlashSizeValue: "4MB",
			MACValue:       "AA:BB:CC:DD:EE:FF",
			Memory:         guardTestBoardMemory(t, nvs, identity),
		},
		page: page,
	}
}

// attemptTestChecker answers the LeafLab board lookup and can abandon the page during it.
type attemptTestChecker struct {
	page    *attemptPage
	abandon bool
}

func (c *attemptTestChecker) CheckBoard(context.Context, string) (BoardCheck, error) {
	if c.abandon {
		c.page.abandoned = true
	}
	return BoardCheck{Known: false, Ownership: OwnershipUnowned}, nil
}

var errAttemptTestRefused = errors.New("attempt test: board check refused the flash")

// attemptTestWriteFlow mirrors the wasm writeFlow: board reads and check, then
// the download and enrolment-code awaits, then the guarded write. awaitAbandon
// names the await ("download" or "enrolment") during which the page gives up;
// every await is followed by a check.
func attemptTestWriteFlow(ctx context.Context, page *attemptPage, attempt Attempt, flasher SerialFlasher, checker BoardChecker, awaitAbandon string, mode Mode) (WriteResult, error) {
	gated := attempt.Flasher(flasher)
	nvs, _, readErr := ReadBoardPartitions(ctx, gated)
	guard, guardErr := CheckWriteGuard(ctx, gated, checker, "device-a")
	if err := attempt.Check(); err != nil {
		return WriteResult{}, err
	}
	if readErr != nil || guardErr != nil || !guard.Allowed {
		return WriteResult{}, errAttemptTestRefused
	}
	for _, step := range []string{"download", "enrolment"} {
		if step == awaitAbandon {
			page.abandoned = true
		}
		if err := attempt.Check(); err != nil {
			return WriteResult{}, err
		}
	}
	// "write" abandons after the last check, in the window before the guarded write.
	if awaitAbandon == "write" {
		page.abandoned = true
	}
	return attempt.RunGuardedFlash(ctx, flasher, guard, testFlashSet(), PlanOptions{NVS: nvs}, mode, true, nil)
}

func attemptTestCountOps(ops []string, names ...string) int {
	n := 0
	for _, op := range ops {
		for _, name := range names {
			if op == name {
				n++
			}
		}
	}
	return n
}

// TestLateWriteAfterAbandonIssuesNoAdapterCalls reproduces the late write: an
// attempt abandoned at any await or after any adapter call must not erase,
// write, verify or read the board afterwards.
func TestLateWriteAfterAbandonIssuesNoAdapterCalls(t *testing.T) {
	nvs := boardWithIdentity(t)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	ctx := context.Background()

	for _, mode := range []Mode{ModeRoutine, ModeReenrol} {
		mode := mode
		// A clean run counts the adapter calls one full attempt makes.
		cleanPage := &attemptPage{}
		clean := newAttemptTestFlasher(t, cleanPage, nvs, blankIdentity)
		cleanRes, err := attemptTestWriteFlow(ctx, cleanPage, NewAttempt(cleanPage.Current), clean, &attemptTestChecker{page: cleanPage}, "", mode)
		if err != nil || !cleanRes.Verified {
			t.Fatalf("%s clean attempt: verified=%v err=%v", mode, cleanRes.Verified, err)
		}
		total := len(clean.ops)

		type abandonCase struct {
			name         string
			afterOp      int
			awaitAbandon string
			checkAbandon bool
		}
		var cases []abandonCase
		for n := 1; n <= total; n++ {
			cases = append(cases, abandonCase{name: fmt.Sprintf("after-adapter-op-%02d", n), afterOp: n})
		}
		cases = append(cases,
			abandonCase{name: "during-board-check", checkAbandon: true},
			abandonCase{name: "during-download", awaitAbandon: "download"},
			abandonCase{name: "during-enrolment-code", awaitAbandon: "enrolment"},
			abandonCase{name: "before-guarded-write", awaitAbandon: "write"},
		)

		for _, tc := range cases {
			tc := tc
			t.Run(fmt.Sprintf("%s/%s", mode, tc.name), func(t *testing.T) {
				page := &attemptPage{}
				flasher := newAttemptTestFlasher(t, page, nvs, blankIdentity)
				flasher.abandonAfterOp = tc.afterOp
				checker := &attemptTestChecker{page: page, abandon: tc.checkAbandon}
				_, _ = attemptTestWriteFlow(ctx, page, NewAttempt(page.Current), flasher, checker, tc.awaitAbandon, mode)

				if !page.abandoned {
					t.Fatalf("attempt was never abandoned; the case did not reproduce the late write")
				}
				if len(flasher.late) != 0 {
					t.Fatalf("adapter calls after abandonment: %v (all ops %v)", flasher.late, flasher.ops)
				}
				if tc.awaitAbandon != "" || tc.checkAbandon {
					if n := attemptTestCountOps(flasher.ops, "erase", "write", "verify"); n != 0 {
						t.Fatalf("abandoned before the write, yet erase/write/verify ran: %v", flasher.ops)
					}
				}
			})
		}
	}
}

// TestAbandonedAttemptCannotWriteAnotherBoardAfterRetry covers a stale
// enrolment wait resuming after a retry plugged in board B: the stale attempt
// must not erase or write either board, and the retry must still flash B.
func TestAbandonedAttemptCannotWriteAnotherBoardAfterRetry(t *testing.T) {
	nvs := boardWithIdentity(t)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	ctx := context.Background()

	stalePage := &attemptPage{}
	boardA := newAttemptTestFlasher(t, stalePage, nvs, blankIdentity)
	staleAttempt := NewAttempt(stalePage.Current)
	// The stale attempt waits on its enrolment code; the page gives up during that wait.
	_, _ = attemptTestWriteFlow(ctx, stalePage, staleAttempt, boardA, &attemptTestChecker{page: stalePage}, "enrolment", ModeReenrol)
	if !stalePage.abandoned {
		t.Fatal("stale attempt was not abandoned")
	}
	if len(boardA.late) != 0 {
		t.Fatalf("stale attempt reached board A after abandonment: %v", boardA.late)
	}

	retryPage := &attemptPage{}
	boardB := newAttemptTestFlasher(t, retryPage, nvs, blankIdentity)
	res, err := attemptTestWriteFlow(ctx, retryPage, NewAttempt(retryPage.Current), boardB, &attemptTestChecker{page: retryPage}, "", ModeReenrol)
	if err != nil || !res.Verified {
		t.Fatalf("retry on board B: verified=%v err=%v", res.Verified, err)
	}
	if n := attemptTestCountOps(boardB.ops, "write"); n == 0 {
		t.Fatal("retry wrote nothing to board B")
	}
	if n := attemptTestCountOps(boardA.ops, "erase", "write", "verify"); n != 0 {
		t.Fatalf("stale attempt erased or wrote board A: %v", boardA.ops)
	}
	if n := attemptTestCountOps(boardB.late, "erase", "write", "verify", "read"); n != 0 {
		t.Fatalf("retry on board B had late calls: %v", boardB.late)
	}
}

// TestAbandonedAttemptRefusesEveryBoardCallIncludingProgressVariants checks the
// direct calls a stale flow could still make, including the byte-progress paths.
func TestAbandonedAttemptRefusesEveryBoardCallIncludingProgressVariants(t *testing.T) {
	nvs := boardWithIdentity(t)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	ctx := context.Background()
	page := &attemptPage{}
	flasher := newAttemptTestFlasher(t, page, nvs, blankIdentity)
	gated := NewAttempt(page.Current).Flasher(flasher)
	page.abandoned = true

	if _, err := gated.Chip(ctx); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("Chip: err = %v, want ErrAttemptAbandoned", err)
	}
	if _, err := gated.FlashSize(ctx); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("FlashSize: err = %v, want ErrAttemptAbandoned", err)
	}
	if _, err := gated.MAC(ctx); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("MAC: err = %v, want ErrAttemptAbandoned", err)
	}
	if _, err := gated.Read(ctx, 0, 4); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("Read: err = %v, want ErrAttemptAbandoned", err)
	}
	if err := gated.Write(ctx, 0, []byte{1}); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("Write: err = %v, want ErrAttemptAbandoned", err)
	}
	if err := gated.EraseAll(ctx); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("EraseAll: err = %v, want ErrAttemptAbandoned", err)
	}
	if err := gated.Verify(ctx); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("Verify: err = %v, want ErrAttemptAbandoned", err)
	}
	byteFlasher, ok := gated.(ByteProgressFlasher)
	if !ok {
		t.Fatal("gated flasher does not keep the byte-progress interface")
	}
	if _, err := byteFlasher.ReadWithProgress(ctx, 0, 4, nil); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("ReadWithProgress: err = %v, want ErrAttemptAbandoned", err)
	}
	if err := byteFlasher.WriteWithProgress(ctx, 0, []byte{1}, nil); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("WriteWithProgress: err = %v, want ErrAttemptAbandoned", err)
	}
	if err := byteFlasher.VerifyWithProgress(ctx, nil); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("VerifyWithProgress: err = %v, want ErrAttemptAbandoned", err)
	}
	if len(flasher.ops) != 0 {
		t.Fatalf("abandoned attempt reached the board: %v", flasher.ops)
	}

	res, err := NewAttempt(page.Current).RunGuardedFlash(ctx, flasher, WriteGuard{Allowed: true, DefaultMode: ModeNewBoard}, testFlashSet(), PlanOptions{NVS: nvs}, ModeNewBoard, true, nil)
	if !errors.Is(err, ErrAttemptAbandoned) || res.Verified {
		t.Fatalf("RunGuardedFlash on a stale attempt: verified=%v err=%v", res.Verified, err)
	}
	if len(flasher.ops) != 0 {
		t.Fatalf("RunGuardedFlash on a stale attempt reached the board: %v", flasher.ops)
	}
}

// attemptPlainFlasher is a SerialFlasher without the byte-progress methods, so
// the gate's fallback delegation is the path under test.
type attemptPlainFlasher struct {
	inner *FakeSerialFlasher
	calls []string
}

func (p *attemptPlainFlasher) Chip(ctx context.Context) (string, error) {
	p.calls = append(p.calls, "chip")
	return p.inner.Chip(ctx)
}

func (p *attemptPlainFlasher) FlashSize(ctx context.Context) (string, error) {
	p.calls = append(p.calls, "flashsize")
	return p.inner.FlashSize(ctx)
}

func (p *attemptPlainFlasher) MAC(ctx context.Context) (string, error) {
	p.calls = append(p.calls, "mac")
	return p.inner.MAC(ctx)
}

func (p *attemptPlainFlasher) Read(ctx context.Context, address, length uint32) ([]byte, error) {
	p.calls = append(p.calls, "read")
	return p.inner.Read(ctx, address, length)
}

func (p *attemptPlainFlasher) Write(ctx context.Context, address uint32, data []byte) error {
	p.calls = append(p.calls, "write")
	return p.inner.Write(ctx, address, data)
}

func (p *attemptPlainFlasher) EraseAll(ctx context.Context) error {
	p.calls = append(p.calls, "erase")
	return p.inner.EraseAll(ctx)
}

func (p *attemptPlainFlasher) Verify(ctx context.Context) error {
	p.calls = append(p.calls, "verify")
	return p.inner.Verify(ctx)
}

// TestGatedFlasherFallbackRefusesStaleCalls covers the non-progress delegation:
// a live attempt forwards every call, and a stale attempt forwards none.
func TestGatedFlasherFallbackRefusesStaleCalls(t *testing.T) {
	nvs := boardWithIdentity(t)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	ctx := context.Background()
	newPlain := func() *attemptPlainFlasher {
		return &attemptPlainFlasher{inner: &FakeSerialFlasher{
			ChipValue: "esp32", FlashSizeValue: "4MB", MACValue: "AA:BB:CC:DD:EE:FF",
			Memory: guardTestBoardMemory(t, nvs, blankIdentity),
		}}
	}

	page := &attemptPage{}
	live := newPlain()
	gated := NewAttempt(page.Current).Flasher(live)
	byteFlasher, ok := gated.(ByteProgressFlasher)
	if !ok {
		t.Fatal("gated flasher does not keep the byte-progress interface")
	}
	if _, err := byteFlasher.ReadWithProgress(ctx, 0, 4, nil); err != nil {
		t.Fatalf("live ReadWithProgress: %v", err)
	}
	if err := byteFlasher.WriteWithProgress(ctx, 0, []byte{1}, nil); err != nil {
		t.Fatalf("live WriteWithProgress: %v", err)
	}
	if err := byteFlasher.VerifyWithProgress(ctx, nil); err != nil {
		t.Fatalf("live VerifyWithProgress: %v", err)
	}
	if got := strings.Join(live.calls, ","); got != "read,write,verify" {
		t.Fatalf("live calls = %q, want read,write,verify", got)
	}

	page.abandoned = true
	stale := newPlain()
	staleGated := NewAttempt(page.Current).Flasher(stale).(ByteProgressFlasher)
	if _, err := staleGated.ReadWithProgress(ctx, 0, 4, nil); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("stale ReadWithProgress: err = %v, want ErrAttemptAbandoned", err)
	}
	if err := staleGated.WriteWithProgress(ctx, 0, []byte{1}, nil); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("stale WriteWithProgress: err = %v, want ErrAttemptAbandoned", err)
	}
	if err := staleGated.VerifyWithProgress(ctx, nil); !errors.Is(err, ErrAttemptAbandoned) {
		t.Errorf("stale VerifyWithProgress: err = %v, want ErrAttemptAbandoned", err)
	}
	if len(stale.calls) != 0 {
		t.Fatalf("stale attempt reached the plain flasher: %v", stale.calls)
	}
}

// TestLiveAttemptStillFlashesAndVerifies is the control: with the page still
// on the attempt, the gated flow writes, verifies and reports success.
func TestLiveAttemptStillFlashesAndVerifies(t *testing.T) {
	nvs := boardWithIdentity(t)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	page := &attemptPage{}
	flasher := newAttemptTestFlasher(t, page, nvs, blankIdentity)
	res, err := attemptTestWriteFlow(context.Background(), page, NewAttempt(page.Current), flasher, &attemptTestChecker{page: page}, "", ModeRoutine)
	if err != nil {
		t.Fatalf("live attempt: %v", err)
	}
	if !res.Verified || res.Message != SuccessMessage {
		t.Fatalf("live attempt not verified: %+v", res)
	}
	if len(flasher.late) != 0 {
		t.Fatalf("live attempt recorded late calls: %v", flasher.late)
	}
	if !strings.Contains(strings.Join(flasher.ops, ","), "verify") {
		t.Fatalf("live attempt never verified: %v", flasher.ops)
	}
}
