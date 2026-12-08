package tools_test

import (
	"context"
	"testing"

	"github.com/neokapi/neokapi/core/edit"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMemoryLeverageFillsOnTheEditKindAlone: recycle fills an exact match or a
// cosmetic edit whatever it scores, and nothing else whatever it scores. A
// substantive edit is recorded as a candidate and left for the drafter, and so
// is an answer its provider did not classify. There is no threshold to set.
func TestMemoryLeverageFillsOnTheEditKindAlone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		match corememory.Match
		fills bool
	}{
		{"exact", corememory.Match{Score: 100, Exact: true, Edit: edit.None}, true},
		{"cosmetic edit of a short label", corememory.Match{Score: 60, Edit: edit.Cosmetic}, true},
		{"substantive edit of a long sentence", corememory.Match{Score: 98, Edit: edit.Substantive}, false},
		{"unclassified near match", corememory.Match{Score: 99}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.match.TargetRuns = []model.Run{{Text: &model.TextRun{Text: "Bonjour le monde"}}}
			provider := &mockBlockMemoryProvider{match: tc.match, found: true}
			cfg := &tools.MemoryLeverageConfig{}
			cfg.Reset()
			cfg.TargetLocale = model.LocaleFrench
			cfg.SourceLocale = model.LocaleEnglish
			cfg.Memory = provider

			tl := tools.NewMemoryLeverageTool(cfg)
			result := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: plainBlock("tu1", "Hello world")})

			out := result.Resource.(*model.Block)
			if tc.fills {
				assert.Equal(t, "Bonjour le monde", out.TargetText(model.LocaleFrench))
			} else {
				assert.Empty(t, out.TargetText(model.LocaleFrench))
			}
			tm, recorded := model.AnnoAs[*tools.MemoryMatchAnnotation](out, string(model.AnnoMemoryMatch))
			require.True(t, recorded, "every answer is recorded, filled or not")
			assert.Equal(t, tc.match.Score, tm.Score)
		})
	}
}

// exactAtProvider records the point a lookup was asked from, so the test can
// assert the plain-text path now carries one.
type exactAtProvider struct {
	mockMemoryProvider
	askedAt string
}

func (p *exactAtProvider) Lookup(ctx context.Context, req corememory.Request) (corememory.Match, bool) {
	if req.Block != nil {
		// Block requests are not what this provider is for; the test asks about
		// the flattened path, which the tool reaches after this returns nothing.
		return corememory.Match{}, false
	}
	p.askedAt = req.Point
	trans, ok := p.exact[req.Text]
	if !ok {
		return corememory.Match{}, false
	}
	return corememory.Match{
		TargetRuns: []model.Run{{Text: &model.TextRun{Text: trans}}},
		Score:      100,
		Exact:      true,
	}, true
}

func (p *exactAtProvider) PriorVersion(context.Context, corememory.VersionRequest) (corememory.Version, bool) {
	return corememory.Version{}, false
}

// TestMemoryLeverageExactCarriesThePoint: the plain-text exact lookup is given
// the point the fill is happening at.
//
// The block path has always had it; the text path never did, so an exact answer
// approved somewhere else was offered here with nothing to say so. Closing that
// is the other half of narrowing the interface to the exact case.
func TestMemoryLeverageExactCarriesThePoint(t *testing.T) {
	t.Parallel()
	provider := &exactAtProvider{}
	provider.exact = map[string]string{"Hello world": "Bonjour le monde"}

	cfg := &tools.MemoryLeverageConfig{}
	cfg.Reset()
	cfg.TargetLocale = model.LocaleFrench
	cfg.SourceLocale = model.LocaleEnglish
	cfg.Memory = provider
	cfg.Point = "acme\x1fsupport\x1facme-help"

	tl := tools.NewMemoryLeverageTool(cfg)
	block := model.NewBlock("tu1", "Hello world")
	processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: block})

	assert.Equal(t, cfg.Point, provider.askedAt,
		"an exact answer approved elsewhere is still an answer from elsewhere")
}
