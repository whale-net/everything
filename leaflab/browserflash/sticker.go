package browserflash

import (
	"context"
	"errors"
	"strings"
)

// StickerReason explains why the sticker password is or is not shown.
type StickerReason string

const (
	StickerReasonShown           StickerReason = "shown"
	StickerReasonNoIdentity      StickerReason = "no_identity"
	StickerReasonOwnedByOther    StickerReason = "owned_by_other"
	StickerReasonUnspecified     StickerReason = "unspecified_ownership"
	StickerReasonCheckFailed     StickerReason = "check_failed"
	StickerReasonBoardReadFailed StickerReason = "board_read_failed"
)

const (
	stickerNoIdentityMessage = "This board has no sticker password stored, so there is nothing to show."
	stickerNoIdentityTry     = "If the board was never set up, flash it with the new-board option. If it was set up before, re-flash it in routine mode."
	stickerBoardReadMessage  = "LeafLab could not read the sticker password from this board."
	stickerBoardReadTry      = "Reconnect the board over USB and connect again. If it keeps failing, repeat the whole flash."
	stickerCheckFailedMsg    = "LeafLab could not confirm this board's owner, so its sticker password is not shown."
	stickerCheckFailedTry    = "Check that LeafLab is reachable, then connect the board again."
	stickerOwnedByOtherMsg   = "This board is registered to another LeafLab user, so its sticker password is not shown here."
	stickerOwnedByOtherTry   = "Ask the current owner for the sticker password. Ownership moves with a re-pair code from the owner, entered through the board's hotspot portal."
	stickerUnspecifiedMsg    = "LeafLab cannot tell who owns this board, so its sticker password is not shown."
	stickerUnspecifiedTry    = "Connect the board again once LeafLab can read its record. If the problem persists, ask for help with the board's setup."
)

// StickerInput is what the page knows about a connected board when it decides
// whether to show the stored sticker password.
type StickerInput struct {
	// BoardReadErr is non-nil when the identity partition could not be read or parsed.
	BoardReadErr error
	Board        Board
	// Check is LeafLab's CheckBrowserFlashBoard answer; CheckErr is non-nil when the lookup failed.
	Check    BoardCheck
	CheckErr error
}

// StickerView is the decision the JS page renders. Password is set only when Show is true.
type StickerView struct {
	Show      bool
	Password  string
	Reason    StickerReason
	Message   string
	WhatToTry string
}

// DecideSticker decides whether a connected board's stored sticker password may be shown.
// It shows the password for a board with no owner, an unowned board, or one the caller owns.
// Any other ownership, or a failed read or check, withholds it.
func DecideSticker(in StickerInput) StickerView {
	if in.BoardReadErr != nil {
		return StickerView{Reason: StickerReasonBoardReadFailed, Message: stickerBoardReadMessage, WhatToTry: stickerBoardReadTry}
	}
	if !in.Board.HasIdentity || !in.Board.HasStickerPassword || in.Board.StickerPassword == "" {
		return StickerView{Reason: StickerReasonNoIdentity, Message: stickerNoIdentityMessage, WhatToTry: stickerNoIdentityTry}
	}
	if in.CheckErr != nil {
		return StickerView{Reason: StickerReasonCheckFailed, Message: stickerCheckFailedMsg, WhatToTry: stickerCheckFailedTry}
	}
	switch in.Check.Ownership {
	case OwnershipNone, OwnershipUnowned, OwnershipCaller:
		return StickerView{Show: true, Password: in.Board.StickerPassword, Reason: StickerReasonShown}
	case OwnershipOther:
		return StickerView{Reason: StickerReasonOwnedByOther, Message: stickerOwnedByOtherMsg, WhatToTry: stickerOwnedByOtherTry}
	default:
		return StickerView{Reason: StickerReasonUnspecified, Message: stickerUnspecifiedMsg, WhatToTry: stickerUnspecifiedTry}
	}
}

// OnEraseStart forwards progress to report and calls onErase when a write
// begins its whole-board erase, which destroys the board's sticker password.
func OnEraseStart(report ProgressReporter, onErase func()) ProgressReporter {
	return func(p Progress) {
		if p.Step == StepErase && onErase != nil {
			onErase()
		}
		report.report(p)
	}
}

// ReadStickerBoard reads only the connected board's identity partition and parses it.
func ReadStickerBoard(ctx context.Context, flasher SerialFlasher) (Board, error) {
	return ReadStickerBoardWithProgress(ctx, flasher, nil)
}

// ReadStickerBoardWithProgress is ReadStickerBoard that reports byte progress of
// the identity read to report.
func ReadStickerBoardWithProgress(ctx context.Context, flasher SerialFlasher, report ProgressReporter) (Board, error) {
	identity, err := readBoardPartition(ctx, flasher, IdentityPartitionOffset, IdentityPartitionSize, "identity", report)
	if err != nil {
		return Board{}, err
	}
	return ParseBoard(nil, identity)
}

// StickerFile is the text file a board owner saves with the sticker password.
type StickerFile struct {
	Name    string
	Content string
}

// BuildStickerFile names and fills the saved record of a board's sticker password.
// The hotspot name is the device ID, so the record tells the owner which network to join.
func BuildStickerFile(deviceID, password string) (StickerFile, error) {
	if deviceID == "" || password == "" {
		return StickerFile{}, errors.New("a sticker file needs the board's device ID and password")
	}
	var content strings.Builder
	content.WriteString("LeafLab board sticker password\n")
	content.WriteString("\n")
	content.WriteString("Board: " + deviceID + "\n")
	content.WriteString("Hotspot name: " + deviceID + "\n")
	content.WriteString("Sticker password: " + password + "\n")
	content.WriteString("\n")
	content.WriteString("What it is for: a board with no Wi-Fi network stored opens a setup hotspot with the name above. ")
	content.WriteString("Join it with this password to open the board's setup page.\n")
	content.WriteString("LeafLab keeps no copy of this password. Keep this file somewhere safe.\n")
	return StickerFile{Name: stickerFileNameFor(deviceID), Content: content.String()}, nil
}

// stickerFileNameFor keeps only characters that are safe in a download name.
func stickerFileNameFor(deviceID string) string {
	var name strings.Builder
	for _, r := range deviceID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			name.WriteRune(r)
		default:
			name.WriteRune('-')
		}
	}
	return name.String() + "-sticker-password.txt"
}
