package rulesview

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

func place(doc, block, words string, occurrence int) passage.Address {
	return passage.Address{Doc: doc, Block: block, Words: words, Occurrence: occurrence}
}

// textBlock is a block of docs/a.md with text, keyed key.
func textBlock(key, text string) Block {
	return Block{Path: "docs/a.md", Coordinates: map[string]string{"channel": "docs"}, Text: text, Doc: "docs/a.md", Key: key}
}

func fill(d Decision, blocks ...Block) Decision {
	Counter{Source: SourceOf(WantedBy([]Decision{d}), blocks)}.Fill(&d)
	return d
}

func TestReportedPlaces(t *testing.T) {
	blocks := []Block{
		textBlock("p1", "Quickcast records your screen."),
		textBlock("p2", "Open Quick cast, then quit Quick cast."),
		textBlock("p3", "The Quickcaster opens QuickCast."),
		{Path: "blog/c.md", Coordinates: map[string]string{"channel": "blog"}, Text: "Quick cast on the blog.", Doc: "blog/c.md", Key: "p1"},
	}
	d := fill(suggestion(Item{ID: "n", Subject: term("Quickcast", "Quick cast", "QuickCast")}, docs), blocks...)

	require.Len(t, d.Options, 3)
	assert.Equal(t, Reported{Blocks: 2, Places: []passage.Address{
		place("docs/a.md", "p2", "Quick cast", 1),
		place("docs/a.md", "p3", "QuickCast", 0),
	}}, d.Options[0].Reported, "keeping a form reports the others, and not outside the rule's scope")
	assert.Equal(t, Reported{Blocks: 2, Places: []passage.Address{
		place("docs/a.md", "p1", "Quickcast", 0),
		place("docs/a.md", "p3", "QuickCast", 0),
	}}, d.Options[1].Reported)
	assert.Equal(t, Reported{}, d.Reported, "a question with options reports on each of them")
}

func TestReportedListsTheFirstOfMany(t *testing.T) {
	var blocks []Block
	for i := range MaxPlaces + 7 {
		blocks = append(blocks, textBlock(fmt.Sprintf("p%d", i), "Our business is open."))
	}
	d := fill(Decision{Kind: DecisionWord, Subject: term("studio", "business"), Scope: docs}, blocks...)
	assert.Equal(t, MaxPlaces+7, d.Reported.Blocks)
	require.Len(t, d.Reported.Places, MaxPlaces)
	assert.Equal(t, place("docs/a.md", "p0", "business", 0), d.Reported.Places[0])
}

// Every place a count gives is one a passage reader finds, on the wording the
// count matched: whatever the inline codes, the forms of a plural and the
// words that only contain it.
// A screen shows where a suggestion was seen before its uses are counted, so
// that place is the first of those a check reports, however far down it is.
func TestReportedPlaces_TheOneSeenIsFirst(t *testing.T) {
	var blocks []Block
	for i := range MaxPlaces + 7 {
		blocks = append(blocks, textBlock(fmt.Sprintf("p%d", i), fmt.Sprintf("Our business is open, %d.", i)))
	}
	d := Decision{Kind: DecisionWord, Subject: term("studio", "business"), Scope: docs}
	last := MaxPlaces + 6
	d.Seen = &optypes.Evidence{Path: "docs/a.md", Quote: fmt.Sprintf("Our business is open, %d.", last)}
	counter := Counter{Source: SourceOf(WantedBy([]Decision{d}), blocks)}
	placed := d
	counter.Place(&placed)
	require.NotNil(t, placed.SeenAt)
	assert.True(t, placed.Uncounted)
	assert.Empty(t, placed.Consequence)
	assert.Zero(t, placed.Reported)

	counter.Fill(&d)
	assert.False(t, d.Uncounted)
	assert.Equal(t, MaxPlaces+7, d.Reported.Blocks)
	require.Len(t, d.Reported.Places, MaxPlaces)
	assert.Equal(t, *placed.SeenAt, d.Reported.Places[0])
	assert.Equal(t, place("docs/a.md", "p0", "business", 0), d.Reported.Places[1])

	note := Decision{Kind: DecisionNote, Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "Short sentences."}, Scope: docs}
	counter.Place(&note)
	assert.False(t, note.Uncounted, "a rule about no wording has nothing to count")
	assert.NotEmpty(t, note.Consequence)
}

func TestReportedPlacesAreFound(t *testing.T) {
	text := func(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }
	bold := func(s string) []model.Run {
		return []model.Run{{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold"}}, text(s), {PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold"}}}
	}
	tests := []struct {
		name string
		runs []model.Run
		want string // the text up to the wording
	}{
		{"once", []model.Run{text("Our business is open.")}, "Our "},
		{"after a word that contains it", []model.Run{text("The businesses and the business.")}, "The businesses and the "},
		{"in another case", []model.Run{text("Business, business.")}, ""},
		{"across inline codes", slices.Concat([]model.Run{text("Every ")}, bold("busi"), []model.Run{text("ness, one business.")}), "Every "},
		{"in the default form of a plural", []model.Run{text("You have "), {Plural: &model.PluralRun{
			Pivot: "n", Forms: map[model.PluralForm][]model.Run{
				model.PluralOne:   {text("one business")},
				model.PluralOther: {text("a business here and a business there")},
			},
		}}}, "You have a "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plain := model.RunsText(tt.runs)
			d := fill(Decision{Kind: DecisionWord, Subject: term("studio", "business"), Scope: docs}, textBlock("p", plain))
			require.Len(t, d.Reported.Places, 1)
			at := d.Reported.Places[0]

			found := passage.FindWords(tt.runs, at.Words, at.Occurrence)
			require.True(t, found.Found)
			assert.Equal(t, at.Words, found.Span.TextIn(tt.runs))
			reading := model.FormReadings(tt.runs)[0]
			assert.Equal(t, reading.Anchor(len(tt.want), len(tt.want)+len(at.Words)), *found.Span)
		})
	}
}

func TestSeenAt(t *testing.T) {
	note := optypes.Subject{Kind: optypes.SubjectNote, Text: "Address the reader as you."}
	spelling := term("Quickcast", "Quick cast")
	page := []Block{
		textBlock("title", "Release notes"),
		textBlock("p1", "Open  Quick cast\nand sign in."),
		textBlock("p2", "Sign in with your work address. Quickcast opens."),
		textBlock("p3", "Sign in with your work address."),
		{Path: "docs/b.md", Text: "Open Quick cast and sign in.", Doc: "docs/b.md", Key: "p1"},
	}
	tests := []struct {
		name    string
		subject optypes.Subject
		seen    *optypes.Evidence
		want    *passage.Address
		lost    Lost
	}{
		{name: "nothing recorded", subject: note},
		{name: "a file alone", subject: note, seen: &optypes.Evidence{Path: "docs/a.md"}},
		{
			name: "a quote finds its block, at the wording to avoid", subject: spelling,
			seen: &optypes.Evidence{Path: "docs/a.md", Quote: "Open Quick cast and sign in."},
			want: new(place("docs/a.md", "p1", "Quick cast", 0)),
		},
		{
			name: "a quote that is part of its block", subject: note,
			seen: &optypes.Evidence{Path: "docs/a.md", Quote: "Quickcast opens."},
			want: new(place("docs/a.md", "p2", "Quickcast opens.", 0)),
		},
		{
			name: "a quote of the whole block", subject: note,
			seen: &optypes.Evidence{Path: "docs/a.md", Quote: "Release notes"},
			want: new(place("docs/a.md", "title", "", 0)),
		},
		{
			name: "a quote the file holds twice is not guessed at", subject: note,
			seen: &optypes.Evidence{Path: "docs/a.md", Quote: "Sign in with your work address."},
			lost: LostSeveral,
		},
		{
			name: "the block recorded says which", subject: note,
			seen: &optypes.Evidence{Path: "docs/a.md", Unit: "p3", Quote: "Sign in with your work address."},
			want: new(place("docs/a.md", "p3", "", 0)),
		},
		{
			name: "a block recorded with no quote", subject: note,
			seen: &optypes.Evidence{Path: "docs/a.md", Unit: "p2"},
			want: new(place("docs/a.md", "p2", "", 0)),
		},
		{
			name: "a block whose text has moved to another", subject: note,
			seen: &optypes.Evidence{Path: "docs/a.md", Unit: "p2", Quote: "Release notes"},
			want: new(place("docs/a.md", "title", "", 0)),
		},
		{
			name: "a text that is no longer there", subject: note,
			seen: &optypes.Evidence{Path: "docs/a.md", Unit: "p2", Quote: "Log in with your work address."},
			lost: LostText,
		},
		{
			name: "a file that is no longer there", subject: note,
			seen: &optypes.Evidence{Path: "docs/old.md", Quote: "Release notes"},
			lost: LostDocument,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := fill(Decision{Kind: DecisionNote, Subject: tt.subject, Seen: tt.seen, Scope: contextop.Scope{AllProfiles: true}}, page...)
			assert.Equal(t, tt.want, d.SeenAt)
			assert.Equal(t, tt.lost, d.SeenLost)
		})
	}

	t.Run("a name its format gives it answers where the key is another", func(t *testing.T) {
		named := func(key, name string) Block {
			b := textBlock(key, "Sign in")
			b.Name = name
			return b
		}
		d := fill(Decision{Kind: DecisionNote, Subject: note, Seen: &optypes.Evidence{Path: "docs/a.md", Unit: "menu.signIn", Quote: "Sign in"}},
			named("u-1", "form.signIn"), named("u-2", "menu.signIn"))
		assert.Equal(t, new(place("docs/a.md", "u-2", "", 0)), d.SeenAt)
	})
}

func TestBlocksWanted(t *testing.T) {
	note := Decision{Kind: DecisionNote, Subject: optypes.Subject{Kind: optypes.SubjectNote}}
	quoted := note
	quoted.Seen = &optypes.Evidence{Path: "docs/a.md", Quote: "Sign in."}
	named := note
	named.Seen = &optypes.Evidence{Path: "docs/a.md"}

	assert.Nil(t, BlocksWanted(nil))
	assert.Nil(t, BlocksWanted([]Decision{note, named}), "a file with no quote has no place to find")

	some := BlocksWanted([]Decision{note, quoted})
	require.NotNil(t, some)
	assert.True(t, some("docs/a.md"))
	assert.False(t, some("docs/b.md"))

	every := BlocksWanted([]Decision{quoted, {Kind: DecisionWord, Subject: term("studio", "business")}})
	require.NotNil(t, every)
	assert.True(t, every("docs/b.md"), "uses of a wording are counted everywhere")
}
