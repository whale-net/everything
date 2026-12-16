package confirm

import (
	"context"
	"time"
)

// Pending is what an unconfirmed call returns: the preview of what a
// confirmed call would do, and the token that confirms it.
type Pending[P any] struct {
	Preview           P         `json:"preview"`
	ConfirmationToken string    `json:"confirmation_token"`
	ExpiresAt         time.Time `json:"expires_at"`
}

// Outcome is the result of Gate: exactly one of Pending or Result is set.
type Outcome[P, R any] struct {
	Pending *Pending[P] `json:"pending,omitempty"`
	Result  *R          `json:"result,omitempty"`
}

// Call describes one mutating tool call for Gate. Args must be the tool's
// full input; its TokenField, if any, is excluded from the binding.
type Call struct {
	Tool    string
	Args    any
	Token   string
	Subject string
}

// Gate is the preview/confirm pattern every mutating tool follows. Without
// a token it runs only preview and returns it with a fresh token; with a
// token it runs perform only after Verify succeeds. preview must not write
// to the registry; a refused or failed Verify never reaches perform.
func Gate[P, R any](
	ctx context.Context,
	c *Confirmer,
	call Call,
	preview func(context.Context) (P, error),
	perform func(context.Context) (R, error),
) (Outcome[P, R], error) {
	if call.Token == "" {
		p, err := preview(ctx)
		if err != nil {
			return Outcome[P, R]{}, err
		}
		tok, expires, err := c.issue(call.Tool, call.Args, call.Subject)
		if err != nil {
			return Outcome[P, R]{}, err
		}
		return Outcome[P, R]{Pending: &Pending[P]{Preview: p, ConfirmationToken: tok, ExpiresAt: expires}}, nil
	}
	if err := c.Verify(call.Token, call.Tool, call.Args, call.Subject); err != nil {
		return Outcome[P, R]{}, err
	}
	r, err := perform(ctx)
	if err != nil {
		return Outcome[P, R]{}, err
	}
	return Outcome[P, R]{Result: &r}, nil
}
