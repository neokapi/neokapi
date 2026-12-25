package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// termsWorkspace is a server whose terminology a test changes, as a colleague
// does on the web.
type termsWorkspace struct {
	mu        sync.Mutex
	concepts  []apiclient.ConceptInfo
	relations []termtypes.ConceptRelation
}

func (w *termsWorkspace) change(edit func(w *termsWorkspace)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	edit(w)
}

// define changes the concept's definition on the server.
func (w *termsWorkspace) define(id, text string) {
	w.change(func(w *termsWorkspace) {
		w.concepts[slices.IndexFunc(w.concepts, func(c apiclient.ConceptInfo) bool { return c.ID == id })].Definition = text
	})
}

func (w *termsWorkspace) serve(t *testing.T) *httptest.Server {
	t.Helper()
	answer := func(rw http.ResponseWriter, read func() any) {
		w.mu.Lock()
		defer w.mu.Unlock()
		_ = json.NewEncoder(rw).Encode(read())
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/{ws}/concepts", func(rw http.ResponseWriter, _ *http.Request) {
		answer(rw, func() any { return apiclient.ConceptSearchResult{Concepts: w.concepts, TotalCount: len(w.concepts)} })
	})
	mux.HandleFunc("GET /api/v1/{ws}/concepts/{cid}/relations", func(rw http.ResponseWriter, r *http.Request) {
		answer(rw, func() any {
			out := []termtypes.ConceptRelation{}
			for _, rel := range w.relations {
				if id := r.PathValue("cid"); rel.SourceID == id || rel.TargetID == id {
					out = append(out, rel)
				}
			}
			return out
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// pull pulls the server's terminology and saves the baseline, as `kapi pull`
// does.
func (c termsCheckout) pull(t *testing.T) *PullConceptsResult {
	t.Helper()
	c.use()
	res, baseline, err := conceptPull(t.Context(), c.proj, false)
	require.NoError(t, err)
	cache := bproject.LoadSyncCache(c.proj.Layout)
	cache.ConceptBaseline = baseline
	require.NoError(t, cache.Save(c.proj.Layout))
	return res
}

// onePulledCheckout is a checkout that has pulled the workspace's terminology,
// two concepts and a relation between them, and has changed nothing.
func onePulledCheckout(t *testing.T) (termsCheckout, *termsWorkspace, workspace.Remote) {
	t.Helper()
	t.Setenv("KAPI_SERVER_TOKEN", "tok")
	returnLegApp(t)
	ws := &termsWorkspace{
		concepts: []apiclient.ConceptInfo{
			{ID: "c-save", Domain: "ui", Definition: "Keeps the work.", Terms: []apiclient.TermInfo{
				{Text: "save", Locale: "en", Status: "approved"}, {Text: "sichern", Locale: "de", Status: "approved"},
			}},
			{ID: "c-backup", Domain: "ui", Definition: "A second copy.", Terms: []apiclient.TermInfo{{Text: "backup", Locale: "en", Status: "approved"}}},
		},
		relations: []termtypes.ConceptRelation{{ID: "r-1", SourceID: "c-save", TargetID: "c-backup", RelationType: "RELATED"}},
	}
	return pulledCheckout(t, ws.serve(t).URL), ws, workspace.NewFileRemote(t.TempDir())
}

func pulledCheckout(t *testing.T, serverURL string) termsCheckout {
	t.Helper()
	c := termsCheckout{app: &cli.App{}}
	c.app.SetWorkspaceRoot(t.TempDir())
	t.Cleanup(c.app.Shutdown)
	c.use()
	c.proj, _ = newReturnLegProject(t, serverURL)
	c.pull(t)
	require.Nil(t, c.edits(t))
	return c
}

// A pull before the push keeps what the checkout changed: the changes stay in
// its terms, and the next push still sends them.
func TestPullKeepsAnUnsentTermsEdit(t *testing.T) {
	c, _, _ := onePulledCheckout(t)
	c.mutate(t, "c-save", func(con *termtypes.Concept) {
		con.Domain = "office"
		con.Terms[1].Note = "in menus"
	})
	before := c.edits(t)
	require.NotNil(t, before)
	held := c.newestOp(t)

	for range 2 {
		c.pull(t)
		got := c.concepts(t)["c-save"]
		assert.Equal(t, "office", got.Domain)
		assert.Equal(t, "in menus", got.Terms[1].Note)
		assert.Equal(t, before.Updates, c.edits(t).Updates, "the push sends what it would have sent before the pull")
	}
	assert.Equal(t, held, c.newestOp(t), "the pull had nothing to write")
}

// What the pull brings is written with the checkout's own changes in it, and
// the push sends those changes on top of it.
func TestPullKeepsAnUnsentTermsEditBesideAColleagues(t *testing.T) {
	c, ws, _ := onePulledCheckout(t)
	c.mutate(t, "c-save", func(con *termtypes.Concept) { con.Domain = "office" })
	ws.change(func(w *termsWorkspace) {
		w.concepts[0].Definition = "Writes your changes to the file."
		w.concepts[0].Terms = append(slices.Clone(w.concepts[0].Terms), apiclient.TermInfo{Text: "enregistrer", Locale: "fr", Status: "approved"})
		w.concepts[1].Definition = "Another copy."
	})

	for range 2 {
		c.pull(t)
		got := c.concepts(t)
		assert.Equal(t, "office", got["c-save"].Domain, "the checkout's own change")
		assert.Equal(t, "Writes your changes to the file.", got["c-save"].Definition, "the colleague's change")
		assert.Len(t, got["c-save"].Terms, 3)
		assert.Equal(t, "Another copy.", got["c-backup"].Definition)

		edits := c.edits(t)
		require.NotNil(t, edits, "the change is still to be sent")
		require.Len(t, edits.Updates, 1)
		assert.Equal(t, "c-save", edits.Updates[0].ConceptID)
		assert.Equal(t, "office", edits.Updates[0].Concept.Domain)
		assert.Equal(t, "Writes your changes to the file.", edits.Updates[0].Concept.Definition)
	}
	c.mutate(t, "c-save", func(con *termtypes.Concept) { con.Domain = "files" })
	c.pull(t)
	assert.Equal(t, "files", c.concepts(t)["c-save"].Domain, "an edit made after the pull stays too")
	assert.Equal(t, "Writes your changes to the file.", c.concepts(t)["c-save"].Definition)
}

// Once a remote holds the edit it is sent, and the server's record is what the
// next pull writes.
func TestPullWritesTheServersRecordOverASentEdit(t *testing.T) {
	c, ws, shared := onePulledCheckout(t)
	c.mutate(t, "c-save", func(con *termtypes.Concept) { con.Domain = "office" })
	c.exchange(t, shared, true)
	c.use()
	c.pull(t)
	assert.Equal(t, "ui", c.concepts(t)["c-save"].Domain)
	ws.define("c-save", "Later.")
	c.pull(t)
	assert.Equal(t, "Later.", c.concepts(t)["c-save"].Definition)
	assert.Nil(t, c.edits(t))
}

// A field both changed is a question, and until somebody answers it the
// checkout works with the later version: what the pull brought.
func TestPullOfAFieldBothChanged(t *testing.T) {
	c, ws, shared := onePulledCheckout(t)
	c.exchange(t, shared, true)
	c.mutate(t, "c-save", func(con *termtypes.Concept) { con.Domain, con.Definition = "office", "Mine." })
	ws.define("c-save", "Theirs.")
	c.pull(t)
	got := c.concepts(t)["c-save"]
	assert.Equal(t, "Theirs.", got.Definition)
	assert.Equal(t, "office", got.Domain, "the field only the checkout changed")
	assert.Equal(t, []string{`c-save definition: "Mine." / "Theirs."`}, c.open(t))
	c.choose(t, connector.SideYours)
	c.pull(t)
	assert.Equal(t, "Mine.", c.concepts(t)["c-save"].Definition, "the next pull keeps the choice")
	assert.Empty(t, c.open(t))
	require.Len(t, c.edits(t).Updates, 1)
	assert.Equal(t, "Mine.", c.edits(t).Updates[0].Concept.Definition)
}

// Two checkouts of a project on one machine share its log, and each has a
// baseline of its own. An edit made in one of them is sent by whichever pushes
// first, also when a pull in the other one has copied a colleague's change over
// it.
func TestPushFromEitherOfTwoCheckouts(t *testing.T) {
	setUp := func(t *testing.T) (edited, other termsCheckout) {
		edited, ws, _ := onePulledCheckout(t)
		other = termsCheckout{app: edited.app}
		other.proj, _ = newReturnLegProject(t, edited.proj.Recipe.Server.ServerURL())
		other.pull(t)
		require.Nil(t, other.edits(t))

		edited.mutate(t, "c-save", func(con *termtypes.Concept) { con.Domain = "office" })
		ws.define("c-save", "Theirs.")
		return edited, other
	}
	sent := func(t *testing.T, c termsCheckout) {
		t.Helper()
		edits := c.edits(t)
		require.NotNil(t, edits)
		require.Len(t, edits.Updates, 1)
		assert.Equal(t, "office", edits.Updates[0].Concept.Domain)
		assert.Equal(t, "Theirs.", edits.Updates[0].Concept.Definition)
	}
	t.Run("the pull was in the checkout with the edit", func(t *testing.T) {
		edited, other := setUp(t)
		edited.pull(t)
		sent(t, other)
		sent(t, edited)
	})
	t.Run("the pull was in the other one", func(t *testing.T) {
		edited, other := setUp(t)
		other.pull(t)
		sent(t, edited)
		sent(t, other)
	})
}

func TestPullKeepsAnUnsentRemoval(t *testing.T) {
	t.Run("of a concept", func(t *testing.T) {
		c, _, _ := onePulledCheckout(t)
		require.NoError(t, c.terms(t).DeleteConcept(t.Context(), "c-backup"))
		c.pull(t)
		assert.NotContains(t, c.concepts(t), "c-backup")
		edits := c.edits(t)
		require.NotNil(t, edits)
		require.NotNil(t, edits.Proposal, "the push still proposes the removal")
	})
	t.Run("of a concept a colleague changed", func(t *testing.T) {
		c, ws, _ := onePulledCheckout(t)
		require.NoError(t, c.terms(t).DeleteConcept(t.Context(), "c-backup"))
		ws.define("c-backup", "Another copy.")
		c.pull(t)
		assert.Equal(t, "Another copy.", c.concepts(t)["c-backup"].Definition)
	})
	t.Run("of a concept that is put again", func(t *testing.T) {
		c, _, _ := onePulledCheckout(t)
		require.NoError(t, c.terms(t).DeleteConcept(t.Context(), "c-backup"))
		require.NoError(t, c.terms(t).AddConcept(t.Context(), termtypes.Concept{
			ID: "c-backup", Definition: "Mine.", Terms: []termtypes.Term{{Text: "copy", Locale: "en", Status: model.TermApproved}},
		}))
		c.pull(t)
		got := c.concepts(t)["c-backup"]
		assert.Equal(t, "Mine.", got.Definition)
		assert.Empty(t, got.Domain)
		require.Len(t, got.Terms, 1)
		assert.Equal(t, "copy", got.Terms[0].Text)
	})
	t.Run("of a relation", func(t *testing.T) {
		c, ws, _ := onePulledCheckout(t)
		require.NoError(t, c.terms(t).DeleteRelation(t.Context(), "r-1"))
		relations := func() []termtypes.ConceptRelation {
			t.Helper()
			list, err := c.terms(t).ListRelations(t.Context(), nil)
			require.NoError(t, err)
			return list
		}
		c.pull(t)
		assert.Empty(t, relations())
		require.NotNil(t, c.edits(t))
		assert.Len(t, c.edits(t).RelationRemoves, 1)
		ws.change(func(w *termsWorkspace) { w.relations[0].Note = "both keep the work" })
		c.pull(t)
		assert.Len(t, relations(), 1, "a colleague changed it since")
	})
	t.Run("and a relation given a note", func(t *testing.T) {
		c, _, _ := onePulledCheckout(t)
		require.NoError(t, c.terms(t).AddRelation(t.Context(), termtypes.ConceptRelation{
			ID: "r-1", SourceID: "c-save", TargetID: "c-backup", RelationType: "RELATED", Note: "mine",
		}))
		c.pull(t)
		list, err := c.terms(t).ListRelations(t.Context(), nil)
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Equal(t, "mine", list[0].Note)
	})
}

// A colleague's write reaches the checkout through the shared context first, and
// the pull of the terminology follows. The parts only one of them changed stand,
// whichever came later. Where both changed the same part the later one stands
// until somebody chooses.
func TestPullOfAConceptAColleagueChangedToo(t *testing.T) {
	theirs := func(c *termtypes.Concept) { c.Definition = "Theirs." }
	tests := []struct {
		name      string
		mine      func(c *termtypes.Concept)
		mineLater bool
		want      termtypes.Concept
		open      []string
	}{
		{
			name: "another part, mine first", mine: func(c *termtypes.Concept) { c.Domain = "office" },
			want: termtypes.Concept{Domain: "office", Definition: "Theirs."},
		},
		{
			name: "another part, mine later", mine: func(c *termtypes.Concept) { c.Domain = "office" }, mineLater: true,
			want: termtypes.Concept{Domain: "office", Definition: "Theirs."},
		},
		{
			name: "the same part, mine first", mine: func(c *termtypes.Concept) { c.Domain, c.Definition = "office", "Mine." },
			want: termtypes.Concept{Domain: "office", Definition: "Theirs."},
			open: []string{`c-save definition: "Mine." / "Theirs."`},
		},
		{
			name: "the same part, mine later", mine: func(c *termtypes.Concept) { c.Domain, c.Definition = "office", "Mine." }, mineLater: true,
			want: termtypes.Concept{Domain: "office", Definition: "Mine."},
			open: []string{`c-save definition: "Mine." / "Theirs."`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, ws, shared := onePulledCheckout(t)
			c.exchange(t, shared, true)
			other := pulledCheckout(t, c.proj.Recipe.Server.ServerURL())
			other.exchange(t, shared, true)
			if tt.mineLater {
				other.mutate(t, "c-save", theirs)
				c.later(t, other, "c-save", tt.mine)
			} else {
				c.mutate(t, "c-save", tt.mine)
				other.later(t, c, "c-save", theirs)
			}
			other.exchange(t, shared, true)
			ws.define("c-save", "Theirs.")
			c.exchange(t, shared, false)

			for range 2 {
				got := c.concepts(t)["c-save"]
				assert.Equal(t, tt.want.Domain, got.Domain)
				assert.Equal(t, tt.want.Definition, got.Definition)
				assert.Equal(t, tt.open, c.open(t))
				c.pull(t)
			}
		})
	}
}
