package memory

import (
	"context"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func reuseStores(t *testing.T) map[string]ContentMemory {
	t.Helper()
	return map[string]ContentMemory{"in memory": NewInMemoryStore(), "sqlite": newExactMemory(t)}
}

func plainBlock(text string) *model.Block {
	b := &model.Block{ID: "b", Translatable: true}
	b.SetSourceText(text)
	return b
}

// An automatic lookup answers with an exact match or a cosmetic edit, whatever
// the cosmetic edit scores, and with nothing a similarity search alone finds.
func TestExactOrCosmeticLookup(t *testing.T) {
	t.Parallel()
	for name, tm := range reuseStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			require.NoError(t, tm.Add(ctx, textEntry("label", "Get started", "Kom i gang")))
			require.NoError(t, tm.Add(ctx, textEntry("sentence", "You must accept the terms before we can activate your account", "Du må godta vilkårene før vi kan aktivere kontoen din")))

			for _, tc := range []struct {
				query, want string
			}{
				{"Get started", "label"},
				{"GET STARTED!", "label"},
				{"get started.", "label"},
				{"You must not accept the terms before we can activate your account", ""},
				{"Get going", ""},
			} {
				matches, err := tm.Lookup(ctx, plainBlock(tc.query), "en", "nb", ReuseOptions(""))
				require.NoError(t, err)
				if tc.want == "" {
					assert.Empty(t, matches, "%q is no exact match and no cosmetic edit", tc.query)
					continue
				}
				require.NotEmpty(t, matches, tc.query)
				assert.Equal(t, tc.want, matches[0].Entry.ID, tc.query)

				text, err := tm.LookupText(ctx, tc.query, "en", "nb", ReuseOptions(""))
				require.NoError(t, err)
				require.NotEmpty(t, text, "the text form finds %q too", tc.query)
				assert.Equal(t, tc.want, text[0].Entry.ID)
			}

			// A search a person starts still ranks by similarity.
			near, err := tm.Lookup(ctx, plainBlock("You must not accept the terms before we can activate your account"), "en", "nb", LookupOptions{MinScore: 0.7})
			require.NoError(t, err)
			require.NotEmpty(t, near)
			assert.Equal(t, "sentence", near[0].Entry.ID)
		})
	}
}

// An answer whose target drops, adds or renames a placeholder written as text
// is passed over for the next one.
func TestFirstReusableKeepsTextPlaceholders(t *testing.T) {
	t.Parallel()
	matches := []Match{
		{Entry: textEntry("dropped", "Hello {name}", "Hei"), Score: 1},
		{Entry: textEntry("renamed", "Hello {name}", "Hei {navn}"), Score: 1},
		{Entry: textEntry("kept", "Hello {name}", "Hei {name}"), Score: 1},
	}
	m, ok := FirstReusable(matches, "Hello {name}", "nb")
	require.True(t, ok)
	assert.Equal(t, "kept", m.Entry.ID)

	_, ok = FirstReusable(matches[:2], "Hello {name}", "nb")
	assert.False(t, ok)
}

// A variant stored before the cosmetic key existed gets one from the
// backfill migration.
func TestBackfillCosmeticKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tm := newExactMemory(t)
	require.NoError(t, tm.Add(ctx, textEntry("label", "Get started", "Kom i gang")))
	_, err := tm.DB().ExecContext(ctx, `UPDATE tm_variants SET cosmetic_key = ''`)
	require.NoError(t, err)

	matches, err := tm.Lookup(ctx, plainBlock("get started."), "en", "nb", ReuseOptions(""))
	require.NoError(t, err)
	assert.Empty(t, matches, "without its key the variant is not found as a cosmetic edit")

	tx, err := tm.DB().BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, backfillCosmeticKeys(ctx, tx.Tx))
	require.NoError(t, tx.Commit())

	matches, err = tm.Lookup(ctx, plainBlock("get started."), "en", "nb", ReuseOptions(""))
	require.NoError(t, err)
	require.NotEmpty(t, matches)
	assert.Equal(t, "label", matches[0].Entry.ID)
}

func linkEntry(id, address, target, targetAddress string) Entry {
	link := func(words, address string) []model.Run {
		return []model.Run{
			model.PcOpenR(model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: "[", Attrs: map[string]string{model.AttrHref: address}}),
			model.TextR(words),
			{PcClose: &model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "](" + address + ")"}},
		}
	}
	return Entry{ID: id, HintSrcLang: "en", Variants: map[model.LocaleID][]model.Run{
		"en": link("Read the guide", address), "nb": link(target, targetAddress),
	}}
}

// A translation approved with the links of the text comes before one that has
// to take them over, and it alone decides whether the answer is ambiguous.
func TestReuseForPrefersTheSameCodes(t *testing.T) {
	t.Parallel()
	const own, other = "https://a.example/own", "https://a.example/other"
	for name, tm := range reuseStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			lookup := func(t *testing.T) (Reuse, bool) {
				t.Helper()
				b := &model.Block{ID: "b", Translatable: true}
				b.SetSourceRuns(linkEntry("", own, "", "").Variants["en"])
				matches, err := tm.Lookup(ctx, b, "en", "nb", ReuseOptions(""))
				require.NoError(t, err)
				return ReuseFor(matches, b.SourceRuns(), "en", "nb")
			}
			href := func(r Reuse) string { return r.Target[0].PcOpen.Attr(model.AttrHref) }

			require.NoError(t, tm.Add(ctx, linkEntry("a", other, "Les veiledningen", other)))
			got, ok := lookup(t)
			require.True(t, ok)
			assert.Equal(t, own, href(got))
			assert.True(t, got.Recoded)
			assert.InDelta(t, ScoreNearExact, got.Score, 1e-9, "it is no exact match of the whole text")
			assert.False(t, got.Ambiguous)

			require.NoError(t, tm.Add(ctx, linkEntry("b", other, "Les guiden", other)))
			got, ok = lookup(t)
			require.True(t, ok)
			assert.True(t, got.Ambiguous, "two wordings, none approved with this link")

			require.NoError(t, tm.Add(ctx, linkEntry("c", own, "Se guiden", own)))
			got, ok = lookup(t)
			require.True(t, ok)
			assert.Equal(t, "c", got.Entry.ID)
			assert.False(t, got.Recoded)
			assert.False(t, got.Ambiguous, "one wording was approved with this link")

			require.NoError(t, tm.Add(ctx, linkEntry("d", own, "Åpne guiden", own)))
			got, ok = lookup(t)
			require.True(t, ok)
			assert.True(t, got.Ambiguous, "two wordings were approved with this link")
		})
	}
}
