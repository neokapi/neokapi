package jobs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/review"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A push is judged from what the venue holds once its files have returned,
// whatever part of a file came back before and whatever key a paragraph
// returns under. Each change is refused for a person who may not review the
// language and accepted for one who may.
func TestAPushIsJudgedAfterItsFilesReturn(t *testing.T) {
	lowered := func(key string) *model.Block {
		return reviewedBlock(key, "Hello", approvedLocale, "Bonjour", model.TargetStatusTranslated)
	}
	cases := []struct {
		name string
		push governedPush
		// unit is the key the approval is held under once the push applies.
		unit string
		// blockLands reports whether a block of the unit is on main after the
		// push, so its rung can be read.
		blockLands bool
	}{
		{
			name:       "partial return, then the block at a lower rung",
			push:       governedPush{blocks: []*model.Block{lowered("hello")}},
			unit:       "hello",
			blockLands: true,
		},
		// No block returns here, so the order of the gate and the returns
		// cannot change the verdict: the ledger is kept by unit while the
		// paragraph is retired. The case guards the refusal itself.
		{
			name: "partial return, then a decision only",
			push: governedPush{decisions: []venue.UnitDecision{withdrawalOfHello("hello")}},
			unit: "hello",
		},
		{
			name: "return under a new key with a lower decision",
			push: governedPush{
				blocks:    []*model.Block{reviewedBlock("greeting", "Hello", approvedLocale, "Bonjour", model.TargetStatusEstablished)},
				decisions: []venue.UnitDecision{withdrawalOfHello("greeting")},
			},
			unit:       "greeting",
			blockLands: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, mayReview := range []bool{false, true} {
				f := newApprovedFile(t)
				f.retire(t, true)
				report := f.push(t, mayReview, tc.push)
				d, ok := heldDecision(t, f.deps, f.pid, tc.unit, approvedLocale)
				require.True(t, ok, "the decision is held under %q", tc.unit)
				want := model.TargetStatusTranslated
				if mayReview {
					assert.Empty(t, report.Refusals)
					if len(tc.push.decisions) > 0 {
						assert.Empty(t, d.ReviewState)
					}
				} else {
					assertWithdrawalRefused(t, report)
					assert.Equal(t, venue.ReviewStateApproved, d.ReviewState)
					want = model.TargetStatusEstablished
				}
				if tc.blockLands {
					assert.Equal(t, want, f.status(t, tc.unit), "may review %v", mayReview)
				}
			}
		})
	}
}

// A row main holds that takes a language from a retired copy takes who wrote
// it too, so the writer cannot approve their own translation once it is back.
func TestALiveRowThatTakesARetiredTranslationKeepsItsWriter(t *testing.T) {
	const writer, colleague = "u-writer", "u-colleague"
	for _, approver := range []string{writer, colleague} {
		t.Run(approver, func(t *testing.T) {
			f := newApprovedFile(t)
			f.deps.ReviewAuthority = pushAuthority{review: map[string]bool{approvedLocale: true}, mode: platauth.SoDBlock}
			require.NoError(t, governedPush{projectID: f.pid, actor: writer, item: approvedItem, blocks: []*model.Block{
				reviewedBlock("bye", "Bye", approvedLocale, "Salut", model.TargetStatusTranslated)}}.run(t, f.deps, "job-write"))
			f.retire(t, false)
			b := &model.Block{ID: "bye", Name: "bye", Translatable: true}
			b.SetSourceText("Bye")
			require.NoError(t, f.deps.ContentStore.StoreBlocksForItem(t.Context(), f.pid, "main", "elsewhere.json", []*model.Block{b}))
			f.moveRows(t, "elsewhere.json", approvedItem)
			copyRow := f.row(t, "bye")
			require.NotNil(t, copyRow)
			_, held := copyRow.Block.Edition(model.Variant(approvedLocale))
			require.False(t, held, "main's row holds no French before the push")

			require.NoError(t, governedPush{projectID: f.pid, actor: approver, item: approvedItem, blocks: []*model.Block{
				reviewedBlock("bye", "Bye", approvedLocale, "Salut", model.TargetStatusEstablished)}}.run(t, f.deps, "job-approve"))
			report := jobGovernance(t, f.deps, "push-job-approve")
			assert.Equal(t, copyRow.ID, f.row(t, "bye").ID, "the translation fills the row main holds")
			if approver == writer {
				require.Len(t, report.Refusals, 1)
				assert.Equal(t, venue.RefusedSeparationOfDuties, report.Refusals[0].Reason)
				assert.Equal(t, model.TargetStatusTranslated, f.status(t, "bye"))
				return
			}
			assert.Empty(t, report.Refusals)
			assert.Equal(t, model.TargetStatusEstablished, f.status(t, "bye"))
		})
	}
}

// moveRows files main's rows of one item under another, as a server that knows
// no retired items writes a file it brings back.
func (f *approvedFile) moveRows(t *testing.T, from, to string) {
	t.Helper()
	_, err := f.deps.ContentStore.(*bstore.PostgresStore).DB().ExecContext(t.Context(), `UPDATE blocks SET item_name=$3,
		item_id=(SELECT id FROM items WHERE project_id=$1 AND stream='main' AND name=$3)
		WHERE project_id=$1 AND stream='main' AND item_name=$2`, f.pid, from, to)
	require.NoError(t, err)
}

// A block of no item pushed beside a file that returns is judged against the
// row as the return leaves it. Here the return fills a row main holds with the
// approved French, so lowering it through that row's id is a withdrawal.
func TestABlockOfNoItemBesideAReturningFileIsJudged(t *testing.T) {
	for _, mayReview := range []bool{false, true} {
		f := newApprovedFile(t)
		f.retire(t, false)
		copyOf := &model.Block{ID: "hello", Name: "hello", Translatable: true}
		copyOf.SetSourceText("Hello")
		require.NoError(t, f.deps.ContentStore.StoreBlocksForItem(t.Context(), f.pid, "main", "elsewhere.json", []*model.Block{copyOf}))
		f.moveRows(t, "elsewhere.json", approvedItem)
		id := f.row(t, "hello").ID

		back := &model.Block{ID: "hello", Name: "hello", Translatable: true}
		back.SetSourceText("Hello")
		loose := reviewedBlock(id, "Hello", approvedLocale, "Bonjour", model.TargetStatusTranslated)
		report := f.push(t, mayReview, governedPush{blocks: []*model.Block{back}, loose: []*model.Block{loose}})
		want := model.TargetStatusTranslated
		if !mayReview {
			assertWithdrawalRefused(t, report)
			want = model.TargetStatusEstablished
		}
		assert.Equal(t, id, f.row(t, "hello").ID, "the return fills the row main holds")
		assert.Equal(t, want, f.status(t, "hello"), "may review %v", mayReview)
	}
}

// A block of no item names its row by id alone. Sent as approved with other
// wording than a retired row with its id, or with the key of a row whose id it
// does not carry, its approval is new, and lands as translated for a person
// who may not review the language. No file returns in these pushes, so they
// guard which row the gate reads, not when it reads it.
func TestABlockOfNoItemIsJudgedByItsOwnID(t *testing.T) {
	cases := map[string]func(t *testing.T, f *approvedFile) governedPush{
		"a retired row's id, other wording": func(t *testing.T, f *approvedFile) governedPush {
			id := f.row(t, "hello").ID
			f.retire(t, true)
			return governedPush{loose: []*model.Block{
				reviewedBlock(id, "Hello", approvedLocale, "Salut", model.TargetStatusEstablished)}}
		},
		// The file comes in the same push unchanged, so the gate holds the
		// row whose key the block carries.
		"another row's key, its own id": func(t *testing.T, f *approvedFile) governedPush {
			b := reviewedBlock("row-of-its-own", "Hello", approvedLocale, "Bonjour", model.TargetStatusEstablished)
			b.Name = "hello"
			return governedPush{
				blocks: []*model.Block{
					reviewedBlock("hello", "Hello", approvedLocale, "Bonjour", model.TargetStatusEstablished),
					reviewedBlock("bye", "Bye", approvedLocale, "Au revoir", model.TargetStatusTranslated),
				},
				loose: []*model.Block{b},
			}
		},
	}
	for name, push := range cases {
		t.Run(name, func(t *testing.T) {
			for _, mayReview := range []bool{false, true} {
				f := newApprovedFile(t)
				p := push(t, f)
				b := p.loose[0]
				report := f.push(t, mayReview, p)
				rows, err := f.deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.pid, Stream: "main", IDs: []string{b.ID}})
				require.NoError(t, err)
				require.Len(t, rows, 1)
				target, ok := rows[0].Block.Edition(model.Variant(approvedLocale))
				require.True(t, ok)
				if mayReview {
					assert.Empty(t, report.Refusals)
					assert.Equal(t, model.TargetStatusEstablished, model.TargetStatus(target.Status))
					continue
				}
				require.Len(t, report.Refusals, 1)
				assert.Equal(t, venue.VerdictApproval, report.Refusals[0].Kind)
				assert.Equal(t, model.TargetStatusTranslated, model.TargetStatus(target.Status))
			}
		})
	}
}

// countingAuthority answers every language yes and counts the lookups.
type countingAuthority struct {
	pushAuthority
	asked *[]string
}

func (a countingAuthority) AllowsLanguage(_ context.Context, q review.Query) (bool, error) {
	*a.asked = append(*a.asked, q.Locale)
	return true, nil
}

// The pusher's review permission is looked up before the transition, for every
// language the push names. A language the gate is asked about in the
// transition and was not looked up is refused, and nothing is looked up then.
func TestALanguageNotLookedUpBeforeTheTransitionIsRefused(t *testing.T) {
	var asked []string
	deps := &WorkerDeps{ReviewAuthority: countingAuthority{asked: &asked}}
	french := []stagedGroup{{ItemName: "ui.json", Blocks: []*model.Block{
		reviewedBlock("save", "Save", "fr", "Enregistrer", model.TargetStatusEstablished)}}}
	g := preparePushGovernor(t.Context(), deps, "p1", "ws1", "en", "u-pusher", &PushReviewReach{Review: true}, french, nil, nil)
	assert.Equal(t, []string{"fr"}, asked)

	german := []stagedGroup{{ItemName: "ui.json", Blocks: []*model.Block{
		reviewedBlock("save", "Save", "fr", "Enregistrer", model.TargetStatusEstablished),
		reviewedBlock("open", "Open", "de", "Offnen", model.TargetStatusEstablished)}}}
	require.NoError(t, g.judge(t.Context(), emptyReads{}, "p1", "main", german, nil, nil))
	g.vetTargets(german)
	assert.Equal(t, []string{"fr"}, asked, "nothing is looked up in the transition")

	fr, _ := german[0].Blocks[0].Edition(model.Variant("fr"))
	de, _ := german[0].Blocks[1].Edition(model.Variant("de"))
	assert.Equal(t, model.TargetStatusEstablished, model.TargetStatus(fr.Status))
	assert.Equal(t, model.TargetStatusTranslated, model.TargetStatus(de.Status))
	report := g.report()
	require.Len(t, report.Refusals, 1)
	assert.Equal(t, "de", report.Refusals[0].Locale)
	assert.Equal(t, venue.RefusedNoReviewPermission, report.Refusals[0].Reason)
	require.NoError(t, g.err())
}

// emptyReads is a venue that holds nothing.
type emptyReads struct{}

func (emptyReads) GetBlocks(context.Context, store.BlockQuery) ([]*venue.StoredBlock, error) {
	return nil, nil
}

func (emptyReads) UnitDecisionsOf(context.Context, string, string, []store.ItemUnit) ([]venue.UnitDecision, error) {
	return nil, nil
}

func (emptyReads) EditionWriters(context.Context, string, string, []string) ([]store.EditionWriter, error) {
	return nil, nil
}

func (emptyReads) LastTargetAuthors(context.Context, string, string, []string, []string) (map[store.TargetRef]string, error) {
	return map[store.TargetRef]string{}, nil
}

func (emptyReads) TargetCredits(context.Context, string, string, []string, []string) (map[store.TargetRef]store.TargetCredit, error) {
	return map[store.TargetRef]store.TargetCredit{}, nil
}

// A block of no item that names a retired row by id is judged against the row
// with the approval recorded while it was retired.
func TestABlockOfNoItemIsJudgedByTheApprovalRecordedWhileItsRowWasRetired(t *testing.T) {
	for _, mayReview := range []bool{false, true} {
		f := newApprovedFile(t)
		id := f.row(t, "hello").ID
		f.push(t, true, governedPush{decisions: []venue.UnitDecision{withdrawalOfHello("hello")}})
		f.retire(t, true)
		f.push(t, true, governedPush{decisions: []venue.UnitDecision{approvalOfHello("hello", "2026-12-03T10:00:00Z")}})

		loose := reviewedBlock(id, "Hello", approvedLocale, "Bonjour", model.TargetStatusTranslated)
		loose.Name = "hello"
		report := f.push(t, mayReview, governedPush{loose: []*model.Block{loose}})
		if mayReview {
			assert.Empty(t, report.Refusals)
			continue
		}
		assertWithdrawalRefused(t, report)
	}
}
