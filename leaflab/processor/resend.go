package main

import (
	"context"
	"time"
)

const (
	// pendingResendInterval bounds how often an unanswered owner change is sent
	// again to an online board.
	pendingResendInterval = time.Minute
	// onlineWindow matches the API's "reporting" threshold.
	onlineWindow = 10 * time.Minute
)

// PendingBoard is a board with an owner change awaiting its answer.
type PendingBoard struct {
	BoardID  int64
	DeviceID string
}

// RunPendingResend calls ResendPendingChanges until ctx is done.
func (h *MessageHandler) RunPendingResend(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.ResendPendingChanges(ctx)
		}
	}
}

// ResendPendingChanges sends every online board with an unanswered owner change
// what is wanted of it now, so a config the board missed reaches it without a
// power cycle.
func (h *MessageHandler) ResendPendingChanges(ctx context.Context) {
	boards, err := h.repo.ListBoardsAwaitingAnswer(ctx, onlineWindow)
	if err != nil {
		h.logger.Error("failed to list boards awaiting an answer", "err", err)
		return
	}
	for _, b := range boards {
		boardCtx, cancel := context.WithTimeout(ctx, handleTimeout)
		// No reported hash: the board is taken not to hold the wanted config.
		if err := h.resendConfigIfDiverged(boardCtx, b.DeviceID, b.BoardID, nil); err != nil {
			h.logger.Error("failed to resend pending changes", "device_id", b.DeviceID, "err", err)
		}
		cancel()
	}
}
