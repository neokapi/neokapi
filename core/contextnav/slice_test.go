package contextnav

import (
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
