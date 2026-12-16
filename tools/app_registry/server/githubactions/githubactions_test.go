package githubactions

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testOwner          = "whale-net"
	testRepo           = "everything"
	testInstallationID = "42"
	testToken          = "ghs_test_token"
)

// fakeGitHub is an httptest GitHub API: it mints installation tokens and
// serves the jobs and job-log endpoints the client reads.
type fakeGitHub struct {
	t *testing.T

	mintStatus int
	mints      atomic.Int32
	// jobsStatus / logStatus override the 200 response when non-zero.
	jobsStatus int
	logStatus  int
	// logHeader is set on the log response before logStatus is written.
	logHeader map[string]string
	jobsPages [][]map[string]any
	totalJobs int
	log       string
	// rejectToken makes data endpoints answer 401 regardless of token.
	rejectToken bool
}

func newFakeGitHub(t *testing.T) (*fakeGitHub, *httptest.Server) {
	f := &fakeGitHub{t: t, mintStatus: http.StatusCreated}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/app/installations/"+testInstallationID+"/access_tokens":
		f.mints.Add(1)
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") || strings.Count(auth, ".") != 2 {
			http.Error(w, "bad jwt", http.StatusUnauthorized)
			return
		}
		if f.mintStatus != http.StatusCreated {
			w.WriteHeader(f.mintStatus)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      testToken,
			"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, fmt.Sprintf("/repos/%s/%s/actions/", testOwner, testRepo)):
		if f.rejectToken || r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/jobs") {
			f.serveJobs(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/logs") {
			for k, v := range f.logHeader {
				w.Header().Set(k, v)
			}
			if f.logStatus != 0 {
				w.WriteHeader(f.logStatus)
				return
			}
			_, _ = w.Write([]byte(f.log))
			return
		}
		http.NotFound(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeGitHub) serveJobs(w http.ResponseWriter, r *http.Request) {
	if f.jobsStatus != 0 {
		w.WriteHeader(f.jobsStatus)
		return
	}
	if got := r.URL.Query().Get("filter"); got != "latest" {
		f.t.Errorf("jobs filter = %q, want latest", got)
	}
	var page int
	_, _ = fmt.Sscanf(r.URL.Query().Get("page"), "%d", &page)
	var jobs []map[string]any
	if page >= 1 && page <= len(f.jobsPages) {
		jobs = f.jobsPages[page-1]
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"total_count": f.totalJobs, "jobs": jobs})
}

func testKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

func newTestClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	return New(Config{
		AppID:          "1234",
		InstallationID: testInstallationID,
		PrivateKeyPEM:  testKeyPEM(t),
		Owner:          testOwner,
		Repo:           testRepo,
		BaseURL:        srv.URL,
		HTTPClient:     srv.Client(),
	})
}

func job(id int64, name, conclusion string, steps ...map[string]any) map[string]any {
	return map[string]any{"id": id, "name": name, "status": "completed", "conclusion": conclusion, "steps": steps}
}

func step(n int, name, conclusion string) map[string]any {
	return map[string]any{"number": n, "name": name, "status": "completed", "conclusion": conclusion}
}

func TestRunJobs_ReturnsJobsAndSteps(t *testing.T) {
	f, srv := newFakeGitHub(t)
	f.totalJobs = 2
	f.jobsPages = [][]map[string]any{{
		job(1, "plan", "success", step(1, "Set up job", "success")),
		job(2, "build", "failure", step(1, "Set up job", "success"), step(2, "bazel build", "failure")),
	}}
	c := newTestClient(t, srv)

	jobs, err := c.RunJobs(context.Background(), 99)
	if err != nil {
		t.Fatalf("RunJobs: %v", err)
	}
	if len(jobs) != 2 {
		t.Fatalf("got %d jobs, want 2", len(jobs))
	}
	got := jobs[1]
	if got.ID != 2 || got.Name != "build" || got.Conclusion != "failure" {
		t.Errorf("job[1] = %+v, want id 2 build failure", got)
	}
	if len(got.Steps) != 2 || got.Steps[1].Name != "bazel build" || got.Steps[1].Conclusion != "failure" || got.Steps[1].Number != 2 {
		t.Errorf("job[1].Steps = %+v, want failing step 2 'bazel build'", got.Steps)
	}
}

func TestRunJobs_Paginates(t *testing.T) {
	f, srv := newFakeGitHub(t)
	first := make([]map[string]any, jobsPageSize)
	for i := range first {
		first[i] = job(int64(i+1), fmt.Sprintf("job-%d", i+1), "success")
	}
	f.jobsPages = [][]map[string]any{first, {job(int64(jobsPageSize+1), "last", "failure")}}
	f.totalJobs = jobsPageSize + 1
	c := newTestClient(t, srv)

	jobs, err := c.RunJobs(context.Background(), 99)
	if err != nil {
		t.Fatalf("RunJobs: %v", err)
	}
	if len(jobs) != jobsPageSize+1 || jobs[len(jobs)-1].Name != "last" {
		t.Fatalf("got %d jobs (last %q), want %d ending with 'last'", len(jobs), jobs[len(jobs)-1].Name, jobsPageSize+1)
	}
}

func TestInstallationToken_CachedAcrossCalls(t *testing.T) {
	f, srv := newFakeGitHub(t)
	f.log = "line\n"
	c := newTestClient(t, srv)
	for i := 0; i < 3; i++ {
		if _, err := c.JobLog(context.Background(), 7); err != nil {
			t.Fatalf("JobLog #%d: %v", i, err)
		}
	}
	if n := f.mints.Load(); n != 1 {
		t.Errorf("minted %d tokens, want 1", n)
	}
}

func TestJobLog_ReturnsLog(t *testing.T) {
	f, srv := newFakeGitHub(t)
	f.log = "2026-01-01T00:00:00Z step one\n2026-01-01T00:00:01Z ERROR boom\n"
	c := newTestClient(t, srv)

	got, err := c.JobLog(context.Background(), 7)
	if err != nil {
		t.Fatalf("JobLog: %v", err)
	}
	if got != f.log {
		t.Errorf("JobLog = %q, want %q", got, f.log)
	}
}

func TestJobLog_KeepsTailOfOversizedLog(t *testing.T) {
	f, srv := newFakeGitHub(t)
	f.log = strings.Repeat("x", maxLogBytes) + "TAIL"
	c := newTestClient(t, srv)

	got, err := c.JobLog(context.Background(), 7)
	if err != nil {
		t.Fatalf("JobLog: %v", err)
	}
	if len(got) != maxLogBytes || !strings.HasSuffix(got, "TAIL") {
		t.Errorf("JobLog len %d suffix %q, want len %d ending TAIL", len(got), got[len(got)-4:], maxLogBytes)
	}
}

func TestTypedErrors(t *testing.T) {
	tests := []struct {
		name  string
		setup func(f *fakeGitHub)
		call  func(c *Client) error
		want  error
	}{
		{"log 404 expired", func(f *fakeGitHub) { f.logStatus = http.StatusNotFound }, callJobLog, ErrLogsExpired},
		{"log 410 expired", func(f *fakeGitHub) { f.logStatus = http.StatusGone }, callJobLog, ErrLogsExpired},
		{"jobs 404 expired", func(f *fakeGitHub) { f.jobsStatus = http.StatusNotFound }, callRunJobs, ErrLogsExpired},
		{"jobs 500 unreachable", func(f *fakeGitHub) { f.jobsStatus = http.StatusBadGateway }, callRunJobs, ErrUnreachable},
		{"data 401 invalid", func(f *fakeGitHub) { f.rejectToken = true }, callJobLog, ErrCredentialInvalid},
		{"data 403 invalid", func(f *fakeGitHub) { f.logStatus = http.StatusForbidden }, callJobLog, ErrCredentialInvalid},
		{"mint 401 invalid", func(f *fakeGitHub) { f.mintStatus = http.StatusUnauthorized }, callRunJobs, ErrCredentialInvalid},
		{"mint 404 invalid", func(f *fakeGitHub) { f.mintStatus = http.StatusNotFound }, callJobLog, ErrCredentialInvalid},
		{"log 429 rate limited", func(f *fakeGitHub) { f.logStatus = http.StatusTooManyRequests }, callJobLog, ErrRateLimited},
		{"log 403 remaining 0 rate limited", func(f *fakeGitHub) {
			f.logStatus = http.StatusForbidden
			f.logHeader = map[string]string{"X-RateLimit-Remaining": "0"}
		}, callJobLog, ErrRateLimited},
		{"log 403 retry-after rate limited", func(f *fakeGitHub) {
			f.logStatus = http.StatusForbidden
			f.logHeader = map[string]string{"Retry-After": "60"}
		}, callJobLog, ErrRateLimited},
		{"log 403 remaining nonzero invalid", func(f *fakeGitHub) {
			f.logStatus = http.StatusForbidden
			f.logHeader = map[string]string{"X-RateLimit-Remaining": "4999"}
		}, callJobLog, ErrCredentialInvalid},
		{"mint 429 rate limited", func(f *fakeGitHub) { f.mintStatus = http.StatusTooManyRequests }, callRunJobs, ErrRateLimited},
		{"mint 503 unreachable", func(f *fakeGitHub) { f.mintStatus = http.StatusServiceUnavailable }, callJobLog, ErrUnreachable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, srv := newFakeGitHub(t)
			tt.setup(f)
			err := tt.call(newTestClient(t, srv))
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want errors.Is %v", err, tt.want)
			}
		})
	}
}

func callJobLog(c *Client) error {
	_, err := c.JobLog(context.Background(), 7)
	return err
}

func callRunJobs(c *Client) error {
	_, err := c.RunJobs(context.Background(), 99)
	return err
}

func TestUnauthorizedDropsCachedToken(t *testing.T) {
	f, srv := newFakeGitHub(t)
	f.log = "ok"
	c := newTestClient(t, srv)
	if _, err := c.JobLog(context.Background(), 7); err != nil {
		t.Fatalf("JobLog: %v", err)
	}
	f.rejectToken = true
	if err := callJobLog(c); !errors.Is(err, ErrCredentialInvalid) {
		t.Fatalf("err = %v, want ErrCredentialInvalid", err)
	}
	f.rejectToken = false
	if _, err := c.JobLog(context.Background(), 7); err != nil {
		t.Fatalf("JobLog after re-mint: %v", err)
	}
	if n := f.mints.Load(); n != 2 {
		t.Errorf("minted %d tokens, want 2 (re-mint after 401)", n)
	}
}

func TestCredentialMissing_NoNetwork(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)
	c := New(Config{Owner: testOwner, Repo: testRepo, BaseURL: srv.URL})

	if err := callRunJobs(c); !errors.Is(err, ErrCredentialMissing) {
		t.Errorf("RunJobs err = %v, want ErrCredentialMissing", err)
	}
	if err := callJobLog(c); !errors.Is(err, ErrCredentialMissing) {
		t.Errorf("JobLog err = %v, want ErrCredentialMissing", err)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("GitHub contacted %d times with no credential, want 0", n)
	}
}

func TestCredentialInvalid_PartialOrMalformed(t *testing.T) {
	_, srv := newFakeGitHub(t)
	tests := []struct {
		name string
		cfg  Config
	}{
		{"missing key", Config{AppID: "1", InstallationID: testInstallationID}},
		{"missing installation", Config{AppID: "1", PrivateKeyPEM: testKeyPEM(t)}},
		{"garbage key", Config{AppID: "1", InstallationID: testInstallationID, PrivateKeyPEM: "not a pem"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.cfg.BaseURL, tt.cfg.Owner, tt.cfg.Repo = srv.URL, testOwner, testRepo
			if err := callJobLog(New(tt.cfg)); !errors.Is(err, ErrCredentialInvalid) {
				t.Fatalf("err = %v, want ErrCredentialInvalid", err)
			}
		})
	}
}

func TestParsePrivateKeyPEM_AcceptsPKCS8(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parsePrivateKeyPEM(string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))); err != nil {
		t.Fatalf("parse PKCS#8: %v", err)
	}
}

func TestUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close()
	c := New(Config{AppID: "1", InstallationID: testInstallationID, PrivateKeyPEM: testKeyPEM(t), Owner: testOwner, Repo: testRepo, BaseURL: base})
	if err := callJobLog(c); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v, want ErrUnreachable", err)
	}
}
