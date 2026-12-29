package host

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// outdatedFixture is a finished project whose greeting has changed since its
// French translation was made or approved.
func outdatedFixture(t *testing.T, approvedBefore, byAFlow bool) *reapprovalFixture {
	t.Helper()
	f := newFileFixture(t)
	if byAFlow {
		recordFlowWrite(t, f.app, f.recipe, "locales/en/app.json", "fr", model.Origin{Kind: model.OriginAI})
	}
	if approvedBefore {
		changed, err := decideUnit(t.Context(), f.app, f.recipe, f.ref, ReviewDecisionApproved, "")
		require.NoError(t, err)
		require.True(t, changed)
	}
	f.rewriteSource(t, "Goodbye")
	return f
}

// An approval of a translation of an earlier original is refused without the
// revision of the current one, and the language stays below its gate. With that
// revision it applies, because a person can keep a translation that still fits.
func TestApprove_ATranslationOfAnEarlierTextNeedsTheCurrentOne(t *testing.T) {
	for name, tc := range map[string]struct{ approvedBefore, byAFlow bool }{
		"approved before": {approvedBefore: true, byAFlow: true},
		"never decided":   {byAFlow: true},
		"approved, from a file kapi did not make": {approvedBefore: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := outdatedFixture(t, tc.approvedBefore, tc.byAFlow)
			require.Equal(t, 1, f.staleUnits(t))
			svc, at, rev, err := readReviewUnit(t.Context(), f.app, f.recipe, f.ref)
			require.NoError(t, err)
			current, err := svc.Read(t.Context(), change.ReadRequest{Doc: at.Doc, Blocks: []string{at.Block}})
			require.NoError(t, err)
			require.Len(t, current.Blocks, 1)
			require.Equal(t, "Goodbye", current.Blocks[0].Text)
			approve := func(basis string) change.OpResult {
				res, err := svc.Apply(t.Context(), change.Set{Ops: []change.Op{{Kind: change.KindDecide, At: at, IfMatch: rev,
					Basis: basis, Body: &change.Decide{Outcome: change.OutcomeEstablish}}}}, reviewPerson)
				require.NoError(t, err)
				return res.Ops[0]
			}

			for _, basis := range []string{"", model.RunsRevision(model.EditionKey{}, []model.Run{model.TextR("Hello there")})} {
				op := approve(basis)
				require.Equal(t, change.OpRefused, op.Status)
				assert.Equal(t, change.CodeStale, op.Error.Code)
				assert.Equal(t, change.SubcodeEarlierOriginal, op.Error.Subcode)
				assert.Equal(t, "basis", op.Error.Field)
				assert.Contains(t, op.Error.Message, "made for an earlier text")
				assert.Contains(t, op.Error.Message, op.Current.Rev, "the message has the revision to send")
				assert.Equal(t, "Goodbye", op.Current.Text)
				assert.Equal(t, 1, f.staleUnits(t))
			}

			op := approve(current.Blocks[0].Rev)
			require.Equal(t, change.OpApplied, op.Status, "%+v", op.Error)
			assert.Zero(t, f.staleUnits(t))
		})
	}
}

// A correction and its approval in one change set approve the new wording.
func TestApprove_ACorrectionOfATranslationOfAnEarlierText(t *testing.T) {
	f := outdatedFixture(t, true, true)
	svc, at, rev, err := readReviewUnit(t.Context(), f.app, f.recipe, f.ref)
	require.NoError(t, err)
	text := "Au revoir"
	res, err := svc.Apply(t.Context(), change.Set{Ops: []change.Op{
		{Kind: change.KindSetContent, At: at, IfMatch: rev, Body: &change.SetContent{Text: &text}},
		{Kind: change.KindDecide, At: at, IfMatch: rev, Body: &change.Decide{Outcome: change.OutcomeEstablish}},
	}}, reviewPerson)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	assert.Zero(t, f.staleUnits(t))
}

// The review list marks the translation, and no other.
func TestReviewQueue_MarksATranslationOfAnEarlierText(t *testing.T) {
	f := newReapprovalFixture(t, "fp-produced")
	list := func() ReviewQueue {
		queue, err := f.app.ReviewQueue(t.Context(), f.recipe, "en", ReviewQueueOptions{})
		require.NoError(t, err)
		require.Len(t, queue.Pending, 1)
		return queue
	}
	assert.False(t, list().Pending[0].Stale)
	f.rewriteSource(t, "Goodbye")
	queue := list()
	assert.True(t, queue.Pending[0].Stale)
	var buf bytes.Buffer
	require.NoError(t, reviewQueueOutput{Pending: []reviewQueueRow{{ReviewQueueItem: queue.Pending[0]}}}.FormatText(&buf))
	assert.Contains(t, buf.String(), "fr · source changed")
	assert.Contains(t, buf.String(), "1 block(s) marked `source changed`")
}

// A ship gate withholds the new translation of a changed text, so the file still
// has the earlier one. Nobody can approve that, even beside the current original.
// A reviewer reads and approves the new one, before `kapi merge` has written it.
func TestApprove_TheEarlierTranslationWhileANewerOneIsHeld(t *testing.T) {
	a, recipe, dir := heldProject(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}, "")
	up(t, a, recipe)
	merge := func() {
		cmd, _, _ := mergeCommand(t, recipe)
		require.NoError(t, a.MergeFromProjectStore(cmd))
	}
	merge()
	file := filepath.Join(dir, "site", "locales", "nb.json")
	require.FileExists(t, file)
	ref := func(key string) ReviewUnitRef {
		return ReviewUnitRef{File: filepath.Join("site", "locales", "nb.json"), Key: key, Locale: "nb"}
	}
	for _, key := range []string{"title", "subtitle", "cta", "footer"} {
		_, err := decideUnit(t.Context(), a, recipe, ref(key), ReviewDecisionApproved, "")
		require.NoError(t, err)
	}

	_, _, earlier, err := readReviewUnit(t.Context(), a, recipe, ref("cta"))
	require.NoError(t, err)

	src := filepath.Join(dir, "src", "en.json")
	text, err := os.ReadFile(src)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(src, bytes.Replace(text, []byte("Plan a crossing"), []byte("Cancel the crossing"), 1), 0o644))
	up(t, a, recipe)
	before, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NotContains(t, string(before), "Cancel")

	svc, at, held, err := readReviewUnit(t.Context(), a, recipe, ref("cta"))
	require.NoError(t, err)
	require.NotEqual(t, earlier, held, "the reviewer reads the new translation")
	approve := func(rev string) change.OpResult {
		page, err := svc.Read(t.Context(), change.ReadRequest{Doc: at.Doc, Blocks: []string{at.Block}})
		require.NoError(t, err)
		require.Equal(t, "Cancel the crossing", page.Blocks[0].Text)
		res, err := svc.Apply(t.Context(), change.Set{RequireBasis: true, Ops: []change.Op{{Kind: change.KindDecide, At: at, IfMatch: rev,
			Basis: page.Blocks[0].Rev, Body: &change.Decide{Outcome: change.OutcomeEstablish}}}}, reviewPerson)
		require.NoError(t, err)
		return res.Ops[0]
	}
	op := approve(earlier)
	require.Equal(t, change.OpRefused, op.Status, "the approval is of the earlier translation")
	assert.Equal(t, change.CodeStale, op.Error.Code)

	op = approve(held)
	assert.Equal(t, change.OpApplied, op.Status, "%+v", op.Error)
	merge()
	after, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Contains(t, string(after), "Cancel", "the approved translation is written")
	assert.Empty(t, waitingTexts(t, a, recipe))
}

// While the ledger, the block history or the stored translations cannot be read,
// kapi cannot tell whether a translation fits its original. An approval of it
// then needs the revision of the original, and nothing is recorded without one.
func TestApprove_NeedsTheOriginalWhileTheRecordsAreUnread(t *testing.T) {
	for _, table := range []string{"unit_decision", "block_history"} {
		t.Run(table, func(t *testing.T) {
			f := newReapprovalFixture(t, "fp-produced")
			require.Zero(t, f.staleUnits(t), "the translation is of the current text")
			svc, at, rev, err := readReviewUnit(t.Context(), f.app, f.recipe, f.ref)
			require.NoError(t, err)
			approve := func() change.OpResult {
				res, err := svc.Apply(t.Context(), change.Set{Ops: approveOp(at, rev, "")}, reviewPerson)
				require.NoError(t, err)
				return res.Ops[0]
			}
			db, err := f.app.ProjectDB(t.Context(), f.root)
			require.NoError(t, err)
			_, err = db.Raw().ExecContext(t.Context(), "ALTER TABLE "+table+" RENAME TO unread")
			require.NoError(t, err)

			op := approve()
			require.Equal(t, change.OpRefused, op.Status)
			assert.Equal(t, change.SubcodeEarlierOriginal, op.Error.Subcode)
			assert.Contains(t, op.Error.Message, table, "the message has the reason")
			require.NotNil(t, op.Current)
			assert.Equal(t, "Hello there", op.Current.Text)

			_, err = db.Raw().ExecContext(t.Context(), "ALTER TABLE unread RENAME TO "+table)
			require.NoError(t, err)
			st, err := f.app.OpenProjectState(t.Context(), f.root)
			require.NoError(t, err)
			_, recorded := st.Get(t.Context(), f.key)
			assert.False(t, recorded, "nothing is recorded")
			op = approve()
			assert.Equal(t, change.OpApplied, op.Status, "%+v", op.Error)
		})
	}
}

// A stored draft that cannot be read can be a newer translation, so the approval
// of an earlier one is refused, even beside the current original.
func TestApprove_IsRefusedWhileTheStoredDraftIsUnread(t *testing.T) {
	f := outdatedFixture(t, false, true)
	svc, at, rev, err := readReviewUnit(t.Context(), f.app, f.recipe, f.ref)
	require.NoError(t, err)
	page, err := svc.Read(t.Context(), change.ReadRequest{Doc: at.Doc, Blocks: []string{at.Block}})
	require.NoError(t, err)
	var kind, key string
	_, err = svc.ReadEach(t.Context(), change.ReadRequest{Doc: at.Doc, Blocks: []string{at.Block}}, func(b *model.Block, _ change.BlockRead) error {
		kind, key, _ = storedTargetKey(VerifyUnit{ProjectRoot: f.root, SourcePath: filepath.Join(f.root, "locales", "en", "app.json"), Locale: "fr"}, b)
		return nil
	})
	require.NoError(t, err)
	store := f.app.storedTargetStore(t.Context(), f.root)
	require.NotNil(t, store)
	put := func(payload string) {
		sess, err := store.Begin(t.Context())
		require.NoError(t, err)
		defer sess.Close()
		require.NoError(t, sess.PutOverlay(blockstore.Overlay{Kind: kind, BlockHash: key, Payload: []byte(payload)}))
		require.NoError(t, sess.Commit())
	}
	approve := func() change.OpResult {
		res, err := svc.Apply(t.Context(), change.Set{Ops: approveOp(at, rev, page.Blocks[0].Rev)}, reviewPerson)
		require.NoError(t, err)
		return res.Ops[0]
	}

	put(`{"text":`)
	op := approve()
	require.Equal(t, change.OpRefused, op.Status)
	assert.Equal(t, change.CodeUnreachable, op.Error.Code)
	assert.Contains(t, op.Error.Message, "unexpected end of JSON input")
	assert.Equal(t, 1, f.staleUnits(t))

	put(`{}`)
	op = approve()
	assert.Equal(t, change.OpApplied, op.Status, "%+v", op.Error)
}

// An operation finds its document by the path. The key under which the ledger
// has the document is no reference, so no approval passes the check by it.
func TestApprove_ByTheKeyOfTheDocumentFindsNoDocument(t *testing.T) {
	f := outdatedFixture(t, false, true)
	svc, at, rev, err := readReviewUnit(t.Context(), f.app, f.recipe, f.ref)
	require.NoError(t, err)
	at.Doc = f.scope
	res, err := svc.Apply(t.Context(), change.Set{Ops: approveOp(at, rev, "")}, reviewPerson)
	require.NoError(t, err)
	require.Equal(t, change.OpRefused, res.Ops[0].Status)
	assert.Equal(t, change.CodeNotFound, res.Ops[0].Error.Code)
}

// The rule holds for a project whose manifest has another name than kapi.yaml.
func TestApprove_InAProjectWithAnotherManifest(t *testing.T) {
	root := writeStalenessProjectWith(t, "")
	f := &reapprovalFixture{app: &App{}, root: root, recipe: filepath.Join(root, "variant.yaml"),
		ref: ReviewUnitRef{File: "locales/fr/app.json", Key: "greeting", Locale: "fr"}}
	f.app.InitRegistries()
	require.NoError(t, os.Rename(filepath.Join(root, project.RecipeFileName), f.recipe))
	recordFlowWrite(t, f.app, f.recipe, "locales/en/app.json", "fr", model.Origin{Kind: model.OriginAI})
	f.rewriteSource(t, "Goodbye")
	svc, at, rev, err := readReviewUnit(t.Context(), f.app, f.recipe, f.ref)
	require.NoError(t, err)
	page, err := svc.Read(t.Context(), change.ReadRequest{Doc: at.Doc, Blocks: []string{at.Block}})
	require.NoError(t, err)
	approve := func(basis string) change.OpResult {
		res, err := svc.Apply(t.Context(), change.Set{Ops: approveOp(at, rev, basis)}, reviewPerson)
		require.NoError(t, err)
		return res.Ops[0]
	}
	op := approve("")
	require.Equal(t, change.OpRefused, op.Status)
	assert.Equal(t, change.SubcodeEarlierOriginal, op.Error.Subcode)
	assert.Contains(t, op.Error.Message, "was made for an earlier text", "the records are read")
	op = approve(page.Blocks[0].Rev)
	assert.Equal(t, change.OpApplied, op.Status, "%+v", op.Error)
}
