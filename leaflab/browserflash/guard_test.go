package browserflash

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// guardTestFlasher extends the in-memory flasher with write-failure injection,
// erase tracking, and a record of every write address.
type guardTestFlasher struct {
	FakeSerialFlasher
	failWriteAt    int // 1-based write call that fails; 0 disables
	writeCalls     int
	erases         int
	writes         []guardTestWrite
	corruptRead    bool
	failVerify     bool
	readErr        bool
	verifySeen     bool
	eraseShouldNot bool
}

type guardTestWrite struct {
	offset uint32
	length int
}

func (f *guardTestFlasher) Write(ctx context.Context, address uint32, data []byte) error {
	f.writeCalls++
	f.writes = append(f.writes, guardTestWrite{offset: address, length: len(data)})
	if f.failWriteAt == f.writeCalls {
		return errors.New("injected write failure")
	}
	return f.FakeSerialFlasher.Write(ctx, address, data)
}

func (f *guardTestFlasher) Read(ctx context.Context, address, length uint32) ([]byte, error) {
	if f.readErr {
		return nil, errors.New("injected read failure")
	}
	out, err := f.FakeSerialFlasher.Read(ctx, address, length)
	if err != nil {
		return nil, err
	}
	if f.corruptRead && len(out) > 0 && (address == 0x1000 || address == 0x8000 || address == 0x10000 || address == 0xe000) {
		out[0] ^= 0xFF
	}
	return out, nil
}

func (f *guardTestFlasher) EraseAll(ctx context.Context) error {
	f.erases++
	if f.eraseShouldNot {
		return errors.New("unexpected erase all")
	}
	return f.FakeSerialFlasher.EraseAll(ctx)
}

func (f *guardTestFlasher) Verify(context.Context) error {
	f.verifySeen = true
	if f.failVerify {
		return errors.New("injected verify failure")
	}
	return nil
}

func guardTestBoardMemory(t *testing.T, nvs, identity []byte) []byte {
	t.Helper()
	mem := bytes.Repeat([]byte{0xFF}, IdentityPartitionOffset+IdentityPartitionSize)
	copy(mem[NVSPartitionOffset:], nvs)
	copy(mem[IdentityPartitionOffset:], identity)
	return mem
}

func guardTestFlasherFor(t *testing.T, nvs, identity []byte) *guardTestFlasher {
	t.Helper()
	return &guardTestFlasher{FakeSerialFlasher: FakeSerialFlasher{
		ChipValue:      "esp32",
		FlashSizeValue: "4MB",
		MACValue:       "AA:BB:CC:DD:EE:FF",
		Memory:         guardTestBoardMemory(t, nvs, identity),
	}}
}

type guardTestChecker struct {
	check BoardCheck
	err   error
	calls int
}

func (c *guardTestChecker) CheckBoard(context.Context, string) (BoardCheck, error) {
	c.calls++
	if c.err != nil {
		return BoardCheck{}, c.err
	}
	return c.check, nil
}

func TestGuardRefusalsWriteNothing(t *testing.T) {
	blankNVS := bytes.Repeat([]byte{0xFF}, NVSPartitionSize)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	context := context.Background()

	cases := []struct {
		name    string
		setup   func(t *testing.T) (*guardTestFlasher, BoardChecker)
		refusal GuardRefusal
	}{
		{
			name: "owned by another user",
			setup: func(t *testing.T) (*guardTestFlasher, BoardChecker) {
				f := guardTestFlasherFor(t, blankNVS, blankIdentity)
				return f, &guardTestChecker{check: BoardCheck{
					Known: true, Ownership: OwnershipOther, DisplayName: "Other's board",
				}}
			},
			refusal: GuardRefusedOwnedByOther,
		},
		{
			name: "board read fails",
			setup: func(t *testing.T) (*guardTestFlasher, BoardChecker) {
				f := guardTestFlasherFor(t, blankNVS, blankIdentity)
				f.readErr = true
				return f, &guardTestChecker{check: BoardCheck{Known: true, Ownership: OwnershipCaller}}
			},
			refusal: GuardRefusedCannotTell,
		},
		{
			name: "identity partition unreadable",
			setup: func(t *testing.T) (*guardTestFlasher, BoardChecker) {
				f := guardTestFlasherFor(t, blankNVS, blankIdentity)
				f.Memory = f.Memory[:IdentityPartitionOffset+100]
				return f, &guardTestChecker{check: BoardCheck{Known: true, Ownership: OwnershipCaller}}
			},
			refusal: GuardRefusedCannotTell,
		},
		{
			name: "leaf lab check fails",
			setup: func(t *testing.T) (*guardTestFlasher, BoardChecker) {
				f := guardTestFlasherFor(t, blankNVS, blankIdentity)
				return f, &guardTestChecker{err: errors.New("server unavailable")}
			},
			refusal: GuardRefusedCannotTell,
		},
		{
			name: "no board checker",
			setup: func(t *testing.T) (*guardTestFlasher, BoardChecker) {
				f := guardTestFlasherFor(t, blankNVS, blankIdentity)
				return f, nil
			},
			refusal: GuardRefusedCannotTell,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, checker := tc.setup(t)
			guard, err := CheckWriteGuard(context, f, checker, "leaflab-aabbccddeeff")
			if err != nil {
				t.Fatalf("CheckWriteGuard returned error: %v", err)
			}
			if guard.Allowed {
				t.Fatalf("guard.Allowed = true, want refusal %q", tc.refusal)
			}
			if guard.Refusal != tc.refusal {
				t.Fatalf("refusal = %q, want %q", guard.Refusal, tc.refusal)
			}
			if strings.TrimSpace(guard.Message) == "" {
				t.Fatal("refusal has no explanation message")
			}
			if tc.refusal == GuardRefusedOwnedByOther {
				for _, want := range []string{"re-pair code", "hotspot portal", "current owner"} {
					if !strings.Contains(guard.Message, want) {
						t.Errorf("owned-by-other message %q does not mention %q", guard.Message, want)
					}
				}
			}

			for _, mode := range []Mode{ModeRoutine, ModeReenrol, ModeNewBoard, ""} {
				res, err := RunGuardedFlash(context, f, guard, testFlashSet(), PlanOptions{}, mode, true)
				if err == nil {
					t.Errorf("mode %q: RunGuardedFlash allowed a refused board", mode)
				}
				if res.Verified {
					t.Errorf("mode %q: refused flash reported verified", mode)
				}
				if f.writeCalls != 0 || len(f.writes) != 0 {
					t.Errorf("mode %q: refusal wrote %d segments", mode, len(f.writes))
				}
				if f.erases != 0 {
					t.Errorf("mode %q: refusal erased the board", mode)
				}
			}
		})
	}
}

func TestWriteGuardExistingAndDefaults(t *testing.T) {
	blankNVS := bytes.Repeat([]byte{0xFF}, NVSPartitionSize)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	ctx := context.Background()

	t.Run("existing in LeafLab defaults to routine", func(t *testing.T) {
		f := guardTestFlasherFor(t, blankNVS, blankIdentity)
		checker := &guardTestChecker{check: BoardCheck{Known: true, Ownership: OwnershipCaller, DisplayName: "Greenhouse board"}}
		guard, err := CheckWriteGuard(ctx, f, checker, "leaflab-aabbccddeeff")
		if err != nil {
			t.Fatalf("CheckWriteGuard: %v", err)
		}
		if !guard.Allowed || !guard.Existing {
			t.Fatalf("guard = %+v, want allowed existing", guard)
		}
		if guard.DefaultMode != ModeRoutine {
			t.Fatalf("DefaultMode = %q, want %q", guard.DefaultMode, ModeRoutine)
		}
		if guard.DefaultMode == ModeReenrol {
			t.Fatal("re-enrol must never be the default")
		}
	})

	t.Run("board carrying identity defaults to routine", func(t *testing.T) {
		f := guardTestFlasherFor(t, boardWithIdentity(t), blankIdentity)
		checker := &guardTestChecker{check: BoardCheck{Known: false, Ownership: OwnershipNone}}
		guard, err := CheckWriteGuard(ctx, f, checker, "leaflab-aabbccddeeff")
		if err != nil {
			t.Fatalf("CheckWriteGuard: %v", err)
		}
		if !guard.Allowed || !guard.Existing {
			t.Fatalf("guard = %+v, want allowed existing", guard)
		}
		if guard.DefaultMode != ModeRoutine {
			t.Fatalf("DefaultMode = %q, want %q", guard.DefaultMode, ModeRoutine)
		}
	})

	t.Run("no identity and unknown is a new board", func(t *testing.T) {
		f := guardTestFlasherFor(t, blankNVS, blankIdentity)
		checker := &guardTestChecker{check: BoardCheck{Known: false, Ownership: OwnershipNone}}
		guard, err := CheckWriteGuard(ctx, f, checker, "leaflab-aabbccddeeff")
		if err != nil {
			t.Fatalf("CheckWriteGuard: %v", err)
		}
		if !guard.Allowed || guard.Existing {
			t.Fatalf("guard = %+v, want allowed non-existing", guard)
		}
		if guard.DefaultMode != ModeNewBoard {
			t.Fatalf("DefaultMode = %q, want %q", guard.DefaultMode, ModeNewBoard)
		}
	})
}

func TestGuardConfirmations(t *testing.T) {
	guard := WriteGuard{Existing: true, DisplayName: "Kitchen board"}
	routine := RoutineConfirmation(guard)
	if routine.Mode != ModeRoutine || !routine.Required {
		t.Fatalf("routine confirmation = %+v", routine)
	}
	if routine.BoardName != "Kitchen board" {
		t.Fatalf("routine BoardName = %q, want Kitchen board", routine.BoardName)
	}
	if len(routine.Kept) == 0 || len(routine.Replaced) == 0 {
		t.Fatalf("routine confirmation must list kept and replaced items: %+v", routine)
	}
	for _, want := range []string{"Device credential", "Anti-rollback mark", "Sticker password", "Pushed sensor config", "Dev-update mode"} {
		found := false
		for _, item := range routine.Kept {
			if strings.Contains(item, want) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("routine kept items %v do not contain %q", routine.Kept, want)
		}
	}

	reenrol := ReenrolConfirmation(guard)
	if reenrol.Mode != ModeReenrol || !reenrol.Required || !reenrol.Destructive {
		t.Fatalf("reenrol confirmation = %+v", reenrol)
	}
	if reenrol.Statement == routine.Statement {
		t.Fatal("re-enrol confirmation must be distinct from the routine one")
	}
	if reenrol.BoardName != "Kitchen board" {
		t.Fatalf("reenrol BoardName = %q, want Kitchen board", reenrol.BoardName)
	}
	for _, want := range []string{"Device credential", "Anti-rollback mark", "Sticker password", "stored settings"} {
		found := false
		for _, item := range reenrol.Destroyed {
			if strings.Contains(item, want) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("reenrol destroyed items %v do not contain %q", reenrol.Destroyed, want)
		}
	}
	if strings.Contains(strings.ToLower(reenrol.Statement), "routine") {
		t.Errorf("reenrol statement should not read like a routine confirmation: %q", reenrol.Statement)
	}
}

func TestRoutineFlashNeverWritesIdentityOrErasesAll(t *testing.T) {
	nvs := boardWithIdentity(t)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	f := guardTestFlasherFor(t, nvs, blankIdentity)
	guard := WriteGuard{Allowed: true, Existing: true, DefaultMode: ModeRoutine, DisplayName: "Board"}
	ctx := context.Background()

	if _, err := RunGuardedFlash(ctx, f, guard, testFlashSet(), PlanOptions{
		NVS:      nvs,
		Settings: Changes{"wifi_ssid": strPtr("NewNet")},
	}, ModeRoutine, false); err == nil {
		t.Fatal("ordinary routine flash ran without the danger-zone confirmation")
	}
	if len(f.writes) != 0 || f.erases != 0 {
		t.Fatalf("unconfirmed routine flash wrote/erased: writes=%d erases=%d", len(f.writes), f.erases)
	}

	res, err := RunGuardedFlash(ctx, f, guard, testFlashSet(), PlanOptions{
		NVS:      nvs,
		Settings: Changes{"wifi_ssid": strPtr("NewNet")},
	}, ModeRoutine, true)
	if err != nil {
		t.Fatalf("RunGuardedFlash routine: %v", err)
	}
	if !res.Verified {
		t.Fatalf("routine flash not verified: %+v", res)
	}
	if f.erases != 0 {
		t.Fatalf("routine re-flash erased all %d times", f.erases)
	}
	if len(f.writes) < 4 {
		t.Fatalf("routine flash wrote %d segments, want firmware + settings", len(f.writes))
	}
	for _, w := range f.writes {
		end := w.offset + uint32(w.length)
		if w.offset < IdentityPartitionOffset+IdentityPartitionSize && end > IdentityPartitionOffset {
			t.Fatalf("routine flash wrote identity partition at 0x%x length %d", w.offset, w.length)
		}
	}
	if !bytes.Equal(f.Memory[IdentityPartitionOffset:IdentityPartitionOffset+IdentityPartitionSize], blankIdentity) {
		t.Fatal("routine flash modified the identity partition")
	}
	after, err := ParseConnectedBoard(ctx, f)
	if err != nil {
		t.Fatalf("ParseConnectedBoard after routine: %v", err)
	}
	if !after.HasCredential || !after.HasAntiRollbackMark {
		t.Fatalf("routine flash lost identity records: %+v", after)
	}
}

func TestReenrolRequiresDistinctConfirmation(t *testing.T) {
	nvs := boardWithIdentity(t)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	f := guardTestFlasherFor(t, nvs, blankIdentity)
	guard := WriteGuard{Allowed: true, Existing: true, DefaultMode: ModeRoutine, DisplayName: "Board"}
	ctx := context.Background()

	if _, err := RunGuardedFlash(ctx, f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeReenrol, false); err == nil {
		t.Fatal("re-enrol ran without its own danger-zone confirmation")
	}
	if len(f.writes) != 0 || f.erases != 0 {
		t.Fatalf("unconfirmed re-enrol wrote/erased: writes=%d erases=%d", len(f.writes), f.erases)
	}

	res, err := RunGuardedFlash(ctx, f, guard, testFlashSet(), PlanOptions{
		NVS:      nvs,
		Settings: Changes{"wifi_ssid": strPtr("FreshNet")},
	}, ModeReenrol, true)
	if err != nil {
		t.Fatalf("RunGuardedFlash reenrol: %v", err)
	}
	if !res.Verified || !res.StickerPasswordAvailable || res.StickerPassword == "" {
		t.Fatalf("re-enrol result = %+v, want verified with a new sticker password", res)
	}
	if f.erases != 1 {
		t.Fatalf("re-enrol erases = %d, want 1", f.erases)
	}
	idWrites := 0
	for _, w := range f.writes {
		if w.offset == IdentityPartitionOffset {
			idWrites++
		}
	}
	if idWrites != 1 {
		t.Fatalf("re-enrol identity writes = %d, want 1", idWrites)
	}
}

func TestFlashFailureAtEachSegmentThenRetrySucceeds(t *testing.T) {
	nvs := boardWithIdentity(t)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	guard := WriteGuard{Allowed: true, Existing: false, DefaultMode: ModeNewBoard, DisplayName: "Fresh board"}
	ctx := context.Background()

	// Count the segments a fresh new-board flash writes so each one can be
	// failed in turn.
	reference := guardTestFlasherFor(t, nvs, blankIdentity)
	refRes, err := RunGuardedFlash(ctx, reference, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeNewBoard, true)
	if err != nil {
		t.Fatalf("reference flash: %v", err)
	}
	if !refRes.Verified {
		t.Fatalf("reference flash not verified: %+v", refRes)
	}
	totalSegments := len(reference.writes)
	if totalSegments < 5 {
		t.Fatalf("new-board flash wrote %d segments, want firmware + identity", totalSegments)
	}

	for failAt := 1; failAt <= totalSegments; failAt++ {
		failAt := failAt
		t.Run(fmt.Sprintf("segment-%d", failAt), func(t *testing.T) {
			f := guardTestFlasherFor(t, nvs, blankIdentity)
			f.failWriteAt = failAt
			first, err := RunGuardedFlash(ctx, f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeNewBoard, true)
			if err != nil {
				t.Fatalf("failed flash returned error instead of a result: %v", err)
			}
			if first.Verified {
				t.Fatalf("flash failing at segment %d reported verified", failAt)
			}
			if !first.BoardMayNotRun {
				t.Fatalf("failed flash did not warn the board may not run: %+v", first)
			}
			if first.FailedStep != StepWrite {
				t.Fatalf("failed write named step %q, want %q", first.FailedStep, StepWrite)
			}
			if first.Message != WriteFailureReason(StepWrite) {
				t.Fatalf("failure message = %q, want %q", first.Message, WriteFailureReason(StepWrite))
			}
			if first.FailedSegment == "" {
				t.Fatalf("failed flash did not name the failed segment: %+v", first)
			}
			if failAt >= 2 && !first.StickerPasswordAvailable {
				// Identity is the first segment; once it is written, a later
				// failure must still show the sticker password.
				t.Fatalf("failure after identity write lost the sticker password: %+v", first)
			}

			// A retry with the same memory and no injected failure succeeds.
			f.failWriteAt = 0
			retry, err := RunGuardedFlash(ctx, f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeNewBoard, true)
			if err != nil {
				t.Fatalf("retry after segment %d failure: %v", failAt, err)
			}
			if !retry.Verified {
				t.Fatalf("retry after segment %d failure not verified: %+v", failAt, retry)
			}
			if retry.StickerPasswordAvailable && retry.StickerPassword != "" {
				board, err := ParseConnectedBoard(ctx, f)
				if err != nil {
					t.Fatalf("parse board after retry: %v", err)
				}
				if board.StickerPassword != retry.StickerPassword {
					t.Fatalf("retry sticker password %q != identity partition %q", retry.StickerPassword, board.StickerPassword)
				}
			} else {
				t.Fatalf("successful new-board flash did not return the sticker password: %+v", retry)
			}
			if first.StickerPasswordAvailable && retry.StickerPassword != first.StickerPassword {
				t.Fatalf("retry sticker password %q differs from first attempt %q", retry.StickerPassword, first.StickerPassword)
			}
		})
	}
}

func TestStickerPasswordKeptAcrossFailureAndRetry(t *testing.T) {
	nvs := boardWithIdentity(t)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	guard := WriteGuard{Allowed: true, Existing: false, DefaultMode: ModeNewBoard, DisplayName: "Fresh board"}
	ctx := context.Background()

	f := guardTestFlasherFor(t, nvs, blankIdentity)
	f.failWriteAt = 2
	first, err := RunGuardedFlash(ctx, f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeNewBoard, true)
	if err != nil {
		t.Fatalf("first flash: %v", err)
	}
	if first.Verified || !first.StickerPasswordAvailable || first.StickerPassword == "" {
		t.Fatalf("first failed flash result = %+v, want sticker password still available", first)
	}

	reread, ok, err := ReadStickerPassword(ctx, f)
	if err != nil || !ok || reread != first.StickerPassword {
		t.Fatalf("ReadStickerPassword = %q, %v, %v; want %q", reread, ok, err, first.StickerPassword)
	}

	f.failWriteAt = 0
	retry, err := RunGuardedFlash(ctx, f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeNewBoard, true)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if !retry.Verified || !retry.StickerPasswordAvailable {
		t.Fatalf("retry result = %+v, want verified with sticker password", retry)
	}
	if retry.StickerPassword != first.StickerPassword {
		t.Fatalf("retry sticker password %q != first %q", retry.StickerPassword, first.StickerPassword)
	}
}

// TestWriteFailureNamesStepAndReason checks each write-plan failure names its step and a plain reason.
func TestWriteFailureNamesStepAndReason(t *testing.T) {
	nvs := boardWithIdentity(t)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	ctx := context.Background()
	routineGuard := WriteGuard{Allowed: true, Existing: true, DefaultMode: ModeRoutine, DisplayName: "Board"}
	newBoardGuard := WriteGuard{Allowed: true, Existing: false, DefaultMode: ModeNewBoard, DisplayName: "Fresh board"}
	reenrolGuard := WriteGuard{Allowed: true, Existing: true, DefaultMode: ModeRoutine, DisplayName: "Board"}

	cases := []struct {
		name     string
		mode     Mode
		guard    WriteGuard
		inject   func(f *guardTestFlasher)
		wantStep FlowStep
	}{
		{"erase fails", ModeReenrol, reenrolGuard, func(f *guardTestFlasher) { f.eraseShouldNot = true }, StepErase},
		{"write fails", ModeNewBoard, newBoardGuard, func(f *guardTestFlasher) { f.failWriteAt = 1 }, StepWrite},
		{"read-back differs", ModeRoutine, routineGuard, func(f *guardTestFlasher) { f.corruptRead = true }, StepVerify},
		{"read-back errors", ModeRoutine, routineGuard, func(f *guardTestFlasher) { f.readErr = true }, StepVerify},
		{"final verify fails", ModeRoutine, routineGuard, func(f *guardTestFlasher) { f.failVerify = true }, StepVerify},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			f := guardTestFlasherFor(t, nvs, blankIdentity)
			tc.inject(f)
			res, err := RunGuardedFlash(ctx, f, tc.guard, testFlashSet(), PlanOptions{NVS: nvs}, tc.mode, true)
			if err != nil {
				t.Fatalf("RunGuardedFlash: %v", err)
			}
			if res.Verified || !res.BoardMayNotRun {
				t.Fatalf("failed write result = %+v, want unverified and board may not run", res)
			}
			if res.FailedStep != tc.wantStep {
				t.Fatalf("FailedStep = %q, want %q", res.FailedStep, tc.wantStep)
			}
			if res.Message != WriteFailureReason(tc.wantStep) {
				t.Fatalf("Message = %q, want %q", res.Message, WriteFailureReason(tc.wantStep))
			}
			if res.Detail == "" {
				t.Fatal("failed write kept no technical detail for the console")
			}
			for _, leak := range []string{"browserflash:", "injected", "0x"} {
				if strings.Contains(res.Message, leak) {
					t.Fatalf("page message %q leaks technical text %q", res.Message, leak)
				}
			}
			if tc.wantStep == StepErase && (len(f.writes) != 0 || f.erases != 1) {
				t.Fatalf("erase failure wrote %d segments after %d erases; want no writes", len(f.writes), f.erases)
			}
		})
	}
}

func TestSuccessOnlyAfterEveryWrittenPartVerifies(t *testing.T) {
	nvs := boardWithIdentity(t)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	guard := WriteGuard{Allowed: true, Existing: true, DefaultMode: ModeRoutine, DisplayName: "Board"}
	ctx := context.Background()

	t.Run("read back mismatch fails", func(t *testing.T) {
		f := guardTestFlasherFor(t, nvs, blankIdentity)
		f.corruptRead = true
		res, err := RunGuardedFlash(ctx, f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeRoutine, true)
		if err != nil {
			t.Fatalf("RunGuardedFlash: %v", err)
		}
		if res.Verified {
			t.Fatalf("flash with corrupted read-back reported verified: %+v", res)
		}
		if !res.BoardMayNotRun || res.FailedSegment == "" {
			t.Fatalf("mismatch result = %+v, want board-may-not-run and failed segment", res)
		}
	})

	t.Run("verify error fails", func(t *testing.T) {
		f := guardTestFlasherFor(t, nvs, blankIdentity)
		f.failVerify = true
		res, err := RunGuardedFlash(ctx, f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeRoutine, true)
		if err != nil {
			t.Fatalf("RunGuardedFlash: %v", err)
		}
		if res.Verified || !res.BoardMayNotRun {
			t.Fatalf("verify failure result = %+v", res)
		}
		if !f.verifySeen {
			t.Fatal("Verify was never called")
		}
	})

	t.Run("clean flash verifies every written part", func(t *testing.T) {
		f := guardTestFlasherFor(t, nvs, blankIdentity)
		res, err := RunGuardedFlash(ctx, f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeRoutine, true)
		if err != nil {
			t.Fatalf("RunGuardedFlash: %v", err)
		}
		if !res.Verified || res.Message != SuccessMessage {
			t.Fatalf("clean flash result = %+v", res)
		}
		if !f.verifySeen {
			t.Fatal("Verify was never called")
		}
	})
}

func TestIdentityImageDiscardedOnlyAfterVerifiedEnrolment(t *testing.T) {
	cases := []struct {
		name     string
		mode     Mode
		verified bool
		want     bool
	}{
		{"verified new board drops the image", ModeNewBoard, true, true},
		{"verified re-enrol drops the image", ModeReenrol, true, true},
		{"failed new board keeps the image for retry", ModeNewBoard, false, false},
		{"failed re-enrol keeps the image for retry", ModeReenrol, false, false},
		{"verified routine keeps the image", ModeRoutine, true, false},
		{"failed routine keeps the image", ModeRoutine, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DiscardsIdentityAfterWrite(tc.mode, tc.verified); got != tc.want {
				t.Fatalf("DiscardsIdentityAfterWrite(%s, %v) = %v, want %v", tc.mode, tc.verified, got, tc.want)
			}
		})
	}
}

// TestPreWriteFailureNamesCheckStepAndWritesNothing checks a failure before any erase or write names the check step, says nothing was written, and never says the board may not run.
func TestPreWriteFailureNamesCheckStepAndWritesNothing(t *testing.T) {
	nvs := boardWithIdentity(t)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	routineGuard := WriteGuard{Allowed: true, Existing: true, DefaultMode: ModeRoutine, DisplayName: "Board"}
	ctx := context.Background()

	fullNVS := func(t *testing.T) []byte {
		t.Helper()
		var records []nvsRecord
		for i := 0; i < 190; i++ {
			key := fmt.Sprintf("k%03d", i)
			u, err := strEntries(1, key, "v")
			if err != nil {
				t.Fatalf("strEntries: %v", err)
			}
			records = append(records, nvsRecord{ns: 1, key: key, entries: u})
		}
		board, err := buildNVS(map[int]string{1: "creds"}, records)
		if err != nil {
			t.Fatalf("buildNVS: %v", err)
		}
		return board
	}
	shortFlashSet := testFlashSet()
	shortFlashSet.Parts = shortFlashSet.Parts[:1]

	cases := []struct {
		name     string
		nvs      []byte
		set      FlashSet
		settings Changes
		wantErr  error
		wantText string
	}{
		{"over-long value", nvs, testFlashSet(), Changes{KeyWiFiPassword: strPtr(strings.Repeat("p", 5000))}, ErrInvalidNVS, "could not be prepared"},
		{"settings storage full", fullNVS(t), testFlashSet(), Changes{"new_key": strPtr("x")}, ErrNoSpace, "settings storage is full"},
		{"flash set missing a part", nvs, shortFlashSet, Changes{KeyAPIHost: strPtr("h")}, nil, "could not be prepared"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			f := guardTestFlasherFor(t, nvs, blankIdentity)
			res, err := RunGuardedFlash(ctx, f, routineGuard, tc.set, PlanOptions{NVS: tc.nvs, Settings: tc.settings}, ModeRoutine, true)
			if err == nil {
				t.Fatal("RunGuardedFlash returned no error for a pre-write failure")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if !res.NothingWritten || res.Verified || res.BoardMayNotRun {
				t.Fatalf("result = %+v, want nothing written and not verified", res)
			}
			if res.FailedStep != StepCheckBoard {
				t.Fatalf("FailedStep = %q, want %q", res.FailedStep, StepCheckBoard)
			}
			if !strings.Contains(res.Message, tc.wantText) || !strings.Contains(res.Message, "nothing was written") {
				t.Fatalf("Message = %q, want it to say %q and that nothing was written", res.Message, tc.wantText)
			}
			if res.Message == FailureMessage || strings.Contains(res.Message, "may not run") {
				t.Fatalf("Message = %q claims the board may not run", res.Message)
			}
			if res.Outcome.Step != StepCheckBoard || !res.Outcome.SafeToUnplug || strings.Contains(res.Outcome.WhatToTry, "cable") {
				t.Fatalf("Outcome = %+v, want check-step ending, safe to unplug, no cable advice", res.Outcome)
			}
			if res.Detail == "" {
				t.Fatal("pre-write failure kept no technical detail for the console")
			}
			if len(f.writes) != 0 || f.erases != 0 {
				t.Fatalf("pre-write failure touched the board: %d writes, %d erases", len(f.writes), f.erases)
			}
		})
	}

	t.Run("settings storage full tells the owner to re-enrol", func(t *testing.T) {
		res := PreWriteOutcome(ErrNoSpace)
		if !strings.Contains(res.WhatToTry, "Re-enrol from scratch") || res.Retry {
			t.Fatalf("no-space outcome = %+v, want re-enrol advice and no retry", res)
		}
	})
}
