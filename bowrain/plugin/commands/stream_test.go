package commands

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/host/venue/client"
)

// The server lists main with the other streams, so the command names it once.
func TestListedStreams(t *testing.T) {
	streams := []client.StreamInfo{{Name: "main"}, {Name: "beta", Parent: "main", Description: "Beta"}}
	main, beta := output.StreamEntry{Name: "main"}, output.StreamEntry{Name: "beta", Parent: "main", Description: "Beta"}
	for active, want := range map[string]string{"": "main", "main": "main", "beta": "beta", "gone": ""} {
		t.Run("on "+active, func(t *testing.T) {
			main, beta := main, beta
			main.Active, beta.Active = want == "main", want == "beta"
			assert.Equal(t, []output.StreamEntry{main, beta}, listedStreams(streams, active).Streams)
		})
	}
}
