package project

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// placementRecipe ships one strings file on desktop, with its tab labels on
// mobile and its shared strings on both.
const placementRecipe = `version: v1
name: placements
defaults:
  source_language: en
  target_languages: [nb]
profiles:
  app:
    channels:
      - id: mobile
        surface: phone
      - desktop
collections:
  - name: ui
    channel: app/desktop
    content:
      - path: ui/strings.json
        constraints: {max_chars: 80}
        blocks:
          - keys: ["tabs.*"]
            channels: [app/mobile]
            constraints: {kind: tab, max_chars: 12}
          - keys: ["shared.*"]
            channels: [app/mobile, app/desktop]
`

func TestBlockPlacementsPlaceKeysAtChannels(t *testing.T) {
	p := loadRecipe(t, placementRecipe)
	require.NoError(t, p.Validate())
	file := GovernancePoint{Path: "ui/strings.json"}

	places := p.BlockPlacements(file)
	require.Len(t, places, 2)
	assert.Equal(t, "app/mobile", places[0].Channel)
	assert.Equal(t, []string{"tabs.*", "shared.*"}, places[0].Keys)
	assert.Equal(t, "collections[0].content[0].blocks[0].channels[0]", places[0].Field)
	assert.Equal(t, "app/desktop", places[1].Channel)
	assert.True(t, places[0].Matches("tabs.home"))
	assert.False(t, places[1].Matches("tabs.home"))
	assert.True(t, places[1].Matches("shared.ok"))

	rc, err := p.ResolveGovernanceFor(file)
	require.NoError(t, err)
	assert.Equal(t, "desktop", rc.Channel, "the file's own point")

	rc, err = p.ResolveGovernanceFor(places[0].At(file))
	require.NoError(t, err)
	assert.Equal(t, "app", rc.Profile)
	assert.Equal(t, "mobile", rc.Channel, "the selector's channel comes before the item's")
	assert.Equal(t, "phone", rc.Constraints.Surface, "and brings its surface")
	assert.Equal(t, 80, rc.Constraints.MaxChars, "the item's limit still applies")
	require.Len(t, rc.Constraints.Blocks, 1, "the slot selector rides along")

	assert.Empty(t, p.BlockPlacements(GovernancePoint{Path: "ui/strings.json", Comments: true}), "comments are placed by comments.channel")
	assert.Empty(t, p.BlockPlacements(GovernancePoint{Path: "README.md"}))
}

func TestBlockSelectorsValidateAtLoad(t *testing.T) {
	item := "collections:\n  - name: c\n    content:\n      - path: a.json\n        blocks:\n"
	for name, tc := range map[string]struct{ yaml, want string }{
		"nothing set":     {item + "          - keys: [a]", "collections[0].content[0].blocks[0]: set the channels"},
		"unknown channel": {"profiles:\n  app:\n    channels: [m]\n" + item + "          - keys: [a]\n            channels: [app/tv]", "collections[0].content[0].blocks[0].channels[0]"},
		"bare profile":    {"profiles:\n  app:\n    channels: [m]\n" + item + "          - keys: [a]\n            channels: [m]", "must name its profile"},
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
