package project

import (
	"testing"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// constraintsRecipe declares constraints at every layer a point resolves
// through: the project defaults, a profile, one of its channels, a collection
// and a content item.
const constraintsRecipe = `version: v1
name: constraints
defaults:
  source_language: en
  target_languages: [nb, de]
  constraints:
    modality: screen
    allowance: {nb: 15%}
profiles:
  app:
    constraints:
      max_chars: 60
    channels:
      - id: mobile
        constraints:
          max_chars: 30
          allowance: {de: 35%}
      - desktop
  promo:
    channels: [web]
    constraints: {max_chars: 80}
    valid_to: 2026-01-01
collections:
  - name: ui
    channel: app/mobile
    constraints:
      max_lines: 1
    content:
      - path: ui/buttons.json
        constraints: {kind: button, max_chars: 20}
      - path: ui/**/*.json
  - name: site
    channel: promo/web
    content:
      - path: site/*.md
`

func TestResolveGovernanceForLayersConstraints(t *testing.T) {
	p := loadRecipe(t, constraintsRecipe)

	rc, err := p.ResolveGovernanceFor(GovernancePoint{Path: "ui/buttons.json"})
	require.NoError(t, err)
	assert.Equal(t, constraint.Constraint{
		MaxChars: 20, MaxLines: 1, Kind: "button", Modality: constraint.ModalityScreen,
		Allowance: map[string]constraint.Percent{"nb": 15, "de": 35},
	}, rc.Constraints)
	assert.Equal(t, []string{
		"defaults.constraints",
		"profiles.app.constraints",
		"profiles.app.channels[0].constraints",
		"collections[0].constraints",
		"collections[0].content[0].constraints",
	}, rc.ConstraintFields)
	assert.Equal(t, 23, rc.Constraints.For("nb").MaxChars)
	assert.Equal(t, 27, rc.Constraints.For("de").MaxChars)

	rc, err = p.ResolveGovernanceFor(GovernancePoint{Path: "ui/screens/home.json"})
	require.NoError(t, err)
	assert.Equal(t, 30, rc.Constraints.MaxChars, "the channel's limit, with no item override")
	assert.Empty(t, rc.Constraints.Kind)

	rc, err = p.ResolveGovernanceFor(GovernancePoint{Profile: "app"})
	require.NoError(t, err)
	assert.Equal(t, 60, rc.Constraints.MaxChars, "a profile named directly has no channel to narrow it")

	rc, err = p.ResolveGovernanceFor(GovernancePoint{Path: "README.md"})
	require.NoError(t, err)
	assert.Equal(t, constraint.Constraint{Modality: constraint.ModalityScreen, Allowance: map[string]constraint.Percent{"nb": 15}},
		rc.Constraints, "the default point carries the project defaults")

	rc, err = p.ResolveGovernanceFor(GovernancePoint{Path: "ui/buttons.json", Comments: true})
	require.NoError(t, err)
	assert.True(t, rc.Constraints.IsZero(), "a file's comments fill no slot")
}

func TestResolveGovernanceForDropsAnExpiredProfilesConstraints(t *testing.T) {
	p := loadRecipe(t, constraintsRecipe)

	declared, err := p.ResolveGovernanceFor(GovernancePoint{Path: "site/index.md"})
	require.NoError(t, err)
	assert.Equal(t, 80, declared.Constraints.MaxChars)

	rc, err := p.ResolveGovernanceFor(GovernancePoint{Path: "site/index.md", At: mustDate(t, "2026-03-01")})
	require.NoError(t, err)
	require.NotNil(t, rc.Fallback)
	assert.Zero(t, rc.Constraints.MaxChars, "an expired profile's limit goes with its voice")
}

func TestConstraintsValidateAtLoad(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"defaults": {`defaults: {constraints: {max_chars: -1}}`, "defaults.constraints.max_chars"},
		"profile":  {"profiles:\n  app:\n    constraints: {modality: print}", "profiles.app.constraints.modality"},
		"channel":  {"profiles:\n  app:\n    channels:\n      - id: m\n        constraints: {kind: Big}", "profiles.app.channels[0].constraints.kind"},
		"item":     {"collections:\n  - name: c\n    content:\n      - path: a.json\n        constraints: {allowance: {nb: -100%}}", "collections[0].content[0].constraints.allowance.nb"},
	} {
		t.Run(name, func(t *testing.T) {
			var p KapiProject
			require.NoError(t, yaml.Unmarshal([]byte("version: v1\n"+tc.yaml), &p))
			err := p.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestChannelWithConstraintsKeepsTheLongForm(t *testing.T) {
	out, err := yaml.Marshal(Profile{Channels: []Channel{{ID: "desktop"}, {ID: "mobile", Constraints: constraint.Constraint{MaxChars: 30}}}})
	require.NoError(t, err)
	assert.Contains(t, string(out), "- desktop\n")
	assert.Contains(t, string(out), "max_chars: 30")

	var back Profile
	require.NoError(t, yaml.Unmarshal(out, &back))
	assert.Equal(t, 30, back.Channels[1].Constraints.MaxChars)
}
