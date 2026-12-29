package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/tool"
	libtools "github.com/neokapi/neokapi/core/tools"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// askedFor returns the blocks that a request asks the model to translate, without
// those it shows beside them.
func askedFor(t *testing.T, messages []aiprovider.Message) []string {
	t.Helper()
	last := messages[len(messages)-1].Text()
	if !strings.HasPrefix(last, "{") {
		return []string{last}
	}
	var texts []string
	for _, s := range segmentsOf(t, messages) {
		texts = append(texts, s.Text)
	}
	return texts
}

func segmentsOf(t *testing.T, messages []aiprovider.Message) []prompt.BatchSegment {
	t.Helper()
	var payload struct{ Segments []prompt.BatchSegment }
	require.NoError(t, json.Unmarshal([]byte(messages[len(messages)-1].Text()), &payload))
	return payload.Segments
}

// shown writes the requests of a mock, each block with the blocks beside it:
// "before | text | after", a translation as "source=translation".
func shown(t *testing.T, mock *aiprovider.MockProvider) (requests [][]string) {
	t.Helper()
	side := func(texts []prompt.Nearby) string {
		var out []string
		for _, n := range texts {
			if n.Translation != "" {
				n.Text += "=" + n.Translation
			}
			out = append(out, n.Text)
		}
		return strings.Join(out, ", ")
	}
	for _, call := range mock.ChatStructuredCalls {
		var request []string
		for _, s := range segmentsOf(t, call.Messages) {
			request = append(request, side(s.Before)+" | "+s.Text+" | "+side(s.After))
		}
		requests = append(requests, request)
	}
	for _, call := range mock.TranslateCalls {
		requests = append(requests, []string{side(call.BlockContext.Before) + " | " + call.Source + " | " + side(call.BlockContext.After)})
	}
	return requests
}

// letters is a document of texts A, B, C and so on. Those in translated have a
// French translation: "a" for A.
func letters(n int, translated string) []*model.Block {
	blocks := make([]*model.Block, n)
	for i := range blocks {
		name := string(rune('A' + i))
		blocks[i] = model.NewBlock(name, name)
		blocks[i].Name = name
		if strings.Contains(translated, name) {
			blocks[i].SetTargetText(model.LocaleFrench, strings.ToLower(name))
		}
	}
	return blocks
}

func translateBlocks(t *testing.T, tl tool.Tool, blocks []*model.Block) []*model.Block {
	t.Helper()
	in := make([]*model.Part, len(blocks))
	for i, b := range blocks {
		in[i] = &model.Part{Type: model.PartBlock, Resource: b}
	}
	out, err := tool.RunOnParts(t.Context(), tl, in)
	require.NoError(t, err)
	require.Len(t, out, len(blocks))
	for i, p := range out {
		assert.Same(t, blocks[i], p.Resource, "the parts keep their order")
	}
	return blocks
}

// A request shows up to two blocks on each side of those it translates, with the
// translations they have. None of them is asked for.
func TestAITranslate_ShowsTheTextsBesideARequest(t *testing.T) {
	for name, tc := range map[string]struct {
		blocks []*model.Block
		cfg    func(*tools.AITranslateConfig)
		want   [][]string
	}{
		"the requests of a first run": {
			blocks: letters(7, ""),
			cfg:    func(c *tools.AITranslateConfig) { c.BatchSize = 3 },
			want: [][]string{
				{" | A | ", " | B | ", " | C | D, E"},
				{"B=[fr] B, C=[fr] C | D | ", " | E | ", " | F | G"},
				{"E=[fr] E, F=[fr] F | G | "},
			},
		},
		"one changed text": {
			blocks: letters(7, "ABCEFG"),
			want:   [][]string{{"B=b, C=c | D | E=e, F=f"}},
		},
		"a gap in a request": {
			blocks: letters(9, "CDEFG"),
			want:   [][]string{{" | A | ", " | B | C=c, D=d", "F=f, G=g | H | ", " | I | "}},
		},
		"a small gap is shown once": {
			blocks: letters(5, "BCD"),
			want:   [][]string{{" | A | B=b, C=c", "D=d | E | "}},
		},
		"one text to a request": {
			blocks: letters(4, ""),
			cfg:    func(c *tools.AITranslateConfig) { c.BatchSize = 0; c.Batching = tools.BatchingSingle },
			want: [][]string{
				{" | A | B, C"}, {"A=[fr] A | B | C, D"}, {"A=[fr] A, B=[fr] B | C | D"}, {"B=[fr] B, C=[fr] C | D | "},
			},
		},
		"protected terms, one text to a request": {
			blocks: letters(3, "A"),
			cfg:    func(c *tools.AITranslateConfig) { c.DNT = []string{"kapi"} },
			want:   [][]string{{"A=a | B | C"}, {"A=a, B=[fr] B | C | "}},
		},
		"a wider window": {
			blocks: letters(7, "ABCEFG"),
			cfg:    func(c *tools.AITranslateConfig) { c.ContextWindow = 3 },
			want:   [][]string{{"A=a, B=b, C=c | D | E=e, F=f, G=g"}},
		},
		"the key alone": {
			blocks: letters(3, "AC"),
			cfg:    func(c *tools.AITranslateConfig) { c.Context = tools.ContextKey },
			want:   [][]string{{" | B | "}},
		},
		"nothing but the text": {
			blocks: letters(3, "AC"),
			cfg:    func(c *tools.AITranslateConfig) { c.Context = tools.ContextNone },
			want:   [][]string{{" | B | "}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := autoConfig()
			cfg.SkipMatched = true
			if tc.cfg != nil {
				tc.cfg(&cfg)
			}
			mock := groupMock(t, nil)
			before := map[string]string{}
			for _, b := range tc.blocks {
				before[b.ID] = b.TargetText(model.LocaleFrench)
			}
			translateBlocks(t, tools.NewAITranslateTool(mock, cfg), tc.blocks)
			assert.ElementsMatch(t, tc.want, shown(t, mock))
			for _, b := range tc.blocks {
				if before[b.ID] != "" {
					assert.Equal(t, before[b.ID], b.TargetText(model.LocaleFrench), "a text that is only shown keeps its translation")
				} else {
					assert.Equal(t, "[fr] "+b.SourceText(), b.TargetText(model.LocaleFrench))
				}
			}
		})
	}
}

// When a reply is cut off, kapi asks for each half in a request of its own. A
// half shows the blocks of the other beside its own.
func TestAITranslate_AHalfOfARequestShowsTheOther(t *testing.T) {
	cfg := autoConfig()
	mock := groupMock(t, nil)
	answer := mock.ChatStructuredFunc
	mock.ChatStructuredFunc = func(ctx context.Context, m []aiprovider.Message, s aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		if len(segmentsOf(t, m)) == 4 {
			return &aiprovider.ChatResponse{Content: `{"translations": [`, Truncated: true}, nil
		}
		return answer(ctx, m, s)
	}
	translateBlocks(t, tools.NewAITranslateTool(mock, cfg), letters(4, ""))
	assert.Equal(t, [][]string{
		{" | A | ", " | B | ", " | C | ", " | D | "},
		{" | A | ", " | B | C, D"},
		{"A, B | C | ", " | D | "},
	}, shown(t, mock))
}

// A plural is translated one form at a time. Each form is sent with the blocks
// beside the plural, and a request beside it shows it as its last form reads.
func TestAITranslate_ShowsTheTextsBesideAPlural(t *testing.T) {
	cfg := autoConfig()
	cfg.SkipMatched = true
	mock := groupMock(t, nil)
	doc := letters(3, "C")
	doc[1] = inboxBlock("B")
	translateBlocks(t, tools.NewAITranslateTool(mock, cfg), doc)
	requests := shown(t, mock)
	require.Greater(t, len(requests), 2)
	for _, r := range requests {
		require.Len(t, r, 1)
		if strings.Contains(r[0], " | A | ") {
			assert.Contains(t, r[0], "You have {…} new messages in your inbox.")
			continue
		}
		assert.True(t, strings.HasSuffix(r[0], " | C=c"), r[0])
	}
}

// A request does not show what kapi does not send, nor a translation that does
// not belong to its text.
func TestAITranslate_LeavesOutWhatARequestMustNotShow(t *testing.T) {
	cfg := autoConfig()
	cfg.SkipMatched = true
	cfg.Constraints = constraint.Constraint{Blocks: []constraint.BlockRule{
		{Keys: []string{"B"}, Constraints: constraint.Slot{Translate: new(bool)}},
	}}
	cfg.ReviewFeedback = tool.ReviewFeedbackGrant{Units: tool.ReviewFeedback{
		"E": {Held: true, Rejections: []tool.ReviewRejection{{Text: "e"}}},
	}}
	cfg.ContextWindow = 3
	doc := letters(8, "ABCDEFG")
	doc[5].SetSourceText(" ")
	mock := groupMock(t, nil)
	translateBlocks(t, tools.NewAITranslateTool(mock, cfg), doc)
	assert.Equal(t, [][]string{{"E, G=g | H | "}}, shown(t, mock), "E is rejected, F is empty")

	mock = groupMock(t, nil)
	doc = letters(5, "ABC")
	doc[2].Translatable = false
	translateBlocks(t, tools.NewAITranslateTool(mock, cfg), doc[:4])
	assert.Equal(t, [][]string{{"A=a | D | "}}, shown(t, mock), "B is not for translation, C is not translatable")

	cfg.ReviewFeedback = tool.ReviewFeedbackGrant{Units: tool.ReviewFeedback{"A": {Held: true}}}
	mock = groupMock(t, nil)
	doc = letters(4, "C")
	doc[2].Properties[model.PropSourceHeld] = "1"
	translateBlocks(t, tools.NewAITranslateTool(mock, cfg), doc)
	assert.Equal(t, [][]string{{"A | D | "}}, shown(t, mock), "C waits for its source, and its translation is not A's")
}

// The store has the translation of a file for another source of the text, so the
// translation in the file is outdated and the request shows the text alone.
func TestAITranslate_LeavesOutAnOutdatedTranslation(t *testing.T) {
	cfg := autoConfig()
	store := openBlocks(t)
	keyed := func(blocks []*model.Block) []*model.Block {
		for _, b := range blocks {
			b.Key = b.Name
		}
		return blocks
	}
	_, err := runStored(t, store, tools.NewAITranslateTool(groupMock(t, nil), cfg), keyed(letters(3, "")))
	require.NoError(t, err)

	doc := keyed(letters(3, ""))
	for _, b := range doc[:2] {
		b.SetTargetText(model.LocaleFrench, "[fr] "+b.SourceText())
	}
	doc[1].SetSourceText("B changed")
	doc[2].SetSourceText("C changed")
	cfg.SkipMatched = true
	mock := groupMock(t, nil)
	_, err = runStored(t, store, tools.NewAITranslateTool(mock, cfg), doc)
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"A=[fr] A, B changed | C changed | "}}, shown(t, mock))
}

// The blocks beside a request take a part of what the model reads. The nearest
// come first, a block is never cut, and one that does not fit is left out.
func TestAITranslate_LeavesOutTextsThatDoNotFit(t *testing.T) {
	cfg := autoConfig()
	cfg.SkipMatched = true
	doc := letters(5, "ABDE")
	long := strings.Repeat("A long text. ", 1000)
	doc[0].SetSourceText(long)
	doc[3].SetSourceText(long)
	mock := groupMock(t, nil)
	translateBlocks(t, tools.NewAITranslateTool(mock, cfg), doc)
	assert.Equal(t, [][]string{{"B=b | C | E=e"}}, shown(t, mock))
}

// Several requests at a time show no translation that is not made yet, and the
// document keeps its order.
func TestAITranslate_RequestsInParallelShowTheTextsBesideThem(t *testing.T) {
	cfg := autoConfig()
	cfg.BatchSize, cfg.BatchConcurrency = 5, 4
	mock := groupMock(t, nil)
	doc := translateBlocks(t, tools.NewAITranslateTool(mock, cfg), textBlocks(400))
	for i, b := range doc {
		require.Equal(t, fmt.Sprintf("[fr] Text %d", i), b.TargetText(model.LocaleFrench))
	}
	require.Len(t, mock.ChatStructuredCalls, 80)
	for _, m := range mock.ChatStructuredCalls {
		segments := segmentsOf(t, m.Messages)
		first, last := segments[0], segments[len(segments)-1]
		var n int
		_, err := fmt.Sscanf(first.Text, "Text %d", &n)
		require.NoError(t, err)
		if n > 0 {
			require.Len(t, first.Before, 2)
			assert.Equal(t, fmt.Sprintf("Text %d", n-1), first.Before[1].Text)
			if made := first.Before[1].Translation; made != "" {
				assert.Equal(t, "[fr] "+first.Before[1].Text, made)
			}
		}
		if n+5 < 400 {
			require.Len(t, last.After, 2)
			assert.Equal(t, prompt.Nearby{Text: fmt.Sprintf("Text %d", n+5)}, last.After[0])
		}
	}
}

// A text beside a request is redacted under the rules of its own block, and so
// is its translation. A withheld value reads as a blank, because its token can
// stand for another value in the text the request translates.
func TestAITranslate_WithholdsAValueInTheTextsBesideARequest(t *testing.T) {
	const value = "Project Nightfall"
	redact := func(t *testing.T, cfg libtools.RedactConfig, doc []*model.Block) {
		t.Helper()
		step, err := libtools.NewRedactTool(&cfg)
		require.NoError(t, err)
		translateBlocks(t, step, doc)
	}
	document := func() []*model.Block {
		doc := letters(5, "ABDE")
		doc[1].SetSourceText("Ask " + value + ".")
		doc[1].SetTargetText(model.LocaleFrench, "Demandez à "+value+".")
		doc[2].SetSourceText("Read about " + value + " first.")
		doc[3].SetTargetText(model.LocaleFrench, "d "+strings.ToUpper(value))
		return doc
	}
	rules := libtools.RedactConfig{Detectors: []string{libtools.DetectRules},
		Rules: []redaction.Rule{{Term: value, Category: redaction.CategoryProduct, Flags: []string{redaction.FlagIgnoreCase}}}}
	for route, size := range map[string]int{"one text to a request": 1, "a batch": 8} {
		t.Run(route, func(t *testing.T) {
			cfg := autoConfig()
			cfg.SkipMatched, cfg.BatchSize = true, size
			doc := document()
			redact(t, rules, doc)
			mock := groupMock(t, nil)
			translateBlocks(t, tools.NewAITranslateTool(mock, cfg), doc)

			sent, err := json.Marshal([]any{mock.ChatStructuredCalls, mock.TranslateCalls})
			require.NoError(t, err)
			assert.NotContains(t, strings.ToLower(string(sent)), "nightfall")
			requests := shown(t, mock)
			require.Len(t, requests, 1)
			assert.True(t, strings.HasPrefix(requests[0][0], "A=a, Ask […].=Demandez à […]. | Read about "), requests[0][0])
			assert.True(t, strings.HasSuffix(requests[0][0], " | D=d […], E=e"), requests[0][0])
		})
	}
}

// A caller that gives the tool some blocks of a document gives the document too.
// The requests then show the blocks beside theirs in the document, in whatever
// order and in however many parts the caller gives them.
func TestAITranslate_ShowsTheTextsOfAGivenDocument(t *testing.T) {
	document := func(doc []*model.Block, translated string) []tools.DocumentBlock {
		out := make([]tools.DocumentBlock, len(doc))
		for i, b := range doc {
			out[i] = tools.DocumentBlock{Block: b, Translated: strings.Contains(translated, b.Name)}
		}
		return out
	}
	doc := letters(9, "ABDEGHI")
	doc[1].Translatable = false
	cfg := autoConfig()
	cfg.Document = document(doc, "ADGHI") // E has a translation of an earlier source
	mock := groupMock(t, nil)
	tl := tools.NewAITranslateTool(mock, cfg)
	stranger := model.NewBlock("Z", "Z")
	translateBlocks(t, tl, []*model.Block{doc[5], stranger, doc[2]})
	assert.Equal(t, [][]string{{" | F | G=g, H=h", " | Z | ", "A=a | C | D=d, E"}}, shown(t, mock))
	assert.Equal(t, "a", doc[0].TargetText(model.LocaleFrench), "the texts beside a request stay as they are")

	translateBlocks(t, tl, []*model.Block{doc[4]})
	assert.Equal(t, []string{"C=[fr] C, D=d | E | F=[fr] F, G=g"}, shown(t, mock)[1], "a later request shows the translations of an earlier one")

	ids, tokens := tl.BlocksAround([]*model.Block{doc[4], doc[5]})
	assert.Equal(t, []string{"C", "D", "G", "H"}, ids)
	assert.Positive(t, tokens)
	tl.LeaveOut([]string{"C", "G", "Z"})
	ids, fewer := tl.BlocksAround([]*model.Block{doc[4], doc[5]})
	assert.Equal(t, []string{"D", "H"}, ids)
	assert.Less(t, fewer, tokens)
	translateBlocks(t, tl, []*model.Block{doc[4]})
	assert.Equal(t, []string{"D=d | E | F=[fr] F"}, shown(t, mock)[2], "a block that was left out is in no later request")

	mock = groupMock(t, nil)
	tl = tools.NewAITranslateTool(mock, cfg)
	assert.Equal(t, []string{"D", "E", "G", "H"}, tl.KeepAround([]*model.Block{doc[5]}))
	translateBlocks(t, tl, []*model.Block{doc[5], doc[2]})
	assert.Equal(t, [][]string{{"D=d, E | F | G=g, H=h", " | C | "}}, shown(t, mock), "the other blocks of the document are dropped")

	cfg.Context = tools.ContextKey
	mock = groupMock(t, nil)
	tl = tools.NewAITranslateTool(mock, cfg)
	assert.Empty(t, tl.KeepAround([]*model.Block{doc[5]}))
	translateBlocks(t, tl, []*model.Block{doc[5]})
	assert.Equal(t, [][]string{{" | F | "}}, shown(t, mock))
}

// The blocks beside a block are never the reason that it stays without a
// translation. When a request with them is held back, kapi sends it without them.
// Here the asked text alone withholds a name, and with the token for the name a
// rule finds the rest of the text beside it.
func TestAITranslate_TheTextsBesideATextDoNotHoldItBack(t *testing.T) {
	for route, size := range map[string]int{"one text to a request": 1, "a batch": 8} {
		t.Run(route, func(t *testing.T) {
			rule, err := redaction.NewRuleDetector([]redaction.Rule{{Pattern: `/> is away`, Category: redaction.CategoryOther}})
			require.NoError(t, err)
			policy := &redaction.Policy{Detector: rule, Locale: "en"}
			doc := letters(2, "A")
			doc[0].SetSourceText("Ada is away.")
			doc[0].SetAnno(redaction.SecretAnnotationKey, &redaction.SecretAnnotation{Policy: policy})
			runs, values, _ := redaction.Redact([]model.Run{model.TextR("Write to Ada.")},
				[]redaction.Match{{Start: 9, End: 12, Category: redaction.CategoryPerson, Original: "Ada"}}, policy.Options)
			require.Len(t, values, 1)
			require.Equal(t, "Ada", values[0].Original)
			doc[1].SetSourceRuns(runs)
			doc[1].SetAnno(redaction.SecretAnnotationKey, &redaction.SecretAnnotation{
				Policy: policy,
				Values: map[string]redaction.RedactedValue{values[0].Token: {
					Token: values[0].Token, Category: values[0].Category, Disp: values[0].Disp, Original: values[0].Original, Locale: "en",
				}},
			})

			p, bodies := standInModel(t, `Merci <x id="p1"/>.`)
			cfg := autoConfig()
			cfg.SkipMatched, cfg.BatchSize = true, size
			tl := tools.NewAITranslateTool(p, cfg)
			translateBlocks(t, tl, doc)
			assert.Empty(t, tl.LeftOut())
			assert.True(t, doc[1].HasTarget(model.LocaleFrench))
			asked := false
			for _, b := range bodies() {
				asked = asked || strings.Contains(b, "Write to")
				assert.NotContains(t, b, "Ada")
				assert.NotContains(t, b, "is away")
			}
			assert.True(t, asked)
		})
	}
}

// An entity step reads the sources alone, so a translation can have a name that
// no rule finds. A request shows the text and leaves the translation out.
func TestAITranslate_LeavesOutTheTranslationsBesideWhenEntitiesAreWithheld(t *testing.T) {
	doc := letters(3, "AC")
	doc[0].SetTargetText(model.LocaleFrench, "a Ada Lovelace")
	step, err := libtools.NewRedactTool(&libtools.RedactConfig{Detectors: []string{libtools.DetectEntities}})
	require.NoError(t, err)
	translateBlocks(t, step, doc)
	cfg := autoConfig()
	cfg.SkipMatched = true
	mock := groupMock(t, nil)
	translateBlocks(t, tools.NewAITranslateTool(mock, cfg), doc)
	assert.Equal(t, [][]string{{"A | B | C"}}, shown(t, mock))
}

// A store that kapi wrote before the blocks beside a block were part of a request
// answers under the new default, whichever context it was written with. The first
// run stamps the current key. It does so too when the words of a language beneath
// apply since.
func TestAITranslate_StoredTranslationsOfEveryContextAnswer(t *testing.T) {
	prior := func(cfg *tools.AITranslateConfig) { cfg.Memory = everyPrior{"See this.", "Voir ceci."} }
	word := func(cfg *tools.AITranslateConfig) {
		cfg.TermRules = []coreprofile.TermRule{{Term: "basket", Replacement: "panier", FromLanguage: true}}
	}
	for name, tc := range map[string]struct {
		cfg    func(*tools.AITranslateConfig)
		digest string // what followed the key, when neighbours were part of it
		later  func(*tools.AITranslateConfig)
		reused int
	}{
		"context: key":                         {reused: 6},
		"context: neighbours":                  {digest: ":0123456789abcdef", reused: 6},
		"context: neighbours, a prior version": {cfg: prior, digest: ":0123456789abcdef", reused: 6},
		"context: neighbours, a later word of the language beneath": {digest: ":0123456789abcdef", later: word, reused: 6},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := autoConfig()
			if tc.cfg != nil {
				tc.cfg(&cfg)
			}
			store := openBlocks(t)
			_, err := runStored(t, store, tools.NewAITranslateTool(groupMock(t, nil), cfg), letters(6, ""))
			require.NoError(t, err)
			current := storedConfigs(t, store)
			if tc.digest != "" {
				key, _ := tools.ExportConfigFingerprints(tools.NewAITranslateTool(nil, cfg))
				setConfigs(t, store, func(string) string {
					return tools.ExportNearbyFingerprint(tools.NewAITranslateTool(nil, cfg)) + tc.digest
				})
				require.NotContains(t, storedConfigs(t, store), key)
			}
			if tc.later != nil {
				was, _ := tools.ExportConfigFingerprints(tools.NewAITranslateTool(nil, cfg))
				tc.later(&cfg)
				now, _ := tools.ExportConfigFingerprints(tools.NewAITranslateTool(nil, cfg))
				require.NotEqual(t, was, now)
				for i := range current {
					current[i] = strings.Replace(current[i], was, now, 1)
				}
			}

			mock := groupMock(t, nil)
			again := tools.NewAITranslateTool(mock, cfg)
			doc := letters(6, "")
			doc[3].SetSourceText("D")
			_, err = runStored(t, store, again, doc)
			require.NoError(t, err)
			assert.Equal(t, tc.reused, again.ReusedTargets())
			assert.Empty(t, shown(t, mock))
			assert.Equal(t, current, storedConfigs(t, store), "each has the key of this version")
		})
	}
}

// `context: none` asks for something else than the other two, so it does not
// answer them.
func TestAITranslate_StoredTranslationsMadeWithoutAKeyDoNotAnswer(t *testing.T) {
	cfg := autoConfig()
	cfg.Context = tools.ContextNone
	store := openBlocks(t)
	_, err := runStored(t, store, tools.NewAITranslateTool(groupMock(t, nil), cfg), letters(3, ""))
	require.NoError(t, err)
	cfg.Context = ""
	again := tools.NewAITranslateTool(groupMock(t, nil), cfg)
	_, err = runStored(t, store, again, letters(3, ""))
	require.NoError(t, err)
	assert.Zero(t, again.ReusedTargets())
}

// setConfigs rewrites the configuration of every stored French target.
func setConfigs(t *testing.T, store blockstore.Store, to func(string) string) {
	t.Helper()
	sess, err := store.Begin(t.Context())
	require.NoError(t, err)
	var all []blockstore.Overlay
	for o, err := range sess.ListOverlays(blockstore.TargetOverlayKind("fr")) {
		require.NoError(t, err)
		var stored blockstore.TargetOverlay
		require.NoError(t, json.Unmarshal(o.Payload, &stored))
		stored.Config = to(stored.Config)
		payload, err := json.Marshal(stored)
		require.NoError(t, err)
		all = append(all, blockstore.Overlay{Kind: o.Kind, BlockHash: o.BlockHash, Payload: payload})
	}
	for _, o := range all {
		require.NoError(t, sess.PutOverlay(o))
	}
	require.NoError(t, sess.Commit())
}
