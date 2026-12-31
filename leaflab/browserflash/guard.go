package browserflash

import (
	"context"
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
	// StickerPasswordPrompt tells the user to record the password while it is
	// shown, since LeafLab cannot show it again.
	StickerPasswordPrompt = "Record this sticker password now; LeafLab cannot show it again."
	// FailureMessage is shown after a failed or interrupted write.
	FailureMessage = "The flash did not finish, so the board may not run. Repeat the whole flash flow to try again."
)

// WriteGuard is the result of inspecting a connected board before any write.
type WriteGuard struct {
	Allowed bool
	Refusal GuardRefusal
	Message string

	Existing    bool
	Board       Board
	Ownership   BoardOwnership
	DisplayName string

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
	Message                  string
}

var errGuardNotImplemented = fmt.Errorf("browserflash: guarded flash flow not implemented")

// ReadBoardPartitions reads the connected board's default NVS (0x9000/0x5000)
// and identity partition (0x3D0000/0x20000).
func ReadBoardPartitions(ctx context.Context, flasher SerialFlasher) (nvs, identity []byte, err error) {
	return nil, nil, errGuardNotImplemented
}

// ParseConnectedBoard reads and parses the connected board's NVS and identity
// partitions.
func ParseConnectedBoard(ctx context.Context, flasher SerialFlasher) (Board, error) {
	return Board{}, errGuardNotImplemented
}

// ReadStickerPassword re-reads the sticker password from the board's identity
// partition, as needed when retrying a flash.
func ReadStickerPassword(ctx context.Context, flasher SerialFlasher) (string, bool, error) {
	return "", false, errGuardNotImplemented
}

// CheckWriteGuard reads the board and asks LeafLab about it. Any read or check
// failure, and a board owned by another user, refuses every flash mode.
func CheckWriteGuard(ctx context.Context, flasher SerialFlasher, checker BoardChecker, deviceID string) (WriteGuard, error) {
	return WriteGuard{}, errGuardNotImplemented
}

// RoutineConfirmation builds the danger-zone confirmation for a routine
// re-flash, naming the board and what is kept and replaced.
func RoutineConfirmation(guard WriteGuard) Confirmation {
	return Confirmation{Mode: ModeRoutine}
}

// ReenrolConfirmation builds the distinct destructive confirmation for
// re-enrolling from scratch.
func ReenrolConfirmation(guard WriteGuard) Confirmation {
	return Confirmation{Mode: ModeReenrol, Destructive: true}
}

// RoutineKeptItems lists what a routine re-flash leaves unchanged.
func RoutineKeptItems() []string { return nil }

// RoutineReplacedItems lists what a routine re-flash replaces.
func RoutineReplacedItems() []string { return nil }

// ReenrolDestroyedItems lists what re-enrolling from scratch destroys.
func ReenrolDestroyedItems() []string { return nil }

// WritePlanToBoard erases all when the plan asks, writes every segment, and
// verifies everything written before reporting success.
func WritePlanToBoard(ctx context.Context, flasher SerialFlasher, plan WritePlan) error {
	return errGuardNotImplemented
}

// RunGuardedFlash executes one guarded flash after the guard allowed the
// chosen mode and the user completed the matching confirmation.
func RunGuardedFlash(ctx context.Context, flasher SerialFlasher, guard WriteGuard, flashSet FlashSet, opts PlanOptions, mode Mode, confirmed bool) (WriteResult, error) {
	return WriteResult{}, errGuardNotImplemented
}
