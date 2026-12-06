package store

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/project"
)

func recipeOf(t *testing.T, src string) *project.KapiProject {
	t.Helper()
	var p project.KapiProject
	require.NoError(t, yaml.Unmarshal([]byte(src), &p))
	require.NoError(t, p.Validate())
	return &p
}

const policyRecipe = `version: v1
name: policy
defaults:
  source_language: en
  voice: {profile: house}
  constraints:
    max_chars: 50
    allowance: {nb: 15}
profiles:
  app:
    channels:
      - id: buttons
        constraints: {max_chars: 30, kind: button}
    voice: {profile: app-voice}
    valid_from: 2026-01-01
    valid_to: 2027-01-01
collections:
  - name: ui
    channel: app/buttons
    content:
      - path: ui/toolbar.json
        constraints: {max_chars: 12, max_lines: 1}
      - path: ui/*.json
`

func loosens(held, next *project.KapiProject, paths ...string) []string {
	return GovernanceLoosens(held, next, paths, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
}

// A replacement loosens what it lifts or raises, what it unbinds, rebinds or
// narrows, and what changes kind; it tightens what it lowers or adds.
func TestGovernanceLoosens(t *testing.T) {
	held := recipeOf(t, policyRecipe)
	edit := func(old, new string) *project.KapiProject {
		t.Helper()
		require.Contains(t, policyRecipe, old)
		return recipeOf(t, strings.Replace(policyRecipe, old, new, 1))
	}

	assert.Empty(t, loosens(nil, held), "the first document loosens nothing")
	assert.Empty(t, loosens(held, held))
	assert.Empty(t, loosens(held, edit("{max_chars: 12, max_lines: 1}", "{max_chars: 10, max_lines: 1}")), "a lowered limit tightens")
	assert.Empty(t, loosens(held, edit("      - path: ui/*.json\n", "      - path: ui/*.json\n        constraints: {max_chars: 20}\n")), "an added limit tightens")
	assert.Empty(t, loosens(held, edit("    valid_to: 2027-01-01\n", "")), "a widened window tightens nothing away")

	for name, next := range map[string]*project.KapiProject{
		"a raised limit":            edit("{max_chars: 12, max_lines: 1}", "{max_chars: 40, max_lines: 1}"),
		"a lifted line limit":       edit("{max_chars: 12, max_lines: 1}", "{max_chars: 12}"),
		"a raised allowance":        edit("allowance: {nb: 15}", "allowance: {nb: 50}"),
		"another voice":             edit("voice: {profile: app-voice}", "voice: {profile: other}"),
		"an unbound voice":          edit("    voice: {profile: app-voice}\n", ""),
		"a moved collection":        edit("    channel: app/buttons\n", ""),
		"a bound terms store":       edit("    voice: {profile: app-voice}\n", "    voice: {profile: app-voice}\n    termstore: lenient\n"),
		"a narrowed window":         edit("    valid_to: 2027-01-01\n", "    valid_to: 2026-09-01\n"),
		"a changed constraint kind": edit("{max_chars: 30, kind: button}", "{max_chars: 30, kind: label}"),
	} {
		assert.NotEmpty(t, loosens(held, next), name)
	}
	got := loosens(held, edit("{max_chars: 12, max_lines: 1}", "{max_chars: 40, max_lines: 1}"))
	assert.Contains(t, strings.Join(got, "\n"), "item ui/toolbar.json: the character limit for the source goes from 12 to 40")
}

// A point only the replacement declares is compared too: a new collection
// that claims content the held document governed at the project default
// loosens the default's limit there.
func TestGovernanceLoosens_ComparesThePointsTheReplacementAdds(t *testing.T) {
	held := recipeOf(t, policyRecipe)
	next := recipeOf(t, policyRecipe+`  - name: late
    content:
      - path: late/*.json
        constraints: {max_chars: 80}
`)
	got := loosens(held, next)
	require.NotEmpty(t, got, "the new collection's item is compared")
	assert.Contains(t, strings.Join(got, "\n"), "late/*.json")
}

// A content path the venue holds is compared, whichever document declares
// it: a file the held document governs by its default, and the replacement
// by a looser item.
func TestGovernanceLoosens_ComparesTheContentPaths(t *testing.T) {
	held := recipeOf(t, policyRecipe)
	next := recipeOf(t, strings.Replace(policyRecipe, "      - path: ui/*.json\n", "      - path: ui/*.json\n      - path: docs/readme.md\n        constraints: {max_chars: 90}\n", 1))
	got := loosens(held, next, "docs/readme.md")
	assert.Contains(t, strings.Join(got, "\n"), "docs/readme.md: the character limit for the source goes from 50 to 90")
}

// The decode cache holds one document per stream, replaces a stream's
// document when it changes, and drops the least recently used stream past its
// bound.
func TestGovernanceCache_IsBounded(t *testing.T) {
	c := newGovernanceCache(2)
	p := &project.KapiProject{}
	c.put("a", "d1", p)
	c.put("a", "d2", p)
	assert.Equal(t, 1, c.len(), "a replaced document is not held")
	_, ok := c.get("a", "d1")
	assert.False(t, ok)
	_, ok = c.get("a", "d2")
	assert.True(t, ok)

	c.put("b", "d1", p)
	_, _ = c.get("a", "d2") // a is now the most recently used
	c.put("c", "d1", p)
	assert.Equal(t, 2, c.len())
	_, ok = c.get("b", "d1")
	assert.False(t, ok, "the least recently used stream is dropped")
	_, ok = c.get("a", "d2")
	assert.True(t, ok)
}

// A held document over the bound is not decoded.
func TestDecodeGovernance_RefusesAnOversizeDocument(t *testing.T) {
	_, err := DecodeGovernance(&ProjectGovernance{ProjectID: "p", Stream: "main", Digest: "big", Document: make([]byte, MaxGovernanceDocument+1)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "more than")
}
