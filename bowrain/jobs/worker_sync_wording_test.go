package jobs

import (
	"testing"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPushReviewGovernance_NewWordingIsANewApproval covers a push that sends
// other wording, or another source, at the status an approved translation
// holds. The approval is of the earlier pairing, so the push asks for a new
// one.
func TestPushReviewGovernance_NewWordingIsANewApproval(t *testing.T) {
	const item, locale = "en.json", "fr"
	for name, tc := range map[string]struct {
		source, target string
		allowed        bool
		want           model.TargetStatus
	}{
		"other wording without review permission":  {"Hello", "Salut", false, model.TargetStatusTranslated},
		"another source without review permission": {"Hello there", "Bonjour", false, model.TargetStatusTranslated},
		"other wording with review permission":     {"Hello", "Salut", true, model.TargetStatusEstablished},
		"the same pairing without permission":      {"Hello", "Bonjour", false, model.TargetStatusEstablished},
	} {
		t.Run(name, func(t *testing.T) {
			deps := newTestWorkerDeps(t)
			deps.ReviewAuthority = pushAuthority{review: map[string]bool{locale: true}}
			pid := "wording-" + t.Name()
			require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
				&store.Project{ID: pid, Name: "Governed", DefaultSourceLanguage: "en"}))
			require.NoError(t, governedPush{
				projectID: pid, actor: "u-reviewer", item: item,
				blocks: []*model.Block{reviewedBlock("b1", "Hello", locale, "Bonjour", model.TargetStatusEstablished)},
				decisions: []venue.UnitDecision{{
					ItemName: item, Unit: "b1", Variant: locale,
					Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
					Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"), Updated: "2026-09-03T10:00:00Z",
				}},
			}.run(t, deps, "job-approved"))
			require.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, locale))

			deps.ReviewAuthority = pushAuthority{review: map[string]bool{locale: tc.allowed}}
			require.NoError(t, governedPush{
				projectID: pid, actor: "u-other", item: item,
				blocks: []*model.Block{reviewedBlock("b1", tc.source, locale, tc.target, model.TargetStatusEstablished)},
			}.run(t, deps, "job-other"))
			assert.Equal(t, tc.want, storedTarget(t, deps, pid, item, locale))
		})
	}
}

// seedApproved gives the venue an approved French translation "Bonjour" of
// "Hello" as unit b1 of each item.
func seedApproved(t *testing.T, items ...string) (*WorkerDeps, string) {
	t.Helper()
	deps := newTestWorkerDeps(t)
	deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": true}}
	pid := "approved-" + t.Name()
	require.NoError(t, deps.ContentStore.CreateProject(t.Context(),
		&store.Project{ID: pid, Name: "Governed", DefaultSourceLanguage: "en"}))
	for _, item := range items {
		require.NoError(t, governedPush{
			projectID: pid, actor: "u-reviewer", item: item,
			blocks: []*model.Block{reviewedBlock("b1", "Hello", "fr", "Bonjour", model.TargetStatusEstablished)},
		}.run(t, deps, "job-seed-"+item))
		require.Equal(t, model.TargetStatusEstablished, storedTarget(t, deps, pid, item, "fr"))
	}
	return deps, pid
}

// A push that carries one block twice writes it twice, so the second write
// meets the source the first one stored. It lands as one copy does.
func TestPushReviewGovernance_ABlockSentTwiceWithAnotherSource(t *testing.T) {
	for name, allowed := range map[string]bool{"without permission": false, "with permission": true} {
		t.Run(name, func(t *testing.T) {
			deps, pid := seedApproved(t, "once.json", "twice.json")
			deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": allowed}}
			changed := func() []*model.Block {
				return []*model.Block{reviewedBlock("b1", "Goodbye", "fr", "Bonjour", model.TargetStatusEstablished)}
			}
			once := governedPush{projectID: pid, actor: "u-other", item: "once.json", blocks: changed()}
			require.NoError(t, once.run(t, deps, "job-once"))
			assert.Equal(t, model.TargetStatusTranslated, storedTarget(t, deps, pid, "once.json", "fr"))
			twice := governedPush{projectID: pid, actor: "u-other", item: "twice.json", blocks: changed(), again: changed()}
			require.NoError(t, twice.run(t, deps, "job-twice"))
			assert.Equal(t, model.TargetStatusTranslated, storedTarget(t, deps, pid, "twice.json", "fr"))
		})
	}
}

// Two files can use one key. The approval in one file says nothing about the
// block in the other, whether the push names it by its key or by the row of
// the approved one.
func TestPushReviewGovernance_AnApprovalAnswersForItsOwnFile(t *testing.T) {
	deps, pid := seedApproved(t, "a.json")
	rows, err := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: pid, Stream: "main", ItemName: "a.json"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	gov, err := newPushGovernor(t.Context(), deps, pid, "main", "ws", "en", "u-other", nil, []stagedGroup{
		{ItemName: "a.json", Blocks: []*model.Block{reviewedBlock("b1", "Hello", "fr", "Bonjour", model.TargetStatusEstablished)}},
		{ItemName: "b.json", Blocks: []*model.Block{reviewedBlock("b1", "Hello", "fr", "Bonjour", model.TargetStatusEstablished)}},
	}, nil, nil, nil)
	require.NoError(t, err)
	byKey := reviewedBlock("b1", "Hello", "fr", "Bonjour", model.TargetStatusEstablished)
	byRow := reviewedBlock(rows[0].ID, "Hello", "fr", "Bonjour", model.TargetStatusEstablished)
	assert.Equal(t, rows[0].ID, gov.rowFor("a.json", byKey))
	assert.Equal(t, rows[0].ID, gov.rowFor("a.json", byRow))
	assert.Empty(t, gov.rowFor("b.json", byKey))
	assert.Empty(t, gov.rowFor("b.json", byRow))
	assert.Empty(t, gov.rowFor("", byKey), "a block with no file names a row by its id alone")

	deps.ReviewAuthority = pushAuthority{review: map[string]bool{}}
	staged := []stagedGroup{
		{ItemName: "a.json", Blocks: []*model.Block{byKey}},
		{ItemName: "b.json", Blocks: []*model.Block{byRow}},
	}
	gov, err = newPushGovernor(t.Context(), deps, pid, "main", "ws", "en", "u-other", &PushReviewReach{}, staged, nil, nil, nil)
	require.NoError(t, err)
	gov.vetTargets(staged)
	fr := model.Variant("fr")
	held, _ := byKey.Edition(fr)
	assert.Equal(t, model.TargetStatusEstablished, model.TargetStatus(held.Status))
	other, _ := byRow.Edition(fr)
	assert.Equal(t, model.TargetStatusTranslated, model.TargetStatus(other.Status))
}

// A tone variant has wording, an approval and a writer of its own.
func TestPushReviewGovernance_AVariantIsJudgedByItsOwnWording(t *testing.T) {
	const item = "en.json"
	formal := model.EditionKey{Locale: "fr", Tone: "formal"}
	block := func(text string, status model.TargetStatus) *model.Block {
		b := reviewedBlock("b1", "Hello", "fr", "Bonjour", model.TargetStatusEstablished)
		b.SetEdition(formal, model.Edition{Runs: []model.Run{model.TextR(text)}, Status: model.Status(status)})
		return b
	}
	for name, tc := range map[string]struct {
		auth pushAuthority
		sent *model.Block
		want model.TargetStatus
	}{
		"withdrawing its approval without permission": {
			pushAuthority{}, block("Mes hommages", model.TargetStatusTranslated), model.TargetStatusEstablished,
		},
		"approving one's own new wording when the policy blocks it": {
			pushAuthority{review: map[string]bool{"fr": true}, mode: platauth.SoDBlock},
			block("Mes respects", model.TargetStatusEstablished), model.TargetStatusTranslated,
		},
	} {
		t.Run(name, func(t *testing.T) {
			deps, pid := seedApproved(t, item)
			require.NoError(t, governedPush{projectID: pid, actor: "u-reviewer", item: item,
				blocks: []*model.Block{block("Mes hommages", model.TargetStatusEstablished)}}.run(t, deps, "job-variant"))
			deps.ReviewAuthority = tc.auth
			require.NoError(t, governedPush{projectID: pid, actor: "u-other", item: item,
				blocks: []*model.Block{tc.sent}}.run(t, deps, "job-sent"))
			rows, err := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: pid, Stream: "main", ItemName: item})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			got, ok := rows[0].Block.Edition(formal)
			require.True(t, ok)
			assert.Equal(t, tc.want, model.TargetStatus(got.Status))
		})
	}
}

// An accepted approval of new wording is recorded, though the translation it
// replaces was approved too.
func TestPushReviewGovernance_AuditsANewApprovalOfNewWording(t *testing.T) {
	for name, decided := range map[string]bool{"on the block": false, "with its decision record": true} {
		t.Run(name, func(t *testing.T) {
			deps, pid := seedApproved(t, "en.json")
			bus := &recordingBus{}
			deps.EventBus = bus
			push := governedPush{projectID: pid, actor: "u-reviewer", item: "en.json",
				blocks: []*model.Block{reviewedBlock("b1", "Hello", "fr", "Salut", model.TargetStatusEstablished)}}
			if decided {
				push.decisions = []venue.UnitDecision{{
					ItemName: "en.json", Unit: "b1", Variant: "fr",
					Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
					Revision: frRevision("Salut"), Basis: srcRevision("Hello"), Updated: "2026-09-03T10:00:00Z",
				}}
			}
			require.NoError(t, push.run(t, deps, "job-salut"))
			events := pushDecided(t, bus)
			require.Len(t, events, 1)
			assert.Equal(t, "1", events[0].Data["decided"])
		})
	}
}

// formalBlock is unit b1 with an approved French translation and a formal
// variant of it.
func formalBlock(text string, status model.TargetStatus) *model.Block {
	b := reviewedBlock("b1", "Hello", "fr", "Bonjour", model.TargetStatusEstablished)
	b.SetEdition(model.EditionKey{Locale: "fr", Tone: "formal"},
		model.Edition{Runs: []model.Run{model.TextR(text)}, Status: model.Status(status)})
	return b
}

// storedFormal is the status the venue holds for the formal variant of b1.
func storedFormal(t *testing.T, deps *WorkerDeps, pid string) model.TargetStatus {
	t.Helper()
	rows, err := deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: pid, Stream: "main", ItemName: "en.json"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	got, ok := rows[0].Block.Edition(model.EditionKey{Locale: "fr", Tone: "formal"})
	require.True(t, ok)
	return model.TargetStatus(got.Status)
}

// A decision on a variant is compared with the revision that variant has.
func TestPushReviewGovernance_ADecisionOnAVariant(t *testing.T) {
	formal := model.EditionKey{Locale: "fr", Tone: "formal"}
	revision := model.RunsRevision(formal, []model.Run{model.TextR("Mes hommages")})
	decision := func(status model.TargetStatus, state string, at time.Time) []venue.UnitDecision {
		return []venue.UnitDecision{{
			ItemName: "en.json", Unit: "b1", Variant: variantText(formal), Status: string(status), ReviewState: state,
			Revision: revision, Basis: srcRevision("Hello"), Updated: at.UTC().Format(time.RFC3339),
		}}
	}
	approved := func(t *testing.T) (*WorkerDeps, string) {
		deps, pid := seedApproved(t, "en.json")
		require.NoError(t, governedPush{projectID: pid, actor: "u-reviewer", item: "en.json",
			blocks:    []*model.Block{formalBlock("Mes hommages", model.TargetStatusEstablished)},
			decisions: decision(model.TargetStatusEstablished, venue.ReviewStateApproved, time.Now()),
		}.run(t, deps, "job-formal"))
		require.Equal(t, model.TargetStatusEstablished, storedFormal(t, deps, pid))
		return deps, pid
	}

	t.Run("a withdrawal sent alone needs review permission", func(t *testing.T) {
		for allowed, want := range map[bool]model.TargetStatus{
			false: model.TargetStatusEstablished, true: model.TargetStatusTranslated,
		} {
			deps, pid := approved(t)
			deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": allowed}}
			require.NoError(t, governedPush{projectID: pid, actor: "u-other", item: "en.json",
				decisions: decision(model.TargetStatusTranslated, "", time.Now().Add(time.Minute)),
			}.run(t, deps, "job-withdraw"))
			assert.Equal(t, want, storedFormal(t, deps, pid), "permission: %v", allowed)
			d, ok := heldDecision(t, deps, pid, "b1", variantText(formal))
			require.True(t, ok)
			assert.Equal(t, string(want), d.Status, "permission: %v", allowed)
		}
	})

	t.Run("a rejection of the wording the venue holds is not stale", func(t *testing.T) {
		deps, pid := approved(t)
		require.NoError(t, governedPush{projectID: pid, actor: "u-reviewer", item: "en.json",
			decisions: decision(model.TargetStatusTranslated, venue.ReviewStateRejected, time.Now().Add(time.Minute)),
		}.run(t, deps, "job-reject"))
		assert.True(t, jobGovernance(t, deps, "push-job-reject").Empty())
		d, ok := heldDecision(t, deps, pid, "b1", variantText(formal))
		require.True(t, ok)
		assert.Equal(t, venue.ReviewStateRejected, d.ReviewState)
	})
}

// The author of a variant is the one who wrote that variant, in a later push
// too, and whoever wrote another variant of the language is not.
func TestPushReviewGovernance_AVariantHasItsOwnAuthor(t *testing.T) {
	for approver, want := range map[string]model.TargetStatus{
		"u-writer":   model.TargetStatusTranslated,
		"u-reviewer": model.TargetStatusEstablished,
	} {
		t.Run(approver, func(t *testing.T) {
			// u-reviewer pushed the language's own translation.
			deps, pid := seedApproved(t, "en.json")
			deps.ReviewAuthority = pushAuthority{review: map[string]bool{"fr": true}, mode: platauth.SoDBlock}
			require.NoError(t, governedPush{projectID: pid, actor: "u-writer", item: "en.json",
				blocks: []*model.Block{formalBlock("Mes hommages", model.TargetStatusTranslated)}}.run(t, deps, "job-write"))
			require.NoError(t, governedPush{projectID: pid, actor: approver, item: "en.json",
				blocks: []*model.Block{formalBlock("Mes hommages", model.TargetStatusEstablished)}}.run(t, deps, "job-approve"))
			assert.Equal(t, want, storedFormal(t, deps, pid))
		})
	}
}
