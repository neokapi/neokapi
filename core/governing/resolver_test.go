package governing_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/governing"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
)

const placedRecipe = `version: v1
name: Placed
defaults:
  source_language: en
  target_languages: [fr]
profiles:
  desktop:
    channels: [app]
  mobile:
    channels: [app]
collections:
  - name: ui
    channel: desktop/app
    content:
      - path: src/en.json
        target: "src/{lang}.json"
`

// placedContext is the context file beside src/en.json: the tabs sit at
// mobile, held to 12 characters, and the shared strings at both points.
const placedContext = `blocks:
  - keys: ["tabs.*"]
    channel: mobile/app
    max_chars: 12
  - keys: ["shared.*"]
    channel: mobile/app
  - keys: ["shared.*"]
    channel: desktop/app
`

func placedResolver(t *testing.T) governing.Resolver {
	t.Helper()
	path := filepath.Join(t.TempDir(), project.RecipeFileName)
	require.NoError(t, os.WriteFile(path, []byte(placedRecipe), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(filepath.Dir(path), "src"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(path), "src", "en.json"+project.ContextFileSuffix), []byte(placedContext), 0o644))
	proj, err := project.Load(path)
	require.NoError(t, err)
	return governing.Resolver{
		Project: proj,
		Voices: governing.Profiles{
			"desktop": {ID: "desktop", Name: "desktop", Tone: coreprofile.ToneProfile{Formality: "formal"}},
			"mobile":  {ID: "mobile", Name: "mobile", Tone: coreprofile.ToneProfile{Formality: "casual"}},
		},
		Source: "en",
	}
}

// A block a selector places at a point of its own is stamped under that
// point's governance, a block placed nowhere under the document's own, and a
// block at several points under their union, as the checkout's producers
// stamp them (profile.PlacedAt).
func TestResolverStampsEachBlockAtItsPoints(t *testing.T) {
	r := placedResolver(t)
	ctx := t.Context()
	point := project.GovernancePoint{Path: "src/en.json"}

	own, placements, err := r.Placements(ctx, point, "fr")
	require.NoError(t, err)
	require.Len(t, placements, 2, "the selectors name two points")
	require.NotNil(t, own.Profile)
	assert.Equal(t, "desktop", own.Profile.ID)
	require.NotNil(t, placements[0].Profile)
	assert.Equal(t, "mobile", placements[0].Profile.ID, "the first placement is the mobile point, with its voice")

	stamps, err := r.Stamps(ctx, point, "fr")
	require.NoError(t, err)
	at, err := r.At(ctx, point, "fr", nil)
	require.NoError(t, err)

	body := stamps.For(constraint.BlockRef{Key: "body.intro"})
	assert.Equal(t, at.Fingerprint, body.ContextFP, "a block placed nowhere is stamped as the document's point")

	tab := stamps.For(constraint.BlockRef{Key: "tabs.home"})
	assert.Equal(t, coreprofile.StampOf(placements[0].Governance, "fr"), tab, "a placed block is stamped at its point")
	assert.NotEqual(t, body.ContextFP, tab.ContextFP)

	g, _ := coreprofile.PlacedAt(own, placements, constraint.BlockRef{Key: "shared.ok"})
	assert.Equal(t, coreprofile.StampOf(g, "fr"), stamps.For(constraint.BlockRef{Key: "shared.ok"}), "a block at two points is stamped under their union")
}

// A document whose content item places nothing stamps every block as At does.
func TestResolverStampsAnUnplacedDocumentAsItsPoint(t *testing.T) {
	r := placedResolver(t)
	point := project.GovernancePoint{Collection: "ui"}
	_, placements, err := r.Placements(t.Context(), point, "fr")
	require.NoError(t, err)
	assert.Empty(t, placements)
	stamps, err := r.Stamps(t.Context(), point, "fr")
	require.NoError(t, err)
	at, err := r.At(t.Context(), point, "fr", nil)
	require.NoError(t, err)
	assert.Equal(t, at.Fingerprint, stamps.For(constraint.BlockRef{Key: "tabs.home"}).ContextFP)
}
