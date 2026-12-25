package memory

import (
	"fmt"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A preview answers what the store answers once the write is made: a new entry,
// an entry it replaces, one it takes out, and answers that differ by point.
func TestPreviewAnswersAsTheStoreAfterTheWrite(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	at := func(e Entry, point string) Entry { e.Point = point; return e }
	cli, engine := NewPoint("neokapi", "cli", ""), NewPoint("neokapi", "engine", "")
	held := []Entry{
		textEntry("kept", "Save", "Lagre"),
		textEntry("corrected", "Close", "Lukk"),
		textEntry("rival", "Close", "Steng"),
		textEntry("removed", "Delete", "Slett"),
		textEntry("removed-rival", "Share", "Fordel"),
		textEntry("share", "Share", "Del"),
		linkEntry("link", "/a", "Les veiledningen", "/a"),
	}
	written := []Entry{
		textEntry("new", "Open", "Åpne"),
		textEntry("corrected", "Close", "Steng"),
		at(textEntry("recycle-cli", "Recycle", "Gjenbruk"), cli),
		at(textEntry("recycle-engine", "Recycle", "Bruk om igjen"), engine),
	}
	deleted := []string{"removed", "removed-rival"}

	store, after := newExactMemory(t), newExactMemory(t)
	for _, e := range held {
		require.NoError(t, store.Add(ctx, e))
		require.NoError(t, after.Add(ctx, e))
	}
	require.NoError(t, after.BulkAddReplacing(ctx, written, "", deleted))
	preview := NewPreview(store.Candidates, written, deleted)

	type answer struct {
		ID        string
		Score     float64
		Type      MatchType
		Ambiguous bool
		Target    string
	}
	answers := func(matches []Match, err error) []answer {
		require.NoError(t, err)
		var out []answer
		for _, m := range matches {
			out = append(out, answer{m.Entry.ID, m.Score, m.MatchType, m.Ambiguous, m.Entry.VariantText("nb")})
		}
		return out
	}
	answered := map[string]bool{}
	for _, text := range []string{"Save", "Open", "open.", "Close", "CLOSE", "Delete", "Share", "Recycle", "Read the guide", "Unknown"} {
		for _, point := range []string{"", cli, engine} {
			t.Run(fmt.Sprintf("%s at %q", text, displayed(point)), func(t *testing.T) {
				b := plainBlock(text)
				want := answers(after.Lookup(ctx, b, "en", "nb", ReuseOptions(point)))
				assert.Equal(t, want, answers(preview.ReuseLookup(ctx, b, "en", "nb", point)))
				answered[text] = len(want) > 0
			})
		}
	}
	assert.True(t, answered["Open"])
	assert.False(t, answered["Delete"])

	n, err := store.Count(ctx)
	require.NoError(t, err)
	assert.Equal(t, len(held), n, "a preview writes nothing")
}

// A preview of a memory that does not exist yet answers from the write alone.
func TestPreviewWithNoStore(t *testing.T) {
	t.Parallel()
	p := NewPreview(nil, []Entry{textEntry("new", "Open", "Åpne")}, nil)
	matches, err := p.ReuseLookup(t.Context(), plainBlock("Open"), "en", "nb", "")
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, "Åpne", matches[0].Entry.VariantText(model.LocaleID("nb")))

	matches, err = NewPreview(nil, nil, nil).ReuseLookup(t.Context(), plainBlock("Open"), "en", "nb", "")
	require.NoError(t, err)
	assert.Empty(t, matches)
}

func displayed(point string) string { return PointRung(point, 1) }
