package project

import (
	"testing"
	"testing/fstest"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/surface"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// constraintsRecipe names surfaces on channels. Its context files
// (constraintsContext) give one file a slot kind and a hard limit, and one
// folder a kind. The surface profiles and the allowance come from the context
// store (assets).
const constraintsRecipe = `version: v1
name: constraints
defaults:
  source_language: en
  target_languages: [nb, de]
profiles:
  app:
    channels:
      - id: mobile
        surface: phone
        modality: notification
      - id: voice
        surface: speaker
      - desktop
  promo:
    channels:
      - id: web
        surface: phone
    valid_to: 2026-01-01
collections:
  - name: ui
    channel: app/mobile
    content:
      - path: ui/buttons.json
      - path: ui/**/*.json
  - name: site
    channel: promo/web
    content:
      - path: site/*.md
  - name: voice
    channel: app/voice
    content:
      - path: voice/*.json
`

// constraintsContext are constraintsRecipe's context files.
var constraintsContext = fstest.MapFS{
	"ui/buttons.json.kapictx.yaml": {Data: []byte("kind: button\nmax_chars: 20\n")},
	"voice/.kapictx.yaml":          {Data: []byte("kind: body\n")},
}

// loadConstraints is constraintsRecipe with its context files.
func loadConstraints(t *testing.T) *KapiProject {
	t.Helper()
	p := loadRecipe(t, constraintsRecipe)
	require.NoError(t, p.LoadContextFiles(constraintsContext))
	return p
}

// assets is the context store's side: two surface profiles and an
// allowance.
func assets() ContextAssets {
	return ContextAssets{
		Surfaces: map[string]*surface.Profile{
			"phone": {ID: "phone", FormFactor: "phone", Modality: surface.ModalityScreen,
				Slots: map[string]surface.Slot{"button": {MaxChars: 22, MaxLines: 1}, "heading": {MaxChars: 40, Fails: true}}},
			"speaker": {ID: "speaker", Modality: surface.ModalitySpeech, WordsPerMinute: 150,
				Slots: map[string]surface.Slot{"body": {MaxWords: 30, MaxSeconds: 12}}},
		},
		Allowance: map[string]constraint.Percent{"nb": 15, "de": 35},
	}
}

func TestResolveGovernanceForBindsTheSurface(t *testing.T) {
	p := loadConstraints(t)
	p.UseContextAssets(assets())

	rc, err := p.ResolveGovernanceFor(GovernancePoint{Path: "ui/buttons.json"})
	require.NoError(t, err)
	c := rc.Constraints
	assert.Equal(t, 20, c.MaxChars, "the file's context file states the hard limit")
	assert.Equal(t, "button", c.Kind)
	assert.Equal(t, "phone", c.Surface, "the channel's surface")
	assert.Equal(t, constraint.ModalityNotification, c.Modality, "the channel's modality")
	require.NotNil(t, c.Profile)
	assert.Equal(t, "phone", c.Profile.ID, "the store's profile for the channel's surface")
	assert.Equal(t, map[string]constraint.Percent{"nb": 15, "de": 35}, c.Allowance)
	assert.Equal(t, []string{
		AllowanceField,
		"profiles.app.channels[0].surface",
		"profiles.app.channels[0].modality",
		"ui/buttons.json.kapictx.yaml",
	}, rc.ConstraintFields)

	nb := c.For("nb")
	assert.Equal(t, 23, nb.MaxChars, "the allowance widens the hard limit")
	require.NotNil(t, nb.Guide)
	assert.Equal(t, 25, nb.Guide.MaxChars, "and the guidance")
	assert.False(t, nb.Guide.Fails, "guidance reports unless marked")

	rc, err = p.ResolveGovernanceFor(GovernancePoint{Path: "ui/screens/home.json"})
	require.NoError(t, err)
	assert.Zero(t, rc.Constraints.MaxChars, "no hard limit without a slot that sets one")
	assert.True(t, rc.Constraints.HasGuidance())

	rc, err = p.ResolveGovernanceFor(GovernancePoint{Path: "voice/a.json"})
	require.NoError(t, err)
	l := rc.Constraints.For("")
	assert.Equal(t, constraint.ModalitySpeech, l.Modality, "the surface profile's modality, when the channel names none")
	require.NotNil(t, l.Guide)
	assert.Equal(t, 30, l.Guide.MaxWords)

	rc, err = p.ResolveGovernanceFor(GovernancePoint{Path: "README.md"})
	require.NoError(t, err)
	assert.Empty(t, rc.Constraints.Surface, "the default point names no surface")
	assert.Equal(t, map[string]constraint.Percent{"nb": 15, "de": 35}, rc.Constraints.Allowance)

	rc, err = p.ResolveGovernanceFor(GovernancePoint{Path: "ui/buttons.json", Comments: true})
	require.NoError(t, err)
	assert.True(t, rc.Constraints.IsZero(), "a file's comments fill no slot")
}

func TestASurfaceWithNoStoredProfileIsACoordinate(t *testing.T) {
	p := loadConstraints(t)
	rc, err := p.ResolveGovernanceFor(GovernancePoint{Path: "ui/buttons.json"})
	require.NoError(t, err)
	assert.Equal(t, "phone", rc.Constraints.Surface)
	assert.Nil(t, rc.Constraints.Profile, "nothing attached, so no guidance")
	assert.Empty(t, rc.Constraints.Allowance)
	assert.Equal(t, "at most 20 characters; element: button, surface: phone, modality: notification", rc.Constraints.For("nb").Describe())
}

func TestResolveGovernanceForDropsAnExpiredProfilesSurface(t *testing.T) {
	p := loadConstraints(t)
	p.UseContextAssets(assets())

	declared, err := p.ResolveGovernanceFor(GovernancePoint{Path: "site/index.md"})
	require.NoError(t, err)
	assert.Equal(t, "phone", declared.Constraints.Surface)

	rc, err := p.ResolveGovernanceFor(GovernancePoint{Path: "site/index.md", At: mustDate(t, "2026-03-01")})
	require.NoError(t, err)
	require.NotNil(t, rc.Fallback)
	assert.Empty(t, rc.Constraints.Surface, "an expired profile's channel surface goes with its voice")
}

func TestConstraintsValidateAtLoad(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"item slot":      {"collections:\n  - name: c\n    content:\n      - path: ui/a.json\n        constraints: {max_chars: 5}", "collections[0].content[0].constraints: kapi.yaml addresses folders and files, never blocks or slots. Move the facts to ui/a.json.kapictx.yaml"},
		"glob slot":      {"collections:\n  - name: c\n    content:\n      - path: ui/**/*.json\n        constraints: {kind: label}", "Move the facts to ui/.kapictx.yaml"},
		"bad modality":   {"profiles:\n  app:\n    channels:\n      - id: m\n        modality: print", "profiles.app.channels[0].modality"},
		"item blocks":    {"collections:\n  - name: c\n    content:\n      - path: a.json\n        blocks:\n          - keys: [a]\n            constraints: {max_chars: 5}", "collections[0].content[0].blocks: kapi.yaml addresses folders and files, never blocks or slots. Move the facts to a.json.kapictx.yaml"},
		"bad surface":    {"profiles:\n  app:\n    channels:\n      - id: m\n        surface: Big Phone", "profiles.app.channels[0].surface"},
		"surfaces block": {"surfaces:\n  phone: {slots: {button: {max_chars: 20}}}", "surfaces: a surface profile now lives in the context store"},
		"defaults surf":  {"defaults:\n  surface: phone", "defaults.surface: a surface is named on a channel"},
		"defaults allow": {"defaults:\n  constraints: {allowance: {nb: 15%}}", "defaults.constraints: the allowance per language now lives in the context store"},
		"profile surf":   {"profiles:\n  app:\n    surface: phone", "profiles.app.surface"},
		"profile allow":  {"profiles:\n  app:\n    constraints: {allowance: {nb: 15%}}", "profiles.app.constraints"},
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

func TestRetiredConstraintKeysFailOnDecode(t *testing.T) {
	for _, doc := range []string{
		"profiles:\n  app:\n    channels:\n      - id: m\n        constraints: {max_chars: 30}",
		"collections:\n  - name: c\n    content:\n      - path: a.json\n        constraints: {modality: screen}",
		"collections:\n  - name: c\n    content:\n      - path: a.json\n        blocks:\n          - keys: [a]\n            constraints: {allowance: {nb: 5%}}",
		"collections:\n  - name: c\n    content:\n      - path: a.json\n        blocks:\n          - keys: [a]\n            constraints: {surface: phone}",
	} {
		var p KapiProject
		err := yaml.Unmarshal([]byte("version: v1\n"+doc), &p)
		if err == nil {
			err = p.Validate()
		}
		assert.Error(t, err, doc)
	}
}

func TestChannelWithASurfaceKeepsTheLongForm(t *testing.T) {
	out, err := yaml.Marshal(Profile{Channels: []Channel{{ID: "desktop"}, {ID: "mobile", Surface: "phone", Modality: surface.ModalityScreen}}})
	require.NoError(t, err)
	assert.Contains(t, string(out), "- desktop\n")
	assert.Contains(t, string(out), "surface: phone")

	var back Profile
	require.NoError(t, yaml.Unmarshal(out, &back))
	assert.Equal(t, "phone", back.Channels[1].Surface)
}
