package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

const (
	importTestSecret = "s3cr3t-firmware-publisher-value"
	importTestToken  = "issued-access-token-value"
	// Set in the re-executed test binary so that it runs the real main().
	importRunMainEnv = "FIRMWAREIMPORT_TEST_RUN_MAIN"
)

func TestMain(m *testing.M) {
	if os.Getenv(importRunMainEnv) == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type importFakeAPI struct {
	pb.UnimplementedLeafLabAPIServer
	resp *pb.ImportFirmwareReleaseResponse
	err  error

	mu     sync.Mutex
	builds []int64
	auth   []string
}

func (f *importFakeAPI) ImportFirmwareRelease(ctx context.Context, req *pb.ImportFirmwareReleaseRequest) (*pb.ImportFirmwareReleaseResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.builds = append(f.builds, req.GetBuildNumber())
	f.auth = append(f.auth, md.Get("authorization")...)
	return f.resp, f.err
}

func (f *importFakeAPI) calls() ([]int64, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.builds, f.auth
}

func importResponse(build int64) *pb.ImportFirmwareReleaseResponse {
	return &pb.ImportFirmwareReleaseResponse{Release: &pb.FirmwareRelease{ReleaseId: 42, BuildNumber: build}}
}

// importServerCert writes a self-signed certificate for 127.0.0.1 and returns
// it with the path of its PEM file.
func importServerCert(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "leaflab-api-test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, path
}

func serveImportAPI(t *testing.T, api *importFakeAPI, opts ...grpc.ServerOption) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer(opts...)
	pb.RegisterLeafLabAPIServer(srv, api)
	go srv.Serve(lis) //nolint:errcheck
	t.Cleanup(srv.Stop)
	return lis.Addr().String()
}

// importTokenEndpoint issues importTestToken for the expected client credentials.
func importTokenEndpoint(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		if !ok {
			id, secret = r.FormValue("client_id"), r.FormValue("client_secret")
		}
		w.Header().Set("Content-Type", "application/json")
		if id != "leaflab-firmware-publisher-dev" || secret != importTestSecret || r.FormValue("grant_type") != "client_credentials" {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":"invalid_client"}`) //nolint:errcheck
			return
		}
		io.WriteString(w, `{"access_token":"`+importTestToken+`","token_type":"Bearer","expires_in":300}`) //nolint:errcheck
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// setImportEnv configures the client the way the release workflow does, trusting
// the test certificate.
func setImportEnv(t *testing.T, address, caPath string) {
	t.Helper()
	for k, v := range map[string]string{
		envAPIAddress:          address,
		envTokenURL:            importTokenEndpoint(t),
		envClientID:            "leaflab-firmware-publisher-dev",
		envClientSecret:        importTestSecret,
		"GRPC_USE_TLS":         "true",
		"GRPC_CA_CERT_PATH":    caPath,
		"GRPC_TLS_SKIP_VERIFY": "",
		"GRPC_TLS_SERVER_NAME": "",
		"GRPC_DIAL_TIMEOUT":    "5",
	} {
		t.Setenv(k, v)
	}
}

func startTLSImport(t *testing.T, api *importFakeAPI) {
	t.Helper()
	cert, caPath := importServerCert(t)
	setImportEnv(t, serveImportAPI(t, api, grpc.Creds(credentials.NewServerTLSFromCert(&cert))), caPath)
}

// runImportProcess runs main() in a child process, capturing everything it
// prints and its exit code.
func runImportProcess(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), importRunMainEnv+"=1")
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = exit.ExitCode()
	}
	for _, secret := range []string{importTestSecret, importTestToken} {
		if strings.Contains(out.String()+errOut.String(), secret) {
			t.Errorf("output leaks a credential:\nstdout: %s\nstderr: %s", out.String(), errOut.String())
		}
	}
	return out.String(), errOut.String(), code
}

func TestImportOutcomes(t *testing.T) {
	already := importResponse(7)
	already.AlreadyImported = true
	withdrawn := importResponse(7)
	withdrawn.AlreadyImported = true
	withdrawn.Release.WithdrawnAt = timestamppb.Now()

	for name, tc := range map[string]struct {
		resp *pb.ImportFirmwareReleaseResponse
		want string
	}{
		"imported":         {importResponse(7), "build 7 imported as release 42\n"},
		"already imported": {already, "build 7 already imported as release 42\n"},
		"withdrawn":        {withdrawn, "build 7 already imported (withdrawn in LeafLab) as release 42\n"},
	} {
		t.Run(name, func(t *testing.T) {
			api := &importFakeAPI{resp: tc.resp}
			startTLSImport(t, api)
			stdout, stderr, code := runImportProcess(t, "--build-number", "7")
			if code != 0 || stdout != tc.want {
				t.Fatalf("code=%d stdout=%q stderr=%q, want 0 and %q", code, stdout, stderr, tc.want)
			}
			builds, auth := api.calls()
			if len(builds) != 1 || builds[0] != 7 {
				t.Errorf("server saw builds %v, want [7]", builds)
			}
			if len(auth) != 1 || auth[0] != "Bearer "+importTestToken {
				t.Errorf("server did not get the issued bearer token (%d authorization values)", len(auth))
			}
		})
	}
}

func TestImportFailuresExitNonZero(t *testing.T) {
	for name, tc := range map[string]struct {
		api   *importFakeAPI
		setup func(t *testing.T)
		args  []string
		want  string
		calls int
	}{
		"server refuses": {
			api:  &importFakeAPI{err: status.Error(codes.FailedPrecondition, "build is not newer")},
			want: "build is not newer", calls: 1,
		},
		"server answers another build": {
			api:  &importFakeAPI{resp: importResponse(8)},
			want: "answered with build 8", calls: 1,
		},
		"wrong client secret": {
			api:   &importFakeAPI{resp: importResponse(7)},
			setup: func(t *testing.T) { t.Setenv(envClientSecret, importTestSecret+"-stale") },
			want:  "invalid_client",
		},
		"missing settings": {
			api: &importFakeAPI{},
			setup: func(t *testing.T) {
				t.Setenv(envTokenURL, "")
				t.Setenv(envClientSecret, "")
			},
			want: "missing environment variables: GRPC_AUTH_TOKEN_URL, GRPC_AUTH_CLIENT_SECRET",
		},
		"no build number":       {api: &importFakeAPI{}, args: []string{}, want: "--build-number must be positive"},
		"negative build number": {api: &importFakeAPI{}, args: []string{"--build-number", "-1"}, want: "--build-number must be positive"},
	} {
		t.Run(name, func(t *testing.T) {
			startTLSImport(t, tc.api)
			if tc.setup != nil {
				tc.setup(t)
			}
			args := tc.args
			if args == nil {
				args = []string{"--build-number", "7"}
			}
			stdout, stderr, code := runImportProcess(t, args...)
			if code != 1 || stdout != "" || !strings.Contains(stderr, tc.want) {
				t.Fatalf("code=%d stdout=%q stderr=%q, want exit 1 mentioning %q", code, stdout, stderr, tc.want)
			}
			if builds, _ := tc.api.calls(); len(builds) != tc.calls {
				t.Errorf("server saw %d import calls, want %d", len(builds), tc.calls)
			}
		})
	}
}

// The dial blocks until its context ends, so this bounds it instead of waiting
// out importTimeout.
func TestImportRejectsUntrustedServer(t *testing.T) {
	api := &importFakeAPI{resp: importResponse(7)}
	startTLSImport(t, api)
	_, other := importServerCert(t)
	t.Setenv("GRPC_CA_CERT_PATH", other)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var out bytes.Buffer
	err := run(ctx, []string{"--build-number", "7"}, &out)
	if err == nil || !strings.Contains(err.Error(), "connect to leaflab-api") || out.Len() != 0 {
		t.Fatalf("err=%v stdout=%q, want a connection failure", err, out.String())
	}
	if strings.Contains(err.Error(), importTestSecret) {
		t.Error("error leaks the client secret")
	}
	if builds, auth := api.calls(); len(builds) != 0 || len(auth) != 0 {
		t.Errorf("untrusted server received %d calls and %d authorization values", len(builds), len(auth))
	}
}

func TestImportRefusesPlaintext(t *testing.T) {
	api := &importFakeAPI{resp: importResponse(7)}
	setImportEnv(t, serveImportAPI(t, api), "")
	// Without GRPC_USE_TLS an address not ending in :443 is dialled in plaintext.
	t.Setenv("GRPC_USE_TLS", "")
	stdout, stderr, code := runImportProcess(t, "--build-number", "7")
	if code != 1 || !strings.Contains(stderr, "transport") {
		t.Fatalf("code=%d stdout=%q stderr=%q, want a transport security refusal", code, stdout, stderr)
	}
	if builds, auth := api.calls(); len(builds) != 0 || len(auth) != 0 {
		t.Errorf("plaintext server received %d calls and %d authorization values", len(builds), len(auth))
	}
}
