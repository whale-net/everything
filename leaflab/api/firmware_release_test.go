package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	arpb "github.com/whale-net/everything/tools/app_registry/protos"
)

// fwrelStore is an in-memory firmwareReleaseStore with per-method failures.
// The real newer-than and withdrawal rules are covered against Postgres.
type fwrelStore struct {
	rows                                   []FirmwareReleaseRow
	getErr, maxErr, insertErr, withdrawErr error
	withdrawnBy, withdrawReason            string
}

func (s *fwrelStore) GetFirmwareReleaseByBuild(_ context.Context, build int64) (FirmwareReleaseRow, bool, error) {
	for _, r := range s.rows {
		if r.BuildNumber == build {
			return r, true, s.getErr
		}
	}
	return FirmwareReleaseRow{}, false, s.getErr
}

func (s *fwrelStore) MaxFirmwareBuildNumber(context.Context) (int64, error) {
	var newest int64
	for _, r := range s.rows {
		newest = max(newest, r.BuildNumber)
	}
	return newest, s.maxErr
}

func (s *fwrelStore) InsertFirmwareRelease(_ context.Context, in FirmwareReleaseInput) (FirmwareReleaseRow, error) {
	if s.insertErr != nil {
		return FirmwareReleaseRow{}, s.insertErr
	}
	row := FirmwareReleaseRow{ReleaseID: int64(len(s.rows) + 1), FirmwareReleaseInput: in, PublishedAt: time.Now()}
	s.rows = append(s.rows, row)
	return row, nil
}

func (s *fwrelStore) GetFirmwareFlashSet(_ context.Context, releaseID int64) ([]FirmwareFlashPartRow, error) {
	for _, r := range s.rows {
		if r.ReleaseID == releaseID {
			return r.FlashParts, nil
		}
	}
	return nil, nil
}

func (s *fwrelStore) WithdrawFirmwareRelease(_ context.Context, _ int64, by, reason string) error {
	s.withdrawnBy, s.withdrawReason = by, reason
	return s.withdrawErr
}

type fwrelHarness struct {
	key    *ecdsa.PrivateKey
	store  *fwrelStore
	reg    *fwrelRegistry
	images *fwrelImages
	log    *fwrelLog
	deps   *firmwareReleaseDeps
	srv    *LeafLabAPIServer
}

func newFwrelHarness(t *testing.T) *fwrelHarness {
	t.Helper()
	h := &fwrelHarness{key: fwrelKey(t), store: &fwrelStore{}, reg: &fwrelRegistry{builds: map[int64]registryFirmware{}},
		images: &fwrelImages{}, log: &fwrelLog{}}
	h.deps = &firmwareReleaseDeps{store: h.store, registry: h.reg, images: h.images,
		prodKeys: []*ecdsa.PublicKey{nil, &h.key.PublicKey}}
	h.srv = NewLeafLabAPIServer(nil, nil, h.log.logger()).WithFirmwareReleases(h.deps)
	return h
}

func (h *fwrelHarness) importBuild(ctx context.Context, build int64) (*pb.ImportFirmwareReleaseResponse, error) {
	return h.srv.ImportFirmwareRelease(ctx, &pb.ImportFirmwareReleaseRequest{BuildNumber: build})
}

func (h *fwrelHarness) assertNothingRecorded(t *testing.T) {
	t.Helper()
	assert.Empty(t, h.store.rows, "a refusal recorded a release")
	assert.Empty(t, h.images.objects, "a refusal stored an image")
}

func TestFirmwareImport_Records(t *testing.T) {
	h := newFwrelHarness(t)
	fw := fwrelImage(t, h.key, 7)
	h.reg.builds[7] = fw

	resp, err := h.importBuild(fwrelCI(), 7)
	require.NoError(t, err)
	assert.False(t, resp.GetAlreadyImported())
	require.Len(t, h.store.rows, 1)
	got := h.store.rows[0]
	payload := fw.Image[envelopeHeaderSize:]
	assert.EqualValues(t, len(payload), got.PayloadSizeBytes)
	assert.Equal(t, fwrelSHA(payload), got.PayloadSHA256)
	assert.Equal(t, fwrelSHA(fw.Image), got.ImageSHA256)
	assert.EqualValues(t, 1, got.SigningKeySlot)
	assert.Equal(t, "esp32", got.HardwareTarget)
	assert.Equal(t, fwrelMarker, got.TrustAnchorMarker)
	assert.Equal(t, fw.Image, h.images.objects[got.ObjectKey])
	assert.NotContains(t, got.ObjectKey, "://")

	// Re-import answers from LeafLab's record, with the registry down.
	h.reg.err = errors.New("registry down")
	h.deps.registry, h.deps.images = nil, nil
	again, err := h.importBuild(fwrelCI(), 7)
	require.NoError(t, err)
	assert.True(t, again.GetAlreadyImported())
	assert.Equal(t, resp.GetRelease().GetReleaseId(), again.GetRelease().GetReleaseId())
	assert.Equal(t, 1, h.reg.calls)
	assert.Len(t, h.store.rows, 1)
}

func TestFirmwareImport_RecordsFlashSet(t *testing.T) {
	h := newFwrelHarness(t)
	fw := fwrelWithFlashSet(t, h.key, 7)
	h.reg.builds[7] = fw

	resp, err := h.importBuild(fwrelCI(), 7)
	require.NoError(t, err)
	assert.False(t, resp.GetAlreadyImported())
	require.Len(t, h.store.rows, 1)
	got := h.store.rows[0]
	assert.Equal(t, "esp32", got.Chip)
	assert.Equal(t, "4MB", got.FlashSize)
	require.Len(t, got.FlashParts, 4)
	for i, part := range got.FlashParts {
		source := fw.Parts[i]
		assert.Equal(t, source.Name, part.Name)
		assert.Equal(t, source.Offset, part.Offset)
		assert.Equal(t, source.Size, part.Size)
		assert.Equal(t, source.SHA256, part.SHA256)
		assert.Equal(t, releasePartObjectKey(7, source.Name, source.SHA256), part.ObjectKey)
		assert.NotContains(t, part.ObjectKey, "://")
		assert.Equal(t, source.Data, h.images.objects[part.ObjectKey])
		assert.Equal(t, part.SHA256, fwrelSHA(h.images.objects[part.ObjectKey]))
	}
	app := got.FlashParts[3]
	assert.Equal(t, got.PayloadSHA256, app.SHA256)
	assert.Equal(t, bytes.Clone(fw.Image[envelopeHeaderSize:]), h.images.objects[app.ObjectKey])
	assert.Len(t, h.images.objects, 5, "the signed image plus four parts")
}

func TestFirmwareImport_FlashSetRefusals(t *testing.T) {
	const build = 5
	cases := []struct {
		name string
		mut  func(*testing.T, registryFirmware) registryFirmware
		want string
	}{
		{"no chip", func(_ *testing.T, fw registryFirmware) registryFirmware { fw.Chip = ""; return fw }, "no chip"},
		{"no flash size", func(_ *testing.T, fw registryFirmware) registryFirmware { fw.FlashSize = ""; return fw }, "no flash size"},
		{"parts without chip", func(_ *testing.T, fw registryFirmware) registryFirmware { fw.Chip, fw.FlashSize = "", ""; return fw }, "no chip"},
		{"chip without parts", func(_ *testing.T, fw registryFirmware) registryFirmware { fw.Parts = nil; return fw }, "missing part"},
		{"missing part", func(_ *testing.T, fw registryFirmware) registryFirmware { fw.Parts = fw.Parts[:3]; return fw }, "missing part \"app\""},
		{"unknown part", func(_ *testing.T, fw registryFirmware) registryFirmware { fw.Parts[0].Name = "ota"; return fw }, "unknown part"},
		{"duplicate part", func(_ *testing.T, fw registryFirmware) registryFirmware {
			fw.Parts = append(fw.Parts, fw.Parts[0])
			return fw
		}, "duplicate part"},
		{"negative offset", func(_ *testing.T, fw registryFirmware) registryFirmware { fw.Parts[0].Offset = -1; return fw }, "negative offset"},
		{"empty part", func(_ *testing.T, fw registryFirmware) registryFirmware { fw.Parts[0].Size = 0; return fw }, "no data"},
		{"size mismatch", func(_ *testing.T, fw registryFirmware) registryFirmware {
			fw.Parts[0].Data = fw.Parts[0].Data[:len(fw.Parts[0].Data)-1]
			return fw
		}, "recorded size"},
		{"digest mismatch", func(_ *testing.T, fw registryFirmware) registryFirmware {
			fw.Parts[0].Data[0] ^= 1
			return fw
		}, "recorded SHA-256"},
		{"app digest not signed payload", func(_ *testing.T, fw registryFirmware) registryFirmware {
			app := &fw.Parts[3]
			app.Data = bytes.Repeat([]byte("x"), len(app.Data))
			app.SHA256 = fwrelSHA(app.Data)
			return fw
		}, "signed payload SHA-256"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newFwrelHarness(t)
			h.reg.builds[build] = tc.mut(t, fwrelWithFlashSet(t, h.key, build))
			_, err := h.importBuild(fwrelCI(), build)
			assert.Equal(t, codes.FailedPrecondition, status.Code(err), "%v", err)
			assert.ErrorContains(t, err, tc.want)
			h.assertNothingRecorded(t)
		})
	}
}

// A record stored before the flash set existed imports as already imported and
// is never backfilled from the registry.
func TestFirmwareImport_AlreadyImportedNotBackfilled(t *testing.T) {
	h := newFwrelHarness(t)
	h.store.rows = []FirmwareReleaseRow{{ReleaseID: 1,
		FirmwareReleaseInput: FirmwareReleaseInput{BuildNumber: 7, HardwareTarget: "esp32"}, PublishedAt: time.Now()}}
	h.reg.builds[7] = fwrelWithFlashSet(t, h.key, 7)

	resp, err := h.importBuild(fwrelCI(), 7)
	require.NoError(t, err)
	assert.True(t, resp.GetAlreadyImported())
	assert.Zero(t, h.reg.calls)
	assert.Empty(t, h.images.objects)
	require.Len(t, h.store.rows, 1)
	assert.Empty(t, h.store.rows[0].Chip)
	assert.Empty(t, h.store.rows[0].FlashSize)
	assert.Empty(t, h.store.rows[0].FlashParts)
}

func TestFirmwareImport_RecordsOTAOnlyWithoutFlashSet(t *testing.T) {
	h := newFwrelHarness(t)
	fw := fwrelImage(t, h.key, 7)
	h.reg.builds[7] = fw
	resp, err := h.importBuild(fwrelCI(), 7)
	require.NoError(t, err)
	assert.False(t, resp.GetAlreadyImported())
	require.Len(t, h.store.rows, 1)
	got := h.store.rows[0]
	assert.Empty(t, got.Chip)
	assert.Empty(t, got.FlashSize)
	assert.Empty(t, got.FlashParts)
	assert.Len(t, h.images.objects, 1)
	assert.Equal(t, fw.Image, h.images.objects[got.ObjectKey])
}

func TestFirmwareImport_CallerRefused(t *testing.T) {
	cases := map[string]context.Context{
		"no claims":                    context.Background(),
		"human with role":              fwrelCtx(grpcauth.Claims{Subject: "u", Roles: []string{firmwarePublisherRole}}),
		"human admin":                  fwrelCtx(grpcauth.Claims{Subject: "u", Roles: []string{"admin"}}),
		"service account without role": fwrelCtx(grpcauth.Claims{Subject: "s", IsServiceAccount: true}),
		"service account with admin":   fwrelCtx(grpcauth.Claims{Subject: "s", IsServiceAccount: true, Roles: []string{"admin"}}),
	}
	for name, ctx := range cases {
		t.Run(name, func(t *testing.T) {
			h := newFwrelHarness(t)
			h.reg.builds[1] = fwrelImage(t, h.key, 1)
			_, err := h.importBuild(ctx, 1)
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
			assert.Zero(t, h.reg.calls)
			h.assertNothingRecorded(t)
		})
	}
}

// Every way the registry's answer can fail verification.
func TestFirmwareImport_VerificationRefusals(t *testing.T) {
	const build = 5
	payload := bytes.Repeat([]byte("p"), 500)
	good := fwrelHeader{build: build, target: "esp32"}
	other := fwrelKey(t)

	// signed re-signs a variant of the header, so only the named field is wrong.
	signed := func(mutate func(*fwrelHeader)) func(*testing.T, *fwrelHarness, *registryFirmware) {
		return func(t *testing.T, h *fwrelHarness, fw *registryFirmware) {
			hdr := good
			mutate(&hdr)
			fw.Image = fwrelSign(t, h.key, hdr, payload)
			fw.ImageSHA256 = fwrelSHA(fw.Image)
		}
	}
	// patch alters the bytes after signing; the registry digest still matches.
	patch := func(mutate func([]byte) []byte) func(*testing.T, *fwrelHarness, *registryFirmware) {
		return func(_ *testing.T, _ *fwrelHarness, fw *registryFirmware) {
			fw.Image = mutate(bytes.Clone(fw.Image))
			fw.ImageSHA256 = fwrelSHA(fw.Image)
		}
	}
	record := func(mutate func(*registryFirmware)) func(*testing.T, *fwrelHarness, *registryFirmware) {
		return func(_ *testing.T, _ *fwrelHarness, fw *registryFirmware) { mutate(fw) }
	}

	cases := []struct {
		name string
		mut  func(*testing.T, *fwrelHarness, *registryFirmware)
		want string
	}{
		{"empty image", patch(func([]byte) []byte { return nil }), "shorter than its signed header"},
		{"header only", patch(func(b []byte) []byte { return b[:envelopeHeaderSize] }), "shorter than its signed header"},
		{"bad magic", patch(func(b []byte) []byte { b[0] = 'X'; return b }), "version 1 signed envelope"},
		{"bad version", patch(func(b []byte) []byte { b[4] = 2; return b }), "version 1 signed envelope"},
		{"reserved set", patch(func(b []byte) []byte { b[6] = 1; return b }), "version 1 signed envelope"},
		{"no signature", patch(func(b []byte) []byte { b[80] = 0; return b }), "signature length"},
		{"oversized signature", patch(func(b []byte) []byte { b[80] = 73; return b }), "signature length"},
		{"corrupt signature", patch(func(b []byte) []byte { b[90] ^= 1; return b }), "does not verify"},
		{"tampered build", patch(func(b []byte) []byte { binary.LittleEndian.PutUint32(b[8:], 99); return b }), "does not verify"},
		{"tampered target", patch(func(b []byte) []byte { b[48] = 'x'; return b }), "does not verify"},
		{"tampered channel", patch(func(b []byte) []byte { b[5] = 1; return b }), "does not verify"},
		{"unknown key", func(t *testing.T, _ *fwrelHarness, fw *registryFirmware) {
			fw.Image = fwrelSign(t, other, good, payload)
			fw.ImageSHA256 = fwrelSHA(fw.Image)
		}, "does not verify"},
		{"dev channel", signed(func(h *fwrelHeader) { h.channel = 1 }), "not on the prod channel"},
		{"truncated payload", patch(func(b []byte) []byte { return b[:len(b)-1] }), "payload size"},
		{"extended payload", patch(func(b []byte) []byte { return append(b, 0) }), "payload size"},
		{"altered payload", patch(func(b []byte) []byte { b[len(b)-1] ^= 1; return b }), "payload digest"},
		{"registry channel", record(func(fw *registryFirmware) { fw.Channel = "dev" }), "prod channel"},
		{"signed build differs", signed(func(h *fwrelHeader) { h.build = build + 1 }), "build numbers disagree"},
		{"registry build differs", record(func(fw *registryFirmware) { fw.BuildNumber++ }), "build numbers disagree"},
		{"no signed target", signed(func(h *fwrelHeader) { h.target = "" }), "hardware targets disagree"},
		{"target differs", record(func(fw *registryFirmware) { fw.HardwareTarget = "other" }), "hardware targets disagree"},
		{"no marker", record(func(fw *registryFirmware) { fw.TrustAnchorMarker = "" }), "trust-anchor marker"},
		{"registry sha differs", record(func(fw *registryFirmware) { fw.ImageSHA256 = fwrelSHA(nil) }), "SHA-256"},
		{"no artifact id", record(func(fw *registryFirmware) { fw.ArtifactID = "" }), "artifact id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newFwrelHarness(t)
			fw := fwrelRecord(build, fwrelSign(t, h.key, good, payload))
			tc.mut(t, h, &fw)
			h.reg.builds[build] = fw
			_, err := h.importBuild(fwrelCI(), build)
			assert.Equal(t, codes.FailedPrecondition, status.Code(err), "%v", err)
			assert.ErrorContains(t, err, tc.want)
			h.assertNothingRecorded(t)
		})
	}
}

func TestFirmwareImport_OtherRefusals(t *testing.T) {
	const build = 5
	boom := errors.New("boom")
	cases := []struct {
		name  string
		build int64
		setup func(*fwrelHarness)
		code  codes.Code
		want  string
	}{
		{"zero build", 0, func(*fwrelHarness) {}, codes.InvalidArgument, "positive"},
		{"negative build", -1, func(*fwrelHarness) {}, codes.InvalidArgument, "positive"},
		{"releases unconfigured", build, func(h *fwrelHarness) { h.srv.releases = nil }, codes.FailedPrecondition, "not configured"},
		{"registry unconfigured", build, func(h *fwrelHarness) { h.deps.registry = nil }, codes.FailedPrecondition, "APP_REGISTRY_ADDRESS"},
		{"storage unconfigured", build, func(h *fwrelHarness) { h.deps.images = nil }, codes.FailedPrecondition, "FIRMWARE_S3_BUCKET"},
		{"lookup fails", build, func(h *fwrelHarness) { h.store.getErr = boom }, codes.Internal, ""},
		{"max build fails", build, func(h *fwrelHarness) { h.store.maxErr = boom }, codes.Internal, ""},
		{"registry has no such build", build, func(h *fwrelHarness) { h.reg.err = status.Error(codes.NotFound, "no build") }, codes.NotFound, ""},
		{"registry down", build, func(h *fwrelHarness) { h.reg.err = status.Error(codes.Unavailable, "down") }, codes.Unavailable, ""},
		{"upload fails", build, func(h *fwrelHarness) { h.images.err = boom }, codes.Unavailable, "storing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newFwrelHarness(t)
			h.reg.builds[build] = fwrelImage(t, h.key, build)
			tc.setup(h)
			_, err := h.importBuild(fwrelCI(), tc.build)
			assert.Equal(t, tc.code, status.Code(err), "%v", err)
			assert.ErrorContains(t, err, tc.want)
			h.assertNothingRecorded(t)
		})
	}

	t.Run("not newer", func(t *testing.T) {
		h := newFwrelHarness(t)
		h.store.rows = []FirmwareReleaseRow{{ReleaseID: 1, FirmwareReleaseInput: FirmwareReleaseInput{BuildNumber: 9}}}
		h.reg.builds[build] = fwrelImage(t, h.key, build)
		_, err := h.importBuild(fwrelCI(), build)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err), "%v", err)
		assert.ErrorContains(t, err, "not newer")
		assert.Zero(t, h.reg.calls)
		assert.Len(t, h.store.rows, 1)
		assert.Empty(t, h.images.objects)
	})

	// Only the database row is the record; the copied object stays behind.
	for name, tc := range map[string]struct {
		err  error
		code codes.Code
	}{
		"newer build recorded meanwhile": {ErrFirmwareReleaseNotNewer, codes.FailedPrecondition},
		"insert fails":                   {boom, codes.Internal},
	} {
		t.Run(name, func(t *testing.T) {
			h := newFwrelHarness(t)
			h.reg.builds[build] = fwrelImage(t, h.key, build)
			h.store.insertErr = tc.err
			_, err := h.importBuild(fwrelCI(), build)
			assert.Equal(t, tc.code, status.Code(err), "%v", err)
			assert.Empty(t, h.store.rows)
		})
	}
}

func TestFirmwareImport_EmbeddedProdKeysRefuseTestSignature(t *testing.T) {
	keys, err := parseProdKeys(firmwareProdKeysBlob)
	require.NoError(t, err)
	_, err = verifyProdImage(fwrelImage(t, fwrelKey(t), 1).Image, keys)
	assert.ErrorContains(t, err, "does not verify")
}

// The offer's size and digest describe the bytes after the header of an image
// made by the real signing tool.
func TestFirmwareImport_SignImageToolOutput(t *testing.T) {
	tool, err := filepath.Abs("../../tools/firmware/sign_image")
	require.NoError(t, err)
	dir := t.TempDir()
	keyPath, in, out := filepath.Join(dir, "k.pem"), filepath.Join(dir, "in.bin"), filepath.Join(dir, "out.ota")
	pubPEM, err := exec.Command(tool, "keygen", keyPath).Output()
	require.NoError(t, err)
	payload := bytes.Repeat([]byte("firmware"), 4096)
	require.NoError(t, os.WriteFile(in, payload, 0o600))
	output, err := exec.Command(tool, "sign", "--key", keyPath, "--target", "esp32-elegoo",
		"--channel", "prod", "--build", "42", in, out).CombinedOutput()
	require.NoError(t, err, "%s", output)
	image, err := os.ReadFile(out)
	require.NoError(t, err)

	block, _ := pem.Decode(pubPEM)
	require.NotNil(t, block)
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	require.NoError(t, err)

	h := newFwrelHarness(t)
	h.deps.prodKeys = []*ecdsa.PublicKey{pub.(*ecdsa.PublicKey)}
	fw := fwrelRecord(42, image)
	fw.HardwareTarget = "esp32-elegoo"
	h.reg.builds[42] = fw
	resp, err := h.importBuild(fwrelCI(), 42)
	require.NoError(t, err)
	assert.EqualValues(t, len(payload), resp.GetRelease().GetPayloadSizeBytes())
	assert.Equal(t, fwrelSHA(payload), resp.GetRelease().GetPayloadSha256())
	assert.Equal(t, "esp32-elegoo", resp.GetRelease().GetHardwareTarget())
	assert.Equal(t, payload, image[envelopeHeaderSize:])
}

func TestFirmwareWithdraw_HandlerRefusals(t *testing.T) {
	withdraw := func(h *fwrelHarness, ctx context.Context, id int64, reason string) error {
		_, err := h.srv.WithdrawFirmwareRelease(ctx, &pb.WithdrawFirmwareReleaseRequest{ReleaseId: id, Reason: reason})
		return err
	}
	h := newFwrelHarness(t)
	assert.Equal(t, codes.Unauthenticated, status.Code(withdraw(h, context.Background(), 1, "bad")))
	assert.Equal(t, codes.InvalidArgument, status.Code(withdraw(h, fwrelCI(), 0, "bad")))
	assert.Equal(t, codes.InvalidArgument, status.Code(withdraw(h, fwrelCI(), 1, "  ")))
	assert.Empty(t, h.store.withdrawnBy)

	h.store.withdrawErr = ErrFirmwareReleaseNotFound
	assert.Equal(t, codes.NotFound, status.Code(withdraw(h, fwrelCI(), 1, "bad")))
	h.store.withdrawErr = errors.New("boom")
	assert.Equal(t, codes.Internal, status.Code(withdraw(h, fwrelCI(), 1, "bad")))

	// Neither the registry nor storage is needed.
	h.store.withdrawErr, h.deps.registry, h.deps.images = nil, nil, nil
	require.NoError(t, withdraw(h, fwrelCI(), 1, " bad "))
	assert.Equal(t, "release-ci", h.store.withdrawnBy)
	assert.Equal(t, "bad", h.store.withdrawReason)

	h.srv.releases = nil
	assert.Equal(t, codes.FailedPrecondition, status.Code(withdraw(h, fwrelCI(), 1, "bad")))
}

// Role and service-account status as read from real tokens, through the
// interceptor the server installs.
func TestFirmwareImport_TokenIdentity(t *testing.T) {
	issuer, priv := newFakeOIDCServer(t)
	unary, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode: grpcauth.AuthModeOIDC, IssuerURL: issuer.URL, ClientID: "leaflab-api"})
	require.NoError(t, err)
	interceptor := selectiveUnaryInterceptor(unary, nil)

	token := func(username string, roles ...string) string {
		payload, err := json.Marshal(map[string]any{"iss": issuer.URL, "sub": "s", "aud": "leaflab-api",
			"exp": time.Now().Add(time.Hour).Unix(), "azp": "release-ci",
			"preferred_username": username, "realm_access": map[string]any{"roles": roles}})
		require.NoError(t, err)
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: priv}, nil)
		require.NoError(t, err)
		jws, err := signer.Sign(payload)
		require.NoError(t, err)
		raw, err := jws.CompactSerialize()
		require.NoError(t, err)
		return raw
	}
	for name, tc := range map[string]struct {
		bearer string
		code   codes.Code
	}{
		"ci":              {token("service-account-release-ci", firmwarePublisherRole), codes.OK},
		"human with role": {token("alice", firmwarePublisherRole), codes.PermissionDenied},
		"other service":   {token("service-account-other"), codes.PermissionDenied},
		"no token":        {"", codes.Unauthenticated},
		"api token":       {"llab_0123456789", codes.PermissionDenied},
	} {
		t.Run(name, func(t *testing.T) {
			h := newFwrelHarness(t)
			h.reg.builds[1] = fwrelImage(t, h.key, 1)
			ctx := context.Background()
			if tc.bearer != "" {
				ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("authorization", "Bearer "+tc.bearer))
			}
			_, err := interceptor(ctx, &pb.ImportFirmwareReleaseRequest{BuildNumber: 1},
				&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ImportFirmwareRelease"},
				func(ctx context.Context, req any) (any, error) {
					return h.srv.ImportFirmwareRelease(ctx, req.(*pb.ImportFirmwareReleaseRequest))
				})
			assert.Equal(t, tc.code, status.Code(err), "%v", err)
			if tc.code != codes.OK {
				h.assertNothingRecorded(t)
			}
		})
	}
}

// startFwrelGRPCServer starts a fake registry on an ephemeral loopback port
// and returns its address once the server is accepting connections.
func startFwrelGRPCServer(t *testing.T, register func(*grpc.Server)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	register(server)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	// Dial synchronously so the test never races the Serve goroutine.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithBlock())
	require.NoError(t, err)
	_ = conn.Close()
	return listener.Addr().String()
}

// fwrelAppRegistry is a fake app-registry-api handing out download URLs.
type fwrelAppRegistry struct {
	arpb.UnimplementedArtifactRegistryServer
	fw            registryFirmware
	url           string
	partURLs      map[string]string
	getErr        error
	downloadErr   error
	partErr       error
	requestedPart []string
}

func (r *fwrelAppRegistry) GetFirmwareArtifact(_ context.Context, req *arpb.GetFirmwareArtifactRequest) (*arpb.GetFirmwareArtifactResponse, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	if req.GetBuild().GetOwner() != "leaflab/sensorboard" || req.GetBuild().GetBuildNumber() != r.fw.BuildNumber {
		return nil, status.Error(codes.NotFound, "no such build")
	}
	marker := r.fw.TrustAnchorMarker
	parts := make([]*arpb.FirmwareFlashPart, 0, len(r.fw.Parts))
	for _, p := range r.fw.Parts {
		parts = append(parts, &arpb.FirmwareFlashPart{
			Name: p.Name, Offset: p.Offset, Size: p.Size, Sha256: p.SHA256,
		})
	}
	return &arpb.GetFirmwareArtifactResponse{Firmware: &arpb.FirmwareArtifact{
		Artifact:    &arpb.Artifact{ArtifactId: r.fw.ArtifactID},
		BuildNumber: r.fw.BuildNumber, Channel: r.fw.Channel, GitCommit: r.fw.GitCommit,
		HardwareTarget: r.fw.HardwareTarget, TrustAnchorMarker: &marker, ImageSha256: r.fw.ImageSHA256,
		Chip: r.fw.Chip, FlashSize: r.fw.FlashSize, FlashParts: parts,
	}}, nil
}

func (r *fwrelAppRegistry) DownloadFirmware(_ context.Context, req *arpb.DownloadFirmwareRequest) (*arpb.DownloadFirmwareResponse, error) {
	if req.PartName != nil {
		if r.partErr != nil {
			return nil, r.partErr
		}
		name := req.GetPartName()
		r.requestedPart = append(r.requestedPart, name)
		url, ok := r.partURLs[name]
		if !ok {
			return nil, status.Errorf(codes.NotFound, "no part %q", name)
		}
		return &arpb.DownloadFirmwareResponse{Url: url}, nil
	}
	if r.downloadErr != nil {
		return nil, r.downloadErr
	}
	return &arpb.DownloadFirmwareResponse{Url: r.url}, nil
}

// The real registry adapter never logs or returns the presigned URL.
func TestFirmwareImport_NoURLOrSecretInLogsOrErrors(t *testing.T) {
	const query = "X-Amz-Signature=fwrel-secret-signature"
	h := newFwrelHarness(t)
	fw := fwrelImage(t, h.key, 3)

	mode := "ok"
	objects := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "forbidden":
			http.Error(w, r.URL.String(), http.StatusForbidden)
		case "short":
			w.Header().Set("Content-Length", "100000")
			_, _ = w.Write([]byte("x"))
		case "slow":
			time.Sleep(300 * time.Millisecond)
		case "huge":
			_, _ = w.Write(make([]byte, maxFirmwareImageBytes+1))
		case "redirect":
			http.Redirect(w, r, "http://127.0.0.1:1/?"+query, http.StatusFound)
		default:
			_, _ = w.Write(fw.Image)
		}
	}))
	defer objects.Close()

	fake := &fwrelAppRegistry{fw: fw}
	addr := startFwrelGRPCServer(t, func(s *grpc.Server) { arpb.RegisterArtifactRegistryServer(s, fake) })

	previous := slog.Default()
	slog.SetDefault(h.log.logger())
	defer slog.SetDefault(previous)

	adapter := newAppRegistryFirmware(addr, "leaflab/sensorboard", grpc.EmptyDialOption{})
	h.deps.registry = adapter
	var errs []string
	fails := func(name, downloadURL, objectMode, want string) {
		mode, fake.url = objectMode, downloadURL
		adapter.http.Timeout = time.Minute
		if objectMode == "slow" {
			adapter.http.Timeout = 50 * time.Millisecond
		}
		_, err := h.importBuild(fwrelCI(), 3)
		require.Error(t, err, name)
		assert.Equal(t, codes.Unavailable, status.Code(err), name)
		assert.ErrorContains(t, err, want, name)
		errs = append(errs, err.Error())
		h.assertNothingRecorded(t)
	}
	good := objects.URL + "/bucket/image?" + query
	fails("forbidden", good, "forbidden", "HTTP 403")
	fails("truncated body", good, "short", "reading the response failed")
	fails("timeout", good, "slow", "timed out")
	fails("oversized", good, "huge", "exceeds")
	fails("redirect to dead host", good, "redirect", "request failed")
	fails("connection refused", "http://127.0.0.1:1/image?"+query, "ok", "request failed")
	fails("malformed URL", "http://[::1]:namedport/?"+query, "ok", "unusable download location")
	fails("unsupported scheme", "s3://bucket/image?"+query, "ok", "request failed")

	// Registry errors keep their code.
	fake.getErr = status.Error(codes.NotFound, "no such build")
	_, err := h.importBuild(fwrelCI(), 3)
	assert.Equal(t, codes.NotFound, status.Code(err))
	fake.getErr, fake.downloadErr = nil, status.Error(codes.PermissionDenied, "denied")
	_, err = h.importBuild(fwrelCI(), 3)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	h.assertNothingRecorded(t)

	mode, fake.url, fake.downloadErr, adapter.http.Timeout = "ok", good, nil, time.Minute
	resp, err := h.importBuild(fwrelCI(), 3)
	require.NoError(t, err)
	assert.Equal(t, fwrelSHA(fw.Image[envelopeHeaderSize:]), resp.GetRelease().GetPayloadSha256())

	logged := h.log.String()
	require.Contains(t, logged, "firmware release imported")
	require.Contains(t, logged, "fetch firmware from App Registry failed")
	for _, text := range append(errs, logged, resp.String()) {
		assert.NotContains(t, text, "fwrel-secret-signature")
		assert.NotContains(t, text, "://")
	}
}

// The registry adapter fetches every flash-set part through DownloadFirmware's
// part_name and the import verifies and stores each downloaded part.
func TestFirmwareRegistry_AdapterFetchesFlashSet(t *testing.T) {
	h := newFwrelHarness(t)
	fw := fwrelWithFlashSet(t, h.key, 7)

	objects := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/image" {
			_, _ = w.Write(fw.Image)
			return
		}
		for _, p := range fw.Parts {
			if r.URL.Path == "/parts/"+p.Name {
				_, _ = w.Write(p.Data)
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer objects.Close()

	fake := &fwrelAppRegistry{fw: fw, url: objects.URL + "/image", partURLs: map[string]string{}}
	for _, p := range fw.Parts {
		fake.partURLs[p.Name] = objects.URL + "/parts/" + p.Name
	}
	addr := startFwrelGRPCServer(t, func(s *grpc.Server) { arpb.RegisterArtifactRegistryServer(s, fake) })

	adapter := newAppRegistryFirmware(addr, "leaflab/sensorboard", grpc.EmptyDialOption{})
	h.deps.registry = adapter

	_, err := h.importBuild(fwrelCI(), 7)
	require.NoError(t, err)
	require.Len(t, h.store.rows, 1)
	got := h.store.rows[0]
	assert.Equal(t, "esp32", got.Chip)
	assert.Equal(t, "4MB", got.FlashSize)
	require.Len(t, got.FlashParts, 4)
	assert.Equal(t, []string{"bootloader", "partitions", "otadata", "app"}, fake.requestedPart)
	for i, part := range got.FlashParts {
		source := fw.Parts[i]
		assert.Equal(t, source.Name, part.Name)
		assert.Equal(t, source.Offset, part.Offset)
		assert.Equal(t, source.Size, part.Size)
		assert.Equal(t, source.SHA256, part.SHA256)
		stored := h.images.objects[part.ObjectKey]
		assert.Equal(t, source.Data, stored)
		assert.Equal(t, part.SHA256, fwrelSHA(stored), "stored %s bytes match the recorded digest", part.Name)
	}
	assert.Equal(t, got.PayloadSHA256, got.FlashParts[3].SHA256)
	assert.Equal(t, bytes.Clone(fw.Image[envelopeHeaderSize:]), h.images.objects[got.FlashParts[3].ObjectKey])
}

// A part whose downloaded bytes differ from its recorded digest refuses the
// import and stores nothing, through the real registry adapter.
func TestFirmwareRegistry_AdapterRefusesMismatchedPart(t *testing.T) {
	h := newFwrelHarness(t)
	fw := fwrelWithFlashSet(t, h.key, 7)
	altered := fw.Parts[0]
	altered.Data = bytes.Clone(altered.Data)
	altered.Data[0] ^= 1

	objects := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/image" {
			_, _ = w.Write(fw.Image)
			return
		}
		for _, p := range fw.Parts {
			if r.URL.Path == "/parts/"+p.Name {
				data := p.Data
				if p.Name == altered.Name {
					data = altered.Data
				}
				_, _ = w.Write(data)
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer objects.Close()

	fake := &fwrelAppRegistry{fw: fw, url: objects.URL + "/image", partURLs: map[string]string{}}
	for _, p := range fw.Parts {
		fake.partURLs[p.Name] = objects.URL + "/parts/" + p.Name
	}
	addr := startFwrelGRPCServer(t, func(s *grpc.Server) { arpb.RegisterArtifactRegistryServer(s, fake) })

	h.deps.registry = newAppRegistryFirmware(addr, "leaflab/sensorboard", grpc.EmptyDialOption{})
	_, err := h.importBuild(fwrelCI(), 7)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "%v", err)
	assert.ErrorContains(t, err, "does not match its recorded SHA-256")
	h.assertNothingRecorded(t)
}

// A failed part download keeps the registry's error code and stores nothing.
func TestFirmwareRegistry_AdapterPartDownloadError(t *testing.T) {
	h := newFwrelHarness(t)
	fw := fwrelWithFlashSet(t, h.key, 7)
	objects := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(fw.Image)
	}))
	defer objects.Close()
	fake := &fwrelAppRegistry{fw: fw, url: objects.URL + "/image",
		partErr: status.Error(codes.PermissionDenied, "denied")}
	addr := startFwrelGRPCServer(t, func(s *grpc.Server) { arpb.RegisterArtifactRegistryServer(s, fake) })

	h.deps.registry = newAppRegistryFirmware(addr, "leaflab/sensorboard", grpc.EmptyDialOption{})
	_, err := h.importBuild(fwrelCI(), 7)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
	h.assertNothingRecorded(t)
}

func TestFirmwareRegistryConfig_UnsetOrIncomplete(t *testing.T) {
	log := &fwrelLog{}
	t.Setenv("APP_REGISTRY_ADDRESS", "")
	assert.Nil(t, newFirmwareRegistry(log.logger()))
	t.Setenv("FIRMWARE_S3_BUCKET", "")
	bucket, err := newFirmwareBucket(context.Background(), log.logger())
	require.NoError(t, err)
	assert.Nil(t, bucket)

	t.Setenv("APP_REGISTRY_ADDRESS", "registry:50051")
	t.Setenv("APP_REGISTRY_AUTH_MODE", "oidc")
	t.Setenv("APP_REGISTRY_OIDC_TOKEN_URL", "")
	t.Setenv("APP_REGISTRY_CLIENT_ID", "leaflab")
	t.Setenv("APP_REGISTRY_CLIENT_SECRET", "fwrel-client-secret")
	assert.Nil(t, newFirmwareRegistry(log.logger()))
	assert.Contains(t, log.String(), "misconfigured")
	assert.NotContains(t, log.String(), "fwrel-client-secret")
}
