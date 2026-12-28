package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/terms/ktb"
	termtypes "github.com/neokapi/neokapi/terms/termtypes"
)

// writePassageProject is a project with one English guide, written in French
// too, whose terms say "sign in" and never "log in".
func writePassageProject(t *testing.T, files map[string]string) string {
	t.Helper()
	isolateCheckExecution(t)
	root := t.TempDir()
	writeFixtureFile(t, root, "kapi.yaml", "version: v1\nname: guide\ndefaults:\n  source_language: en\n  target_languages: [fr]\n"+
		"collections:\n  - name: guide\n    content:\n      - path: en/*.md\n      - path: en/*.xliff\n      - path: en/app.json\n        target: \"{lang}/app.json\"\n")
	for name, body := range files {
		writeFixtureFile(t, root, name, body)
	}
	writeConceptsBundle(t, filepath.Join(root, project.RelStatePath(ktb.ConventionalName)), []termtypes.Concept{{
		ID: "c-sign-in",
		Terms: []termtypes.Term{
			{Text: "sign in", Locale: "en", Status: model.TermPreferred},
			{Text: "log in", Locale: "en", Status: model.TermForbidden},
			{Text: "se connecter", Locale: "fr", Status: model.TermPreferred},
		},
	}})
	readProjectContext(t, root)
	return root
}

// readPassage reads the place that says words, in the block that holds them.
func readPassage(t *testing.T, root string, q passage.Request) *passage.Passage {
	t.Helper()
	p, err := (&App{}).Passage(t.Context(), filepath.Join(root, "kapi.yaml"), q)
	require.NoError(t, err)
	return p
}

// blockSaying is the key of the block of doc whose text holds words.
func blockSaying(t *testing.T, root, doc, words string) string {
	t.Helper()
	p := readPassage(t, root, passage.Request{Ref: passage.Address{Doc: doc}, Extent: passage.ExtentDocument, Marks: []passage.MarkKind{}})
	for _, u := range p.Units {
		if strings.Contains(model.RunsDisplayText(u.Source.Runs), words) {
			return u.Ref.Block
		}
	}
	require.Failf(t, "no block says it", "%q in %s: %+v", words, doc, p.Units)
	return ""
}

const guidePage = "# Accounts\n\nEvery team has an account.\n\n## Your first visit\n\nOpen the app and log in. Later you can log in from a phone.\n\nThen choose a team.\n\n## Teams\n\nTo leave a team, log in first.\n"

func TestPassageMarksTheWordsACheckFinds(t *testing.T) {
	root := writePassageProject(t, map[string]string{"en/visit.md": guidePage})
	block := blockSaying(t, root, "en/visit.md", "Open the app")

	p := readPassage(t, root, passage.Request{
		Ref:   passage.Address{Doc: "en/visit.md", Block: block, Words: "log in", Occurrence: 2},
		Marks: []passage.MarkKind{passage.MarkTerm, passage.MarkFinding, passage.MarkVoice},
	})

	assert.Equal(t, "guide", p.Document.Collection)
	assert.Equal(t, "en", p.Document.Language)
	assert.Equal(t, passage.ContainerSection, p.Container.Kind)
	assert.Equal(t, "Your first visit", p.Container.Title)
	require.NotNil(t, p.Words)
	assert.True(t, p.Words.Found)
	assert.Empty(t, p.Unread)

	// Both places in the paragraph are marked, each on its own words, and the
	// one in the next section is left out with its section.
	require.Len(t, p.Marks, 2)
	for i, m := range p.Marks {
		assert.Equal(t, passage.MarkTerm, m.Kind)
		assert.Equal(t, string(passage.TermAvoid), m.State)
		assert.True(t, m.Fails)
		assert.Equal(t, block, m.Ref.Block)
		assert.Equal(t, "log in", m.Ref.Words)
		assert.Equal(t, i+1, m.Ref.Occurrence)
	}
}

// A translation's terms sit on the words of the source that ask for them, and
// a finding on the translation as a whole sits on the translation.
func TestPassageMarksATranslation(t *testing.T) {
	root := writePassageProject(t, map[string]string{
		"en/app.json": `{"hello": "Hello {name}, sign in to start."}`,
		"fr/app.json": `{"hello": "Bonjour, entrez pour commencer."}`,
	})
	fr := model.Variant("fr")
	p := readPassage(t, root, passage.Request{Ref: passage.At("en/app.json", "hello", fr)})

	require.NotNil(t, p.Units[0].Edition)
	assert.Equal(t, "Bonjour, entrez pour commencer.", model.RunsDisplayText(p.Units[0].Edition.Runs))
	var missed, placeholder *passage.Mark
	for i := range p.Marks {
		switch m := &p.Marks[i]; m.Kind {
		case passage.MarkTerm:
			missed = m
		case passage.MarkFinding:
			placeholder = m
		}
	}
	require.NotNil(t, missed, "%+v", p.Marks)
	assert.Equal(t, string(passage.TermMissed), missed.State)
	assert.Equal(t, "sign in", missed.Ref.Words)
	assert.True(t, missed.Ref.Edition.IsZero(), "on the source words that ask for the term")
	assert.Equal(t, "se connecter", missed.Suggestion)
	require.NotNil(t, placeholder, "%+v", p.Marks)
	assert.True(t, placeholder.Fails)
	assert.ElementsMatch(t, []passage.Unread{
		{Kind: passage.MarkProposal, Why: passage.UnreadNotKept},
		{Kind: passage.MarkChange, Why: passage.UnreadNotKept}, {Kind: passage.MarkNote, Why: passage.UnreadNotKept},
	}, p.Unread, "every kind nothing here gathers is named")
}

// A catalog holds its translation beside each string, and the finding on the
// translation is not one on the source.
func TestPassageMarksATranslationTheFileHolds(t *testing.T) {
	root := writePassageProject(t, map[string]string{
		"en/app.xliff": `<?xml version="1.0"?><xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2"><file original="app" source-language="en" target-language="fr" datatype="plaintext"><body>` +
			`<trans-unit id="a"><source>Sign in to start.</source><target>Entrez pour commencer.</target></trans-unit></body></file></xliff>`,
	})
	block := blockSaying(t, root, "en/app.xliff", "Sign in")
	kinds := []passage.MarkKind{passage.MarkTerm, passage.MarkFinding}

	source := readPassage(t, root, passage.Request{Ref: passage.At("en/app.xliff", block, model.EditionKey{}), Marks: kinds})
	assert.Empty(t, source.Marks, "the source says what the terms ask for")

	p := readPassage(t, root, passage.Request{Ref: passage.At("en/app.xliff", block, model.Variant("fr")), Marks: kinds})
	require.Len(t, p.Marks, 1)
	assert.Equal(t, string(passage.TermMissed), p.Marks[0].State)
	assert.Equal(t, "Sign in", p.Marks[0].Ref.Words)
}

// A check that cannot run leaves its kinds unread, never empty.
func TestPassageOfADocumentNothingChecks(t *testing.T) {
	root := writePassageProject(t, map[string]string{"en/visit.md": guidePage, "NOTES.md": "# Notes\n\nPlease log in.\n"})
	block := blockSaying(t, root, "NOTES.md", "Please")
	p := readPassage(t, root, passage.Request{
		Ref: passage.At("NOTES.md", block, model.EditionKey{}), Marks: []passage.MarkKind{passage.MarkTerm},
	})
	assert.Empty(t, p.Marks)
	assert.Equal(t, []passage.Unread{{Kind: passage.MarkTerm, Why: passage.UnreadFailed}}, p.Unread)
}

// A place that changed since somebody recorded it says so: the words are gone,
// or the block is.
func TestPassageOfAPlaceThatChanged(t *testing.T) {
	root := writePassageProject(t, map[string]string{"en/visit.md": guidePage})
	doc := filepath.Join(root, "en", "visit.md")
	block := blockSaying(t, root, "en/visit.md", "Open the app")
	at := passage.Address{Doc: "en/visit.md", Block: block, Words: "log in", Occurrence: 2}

	require.NoError(t, os.WriteFile(doc, []byte(strings.Replace(guidePage, "Later you can log in from a phone.", "Later you can use a phone.", 1)), 0o600))
	p := readPassage(t, root, passage.Request{Ref: at})
	require.NotNil(t, p.Words)
	assert.False(t, p.Words.Found)
	assert.Equal(t, 1, p.Words.Count)

	require.NoError(t, os.WriteFile(doc, []byte("# Accounts\n\nEvery team has an account.\n"), 0o600))
	_, err := (&App{}).Passage(t.Context(), filepath.Join(root, "kapi.yaml"), passage.Request{Ref: at})
	var refused *change.Error
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, change.CodeNotFound, refused.Code)
	assert.Equal(t, "block", refused.Field)
}

// The strings of a catalog are texts under their keys, and the paragraphs of a
// page that nothing heads stay paragraphs.
func TestPassageOfACatalog(t *testing.T) {
	root := writePassageProject(t, map[string]string{
		"en/app.json": `{"nav": {"home": "Home"}, "bye": "Goodbye"}`, "en/note.md": "Close the lid.\n\nRestart it.\n",
	})
	units := func(doc string) []string {
		p := readPassage(t, root, passage.Request{Ref: passage.Address{Doc: doc}, Extent: passage.ExtentDocument, Marks: []passage.MarkKind{}})
		var out []string
		for _, u := range p.Units {
			out = append(out, string(u.Role)+" "+u.Name+": "+model.RunsDisplayText(u.Source.Runs))
		}
		return out
	}
	assert.Equal(t, []string{"text nav.home: Home", "text bye: Goodbye"}, units("en/app.json"))
	for _, u := range units("en/note.md") {
		assert.True(t, strings.HasPrefix(u, "paragraph "), u)
	}
}

// A translation is outdated once its source has changed. Whoever approves it
// says that it holds for the source as it is now, so it is outdated no longer.
func TestPassageOfAnApprovedTranslation(t *testing.T) {
	a, recipe := changeProject(t, project.ContentItem{Path: "en/*.json", Target: "{lang}/{path}.json"}, map[string]string{
		"en/app.json": `{"bye": "Goodbye", "hello": "Hello"}`,
	})
	t.Cleanup(a.Shutdown)
	fr := model.Variant("fr")
	at := passage.At("en/app.json", "bye", fr)
	text := func(of string) passage.Text {
		t.Helper()
		p, err := a.Passage(t.Context(), recipe, passage.Request{Ref: at, Extent: passage.ExtentDocument, Marks: []passage.MarkKind{}})
		require.NoError(t, err)
		for _, u := range p.Units {
			switch {
			case u.Ref.Block != "bye":
			case of == "":
				return u.Source
			default:
				return *u.Edition
			}
		}
		require.Fail(t, "the document has no text bye")
		return passage.Text{}
	}
	stale := func() bool { t.Helper(); return text("fr").Stale }
	send := func(op change.Op) {
		t.Helper()
		svc, err := a.ChangeService(t.Context(), ChangeServiceOptions{Project: recipe, Unchecked: true})
		require.NoError(t, err)
		res, err := svc.Apply(t.Context(), change.Set{Ops: []change.Op{op}}, changePerson)
		require.NoError(t, err)
		require.Equal(t, change.SetApplied, res.Status, "%+v", res)
	}
	decide := func(outcome change.Outcome) {
		t.Helper()
		send(change.Op{Kind: change.KindDecide, At: at.Ref, IfMatch: text("fr").Rev, Basis: text("").Rev, Body: &change.Decide{Outcome: outcome}})
	}
	en := change.Ref{Doc: "en/app.json", Block: "bye"}

	send(setTo(at.Ref, model.AbsentRevision, "Au revoir"))
	decide(change.OutcomeEstablish)
	assert.False(t, stale())
	send(setTo(en, text("").Rev, "See you"))
	assert.True(t, stale(), "the approval was of the old source")
	decide(change.OutcomeEstablish)
	assert.False(t, stale(), "approved again, for the new source")

	send(setTo(en, text("").Rev, "See you soon"))
	decide(change.OutcomeReject)
	assert.True(t, stale(), "a rejection says nothing about the new source")
	send(setTo(at.Ref, text("fr").Rev, "À bientôt"))
	assert.False(t, stale(), "a translation of the new source")
}

// A decision ends the wait for a reviewer for as long as the wording and its
// source are the ones it was made on. A passage shows it on the page of the
// original and on the translation's own file, with what the reviewer said.
func TestPassageOfADecidedTranslation(t *testing.T) {
	a, recipe := changeProject(t, project.ContentItem{Path: "en/*.json", Target: "{lang}/{path}.json"}, map[string]string{
		"en/app.json": `{"bye": "Goodbye", "hello": "Hello"}`,
		"fr/app.json": `{"bye": "Au revoir", "hello": "Bonjour"}`,
	})
	t.Cleanup(a.Shutdown)
	fr := model.Variant("fr")
	read := func(ref passage.Address) (passage.Text, []passage.Mark) {
		t.Helper()
		p, err := a.Passage(t.Context(), recipe, passage.Request{
			Ref: ref, Extent: passage.ExtentDocument, Marks: []passage.MarkKind{passage.MarkDecision}})
		require.NoError(t, err)
		assert.Empty(t, p.Unread)
		require.Len(t, p.Units, 2)
		require.NotNil(t, p.Units[0].Edition)
		assert.Equal(t, passage.Text{
			Rev: p.Units[1].Edition.Rev, Runs: p.Units[1].Edition.Runs, Status: change.StatusNew, Waiting: true,
		}, *p.Units[1].Edition, "nobody has decided on the other text")
		return *p.Units[0].Edition, p.Marks
	}
	at := passage.At("en/app.json", "bye", fr)
	unit := ReviewUnitRef{File: "fr/app.json", Locale: "fr", Key: "bye"}

	// narrowed reads the document narrowed to one standing, and its counts.
	narrowed := func(standing passage.Standing) ([]string, passage.Counts) {
		t.Helper()
		p, err := a.Passage(t.Context(), recipe, passage.Request{Ref: passage.At("en/app.json", "", fr),
			Extent: passage.ExtentDocument, Marks: []passage.MarkKind{}, Only: &passage.Only{Standing: standing}})
		require.NoError(t, err)
		require.NotNil(t, p.Counts)
		keys := []string{}
		for _, u := range p.Units {
			keys = append(keys, u.Ref.Block)
		}
		return keys, *p.Counts
	}

	text, marks := read(at)
	assert.True(t, text.Waiting)
	assert.Empty(t, marks)
	keys, counts := narrowed(passage.StandingWaiting)
	assert.Equal(t, []string{"bye", "hello"}, keys)
	assert.Equal(t, passage.Counts{All: 2, Waiting: 2}, counts)

	_, err := rejectUnitWithReasons(t.Context(), a, recipe, unit, "Too short.\nSay more.", "tone", "meaning")
	require.NoError(t, err)
	for _, ref := range []passage.Address{at, passage.At("fr/app.json", "bye", model.EditionKey{})} {
		text, marks = read(ref)
		assert.True(t, text.Rejected, ref.Doc)
		assert.False(t, text.Waiting, "a new draft is due, and no reviewer has anything to decide")
		require.Len(t, marks, 1)
		assert.Equal(t, ReviewDecisionRejected, marks[0].State)
		assert.Equal(t, "Rejected: Too short.", marks[0].Title)
		assert.Equal(t, []string{"meaning", "tone"}, marks[0].Reasons)
		assert.Equal(t, "bye", marks[0].Ref.Block)
		assert.Equal(t, fr, marks[0].Ref.Edition)
		assert.NotEmpty(t, marks[0].At)
	}
	keys, counts = narrowed(passage.StandingRejected)
	assert.Equal(t, []string{"bye"}, keys)
	assert.Equal(t, passage.Counts{All: 2, Waiting: 1, Rejected: 1}, counts)

	_, err = decideUnit(t.Context(), a, recipe, unit, ReviewDecisionApproved, "")
	require.NoError(t, err)
	text, marks = read(at)
	assert.Equal(t, string(model.TargetStatusEstablished), text.Status)
	assert.False(t, text.Waiting)
	assert.False(t, text.Rejected)
	require.Len(t, marks, 1)
	assert.Equal(t, "Approved", marks[0].Title)
	keys, counts = narrowed(passage.StandingWaiting)
	assert.Equal(t, []string{"hello"}, keys)
	assert.Equal(t, passage.Counts{All: 2, Waiting: 1}, counts)

	svc, err := a.ChangeService(t.Context(), ChangeServiceOptions{Project: recipe, Unchecked: true})
	require.NoError(t, err)
	res, err := svc.Apply(t.Context(), change.Set{Ops: []change.Op{setTo(at.Ref, text.Rev, "Adieu")}}, changePerson)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res)
	text, marks = read(at)
	assert.True(t, text.Waiting, "another wording, which nobody has decided on")
	assert.Empty(t, marks)

	// Nothing says which wording the latest approval is about.
	root := filepath.Dir(recipe)
	st, err := a.OpenProjectState(t.Context(), root)
	require.NoError(t, err)
	u, ok := st.Get(t.Context(), state.Key{Scope: a.DocumentScope(t.Context(), root, filepath.Join(root, "en", "app.json")), Unit: "bye", Variant: fr})
	require.True(t, ok)
	u.Revision, u.TargetHash = "", ""
	u.Updated = time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	require.NoError(t, st.Put(t.Context(), u))
	text, marks = read(at)
	assert.True(t, text.Waiting)
	assert.Empty(t, marks)
}
