package tools_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ai/ner"
	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/blockstore/sqlitestore"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/tool"
	libtools "github.com/neokapi/neokapi/core/tools"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// In redaction a doubt withholds. Each case is a text an extractor did not look
// at, or did not say all about, and the name in it goes in no request.
func TestAITranslate_WithholdsInDoubt(t *testing.T) {
	const notRead = "entity-extract did not look at the text, so what to withhold is not known, and kapi did not send it"
	type block struct {
		id   string
		runs []model.Run
	}
	plain := func(texts ...string) []block {
		var out []block
		for i, s := range texts {
			out = append(out, block{fmt.Sprintf("tu%d", i+1), []model.Run{model.TextR(s)}})
		}
		return out
	}
	plural := func(one, other string) []block {
		return []block{{"tu1", []model.Run{{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
			model.PluralOne: {model.TextR(one)}, model.PluralOther: {model.TextR(other)},
		}}}}}}
	}
	honest := func(asked []extractionBlock) []extractionBlock { return asked }
	name := ner.DetectedEntity{Text: "Ada Lovelace", Type: model.EntityPerson, Offset: 4, Length: 12}

	for what, tc := range map[string]struct {
		blocks     []block
		model      func(asked []extractionBlock) []extractionBlock // from what a careful model answers
		recognizer ner.Provider
		before     []redaction.Rule // a redact step ahead of the extraction
		after      []redaction.Rule // one that looks for rules only, after it
		left       []string
		says       string // what the extraction says of the run
		batchOnly  bool
	}{
		"the recognizer fails": {
			blocks: plain("Go on.", "Ask Ada Lovelace."), recognizer: answering(nil, errors.New("no model file")),
			left: []string{"block 1: " + notRead, "block 2: " + notRead},
			says: "entity-extract did not look for names in 2 blocks: the recognizer failed: no model file",
		},
		"the recognizer fails and a step looks for rules first": {
			blocks: plain("Ask Ada Lovelace."), recognizer: answering(nil, errors.New("no model file")),
			after: []redaction.Rule{{Term: "Ask", Category: "other"}},
			left:  []string{"block 1: " + notRead},
			says:  "entity-extract did not look for names in 1 block: the recognizer failed: no model file",
		},
		"the recognizer reads a part of the text": {
			blocks: plain("Ask Ada Lovelace."), recognizer: answering([]ner.Response{{Unread: true}}, nil),
			left: []string{"block 1: " + notRead},
			says: "entity-extract did not look for names in 1 block: the recognizer did not read the whole text",
		},
		"the recognizer fails beside a model": {
			blocks: plain("Go on.", "Ask Ada Lovelace."), recognizer: answering(nil, errors.New("no model file")),
			model: func(asked []extractionBlock) []extractionBlock {
				for i := range asked {
					asked[i].Entities = nil
				}
				return asked
			},
			left: []string{"block 1: " + notRead, "block 2: " + notRead},
			says: "entity-extract did not look for names in 2 blocks: the recognizer failed: no model file",
		},
		"the recognizer answers for one text less": {
			blocks: plain("Ask Ada Lovelace.", "Go on."), recognizer: answering([]ner.Response{{}}, nil),
			left: []string{"block 1: " + notRead, "block 2: " + notRead}, batchOnly: true,
			says: "entity-extract did not look for names in 2 blocks: the recognizer returned no result for them",
		},
		"the model leaves the text out": {
			blocks: plain("Go on.", "Ask Ada Lovelace."),
			model: func(asked []extractionBlock) []extractionBlock {
				return without(asked, "tu2")
			},
			left: []string{"block 2: " + notRead},
			says: "entity-extract did not look for names in 1 block: the model returned no result for it",
		},
		"the model leaves the text out once": {
			blocks: plain("Go on.", "Ask Ada Lovelace."),
			model: func(asked []extractionBlock) []extractionBlock {
				if len(asked) > 1 {
					return without(asked, "tu2")
				}
				return asked
			},
		},
		"the model answers for another text": {
			blocks: plain("Go on.", "Ask Ada Lovelace."),
			model: func(asked []extractionBlock) []extractionBlock {
				kept := without(asked, "tu2")
				return append(kept, extractionBlock{BlockID: "tu9"})
			},
			left: []string{"block 2: " + notRead},
			says: "entity-extract did not look for names in 1 block: the model returned no result for it",
		},
		"two texts have one id": {
			blocks: []block{{"tu1", plain("Ask Ada Lovelace.")[0].runs}, {"tu1", plain("Go on.")[0].runs}},
			model:  honest,
		},
		"the name is in another plural form": {
			blocks: plural("Ada Lovelace waits.", "They wait."), model: honest,
		},
		"the name is in a plural form with a withheld value": {
			blocks: plural("Go on.", "Ada Lovelace waits for Bob."), before: []redaction.Rule{{Term: "Bob", Category: "person"}},
			model: honest,
		},
		"the name is beside a withheld value in a plural form": {
			blocks: plural("Go on.", "Ada Lovelace waits."), before: []redaction.Rule{{Term: "Lovelace", Category: "person"}},
			model: honest,
		},
		"the name is beside a withheld value": {
			blocks: plain("Go on.", "Ask Ada Lovelace."), before: []redaction.Rule{{Term: "Lovelace", Category: "person"}},
			model: honest,
		},
		"the name goes on after a withheld value": {
			blocks: plain("山田太郎に聞く。太郎は待つ。"), before: []redaction.Rule{{Term: "山田", Category: "person"}},
			recognizer: answering([]ner.Response{{Entities: []ner.DetectedEntity{{Text: "[REDACTED:Person]太郎", Type: model.EntityPerson}}}}, nil),
		},
		"the recognizer and nothing else": {
			blocks: plain("Ask Ada Lovelace."), recognizer: answering([]ner.Response{{Entities: []ner.DetectedEntity{name}}}, nil),
		},
	} {
		for _, size := range []int{1, 8} {
			if tc.batchOnly && size == 1 {
				continue
			}
			t.Run(fmt.Sprintf("%s/%d in a request", what, size), func(t *testing.T) {
				var llm aiprovider.LLMProvider
				if tc.model != nil {
					llm = carefulModel(tc.model)
				}
				var parts []*model.Part
				for _, b := range tc.blocks {
					read := model.NewBlock(b.id, "")
					read.SetSourceRuns(b.runs)
					parts = append(parts, &model.Part{Type: model.PartBlock, Resource: read})
				}
				var steps []tool.Tool
				if tc.before != nil {
					steps = append(steps, redactStep(t, libtools.RedactConfig{Detectors: []string{libtools.DetectRules}, Rules: tc.before}))
				}
				extract := aitools.NewAIEntityExtractTool(llm, tc.recognizer, aitools.AIEntityExtractConfig{Locale: "en", BatchSize: size})
				steps = append(steps, extract)
				if tc.after != nil {
					steps = append(steps, redactStep(t, libtools.RedactConfig{Detectors: []string{libtools.DetectRules}, Rules: tc.after}))
				}
				steps = append(steps, redactStep(t, libtools.RedactConfig{Detectors: []string{libtools.DetectEntities}}))

				p, bodies := standInModel(t, "Merci.")
				translate := aitools.NewAITranslateTool(p, aitools.AITranslateConfig{
					SourceLocale: "en", TargetLocale: "fr", Provider: "ollama", Model: "stand-in", BatchSize: size, BatchConcurrency: 1,
					Context: aitools.ContextNeighbours,
				})
				ctx := blockstore.WithSourceRel(t.Context(), "docs/guide.md")
				for _, step := range append(steps, translate) {
					parts = runStepIn(ctx, t, step, parts)
				}
				for _, b := range bodies() {
					for _, name := range []string{"Ada", "Lovelace", "山田", "太郎"} {
						assert.NotContains(t, b, name)
					}
				}
				var left []string
				for _, held := range translate.LeftOut() {
					left = append(left, strings.TrimPrefix(held.Error(), "docs/guide.md, "))
				}
				assert.ElementsMatch(t, tc.left, left)
				assert.Equal(t, tc.says, strings.Join(extract.NotRead(), "\n"))
			})
		}
	}
}

// askedPrior counts how often it is asked for an earlier version.
type askedPrior struct {
	everyPrior
	asked atomic.Int32
}

func (p *askedPrior) PriorVersion(ctx context.Context, req corememory.VersionRequest) (corememory.Version, bool) {
	p.asked.Add(1)
	return p.everyPrior.PriorVersion(ctx, req)
}

func redactStep(t *testing.T, cfg libtools.RedactConfig) tool.Tool {
	t.Helper()
	step, err := libtools.NewRedactTool(&cfg)
	require.NoError(t, err)
	return step
}

func without(blocks []extractionBlock, id string) []extractionBlock {
	var out []extractionBlock
	for _, b := range blocks {
		if b.BlockID != id {
			out = append(out, b)
		}
	}
	return out
}

// carefulModel names Ada Lovelace in every text it is asked about that writes the
// name, or what it can see of it, and hands its answer to change.
func carefulModel(change func([]extractionBlock) []extractionBlock) aiprovider.LLMProvider {
	asked := regexp.MustCompile(`Block \(id: ([^)]+)\):\n("(?:[^"\\]|\\.)*")`)
	names := regexp.MustCompile(`Ada (Lovelace|\[REDACTED:Person\])`)
	mock := aiprovider.NewMockProvider()
	mock.ChatStructuredFunc = func(_ context.Context, messages []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		var blocks []extractionBlock
		for _, m := range asked.FindAllStringSubmatch(messages[len(messages)-1].Text(), -1) {
			b := extractionBlock{BlockID: m[1], Entities: []extractionEntity{}, TermCandidates: []extractionTermCan{}}
			if at := names.FindStringIndex(m[2]); at != nil {
				b.Entities = append(b.Entities, extractionEntity{Text: m[2][at[0]:at[1]], Type: "person", Offset: at[0] - 1, Length: at[1] - at[0]})
			}
			blocks = append(blocks, b)
		}
		return &aiprovider.ChatResponse{Model: "test", Content: extractionResponse(change(blocks))}, nil
	}
	return mock
}

// answering is a recognizer that gives one answer whatever it is asked.
func answering(responses []ner.Response, err error) ner.Provider {
	return &fixedRecognizer{responses: responses, err: err}
}

type fixedRecognizer struct {
	mockNERProvider
	responses []ner.Response
	err       error
}

// A redraft under the entities detector is not shown the wording a reviewer
// rejected. A model that writes it again is told so, and it is not kept.
func TestAITranslate_KeepsNoRejectedWordingItWasNotShown(t *testing.T) {
	for what, tc := range map[string]struct{ source, rejected, reply string }{
		"a name in the text": {"Ask Bob Smith.", "Demandez à Bob Smith.", `Demandez à <x id="p1"/>.`},
		"no name in it":      {"Go on.", "Continuez.", "Continuez."},
	} {
		for _, size := range []int{1, 8} {
			t.Run(fmt.Sprintf("%s/%d in a request", what, size), func(t *testing.T) {
				var parts []*model.Part
				units := tool.ReviewFeedback{}
				for _, id := range []string{"one", "two"} {
					parts = append(parts, &model.Part{Type: model.PartBlock, Resource: blockNamed(id, tc.source)})
					units["docs/guide.md#"+id] = tool.UnitReviewFeedback{Rejections: []tool.ReviewRejection{{
						Text: tc.rejected, TargetHash: state.TargetHash(tc.rejected), Reasons: []string{"tone"},
					}}}
				}
				p, bodies := standInModel(t, tc.reply)
				ctx := blockstore.WithSourceRel(t.Context(), "docs/guide.md")
				for _, step := range []tool.Tool{
					aitools.NewAIEntityExtractTool(nil, recognizer(func(text string) ner.Response {
						if at := strings.Index(text, "Bob Smith"); at >= 0 {
							return ner.Response{Entities: []ner.DetectedEntity{{Text: "Bob Smith", Type: model.EntityPerson, Offset: at, Length: 9}}}
						}
						return ner.Response{}
					}), aitools.AIEntityExtractConfig{Locale: "en", BatchSize: size}),
					redactStep(t, libtools.RedactConfig{Detectors: []string{libtools.DetectEntities}}),
					aitools.NewAITranslateTool(p, aitools.AITranslateConfig{
						SourceLocale: "en", TargetLocale: "fr", Provider: "ollama", Model: "stand-in", BatchSize: size, BatchConcurrency: 1,
						ReviewFeedback: tool.ReviewFeedbackGrant{Units: units},
					}),
				} {
					parts = runStepIn(ctx, t, step, parts)
				}
				for _, part := range parts {
					assert.False(t, part.Resource.(*model.Block).HasTarget("fr"), "a rejected wording is no draft")
				}
				sent := bodies()
				assert.NotContains(t, sent[0], "rejected draft: Demandez")
				assert.NotContains(t, sent[0], "Continuez")
				last := sent[len(sent)-1]
				assert.Contains(t, last, "rejected draft: "+strings.Fields(tc.rejected)[0], "the model wrote it itself")
				assert.NotContains(t, strings.Join(sent, "\n"), "Smith")
			})
		}
	}
}

func (f *fixedRecognizer) DetectEntities(context.Context, ner.Request) (*ner.Response, error) {
	if f.err != nil || len(f.responses) == 0 {
		return nil, f.err
	}
	return &f.responses[0], nil
}

func (f *fixedRecognizer) DetectEntitiesBatch(context.Context, []ner.Request) ([]ner.Response, error) {
	return f.responses, f.err
}

// recognizer answers for each text by itself.
type recognizer func(text string) ner.Response

func (r recognizer) DetectEntities(_ context.Context, req ner.Request) (*ner.Response, error) {
	resp := r(req.Text)
	return &resp, nil
}

func (r recognizer) DetectEntitiesBatch(_ context.Context, reqs []ner.Request) ([]ner.Response, error) {
	var out []ner.Response
	for _, req := range reqs {
		out = append(out, r(req.Text))
	}
	return out, nil
}

func (recognizer) SupportedLocales() []model.LocaleID { return nil }
func (recognizer) Name() string                       { return "by text" }
func (recognizer) Close() error                       { return nil }

// An extractor reads what a text says now. A request leaves out what somebody
// wrote beside it, which can hold other names, and what the text said before. The
// project's own rules go along, without the names of the text.
func TestAITranslate_SendsOnlyWhatIsReadOrARule(t *testing.T) {
	for _, size := range []int{1, 8} {
		t.Run(fmt.Sprintf("%d in a request", size), func(t *testing.T) {
			var parts []*model.Part
			units := tool.ReviewFeedback{}
			for _, id := range []string{"bob-smith.title", "ada-lovelace.title", "nobody-read.this"} {
				parts = append(parts, &model.Part{Type: model.PartBlock, Resource: blockNamed(id, "Ask Bob Smith.")})
				units["docs/guide.md#"+id] = tool.UnitReviewFeedback{Rejections: []tool.ReviewRejection{{
					Text: "Demandez à Bob Smith ou Ada Lovelace.", Reasons: []string{"tone"}, Note: "As in the letter to Ada Lovelace.", Check: "Ada Lovelace is left out",
				}}}
			}
			parts[2].Resource = blockNamed("nobody-read.this", "Ada Lovelace knows Bob Smith.")
			bob := ner.DetectedEntity{Text: "Bob Smith", Type: model.EntityPerson, Offset: 4, Length: 9}
			recognize := recognizer(func(text string) ner.Response {
				if strings.HasPrefix(text, "Ada") {
					return ner.Response{Unread: true}
				}
				return ner.Response{Entities: []ner.DetectedEntity{bob}}
			})
			p, bodies := standInModel(t, "Merci.")
			ctx := blockstore.WithSourceRel(t.Context(), "docs/guide.md")
			for _, step := range []tool.Tool{
				aitools.NewAIEntityExtractTool(nil, recognize, aitools.AIEntityExtractConfig{Locale: "en", BatchSize: size}),
				redactStep(t, libtools.RedactConfig{Detectors: []string{libtools.DetectEntities}}),
				redactStep(t, libtools.RedactConfig{Detectors: []string{libtools.DetectRules}, Rules: []redaction.Rule{{Term: "Halcyon", Category: "product"}}}),
			} {
				parts = runStepIn(ctx, t, step, parts)
			}
			earlier := &askedPrior{source: "Ask Ada Lovelace.", target: "Demandez à Ada Lovelace."}
			store, err := sqlitestore.New(filepath.Join(t.TempDir(), "blocks.db"))
			require.NoError(t, err)
			defer store.Close()
			sess, err := store.Begin(ctx)
			require.NoError(t, err)
			in, out := make(chan *model.Part, len(parts)), make(chan *model.Part, len(parts))
			for _, part := range parts {
				in <- part
			}
			close(in)
			require.NoError(t, aitools.NewAITranslateTool(p, aitools.AITranslateConfig{
				SourceLocale: "en", TargetLocale: "fr", Provider: "ollama", Model: "stand-in", BatchSize: size, BatchConcurrency: 1,
				Context: aitools.ContextNeighbours, Memory: earlier, ReviewFeedback: tool.ReviewFeedbackGrant{Units: units},
				Instruction: "Address Bob Smith as a colleague.",
				TermRules:   []coreprofile.TermRule{{Term: "Ask", Replacement: "Demander à Bob Smith"}},
				Profile: &coreprofile.VoiceProfile{
					Name: "v", Tone: coreprofile.ToneProfile{Guidelines: "Bob Smith likes short words."},
					Examples: []coreprofile.VoiceExample{{Before: "Hello", After: "Dear Bob Smith", Explanation: "Bob Smith is a guest."}},
				},
			}).SessionProcess(ctx, sess, in, out))
			require.NoError(t, sess.Commit())
			assert.Zero(t, earlier.asked.Load(), "what a text said before has no part in its draft or in the key it is stored under")
			all := strings.Join(bodies(), "\n")
			for _, sent := range []string{tool.RejectionReasonPhrase("tone"), "as a colleague", "Demander à", "likes short words", "Dear "} {
				assert.Contains(t, all, sent)
			}
			for _, name := range []string{"ada", "lovelace", "bob", "smith"} {
				assert.NotContains(t, strings.ToLower(all), name)
			}
		})
	}
}
