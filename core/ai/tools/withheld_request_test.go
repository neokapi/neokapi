package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ai/ner"
	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/formats/markdown"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/tool"
	libtools "github.com/neokapi/neokapi/core/tools"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// standInModel answers as an Ollama server does and keeps the body of each
// request as it came over the wire. Its first answers write the withheld value
// out and drop every placeholder, so a draft it makes is refused and asked for
// again with the reply beside it.
func standInModel(t *testing.T, reply string) (aiprovider.LLMProvider, func() []string) {
	t.Helper()
	var (
		mu     sync.Mutex
		bodies []string
	)
	ids := regexp.MustCompile(`\\"id\\":\s*\\"([^"\\]+)\\"`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		mu.Unlock()
		content := reply
		if strings.Contains(string(raw), `"translations"`) {
			var all []map[string]string
			for _, m := range ids.FindAllStringSubmatch(string(raw), -1) {
				all = append(all, map[string]string{"id": m[1], "text": reply})
			}
			several, _ := json.Marshal(map[string]any{"translations": all})
			content = string(several)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "stand-in", "done": true, "done_reason": "stop",
			"message": map[string]string{"role": "assistant", "content": content},
		})
	}))
	t.Cleanup(srv.Close)
	p, err := aiprovider.NewProvider(aiprovider.Ollama, aiprovider.Config{BaseURL: srv.URL, Model: "stand-in"})
	require.NoError(t, err)
	return p, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), bodies...)
	}
}

// everyPrior answers each unit with one earlier version.
type everyPrior struct{ source, target string }

func (p everyPrior) PriorVersion(context.Context, corememory.VersionRequest) (corememory.Version, bool) {
	return corememory.Version{Source: p.source, Target: p.target}, true
}

func (everyPrior) Lookup(context.Context, corememory.Request) (corememory.Match, bool) {
	return corememory.Match{}, false
}

func readMarkdown(t *testing.T, text string) []*model.Part {
	t.Helper()
	r := markdown.NewReader()
	require.NoError(t, r.Open(t.Context(), &model.RawDocument{
		URI: "guide.md", SourceLocale: "en", Encoding: "UTF-8", Reader: io.NopCloser(strings.NewReader(text)),
	}))
	defer r.Close()
	var parts []*model.Part
	for res := range r.Read(t.Context()) {
		require.NoError(t, res.Error)
		parts = append(parts, res.Part)
	}
	return parts
}

// Everything a translate request can carry beside the text it asks about, each
// with the withheld value in it, and in the form a prompt is most likely to give
// it. The stand-in's whole request bodies are searched, so a new place in the
// prompt is covered without being named here.
func TestAITranslate_NoRequestHoldsAWithheldValue(t *testing.T) {
	const quiet = "Thank her.\n\nCome back soon.\n"
	for name, tc := range map[string]struct {
		text string
		cfg  func(*aitools.AITranslateConfig)
	}{
		"the text itself":               {text: "Read about Project Nightfall first.\n"},
		"formatting inside the value":   {text: "Read about Project **Nightfall** first.\n"},
		"a link inside the value":       {text: "Read about Project [Nightfall](https://example.com) first.\n"},
		"a heading, which names a text": {text: "# Welcome to Project Nightfall\n\nCome in.\n\n## Next\n\nGo on.\n"},
		"a formatted heading":           {text: "# Welcome to Project *Nightfall*\n\nCome in.\n"},
		"the neighbouring texts":        {text: "Project **Nightfall** ships.\n\nThank her.\n\nAsk Project Nightfall.\n"},
		"the earlier version of a text": {text: quiet, cfg: func(c *aitools.AITranslateConfig) {
			c.Memory = everyPrior{"See Project Nightfall.", "Voir Project Nightfall."}
		}},
		"a formatted earlier version": {text: quiet, cfg: func(c *aitools.AITranslateConfig) {
			c.Memory = everyPrior{"See Project **Nightfall**.", "Voir Project <b>Nightfall</b>."}
		}},
		"an earlier version with quotes": {text: quiet, cfg: func(c *aitools.AITranslateConfig) {
			c.Memory = everyPrior{`"Project *Nightfall*"`, `« "Project *Nightfall*" »`}
		}},
		"the voice": {text: quiet, cfg: func(c *aitools.AITranslateConfig) {
			c.Profile = &coreprofile.VoiceProfile{
				Name:     "v",
				Tone:     coreprofile.ToneProfile{Guidelines: "Write Project **Nightfall** in full."},
				Examples: []coreprofile.VoiceExample{{Before: "The project", After: "Project Nightfall", Explanation: "Project `Nightfall` has a first name."}},
			}
		}},
		"a term rule": {text: quiet, cfg: func(c *aitools.AITranslateConfig) {
			c.TermRules = []coreprofile.TermRule{{Term: "her", Replacement: "Project Nightfall", Note: "Project _Nightfall_ is a she."}}
		}},
		"an instruction": {text: quiet, cfg: func(c *aitools.AITranslateConfig) { c.Instruction = "Never explain Project **Nightfall**." }},
	} {
		for route, size := range map[string]int{"one text per request": 1, "a batch": 8} {
			t.Run(name+"/"+route, func(t *testing.T) {
				p, bodies := standInModel(t, "Projet Project **Nightfall** traduit.")
				cfg := aitools.AITranslateConfig{
					SourceLocale: "en", TargetLocale: "fr", Provider: "ollama", Model: "stand-in",
					Context: aitools.ContextNeighbours, BatchSize: size, BatchConcurrency: 1,
				}
				if tc.cfg != nil {
					tc.cfg(&cfg)
				}
				redact, err := libtools.NewRedactTool(&libtools.RedactConfig{
					Detectors: []string{libtools.DetectRules},
					Rules:     []redaction.Rule{{Term: "Project Nightfall", Category: redaction.CategoryProduct}},
				})
				require.NoError(t, err)
				ctx := blockstore.WithSourceRel(t.Context(), "docs/guide.md")
				parts := runStepIn(ctx, t, redact, readMarkdown(t, tc.text))
				translate := aitools.NewAITranslateTool(p, cfg)
				runStepIn(ctx, t, translate, parts)

				sent := bodies()
				require.NotEmpty(t, sent, "the model was asked")
				for i, b := range sent {
					// The second word alone is searched for, which finds the
					// value in a form this test has not thought of.
					assert.NotContains(t, strings.ToLower(b), "nightfall", "request %d of %d", i+1, len(sent))
				}
				assert.Empty(t, translate.LeftOut())
			})
		}
	}
}

func runStepIn(ctx context.Context, t *testing.T, step tool.Tool, parts []*model.Part) []*model.Part {
	t.Helper()
	in := make(chan *model.Part, len(parts))
	out := make(chan *model.Part, len(parts))
	for _, p := range parts {
		in <- p
	}
	close(in)
	require.NoError(t, step.Process(ctx, in, out))
	close(out)
	var got []*model.Part
	for p := range out {
		got = append(got, p)
	}
	return got
}

// A text whose request still holds a value is left out and named by its file and
// place. The other texts of its batch are translated.
func TestAITranslate_LeavesOutATextWhoseRequestHoldsAValue(t *testing.T) {
	for route, size := range map[string]int{"one text per request": 1, "a batch": 8} {
		t.Run(route, func(t *testing.T) {
			p, bodies := standInModel(t, "Merci.")
			redact, err := libtools.NewRedactTool(&libtools.RedactConfig{
				Detectors: []string{libtools.DetectRules},
				Rules: []redaction.Rule{
					{Term: "Ada", Category: redaction.CategoryPerson},
					// Reaches from the placeholder of the first value into the
					// text after it, so no token of its own can stand for it.
					{Pattern: `/> Lovelace`, Category: redaction.CategoryOther},
				},
			})
			require.NoError(t, err)
			ctx := blockstore.WithSourceRel(t.Context(), "docs/guide.md")
			parts := runStepIn(ctx, t, redact, readMarkdown(t, "Thank her.\n\nCome in.\n\nWrite to Ada Lovelace.\n\nGo on.\n"))
			translate := aitools.NewAITranslateTool(p, aitools.AITranslateConfig{
				SourceLocale: "en", TargetLocale: "fr", Provider: "ollama", Model: "stand-in", BatchSize: size, BatchConcurrency: 1,
			})
			parts = runStepIn(ctx, t, translate, parts)

			for _, b := range bodies() {
				assert.NotContains(t, b, "Lovelace")
			}
			left := translate.LeftOut()
			require.Len(t, left, 1)
			assert.Equal(t, "docs/guide.md, block 3: the request still contains a value a redaction rule withholds, so kapi did not send it", left[0].Error())
			assert.Empty(t, translate.FailedDrafts())
			var drafted []bool
			for _, part := range parts {
				if b, ok := part.Resource.(*model.Block); ok && b.Translatable {
					drafted = append(drafted, b.HasTarget("fr"))
				}
			}
			assert.Equal(t, []bool{true, true, false, true}, drafted)
		})
	}
}

// A draft the check refuses is named by its place under a rule, since the key of
// a Markdown text repeats its heading. Without a rule the key stays, in the
// report and in the request, so nothing about a project with no rule changes.
func TestAITranslate_NamesARefusedDraftByItsPlaceUnderARule(t *testing.T) {
	const text = "# Ada Lovelace\n\nWrite to `x` now.\n"
	for name, tc := range map[string]struct {
		rule bool
		want string
	}{
		"with a rule":    {rule: true, want: "docs/guide.md, block 2"},
		"without a rule": {want: "ada-lovelace/p"},
	} {
		t.Run(name, func(t *testing.T) {
			p, bodies := standInModel(t, "Merci.")
			ctx := blockstore.WithSourceRel(t.Context(), "docs/guide.md")
			parts := readMarkdown(t, text)
			if tc.rule {
				redact, err := libtools.NewRedactTool(&libtools.RedactConfig{
					Detectors: []string{libtools.DetectRules},
					Rules:     []redaction.Rule{{Term: "Ada Lovelace", Category: redaction.CategoryPerson}},
				})
				require.NoError(t, err)
				parts = runStepIn(ctx, t, redact, parts)
			}
			translate := aitools.NewAITranslateTool(p, aitools.AITranslateConfig{
				SourceLocale: "en", TargetLocale: "fr", Provider: "ollama", Model: "stand-in", BatchSize: 1, BatchConcurrency: 1,
			})
			runStepIn(ctx, t, translate, parts)

			var labels []string
			for _, f := range translate.FailedDrafts() {
				labels = append(labels, f.Label())
			}
			assert.Contains(t, labels, tc.want)
			assert.Equal(t, !tc.rule, strings.Contains(strings.Join(bodies(), "\n"), "ada-lovelace/p"))
		})
	}
}

// An extractor can name a person otherwise than the text does. Nothing says then
// what to withhold, so that text goes in no request and is named by its place. The
// other texts are translated, and the name is withheld wherever they write it.
func TestAITranslate_LeavesOutATextWhoseEntityIsNowhereInIt(t *testing.T) {
	const text = "Thank her.\n\nWrite to A. Lovelace.\n\nAsk Ada\nLovelace first.\n\nGo on.\n"
	for route, size := range map[string]int{"one text per request": 1, "a batch": 8} {
		t.Run(route, func(t *testing.T) {
			p, bodies := standInModel(t, "Merci.")
			extract := aitools.NewAIEntityExtractTool(nil, &mockNERProvider{entities: map[string][]ner.DetectedEntity{
				"Write": {{Text: "Ada Lovelace", Type: model.EntityPerson, Offset: 9, Length: 11}},
				"Ask":   {{Text: "Ada Lovelace", Type: model.EntityPerson, Offset: 70, Length: 12}},
			}}, aitools.AIEntityExtractConfig{Locale: "en"})
			redact, err := libtools.NewRedactTool(&libtools.RedactConfig{Detectors: []string{libtools.DetectEntities}})
			require.NoError(t, err)
			translate := aitools.NewAITranslateTool(p, aitools.AITranslateConfig{
				SourceLocale: "en", TargetLocale: "fr", Provider: "ollama", Model: "stand-in", BatchSize: size, BatchConcurrency: 1,
			})
			unredact, err := libtools.NewUnredactTool(&libtools.UnredactConfig{})
			require.NoError(t, err)
			ctx := blockstore.WithSourceRel(t.Context(), "docs/guide.md")
			parts := readMarkdown(t, text)
			for _, step := range []tool.Tool{extract, redact, translate, unredact} {
				parts = runStepIn(ctx, t, step, parts)
			}

			for _, b := range bodies() {
				assert.NotContains(t, b, "Lovelace")
			}
			left := translate.LeftOut()
			require.Len(t, left, 1)
			assert.Equal(t, "docs/guide.md, block 2: entity-extract named a value kapi cannot find in the text, so kapi did not send it", left[0].Error())
			var sources []string
			for _, part := range parts {
				if b, ok := part.Resource.(*model.Block); ok && b.Translatable {
					sources = append(sources, b.SourceText())
				}
			}
			assert.Equal(t, []string{"Thank her.", "Write to A. Lovelace.", "Ask Ada\nLovelace first.", "Go on."}, sources)
		})
	}
}

// A model and a recognizer can both report what the text does not write, or report
// the same words as two things. A redact step asks for some types only, so each
// report stays a mark of its own, whichever of the two makes it.
func TestAIEntityExtract_KeepsEveryEntityForTheRedactStep(t *testing.T) {
	const person, date = "Ada Lovelace", "the tenth of December"
	for name, tc := range map[string]struct {
		text           string
		offset, length int    // where both extractors say it is
		person         string // the text with persons withheld
		date           string // and with dates withheld
		personNowhere  bool
		dateNowhere    bool
	}{
		"both nowhere, outside the text": {"Ask A. L. on 10/12.", 90, 8, "[REDACTED:Person]", "[REDACTED:Date]", true, true},
		"both nowhere, at one place":     {"Ask A. L. on 10/12.", 4, 5, "[REDACTED:Person]", "[REDACTED:Date]", true, true},
		"the text is the person":         {"Ada Lovelace", 90, 8, "[REDACTED:Person]", "[REDACTED:Date]", false, true},
		"the text is the date":           {"The tenth of\nDecember", 0, 21, "[REDACTED:Person]", "[REDACTED:Date]", true, false},
	} {
		for _, personFrom := range []model.ExtractionSource{model.ExtractionSourceLLM, model.ExtractionSourceNER} {
			for _, steps := range []int{1, 2} {
				for _, withheld := range []string{"person", "date"} {
					t.Run(fmt.Sprintf("%s/person from %s/%d steps/%s withheld", name, personFrom, steps, withheld), func(t *testing.T) {
						byModel, byRecognizer := extractionEntity{Text: person, Type: "person"}, ner.DetectedEntity{Text: date, Type: model.EntityDate}
						if personFrom == model.ExtractionSourceNER {
							byModel, byRecognizer = extractionEntity{Text: date, Type: "date"}, ner.DetectedEntity{Text: person, Type: model.EntityPerson}
						}
						byModel.Offset, byModel.Length = tc.offset, tc.length
						byRecognizer.Offset, byRecognizer.Length = tc.offset, tc.length
						marked := extractIn(t, steps, model.NewBlock("tu1", tc.text), byModel, byRecognizer)
						require.Len(t, marked.OverlayOf(model.OverlayEntity).Spans, 2)

						redact, err := libtools.NewRedactTool(&libtools.RedactConfig{EntityTypes: []string{withheld}, Detectors: []string{libtools.DetectEntities}})
						require.NoError(t, err)
						got := runStepIn(t.Context(), t, redact, []*model.Part{{Type: model.PartBlock, Resource: marked}})[0].Resource.(*model.Block)
						want, nowhere := tc.person, tc.personNowhere
						if withheld == "date" {
							want, nowhere = tc.date, tc.dateNowhere
						}
						shown, _ := redaction.VisibleText(got.SourceRuns())
						assert.Equal(t, want, shown)
						entry := got.Annotations[redaction.SecretAnnotationKey].(*redaction.SecretAnnotation)
						assert.Equal(t, nowhere, entry.Hold == redaction.HoldUnplaced)
						_, err = redaction.NewEgress(entry.Policy, entry).Redact(t.Context(), []string{shown})
						assert.Equal(t, nowhere, err != nil, "whether a request with the text is refused")
					})
				}
			}
		}
	}
}

// Two extractors that read the same words differently leave two marks, and two
// that agree leave one. So does an extraction that runs again.
func TestAIEntityExtract_AddsEachEntityOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		text         string
		byModel      extractionEntity
		byRecognizer ner.DetectedEntity
		want         []model.EntityType
	}{
		"they agree": {"Ask Ada now", extractionEntity{Text: "Ada", Type: "person", Offset: 4, Length: 3},
			ner.DetectedEntity{Text: "Ada", Type: model.EntityPerson, Offset: 4, Length: 3}, []model.EntityType{model.EntityPerson}},
		"they agree on one nowhere": {"Ask her now", extractionEntity{Text: "Ada  Lovelace", Type: "person", Offset: 90, Length: 3},
			ner.DetectedEntity{Text: "ada lovelace", Type: model.EntityPerson, Offset: 90, Length: 3}, []model.EntityType{model.EntityPerson}},
		"they differ": {"Ask Ada now", extractionEntity{Text: "Ada", Type: "product", Offset: 90, Length: 3},
			ner.DetectedEntity{Text: "Ada", Type: model.EntityPerson, Offset: 4, Length: 3}, []model.EntityType{model.EntityProduct, model.EntityPerson}},
	} {
		for _, steps := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/%d steps", name, steps), func(t *testing.T) {
				block := model.NewBlock("tu1", tc.text)
				for range 2 {
					block = extractIn(t, steps, block, tc.byModel, tc.byRecognizer)
					var got []model.EntityType
					for _, s := range block.OverlayOf(model.OverlayEntity).Spans {
						got = append(got, s.Value.(*model.EntityAnnotation).Type)
					}
					assert.ElementsMatch(t, tc.want, got)
				}
			})
		}
	}
}

// A person's mark keeps its words to itself, except from a name the text does not
// write: that one says nothing about these words.
func TestAIEntityExtract_LeavesAPersonsWords(t *testing.T) {
	block := model.NewBlock("tu1", "Dashboard")
	block.AddOverlaySpan(model.OverlayEntity, model.Span{ID: "entity:0", Range: model.RangeAnchor(block.SourceRuns(), 0, 9),
		Value: &model.EntityAnnotation{Text: "Dashboard", Type: model.EntityProduct, Source: model.ExtractionSourceManual}})
	got := extractIn(t, 1, block, extractionEntity{Text: "Dashboard", Type: "person", Offset: 0, Length: 9},
		ner.DetectedEntity{Text: "Ada Lovelace", Type: model.EntityPerson, Offset: 0, Length: 9})
	spans := got.OverlayOf(model.OverlayEntity).Spans
	require.Len(t, spans, 2)
	assert.Equal(t, model.ExtractionSourceManual, spans[0].Value.(*model.EntityAnnotation).Source)
	assert.Equal(t, "Ada Lovelace", spans[1].Value.(*model.EntityAnnotation).Text)
}

// extractIn runs an extraction over block in which a model and a recognizer each
// report one entity, in one step or in two.
func extractIn(t *testing.T, steps int, block *model.Block, byModel extractionEntity, byRecognizer ner.DetectedEntity) *model.Block {
	t.Helper()
	mock := aiprovider.NewMockProvider()
	mock.ChatStructuredFunc = func(context.Context, []aiprovider.Message, aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		return &aiprovider.ChatResponse{Model: "test", Content: extractionResponse([]extractionBlock{{
			BlockID: "tu1", Entities: []extractionEntity{byModel}, TermCandidates: []extractionTermCan{},
		}})}, nil
	}
	recognizer := &mockNERProvider{entities: map[string][]ner.DetectedEntity{"": {byRecognizer}}}
	cfg := aitools.AIEntityExtractConfig{Locale: "en"}
	chain := []tool.Tool{aitools.NewAIEntityExtractTool(mock, recognizer, cfg)}
	if steps == 2 {
		chain = []tool.Tool{aitools.NewAIEntityExtractTool(mock, nil, cfg), aitools.NewAIEntityExtractTool(nil, recognizer, cfg)}
	}
	parts := []*model.Part{{Type: model.PartBlock, Resource: block}}
	for _, step := range chain {
		parts = runStepIn(t.Context(), t, step, parts)
	}
	return parts[0].Resource.(*model.Block)
}
