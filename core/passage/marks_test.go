package passage_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tools"
)

func TestTermMarks(t *testing.T) {
	nb := model.Variant("nb")
	rules := []profile.TermRule{
		{Term: "alert", Replacement: "varsel", ConceptID: "c-alert"},
		{Term: "case", Replacement: "sak", Advisory: true},
		{Term: "Acme", DoNotTranslate: true},
	}
	cfg := &tools.TermCheckConfig{SourceLocale: "en", TargetLocale: "nb", TermRules: rules}
	plural := func(one, other string) []model.Run {
		return []model.Run{model.PluralR(model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
			model.PluralOne: {model.TextR(one)}, model.PluralOther: {model.TextR(other)},
		}})}
	}
	for _, tt := range []struct {
		name        string
		source, own []model.Run
		want        []passage.Mark
	}{
		{
			"rendered, reported and kept as it is",
			[]model.Run{model.TextR("An alert opens a case in Acme.")}, []model.Run{model.TextR("Et varsel åpner en ting i Acme.")},
			[]passage.Mark{
				{ID: "c-alert", State: "used", Title: "alert: varsel"},
				{ID: "case", State: "missed", Title: "case: sak", Suggestion: "sak"},
				{ID: "Acme", State: "used", Title: "Acme"},
				{ID: "c-alert", State: "used", Title: "alert: varsel", Ref: passage.At("", "", nb)},
				{ID: "Acme", State: "used", Title: "Acme", Ref: passage.At("", "", nb)},
			},
		},
		{
			"missed, which fails",
			[]model.Run{model.TextR("An alert.")}, []model.Run{model.TextR("En alarm.")},
			[]passage.Mark{{ID: "c-alert", State: "missed", Title: "alert: varsel", Suggestion: "varsel", Fails: true}},
		},
		{
			"wanted, where nobody has written the edition",
			[]model.Run{model.TextR("An alert.")}, nil,
			[]passage.Mark{{ID: "c-alert", State: "wanted", Title: "alert: varsel", Suggestion: "varsel"}},
		},
		{
			"missed in one form of a plural",
			plural("an alert", "every alert"), plural("et varsel", "alle alarmer"),
			[]passage.Mark{
				{ID: "c-alert", State: "missed", Title: "alert: varsel (other)", Suggestion: "varsel", Fails: true},
				{ID: "c-alert", State: "missed", Title: "alert: varsel (other)", Suggestion: "varsel", Fails: true},
				{ID: "c-alert", State: "used", Title: "alert: varsel", Ref: passage.At("", "", nb)},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := passage.TermMarks("u-1", nb, len(tt.own) > 0, tools.TermCheckOverlays(cfg, tt.source, tt.own))
			require.Len(t, got, len(tt.want), "%+v", got)
			for i, m := range got {
				require.NotNil(t, m.Span)
				in := tt.source
				if !m.Ref.Edition.IsZero() {
					in = tt.own
				}
				assert.NotEmpty(t, m.Span.TextIn(in), "a term mark sits on words")
				want := tt.want[i]
				want.Kind, want.Ref.Block, want.Span = passage.MarkTerm, "u-1", m.Span
				assert.Equal(t, want, m)
			}
		})
	}
}

// A rendering inside a word to avoid is no use of the term. The mark on the term
// is "missed" and does not fail: the word to avoid is the finding.
func TestTermMarks_ARenderingInsideAWordToAvoid(t *testing.T) {
	fr := model.Variant("fr")
	cfg := &tools.TermCheckConfig{SourceLocale: "en", TargetLocale: "fr", TermRules: []profile.TermRule{{Term: "cart", Replacement: "panier"}}}
	target := []model.Run{model.TextR("Votre panier d'achat est vide")}
	avoided := []check.Finding{{Position: model.RangeAnchor(target, 6, 20)}}
	require.Equal(t, "panier d'achat", avoided[0].Position.TextIn(target))

	got := passage.TermMarks("u-1", fr, true, tools.TermCheckOverlaysBeside(cfg, []model.Run{model.TextR("Your cart is empty")}, target, avoided))

	require.Len(t, got, 1, "the translation has no mark of a used term")
	assert.True(t, got[0].Ref.Edition.IsZero(), "the mark is on the word of the original")
	assert.Equal(t, string(passage.TermMissed), got[0].State)
	assert.Equal(t, "panier", got[0].Suggestion)
	assert.False(t, got[0].Fails)
}
