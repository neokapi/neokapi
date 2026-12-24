package change

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The text form a command prints reads back as the same reference.
func TestRefTextRoundTrip(t *testing.T) {
	tests := []struct {
		text string
		ref  Ref
	}{
		{"docs/guide.md", Ref{Doc: "docs/guide.md"}},
		{"docs/guide.md@nb", Ref{Doc: "docs/guide.md", Edition: model.Variant("nb")}},
		{"docs/guide.md#u-1a", Ref{Doc: "docs/guide.md", Block: "u-1a"}},
		{"docs/guide.md#u-1a@en;channel=short", Ref{Doc: "docs/guide.md", Block: "u-1a", Edition: model.EditionKey{Locale: "en", Channel: "short"}}},
		{"a%23b.md#mail%40home.100%25@nb", Ref{Doc: "a#b.md", Block: "mail@home.100%", Edition: model.Variant("nb")}},
		{"packages/%40scope/readme.md#u-1", Ref{Doc: "packages/@scope/readme.md", Block: "u-1"}},
		{"book.docx!word/document.xml#p 3", Ref{Doc: "book.docx!word/document.xml", Block: "p 3"}},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			assert.Equal(t, tt.text, tt.ref.String())
			got, err := ParseRef(tt.text)
			require.NoError(t, err)
			assert.Equal(t, tt.ref, got)
		})
	}
}

// A reference a person typed keeps an @ that belongs to a document name.
func TestParseRefReadsHandWrittenNames(t *testing.T) {
	for text, want := range map[string]Ref{
		"packages/@scope/readme.md":        {Doc: "packages/@scope/readme.md"},
		"packages/@scope/readme.md#u-1@nb": {Doc: "packages/@scope/readme.md", Block: "u-1", Edition: model.Variant("nb")},
		"docs/guide.md#u-1@nb_NO":          {Doc: "docs/guide.md", Block: "u-1", Edition: model.Variant("nb-NO")},
	} {
		got, err := ParseRef(text)
		require.NoError(t, err, text)
		assert.Equal(t, want, got, text)
	}
}

func TestParseRefRefuses(t *testing.T) {
	for _, text := range []string{"", "#u-1", "docs/guide.md#", "docs/guide.md#@nb", "docs/guide.md#mail@", "docs/guide.md#mail@not a language"} {
		_, err := ParseRef(text)
		var refusal *Error
		require.ErrorAs(t, err, &refusal, text)
		assert.Equal(t, CodeInvalid, refusal.Code, text)
	}
}
