package browserflash

import "context"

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

// ReadStickerBoard reads only the connected board's identity partition and parses it.
func ReadStickerBoard(ctx context.Context, flasher SerialFlasher) (Board, error) {
	identity, err := readBoardPartition(ctx, flasher, IdentityPartitionOffset, IdentityPartitionSize, "identity")
	if err != nil {
		return Board{}, err
	}
	return ParseBoard(nil, identity)
}
