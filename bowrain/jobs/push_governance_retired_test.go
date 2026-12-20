package jobs

import (
	"cmp"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// approvedFile is a file of main whose "Hello" has an approved French
// translation, and a worker that judges each push by what its pusher may
// review.
type approvedFile struct {
	deps *WorkerDeps
	pid  string
	jobs int
}

const (
	approvedItem   = "en.json"
	approvedLocale = "fr"
)

func newApprovedFile(t *testing.T) *approvedFile {
	t.Helper()
	f := &approvedFile{deps: newTestWorkerDeps(t), pid: "approved-file"}
	require.NoError(t, f.deps.ContentStore.CreateProject(t.Context(),
		&store.Project{ID: f.pid, Name: "Approved", DefaultSourceLanguage: "en"}))
	f.push(t, true, governedPush{
		blocks: []*model.Block{
			reviewedBlock("hello", "Hello", approvedLocale, "Bonjour", model.TargetStatusEstablished),
			reviewedBlock("bye", "Bye", approvedLocale, "Au revoir", model.TargetStatusTranslated),
		},
		decisions: []venue.UnitDecision{approvalOfHello("hello", "2026-12-01T10:00:00Z")},
	})
	require.Equal(t, model.TargetStatusEstablished, f.status(t, "hello"))
	return f
}

func approvalOfHello(unit, at string) venue.UnitDecision {
	return venue.UnitDecision{
		ItemName: approvedItem, Unit: unit, Variant: approvedLocale,
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
		DecidedBy: "u-reviewer", Revision: frRevision("Bonjour"), Basis: srcRevision("Hello"), Updated: at,
	}
}

// withdrawalOfHello is the record a checkout that lowered the approval sends.
func withdrawalOfHello(unit string) venue.UnitDecision {
	d := approvalOfHello(unit, "2026-12-02T10:00:00Z")
	d.Status, d.ReviewState, d.DecidedBy = string(model.TargetStatusTranslated), "", ""
	return d
}

// push sends one push as a person who may review French, or may not.
func (f *approvedFile) push(t *testing.T, mayReview bool, p governedPush) venue.PushGovernance {
	t.Helper()
	f.deps.ReviewAuthority = pushAuthority{review: map[string]bool{approvedLocale: mayReview}}
	p.projectID, p.item, p.actor = f.pid, approvedItem, "u-pusher"
	f.jobs++
	job := "job-" + string(rune('a'+f.jobs))
	require.NoError(t, p.run(t, f.deps, job))
	return jobGovernance(t, f.deps, "push-"+job)
}

// retire retires the file, and returns it without the approved paragraph when
// partly is set.
func (f *approvedFile) retire(t *testing.T, partly bool) {
	t.Helper()
	require.NoError(t, f.deps.ContentStore.(store.PushApplyStore).ApplyPush(t.Context(), func(tx store.PushApplier) error {
		_, err := tx.RetireItems(t.Context(), f.pid, []string{approvedItem})
		return err
	}))
	if partly {
		f.push(t, false, governedPush{blocks: []*model.Block{
			reviewedBlock("bye", "Bye", approvedLocale, "Au revoir", model.TargetStatusTranslated)}})
		require.Nil(t, f.row(t, "hello"))
		require.NotNil(t, f.row(t, "bye"))
	}
}

func (f *approvedFile) row(t *testing.T, unit string) *venue.StoredBlock {
	t.Helper()
	return f.rowOn(t, "main", unit)
}

func (f *approvedFile) rowOn(t *testing.T, stream, unit string) *venue.StoredBlock {
	t.Helper()
	rows, err := f.deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{
		ProjectID: f.pid, Stream: stream, ItemName: approvedItem})
	require.NoError(t, err)
	for _, r := range rows {
		if r.SourceID == unit {
			return r
		}
	}
	return nil
}

func (f *approvedFile) status(t *testing.T, unit string) model.TargetStatus {
	t.Helper()
	row := f.row(t, unit)
	require.NotNil(t, row)
	target, ok := row.Block.Edition(model.Variant(approvedLocale))
	require.True(t, ok)
	return model.TargetStatus(target.Status)
}

func assertWithdrawalRefused(t *testing.T, report venue.PushGovernance) {
	t.Helper()
	require.Len(t, report.Refusals, 1)
	assert.Equal(t, venue.VerdictDemotion, report.Refusals[0].Kind)
	assert.Equal(t, 1, report.Refusals[0].Count)
}

// Every way a retired approval comes back to main puts it in front of the
// review gate. A push that lowers it as it returns is refused for a person who
// may not review the language, and accepted for one who may.
func TestARetiredApprovalIsWithdrawnOnlyWithReviewPermission(t *testing.T) {
	lowered := func(id string) *model.Block {
		return reviewedBlock(id, "Hello", approvedLocale, "Bonjour", model.TargetStatusTranslated)
	}
	cases := []struct {
		name string
		// prepare retires the approval and leaves it where the case has it.
		prepare func(t *testing.T, f *approvedFile)
		push    governedPush
		unit    string
	}{
		{
			name:    "the whole file returns",
			prepare: func(t *testing.T, f *approvedFile) { f.retire(t, false) },
			push:    governedPush{blocks: []*model.Block{lowered("hello")}},
			unit:    "hello",
		},
		{
			name:    "the paragraph returns to a live file",
			prepare: func(t *testing.T, f *approvedFile) { f.retire(t, true) },
			push:    governedPush{blocks: []*model.Block{lowered("hello")}},
			unit:    "hello",
		},
		{
			name:    "the paragraph returns under another key, with its record",
			prepare: func(t *testing.T, f *approvedFile) { f.retire(t, true) },
			push: governedPush{
				blocks: []*model.Block{lowered("greeting")}, decisions: []venue.UnitDecision{withdrawalOfHello("greeting")}},
			unit: "greeting",
		},
		{
			name:    "the paragraph returns under a resolved key beside its name",
			prepare: func(t *testing.T, f *approvedFile) { f.retire(t, true) },
			push: governedPush{blocks: []*model.Block{func() *model.Block {
				b := lowered("tu1")
				b.Name, b.Key = "greeting", "u-hello"
				return b
			}()}},
			unit: "u-hello",
		},
		{
			name: "a row an earlier server wrote takes the language it lacks",
			prepare: func(t *testing.T, f *approvedFile) {
				f.retire(t, false)
				f.secondCopy(t)
			},
			push: governedPush{blocks: []*model.Block{lowered("hello")}},
			unit: "hello",
		},
		{
			name: "a row an editor saved takes the language it lacks",
			prepare: func(t *testing.T, f *approvedFile) {
				id := f.row(t, "hello").ID
				f.retire(t, true)
				saved := &model.Block{ID: id, Name: "hello", Translatable: true}
				saved.SetSourceText("Hello")
				require.NoError(t, f.deps.ContentStore.StoreBlocks(t.Context(), f.pid, "main", []*model.Block{saved}))
			},
			push: governedPush{blocks: []*model.Block{lowered("hello")}},
			unit: "hello",
		},
		{
			name: "it was approved while it was retired",
			prepare: func(t *testing.T, f *approvedFile) {
				f.push(t, true, governedPush{blocks: []*model.Block{lowered("hello")}, decisions: []venue.UnitDecision{withdrawalOfHello("hello")}})
				require.Equal(t, model.TargetStatusTranslated, f.status(t, "hello"))
				f.retire(t, true)
				f.push(t, true, governedPush{decisions: []venue.UnitDecision{approvalOfHello("hello", "2026-12-03T10:00:00Z")}})
			},
			push: governedPush{blocks: []*model.Block{lowered("hello")}},
			unit: "hello",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("refused without it", func(t *testing.T) {
				f := newApprovedFile(t)
				tc.prepare(t, f)
				assertWithdrawalRefused(t, f.push(t, false, tc.push))
				assert.Equal(t, model.TargetStatusEstablished, f.status(t, tc.unit))
				d, ok := heldDecision(t, f.deps, f.pid, tc.unit, approvedLocale)
				require.True(t, ok)
				assert.Equal(t, venue.ReviewStateApproved, d.ReviewState)
			})
			t.Run("accepted with it", func(t *testing.T) {
				f := newApprovedFile(t)
				tc.prepare(t, f)
				assert.True(t, f.push(t, true, tc.push).Empty())
				assert.Equal(t, model.TargetStatusTranslated, f.status(t, tc.unit))
			})
		})
	}
}

// secondCopy gives main a row of the retired file that holds no French, as a
// server that knows no retired items writes it.
func (f *approvedFile) secondCopy(t *testing.T) {
	t.Helper()
	b := &model.Block{ID: "hello", Name: "hello", Translatable: true}
	b.SetSourceText("Hello")
	require.NoError(t, f.deps.ContentStore.StoreBlocksForItem(t.Context(), f.pid, "main", "elsewhere.json", []*model.Block{b}))
	_, err := f.deps.ContentStore.(*bstore.PostgresStore).DB().ExecContext(t.Context(), `UPDATE blocks SET item_name=$2,
		item_id=(SELECT id FROM items WHERE project_id=$1 AND stream='main' AND name=$2)
		WHERE project_id=$1 AND stream='main' AND item_name='elsewhere.json'`, f.pid, approvedItem)
	require.NoError(t, err)
}

// A decision record alone withdraws an approval on a unit main holds no row
// of. The same permission answers for it, and a paragraph that returns then
// returns the way the ledger has it.
func TestADecisionAloneWithdrawsAnApprovalOnlyWithReviewPermission(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, f *approvedFile)
		gone    bool // the block is deleted, so nothing returns
	}{
		{"the file is retired", func(t *testing.T, f *approvedFile) { f.retire(t, false) }, false},
		{"the file returned without the paragraph", func(t *testing.T, f *approvedFile) { f.retire(t, true) }, false},
		{"it was approved after it was retired", func(t *testing.T, f *approvedFile) {
			f.push(t, true, governedPush{decisions: []venue.UnitDecision{withdrawalOfHello("hello")}})
			f.retire(t, true)
			f.push(t, true, governedPush{decisions: []venue.UnitDecision{approvalOfHello("hello", "2026-12-03T10:00:00Z")}})
		}, false},
		{"the paragraph was removed from the file", func(t *testing.T, f *approvedFile) {
			n, err := f.deps.ContentStore.PruneItemBlocks(t.Context(), f.pid, "main", approvedItem, []string{"bye"})
			require.NoError(t, err)
			require.Equal(t, 1, n)
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, mayReview := range []bool{false, true} {
				f := newApprovedFile(t)
				tc.prepare(t, f)
				withdrawal := withdrawalOfHello("hello")
				withdrawal.Updated = "2026-12-04T10:00:00Z"
				report := f.push(t, mayReview, governedPush{decisions: []venue.UnitDecision{withdrawal}})
				d, ok := heldDecision(t, f.deps, f.pid, "hello", approvedLocale)
				require.True(t, ok)
				want := model.TargetStatusTranslated
				if mayReview {
					assert.True(t, report.Empty())
					assert.Empty(t, d.ReviewState)
				} else {
					assertWithdrawalRefused(t, report)
					assert.Equal(t, venue.ReviewStateApproved, d.ReviewState)
					want = model.TargetStatusEstablished
				}
				if tc.gone {
					continue
				}
				back := &model.Block{ID: "hello", Name: "hello", Translatable: true}
				back.SetSourceText("Hello")
				f.push(t, false, governedPush{blocks: []*model.Block{back}})
				assert.Equal(t, want, f.status(t, "hello"))
			}
		})
	}
}

// A paragraph with other words at the key of a retired one is new, and an
// approval it arrives with is judged as new, though its translation reads the
// same as the approved one.
func TestAnApprovalAtARetiredKeyIsJudged(t *testing.T) {
	for _, key := range []string{"hello", "welcome"} {
		t.Run(key, func(t *testing.T) {
			f := newApprovedFile(t)
			id := f.row(t, "hello").ID
			f.retire(t, true)
			other := reviewedBlock(key, "Good day", approvedLocale, "Bonjour", model.TargetStatusEstablished)
			other.ID = id // as a checkout that pulled the row names it
			report := f.push(t, false, governedPush{blocks: []*model.Block{other}})
			require.Len(t, report.Refusals, 1)
			assert.Equal(t, venue.VerdictApproval, report.Refusals[0].Kind)
			assert.Equal(t, model.TargetStatusTranslated, f.status(t, key))
			assert.NotNil(t, f.rowOn(t, store.StreamRetired, "hello"), "the retired paragraph stays retired")
		})
	}
}

// Two paragraphs with the same words return each to a row of its own, with
// the translation that row held, whichever chunk brings them.
func TestParagraphsWithTheSameWordsReturnToRowsOfTheirOwn(t *testing.T) {
	plain := func(key string) *model.Block {
		b := &model.Block{ID: key, Name: key, Translatable: true}
		b.SetSourceText("Hello")
		return b
	}
	for _, keys := range [][]string{{"new", "again"}, {"new", "newer"}} {
		f := newApprovedFile(t)
		f.push(t, true, governedPush{blocks: []*model.Block{
			reviewedBlock("again", "Hello", approvedLocale, "Salut", model.TargetStatusTranslated)}})
		push := f.deps.ContentStore.(store.PushApplyStore)
		// The order of the file is the reverse of the order of the row ids.
		order := []string{"bye", "again", "hello"}
		slices.SortFunc(order, func(a, b string) int { return cmp.Compare(f.row(t, b).ID, f.row(t, a).ID) })
		require.NoError(t, push.ApplyPush(t.Context(), func(tx store.PushApplier) error {
			return tx.SetBlockOrder(t.Context(), f.pid, "main", approvedItem, order)
		}))
		held := map[string]string{
			f.row(t, "hello").ID: f.row(t, "hello").Block.TargetText(approvedLocale),
			f.row(t, "again").ID: f.row(t, "again").Block.TargetText(approvedLocale),
		}
		f.retire(t, true)
		blocks := []*model.Block{plain(keys[0]), plain(keys[1])}
		require.NoError(t, push.ApplyPush(t.Context(), func(tx store.PushApplier) error {
			_, _, err := (&identityPlan{}).applyReturns(t.Context(), tx, f.pid, "main",
				[]stagedGroup{{ItemName: approvedItem, Blocks: blocks[:1]}, {ItemName: approvedItem, Blocks: blocks[1:]}})
			return err
		}))
		got := map[string]string{}
		for _, key := range keys {
			row := f.row(t, key)
			require.NotNil(t, row, "%s returns", key)
			got[row.ID] = row.Block.TargetText(approvedLocale)
		}
		assert.Equal(t, held, got, "each paragraph returns to a retired row of its own, with its translation")
		if keys[1] == "again" {
			assert.Equal(t, "Salut", f.row(t, "again").Block.TargetText(approvedLocale), "a paragraph that kept its key has its own row")
		}
	}
}

// A block saved by its row id after its file was retired stands when the file
// returns, so it cannot take the place of the approval either.
func TestASavedRowDoesNotReplaceARetiredApproval(t *testing.T) {
	f := newApprovedFile(t)
	id := f.row(t, "hello").ID
	f.retire(t, true)
	b := reviewedBlock(id, "Hello", approvedLocale, "Bonjour", model.TargetStatusTranslated)
	b.Name = "hello"
	f.deps.ReviewAuthority = pushAuthority{review: map[string]bool{}}
	require.NoError(t, governedPush{projectID: f.pid, actor: "u-pusher", blocks: []*model.Block{b}}.run(t, f.deps, "job-loose"))
	assertWithdrawalRefused(t, jobGovernance(t, f.deps, "push-job-loose"))

	back := &model.Block{ID: "hello", Name: "hello", Translatable: true}
	back.SetSourceText("Hello")
	f.push(t, false, governedPush{blocks: []*model.Block{back}})
	assert.Equal(t, model.TargetStatusEstablished, f.status(t, "hello"))
}

// Who wrote a translation by hand is known under the key the paragraph returns
// with, so separation of duties holds across the retirement.
func TestTheWriterOfARetiredTranslationIsKnownUnderItsNewKey(t *testing.T) {
	f := newApprovedFile(t)
	// Ada wrote it on a checkout. The translation itself came with another
	// person's push, so only the record of writes names her.
	require.NoError(t, governedPush{projectID: f.pid, actor: "u-ada", item: approvedItem, writes: []venue.EditionWrite{{ItemName: approvedItem, Unit: "bye", Variant: approvedLocale,
		Revision: frRevision("Au revoir"), Writer: venue.WriterPerson, Origin: "apply"}}}.run(t, f.deps, "job-write"))
	f.retire(t, false)
	f.deps.ReviewAuthority = pushAuthority{review: map[string]bool{approvedLocale: true}, mode: platauth.SoDBlock}
	require.NoError(t, governedPush{projectID: f.pid, actor: "u-ada", item: approvedItem, blocks: []*model.Block{
		reviewedBlock("farewell", "Bye", approvedLocale, "Au revoir", model.TargetStatusEstablished)}}.run(t, f.deps, "job-own"))
	report := jobGovernance(t, f.deps, "push-job-own")
	require.Len(t, report.Refusals, 1)
	assert.Equal(t, venue.RefusedSeparationOfDuties, report.Refusals[0].Reason)
	assert.Equal(t, model.TargetStatusTranslated, f.status(t, "farewell"))
}

// The gate finds the row of a live block by the key a checkout resolved for
// it, which its name does not say.
func TestAWithdrawalOnABlockWithAResolvedKeyIsJudged(t *testing.T) {
	f := newApprovedFile(t)
	keyed := func(status model.TargetStatus) *model.Block {
		b := reviewedBlock("tu9", "Hello again", approvedLocale, "Rebonjour", status)
		b.Name, b.Key = "again", "u-again"
		return b
	}
	assert.True(t, f.push(t, true, governedPush{blocks: []*model.Block{keyed(model.TargetStatusEstablished)}}).Empty())
	require.Equal(t, model.TargetStatusEstablished, f.status(t, "u-again"))
	report := f.push(t, false, governedPush{blocks: []*model.Block{keyed(model.TargetStatusTranslated)}})
	assertWithdrawalRefused(t, report)
	require.Len(t, report.Units, 1)
	assert.Equal(t, "u-again", report.Units[0].Unit)
	assert.Equal(t, model.TargetStatusEstablished, f.status(t, "u-again"))
}

// A push that moves a file is judged against the approvals the file moves
// with, on its blocks and in its records.
func TestAWithdrawalInAFileThatMovesIsJudged(t *testing.T) {
	const at = "moved.json"
	for _, record := range []bool{false, true} {
		for _, mayReview := range []bool{false, true} {
			f := newApprovedFile(t)
			f.deps.ReviewAuthority = pushAuthority{review: map[string]bool{approvedLocale: mayReview}}
			blocks := []*pb.SyncBlock{
				venue.BlockToProto(reviewedBlock("hello", "Hello", approvedLocale, "Bonjour", model.TargetStatusTranslated), at),
				venue.BlockToProto(reviewedBlock("bye", "Bye", approvedLocale, "Au revoir", model.TargetStatusTranslated), at),
			}
			manifest := declaring([]string{"**"}, treeOf(map[string][]*pb.SyncBlock{at: blocks}))
			manifest["actor_id"], manifest["actor_review"] = "u-pusher", PushReviewReach{Review: true}
			if record {
				blocks = nil
				d := withdrawalOfHello("hello")
				d.ItemName = at
				manifest["decisions"] = []venue.UnitDecision{d}
			}
			job := uploadPush(t, f.deps, "job-move", f.pid, blocks, manifest)
			require.NoError(t, ProcessSyncPushJobForTest(t.Context(), f.deps, job.ID))

			rows, err := f.deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.pid, Stream: "main", ItemName: at})
			require.NoError(t, err)
			require.Len(t, rows, 2)
			for _, r := range rows {
				if r.SourceID != "hello" {
					continue
				}
				target, _ := r.Block.Edition(model.Variant(approvedLocale))
				want := model.TargetStatusTranslated
				if !mayReview {
					want = model.TargetStatusEstablished
					assertWithdrawalRefused(t, jobGovernance(t, f.deps, job.PushID))
				}
				assert.Equal(t, want, model.TargetStatus(target.Status), "record %v, review %v", record, mayReview)
			}
		}
	}
}

// An approval of a tone variant is judged as that variant when its file is
// retired: by the block that brings it back, and by the record alone.
func TestARetiredApprovalOfAVariantIsWithdrawnOnlyWithReviewPermission(t *testing.T) {
	formal := model.EditionKey{Locale: approvedLocale, Tone: "formal"}
	runs := []model.Run{model.TextR("Mes hommages")}
	block := func(status model.TargetStatus) *model.Block {
		b := reviewedBlock("hello", "Hello", approvedLocale, "Bonjour", model.TargetStatusEstablished)
		b.SetEdition(formal, model.Edition{Runs: runs, Status: model.Status(status)})
		return b
	}
	record := func(status model.TargetStatus, state, at string) venue.UnitDecision {
		return venue.UnitDecision{
			ItemName: approvedItem, Unit: "hello", Variant: variantText(formal), Status: string(status), ReviewState: state,
			Revision: model.RunsRevision(formal, runs), Basis: srcRevision("Hello"), Updated: at,
		}
	}
	withdrawal := record(model.TargetStatusTranslated, "", "2026-12-04T10:00:00Z")
	for name, c := range map[string]struct {
		partly bool
		push   governedPush
	}{
		"the block":        {push: governedPush{blocks: []*model.Block{block(model.TargetStatusTranslated)}}},
		"the record alone": {partly: true, push: governedPush{decisions: []venue.UnitDecision{withdrawal}}},
	} {
		for _, mayReview := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				f := newApprovedFile(t)
				f.push(t, true, governedPush{
					blocks:    []*model.Block{block(model.TargetStatusEstablished)},
					decisions: []venue.UnitDecision{record(model.TargetStatusEstablished, venue.ReviewStateApproved, "2026-12-03T10:00:00Z")},
				})
				d, ok := heldDecision(t, f.deps, f.pid, "hello", variantText(formal))
				require.True(t, ok)
				require.Equal(t, string(model.TargetStatusEstablished), d.Status)
				f.retire(t, c.partly)

				report := f.push(t, mayReview, c.push)
				if mayReview {
					assert.Empty(t, report.Refusals)
				} else {
					assertWithdrawalRefused(t, report)
				}
				if c.partly {
					d, ok = heldDecision(t, f.deps, f.pid, "hello", variantText(formal))
					require.True(t, ok)
					assert.Equal(t, mayReview, d.Status == string(model.TargetStatusTranslated))
					return
				}
				got, ok := f.row(t, "hello").Block.Edition(formal)
				require.True(t, ok)
				assert.Equal(t, mayReview, got.Status == model.Status(model.TargetStatusTranslated))
			})
		}
	}
}
