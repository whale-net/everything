package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fwServer(code int, body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
}

func TestFetchVerifiedMatch(t *testing.T) {
	srv := fwServer(200, "firmware-bytes")
	defer srv.Close()
	sum := sha256.Sum256([]byte("firmware-bytes"))
	out := filepath.Join(t.TempDir(), "fw.bin")
	if err := fetchVerified(context.Background(), srv.Client(), srv.URL, strings.ToUpper(hex.EncodeToString(sum[:])), out); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil || string(got) != "firmware-bytes" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestFetchVerifiedMismatchLeavesNoFile(t *testing.T) {
	srv := fwServer(200, "firmware-bytes")
	defer srv.Close()
	dir := t.TempDir()
	out := filepath.Join(dir, "fw.bin")
	err := fetchVerified(context.Background(), srv.Client(), srv.URL, strings.Repeat("0", 64), out)
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("got %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("expected empty dir, got %v", entries)
	}
}

func TestFetchVerifiedNon200(t *testing.T) {
	srv := fwServer(404, "nope")
	defer srv.Close()
	dir := t.TempDir()
	err := fetchVerified(context.Background(), srv.Client(), srv.URL, "x", filepath.Join(dir, "fw.bin"))
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("got %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("expected empty dir, got %v", entries)
	}
}

func TestFirmwareLatestRejectsBadApp(t *testing.T) {
	for _, arg := range []string{"noslash", "/name", "dom/", "a/b/c"} {
		c := newFirmwareLatestCmd()
		c.SetArgs([]string{arg})
		c.SilenceUsage, c.SilenceErrors = true, true
		err := c.Execute()
		if err == nil || !strings.Contains(err.Error(), "<domain>/<name>") {
			t.Errorf("%q: got %v", arg, err)
		}
	}
}

func TestFirmwareDownloadRequiresBuild(t *testing.T) {
	c := newFirmwareDownloadCmd()
	c.SetArgs([]string{"d/app"})
	c.SilenceUsage, c.SilenceErrors = true, true
	if err := c.Execute(); err == nil {
		t.Fatal("expected error without --build")
	}
}
