package commands

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// termsCheckout is one person's checkout of a connected project: an App with a
// workspace of its own, and the project's files.
type termsCheckout struct {
	app  *cli.App
	proj *bproject.Project
}

// use makes the checkout's App the one the commands run on.
func (c termsCheckout) use() { app = c.app }

// exchange pulls the project's context from the shared log and, when push is
// set, sends what this checkout recorded.
func (c termsCheckout) exchange(t *testing.T, shared workspace.Remote, push bool) {
	t.Helper()
	_, err := c.app.SyncProjectContextWith(t.Context(), c.proj.Layout.RecipePath, shared, true, push)
	require.NoError(t, err)
}

// edits is the terminology part this checkout's next push would carry.
func (c termsCheckout) edits(t *testing.T) *apiclient.TermsEdits {
	t.Helper()
	c.use()
	edits, _, err := conceptEdits(t.Context(), c.proj)
	require.NoError(t, err)
	return edits
}

// mutate edits the checkout's terms store as a person at that checkout.
func (c termsCheckout) mutate(t *testing.T, conceptID string, change func(*termtypes.Concept)) {
	t.Helper()
	editConcept(t, c.terms(t), conceptID, change)
}

// newestOp is the newest operation id the checkout's log holds.
func (c termsCheckout) newestOp(t *testing.T) string {
	t.Helper()
	ws, err := c.app.Workspace(t.Context())
	require.NoError(t, err)
	id, err := ws.NewestOpID(t.Context())
	require.NoError(t, err)
	return id
}

// terms is the checkout's terms store as a person's edit writes it.
func (c termsCheckout) terms(t *testing.T) terms.Store {
	t.Helper()
	w, err := c.app.Projector(t.Context(), c.proj.Root)
	require.NoError(t, err)
	return w.With(projector.Origin{By: "apply"}).Terms()
}

// twoTermsCheckouts returns two checkouts of one project that have both pulled
// the server's terminology and share a context log.
func twoTermsCheckouts(t *testing.T) (first, second termsCheckout, shared workspace.Remote) {
	t.Helper()
	t.Setenv("KAPI_SERVER_TOKEN", "tok")
	returnLegApp(t)
	srv := returnLegServer(t)
	shared = workspace.NewFileRemote(t.TempDir())

	open := func() termsCheckout {
		c := termsCheckout{app: &cli.App{}}
		c.app.SetWorkspaceRoot(t.TempDir())
		t.Cleanup(c.app.Shutdown)
		c.use()
		c.proj, _ = newReturnLegProject(t, srv.URL)
		_, baseline, err := conceptPull(t.Context(), c.proj, false)
		require.NoError(t, err)
		cache := bproject.LoadSyncCache(c.proj.Layout)
		cache.ConceptBaseline = baseline
		require.NoError(t, cache.Save(c.proj.Layout))
		return c
	}
	first, second = open(), open()
	first.exchange(t, shared, true)
	second.exchange(t, shared, true)
	first.exchange(t, shared, false)
	require.Nil(t, first.edits(t), "a checkout with no edits of its own sends none")
	require.Nil(t, second.edits(t))
	return first, second, shared
}

// TestPushSendsNoTermsATeammateChanged: a context read brings a teammate's
// terms into this checkout, and the push that follows does not send them as
// this person's edits.
func TestPushSendsNoTermsATeammateChanged(t *testing.T) {
	tests := []struct {
		name string
		edit func(t *testing.T, c termsCheckout)
		// arrived reports whether the edit is in a checkout's terms store.
		arrived func(held map[string]termtypes.Concept) bool
	}{
		{
			name: "adds a concept",
			edit: func(t *testing.T, c termsCheckout) {
				require.NoError(t, c.terms(t).AddConcept(t.Context(), termtypes.Concept{
					ID: "c-added", Definition: "Added by a teammate.",
					Terms: []termtypes.Term{{Text: "widget", Locale: "en", Status: model.TermProposed}},
				}))
			},
			arrived: func(held map[string]termtypes.Concept) bool { _, ok := held["c-added"]; return ok },
		},
		{
			name: "changes a definition",
			edit: func(t *testing.T, c termsCheckout) {
				c.mutate(t, "c-draft", func(con *termtypes.Concept) { con.Definition = "Reworded by a teammate." })
			},
			arrived: func(held map[string]termtypes.Concept) bool {
				return held["c-draft"].Definition == "Reworded by a teammate."
			},
		},
		{
			name: "adds a term to a concept",
			edit: func(t *testing.T, c termsCheckout) {
				c.mutate(t, "c-draft", func(con *termtypes.Concept) {
					con.Terms = append(con.Terms, termtypes.Term{Text: "jotter", Locale: "en", Status: model.TermProposed})
				})
			},
			arrived: func(held map[string]termtypes.Concept) bool { return len(held["c-draft"].Terms) == 2 },
		},
		{
			name: "forbids a term",
			edit: func(t *testing.T, c termsCheckout) {
				c.mutate(t, "c-draft", func(con *termtypes.Concept) { con.Terms[0].Status = model.TermForbidden })
			},
			arrived: func(held map[string]termtypes.Concept) bool {
				return held["c-draft"].Terms[0].Status == model.TermForbidden
			},
		},
		{
			name: "removes a concept",
			edit: func(t *testing.T, c termsCheckout) {
				require.NoError(t, c.terms(t).DeleteConcept(t.Context(), "c-draft"))
			},
			arrived: func(held map[string]termtypes.Concept) bool { _, ok := held["c-draft"]; return !ok },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			first, second, shared := twoTermsCheckouts(t)
			first.use()
			tt.edit(t, first)
			require.NotNil(t, first.edits(t), "the person who made the edit sends it")
			first.exchange(t, shared, true)

			second.exchange(t, shared, false)
			require.True(t, tt.arrived(second.concepts(t)), "the teammate's edit reaches this checkout")
			assert.Nil(t, second.edits(t), "and is not sent again as this person's")
		})
	}
}

// open names each version somebody has to choose, as "id field: yours / theirs".
func (c termsCheckout) open(t *testing.T) []string {
	t.Helper()
	conflicts, err := c.app.ContextConflicts(t.Context(), c.proj.Root)
	require.NoError(t, err)
	var out []string
	for _, x := range conflicts {
		for _, f := range x.Fields {
			out = append(out, fmt.Sprintf("%s %s: %s / %s", x.ID, f.Field, f.Yours.Value, f.Theirs.Value))
		}
	}
	return out
}

// choose settles the one conflict the checkout holds, as a person does.
func (c termsCheckout) choose(t *testing.T, side string) {
	t.Helper()
	conflicts, err := c.app.ContextConflicts(t.Context(), c.proj.Root)
	require.NoError(t, err)
	require.Len(t, conflicts, 1)
	entry := conflicts[0].Fields[0].Yours.Entry
	if side == connector.SideTheirs {
		entry = conflicts[0].Fields[0].Theirs.Entry
	}
	settled, err := c.app.DecideContextReview(t.Context(), host.ContextReviewRequest{
		Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: "Ada"}, Project: c.proj.Layout.RecipePath, Choose: workspace.ShortOpID(entry),
	})
	require.NoError(t, err)
	require.Len(t, settled.Settled, 1)
	assert.Equal(t, side, settled.Settled[0].Side)
}

// later makes an edit at c that comes after everything other wrote in log
// order. Operation ids order by a millisecond clock that each log moves forward
// on its own, so c writes until it has passed the other log.
func (c termsCheckout) later(t *testing.T, other termsCheckout, conceptID string, edit func(*termtypes.Concept)) {
	t.Helper()
	for c.newestOp(t) <= other.newestOp(t) {
		c.mutate(t, conceptID, func(con *termtypes.Concept) { con.Properties = map[string]string{"draft": "1"} })
		c.mutate(t, conceptID, func(con *termtypes.Concept) { con.Properties = nil })
	}
	c.mutate(t, conceptID, edit)
}

// Two people change one field without seeing each other's change. The later
// version stands in the terms, the push is refused with both, and it goes once
// a person has chosen.
func TestPushWaitsForAChoice(t *testing.T) {
	define := func(text string) func(*termtypes.Concept) {
		return func(c *termtypes.Concept) { c.Definition = text }
	}
	tests := []struct {
		name string
		// mineLater says which version is the later one.
		mineLater bool
		stands    string
	}{
		{name: "the local change is later", mineLater: true, stands: "Mine."},
		{name: "the teammate's change is later", stands: "Theirs."},
	}
	for _, tt := range tests {
		for _, side := range []string{connector.SideYours, connector.SideTheirs} {
			t.Run(tt.name+", "+side, func(t *testing.T) {
				first, second, shared := twoTermsCheckouts(t)
				if tt.mineLater {
					first.mutate(t, "c-draft", define("Theirs."))
					second.later(t, first, "c-draft", define("Mine."))
				} else {
					second.mutate(t, "c-draft", define("Mine."))
					first.later(t, second, "c-draft", define("Theirs."))
				}
				first.exchange(t, shared, true)
				second.exchange(t, shared, false)

				assert.Equal(t, []string{`c-draft definition: "Mine." / "Theirs."`}, second.open(t))
				assert.Equal(t, tt.stands, second.concepts(t)["c-draft"].Definition)
				second.use()
				var both *connector.BothChangedError
				require.ErrorAs(t, second.app.RefuseOpenChoices(t.Context(), second.proj.Root), &both)
				require.Len(t, both.Conflicts, 1)
				assert.Equal(t, "scratchpad", both.Conflicts[0].Name)

				second.choose(t, side)
				require.NoError(t, second.app.RefuseOpenChoices(t.Context(), second.proj.Root))
				want := "Theirs."
				if side == connector.SideYours {
					want = "Mine."
				}
				assert.Equal(t, want, second.concepts(t)["c-draft"].Definition)
				edits := second.edits(t)
				if side == connector.SideTheirs {
					assert.Nil(t, edits, "the teammate's version is not sent as this person's")
				} else {
					require.NotNil(t, edits)
					require.Len(t, edits.Updates, 1)
					assert.Equal(t, "Mine.", edits.Updates[0].Concept.Definition)
				}

				second.exchange(t, shared, true)
				first.exchange(t, shared, false)
				assert.Empty(t, first.open(t), "nobody is asked the same question again")
				assert.Equal(t, want, first.concepts(t)["c-draft"].Definition)
			})
		}
	}

	t.Run("a change the teammate had read is no question", func(t *testing.T) {
		first, second, shared := twoTermsCheckouts(t)
		second.mutate(t, "c-draft", define("Mine."))
		second.exchange(t, shared, true)
		first.exchange(t, shared, false)
		first.mutate(t, "c-draft", define("Theirs, after reading mine."))
		first.exchange(t, shared, true)
		second.exchange(t, shared, false)
		assert.Empty(t, second.open(t))
	})

	t.Run("a local edit to another concept is still sent", func(t *testing.T) {
		first, second, shared := twoTermsCheckouts(t)
		first.mutate(t, "c-draft", define("Theirs."))
		first.exchange(t, shared, true)
		require.NoError(t, second.terms(t).AddConcept(t.Context(), termtypes.Concept{
			ID: "c-own", Terms: []termtypes.Term{{Text: "gadget", Locale: "en", Status: model.TermProposed}},
		}))
		second.exchange(t, shared, false)
		assert.Empty(t, second.open(t))
		edits := second.edits(t)
		require.NotNil(t, edits)
		assert.Empty(t, edits.Updates)
		require.Len(t, edits.Creates, 1)
		assert.Equal(t, "gadget", edits.Creates[0].Terms[0].Text)
	})
}

// TestTermsPulledFromTheServerAreNewerThanAnArrival: after the terms are
// pulled from the server, an earlier write from a teammate no longer counts
// as what the server holds.
func TestTermsPulledFromTheServerAreNewerThanAnArrival(t *testing.T) {
	first, second, shared := twoTermsCheckouts(t)
	first.mutate(t, "c-draft", func(c *termtypes.Concept) { c.Definition = "Reworded by a teammate." })
	first.exchange(t, shared, true)
	second.exchange(t, shared, false)

	second.use()
	_, baseline, err := conceptPull(t.Context(), second.proj, false)
	require.NoError(t, err)
	merged, err := baselineWithArrivals(t.Context(), second.proj, baseline)
	require.NoError(t, err)
	assert.Equal(t, baseline.Concepts["c-draft"], merged.Concepts["c-draft"])
	cache := bproject.LoadSyncCache(second.proj.Layout)
	cache.ConceptBaseline = baseline
	require.NoError(t, cache.Save(second.proj.Layout))
	assert.Nil(t, second.edits(t))
}

// concepts reads the checkout's terms store by concept ID.
func (c termsCheckout) concepts(t *testing.T) map[string]termtypes.Concept {
	t.Helper()
	c.use()
	tb, err := projectTerms(t.Context(), c.proj)
	require.NoError(t, err)
	list, err := tb.Concepts(t.Context())
	require.NoError(t, err)
	held := make(map[string]termtypes.Concept, len(list))
	for _, con := range list {
		held[con.ID] = con
	}
	return held
}
