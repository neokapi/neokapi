package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/review"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A person approves a source on their checkout and the approval travels by
// push. These tests run the worker's own push job on PostgreSQL and read what
// the venue holds afterwards.

const sourceLang = "en"

// sourceBlock is one source unit as a push carries it, approved or not. The
// approval rides on the block as the status of its own edition.
func sourceBlock(id, text string, approved bool) *model.Block {
	b := &model.Block{ID: id, Name: id, Translatable: true}
	b.SetSourceText(text)
	if approved {
		b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusEstablished))
	}
	return b
}

// sourceApproval is the decision record a checkout sends beside an approved
// source: filed under the source language, bound to the source it blessed.
func sourceApproval(item, unit, text, by string) venue.UnitDecision {
	return venue.UnitDecision{
		ItemName: item, Unit: unit, Variant: sourceLang,
		Status: string(model.SourceStatusEstablished), ReviewState: venue.ReviewStateApproved,
		Basis:     venue.SourceRevision(sourceBlock(unit, text, false), sourceLang),
		DecidedBy: by, Updated: "2026-11-28T10:00:00Z",
	}
}

// storedSourceStatus is the source status the venue holds for a project's one
// block.
func storedSourceStatus(t *testing.T, deps *WorkerDeps, projectID string) model.SourceStatus {
	t.Helper()
	rows, err := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: projectID, Stream: "main", Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	src, _ := rows[0].Block.Edition(rows[0].Block.Authoritative(model.AuthorityPolicy{}))
	return model.SourceStatus(src.Status)
}

// sourceProject is a worker over an empty project whose source language is
// English, with the review authority stated.
func sourceProject(t *testing.T, auth review.Authority) (*WorkerDeps, string) {
	t.Helper()
	deps := newTestWorkerDeps(t)
	deps.ReviewAuthority = auth
	projectID := "src-" + t.Name()
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
		&store.Project{ID: projectID, Name: "Source", DefaultSourceLanguage: sourceLang, WorkspaceID: "ws-1"}))
	return deps, projectID
}

// The status a block carries is accepted from a pusher who holds review
// permission for the source language and from nobody else, for a block with an
// item and for one without.
func TestPushedSourceApproval_TakesReviewPermission(t *testing.T) {
	for _, tc := range []struct{ name, item string }{
		{"a block with an item", "en.json"},
		{"a block without an item", ""},
	} {
		t.Run(tc.name+", with the permission", func(t *testing.T) {
			deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{sourceLang: true}})
			push := governedPush{projectID: pid, actor: "u-reviewer", item: tc.item,
				blocks: []*model.Block{sourceBlock("greeting", "Hello", true)}}
			require.NoError(t, push.run(t, deps, "job-ok"))

			assert.Equal(t, model.SourceStatusEstablished, storedSourceStatus(t, deps, pid))
			assert.True(t, jobGovernance(t, deps, "push-job-ok").Empty())
		})

		t.Run(tc.name+", without the permission", func(t *testing.T) {
			deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{"fr": true}})
			push := governedPush{projectID: pid, actor: "u-writer", item: tc.item,
				blocks: []*model.Block{sourceBlock("greeting", "Hello", true)}}
			require.NoError(t, push.run(t, deps, "job-no"), "a refused approval never fails the push")

			assert.Equal(t, model.SourceStatusNew, storedSourceStatus(t, deps, pid), "the source lands unapproved")
			report := jobGovernance(t, deps, "push-job-no")
			assert.Empty(t, report.Refusals, "the approval is sent for review rather than refused")
			assert.Equal(t, []venue.ProposedApprovals{{Locale: sourceLang, Count: 1}}, report.Proposed)
			assert.Empty(t, report.Units, "the report names no unit, so the checkout keeps its approval record")
			require.Len(t, openApprovals(t, deps, pid), 1)
		})
	}
}

// A push states a source approval twice, on the block and in a decision
// record. Both get the one answer, the refusal is counted once, and an
// accepted approval is recorded as the authenticated pusher's whoever the
// record names.
func TestPushedSourceApproval_TheDecisionRecordGetsTheSameAnswer(t *testing.T) {
	const item = "en.json"

	t.Run("refused: the ledger keeps the basis and no verdict", func(t *testing.T) {
		deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{}})
		push := governedPush{projectID: pid, actor: "u-writer", item: item,
			blocks:    []*model.Block{sourceBlock("greeting", "Hello", true)},
			decisions: []venue.UnitDecision{sourceApproval(item, "greeting", "Hello", "u-reviewer")}}
		require.NoError(t, push.run(t, deps, "job-both-no"))

		assert.Equal(t, model.SourceStatusNew, storedSourceStatus(t, deps, pid))
		d, held := heldDecision(t, deps, pid, "greeting", sourceLang)
		require.True(t, held)
		assert.Empty(t, d.ReviewState, "a decider the payload names decides nothing")
		assert.Empty(t, d.DecidedBy)
		report := jobGovernance(t, deps, "push-job-both-no")
		assert.Empty(t, report.Refusals)
		assert.Equal(t, []venue.ProposedApprovals{{Locale: sourceLang, Count: 1}}, report.Proposed,
			"one approval, stated twice, is sent for review once")
		assert.Empty(t, report.Units)
		require.Len(t, openApprovals(t, deps, pid), 1)
	})

	t.Run("accepted: the decider is the pusher", func(t *testing.T) {
		deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{sourceLang: true}})
		push := governedPush{projectID: pid, actor: "u-reviewer", item: item,
			blocks:    []*model.Block{sourceBlock("greeting", "Hello", true)},
			decisions: []venue.UnitDecision{sourceApproval(item, "greeting", "Hello", "somebody-else")}}
		require.NoError(t, push.run(t, deps, "job-both-ok"))

		assert.Equal(t, model.SourceStatusEstablished, storedSourceStatus(t, deps, pid))
		d, held := heldDecision(t, deps, pid, "greeting", sourceLang)
		require.True(t, held)
		assert.Equal(t, venue.ReviewStateApproved, d.ReviewState)
		assert.Equal(t, "u-reviewer", d.DecidedBy)
	})
}

// A workspace whose policy blocks self-approval takes no source approval from
// the person who pushed the source: not in the push that writes it, and not in
// a later push of the same wording, by them or by anyone, because the venue
// keeps no record of who wrote a source. With the policy off the same pushes
// are accepted.
func TestPushedSourceApproval_SeparationOfDuties(t *testing.T) {
	const item = "en.json"
	reviewer := func(mode platauth.SoDMode) pushAuthority {
		return pushAuthority{review: map[string]bool{sourceLang: true}, mode: mode}
	}
	approved := func(pid, actor string) governedPush {
		return governedPush{projectID: pid, actor: actor, item: item,
			blocks:    []*model.Block{sourceBlock("greeting", "Hello", true)},
			decisions: []venue.UnitDecision{sourceApproval(item, "greeting", "Hello", actor)}}
	}
	unapproved := func(pid, actor string) governedPush {
		return governedPush{projectID: pid, actor: actor, item: item,
			blocks: []*model.Block{sourceBlock("greeting", "Hello", false)}}
	}

	t.Run("blocked: the pusher writes the source and approves it in one push", func(t *testing.T) {
		deps, pid := sourceProject(t, reviewer(platauth.SoDBlock))
		require.NoError(t, approved(pid, "u-reviewer").run(t, deps, "job-own"))

		assert.Equal(t, model.SourceStatusNew, storedSourceStatus(t, deps, pid))
		report := jobGovernance(t, deps, "push-job-own")
		assert.Empty(t, report.Refusals)
		assert.Equal(t, []venue.ProposedApprovals{{Locale: sourceLang, Count: 1}}, report.Proposed)
		assert.Empty(t, report.Units)
		proposals := openApprovals(t, deps, pid)
		require.Len(t, proposals, 1)
		assert.True(t, proposals[0].WroteSource, "the push wrote the wording it approves")
		d, held := heldDecision(t, deps, pid, "greeting", sourceLang)
		require.True(t, held)
		assert.Empty(t, d.ReviewState)
	})

	for _, second := range []string{"u-reviewer", "u-colleague"} {
		t.Run("blocked: a later push of the same wording by "+second, func(t *testing.T) {
			deps, pid := sourceProject(t, reviewer(platauth.SoDBlock))
			require.NoError(t, unapproved(pid, "u-reviewer").run(t, deps, "job-first"))
			require.NoError(t, approved(pid, second).run(t, deps, "job-second"))

			assert.NotEqual(t, model.SourceStatusEstablished, storedSourceStatus(t, deps, pid))
			report := jobGovernance(t, deps, "push-job-second")
			assert.Empty(t, report.Refusals)
			assert.Equal(t, []venue.ProposedApprovals{{Locale: sourceLang, Count: 1}}, report.Proposed)
			proposals := openApprovals(t, deps, pid)
			require.Len(t, proposals, 1)
			assert.False(t, proposals[0].WroteSource, "the push did not write the wording")
			assert.Equal(t, second, proposals[0].FinderUser)
		})
	}

	t.Run("off: the same pushes are accepted", func(t *testing.T) {
		deps, pid := sourceProject(t, reviewer(platauth.SoDOff))
		require.NoError(t, approved(pid, "u-reviewer").run(t, deps, "job-off"))
		assert.Equal(t, model.SourceStatusEstablished, storedSourceStatus(t, deps, pid))
		assert.True(t, jobGovernance(t, deps, "push-job-off").Empty())
	})

	t.Run("warn: the pusher's own source is approved and the conflict counted", func(t *testing.T) {
		deps, pid := sourceProject(t, reviewer(platauth.SoDWarn))
		require.NoError(t, approved(pid, "u-reviewer").run(t, deps, "job-warn"))
		assert.Equal(t, model.SourceStatusEstablished, storedSourceStatus(t, deps, pid))
	})
}

// An approval the venue holds is not asked for again. A pusher without the
// permission who sends an approved block back as the venue holds it changes
// nothing and is refused nothing. Once the wording changes, the approval is a
// new one and is judged.
func TestPushedSourceApproval_AnApprovalTheVenueHoldsIsNotJudgedAgain(t *testing.T) {
	const item = "en.json"
	deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{sourceLang: true}})
	require.NoError(t, governedPush{projectID: pid, actor: "u-reviewer", item: item,
		blocks: []*model.Block{sourceBlock("greeting", "Hello", true)}}.run(t, deps, "job-approve"))
	require.Equal(t, model.SourceStatusEstablished, storedSourceStatus(t, deps, pid))

	deps.ReviewAuthority = pushAuthority{review: map[string]bool{}}
	require.NoError(t, governedPush{projectID: pid, actor: "u-writer", item: item,
		blocks: []*model.Block{sourceBlock("greeting", "Hello", true)}}.run(t, deps, "job-same"))
	assert.Equal(t, model.SourceStatusEstablished, storedSourceStatus(t, deps, pid))
	assert.True(t, jobGovernance(t, deps, "push-job-same").Empty())

	require.NoError(t, governedPush{projectID: pid, actor: "u-writer", item: item,
		blocks: []*model.Block{sourceBlock("greeting", "Hello there", true)}}.run(t, deps, "job-edited"))
	assert.Equal(t, model.SourceStatusNew, storedSourceStatus(t, deps, pid), "an approval of new wording is a new approval")
	assert.Equal(t, []venue.ProposedApprovals{{Locale: sourceLang, Count: 1}}, jobGovernance(t, deps, "push-job-edited").Proposed)
}

// The worker accepts a verdict only where the member's own permissions and the
// request that committed the push agree. A member who holds review, pushing
// with a token whose scopes leave review out, has no approval accepted: not of
// a source, and not of a translation.
func TestPushedApprovals_AreBoundByWhatTheCommittingRequestCouldReview(t *testing.T) {
	const item = "en.json"
	member := pushAuthority{review: map[string]bool{sourceLang: true, "fr": true}}
	push := func(pid, actor string, reach *PushReviewReach) governedPush {
		b := reviewedBlock("greeting", "Hello", "fr", "Bonjour", model.TargetStatusEstablished)
		b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusEstablished))
		return governedPush{projectID: pid, actor: actor, item: item, reach: reach, blocks: []*model.Block{b}}
	}

	t.Run("a request that held no review permission", func(t *testing.T) {
		deps, pid := sourceProject(t, member)
		require.NoError(t, push(pid, "u-member", &PushReviewReach{Review: false}).run(t, deps, "job-contribute"))

		assert.Equal(t, model.SourceStatusNew, storedSourceStatus(t, deps, pid))
		assert.Equal(t, model.TargetStatusTranslated, storedTarget(t, deps, pid, item, "fr"))
		report := jobGovernance(t, deps, "push-job-contribute")
		assert.Len(t, report.Refusals, 1, "the translation's approval is refused")
		assert.Len(t, report.Proposed, 1, "the source's is sent for review")
	})

	t.Run("a request that could review one language", func(t *testing.T) {
		deps, pid := sourceProject(t, member)
		reach := &PushReviewReach{Review: true, Languages: []string{"fr"}}
		require.NoError(t, push(pid, "u-member", reach).run(t, deps, "job-fr"))

		assert.Equal(t, model.SourceStatusNew, storedSourceStatus(t, deps, pid))
		assert.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, "fr"))
	})

	t.Run("a request that could review everything the member can", func(t *testing.T) {
		deps, pid := sourceProject(t, member)
		require.NoError(t, push(pid, "u-member", &PushReviewReach{Review: true}).run(t, deps, "job-full"))

		assert.Equal(t, model.SourceStatusEstablished, storedSourceStatus(t, deps, pid))
		assert.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, "fr"))
	})

	t.Run("a push committed before the request's reach was recorded", func(t *testing.T) {
		deps, pid := sourceProject(t, member)
		p := push(pid, "u-member", nil)
		p.noReach = true
		require.NoError(t, p.run(t, deps, "job-noreach"))

		assert.Equal(t, model.SourceStatusNew, storedSourceStatus(t, deps, pid))
		assert.Equal(t, model.TargetStatusTranslated, storedTarget(t, deps, pid, item, "fr"))
		report := jobGovernance(t, deps, "push-job-noreach")
		assert.Len(t, report.Refusals, 1)
		assert.Len(t, report.Proposed, 1)
	})

	t.Run("the request cannot grant what the member lacks", func(t *testing.T) {
		deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{}})
		require.NoError(t, push(pid, "u-member", &PushReviewReach{Review: true}).run(t, deps, "job-nomember"))

		assert.Equal(t, model.SourceStatusNew, storedSourceStatus(t, deps, pid))
		assert.Equal(t, model.TargetStatusTranslated, storedTarget(t, deps, pid, item, "fr"))
	})
}

// A push an API token made carries no approval, whatever the token's scopes
// and whatever the member who issued it may review: not a tool's token, and
// not any other. The content lands unapproved. Each approval is counted once,
// under a reason of its own, though the push states it on the block and in a
// record, and no unit is named, so no client retires its approval record.
func TestPushedApprovals_AnAPITokenCarriesNone(t *testing.T) {
	const item = "en.json"
	member := pushAuthority{review: map[string]bool{sourceLang: true, "fr": true}}
	for _, tc := range []struct {
		name  string
		tool  string
		reach *PushReviewReach
	}{
		{"a full-access token", "", &PushReviewReach{Review: true, APIToken: true}},
		{"a tool's token", "dogfood-sync", &PushReviewReach{Review: false, APIToken: true}},
		{"a tool's token committed before the record existed", "dogfood-sync", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, pid := sourceProject(t, member)
			b := reviewedBlock("greeting", "Hello", "fr", "Bonjour", model.TargetStatusEstablished)
			b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusEstablished))
			push := governedPush{projectID: pid, actor: "u-member", tool: tc.tool, reach: tc.reach, noReach: tc.reach == nil, item: item,
				blocks: []*model.Block{b},
				decisions: []venue.UnitDecision{
					sourceApproval(item, "greeting", "Hello", "u-member"),
					{ItemName: item, Unit: "greeting", Variant: "fr",
						Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
						DecidedBy: "u-member", Updated: "2026-11-28T10:00:00Z"},
				}}
			require.NoError(t, push.run(t, deps, "job-token"), "a refused approval never fails the push")

			assert.Equal(t, model.SourceStatusNew, storedSourceStatus(t, deps, pid))
			assert.Equal(t, model.TargetStatusTranslated, storedTarget(t, deps, pid, item, "fr"))
			var written []venue.VerdictTime
			for _, variant := range []string{sourceLang, "fr"} {
				d, held := heldDecision(t, deps, pid, "greeting", variant)
				require.True(t, held, "the basis is kept for %s", variant)
				assert.Empty(t, d.ReviewState)
				assert.Empty(t, d.DecidedBy)
				written = append(written, venue.VerdictTime{ItemName: item, Unit: "greeting", Variant: variant, VerdictAt: d.VerdictAt})
			}
			assert.Equal(t, venue.PushGovernance{Refusals: []venue.DecisionRefusal{
				{Locale: sourceLang, Kind: venue.VerdictApproval, Reason: venue.RefusedTokenApproval, Count: 1},
				{Locale: "fr", Kind: venue.VerdictApproval, Reason: venue.RefusedTokenApproval, Count: 1},
			}, Verdicts: written}, jobGovernance(t, deps, "push-job-token"),
				"the report names the time of each basis the push kept, so the checkout's next push names it")
			assert.Empty(t, openApprovals(t, deps, pid), "a token's approval is not proposed")
		})
	}
}

// A token cannot withdraw an approval, and it cannot keep one alive over text
// it changed. The venue holds a source and its French translation, both
// approved by a person. A token's push that lowers the translation and changes
// nothing else is a withdrawal, and is refused. A token's push that edits the
// source is an edit: the approval of the source and the approval of its
// translation both go, though the push still claims them.
func TestPushedByAToken_AnEditedSourceLosesItsApprovals(t *testing.T) {
	const item = "en.json"
	deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{sourceLang: true, "fr": true}})
	token := &PushReviewReach{Review: true, APIToken: true}
	block := func(source string, rung model.TargetStatus, sourceApproved bool) *model.Block {
		b := reviewedBlock("greeting", source, "fr", "Bonjour", rung)
		if sourceApproved {
			b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusEstablished))
		}
		return b
	}
	approvals := func(source string) []venue.UnitDecision {
		b := block(source, model.TargetStatusEstablished, true)
		fr, _ := b.Edition(model.Variant("fr"))
		return []venue.UnitDecision{
			sourceApproval(item, "greeting", source, "u-reviewer"),
			{ItemName: item, Unit: "greeting", Variant: "fr",
				Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
				Revision: model.RunsRevision(model.Variant("fr"), fr.Runs), Basis: venue.SourceRevision(b, sourceLang),
				DecidedBy: "u-reviewer", Updated: "2026-11-28T10:00:00Z"},
		}
	}

	// A person approves both with their own sign-in.
	require.NoError(t, governedPush{projectID: pid, actor: "u-reviewer", item: item,
		reach:  &PushReviewReach{Review: true},
		blocks: []*model.Block{block("Hello", model.TargetStatusEstablished, true)}, decisions: approvals("Hello"),
	}.run(t, deps, "job-person"))
	require.Equal(t, model.SourceStatusEstablished, storedSourceStatus(t, deps, pid))
	require.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, "fr"))

	// A token lowers the translation and changes nothing: a withdrawal.
	require.NoError(t, governedPush{projectID: pid, actor: "u-reviewer", item: item, reach: token,
		blocks: []*model.Block{block("Hello", model.TargetStatusTranslated, true)},
	}.run(t, deps, "job-withdraw"))
	assert.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, "fr"),
		"a token withdraws no approval")
	assert.Equal(t, model.SourceStatusEstablished, storedSourceStatus(t, deps, pid))
	withdrawal := jobGovernance(t, deps, "push-job-withdraw")
	require.Len(t, withdrawal.Refusals, 1)
	assert.Equal(t, venue.VerdictDemotion, withdrawal.Refusals[0].Kind)
	assert.Equal(t, venue.RefusedEstablishedWithdrawal, withdrawal.Refusals[0].Reason)

	// A token edits the source, and still sends the approvals of the old one.
	require.NoError(t, governedPush{projectID: pid, actor: "u-reviewer", item: item, reach: token,
		blocks:    []*model.Block{block("Hello there", model.TargetStatusEstablished, true)},
		decisions: approvals("Hello"),
	}.run(t, deps, "job-edit"))
	assert.NotEqual(t, model.SourceStatusEstablished, storedSourceStatus(t, deps, pid),
		"the approval of the source does not outlive the source it was made for")
	assert.NotEqual(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, "fr"),
		"nor does the approval of a translation of it")
}

// The governor keeps each source approval it refused with what a record of the
// proposed approval needs: the pusher, the unit, the row and the revision of
// the source it blessed.
func TestPushGovernor_KeepsTheSourceApprovalsItRefused(t *testing.T) {
	deps, pid := sourceProject(t, pushAuthority{review: map[string]bool{}})
	b := sourceBlock("greeting", "Hello", true)
	staged := []stagedGroup{{ItemName: "en.json", Blocks: []*model.Block{b}}}
	revision := venue.SourceRevision(b, sourceLang)

	g, err := newPushGovernor(t.Context(), deps, pid, "main", "ws-1", sourceLang, "u-writer", nil, staged, nil, nil, nil)
	require.NoError(t, err)
	g.vetSources(staged)

	assert.Equal(t, []refusedSourceApproval{{
		Pusher: "u-writer", ItemName: "en.json", Unit: "greeting",
		Revision: revision, Reason: venue.RefusedSourceApproval, WroteSource: true,
	}}, g.refusedSourceApprovals())
	assert.False(t, claimsSourceApproval(b), "the refused approval is off the block")
}
