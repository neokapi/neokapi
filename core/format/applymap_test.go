package format_test

import (
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyMapViaJSON(t *testing.T) {
	t.Parallel()

	type cfg struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
		Count   int    `json:"count"`
	}

	t.Run("applies values", func(t *testing.T) {
		t.Parallel()
		c := &cfg{Name: "default", Enabled: false, Count: 0}
		err := format.ApplyMapViaJSON(c, map[string]any{
			"name":    "updated",
			"enabled": true,
			"count":   42,
		})
		require.NoError(t, err)
		assert.Equal(t, "updated", c.Name)
		assert.True(t, c.Enabled)
		assert.Equal(t, 42, c.Count)
	})

	t.Run("partial update preserves existing", func(t *testing.T) {
		t.Parallel()
		c := &cfg{Name: "original", Enabled: true, Count: 10}
		err := format.ApplyMapViaJSON(c, map[string]any{
			"count": 20,
		})
		require.NoError(t, err)
		assert.Equal(t, "original", c.Name)
		assert.True(t, c.Enabled)
		assert.Equal(t, 20, c.Count)
	})

	t.Run("unknown keys produce error", func(t *testing.T) {
		t.Parallel()
		c := &cfg{}
		err := format.ApplyMapViaJSON(c, map[string]any{
			"name":    "test",
			"unknown": "bad",
		})
		assert.Error(t, err)
	})

	t.Run("wrong type produces error", func(t *testing.T) {
		t.Parallel()
		c := &cfg{}
		err := format.ApplyMapViaJSON(c, map[string]any{
			"enabled": "not-a-bool",
		})
		assert.Error(t, err)
	})
}

func TestStringList(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		val  any
		want []string
		err  string
	}{
		{name: "decoded from YAML or JSON", val: []any{"a", "b"}, want: []string{"a", "b"}},
		{name: "set from Go", val: []string{"a"}, want: []string{"a"}},
		{name: "a key with no value", val: nil, want: nil},
		{name: "an empty list", val: []any{}, want: []string{}},
		{name: "a scalar", val: "a", err: "names: expected a string list, got string"},
		{name: "an item that is not a string", val: []any{"a", 2}, err: "names[1]: expected a string, got int"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := format.StringList("names", tc.val)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestCodeFinderRules(t *testing.T) {
	t.Parallel()

	got, err := format.CodeFinderRules("code_finder_rules", []any{`\{\w+\}`, `%s`})
	require.NoError(t, err)
	assert.Equal(t, []string{`\{\w+\}`, `%s`}, got)

	// The Okapi bridge sends a count and numbered rules; JSON numbers decode
	// as float64.
	got, err = format.CodeFinderRules("code_finder_rules", map[string]any{"count": float64(2), "rule0": "a", "rule1": "b"})
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, got)

	got, err = format.CodeFinderRules("code_finder_rules", nil)
	require.NoError(t, err)
	assert.Empty(t, got)

	_, err = format.CodeFinderRules("code_finder_rules", "a")
	require.EqualError(t, err, "code_finder_rules: expected a string list, got string")
}
