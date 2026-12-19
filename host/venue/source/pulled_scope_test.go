package source

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// translatedProject is a project with one catalog translated into French, and
// a connector on it.
func translatedProject(t *testing.T, a *host.App) *Connector {
	t.Helper()
	devenvtest.DataRoot(t)
	root := t.TempDir()
	proj, err := bproject.InitProject(t.Context(), root, &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []coreproj.Collection{{Base: "locales", Content: []coreproj.ContentItem{{
			Path: "en.json", Format: &coreproj.FormatSpec{Name: "json"}, Target: "{lang}.json",
		}}}},
	})
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "locales"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "locales", "en.json"), []byte(`{"greeting":"Hello"}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "locales", "fr.json"), []byte(`{"greeting":"Bonjour"}`), 0o644))
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	return mustLocalConnector(t, a, proj, reg)
}

// decideFrench records a person's decision on the French greeting through the
// change service, as `kapi apply` does, and returns what the service did.
func decideFrench(t *testing.T, c *Connector, outcome change.Outcome) change.OpStatus {
	t.Helper()
	ctx := t.Context()
	svc, err := c.app.ChangeService(ctx, host.ChangeServiceOptions{Project: c.project.RecipePath(), SourceLocale: "en"})
	require.NoError(t, err)
	fr := model.EditionKey{Locale: "fr"}
	var read change.BlockRead
	_, err = svc.ReadEach(ctx, change.ReadRequest{Doc: "locales/en.json", Editions: []model.EditionKey{fr}},
		func(_ *model.Block, r change.BlockRead) error {
			if r.Ref.Block == "greeting" {
				read = r
			}
			return nil
		})
	require.NoError(t, err)
	require.NotEmpty(t, read.Editions["fr"].Rev)
	at := read.Ref
	at.Edition = fr
	res, err := svc.Apply(ctx, change.Set{Ops: []change.Op{{
		Kind: change.KindDecide, At: at, IfMatch: read.Editions["fr"].Rev,
		Body: &change.Decide{Outcome: outcome},
	}}}, change.Actor{Kind: change.ActorPerson})
	require.NoError(t, err)
	require.Len(t, res.Ops, 1)
	return res.Ops[0].Status
}

// frenchRecords is every record the project holds for the French greeting.
func frenchRecords(t *testing.T, c *Connector) []state.UnitState {
	t.Helper()
	st, err := c.workingStore(t.Context())
	require.NoError(t, err)
	all, err := st.All(t.Context())
	require.NoError(t, err)
	var out []state.UnitState
	for _, u := range all {
		if u.Unit == "greeting" && u.Variant == (model.EditionKey{Locale: "fr"}) {
			out = append(out, u)
		}
	}
	return out
}

// pulledRejection is the venue's rejection of the translation the project
// approved, given after the approval.
func pulledRejection(approved state.UnitState) venue.UnitDecision {
	return venue.UnitDecision{
		ItemName: "locales/en.json", Unit: "greeting", Variant: "fr",
		Status: string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected,
		Revision: approved.Revision, Basis: approved.Basis,
		DecidedBy: "reviewer@example.com", DecidedAt: "2099-01-01T10:00:00.123456Z",
		Updated: "2099-01-01T10:00:00.123456Z",
	}
}

// A rejection pulled after an approval made here replaces it, so the project
// holds one record for the unit, and approving again is a change.
func TestPulledDecision_ReplacesTheRecordMadeHere(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c := translatedProject(t, a)
	require.Equal(t, change.OpApplied, decideFrench(t, c, change.OutcomeEstablish))
	approved := frenchRecords(t, c)
	require.Len(t, approved, 1)

	_, _, err := c.recordPulledDecisions(t.Context(), []venue.UnitDecision{pulledRejection(approved[0])})
	require.NoError(t, err)

	held := frenchRecords(t, c)
	require.Len(t, held, 1, "one record for the unit")
	assert.Equal(t, approved[0].Scope, held[0].Scope, "filed under the document's key")
	assert.Equal(t, venue.ReviewStateRejected, held[0].Decision.ReviewState)
	assert.Equal(t, change.OpApplied, decideFrench(t, c, change.OutcomeEstablish),
		"approving the rejected translation again is a change")
}

// A checkout an earlier pull left with the venue's record under the path and
// its own under the key settles on the later of the two at the next pull.
func TestPulledDecision_AnEarlierPullsRecordUnderThePathMoves(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c := translatedProject(t, a)
	require.Equal(t, change.OpApplied, decideFrench(t, c, change.OutcomeEstablish))
	approved := frenchRecords(t, c)
	require.Len(t, approved, 1)
	require.True(t, reconcile.IsDocumentKey(approved[0].Scope))

	st, err := c.workingStore(t.Context())
	require.NoError(t, err)
	rejection := pulledRejection(approved[0])
	legacy := state.UnitState{
		Scope: "locales/en.json", Unit: "greeting", Variant: model.EditionKey{Locale: "fr"},
		Status: model.TargetStatusDraft, Revision: rejection.Revision, Basis: rejection.Basis,
		Decision: state.Decision{ReviewState: venue.ReviewStateRejected, By: rejection.DecidedBy, At: rejection.DecidedAt},
		Updated:  rejection.Updated,
	}
	require.NoError(t, st.RecordEntry(t.Context(), legacy, rejection.DecidedBy, state.OriginVenue))
	require.Len(t, frenchRecords(t, c), 2, "the checkout holds both, as an earlier pull left it")

	_, _, err = c.recordPulledDecisions(t.Context(), nil)
	require.NoError(t, err)

	held := frenchRecords(t, c)
	require.Len(t, held, 1)
	assert.Equal(t, approved[0].Scope, held[0].Scope)
	assert.Equal(t, venue.ReviewStateRejected, held[0].Decision.ReviewState, "the later record stays")
	assert.Equal(t, change.OpApplied, decideFrench(t, c, change.OutcomeEstablish))
}

// A record under the path older than the one under the key leaves, and the
// key's record stays.
func TestPulledDecision_AnOlderRecordUnderThePathLeaves(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c := translatedProject(t, a)
	require.Equal(t, change.OpApplied, decideFrench(t, c, change.OutcomeEstablish))
	approved := frenchRecords(t, c)
	require.Len(t, approved, 1)

	st, err := c.workingStore(t.Context())
	require.NoError(t, err)
	older := approved[0]
	older.Scope = "locales/en.json"
	older.Status = model.TargetStatusDraft
	older.Decision = state.Decision{ReviewState: venue.ReviewStateRejected, By: "reviewer@example.com", At: "2000-01-01T00:00:00Z"}
	older.Updated = "2000-01-01T00:00:00Z"
	older.ContentHash, older.TargetHash = "", ""
	require.NoError(t, st.RecordEntry(t.Context(), older, "reviewer@example.com", state.OriginVenue))

	_, _, err = c.recordPulledDecisions(t.Context(), nil)
	require.NoError(t, err)

	held := frenchRecords(t, c)
	require.Len(t, held, 1)
	assert.Equal(t, venue.ReviewStateApproved, held[0].Decision.ReviewState)
	assert.Equal(t, change.OpUnchanged, decideFrench(t, c, change.OutcomeEstablish))
}
