// Command nativeprobe measures one native speech route on OpenRouter Realtime
// before anything is built on it. It is throwaway measurement code run by hand
// under a written spending approval, and is never deployed.
//
// It spends money. It refuses to start without a ceiling, a run count, a model
// and a provider, and it counts runs in a ledger across invocations.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	defaultRealtimeURL = "wss://openrouter.ai/api/alpha/realtime"
	defaultAPIURL      = "https://openrouter.ai/api/v1"
)

type options struct {
	limits      Limits
	ledger      string
	clips       string
	shapes      string
	scenario    string
	realtimeURL string
	apiURL      string
	key         string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv("OPENROUTER_API_KEY"), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "nativeprobe:", err)
		stop()
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, key string, out io.Writer) error {
	o := options{key: key}
	fs := flag.NewFlagSet("nativeprobe", flag.ContinueOnError)
	fs.Float64Var(&o.limits.MaxUSD, "max-usd", 0, "approved spending ceiling in USD, over all runs (required)")
	fs.IntVar(&o.limits.MaxRuns, "max-runs", 0, "approved number of connections, over all runs (required)")
	fs.StringVar(&o.limits.Model, "model", "", "approved model (required)")
	fs.StringVar(&o.limits.Provider, "provider", "", "approved provider slug (required)")
	fs.StringVar(&o.ledger, "ledger", "", "file that counts runs and spend; keep it outside the repo (required)")
	fs.StringVar(&o.clips, "clips", "", "directory for synthetic speech; keep it outside the repo (required)")
	fs.StringVar(&o.shapes, "shapes", "", "directory for message shapes with audio and ids removed (optional)")
	fs.StringVar(&o.scenario, "scenario", "", "one of: "+strings.Join(scenarioNames(), ", ")+"; or: table, settle")
	fs.StringVar(&o.realtimeURL, "realtime-url", defaultRealtimeURL, "realtime endpoint")
	fs.StringVar(&o.apiURL, "api-url", defaultAPIURL, "REST endpoint")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ledger, err := OpenLedger(o.ledger)
	if err != nil {
		return err
	}
	if o.scenario == "table" {
		printTable(out, ledger)
		return nil
	}
	if err := o.limits.Validate(); err != nil {
		return err
	}
	if o.key == "" {
		return errors.New("OPENROUTER_API_KEY is not set")
	}
	if o.scenario == "settle" {
		return settle(ctx, o, ledger, out)
	}
	sc, ok := scenarios[o.scenario]
	if !ok {
		return fmt.Errorf("unknown -scenario %q", o.scenario)
	}
	if o.clips == "" {
		return errors.New("-clips is required")
	}
	return runScenario(ctx, o, ledger, sc, out)
}

func runScenario(ctx context.Context, o options, ledger *Ledger, sc scenario, out io.Writer) error {
	rec, err := ledger.Begin(o.limits, o.scenario, sc.reserveUSD, time.Now())
	if err != nil {
		return err
	}
	before, beforeErr := keyUsage(ctx, o)

	ctx, cancel := context.WithTimeout(ctx, sc.maxOpen)
	defer cancel()
	conn, err := Dial(ctx, o.realtimeURL, o.key, o.limits)
	if err != nil {
		var refused *RefusedError
		if errors.As(err, &refused) {
			zero := 0.0
			rec.BilledUSD = &zero
		}
		rec.Results["connect"] = err.Error()
		return errors.Join(err, ledger.Save())
	}
	rec.Results["connect"] = fmt.Sprintf("open after %d ms", conn.Elapsed().Milliseconds())

	p := &probe{conn: conn, opts: o, results: rec.Results}
	scErr := sc.run(ctx, p)
	rec.OpenSeconds = conn.Close().Seconds()
	if scErr != nil {
		rec.Results["error"] = scErr.Error()
	}
	for _, e := range conn.Since(0) {
		switch e.Type {
		case "openrouter.session.started":
			rec.SessionID = e.str("session_id")
		case "openrouter.session.cost":
			if v, ok := e.Body["cost_dollars"].(float64); ok {
				rec.EstimatedUSD = v
			}
		}
	}
	if beforeErr == nil {
		rec.Results["key usage before"] = fmt.Sprintf("%.6f", before)
	}
	if o.shapes != "" {
		if err := writeShapes(filepath.Join(o.shapes, fmt.Sprintf("%s-run%d.jsonl", o.scenario, rec.Number)), conn.Since(0)); err != nil {
			scErr = errors.Join(scErr, err)
		}
	}
	printRun(out, *rec)
	return errors.Join(scErr, ledger.Save())
}

// keyUsage reads the account's own total for this key, in USD.
func keyUsage(ctx context.Context, o options) (float64, error) {
	body, status, err := apiGet(ctx, o, "/key")
	if err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("key usage: status %d: %w", status, err)
	}
	v, ok := dig(body, "data", "usage").(float64)
	if !ok {
		return 0, errors.New("key usage: missing")
	}
	return v, nil
}

func apiGet(ctx context.Context, o options, path string) (map[string]any, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(o.apiURL, "/")+path, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+o.key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
	return body, resp.StatusCode, nil
}

// settle reads back the charge of each connection by its session id, and
// prints the key's own usage total to reconcile against.
func settle(ctx context.Context, o options, ledger *Ledger, out io.Writer) error {
	for i := range ledger.Runs {
		r := &ledger.Runs[i]
		if r.SessionID == "" || r.BilledUSD != nil {
			continue
		}
		body, status, err := apiGet(ctx, o, "/generation?id="+url.QueryEscape(r.SessionID))
		if err != nil {
			return err
		}
		cost, ok := dig(body, "data", "total_cost").(float64)
		if !ok {
			fmt.Fprintf(out, "run %d: no charge by session id yet (HTTP %d)\n", r.Number, status)
			continue
		}
		r.BilledUSD = &cost
		r.Results["charge record"] = fmt.Sprintf("%v via %v, %v ms billed, %v input and %v output tokens, ended %v",
			dig(body, "data", "model"), dig(body, "data", "provider_name"), dig(body, "data", "billed_duration_ms"),
			dig(body, "data", "tokens_prompt"), dig(body, "data", "tokens_completion"), dig(body, "data", "native_finish_reason"))
		r.Results["settled after"] = time.Since(r.StartedAt).Round(time.Second).String() + " at most"
		fmt.Fprintf(out, "run %d: charged %.6f USD for %.1f s\n", r.Number, cost, r.OpenSeconds)
	}
	total, err := keyUsage(ctx, o)
	if err != nil {
		return err
	}
	ledger.Totals = append(ledger.Totals, Total{At: time.Now().UTC(), ChargesUSD: ledger.Spent(), KeyUsageUSD: total})
	fmt.Fprintf(out, "ledger total %.6f USD; key usage %.6f USD\n", ledger.Spent(), total)
	return ledger.Save()
}

func writeShapes(path string, events []Event) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	var s scrubber
	for _, e := range events {
		if err := enc.Encode(map[string]any{"at_ms": e.At.Milliseconds(), "event": s.scrub("", e.Body)}); err != nil {
			return err
		}
	}
	return w.Flush()
}

func printRun(out io.Writer, r Run) {
	billed := "unknown"
	if r.BilledUSD != nil {
		billed = fmt.Sprintf("%.6f", *r.BilledUSD)
	}
	fmt.Fprintf(out, "run %d  %s  %s  %s via %s  open %.1f s  estimate %.6f  billed %s\n",
		r.Number, r.Scenario, r.StartedAt.Format(time.RFC3339), r.Model, r.Provider, r.OpenSeconds, r.EstimatedUSD, billed)
	keys := make([]string, 0, len(r.Results))
	for k := range r.Results {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(out, "  %-44s %s\n", k, r.Results[k])
	}
}

func printTable(out io.Writer, l *Ledger) {
	for _, r := range l.Runs {
		printRun(out, r)
	}
	for _, t := range l.Totals {
		fmt.Fprintf(out, "at %s  charges %.6f USD  key usage %.6f USD\n", t.At.Format(time.RFC3339), t.ChargesUSD, t.KeyUsageUSD)
	}
	fmt.Fprintf(out, "%d runs, %.6f USD counted\n", len(l.Runs), l.Spent())
}
