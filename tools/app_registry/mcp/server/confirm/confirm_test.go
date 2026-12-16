package confirm

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

var testKey = []byte("0123456789abcdef0123456789abcdef")

type promoteArgs struct {
	Artifact          string `json:"artifact"`
	Environment       string `json:"environment"`
	IdempotencyKey    string `json:"idempotency_key"`
	AckOverride       bool   `json:"ack_override,omitempty"`
	ConfirmationToken string `json:"confirmation_token,omitempty"`
}

// newClocked returns a Confirmer whose clock is *now.
func newClocked(t *testing.T, now *time.Time) *Confirmer {
	t.Helper()
	c, err := New(testKey, MinValidity)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c.now = func() time.Time { return *now }
	return c
}

func baseArgs() promoteArgs {
	return promoteArgs{Artifact: "app@1.2.3", Environment: "staging", IdempotencyKey: "k1"}
}

func TestRoundTrip(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := newClocked(t, &now)
	tok, err := c.Issue("promote", baseArgs(), "alice")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	// The confirmed call carries its own token; that field must not count.
	confirmed := baseArgs()
	confirmed.ConfirmationToken = tok
	if err := c.Verify(tok, "promote", confirmed, "alice"); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestSurvivesRestart(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	a := newClocked(t, &now)
	tok, err := a.Issue("promote", baseArgs(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	b := newClocked(t, &now) // fresh instance, same key
	if err := b.Verify(tok, "promote", baseArgs(), "alice"); err != nil {
		t.Fatalf("Verify on second instance: %v", err)
	}
}

func TestArgChangeRefused(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := newClocked(t, &now)
	tok, err := c.Issue("promote", baseArgs(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*promoteArgs){
		"environment":     func(a *promoteArgs) { a.Environment = "prod" },
		"artifact":        func(a *promoteArgs) { a.Artifact = "app@9.9.9" },
		"idempotency key": func(a *promoteArgs) { a.IdempotencyKey = "k2" },
		"override ack":    func(a *promoteArgs) { a.AckOverride = true },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			args := baseArgs()
			mutate(&args)
			if err := c.Verify(tok, "promote", args, "alice"); !errors.Is(err, ErrArgsDiffer) {
				t.Fatalf("Verify = %v, want ErrArgsDiffer", err)
			}
		})
	}
	if err := c.Verify(tok, "rollback", baseArgs(), "alice"); !errors.Is(err, ErrArgsDiffer) {
		t.Fatalf("different tool: Verify = %v, want ErrArgsDiffer", err)
	}
}

func TestDifferentCallerRefused(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := newClocked(t, &now)
	tok, err := c.Issue("promote", baseArgs(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Verify(tok, "promote", baseArgs(), "bob"); !errors.Is(err, ErrArgsDiffer) {
		t.Fatalf("Verify = %v, want ErrArgsDiffer", err)
	}
	if _, err := c.Issue("promote", baseArgs(), ""); err == nil {
		t.Fatal("Issue with empty subject succeeded")
	}
}

func TestExpiryBoundary(t *testing.T) {
	issued := time.Unix(1_700_000_000, 0)
	now := issued
	c := newClocked(t, &now)
	tok, err := c.Issue("promote", baseArgs(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	now = issued.Add(MinValidity - time.Second)
	if err := c.Verify(tok, "promote", baseArgs(), "alice"); err != nil {
		t.Fatalf("just under 10 min: Verify = %v", err)
	}
	now = issued.Add(MinValidity)
	if err := c.Verify(tok, "promote", baseArgs(), "alice"); err != nil {
		t.Fatalf("exactly 10 min: Verify = %v", err)
	}
	now = issued.Add(MinValidity + time.Second)
	if err := c.Verify(tok, "promote", baseArgs(), "alice"); !errors.Is(err, ErrExpired) {
		t.Fatalf("past 10 min: Verify = %v, want ErrExpired", err)
	}
}

func TestValidityFloor(t *testing.T) {
	c, err := New(testKey, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if c.Validity() < MinValidity {
		t.Fatalf("Validity = %v, want >= %v", c.Validity(), MinValidity)
	}
	if _, err := New([]byte("short"), MinValidity); err == nil {
		t.Fatal("New accepted a short key")
	}
}

func TestTamperedTokenRefused(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := newClocked(t, &now)
	tok, err := c.Issue("promote", baseArgs(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	body, sig, _ := strings.Cut(tok, ".")

	// Swap the subject in the signed body, keeping the old signature.
	raw, _ := base64.RawURLEncoding.DecodeString(body)
	forged := strings.Replace(string(raw), `"s":"alice"`, `"s":"mallory"`, 1)
	if forged == string(raw) {
		t.Fatal("forgery did not change the body")
	}
	other, err := New([]byte("ffffffffffffffffffffffffffffffff"), MinValidity)
	if err != nil {
		t.Fatal(err)
	}
	other.now = c.now
	otherTok, _ := other.Issue("promote", baseArgs(), "alice")

	cases := map[string]string{
		"forged body":   base64.RawURLEncoding.EncodeToString([]byte(forged)) + "." + sig,
		"flipped sig":   body + "." + flip(sig),
		"no separator":  body + sig,
		"empty":         "",
		"garbage":       "!!!.???",
		"other key":     otherTok,
		"truncated sig": body + "." + sig[:len(sig)-4],
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			sub := "alice"
			if name == "forged body" {
				sub = "mallory"
			}
			if err := c.Verify(bad, "promote", baseArgs(), sub); !errors.Is(err, ErrMalformed) {
				t.Fatalf("Verify = %v, want ErrMalformed", err)
			}
		})
	}
}

func flip(s string) string {
	b := []byte(s)
	if b[0] == 'A' {
		b[0] = 'B'
	} else {
		b[0] = 'A'
	}
	return string(b)
}

func TestCanonicalOrderIndependent(t *testing.T) {
	a, err := Canonical(map[string]any{"b": 1, "a": "x", TokenField: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Canonical(map[string]any{"a": "x", "b": 1})
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Fatalf("canonical forms differ: %s vs %s", a, b)
	}
}

func TestGate(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := newClocked(t, &now)
	ctx := context.Background()
	performed := 0
	preview := func(context.Context) (string, error) { return "staging: 1.2.2 -> 1.2.3", nil }
	perform := func(context.Context) (string, error) { performed++; return "promotion-1", nil }

	// No token: preview + token, nothing performed.
	out, err := Gate(ctx, c, Call{Tool: "promote", Args: baseArgs(), Subject: "alice"}, preview, perform)
	if err != nil {
		t.Fatalf("preview Gate: %v", err)
	}
	if out.Pending == nil || out.Result != nil || performed != 0 {
		t.Fatalf("preview outcome = %+v, performed=%d", out, performed)
	}
	if out.Pending.Preview != "staging: 1.2.2 -> 1.2.3" || out.Pending.ConfirmationToken == "" {
		t.Fatalf("pending = %+v", out.Pending)
	}
	if got := out.Pending.ExpiresAt.Sub(now); got < MinValidity {
		t.Fatalf("token validity = %v, want >= %v", got, MinValidity)
	}
	tok := out.Pending.ConfirmationToken

	// Mismatched confirmed call: refused, nothing performed.
	changed := baseArgs()
	changed.Environment = "prod"
	changed.ConfirmationToken = tok
	if _, err := Gate(ctx, c, Call{Tool: "promote", Args: changed, Token: tok, Subject: "alice"}, preview, perform); !errors.Is(err, ErrArgsDiffer) {
		t.Fatalf("mismatch Gate = %v, want ErrArgsDiffer", err)
	}
	if performed != 0 {
		t.Fatalf("perform ran on a refused call")
	}

	// Matching confirmed call: performed once.
	same := baseArgs()
	same.ConfirmationToken = tok
	out, err = Gate(ctx, c, Call{Tool: "promote", Args: same, Token: tok, Subject: "alice"}, preview, perform)
	if err != nil {
		t.Fatalf("confirm Gate: %v", err)
	}
	if out.Result == nil || *out.Result != "promotion-1" || out.Pending != nil || performed != 1 {
		t.Fatalf("confirm outcome = %+v, performed=%d", out, performed)
	}
}
