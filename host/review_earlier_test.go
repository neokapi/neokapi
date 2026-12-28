package host

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/memory"
)

// earlierListed runs the listing of `kapi status --review --earlier-original`.
func (f *reapprovalFixture) earlierListed(t *testing.T, languages ...string) []earlierApproval {
	t.Helper()
	proj, err := project.Load(f.recipe)
	require.NoError(t, err)
	f.app.SourceLang = "en"
	units, err := f.app.UnitsFromProject(proj, f.root, "")
	require.NoError(t, err)
	rows, err := f.app.earlierApprovals(t.Context(), proj, f.recipe, units, ReviewQueueOptions{Languages: languages}, f.app.newUnreadSetFor("listed for review"))
	require.NoError(t, err)
	return rows
}

// decideBeside records a decision on the French greeting with the revision of
// the current original.
func (f *reapprovalFixture) decideBeside(t *testing.T, ops func(at change.Ref, rev, basis string) []change.Op) {
	t.Helper()
	svc, at, rev, err := readReviewUnit(t.Context(), f.app, f.recipe, f.ref)
	require.NoError(t, err)
	current, err := svc.Read(t.Context(), change.ReadRequest{Doc: at.Doc, Blocks: []string{at.Block}})
	require.NoError(t, err)
	res, err := svc.Apply(t.Context(), change.Set{Ops: ops(at, rev, current.Blocks[0].Rev)}, reviewPerson)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
}

func approveOp(at change.Ref, rev, basis string) []change.Op {
	return []change.Op{{Kind: change.KindDecide, At: at, IfMatch: rev, Basis: basis, Body: &change.Decide{Outcome: change.OutcomeEstablish}}}
}

// An approval beside a changed original is listed, whether a flow made the
// translation or the record has only an earlier approval of it.
func TestEarlierOriginal_ListsAnApprovalBesideAChangedOriginal(t *testing.T) {
	for name, tc := range map[string]struct{ approvedBefore, byAFlow bool }{
		"approved before": {approvedBefore: true, byAFlow: true},
		"never decided":   {byAFlow: true},
		"approved, from a file kapi did not make": {approvedBefore: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := outdatedFixture(t, tc.approvedBefore, tc.byAFlow)
			w, err := f.app.Projector(t.Context(), f.root)
			require.NoError(t, err)
			tm := w.With(projector.Origin{By: "test"}).Memory()
			require.NoError(t, tm.Add(t.Context(), memory.Entry{
				ID: "earlier", HintSrcLang: "en", UpdatedAt: time.Now(),
				Variants: map[model.LocaleID][]model.Run{"en": {model.TextR("Hello there")}, "fr": {model.TextR(f.french(t))}},
			}))
			assert.Empty(t, f.earlierListed(t), "nobody approved it beside the changed original")

			f.decideBeside(t, approveOp)
			rows := f.earlierListed(t)
			require.Len(t, rows, 1)
			row := rows[0]
			assert.Equal(t, "Hello there", row.EarlierSource)
			assert.Equal(t, "Goodbye", row.Source)
			assert.Equal(t, f.french(t), row.Target)
			assert.Equal(t, "fr", row.Locale)
			assert.Equal(t, change.Ref{Doc: "locales/en/app.json", Block: "greeting", Edition: model.EditionKey{Locale: "fr"}}, row.Ref)
			assert.Equal(t, f.record(t).DecidedAt(), row.ApprovedAt)
			assert.Empty(t, f.earlierListed(t, "de"))
			assert.Len(t, f.earlierListed(t, "FR"), 1)

			f.decideBeside(t, func(change.Ref, string, string) []change.Op {
				return []change.Op{{Kind: change.KindDecide, At: row.Ref, IfMatch: row.Rev, Body: &change.Decide{Outcome: change.OutcomeReject}}}
			})
			assert.Empty(t, f.earlierListed(t), "the row's reference and revision reject it")
		})
	}
}

// french is the translation the file has.
func (f *reapprovalFixture) french(t *testing.T) string {
	t.Helper()
	svc, at, _, err := readReviewUnit(t.Context(), f.app, f.recipe, f.ref)
	require.NoError(t, err)
	read, err := svc.Read(t.Context(), change.ReadRequest{Doc: at.Doc, Blocks: []string{at.Block}, Editions: []model.EditionKey{at.Edition}})
	require.NoError(t, err)
	return read.Blocks[0].Editions["fr"].Text
}

func TestEarlierOriginal_LeavesOutAnApprovalOfTheCurrentOne(t *testing.T) {
	t.Run("the original never changed", func(t *testing.T) {
		f := newReapprovalFixture(t, "fp-produced")
		f.decideBeside(t, approveOp)
		assert.Empty(t, f.earlierListed(t))
	})
	t.Run("the original changed after the approval", func(t *testing.T) {
		f := outdatedFixture(t, true, true)
		assert.Empty(t, f.earlierListed(t), "the approval does not count, and the review list has the translation")
	})
	t.Run("a person wrote a translation of the current one", func(t *testing.T) {
		f := outdatedFixture(t, true, true)
		text := "Au revoir"
		f.decideBeside(t, func(at change.Ref, rev, basis string) []change.Op {
			return append([]change.Op{{Kind: change.KindSetContent, At: at, IfMatch: rev, Basis: basis, Body: &change.SetContent{Text: &text}}},
				approveOp(at, rev, basis)...)
		})
		assert.Empty(t, f.earlierListed(t))
	})
	t.Run("the original changed back", func(t *testing.T) {
		f := outdatedFixture(t, true, true)
		f.decideBeside(t, approveOp)
		require.Len(t, f.earlierListed(t), 1)
		f.rewriteSource(t, "Hello there")
		assert.Empty(t, f.earlierListed(t))
	})
}

func TestEarlierOriginal_Text(t *testing.T) {
	row := earlierApproval{
		Locale: "nl", File: "locales/nl.json", Key: "offline",
		Ref: change.Ref{Doc: "locales/en.json", Block: "offline", Edition: model.EditionKey{Locale: "nl"}}, Rev: "r:74dbfac2ed1c9d6e",
		EarlierSource: "You are offline.", Source: "The terminal is offline.\nTry again.", Target: "U bent offline.",
		ApprovedBy: "ada", ApprovedAt: "2026-12-20T15:04:05Z",
	}
	text := func(o earlierOriginalOutput) string {
		var buf bytes.Buffer
		require.NoError(t, o.FormatText(&buf))
		return buf.String()
	}
	got := text(earlierOriginalOutput{Approved: []earlierApproval{row}})
	assert.Contains(t, got, `
nl  locales/nl.json:offline
  made for     You are offline.
  original     The terminal is offline.
               Try again.
  translation  U bent offline.
  approved     2026-12-20 15:04 UTC by ada
`)
	lines := bytes.Split(bytes.TrimSpace([]byte(got)), []byte("\n"))
	var set change.Set
	require.NoError(t, json.Unmarshal(lines[len(lines)-1], &set), "the last line is a file for kapi apply")
	require.Len(t, set.Ops, 1)
	assert.Equal(t, row.Ref, set.Ops[0].At)
	assert.Equal(t, row.Rev, set.Ops[0].IfMatch)

	row.EarlierSource, row.ApprovedBy = "", ""
	got = text(earlierOriginalOutput{Approved: []earlierApproval{row, row, row}, limit: 2})
	assert.Contains(t, got, "3 approved translations were made for an earlier version of the original:")
	assert.Contains(t, got, "made for     (this text is not in the content memory)")
	assert.Contains(t, got, "approved     2026-12-20 15:04 UTC\n")
	assert.Contains(t, got, "1 more translation not shown.")
	assert.Equal(t, 2, bytes.Count([]byte(got), []byte("nl  locales/nl.json:offline")))

	assert.Equal(t, "No approved translation was made for an earlier version of its original.\n", text(earlierOriginalOutput{}))
}

// The filter belongs to --review.
func TestStatus_EarlierOriginalNeedsReview(t *testing.T) {
	f := newReapprovalFixture(t, "fp-produced")
	run := func(flags ...string) (string, error) {
		cmd := NewEnvCommand(t.Context(), "status")
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		AddProjectFlag(cmd)
		AddStatusFlags(cmd)
		require.NoError(t, cmd.Flags().Set(projectFlagName, filepath.Join(f.root, "kapi.yaml")))
		for _, name := range flags {
			require.NoError(t, cmd.Flags().Set(name, "true"))
		}
		err := f.app.RunStatus(cmd, nil)
		return out.String(), err
	}
	_, err := run(earlierOriginalFlag)
	require.ErrorContains(t, err, "kapi status --review --earlier-original")
	out, err := run("review", earlierOriginalFlag)
	require.NoError(t, err)
	assert.Contains(t, out, "No approved translation was made for an earlier version of its original.")
	out, err = run("review", earlierOriginalFlag, "json")
	require.NoError(t, err)
	assert.Contains(t, out, `"approved": []`)
}
