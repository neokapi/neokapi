package host

import (
	"bytes"
	"testing"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A run that did not converge says why it stopped: work left to a person and
// translations that fail the checks are not work waiting for review.
func TestConvergeOutput_SaysWhyItStopped(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  ConvergeOutput
		want string
	}{
		{"a server run parked on work left to a person",
			ConvergeOutput{StallReason: "needs_person"}, "some files wait for a person to translate them"},
		{"a stream whose work is left to a person",
			ConvergeOutput{Stream: &ServerStream{Name: "main", State: "needs_person", NeedsPerson: 2}}, "some files wait for a person to translate them"},
		{"a run parked on failing checks",
			ConvergeOutput{StallReason: convergence.StallChecksFailing}, "some translations fail the checks"},
		{"a server run stopped by repeated internal errors",
			ConvergeOutput{StallReason: "drive_panicked"}, "the server stopped the run after repeated internal errors"},
		{"any other stop",
			ConvergeOutput{}, "some languages wait for review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, tc.out.FormatText(&buf))
			assert.Contains(t, buf.String(), "Not yet up to date: "+tc.want)
		})
	}
}
