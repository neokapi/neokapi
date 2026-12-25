package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// A daemon answering a call is not idle, however long the call takes: a push
// waits for its server longer than the idle timeout.
func TestDaemonIsNotIdleWhileItAnswers(t *testing.T) {
	d := &daemonService{lastUsed: time.Now()}
	later := time.Now().Add(2 * daemonIdleTimeout)
	assert.GreaterOrEqual(t, d.idleSince(later), daemonIdleTimeout)

	end := d.begin()
	second := d.begin()
	assert.Zero(t, d.idleSince(later))
	second()
	assert.Zero(t, d.idleSince(later), "another call is still running")
	end()
	assert.GreaterOrEqual(t, d.idleSince(later), daemonIdleTimeout)
}
