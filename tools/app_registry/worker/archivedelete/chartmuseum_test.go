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

func TestChartMuseumAdapterDeleteSuccess(t *testing.T) {
	var deleteCalls atomic.Int32
	var gotPath, gotUser, gotPass string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("unexpected method %s", r.Method)
		}
		deleteCalls.Add(1)
		gotPath = r.URL.Path
		gotUser, gotPass, _ = r.BasicAuth()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	adapter, err := NewChartMuseumAdapter(ChartMuseumConfig{
		BaseURL:  srv.URL,
		Username: "deleter",
		Password: "secret",
	})
	if err != nil {
		t.Fatalf("NewChartMuseumAdapter: %v", err)
	}
	res, err := adapter.Delete(context.Background(), repository.ArchiveCandidate{
		ArtifactID:      "artifact-1",
		StorageBackend:  repository.StorageBackendChartMuseum,
		TargetReference: "charts/mychart:1.2.3",
		Version:         "1.2.3",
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
	if gotPath != "/api/charts/mychart/1.2.3" {
		t.Fatalf("delete path = %q", gotPath)
	}
	if gotUser != "deleter" || gotPass != "secret" {
		t.Fatalf("basic auth = %q/%q", gotUser, gotPass)
	}
}

func TestChartMuseumAdapterDeleteNotFoundIsIdempotentSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	adapter, err := NewChartMuseumAdapter(ChartMuseumConfig{
		BaseURL:  srv.URL,
		Username: "deleter",
		Password: "secret",
	})
	if err != nil {
		t.Fatalf("NewChartMuseumAdapter: %v", err)
	}
	res, err := adapter.Delete(context.Background(), repository.ArchiveCandidate{
		ArtifactID:      "artifact-1",
		TargetReference: "mychart",
		Version:         "1.2.3",
	})
	if err != nil {
		t.Fatalf("Delete returned error: %v", err)
	}
	if res.Status != OutcomeDeleted {
		t.Fatalf("status = %q, want %q", res.Status, OutcomeDeleted)
	}
}

func TestChartMuseumAdapterErrorClassification(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		wantTrans bool
		wantPerm  bool
	}{
		{name: "server error is transient", status: http.StatusBadGateway, wantTrans: true},
		{name: "rate limit is transient", status: http.StatusTooManyRequests, wantTrans: true},
		{name: "unauthorized is permanent", status: http.StatusUnauthorized, wantPerm: true},
		{name: "forbidden is permanent", status: http.StatusForbidden, wantPerm: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, "backend rejected request")
			}))
			defer srv.Close()

			adapter, err := NewChartMuseumAdapter(ChartMuseumConfig{
				BaseURL:  srv.URL,
				Username: "deleter",
				Password: "secret",
			})
			if err != nil {
				t.Fatalf("NewChartMuseumAdapter: %v", err)
			}
			_, err = adapter.Delete(context.Background(), repository.ArchiveCandidate{
				ArtifactID:      "artifact-1",
				TargetReference: "mychart",
				Version:         "1.2.3",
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
		})
	}
}

func TestNewChartMuseumAdapterValidation(t *testing.T) {
	if _, err := NewChartMuseumAdapter(ChartMuseumConfig{}); err == nil {
		t.Fatal("expected error for missing base URL")
	}
	if _, err := NewChartMuseumAdapter(ChartMuseumConfig{BaseURL: "https://charts.example.com"}); err == nil {
		t.Fatal("expected error for missing credentials")
	}
	adapter, err := NewChartMuseumAdapter(ChartMuseumConfig{
		BaseURL:  "https://charts.example.com",
		Username: "u",
		Password: "p",
	})
	if err != nil {
		t.Fatalf("NewChartMuseumAdapter: %v", err)
	}
	if adapter.Backend() != repository.StorageBackendChartMuseum {
		t.Fatalf("backend = %q", adapter.Backend())
	}
}

func TestParseChartMuseumReference(t *testing.T) {
	tests := []struct {
		ref             string
		fallbackVersion string
		wantName        string
		wantVersion     string
		wantErr         bool
	}{
		{ref: "mychart", fallbackVersion: "1.2.3", wantName: "mychart", wantVersion: "1.2.3"},
		{ref: "mychart:1.2.3", wantName: "mychart", wantVersion: "1.2.3"},
		{ref: "mychart@1.2.3", wantName: "mychart", wantVersion: "1.2.3"},
		{ref: "https://charts.example.com/charts/mychart", fallbackVersion: "1.2.3", wantName: "mychart", wantVersion: "1.2.3"},
		{ref: "charts/mychart", fallbackVersion: "1.2.3", wantName: "mychart", wantVersion: "1.2.3"},
		{ref: "", wantErr: true},
		{ref: "mychart", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.ref, func(t *testing.T) {
			name, version, err := parseChartMuseumReference(tc.ref, tc.fallbackVersion)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q/%q", name, version)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if name != tc.wantName || version != tc.wantVersion {
				t.Fatalf("got %q/%q, want %q/%q", name, version, tc.wantName, tc.wantVersion)
			}
		})
	}
}
