package passage_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// halfDone is a catalog whose Norwegian file has two of its four texts, and a
// copy of a third.
func halfDone(t *testing.T) *passage.Reader {
	return checkout(t, map[string]string{
		"app.arb": `{"@@locale": "en", "open": "Open the case", "files": "{count, plural, one{{count} case} other{{count} files}} in {folder}",
			"@files": {"placeholders": {"count": {}, "folder": {}}}, "close": "Close it", "undo": "Undo"}`,
		"nb/app.arb": `{"@@locale": "nb", "open": "Åpne saken", "close": "Lukk saken", "undo": "Undo"}`,
	})
}

func names(p *passage.Passage) []string {
	out := []string{}
	for _, u := range p.Units {
		out = append(out, u.Name)
	}
	return out
}

// Nobody has to translate an empty text.
func TestAnEmptyTextIsNotUntranslated(t *testing.T) {
	r := checkout(t, map[string]string{
		"app.arb":    `{"@@locale": "en", "open": "Open the case", "suffix": "", "prefix": ""}`,
		"nb/app.arb": `{"@@locale": "nb", "suffix": ""}`,
	})
	p, err := r.Read(t.Context(), passage.Request{
		Ref: passage.At("app.arb", "", model.Variant("nb")), Extent: passage.ExtentDocument,
		Only: &passage.Only{Standing: passage.StandingUntranslated},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"open"}, names(p))
	assert.Equal(t, &passage.Counts{All: 3, Untranslated: 1}, p.Counts)
}

func TestReadOnlySomeOfADocument(t *testing.T) {
	r := halfDone(t)
	nb := passage.At("app.arb", "", model.Variant("nb"))
	for _, tt := range []struct {
		name   string
		only   *passage.Only
		want   []string
		counts passage.Counts
	}{
		{"everything", nil, []string{"open", "files", "close", "undo"}, passage.Counts{All: 4, Untranslated: 2, Waiting: 2}},
		{"nothing asked", &passage.Only{Text: " "}, []string{"open", "files", "close", "undo"}, passage.Counts{All: 4, Untranslated: 2, Waiting: 2}},
		{"what nobody translated", &passage.Only{Standing: passage.StandingUntranslated}, []string{"files", "undo"}, passage.Counts{All: 4, Untranslated: 2, Waiting: 2}},
		{"what waits", &passage.Only{Standing: passage.StandingWaiting}, []string{"open", "close"}, passage.Counts{All: 4, Untranslated: 2, Waiting: 2}},
		{"what was rejected", &passage.Only{Standing: passage.StandingRejected}, []string{}, passage.Counts{All: 4, Untranslated: 2, Waiting: 2}},
		{"words of the original, in one form of a plural", &passage.Only{Text: "CASE"}, []string{"open", "files"}, passage.Counts{All: 2, Untranslated: 1, Waiting: 1}},
		{"words of the translation", &passage.Only{Text: "saken"}, []string{"open", "close"}, passage.Counts{All: 2, Waiting: 2}},
		{"words of what waits", &passage.Only{Text: "case", Standing: passage.StandingWaiting}, []string{"open"}, passage.Counts{All: 2, Untranslated: 1, Waiting: 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p, err := r.Read(t.Context(), passage.Request{Ref: nb, Extent: passage.ExtentDocument, Only: tt.only})
			require.NoError(t, err)
			assert.Equal(t, tt.want, names(p))
			assert.Equal(t, &tt.counts, p.Counts)
			if tt.only == nil || strings.TrimSpace(tt.only.Text) == "" && tt.only.Standing == "" {
				assert.Nil(t, p.Only)
			} else {
				assert.Equal(t, tt.only, p.Only, "the answer says what it was narrowed to")
			}
			assert.False(t, p.Container.MoreAfter)
		})
	}

	// The document's own edition stands nowhere, and its words are found.
	p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("app.arb", "", model.EditionKey{}), Extent: passage.ExtentDocument, Only: &passage.Only{Text: "it"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"close"}, names(p))
	assert.Equal(t, &passage.Counts{All: 1}, p.Counts)
	p, err = r.Read(t.Context(), passage.Request{Ref: passage.At("app.arb", "", model.Variant("en")), Extent: passage.ExtentDocument})
	require.NoError(t, err)
	assert.Equal(t, &passage.Counts{All: 4}, p.Counts)
}

// The text a reader is at stays on the page when it is no longer one of those
// the document was narrowed to, and the ones around it are.
func TestReadOnlyKeepsThePlace(t *testing.T) {
	r := halfDone(t)
	p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("app.arb", "", model.EditionKey{}), Extent: passage.ExtentDocument})
	require.NoError(t, err)
	at := passage.At("app.arb", p.Units[2].Ref.Block, model.Variant("nb"))
	p, err = r.Read(t.Context(), passage.Request{Ref: at, Extent: passage.ExtentDocument, Only: &passage.Only{Standing: passage.StandingUntranslated}})
	require.NoError(t, err)
	assert.Equal(t, []string{"files", "close", "undo"}, names(p))
	assert.Equal(t, at, p.Ref)
	assert.Equal(t, 2, p.Counts.Untranslated)
}

// Words match across an inline code, and never in one.
func TestReadOnlyAcrossACode(t *testing.T) {
	r := checkout(t, map[string]string{"guide.md": guide})
	for text, want := range map[string][]string{
		"opens a CASE.": {"paragraph: An alert opens a case."},
		"**":            {},
	} {
		p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("guide.md", "", model.EditionKey{}), Extent: passage.ExtentDocument, Only: &passage.Only{Text: text}})
		require.NoError(t, err)
		assert.Equal(t, want, lines(p), text)
	}
}

// A reader types what the page shows, which is not how the file writes it.
func TestReadOnlyTheWordsOnThePage(t *testing.T) {
	r := checkout(t, map[string]string{
		"cafe.md":  "The caf&eacute; is open\nfrom 8&nbsp;AM to 6\u202fPM.\n\nTea &amp; Donau&shy;wellen.\n",
		"cafe.vtt": "WEBVTT\n\n00:01.000 --> 00:02.000\nAt the caf&eacute;&nbsp;now\n",
		"cafe.arb": `{"@@locale": "en", "cups": "{n, plural, one{one cup} other{{n} cups at the caf\u00e9}} today"}`,
	})
	for _, tt := range []struct {
		doc, text string
		want      int
	}{
		{"cafe.md", "CAF\u00c9 is", 1}, {"cafe.md", "open from 8 AM", 1}, {"cafe.md", "8\u00a0am TO  6 pm", 1},
		{"cafe.md", "tea & donauwellen", 1}, {"cafe.md", "caf is", 0}, {"cafe.md", "eacute", 0}, {"cafe.md", "8AM", 0},
		{"cafe.md", "\u00ad", 2}, {"cafe.vtt", "caf\u00e9 now", 1}, {"cafe.arb", "caf\u00e9 today", 1}, {"cafe.arb", "one cup today", 1},
	} {
		p, err := r.Read(t.Context(), passage.Request{Ref: passage.At(tt.doc, "", model.EditionKey{}), Extent: passage.ExtentDocument, Only: &passage.Only{Text: tt.text}})
		require.NoError(t, err)
		assert.Len(t, p.Units, tt.want, "%q in %s", tt.text, tt.doc)
	}
}

// Pages of a narrowed document join up to all it was narrowed to.
func TestReadOnlyInPages(t *testing.T) {
	var md strings.Builder
	var want []string
	for i := range 60 {
		word := "Quiet"
		if i%3 == 0 {
			word = "Loud"
			want = append(want, fmt.Sprintf("paragraph: Loud %d.", i))
		}
		fmt.Fprintf(&md, "%s %d.\n\n", word, i)
	}
	r := checkout(t, map[string]string{"long.md": md.String()})
	at := passage.At("long.md", keyOf(t, r, "long.md", "Loud 30."), model.EditionKey{})
	read := func(cursor string) *passage.Passage {
		p, err := r.Read(t.Context(), passage.Request{Ref: at, Extent: passage.ExtentDocument, Cursor: cursor, Limit: 5, Only: &passage.Only{Text: "loud"}})
		require.NoError(t, err)
		assert.NotNil(t, p.Only)
		return p
	}
	first := read("")
	assert.Equal(t, 20, first.Counts.All)
	got := lines(first)
	for c := first.Before; c != ""; {
		p := read(c)
		assert.Nil(t, p.Counts, "a page that goes on counts nothing again")
		got, c = append(lines(p), got...), p.Before
	}
	for c := first.After; c != ""; {
		p := read(c)
		got, c = append(got, lines(p)...), p.After
	}
	assert.Equal(t, want, got)
}

func TestReadOnlyRefuses(t *testing.T) {
	r := halfDone(t)
	nb := passage.At("app.arb", "", model.Variant("nb"))
	const secret = "the words nobody may read in a log"
	for _, tt := range []struct {
		name  string
		r     *passage.Reader
		q     passage.Request
		code  change.Code
		field string
	}{
		{"a standing nobody knows", r, passage.Request{Ref: nb, Extent: passage.ExtentDocument, Only: &passage.Only{Text: secret, Standing: "lost"}}, change.CodeInvalid, "only/standing"},
		{"the standing of an original", r, passage.Request{Ref: passage.At("app.arb", "", model.EditionKey{}), Extent: passage.ExtentDocument, Only: &passage.Only{Text: secret, Standing: passage.StandingWaiting}}, change.CodeInvalid, "only/standing"},
		{"the standing of an original, by its language", r, passage.Request{Ref: passage.At("app.arb", "", model.Variant("en")), Extent: passage.ExtentDocument, Only: &passage.Only{Text: secret, Standing: passage.StandingWaiting}}, change.CodeInvalid, "only/standing"},
		{"a character no text holds", r, passage.Request{Ref: nb, Extent: passage.ExtentDocument, Only: &passage.Only{Text: secret + "\x00"}}, change.CodeInvalid, "only/text"},
		{"part of a container", r, passage.Request{Ref: passage.At("app.arb", "open", model.Variant("nb")), Only: &passage.Only{Text: secret}}, change.CodeInvalid, "only"},
		{"a holder that reads a document whole", &passage.Reader{Source: oneStretch{Document: passage.Document{Doc: "app.arb"}, At: -1}},
			passage.Request{Ref: nb, Extent: passage.ExtentDocument, Only: &passage.Only{Text: secret}}, change.CodeUnsupported, "only"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.r.Read(t.Context(), tt.q)
			e, ok := errors.AsType[*change.Error](err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tt.code, e.Code)
			assert.Equal(t, tt.field, e.Field)
			b, err := json.Marshal(e)
			require.NoError(t, err)
			assert.NotContains(t, string(b), secret)
		})
	}

	// The document as it is needs no holder that narrows one.
	whole := &passage.Reader{Source: oneStretch{Document: passage.Document{Doc: "app.arb"}, At: -1}}
	p, err := whole.Read(context.Background(), passage.Request{Ref: nb, Extent: passage.ExtentDocument})
	require.NoError(t, err)
	assert.Nil(t, p.Counts, "without counts a page offers nothing to narrow it to")
}

// A text a reviewer rejected waits for a draft, or for a reviewer again, and
// counts as rejected either way.
func TestCountsOfARejectedText(t *testing.T) {
	block := func(id string, b passage.Block) passage.Block {
		b.Block = model.NewBlock(id, "Save")
		b.Block.Translatable = id != "code"
		b.SetTargetText("nb", "Lagre")
		return b
	}
	nb := model.Variant("nb")
	for _, tt := range []struct {
		b    passage.Block
		want []passage.Standing
	}{
		{block("waits", passage.Block{}), []passage.Standing{passage.StandingWaiting}},
		{block("awaits a draft", passage.Block{Rejected: true, AwaitsDraft: true}), []passage.Standing{passage.StandingRejected}},
		{block("drafted the same again", passage.Block{Rejected: true}), []passage.Standing{passage.StandingWaiting, passage.StandingRejected}},
		{block("approved", passage.Block{Status: string(model.TargetStatusEstablished)}), nil},
		{block("code", passage.Block{}), nil},
	} {
		var got []passage.Standing
		for _, s := range passage.Standings() {
			if (&passage.Only{Standing: s}).Keeps(tt.b, nb) {
				got = append(got, s)
			}
		}
		assert.Equal(t, tt.want, got, tt.b.ID)
	}
}
