package browserflash

import (
	"context"
	"errors"
)

// ErrAttemptAbandoned is returned for any board operation from a flash attempt
// the page has given up on.
var ErrAttemptAbandoned = errors.New("browserflash: the flash attempt was abandoned")

// Attempt is one connect, check or flash run. Current reports whether the page
// still owns the run. Once it does not, the run must not touch the board. A nil
// Current means the attempt is always current.
type Attempt struct {
	current func() bool
}

// NewAttempt binds an attempt to the page's notion of the current run.
func NewAttempt(current func() bool) Attempt {
	return Attempt{current: current}
}

// Current reports whether the page still owns this attempt.
func (a Attempt) Current() bool {
	return a.current == nil || a.current()
}

// Check returns ErrAttemptAbandoned once the attempt is stale. Flows call it
// after every await and before any write.
func (a Attempt) Check() error {
	if !a.Current() {
		return ErrAttemptAbandoned
	}
	return nil
}

// Flasher wraps flasher so every call made after the attempt is abandoned
// returns ErrAttemptAbandoned without reaching flasher.
func (a Attempt) Flasher(flasher SerialFlasher) SerialFlasher {
	if flasher == nil {
		return nil
	}
	return gatedFlasher{attempt: a, inner: flasher}
}

// RunGuardedFlash is RunGuardedFlashWithProgress over this attempt's gated
// flasher. It writes nothing when the attempt is already stale.
func (a Attempt) RunGuardedFlash(ctx context.Context, flasher SerialFlasher, guard WriteGuard, flashSet FlashSet, opts PlanOptions, mode Mode, confirmed bool, report ProgressReporter) (WriteResult, error) {
	if err := a.Check(); err != nil {
		return WriteResult{}, err
	}
	return RunGuardedFlashWithProgress(ctx, a.Flasher(flasher), guard, flashSet, opts, mode, confirmed, report)
}

// gatedFlasher checks its attempt before each board call. It keeps the
// byte-progress interface so the write and read paths still report progress.
type gatedFlasher struct {
	attempt Attempt
	inner   SerialFlasher
}

func (g gatedFlasher) Chip(ctx context.Context) (string, error) {
	if err := g.attempt.Check(); err != nil {
		return "", err
	}
	return g.inner.Chip(ctx)
}

func (g gatedFlasher) FlashSize(ctx context.Context) (string, error) {
	if err := g.attempt.Check(); err != nil {
		return "", err
	}
	return g.inner.FlashSize(ctx)
}

func (g gatedFlasher) MAC(ctx context.Context) (string, error) {
	if err := g.attempt.Check(); err != nil {
		return "", err
	}
	return g.inner.MAC(ctx)
}

func (g gatedFlasher) Read(ctx context.Context, address, length uint32) ([]byte, error) {
	if err := g.attempt.Check(); err != nil {
		return nil, err
	}
	return g.inner.Read(ctx, address, length)
}

func (g gatedFlasher) Write(ctx context.Context, address uint32, data []byte) error {
	if err := g.attempt.Check(); err != nil {
		return err
	}
	return g.inner.Write(ctx, address, data)
}

func (g gatedFlasher) EraseAll(ctx context.Context) error {
	if err := g.attempt.Check(); err != nil {
		return err
	}
	return g.inner.EraseAll(ctx)
}

func (g gatedFlasher) Verify(ctx context.Context) error {
	if err := g.attempt.Check(); err != nil {
		return err
	}
	return g.inner.Verify(ctx)
}

func (g gatedFlasher) ReadWithProgress(ctx context.Context, address, length uint32, onBytes ByteCallback) ([]byte, error) {
	if err := g.attempt.Check(); err != nil {
		return nil, err
	}
	if bp, ok := g.inner.(ByteProgressFlasher); ok {
		return bp.ReadWithProgress(ctx, address, length, onBytes)
	}
	return g.inner.Read(ctx, address, length)
}

func (g gatedFlasher) WriteWithProgress(ctx context.Context, address uint32, data []byte, onBytes ByteCallback) error {
	if err := g.attempt.Check(); err != nil {
		return err
	}
	if bp, ok := g.inner.(ByteProgressFlasher); ok {
		return bp.WriteWithProgress(ctx, address, data, onBytes)
	}
	return g.inner.Write(ctx, address, data)
}

func (g gatedFlasher) VerifyWithProgress(ctx context.Context, onBytes ByteCallback) error {
	if err := g.attempt.Check(); err != nil {
		return err
	}
	if bp, ok := g.inner.(ByteProgressFlasher); ok {
		return bp.VerifyWithProgress(ctx, onBytes)
	}
	return g.inner.Verify(ctx)
}

var _ ByteProgressFlasher = gatedFlasher{}
