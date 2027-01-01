package browserflash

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

// StickerInput is what the page knows about a connected board when it decides
// whether to show the stored sticker password.
type StickerInput struct {
	// BoardReadErr is non-nil when the identity partition could not be read.
	BoardReadErr error
	Board        Board
	// Check is LeafLab's CheckBrowserFlashBoard answer; CheckErr is non-nil when it failed.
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
// Stub: the decision rules are implemented in the implementation phase.
func DecideSticker(in StickerInput) StickerView {
	_ = in
	return StickerView{Reason: StickerReasonCheckFailed}
}
