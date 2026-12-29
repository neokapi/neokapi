package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// regionProject is a project translated into fr-CA, whose terms the server and
// the worker read.
type regionProject struct {
	*outageHarness
	terms terms.Store
	id    string
}

// newRegionProject returns the project with its texts not drafted yet. Its
// terms are those of concepts.
func newRegionProject(t *testing.T, name string, concepts ...termtypes.Concept) *regionProject {
	t.Helper()
	tb := &testTermStore{terms.NewInMemoryStore()}
	h := newOutageHarnessWith(t, func(d *jobs.WorkerDeps) {
		d.TermsResolver = jobs.TermsResolverFunc(func(string) (terms.Terminology, error) { return tb, nil })
	})
	h.s.wsStores = newWorkspaceStores()
	h.s.wsStores.termsFactory = func() terms.Store { return tb }
	workspaces, err := auth.NewAuthStoreFromDB(h.db)
	require.NoError(t, err)
	h.s.AuthStore = workspaces
	p := &regionProject{outageHarness: h, terms: tb, id: h.projectIn(name, "ws-"+name)}
	for _, c := range concepts {
		require.NoError(t, tb.AddConcept(t.Context(), c))
	}
	proj, err := h.cs.GetProject(t.Context(), p.id)
	require.NoError(t, err)
	proj.TargetLanguages = []model.LocaleID{"fr-CA"}
	require.NoError(t, h.cs.UpdateProject(t.Context(), proj))
	return p
}

// bravo is the concept of "Bravo", with the words given in further languages.
func bravo(words ...termtypes.Term) termtypes.Concept {
	return termtypes.Concept{ID: "c-bravo", Terms: append([]termtypes.Term{
		{Text: "Bravo", Locale: "en", Status: model.TermPreferred},
	}, words...)}
}

var bravissimo = termtypes.Term{Text: "Bravissimo", Locale: "fr", Status: model.TermPreferred}

// draftedBefore converges the project, and then gives "Bravo" its word of fr. No
// decision is recorded for that, so it stands for a word that fr has had all
// along, and the drafts for ones made before it applied in fr-CA.
func (p *regionProject) draftedBefore() (translations map[string]string) {
	p.t.Helper()
	require.NoError(p.t, p.s.startOnPushRun(pushOf(p.id, "a.json", "b.json"), "push"))
	require.Equal(p.t, bstore.ConvergenceRunConverged, p.awaitView(p.id).State)
	p.awaitSettled(p.id)
	rewriteConcept(p.t, p.terms, bravo(bravissimo))
	return p.translations()
}

// translations are the translations into fr-CA, by source text.
func (p *regionProject) translations() map[string]string {
	p.t.Helper()
	blocks, err := p.cs.GetBlocks(context.Background(), platstore.BlockQuery{ProjectID: p.id, Stream: "main"})
	require.NoError(p.t, err)
	out := map[string]string{}
	for _, sb := range blocks {
		out[sb.Block.SourceText()] = sb.Block.TargetText("fr-CA")
	}
	return out
}

// block is the stored text of the project with the source text.
func (p *regionProject) block(source string) *venue.StoredBlock {
	p.t.Helper()
	blocks, err := p.cs.GetBlocks(context.Background(), platstore.BlockQuery{ProjectID: p.id, Stream: "main"})
	require.NoError(p.t, err)
	i := slices.IndexFunc(blocks, func(sb *venue.StoredBlock) bool { return sb.Block.SourceText() == source })
	require.GreaterOrEqual(p.t, i, 0)
	return blocks[i]
}

func (p *regionProject) status(source string) model.TargetStatus {
	return targetStatusOf(p.t, p.block(source).Block, "fr-CA")
}

// approve records a person's approval of the translation of a source text.
func (p *regionProject) approve(source string) {
	p.t.Helper()
	sb := p.block(source)
	_, err := p.cs.UpsertUnitDecisions(context.Background(), p.id, "main", []venue.UnitDecision{{
		ItemName: sb.ItemName, Unit: sb.SourceID, Variant: "fr-CA",
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
		Revision: platstore.TargetRevision(sb, "fr-CA"), Basis: sb.SourceRevision,
		DecidedBy: "reviewer-1", Updated: time.Now().UTC().Format(time.RFC3339),
	}})
	require.NoError(p.t, err)
	require.Equal(p.t, model.TargetStatusEstablished, p.status(source))
}

// wholeRun runs the project as the regular pass over the whole stream does, and
// returns the run and how many requests it made to the AI service.
func (p *regionProject) wholeRun() (*bstore.ConvergenceRun, int) {
	p.t.Helper()
	from := theOutageFake.total()
	run := p.await(p.start(p.s, p.id).ID)
	return run, theOutageFake.total() - from
}

// redrafts are the states in the ledger, by source text.
func (p *regionProject) redrafts() map[string]string {
	p.t.Helper()
	ctx := context.Background()
	rows, err := p.cs.ListCheckRedrafts(ctx, p.id, "main", "")
	require.NoError(p.t, err)
	blocks, err := p.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.id, Stream: "main"})
	require.NoError(p.t, err)
	out := map[string]string{}
	for _, r := range rows {
		for _, sb := range blocks {
			if sb.ItemName == r.ItemName && jobs.CheckRedraftUnit(sb) == r.Unit {
				out[sb.Block.SourceText()] = r.State
			}
		}
	}
	return out
}

// useTheWord makes the AI service write the word of fr.
func useTheWord() {
	theOutageFake.rewrite(func(reply string) string { return strings.ReplaceAll(reply, "Bravo", "Bravissimo") })
}

// A draft into fr-CA from before the word of fr applied there stays as it is. It
// fails the check, so the project does not converge, and no request goes to the
// AI service, however often the whole stream is checked. A person who checks the
// translations again has the failing drafts made again, and the translation that
// a person approved stays, failing.
func TestRegionWords_DraftsFromBeforeStayUntilAPersonAsks(t *testing.T) {
	p := newRegionProject(t, "region-before", bravo())
	before := p.draftedBefore()
	const approved = "Bravo sentence number 0"
	p.approve(approved)
	useTheWord()

	for range 2 {
		run, calls := p.wholeRun()
		assert.Zero(t, calls)
		assert.Equal(t, bstore.ConvergenceRunParked, run.State)
		assert.Equal(t, convergence.StallChecksFailing, run.StallReason)
		require.Len(t, run.Standing, 1)
		assert.Equal(t, 3, run.Standing[0].FailingChecks)
	}
	assert.Equal(t, before, p.translations())
	assert.Empty(t, p.redrafts())

	from := theOutageFake.total()
	rec, err := recheckStream(t, p.s, p.id, `{"locale":"fr-CA"}`, platauth.PermManageProject)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out RecheckResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	run := p.await(out.RunID)
	assert.Equal(t, convergence.StallChecksFailing, run.StallReason)
	require.Len(t, run.Standing, 1)
	assert.Equal(t, 1, run.Standing[0].FailingChecks, "the approved translation")
	assert.Positive(t, theOutageFake.total()-from)
	assert.Equal(t, model.TargetStatusEstablished, p.status(approved))
	for source, translation := range p.translations() {
		if strings.Contains(source, "Bravo") && source != approved {
			assert.Contains(t, translation, "Bravissimo")
		} else {
			assert.Equal(t, before[source], translation, "a translation that passes or is approved is not drafted")
		}
	}
}

// A decision about a term is a request for the texts that use it: their drafts
// from before are drafted again. After a decision about another term, none is.
func TestRegionWords_ADecisionAboutTheTermAsks(t *testing.T) {
	p := newRegionProject(t, "region-decision", bravo())
	before := p.draftedBefore()
	useTheWord()
	ctx := t.Context()
	var seen []string
	decide := func(id, concept string) *bstore.ConvergenceRun {
		t.Helper()
		for _, r := range p.runsOf(p.id) {
			seen = append(seen, r.ID)
		}
		p.s.convergence.markReach(ctx, []reachedItems{{streamKey: streamKey{p.id, "main"}, items: []string{"a.json", "b.json"}}},
			[]bstore.Decision{{ID: id, Concepts: []string{concept}, At: time.Now()}})
		return p.awaitView(p.id, seen...)
	}

	from := theOutageFake.total()
	run := decide("about-another", "c-other")
	assert.Equal(t, convergence.StallChecksFailing, run.StallReason)
	assert.Zero(t, theOutageFake.total()-from)
	assert.Equal(t, before, p.translations())
	require.Eventually(t, func() bool { return p.leaseOf(p.id, "main") == "" }, 30*time.Second, 50*time.Millisecond)

	run = decide("about-bravo", "c-bravo")
	assert.Equal(t, bstore.ConvergenceRunConverged, run.State)
	assert.Contains(t, p.translations()["Bravo sentence number 1"], "Bravissimo")
	assert.Equal(t, before["Alpha sentence number 1"], p.translations()["Alpha sentence number 1"])
}

// A draft made with the word in its prompt that lacks the word is drafted once
// more, as for a word of fr-CA itself, and then waits for a person.
func TestRegionWords_ADraftMadeWithTheWordIsDraftedOnceMore(t *testing.T) {
	p := newRegionProject(t, "region-after", bravo(bravissimo))
	theOutageFake.drop("Bravissimo")

	run, calls := p.wholeRun()
	assert.Equal(t, convergence.StallChecksFailing, run.StallReason)
	assert.Positive(t, calls)
	assert.Equal(t, map[string]string{
		"Bravo sentence number 0": platstore.CheckRedraftHeld,
		"Bravo sentence number 1": platstore.CheckRedraftHeld,
		"Bravo sentence number 2": platstore.CheckRedraftHeld,
	}, p.redrafts())

	_, calls = p.wholeRun()
	assert.Zero(t, calls)
}
