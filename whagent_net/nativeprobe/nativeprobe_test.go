package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const testKey = "sk-or-test-secret"

// fakeProvider counts every request and plays a minimal realtime session.
func fakeProvider(t *testing.T) (*httptest.Server, *atomic.Int32, *atomic.Value) {
	t.Helper()
	var hits atomic.Int32
	var query atomic.Value
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch {
		case strings.HasPrefix(r.URL.Path, "/key"):
			_, _ = w.Write([]byte(`{"data":{"usage":0.25}}`))
			return
		case strings.HasPrefix(r.URL.Path, "/generation"):
			_, _ = w.Write([]byte(`{"data":{"total_cost":0.002}}`))
			return
		}
		query.Store(r.URL.Query())
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		_ = ws.WriteJSON(map[string]any{"type": "openrouter.session.started", "session_id": "real-session-id"})
		for {
			var in map[string]any
			if ws.ReadJSON(&in) != nil {
				return
			}
			if in["type"] == "session.update" {
				// The scenario may close as soon as it sees session.updated.
				_ = ws.WriteJSON(map[string]any{"type": "openrouter.session.cost", "cost_dollars": 0.001, "duration_ms": 700})
				_ = ws.WriteJSON(map[string]any{"type": "session.updated", "session": map[string]any{"model": "m"}})
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &hits, &query
}

func args(srv *httptest.Server, dir string, extra ...string) []string {
	return append([]string{
		"-ledger", filepath.Join(dir, "ledger.json"), "-clips", filepath.Join(dir, "clips"),
		"-realtime-url", "ws" + strings.TrimPrefix(srv.URL, "http") + "/realtime", "-api-url", srv.URL,
	}, extra...)
}

func TestRefusesWithoutApprovalAndMakesNoRequest(t *testing.T) {
	approved := map[string]string{"-max-usd": "1", "-max-runs": "2", "-model": "m", "-provider": "p"}
	for missing := range approved {
		t.Run("without "+missing, func(t *testing.T) {
			srv, hits, _ := fakeProvider(t)
			a := args(srv, t.TempDir(), "-scenario", "short")
			for k, v := range approved {
				if k != missing {
					a = append(a, k, v)
				}
			}
			err := run(context.Background(), a, testKey, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), missing) {
				t.Fatalf("error = %v, want one naming %s", err, missing)
			}
			if n := hits.Load(); n != 0 {
				t.Fatalf("made %d requests, want none", n)
			}
		})
	}
}

func TestStopsAtRunCountAndCeilingWithoutConnecting(t *testing.T) {
	for name, limits := range map[string][]string{
		"run count used up": {"-max-usd", "1", "-max-runs", "1"},
		"ceiling":           {"-max-usd", "0.04", "-max-runs", "9"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, hits, _ := fakeProvider(t)
			a := args(srv, t.TempDir(), append(limits, "-scenario", "short", "-model", "m", "-provider", "p")...)
			if err := run(context.Background(), a, testKey, &bytes.Buffer{}); err != nil {
				t.Fatalf("first run: %v", err)
			}
			before := hits.Load()
			err := run(context.Background(), a, testKey, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("second run error = %v, want %q", err, name)
			}
			if hits.Load() != before {
				t.Fatal("a refused run made a request")
			}
		})
	}
}

func TestPinsProviderAndSettlesBySession(t *testing.T) {
	srv, _, query := fakeProvider(t)
	dir := t.TempDir()
	base := []string{"-max-usd", "1", "-max-runs", "3", "-model", "m", "-provider", "p"}
	var out bytes.Buffer
	shapes := filepath.Join(dir, "shapes")
	if err := run(context.Background(), args(srv, dir, append(base, "-scenario", "short", "-shapes", shapes)...), testKey, &out); err != nil {
		t.Fatal(err)
	}
	q := query.Load().(interface{ Get(string) string })
	if q.Get("model") != "m" || q.Get("provider") != `{"allow_fallbacks":false,"only":["p"]}` {
		t.Fatalf("model %q provider %q", q.Get("model"), q.Get("provider"))
	}
	if err := run(context.Background(), args(srv, dir, append(base, "-scenario", "settle")...), testKey, &out); err != nil {
		t.Fatal(err)
	}
	l, err := OpenLedger(filepath.Join(dir, "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	if r := l.Runs[0]; r.SessionID != "real-session-id" || r.BilledUSD == nil || *r.BilledUSD != 0.002 || r.EstimatedUSD != 0.001 {
		t.Fatalf("run = %+v", r)
	}
	if len(l.Totals) != 1 || l.Totals[0].ChargesUSD != 0.002 || l.Totals[0].KeyUsageUSD != 0.25 {
		t.Fatalf("totals = %+v, want one reading of 0.002 and 0.25", l.Totals)
	}
	shape, err := os.ReadFile(filepath.Join(shapes, "short-run1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(shape), "real-session-id") || strings.Contains(out.String()+string(shape), testKey) {
		t.Fatal("a real id or the key reached the output")
	}
}

func TestUnsettledRunCountsItsReservation(t *testing.T) {
	l, err := OpenLedger(filepath.Join(t.TempDir(), "l.json"))
	if err != nil {
		t.Fatal(err)
	}
	lim := Limits{MaxUSD: 1, MaxRuns: 5, Model: "m", Provider: "p"}
	r, err := l.Begin(lim, "short", 0.3, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r.EstimatedUSD = 0.01
	if l.Spent() != 0.3 {
		t.Fatalf("spent = %v, want the reservation until the charge is known", l.Spent())
	}
}

func TestScrubRemovesAudioAndKeepsIDLinks(t *testing.T) {
	var s scrubber
	in := map[string]any{"type": "response.output_audio.delta", "item_id": "item_secret", "delta": "QUJDRA=="}
	a, _ := json.Marshal(s.scrub("", in))
	b, _ := json.Marshal(s.scrub("", map[string]any{"type": "x", "item": map[string]any{"id": "item_secret"}}))
	if strings.Contains(string(a), "QUJDRA") || strings.Contains(string(a)+string(b), "item_secret") {
		t.Fatalf("leaked: %s %s", a, b)
	}
	if !strings.Contains(string(a), "id_1") || !strings.Contains(string(b), "id_1") {
		t.Fatalf("ids no longer link: %s %s", a, b)
	}
}

func TestReservationsCoverTheLongestRun(t *testing.T) {
	const usdPerMinute = 0.08
	for name, sc := range scenarios {
		if need := sc.maxOpen.Minutes() * usdPerMinute; sc.reserveUSD < need {
			t.Errorf("%s reserves %.3f USD but can cost %.3f USD", name, sc.reserveUSD, need)
		}
	}
}
