package store

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
)

// line writes a change as a reader of the comparison meets it.
func line(c platstore.StreamChange) string {
	about := c.Place.Doc + " " + c.Place.Block
	text := model.RunsText(c.Source)
	if c.Locale != "" {
		about, text = about+" "+c.Locale, model.RunsText(c.Text)
	}
	if c.ChangeType == platstore.ChangeModified {
		text = model.RunsText(c.Was) + " > " + text
	}
	return fmt.Sprintf("%s %s: %s", c.ChangeType, about, text)
}

func compared(t *testing.T, s *PostgresStore, projectID, stream string) (*platstore.StreamDiff, []string) {
	t.Helper()
	diff, err := s.DiffStream(t.Context(), projectID, stream, 0)
	require.NoError(t, err)
	lines := []string{}
	for _, c := range diff.Changes {
		lines = append(lines, line(c))
	}
	return diff, lines
}

// put stores the texts of a document in their order. A text is its key, its
// wording, and pairs of a language and a translation.
func put(t *testing.T, s *PostgresStore, projectID, stream, document string, texts ...[]string) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, s.StoreItem(ctx, projectID, stream, &platstore.Item{Name: document, Format: "json"}))
	blocks := make([]*model.Block, len(texts))
	for i, text := range texts {
		b := model.NewBlock(text[0], text[1])
		b.Translatable = true
		for at := 2; at < len(text); at += 2 {
			b.SetTargetText(model.LocaleID(text[at]), text[at+1])
		}
		blocks[i] = b
	}
	order := platstore.DocumentOrderKeys(blocks) // Storing gives each block its row's id.
	require.NoError(t, s.StoreBlocksForItem(ctx, projectID, stream, document, blocks))
	require.NoError(t, s.SetBlockOrder(ctx, projectID, stream, document, order))
}

// A comparison names each text and each translation that reads differently, by
// document and in reading order, with both wordings and the place of it.
func TestDiffStream_NamesEachTextAndTranslation(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	put(t, s, p.ID, "main", "b.json", []string{"title", "Tickets", "nb", "Billetter", "fr", "Billets"}, []string{"hours", "Open daily"}, []string{"old", "Old text", "nb", "Gammel"})
	put(t, s, p.ID, "main", "a.json", []string{"same", "Same", "nb", "Lik"})
	require.NoError(t, s.CreateStream(t.Context(), &platstore.Stream{ProjectID: p.ID, Name: "feature", Parent: "main"}))
	_, lines := compared(t, s, p.ID, "feature")
	assert.Empty(t, lines, "a stream begins as its parent")

	put(t, s, p.ID, "feature", "b.json", []string{"title", "Tickets", "nb", "Inngang", "fr", "Billets", "de", "Karten"}, []string{"hours", "Open on weekdays"}, []string{"old", "Old text", "nb", "Gammel"})
	put(t, s, p.ID, "feature", "c.json", []string{"new", "New text", "nb", "Ny"})
	// The parent goes on by itself after the stream was made.
	put(t, s, p.ID, "main", "a.json", []string{"same", "Same", "nb", "Lik"}, []string{"later", "Later on main", "nb", "Senere"})

	diff, lines := compared(t, s, p.ID, "feature")
	assert.Equal(t, []string{
		"removed a.json later: Later on main",
		"added b.json title de: Karten",
		"modified b.json title nb: Billetter > Inngang",
		"modified b.json hours: Open daily > Open on weekdays",
		"added c.json new: New text",
	}, lines)
	assert.Equal(t, "feature", diff.StreamName)
	assert.Equal(t, "main", diff.ParentName)
	assert.Equal(t, []int{2, 2, 1}, []int{diff.Added, diff.Modified, diff.Removed})
	assert.Equal(t, model.LocaleID("nb"), diff.Changes[2].Place.Edition.Locale)
	assert.Equal(t, "Tickets", model.RunsText(diff.Changes[2].Source), "a translation comes with its text")
	assert.True(t, diff.Changes[3].Place.Edition.IsZero(), "a text is no edition")
}

// A text that reached both streams by a push of its own has another id on each.
// It is one text, by its place in the document.
func TestDiffStream_PairsATextBothStreamsReceived(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	require.NoError(t, s.CreateStream(t.Context(), &platstore.Stream{ProjectID: p.ID, Name: "feature", Parent: "main"}))
	put(t, s, p.ID, "main", "a.json", []string{"title", "Tickets", "nb", "Billetter"}, []string{"hours", "Open daily"})
	put(t, s, p.ID, "feature", "a.json", []string{"title", "Tickets", "nb", "Inngang"}, []string{"hours", "Open daily"})
	ids := func(stream string) (out []string) {
		blocks, err := s.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: p.ID, Stream: stream})
		require.NoError(t, err)
		for _, b := range blocks {
			out = append(out, b.Block.ID)
		}
		return out
	}
	require.NotSubset(t, ids("main"), ids("feature"), "the case is about two ids")

	_, lines := compared(t, s, p.ID, "feature")
	assert.Equal(t, []string{"modified a.json title nb: Billetter > Inngang"}, lines)
}

// A preview holds the documents its pull request changes. The comparison leaves
// the others out, and names the texts of a document that the request removes.
func TestDiffStream_OfAPreview(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	ctx := t.Context()
	put(t, s, p.ID, "main", "a.json", []string{"title", "Tickets", "nb", "Billetter"})
	put(t, s, p.ID, "main", "gone.json", []string{"bye", "Goodbye", "nb", "Ha det"})
	put(t, s, p.ID, "main", "untouched.json", []string{"other", "Other"})
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{
		ProjectID: p.ID, Name: "pr/7", Parent: "main", Kind: platstore.StreamKindOverlay,
		Properties: map[string]string{platstore.StreamPropertyRemoved: `["gone.json"]`},
	}))
	require.NoError(t, s.CopyItemsFromParent(ctx, p.ID, "pr/7", []string{"a.json"}))
	put(t, s, p.ID, "pr/7", "a.json", []string{"title", "Tickets and passes", "nb", "Billetter"}, []string{"new", "New"})

	_, lines := compared(t, s, p.ID, "pr/7")
	assert.Equal(t, []string{
		"modified a.json title: Tickets > Tickets and passes",
		"added a.json new: New",
		"removed gone.json bye: Goodbye",
	}, lines)

	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "pr/8", Parent: "main", Kind: platstore.StreamKindOverlay}))
	_, lines = compared(t, s, p.ID, "pr/8")
	assert.Empty(t, lines, "a preview that changes no document")
}

// One answer lists a part of a long comparison. The numbers count all of it, and
// the parts together are all of it, each change once.
func TestDiffStream_InParts(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	ctx := context.WithoutCancel(t.Context())
	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "feature", Parent: "main"}))
	const total = streamDiffPage + 5
	texts := make([][]string, total)
	for i := range texts {
		texts[i] = []string{fmt.Sprintf("t%04d", i), fmt.Sprintf("Text %d", i), "nb", "Tekst"}
	}
	put(t, s, p.ID, "feature", "long.json", texts...)

	seen := map[string]bool{}
	for from, want := range map[int]int{0: streamDiffPage, streamDiffPage: 5} {
		diff, err := s.DiffStream(ctx, p.ID, "feature", from)
		require.NoError(t, err)
		assert.Len(t, diff.Changes, want)
		assert.Equal(t, total, diff.Added)
		for _, c := range diff.Changes {
			seen[c.Place.Block] = true
		}
	}
	assert.Len(t, seen, total)
	first, err := s.DiffStream(ctx, p.ID, "feature", -3)
	require.NoError(t, err)
	assert.Equal(t, "t0000", first.Changes[0].Place.Block)
	past, err := s.DiffStream(ctx, p.ID, "feature", total)
	require.NoError(t, err)
	assert.Empty(t, past.Changes)
}
