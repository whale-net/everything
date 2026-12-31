package main

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configpb "github.com/whale-net/everything/firmware/proto/config"
)

type pendingListRepo struct {
	stubRepo
	listed chan time.Duration
}

func (r *pendingListRepo) ListBoardsAwaitingAnswer(ctx context.Context, window time.Duration) ([]PendingBoard, error) {
	select {
	case r.listed <- window:
	case <-ctx.Done():
	}
	return nil, nil
}

func TestRunPendingResend_RepeatsUntilCancelled(t *testing.T) {
	repo := &pendingListRepo{listed: make(chan time.Duration)}
	h := NewMessageHandler(slog.Default(), repo, NewSensorCache(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.RunPendingResend(ctx, time.Millisecond)
	}()

	for range 3 {
		select {
		case window := <-repo.listed:
			assert.Equal(t, onlineWindow, window)
		case <-time.After(5 * time.Second):
			t.Fatal("boards awaiting an answer were not listed again")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not stop on cancel")
	}
}

// retiredLastSensorRepo is a connected board whose only sensor was retired and
// which has not answered the empty config.
type retiredLastSensorRepo struct{ stubRepo }

func (r *retiredLastSensorRepo) ListBoardsAwaitingAnswer(context.Context, time.Duration) ([]PendingBoard, error) {
	return []PendingBoard{{BoardID: 1, DeviceID: "retired-board"}}, nil
}

func (r *retiredLastSensorRepo) GetLatestSentConfig(context.Context, int64) (*SentConfig, error) {
	return &SentConfig{Config: &configpb.DeviceConfig{DeviceId: "retired-board", Version: 7}}, nil
}

// On the production interval, an unanswered empty config goes out within a
// minute and then no more than once a minute.
func TestRunPendingResend_SendsAnEmptyConfigWithinAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pub := &autoPublishRecorder{}
		h := NewMessageHandler(slog.Default(), &retiredLastSensorRepo{}, NewSensorCache(), pub)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.RunPendingResend(ctx, pendingResendInterval)
		}()

		time.Sleep(time.Minute)
		synctest.Wait()
		require.Len(t, pub.sent, 1)
		assert.Empty(t, pub.sent[0].GetSensors())
		assert.Equal(t, uint64(7), pub.sent[0].GetVersion())

		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Len(t, pub.sent, 61)

		cancel()
		<-done
	})
}

func TestTakePairedSendOnlyMatchesTheOtherConnectMessage(t *testing.T) {
	h := NewMessageHandler(nil, nil, nil, nil)

	h.noteConnectSend(1, connectManifest, 7)
	assert.Zero(t, h.takePairedSend(2, connectReport), "another board")
	assert.Equal(t, uint64(7), h.takePairedSend(1, connectReport))
	assert.Zero(t, h.takePairedSend(1, connectReport), "a send pairs once")

	h.noteConnectSend(1, connectReport, 8)
	assert.Zero(t, h.takePairedSend(1, connectReport), "a repeated message is a new connect")

	h.noteConnectSend(1, connectManifest, 9)
	h.connectSends[1] = connectSend{from: connectManifest, version: 9, at: time.Now().Add(-connectPairWindow - time.Second)}
	assert.Zero(t, h.takePairedSend(1, connectReport), "too old to be the same connect")
}
