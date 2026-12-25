package host

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/state"
)

// rejectUnnamed files a rejection of the second text of harbor that names
// neither the translation nor its source, as a pull records one the server holds
// from before it recorded either. The translations were written an hour before.
func rejectUnnamed(t *testing.T, f followFormat) *followProject {
	t.Helper()
	p := newTranslatedProject(t, f, harbor, french(harbor))
	st, scope := p.ledger()
	db, err := p.a.ProjectDB(t.Context(), filepath.Dir(p.recipe))
	require.NoError(t, err)
	rows, err := db.History().Document(t.Context(), scope)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	for i := range rows {
		rows[i].At = rows[i].At.Add(-time.Hour)
	}
	require.NoError(t, db.History().Put(t.Context(), rows))

	at := time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339)
	require.NoError(t, st.Put(t.Context(), state.UnitState{
		Scope: scope, Unit: p.texts()[1].key, Variant: model.Variant("fr"), Status: model.TargetStatusDraft,
		Decision:    state.Decision{ReviewState: ReviewDecisionRejected, By: "ada", At: at},
		ContentHash: state.SourceHash(harbor[1]), Updated: at,
	}))
	return p
}

// crates is the text of the document that rejectUnnamed rejects.
func (p *followProject) crates() followText {
	p.t.Helper()
	for _, x := range p.texts() {
		if x.source == harbor[1] {
			return x
		}
	}
	require.Fail(p.t, "the document has no text about the crates")
	return followText{}
}

// rejects is the revision of the translation the rejection is read to be about,
// "" for one it does not name.
func (p *followProject) rejects() string {
	p.t.Helper()
	_, scope := p.ledger()
	records, err := p.a.DocumentRecords(p.t.Context(), filepath.Dir(p.recipe), scope, pairingBlocks(p.t, p.a, p.recipe), "fr")
	require.NoError(p.t, err)
	u, ok := records.Of(p.crates().key)
	require.True(p.t, ok)
	return u.Revision
}

// put writes the translation of the rejected text as a change of origin.
func (p *followProject) put(origin, text string) {
	p.t.Helper()
	svc, err := p.a.ChangeService(p.t.Context(), ChangeServiceOptions{Project: p.recipe, Origin: origin})
	require.NoError(p.t, err)
	at := change.Ref{Doc: p.source(), Block: p.crates().key, Edition: model.Variant("fr")}
	page, err := svc.Read(p.t.Context(), change.ReadRequest{Doc: p.source(), Editions: []model.EditionKey{at.Edition}})
	require.NoError(p.t, err)
	op := change.Op{Kind: change.KindSetContent, At: at, Body: &change.SetContent{Text: &text}}
	for _, b := range page.Blocks {
		if b.Ref.Block == at.Block {
			op.IfMatch = b.Editions["fr"].Rev
		}
	}
	res, err := svc.Apply(p.t.Context(), change.Set{Ops: []change.Op{op}}, changePerson)
	require.NoError(p.t, err)
	require.Equal(p.t, change.SetApplied, res.Status, "%+v", res)
}

// heldBack asserts whether the text is rejected, in the coverage, in the review
// queue and on the document's page.
func (p *followProject) heldBack(want bool, when string) {
	p.t.Helper()
	rejected := 0
	if want {
		rejected = 1
	}
	text := p.crates()
	assert.Equal(p.t, rejected, p.standing().RejectedAwaitingDraft, "%s: coverage", when)
	if want {
		assert.NotContains(p.t, p.waiting(), text.target, when)
	} else {
		assert.Contains(p.t, p.waiting(), text.target, when)
	}
	page, err := p.a.Passage(p.t.Context(), p.recipe, passage.Request{
		Ref: passage.At(p.source(), text.key, model.Variant("fr")), Extent: passage.ExtentDocument, Marks: []passage.MarkKind{},
	})
	require.NoError(p.t, err)
	for _, u := range page.Units {
		if u.Edition != nil {
			assert.Equal(p.t, want && u.Ref.Block == text.key, u.Edition.Rejected, "%s: page, %s", when, u.Ref.Block)
		}
	}
}

// A rejection can name no translation. It holds back the one that is there, and
// stays with its text when a paragraph is added above it, until somebody writes
// another. Written again, the rejected one is still rejected.
func TestARejectionThatNamesNoTranslation(t *testing.T) {
	for _, f := range followFormats {
		t.Run(f.ext, func(t *testing.T) {
			p := rejectUnnamed(t, f)
			p.heldBack(true, "as it was")

			added := append([]string{"Wear a vest."}, harbor...)
			p.writeSource(added...)
			p.heldBack(true, "with a text above it")
			writePairingFile(t, p.recipe, p.target(), f.write(french(added)))
			p.heldBack(true, "with the file written again")

			p.put(history.OriginPull, "Débarquez les caisses.")
			p.heldBack(true, "after a pull")
			p.put("test", "Videz les caisses.")
			p.heldBack(false, "after an edit")
			p.put("test", "Déchargez les caisses.")
			p.heldBack(true, "with the rejected translation again")
			p.put("test", "Sortez les caisses.")
			p.heldBack(false, "after another edit")

			other := french(added)
			other[2] = "Enlevez les caisses."
			writePairingFile(t, p.recipe, p.target(), f.write(other))
			p.heldBack(false, "after an edit of the file")
			writePairingFile(t, p.recipe, p.target(), f.write(french(added)))
			p.heldBack(true, "with the file as it was")

			p.decide(p.crates().key, ReviewDecisionApproved)
			assert.Equal(t, 1, p.standing().AtLeast[string(model.TargetStatusEstablished)], "a new decision replaces it")
		})
	}
}

// A run drafts the text again, once.
func TestARejectionThatNamesNoTranslation_IsDraftedAgain(t *testing.T) {
	p := rejectUnnamed(t, followFormats[0])
	p.run()
	drafted := p.crates().target
	assert.NotEqual(t, "Déchargez les caisses.", drafted)
	p.heldBack(false, "after the run")

	db, err := p.a.ProjectDB(t.Context(), filepath.Dir(p.recipe))
	require.NoError(t, err)
	_, scope := p.ledger()
	written := func() int {
		rows, err := db.History().Edition(t.Context(), scope, p.crates().key, "fr", 0)
		require.NoError(t, err)
		return len(rows)
	}
	was := written()
	p.run()
	assert.Equal(t, drafted, p.crates().target)
	assert.Equal(t, was, written())
}

// Somebody replaced the rejected translation, and the source moved after that.
// The text is outdated then, and no longer rejected.
func TestARejectionThatNamesNoTranslation_ReplacedAndOutdated(t *testing.T) {
	p := rejectUnnamed(t, followFormats[0])
	p.put("test", "Videz les caisses.")
	p.writeSource(harbor[0], "Unload the heavy crates.", harbor[2])
	standing := p.standing()
	assert.Equal(t, 1, standing.StaleAwaitingDraft)
	assert.Zero(t, standing.RejectedAwaitingDraft)

	assert.Equal(t, 1, p.converge(ConvergeOptions{MaxPasses: 1, noChecks: true}).RedraftedUnits())
	assert.NotEqual(t, "Videz les caisses.", p.texts()[1].target)
	standing = p.standing()
	assert.Zero(t, standing.StaleAwaitingDraft)
	assert.Zero(t, standing.RejectedAwaitingDraft)
}

// An approval that names no translation approves none, so the translation is
// graded by its own write. It is outdated once its source moves, and drafted
// again once.
func TestAnApprovalThatNamesNoTranslation_LeavesItToTheWrite(t *testing.T) {
	const source = "Unload the crates."
	for name, hash := range map[string]string{"nor its source": "", "but its source": state.SourceHash(source)} {
		t.Run(name, func(t *testing.T) {
			p := newTranslatedProject(t, followFormats[0], []string{source}, nil)
			p.typeAs(p.read()[0], "Déchargez les caisses.", change.Actor{Kind: change.ActorPerson, Name: "test"})
			st, scope := p.ledger()
			at := time.Now().UTC().Format(time.RFC3339)
			require.NoError(t, st.Put(t.Context(), state.UnitState{
				Scope: scope, Unit: p.texts()[0].key, Variant: model.Variant("fr"), Status: model.TargetStatusEstablished,
				Decision: state.Decision{ReviewState: ReviewDecisionApproved, By: "ada", At: at}, ContentHash: hash, Updated: at,
			}))
			assert.Zero(t, p.standing().AtLeast[string(model.TargetStatusEstablished)])

			p.writeSource("Unload the heavy crates.")
			assert.Equal(t, 1, p.standing().StaleAwaitingDraft)
			assert.Equal(t, 1, p.converge(ConvergeOptions{MaxPasses: 1, noChecks: true}).RedraftedUnits())
			assert.Zero(t, p.standing().Stale)
		})
	}
}

// An edit of the file ends the rejection, though nothing recorded the edit, and
// a run leaves it. The rejection then has the name of what the edit replaced,
// also when the text has another name since.
func TestARejectionThatNamesNoTranslation_AnEditOfTheFile(t *testing.T) {
	for name, above := range map[string][]string{"in place": nil, "with a text above it": {"Wear a vest."}} {
		t.Run(name, func(t *testing.T) {
			p := rejectUnnamed(t, followFormats[0])
			rejected := model.RunsRevision(model.Variant("fr"), []model.Run{{Text: &model.TextRun{Text: p.crates().target}}})
			text := slices.Concat(above, harbor)
			p.writeSource(text...)
			other := french(text)
			other[len(above)+1] = "Enlevez les caisses."
			writePairingFile(t, p.recipe, p.target(), p.f.write(other))
			p.heldBack(false, "after the edit")
			assert.Equal(t, rejected, p.rejects())
			p.run()
			assert.Equal(t, "Enlevez les caisses.", p.crates().target)
			p.heldBack(false, "after a run")
			assert.Equal(t, rejected, p.rejects())
		})
	}
}

// A translation written outside kapi is another than the rejected one only where
// the history holds the text's own.
func TestReplacedSince_WrittenOutsideKapi(t *testing.T) {
	p := rejectUnnamed(t, followFormats[0])
	loop := p.a.newLoopWrites(t.Context(), filepath.Dir(p.recipe))
	_, scope := p.ledger()
	for name, tc := range map[string]struct {
		source, block string
		want          bool
	}{
		"under its own name":           {source: "Unload the crates.", block: "p#2", want: true},
		"under a neighbor's name":      {source: "Unload the crates.", block: "p#3", want: true},
		"a text without a history":     {source: "Wear a vest.", block: "p#2"},
		"one of two, under its name":   {source: "Close the gate.", block: "p#5", want: true},
		"one of two, under a new name": {source: "Close the gate.", block: "p#6"},
	} {
		read := state.ReadTarget(gradeBlock(tc.source, "Autre chose."), "nb", "en")
		_, replaced := loop.replacedSince(scope, tc.block, "fr", read, time.Now().UTC().Format(time.RFC3339))
		assert.Equal(t, tc.want, replaced, name)
	}
}

// The push sends the rejection under the name its text has now.
func TestARejectionThatNamesNoTranslation_IsFiledWithItsText(t *testing.T) {
	p := rejectUnnamed(t, followFormats[0])
	p.writeSource(append([]string{"Wear a vest."}, harbor...)...)
	require.NoError(t, p.a.RefileDecisions(t.Context(), p.recipe))
	records := p.records()
	require.Len(t, records, 1)
	assert.Equal(t, p.crates().key, records[0].Unit)
	assert.Equal(t, "ada", records[0].Decision.By)
}
