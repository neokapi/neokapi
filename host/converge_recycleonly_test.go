package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConverge_RecycleOnlyFillsExactMatchesAndCallsNoProvider runs the fresh
// checkout under the built-in default flow, whose translate step has no
// provider configured, with a second string the content memory does not hold.
// A recycle-only pass fills the exact match and leaves the other string alone:
// had the translate step run, the pass would have failed for want of a
// provider.
func TestConverge_RecycleOnlyFillsExactMatchesAndCallsNoProvider(t *testing.T) {
	a, cmd, recipe := newFreshCheckoutProject(t)
	dir := filepath.Dir(recipe)
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.Flow = ""
	proj.Flows = nil
	require.NoError(t, project.Save(recipe, proj))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "en.json"),
		[]byte(`{"greeting":"Hello world","farewell":"Goodbye for now"}`), 0o644))
	readProjectContext(t, dir)

	proj, err = project.Load(recipe)
	require.NoError(t, err)
	var out ConvergeOutput
	require.NoError(t, a.RunDefaultFlowConverge(cmd, proj, recipe, ConvergeOptions{
		MaxPasses:   1,
		noChecks:    true,
		capture:     &out,
		recycleOnly: true,
	}))

	require.Len(t, out.Locales, 1)
	target, err := os.ReadFile(filepath.Join(dir, "src", "nb.json"))
	require.NoError(t, err)
	assert.Contains(t, string(target), `"greeting":"Hei verden"`, "the exact match filled its target")
	assert.Contains(t, string(target), `"farewell":"Goodbye for now"`, "the string the memory does not hold stays at its source")
	assert.Equal(t, recycleOnlyFlowName, out.Flow)
}

// A recycle-only pass writes the original text where the content memory has no
// match. Neither the run nor the coverage counts that text as a translation. A
// match that is the same in both languages counts, as any other match.
func TestConverge_RecycleOnlyLeavesTheOriginalTextUncounted(t *testing.T) {
	a, cmd, recipe := newFreshCheckoutProject(t)
	dir := filepath.Dir(recipe)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "en.json"),
		[]byte(`{"greeting":"Hello world","farewell":"Goodbye for now","brand":"Compass"}`), 0o644))
	readProjectContext(t, dir)
	seedMemory(t, a, recipe, map[string]string{"Compass": "Compass"})

	proj, err := project.Load(recipe)
	require.NoError(t, err)
	var out ConvergeOutput
	require.NoError(t, a.RunDefaultFlowConverge(cmd, proj, recipe, ConvergeOptions{
		MaxPasses: 1, noChecks: true, capture: &out, recycleOnly: true,
	}))

	target, err := os.ReadFile(filepath.Join(dir, "src", "nb.json"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"greeting":"Hei verden","farewell":"Goodbye for now","brand":"Compass"}`, string(target))
	require.NotNil(t, out.Produced)
	assert.Equal(t, 2, *out.Produced)
	require.Len(t, out.Locales, 1)
	assert.Equal(t, 67, out.Locales[0].Pct["translated"], "two of three texts")

	units, err := a.UnitsFromProject(proj, dir, "")
	require.NoError(t, err)
	cov, err := a.ComputeShipCoverage(t.Context(), proj, dir, units, nil)
	require.NoError(t, err)
	require.Len(t, cov, 1)
	assert.Equal(t, 2, cov[0].AtLeast["translated"], "and a later read counts the same")
	assert.Equal(t, 3, cov[0].Total)
}

// TestRecycleExactMatches_CountsWhatItFilled drives the surface-neutral entry
// point over the same checkout: one exact match, one string the memory lacks.
func TestRecycleExactMatches_CountsWhatItFilled(t *testing.T) {
	a, _, recipe := newFreshCheckoutProject(t)
	dir := filepath.Dir(recipe)
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.Flow = ""
	proj.Flows = nil
	require.NoError(t, project.Save(recipe, proj))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "en.json"),
		[]byte(`{"greeting":"Hello world","farewell":"Goodbye for now"}`), 0o644))
	readProjectContext(t, dir)

	res, err := a.RecycleExactMatches(t.Context(), recipe, "en", RecycleOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Blocks)
	assert.Equal(t, map[string]int{"nb": 1}, res.ByLocale)

	again, err := a.RecycleExactMatches(t.Context(), recipe, "en", RecycleOptions{})
	require.NoError(t, err)
	assert.Zero(t, again.Blocks, "a filled target is not an exact match left to recycle")
}

// The recycle-only pass fills on recycle's own rule, exact matches and
// cosmetic edits, with no threshold of its own to set.
func TestRecycleOnlyFlowSpec_RecyclesOnTheToolsRule(t *testing.T) {
	spec := RecycleOnlyFlowSpec()
	require.Len(t, spec.Steps, 1)
	assert.Equal(t, "recycle", spec.Steps[0].Tool)
	assert.Empty(t, spec.Steps[0].Config)
}
