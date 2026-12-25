package host

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A workspace at another address was reached, so the report says what the
// server said and not that it could not be asked.
func TestStatusSaysThatTheWorkspaceMoved(t *testing.T) {
	var buf bytes.Buffer
	writeServerLine(&buf, StatusServerSection{
		ServerURL:   "https://app.bowrain.cloud",
		PendingPush: 1,
		Unreached:   "this workspace has a new address: change server.url in kapi.yaml to https://app.bowrain.cloud/harbour/p1",
		MovedTo:     "https://app.bowrain.cloud/harbour/p1",
		Governance:  &StatusGovernance{ObservedAt: "2026-12-24T09:00:00Z"},
	})
	assert.Contains(t, buf.String(), "content     https://app.bowrain.cloud · 1 to push · this workspace has a new address: "+
		"change server.url in kapi.yaml to https://app.bowrain.cloud/harbour/p1\n")
	assert.Contains(t, buf.String(), "governance  not checked (last observed 2026-12-24T09:00:00Z)\n")
	assert.NotContains(t, buf.String(), "reached")
}
