package source

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// correcting is a checkout of an app's texts in English and French, connected to
// a venue that has both.
func correcting(t *testing.T, french string) (*takingVenue, *Connector) {
	t.Helper()
	v := newTakingVenue(t)
	v.wordings = true
	files := map[string]string{"locales/en.json": threeTexts}
	if french != "" {
		files["locales/fr.json"] = french
	}
	c := catalogs(t, v, files)
	c.project.Recipe.Defaults.TargetLanguages = []model.LocaleID{"fr"}
	return v, c
}

func pushes(t *testing.T, c *Connector, opts venueconn.PushOptions) *venueconn.PushedTranslations {
	t.Helper()
	got, err := c.Push(t.Context(), opts)
	require.NoError(t, err)
	return got.Translations
}

// at is the French translation of the text with original, as the venue names it.
func (v *takingVenue) at(t *testing.T, original string) [3]string {
	t.Helper()
	for k, b := range v.texts {
		if b.SourceText() == original {
			return [3]string{k[0], k[1], "fr"}
		}
	}
	require.Failf(t, "no such text", "%q", original)
	return [3]string{}
}

// frRevision is the revision of words as a French translation.
func frRevision(words string) string {
	return model.RunsRevision(model.Variant("fr"), []model.Run{{Text: &model.TextRun{Text: words}}})
}

// record puts a change of the French translation of "Hello world" into the
// checkout's records.
func record(t *testing.T, c *Connector, row history.Row) {
	t.Helper()
	db, err := c.app.ProjectDB(t.Context(), c.project.Root)
	require.NoError(t, err)
	docs, err := c.app.DocumentIndex(t.Context(), c.project.Root)
	require.NoError(t, err)
	row.Op, row.Address, row.At = "~", "~", time.Now() // the id sorts after every other
	row.Doc, row.Block, row.Edition = docs.Key("locales/en.json"), "greeting", "fr"
	row.ContentHash = model.ComputeContentHash("Hello world")
	require.NoError(t, db.History().Put(t.Context(), []history.Row{row}))
}

// A checkout with no record of its files, such as one in CI, sends a wording that
// the venue never had for the text. A file that is behind the venue has one that it
// had, and sends nothing.
func TestPush_SendsACorrectionMadeInAFile(t *testing.T) {
	v, c := correcting(t, `{"greeting": "Salut", "farewell": "Au revoir"}`+"\n")
	require.Equal(t, map[string]int{"fr": 2}, pushes(t, c, venueconn.PushOptions{}).Sent)
	greeting := v.at(t, "Hello world")

	write(t, c, "locales/fr.json", `{"greeting": "Bonjour", "farewell": "Au revoir"}`+"\n")
	want := &venueconn.PushedTranslations{Sent: map[string]int{}, Refused: map[string]int{}, Corrected: map[string]int{"fr": 1}}
	assert.Equal(t, want, pushes(t, c, venueconn.PushOptions{DryRun: true}))
	assert.Equal(t, "Salut", v.held[greeting], "a dry run sends nothing")
	got := pushes(t, c, venueconn.PushOptions{})
	assert.Equal(t, map[string]int{"fr": 1}, got.Corrected)
	assert.Equal(t, []string{"fr Bonjour"}, v.words())
	assert.Equal(t, "Bonjour", v.held[greeting])
	sent := v.sent()[0]
	assert.Equal(t, model.OriginHuman, sent.Edition.Origin.Kind)
	require.NotNil(t, sent.Edition.Derived)
	assert.Equal(t, sourceRev("Hello world"), sent.Edition.Derived.Rev)

	// The file didn't change since, so the push asks nothing.
	commits, asked := v.commits, v.asked
	assert.Nil(t, pushes(t, c, venueconn.PushOptions{}))
	assert.Equal(t, commits, v.commits)
	assert.Equal(t, asked, v.asked)

	// The venue's translation changes, and the file is behind.
	v.holds(greeting, "Bonjour !")
	assert.Nil(t, pushes(t, c, venueconn.PushOptions{Force: true}))
	assert.Greater(t, v.asked, asked)
	assert.Equal(t, "Bonjour !", v.held[greeting])
}

// The venue does not take a correction of a translation that somebody changed
// there. The push reports it once.
func TestPush_ReportsACorrectionTheVenueDidNotTake(t *testing.T) {
	v, c := correcting(t, `{"greeting": "Salut"}`+"\n")
	pushes(t, c, venueconn.PushOptions{})
	greeting := v.at(t, "Hello world")
	v.holds(greeting, "Bien le bonjour")
	v.theirs[greeting] = true

	write(t, c, "locales/fr.json", `{"greeting": "Bonjour"}`+"\n")
	got := pushes(t, c, venueconn.PushOptions{})
	assert.Equal(t, map[string]int{"fr": 1}, got.Kept)
	assert.Empty(t, got.Corrected)
	assert.Equal(t, "Bien le bonjour", v.held[greeting])
	assert.Nil(t, pushes(t, c, venueconn.PushOptions{}))
}

// A run in the checkout drafted a translation, and somebody corrected it. The push
// sends the wording that the correction replaced along with it.
func TestPush_SendsWhatACorrectionReplaced(t *testing.T) {
	v, c := correcting(t, "")
	up(t, c)
	pushes(t, c, venueconn.PushOptions{})
	draft := v.held[v.at(t, "Goodbye now")]
	require.NotEmpty(t, draft)

	write(t, c, "locales/fr.json", `{"greeting": "Bonjour", "farewell": "`+draft+`"}`+"\n")
	got := pushes(t, c, venueconn.PushOptions{})
	assert.Equal(t, map[string]int{"fr": 1}, got.Corrected)
	require.Len(t, v.sent(), 1)
	first := v.sent()[0]
	assert.Equal(t, "Bonjour", model.RunsText(first.Edition.Runs))
	assert.Len(t, first.Replaces, 1)

	// The next correction replaces this one.
	write(t, c, "locales/fr.json", `{"greeting": "Coucou", "farewell": "`+draft+`"}`+"\n")
	assert.Equal(t, map[string]int{"fr": 1}, pushes(t, c, venueconn.PushOptions{}).Corrected)
	assert.Equal(t, "Coucou", v.held[v.at(t, "Hello world")])
}

// A run that came to a correction before the push leaves it somebody's: the push
// sends it, and names no tool for it.
func TestPush_SendsACorrectionThatARunRecycled(t *testing.T) {
	v, c := correcting(t, "")
	up(t, c)
	pushes(t, c, venueconn.PushOptions{})
	draft := v.held[v.at(t, "Goodbye now")]

	write(t, c, "locales/fr.json", `{"greeting": "Bonjour", "farewell": "`+draft+`"}`+"\n")
	bonjour := frRevision("Bonjour")
	record(t, c, history.Row{
		Before: bonjour, After: bonjour, Actor: venue.WriterTool, Origin: "flow:up", Basis: sourceRev("Hello world"),
		Producer: model.Origin{Kind: model.OriginMemory, Tool: "recycle"},
	})
	got := pushes(t, c, venueconn.PushOptions{})
	assert.Equal(t, map[string]int{"fr": 1}, got.Corrected)
	require.Len(t, v.sent(), 1)
	assert.Equal(t, model.OriginHuman, v.sent()[0].Edition.Origin.Kind)
	i := slices.IndexFunc(v.commit.Writes, func(w venue.EditionWrite) bool { return w.Unit == v.at(t, "Hello world")[1] })
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, venue.WriterExternal, v.commit.Writes[i].Writer)
	assert.Equal(t, sourceRev("Hello world"), v.commit.Writes[i].Basis, "it was written beside the original it has")
}

// The original changed after the correction. The push sends the correction as made
// for the earlier one, and the venue marks it.
func TestPush_ACorrectionOfAnEarlierOriginal(t *testing.T) {
	v, c := correcting(t, "")
	up(t, c)
	pushes(t, c, venueconn.PushOptions{})
	draft := v.held[v.at(t, "Goodbye now")]
	write(t, c, "locales/fr.json", `{"greeting": "Bonjour", "farewell": "`+draft+`"}`+"\n")
	record(t, c, history.Row{Before: frRevision(v.held[v.at(t, "Hello world")]), After: frRevision("Bonjour"), Actor: venue.WriterExternal, Origin: "observed"})
	write(t, c, "locales/en.json", `{"greeting": "Hello everyone", "farewell": "Goodbye now", "ok": "OK"}`+"\n")
	got := pushes(t, c, venueconn.PushOptions{})
	assert.Equal(t, map[string]int{"fr": 1}, got.Corrected)
	require.Len(t, v.sent(), 1)
	require.NotNil(t, v.sent()[0].Edition.Derived)
	basis := v.sent()[0].Edition.Derived.Rev
	assert.NotEqual(t, sourceRev("Hello everyone"), basis)
	assert.True(t, venue.BasisStale(basis, sourceRev("Hello everyone")))
}

// A push sends no correction to a venue without the request about one text, and the
// next push tries again.
func TestPush_ACorrectionWaitsForAVenueThatTakesIt(t *testing.T) {
	v, c := correcting(t, `{"greeting": "Salut"}`+"\n")
	pushes(t, c, venueconn.PushOptions{})
	v.wordings = false
	write(t, c, "locales/fr.json", `{"greeting": "Bonjour"}`+"\n")
	assert.Nil(t, pushes(t, c, venueconn.PushOptions{}))
	assert.Equal(t, "Salut", v.held[v.at(t, "Hello world")])

	v.wordings = true
	assert.Equal(t, map[string]int{"fr": 1}, pushes(t, c, venueconn.PushOptions{}).Corrected)
	assert.Equal(t, "Bonjour", v.held[v.at(t, "Hello world")])
}

// The member may not translate into the language.
func TestPush_ACorrectionIntoALanguageItMayNotWrite(t *testing.T) {
	v, c := correcting(t, `{"greeting": "Salut"}`+"\n")
	pushes(t, c, venueconn.PushOptions{})
	v.refused = []string{"fr"}
	write(t, c, "locales/fr.json", `{"greeting": "Bonjour"}`+"\n")
	got := pushes(t, c, venueconn.PushOptions{})
	assert.Equal(t, map[string]int{"fr": 1}, got.Refused)
	assert.Empty(t, got.Corrected)
	assert.Equal(t, "Salut", v.held[v.at(t, "Hello world")])
}

// A message with a plural in it is not sent as a correction, because the request
// has room for one text.
func TestPush_APluralIsNoCorrection(t *testing.T) {
	v := newTakingVenue(t)
	v.wordings = true
	c := checkoutAt(t, v.URL, "/projects/proj1", "proj1", "test-token", "en", map[string]string{
		"locales/en.json": `{"n": "{count, plural, one {# file} other {# files}}"}`,
		"locales/fr.json": `{"n": "{count, plural, one {# fichier} other {# fichiers}}"}`,
	}, coreproj.Collection{Name: "app", Path: "locales/en.json", Target: "locales/{lang}.json"})
	c.project.Recipe.Defaults.TargetLanguages = []model.LocaleID{"fr"}
	pushes(t, c, venueconn.PushOptions{})
	write(t, c, "locales/fr.json", `{"n": "{count, plural, one {# document} other {# documents}}"}`)
	assert.Nil(t, pushes(t, c, venueconn.PushOptions{}))
	assert.Zero(t, v.asked)
}

func TestAccountedForAndReplacedBy(t *testing.T) {
	pull := func(before, after string) history.Row {
		return history.Row{Actor: "tool", Origin: "pull", Before: before, After: after}
	}
	run := func(before, after string) history.Row {
		return history.Row{Actor: "tool", Origin: "flow:up", Before: before, After: after}
	}
	read := func(before, after string) history.Row {
		return history.Row{Actor: "external", Origin: "observed", Before: before, After: after}
	}
	person := func(before, after string) history.Row {
		return history.Row{Actor: "person", Origin: "apply", Before: before, After: after}
	}
	for name, tc := range map[string]struct {
		rows      []history.Row // the latest first
		accounted bool
		replaced  []string
	}{
		"nothing on record":                  {},
		"a pull wrote it":                    {rows: []history.Row{pull("a", "now")}, accounted: true, replaced: []string{"a"}},
		"a run wrote it":                     {rows: []history.Row{run("a", "now")}, accounted: true, replaced: []string{"a"}},
		"not read yet":                       {rows: []history.Row{pull("a", "b")}, replaced: []string{"b"}},
		"an edit after a pull":               {rows: []history.Row{read("b", "now"), pull("a", "b")}, replaced: []string{"b"}},
		"two edits after a pull":             {rows: []history.Row{person("c", "now"), read("b", "c"), pull("a", "b")}, replaced: []string{"c", "b"}},
		"a run came to the edit":             {rows: []history.Row{run("now", "now"), read("b", "now"), run("a", "b")}, replaced: []string{"b"}},
		"a run came to it, with no edit":     {rows: []history.Row{run("now", "now")}},
		"a read found a draft again":         {rows: []history.Row{read("a", "now"), run("a", "now")}, accounted: true, replaced: []string{"a"}},
		"a person wrote what a run had made": {rows: []history.Row{person("b", "now"), pull("now", "b"), run("a", "now")}, replaced: []string{"b"}},
		"a run put an edit back":             {rows: []history.Row{run(model.AbsentRevision, "now"), read("b", "now"), pull("a", "b")}, replaced: []string{"b"}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.accounted, accountedFor(tc.rows, "now"))
			assert.Equal(t, tc.replaced, replacedBy(tc.rows, "now"))
		})
	}
}
