package termslog_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	fw "github.com/neokapi/neokapi/terms"
)

func termsImport(id string) sqlterms.ImportSource {
	return sqlterms.ImportSource{ID: id, Name: "terms.csv", By: "ann", At: time.Now()}
}

// csvFile is a file of n terms.
func csvFile(t *testing.T, n int) []fw.ImportRow {
	t.Helper()
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "berth %d,kaiplass %d\n", i, i)
	}
	rows, err := fw.ParseCSV(strings.NewReader(b.String()), fw.CSVImportOptions{SourceLocale: "en", TargetLocale: "nb"})
	require.NoError(t, err)
	return rows
}

// failOn makes the database run the PL/pgSQL statement when a term with the given
// text is written. The returned function takes that back.
func failOn(t *testing.T, cs *bstore.PostgresStore, text, statement string) (lift func()) {
	t.Helper()
	_, err := cs.DB().Exec(`CREATE FUNCTION reject_term() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.text = '` + text + `' THEN ` + statement + `; END IF;
			RETURN NEW;
		END $$`)
	require.NoError(t, err)
	_, err = cs.DB().Exec(`CREATE TRIGGER reject_term BEFORE INSERT OR UPDATE ON tb_terms FOR EACH ROW EXECUTE FUNCTION reject_term()`)
	require.NoError(t, err)
	return func() {
		_, err := cs.DB().Exec(`DROP TRIGGER reject_term ON tb_terms`)
		require.NoError(t, err)
	}
}

// An import is one append to the log of each project, with an operation for each
// concept. The rows are what the logs fold to.
func TestImport_IsOneAppendWithAnOperationForEachConcept(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	report, err := sqlterms.ImportRows(ctx, tb, csvFile(t, 30), termsImport("import-1"))
	require.NoError(t, err)
	assert.Equal(t, sqlterms.ImportReport{Created: 30}, report)
	assert.Equal(t, 2, segments(t, cs), "one segment in the log of each project")
	assert.Len(t, folded(t, cs, "p-a", keyA), 30)
	assert.Len(t, folded(t, cs, "p-b", keyB), 30)
	stored := rows(t, tb)
	require.Len(t, stored, 30)
	for id, at := range stored {
		assert.Equal(t, "workspace", at[1], id)
	}
	readable, err := tb.RecorderOf().(*termslog.Log).ProjectLog(ctx, cs.DB(), "p-a", keyA)
	require.NoError(t, err)
	writes := map[string]bool{}
	for _, e := range readable.Admitted {
		if e.Op.Kind == projector.KindTerms {
			writes[e.Op.ID] = true
		}
	}
	assert.Len(t, writes, 30, "each concept has an operation of its own")

	// The same file changes nothing, and nothing is appended.
	report, err = sqlterms.ImportRows(ctx, tb, csvFile(t, 30), termsImport("import-2"))
	require.NoError(t, err)
	assert.Equal(t, sqlterms.ImportReport{Unchanged: 30}, report)
	assert.Equal(t, 2, segments(t, cs))
	imports, err := tb.Imports(ctx, 10)
	require.NoError(t, err)
	assert.Len(t, imports, 2, "an import that writes nothing is listed too")
}

// A large import is several segments, each of which a checkout can read, in the
// order of the file.
func TestImport_ALargeOneIsSeveralSegments(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	// Each concept has two operations: it is put, and widened to the workspace.
	n := workspace.SegmentOps/2 + 10
	report, err := sqlterms.ImportRows(ctx, tb, csvFile(t, n), termsImport("import-1"))
	require.NoError(t, err)
	assert.Equal(t, n, report.Created)
	assert.Len(t, rows(t, tb), n)
	assert.Equal(t, 4, segments(t, cs), "two in the log of each project")
	entries, err := admission.ReadProjectLog(ctx, cs, "p-a", keyA)
	require.NoError(t, err)
	var order []string
	for _, e := range entries {
		if e.Op.Kind == projector.KindTerms {
			order = append(order, e.Op.ID)
		}
	}
	assert.Len(t, order, n)
	assert.IsIncreasing(t, order)
}

// An import that the database ends in the middle leaves nothing: no concept, no
// operation in a log, no record of the import. The same file then imports whole,
// also when the import ended with its connection.
func TestImport_AFailureInTheMiddleStoresNothing(t *testing.T) {
	for _, tc := range []struct{ name, statement, message string }{
		{"the write fails", `RAISE EXCEPTION 'the disk is full'`, "the disk is full"},
		{"the connection is lost", `PERFORM pg_terminate_backend(pg_backend_pid())`, "terminating connection"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cs, tb := fixture(t)
			ctx := managerCtx(t)
			require.NoError(t, tb.AddConcept(ctx, concept("c-quay", "quay")))
			before, appended := rows(t, tb), segments(t, cs)
			lift := failOn(t, cs, "kaiplass 17", tc.statement)

			var wrote []string
			src := termsImport("import-1")
			src.Wrote = func(row sqlterms.ImportedRow) { wrote = append(wrote, row.Concept.ID) }
			report, err := sqlterms.ImportRows(ctx, tb, csvFile(t, 30), src)
			require.ErrorIs(t, err, sqlterms.ErrNothingImported)
			assert.Contains(t, err.Error(), tc.message)
			assert.Zero(t, report)
			assert.Empty(t, wrote)
			assert.Equal(t, before, rows(t, tb))
			assert.Equal(t, appended, segments(t, cs))
			imports, err := tb.Imports(ctx, 10)
			require.NoError(t, err)
			assert.Empty(t, imports)

			lift()
			report, err = sqlterms.ImportRows(ctx, tb, csvFile(t, 30), src)
			require.NoError(t, err)
			assert.Equal(t, 30, report.Created)
			assert.Len(t, wrote, 30)
			assert.Len(t, rows(t, tb), 31)
		})
	}
}

// An import whose request ends before it is stored leaves nothing.
func TestImport_ACanceledRequestStoresNothing(t *testing.T) {
	cs, tb := fixture(t)
	ctx, cancel := context.WithCancel(managerCtx(t))
	defer cancel()
	err := tb.WriteImport(ctx, termsImport("import-1"), func(sqlterms.HeldTerms) ([]sqlterms.ImportedConcept, error) {
		cancel()
		return []sqlterms.ImportedConcept{{Concept: concept("c-quay", "quay")}}, nil
	})
	require.ErrorIs(t, err, sqlterms.ErrNothingImported)
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, rows(t, tb))
	assert.Zero(t, segments(t, cs))
}

// Each concept of an import is judged on its own. Where the person may not decide
// about one, that one waits as a suggestion in every log it reaches, and the
// others take effect.
func TestImport_EachConceptIsJudgedAlone(t *testing.T) {
	// "tm" manages terms in p-a, and translates in p-b.
	permissions := func(_ context.Context, projectID string, _ platstore.Pusher) (platauth.Permission, error) {
		if projectID == "p-a" {
			return platauth.PermAll, nil
		}
		return platauth.PermViewContent | platauth.PermTranslate, nil
	}
	cs, tb := fixture(t)
	rec := &termslog.Log{WorkspaceID: "ws-harbour", Content: cs, Principals: principalsFor(permissions, workspacePermissions)}
	tb = tb.WithRecorder(rec)
	limited := concept("pier", "pier")
	termscope.Limit(&limited, "p-a")
	doc, err := json.Marshal(fw.JSONStore{Concepts: []termtypes.Concept{limited, concept("berth", "berth")}})
	require.NoError(t, err)
	file, err := fw.ParseJSON(strings.NewReader(string(doc)))
	require.NoError(t, err)

	// pier is for p-a alone, and berth for the whole workspace.
	ctx, outcome := termslog.WithOutcome(termslog.WithWriter(t.Context(), platstore.Pusher{UserID: "tm"}))
	src := termsImport("import-1")
	src.Waits = outcome.Waits
	waits := map[string]bool{}
	src.Wrote = func(row sqlterms.ImportedRow) {
		assert.True(t, row.Created, row.Concept.ID)
		waits[row.Concept.ID] = row.Suggested
	}
	report, err := sqlterms.ImportRows(ctx, tb, file, src)
	require.NoError(t, err)
	assert.Equal(t, sqlterms.ImportReport{Created: 1, Suggested: 1}, report)
	assert.Equal(t, 1, report.Imported())
	assert.Equal(t, map[string]bool{"term:en:pier:pier": false, "term:en:berth:berth": true}, waits)
	assert.Equal(t, map[string][2]string{"term:en:pier:pier": {"approved", "p-a"}}, rows(t, tb))
	assert.True(t, outcome.Suggested())
	fold, err := rec.Fold(t.Context(), cs.DB())
	require.NoError(t, err)
	for _, p := range []string{"p-a", "p-b"} {
		// berth is put, and widened to the workspace.
		require.Len(t, fold.Suggestions[p], 2, p)
		assert.Contains(t, string(fold.Suggestions[p][0].Payload), "berth", p)
	}
	assert.Equal(t, fold.Suggestions["p-a"][0].ID, fold.Suggestions["p-b"][0].ID, "one suggestion, that both logs contain")
}

// New concepts that are written together are one append to the log of each
// project, and each of them is judged by itself.
func TestCreateConcepts_IsOneAppend(t *testing.T) {
	cs, tb := fixture(t)
	require.NoError(t, tb.CreateConcepts(managerCtx(t), []termtypes.Concept{concept("c-quay", "quay"), concept("c-pier", "pier")}))
	assert.Equal(t, 2, segments(t, cs), "one segment in the log of each project")
	assert.Len(t, rows(t, tb), 2)
	require.ErrorIs(t, tb.CreateConcepts(managerCtx(t), []termtypes.Concept{concept("c-berth", "berth"), concept("c-quay", "quay")}), sqlterms.ErrConceptExists)
	assert.Len(t, rows(t, tb), 2)

	// "tr" translates in both projects, and manages terms in neither.
	ctx, outcome := termslog.WithOutcome(termslog.WithWriter(t.Context(), platstore.Pusher{UserID: "tr"}))
	require.NoError(t, tb.CreateConcepts(ctx, []termtypes.Concept{concept("c-berth", "berth"), concept("c-buoy", "buoy")}))
	assert.True(t, outcome.Waits("c-berth"))
	assert.True(t, outcome.Waits("c-buoy"))
	assert.False(t, outcome.Waits("c-quay"))
	assert.Equal(t, 2+4, segments(t, cs), "in the log of each project, one segment with the writes and one with the verdict about them")
	assert.Len(t, rows(t, tb), 2)
}

// A concept that is limited to a project without a log ends the import, and the
// error gives the concept.
func TestImport_AConceptThatReachesNoLog(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	limited := concept("c-web", "web")
	termscope.Limit(&limited, "p-gone")
	err := tb.WriteImport(ctx, termsImport("import-1"), func(sqlterms.HeldTerms) ([]sqlterms.ImportedConcept, error) {
		return []sqlterms.ImportedConcept{{Concept: concept("c-quay", "quay")}, {Concept: limited}}, nil
	})
	require.ErrorIs(t, err, sqlterms.ErrNothingImported)
	require.ErrorIs(t, err, termslog.ErrNoProject)
	assert.Contains(t, err.Error(), "concept c-web is limited to projects that have no log")
	assert.Empty(t, rows(t, tb))
	assert.Zero(t, segments(t, cs))
}

// A person who saves a concept during an import waits until the import is
// stored. An edit of a concept that the import wrote is then reported to them as
// made on an older version, and an edit of another concept is stored.
func TestImport_AnEditDuringTheImportWaits(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	require.NoError(t, tb.AddConcept(ctx, concept("c-berth", "berth")))
	require.NoError(t, tb.AddConcept(ctx, concept("c-quay", "quay")))
	edited := map[string]chan error{"c-berth": make(chan error, 1), "c-quay": make(chan error, 1)}
	err := tb.WriteImport(ctx, termsImport("import-1"), func(held sqlterms.HeldTerms) ([]sqlterms.ImportedConcept, error) {
		var out []sqlterms.ImportedConcept
		for _, h := range held.Concepts {
			edit := h.Concept
			edit.Definition = "a person's edit"
			go func() {
				_, err := tb.UpdateConcept(ctx, edit, "", h.Revision)
				edited[edit.ID] <- err
			}()
			if h.Concept.ID == "c-berth" {
				next := h.Concept
				next.Domain = "harbour"
				out = append(out, sqlterms.ImportedConcept{Concept: next, Prior: &h.Concept, Revision: h.Revision})
			}
		}
		return out, nil
	})
	require.NoError(t, err)
	require.ErrorIs(t, <-edited["c-berth"], storage.ErrStale)
	require.NoError(t, <-edited["c-quay"])
	berth, _, err := tb.GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	assert.Equal(t, "harbour", berth.Domain)
	assert.Empty(t, berth.Definition)
	quay, _, err := tb.GetConcept(ctx, "c-quay")
	require.NoError(t, err)
	assert.Equal(t, "a person's edit", quay.Definition)
	assert.Equal(t, map[string]string{"c-berth": "berth", "c-quay": "quay"}, folded(t, cs, "p-a", keyA))
}

// A removal records the concept as the log had it, so the log shows what was
// removed.
func TestRecordTerms_ARemovalRecordsWhatItRemoves(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	require.NoError(t, tb.AddConcept(ctx, concept("c-berth", "berth")))
	revs, err := tb.ConceptRevisions(ctx, []string{"c-berth"})
	require.NoError(t, err)
	require.NoError(t, tb.DeleteConceptsAt(ctx, revs))
	readable, err := tb.RecorderOf().(*termslog.Log).ProjectLog(ctx, cs.DB(), "p-a", keyA)
	require.NoError(t, err)
	last := readable.Admitted[len(readable.Admitted)-1].Op
	assert.Contains(t, string(last.Payload), "delete_concepts")
	assert.Contains(t, string(last.Payload), `"text":"berth"`)
}
