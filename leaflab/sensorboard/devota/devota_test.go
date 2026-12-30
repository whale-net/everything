package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeEnv struct {
	now       time.Time
	calls     []string
	offer     Offer
	uploaded  []byte
	statuses  []Status
	i         int
	uploadErr error
}

func (f *fakeEnv) steps() Steps {
	return Steps{
		BuildAndSign: func(context.Context, int64) ([]byte, error) {
			f.calls = append(f.calls, "build")
			return append(make([]byte, envelopeHeaderSize), "img"...), nil
		},
		RequestUpload: func(_ context.Context, build, size int64) (string, error) {
			f.calls = append(f.calls, "request-upload")
			return "https://example.invalid/put?sig=x", nil
		},
		PutImage: func(_ context.Context, _ string, img []byte) error {
			f.calls = append(f.calls, "put")
			f.uploaded = img
			return f.uploadErr
		},
		QueueOffer: func(_ context.Context, o Offer) error { f.calls = append(f.calls, "queue"); f.offer = o; return nil },
		Status: func(context.Context) (Status, error) {
			s := f.statuses[min(f.i, len(f.statuses)-1)]
			f.i++
			return s, nil
		},
		Now:   func() time.Time { return f.now },
		Sleep: func(d time.Duration) { f.now = f.now.Add(d) },
	}
}

func opts(buf *bytes.Buffer) Options {
	return Options{DeviceID: "leaflab-aa", Build: 7, GitCommit: "abc123-dirty", PollInterval: time.Second, Timeout: time.Minute, Out: buf}
}

func TestRunAppliedAfterStaleReports(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	f := &fakeEnv{now: t0, statuses: []Status{
		{Reported: true, RunningBuild: 3, Result: "applied", ReportedAt: t0.Add(-time.Hour)},
		{Reported: true, RunningBuild: 7, Result: "applied", ReportedAt: t0.Add(5 * time.Second)},
	}}
	var buf bytes.Buffer
	require.NoError(t, Run(context.Background(), f.steps(), opts(&buf)))
	assert.Equal(t, []string{"build", "request-upload", "put", "queue"}, f.calls)
	assert.Len(t, f.uploaded, envelopeHeaderSize+3, "the whole signed file is uploaded")
	assert.Len(t, f.offer.SHA256, 64)
	// Size and digest describe the firmware, without the signed header.
	assert.EqualValues(t, 3, f.offer.Size)
	sum := sha256.Sum256([]byte("img"))
	assert.Equal(t, hex.EncodeToString(sum[:]), f.offer.SHA256)
	assert.Equal(t, "abc123-dirty", f.offer.GitCommit)
	assert.Contains(t, buf.String(), "running build: 7")
	assert.Contains(t, buf.String(), "update result: applied")
}

func TestRunReportsRejection(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	f := &fakeEnv{now: t0, statuses: []Status{{Reported: true, RunningBuild: 3, Result: "rejected", Reason: "bad signature", ReportedAt: t0.Add(time.Second)}}}
	var buf bytes.Buffer
	err := Run(context.Background(), f.steps(), opts(&buf))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad signature")
}

func TestRunTimesOut(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	f := &fakeEnv{now: t0, statuses: []Status{{Reported: true, RunningBuild: 3, Result: "applied", ReportedAt: t0.Add(-time.Hour)}}}
	var buf bytes.Buffer
	err := Run(context.Background(), f.steps(), opts(&buf))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")
}

func TestRunStopsOnUploadError(t *testing.T) {
	f := &fakeEnv{now: time.Unix(1, 0), uploadErr: errors.New("connection reset")}
	var buf bytes.Buffer
	err := Run(context.Background(), f.steps(), opts(&buf))
	require.Error(t, err)
	assert.NotContains(t, f.calls, "queue")
}

func TestOutcomeRequiresApplied(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	at := t0.Add(time.Second)
	done, ok := Outcome(Status{Reported: true, RunningBuild: 7, Result: "", ReportedAt: at}, 7, t0)
	assert.False(t, done)
	assert.False(t, ok)
	done, ok = Outcome(Status{Reported: true, RunningBuild: 7, Result: "applied", ReportedAt: at}, 7, t0)
	assert.True(t, done)
	assert.True(t, ok)
	done, ok = Outcome(Status{Reported: true, RunningBuild: 6, Result: "applied", ReportedAt: at}, 7, t0)
	assert.False(t, done)
	assert.False(t, ok)
}

func TestResolveEnvironment_DevDefaultsToTLSAPIWithToken(t *testing.T) {
	env, err := resolveEnvironment("dev")
	require.NoError(t, err)
	assert.Equal(t, "dev-api.leaflab.whalenet.dev:443", env.apiHost)
	assert.Equal(t, "oidc", env.authMode)

	local, err := resolveEnvironment("local")
	require.NoError(t, err)
	assert.Equal(t, "localhost:50051", local.apiHost)
	assert.Equal(t, "none", local.authMode)

	_, err = resolveEnvironment("prod")
	assert.Error(t, err)
}
