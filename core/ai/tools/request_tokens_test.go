package tools

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/ai/tools/toolstest"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tool"
)

func documentationVoice(t *testing.T) *coreprofile.VoiceProfile {
	t.Helper()
	raw, err := os.ReadFile("../../profile/testdata/repovoice/documentation.voice.yaml")
	require.NoError(t, err)
	var voice coreprofile.VoiceProfile
	require.NoError(t, yaml.Unmarshal(raw, &voice))
	return &voice
}

func blocksOf(document string, texts []toolstest.Translation) []*model.Block {
	blocks := make([]*model.Block, len(texts))
	for i, text := range texts {
		blocks[i] = model.NewBlock(fmt.Sprintf("%s.%d", document, i), text.Source)
		blocks[i].Name = fmt.Sprintf("%s.text.%d", document, i)
	}
	return blocks
}

func split(texts []toolstest.Translation, size int) (documents [][]toolstest.Translation) {
	for len(texts) > 0 {
		n := min(size, len(texts))
		documents, texts = append(documents, texts[:n]), texts[n:]
	}
	return documents
}

// The count is within 25% of what a provider bills for the requests the tool
// makes. A change to the prompt, the payload or the grouping that the count
// does not follow fails here.
func TestRequestTokens_MatchTheRequests(t *testing.T) {
	document, ui := toolstest.Translations()
	voice := documentationVoice(t)
	rules := []coreprofile.TermRule{}
	for _, term := range []string{"content memory", "voice profile", "project", "format", "translation", "file", "check", "command", "text", "language"} {
		rules = append(rules, coreprofile.TermRule{Term: term, Replacement: term + " (nb)"})
	}
	configs := map[string]AITranslateConfig{
		"no voice":              {BatchSize: 20, Context: ContextNeighbours},
		"voice and terms":       {BatchSize: 20, Context: ContextNeighbours, Profile: voice, TermRules: rules},
		"default settings":      {Profile: voice},
		"the tool groups":       {Profile: voice, BatchConcurrency: 4},
		"one text in a request": {Batching: BatchingSingle, Context: ContextNone, Instruction: "Use short sentences."},
	}
	cases := map[string][][]toolstest.Translation{
		"one long document":           {document},
		"one small file":              {ui[:30]},
		"small files of 5 texts":      split(ui, 5),
		"a sentence of a document":    {document[40:41]},
		"a document and small files":  append(split(ui, 5), document),
		"documents of 21 texts, 20+1": split(document, 21),
		"documents of 51 texts, 50+1": split(document, 51),
	}
	for config, cfg := range configs {
		for name, documents := range cases {
			t.Run(config+"/"+name, func(t *testing.T) {
				cfg.SourceLocale, cfg.TargetLocale = "en", "nb"
				provider := toolstest.NewBilledProvider()
				translate := NewAITranslateTool(provider, cfg)
				const handout = 50
				count := NewAITranslateTool(nil, cfg).CountRequests(handout)
				for i, texts := range documents {
					blocks := blocksOf(fmt.Sprintf("d%d", i), texts)
					for _, b := range blocks {
						count.Add(fmt.Sprintf("d%d", i), b)
					}
					for start := 0; start < len(blocks); start += handout {
						translateAll(t, translate, blocks[start:min(start+handout, len(blocks))])
					}
				}
				billed := translate.TotalUsage().TotalTokens()
				require.Positive(t, billed)
				ratio := float64(count.Total()) / float64(billed)
				t.Logf("%d requests, billed %d, counted %d: %+.0f%%", provider.Requests(), billed, count.Total(), 100*(ratio-1))
				assert.InDelta(t, 1, ratio, 0.25)
			})
		}
	}
}

func translateAll(t *testing.T, translate tool.Tool, blocks []*model.Block) {
	t.Helper()
	in, out := make(chan *model.Part, len(blocks)), make(chan *model.Part, len(blocks))
	for _, b := range blocks {
		in <- &model.Part{Type: model.PartBlock, Resource: b}
	}
	close(in)
	require.NoError(t, translate.Process(t.Context(), in, out))
	for _, b := range blocks {
		require.True(t, b.HasTarget("nb"), b.ID)
	}
}

// The order of the blocks of several documents does not change the count, and a
// text with nothing to draft adds nothing.
func TestRequestTokens_Documents(t *testing.T) {
	document, _ := toolstest.Translations()
	translate := NewAITranslateTool(nil, AITranslateConfig{SourceLocale: "en", TargetLocale: "nb", BatchSize: 20})
	a, b := blocksOf("a", document[:30]), blocksOf("b", document[30:60])
	inOrder, mixed := translate.CountRequests(50), translate.CountRequests(50)
	assert.Zero(t, inOrder.Total())
	for _, block := range a {
		inOrder.Add("a", block)
	}
	for _, block := range b {
		inOrder.Add("b", block)
	}
	for i := range a {
		mixed.Add("a", a[i])
		mixed.Add("b", b[i])
	}
	mixed.Add("a", model.NewBlock("empty", ""))
	assert.Equal(t, inOrder.Total(), mixed.Total())
}

// Protected terms are masked in each text on its own, so every text pays for the
// instructions.
func TestRequestTokens_ProtectedTerms(t *testing.T) {
	document, _ := toolstest.Translations()
	voice := documentationVoice(t)
	total := func(cfg AITranslateConfig) int {
		cfg.Profile = voice
		cfg.SourceLocale, cfg.TargetLocale, cfg.BatchSize = "en", "nb", 20
		count := NewAITranslateTool(nil, cfg).CountRequests(50)
		for _, b := range blocksOf("a", document[:40]) {
			count.Add("a", b)
		}
		return count.Total()
	}
	assert.Greater(t, total(AITranslateConfig{DNT: []string{"kapi"}}), 2*total(AITranslateConfig{}))
}
