package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestAwaitsManifest(t *testing.T) {
	h := newTestHandler(&stubRepo{})
	start := time.Now()
	for after := time.Duration(0); after < unknownSensorWait; after += 30 * time.Second {
		assert.True(t, h.awaitsManifest("dev", "a/b", start.Add(after)), after)
	}
	assert.False(t, h.awaitsManifest("dev", "a.b", start.Add(unknownSensorWait)), "a name that stays unrecorded is dropped")
	assert.True(t, h.awaitsManifest("dev", "other", start.Add(unknownSensorWait)))

	h.forgetUnknown("dev", "a/b")
	assert.True(t, h.awaitsManifest("dev", "a/b", start.Add(unknownSensorWait+time.Second)), "a reported sensor starts over")
}
