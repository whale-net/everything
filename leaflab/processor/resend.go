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
	// connectPairWindow bounds how far apart one connect's manifest and
	// firmware report are handled.
	connectPairWindow = 30 * time.Second
)

// connectMessage is one of the two messages a board publishes on connect.
type connectMessage int

const (
	connectManifest connectMessage = iota + 1
	connectReport
)

// connectSend is a config sent in answer to one of a connect's messages.
type connectSend struct {
	from    connectMessage
	version uint64
	at      time.Time
}

// noteConnectSend records that answering msg sent version; 0 means no send.
func (h *MessageHandler) noteConnectSend(boardID int64, msg connectMessage, version uint64) {
	if version == 0 {
		return
	}
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	h.connectSends[boardID] = connectSend{from: msg, version: version, at: time.Now()}
}

// takePairedSend returns the version the other connect message just sent, or 0.
// The record is dropped either way: a second message of the same kind is a new
// connect, so an unanswered config goes out again.
func (h *MessageHandler) takePairedSend(boardID int64, msg connectMessage) uint64 {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	last, ok := h.connectSends[boardID]
	delete(h.connectSends, boardID)
	if !ok || last.from == msg || time.Since(last.at) > connectPairWindow {
		return 0
	}
	return last.version
}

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
		if _, err := h.resendConfigIfDiverged(boardCtx, b.DeviceID, b.BoardID, nil, 0); err != nil {
			h.logger.Error("failed to resend pending changes", "device_id", b.DeviceID, "err", err)
		}
		cancel()
	}
}
