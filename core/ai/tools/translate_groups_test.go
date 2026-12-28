package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/blockstore/sqlitestore"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/tool"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// autoConfig is the configuration a kapi flow gives the tool when the recipe
// sets nothing about batches.
func autoConfig() tools.AITranslateConfig {
	cfg := singleBlockConfig()
	cfg.BatchSize, cfg.BatchConcurrency = 0, 0
	return cfg
}

// groupMock translates each text to "[fr] " and the text. onGroup, when set,
// runs before the reply to the nth request for several texts.
func groupMock(t *testing.T, onGroup func(n int) error) *aiprovider.MockProvider {
	t.Helper()
	mock := aiprovider.NewMockProvider()
	mock.TranslateFunc = func(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		return &aiprovider.TranslateResponse{Translation: "[fr] " + req.Source, Confidence: 0.9, Model: "test-model"}, nil
	}
	var n atomic.Int32
	mock.ChatStructuredFunc = func(_ context.Context, messages []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		if onGroup != nil {
			if err := onGroup(int(n.Add(1))); err != nil {
				return nil, err
			}
		}
		return &aiprovider.ChatResponse{Content: groupReply(t, messages, func(s string) string { return "[fr] " + s }), Model: "test-model"}, nil
	}
	return mock
}

// groupReply is a reply to a request for several texts, with translate applied
// to each.
func groupReply(t *testing.T, messages []aiprovider.Message, translate func(string) string) string {
	t.Helper()
	type item struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	var payload struct {
		Segments []item `json:"segments"`
	}
	require.NoError(t, json.Unmarshal([]byte(messages[len(messages)-1].Text()), &payload))
	for i := range payload.Segments {
		payload.Segments[i].Text = translate(payload.Segments[i].Text)
	}
	b, err := json.Marshal(map[string]any{"translations": payload.Segments})
	require.NoError(t, err)
	return string(b)
}

func textBlocks(n int) []*model.Block {
	blocks := make([]*model.Block, n)
	for i := range blocks {
		blocks[i] = model.NewBlock(fmt.Sprintf("t%d", i), fmt.Sprintf("Text %d", i))
	}
	return blocks
}

func openBlocks(t *testing.T) blockstore.Store {
	t.Helper()
	store, err := sqlitestore.New(filepath.Join(t.TempDir(), "blocks.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// runStored runs the tool over the blocks with a session of the store. The
// session of a project store keeps each overlay as it is written, whatever
// becomes of the run, so the session is committed after a failure too.
func runStored(t *testing.T, store blockstore.Store, tl *tools.AITranslateTool, blocks []*model.Block) ([]*model.Part, error) {
	t.Helper()
	ctx := blockstore.WithSourceRel(t.Context(), "app.json")
	sess, err := store.Begin(ctx)
	require.NoError(t, err)
	in := make(chan *model.Part, len(blocks))
	out := make(chan *model.Part, len(blocks))
	for _, b := range blocks {
		in <- &model.Part{Type: model.PartBlock, Resource: b}
	}
	close(in)
	runErr := tl.SessionProcess(ctx, sess, in, out)
	close(out)
	var parts []*model.Part
	for p := range out {
		parts = append(parts, p)
	}
	require.NoError(t, sess.Commit())
	return parts, runErr
}

// With nothing set, the texts of a document share requests, in a run with a
// store and in a run without one, and come out in the order of the document.
func TestAITranslate_GroupsTheTextsOfADocument(t *testing.T) {
	check := func(t *testing.T, mock *aiprovider.MockProvider, parts []*model.Part) {
		t.Helper()
		assert.Len(t, mock.ChatStructuredCalls, 3, "150 texts at 64 a request")
		assert.Empty(t, mock.TranslateCalls)
		require.Len(t, parts, 150)
		for i, p := range parts {
			assert.Equal(t, fmt.Sprintf("[fr] Text %d", i), p.Resource.(*model.Block).TargetText(model.LocaleFrench))
		}
	}
	t.Run("without a store", func(t *testing.T) {
		mock := groupMock(t, nil)
		var in []*model.Part
		for _, b := range textBlocks(150) {
			in = append(in, &model.Part{Type: model.PartBlock, Resource: b})
		}
		out, err := tool.RunOnParts(t.Context(), tools.NewAITranslateTool(mock, autoConfig()), in)
		require.NoError(t, err)
		check(t, mock, out)
	})
	t.Run("with a store", func(t *testing.T) {
		mock := groupMock(t, nil)
		parts, err := runStored(t, openBlocks(t), tools.NewAITranslateTool(mock, autoConfig()), textBlocks(150))
		require.NoError(t, err)
		check(t, mock, parts)
	})
}

// A translation made with one text to a request still answers when the tool
// groups texts, and the other way round. Only a text that is new or changed is
// sent.
func TestAITranslate_AStoredTranslationAnswersHoweverItWasGrouped(t *testing.T) {
	single := autoConfig()
	single.Batching = tools.BatchingSingle
	for name, cfgs := range map[string][2]tools.AITranslateConfig{
		"made alone, then grouped": {single, autoConfig()},
		"made grouped, then alone": {autoConfig(), single},
	} {
		t.Run(name, func(t *testing.T) {
			store := openBlocks(t)
			_, err := runStored(t, store, tools.NewAITranslateTool(groupMock(t, nil), cfgs[0]), textBlocks(70))
			require.NoError(t, err)

			mock := groupMock(t, nil)
			again := tools.NewAITranslateTool(mock, cfgs[1])
			blocks := append(textBlocks(70), model.NewBlock("new", "A new text"))
			parts, err := runStored(t, store, again, blocks)
			require.NoError(t, err)
			require.Len(t, parts, 71)
			assert.Empty(t, mock.ChatStructuredCalls)
			require.Len(t, mock.TranslateCalls, 1)
			assert.Equal(t, "A new text", mock.TranslateCalls[0].Source)
			assert.Equal(t, 70, again.ReusedTargets())
			for i, p := range parts[:70] {
				assert.Equal(t, fmt.Sprintf("[fr] Text %d", i), p.Resource.(*model.Block).TargetText(model.LocaleFrench))
			}
		})
	}
}

// A run that stops has stored every request that was finished, and the next run
// sends only the rest.
func TestAITranslate_AStoppedRunKeepsTheFinishedGroups(t *testing.T) {
	store := openBlocks(t)
	outage := errors.New("outage")
	mock := groupMock(t, func(n int) error {
		if n == 3 {
			return outage
		}
		return nil
	})
	parts, err := runStored(t, store, tools.NewAITranslateTool(mock, autoConfig()), textBlocks(200))
	require.ErrorIs(t, err, outage)
	assert.Len(t, mock.ChatStructuredCalls, 3, "no request starts after the one that failed")
	assert.Len(t, parts, 128, "the finished texts are passed on")

	again := tools.NewAITranslateTool(groupMock(t, nil), autoConfig())
	_, err = runStored(t, store, again, textBlocks(200))
	require.NoError(t, err)
	assert.Equal(t, 128, again.ReusedTargets())
}

// With several requests at a time, one that fails takes none of the others with
// it: they finish and are stored.
func TestAITranslate_AFailedGroupLeavesTheOthers(t *testing.T) {
	store := openBlocks(t)
	outage := errors.New("outage")
	others := make(chan struct{}, 2)
	mock := groupMock(t, func(n int) error {
		if n != 1 {
			others <- struct{}{}
			return nil
		}
		<-others // fail while the other two requests are running or done
		<-others
		return outage
	})
	cfg := autoConfig()
	cfg.BatchConcurrency = 3
	_, err := runStored(t, store, tools.NewAITranslateTool(mock, cfg), textBlocks(3*tools.MaxBlocksPerCall))
	require.ErrorIs(t, err, outage)

	again := tools.NewAITranslateTool(groupMock(t, nil), cfg)
	_, err = runStored(t, store, again, textBlocks(3*tools.MaxBlocksPerCall))
	require.NoError(t, err)
	assert.Equal(t, 2*tools.MaxBlocksPerCall, again.ReusedTargets())
}

// A text the reply has no usable translation for is drafted on its own. When
// that request fails, the other texts of the reply are stored all the same.
func TestAITranslate_AFailedSingleDraftKeepsTheRestOfItsGroup(t *testing.T) {
	store := openBlocks(t)
	outage := errors.New("outage")
	mock := aiprovider.NewMockProvider()
	mock.ChatStructuredFunc = func(_ context.Context, messages []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		return &aiprovider.ChatResponse{Content: groupReply(t, messages, func(s string) string {
			if s == "Text 0" {
				return ""
			}
			return "[fr] " + s
		})}, nil
	}
	mock.TranslateFunc = func(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		assert.Equal(t, "Text 0", req.Source)
		return nil, outage
	}
	_, err := runStored(t, store, tools.NewAITranslateTool(mock, autoConfig()), textBlocks(10))
	require.ErrorIs(t, err, outage)

	again := tools.NewAITranslateTool(groupMock(t, nil), autoConfig())
	_, err = runStored(t, store, again, textBlocks(10))
	require.NoError(t, err)
	assert.Equal(t, 9, again.ReusedTargets())
}

// A finished request is passed on while the next one runs, so a surface that
// counts the parts moves during a long file, and the tool reads no further than
// the requests it can send next.
func TestAITranslate_PassesFinishedTextsOnDuringARun(t *testing.T) {
	const texts = 1000
	hold := make(chan struct{})
	second := make(chan struct{})
	mock := groupMock(t, func(n int) error {
		if n == 2 {
			close(second)
			<-hold
		}
		return nil
	})
	in, out := make(chan *model.Part), make(chan *model.Part, texts)
	var read atomic.Int32
	go func() {
		defer close(in)
		for _, b := range textBlocks(texts) {
			in <- &model.Part{Type: model.PartBlock, Resource: b}
			read.Add(1)
		}
	}()
	done := make(chan error, 1)
	go func() {
		done <- tools.NewAITranslateTool(mock, autoConfig()).Process(t.Context(), in, out)
		close(out)
	}()

	for range tools.MaxBlocksPerCall {
		p := <-out
		assert.True(t, p.Resource.(*model.Block).HasTarget(model.LocaleFrench))
	}
	<-second
	assert.LessOrEqual(t, read.Load(), int32(4*tools.MaxBlocksPerCall), "the document is not read whole")
	close(hold)
	require.NoError(t, <-done)
	rest := 0
	for range out {
		rest++
	}
	assert.Equal(t, texts-tools.MaxBlocksPerCall, rest)
}

// Few texts between many other parts: the tool sends what it has instead of
// keeping the document, and the order stays.
func TestAITranslate_BoundsThePartsItKeeps(t *testing.T) {
	var in []*model.Part
	for _, b := range textBlocks(3) {
		in = append(in, &model.Part{Type: model.PartBlock, Resource: b})
		for range 2000 {
			in = append(in, &model.Part{Type: model.PartData, Resource: &model.Data{}})
		}
	}
	mock := groupMock(t, nil)
	out, err := tool.RunOnParts(t.Context(), tools.NewAITranslateTool(mock, autoConfig()), in)
	require.NoError(t, err)
	assert.Equal(t, in, out)
	assert.Len(t, mock.TranslateCalls, 3)
}

// What sends one text to a request keeps doing so when the tool groups texts by
// default.
func TestAITranslate_StaysAtOneTextToARequest(t *testing.T) {
	plain := func() []*model.Block { return textBlocks(3) }
	cases := map[string]struct {
		cfg    func(*tools.AITranslateConfig)
		blocks func() []*model.Block
	}{
		"batching: single": {func(c *tools.AITranslateConfig) { c.Batching = tools.BatchingSingle }, plain},
		"a local model":    {func(c *tools.AITranslateConfig) { c.Provider = string(aiprovider.Ollama) }, plain},
		"protected terms":  {func(c *tools.AITranslateConfig) { c.DNT = []string{"Text"} }, plain},
		"keep_span": {func(c *tools.AITranslateConfig) {
			c.Profile = &coreprofile.VoiceProfile{ID: "v", Constraints: []coreprofile.Constraint{{
				ID: "foreign", Version: 1, Kind: coreprofile.ConstraintKeepSpan, Statement: "Foreign words stay as written.",
				Span: &coreprofile.SpanSelector{Language: coreprofile.SpanLanguageOther},
			}}}
		}, plain},
		"redaction": {func(*tools.AITranslateConfig) {}, func() []*model.Block {
			blocks := textBlocks(3)
			for _, b := range blocks {
				b.SetAnno(redaction.SecretAnnotationKey, &redaction.SecretAnnotation{Policy: &redaction.Policy{}})
			}
			return blocks
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			mock := groupMock(t, nil)
			cfg := autoConfig()
			c.cfg(&cfg)
			_, err := runStored(t, openBlocks(t), tools.NewAITranslateTool(mock, cfg), c.blocks())
			require.NoError(t, err)
			assert.Empty(t, mock.ChatStructuredCalls)
			assert.Len(t, mock.TranslateCalls, 3)
		})
	}
}

// A unit a reviewer rejected too often is a person's to write. A request for
// several texts leaves it out, as the request for one text does.
func TestAITranslate_AGroupLeavesOutAUnitAPersonWrites(t *testing.T) {
	blocks := textBlocks(3)
	blocks[1].Name = "k1"
	cfg := autoConfig()
	cfg.ReviewFeedback.Units = tool.ReviewFeedback{tool.FeedbackUnitKey("app.json", blocks[1].UnitKey()): {Held: true}}
	mock := groupMock(t, nil)
	_, err := runStored(t, openBlocks(t), tools.NewAITranslateTool(mock, cfg), blocks)
	require.NoError(t, err)
	require.Len(t, mock.ChatStructuredCalls, 1)
	assert.False(t, blocks[1].HasTarget(model.LocaleFrench))
	assert.True(t, blocks[2].HasTarget(model.LocaleFrench))
}

// A cancelled run ends with the cancellation, and keeps what was finished.
func TestAITranslate_ACancelledGroupEndsTheRun(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	mock := groupMock(t, nil)
	first := mock.ChatStructuredFunc
	mock.ChatStructuredFunc = func(rc context.Context, m []aiprovider.Message, s aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		if len(mock.ChatStructuredCalls) < 2 {
			return first(rc, m, s)
		}
		cancel()
		<-rc.Done()
		return nil, rc.Err()
	}
	in, out := make(chan *model.Part, 200), make(chan *model.Part, 200)
	for _, b := range textBlocks(200) {
		in <- &model.Part{Type: model.PartBlock, Resource: b}
	}
	err := tools.NewAITranslateTool(mock, autoConfig()).Process(ctx, in, out)
	require.ErrorIs(t, err, context.Canceled)
	assert.Len(t, mock.ChatStructuredCalls, 2)
}

// The texts of a file are its own when one tool translates several files at a
// time: a neighbour comes from the same file.
func TestAITranslate_NeighboursOfFilesInParallel(t *testing.T) {
	cfg := autoConfig()
	cfg.Context, cfg.ContextWindow, cfg.Batching = tools.ContextNeighbours, 1, tools.BatchingSingle
	mock := groupMock(t, nil)
	tl := tools.NewAITranslateTool(mock, cfg)
	done := make(chan error, 8)
	for f := range 8 {
		go func() {
			var in []*model.Part
			for i := range 20 {
				in = append(in, &model.Part{Type: model.PartBlock, Resource: model.NewBlock(fmt.Sprintf("t%d", i), fmt.Sprintf("file%d text %d", f, i))})
			}
			_, err := tool.RunOnParts(context.WithoutCancel(t.Context()), tl, in)
			done <- err
		}()
	}
	for range 8 {
		require.NoError(t, <-done)
	}
	for _, call := range mock.TranslateCalls {
		file, _, _ := strings.Cut(call.Source, " ")
		for _, n := range append(call.BlockContext.Before, call.BlockContext.After...) {
			assert.True(t, strings.HasPrefix(n, file+" "), "%q next to %q", n, call.Source)
		}
	}
}

// With neighbour context a stored translation answers while the texts around it
// are the ones it was made with.
func TestAITranslate_AStoredTranslationAnswersWithItsNeighbours(t *testing.T) {
	cfg := autoConfig()
	cfg.Context, cfg.ContextWindow, cfg.BatchSize = tools.ContextNeighbours, 1, 4
	store := openBlocks(t)
	_, err := runStored(t, store, tools.NewAITranslateTool(groupMock(t, nil), cfg), textBlocks(12))
	require.NoError(t, err)

	mock := groupMock(t, nil)
	_, err = runStored(t, store, tools.NewAITranslateTool(mock, cfg), textBlocks(12))
	require.NoError(t, err)
	assert.Empty(t, mock.ChatStructuredCalls)

	changed := textBlocks(12)
	changed[5] = model.NewBlock("t5", "A new wording")
	again := tools.NewAITranslateTool(groupMock(t, nil), cfg)
	_, err = runStored(t, store, again, changed)
	require.NoError(t, err)
	assert.Equal(t, 9, again.ReusedTargets(), "the changed text and the two next to it are sent")
}
