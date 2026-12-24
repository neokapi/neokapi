package jobs

import (
	"fmt"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/review"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	fwmemory "github.com/neokapi/neokapi/memory"
)

// The content memory takes a push's approval only when the review gate
// accepted it, and records the authenticated pusher as the approver. An
// approval the gate refused, for a member without review permission or for a
// tool's token, moves no wording into the content memory.
func TestPushPromotesOnlyTheApprovalsTheGateAccepted(t *testing.T) {
	const item = "en.json"
	const locale = "fr"
	tests := []struct {
		name    string
		auth    review.Authority
		tool    string
		promote bool
	}{
		{"a reviewer's approval", pushAuthority{review: map[string]bool{locale: true}}, "", true},
		{"a member without review permission", pushAuthority{review: map[string]bool{}}, "", false},
		{"a tool's token", pushAuthority{review: map[string]bool{locale: true}}, "dogfood-sync", false},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := newTestWorkerDeps(t)
			deps.ReviewAuthority = tt.auth
			tm, err := bmemory.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, fmt.Sprintf("ws-vetted-%d", i)))
			require.NoError(t, err)
			deps.MemoryResolver = MemoryResolverFunc(func(string) (fwmemory.Store, error) { return tm, nil })
			pid := fmt.Sprintf("gov-vetted-%d", i)
			require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
				&store.Project{ID: pid, Name: "Governed", DefaultSourceLanguage: "en"}))

			push := governedPush{
				projectID: pid, actor: "u-pusher", tool: tt.tool, item: item,
				blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
				decisions: []venue.UnitDecision{{
					ItemName: item, Unit: "b1", Variant: locale, Revision: frRevision("Bonjour"),
					Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
					DecidedBy: "claimed@example.com", Updated: "2026-12-21T10:00:00Z",
				}},
			}
			require.NoError(t, push.run(t, deps, fmt.Sprintf("job-vetted-%d", i)))

			entries, err := tm.Entries(t.Context())
			require.NoError(t, err)
			if !tt.promote {
				assert.Empty(t, entries, "a refused approval moves no wording into the content memory")
				return
			}
			require.Len(t, entries, 1, "an accepted approval promotes the pair")
			require.Len(t, entries[0].Origins, 1)
			assert.Equal(t, "u-pusher", entries[0].Origins[0].AddedBy,
				"the approver is the authenticated pusher, never the decider the payload claims")
		})
	}
}

// vettedFixture is a governed project whose pushes promote into a content
// memory of its own.
type vettedFixture struct {
	deps *WorkerDeps
	pid  string
	tm   *bmemory.PostgresStore
}

func newVettedFixture(t *testing.T, name string) vettedFixture {
	t.Helper()
	deps := newTestWorkerDeps(t)
	deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": true}}
	tm, err := bmemory.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "ws-"+name))
	require.NoError(t, err)
	deps.MemoryResolver = MemoryResolverFunc(func(string) (fwmemory.Store, error) { return tm, nil })
	pid := "gov-" + name
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
		&store.Project{ID: pid, Name: "Governed", DefaultSourceLanguage: "en"}))
	return vettedFixture{deps: deps, pid: pid, tm: tm}
}

// entries is how many pairs the content memory holds.
func (f vettedFixture) entries(t *testing.T) int {
	t.Helper()
	entries, err := f.tm.Entries(t.Context())
	require.NoError(t, err)
	return len(entries)
}

// approve pushes a reviewer's approval of "Bonjour" for the source, as
// established, at the time given.
func (f vettedFixture) approve(t *testing.T, jobID, source, basis, at string) {
	t.Helper()
	require.NoError(t, governedPush{
		projectID: f.pid, actor: "u-reviewer", item: "en.json",
		blocks: []*model.Block{reviewedBlock("b1", source, "fr", "Bonjour", model.TargetStatusEstablished)},
		decisions: []venue.UnitDecision{{
			ItemName: "en.json", Unit: "b1", Variant: "fr", Revision: frRevision("Bonjour"), Basis: basis,
			Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
			DecidedBy: "u-reviewer", Updated: at,
		}},
	}.run(t, f.deps, jobID))
}

// A rejection of an established translation withdraws its approval, whatever
// basis it names, so it needs the permission to withdraw one. Sent by a
// member without review permission, or with a tool's token, it leaves the
// approved pair in the content memory.
func TestPushRejectionOfAnEstablishedUnitNeedsWithdrawalPermission(t *testing.T) {
	tests := []struct {
		name  string
		actor string
		tool  string
		auth  review.Authority
	}{
		{"a member without review permission", "u-translator", "", pushAuthority{review: map[string]bool{}}},
		{"a tool's token", "u-reviewer", "dogfood-sync", pushAuthority{review: map[string]bool{"fr": true}}},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newVettedFixture(t, fmt.Sprintf("reject-%d", i))
			f.approve(t, "job-approve", "Hello", "", "2026-12-21T10:00:00Z")
			require.Equal(t, 1, f.entries(t), "the reviewer's approval promoted the pair")

			f.deps.ReviewAuthority = tt.auth
			require.NoError(t, governedPush{
				projectID: f.pid, actor: tt.actor, tool: tt.tool, item: "en.json",
				blocks: []*model.Block{reviewedBlock("b1", "Hello", "fr", "Bonjour", model.TargetStatusEstablished)},
				decisions: []venue.UnitDecision{{
					ItemName: "en.json", Unit: "b1", Variant: "fr", Revision: frRevision("Bonjour"),
					Status: string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected,
					DecidedBy: "u-reviewer", Updated: "2026-12-21T11:00:00Z",
				}},
			}.run(t, f.deps, "job-reject"))

			assert.Equal(t, 1, f.entries(t), "the approved pair stays in the content memory")
			d, ok := heldDecision(t, f.deps, f.pid, "b1", "fr")
			require.True(t, ok)
			assert.Equal(t, venue.ReviewStateApproved, d.ReviewState, "the approval stands in the ledger")
		})
	}
}

// An approval is about the source it was given for. Re-sent after the source
// changed, with the translation unchanged, it moves no wording into the
// content memory.
func TestPushReSentApprovalOfAnEarlierSourceIsNotPromoted(t *testing.T) {
	f := newVettedFixture(t, "stale-approval")
	f.approve(t, "job-approve", "Hello", "", "2026-12-21T10:00:00Z")
	require.Equal(t, 1, f.entries(t))

	f.approve(t, "job-resend", "Hello there", srcRevision("Hello"), "2026-12-21T10:00:00Z")
	assert.Equal(t, 1, f.entries(t), "no pair is promoted for the changed source")
}

// The content memory follows what the ledger holds after the push. A
// rejection older than the ledger's approval of the same translation is kept
// out of the ledger, and evicts nothing from the content memory either.
func TestPushPromotesWhatTheLedgerHoldsAfterTheWrite(t *testing.T) {
	f := newVettedFixture(t, "older-rejection")
	f.approve(t, "job-approve", "Hello", "", "2026-12-21T12:00:00Z")
	require.Equal(t, 1, f.entries(t))

	require.NoError(t, governedPush{
		projectID: f.pid, actor: "u-reviewer", item: "en.json",
		blocks: []*model.Block{reviewedBlock("b1", "Hello", "fr", "Bonjour", model.TargetStatusEstablished)},
		decisions: []venue.UnitDecision{{
			ItemName: "en.json", Unit: "b1", Variant: "fr", Revision: frRevision("Bonjour"),
			Status: string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected,
			DecidedBy: "u-reviewer", Updated: "2026-12-21T09:00:00Z",
		}},
	}.run(t, f.deps, "job-older"))

	d, ok := heldDecision(t, f.deps, f.pid, "b1", "fr")
	require.True(t, ok)
	require.Equal(t, venue.ReviewStateApproved, d.ReviewState, "the newer approval stands")
	assert.Equal(t, 1, f.entries(t), "the older rejection evicts nothing")
}

// An approval that names no revision judges the translation the push lands,
// a unit's first one included, so the writer of that translation answers for
// it under separation of duties.
func TestPushApprovalNamingNoRevisionOfAFirstTranslationIsTheWritersOwn(t *testing.T) {
	f := newVettedFixture(t, "first-write")
	f.deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": true}, mode: platauth.SoDBlock}
	require.NoError(t, governedPush{
		projectID: f.pid, actor: "u-ada", item: "en.json",
		blocks: []*model.Block{reviewedBlock("b1", "Hello", "fr", "Bonjour", model.TargetStatusTranslated)},
		writes: []venue.EditionWrite{{ItemName: "en.json", Unit: "b1", Variant: "fr",
			Revision: frRevision("Bonjour"), Writer: venue.WriterPerson, Origin: "apply"}},
		decisions: []venue.UnitDecision{{
			ItemName: "en.json", Unit: "b1", Variant: "fr",
			Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
			Updated: "2026-12-21T10:00:00Z",
		}},
	}.run(t, f.deps, "job-own"))

	report := jobGovernance(t, f.deps, "push-job-own")
	require.Len(t, report.Refusals, 1)
	assert.Equal(t, venue.RefusedSeparationOfDuties, report.Refusals[0].Reason)
	d, _ := heldDecision(t, f.deps, f.pid, "b1", "fr")
	assert.NotEqual(t, venue.ReviewStateApproved, d.ReviewState, "her approval of her own write is not recorded")
	assert.Equal(t, 0, f.entries(t), "and promotes nothing")
}

// A decision names its edition in one spelling whatever the client sent, and
// judges that edition alone. A rejection spelled "FR" is a withdrawal of the
// approved "fr" translation; one about another edition of the language
// leaves the approved one, and its content memory pair, as they are.
func TestPushRejectionVariantIsReadAsTheEditionItNames(t *testing.T) {
	bonjour := []model.Run{{Text: &model.TextRun{Text: "Bonjour"}}}
	for i, tc := range []struct{ variant, revision string }{
		{"FR", frRevision("Bonjour")},
		// The revision of the approved wording, as the named edition's own.
		{"fr;tone=x", store.VariantRevision("fr;tone=x", bonjour)},
	} {
		t.Run(tc.variant, func(t *testing.T) {
			f := newVettedFixture(t, fmt.Sprintf("variant-%d", i))
			f.approve(t, "job-approve", "Hello", "", "2026-12-21T10:00:00Z")
			require.Equal(t, 1, f.entries(t))

			f.deps.ReviewAuthority = pushAuthority{review: map[string]bool{}}
			require.NoError(t, governedPush{
				projectID: f.pid, actor: "u-translator", item: "en.json",
				decisions: []venue.UnitDecision{{
					ItemName: "en.json", Unit: "b1", Variant: tc.variant, Revision: tc.revision,
					Status: string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected,
					Updated: "2026-12-21T11:00:00Z",
				}},
			}.run(t, f.deps, "job-reject"))

			d, ok := heldDecision(t, f.deps, f.pid, "b1", "fr")
			require.True(t, ok)
			assert.Equal(t, venue.ReviewStateApproved, d.ReviewState, "the approval of fr stands")
			assert.Equal(t, 1, f.entries(t), "its pair stays in the content memory")
		})
	}
}

// A decision whose variant names no edition fails the push's decisions
// rather than being judged against a language nobody can read.
func TestPushDecisionVariantThatNamesNoEditionFailsThePayload(t *testing.T) {
	ds := []venue.UnitDecision{{ItemName: "en.json", Unit: "b1", Variant: ";tone=x"}}
	require.Error(t, canonicalDecisionVariants(ds))
	ds = []venue.UnitDecision{{ItemName: "en.json", Unit: "b1", Variant: "FR"}, {Unit: "b2", Variant: "nb_NO;tone=formal"}}
	require.NoError(t, canonicalDecisionVariants(ds))
	assert.Equal(t, "fr", ds[0].Variant)
	assert.Equal(t, "nb-NO;tone=formal", ds[1].Variant)
	ws := []venue.EditionWrite{{ItemName: "en.json", Unit: "b1", Variant: "FR"}}
	canonicalWriteVariants(ws)
	assert.Equal(t, "fr", ws[0].Variant, "a write is found under the spelling its decisions use")
}
