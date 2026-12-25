package host

import (
	"path/filepath"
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
// neither the translation nor its source, as a server holds one from before it
// recorded either. The translations were written an hour before.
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
		Decision: state.Decision{ReviewState: ReviewDecisionRejected, By: "ada", At: at}, Updated: at,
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
