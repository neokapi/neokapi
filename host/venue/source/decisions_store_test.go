package source

import (
	"context"
	"testing"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordPulled records decisions the venue sent under the checkout's own keys.
func (c *Connector) recordPulled(ctx context.Context, decisions []venue.UnitDecision) (recorded, skipped int, err error) {
	return c.recordPulledDecisions(ctx, keyedPull{decisions: decisions})
}

// newDecisionsConnector scaffolds a bare project and a local connector bound to
// the given App, which is what reaches its store.
//
// The project is named after its directory, and every t.TempDir() ends in the
// same "001", so every project these tests build has one name. The decision
// ledger lives in the workspace, keyed by that name, so without a data root of
// its own each test would read the decisions an earlier test (or an earlier
// -count run) recorded.
func newDecisionsConnector(t *testing.T, a *host.App) *Connector {
	t.Helper()
	devenvtest.DataRoot(t)
	proj, err := bproject.InitProject(t.Context(), t.TempDir(), &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en"},
	})
	require.NoError(t, err)
	return mustLocalConnector(t, a, proj, registry.NewFormatRegistry())
}

// Staging a pulled decision writes through the App's handle — the same one every
// other caller under that App holds. Not a second opener: the working set is a
// schema of the project's one store, so a connector that opened its own would be
// a second connection pool on the file, and the in-process write gate could no
// longer order a pull's staging against whatever else is writing.
func TestStagePulledDecisions_WritesThroughTheAppsHandle(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c := newDecisionsConnector(t, a)

	staged, _, err := c.recordPulled(t.Context(), []venue.UnitDecision{{
		ItemName:    "locales/en.json",
		Unit:        "greeting",
		Variant:     "fr",
		Status:      string(model.TargetStatusEstablished),
		ReviewState: "approved",
		Updated:     "2026-08-05T10:00:00Z",
	}})
	require.NoError(t, err)
	assert.Equal(t, 1, staged)

	// The decision is readable through the App's own accessor, which proves both
	// reached one store rather than two.
	st, err := a.OpenProjectState(t.Context(), c.project.Root)
	require.NoError(t, err)
	us, found := st.Get(t.Context(), state.Key{Scope: reconcile.DocumentKeyFor("locales/en.json"), Unit: "greeting", Variant: model.Variant("fr")})
	require.True(t, found)
	assert.Equal(t, "approved", us.Decision.ReviewState)
	assert.Equal(t, reconcile.DocumentKeyFor("locales/en.json"), us.Scope, "filed under the document's key")
}

// A newer local record wins: staging reconciles by the Updated stamp rather than
// overwriting whatever it finds.
func TestStagePulledDecisions_LeavesANewerLocalRecord(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c := newDecisionsConnector(t, a)

	st, err := a.OpenProjectState(t.Context(), c.project.Root)
	require.NoError(t, err)
	require.NoError(t, st.Put(t.Context(), state.UnitState{
		Unit:     "greeting",
		Variant:  model.Variant("fr"),
		Decision: state.Decision{ReviewState: "rejected"},
		Updated:  "2026-08-05T12:00:00Z",
	}))

	staged, _, err := c.recordPulled(t.Context(), []venue.UnitDecision{{
		Unit:        "greeting",
		Variant:     "fr",
		ReviewState: "approved",
		Updated:     "2026-08-05T10:00:00Z",
	}})
	require.NoError(t, err)
	assert.Zero(t, staged, "an older server record must not replace a newer local one")

	us, found := st.Get(t.Context(), state.Key{Unit: "greeting", Variant: model.Variant("fr")})
	require.True(t, found)
	assert.Equal(t, "rejected", us.Decision.ReviewState)
}

// The venue may find out which translation a stored decision judged. The record
// has the time it had, and completes the one this checkout holds. A decision
// made here at that time, or one that says which translation it is about, stays.
func TestStagePulledDecisions_CompletesARecordThatNamesNoTranslation(t *testing.T) {
	const at, revision = "2026-08-05T10:00:00Z", "r:1111111111111111"
	held := venue.UnitDecision{
		Unit: "greeting", Variant: "fr", Status: string(model.TargetStatusEstablished), ReviewState: "approved", Updated: at,
	}
	for name, c := range map[string]struct {
		pulled func(*venue.UnitDecision)
		want   string
	}{
		"named by the venue":        {func(d *venue.UnitDecision) { d.Revision = revision }, revision},
		"in fractions of a second":  {func(d *venue.UnitDecision) { d.Revision, d.Updated = revision, "2026-08-05T10:00:00.000Z" }, revision},
		"still unnamed":             {func(*venue.UnitDecision) {}, ""},
		"a rejection":               {func(d *venue.UnitDecision) { d.Revision, d.ReviewState = revision, "rejected" }, ""},
		"an approval taken back":    {func(d *venue.UnitDecision) { d.Revision, d.Status = revision, string(model.TargetStatusTranslated) }, ""},
		"an earlier one of the two": {func(d *venue.UnitDecision) { d.Revision, d.Updated = revision, "2026-08-05T09:00:00Z" }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			a := &host.App{}
			defer a.Shutdown()
			conn := newDecisionsConnector(t, a)
			pull := func(d venue.UnitDecision) int {
				t.Helper()
				staged, _, err := conn.recordPulled(t.Context(), []venue.UnitDecision{d})
				require.NoError(t, err)
				return staged
			}
			require.Equal(t, 1, pull(held))
			d := held
			c.pulled(&d)
			staged := pull(d)
			st, err := a.OpenProjectState(t.Context(), conn.project.Root)
			require.NoError(t, err)
			got, found := st.Get(t.Context(), state.Key{Unit: "greeting", Variant: model.Variant("fr")})
			require.True(t, found)
			assert.Equal(t, c.want, got.Revision)
			assert.Equal(t, "approved", got.Decision.ReviewState)
			assert.Equal(t, c.want != "", staged == 1)

			d.Revision = "r:2222222222222222"
			if c.want != "" {
				assert.Zero(t, pull(d), "it names one now")
			}
		})
	}
}

// A decision whose variant cannot be read is counted, not dropped in silence.
// The pull that carries it goes on to advance the stream cursor, and the
// server's ledger is forward-only — so a record skipped here is never offered
// again, and someone's review and the attribution on it are gone with nothing
// anywhere saying so.
func TestStagePulledDecisions_CountsUnreadableVariants(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c := newDecisionsConnector(t, a)

	staged, skipped, err := c.recordPulled(t.Context(), []venue.UnitDecision{
		{Unit: "greeting", Variant: "fr", ReviewState: "approved", Updated: "2026-08-05T10:00:00Z"},
		{Unit: "farewell", Variant: "", ReviewState: "approved", Updated: "2026-08-05T10:00:00Z"},
		{Unit: "welcome", Variant: ";;;not a variant", ReviewState: "approved", Updated: "2026-08-05T10:00:00Z"},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, staged)
	assert.Equal(t, 2, skipped, "the records that could not be read are reported, not silently dropped")
}

// A connector built without an App cannot reach the project store, and says so
// rather than silently staging nothing — the failure mode a nil-tolerant lookup
// would have hidden.
func TestStagePulledDecisions_WithoutAnAppIsAnError(t *testing.T) {
	c := newDecisionsConnector(t, nil)
	_, _, err := c.recordPulled(t.Context(), []venue.UnitDecision{{
		Unit: "greeting", Variant: "fr", ReviewState: "approved",
	}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no host app")
}

// TestDecisions_CarryTheGoverningContextBothWays: the fingerprint of the
// context a decision was made under travels with it, so the venue's ledger says
// what the project's record says and a pull brings it back to a checkout that
// never recorded it.
func TestDecisions_CarryTheGoverningContextBothWays(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c := newDecisionsConnector(t, a)

	// Down: a pulled decision lands on the row with its fingerprint.
	staged, _, err := c.recordPulled(t.Context(), []venue.UnitDecision{{
		ItemName:             "locales/en.json",
		Unit:                 "greeting",
		Variant:              "fr",
		Status:               string(model.TargetStatusEstablished),
		ReviewState:          "approved",
		GoverningFingerprint: "fp-venue",
		Updated:              "2026-08-05T10:00:00Z",
	}})
	require.NoError(t, err)
	require.Equal(t, 1, staged)
	st, err := a.OpenProjectState(t.Context(), c.project.Root)
	require.NoError(t, err)
	us, found := st.Get(t.Context(), state.Key{Scope: reconcile.DocumentKeyFor("locales/en.json"), Unit: "greeting", Variant: model.Variant("fr")})
	require.True(t, found)
	assert.Equal(t, "fp-venue", us.GoverningFingerprint)

	// Up: a record read in from the committed shards maps the field onto the
	// wire, beside the one the pull brought in.
	require.NoError(t, state.WriteCommitted(c.project.Layout.Export().UnitStateDir(), []state.UnitState{{
		Scope: "locales/en.json", Unit: "farewell", Variant: model.Variant("fr"),
		Status: model.TargetStatusEstablished, Decision: state.Decision{ReviewState: "approved"},
		GoverningFingerprint: "fp-local", Updated: "2026-08-05T11:00:00Z",
	}}))
	out, err := c.projectDecisions(t.Context())
	require.NoError(t, err)
	sent := map[string]string{}
	for _, d := range out {
		sent[d.Unit] = d.GoverningFingerprint
	}
	assert.Equal(t, map[string]string{"farewell": "fp-local", "greeting": "fp-venue"}, sent,
		"a push carries every decision this checkout holds, with the context each was made under")
}

// TestDecisions_ARejectionCarriesTheApprovedBasis: only an approval re-stamps a
// unit's basis, so a rejection travels with the basis revision and the
// governing fingerprint the last approval bound, and the venue's ledger grades
// the unit exactly as the project's record does.
func TestDecisions_ARejectionCarriesTheApprovedBasis(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c := newDecisionsConnector(t, a)

	require.NoError(t, state.WriteCommitted(c.project.Layout.Export().UnitStateDir(), []state.UnitState{{
		Scope: "locales/en.json", Unit: "greeting", Variant: model.Variant("fr"),
		Status: model.TargetStatusDraft, Decision: state.Decision{ReviewState: "rejected"},
		GoverningFingerprint: "fp-approved",
		Revision:             "r:2222222222222222", Basis: "r:1111111111111111",
		Updated: "2026-08-05T12:00:00Z",
	}}))

	out, err := c.projectDecisions(t.Context())
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, "rejected", out[0].ReviewState)
	assert.Equal(t, "r:1111111111111111", out[0].Basis,
		"the basis the last approval bound travels with the rejection")
	assert.Equal(t, "fp-approved", out[0].GoverningFingerprint)
	assert.Equal(t, "r:2222222222222222", out[0].Revision,
		"the translation it turned down is the rejection's own")

	// And back down onto a checkout that recorded none of it.
	out[0].Updated = "2026-08-05T13:00:00Z"
	staged, _, err := c.recordPulled(t.Context(), out)
	require.NoError(t, err)
	require.Equal(t, 1, staged)
	st, err := a.OpenProjectState(t.Context(), c.project.Root)
	require.NoError(t, err)
	us, found := st.Get(t.Context(), state.Key{Scope: reconcile.DocumentKeyFor("locales/en.json"), Unit: "greeting", Variant: model.Variant("fr")})
	require.True(t, found)
	assert.Equal(t, "fp-approved", us.GoverningFingerprint)
	assert.Equal(t, "r:2222222222222222", us.Revision, "a pulled decision keeps the pairing it was made on")
	assert.Equal(t, "r:1111111111111111", us.Basis)
}

// A pull brings the venue's decisions, not its records of what it produced:
// a translation the venue drafted, with the source it was made from, decides
// nothing, and the project's ledger holds decisions only. The translation
// arrives as content, and the pull's write of it is in the block history.
func TestPulledDecisions_LeaveOutRecordsOfWhatWasProduced(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c := newDecisionsConnector(t, a)

	recorded, skipped, err := c.recordPulled(t.Context(), []venue.UnitDecision{
		{Unit: "greeting", Variant: "fr", Status: "established", ReviewState: "approved",
			Revision: "r:t-1", Basis: "r:s-1", Updated: "2026-08-05T10:00:00Z"},
		{Unit: "farewell", Variant: "fr", Status: "translated",
			Revision: "r:t-2", Basis: "r:s-2", Updated: "2026-08-05T10:00:00Z"},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, recorded)
	assert.Zero(t, skipped, "a record of what was produced is not an unreadable one")

	st, err := a.OpenProjectState(t.Context(), c.project.Root)
	require.NoError(t, err)
	all, err := st.All(t.Context())
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "greeting", all[0].Unit)
}
