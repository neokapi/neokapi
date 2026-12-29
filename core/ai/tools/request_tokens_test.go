package tools

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/ai/tools/toolstest"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/tool"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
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
				const handout = 50
				count := NewAITranslateTool(nil, cfg).CountRequests(handout)
				billed := 0
				for i, texts := range documents {
					blocks := blocksOf(fmt.Sprintf("d%d", i), texts)
					job := cfg
					for _, b := range blocks {
						count.Add(fmt.Sprintf("d%d", i), b)
						job.Document = append(job.Document, DocumentBlock{Block: b})
					}
					translate := NewAITranslateTool(provider, job)
					for start := 0; start < len(blocks); start += handout {
						translateAll(t, translate, blocks[start:min(start+handout, len(blocks))])
					}
					billed += translate.TotalUsage().TotalTokens()
				}
				require.Positive(t, billed)
				ratio := float64(count.Total()) / float64(billed)
				t.Logf("%d requests, billed %d, counted %d: %+.0f%%", provider.Requests(), billed, count.Total(), 100*(ratio-1))
				assert.InDelta(t, 1, ratio, 0.25)
			})
		}
	}
}

// What the notes of a developer add to the count is within 25% of what they add
// to the bill.
func TestRequestTokens_CountTheDevelopersNotes(t *testing.T) {
	_, ui := toolstest.Translations()
	for name, cfg := range map[string]AITranslateConfig{
		"grouped": {}, "one text in a request": {Batching: BatchingSingle},
	} {
		t.Run(name, func(t *testing.T) {
			cfg.SourceLocale, cfg.TargetLocale = "en", "nb"
			tokens := func(note string) (counted, billed int) {
				blocks := blocksOf("d", ui[:30])
				count := NewAITranslateTool(nil, cfg).CountRequests(0)
				for i, b := range blocks {
					if i%2 == 0 {
						b.Properties[model.PropLocNote] = note
					}
					count.Add("d", b)
				}
				translate := NewAITranslateTool(toolstest.NewBilledProvider(), cfg)
				translateAll(t, translate, blocks)
				return count.Total(), translate.TotalUsage().TotalTokens()
			}
			counted, billed := tokens("The label of a button in the settings, where there is room for two words.")
			countedWithout, billedWithout := tokens("")
			t.Logf("billed %d, counted %d for the notes", billed-billedWithout, counted-countedWithout)
			require.Greater(t, billed, billedWithout)
			assert.InDelta(t, 1, float64(counted-countedWithout)/float64(billed-billedWithout), 0.25)
		})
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

// Most runs translate a few blocks of a document that is translated already. Such
// a request is small, so the blocks beside it are a large part of its bill.
func TestRequestTokens_CountTheTextsBesideARequest(t *testing.T) {
	document, ui := toolstest.Translations()
	for name, tc := range map[string]struct {
		texts  []toolstest.Translation
		drafts []int
		cfg    AITranslateConfig
	}{
		"one text of a long document":              {document[:60], []int{30}, AITranslateConfig{}},
		"the first and the last text":              {document[:60], []int{0, 59}, AITranslateConfig{}},
		"three texts far apart":                    {document[:60], []int{10, 30, 50}, AITranslateConfig{}},
		"texts with small gaps":                    {ui[:40], []int{4, 6, 9, 10, 11, 20}, AITranslateConfig{}},
		"one text to a request":                    {document[:60], []int{10, 11, 30}, AITranslateConfig{Batching: BatchingSingle}},
		"a wider window":                           {document[:60], []int{30, 33}, AITranslateConfig{ContextWindow: 5}},
		"the key alone":                            {document[:60], []int{10, 30}, AITranslateConfig{Context: ContextKey}},
		"several requests, each with texts beside": {document[:100], []int{5, 6, 7, 40, 41, 42, 90, 91, 92}, AITranslateConfig{BatchSize: 3}},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := tc.cfg
			cfg.SourceLocale, cfg.TargetLocale, cfg.SkipMatched = "en", "nb", true
			provider := toolstest.NewBilledProvider()
			translate := NewAITranslateTool(provider, cfg)
			count := NewAITranslateTool(nil, cfg).CountRequests(0)
			blocks := blocksOf("d", tc.texts)
			for i, b := range blocks {
				if slices.Contains(tc.drafts, i) {
					count.Add("d", b)
					continue
				}
				b.SetTargetText("nb", tc.texts[i].Translation)
				count.Pass("d", b, true)
			}
			translateAll(t, translate, blocks)
			billed := translate.TotalUsage().TotalTokens()
			require.Positive(t, billed)
			ratio := float64(count.Total()) / float64(billed)
			t.Logf("%d requests, billed %d, counted %d: %+.0f%%", provider.Requests(), billed, count.Total(), 100*(ratio-1))
			assert.InDelta(t, 1, ratio, 0.25)
		})
	}
}

// The tool runs one handout after another, so a request shows the translations of
// the handouts before it, however many requests of one handout run at a time.
func TestRequestTokens_ShowTheTranslationsOfTheHandoutBefore(t *testing.T) {
	document, _ := toolstest.Translations()
	total := func(handout, atOnce int) int {
		cfg := AITranslateConfig{SourceLocale: "en", TargetLocale: "nb", BatchSize: 1, BatchConcurrency: atOnce}
		count := NewAITranslateTool(nil, cfg).CountRequests(handout)
		for _, b := range blocksOf("d", document[:10]) {
			count.Add("d", b)
		}
		return count.Total()
	}
	assert.Equal(t, total(1, 1), total(1, 3))
	assert.Less(t, total(10, 3), total(5, 3))
	assert.Less(t, total(5, 3), total(1, 3))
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

// Small documents that are translated at the same time share requests, so they
// count less than one after another. The others count the same.
func TestRequestTokens_DocumentsThatShareRequests(t *testing.T) {
	document, ui := toolstest.Translations()
	for name, tc := range map[string]struct {
		documents [][]toolstest.Translation
		cfg       AITranslateConfig
		change    func(*model.Block)
		less      bool
	}{
		"small files":                        {split(ui[:80], 5), AITranslateConfig{}, nil, true},
		"files of one block":                 {split(ui[:20], 1), AITranslateConfig{}, nil, true},
		"small files beside a large one":     {append(split(ui[:20], 5), document[:60]), AITranslateConfig{}, nil, true},
		"files of more than half a request":  {split(document[:90], 30), AITranslateConfig{}, nil, false},
		"one file":                           {[][]toolstest.Translation{ui[:5]}, AITranslateConfig{}, nil, false},
		"a job sets the blocks of a request": {split(ui[:40], 5), AITranslateConfig{BatchSize: 20}, nil, false},
		"blocks with a length limit": {split(ui[:40], 5), AITranslateConfig{}, func(b *model.Block) {
			b.DisplayHint = &model.DisplayHint{MaxLength: 500}
		}, false},
		"redacted blocks": {split(ui[:40], 5), AITranslateConfig{}, func(b *model.Block) {
			b.SetAnno(redaction.SecretAnnotationKey, &redaction.SecretAnnotation{Policy: &redaction.Policy{}})
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			tc.cfg.SourceLocale, tc.cfg.TargetLocale, tc.cfg.MaxBlocks = "en", "nb", 50
			total := func(together int) int {
				count := NewAITranslateTool(nil, tc.cfg).CountRequests(100)
				count.Together = together
				for i, texts := range tc.documents {
					for _, b := range blocksOf(fmt.Sprintf("d%d", i), texts) {
						if tc.change != nil {
							tc.change(b)
						}
						count.Add(fmt.Sprintf("d%d", i), b)
					}
				}
				return count.Total()
			}
			alone, shared := total(1), total(8)
			t.Logf("%d on their own, %d shared", alone, shared)
			if tc.less {
				assert.Less(t, shared, alone)
			} else {
				assert.Equal(t, alone, shared)
			}
		})
	}
}

// The count of small documents is not lower than the bill of a worker that
// translates that many at a time or more, in a run so long that they no longer
// start together. The allowance is the one of the count itself, which leaves some
// tokens out.
func TestRequestTokens_NotLowerThanARunOfAWorker(t *testing.T) {
	_, ui := toolstest.Translations()
	ui = slices.Repeat(ui, 2)
	for _, sizes := range []struct{ least, most int }{{1, 1}, {5, 5}, {1, 8}, {20, 20}, {1, 40}} {
		for _, load := range []struct{ together, jobs int }{{8, 8}, {8, 16}, {4, 4}, {4, 8}, {2, 2}} {
			t.Run(fmt.Sprintf("%d to %d blocks, %d of %d jobs", sizes.least, sizes.most, load.together, load.jobs), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var mu sync.Mutex
					random := rand.New(rand.NewPCG(1, 2))
					between := func(least, most int) int {
						mu.Lock()
						defer mu.Unlock()
						return least + random.IntN(most-least+1)
					}
					cfg := AITranslateConfig{SourceLocale: "en", TargetLocale: "nb", MaxBlocks: 50, BatchConcurrency: 5,
						Context: ContextNeighbours, Profile: documentationVoice(t)}
					count := NewAITranslateTool(nil, cfg).CountRequests(100)
					count.Together = load.together
					files := make(chan []*model.Block, 200)
					for i := range cap(files) {
						name, first := fmt.Sprintf("d%03d", i), between(0, 80)
						blocks := blocksOf(name, ui[first:first+between(sizes.least, sizes.most)])
						for _, b := range blocks {
							count.Add(name, b)
						}
						files <- blocks
					}
					close(files)

					provider := toolstest.NewBilledProvider()
					one, several := provider.TranslateFunc, provider.ChatStructuredFunc
					provider.TranslateFunc = func(ctx context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
						time.Sleep(1300 * time.Millisecond)
						return one(ctx, req)
					}
					provider.ChatStructuredFunc = func(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
						resp, err := several(ctx, messages, schema)
						if err == nil {
							time.Sleep(time.Second + time.Duration(resp.Usage.OutputTokens)*12*time.Millisecond)
						}
						return resp, err
					}
					pause := func(least, most int) { time.Sleep(time.Duration(between(least, most)) * time.Millisecond) }
					requests, billed := NewSharedRequests(2*time.Second), 0
					var wg sync.WaitGroup
					for range load.jobs {
						wg.Go(func() {
							for blocks := range files {
								pause(5, 60)
								file := cfg
								file.Shared = requests.Join(SharedPlace{})
								pause(30, 300)
								translate := NewAITranslateTool(provider, file)
								translateAll(t, translate, blocks)
								pause(20, 150)
								file.Shared.Leave()
								mu.Lock()
								billed += translate.TotalUsage().TotalTokens()
								mu.Unlock()
							}
						})
					}
					wg.Wait()
					t.Logf("%d requests, billed %d, counted %d: %+.0f%%", provider.Requests(), billed, count.Total(), 100*(float64(count.Total())/float64(billed)-1))
					assert.Greater(t, float64(count.Total()), 0.95*float64(billed))
				})
			})
		}
	}
}
