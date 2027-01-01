package browserflash

import (
	"bytes"
	"context"
	"errors"
	"fmt"
)

// BoardOwnership mirrors the ownership CheckBrowserFlashBoard reports for a
// board's device id.
type BoardOwnership string

const (
	OwnershipUnspecified BoardOwnership = "unspecified"
	OwnershipNone        BoardOwnership = "none"
	OwnershipUnowned     BoardOwnership = "unowned"
	OwnershipCaller      BoardOwnership = "caller"
	OwnershipOther       BoardOwnership = "other"
)

// BoardCheck is what LeafLab reports about a connected board's device id.
type BoardCheck struct {
	Known                             bool
	Ownership                         BoardOwnership
	DisplayName                       string
	HasCurrentOwnerAndValidCredential bool
}

// BoardChecker resolves a device id with LeafLab's CheckBrowserFlashBoard.
type BoardChecker interface {
	CheckBoard(ctx context.Context, deviceID string) (BoardCheck, error)
}

// GuardRefusal explains why the flash flow will not write to the board.
type GuardRefusal string

const (
	GuardAllowed             GuardRefusal = ""
	GuardRefusedOwnedByOther GuardRefusal = "owned_by_other"
	GuardRefusedCannotTell   GuardRefusal = "cannot_tell"
)

const (
	// OwnedByOtherMessage is shown when another LeafLab user owns the board.
	OwnedByOtherMessage = "This board belongs to another LeafLab user, so nothing was written to it. Ownership transfers with a re-pair code from the current owner, entered through the board's hotspot portal."
	// CannotTellMessage is shown when the board's identity or LeafLab's
	// board record cannot be read, so nothing may be written.
	CannotTellMessage = "LeafLab could not tell whether this board is existing, so nothing was written to it."
	// StickerPasswordPrompt tells the user to record the password now. LeafLab keeps no copy.
	StickerPasswordPrompt = "Record this sticker password now. LeafLab keeps no copy and can show it again only by reading the connected board."
	// FailureMessage is shown after a failed or interrupted write.
	FailureMessage = "The flash did not finish, so the board may not run."
)

const (
	// RoutineStatement is the danger-zone statement for a routine re-flash.
	RoutineStatement = "This routine re-flash replaces the firmware and any provisioning settings you enter or clear, and leaves the board's identity and every other setting unchanged."
	// ReenrolStatement is the distinct danger-zone statement for re-enrolling
	// from scratch.
	ReenrolStatement = "Re-enrolling from scratch erases the whole board before writing firmware and a new identity. The device credential, anti-rollback mark, sticker password and all stored settings are destroyed."
	// SuccessMessage is shown only after every written segment is verified.
	SuccessMessage = "The board was written and every written part was read back and verified."
)

// WriteGuard is the result of inspecting a connected board before any write.
type WriteGuard struct {
	Allowed bool
	Refusal GuardRefusal
	Message string

	Existing                          bool
	Board                             Board
	Ownership                         BoardOwnership
	DisplayName                       string
	HasCurrentOwnerAndValidCredential bool

	// DefaultMode is ModeRoutine for an existing board and ModeNewBoard for
	// a board with no identity. Re-enrol is never the default.
	DefaultMode Mode
}

// Confirmation is the danger-zone copy for one flash mode.
type Confirmation struct {
	Mode        Mode
	Required    bool
	Destructive bool
	BoardName   string
	Statement   string
	Kept        []string
	Replaced    []string
	Destroyed   []string
}

// WriteResult reports the outcome of one guarded write.
type WriteResult struct {
	Verified                 bool
	StickerPassword          string
	StickerPasswordAvailable bool
	BoardMayNotRun           bool
	FailedSegment            string
	// FailedStep is the erase, write or verify step that stopped a failed write,
	// or the check step for a failure found before any erase or write.
	FailedStep FlowStep
	Message    string
	// NothingWritten is set for a failure found before any erase or write.
	NothingWritten bool
	// Outcome is the page ending for a NothingWritten failure.
	Outcome OutcomeReport
	// Detail is the underlying serial error of a failed write.
	Detail string
}

// preWriteFailure reports a failure found before any erase or write, so the board is unchanged.
func preWriteFailure(err error) (WriteResult, error) {
	return WriteResult{
		NothingWritten: true,
		FailedStep:     StepCheckBoard,
		Message:        PreWriteReason(err),
		Outcome:        PreWriteOutcome(err),
		Detail:         err.Error(),
	}, err
}

func readBoardPartition(ctx context.Context, flasher SerialFlasher, offset, size uint32, name string, report ProgressReporter) ([]byte, error) {
	if flasher == nil {
		return nil, fmt.Errorf("browserflash: no serial flasher to read the %s partition", name)
	}
	data, err := readCheckBoardBytes(ctx, flasher, offset, size, report)
	if err != nil {
		return nil, fmt.Errorf("browserflash: read %s partition: %w", name, err)
	}
	if len(data) != int(size) {
		return nil, fmt.Errorf("browserflash: read %d bytes from the %s partition, want %d", len(data), name, size)
	}
	return data, nil
}

// readCheckBoardBytes reads one partition as check-board progress, so a slow
// but advancing read keeps the page's no-progress watchdog from firing.
func readCheckBoardBytes(ctx context.Context, flasher SerialFlasher, offset, size uint32, report ProgressReporter) ([]byte, error) {
	byteFlasher, ok := flasher.(ByteProgressFlasher)
	if !ok {
		report.Step(StepCheckBoard)
		return flasher.Read(ctx, offset, size)
	}
	tracker := newByteTracker(report, StepCheckBoard, int64(size))
	tracker.begin()
	data, err := byteFlasher.ReadWithProgress(ctx, offset, size, tracker.transfer(int64(size)))
	if err != nil {
		return nil, err
	}
	tracker.finish(int64(size))
	return data, nil
}

// ReadBoardPartitions reads the connected board's default NVS (0x9000/0x5000)
// and identity partition (0x3D0000/0x20000).
func ReadBoardPartitions(ctx context.Context, flasher SerialFlasher) (nvs, identity []byte, err error) {
	return ReadBoardPartitionsWithProgress(ctx, flasher, nil)
}

// ReadBoardPartitionsWithProgress is ReadBoardPartitions that reports byte
// progress for each partition read to report.
func ReadBoardPartitionsWithProgress(ctx context.Context, flasher SerialFlasher, report ProgressReporter) (nvs, identity []byte, err error) {
	if nvs, err = readBoardPartition(ctx, flasher, NVSPartitionOffset, NVSPartitionSize, "nvs", report); err != nil {
		return nil, nil, err
	}
	if identity, err = readBoardPartition(ctx, flasher, IdentityPartitionOffset, IdentityPartitionSize, "identity", report); err != nil {
		return nil, nil, err
	}
	return nvs, identity, nil
}

// ParseConnectedBoard reads and parses the connected board's NVS and identity
// partitions.
func ParseConnectedBoard(ctx context.Context, flasher SerialFlasher) (Board, error) {
	return parseConnectedBoard(ctx, flasher, nil)
}

func parseConnectedBoard(ctx context.Context, flasher SerialFlasher, report ProgressReporter) (Board, error) {
	nvs, identity, err := ReadBoardPartitionsWithProgress(ctx, flasher, report)
	if err != nil {
		return Board{}, err
	}
	board, err := ParseBoard(nvs, identity)
	if err != nil {
		return Board{}, fmt.Errorf("browserflash: parse connected board: %w", err)
	}
	return board, nil
}

// ReadStickerPassword re-reads the sticker password from the board's identity
// partition, as needed when retrying a flash.
func ReadStickerPassword(ctx context.Context, flasher SerialFlasher) (string, bool, error) {
	return ReadStickerPasswordWithProgress(ctx, flasher, nil)
}

// ReadStickerPasswordWithProgress is ReadStickerPassword that reports byte
// progress of the identity read to report.
func ReadStickerPasswordWithProgress(ctx context.Context, flasher SerialFlasher, report ProgressReporter) (string, bool, error) {
	identity, err := readBoardPartition(ctx, flasher, IdentityPartitionOffset, IdentityPartitionSize, "identity", report)
	if err != nil {
		return "", false, err
	}
	board, err := ParseBoard(nil, identity)
	if err != nil {
		return "", false, fmt.Errorf("browserflash: parse identity partition: %w", err)
	}
	return board.StickerPassword, board.HasStickerPassword, nil
}

// CheckWriteGuard reads the board and asks LeafLab about it. Any read or check
// failure, and a board owned by another user, refuses every flash mode.
func CheckWriteGuard(ctx context.Context, flasher SerialFlasher, checker BoardChecker, deviceID string) (WriteGuard, error) {
	return CheckWriteGuardWithProgress(ctx, flasher, checker, deviceID, nil)
}

// CheckWriteGuardWithProgress is CheckWriteGuard that reports check-board
// progress for the board reads and the LeafLab lookup to report.
func CheckWriteGuardWithProgress(ctx context.Context, flasher SerialFlasher, checker BoardChecker, deviceID string, report ProgressReporter) (WriteGuard, error) {
	refuseCannotTell := WriteGuard{
		Allowed: false,
		Refusal: GuardRefusedCannotTell,
		Message: CannotTellMessage,
	}

	board, err := parseConnectedBoard(ctx, flasher, report)
	if err != nil {
		return refuseCannotTell, nil
	}
	if checker == nil {
		return refuseCannotTell, nil
	}
	report.Step(StepCheckBoard)
	check, err := checker.CheckBoard(ctx, deviceID)
	if err != nil {
		return refuseCannotTell, nil
	}

	displayName := check.DisplayName
	if displayName == "" {
		displayName = deviceID
	}
	guard := WriteGuard{
		Board:                             board,
		Ownership:                         check.Ownership,
		DisplayName:                       displayName,
		Existing:                          board.HasIdentity || check.Known,
		HasCurrentOwnerAndValidCredential: check.HasCurrentOwnerAndValidCredential,
	}
	if guard.Existing {
		guard.DefaultMode = ModeRoutine
	} else {
		guard.DefaultMode = ModeNewBoard
	}

	if check.Ownership == OwnershipOther {
		guard.Allowed = false
		guard.Refusal = GuardRefusedOwnedByOther
		guard.Message = OwnedByOtherMessage
		return guard, nil
	}

	guard.Allowed = true
	guard.Refusal = GuardAllowed
	guard.Message = ""
	return guard, nil
}

// DiscardsIdentityAfterWrite reports whether a write ends the cached identity image.
// Only a verified new-board or re-enrol ends it; a failed write keeps it for retry.
func DiscardsIdentityAfterWrite(mode Mode, verified bool) bool {
	return verified && (mode == ModeNewBoard || mode == ModeReenrol)
}

// RoutineConfirmation builds the danger-zone confirmation for a routine
// re-flash, naming the board and what is kept and replaced.
func RoutineConfirmation(guard WriteGuard) Confirmation {
	return Confirmation{
		Mode:        ModeRoutine,
		Required:    true,
		Destructive: false,
		BoardName:   guard.boardName(),
		Statement:   RoutineStatement,
		Kept:        RoutineKeptItems(),
		Replaced:    RoutineReplacedItems(),
	}
}

// ReenrolConfirmation builds the distinct destructive confirmation for
// re-enrolling from scratch.
func ReenrolConfirmation(guard WriteGuard) Confirmation {
	return Confirmation{
		Mode:        ModeReenrol,
		Required:    true,
		Destructive: true,
		BoardName:   guard.boardName(),
		Statement:   ReenrolStatement,
		Destroyed:   ReenrolDestroyedItems(),
	}
}

func (g WriteGuard) boardName() string {
	if g.DisplayName != "" {
		return g.DisplayName
	}
	return "this board"
}

// RoutineKeptItems lists what a routine re-flash leaves unchanged.
func RoutineKeptItems() []string {
	return []string{
		"Device credential",
		"Anti-rollback mark",
		"Sticker password",
		"Pushed sensor config",
		"Dev-update mode",
		"Every provisioning setting not entered or cleared",
	}
}

// RoutineReplacedItems lists what a routine re-flash replaces.
func RoutineReplacedItems() []string {
	return []string{
		"Firmware: bootloader, partition table, app and OTA data",
		"Provisioning settings entered or cleared in this flow",
	}
}

// ReenrolDestroyedItems lists what re-enrolling from scratch destroys.
func ReenrolDestroyedItems() []string {
	return []string{
		"Device credential",
		"Anti-rollback mark",
		"Sticker password",
		"All stored settings: pushed sensor config, provisioning settings and dev-update mode",
	}
}

type segmentWriteError struct {
	Name   string
	Offset uint32
	Err    error
}

func (e *segmentWriteError) Error() string {
	return fmt.Sprintf("browserflash: write segment %s at 0x%x: %v", e.Name, e.Offset, e.Err)
}

func (e *segmentWriteError) Unwrap() error { return e.Err }

type segmentVerifyError struct {
	Name   string
	Offset uint32
	Detail string
}

func (e *segmentVerifyError) Error() string {
	return fmt.Sprintf("browserflash: verify segment %s at 0x%x: %s", e.Name, e.Offset, e.Detail)
}

// planStepError tags a write-plan failure with the step that produced it.
type planStepError struct {
	Step FlowStep
	Err  error
}

func (e *planStepError) Error() string { return e.Err.Error() }

func (e *planStepError) Unwrap() error { return e.Err }

// failedStep names the step a write-plan error came from; untagged errors are writes.
func failedStep(err error) FlowStep {
	var ps *planStepError
	if errors.As(err, &ps) {
		return ps.Step
	}
	var sv *segmentVerifyError
	if errors.As(err, &sv) {
		return StepVerify
	}
	return StepWrite
}

// WriteFailureReason names the cause of a failed write step in plain words, without technical detail.
func WriteFailureReason(step FlowStep) string {
	switch step {
	case StepErase:
		return "The board could not be erased completely."
	case StepVerify:
		return "The board could not be read back, or what was read back did not match what was written."
	default:
		return "The firmware could not be sent to the board."
	}
}

func failedSegmentName(err error) string {
	var sw *segmentWriteError
	if errors.As(err, &sw) {
		return sw.Name
	}
	var sv *segmentVerifyError
	if errors.As(err, &sv) {
		return sv.Name
	}
	return ""
}

func writePlanSegments(ctx context.Context, flasher SerialFlasher, plan WritePlan, written func(Segment), report ProgressReporter) error {
	if flasher == nil {
		return &planStepError{Step: StepWrite, Err: fmt.Errorf("browserflash: no serial flasher to write to")}
	}
	byteFlasher, hasBytes := flasher.(ByteProgressFlasher)
	if plan.EraseAll {
		report.Step(StepErase)
		if err := flasher.EraseAll(ctx); err != nil {
			return &planStepError{Step: StepErase, Err: fmt.Errorf("browserflash: erase all: %w", err)}
		}
	}

	size := segmentBytes(plan)
	writes := newByteTracker(report, StepWrite, size)
	writes.begin()
	for _, seg := range plan.Segments {
		if len(seg.Data) == 0 {
			continue
		}
		n := int64(len(seg.Data))
		var err error
		if hasBytes {
			err = byteFlasher.WriteWithProgress(ctx, seg.Offset, seg.Data, writes.transfer(n))
		} else {
			err = flasher.Write(ctx, seg.Offset, seg.Data)
		}
		if err != nil {
			return &segmentWriteError{Name: seg.Name, Offset: seg.Offset, Err: err}
		}
		writes.finish(n)
		if written != nil {
			written(seg)
		}
	}

	// Verification reads every segment back, then the adapter re-reads all of
	// it in Verify; the step's total covers both passes.
	checks := newByteTracker(report, StepVerify, 2*size)
	checks.begin()
	for _, seg := range plan.Segments {
		if len(seg.Data) == 0 {
			continue
		}
		n := int64(len(seg.Data))
		var got []byte
		var err error
		if hasBytes {
			got, err = byteFlasher.ReadWithProgress(ctx, seg.Offset, uint32(n), checks.transfer(n))
		} else {
			got, err = flasher.Read(ctx, seg.Offset, uint32(n))
		}
		if err != nil {
			return &segmentVerifyError{Name: seg.Name, Offset: seg.Offset, Detail: err.Error()}
		}
		if len(got) != len(seg.Data) || !bytes.Equal(got, seg.Data) {
			return &segmentVerifyError{
				Name:   seg.Name,
				Offset: seg.Offset,
				Detail: fmt.Sprintf("read back %d bytes that do not match the written data", len(got)),
			}
		}
		checks.finish(n)
	}
	var verifyErr error
	if hasBytes {
		verifyErr = byteFlasher.VerifyWithProgress(ctx, checks.transfer(size))
	} else {
		verifyErr = flasher.Verify(ctx)
	}
	if verifyErr != nil {
		return &planStepError{Step: StepVerify, Err: fmt.Errorf("browserflash: verify written flash: %w", verifyErr)}
	}
	checks.finish(size)
	return nil
}

// WritePlanToBoard erases all when the plan asks, writes every segment, and
// verifies everything written before reporting success.
func WritePlanToBoard(ctx context.Context, flasher SerialFlasher, plan WritePlan) error {
	return writePlanSegments(ctx, flasher, plan, nil, nil)
}

func stickerPasswordFromIdentity(identity []byte) (string, bool, error) {
	board, err := ParseBoard(nil, identity)
	if err != nil {
		return "", false, err
	}
	return board.StickerPassword, board.HasStickerPassword, nil
}

// RunGuardedFlash executes one guarded flash without progress reporting.
func RunGuardedFlash(ctx context.Context, flasher SerialFlasher, guard WriteGuard, flashSet FlashSet, opts PlanOptions, mode Mode, confirmed bool) (WriteResult, error) {
	return RunGuardedFlashWithProgress(ctx, flasher, guard, flashSet, opts, mode, confirmed, nil)
}

// RunGuardedFlashWithProgress is RunGuardedFlash that also reports step and
// write progress to report.
func RunGuardedFlashWithProgress(ctx context.Context, flasher SerialFlasher, guard WriteGuard, flashSet FlashSet, opts PlanOptions, mode Mode, confirmed bool, report ProgressReporter) (WriteResult, error) {
	if !guard.Allowed {
		msg := guard.Message
		if msg == "" {
			msg = CannotTellMessage
		}
		return WriteResult{Verified: false, Message: msg}, fmt.Errorf("browserflash: write guard refused the flash")
	}

	if mode == "" {
		mode = guard.DefaultMode
	}
	if mode == "" {
		if guard.Existing {
			mode = ModeRoutine
		} else {
			mode = ModeNewBoard
		}
	}

	switch mode {
	case ModeRoutine:
		if guard.Existing && !confirmed {
			return WriteResult{Verified: false, Message: RoutineStatement},
				fmt.Errorf("browserflash: routine re-flash needs the danger-zone confirmation")
		}
	case ModeReenrol:
		if !confirmed {
			return WriteResult{Verified: false, Message: ReenrolStatement},
				fmt.Errorf("browserflash: re-enrolling needs the danger-zone confirmation")
		}
	case ModeNewBoard:
		if guard.Existing {
			return WriteResult{Verified: false, Message: RoutineStatement},
				fmt.Errorf("browserflash: an existing board cannot use the new-board mode")
		}
	default:
		return preWriteFailure(fmt.Errorf("browserflash: unknown mode %q", mode))
	}

	var newStickerPassword string
	if mode == ModeNewBoard || mode == ModeReenrol {
		if len(opts.Identity) == 0 && mode == ModeNewBoard {
			// A retry after the identity was already written keeps that
			// identity and its sticker password.
			if existing, err := readBoardPartition(ctx, flasher, IdentityPartitionOffset, IdentityPartitionSize, "identity", report); err == nil {
				if pw, ok, err := stickerPasswordFromIdentity(existing); err == nil && ok {
					opts.Identity = existing
					newStickerPassword = pw
				}
			}
		}
		if len(opts.Identity) == 0 {
			img, err := NewIdentityImage()
			if err != nil {
				return preWriteFailure(err)
			}
			opts.Identity = img.Image
			newStickerPassword = img.StickerPassword
		} else if newStickerPassword == "" {
			pw, ok, err := stickerPasswordFromIdentity(opts.Identity)
			if err != nil {
				return preWriteFailure(err)
			}
			if ok {
				newStickerPassword = pw
			}
		}
	}

	plan, err := Plan(mode, flashSet, opts)
	if err != nil {
		return preWriteFailure(err)
	}
	if mode == ModeRoutine {
		if plan.EraseAll {
			return preWriteFailure(fmt.Errorf("browserflash: routine re-flash must not erase the whole board"))
		}
		for _, seg := range plan.Segments {
			if seg.Offset < IdentityPartitionOffset+IdentityPartitionSize && seg.Offset+uint32(len(seg.Data)) > IdentityPartitionOffset {
				return preWriteFailure(fmt.Errorf("browserflash: routine re-flash must not write the identity partition"))
			}
		}
	}

	identityWritten := false
	err = writePlanSegments(ctx, flasher, plan, func(seg Segment) {
		if seg.Offset < IdentityPartitionOffset+IdentityPartitionSize && seg.Offset+uint32(len(seg.Data)) > IdentityPartitionOffset {
			identityWritten = true
		}
	}, report)

	result := WriteResult{}
	if err != nil {
		result.Verified = false
		result.BoardMayNotRun = true
		result.FailedSegment = failedSegmentName(err)
		result.FailedStep = failedStep(err)
		result.Message = WriteFailureReason(result.FailedStep)
		result.Detail = err.Error()
		if identityWritten && newStickerPassword != "" {
			result.StickerPassword = newStickerPassword
			result.StickerPasswordAvailable = true
		}
		return result, nil
	}

	result.Verified = true
	result.Message = SuccessMessage
	if identityWritten && newStickerPassword != "" {
		result.StickerPassword = newStickerPassword
		result.StickerPasswordAvailable = true
	}
	return result, nil
}
