package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// addNote is an annotate that leaves text as a note on a block.
func addNote(item, bid, text string) change.Op {
	value, _ := json.Marshal(map[string]string{"text": text})
	return change.Op{Kind: change.KindAnnotate, At: at(item, bid, ""), Body: &change.Annotate{Type: noteAnnotation, Value: value}}
}

// removeNote is an unannotate that removes the note id from a block.
func removeNote(item, bid, id string) change.Op {
	return change.Op{Kind: change.KindUnannotate, At: at(item, bid, ""), Body: &change.Unannotate{Type: noteAnnotation, ID: id}}
}

// listNotes reads a block's notes through the notes route, as somebody who only
// reads.
func listNotes(t *testing.T, srv *Server, pid, bid string) []BlockNoteResponse {
	t.Helper()
	return listNotesAs(t, srv, pid, bid, changeCaller{perms: platauth.PermViewContent})
}

// listNotesAs reads a block's notes as caller.
func listNotesAs(t *testing.T, srv *Server, pid, bid string, caller changeCaller) []BlockNoteResponse {
	t.Helper()
	e := echo.New()
	rec := httptest.NewRecorder()
	c := e.NewContext(httptest.NewRequest(http.MethodGet, "/", nil), rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: pid}, {Name: "ref", Value: "main"}, {Name: "bid", Value: bid}})
	setCallerPermissions(c, caller.perms)
	c.Set("user_id", caller.user)
	require.NoError(t, srv.HandleListBlockNotes(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var notes []BlockNoteResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &notes))
	return notes
}

// A note is an annotation a change set adds: the notes route lists it with the
// author and time the server stamped as it landed.
func TestNotes_ANoteLandsWithItsAuthor(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Hello")
	b.SetTargetText("fr", "Bonjour")
	pid, ids := seedReviewProject(t, cs, []*model.Block{b})
	bid := ids["Hello"]

	reader := changeCaller{user: "user-9", name: "Rita", perms: platauth.PermViewContent}
	rec, res := sendChanges(t, srv, pid, reader, change.Set{Ops: []change.Op{addNote("greetings.txt", bid, "Is it hello or hi?")}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, change.OpApplied, res.Ops[0].Status)
	id := res.Ops[0].ID
	require.NotEmpty(t, id, "the result names the note it wrote")

	notes := listNotes(t, srv, pid, bid)
	require.Len(t, notes, 1)
	assert.Equal(t, id, notes[0].ID)
	assert.Equal(t, "Is it hello or hi?", notes[0].Text)
	assert.Equal(t, "Rita", notes[0].Author)
	assert.NotEmpty(t, notes[0].CreatedAt)
	assert.Equal(t, "Bonjour", getStoredBlock(t, cs, pid, bid).TargetText("fr"), "a note changes no content")
}

// Removing someone else's note takes more than being able to read it: its
// author or a project manager removes it.
func TestNotes_RemovingANoteTakesItsAuthorOrAManager(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Hello")
	pid, ids := seedReviewProject(t, cs, []*model.Block{b})
	bid := ids["Hello"]

	alice := changeCaller{user: "alice", name: "Alice", perms: platauth.PermViewContent}
	mallory := changeCaller{user: "mallory", name: "Mallory", perms: platauth.PermViewContent}
	manager := changeCaller{user: "bob", name: "Bob", perms: platauth.PermViewContent | platauth.PermManageProject}

	for _, tc := range []struct {
		name       string
		remover    changeCaller
		wantStatus int
		wantGone   bool
	}{
		{"a read-only member cannot remove another person's note", mallory, http.StatusForbidden, false},
		{"the author removes their own note", alice, http.StatusOK, true},
		{"a project manager removes anyone's note", manager, http.StatusOK, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, res := sendChanges(t, srv, pid, alice, change.Set{Ops: []change.Op{addNote("greetings.txt", bid, "mine")}})
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			id := res.Ops[0].ID
			t.Cleanup(func() {
				_, _ = sendChanges(t, srv, pid, manager, change.Set{Ops: []change.Op{removeNote("greetings.txt", bid, id)}})
			})

			listed := listNotesAs(t, srv, pid, bid, tc.remover)
			require.Len(t, listed, 1)
			assert.Equal(t, tc.wantGone, listed[0].Removable, "the list says who may remove the note")

			rec, res = sendChanges(t, srv, pid, tc.remover, change.Set{Ops: []change.Op{removeNote("greetings.txt", bid, id)}})
			require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
			if tc.wantStatus == http.StatusForbidden {
				assert.Equal(t, change.CodeNotPermitted, res.Ops[0].Error.Code)
			}
			stillThere := false
			for _, n := range listNotes(t, srv, pid, bid) {
				if n.ID == id {
					stillThere = true
				}
			}
			assert.Equal(t, !tc.wantGone, stillThere, "the note's survival matches whether removing it was allowed")
		})
	}
}

// Rewriting a note is annotating under its id, which takes its author or a
// project manager. A reader who may add notes cannot rewrite another person's
// note and so take it over.
func TestNotes_RewritingANoteTakesItsAuthorOrAManager(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Hello")
	pid, ids := seedReviewProject(t, cs, []*model.Block{b})
	bid := ids["Hello"]

	ada := changeCaller{user: "ada", name: "Ada", perms: platauth.PermViewContent}
	rita := changeCaller{user: "rita", name: "Rita", perms: platauth.PermViewContent}
	manager := changeCaller{user: "bob", name: "Bob", perms: platauth.PermViewContent | platauth.PermManageProject}
	rewrite := func(id, text string) change.Op {
		op := addNote("greetings.txt", bid, text)
		op.Body.(*change.Annotate).ID = id
		return op
	}

	for _, tc := range []struct {
		name       string
		writer     changeCaller
		wantStatus int
		wantAuthor string
	}{
		{"a reader cannot rewrite another person's note", rita, http.StatusForbidden, "Ada"},
		{"the author rewrites their own note", ada, http.StatusOK, "Ada"},
		{"a project manager rewrites anyone's note", manager, http.StatusOK, "Bob"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, res := sendChanges(t, srv, pid, ada, change.Set{Ops: []change.Op{addNote("greetings.txt", bid, "Original by Ada")}})
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			id := res.Ops[0].ID
			t.Cleanup(func() {
				_, _ = sendChanges(t, srv, pid, manager, change.Set{Ops: []change.Op{removeNote("greetings.txt", bid, id)}})
			})

			rec, res = sendChanges(t, srv, pid, tc.writer, change.Set{Ops: []change.Op{rewrite(id, "Rewritten")}})
			require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
			var note *BlockNoteResponse
			for _, n := range listNotes(t, srv, pid, bid) {
				if n.ID == id {
					note = &n
				}
			}
			require.NotNil(t, note, "the note is still listed")
			assert.Equal(t, tc.wantAuthor, note.Author)
			if tc.wantStatus == http.StatusForbidden {
				assert.Equal(t, change.CodeNotPermitted, res.Ops[0].Error.Code)
				assert.Equal(t, "Original by Ada", note.Text)
				return
			}
			assert.Equal(t, "Rewritten", note.Text)
		})
	}
}

// A note sits on the block's own edition, where the notes route lists it: a
// note on a translation, and the removal of one, are refused.
func TestNotes_ANoteOnATranslationIsRefused(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Hello")
	b.SetTargetText("fr", "Bonjour")
	pid, ids := seedReviewProject(t, cs, []*model.Block{b})
	bid := ids["Hello"]

	value, err := json.Marshal(map[string]string{"text": "Check the French"})
	require.NoError(t, err)
	for _, op := range []change.Op{
		{Kind: change.KindAnnotate, At: at("greetings.txt", bid, "fr"), Body: &change.Annotate{Type: noteAnnotation, Value: value}},
		{Kind: change.KindUnannotate, At: at("greetings.txt", bid, "fr"), Body: &change.Unannotate{Type: noteAnnotation, ID: "note-1"}},
	} {
		rec, res := sendChanges(t, srv, pid, fullCaller, change.Set{Ops: []change.Op{op}})
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Equal(t, change.CodeNotPermitted, res.Ops[0].Error.Code)
	}
	for _, o := range getStoredBlock(t, cs, pid, bid).Overlays {
		assert.NotEqual(t, model.OverlayType(noteAnnotation), o.Type, "no note landed")
	}
}

// An entity is an annotation on the source: marking one takes edit source, and
// the block's entity list reads it back.
func TestEntities_AnEntityIsAnAnnotationOnTheSource(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Open Bowrain today")
	pid, ids := seedReviewProject(t, cs, []*model.Block{b})
	bid := ids["Open Bowrain today"]

	value, err := json.Marshal(model.EntityAnnotation{Text: "Bowrain", Type: model.EntityType("product"), DNT: true, Source: model.ExtractionSourceManual})
	require.NoError(t, err)
	anchor := model.RangeAnchor(getStoredBlock(t, cs, pid, bid).SourceRuns(), 5, 12)
	mark := change.Op{Kind: change.KindAnnotate, At: at("greetings.txt", bid, ""),
		Body: &change.Annotate{Type: string(model.OverlayEntity), Anchor: &anchor, Value: value}}

	rec, res := sendChanges(t, srv, pid, translateCaller, change.Set{Ops: []change.Op{mark}})
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, change.CodeNotPermitted, res.Ops[0].Error.Code)

	rec, res = sendChanges(t, srv, pid, fullCaller, change.Set{Ops: []change.Op{mark}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	id := res.Ops[0].ID

	got := getStoredBlock(t, cs, pid, bid)
	span := got.OverlaySpan(model.OverlayEntity, id)
	require.NotNil(t, span)
	entity, ok := span.Value.(*model.EntityAnnotation)
	require.True(t, ok, "the entity reads back as an entity annotation")
	assert.Equal(t, "Bowrain", entity.Text)
	assert.True(t, entity.DNT)

	rec, _ = sendChanges(t, srv, pid, fullCaller, change.Set{Ops: []change.Op{{Kind: change.KindUnannotate,
		At: at("greetings.txt", bid, ""), Body: &change.Unannotate{Type: string(model.OverlayEntity), ID: id}}}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Nil(t, getStoredBlock(t, cs, pid, bid).OverlaySpan(model.OverlayEntity, id))
}

func TestParseMentions(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
	}{
		{"one person", "Hey @alice@example.com check this", []string{"alice@example.com"}},
		{"two people", "@alice@example.com and @bob@example.com please review", []string{"alice@example.com", "bob@example.com"}},
		{"the same person twice", "@alice@example.com @Alice@Example.com", []string{"alice@example.com"}},
		{"no mentions", "No mentions here", nil},
		{"empty string", "", nil},
		{"at the end of a sentence", "Ask @alice@example.com.", []string{"alice@example.com"}},
		{"before a comma", "@alice@example.com, please review", []string{"alice@example.com"}},
		{"in parentheses", "(see @alice@example.com)", []string{"alice@example.com"}},
		{"on a second line", "First line\n@alice@example.com", []string{"alice@example.com"}},
		{"address with a dot, a dash and a plus", "@a.b-c+d@mail.example.co.uk look", []string{"a.b-c+d@mail.example.co.uk"}},
		{"an address that is part of the text", "write to user@example.com", nil},
		{"a name alone names no account", "Hey @alice check this", nil},
		{"only at sign", "@ nothing", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseMentions(tt.text)
			assert.Equal(t, tt.want, got)
		})
	}
}
