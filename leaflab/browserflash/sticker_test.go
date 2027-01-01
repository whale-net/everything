package browserflash

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

const stickerTestPassword = "ABCD123456"

func stickerTestBoard() Board {
	return Board{HasIdentity: true, HasStickerPassword: true, StickerPassword: stickerTestPassword}
}

func TestDecideStickerOwnershipCases(t *testing.T) {
	cases := []struct {
		name       string
		ownership  BoardOwnership
		wantShow   bool
		wantReason StickerReason
	}{
		{"new board", OwnershipNone, true, StickerReasonShown},
		{"unowned", OwnershipUnowned, true, StickerReasonShown},
		{"caller owns", OwnershipCaller, true, StickerReasonShown},
		{"other owner", OwnershipOther, false, StickerReasonOwnedByOther},
		{"unspecified", OwnershipUnspecified, false, StickerReasonUnspecified},
		{"empty ownership", "", false, StickerReasonUnspecified},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := DecideSticker(StickerInput{Board: stickerTestBoard(), Check: BoardCheck{Ownership: tc.ownership}})
			if view.Show != tc.wantShow {
				t.Fatalf("Show = %v, want %v", view.Show, tc.wantShow)
			}
			if view.Reason != tc.wantReason {
				t.Fatalf("Reason = %q, want %q", view.Reason, tc.wantReason)
			}
			if tc.wantShow && view.Password != stickerTestPassword {
				t.Fatalf("Password = %q, want the board's password", view.Password)
			}
			if !tc.wantShow {
				if view.Password != "" {
					t.Fatal("withheld view carries a password")
				}
				if view.Message == "" || view.WhatToTry == "" {
					t.Fatal("withheld view must say why and what to try")
				}
				if view.Message == OwnedByOtherMessage {
					t.Fatal("withheld view reuses the nothing-was-written message")
				}
			}
		})
	}
}

func TestDecideStickerCheckFailureWithholds(t *testing.T) {
	view := DecideSticker(StickerInput{
		Board:    stickerTestBoard(),
		Check:    BoardCheck{Ownership: OwnershipNone},
		CheckErr: errors.New("lookup failed"),
	})
	if view.Show || view.Password != "" {
		t.Fatal("a failed /flash/board check must withhold the password")
	}
	if view.Reason != StickerReasonCheckFailed {
		t.Fatalf("Reason = %q, want %q", view.Reason, StickerReasonCheckFailed)
	}
}

func TestDecideStickerReadFailureWithholds(t *testing.T) {
	view := DecideSticker(StickerInput{BoardReadErr: errors.New("serial read failed"), Check: BoardCheck{Ownership: OwnershipNone}})
	if view.Show || view.Reason != StickerReasonBoardReadFailed {
		t.Fatalf("view = %+v, want withheld board_read_failed", view)
	}
}

func TestDecideStickerNoIdentityWithholds(t *testing.T) {
	view := DecideSticker(StickerInput{Board: Board{}, Check: BoardCheck{Ownership: OwnershipNone}})
	if view.Show || view.Reason != StickerReasonNoIdentity {
		t.Fatalf("view = %+v, want withheld no_identity", view)
	}
}

func TestStickerPasswordRoundTripsThroughIdentityPartition(t *testing.T) {
	img, err := NewIdentityImage()
	if err != nil {
		t.Fatal(err)
	}
	flasher := guardTestFlasherFor(t, nil, img.Image)
	board, err := ReadStickerBoard(context.Background(), flasher)
	if err != nil {
		t.Fatalf("ReadStickerBoard: %v", err)
	}
	if board.StickerPassword != img.StickerPassword {
		t.Fatalf("read back %q, want %q", board.StickerPassword, img.StickerPassword)
	}
	view := DecideSticker(StickerInput{Board: board, Check: BoardCheck{Ownership: OwnershipNone}})
	if !view.Show || view.Password != img.StickerPassword {
		t.Fatalf("new-board view = %+v, want the generated password shown", view)
	}
}

func TestStickerUnparseableIdentityWithholds(t *testing.T) {
	garbage := bytes.Repeat([]byte{0x5A}, IdentityPartitionSize)
	flasher := guardTestFlasherFor(t, nil, garbage)
	board, err := ReadStickerBoard(context.Background(), flasher)
	view := DecideSticker(StickerInput{Board: board, BoardReadErr: err, Check: BoardCheck{Ownership: OwnershipNone}})
	if view.Show || view.Password != "" {
		t.Fatalf("unparseable identity must not show a password: %+v", view)
	}
}

func TestStickerErasedIdentityWithholds(t *testing.T) {
	erased := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	flasher := guardTestFlasherFor(t, nil, erased)
	board, err := ReadStickerBoard(context.Background(), flasher)
	view := DecideSticker(StickerInput{Board: board, BoardReadErr: err, Check: BoardCheck{Ownership: OwnershipNone}})
	if view.Show || view.Password != "" {
		t.Fatalf("erased identity must not show a password: %+v", view)
	}
}

func TestStickerDoesNotNeedAReleaseOrChip(t *testing.T) {
	img, err := NewIdentityImage()
	if err != nil {
		t.Fatal(err)
	}
	flasher := guardTestFlasherFor(t, nil, img.Image)
	flasher.ChipValue = "esp8266"
	board, err := ReadStickerBoard(context.Background(), flasher)
	if err != nil {
		t.Fatalf("ReadStickerBoard with an incompatible chip: %v", err)
	}
	view := DecideSticker(StickerInput{Board: board, Check: BoardCheck{Ownership: OwnershipUnowned}})
	if !view.Show {
		t.Fatal("an incompatible chip or missing release must not hide the stored password")
	}
}

func TestStickerWithheldTextNeverCarriesPassword(t *testing.T) {
	views := []StickerView{
		DecideSticker(StickerInput{Board: stickerTestBoard(), Check: BoardCheck{Ownership: OwnershipOther}}),
		DecideSticker(StickerInput{Board: stickerTestBoard(), Check: BoardCheck{Ownership: OwnershipUnspecified}}),
		DecideSticker(StickerInput{Board: stickerTestBoard(), CheckErr: errors.New("x")}),
	}
	for _, v := range views {
		if strings.Contains(v.Message+v.WhatToTry, stickerTestPassword) {
			t.Fatalf("withheld text leaks the password: %+v", v)
		}
	}
}

const stickerFileTestDeviceID = "leaflab-a4cf12f0e9b1"

func TestBuildStickerFileNamesFileAfterDeviceID(t *testing.T) {
	file, err := BuildStickerFile(stickerFileTestDeviceID, stickerTestPassword)
	if err != nil {
		t.Fatal(err)
	}
	if want := stickerFileTestDeviceID + "-sticker-password.txt"; file.Name != want {
		t.Fatalf("Name = %q, want %q", file.Name, want)
	}
}

func TestBuildStickerFileHoldsBoardPasswordAndPurpose(t *testing.T) {
	file, err := BuildStickerFile(stickerFileTestDeviceID, stickerTestPassword)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Board: " + stickerFileTestDeviceID,
		"Hotspot name: " + stickerFileTestDeviceID,
		"Sticker password: " + stickerTestPassword,
		"What it is for:",
	} {
		if !strings.Contains(file.Content, want) {
			t.Fatalf("content missing %q:\n%s", want, file.Content)
		}
	}
}

func TestBuildStickerFileRefusesMissingDeviceIDOrPassword(t *testing.T) {
	if _, err := BuildStickerFile("", stickerTestPassword); err == nil {
		t.Fatal("empty device ID must be refused")
	}
	if _, err := BuildStickerFile(stickerFileTestDeviceID, ""); err == nil {
		t.Fatal("empty password must be refused")
	}
}

func TestStickerFileNameKeepsOnlyDownloadSafeCharacters(t *testing.T) {
	got := stickerFileNameFor("leaflab/../a b?.txt")
	if want := "leaflab----a-b--txt-sticker-password.txt"; got != want {
		t.Fatalf("stickerFileNameFor = %q, want %q", got, want)
	}
}

// The erase hook must fire on the erase step and on nothing else, before the
// erase runs, and must still pass every update on to the page's reporter.
func TestOnEraseStartFiresOnlyOnEraseStep(t *testing.T) {
	var downstream progressTestLog
	erases := 0
	seenAtErase := -1
	report := OnEraseStart(func(p Progress) {
		downstream = append(downstream, p)
		if p.Step == StepErase {
			seenAtErase = erases
		}
	}, func() { erases++ })

	sequence := []Progress{
		{Step: StepConnect},
		{Step: StepCheckBoard},
		{Step: StepErase},
		{Step: StepWrite, Done: 10, Total: 20},
		{Step: StepVerify, Done: 20, Total: 40},
		{Step: StepRestart},
	}
	for _, p := range sequence {
		report.report(p)
	}
	if erases != 1 {
		t.Fatalf("erase hook fired %d times, want exactly 1", erases)
	}
	if seenAtErase != 1 {
		t.Fatalf("erase hook had fired %d times when the page saw the erase update, want 1 (hook runs first)", seenAtErase)
	}
	if len(downstream) != len(sequence) {
		t.Fatalf("page received %d updates, want %d: %+v", len(downstream), len(sequence), downstream)
	}
	for i := range sequence {
		if downstream[i] != sequence[i] {
			t.Fatalf("update %d = %+v, want %+v", i, downstream[i], sequence[i])
		}
	}
}

func TestOnEraseStartNeverFiresWithoutAnErase(t *testing.T) {
	fired := false
	report := OnEraseStart(nil, func() { fired = true })
	for _, step := range []FlowStep{StepConnect, StepCheckBoard, StepDownloadRelease, StepEnrolmentCode, StepWrite, StepVerify, StepRestart, StepCheckIn} {
		report.report(Progress{Step: step})
	}
	if fired {
		t.Fatal("erase hook fired for a step that does not erase the board")
	}
}

func TestOnEraseStartNilReporterAndHookAreSafe(t *testing.T) {
	OnEraseStart(nil, nil).report(Progress{Step: StepErase})

	called := false
	OnEraseStart(nil, func() { called = true }).report(Progress{Step: StepErase})
	if !called {
		t.Fatal("erase hook not called when there is no page reporter")
	}
}

// A re-enrol the owner has not confirmed is refused before any board call, so the
// old sticker password must stay on the page and the board must not be erased.
func TestUnconfirmedReenrolDoesNotFireEraseHook(t *testing.T) {
	nvs := boardWithIdentity(t)
	old, err := NewIdentityImage()
	if err != nil {
		t.Fatal(err)
	}
	f := guardTestFlasherFor(t, nvs, old.Image)
	guard := WriteGuard{Allowed: true, Existing: true, DefaultMode: ModeRoutine, DisplayName: "Kitchen"}
	fired := false
	report := OnEraseStart(nil, func() { fired = true })

	res, err := RunGuardedFlashWithProgress(context.Background(), f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeReenrol, false, report)
	if err == nil || res.Verified {
		t.Fatalf("unconfirmed re-enrol ran: err=%v res=%+v", err, res)
	}
	if fired || f.erases != 0 {
		t.Fatalf("unconfirmed re-enrol erased the board: hook=%v erases=%d", fired, f.erases)
	}
	if pw, ok, err := ReadStickerPassword(context.Background(), f); err != nil || !ok || pw != old.StickerPassword {
		t.Fatalf("old sticker password changed by a refused re-enrol: %q, %v, %v", pw, ok, err)
	}
}

func TestRefusedGuardReenrolDoesNotFireEraseHook(t *testing.T) {
	nvs := boardWithIdentity(t)
	old, err := NewIdentityImage()
	if err != nil {
		t.Fatal(err)
	}
	f := guardTestFlasherFor(t, nvs, old.Image)
	guard := WriteGuard{Allowed: false, Existing: true, DefaultMode: ModeRoutine, Message: CannotTellMessage}
	fired := false
	report := OnEraseStart(nil, func() { fired = true })

	if _, err := RunGuardedFlashWithProgress(context.Background(), f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeReenrol, true, report); err == nil {
		t.Fatal("guard-refused re-enrol did not return an error")
	}
	if fired || f.erases != 0 {
		t.Fatalf("guard-refused re-enrol erased the board: hook=%v erases=%d", fired, f.erases)
	}
}

// A re-enrol that fails before the erase, here an identity image of the wrong size,
// never reaches the erase, so the hook must not fire and the password stays.
func TestReenrolPlanFailureBeforeEraseDoesNotFireEraseHook(t *testing.T) {
	nvs := boardWithIdentity(t)
	old, err := NewIdentityImage()
	if err != nil {
		t.Fatal(err)
	}
	f := guardTestFlasherFor(t, nvs, old.Image)
	guard := WriteGuard{Allowed: true, Existing: true, DefaultMode: ModeRoutine, DisplayName: "Kitchen"}
	fired := false
	report := OnEraseStart(nil, func() { fired = true })

	opts := PlanOptions{NVS: nvs, Identity: []byte{1, 2, 3}}
	if _, err := RunGuardedFlashWithProgress(context.Background(), f, guard, testFlashSet(), opts, ModeReenrol, true, report); err == nil {
		t.Fatal("re-enrol with a malformed identity did not fail")
	}
	if fired || f.erases != 0 {
		t.Fatalf("plan failure reached the erase: hook=%v erases=%d", fired, f.erases)
	}
	if pw, ok, err := ReadStickerPassword(context.Background(), f); err != nil || !ok || pw != old.StickerPassword {
		t.Fatalf("old sticker password lost before any erase: %q, %v, %v", pw, ok, err)
	}
}

// A confirmed re-enrol fires the hook once, while the board still holds the
// old identity, then writes the new identity and its password.
func TestConfirmedReenrolFiresEraseHookBeforeErase(t *testing.T) {
	nvs := boardWithIdentity(t)
	old, err := NewIdentityImage()
	if err != nil {
		t.Fatal(err)
	}
	f := guardTestFlasherFor(t, nvs, old.Image)
	guard := WriteGuard{Allowed: true, Existing: true, DefaultMode: ModeRoutine, DisplayName: "Kitchen"}
	fires := 0
	erasesAtFire := -1
	report := OnEraseStart(nil, func() {
		fires++
		erasesAtFire = f.erases
	})

	res, err := RunGuardedFlashWithProgress(context.Background(), f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeReenrol, true, report)
	if err != nil || !res.Verified || !res.StickerPasswordAvailable {
		t.Fatalf("confirmed re-enrol: err=%v res=%+v", err, res)
	}
	if fires != 1 {
		t.Fatalf("erase hook fired %d times, want 1", fires)
	}
	if erasesAtFire != 0 {
		t.Fatalf("erase hook ran after the erase (erases=%d), want before it", erasesAtFire)
	}
	if res.StickerPassword == old.StickerPassword {
		t.Fatal("re-enrol reused the destroyed sticker password")
	}
	pw, ok, err := ReadStickerPassword(context.Background(), f)
	if err != nil || !ok || pw != res.StickerPassword {
		t.Fatalf("board password after re-enrol = %q, %v, %v; want the new %q", pw, ok, err, res.StickerPassword)
	}
}

// A re-enrol that erases and then fails writing the identity leaves the board
// with no sticker password, so a reconnect withholds it with the no-identity reason.
func TestReenrolFailedAfterEraseLeavesNoOldPassword(t *testing.T) {
	nvs := boardWithIdentity(t)
	old, err := NewIdentityImage()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	guard := WriteGuard{Allowed: true, Existing: true, DefaultMode: ModeRoutine, DisplayName: "Kitchen"}

	reference := guardTestFlasherFor(t, nvs, old.Image)
	if _, err := RunGuardedFlash(ctx, reference, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeReenrol, true); err != nil {
		t.Fatalf("reference re-enrol: %v", err)
	}
	last := reference.writes[len(reference.writes)-1]
	if last.offset != IdentityPartitionOffset {
		t.Fatalf("last re-enrol write at 0x%x, want the identity partition", last.offset)
	}

	f := guardTestFlasherFor(t, nvs, old.Image)
	f.failWriteAt = len(reference.writes)
	fired := false
	res, err := RunGuardedFlashWithProgress(ctx, f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeReenrol, true, OnEraseStart(nil, func() { fired = true }))
	if err != nil {
		t.Fatalf("failed re-enrol returned an error instead of a result: %v", err)
	}
	if res.Verified || !fired {
		t.Fatalf("failed re-enrol: verified=%v hook=%v, want unverified with the erase hook fired", res.Verified, fired)
	}

	board, parseErr := ParseConnectedBoard(ctx, f)
	view := DecideSticker(StickerInput{Board: board, BoardReadErr: parseErr, Check: BoardCheck{Ownership: OwnershipNone}})
	if view.Show || view.Password != "" {
		t.Fatalf("board after failed re-enrol still shows a password: %+v", view)
	}
	if view.Reason != StickerReasonNoIdentity && view.Reason != StickerReasonBoardReadFailed {
		t.Fatalf("withheld reason = %q, want no_identity or board_read_failed", view.Reason)
	}
	if strings.Contains(view.Message+view.WhatToTry, old.StickerPassword) {
		t.Fatal("withheld text leaks the destroyed password")
	}
	if pw, ok, _ := ReadStickerPassword(ctx, f); ok && pw == old.StickerPassword {
		t.Fatal("destroyed sticker password is still stored on the board")
	}
}

// A new-board flash that fails after its identity write keeps the new password
// through a retry, so the page must not drop it just because a write failed.
func TestNewBoardFailureAndRetryKeepsNewPasswordWithoutErase(t *testing.T) {
	nvs := boardWithIdentity(t)
	blank := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	guard := WriteGuard{Allowed: true, Existing: false, DefaultMode: ModeNewBoard, DisplayName: "Fresh board"}
	ctx := context.Background()

	f := guardTestFlasherFor(t, nvs, blank)
	f.failWriteAt = 2
	fired := false
	first, err := RunGuardedFlashWithProgress(ctx, f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeNewBoard, true, OnEraseStart(nil, func() { fired = true }))
	if err != nil {
		t.Fatalf("first flash: %v", err)
	}
	if fired || f.erases != 0 {
		t.Fatalf("new-board flash erased the board: hook=%v erases=%d", fired, f.erases)
	}
	if first.Verified || !first.StickerPasswordAvailable || first.StickerPassword == "" {
		t.Fatalf("failed new-board flash = %+v, want its new password available", first)
	}

	f.failWriteAt = 0
	retry, err := RunGuardedFlash(ctx, f, guard, testFlashSet(), PlanOptions{NVS: nvs}, ModeNewBoard, true)
	if err != nil || !retry.Verified {
		t.Fatalf("retry: err=%v res=%+v", err, retry)
	}
	if retry.StickerPassword != first.StickerPassword {
		t.Fatalf("retry password %q != first %q", retry.StickerPassword, first.StickerPassword)
	}
}
