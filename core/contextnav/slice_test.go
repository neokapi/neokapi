package contextnav

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAxisFilter(t *testing.T) {
	for in, want := range map[string]AxisFilter{
		"market=nordics": {Axis: "market", Value: "nordics"},
		" brand = acme ": {Axis: "brand", Value: "acme"},
		"documents=a.md": {Axis: GroupFile, Value: "a.md"},
		"market=":        {Axis: "market", Value: ""},
		"lifecycle =   ": {Axis: "lifecycle", Value: ""},
	} {
		got, err := ParseAxisFilter(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
		assert.Equal(t, want.Value == "", got.Unset(), in)
	}
	for _, in := range []string{"market", "=nordics", "", "="} {
		_, err := ParseAxisFilter(in)
		require.Error(t, err, in)
	}
	f, err := ParseAxisFilter(AxisFilter{Axis: "market"}.String())
	require.NoError(t, err)
	assert.True(t, f.Unset(), "an unset filter survives its written form")
}

// The text form says how each number is counted beside the numbers, and the
// notes after that.
func TestTextSaysHowTheNumbersAreCounted(t *testing.T) {
	measures, notes := []string{"findings count what the last check found."}, []string{"No file matches every filter."}
	for name, answer := range map[string]interface{ FormatText(w io.Writer) error }{
		"map":  &MapSummary{By: MapByPoint, Measures: measures, Notes: notes},
		"lens": &LensSummary{Lens: LensVoices, Measures: measures, Notes: notes},
	} {
		var out strings.Builder
		require.NoError(t, answer.FormatText(&out), name)
		assert.Contains(t, out.String(), "\n\nfindings count what the last check found.\nNo file matches every filter.\n", name)
	}
}
