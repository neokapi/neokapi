package tools_test

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// literalTagBlock is a block of this repository's documentation whose source
// text describes the inline-code tag syntax, read as the Markdown reader reads
// it. No model could draft these 17 blocks while the syntax in their text was
// read as tags: an identity reply was refused for each.
type literalTagBlock struct {
	ID       string      `json:"id"`
	Document string      `json:"document"`
	Runs     []model.Run `json:"runs"`
}

func literalTagBlocks(t *testing.T) []literalTagBlock {
	t.Helper()
	raw, err := os.ReadFile("../../model/testdata/literal_tag_blocks.json")
	require.NoError(t, err)
	var blocks []literalTagBlock
	require.NoError(t, json.Unmarshal(raw, &blocks))
	require.Len(t, blocks, 17)
	return blocks
}

var sourceLiteralTag = regexp.MustCompile(`<x\s+id="[^"]*"\s*/>`)

func qpaConfig() tools.AITranslateConfig {
	cfg := singleBlockConfig()
	cfg.TargetLocale = "qpa"
	return cfg
}

func newLiteralTagBlock(b literalTagBlock) *model.Block {
	blk := model.NewRunsBlock(b.ID, b.Runs)
	blk.SourceLocale = model.LocaleEnglish
	return blk
}

// A reply that returns the text the model was sent, unchanged, is a draft
// equal to the source, whatever tag syntax the source holds as text.
func TestAITranslate_LiteralTagsSurviveAnIdentityReply(t *testing.T) {
	for _, b := range literalTagBlocks(t) {
		t.Run(b.ID, func(t *testing.T) {
			mock := aiprovider.NewMockProvider()
			mock.TranslateFunc = func(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
				return &aiprovider.TranslateResponse{Translation: req.Source, Model: "m"}, nil
			}
			tl := tools.NewAITranslateTool(mock, qpaConfig())
			got := runOne(t, tl, newLiteralTagBlock(b))

			require.Empty(t, tl.FailedDrafts(), "%s in %s", b.ID, b.Document)
			require.Len(t, mock.TranslateCalls, 1, "accepted at the first reply")
			want, err := json.Marshal(b.Runs)
			require.NoError(t, err)
			have, err := json.Marshal(got.TargetRuns("qpa"))
			require.NoError(t, err)
			assert.Equal(t, string(want), string(have), "the round trip is byte-identical")
		})
	}
}

// The pseudo-ai provider renders the real prompt and accents the text around
// every tag: a reply a model would give. Each block is drafted, its codes are
// the source's, and each tag literal the source holds as text is carried.
func TestAITranslate_LiteralTagsSurviveAPseudoAIReply(t *testing.T) {
	for _, b := range literalTagBlocks(t) {
		t.Run(b.ID, func(t *testing.T) {
			p := aiprovider.NewPseudoAIProviderWithOptions(aiprovider.Config{}, aiprovider.PseudoAIOptions{Latency: aiprovider.PseudoLatencyNone, Seed: 7})
			tl := tools.NewAITranslateTool(p, qpaConfig())
			got := runOne(t, tl, newLiteralTagBlock(b))

			require.Empty(t, tl.FailedDrafts(), "%s in %s", b.ID, b.Document)
			src, tgt := b.Runs, got.TargetRuns("qpa")
			require.NotEmpty(t, tgt)
			assert.True(t, model.DiffRunCodes(src, tgt).Balanced(), "the source's codes, each once")
			assert.Equal(t, sourceLiteralTag.FindAllString(model.RunsText(src), -1),
				sourceLiteralTag.FindAllString(model.RunsText(tgt), -1))
		})
	}
}

// A literal outside a code span reaches the model as text to translate. The
// pseudo-ai provider keeps it, as it keeps a tag, and the draft holds it.
func TestAITranslate_PseudoAIKeepsALiteralInProse(t *testing.T) {
	b := model.NewRunsBlock("prose", []model.Run{
		model.TextR(`Each code reads as <x id="p1"/> or <x  id="b2" /> in the `),
		model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt:strong", Data: "**"}),
		model.TextR("model text"),
		model.PcCloseR(model.PcCloseRun{ID: "1", Type: "fmt:strong", Data: "**"}),
		model.TextR(", and &lt;x id=\"3\"/> is its escape."),
	})
	b.SourceLocale = model.LocaleEnglish
	p := aiprovider.NewPseudoAIProviderWithOptions(aiprovider.Config{}, aiprovider.PseudoAIOptions{Latency: aiprovider.PseudoLatencyNone, Seed: 7})
	tl := tools.NewAITranslateTool(p, qpaConfig())
	got := runOne(t, tl, b)

	require.Empty(t, tl.FailedDrafts())
	tgt := model.RunsText(got.TargetRuns("qpa"))
	assert.NotEqual(t, model.RunsText(b.SourceRuns()), tgt, "the prose is accented")
	assert.Contains(t, tgt, `<x id="p1"/>`)
	assert.Contains(t, tgt, `<x  id="b2" />`)
	assert.Contains(t, tgt, `&lt;x id="3"/>`)
}

// A term the project's term rules mark do-not-translate stays as the source
// writes it in a pseudo-ai draft, in prose and in inline code, on the single
// and the batched path. A qpa draft that accented the product name failed the
// term check on every block that named it.
func TestAITranslate_PseudoAIKeepsADoNotTranslateTerm(t *testing.T) {
	block := func(id string) *model.Block {
		b := model.NewRunsBlock(id, []model.Run{
			model.TextR("Run "),
			model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt:code", Data: "`"}),
			{Text: &model.TextRun{Text: "kapi up", NoTranslate: true}},
			model.PcCloseR(model.PcCloseRun{ID: "1", Type: "fmt:code", Data: "`"}),
			model.TextR(", then open Kapi Desktop."),
		})
		b.SourceLocale = model.LocaleEnglish
		return b
	}
	for _, batch := range []int{0, 2} {
		cfg := qpaConfig()
		cfg.BatchSize = batch
		cfg.TermRules = []coreprofile.TermRule{{Term: "kapi", DoNotTranslate: true}, {Term: "Kapi Desktop", DoNotTranslate: true}}
		p := aiprovider.NewPseudoAIProviderWithOptions(aiprovider.Config{}, aiprovider.PseudoAIOptions{Latency: aiprovider.PseudoLatencyNone, Seed: 7})
		tl := tools.NewAITranslateTool(p, cfg)
		got := runOne(t, tl, block("dnt"))

		require.Empty(t, tl.FailedDrafts())
		tgt := model.RunsText(got.TargetRuns("qpa"))
		assert.Contains(t, tgt, "Kapi Desktop", "batch size %d", batch)
		assert.Contains(t, tgt, "kapi ", "batch size %d", batch)
		assert.NotContains(t, tgt, "Run ", "the prose around the terms is accented")
	}
}

func literalTagSource() *model.Block {
	b := model.NewRunsBlock("lit", []model.Run{
		model.TextR(`Write a code as `),
		model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt:code", Data: "`"}),
		model.TextR(`<x id="1"/>`),
		model.PcCloseR(model.PcCloseRun{ID: "1", Type: "fmt:code", Data: "`"}),
		model.TextR(` in the text.`),
	})
	b.SourceLocale = model.LocaleEnglish
	return b
}

// The model is shown the literal escaped, so it can tell it from the block's
// own codes.
func TestAITranslate_LiteralTagIsShownEscaped(t *testing.T) {
	mock := aiprovider.NewMockProvider()
	mock.TranslateFunc = func(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		return &aiprovider.TranslateResponse{Translation: req.Source, Model: "m"}, nil
	}
	runOne(t, tools.NewAITranslateTool(mock, qpaConfig()), literalTagSource())
	require.Len(t, mock.TranslateCalls, 1)
	assert.Equal(t, `Write a code as <x id="b1"/>&lt;x id="1"/><x id="e1"/> in the text.`, mock.TranslateCalls[0].Source)
}

// A reply that holds tag syntax the source does not hold as text is still
// refused, and so is one that drops a code of the source.
func TestAITranslate_LiteralTagsDoNotLetABadReplyThrough(t *testing.T) {
	for name, reply := range map[string]string{
		"an invented tag":     `Écrivez un code <x id="b1"/>&lt;x id="1"/><x id="e1"/> <x id="b7"> dans le texte.`,
		"an invented literal": `Écrivez un code <x id="b1"/>&lt;x id="1"/><x id="e1"/> &lt;x id="2"/> dans le texte.`,
		"a literal as a code": `Écrivez un code <x id="b1"/><x id="1"/><x id="e1"/> dans le texte.`,
		"a dropped code":      `Écrivez un code <x id="b1"/>&lt;x id="1"/> dans le texte.`,
	} {
		t.Run(name, func(t *testing.T) {
			mock := aiprovider.NewMockProvider()
			mock.TranslateFunc = func(context.Context, aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
				return &aiprovider.TranslateResponse{Translation: reply, Model: "m"}, nil
			}
			tl := tools.NewAITranslateTool(mock, qpaConfig())
			got := runOne(t, tl, literalTagSource())
			require.Len(t, tl.FailedDrafts(), 1, "refused: %s", reply)
			assert.Empty(t, got.TargetRuns("qpa"))
		})
	}
}
