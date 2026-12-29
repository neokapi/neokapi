package tools_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/blockstore/sqlitestore"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/mt/tools"
	"github.com/neokapi/neokapi/core/profile"
	mtprovider "github.com/neokapi/neokapi/providers/mt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockProvider is a simple mock MTProvider for unit testing.
type mockProvider struct {
	name        string
	translateFn func(ctx context.Context, req mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error)
	calls       int
	lastRequest mtprovider.TranslateRequest
}

func (m *mockProvider) Name() mtprovider.ProviderID { return mtprovider.ProviderID(m.name) }
func (m *mockProvider) Close() error                { return nil }
func (m *mockProvider) Translate(ctx context.Context, req mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
	m.calls++
	m.lastRequest = req
	return m.translateFn(ctx, req)
}

func newMock(name string) *mockProvider {
	return &mockProvider{
		name: name,
		translateFn: func(_ context.Context, _ mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
			return &mtprovider.TranslateResponse{Translation: "translated"}, nil
		},
	}
}

func processPart(t *testing.T, tl interface {
	Process(ctx context.Context, in <-chan *model.Part, out chan<- *model.Part) error
}, part *model.Part) *model.Part {
	t.Helper()
	in := make(chan *model.Part, 1)
	out := make(chan *model.Part, 1)
	in <- part
	close(in)

	err := tl.Process(t.Context(), in, out)
	close(out)
	require.NoError(t, err)

	result := <-out
	require.NotNil(t, result)
	return result
}

func TestMTTranslateToolSetsTarget(t *testing.T) {
	mock := newMock("test-mt")
	mock.translateFn = func(_ context.Context, req mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
		return &mtprovider.TranslateResponse{Translation: "Bonjour le monde"}, nil
	}

	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	assert.Equal(t, "test-mt-translate", tl.Name())
	assert.Contains(t, tl.Description(), "test-mt")

	block := model.NewBlock("tu1", "Hello World")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	assert.Equal(t, "Bonjour le monde", resultBlock.TargetText(model.LocaleFrench))
	assert.Equal(t, "Hello World", resultBlock.SourceText())
	assert.Equal(t, 1, mock.calls)
	assert.Equal(t, "Hello World", mock.lastRequest.Source)
	assert.Equal(t, model.LocaleEnglish, mock.lastRequest.SourceLocale)
	assert.Equal(t, model.LocaleFrench, mock.lastRequest.TargetLocale)
}

// TestMTTranslateToolStampsGovernance: an MT target under a governing profile
// carries the profile identity, its pinned version and a non-empty context
// fingerprint, the same governance half the AI and recycle producers stamp. The
// target can then be attributed, and told stale when the context moves.
func TestMTTranslateToolStampsGovernance(t *testing.T) {
	mock := newMock("test-mt")

	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
		Profile:      &profile.VoiceProfile{ID: "end-user-help", Name: "End-user help", Version: 7},
		TermRules:    []profile.TermRule{{Term: "cart", Replacement: "panier"}},
	})

	block := model.NewBlock("tu1", "Hello World")
	result := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: block})

	tgt, ok := result.Resource.(*model.Block).Edition(model.Variant(model.LocaleFrench))
	require.True(t, ok)
	assert.Equal(t, model.OriginMT, tgt.Origin.Kind)
	assert.Equal(t, "test-mt", tgt.Origin.Engine)
	assert.Equal(t, "end-user-help", tgt.Origin.Profile)
	assert.Equal(t, "7", tgt.Origin.ProfileVersion)
	assert.NotEmpty(t, tgt.Origin.ContextFingerprint)
}

// TestMTTranslateToolUngovernedHasNoFingerprint: with no profile and no
// terminology the target reads as ungoverned: its profile fields and its
// fingerprint are empty, where a constant would look like a real fingerprint.
func TestMTTranslateToolUngovernedHasNoFingerprint(t *testing.T) {
	mock := newMock("test-mt")

	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	block := model.NewBlock("tu1", "Hello World")
	result := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: block})

	tgt, ok := result.Resource.(*model.Block).Edition(model.Variant(model.LocaleFrench))
	require.True(t, ok)
	assert.Equal(t, model.OriginMT, tgt.Origin.Kind)
	assert.Empty(t, tgt.Origin.Profile)
	assert.Empty(t, tgt.Origin.ProfileVersion)
	assert.Empty(t, tgt.Origin.ContextFingerprint)
}

func TestMTTranslateToolSkipsNonTranslatable(t *testing.T) {
	mock := newMock("test-mt")

	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	block := model.NewBlock("tu1", "Hello")
	block.Translatable = false
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	assert.False(t, resultBlock.HasTarget(model.LocaleFrench))
	assert.Equal(t, 0, mock.calls)
}

func TestMTTranslateToolSkipsEmptySource(t *testing.T) {
	mock := newMock("test-mt")

	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	block := model.NewBlock("tu1", "")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	assert.False(t, resultBlock.HasTarget(model.LocaleFrench))
	assert.Equal(t, 0, mock.calls)
}

func TestMTTranslateToolPassesThroughNonBlock(t *testing.T) {
	mock := newMock("test-mt")

	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	data := &model.Data{ID: "d1", Name: "skeleton"}
	part := &model.Part{Type: model.PartData, Resource: data}
	result := processPart(t, tl, part)

	assert.Equal(t, model.PartData, result.Type)
	assert.Equal(t, data, result.Resource)
	assert.Equal(t, 0, mock.calls)
}

func TestMTTranslateToolPropagatesProviderError(t *testing.T) {
	mock := newMock("test-mt")
	mock.translateFn = func(_ context.Context, _ mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
		return nil, errors.New("API rate limit exceeded")
	}

	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	block := model.NewBlock("tu1", "Hello")
	part := &model.Part{Type: model.PartBlock, Resource: block}

	in := make(chan *model.Part, 1)
	out := make(chan *model.Part, 1)
	in <- part
	close(in)

	err := tl.Process(t.Context(), in, out)
	close(out)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "test-mt-translate")
	assert.Contains(t, err.Error(), "API rate limit exceeded")
}

func TestMTTranslateToolMultipleBlocks(t *testing.T) {
	callCount := 0
	mock := newMock("test-mt")
	mock.translateFn = func(_ context.Context, req mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
		callCount++
		return &mtprovider.TranslateResponse{Translation: fmt.Sprintf("translated-%d", callCount)}, nil
	}

	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
	})

	in := make(chan *model.Part, 3)
	out := make(chan *model.Part, 3)

	in <- &model.Part{Type: model.PartBlock, Resource: model.NewBlock("tu1", "Hello")}
	in <- &model.Part{Type: model.PartBlock, Resource: model.NewBlock("tu2", "World")}
	in <- &model.Part{Type: model.PartBlock, Resource: model.NewBlock("tu3", "Test")}
	close(in)

	err := tl.Process(t.Context(), in, out)
	close(out)
	require.NoError(t, err)

	var results []*model.Part
	for p := range out {
		results = append(results, p)
	}
	require.Len(t, results, 3)
	assert.Equal(t, "translated-1", results[0].Resource.(*model.Block).TargetText(model.LocaleFrench))
	assert.Equal(t, "translated-2", results[1].Resource.(*model.Block).TargetText(model.LocaleFrench))
	assert.Equal(t, "translated-3", results[2].Resource.(*model.Block).TargetText(model.LocaleFrench))
	assert.Equal(t, 3, callCount)
}

// A block a recipe selector places at a point of its own is stamped under
// that point's governance; the rest of the file keeps the file's stamp.
func TestMTTranslateToolStampsAPlacedBlockAtItsPoint(t *testing.T) {
	mock := newMock("test-mt")
	mobile := profile.Governance{Profile: &profile.VoiceProfile{ID: "mobile", Name: "Mobile", Version: 2}, Constraints: constraint.Constraint{MaxChars: 10}}
	own := profile.Governance{Profile: &profile.VoiceProfile{ID: "desktop", Name: "Desktop", Version: 1}}
	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{
		SourceLocale: model.LocaleEnglish,
		TargetLocale: model.LocaleFrench,
		Profile:      own.Profile,
		Placements:   []profile.Placement{{Rules: []constraint.BlockRule{{Signals: map[string]string{"restype": "x-tab"}}}, Governance: mobile}},
	})

	tab := model.NewBlock("tu1", "Home")
	tab.Properties["restype"] = "x-tab"
	body := model.NewBlock("tu2", "Body text")
	origin := func(b *model.Block) model.Origin {
		result := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: b})
		tgt, ok := result.Resource.(*model.Block).Edition(model.Variant(model.LocaleFrench))
		require.True(t, ok)
		return tgt.Origin
	}
	tabOrigin, bodyOrigin := origin(tab), origin(body)
	assert.Equal(t, "mobile", tabOrigin.Profile)
	assert.Equal(t, profile.StampOf(mobile, string(model.LocaleFrench)).ContextFP, tabOrigin.ContextFingerprint)
	assert.Equal(t, "desktop", bodyOrigin.Profile)
	assert.Equal(t, profile.StampOf(own, string(model.LocaleFrench)).ContextFP, bodyOrigin.ContextFingerprint)
}

// A code span that holds a placeholder beside its protected text is not
// replaced whole from the source: the placeholder comes back from the
// provider's reply, and no code is dropped.
func TestMTTranslateToolKeepsAPlaceholderInACodeSpan(t *testing.T) {
	src := []model.Run{
		model.TextR("Run "),
		model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt:code", SubType: "md:code", Data: "`"}),
		{Text: &model.TextRun{Text: "kapi up -p ", NoTranslate: true}},
		model.PhR(model.PlaceholderRun{ID: "2", Type: "code:variable", Equiv: "dir"}),
		model.PcCloseR(model.PcCloseRun{ID: "1", Type: "fmt:code", SubType: "md:code", Data: "`"}),
		model.TextR(" now."),
	}
	mock := newMock("test-mt")
	mock.translateFn = func(_ context.Context, req mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
		// A provider that translates the sentence and leaves the markup.
		out := strings.Replace(req.Source, "Run ", "Kjør ", 1)
		return &mtprovider.TranslateResponse{Translation: strings.Replace(out, " now.", " nå.", 1)}, nil
	}
	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{SourceLocale: model.LocaleEnglish, TargetLocale: "nb"})

	block := model.NewRunsBlock("b", src)
	got := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: block}).Resource.(*model.Block).TargetRuns("nb")

	require.NotEmpty(t, got, "the provider was asked: %q", mock.lastRequest.Source)
	assert.True(t, model.DiffRunCodes(src, got).Balanced(), "every code, the placeholder included, is kept: %+v", got)
	assert.Equal(t, "Kjør kapi up -p  nå.", model.RunsText(got))
}

// A JSX message holds variables and elements whose vocabulary templates carry
// content and fields. The provider must see tags only, and the draft must keep
// every code.
func TestMTTranslateToolKeepsJSXVariablesAndElements(t *testing.T) {
	src := []model.Run{
		model.TextR("You have "),
		model.PhR(model.PlaceholderRun{ID: "1", Type: "jsx:var", SubType: "number", Equiv: "count", Data: "{count}"}),
		model.TextR(" new "),
		model.PcOpenR(model.PcOpenRun{ID: "2", Type: "jsx:element", SubType: "strong", Data: "<strong>"}),
		model.TextR("messages"),
		model.PcCloseR(model.PcCloseRun{ID: "2", Type: "jsx:element", SubType: "strong", Data: "</strong>"}),
	}
	mock := newMock("test-mt")
	mock.translateFn = func(_ context.Context, req mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
		out := strings.NewReplacer("You have ", "Du har ", " new ", " nye ", "messages", "meldinger").Replace(req.Source)
		return &mtprovider.TranslateResponse{Translation: out}, nil
	}
	tl := tools.NewMTTranslateTool(mock, tools.MTTranslateConfig{SourceLocale: model.LocaleEnglish, TargetLocale: "nb"})

	block := model.NewRunsBlock("b", src)
	got := processPart(t, tl, &model.Part{Type: model.PartBlock, Resource: block}).Resource.(*model.Block).TargetRuns("nb")

	assert.NotContains(t, mock.lastRequest.Source, "{", "a template field reached the provider")
	assert.NotContains(t, mock.lastRequest.Source, "count", "a variable name reached the provider")
	require.NotEmpty(t, got, "the provider was asked: %q", mock.lastRequest.Source)
	assert.True(t, model.DiffRunCodes(src, got).Balanced(), "every code is kept: %+v", got)
	assert.Equal(t, "Du har  nye meldinger", model.RunsText(got))
	require.NotNil(t, got[1].Ph, "the variable reads back as a placeholder: %+v", got)
	assert.Equal(t, "{count}", got[1].Ph.Data)
}

// A stored translation into fr-CA that was made without the word of fr is
// served when that word applies. A new word of fr-CA itself translates again.
func TestMTTranslateToolReusesATranslationWithoutAWordOfTheLanguage(t *testing.T) {
	cfg := func(rules ...profile.TermRule) tools.MTTranslateConfig {
		return tools.MTTranslateConfig{SourceLocale: model.LocaleEnglish, TargetLocale: "fr-CA", TermRules: rules}
	}
	own := profile.TermRule{Term: "invoice", Replacement: "facture"}
	basket := profile.TermRule{Term: "basket", Replacement: "panier"}
	ofFr := basket
	ofFr.FromLanguage = true

	store, err := sqlitestore.New(filepath.Join(t.TempDir(), "blocks.db"))
	require.NoError(t, err)
	defer store.Close()
	calls := 0
	mock := newMock("test-mt")
	mock.translateFn = func(context.Context, mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
		calls++
		return &mtprovider.TranslateResponse{Translation: "Ouvrez votre chariot"}, nil
	}
	run := func(cfg tools.MTTranslateConfig) (stamp string) {
		t.Helper()
		sess, err := store.Begin(t.Context())
		require.NoError(t, err)
		in, out := make(chan *model.Part, 1), make(chan *model.Part, 1)
		b := model.NewBlock("tu1", "Open your basket")
		in <- &model.Part{Type: model.PartBlock, Resource: b}
		close(in)
		require.NoError(t, tools.NewMTTranslateTool(mock, cfg).SessionProcess(t.Context(), sess, in, out))
		require.NoError(t, sess.Commit())
		target, _ := b.TargetEdition("fr-CA")
		return target.Origin.ContextFingerprint
	}

	before := run(cfg(own))
	require.Equal(t, 1, calls)
	run(cfg(own, ofFr))
	assert.Equal(t, before, run(cfg(own, ofFr)), "it keeps the stamp of the context it was made under")
	assert.Equal(t, 1, calls)
	run(cfg(own, basket))
	assert.Equal(t, 2, calls)
}

// A translation that was stored without what the voice sets for its language is
// served when that part applies, and a new one records the language of the voice.
func TestMTTranslateToolReusesATranslationWithoutTheVoicePartOfTheLanguage(t *testing.T) {
	voice := &profile.VoiceProfile{ID: "house", Name: "House", Version: 1, Tone: profile.ToneProfile{Guidelines: "Write plainly."},
		Locales: map[model.LocaleID]profile.LocaleOverride{"fr": {Formality: "casual"}}}
	store, err := sqlitestore.New(filepath.Join(t.TempDir(), "blocks.db"))
	require.NoError(t, err)
	defer store.Close()
	calls := 0
	mock := newMock("test-mt")
	mock.translateFn = func(context.Context, mtprovider.TranslateRequest) (*mtprovider.TranslateResponse, error) {
		calls++
		return &mtprovider.TranslateResponse{Translation: "Ouvrez votre panier"}, nil
	}
	run := func(text string, locale model.LocaleID) model.Origin {
		t.Helper()
		sess, err := store.Begin(t.Context())
		require.NoError(t, err)
		in, out := make(chan *model.Part, 1), make(chan *model.Part, 1)
		b := model.NewBlock("tu1", text)
		in <- &model.Part{Type: model.PartBlock, Resource: b}
		close(in)
		cfg := tools.MTTranslateConfig{SourceLocale: model.LocaleEnglish, TargetLocale: "fr", Profile: profile.ResolveProfile(voice, locale, "", "")}
		require.NoError(t, tools.NewMTTranslateTool(mock, cfg).SessionProcess(t.Context(), sess, in, out))
		require.NoError(t, sess.Commit())
		target, _ := b.TargetEdition("fr")
		return target.Origin
	}

	before := run("Open your basket", "")
	require.Equal(t, 1, calls)
	for range 2 {
		after := run("Open your basket", "fr")
		assert.Equal(t, 1, calls)
		assert.Equal(t, before.ContextFingerprint, after.ContextFingerprint)
		assert.Empty(t, after.VoiceLocale)
	}
	added := run("Close it", "fr")
	assert.Equal(t, 2, calls)
	assert.Equal(t, model.LocaleID("fr"), added.VoiceLocale)
	assert.NotEqual(t, before.ContextFingerprint, added.ContextFingerprint)
}
