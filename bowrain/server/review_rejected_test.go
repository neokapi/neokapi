package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/venue"
)

// A rejected translation waits for a new wording and not for a reviewer. The
// page says so, the queue leaves it out, and once somebody has written it
// again both have it as a translation that waits. The rejection stays on
// record as one of an earlier wording.
func TestReadPassage_ARejectedTranslationWaitsForNoReviewer(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := plansProject(t, s, wsID)
	sb := plansBlock(t, s, projID, "p-2")
	fr := at(plansDoc, sb.SourceID, "fr")
	read := func() (passage.Text, passage.Mark) {
		t.Helper()
		narrowsAsItSays(t, s, wsID, projID, plansDoc, "fr")
		p := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf(plansDoc, sb.SourceID, "fr")})
		var decision passage.Mark
		for _, m := range marksOf(p, passage.MarkDecision) {
			if m.Ref.Block == sb.SourceID && !m.Ref.Edition.IsZero() {
				decision = m
			}
		}
		for _, u := range p.Units {
			if u.Ref.Block == sb.SourceID {
				require.NotNil(t, u.Edition)
				return *u.Edition, decision
			}
		}
		require.Fail(t, "the passage has no text "+sb.SourceID)
		return passage.Text{}, passage.Mark{}
	}
	queued := func() bool {
		t.Helper()
		refs, _, err := s.ContentStore.ListPendingReview(t.Context(), platstore.PendingReviewQuery{ProjectID: projID, Stream: "main", Locales: []string{"fr"}})
		require.NoError(t, err)
		for _, r := range refs {
			if r.BlockID == sb.ID {
				return true
			}
		}
		return false
	}
	send := func(user string, op change.Op) {
		t.Helper()
		rec, res := sendChanges(t, s, projID, changeCaller{user: user, perms: platauth.PermAll, ws: wsID}, change.Set{Ops: []change.Op{op}})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, change.SetApplied, res.Status, rec.Body.String())
	}

	before, _ := read()
	send("translator", setText(fr, before.Rev, "Rien ici."))
	e, _ := read()
	require.True(t, e.Waiting)
	require.False(t, e.Rejected)
	require.True(t, queued())

	send("reviewer", decide(fr, e.Rev, change.OutcomeReject))
	e, mark := read()
	assert.False(t, e.Waiting, "a reviewer has decided on it")
	assert.True(t, e.Rejected)
	assert.Equal(t, venue.ReviewStateRejected, mark.State)
	assert.Equal(t, "Rejected", mark.Title)
	assert.False(t, queued())

	send("translator", setText(fr, e.Rev, "Rien du tout."))
	e, mark = read()
	assert.True(t, e.Waiting, "the new wording waits for review")
	assert.False(t, e.Rejected)
	assert.Equal(t, "Rejected, in another wording", mark.Title)
	assert.True(t, queued())
	row, err := s.ContentStore.GetBlock(t.Context(), projID, "main", sb.ID)
	require.NoError(t, err)
	record := s.unitDecisionFor(t.Context(), projID, "main", row, "fr")
	require.Equal(t, venue.ReviewStateRejected, record.ReviewState)
	assert.Empty(t, reviewProvenanceOf(record, row, "fr", nil).ReviewState, "nor is it in force beside the text")
	owed, err := rejectedAwaitingDraft(t.Context(), s.ContentStore, projID, "main", nil)
	require.NoError(t, err)
	assert.Empty(t, owed, "no run drafts over what the translator wrote")

	// A rejection on record from before it took the review permission does not
	// say whether the person could review, so it ends no wait. The same person,
	// who may, rejects the wording again.
	send("reviewer", decide(fr, e.Rev, change.OutcomeReject))
	_, err = s.ContentStore.(*bstore.PostgresStore).DB().ExecContext(t.Context(), `UPDATE unit_decisions SET by_reviewer = FALSE WHERE project_id = $1`, projID)
	require.NoError(t, err)
	e, _ = read()
	assert.Equal(t, [2]bool{true, true}, [2]bool{e.Waiting, e.Rejected})
	assert.True(t, queued())
	send("reviewer", decide(fr, e.Rev, change.OutcomeReject))
	e, _ = read()
	assert.Equal(t, [2]bool{false, true}, [2]bool{e.Waiting, e.Rejected})
	assert.False(t, queued())

	// A rejection that does not say which wording it is about is one of the
	// translation there is, until somebody writes another.
	unname := func() {
		t.Helper()
		_, err := s.ContentStore.(*bstore.PostgresStore).DB().ExecContext(t.Context(), `UPDATE unit_decisions SET revision = '' WHERE project_id = $1`, projID)
		require.NoError(t, err)
	}
	inForce := func() string {
		t.Helper()
		b := s.ContentStore.(*bstore.PostgresStore)
		row, err := b.GetBlock(t.Context(), projID, "main", sb.ID)
		require.NoError(t, err)
		d := s.unitDecisionFor(t.Context(), projID, "main", row, "fr")
		since, err := readDraftedSince(t.Context(), b, projID, "main", []venue.UnitDecision{*d})
		require.NoError(t, err)
		return reviewProvenanceOf(d, row, "fr", since).ReviewState
	}
	unname()
	e, mark = read()
	assert.True(t, e.Rejected)
	assert.Equal(t, "Rejected", mark.Title)
	assert.Equal(t, venue.ReviewStateRejected, inForce())
	assert.False(t, queued())
	send("translator", setText(fr, e.Rev, "Rien de rien."))
	e, mark = read()
	assert.Equal(t, [2]bool{true, false}, [2]bool{e.Waiting, e.Rejected})
	assert.Equal(t, "Rejected, in another wording", mark.Title)
	assert.Empty(t, inForce())
	assert.True(t, queued())

	send("reviewer", decide(fr, e.Rev, change.OutcomeEstablish))
	e, mark = read()
	assert.Equal(t, [2]bool{false, false}, [2]bool{e.Waiting, e.Rejected})
	assert.Equal(t, "Approved", mark.Title)

	// An approval that does not say which wording it is about is one of none.
	unname()
	_, mark = read()
	assert.Zero(t, mark)
	assert.Empty(t, inForce())

	send("reviewer", decide(fr, e.Rev, change.OutcomeWithdraw))
	e, mark = read()
	assert.True(t, e.Waiting)
	assert.Equal(t, "Decision taken back", mark.Title)
	row, err = s.ContentStore.GetBlock(t.Context(), projID, "main", sb.ID)
	require.NoError(t, err)
	record = s.unitDecisionFor(t.Context(), projID, "main", row, "fr")
	require.NotEmpty(t, record.DecidedBy)
	assert.Empty(t, reviewProvenanceOf(record, row, "fr", nil).By, "who took it back did not write the text")
	send("translator", setText(fr, e.Rev, "Il n'y a rien."))
	_, mark = read()
	assert.Empty(t, mark.Title, "nothing was decided about the new wording")
}

// A decision counts for the wording it names. One that names none counts only as
// a rejection, and only until somebody writes another translation. While the
// server holds no translation, the decision stands as it came.
func TestDraftedSince_InForce(t *testing.T) {
	fr := model.Variant("fr")
	present, another := []model.Run{model.TextR("Bonjour")}, []model.Run{model.TextR("Salut")}
	approved, rejected := venue.ReviewStateApproved, venue.ReviewStateRejected
	for name, tc := range map[string]struct {
		review    string
		named     []model.Run
		held      bool
		written   bool
		counts    bool
		holdsBack bool
		title     string
	}{
		"an approval of the present wording":        {review: approved, named: present, held: true, counts: true, title: "Approved"},
		"an approval of another wording":            {review: approved, named: another, held: true, title: "Approved, in another wording"},
		"an approval of a text the server lacks":    {review: approved, named: present, counts: true, title: "Approved"},
		"an approval of no known wording":           {review: approved, held: true},
		"the same of a text the server lacks":       {review: approved},
		"a rejection of the present wording":        {review: rejected, named: present, held: true, counts: true, holdsBack: true, title: "Rejected"},
		"a rejection of another wording":            {review: rejected, named: another, held: true, title: "Rejected, in another wording"},
		"a rejection of a text the server lacks":    {review: rejected, named: present, counts: true, title: "Rejected"},
		"a rejection of no known wording":           {review: rejected, held: true, counts: true, holdsBack: true, title: "Rejected"},
		"the same after another was written":        {review: rejected, held: true, written: true, title: "Rejected, in another wording"},
		"the same rejection of a text it now lacks": {review: rejected, counts: true, title: "Rejected"},
	} {
		t.Run(name, func(t *testing.T) {
			sb := &venue.StoredBlock{Block: model.NewBlock("b", "Hello"), ItemName: "en.json", SourceID: "b", SourceRevision: "r:now"}
			if tc.held {
				sb.Block.SetTargetRuns("fr", present)
			}
			d := venue.UnitDecision{ItemName: "en.json", Unit: "b", Variant: "fr", ReviewState: tc.review}
			if tc.named != nil {
				d.Revision = model.RunsRevision(fr, tc.named)
			}
			since := draftedSince{}
			if tc.written {
				since[platstore.TranslationRef{ItemName: "en.json", Unit: "b", Variant: "fr"}] = sb.SourceRevision
			}
			assert.Equal(t, tc.counts, since.inForce(d, sb, fr))
			assert.Equal(t, tc.holdsBack, since.rejects(d, sb, fr))

			marker := &decisionMarker{src: &streamPassages{
				proj: &platstore.Project{DefaultSourceLanguage: "en"}, rows: map[string]*venue.StoredBlock{"b": sb},
				decisions: map[decisionOn]venue.UnitDecision{{"b", "fr"}: d}, marks: since,
			}, names: &actorNames{}}
			marks, err := marker.Marks(t.Context(), passage.MarkQuery{Edition: fr, Blocks: []passage.Block{{Block: sb.Block, ID: "b"}}})
			require.NoError(t, err)
			title := ""
			if len(marks) > 0 {
				title = marks[0].Title
			}
			assert.Equal(t, tc.title, title)
		})
	}
}

// narrowsAsItSays holds a narrowed document to the document: it keeps the texts
// that say they stand so, and the ones a mark says fail a check, and the numbers
// are how many there are.
func narrowsAsItSays(t *testing.T, s *Server, wsID, projID, doc, edition string) {
	t.Helper()
	read := func(only *passage.Only, marks ...passage.MarkKind) passage.Passage {
		return readPassage(t, s, wsID, projID, passage.Request{
			Ref: addressOf(doc, "", edition), Extent: passage.ExtentDocument, Limit: passage.MaxLimit, Marks: append([]passage.MarkKind{}, marks...), Only: only})
	}
	// A save judges what it changed before it answers. This server has no bus, so
	// what Home asks does it here.
	proj, err := s.ContentStore.GetProject(t.Context(), projID)
	require.NoError(t, err)
	_, err = s.shipStats(t.Context(), proj, "main", wsID)
	require.NoError(t, err)
	whole := read(nil, passage.MarkFinding, passage.MarkTerm)
	fails := map[string]bool{}
	for _, m := range whole.Marks {
		// A term the translation misses is marked on the words that ask for it.
		if m.Fails && (!m.Ref.Edition.IsZero() || m.State == string(passage.TermMissed)) {
			fails[m.Ref.Block] = true
		}
	}
	want := map[passage.Standing][]string{}
	for _, u := range whole.Units {
		for standing, so := range map[passage.Standing]bool{
			passage.StandingUntranslated: !u.Fixed && len(u.Edition.Runs) == 0,
			passage.StandingWaiting:      !u.Fixed && u.Edition.Waiting, passage.StandingRejected: !u.Fixed && u.Edition.Rejected,
			passage.StandingFailing: fails[u.Ref.Block],
		} {
			if so {
				want[standing] = append(want[standing], u.Ref.Block)
			}
		}
	}
	for _, standing := range passage.Standings() {
		p := read(&passage.Only{Standing: standing})
		assert.Equal(t, &passage.Only{Standing: standing}, p.Only)
		assert.Equal(t, whole.Counts, p.Counts)
		var got []string
		for _, u := range p.Units {
			got = append(got, u.Ref.Block)
		}
		assert.Equal(t, want[standing], got, standing)
	}
	assert.Equal(t, &passage.Counts{All: len(whole.Units), Untranslated: len(want[passage.StandingUntranslated]),
		Waiting: len(want[passage.StandingWaiting]), Rejected: len(want[passage.StandingRejected]), Failing: len(want[passage.StandingFailing])}, whole.Counts)
}

// The filter finds what the page shows: words written with a character
// reference, and a translation of codes alone, which waits as any other does.
func TestReadPassage_FindsWhatThePageShows(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := plansProject(t, s, wsID)
	ref := func(data string) model.Run {
		return model.Run{Ph: &model.PlaceholderRun{ID: "1", Type: "code:entity", Data: data}}
	}
	price := []model.Run{{Ph: &model.PlaceholderRun{ID: "1", Type: "jsx:var", Data: "{price}"}}}
	cafe := model.NewRunsBlock("", []model.Run{model.TextR("Open at the caf"), ref("&eacute;"), model.TextR(",\nfrom 8"), ref("&nbsp;"), model.TextR("AM")})
	only := model.NewRunsBlock("", price)
	for name, b := range map[string]*model.Block{"cafe": cafe, "only": only} {
		b.ID, b.Name, b.Translatable = name, name, true
	}
	cafe.SetTargetRuns("fr", []model.Run{model.TextR("Ouvert d"), ref("&egrave;"), model.TextR("s 8"), ref("&#160;"), model.TextR("h")})
	only.SetTargetRuns("fr", price)
	const doc = "docs/cafe.md"
	require.NoError(t, s.ContentStore.StoreItem(t.Context(), projID, "main", &platstore.Item{Name: doc, Format: "markdown"}))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(t.Context(), projID, "main", doc, []*model.Block{cafe, only}))

	narrowsAsItSays(t, s, wsID, projID, doc, "fr")
	for words, want := range map[string]int{
		"CAF\u00c9, from 8 AM": 1, "d\u00e8s 8 h": 1, "caf,": 0, "eacute": 0, "price": 0,
	} {
		p := readPassage(t, s, wsID, projID, passage.Request{Ref: addressOf(doc, "", "fr"), Extent: passage.ExtentDocument, Marks: []passage.MarkKind{}, Only: &passage.Only{Text: words}})
		assert.Len(t, p.Units, want, words)
		assert.Equal(t, &passage.Counts{All: want, Waiting: want}, p.Counts, words)
	}
}

func TestDecisionTitle(t *testing.T) {
	const at = "2026-12-24T10:00:00Z"
	for want, d := range map[string]venue.UnitDecision{
		"Approved":            {Status: "established", ReviewState: venue.ReviewStateApproved, DecidedAt: at},
		"Rejected":            {Status: "draft", ReviewState: venue.ReviewStateRejected, DecidedAt: at},
		"Decision taken back": {Status: "translated", DecidedAt: at},
		"":                    venue.UnitDecision{Status: "established", ReviewState: venue.ReviewStateApproved, DecidedAt: at}.AsBasis(model.TargetStatusTranslated),
	} {
		assert.Equal(t, want, decisionTitle(d, false))
	}
}

// rejectionProject is a governed project with two French translations that
// wait for review, "Bonjour" and "Au revoir".
func rejectionProject(t *testing.T, s *Server, wsID, ownerID string) (string, map[string]string) {
	t.Helper()
	b1 := &model.Block{ID: "b1", Translatable: true}
	b1.SetSourceText("Hello")
	b1.SetTargetText("fr", "Bonjour")
	b2 := &model.Block{ID: "b2", Translatable: true}
	b2.SetSourceText("Goodbye")
	b2.SetTargetText("fr", "Au revoir")
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{b1, b2})
	seedCheckedTerminology(t, s, "rl")
	seedReviewTask(t, s, wsID, projID, "fr", ownerID)
	return projID, ids
}

const (
	approveFrench = `{"target_locale":"fr","reviewed":true}`
	rejectFrench  = `{"target_locale":"fr","reviewed":false,"status":"draft"}`
)

// A rejection of the last translation that waits ends the review as an
// approval of it does: the reviewer's task closes and the run that follows
// drafts the rejected one. Before that nothing starts.
func TestReviewLoop_RejectingTheLastContinues(t *testing.T) {
	s, _, wsID, ownerID := newReviewLoopHarness(t)
	projID, ids := rejectionProject(t, s, wsID, ownerID)
	reviewer := changeCaller{user: ownerID, perms: platauth.PermAll, ws: wsID}
	open := func() int {
		t.Helper()
		n, err := s.TaskStore.CountOpenByType(t.Context(), wsID, projID, "review")
		require.NoError(t, err)
		return n
	}

	rec := decideFromBody(t, s, projID, ids["Hello"], rejectFrench, reviewer)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, open(), "another translation waits")
	assert.Nil(t, reviewRun(t, s, projID))

	rec = decideFromBody(t, s, projID, ids["Goodbye"], approveFrench, reviewer)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Zero(t, open(), "nothing waits for a reviewer: the rejected one waits for a draft")
	require.Eventually(t, func() bool { return reviewRun(t, s, projID) != nil },
		30*time.Second, 50*time.Millisecond, "the review is over, so the loop goes on")
}

// The other way round: the rejection comes last.
func TestReviewLoop_ARejectionCanBeTheLast(t *testing.T) {
	s, _, wsID, ownerID := newReviewLoopHarness(t)
	projID, ids := rejectionProject(t, s, wsID, ownerID)
	reviewer := changeCaller{user: ownerID, perms: platauth.PermAll, ws: wsID}
	for _, d := range [][2]string{{"Goodbye", approveFrench}, {"Hello", rejectFrench}} {
		rec := decideFromBody(t, s, projID, ids[d[0]], d[1], reviewer)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	require.Eventually(t, func() bool { return reviewRun(t, s, projID) != nil }, 30*time.Second, 50*time.Millisecond)
}

// Approving every translation that passes the checks leaves out a rejected
// one, which passes them too: a person has decided on it.
func TestApprovePassing_LeavesARejectedTranslation(t *testing.T) {
	s, _, wsID, ownerID := newReviewLoopHarness(t)
	projID, ids := rejectionProject(t, s, wsID, ownerID)
	reviewer := changeCaller{user: ownerID, perms: platauth.PermAll, ws: wsID}
	rec := decideFromBody(t, s, projID, ids["Hello"], rejectFrench, reviewer)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec, resp := callApprovePassing(t, s, wsID, projID, ownerID, `{}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, resp.Approved)
	assert.Zero(t, resp.RemainingPending)
	rejected, err := s.ContentStore.GetBlock(t.Context(), projID, "main", ids["Hello"])
	require.NoError(t, err)
	assert.Equal(t, model.TargetStatusDraft, targetStatusOf(t, rejected.Block, "fr"))
}

// Whoever ends the wait for a reviewer is a reviewer of the language, on every
// route that takes a decision. Anybody else is refused, the translation keeps
// waiting, and no review is over because of it.
func TestReject_TakesTheReviewPermissionOnEveryRoute(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	s := w.srv
	pg, ok := s.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok)
	s.TaskStore = bstore.NewTaskStore(pg.SQLDB())

	blocks, err := pg.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: w.alpha, Stream: "main", ItemName: "zz-review.md"})
	require.NoError(t, err)
	i := slices.IndexFunc(blocks, func(b *venue.StoredBlock) bool { return b.Block.HasTarget("de") })
	require.GreaterOrEqual(t, i, 0)
	german := blocks[i] // the project's only German translation, by a colleague
	seedReviewTask(t, s, w.wsID, w.alpha, "de", "somebody")

	in := "/api/v1/policy/"
	reject := map[string]func(t *testing.T, bearer, locale string) *httptest.ResponseRecorder{
		"a change set, as the web and the phone send it": func(t *testing.T, bearer, locale string) *httptest.ResponseRecorder {
			sb, err := pg.GetBlock(t.Context(), w.alpha, "main", german.ID)
			require.NoError(t, err)
			set, err := json.Marshal(change.Set{Ops: []change.Op{decide(at("zz-review.md", sb.SourceID, locale),
				platstore.TargetRevision(sb, model.LocaleID(locale)), change.OutcomeReject)}})
			require.NoError(t, err)
			return w.do(t, http.MethodPost, in+"projects/"+w.alpha+"/streams/main/changes", bearer, string(set))
		},
		"a decision on a selection": func(t *testing.T, bearer, locale string) *httptest.ResponseRecorder {
			return w.do(t, http.MethodPost, in+w.alpha+"/blocks/main/bulk-review", bearer,
				`{"block_ids":["`+german.ID+`"],"target_locale":"`+locale+`","approve":false,"status":"draft"}`)
		},
	}
	waits := func(t *testing.T, locale string) bool {
		t.Helper()
		refs, _, err := pg.ListPendingReview(t.Context(), platstore.PendingReviewQuery{ProjectID: w.alpha, Stream: "main", Locales: []string{locale}})
		require.NoError(t, err)
		return slices.ContainsFunc(refs, func(r platstore.PendingReviewRef) bool { return r.BlockID == german.ID })
	}
	open := func(t *testing.T) int {
		t.Helper()
		n, err := s.TaskStore.CountOpenByType(t.Context(), w.wsID, w.alpha, "review")
		require.NoError(t, err)
		return n
	}

	people := map[string]string{
		"a translator":         w.role(t, "u-translator", w.alpha, "translator"),
		"a reviewer of French": w.role(t, "u-french", w.alpha, "reviewer", "fr"),
	}
	for route, send := range reject {
		for who, bearer := range people {
			t.Run(route+" by "+who, func(t *testing.T) {
				rec := send(t, bearer, "de")
				assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
				assert.True(t, waits(t, "de"), "it still waits for a reviewer")
				assert.Equal(t, 1, open(t), "and the review of German goes on")
				sb, err := pg.GetBlock(t.Context(), w.alpha, "main", german.ID)
				require.NoError(t, err)
				assert.Equal(t, german.Block.TargetText("de"), sb.Block.TargetText("de"))
				decisions, err := pg.ListUnitDecisions(t.Context(), w.alpha, "main")
				require.NoError(t, err)
				assert.Empty(t, decisions, "and nothing is recorded")
			})
		}
	}

	t.Run("a translator may withdraw", func(t *testing.T) {
		sb, err := pg.GetBlock(t.Context(), w.alpha, "main", german.ID)
		require.NoError(t, err)
		set, err := json.Marshal(change.Set{Ops: []change.Op{decide(at("zz-review.md", sb.SourceID, "de"),
			platstore.TargetRevision(sb, "de"), change.OutcomeWithdraw)}})
		require.NoError(t, err)
		rec := w.do(t, http.MethodPost, in+"projects/"+w.alpha+"/streams/main/changes", people["a translator"], string(set))
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.True(t, waits(t, "de"), "a withdrawal leaves nothing decided")
	})

	german2 := w.role(t, "u-german", w.alpha, "reviewer", "de")
	rec := reject["a change set, as the web and the phone send it"](t, german2, "de")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, waits(t, "de"), "a reviewer of German has decided")
	assert.Zero(t, open(t), "which was the last German translation that waited")

	withdraw := map[string]func(t *testing.T, bearer string) *httptest.ResponseRecorder{
		"a change set": func(t *testing.T, bearer string) *httptest.ResponseRecorder {
			sb, err := pg.GetBlock(t.Context(), w.alpha, "main", german.ID)
			require.NoError(t, err)
			set, err := json.Marshal(change.Set{Ops: []change.Op{decide(at("zz-review.md", sb.SourceID, "de"),
				platstore.TargetRevision(sb, "de"), change.OutcomeWithdraw)}})
			require.NoError(t, err)
			return w.do(t, http.MethodPost, in+"projects/"+w.alpha+"/streams/main/changes", bearer, string(set))
		},
		"a decision on a selection": func(t *testing.T, bearer string) *httptest.ResponseRecorder {
			return w.do(t, http.MethodPost, in+w.alpha+"/blocks/main/bulk-review", bearer,
				`{"block_ids":["`+german.ID+`"],"target_locale":"de","approve":false}`)
		},
	}
	for route, send := range withdraw {
		for who, bearer := range people {
			t.Run("taking the rejection back by "+route+", by "+who, func(t *testing.T) {
				rec := send(t, bearer)
				if who == "a translator" {
					assert.Contains(t, rec.Body.String(), "taking back a rejection takes the review permission for de")
				} else {
					assert.Equal(t, http.StatusForbidden, rec.Code, "German is none of their languages")
				}
				assert.False(t, waits(t, "de"), "the rejection stands")
				sb, err := pg.GetBlock(t.Context(), w.alpha, "main", german.ID)
				require.NoError(t, err)
				d, err := pg.GetUnitDecision(t.Context(), w.alpha, "main", sb.ItemName, sb.SourceID, "de")
				require.NoError(t, err)
				assert.Equal(t, venue.ReviewStateRejected, d.ReviewState)
			})
		}
	}
	rec = withdraw["a change set"](t, german2)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, waits(t, "de"), "a reviewer took it back, so it waits for a decision")

	rec = reject["a decision on a selection"](t, people["a reviewer of French"], "fr")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, waits(t, "fr"))
}

// rejectingStore records a reviewer's rejection right before the write of the
// next decision, as one that comes in after the check would be.
type rejectingStore struct {
	*bstore.PostgresStore
	reject func()
}

func (s *rejectingStore) ReviewBlock(ctx context.Context, projectID, stream, blockID, variant string,
	judge func(*venue.StoredBlock, *venue.UnitDecision) (platstore.BlockReview, error),
) (*venue.StoredBlock, error) {
	if reject := s.reject; reject != nil {
		s.reject = nil
		reject()
	}
	return s.PostgresStore.ReviewBlock(ctx, projectID, stream, blockID, variant, judge)
}

// The write asks once more what a withdrawal takes back: a decision that was
// not there when the withdrawal was checked stands too.
func TestWithdraw_KeepsADecisionThatComesInAfterTheCheck(t *testing.T) {
	for outcome, refusal := range map[change.Outcome]string{
		change.OutcomeReject:    "taking back a rejection takes the review permission for fr",
		change.OutcomeEstablish: "taking back an approval takes the review permission for fr",
	} {
		t.Run(string(outcome), func(t *testing.T) {
			s, wsID, _ := newRecheckHarness(t)
			projID, _ := plansProject(t, s, wsID)
			sb := plansBlock(t, s, projID, "p-2")
			fr := at(plansDoc, sb.SourceID, "fr")
			reviewer := changeCaller{user: "reviewer", perms: platauth.PermAll, ws: wsID}
			translator := changeCaller{user: "translator", perms: platauth.PermTranslate, ws: wsID}
			rec, _ := sendChanges(t, s, projID, translator, change.Set{Ops: []change.Op{setText(fr, platstore.TargetRevision(sb, "fr"), "Rien ici.")}})
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			rev := platstore.TargetRevision(plansBlock(t, s, projID, "p-2"), "fr")

			pg := s.ContentStore.(*bstore.PostgresStore)
			s.ContentStore = &rejectingStore{PostgresStore: pg, reject: func() {
				rec, _ := sendChanges(t, s, projID, reviewer, change.Set{Ops: []change.Op{decide(fr, rev, outcome)}})
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			}}
			rec, res := sendChanges(t, s, projID, translator, change.Set{Ops: []change.Op{decide(fr, rev, change.OutcomeWithdraw)}})
			require.Len(t, res.Ops, 1, rec.Body.String())
			require.NotNil(t, res.Ops[0].Error, rec.Body.String())
			assert.Equal(t, change.OpRefused, res.Ops[0].Status)
			assert.Equal(t, refusal, res.Ops[0].Error.Message)
			d, err := pg.GetUnitDecision(t.Context(), projID, "main", sb.ItemName, sb.SourceID, "fr")
			require.NoError(t, err)
			require.NotNil(t, d)
			assert.Equal(t, "reviewer", d.DecidedBy)
		})
	}
}

// A decision that cannot be read is no permission to take one back.
func TestWithdraw_AnUnreadDecisionRefusesForNow(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := plansProject(t, s, wsID)
	sb := plansBlock(t, s, projID, "p-2")
	fr := at(plansDoc, sb.SourceID, "fr")
	s.ContentStore = &unreadStore{PostgresStore: s.ContentStore.(*bstore.PostgresStore), decisions: errors.New("the ledger does not answer")}
	rec, _ := sendChanges(t, s, projID, changeCaller{user: "translator", perms: platauth.PermTranslate, ws: wsID},
		change.Set{Ops: []change.Op{decide(fr, platstore.TargetRevision(sb, "fr"), change.OutcomeWithdraw)}})
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
}

// The page that sent a change knows it already, and tells its events by the
// request: the ones the server relays for it carry that id.
func TestApplyChanges_ItsEventsNameTheRequest(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, _ := plansProject(t, s, wsID)
	sb := plansBlock(t, s, projID, "p-2")
	ref := addressOf(plansDoc, sb.SourceID, "fr")
	p := readPassage(t, s, wsID, projID, passage.Request{Ref: ref})
	unit := p.Units[slices.IndexFunc(p.Units, func(u passage.Unit) bool { return u.Ref.Block == sb.SourceID })]
	require.NotNil(t, unit.Edition)

	var mu sync.Mutex
	got := map[string]string{}
	sub := s.EventBus.SubscribeAll(func(ev platev.Event) {
		mu.Lock()
		defer mu.Unlock()
		got[string(ev.Type)] = ev.RequestID
	})
	t.Cleanup(func() { s.EventBus.Unsubscribe(sub) })

	body, err := json.Marshal(change.Set{Ops: []change.Op{setText(at(plansDoc, sb.SourceID, "fr"), unit.Edition.Rev, "Rien ici.")}})
	require.NoError(t, err)
	c, rec := changesContext(t, projID, changeCaller{user: "translator", perms: platauth.PermAll, ws: wsID}, body)
	atAddress(c, "rc")
	c.Set("request_id", "req-of-the-page")
	require.NoError(t, s.HandleApplyChanges(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.EventuallyWithT(t, func(t *assert.CollectT) {
		mu.Lock()
		defer mu.Unlock()
		assert.Equal(t, "req-of-the-page", got["editor.block.updated"])
		assert.Equal(t, "req-of-the-page", got[string(platev.EventContentChanged)])
	}, 5*time.Second, 20*time.Millisecond)
}
