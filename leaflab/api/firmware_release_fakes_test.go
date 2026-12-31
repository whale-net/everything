// Fakes and signing helpers shared by the firmware release tests in both the
// api_test and api_integration_test targets.
package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"log/slog"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/grpcauth"
)

const fwrelMarker = "fwrel-marker"

func fwrelKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return k
}

// fwrelHeader is the set of envelope fields a test can vary.
type fwrelHeader struct {
	build   uint32
	channel byte
	target  string
}

// fwrelSign builds a signed envelope as firmware/ota/envelope.h lays it out.
func fwrelSign(t *testing.T, key *ecdsa.PrivateKey, h fwrelHeader, payload []byte) []byte {
	t.Helper()
	hdr := make([]byte, envelopeHeaderSize)
	copy(hdr, "LOTA")
	hdr[4], hdr[5] = 1, h.channel
	binary.LittleEndian.PutUint32(hdr[8:], h.build)
	binary.LittleEndian.PutUint32(hdr[12:], uint32(len(payload)))
	sum := sha256.Sum256(payload)
	copy(hdr[16:48], sum[:])
	copy(hdr[48:80], h.target)
	digest := sha256.Sum256(hdr[:envelopeSignedLen])
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	require.NoError(t, err)
	hdr[envelopeSignedLen] = byte(len(sig))
	copy(hdr[envelopeSignedLen+1:], sig)
	return append(hdr, payload...)
}

func fwrelSHA(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// fwrelRecord is an App Registry record consistent with image.
func fwrelRecord(build int64, image []byte) registryFirmware {
	return registryFirmware{
		ArtifactID:        "artifact-" + fwrelSHA(image)[:12],
		BuildNumber:       build,
		Channel:           "prod",
		GitCommit:         "abc123",
		HardwareTarget:    "esp32",
		TrustAnchorMarker: fwrelMarker,
		ImageSHA256:       fwrelSHA(image),
		Image:             image,
	}
}

// fwrelImage is a valid signed build and its registry record.
func fwrelImage(t *testing.T, key *ecdsa.PrivateKey, build int64) registryFirmware {
	t.Helper()
	payload := bytes.Repeat([]byte{byte(build)}, 1000)
	return fwrelRecord(build, fwrelSign(t, key, fwrelHeader{build: uint32(build), target: "esp32"}, payload))
}

// fwrelFlashSetParts builds the four flash-set parts for payload.
func fwrelFlashSetParts(payload []byte) []registryFirmwarePart {
	parts := []registryFirmwarePart{
		{Name: "bootloader", Offset: 0x1000, Data: bytes.Repeat([]byte("b"), 64)},
		{Name: "partitions", Offset: 0x8000, Data: bytes.Repeat([]byte("p"), 48)},
		{Name: "otadata", Offset: 0xe000, Data: bytes.Repeat([]byte("o"), 32)},
		{Name: "app", Offset: 0x10000, Data: bytes.Clone(payload)},
	}
	for i := range parts {
		parts[i].Size = int64(len(parts[i].Data))
		parts[i].SHA256 = fwrelSHA(parts[i].Data)
	}
	return parts
}

// fwrelWithFlashSet is a valid signed build with its complete USB flash set.
func fwrelWithFlashSet(t *testing.T, key *ecdsa.PrivateKey, build int64) registryFirmware {
	t.Helper()
	fw := fwrelImage(t, key, build)
	fw.Chip = "esp32"
	fw.FlashSize = "4MB"
	fw.Parts = fwrelFlashSetParts(fw.Image[envelopeHeaderSize:])
	return fw
}

type fwrelRegistry struct {
	mu     sync.Mutex
	builds map[int64]registryFirmware
	err    error
	calls  int
	// barrier, when set, holds every fetch until that many have arrived.
	barrier *sync.WaitGroup
}

func (r *fwrelRegistry) FetchFirmware(_ context.Context, build int64) (registryFirmware, error) {
	r.mu.Lock()
	r.calls++
	fw, err := r.builds[build], r.err
	r.mu.Unlock()
	if r.barrier != nil {
		r.barrier.Done()
		r.barrier.Wait()
	}
	return fw, err
}

type fwrelImages struct {
	mu      sync.Mutex
	objects map[string][]byte
	err     error
}

func (s *fwrelImages) PutReleaseImage(_ context.Context, key string, image []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if s.objects == nil {
		s.objects = map[string][]byte{}
	}
	s.objects[key] = bytes.Clone(image)
	return nil
}

// fwrelLog collects everything logged, from any goroutine.
type fwrelLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *fwrelLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *fwrelLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *fwrelLog) logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func fwrelCtx(c grpcauth.Claims) context.Context {
	return grpcauth.ContextWithClaims(context.Background(), &c)
}

func fwrelCI() context.Context {
	return fwrelCtx(grpcauth.Claims{Subject: "ci-sub", ClientID: "release-ci",
		IsServiceAccount: true, Roles: []string{firmwarePublisherRole}})
}
