// Package confirm issues and verifies the preview/confirmation tokens that
// gate every mutating app-registry MCP tool. A tool called without a token
// returns a preview plus a token and changes nothing; only a call whose
// tool name, canonical arguments and caller match the previewed call may
// proceed.
//
// Tokens are stateless HMAC-SHA256 signatures, so nothing is written to a
// database or the cluster and a token survives MCP restarts and replicas
// sharing the same signing key.
package confirm

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MinValidity is the shortest lifetime a confirmation token may have.
const MinValidity = 10 * time.Minute

// MinKeyLen is the shortest signing key New accepts, in bytes.
const MinKeyLen = 32

// TokenField is the argument name tools use for the confirmation token. It
// is dropped from the canonical arguments, so the token never signs itself.
const TokenField = "confirmation_token"

const tokenVersion = 1

var (
	// ErrArgsDiffer refuses a confirmed call whose tool, arguments or caller
	// differ from the previewed call.
	ErrArgsDiffer = errors.New("confirm: confirmed call differs from the previewed call")
	// ErrExpired refuses a token past its validity window.
	ErrExpired = errors.New("confirm: confirmation token expired")
	// ErrMalformed refuses a token that cannot be decoded or was tampered with.
	ErrMalformed = errors.New("confirm: malformed confirmation token")
)

// claims is the signed body of a token. Args holds a digest of the
// canonical arguments, not the arguments themselves.
type claims struct {
	Version   int    `json:"v"`
	Tool      string `json:"t"`
	Subject   string `json:"s"`
	ArgsHash  string `json:"a"`
	ExpiresAt int64  `json:"e"` // unix nanoseconds
}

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
	if len(key) < MinKeyLen {
		return nil, fmt.Errorf("confirm: signing key must be at least %d bytes, got %d", MinKeyLen, len(key))
	}
	if validity < MinValidity {
		validity = MinValidity
	}
	return &Confirmer{key: append([]byte(nil), key...), validity: validity, now: time.Now}, nil
}

// Validity is how long an issued token stays valid.
func (c *Confirmer) Validity() time.Duration { return c.validity }

// Issue returns a token binding toolName, args (canonicalised, excluding
// any confirmation token field) and callerSubject.
func (c *Confirmer) Issue(toolName string, args any, callerSubject string) (string, error) {
	tok, _, err := c.issue(toolName, args, callerSubject)
	return tok, err
}

func (c *Confirmer) issue(toolName string, args any, callerSubject string) (string, time.Time, error) {
	if callerSubject == "" {
		return "", time.Time{}, errors.New("confirm: caller subject is required")
	}
	digest, err := argsDigest(args)
	if err != nil {
		return "", time.Time{}, err
	}
	expires := c.now().Add(c.validity)
	body, err := json.Marshal(claims{
		Version:   tokenVersion,
		Tool:      toolName,
		Subject:   callerSubject,
		ArgsHash:  digest,
		ExpiresAt: expires.UnixNano(),
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("confirm: encode token: %w", err)
	}
	enc := base64.RawURLEncoding
	return enc.EncodeToString(body) + "." + enc.EncodeToString(c.sign(body)), expires, nil
}

// Verify checks token against the confirmed call; it returns nil only when
// the token is intact, unexpired and bound to the same tool, args and caller.
func (c *Confirmer) Verify(token, toolName string, args any, callerSubject string) error {
	bodyPart, sigPart, ok := strings.Cut(token, ".")
	if !ok {
		return ErrMalformed
	}
	enc := base64.RawURLEncoding
	body, err := enc.DecodeString(bodyPart)
	if err != nil {
		return ErrMalformed
	}
	sig, err := enc.DecodeString(sigPart)
	if err != nil || !hmac.Equal(sig, c.sign(body)) {
		return ErrMalformed
	}
	var cl claims
	if err := json.Unmarshal(body, &cl); err != nil || cl.Version != tokenVersion {
		return ErrMalformed
	}
	if c.now().After(time.Unix(0, cl.ExpiresAt)) {
		return ErrExpired
	}
	digest, err := argsDigest(args)
	if err != nil {
		return err
	}
	if cl.Tool != toolName || cl.Subject != callerSubject || cl.ArgsHash != digest {
		return ErrArgsDiffer
	}
	return nil
}

func (c *Confirmer) sign(body []byte) []byte {
	m := hmac.New(sha256.New, c.key)
	m.Write(body)
	return m.Sum(nil)
}

// Canonical returns args as JSON with object keys sorted and the top-level
// TokenField removed. Every other field, including the idempotency key and
// any override acknowledgement, is part of the canonical form.
func Canonical(args any) ([]byte, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("confirm: encode args: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("confirm: decode args: %w", err)
	}
	if obj, ok := v.(map[string]any); ok {
		delete(obj, TokenField)
	}
	// encoding/json writes map keys in sorted order.
	return json.Marshal(v)
}

func argsDigest(args any) (string, error) {
	canon, err := Canonical(args)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}
