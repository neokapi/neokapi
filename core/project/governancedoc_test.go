package project

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// governedRecipe exercises every part of governance a venue resolves: profiles
// with channels, windows, a terms store and constraints, typed axes over
// declared places, coordinates at each level, item-level channels and
// constraints, a comments channel, and the parts a governance document leaves
// out.
const governedRecipe = `version: v1
id: prj_governedgovernedgoverned
name: governed
defaults:
  source_language: en
  target_languages: [nb-NO, de-DE]
  voice:
    profile: house
  coordinates:
    market: nordics
  constraints:
    max_chars: 400
  comments:
    channel: promo/legal
  tools:
    term-check:
      term_rules:
        - {term: utilise, replacement: use}
profiles:
  promo:
    channels:
      - landing
      - id: legal
        constraints: {max_chars: 120}
    voice: {profile: promo}
    termstore: promo-terms
    valid_from: 2026-01-01
    valid_to: 2026-07-01
  evergreen:
    channels: [docs, legal]
    voice: {pack: plain}
places:
  nordics:
    name: Nordics
    of: [no, se, dk, fi, is]
  oslo:
    name: Oslo
    within: no-03
axes:
  market:
    kind: geo
  age:
    kind: range
collections:
  - name: docs
    channel: evergreen/docs
    coordinates: {age: 13-17}
    content:
      - path: docs/legal/**/*.mdx
        channel: promo/legal
        coordinates: {market: oslo}
        constraints: {max_chars: 80}
      - path: docs/**/*.mdx
  - name: landing
    channel: promo/landing
    content:
      - path: site/**/*.mdx
flows:
  check:
    steps:
      - tool: term-check
ship_gate: {translated: 100}
`

// governancePoints are the points the round trip is compared at: items,
// collections, a profile, the comments, unclaimed files and instants inside
// and outside the promo window.
func governancePoints(t *testing.T) []GovernancePoint {
	in, out := mustDate(t, "2026-03-15"), mustDate(t, "2026-09-15")
	var pts []GovernancePoint
	for _, at := range []GovernancePoint{{}, {At: in}, {At: out}} {
		for _, pt := range []GovernancePoint{
			{Path: "docs/legal/terms.mdx"},
			{Path: "docs/guide/start.mdx"},
			{Path: "site/index.mdx"},
			{Path: "README.md"},
			{Path: "docs/legal/terms.mdx", Comments: true},
			{Collection: "docs"},
			{Collection: "landing"},
			{Profile: "evergreen"},
			{},
		} {
			pt.At = at.At
			pts = append(pts, pt)
		}
	}
	return pts
}

// A governance document resolves every point as the recipe it was written
// from: the trace, the constraints and the coordinates.
func TestGovernanceDocument_ResolvesAsTheRecipe(t *testing.T) {
	recipe := loadRecipe(t, governedRecipe)
	doc, digest, err := EncodeGovernance(recipe)
	require.NoError(t, err)
	require.NotEmpty(t, digest)

	held, err := DecodeGovernance(doc)
	require.NoError(t, err)

	for _, pt := range governancePoints(t) {
		want, err := recipe.TraceGovernance(pt)
		require.NoError(t, err, "%+v", pt)
		got, err := held.TraceGovernance(pt)
		require.NoError(t, err, "%+v", pt)
		assert.Equal(t, want, got, "trace at %+v", pt)
		assert.Equal(t, recipe.CoordinatesAt(pt, want.Resolved), held.CoordinatesAt(pt, got.Resolved), "coordinates at %+v", pt)
	}
	assert.True(t, held.AxisSpace().Contains("market", "nordics", "oslo"), "the declared places travel with the axes")
	assert.Equal(t, recipe.Defaults.Tools, held.Defaults.Tools, "the tool presets travel")
}

// The document leaves out what governs nothing, and one recipe writes one
// digest.
func TestGovernanceDocument_LeavesOutWhatGovernsNothing(t *testing.T) {
	recipe := loadRecipe(t, governedRecipe)
	doc, digest, err := EncodeGovernance(recipe)
	require.NoError(t, err)

	var env struct {
		Version int                        `json:"version"`
		Recipe  map[string]json.RawMessage `json:"recipe"`
	}
	require.NoError(t, json.Unmarshal(doc, &env))
	assert.Equal(t, GovernanceDocumentVersion, env.Version)
	for _, key := range []string{"flows", "ship_gate", "plugins", "requires", "context"} {
		assert.NotContains(t, env.Recipe, key)
	}
	for _, key := range []string{"defaults", "profiles", "collections", "axes", "places", "id"} {
		assert.Contains(t, env.Recipe, key)
	}
	assert.NotNil(t, recipe.Flows, "the recipe itself is left as it was")

	again, digest2, err := EncodeGovernance(loadRecipe(t, governedRecipe))
	require.NoError(t, err)
	assert.Equal(t, doc, again)
	assert.Equal(t, digest, digest2)
}

// The governance part clears exactly the fields that govern nothing. A field
// added to the recipe travels unless it is added to this list and to
// GovernancePart.
func TestGovernanceDocument_EveryTopLevelFieldIsPlaced(t *testing.T) {
	left := map[string]bool{
		"Plugins": true, "Preset": true, "Flows": true, "FlowsDir": true,
		"ShipGate": true, "ShipGates": true, "Gates": true,
		"EstablishedGate": true, "EstablishedGates": true, "SourceGate": true,
		"Requires": true, "Context": true, "Extras": true,
	}
	full := loadRecipe(t, governedRecipe)
	part := reflect.ValueOf(*full.GovernancePart())
	typ := part.Type()
	for i := range typ.NumField() {
		f := typ.Field(i)
		if !f.IsExported() {
			continue
		}
		if left[f.Name] {
			assert.True(t, part.Field(i).IsZero(), "%s governs nothing and is left out", f.Name)
		}
	}
}

// An edit to a content item's constraint changes the document's digest, so
// the next push carries the edited document.
func TestGovernanceDocument_AnEditMovesTheDigest(t *testing.T) {
	_, before, err := EncodeGovernance(loadRecipe(t, governedRecipe))
	require.NoError(t, err)
	edited := loadRecipe(t, governedRecipe)
	edited.Collections[0].Content[0].Constraints.MaxChars = 60
	_, after, err := EncodeGovernance(edited)
	require.NoError(t, err)
	assert.NotEqual(t, before, after)
}

// A document of a version this build does not read is refused.
func TestDecodeGovernance_RefusesAnUnknownVersion(t *testing.T) {
	_, err := DecodeGovernance([]byte(`{"version":99,"recipe":{"version":"v1"}}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "version 99")
}
