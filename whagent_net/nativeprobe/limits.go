package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Limits is what a person approved for the paid runs. Every field is required.
type Limits struct {
	MaxUSD   float64
	MaxRuns  int
	Model    string
	Provider string
}

// Validate refuses anything left unset, so no run starts on a default.
func (l Limits) Validate() error {
	var errs []error
	if l.MaxUSD <= 0 {
		errs = append(errs, errors.New("-max-usd is required and must be above zero"))
	}
	if l.MaxRuns <= 0 {
		errs = append(errs, errors.New("-max-runs is required and must be above zero"))
	}
	if l.Model == "" {
		errs = append(errs, errors.New("-model is required"))
	}
	if l.Provider == "" {
		errs = append(errs, errors.New("-provider is required"))
	}
	return errors.Join(errs...)
}

// Run is one connection attempt. It holds measurements only, never words or
// audio.
type Run struct {
	Number       int               `json:"number"`
	Scenario     string            `json:"scenario"`
	StartedAt    time.Time         `json:"started_at"`
	Model        string            `json:"model"`
	Provider     string            `json:"provider"`
	ReservedUSD  float64           `json:"reserved_usd"`
	SessionID    string            `json:"session_id,omitempty"`
	OpenSeconds  float64           `json:"open_seconds,omitempty"`
	EstimatedUSD float64           `json:"estimated_usd,omitempty"`
	BilledUSD    *float64          `json:"billed_usd,omitempty"`
	Results      map[string]string `json:"results,omitempty"`
}

// spent is the charge when known. Until then it is the larger of the estimate
// and the reservation, so an unsettled run can never look cheap.
func (r Run) spent() float64 {
	if r.BilledUSD != nil {
		return *r.BilledUSD
	}
	return max(r.EstimatedUSD, r.ReservedUSD)
}

// Ledger counts runs and spend across invocations of the command.
type Ledger struct {
	path string
	Runs []Run `json:"runs"`
	// Totals compare the recorded charges with the key's own usage.
	Totals []Total `json:"totals,omitempty"`
}

// Total is one reading of both sides, in USD.
type Total struct {
	At          time.Time `json:"at"`
	ChargesUSD  float64   `json:"charges_usd"`
	KeyUsageUSD float64   `json:"key_usage_usd"`
}

// OpenLedger reads the ledger, or starts an empty one if the file is missing.
func OpenLedger(path string) (*Ledger, error) {
	if path == "" {
		return nil, errors.New("-ledger is required")
	}
	l := &Ledger{path: path}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read ledger: %w", err)
	}
	if err := json.Unmarshal(b, l); err != nil {
		return nil, fmt.Errorf("read ledger: %w", err)
	}
	return l, nil
}

// Spent totals every recorded run.
func (l *Ledger) Spent() float64 {
	var total float64
	for _, r := range l.Runs {
		total += r.spent()
	}
	return total
}

// Begin records a run before any connection is made, so a crash still counts.
// It refuses when the run count is used up or the reservation would pass the
// ceiling.
func (l *Ledger) Begin(lim Limits, scenario string, reserveUSD float64, now time.Time) (*Run, error) {
	if err := lim.Validate(); err != nil {
		return nil, err
	}
	if len(l.Runs) >= lim.MaxRuns {
		return nil, fmt.Errorf("run count used up: %d of %d", len(l.Runs), lim.MaxRuns)
	}
	if spent := l.Spent(); spent+reserveUSD > lim.MaxUSD {
		return nil, fmt.Errorf("ceiling: %.4f USD spent plus %.4f USD for this run passes %.4f USD", spent, reserveUSD, lim.MaxUSD)
	}
	l.Runs = append(l.Runs, Run{
		Number: len(l.Runs) + 1, Scenario: scenario, StartedAt: now.UTC(),
		Model: lim.Model, Provider: lim.Provider, ReservedUSD: reserveUSD,
		Results: map[string]string{},
	})
	if err := l.Save(); err != nil {
		return nil, err
	}
	return &l.Runs[len(l.Runs)-1], nil
}

// Save replaces the ledger file in one step.
func (l *Ledger) Save() error {
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, l.path)
}
