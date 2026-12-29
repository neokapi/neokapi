package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// termsHeard are the events of the terms that a server published.
type termsHeard struct {
	mu     sync.Mutex
	events []platev.Event
}

// hearTerms records what the server publishes about terms from now on.
func hearTerms(t *testing.T, s *Server) *termsHeard {
	t.Helper()
	h := &termsHeard{}
	sub := s.EventBus.SubscribeAll(func(ev platev.Event) {
		if strings.HasPrefix(string(ev.Type), "concept.") || changesTerms(ev) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.events = append(h.events, ev)
		}
	})
	t.Cleanup(func() { s.EventBus.Unsubscribe(sub) })
	return h
}

// ofType waits until n events of a type were published, and returns them.
func (h *termsHeard) ofType(t *testing.T, typ platev.EventType, n int) []platev.Event {
	t.Helper()
	var got []platev.Event
	require.Eventually(t, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		got = slices.DeleteFunc(slices.Clone(h.events), func(ev platev.Event) bool { return ev.Type != typ })
		return len(got) >= n
	}, 20*time.Second, 10*time.Millisecond, "%d events of the type %s", n, typ)
	require.Len(t, got, n, typ)
	return got
}

// jsonFile is a terms file with the concepts.
func jsonFile(t *testing.T, concepts ...termtypes.Concept) ImportJSONRequest {
	t.Helper()
	doc, err := json.Marshal(terms.JSONStore{Concepts: concepts})
	require.NoError(t, err)
	return ImportJSONRequest{JSONContent: string(doc), Source: "terms.json"}
}

// termAt is a concept with one English term at a point.
func termAt(text string, point platauth.CoordinateFilter) termtypes.Concept {
	c := termtypes.Concept{ID: "c-" + text, Terms: enTerm(text)}
	c.ScopeToPoint("", point)
	return c
}

// A member who manages the terms of one region imports a file with terms of two.
// The response counts the terms that wait for a person by themselves, no event
// reports them as created, and the feed has one entry for them.
func TestConceptImport_CountsWhatWaitsForAPerson(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.limitedTo(t, acmeRegion)
	heard := hearTerms(t, p.s)
	waiting := len(suggestedIn(t, p.matrixEnv, p.f, pOwner, ""))

	var got map[string]any
	p.ask(t, pAdmin, p.f, http.MethodPost, "/concepts/import/json",
		jsonFile(t, termAt("mxquay", acmeRegion), termAt("mxberth", globexRegion), termAt("mxpier", globexRegion)), &got)
	assert.EqualValues(t, 1, got["created"])
	assert.EqualValues(t, 1, got["imported"])
	assert.EqualValues(t, 2, got["suggested"])
	assert.Len(t, suggestedIn(t, p.matrixEnv, p.f, pOwner, ""), waiting+2)

	told := heard.ofType(t, platev.EventContextRecorded, 1)
	change := platev.ParseContextChange(told[0].Data)
	assert.Equal(t, platev.ContextCounts{platev.ContextItemTerm: {platev.ContextOpPropose: 2}}, change.Counts)
	created := heard.ofType(t, "concept.created", 1)
	assert.Equal(t, platev.ContextCounts{platev.ContextItemTerm: {platev.ContextOpAdd: 1}}, platev.ParseContextChange(created[0].Data).Counts)
}

// A member imports a file again while its terms wait for a person. The response
// counts them as waiting, no second suggestion is added, and the feed gets no
// second entry. The owner's import of the same file puts them in force.
func TestConceptImport_TheSameFileAgainWhileItsTermsWait(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.limitedTo(t, acmeRegion)
	heard := hearTerms(t, p.s)
	file := jsonFile(t, termAt("mxberth", globexRegion), termAt("mxpier", globexRegion))
	var first, again map[string]any
	p.ask(t, pAdmin, p.f, http.MethodPost, "/concepts/import/json", file, &first)
	require.EqualValues(t, 2, first["suggested"])
	waiting, appended := suggestedIn(t, p.matrixEnv, p.f, pOwner, ""), p.segmentsOf(t, p.f)
	heard.ofType(t, platev.EventContextRecorded, 1)

	for range 2 {
		p.ask(t, pAdmin, p.f, http.MethodPost, "/concepts/import/json", file, &again)
		assert.EqualValues(t, 2, again["suggested"])
		assert.EqualValues(t, 0, again["imported"])
		assert.NotEqual(t, first["import"], again["import"])
	}
	assert.Len(t, suggestedIn(t, p.matrixEnv, p.f, pOwner, ""), len(waiting))
	assert.Equal(t, appended, p.segmentsOf(t, p.f))

	p.ask(t, pOwner, p.f, http.MethodPost, "/concepts/import/json", file, &again)
	assert.EqualValues(t, 2, again["created"])
	assert.EqualValues(t, 0, again["suggested"])
	// The events of the owner's import come after those of the others.
	heard.ofType(t, "concept.created", 2)
	heard.ofType(t, platev.EventContextRecorded, 1)
}

// completedScan is a context scan whose draft a person can approve.
func completedScan(t *testing.T, s *Server) string {
	t.Helper()
	if s.ContextScanStore == nil {
		wireContextScan(t, s)
	}
	job := &jobs.ContextScanJob{ID: id.New(), WorkspaceID: "test-ws", WorkspaceSlug: "test",
		Status: jobs.ContextScanStatusCompleted, Request: json.RawMessage(`{"paste_text":"We write plainly."}`)}
	require.NoError(t, s.ContextScanStore.CreateContextScanJob(t.Context(), job))
	require.NoError(t, s.ContextScanStore.UpdateContextScanJobStatus(t.Context(), job.ID, jobs.ContextScanStatusCompleted, ""))
	return job.ID
}

// scanApproval approves a profile with the terms.
func scanApproval(texts ...string) ContextScanApproveRequest {
	req := ContextScanApproveRequest{Profile: VoiceProfileRequest{Name: "Harbour"}, Locale: "en"}
	for _, text := range texts {
		req.Terms = append(req.Terms, ContextScanApprovedTerm{Term: text})
	}
	return req
}

// segmentsOf counts the segments in the logs of the cell's projects.
func (env *matrixEnv) segmentsOf(t *testing.T, f *matrixFixture) int {
	t.Helper()
	n := 0
	for _, project := range []string{f.A, f.B} {
		names, err := env.cs.ListContextObjects(t.Context(), project, workspace.RemoteLogDir)
		require.NoError(t, err)
		n += len(names)
	}
	return n
}

// The terms of an approved scan are one write, however many there are: one
// segment in the log of each project.
func TestContextScanApprove_TheTermsAreOneWrite(t *testing.T) {
	env, f := writerEnv(t)
	// The first approval stores the profile, and the second changes nothing in it.
	env.ask(t, pOwner, f, http.MethodPost, "/context-scans/"+completedScan(t, env.s)+"/approve", scanApproval("mx first"), nil)
	before := env.segmentsOf(t, f)

	var texts []string
	for i := range 30 {
		texts = append(texts, fmt.Sprintf("mx berth %d", i))
	}
	// A term that is there, and one that is given twice, are not written again.
	var got ContextScanApproveResponse
	env.ask(t, pOwner, f, http.MethodPost, "/context-scans/"+completedScan(t, env.s)+"/approve",
		scanApproval(append(texts, "mx first", "MX berth 7")...), &got)
	assert.Equal(t, 30, got.ConceptsCreated)
	assert.Equal(t, 2, got.ConceptsExisting)
	require.Len(t, got.ConceptIDs, 32)
	assert.Contains(t, got.ConceptIDs[:31], got.ConceptIDs[31], "the concept of the term that is given twice")
	assert.Equal(t, before+2, env.segmentsOf(t, f), "one segment for each project")
}

// A database that rejects one term of an approval leaves none of them.
func TestContextScanApprove_AFailureWritesNoTerm(t *testing.T) {
	env, f := writerEnv(t)
	_, err := env.cs.DB().Exec(`CREATE FUNCTION reject_term() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.text = 'mx berth 2' THEN RAISE EXCEPTION 'the disk is full'; END IF;
			RETURN NEW;
		END $$`)
	require.NoError(t, err)
	_, err = env.cs.DB().Exec(`CREATE TRIGGER reject_term BEFORE INSERT ON tb_terms FOR EACH ROW EXECUTE FUNCTION reject_term()`)
	require.NoError(t, err)
	heard := hearTerms(t, env.s)

	status, raw := env.send(t, pOwner, f, http.MethodPost, "/api/v1/test/context-scans/"+completedScan(t, env.s)+"/approve",
		scanApproval("mx berth 1", "mx berth 2", "mx berth 3"))
	require.Equal(t, http.StatusInternalServerError, status, string(raw))
	var got struct {
		Applied ContextScanApproveResponse `json:"applied"`
	}
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Zero(t, got.Applied.ConceptsCreated)
	assert.Empty(t, got.Applied.ConceptIDs)
	var n int
	require.NoError(t, env.cs.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM tb_terms WHERE text LIKE 'mx berth%'`).Scan(&n))
	assert.Zero(t, n)

	_, err = env.cs.DB().Exec(`DROP TRIGGER reject_term ON tb_terms`)
	require.NoError(t, err)
	var again ContextScanApproveResponse
	env.ask(t, pOwner, f, http.MethodPost, "/context-scans/"+completedScan(t, env.s)+"/approve",
		scanApproval("mx berth 1", "mx berth 2", "mx berth 3"), &again)
	assert.Equal(t, 3, again.ConceptsCreated)
	heard.ofType(t, "concept.created", 3)
}

// A member who manages the terms of one region approves a scan. Its terms are for
// every region, so they wait for a person, and the feed has one entry for them.
func TestContextScanApprove_TermsThatWaitForAPerson(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.limitedTo(t, acmeRegion)
	heard := hearTerms(t, p.s)

	var got ContextScanApproveResponse
	p.ask(t, pAdmin, p.f, http.MethodPost, "/context-scans/"+completedScan(t, p.s)+"/approve", scanApproval("mxquay", "mxberth"), &got)
	assert.Equal(t, 2, got.ConceptsSuggested)
	assert.Zero(t, got.ConceptsCreated)
	assert.Empty(t, got.ConceptIDs)

	told := heard.ofType(t, platev.EventContextRecorded, 1)
	assert.Equal(t, platev.ContextCounts{platev.ContextItemTerm: {platev.ContextOpPropose: 2}}, platev.ParseContextChange(told[0].Data).Counts)
	heard.ofType(t, "concept.created", 0)
}

// A member approves the terms of a scan twice. Each of them waits once, the ones that
// stay the same in every language too.
func TestContextScanApprove_TwiceSuggestsOnce(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.limitedTo(t, acmeRegion)
	heard := hearTerms(t, p.s)
	approval := scanApproval("mxquay", "mxberth")
	approval.Terms = append(approval.Terms, ContextScanApprovedTerm{Term: "Mxkapi", DoNotTranslate: true})

	var first, again ContextScanApproveResponse
	p.ask(t, pAdmin, p.f, http.MethodPost, "/context-scans/"+completedScan(t, p.s)+"/approve", approval, &first)
	require.Equal(t, 2, first.ConceptsSuggested)
	require.Len(t, first.ChangeSetIDs, 1)
	waiting := suggestedIn(t, p.matrixEnv, p.f, pOwner, "")
	heard.ofType(t, platev.EventContextRecorded, 1)

	p.ask(t, pAdmin, p.f, http.MethodPost, "/context-scans/"+completedScan(t, p.s)+"/approve", approval, &again)
	assert.Equal(t, 2, again.ConceptsSuggested)
	assert.Zero(t, again.ConceptsCreated)
	assert.Equal(t, 1, again.ConceptsProposed)
	assert.Equal(t, first.ChangeSetIDs, again.ChangeSetIDs)
	assert.Len(t, suggestedIn(t, p.matrixEnv, p.f, pOwner, ""), len(waiting))

	// Another definition is another proposal.
	approval.Terms[2].Definition = "a tool for content"
	p.ask(t, pAdmin, p.f, http.MethodPost, "/context-scans/"+completedScan(t, p.s)+"/approve", approval, &again)
	assert.Len(t, again.ChangeSetIDs, 1)
	assert.NotEqual(t, first.ChangeSetIDs, again.ChangeSetIDs)
	heard.ofType(t, platev.EventContextRecorded, 1)
}

// One entry of the feed for several concepts is filed where everybody who reads it
// may read the terms it shows.
func TestConceptChanges_ShowWhatTheirReadersMayRead(t *testing.T) {
	limited := func(text string, projects ...string) termtypes.Concept {
		c := termAt(text, nil)
		termscope.Limit(&c, projects...)
		return c
	}
	quay, pier := termAt("quay", nil), termAt("pier", nil)
	for name, tt := range map[string]struct {
		concepts []termtypes.Concept
		project  string
		shows    []string
	}{
		"for the whole workspace":              {[]termtypes.Concept{quay, pier}, "", []string{"quay", "pier"}},
		"for one project":                      {[]termtypes.Concept{limited("berth", "p-a"), limited("buoy", "p-a")}, "p-a", []string{"berth", "buoy"}},
		"for two projects":                     {[]termtypes.Concept{limited("berth", "p-a"), limited("buoy", "p-b")}, "", nil},
		"for a project, then the workspace":    {[]termtypes.Concept{limited("berth", "p-a"), quay}, "", []string{"quay"}},
		"for the workspace, then a project":    {[]termtypes.Concept{quay, limited("berth", "p-a"), pier}, "", []string{"quay", "pier"}},
		"one concept that is for two projects": {[]termtypes.Concept{limited("berth", "p-a", "p-b"), quay}, "", []string{"quay"}},
	} {
		t.Run(name, func(t *testing.T) {
			var all conceptChanges
			var published []knowledge.MergeEvent
			kept := termsKept{decision: "d-1", publish: func(ev knowledge.MergeEvent) { published = append(published, ev) }}
			for _, c := range tt.concepts {
				all.add(conceptChange(platev.ContextOpPropose, c, ""))
				kept.add(conceptEdited(knowledge.EventConceptCreated, "ws", "ada", platev.ContextOpAdd, c, ""))
			}
			kept.done()
			require.Len(t, published, len(tt.concepts))
			last := published[len(published)-1]
			for _, ev := range published[:len(published)-1] {
				assert.Nil(t, ev.Change)
				assert.Equal(t, "d-1", ev.DecisionID)
			}
			for project, change := range map[*string]platev.ContextChange{&all.project: all.change, &last.ProjectID: *last.Change} {
				assert.Equal(t, tt.project, *project)
				var shows []string
				for _, s := range change.Samples {
					shows = append(shows, s.Term)
				}
				assert.Equal(t, tt.shows, shows)
				assert.Equal(t, len(tt.concepts), change.Counts.Total())
			}
		})
	}
}
