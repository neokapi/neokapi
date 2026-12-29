package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// treeHarness is an estimateHarness that serves trees. On main, a.json has four
// texts, the last one equal to the first, which has a French translation, a
// decision on it and a record of what its file last pushed. The three texts of
// b.json and the one of plain.json have none of these. The overlay pr-7 changes
// a.json and removes plain.json.
type treeHarness struct{ *estimateHarness }

func newTreeHarness(t *testing.T) *treeHarness {
	t.Helper()
	h := &treeHarness{newEstimateHarness(t)}
	ctx := t.Context()
	require.NoError(t, h.cs.StoreItem(ctx, h.p, "main", &platstore.Item{Name: "plain.json", Format: "json", ItemType: "file"}))
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, h.p, "main", "plain.json", []*model.Block{model.NewBlock("Plain.0", "Plain")}))
	h.store("main", "a.json", model.NewBlock("Alpha.3", "Alpha sentence number 0"))
	b := h.text("a.json", "Alpha.0")
	b.SetTargetText("fr", "Une phrase Alpha")
	h.write(b)
	h.decide("Alpha.0", "rejected")
	h.pushed(platstore.PushedVersion{BlockID: b.ID, Stored: true})
	h.apply(func(tx platstore.PushApplier) error {
		if err := tx.SetBlockOrder(ctx, h.p, "main", "a.json", []string{"Alpha.0", "Alpha.1", "Alpha.2", "Alpha.3"}); err != nil {
			return err
		}
		return tx.SetBlockOrder(ctx, h.p, "main", "b.json", []string{"Bravo.0", "Bravo.1", "Bravo.2"})
	})
	require.NoError(t, h.cs.CreateStream(ctx, &platstore.Stream{
		ProjectID: h.p, Name: "pr-7", Kind: platstore.StreamKindOverlay, Parent: "main",
		Properties: map[string]string{platstore.StreamPropertyRemoved: `["plain.json"]`},
	}))
	require.NoError(t, h.cs.StoreItem(ctx, h.p, "pr-7", &platstore.Item{Name: "a.json", Format: "json", ItemType: "file"}))
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, h.p, "pr-7", "a.json", []*model.Block{model.NewBlock("Alpha.0", "Alpha in the preview")}))
	return h
}

func (h *treeHarness) apply(do func(tx platstore.PushApplier) error) {
	h.t.Helper()
	require.NoError(h.t, h.cs.ApplyPush(h.t.Context(), do))
}

func (h *treeHarness) pushed(v platstore.PushedVersion) {
	h.t.Helper()
	h.apply(func(tx platstore.PushApplier) error {
		return tx.RecordPushedVersions(h.t.Context(), h.p, "main", []platstore.PushedVersion{v})
	})
}

// text returns the stored block of a unit on main.
func (h *treeHarness) text(item, unit string) *model.Block {
	h.t.Helper()
	blocks, err := h.cs.GetBlocks(h.t.Context(), platstore.BlockQuery{ProjectID: h.p, Stream: "main", ItemName: item})
	require.NoError(h.t, err)
	for _, b := range blocks {
		if b.SourceID == unit {
			return b.Block
		}
	}
	require.Fail(h.t, "no such text", "%s in %s", unit, item)
	return nil
}

func (h *treeHarness) decide(unit, verdict string) {
	h.t.Helper()
	_, err := h.cs.UpsertUnitDecisions(h.t.Context(), h.p, "main", []venue.UnitDecision{{
		ItemName: "a.json", Unit: unit, Variant: "fr", Status: string(model.TargetStatusDraft),
		ReviewState: verdict, DecidedBy: "ada@bowrain.test", Updated: "2026-12-01T10:00:00Z",
	}})
	require.NoError(h.t, err)
}

func (h *treeHarness) store(stream, item string, blocks ...*model.Block) {
	h.t.Helper()
	require.NoError(h.t, h.cs.StoreBlocksForItem(h.t.Context(), h.p, stream, item, blocks))
}

func (h *treeHarness) item(name string) *platstore.Item {
	h.t.Helper()
	it, err := h.cs.GetItem(h.t.Context(), h.p, "main", name)
	require.NoError(h.t, err)
	return it
}

// treeAnswer is an answer as a client reads it.
type treeAnswer struct {
	Unchanged bool             `json:"unchanged"`
	Tag       string           `json:"tag"`
	Ref       *ref.Ref         `json:"ref"`
	RootHash  string           `json:"root_hash"`
	Items     []venue.TreeItem `json:"items"`
	Languages []string         `json:"languages"`
	Refused   []string         `json:"refused_languages"`
}

// treeRequestOf is one request for a tree. The zero value asks for all of main.
type treeRequestOf struct {
	stream, overlay  string
	scope, languages []string
	who              *changeCaller
}

func (h *treeHarness) ask(s *Server, r treeRequestOf, have string) treeAnswer {
	h.t.Helper()
	body, err := json.Marshal(map[string]any{"scope": r.scope, "languages": r.languages, "have": have})
	require.NoError(h.t, err)
	return h.send(s, r, string(body))
}

func (h *treeHarness) send(s *Server, r treeRequestOf, body string) treeAnswer {
	h.t.Helper()
	stream, who := r.stream, r.who
	if stream == "" {
		stream = "main"
	}
	if who == nil {
		who = &fullCaller
	}
	path := "/api/v1/acme/" + h.p + "/sync/" + stream + "/tree"
	if r.overlay != "" {
		path += "?overlay=" + r.overlay
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if body == "" {
		req = httptest.NewRequest(http.MethodGet, path, nil)
	}
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: h.p}, {Name: "stream", Value: stream}})
	setCallerPermissions(c, who.perms)
	if who.langs != nil {
		setCallerLanguages(c, who.langs)
	}
	require.NoError(h.t, s.HandleSyncTree(c))
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	var out treeAnswer
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotNil(h.t, out.Ref, "each answer has the present ref")
	return out
}

// whole is an answer without what differs between two readings of one tree.
func whole(a treeAnswer) treeAnswer {
	a.Tag, a.Ref = "", nil
	return a
}

var (
	allOfMain   = treeRequestOf{}
	withFrench  = treeRequestOf{languages: []string{"fr"}}
	thePreview  = treeRequestOf{stream: "pr-7", overlay: "1"}
	firstReview = treeRequestOf{stream: "pr-8", overlay: "1"}
)

// treeChange is a change of the database, and the requests whose tree it
// changes. The others keep their tree, and a tag of theirs stays valid.
type treeChange struct {
	do      func(t *testing.T, h *treeHarness)
	changes []treeRequestOf
	// reads are the requests whose tree stays and is read again, because a row
	// it is made from was written.
	reads []treeRequestOf
}

// A tree changes with these, whether or not the ref of the stream does. No test
// announces a change: the server finds it in the database.
func treeChanges() map[string]treeChange {
	onMain := []treeRequestOf{allOfMain, withFrench, thePreview, firstReview}
	inMainAlone := []treeRequestOf{allOfMain, withFrench, firstReview} // the preview has the file itself, or removes it
	ctx := func(t *testing.T) context.Context { return t.Context() }
	return map[string]treeChange{
		// Texts.
		"a new text": {changes: onMain, do: func(_ *testing.T, h *treeHarness) {
			h.store("main", "b.json", model.NewBlock("Bravo.3", "Bravo again"))
		}},
		"another text": {changes: onMain, do: func(_ *testing.T, h *treeHarness) {
			h.store("main", "b.json", model.NewBlock("Bravo.0", "Bravo corrected"))
		}},
		"a text removed": {changes: onMain, do: func(t *testing.T, h *treeHarness) {
			h.apply(func(tx platstore.PushApplier) error {
				_, err := tx.PruneItemBlocks(ctx(t), h.p, "main", "b.json", []string{"Bravo.0", "Bravo.1"})
				return err
			})
		}},
		"another name of a text": {changes: onMain, do: func(_ *testing.T, h *treeHarness) {
			b := model.NewBlock("Bravo.0", "Bravo sentence number 0")
			b.Name = "heading"
			h.store("main", "b.json", b)
		}},
		"another property of a text": {changes: onMain, do: func(_ *testing.T, h *treeHarness) {
			b := model.NewBlock("Bravo.0", "Bravo sentence number 0")
			b.Properties = map[string]string{"max": "20"}
			h.store("main", "b.json", b)
		}},
		"a text no longer for translation": {changes: onMain, do: func(_ *testing.T, h *treeHarness) {
			b := model.NewBlock("Bravo.0", "Bravo sentence number 0")
			b.Translatable = false
			h.store("main", "b.json", b)
		}},
		"another order": {changes: onMain, do: func(t *testing.T, h *treeHarness) {
			h.apply(func(tx platstore.PushApplier) error {
				return tx.SetBlockOrder(ctx(t), h.p, "main", "b.json", []string{"Bravo.1", "Bravo.0", "Bravo.2"})
			})
		}},

		// Files.
		"a new file": {changes: onMain, do: func(t *testing.T, h *treeHarness) {
			require.NoError(t, h.cs.StoreItem(ctx(t), h.p, "main", &platstore.Item{Name: "new.json", Format: "json", ItemType: "file"}))
			h.store("main", "new.json", model.NewBlock("New.0", "New"))
		}},
		"a file renamed": {changes: onMain, do: func(t *testing.T, h *treeHarness) {
			h.apply(func(tx platstore.PushApplier) error {
				return tx.RenameItem(ctx(t), h.p, "main", h.item("b.json").ID, "moved.json")
			})
		}},
		"a file renamed that has decisions": {changes: onMain, do: func(t *testing.T, h *treeHarness) {
			h.apply(func(tx platstore.PushApplier) error {
				return tx.RenameItem(ctx(t), h.p, "main", h.item("a.json").ID, "moved.json")
			})
		}},
		"a file deleted": {changes: onMain, do: func(t *testing.T, h *treeHarness) {
			h.apply(func(tx platstore.PushApplier) error { return tx.DeleteItem(ctx(t), h.p, "main", "b.json") })
		}},
		"a file retired": {changes: onMain, do: func(t *testing.T, h *treeHarness) {
			h.apply(func(tx platstore.PushApplier) error {
				_, err := tx.RetireItems(ctx(t), h.p, []string{"b.json"})
				return err
			})
		}},
		"a file with another identity": {changes: onMain, do: func(_ *testing.T, h *treeHarness) {
			h.exec(`UPDATE items SET id = 'another' WHERE project_id = $1 AND stream = 'main' AND name = 'b.json'`, h.p)
		}},

		// What the files last pushed.
		"what the file last pushed": {changes: inMainAlone, reads: []treeRequestOf{thePreview}, do: func(_ *testing.T, h *treeHarness) {
			h.pushed(platstore.PushedVersion{BlockID: h.text("a.json", "Alpha.0").ID, ContentHash: "other", SourceRevision: "other"})
		}},
		"a text the file no longer has": {changes: inMainAlone, reads: []treeRequestOf{thePreview}, do: func(_ *testing.T, h *treeHarness) {
			h.pushed(platstore.PushedVersion{BlockID: h.text("a.json", "Alpha.1").ID, Stored: true, Gone: true})
		}},

		// Translations and decisions.
		"a new translation": {changes: []treeRequestOf{withFrench}, do: func(_ *testing.T, h *treeHarness) {
			h.exec(`INSERT INTO translations (project_id, stream, block_id, locale, text)
				SELECT project_id, stream, id, 'fr', 'Une phrase' FROM blocks WHERE project_id = $1 AND stream = 'main' AND source_id = 'Bravo.0'`, h.p)
		}},
		"a translation removed": {changes: []treeRequestOf{withFrench}, do: func(_ *testing.T, h *treeHarness) {
			h.exec(`DELETE FROM translations WHERE project_id = $1 AND stream = 'main'`, h.p)
		}},
		"a translation into another language": {reads: []treeRequestOf{withFrench}, do: func(_ *testing.T, h *treeHarness) {
			h.exec(`INSERT INTO translations (project_id, stream, block_id, locale, text)
				SELECT project_id, stream, id, 'nb', 'En setning' FROM blocks WHERE project_id = $1 AND stream = 'main' AND source_id = 'Bravo.0'`, h.p)
		}},
		"another verdict": {changes: inMainAlone, reads: []treeRequestOf{thePreview}, do: func(_ *testing.T, h *treeHarness) {
			h.decide("Alpha.0", "approved")
		}},
		"a verdict on a text that occurs once": {reads: onMain, do: func(_ *testing.T, h *treeHarness) {
			h.decide("Alpha.1", "approved")
		}},

		// The preview.
		"a text of the preview": {changes: []treeRequestOf{thePreview}, do: func(_ *testing.T, h *treeHarness) {
			h.store("pr-7", "a.json", model.NewBlock("Alpha.0", "Alpha corrected in the preview"))
		}},
		"the preview removes another file": {changes: []treeRequestOf{thePreview}, do: func(t *testing.T, h *treeHarness) {
			require.NoError(t, h.cs.SetStreamProperties(ctx(t), h.p, "pr-7", map[string]string{platstore.StreamPropertyRemoved: `["plain.json", "b.json"]`}, nil))
		}},
		"the first push of another preview": {changes: []treeRequestOf{firstReview}, do: func(t *testing.T, h *treeHarness) {
			require.NoError(t, h.cs.CreateStream(ctx(t), &platstore.Stream{ProjectID: h.p, Name: "pr-8", Kind: platstore.StreamKindOverlay, Parent: "main",
				Properties: map[string]string{platstore.StreamPropertyRemoved: `["b.json"]`}}))
		}},

		// No tree is made from these.
		"nothing": {do: func(*testing.T, *treeHarness) {}},
		"a new term": {do: func(t *testing.T, h *treeHarness) {
			require.NoError(t, h.terms().AddConcept(ctx(t), termtypes.Concept{ID: "c-word", Terms: []termtypes.Term{{Text: "Bravo", Locale: "en", Status: model.TermPreferred}}}))
		}},
		"another governance document": {do: func(_ *testing.T, h *treeHarness) { h.govern("another") }},
		"a new language of the project": {do: func(t *testing.T, h *treeHarness) {
			p := h.proj()
			p.TargetLanguages = append(p.TargetLanguages, "de")
			require.NoError(t, h.cs.UpdateProject(ctx(t), p))
		}},
		"a push to another project": {do: func(_ *testing.T, h *treeHarness) { h.projectIn("another", h.ws) }},
	}
}

// A client whose tree changed gets the whole tree, also from a server that heard
// nothing of the change. A client whose tree did not change gets no items, and
// the same tag unless a row of its tree was written again.
func TestTreeTag_AfterEachChange(t *testing.T) {
	for name, tc := range treeChanges() {
		t.Run(name, func(t *testing.T) {
			h := newTreeHarness(t)
			first := map[string]treeAnswer{}
			requests := map[string]treeRequestOf{"all of main": allOfMain, "with French": withFrench, "the preview": thePreview, "the first preview": firstReview}
			for r, request := range requests {
				first[r] = h.ask(h.s, request, "")
				require.NotEmpty(t, first[r].Items)
				require.NotEmpty(t, first[r].Tag)
			}

			tc.do(t, h)

			for r, request := range requests {
				now, got := h.ask(h.another(), request, ""), h.ask(h.s, request, first[r].Tag)
				require.Equal(t, now.Ref, got.Ref, "the ref is the present one")
				if holds(tc.changes, request) {
					assert.False(t, got.Unchanged, r)
					assert.Equal(t, whole(now), whole(got), r)
					assert.NotEqual(t, whole(first[r]), whole(got), "the change is meant to change the tree: %s", r)
					again := h.ask(h.s, request, got.Tag)
					assert.True(t, again.Unchanged, r)
					continue
				}
				require.Equal(t, whole(first[r]), whole(now), "the change is meant to keep the tree: %s", r)
				assert.True(t, got.Unchanged, r)
				assert.Empty(t, got.Items, r)
				if holds(tc.reads, request) {
					assert.NotEqual(t, first[r].Tag, got.Tag, r)
					assert.Equal(t, got.Tag, h.ask(h.s, request, got.Tag).Tag, r)
					continue
				}
				assert.Equal(t, first[r].Tag, got.Tag, r)
			}
		})
	}
}

func holds(list []treeRequestOf, r treeRequestOf) bool {
	for _, one := range list {
		if one.stream == r.stream && len(one.languages) == len(r.languages) {
			return true
		}
	}
	return false
}

// A person's save that began before the tree was read, and ends after it, is in
// the tree of the next request.
func TestTreeTag_ASaveThatBeganBefore(t *testing.T) {
	h := newTreeHarness(t)
	save := func(unit, text string) func() error {
		w, err := h.cs.BeginBlockWrite(t.Context(), h.p, "main")
		require.NoError(t, err)
		held, err := w.Hold(t.Context(), "b.json", []string{unit})
		require.NoError(t, err)
		require.Len(t, held, 1)
		held[0].SetSourceText(text)
		require.NoError(t, w.Store(t.Context(), held))
		return w.Commit
	}
	begunFirst := save("Bravo.0", "Bravo of the first person")
	require.NoError(t, save("Bravo.1", "Bravo of the second person")())
	first := h.ask(h.s, allOfMain, "")
	require.True(t, h.ask(h.s, allOfMain, first.Tag).Unchanged)
	require.NoError(t, begunFirst())

	got := h.ask(h.s, allOfMain, first.Tag)
	assert.False(t, got.Unchanged)
	assert.Equal(t, whole(h.ask(h.another(), allOfMain, "")), whole(got))
	assert.NotEqual(t, whole(first), whole(got))
}

// changedWhileRead runs change once while a tree is read, after the texts of a
// stream were read.
type changedWhileRead struct {
	*bstore.PostgresStore
	stream string
	change func()
}

func (s *changedWhileRead) ReadStreamTree(ctx context.Context, read func(platstore.StreamTreeReads) error) error {
	return s.PostgresStore.ReadStreamTree(ctx, func(at platstore.StreamTreeReads) error { return read(changedAtRead{at, s}) })
}

type changedAtRead struct {
	platstore.StreamTreeReads
	store *changedWhileRead
}

func (r changedAtRead) ListBlockHashes(ctx context.Context, projectID, stream string) ([]platstore.BlockHashRow, error) {
	rows, err := r.StreamTreeReads.ListBlockHashes(ctx, projectID, stream)
	if change := r.store.change; change != nil && stream == r.store.stream {
		r.store.change = nil
		change()
	}
	return rows, err
}

// A change while the server reads the tree is in no part of the answer, and in
// the tree of the next request.
func TestTreeTag_AChangeDuringTheRead(t *testing.T) {
	changes := treeChanges()
	for name, tc := range map[string]struct {
		request treeRequestOf
		stream  string
	}{
		"a text removed": {allOfMain, "main"}, "a file renamed": {allOfMain, "main"}, "another verdict": {allOfMain, "main"},
		"a new translation": {withFrench, "main"}, "a text of the preview": {thePreview, "pr-7"},
		"the preview removes another file": {thePreview, "pr-7"}, "another text": {thePreview, "pr-7"}, "another order": {firstReview, "main"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTreeHarness(t)
			before := h.ask(h.s, tc.request, "")
			h.s.ContentStore = &changedWhileRead{PostgresStore: h.cs, stream: tc.stream, change: func() { changes[name].do(t, h) }}
			first := h.ask(h.s, tc.request, "")
			assert.Equal(t, whole(before), whole(first), "the tree is of one state")
			got, now := h.ask(h.s, tc.request, first.Tag), h.ask(h.another(), tc.request, "")
			assert.NotEqual(t, whole(first), whole(now))
			assert.False(t, got.Unchanged)
			assert.Equal(t, whole(now), whole(got))
		})
	}
}

// A decision that somebody makes while the server reads the tree, and takes back
// later, leaves as many decisions as before.
func TestTreeTag_ADecisionTakenBack(t *testing.T) {
	h := newTreeHarness(t)
	h.exec(`DELETE FROM unit_decisions WHERE project_id = $1`, h.p)
	h.s.ContentStore = &changedWhileRead{PostgresStore: h.cs, stream: "main", change: func() { h.decide("Alpha.0", "approved") }}
	first := h.ask(h.s, allOfMain, "")
	h.exec(`DELETE FROM unit_decisions WHERE project_id = $1`, h.p)

	assert.Equal(t, whole(h.ask(h.another(), allOfMain, "")), whole(first), "the tree has the state before the decision")
	assert.True(t, h.ask(h.s, allOfMain, first.Tag).Unchanged)
}

// A tag is of one request and of a caller with the same permissions, and as good
// after a restart of the server. For any other request the client gets the whole
// tree.
func TestTreeTag_IsOfOneRequest(t *testing.T) {
	h := newTreeHarness(t)
	both := treeRequestOf{languages: []string{"fr", "nb"}}
	first := h.ask(h.s, both, "")
	require.Equal(t, []string{"fr", "nb"}, first.Languages)

	restarted := h.another()
	assert.Equal(t, first.Tag, h.ask(restarted, both, "").Tag, "a restarted server gives the same tag")
	got := h.ask(restarted, both, first.Tag)
	assert.True(t, got.Unchanged, "a restarted server knows the tag")
	assert.Equal(t, first.Tag, got.Tag)

	byGet := h.send(h.s, allOfMain, "")
	assert.True(t, h.send(h.s, allOfMain, `{"scope": [], "languages": [], "have": "`+byGet.Tag+`"}`).Unchanged, "a client asks by GET until it has a tag")
	assert.True(t, h.ask(h.s, allOfMain, byGet.Tag).Unchanged)

	norwegian := &changeCaller{perms: platauth.PermViewContent | platauth.PermTranslate, langs: []string{"nb"}}
	for name, r := range map[string]treeRequestOf{
		"another scope":              {scope: []string{"*.json"}, languages: both.languages},
		"other languages":            {languages: []string{"nb", "fr"}},
		"no languages":               allOfMain,
		"another stream":             {stream: "pr-7", languages: both.languages},
		"the overlay reading":        {overlay: "1", languages: both.languages},
		"a caller with one language": {languages: both.languages, who: norwegian},
	} {
		got := h.ask(h.s, r, first.Tag)
		assert.False(t, got.Unchanged, name)
		assert.Equal(t, whole(h.ask(h.s, r, "")), whole(got), name)
		assert.NotEqual(t, first.Tag, got.Tag, name)
	}
	refused := h.ask(h.s, treeRequestOf{languages: both.languages, who: norwegian}, first.Tag)
	assert.Equal(t, []string{"fr"}, refused.Refused)
	refused = h.ask(h.s, treeRequestOf{languages: both.languages, who: norwegian}, refused.Tag)
	assert.True(t, refused.Unchanged, "the tag of that caller is as good for them")

	h.p = h.projectIn("another", h.ws)
	got = h.ask(h.s, both, first.Tag)
	assert.False(t, got.Unchanged, "another project")
	assert.Len(t, got.Items, 2)
}

// A damaged tag, one of another form and a text that is no tag are the tag of no
// tree, and no error. Where only the part over the state is damaged, the server
// reads the tree and compares it.
func TestTreeTag_DamagedMeansChanged(t *testing.T) {
	h := newTreeHarness(t)
	first := h.ask(h.s, allOfMain, "")
	parts := strings.Split(first.Tag, ".")
	require.Len(t, parts, 3)
	require.Equal(t, treeForm, parts[0])
	state, answer := parts[1], parts[2]
	damaged := func(digest string) string {
		other := byte('0')
		if digest[7] == other {
			other = '1'
		}
		return digest[:7] + string(other) + digest[8:]
	}

	for name, have := range map[string]string{
		"a word": "changed", "a form alone": treeForm + "..", "another form": "0." + state + "." + answer, "no form": state + "." + answer,
		"a tag cut short": first.Tag[:len(first.Tag)-7], "a damaged answer": treeForm + "." + state + "." + damaged(answer),
		"both damaged": treeForm + "." + damaged(state) + "." + damaged(answer), "the parts in another order": treeForm + "." + answer + "." + state,
		"a tag twice": first.Tag + first.Tag, "zero bytes": "\x00\x00", "a long word": strings.Repeat("x", 100_000),
	} {
		got := h.ask(h.s, allOfMain, have)
		assert.False(t, got.Unchanged, name)
		assert.Equal(t, whole(first), whole(got), name)
		assert.Equal(t, first.Tag, got.Tag, name)
	}
	var got treeAnswer
	sent := pgtest.Queries(t, h.db, func() { got = h.ask(h.s, allOfMain, treeForm+"."+damaged(state)+"."+answer) })
	assert.True(t, got.Unchanged)
	assert.Equal(t, first.Tag, got.Tag)
	assert.Contains(t, strings.Join(sent, "\n"), "b.content_hash", "the server read the tree")
}

// A released kapi sends no tag, and a client may send the ref it knows. Both get
// the whole tree each time, with the fields they know.
func TestTreeTag_AClientWithoutATag(t *testing.T) {
	h := newTreeHarness(t)
	first := h.ask(h.s, withFrench, "")
	known, err := json.Marshal(first.Ref)
	require.NoError(t, err)
	for name, body := range map[string]string{
		"languages": `{"scope": [], "languages": ["fr"]}`,
		"the ref":   `{"languages": ["fr"], "ref": ` + string(known) + `}`,
	} {
		for range 2 {
			got := h.send(h.s, withFrench, body)
			assert.False(t, got.Unchanged, name)
			assert.Equal(t, whole(first), whole(got), name)
			assert.Equal(t, first.Ref, got.Ref, name)
		}
	}
}

// treeTables are the tables an answer is made from, each with what finds a
// change of it.
var treeTables = map[string]string{
	"blocks": "rows", "pushed_blocks": "rows", "translations": "rows", "unit_decisions": "rows", "items": "rows",
	"streams": "the version of the row",
	// Each answer has the ref, which is read anew.
	"change_log": "ref", "collections": "ref", "projects": "ref", "workspaces": "ref",
	"tb_concepts": "ref", "tb_terms": "ref", "tb_relations": "ref", "tb_revision": "ref",
}

// A tree from a table that its state does not cover would stay past a change of
// it. So a new read needs an entry here, a table in the state of the tree
// (StreamTreeState), and a change in treeChanges.
func TestTreeTag_ComparesEveryTableItReads(t *testing.T) {
	h := newTreeHarness(t)
	read := map[string]string{}
	for _, statement := range pgtest.Queries(t, h.db, func() {
		h.ask(h.s, withFrench, "")
		h.ask(h.s, thePreview, "")
	}) {
		for _, m := range readTable.FindAllStringSubmatch(statement, -1) {
			read[strings.ToLower(m[1])] = statement
		}
	}
	for _, table := range []string{"blocks", "pushed_blocks", "translations", "unit_decisions", "items", "streams"} {
		require.Contains(t, read, table)
	}
	for table, statement := range read {
		if treeTables[table] == "" && h.isTable(table) {
			assert.Fail(t, "nothing finds a change of "+table, statement)
		}
	}
}

// An answer without items reads no text.
func TestTreeTag_UnchangedReadsNoText(t *testing.T) {
	h := newTreeHarness(t)
	for name, request := range map[string]treeRequestOf{"with French": withFrench, "the preview": thePreview} {
		first := h.ask(h.s, request, "")
		sent := pgtest.Queries(t, h.db, func() { require.True(t, h.ask(h.s, request, first.Tag).Unchanged) })
		for _, statement := range sent {
			assert.NotRegexp(t, `(?i)\b(insert|update|delete)\b`, statement, name)
			if strings.Contains(statement, "blocks") || strings.Contains(statement, "translations") {
				assert.Contains(t, statement, "count(*)", "%s: it compares the rows and reads none", name)
			}
		}
	}
}

// The form of a tree. When the server makes another tree of these rows, raise
// treeForm: a client that has a tree of the earlier form then gets the whole
// tree again.
func TestTreeTag_TheFormOfATree(t *testing.T) {
	h := newTreeHarness(t)
	h.exec(`UPDATE items SET id = 'id of ' || name WHERE project_id = $1 AND stream = 'main'`, h.p)
	h.pushed(platstore.PushedVersion{BlockID: h.text("b.json", "Bravo.1").ID, ContentHash: "pushed", SourceRevision: "r1"})
	got := h.ask(h.s, withFrench, "")
	items, err := json.Marshal(got.Items)
	require.NoError(t, err)
	want, err := os.ReadFile("testdata/tree_form_" + treeForm + ".json")
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(items))
}
