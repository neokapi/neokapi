package tools_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/ai/tools/toolstest"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/blockstore/sqlitestore"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tool"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// regionDrafts is a store of drafts into fr-CA, and the count of the requests
// that the runs over it made.
type regionDrafts struct {
	t     *testing.T
	store blockstore.Store
	calls int
}

func newRegionDrafts(t *testing.T) *regionDrafts {
	t.Helper()
	store, err := sqlitestore.New(filepath.Join(t.TempDir(), "blocks.db"))
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	return &regionDrafts{t: t, store: store}
}

func (d *regionDrafts) provider() aiprovider.LLMProvider {
	mock := aiprovider.NewMockProvider()
	mock.TranslateFunc = func(context.Context, aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		d.calls++
		return &aiprovider.TranslateResponse{Translation: "Ouvrez votre chariot", Model: "m"}, nil
	}
	return mock
}

func regionConfig(rules ...coreprofile.TermRule) tools.AITranslateConfig {
	return tools.AITranslateConfig{
		SourceLocale: "en", TargetLocale: "fr-CA",
		Provider: "anthropic", Model: "claude-x",
		BatchSize: 1, BatchConcurrency: 1, TermRules: rules,
	}
}

func regionBlock() *model.Block {
	b := blockNamed("b1", "Open your basket")
	b.ID = "b1"
	return b
}

// run drafts the block and returns the provenance of its translation.
func (d *regionDrafts) run(cfg tools.AITranslateConfig) model.Origin {
	d.t.Helper()
	sess, err := d.store.Begin(d.t.Context())
	require.NoError(d.t, err)
	b := regionBlock()
	in, out := make(chan *model.Part, 1), make(chan *model.Part, 1)
	in <- &model.Part{Type: model.PartBlock, Resource: b}
	close(in)
	require.NoError(d.t, tools.NewAITranslateTool(d.provider(), cfg).SessionProcess(d.t.Context(), sess, in, out))
	require.NoError(d.t, sess.Commit())
	target, ok := b.TargetEdition("fr-CA")
	require.True(d.t, ok)
	return target.Origin
}

func (d *regionDrafts) stored() blockstore.TargetOverlay {
	d.t.Helper()
	sess, err := d.store.Begin(d.t.Context())
	require.NoError(d.t, err)
	defer func() { _ = sess.Rollback() }()
	b := regionBlock()
	o, err := sess.GetOverlay(blockstore.TargetOverlayKind("fr-CA"), blockstore.OverlayKey(d.t.Context(), b.ID, b.SourceText()))
	require.NoError(d.t, err)
	var stored blockstore.TargetOverlay
	require.NoError(d.t, json.Unmarshal(o.Payload, &stored))
	return stored
}

// forgetVoiceLocale takes the language of the voice out of the stored draft,
// which an earlier version of kapi did not record.
func (d *regionDrafts) forgetVoiceLocale() {
	d.t.Helper()
	stored := d.stored()
	stored.Origin.VoiceLocale = ""
	payload, err := json.Marshal(stored)
	require.NoError(d.t, err)
	sess, err := d.store.Begin(d.t.Context())
	require.NoError(d.t, err)
	b := regionBlock()
	kind, key := blockstore.TargetOverlayKind("fr-CA"), blockstore.OverlayKey(d.t.Context(), b.ID, b.SourceText())
	require.NoError(d.t, sess.PutOverlay(blockstore.Overlay{Kind: kind, BlockHash: key, Payload: payload}))
	require.NoError(d.t, sess.Commit())
}

var (
	invoiceRule = coreprofile.TermRule{Term: "invoice", Replacement: "facture"}
	basketOfFr  = coreprofile.TermRule{Term: "basket", Replacement: "panier", FromLanguage: true}
)

// A draft into fr-CA that was made without the word of fr stays when that word
// applies: the run makes no request, and the draft keeps the stamp of the context
// it was made under. A later change to a word, of fr-CA or of fr, drafts again.
func TestAITranslate_AWordOfTheLanguageKeepsTheDraftsOfARegion(t *testing.T) {
	for _, tc := range []struct {
		name string
		own  []coreprofile.TermRule
	}{
		{"with a word of the region", []coreprofile.TermRule{invoiceRule}},
		{"with no other rule", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newRegionDrafts(t)
			before := d.run(regionConfig(tc.own...))
			require.Equal(t, 1, d.calls)

			withFr := regionConfig(append([]coreprofile.TermRule{basketOfFr}, tc.own...)...)
			want := coreprofile.StampOf(coreprofile.Governance{TermRules: withFr.TermRules}, "fr-CA")
			require.Equal(t, want.OwnFP, before.ContextFingerprint)
			require.NotEqual(t, want.ContextFP, before.ContextFingerprint)

			redraft := withFr
			redraft.OlderPrompt = tool.OlderPromptRedraft
			for name, cfg := range map[string]tools.AITranslateConfig{"keep": withFr, "redraft older prompts": redraft} {
				tl := tools.NewAITranslateTool(d.provider(), cfg)
				assert.True(t, tl.ReusesStoredTarget(t.Context(), regionBlock(), d.stored()), "%s: the plan counts no draft", name)
				_, older := tl.OlderPromptContract(t.Context(), regionBlock(), d.stored())
				assert.False(t, older, "%s: the prompt contract is the current one", name)
			}

			after := d.run(withFr)
			assert.Equal(t, 1, d.calls, "the draft is served from the store")
			assert.Equal(t, want.OwnFP, after.ContextFingerprint)
			assert.Equal(t, want.OwnFP, d.stored().ContextFingerprint())
			key, _ := tools.ExportConfigFingerprints(tools.NewAITranslateTool(d.provider(), withFr))
			assert.Contains(t, d.stored().Config, key, "its key is the current one")
			d.run(withFr)
			assert.Equal(t, 1, d.calls)

			withFr.TermRules = append(withFr.TermRules, coreprofile.TermRule{Term: "order", Replacement: "commande", FromLanguage: true})
			d.run(withFr)
			assert.Equal(t, 2, d.calls, "a later word of fr drafts again")
			withFr.TermRules = append(withFr.TermRules, coreprofile.TermRule{Term: "cart", Replacement: "chariot"})
			d.run(withFr)
			assert.Equal(t, 3, d.calls, "and so does one of fr-CA")
		})
	}
}

// The tool is built from a config map, which passes through JSON. The rules
// keep their mark there, or every draft of the region would be made again.
func TestNewAITranslateFromConfig_KeepsTheMarkOfARule(t *testing.T) {
	d := newRegionDrafts(t)
	d.run(regionConfig(invoiceRule))
	built, err := tools.NewAITranslateFromConfig(map[string]any{
		"source_locale": "en", "provider": "anthropic", "model": "claude-x", "api_key": "k",
		"term_rules": []coreprofile.TermRule{invoiceRule, basketOfFr},
	}, "fr-CA")
	require.NoError(t, err)
	reuser, ok := built.(tool.StoredTargetReuser)
	require.True(t, ok)
	assert.True(t, reuser.ReusesStoredTarget(t.Context(), regionBlock(), d.stored()))
}

// A draft that is older in both ways, by its prompt contract and by the words
// it was made with, is reported as made with an older prompt. It is kept, or
// drafted again when the run is told to.
func TestAITranslate_AnOlderPromptAndAWordOfTheLanguage(t *testing.T) {
	d := newRegionDrafts(t)
	d.run(regionConfig(invoiceRule))
	toolstest.RaisePromptContract(t, 2)

	cfg := regionConfig(invoiceRule, basketOfFr)
	tl := tools.NewAITranslateTool(d.provider(), cfg)
	contract, older := tl.OlderPromptContract(t.Context(), regionBlock(), d.stored())
	assert.True(t, older)
	assert.Equal(t, 1, contract)

	redraft := cfg
	redraft.OlderPrompt = tool.OlderPromptRedraft
	assert.False(t, tools.NewAITranslateTool(d.provider(), redraft).ReusesStoredTarget(t.Context(), regionBlock(), d.stored()))

	d.run(cfg)
	assert.Equal(t, 1, d.calls)
	_, older = tl.OlderPromptContract(t.Context(), regionBlock(), d.stored())
	assert.False(t, older, "it is stamped with the current contract")
}

// A draft made with reviewers' feedback has the feedback in its stamp.
func TestAITranslate_AWordOfTheLanguageKeepsADraftMadeWithFeedback(t *testing.T) {
	d := newRegionDrafts(t)
	feedback := tool.ReviewFeedback{
		tool.FeedbackUnitKey("", regionBlock().UnitKey()): {Rejections: []tool.ReviewRejection{{Note: "too formal", TargetHash: "x"}}},
	}
	cfg := regionConfig(invoiceRule)
	cfg.ReviewFeedback = tool.ReviewFeedbackGrant{Units: feedback}
	d.run(cfg)
	require.Equal(t, 1, d.calls)

	cfg.TermRules = append(cfg.TermRules, basketOfFr)
	origin := d.run(cfg)
	assert.Equal(t, 1, d.calls)
	assert.Equal(t, origin.ContextFingerprint, d.stored().ContextFingerprint())
	d.run(cfg)
	assert.Equal(t, 1, d.calls)
}

// approvedUnder is a content memory with one earlier version, approved under
// one governing context.
type approvedUnder struct{ fingerprint string }

func (a approvedUnder) PriorVersion(_ context.Context, req corememory.VersionRequest) (corememory.Version, bool) {
	return corememory.Version{Source: "Open the basket", Target: "Ouvrez le chariot"}, req.GovernedBy == a.fingerprint
}

func (approvedUnder) Lookup(context.Context, corememory.Request) (corememory.Match, bool) {
	return corememory.Match{}, false
}

// The earlier version of an edited text is part of the key of its draft. It
// stands when a word of the language applies, and the draft with it.
func TestAITranslate_AWordOfTheLanguageKeepsTheEarlierVersion(t *testing.T) {
	d := newRegionDrafts(t)
	cfg := regionConfig(invoiceRule)
	stamp := coreprofile.StampOf(coreprofile.Governance{TermRules: cfg.TermRules}, "fr-CA")
	cfg.Memory = approvedUnder{stamp.ContextFP}
	d.run(cfg)
	require.Contains(t, d.stored().Config, ":", "the earlier version is part of the key")

	cfg.TermRules = append(cfg.TermRules, basketOfFr)
	d.run(cfg)
	assert.Equal(t, 1, d.calls)
}
