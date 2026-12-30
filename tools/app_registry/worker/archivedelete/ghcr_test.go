package archivedelete

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func TestGHCRAdapterDeleteSuccess(t *testing.T) {
	var deleteCalls atomic.Int32
	var gotAuth, gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if r.URL.Path != "/orgs/acme/packages/container/registry/versions" {
				t.Errorf("unexpected list GET path %q", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			fmt.Fprint(w, `[{"id":42,"name":"1.0.0","metadata":{"container":{"tags":["1.0.0"]}}}]`)
		case http.MethodDelete:
			deleteCalls.Add(1)
			gotAuth = r.Header.Get("Authorization")
			gotMethod = r.Method
			gotPath = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	defer srv.Close()

	adapter, err := NewGHCRAdapter(GHCRConfig{Token: "ghp_secret", APIBaseURL: srv.URL})
	if err != nil {
		t.Fatalf("NewGHCRAdapter: %v", err)
	}
	res, err := adapter.Delete(context.Background(), repository.ArchiveCandidate{
		ArtifactID:      "artifact-1",
		StorageBackend:  repository.StorageBackendGHCR,
		TargetReference: "ghcr.io/acme/registry:1.0.0",
		Version:         "1.0.0",
	})
	if err != nil {
		t.Fatalf("Delete returned error: %v", err)
	}
	if res.Status != OutcomeDeleted {
		t.Fatalf("status = %q, want %q", res.Status, OutcomeDeleted)
	}
	if deleteCalls.Load() != 1 {
		t.Fatalf("delete calls = %d, want 1", deleteCalls.Load())
	}
	if gotMethod != http.MethodDelete || gotPath != "/orgs/acme/packages/container/registry/versions/42" {
		t.Fatalf("delete request = %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer ghp_secret" {
		t.Fatalf("authorization header = %q", gotAuth)
	}
}

func TestGHCRAdapterDeleteNotFoundIsIdempotentSuccess(t *testing.T) {
	t.Run("package absent", func(t *testing.T) {
		var deleteCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				deleteCalls.Add(1)
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		adapter, err := NewGHCRAdapter(GHCRConfig{Token: "ghp_secret", APIBaseURL: srv.URL})
		if err != nil {
			t.Fatalf("NewGHCRAdapter: %v", err)
		}
		res, err := adapter.Delete(context.Background(), repository.ArchiveCandidate{
			ArtifactID:      "artifact-1",
			TargetReference: "ghcr.io/acme/registry:1.0.0",
		})
		if err != nil {
			t.Fatalf("Delete returned error: %v", err)
		}
		if res.Status != OutcomeDeleted {
			t.Fatalf("status = %q, want %q", res.Status, OutcomeDeleted)
		}
		if deleteCalls.Load() != 0 {
			t.Fatalf("delete calls = %d, want 0", deleteCalls.Load())
		}
	})

	t.Run("version delete returns 404", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				fmt.Fprint(w, `[{"id":7,"metadata":{"container":{"tags":["2.0.0"]}}}]`)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		adapter, err := NewGHCRAdapter(GHCRConfig{Token: "ghp_secret", APIBaseURL: srv.URL})
		if err != nil {
			t.Fatalf("NewGHCRAdapter: %v", err)
		}
		res, err := adapter.Delete(context.Background(), repository.ArchiveCandidate{
			ArtifactID:      "artifact-1",
			TargetReference: "ghcr.io/acme/registry:2.0.0",
		})
		if err != nil {
			t.Fatalf("Delete returned error: %v", err)
		}
		if res.Status != OutcomeDeleted {
			t.Fatalf("status = %q, want %q", res.Status, OutcomeDeleted)
		}
	})

	t.Run("tag already absent", func(t *testing.T) {
		var deleteCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet:
				fmt.Fprint(w, `[{"id":7,"metadata":{"container":{"tags":["other"]}}}]`)
			case http.MethodDelete:
				deleteCalls.Add(1)
			}
		}))
		defer srv.Close()

		adapter, err := NewGHCRAdapter(GHCRConfig{Token: "ghp_secret", APIBaseURL: srv.URL})
		if err != nil {
			t.Fatalf("NewGHCRAdapter: %v", err)
		}
		res, err := adapter.Delete(context.Background(), repository.ArchiveCandidate{
			ArtifactID:      "artifact-1",
			TargetReference: "ghcr.io/acme/registry:gone",
		})
		if err != nil {
			t.Fatalf("Delete returned error: %v", err)
		}
		if res.Status != OutcomeDeleted {
			t.Fatalf("status = %q, want %q", res.Status, OutcomeDeleted)
		}
		if deleteCalls.Load() != 0 {
			t.Fatalf("delete calls = %d, want 0", deleteCalls.Load())
		}
	})
}

func TestGHCRAdapterErrorClassification(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		wantTrans bool
		wantPerm  bool
	}{
		{name: "server error is transient", status: http.StatusInternalServerError, wantTrans: true},
		{name: "rate limit is transient", status: http.StatusTooManyRequests, wantTrans: true},
		{name: "timeout is transient", status: http.StatusRequestTimeout, wantTrans: true},
		{name: "forbidden is permanent", status: http.StatusForbidden, wantPerm: true},
		{name: "bad request is permanent", status: http.StatusBadRequest, wantPerm: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					fmt.Fprint(w, `[{"id":9,"metadata":{"container":{"tags":["1.0.0"]}}}]`)
					return
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, "denied")
			}))
			defer srv.Close()

			adapter, err := NewGHCRAdapter(GHCRConfig{Token: "ghp_secret", APIBaseURL: srv.URL})
			if err != nil {
				t.Fatalf("NewGHCRAdapter: %v", err)
			}
			_, err = adapter.Delete(context.Background(), repository.ArchiveCandidate{
				ArtifactID:      "artifact-1",
				TargetReference: "ghcr.io/acme/registry:1.0.0",
			})
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if tc.wantTrans && !IsTransient(err) {
				t.Fatalf("expected transient error, got %v", err)
			}
			if tc.wantPerm && !IsPermanent(err) {
				t.Fatalf("expected permanent error, got %v", err)
			}
			if tc.wantTrans && IsPermanent(err) {
				t.Fatalf("error should not be permanent: %v", err)
			}
			if tc.wantPerm && IsTransient(err) {
				t.Fatalf("error should not be transient: %v", err)
			}
		})
	}
}

func TestGHCRAdapterListErrorClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	adapter, err := NewGHCRAdapter(GHCRConfig{Token: "ghp_secret", APIBaseURL: srv.URL})
	if err != nil {
		t.Fatalf("NewGHCRAdapter: %v", err)
	}
	_, err = adapter.Delete(context.Background(), repository.ArchiveCandidate{
		ArtifactID:      "artifact-1",
		TargetReference: "ghcr.io/acme/registry:1.0.0",
	})
	if !IsTransient(err) {
		t.Fatalf("expected transient error, got %v", err)
	}
}

func TestNewGHCRAdapterValidation(t *testing.T) {
	if _, err := NewGHCRAdapter(GHCRConfig{}); err == nil {
		t.Fatal("expected error for missing token")
	}
	if _, err := NewGHCRAdapter(GHCRConfig{Token: "t", APIBaseURL: "://bad"}); err == nil {
		t.Fatal("expected error for invalid base URL")
	}
	adapter, err := NewGHCRAdapter(GHCRConfig{Token: "t"})
	if err != nil {
		t.Fatalf("NewGHCRAdapter: %v", err)
	}
	if adapter.Backend() != repository.StorageBackendGHCR {
		t.Fatalf("backend = %q", adapter.Backend())
	}
}

func TestParseGHCRReference(t *testing.T) {
	tests := []struct {
		ref         string
		fallbackTag string
		want        ghcrPackageRef
		wantErr     bool
	}{
		{ref: "ghcr.io/acme/registry:1.0.0", want: ghcrPackageRef{Owner: "acme", Package: "registry", Tag: "1.0.0"}},
		{ref: "acme/registry@1.2.3", want: ghcrPackageRef{Owner: "acme", Package: "registry", Tag: "1.2.3"}},
		{ref: "acme/registry", fallbackTag: "v9", want: ghcrPackageRef{Owner: "acme", Package: "registry", Tag: "v9"}},
		{ref: "", wantErr: true},
		{ref: "acme", wantErr: true},
		{ref: "acme/registry", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.ref, func(t *testing.T) {
			got, err := parseGHCRReference(tc.ref, tc.fallbackTag)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
