package tools_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// placedConfig drafts a strings file under a dignified desktop voice, with a
// selector placing its tab labels on mobile, under a playful voice and a
// ten-character limit.
func placedConfig() (aitools.AITranslateConfig, coreprofile.Governance) {
	mobile := coreprofile.Governance{
		Profile:     &coreprofile.VoiceProfile{ID: "mobile", Name: "Mobile", Version: 1, Tone: coreprofile.ToneProfile{Personality: []string{"playful"}}},
		Constraints: constraint.Constraint{MaxChars: 10},
		Point:       "app\x1fmobile\x1f",
	}
	cfg := aitools.AITranslateConfig{
		SourceLocale: "en",
		TargetLocale: "nb",
		Profile:      &coreprofile.VoiceProfile{ID: "desktop", Name: "Desktop", Version: 1, Tone: coreprofile.ToneProfile{Personality: []string{"dignified"}}},
		Placements: []coreprofile.Placement{{
			Rules:      []constraint.BlockRule{{Keys: []string{"tabs.*"}}},
			Governance: mobile,
		}},
	}
	return cfg, mobile
}

func placedBlocks() (*model.Block, *model.Block) {
	return blockNamed("body", "Open the settings to change your plan"), blockNamed("tabs.home", "Home")
}

func targetFingerprint(t *testing.T, b *model.Block) string {
	t.Helper()
	tgt, ok := b.Edition(model.Variant("nb"))
	require.True(t, ok, "block %s has a target", b.Name)
	return tgt.Origin.ContextFingerprint
}

// A block a selector places at a point of its own is drafted under that
// point's voice and stamped with its governance; the rest of the file keeps
// the file's.
func TestTranslateDraftsAPlacedBlockUnderItsPointsVoice(t *testing.T) {
	t.Parallel()
	cfg, mobile := placedConfig()
	cfg.Batching = aitools.BatchingSingle

	var mu sync.Mutex
	guides := map[string]string{}
	mock := aiprovider.NewMockProvider()
	mock.TranslateFunc = func(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		mu.Lock()
		guides[req.Source] = req.VoiceGuide
		mu.Unlock()
		return &aiprovider.TranslateResponse{Translation: "oversatt", Confidence: 1}, nil
	}
	body, tab := placedBlocks()
	runTranslate(t, cfg, mock, body, tab)

	assert.Contains(t, guides["Home"], "playful", "the tab is drafted under the mobile voice")
	assert.NotContains(t, guides["Home"], "dignified")
	assert.Contains(t, guides["Open the settings to change your plan"], "dignified", "the body keeps the file's voice")

	own := coreprofile.Governance{Profile: cfg.Profile}
	assert.Equal(t, coreprofile.StampOf(mobile, "nb").ContextFP, targetFingerprint(t, tab), "the tab is stamped under the mobile point")
	assert.Equal(t, coreprofile.StampOf(own, "nb").ContextFP, targetFingerprint(t, body))
	assert.NotEqual(t, targetFingerprint(t, body), targetFingerprint(t, tab))
}

// The batched path never packs blocks of two points into one call: each
// call is sent under one voice. A block of the other point is only shown beside
// them.
func TestTranslateBatchesNeverMixPoints(t *testing.T) {
	t.Parallel()
	cfg, mobile := placedConfig()
	p := &recordingProvider{}
	body, tab := placedBlocks()
	runTranslate(t, cfg, p, body, tab, blockNamed("tabs.search", "Search"))

	require.NotEmpty(t, p.prompts)
	for _, msgs := range p.prompts {
		seen := flatten(msgs)
		asked := strings.Join(askedFor(t, msgs), "\n")
		hasTab := strings.Contains(asked, "Home") || strings.Contains(asked, "Search")
		hasBody := strings.Contains(asked, "Open the settings")
		assert.True(t, hasTab || hasBody, asked)
		assert.False(t, hasTab && hasBody, "one call holds blocks of one point: %s", seen)
		if hasTab {
			assert.Contains(t, seen, "playful")
			assert.NotContains(t, seen, "dignified")
		}
	}
	assert.Equal(t, coreprofile.StampOf(mobile, "nb").ContextFP, targetFingerprint(t, tab))
}

// A block at several points is drafted under the file's own voice and held to
// the strictest of the points' limits (coreprofile.PlacedAt).
func TestPlacedAtHoldsABlockAtSeveralPointsToTheStrictest(t *testing.T) {
	t.Parallel()
	shared := coreprofile.TermRule{Term: "sign in", Replacement: "logg inn"}
	own := coreprofile.Governance{Profile: &coreprofile.VoiceProfile{ID: "desktop"}, Point: "own",
		TermRules: []coreprofile.TermRule{shared}}
	places := []coreprofile.Placement{
		{Rules: []constraint.BlockRule{{Keys: []string{"tabs.*"}}}, Profile: &coreprofile.VoiceProfile{ID: "mobile"}, Constraints: constraint.Constraint{MaxChars: 10}, Point: "mobile",
			TermRules: []coreprofile.TermRule{shared, {Term: "tap", Replacement: "trykk"}}},
		{Rules: []constraint.BlockRule{{Keys: []string{"*.home"}}}, Profile: &coreprofile.VoiceProfile{ID: "watch"}, Constraints: constraint.Constraint{MaxChars: 6}, Point: "watch",
			TermRules: []coreprofile.TermRule{{Term: "glance", Replacement: "blikk"}}},
	}

	g, key := coreprofile.PlacedAt(own, places, constraint.BlockRef{Key: "body"})
	assert.Empty(t, key)
	assert.Equal(t, "desktop", g.Profile.ID)

	g, key = coreprofile.PlacedAt(own, places, constraint.BlockRef{Key: "tabs.search"})
	assert.Equal(t, "0", key)
	assert.Equal(t, "mobile", g.Profile.ID)
	assert.Equal(t, 10, g.Constraints.MaxChars)

	g, key = coreprofile.PlacedAt(own, places, constraint.BlockRef{Key: "tabs.home"})
	assert.Equal(t, "0,1", key)
	assert.Equal(t, "desktop", g.Profile.ID, "the voices conflict, so the file's own voice drafts")
	assert.Equal(t, "own", g.Point)
	assert.Equal(t, 6, g.Constraints.MaxChars, "held to the strictest limit")
	var terms []string
	for _, r := range g.TermRules {
		terms = append(terms, r.Term)
	}
	assert.Equal(t, []string{"sign in", "tap", "glance"}, terms, "a rule at any of its points applies, each once")
}

// A keep_span rule in the voice at any of a block's points holds for its
// draft, though the block is drafted under the file's own voice.
func TestPlacedAtKeepsTheSpansOfEveryPoint(t *testing.T) {
	own := coreprofile.Governance{Profile: &coreprofile.VoiceProfile{ID: "desktop"}}
	mobile := &coreprofile.VoiceProfile{ID: "mobile", Constraints: []coreprofile.Constraint{keepForeign()}}
	places := []coreprofile.Placement{
		{Rules: []constraint.BlockRule{{Keys: []string{"shared.*"}}}, Profile: mobile, Point: "mobile"},
		{Rules: []constraint.BlockRule{{Keys: []string{"shared.*"}}}, Profile: &coreprofile.VoiceProfile{ID: "watch"}, Point: "watch"},
	}
	g, key := coreprofile.PlacedAt(own, places, constraint.BlockRef{Key: "shared.ok"})
	assert.Equal(t, "0,1", key)
	assert.Equal(t, "desktop", g.Profile.ID)
	assert.Empty(t, own.KeepSpans("nb"), "the file's own voice keeps nothing")
	spans := g.KeepSpans("nb")
	require.Len(t, spans, 1)
	assert.Equal(t, "foreign", spans[0].ID)

	cfg := baseConfig()
	cfg.Profile, cfg.KeepSpansFrom = g.Profile, g.KeepSpansFrom
	p := &echoProvider{}
	b := latinBlock("plain", false)
	runTranslate(t, cfg, p, b)
	require.Len(t, p.sources, 1)
	assert.NotContains(t, p.sources[0], "festina lente", "the drafting tool masks the mobile voice's spans")
	assert.Contains(t, b.TargetText("nb"), "festina lente")
}

// A block's stamp folds in the keep_span rules of its other points' voices,
// and a voice that keeps no span leaves the stamp as the block's own point
// stamps it.
func TestStampOfFoldsTheKeepSpansOfOtherPoints(t *testing.T) {
	own := coreprofile.Governance{Profile: &coreprofile.VoiceProfile{ID: "desktop"}}
	keeps := &coreprofile.VoiceProfile{ID: "mobile", Constraints: []coreprofile.Constraint{keepForeign()}}
	plain := &coreprofile.VoiceProfile{ID: "watch"}

	base := coreprofile.StampOf(own, "nb")
	withPlain := own
	withPlain.KeepSpansFrom = []*coreprofile.VoiceProfile{plain}
	assert.Equal(t, base, coreprofile.StampOf(withPlain, "nb"), "a voice that keeps no span changes nothing")

	withKeeps := own
	withKeeps.KeepSpansFrom = []*coreprofile.VoiceProfile{keeps}
	got := coreprofile.StampOf(withKeeps, "nb")
	assert.Equal(t, base.ProfileID, got.ProfileID, "the stamp still names the voice drafted under")
	assert.NotEqual(t, base.ContextFP, got.ContextFP)
	assert.Equal(t, coreprofile.KeepSpansContext(base.ContextFP, withKeeps.KeepSpansFrom, "nb"), got.ContextFP)
}
