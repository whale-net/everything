package auth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/auth/authtest"
)

var _ SignInStore = (*authtest.SignInStore)(nil)

func TestPostgresSignInStore_RejectsBadConfig(t *testing.T) {
	_, err := NewPostgresSignInStore(t.Context(), SignInStoreConfig{})
	assert.ErrorContains(t, err, "Pool")
}

func newFakeSignInHarness() signInHarness {
	bound := authtest.NewBoundCredentialStore()
	signIns := authtest.NewSignInStore(bound)
	now := time.Now()
	signIns.SetClock(func() time.Time { return now })
	return signInHarness{
		signIns: signIns,
		bound:   bound,
		unbound: newFakeCredentialStore(),
		advance: func(_ *testing.T, d time.Duration) {
			now = now.Add(d)
			signIns.SetClock(func() time.Time { return now })
		},
	}
}

func TestSignInFake_Contract(t *testing.T) {
	testSignInContract(t, newFakeSignInHarness())
}

// The exact instants need a clock that stands still, so only the fake can
// show them.
func TestSignInFake_ExactBoundaries(t *testing.T) {
	h := newFakeSignInHarness()

	r0 := h.start(t, "window")
	r1 := h.renew(t, r0)
	h.use(t, r1)
	h.advance(t, 60*time.Second)
	h.renew(t, r0)
	h.advance(t, time.Nanosecond)
	h.assertReuseEnds(t, r0, r1)

	hour := h.start(t, "hour")
	h.advance(t, time.Hour-time.Nanosecond)
	h.use(t, hour)
	h.advance(t, time.Nanosecond)
	h.assertAccessRefused(t, hour)

	lapse := h.start(t, "lapse")
	h.advance(t, 30*24*time.Hour-time.Nanosecond)
	require.Len(t, h.list(t, "lapse"), 1)
	h.advance(t, time.Nanosecond)
	assert.Empty(t, h.list(t, "lapse"))
	h.assertEnded(t, lapse)
}
