package project

import (
	"testing"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/surface"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// constraintsRecipe declares surface profiles, binds them at every layer a
// point resolves a surface through (a channel, a profile, the defaults), sets
// the allowance under defaults and a profile, and gives one content item a
// slot kind and a hard limit.
const constraintsRecipe = `version: v1
name: constraints
surfaces:
  phone:
    form_factor: phone
    modality: screen
    slots:
      button: {max_chars: 22, max_lines: 1}
      heading: {max_chars: 40, fails: true}
  desktop:
    form_factor: desktop
    slots:
      button: {max_chars: 40}
  speaker:
    modality: speech
    words_per_minute: 150
    slots:
      body: {max_words: 30, max_seconds: 12}
defaults:
  source_language: en
  target_languages: [nb, de]
  surface: desktop
  constraints:
    allowance: {nb: 15%}
profiles:
  app:
    surface: {profile: phone}
    constraints:
      allowance: {de: 35%}
    channels:
      - id: mobile
        modality: notification
      - id: voice
        surface: speaker
      - desktop
  promo:
    channels: [web]
    surface: phone
    valid_to: 2026-01-01
collections:
  - name: ui
    channel: app/mobile
    content:
      - path: ui/buttons.json
        constraints: {kind: button, max_chars: 20}
      - path: ui/**/*.json
  - name: site
    channel: promo/web
    content:
      - path: site/*.md
`

func TestResolveGovernanceForBindsTheSurface(t *testing.T) {
	p := loadRecipe(t, constraintsRecipe)

	rc, err := p.ResolveGovernanceFor(GovernancePoint{Path: "ui/buttons.json"})
	require.NoError(t, err)
	c := rc.Constraints
	assert.Equal(t, 20, c.MaxChars, "the content item's hard limit")
	assert.Equal(t, "button", c.Kind)
	assert.Equal(t, "phone", c.Surface, "the profile's binding, for a channel that names none")
	assert.Equal(t, constraint.ModalityNotification, c.Modality, "the channel's modality")
	require.NotNil(t, c.Profile)
	assert.Equal(t, "phone", c.Profile.ID)
	assert.Equal(t, map[string]constraint.Percent{"nb": 15, "de": 35}, c.Allowance)
	assert.Equal(t, []string{
		"defaults.constraints",
		"profiles.app.constraints",
		"profiles.app.surface",
		"profiles.app.channels[0].modality",
		"collections[0].content[0].constraints",
	}, rc.ConstraintFields)

	nb := c.For("nb")
	assert.Equal(t, 23, nb.MaxChars, "the allowance widens the hard limit")
	require.NotNil(t, nb.Guide)
	assert.Equal(t, 25, nb.Guide.MaxChars, "and the guidance")
	assert.False(t, nb.Guide.Fails, "guidance reports unless marked")

	rc, err = p.ResolveGovernanceFor(GovernancePoint{Path: "ui/screens/home.json"})
	require.NoError(t, err)
	assert.Zero(t, rc.Constraints.MaxChars, "no hard limit without a slot that sets one")
	assert.Empty(t, rc.Constraints.Kind)
	assert.True(t, rc.Constraints.HasGuidance())

	rc, err = p.ResolveGovernanceFor(GovernancePoint{Path: "README.md"})
	require.NoError(t, err)
	assert.Equal(t, "desktop", rc.Constraints.Surface, "the default point takes defaults.surface")
	assert.Equal(t, map[string]constraint.Percent{"nb": 15}, rc.Constraints.Allowance)

	rc, err = p.ResolveGovernanceFor(GovernancePoint{Path: "ui/buttons.json", Comments: true})
	require.NoError(t, err)
	assert.True(t, rc.Constraints.IsZero(), "a file's comments fill no slot")
}

func TestChannelSurfaceOutranksTheProfiles(t *testing.T) {
	p := loadRecipe(t, constraintsRecipe+`  - name: voice
    channel: app/voice
    content:
      - path: voice/*.json
        constraints: {kind: body}
`)
	rc, err := p.ResolveGovernanceFor(GovernancePoint{Path: "voice/a.json"})
	require.NoError(t, err)
	assert.Equal(t, "speaker", rc.Constraints.Surface)
	l := rc.Constraints.For("")
	assert.Equal(t, constraint.ModalitySpeech, l.Modality, "the surface profile's modality, when the channel names none")
	require.NotNil(t, l.Guide)
	assert.Equal(t, 30, l.Guide.MaxWords)
	assert.Equal(t, 150, l.Guide.WordsPerMinute)
}

func TestResolveGovernanceForDropsAnExpiredProfilesSurface(t *testing.T) {
	p := loadRecipe(t, constraintsRecipe)

	declared, err := p.ResolveGovernanceFor(GovernancePoint{Path: "site/index.md"})
	require.NoError(t, err)
	assert.Equal(t, "phone", declared.Constraints.Surface)

	rc, err := p.ResolveGovernanceFor(GovernancePoint{Path: "site/index.md", At: mustDate(t, "2026-03-01")})
	require.NoError(t, err)
	require.NotNil(t, rc.Fallback)
	assert.Equal(t, "desktop", rc.Constraints.Surface, "an expired profile's surface goes with its voice")
}

func TestConstraintsValidateAtLoad(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"defaults limit": {`defaults: {constraints: {max_chars: 30}}`, "defaults.constraints: max_chars and max_lines are not set here"},
		"profile kind":   {"profiles:\n  app:\n    constraints: {kind: button}", "profiles.app.constraints.kind"},
		"item allowance": {"collections:\n  - name: c\n    content:\n      - path: a.json\n        constraints: {allowance: {nb: 5%}}", "collections[0].content[0].constraints.allowance"},
		"item negative":  {"collections:\n  - name: c\n    content:\n      - path: a.json\n        constraints: {max_chars: -1}", "collections[0].content[0].constraints.max_chars"},
		"bad modality":   {"profiles:\n  app:\n    channels:\n      - id: m\n        modality: print", "profiles.app.channels[0].modality"},
		"unknown surface": {"surfaces:\n  phone: {slots: {button: {max_chars: 20}}}\nprofiles:\n  app:\n    channels:\n      - id: m\n        surface: tablet",
			`no surface profile "tablet"`},
		"pack":       {"defaults:\n  surface: {pack: phone}", "no built-in surface profiles ship"},
		"file":       {"defaults:\n  surface: surfaces/phone.yaml", "names a file"},
		"empty slot": {"surfaces:\n  phone: {slots: {button: {}}}", "surfaces.phone.slots.button"},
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
		"defaults:\n  constraints: {modality: screen}",
		"collections:\n  - name: c\n    constraints: {max_lines: 1}",
	} {
		var p KapiProject
		err := yaml.Unmarshal([]byte("version: v1\n"+doc), &p)
		if err == nil {
			err = p.Validate()
		}
		assert.Error(t, err, doc)
	}
}

func TestAnUndeclaredSurfaceIsACoordinate(t *testing.T) {
	p := loadRecipe(t, `version: v1
name: plain
defaults:
  source_language: en
profiles:
  app:
    channels:
      - id: watch
        surface: watch
collections:
  - name: ui
    channel: app/watch
    content:
      - path: ui/*.json
`)
	rc, err := p.ResolveGovernanceFor(GovernancePoint{Path: "ui/a.json"})
	require.NoError(t, err)
	assert.Equal(t, "watch", rc.Constraints.Surface)
	assert.Nil(t, rc.Constraints.Profile)
	assert.Equal(t, "surface: watch", rc.Constraints.For("nb").Describe())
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
