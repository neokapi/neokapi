package server

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/bowrain/resilience"
)

// A view parked on the stream's held work carries the sentence the run that
// held the work carried, so a client names the stop the same way for both.
func TestHoldMessageIsTheHoldingRunsSentence(t *testing.T) {
	assert.Equal(t, errStallNeedsCredits.message, holdMessage(StallNeedsCredits))
	assert.Equal(t, errStallQuotaExceeded.message, holdMessage(StallQuotaExceeded))
	assert.Equal(t, errStallReadOnly.message, holdMessage(StallReadOnly))
	assert.Equal(t, errStallDraftingOff.message, holdMessage(StallDraftingOff))
	assert.Equal(t, resilience.ReasonAIUnavailable, holdMessage(StallAIUnavailable))
	assert.Empty(t, holdMessage("source_not_ready"))
}
