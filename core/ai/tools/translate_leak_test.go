package tools_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The ListCapRow component as the JSX reader lifts it.
func listCapRowBlock() *model.Block {
	ph := func(id, equiv string) model.Run {
		return model.PhR(model.PlaceholderRun{ID: id, Type: "jsx:var", Equiv: equiv})
	}
	b := model.NewRunsBlock("list-cap-row", []model.Run{
		model.TextR("Showing first "), ph("1", "shown.toLocaleString"),
		model.TextR(" of "), ph("2", "total.toLocaleString"),
		model.TextR(" "), ph("3", "noun"),
		model.TextR(". "), ph("4", "hint"),
	})
	b.SourceLocale = model.LocaleEnglish
	return b
}

const (
	leakReply = "Viser de første <x id=\"1/\"/> av <x id=\"2/\"/> <x id=\"3/\"/>. <x id=\"4/\"/>\n\n" +
		"Wait, let me re-check the tags carefully.\n\n" +
		"Viser de første <x id=\"1/\"/> av <x id=\"2/\"/> <x id=\"3/\"/>. <x id=\"4/\"/>"
	goodReply = "Viser de første <x id=\"1/\"/> av <x id=\"2/\"/> <x id=\"3/\"/>. <x id=\"4/\"/>"
)

func nbConfig() tools.AITranslateConfig {
	cfg := singleBlockConfig()
	cfg.TargetLocale = "nb"
	return cfg
}

func runOne(t *testing.T, tl *tools.AITranslateTool, b *model.Block) *model.Block {
	t.Helper()
	in := make(chan *model.Part, 1)
	out := make(chan *model.Part, 1)
	in <- &model.Part{Type: model.PartBlock, Resource: b}
	close(in)
	require.NoError(t, tl.Process(t.Context(), in, out), "a rejected reply never fails the run")
	close(out)
	return (<-out).Resource.(*model.Block)
}

// A reply that holds the model reasoning aloud, and the translation twice, is
// asked for once more with the reason; the corrected reply is the one kept.
func TestAITranslate_LeakedReasoningIsRetriedWithTheReason(t *testing.T) {
	mock := aiprovider.NewMockProvider()
	mock.TranslateFunc = func(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		if len(req.BlockContext.Rejections) == 0 {
			return &aiprovider.TranslateResponse{Translation: leakReply, Model: "m"}, nil
		}
		return &aiprovider.TranslateResponse{Translation: goodReply, Model: "m"}, nil
	}
	tl := tools.NewAITranslateTool(mock, nbConfig())
	got := runOne(t, tl, listCapRowBlock())

	require.Len(t, mock.TranslateCalls, 2)
	retry := mock.TranslateCalls[1].BlockContext.Rejections
	require.Len(t, retry, 1, "the second request carries the rejected reply")
	assert.Contains(t, retry[0].Text, "Wait, let me re-check")
	assert.NotEmpty(t, retry[0].Reasons)

	runs := got.TargetRuns("nb")
	assert.Equal(t, "Viser de første  av  . ", model.RunsText(runs))
	assert.True(t, model.DiffRunCodes(got.SourceRuns(), runs).Balanced(), "each placeholder exactly once")
	assert.Empty(t, tl.FailedDrafts())
}

// A model that leaks its reasoning twice leaves the unit without a draft,
// recorded with the reason, and the run goes on.
func TestAITranslate_LeakedReasoningTwiceIsAFailedDraft(t *testing.T) {
	mock := aiprovider.NewMockProvider()
	mock.TranslateFunc = func(context.Context, aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		return &aiprovider.TranslateResponse{Translation: leakReply, Model: "m"}, nil
	}
	tl := tools.NewAITranslateTool(mock, nbConfig())
	got := runOne(t, tl, listCapRowBlock())

	assert.False(t, got.HasTarget("nb"), "leaked reasoning is never stored as a translation")
	failed := tl.FailedDrafts()
	require.Len(t, failed, 1)
	assert.Equal(t, "list-cap-row", failed[0].BlockID)
	assert.Contains(t, failed[0].Reason, "inline codes differ")
}

// Plain text: a second attempt on its own line, and a remark on the same
// line, are both refused.
func TestAITranslate_PlainSelfTalkIsAFailedDraft(t *testing.T) {
	for _, reply := range []string{
		"Lagre endringer\n\nWait, I should use the imperative.\n\nLagre endringene",
		"Lagre endringer (let me re-check the register)",
	} {
		mock := aiprovider.NewMockProvider()
		mock.TranslateFunc = func(context.Context, aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
			return &aiprovider.TranslateResponse{Translation: reply, Model: "m"}, nil
		}
		tl := tools.NewAITranslateTool(mock, nbConfig())
		b := model.NewBlock("save", "Save changes")
		b.SourceLocale = model.LocaleEnglish
		got := runOne(t, tl, b)
		assert.False(t, got.HasTarget("nb"), reply)
		assert.Len(t, tl.FailedDrafts(), 1, reply)
	}
}

// In a batch, a segment whose text fails validation is drafted on its own,
// where it is held to the same validation; its neighbours keep their batch
// translations.
func TestAITranslate_BatchSegmentWithLeakIsDraftedAlone(t *testing.T) {
	mock := aiprovider.NewMockProvider()
	mock.ChatStructuredFunc = func(_ context.Context, msgs []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		body, _ := json.Marshal(map[string]any{"translations": []map[string]string{
			{"id": "s1", "text": "Lagre"},
			{"id": "s2", "text": leakReply},
		}})
		return &aiprovider.ChatResponse{Content: string(body), Model: "m"}, nil
	}
	mock.TranslateFunc = func(context.Context, aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		return &aiprovider.TranslateResponse{Translation: goodReply, Model: "m"}, nil
	}
	cfg := nbConfig()
	cfg.BatchSize = 10
	tl := tools.NewAITranslateTool(mock, cfg)

	save := model.NewBlock("save", "Save")
	save.SourceLocale = model.LocaleEnglish
	in := make(chan *model.Part, 2)
	out := make(chan *model.Part, 2)
	in <- &model.Part{Type: model.PartBlock, Resource: save}
	in <- &model.Part{Type: model.PartBlock, Resource: listCapRowBlock()}
	close(in)
	require.NoError(t, tl.Process(t.Context(), in, out))
	close(out)

	first := (<-out).Resource.(*model.Block)
	second := (<-out).Resource.(*model.Block)
	assert.Equal(t, "Lagre", first.TargetText("nb"))
	assert.Len(t, mock.TranslateCalls, 1, "only the leaking segment is drafted again")
	assert.False(t, strings.Contains(model.RunsPlaceholderText(second.TargetRuns("nb")), "Wait"))
	assert.True(t, model.DiffRunCodes(second.SourceRuns(), second.TargetRuns("nb")).Balanced())
}

// End to end through the real OpenAI provider, with only the endpoint mocked:
// a free-text reply (what a model writes when it reasons aloud) is not the
// structured object the provider asked for, so it is retried, and a second
// one is a failed draft. Nothing reaches the target.
func TestAITranslate_OpenAIFreeTextReplyIsNeverStored(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		rf, _ := req["response_format"].(map[string]any)
		assert.Equal(t, "json_schema", rf["type"], "the single-block call asks for the translation schema")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "gpt-test",
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": leakReply}, "finish_reason": "stop"}},
		})
	}))
	defer srv.Close()

	prov := aiprovider.NewOpenAIProvider(aiprovider.Config{BaseURL: srv.URL, APIKey: "k", Model: "gpt-test"})
	cfg := nbConfig()
	cfg.Provider = "openai"
	tl := tools.NewAITranslateTool(prov, cfg)
	got := runOne(t, tl, listCapRowBlock())

	assert.Equal(t, int32(2), calls.Load())
	assert.False(t, got.HasTarget("nb"))
	failed := tl.FailedDrafts()
	require.Len(t, failed, 1)
	assert.Contains(t, failed[0].Reason, "JSON object")
}

// The same endpoint answering with the structured object, but with the
// reasoning inside the translation field: the schema holds, and the draft
// validation catches what the model put in the field.
func TestAITranslate_OpenAIReasoningInsideTheFieldIsNeverStored(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		content, _ := json.Marshal(map[string]string{"translation": leakReply})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "gpt-test",
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": string(content)}, "finish_reason": "stop"}},
		})
	}))
	defer srv.Close()

	prov := aiprovider.NewOpenAIProvider(aiprovider.Config{BaseURL: srv.URL, APIKey: "k", Model: "gpt-test"})
	tl := tools.NewAITranslateTool(prov, nbConfig())
	got := runOne(t, tl, listCapRowBlock())

	assert.False(t, got.HasTarget("nb"))
	require.Len(t, tl.FailedDrafts(), 1)
}
