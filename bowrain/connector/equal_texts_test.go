package connector

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/core/model"
)

// Two texts with the same words have different translations, and the repository
// has changed since the project read the document. Each translation is written to
// its own text, whatever moved above it, and to none where nothing says which of
// the texts is which.
func TestPublishKeepsTheTranslationsOfEqualTexts(t *testing.T) {
	const vest = "Wear a vest."
	french := []string{"Amarrez le bateau.", "Portez un gilet.", "Mettez votre gilet.", "Signez la liste."}
	tests := []struct {
		name      string
		now, want []string
		unordered bool
	}{
		{
			name: "unchanged",
			now:  []string{"Moor the boat.", vest, vest, "Sign the list."},
			want: french,
		},
		{
			name: "a paragraph above",
			now:  []string{"Close the gate.", "Moor the boat.", vest, vest, "Sign the list."},
			want: []string{"Close the gate.", french[0], french[1], french[2], french[3]},
		},
		{
			name: "the paragraph above is gone",
			now:  []string{vest, vest, "Sign the list."},
			want: french[1:],
		},
		{
			name: "one more of them",
			now:  []string{"Moor the boat.", vest, vest, vest, "Sign the list."},
			want: []string{french[0], vest, vest, vest, french[3]},
		},
		{
			name:      "a project without the order of its texts",
			now:       []string{"Moor the boat.", vest, vest, "Sign the list."},
			want:      french,
			unordered: true,
		},
	}
	page := func(paragraphs []string) string { return strings.Join(paragraphs, "\n\n") + "\n" }
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			c := setupFileConnector(t, base)
			writeFile(t, base, "guide.md", page([]string{"Moor the boat.", vest, vest, "Sign the list."}))
			doc := translated(t, c, "guide.md", "fr/guide.md", nil)
			require.Len(t, doc.Texts, len(french))
			for i, words := range french {
				doc.Texts[i].Translation, doc.Texts[i].Current = []model.Run{model.TextR(words)}, true
			}
			doc.Ordered = !tc.unordered

			writeFile(t, base, "guide.md", page(tc.now))
			_, err := c.Publish(t.Context(), []platconn.DocumentTranslation{doc}, platconn.PublishOptions{})
			require.NoError(t, err)
			assert.Equal(t, page(tc.want), readFile(t, base, "fr/guide.md"))
		})
	}
}
