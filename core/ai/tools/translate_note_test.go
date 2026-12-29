package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

const openNote = "Verb: opens the selected file"

// notedBlock is a text with a note under the property a JSX or XML reader uses.
func notedBlock(id, text, note string) *model.Block {
	b := model.NewBlock(id, text)
	b.Name = "menu." + id
	b.Properties[model.PropLocNote] = note
	return b
}

// requestsOf drafts the blocks and returns the instructions and the text of
// each request.
func requestsOf(t *testing.T, cfg AITranslateConfig, blocks ...*model.Block) (requests []string) {
	t.Helper()
	provider := aiprovider.NewMockProvider()
	provider.TranslateFunc = func(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		var all strings.Builder
		for _, turn := range req.PromptTurns() {
			all.WriteString(turn.Text + "\n")
		}
		requests = append(requests, all.String())
		return &aiprovider.TranslateResponse{Translation: "nb " + req.Source}, nil
	}
	provider.ChatStructuredFunc = func(_ context.Context, messages []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		var asked struct {
			Segments []prompt.BatchSegment `json:"segments"`
		}
		require.NoError(t, json.Unmarshal([]byte(messages[len(messages)-1].Text()), &asked))
		var all strings.Builder
		for _, m := range messages {
			all.WriteString(m.Text() + "\n")
		}
		requests = append(requests, all.String())
		reply := batchResult{}
		for _, s := range asked.Segments {
			reply.Translations = append(reply.Translations, batchTranslation{ID: s.ID, Text: "nb " + s.Text})
		}
		raw, err := json.Marshal(reply)
		return &aiprovider.ChatResponse{Content: string(raw)}, err
	}
	cfg.SourceLocale, cfg.TargetLocale = "en", "nb"
	translateAll(t, NewAITranslateTool(provider, cfg), blocks)
	return requests
}

// A short text such as "Open" is a verb or an adjective, and the note of its
// developer says which. It goes with the text, alone or among others.
func TestDeveloperNoteGoesWithTheText(t *testing.T) {
	android := model.NewBlock("b2", "Close")
	android.AddNote(&model.NoteAnnotation{Text: "Adjective: near", From: model.NoteFromDeveloper})

	alone := requestsOf(t, AITranslateConfig{}, notedBlock("b1", "Open", openNote))
	require.Len(t, alone, 1)
	assert.Contains(t, alone[0], openNote)

	together := requestsOf(t, AITranslateConfig{}, notedBlock("b1", "Open", openNote), android, model.NewBlock("b3", "Save"))
	require.Len(t, together, 1)
	assert.Contains(t, together[0], `"note": "`+openNote+`"`)
	assert.Contains(t, together[0], `"note": "Adjective: near"`)
	assert.Equal(t, 2, strings.Count(together[0], `"note":`), "a text without a note has no field for it")
}

func TestDeveloperNoteIsLeftOut(t *testing.T) {
	comment := model.NewBlock("b1", "Open")
	comment.AddNote(&model.NoteAnnotation{Text: openNote, From: "Maria"})
	withPolicy := func(b *model.Block, policy redaction.Policy) *model.Block {
		b.SetAnno(redaction.SecretAnnotationKey, &redaction.SecretAnnotation{Policy: &policy})
		return b
	}
	for name, c := range map[string]struct {
		cfg   AITranslateConfig
		block *model.Block
	}{
		"a comment that somebody left on the block": {block: comment},
		"no context": {AITranslateConfig{Context: ContextNone}, notedBlock("b1", "Open", openNote)},
		"names are withheld, and nothing looked for them in the note": {
			block: withPolicy(notedBlock("b1", "Open", openNote), redaction.Policy{Entities: true})},
		"rules withhold values, and the prompt would cut the note": {
			block: withPolicy(notedBlock("b1", "Open", openNote+strings.Repeat(" and more", 60)), redaction.Policy{})},
	} {
		t.Run(name, func(t *testing.T) {
			requests := requestsOf(t, c.cfg, c.block)
			require.Len(t, requests, 1)
			assert.NotContains(t, requests[0], openNote)
		})
	}
}

// A comment in the code that is only reworded drafts nothing again.
func TestDeveloperNoteIsNoPartOfTheCacheKey(t *testing.T) {
	translate := NewAITranslateTool(nil, AITranslateConfig{Provider: "anthropic"})
	key := translate.cacheFingerprint(t.Context(), model.NewBlock("b1", "Open"))
	assert.Equal(t, key, translate.cacheFingerprint(t.Context(), notedBlock("b1", "Open", openNote)))
}
