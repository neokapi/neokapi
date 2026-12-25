package source

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

const (
	pulledAt = "2026-12-01T10:00:00.000000Z"
	pushedAt = "2026-12-02T10:00:00.000000Z"
)

func approvedGreeting() state.UnitState {
	return state.UnitState{
		Scope: "locales/en.json", Unit: "greeting", Variant: model.Variant(model.LocaleID("fr")),
		Status: model.TargetStatusEstablished, Revision: "r:target", Basis: "r:source-greeting",
		Decision: state.Decision{ReviewState: venue.ReviewStateApproved, By: "me@example.com", At: "2026-09-14T10:00:00Z"},
		Updated:  "2026-09-14T10:00:00Z",
	}
}

// sentTime is the verdict time a push names beside the record of "greeting".
func sentTime(t *testing.T, c *Connector) string {
	t.Helper()
	sent, err := c.projectDecisions(t.Context())
	require.NoError(t, err)
	require.Len(t, sent, 1)
	require.NoError(t, c.attachVerdictTimes(t.Context(), sent))
	return sent[0].VerdictAt
}

// A push names the verdict time a pull reported for each record, and a pull
// that reports a new time for the same verdict replaces it.
func TestVerdictTimes_APushNamesThePulledTime(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c, _ := committedProject(t, a, approvedGreeting())
	assert.Empty(t, sentTime(t, c), "a record no pull reported goes without a time")

	pulled := venue.UnitDecision{ItemName: "locales/en.json", Unit: "greeting", Variant: "fr",
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
		Revision: "r:target", Basis: "r:source-greeting", VerdictAt: pulledAt}
	require.NoError(t, c.recordVerdictTimes(t.Context(), []venue.UnitDecision{pulled}))
	assert.Equal(t, pulledAt, sentTime(t, c))

	pulled.VerdictAt = pushedAt
	require.NoError(t, c.recordVerdictTimes(t.Context(), []venue.UnitDecision{pulled}))
	assert.Equal(t, pushedAt, sentTime(t, c))
}

// The times a push reports replace the ones the checkout read before it. A
// push the venue did not confirm, or whose times were cut short, leaves the
// records it carried without a time.
func TestVerdictTimes_APushReportsTheTimesItWrote(t *testing.T) {
	record := venue.UnitDecision{ItemName: "locales/en.json", Unit: "greeting", Variant: "fr", VerdictAt: pulledAt}
	for name, tc := range map[string]struct {
		report  *venue.PushGovernance
		applied bool
		want    string
	}{
		"applied, with the time": {
			report:  &venue.PushGovernance{Verdicts: []venue.VerdictTime{{ItemName: "locales/en.json", Unit: "greeting", Variant: "fr", VerdictAt: pushedAt}}},
			applied: true, want: pushedAt,
		},
		"applied, record not written": {applied: true, want: pulledAt},
		"not confirmed":               {want: ""},
		"times cut short":             {report: &venue.PushGovernance{VerdictsTruncated: true}, applied: true, want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			a := &host.App{}
			defer a.Shutdown()
			c, _ := committedProject(t, a, approvedGreeting())
			require.NoError(t, c.recordVerdictTimes(t.Context(), []venue.UnitDecision{record}))
			require.NoError(t, c.recordPushedVerdictTimes(t.Context(), []venue.UnitDecision{record}, tc.report, tc.applied))
			assert.Equal(t, tc.want, sentTime(t, c))
		})
	}
}

// A verdict the venue refused for a newer one becomes the venue's record, with
// the venue's time for it, so the next push neither sends the old verdict nor
// names a time the venue no longer holds.
func TestRetireRefusedVerdicts_NewerVerdict(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c, _ := committedProject(t, a, approvedGreeting())

	rejection := venue.UnitDecision{
		ItemName: "locales/en.json", Unit: "greeting", Variant: "fr",
		Status: string(model.TargetStatusTranslated), ReviewState: venue.ReviewStateRejected,
		Revision: "r:target", Basis: "r:source-greeting",
		DecidedBy: "reviewer@example.com", DecidedAt: "2026-12-02T09:00:00Z",
		Updated: "2026-12-02T09:00:00Z", VerdictAt: pushedAt,
	}
	retired, err := c.retireRefusedVerdicts(t.Context(), &venue.PushGovernance{
		Refusals: []venue.DecisionRefusal{{Locale: "fr", Kind: venue.VerdictApproval, Reason: venue.RefusedNewerVerdict, Count: 1}},
		Units: []venue.RefusedUnit{{ItemName: "locales/en.json", Unit: "greeting", Variant: "fr",
			Reason: venue.RefusedNewerVerdict, Held: &rejection}},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, retired)

	after, err := c.projectDecisions(t.Context())
	require.NoError(t, err)
	assert.Equal(t, venue.DecisionsComponent([]venue.UnitDecision{rejection}), venue.DecisionsComponent(after))
	assert.Equal(t, pushedAt, sentTime(t, c))
}

// A copy of a decision made on another text with the same words goes from the
// project's record. The text gets the verdict the venue holds on it, or none,
// and the next push sends nothing more about it.
func TestRetireRefusedVerdicts_ADecisionMadeOnAnotherText(t *testing.T) {
	own := venue.UnitDecision{
		ItemName: "locales/en.json", Unit: "greeting", Variant: "fr",
		Status: string(model.TargetStatusTranslated), ReviewState: venue.ReviewStateRejected,
		Revision: "r:target", Basis: "r:source-greeting",
		DecidedBy: "reviewer@example.com", DecidedAt: "2026-12-02T09:00:00Z",
		Updated: "2026-12-02T09:00:00Z", VerdictAt: pushedAt,
	}
	source := state.UnitState{
		Scope: "locales/en.json", Unit: "greeting", Variant: model.Variant(model.LocaleID("en")),
		SourceStatus: model.SourceStatusEstablished, Status: model.TargetStatusEstablished, Basis: "r:source-greeting",
		Decision: state.Decision{ReviewState: venue.ReviewStateApproved, By: "me@example.com", At: "2026-09-14T10:00:00Z"},
		Updated:  "2026-09-14T10:00:00Z",
	}
	for name, tc := range map[string]struct {
		record state.UnitState
		held   *venue.UnitDecision
		want   []venue.UnitDecision
	}{
		"the venue holds none":            {record: approvedGreeting()},
		"the venue holds a verdict of it": {record: approvedGreeting(), held: &own, want: []venue.UnitDecision{own}},
		"an approval of the source":       {record: source},
	} {
		t.Run(name, func(t *testing.T) {
			a := &host.App{}
			defer a.Shutdown()
			c, _ := committedProject(t, a, tc.record)
			variant := string(tc.record.Variant.Locale)
			retired, err := c.retireRefusedVerdicts(t.Context(), &venue.PushGovernance{
				Refusals: []venue.DecisionRefusal{{Locale: variant, Kind: venue.VerdictApproval, Reason: venue.RefusedRepeatedVerdict, Count: 1}},
				Units: []venue.RefusedUnit{{ItemName: "locales/en.json", Unit: "greeting", Variant: variant,
					Reason: venue.RefusedRepeatedVerdict, Held: tc.held}},
			})
			require.NoError(t, err)
			assert.Equal(t, 1, retired)
			after, err := c.projectDecisions(t.Context())
			require.NoError(t, err)
			assert.Equal(t, venue.DecisionsComponent(tc.want), venue.DecisionsComponent(after))
		})
	}
}

// A project can hold two records for one unit: one an earlier release's pull
// filed under the document's path, and one decided here under the document's
// key. A pull settles them on one (state.WorkStore.RekeyAddresses), and a push
// made before that pull sends the newer of the two, so the record hash it
// compares with the venue's says what the newer one says.
func TestNewestPerUnit_APushSendsTheDecisionMadeAfterThePull(t *testing.T) {
	devenvtest.DataRoot(t)
	root := t.TempDir()
	proj, err := bproject.InitProject(t.Context(), root, &bproject.Recipe{
		Defaults:    coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []coreproj.Collection{{Path: "locales/en.json", Format: &coreproj.FormatSpec{Name: "json"}}},
	})
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "locales"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "locales", "en.json"), []byte(`{"greeting":"Hello"}`), 0o644))
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	a := &host.App{}
	defer a.Shutdown()
	c := mustLocalConnector(t, a, proj, reg)

	approval := approvedGreeting()
	approval.Scope = reconcile.DocumentKeyFor("locales/en.json")
	approval.Decision.At, approval.Updated = "2026-12-03T10:00:00Z", "2026-12-03T10:00:00Z"
	st, err := a.OpenProjectState(t.Context(), root)
	require.NoError(t, err)
	require.NoError(t, st.Put(t.Context(), approval))

	rejection := venue.UnitDecision{
		ItemName: "locales/en.json", Unit: "greeting", Variant: "fr",
		Status: string(model.TargetStatusTranslated), ReviewState: venue.ReviewStateRejected,
		Revision: "r:target", Basis: "r:source-greeting",
		DecidedBy: "reviewer@example.com", DecidedAt: "2026-12-02T09:00:00.123456Z",
		Updated: "2026-12-02T09:00:00.123456Z",
	}
	pulled := approvedGreeting()
	pulled.Status = model.TargetStatusTranslated
	pulled.Decision = state.Decision{ReviewState: venue.ReviewStateRejected, By: rejection.DecidedBy, At: rejection.DecidedAt}
	pulled.Updated = rejection.Updated
	require.NoError(t, st.Put(t.Context(), pulled))

	both, err := c.projectDecisions(t.Context())
	require.NoError(t, err)
	require.Len(t, both, 2, "the project holds the pulled record and the one decided here")

	sent := newestPerUnit(both)
	require.Len(t, sent, 1)
	assert.Equal(t, venue.ReviewStateApproved, sent[0].ReviewState)
	assert.NotEqual(t, venue.DecisionsComponent([]venue.UnitDecision{rejection}), venue.DecisionRecordsHash(sent),
		"the hash says what the newer record says, not what the venue already holds")
}

func TestNewestPerUnit_ComparesRecordTimesAsInstants(t *testing.T) {
	older := venue.UnitDecision{ItemName: "a", Unit: "u", Variant: "fr", ReviewState: venue.ReviewStateRejected, Updated: "2026-12-02T09:00:00.5Z"}
	newer := venue.UnitDecision{ItemName: "a", Unit: "u", Variant: "fr", ReviewState: venue.ReviewStateApproved, Updated: "2026-12-02T09:00:01Z"}
	other := venue.UnitDecision{ItemName: "a", Unit: "v", Variant: "fr", Updated: "2026-12-01T00:00:00Z"}
	assert.Equal(t, []venue.UnitDecision{newer, other}, newestPerUnit([]venue.UnitDecision{older, other, newer}))
	assert.Equal(t, []venue.UnitDecision{newer, other}, newestPerUnit([]venue.UnitDecision{newer, other, older}))
}
