package fakes

import (
	"context"
	"sync"
)

// TesterNumbers is a fake NumberSource for calling/dial. It answers Number, or
// Err when one is set, and records every user id it was asked for.
type TesterNumbers struct {
	mu     sync.Mutex
	number string
	err    error
	asked  []string
}

// NewTesterNumbers returns a fake that answers number for every user id.
func NewTesterNumbers(number string) *TesterNumbers {
	return &TesterNumbers{number: number}
}

// SetNumber makes later calls answer number and clears any error.
func (t *TesterNumbers) SetNumber(number string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.number = number
	t.err = nil
}

// SetError makes later calls fail with err.
func (t *TesterNumbers) SetError(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.err = err
}

// Asked returns a copy of every user id asked for so far.
func (t *TesterNumbers) Asked() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.asked...)
}

// TesterNumber records userID and returns the configured number or error.
func (t *TesterNumbers) TesterNumber(_ context.Context, userID string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.asked = append(t.asked, userID)
	if t.err != nil {
		return "", t.err
	}
	return t.number, nil
}
