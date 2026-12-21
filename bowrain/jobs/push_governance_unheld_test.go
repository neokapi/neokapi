package jobs

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fwmemory "github.com/neokapi/neokapi/memory"
)

// A pushed verdict about an edition the block does not have judges nothing:
// it is reported and not recorded, while a record that states no verdict
// passes. The edition the block does have keeps its approval.
func TestPushDecisionAboutAnEditionTheBlockLacksIsRefused(t *testing.T) {
	deps := newTestWorkerDeps(t)
	deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": true}}
	pid := "gov-unheld"
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
		&store.Project{ID: pid, Name: "Governed", DefaultSourceLanguage: "en"}))
	require.NoError(t, governedPush{
		projectID: pid, actor: "u-reviewer", item: "en.json",
		blocks: []*model.Block{reviewedBlock("b1", "Hello", "fr", "Bonjour", model.TargetStatusEstablished)},
		decisions: []venue.UnitDecision{{
			ItemName: "en.json", Unit: "b1", Variant: "fr", Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"),
			Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
			DecidedBy: "u-reviewer", Updated: "2026-12-21T10:00:00Z",
		}},
	}.run(t, deps, "job-approve"))

	deps.ReviewAuthority = pushAuthority{review: map[string]bool{}}
	toned := []model.Run{model.TextR("Bonjour")}
	require.NoError(t, governedPush{
		projectID: pid, actor: "u-translator", item: "en.json",
		decisions: []venue.UnitDecision{
			{
				ItemName: "en.json", Unit: "b1", Variant: "fr;tone=x",
				Revision: store.VariantRevision("fr;tone=x", toned),
				Status:   string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected,
				Updated: "2026-12-21T11:00:00Z",
			},
			{
				ItemName: "en.json", Unit: "b1", Variant: "fr;channel=sms",
				Status: string(model.TargetStatusTranslated), Updated: "2026-12-21T11:00:00Z",
			},
		},
	}.run(t, deps, "job-reject"))

	report := jobGovernance(t, deps, "push-job-reject")
	require.Len(t, report.Refusals, 1, "the verdict is reported, the record without one is not")
	assert.Equal(t, venue.RefusedUnheldEdition, report.Refusals[0].Reason)
	_, toned1 := heldDecision(t, deps, pid, "b1", "fr;tone=x")
	assert.False(t, toned1, "no verdict is recorded for an edition the block lacks")
	_, sms := heldDecision(t, deps, pid, "b1", "fr;channel=sms")
	assert.True(t, sms, "a record that states no verdict asserts nothing, and lands")
	d, ok := heldDecision(t, deps, pid, "b1", "fr")
	require.True(t, ok)
	assert.Equal(t, venue.ReviewStateApproved, d.ReviewState, "the fr approval stands")
}

// unheldFixture is a project whose block b1 has an approved fr translation
// and no other edition.
func unheldFixture(t *testing.T, name string) (*WorkerDeps, string) {
	t.Helper()
	deps := newTestWorkerDeps(t)
	deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": true}}
	pid := "gov-unheld-" + name
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
		&store.Project{ID: pid, Name: "Governed", DefaultSourceLanguage: "en"}))
	require.NoError(t, governedPush{
		projectID: pid, actor: "u-reviewer", item: "en.json",
		blocks: []*model.Block{reviewedBlock("b1", "Hello", "fr", "Bonjour", model.TargetStatusEstablished)},
		decisions: []venue.UnitDecision{{
			ItemName: "en.json", Unit: "b1", Variant: "fr", Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"),
			Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
			DecidedBy: "u-reviewer", Updated: "2026-12-21T10:00:00Z",
		}},
	}.run(t, deps, "job-approve"))
	return deps, pid
}

// A record that claims the established rung is a verdict, review state or
// none, and is refused for an edition the block lacks.
func TestPushRungClaimOnAnEditionTheBlockLacksIsRefused(t *testing.T) {
	deps, pid := unheldFixture(t, "rung")
	require.NoError(t, governedPush{
		projectID: pid, actor: "u-reviewer", item: "en.json",
		decisions: []venue.UnitDecision{{
			ItemName: "en.json", Unit: "b1", Variant: "fr;tone=x",
			Status: string(model.TargetStatusEstablished), Updated: "2026-12-21T11:00:00Z",
		}},
	}.run(t, deps, "job-rung"))
	report := jobGovernance(t, deps, "push-job-rung")
	require.Len(t, report.Refusals, 1)
	assert.Equal(t, venue.RefusedUnheldEdition, report.Refusals[0].Reason)
	_, recorded := heldDecision(t, deps, pid, "b1", "fr;tone=x")
	assert.False(t, recorded)
}

// A token carries no verdicts, so its approval of an edition the block lacks
// is refused as the token's.
func TestPushTokenApprovalOfAnEditionTheBlockLacksIsATokenRefusal(t *testing.T) {
	deps, pid := unheldFixture(t, "token")
	require.NoError(t, governedPush{
		projectID: pid, actor: "u-reviewer", tool: "dogfood-sync", item: "en.json",
		decisions: []venue.UnitDecision{{
			ItemName: "en.json", Unit: "b1", Variant: "fr;tone=x",
			Revision: store.VariantRevision("fr;tone=x", []model.Run{model.TextR("Bonjour")}),
			Status:   string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
			Updated: "2026-12-21T11:00:00Z",
		}},
	}.run(t, deps, "job-token"))
	report := jobGovernance(t, deps, "push-job-token")
	require.Len(t, report.Refusals, 1)
	assert.Equal(t, venue.RefusedTokenApproval, report.Refusals[0].Reason)
	assert.Empty(t, report.Units, "a token's refusal names no unit")
	_, recorded := heldDecision(t, deps, pid, "b1", "fr;tone=x")
	assert.False(t, recorded)
}

// A rejection of an edition the venue holds only through a recorded write,
// established in the decisions record, passes the edition check and meets
// the withdrawal gate: from a member without review permission it is
// refused, nothing is recorded, and the content memory keeps its pair.
func TestPushRejectionOfAWrittenOnlyEstablishedEditionNeedsWithdrawalPermission(t *testing.T) {
	f := newVettedFixture(t, "written-only")
	source := &model.Block{ID: "b1", Name: "b1", Translatable: true}
	source.SetSourceText("Hello")
	written := frRevision("Bonjour")
	require.NoError(t, governedPush{
		projectID: f.pid, actor: "u-reviewer", item: "en.json",
		blocks: []*model.Block{source},
		writes: []venue.EditionWrite{{ItemName: "en.json", Unit: "b1", Variant: "fr",
			Revision: written, Basis: srcRevision("Hello"), Writer: venue.WriterPerson, Origin: "apply"}},
		decisions: []venue.UnitDecision{{
			ItemName: "en.json", Unit: "b1", Variant: "fr", Revision: written, Basis: srcRevision("Hello"),
			Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
			Updated: "2026-12-21T10:00:00Z",
		}},
	}.run(t, f.deps, "job-approve"))
	approved, ok := heldDecision(t, f.deps, f.pid, "b1", "fr")
	require.True(t, ok)
	require.Equal(t, venue.ReviewStateApproved, approved.ReviewState, "the approval of the written translation stands")
	require.Equal(t, string(model.TargetStatusEstablished), approved.Status)
	stored, err := f.deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.pid, Stream: "main", ItemName: "en.json"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	_, hasText := stored[0].Block.Edition(model.EditionKey{Locale: "fr"})
	require.False(t, hasText, "the venue holds no fr text, only the write")

	hello, bonjour := []model.Run{model.TextR("Hello")}, []model.Run{model.TextR("Bonjour")}
	_, err = promote(t.Context(), f.tm, fwmemory.Entry{
		ID:          memoryEntryID("en", "fr", hello, bonjour),
		Variants:    map[model.LocaleID][]model.Run{"en": hello, "fr": bonjour},
		HintSrcLang: "en",
		Origins:     []fwmemory.Origin{{Source: promotionOrigin, Key: approvalOriginKeys("b1", model.EditionKey{Locale: "fr"})[0], AddedBy: "u-reviewer"}},
	})
	require.NoError(t, err)
	require.Equal(t, 1, f.entries(t))

	f.deps.ReviewAuthority = pushAuthority{review: map[string]bool{}}
	require.NoError(t, governedPush{
		projectID: f.pid, actor: "u-translator", item: "en.json",
		decisions: []venue.UnitDecision{{
			ItemName: "en.json", Unit: "b1", Variant: "fr", Revision: written,
			Status: string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected,
			Updated: "2026-12-21T11:00:00Z",
		}},
	}.run(t, f.deps, "job-reject"))

	report := jobGovernance(t, f.deps, "push-job-reject")
	require.Len(t, report.Refusals, 1)
	assert.Equal(t, venue.RefusedEstablishedWithdrawal, report.Refusals[0].Reason)
	d, ok := heldDecision(t, f.deps, f.pid, "b1", "fr")
	require.True(t, ok)
	assert.Equal(t, venue.ReviewStateApproved, d.ReviewState, "the rejection is not recorded")
	assert.Equal(t, 1, f.entries(t), "and the content memory keeps its pair")
}
