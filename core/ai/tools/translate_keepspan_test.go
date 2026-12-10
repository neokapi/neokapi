package tools_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// echoProvider "translates" by rewriting one word of what it was sent, so a
// masked span comes back as its sentinel and the restore is what puts the
// words back. It records each source it was sent.
type echoProvider struct {
	recordingProvider
	mu      sync.Mutex
	sources []string
}

func (p *echoProvider) Translate(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
	p.mu.Lock()
	p.sources = append(p.sources, req.Source)
	p.mu.Unlock()
	// A model that would translate the Latin, given the chance.
	out := strings.NewReplacer("Say", "Si", "often", "ofte", "festina lente", "skynd deg langsomt").Replace(req.Source)
	return &aiprovider.TranslateResponse{Translation: out, Confidence: 1}, nil
}

func keepForeign() coreprofile.Constraint {
	return coreprofile.Constraint{
		ID: "foreign", Version: 1, Source: "guide.md#foreign", Kind: coreprofile.ConstraintKeepSpan,
		Statement: "Foreign words stay as written.", Span: &coreprofile.SpanSelector{Language: coreprofile.SpanLanguageOther},
	}
}

// latinBlock reads "Say festina lente often." with the Latin marked, as plain
// runs or with the Latin inside a paired code.
func latinBlock(name string, coded bool) *model.Block {
	var runs []model.Run
	var inner model.Anchor
	if coded {
		runs = []model.Run{
			{Text: &model.TextRun{Text: "Say "}},
			{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt", Data: `<span lang="la">`}},
			{Text: &model.TextRun{Text: "festina lente"}},
			{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt", Data: `</span>`}},
			{Text: &model.TextRun{Text: " often."}},
		}
		inner = model.SpanAnchor(model.RunPos{Run: 2}, model.RunPos{Run: 3})
	} else {
		runs = []model.Run{{Text: &model.TextRun{Text: "Say festina lente often."}}}
		inner = model.SpanAnchor(model.RunPos{Run: 0, Offset: 4}, model.RunPos{Run: 0, Offset: 17})
	}
	b := model.NewRunsBlock(name, runs)
	b.Name = name
	b.Translatable = true
	b.MarkSpanLanguage(inner, "la")
	return b
}

// A span a keep_span rule picks never reaches the model, and the translation
// carries it as the source writes it, on the plain path and the coded one.
func TestTranslateKeepsTheSpansAKeepSpanRulePicks(t *testing.T) {
	t.Parallel()
	cfg := baseConfig()
	cfg.Profile.Constraints = []coreprofile.Constraint{keepForeign()}
	cfg.BatchSize = 10

	p := &echoProvider{}
	plain, coded := latinBlock("plain", false), latinBlock("coded", true)
	runTranslate(t, cfg, p, plain, coded)

	require.Len(t, p.sources, 2, "a keep_span rule takes the single-block path")
	for _, src := range p.sources {
		assert.NotContains(t, src, "festina lente", "the model never sees the kept words")
	}
	assert.Equal(t, "Si festina lente ofte.", plain.TargetText("nb"))
	assert.Equal(t, "Si festina lente ofte.", coded.TargetText("nb"))
	assert.Empty(t, coreprofile.SpanRuleFindings(cfg.Profile.AtLocale("nb"), coded, "en", "nb"), "the check finds nothing to report")
}

// Without a rule the span is translated like any other words.
func TestTranslateWithoutAKeepSpanRuleTranslatesTheSpan(t *testing.T) {
	t.Parallel()
	p := &echoProvider{}
	b := latinBlock("plain", false)
	runTranslate(t, baseConfig(), p, b)
	assert.Equal(t, "Si skynd deg langsomt ofte.", b.TargetText("nb"))
}

// A kept span is masked where it is, so the same word elsewhere in the block
// still reaches the model.
func TestTranslateMasksAKeptSpanByPosition(t *testing.T) {
	t.Parallel()
	cfg := baseConfig()
	cfg.Profile.Constraints = []coreprofile.Constraint{{
		ID: "code", Version: 1, Source: "guide.md#code", Kind: coreprofile.ConstraintKeepSpan,
		Statement: "Code stays as written.", Span: &coreprofile.SpanSelector{Role: model.SpanRoleCode},
	}}
	b := model.NewRunsBlock("flag", []model.Run{{Text: &model.TextRun{Text: "Say a as a flag often."}}})
	b.Name, b.Translatable = "flag", true
	b.MarkSpanRole(model.RangeAnchor(b.SourceRuns(), 4, 5), model.SpanRoleCode)

	p := &echoProvider{}
	runTranslate(t, cfg, p, b)
	require.Len(t, p.sources, 1)
	assert.Contains(t, p.sources[0], " as a flag", "the other a is sent: %s", p.sources[0])
	assert.Contains(t, p.sources[0], "[[KEEP_0]] as", p.sources[0])
	assert.Equal(t, "Si a as a flag ofte.", b.TargetText("nb"))
}

// The translation carries the source's span facts where it can place them, so
// the Latin is marked in the target too.
func TestTranslateCarriesSpanFactsToTheTranslation(t *testing.T) {
	t.Parallel()
	cfg := baseConfig()
	cfg.Profile.Constraints = []coreprofile.Constraint{keepForeign()}
	p := &echoProvider{}
	coded, plain := latinBlock("coded", true), latinBlock("plain", false)
	runTranslate(t, cfg, p, coded, plain)

	for _, b := range []*model.Block{coded, plain} {
		facts := b.TargetSpanFacts("nb")
		require.Len(t, facts, 1, b.Name)
		assert.Equal(t, "la", facts[0].Language)
		assert.Equal(t, "festina lente", facts[0].Text(b.TargetRuns("nb")), b.Name)
	}
}

// batchEcho answers a batch by rewriting one word of each segment, keeping
// the Latin, so the words of a span are there to be found.
type batchEcho struct{ recordingProvider }

func (p *batchEcho) ChatStructured(_ context.Context, msgs []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	p.prompts = append(p.prompts, msgs)
	var payload struct {
		Segments []struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		} `json:"segments"`
	}
	for _, m := range msgs {
		if json.Unmarshal([]byte(m.Text()), &payload) == nil && len(payload.Segments) > 0 {
			break
		}
	}
	var reply struct {
		Translations []map[string]string `json:"translations"`
	}
	for _, seg := range payload.Segments {
		reply.Translations = append(reply.Translations, map[string]string{"id": seg.ID, "text": strings.ReplaceAll(seg.Text, "Say", "Si")})
	}
	out, err := json.Marshal(reply)
	return &aiprovider.ChatResponse{Content: string(out)}, err
}

// The batched path carries them as well.
func TestTranslateBatchCarriesSpanFacts(t *testing.T) {
	t.Parallel()
	cfg := baseConfig()
	cfg.BatchSize = 2
	cfg.BatchConcurrency = 1
	p := &batchEcho{}
	a, b := latinBlock("a", false), latinBlock("b", false)
	runTranslate(t, cfg, p, a, b)
	require.Len(t, p.prompts, 1, "two blocks, one call")
	for _, blk := range []*model.Block{a, b} {
		facts := blk.TargetSpanFacts("nb")
		require.Len(t, facts, 1, blk.Name)
		assert.Equal(t, "festina lente", facts[0].Text(blk.TargetRuns("nb")))
	}
}
