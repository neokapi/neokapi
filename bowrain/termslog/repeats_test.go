package termslog_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/projector"
	fw "github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// importAs imports a file as a member of the fixture, or for "agent" as a tool that
// ann runs, and returns the report with the concepts
// that were written.
func importAs(t *testing.T, tb *sqlterms.PostgresStore, member string, file []fw.ImportRow, src sqlterms.ImportSource) (sqlterms.ImportReport, []string) {
	t.Helper()
	by := platstore.Pusher{UserID: member}
	if member == "agent" {
		by = platstore.Pusher{UserID: "ann", Tool: "agent"}
	}
	ctx, outcome := termslog.WithOutcome(termslog.WithWriter(t.Context(), by))
	src.Waits, src.Repeats = outcome.Waits, outcome.Repeats
	var wrote []string
	src.Wrote = func(row sqlterms.ImportedRow) { wrote = append(wrote, row.Concept.ID) }
	report, err := sqlterms.ImportRows(ctx, tb, file, src)
	require.NoError(t, err)
	return report, wrote
}

// open are the suggestions that wait in the log of p-a.
func open(t *testing.T, cs *bstore.PostgresStore, tb *sqlterms.PostgresStore) []string {
	t.Helper()
	fold, err := tb.RecorderOf().(*termslog.Log).Fold(t.Context(), cs.DB())
	require.NoError(t, err)
	var out []string
	for _, op := range fold.Suggestions["p-a"] {
		out = append(out, op.ID)
	}
	return out
}

// decide keeps or drops (by) each suggestion that waits, as ann.
func decide(t *testing.T, cs *bstore.PostgresStore, tb *sqlterms.PostgresStore, by string) {
	t.Helper()
	ann := gatePrincipal(t.Context(), t, cs, fixtureGate, "p-a", platstore.Pusher{UserID: "ann"})
	for _, id := range open(t, cs, tb) {
		require.NoError(t, cs.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
			logs, err := admission.ReadWorkspace(ctx, tx, admission.Project{ID: "p-a", Key: keyA})
			if err != nil {
				return err
			}
			parts, err := logs.Answers(ctx, logs.Copies("p-a", id), by)
			if err != nil {
				return err
			}
			_, err = admission.AdmitAnswer(ctx, tx, ann, parts)
			return err
		}))
	}
	require.Empty(t, open(t, cs, tb))
	require.NoError(t, tb.RecorderOf().(*termslog.Log).MaterializeStore(t.Context(), tb))
}

// A member who may not manage terms ("tr") imports a file again before anybody
// decided about its terms. No log changes, and the report counts the terms as
// waiting. A file with one other term adds a suggestion for that one.
func TestImport_TheSameFileAgainAddsNoSuggestion(t *testing.T) {
	cs, tb := fixture(t)
	report, wrote := importAs(t, tb, "tr", csvFile(t, 3), termsImport("import-1"))
	assert.Equal(t, sqlterms.ImportReport{Suggested: 3}, report)
	assert.Len(t, wrote, 3)
	waiting, appended := open(t, cs, tb), segments(t, cs)
	require.Len(t, waiting, 2*3, "each concept is put, and widened to the workspace")

	for _, id := range []string{"import-2", "import-3"} {
		report, wrote = importAs(t, tb, "tr", csvFile(t, 3), termsImport(id))
		assert.Equal(t, sqlterms.ImportReport{Suggested: 3}, report, id)
		assert.Empty(t, wrote, id)
		assert.Equal(t, waiting, open(t, cs, tb), id)
		assert.Equal(t, appended, segments(t, cs), id)
	}
	// So does an import by somebody else who may only suggest.
	report, _ = importAs(t, tb, "agent", csvFile(t, 3), termsImport("import-4"))
	assert.Equal(t, sqlterms.ImportReport{Suggested: 3}, report)
	assert.Equal(t, waiting, open(t, cs, tb))

	report, wrote = importAs(t, tb, "tr", csvFile(t, 4), termsImport("import-5"))
	assert.Equal(t, sqlterms.ImportReport{Suggested: 4}, report)
	assert.Len(t, wrote, 1)
	assert.Len(t, open(t, cs, tb), 2*4)
	imports, err := tb.Imports(t.Context(), 10)
	require.NoError(t, err)
	assert.Len(t, imports, 5)
}

// Once a person decided about the terms, an import of the file finds them in
// force, or suggests them again where they were dropped. A member who manages
// terms puts them in force, also while they wait.
func TestImport_TheSameFileAfterADecision(t *testing.T) {
	t.Run("kept", func(t *testing.T) {
		cs, tb := fixture(t)
		importAs(t, tb, "tr", csvFile(t, 2), termsImport("import-1"))
		decide(t, cs, tb, projector.OriginKeep)
		require.Len(t, rows(t, tb), 2)
		report, _ := importAs(t, tb, "tr", csvFile(t, 2), termsImport("import-2"))
		assert.Equal(t, sqlterms.ImportReport{Unchanged: 2}, report)
		assert.Empty(t, open(t, cs, tb))
	})
	t.Run("dropped", func(t *testing.T) {
		cs, tb := fixture(t)
		importAs(t, tb, "tr", csvFile(t, 2), termsImport("import-1"))
		decide(t, cs, tb, projector.OriginDrop)
		require.Empty(t, rows(t, tb))
		report, wrote := importAs(t, tb, "tr", csvFile(t, 2), termsImport("import-2"))
		assert.Equal(t, sqlterms.ImportReport{Suggested: 2}, report)
		assert.Len(t, wrote, 2)
		assert.Len(t, open(t, cs, tb), 2*2)
	})
	t.Run("imported by a member who manages terms", func(t *testing.T) {
		_, tb := fixture(t)
		importAs(t, tb, "tr", csvFile(t, 2), termsImport("import-1"))
		report, wrote := importAs(t, tb, "ann", csvFile(t, 2), termsImport("import-2"))
		assert.Equal(t, sqlterms.ImportReport{Created: 2}, report)
		assert.Len(t, wrote, 2)
		assert.Len(t, rows(t, tb), 2)
	})
}

// exported is the JSON export of one stored concept, with the revision it has,
// after a person edited it.
func exported(t *testing.T, tb *sqlterms.PostgresStore, id string, edit func(*termtypes.Concept)) []fw.ImportRow {
	t.Helper()
	c, rev, ok, err := tb.GetConceptAt(t.Context(), id)
	require.NoError(t, err)
	require.True(t, ok)
	edit(&c)
	doc, err := json.Marshal(fw.JSONStore{Concepts: []termtypes.Concept{c}, Revisions: map[string]string{id: rev}})
	require.NoError(t, err)
	file, err := fw.ParseJSON(strings.NewReader(string(doc)))
	require.NoError(t, err)
	return file
}

// A suggested change of a concept in force is the same change as long as the
// concept it leaves is the same.
func TestImport_TheSameSuggestedChange(t *testing.T) {
	cs, tb := fixture(t)
	require.NoError(t, tb.AddConcept(managerCtx(t), concept("c-quay", "quay")))
	define := func(text string) func(*termtypes.Concept) {
		return func(c *termtypes.Concept) { c.Definition = text }
	}
	report, _ := importAs(t, tb, "tr", exported(t, tb, "c-quay", define("where ships berth")), termsImport("import-1"))
	assert.Equal(t, sqlterms.ImportReport{Suggested: 1}, report)
	require.Len(t, open(t, cs, tb), 1)
	_, wrote := importAs(t, tb, "tr", exported(t, tb, "c-quay", define("where ships berth")), termsImport("import-2"))
	assert.Empty(t, wrote)
	_, wrote = importAs(t, tb, "tr", exported(t, tb, "c-quay", define("a stone landing")), termsImport("import-3"))
	assert.Len(t, wrote, 1, "another definition is another suggestion")
	require.Len(t, open(t, cs, tb), 2)

	// Ann changes the domain. The definition that waits still leaves the concept
	// this file has.
	c, rev, _, err := tb.GetConceptAt(t.Context(), "c-quay")
	require.NoError(t, err)
	c.Domain = "harbour"
	_, err = tb.UpdateConcept(managerCtx(t), c, "", rev)
	require.NoError(t, err)
	_, wrote = importAs(t, tb, "tr", exported(t, tb, "c-quay", define("where ships berth")), termsImport("import-4"))
	assert.Empty(t, wrote)
	// A file that takes the domain out again suggests more than what waits.
	_, wrote = importAs(t, tb, "tr", exported(t, tb, "c-quay", func(c *termtypes.Concept) { c.Definition, c.Domain = "where ships berth", "" }), termsImport("import-5"))
	assert.Len(t, wrote, 1)
	assert.Len(t, open(t, cs, tb), 3)
}

// New concepts that a member suggests together, such as the terms of an approved
// scan, get an id each time. The terms are compared, and where they apply.
func TestCreateConcepts_TheSameTermsAgain(t *testing.T) {
	cs, tb := fixture(t)
	create := func(concepts ...termtypes.Concept) *termslog.Outcome {
		t.Helper()
		ctx, outcome := termslog.WithOutcome(termslog.WithWriter(t.Context(), platstore.Pusher{UserID: "tr"}))
		require.NoError(t, tb.CreateConcepts(ctx, concepts))
		return outcome
	}
	first := create(concept("c-1", "quay"), concept("c-2", "pier"))
	assert.True(t, first.Waits("c-1"))
	assert.False(t, first.Repeats("c-1"))
	waiting := open(t, cs, tb)
	require.Len(t, waiting, 2*2)

	again := create(concept("c-3", "quay"), concept("c-4", "pier"))
	assert.True(t, again.Waits("c-3"), "a term that waits already waits")
	assert.True(t, again.Repeats("c-3"))
	assert.True(t, again.Suggested())
	assert.Equal(t, waiting, open(t, cs, tb))

	limited, defined := concept("c-5", "quay"), concept("c-6", "pier")
	termscope.Limit(&limited, "p-a")
	defined.Definition = "a landing on piles"
	other := create(limited, defined)
	assert.False(t, other.Repeats("c-5"), "for one project, and what waits is for the workspace")
	assert.False(t, other.Repeats("c-6"))
	assert.Len(t, open(t, cs, tb), 2*2+1+2)
}

// A suggestion that one of the logs does not contain is added whole, so that a
// person decides about it for every project at once.
func TestImport_AProjectThatCameLaterGetsTheSuggestion(t *testing.T) {
	cs, tb := fixture(t)
	importAs(t, tb, "tr", csvFile(t, 1), termsImport("import-1"))
	const later = "prj_termslogcccccccccccccccccccc"
	require.NoError(t, cs.CreateProject(t.Context(), &platstore.Project{
		ID: "p-c", Name: "p-c", DefaultSourceLanguage: "en", WorkspaceID: "ws-harbour", Properties: map[string]string{},
	}))
	_, err := cs.BindContextKey(t.Context(), "p-c", later)
	require.NoError(t, err)

	_, wrote := importAs(t, tb, "tr", csvFile(t, 1), termsImport("import-2"))
	assert.Len(t, wrote, 1)
	fold, err := tb.RecorderOf().(*termslog.Log).Fold(t.Context(), cs.DB())
	require.NoError(t, err)
	assert.Len(t, fold.Suggestions["p-c"], 2)
	assert.Len(t, fold.Suggestions["p-a"], 4)
	_, wrote = importAs(t, tb, "tr", csvFile(t, 1), termsImport("import-3"))
	assert.Empty(t, wrote)
}
