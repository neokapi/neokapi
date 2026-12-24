package leverage_test

import (
	"testing"
	"time"

	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/memory/leverage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	acmePoint  = "acme\x1fsupport\x1facme-help"
	inForce    = "fp-in-force"
	superseded = "fp-superseded"
)

func corpusWith(t *testing.T, entries ...memory.Entry) *memory.InMemoryStore {
	t.Helper()
	tm := memory.NewInMemoryStore()
	for _, e := range entries {
		require.NoError(t, tm.Add(t.Context(), e))
	}
	return tm
}

func approved(id, unit, source, target, fingerprint string, at time.Time) memory.Entry {
	return memory.Entry{
		ID:          id,
		Unit:        unit,
		Point:       acmePoint,
		HintSrcLang: "en",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: source}}},
			"nb": {{Text: &model.TextRun{Text: target}}},
		},
		Origins:   []memory.Origin{{Source: "record", AddedAt: at, ContextFingerprint: fingerprint}},
		CreatedAt: at,
		UpdatedAt: at,
	}
}

func TestPriorVersionFor(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)

	t.Run("a governed prior answer is offered with its source", func(t *testing.T) {
		tm := corpusWith(t, approved("v1", "u-1", "Get started", "Kom i gang", inForce, at))

		src, tgt, ok := leverage.PriorVersionFor(t.Context(), tm, "", "u-1", acmePoint, "en", "nb", inForce)
		require.True(t, ok)
		assert.Equal(t, "Get started", src, "the diff needs both halves")
		assert.Equal(t, "Kom i gang", tgt)
	})

	t.Run("an answer approved under moved governance is withheld", func(t *testing.T) {
		// The whole reason the gate is inside this function. This answer is
		// retrievable; offering it would anchor the model to wording the rules
		// in force may now reject, and the result would be stamped with today's
		// fingerprint and look fresh.
		tm := corpusWith(t, approved("v1", "u-1", "Get started", "Kom i gang", superseded, at))

		_, _, ok := leverage.PriorVersionFor(t.Context(), tm, "", "u-1", acmePoint, "en", "nb", inForce)
		assert.False(t, ok)
	})

	t.Run("an ungoverned run gets no reference", func(t *testing.T) {
		// Nothing to compare against is not the same as agreement. A run with no
		// fingerprint of its own cannot assert that anything satisfies it.
		tm := corpusWith(t, approved("v1", "u-1", "Get started", "Kom i gang", inForce, at))

		_, _, ok := leverage.PriorVersionFor(t.Context(), tm, "", "u-1", acmePoint, "en", "nb", "")
		assert.False(t, ok)
	})

	t.Run("an answer with no recorded governance is withheld", func(t *testing.T) {
		tm := corpusWith(t, approved("v1", "u-1", "Get started", "Kom i gang", "", at))

		_, _, ok := leverage.PriorVersionFor(t.Context(), tm, "", "u-1", acmePoint, "en", "nb", inForce)
		assert.False(t, ok)
	})

	t.Run("a block with no chain gets nothing", func(t *testing.T) {
		tm := corpusWith(t, approved("v1", "u-1", "Get started", "Kom i gang", inForce, at))

		_, _, ok := leverage.PriorVersionFor(t.Context(), tm, "", "u-other", acmePoint, "en", "nb", inForce)
		assert.False(t, ok)
	})

	t.Run("a block approved before the chain existed gets nothing", func(t *testing.T) {
		// Nothing backfills the unit, so a pre-chain corpus carries answers
		// bound to no block. They are nobody's history.
		tm := corpusWith(t, approved("v1", "", "Get started", "Kom i gang", inForce, at))

		_, _, ok := leverage.PriorVersionFor(t.Context(), tm, "", "", acmePoint, "en", "nb", inForce)
		assert.False(t, ok)
	})

	t.Run("the newest governed answer wins", func(t *testing.T) {
		tm := corpusWith(t,
			approved("v1", "u-1", "Get started", "Kom i gang", inForce, at),
			approved("v2", "u-1", "Get started now", "Kom i gang nå", inForce, at.Add(time.Hour)),
		)

		src, tgt, ok := leverage.PriorVersionFor(t.Context(), tm, "", "u-1", acmePoint, "en", "nb", inForce)
		require.True(t, ok)
		assert.Equal(t, "Get started now", src)
		assert.Equal(t, "Kom i gang nå", tgt)
	})

	t.Run("an answer approved elsewhere is not this point's history", func(t *testing.T) {
		tm := corpusWith(t, approved("v1", "u-1", "Get started", "Kom i gang", inForce, at))

		_, _, ok := leverage.PriorVersionFor(t.Context(), tm, "", "u-1",
			"other\x1femail\x1fother-mail", "en", "nb", inForce)
		assert.False(t, ok)
	})
}

// A draft is told what its own project's text said before, and not what a
// text under the same key said in another project of the workspace.
func TestProvider_EarlierVersionIsOfItsProject(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	own := approved("own", "u-1", "Our plans", "Planene våre", inForce, at)
	own.ProjectID = "docs"
	other := approved("other", "u-1", "Our plans", "Hemmelige planer", inForce, at.Add(time.Hour))
	other.ProjectID = "app"
	p := leverage.NewProvider(corpusWith(t, own, other))
	ask := func(p *leverage.Provider) string {
		v, _ := p.PriorVersion(t.Context(), corememory.VersionRequest{Unit: "u-1", Point: acmePoint, Source: "en", Target: "nb", GovernedBy: inForce})
		return v.Target
	}
	assert.Equal(t, "Planene våre", ask(p.ForProject("docs")))
	assert.Equal(t, "Hemmelige planer", ask(p.ForProject("app")))
	assert.Empty(t, ask(p.ForProject("site")))
}

// inLanguages is an approved answer for u-1 in the languages given, the text
// of each naming the source it was approved for.
func inLanguages(id, source, fingerprint string, at time.Time, langs ...model.LocaleID) memory.Entry {
	e := approved(id, "u-1", source, "", fingerprint, at)
	delete(e.Variants, "nb")
	origin := e.Origins[0]
	e.Origins = nil
	for _, l := range langs {
		e.Variants[l] = []model.Run{model.TextR(string(l) + " for " + source)}
		origin.Locale = l
		e.Origins = append(e.Origins, origin)
	}
	return e
}

// An approval in one language says nothing about another: the newest answer in
// the language asked for is the earlier version, whatever another language
// approved after it. The server keeps an entry for each language, and kapi one
// for each source with every language it has.
func TestPriorVersionFor_IsInItsOwnLanguage(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	for name, entries := range map[string][]memory.Entry{
		"an entry for each language": {
			inLanguages("fr-1", "Save the file", inForce, at, "fr"),
			inLanguages("de-1", "Save the file", inForce, at.Add(time.Hour), "de"),
			inLanguages("de-2", "Save the document", inForce, at.Add(2*time.Hour), "de"),
		},
		"an entry for each source": {
			inLanguages("v1", "Save the file", inForce, at, "fr", "de"),
			inLanguages("v2", "Save the document", inForce, at.Add(time.Hour), "de"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			tm := corpusWith(t, entries...)
			ask := func(target model.LocaleID) string {
				src, tgt, _ := leverage.PriorVersionFor(t.Context(), tm, "", "u-1", acmePoint, "en", target, inForce)
				return src + " | " + tgt
			}
			assert.Equal(t, "Save the file | fr for Save the file", ask("fr"))
			assert.Equal(t, "Save the document | de for Save the document", ask("de"))
			assert.Equal(t, " | ", ask("nb"), "nobody approved one")
		})
	}
	t.Run("the newest in the language decides, also when the rules moved after it", func(t *testing.T) {
		tm := corpusWith(t,
			inLanguages("fr-1", "Save the file", inForce, at, "fr"),
			inLanguages("fr-2", "Save the document", superseded, at.Add(time.Hour), "fr"),
			inLanguages("de-2", "Save the document", inForce, at.Add(2*time.Hour), "de"))
		_, _, ok := leverage.PriorVersionFor(t.Context(), tm, "", "u-1", acmePoint, "en", "fr", inForce)
		assert.False(t, ok, "an older governed one is not offered in its place")
	})
}
