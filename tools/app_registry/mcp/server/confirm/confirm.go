// Package confirm issues and verifies the preview/confirmation tokens that
// gate every mutating app-registry MCP tool. A tool called without a token
// returns a preview plus a token and changes nothing; only a call whose
// tool name, canonical arguments and caller match the previewed call may
// proceed.
package confirm

import (
	"errors"
	"time"
)

// MinValidity is the shortest lifetime a confirmation token may have.
const MinValidity = 10 * time.Minute

var (
	// ErrArgsDiffer refuses a confirmed call whose tool, arguments or caller
	// differ from the previewed call.
	ErrArgsDiffer = errors.New("confirm: confirmed call differs from the previewed call")
	// ErrExpired refuses a token past its validity window.
	ErrExpired = errors.New("confirm: confirmation token expired")
	// ErrMalformed refuses a token that cannot be decoded or was tampered with.
	ErrMalformed = errors.New("confirm: malformed confirmation token")
)

// Confirmer issues and verifies confirmation tokens. Tokens are stateless
// so they survive MCP restarts and work across replicas.
type Confirmer struct {
	key      []byte
	validity time.Duration
	now      func() time.Time
}

// New returns a Confirmer signing with key; validity below MinValidity is
// raised to MinValidity.
func New(key []byte, validity time.Duration) (*Confirmer, error) {
	return nil, errors.New("confirm: not implemented")
}

// Issue returns a token binding toolName, args (canonicalised, excluding
// any confirmation token field) and callerSubject.
func (c *Confirmer) Issue(toolName string, args any, callerSubject string) (string, error) {
	return "", errors.New("confirm: not implemented")
}

// Verify checks token against the confirmed call; it returns nil only when
// the token is intact, unexpired and bound to the same tool, args and caller.
func (c *Confirmer) Verify(token, toolName string, args any, callerSubject string) error {
	return errors.New("confirm: not implemented")
}
