package terms_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storage"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/terms/termstest"
	"github.com/neokapi/neokapi/core/model"
	fw "github.com/neokapi/neokapi/terms"
)

var importSeq atomic.Int64

// importClock is the time of the next import: a minute later each time.
func importClock() time.Time {
	return time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC).Add(time.Duration(importSeq.Add(1)) * time.Minute)
}

// newImport is a new import of the file name by who, with an id of its own, as
// the server mints it.
func newImport(name, who string) sqlterms.ImportSource {
	return sqlterms.ImportSource{ID: "import-" + strconv.FormatInt(importSeq.Add(1), 10), Name: name, By: who, At: importClock()}
}

// updateOf is the earlier import run again by who with the file name, as when a
// person names it in update_of.
func updateOf(earlier sqlterms.ImportSource, name, who string) sqlterms.ImportSource {
	earlier.Update, earlier.Name, earlier.By, earlier.At = true, name, who, importClock()
	return earlier
}

func runImport(t *testing.T, st sqlterms.Store, src sqlterms.ImportSource, rows []fw.ImportRow) sqlterms.ImportReport {
	t.Helper()
	report, err := sqlterms.ImportRows(t.Context(), st, rows, src)
	require.NoError(t, err)
	return report
}

func csvRows(t *testing.T, csv string) []fw.ImportRow {
	t.Helper()
	rows, err := fw.ParseCSV(strings.NewReader(csv), fw.CSVImportOptions{
		SourceLocale: model.LocaleEnglish, TargetLocale: "nb", HasHeader: strings.HasPrefix(csv, "source,"),
	})
	require.NoError(t, err)
	return rows
}

func tbxRows(t *testing.T, doc string) []fw.ImportRow {
	t.Helper()
	rows, err := fw.ParseTBX(strings.NewReader(doc), fw.TBXImportOptions{})
	require.NoError(t, err)
	return rows
}

func jsonRows(t *testing.T, doc fw.JSONStore) []fw.ImportRow {
	t.Helper()
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	rows, err := fw.ParseJSON(bytes.NewReader(raw))
	require.NoError(t, err)
	return rows
}

// exportJSON is the workspace's terms as its export route writes them:
// revisions read first, then the concepts.
func exportJSON(t *testing.T, st sqlterms.Store) fw.JSONStore {
	t.Helper()
	all, err := st.Concepts(t.Context())
	require.NoError(t, err)
	ids := make([]string, len(all))
	for i, c := range all {
		ids[i] = c.ID
	}
	revs, err := st.ConceptRevisions(t.Context(), ids)
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, fw.ExportJSON(t.Context(), st, &buf, "workspace terms"))
	var doc fw.JSONStore
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))
	doc.Revisions = revs
	return doc
}

func revisionsOf(t *testing.T, st sqlterms.Store) map[string]string {
	t.Helper()
	all, err := st.Concepts(t.Context())
	require.NoError(t, err)
	ids := make([]string, len(all))
	for i, c := range all {
		ids[i] = c.ID
	}
	revs, err := st.ConceptRevisions(t.Context(), ids)
	require.NoError(t, err)
	return revs
}

func concept(t *testing.T, st sqlterms.Store, id string) termtypes.Concept {
	t.Helper()
	c, _, ok, err := st.GetConceptAt(t.Context(), id)
	require.NoError(t, err)
	require.True(t, ok, "concept %s is stored", id)
	return c
}

func importsOf(t *testing.T, st sqlterms.Store) []sqlterms.ImportRecord {
	t.Helper()
	imports, err := st.Imports(t.Context(), 10)
	require.NoError(t, err)
	return imports
}

func editDefinition(t *testing.T, st sqlterms.Store, id, definition string) {
	t.Helper()
	c, rev, ok, err := st.GetConceptAt(t.Context(), id)
	require.NoError(t, err)
	require.True(t, ok)
	c.Definition = definition
	_, err = st.UpdateConcept(t.Context(), c, "", rev)
	require.NoError(t, err)
}

func handMade(t *testing.T, st sqlterms.Store, id, source, target string) {
	t.Helper()
	_, err := st.CreateConcept(t.Context(), termtypes.Concept{ID: id, Definition: "made in Bowrain", Terms: []termtypes.Term{
		{Text: source, Locale: "en", Status: model.TermApproved},
		{Text: target, Locale: "nb", Status: model.TermApproved},
	}}, "")
	require.NoError(t, err)
}

func tbxEntry(id, term string) string {
	return `<conceptEntry id="` + id + `"><langSec xml:lang="en"><termSec><term>` + term + `</term></termSec></langSec></conceptEntry>`
}

func tbxDoc(entries ...string) string {
	return `<?xml version="1.0"?><tbx><text><body>` + strings.Join(entries, "") + `</body></text></tbx>`
}

// importScenarios are the import's rules, run against each store.
var importScenarios = []struct {
	name string
	run  func(t *testing.T, st sqlterms.Store)
}{
	{"two files name two concepts", func(t *testing.T, st sqlterms.Store) {
		a := runImport(t, st, newImport("a.csv", "ann"), csvRows(t, "Save,Lagre\n"))
		b := runImport(t, st, newImport("b.csv", "ann"), csvRows(t, "Cancel,Avbryt\n"))
		assert.Equal(t, 1, a.Created)
		assert.Equal(t, 1, b.Created)
		assert.Equal(t, "Lagre", concept(t, st, "term:en:save").Terms[1].Text)
		assert.Equal(t, "Avbryt", concept(t, st, "term:en:cancel").Terms[1].Text)
	}},
	{"two TBX files that both say c1 keep two concepts", func(t *testing.T, st sqlterms.Store) {
		a := runImport(t, st, newImport("a.tbx", "ann"), tbxRows(t, tbxDoc(tbxEntry("c1", "text editor"))))
		b := runImport(t, st, newImport("b.tbx", "bob"), tbxRows(t, tbxDoc(tbxEntry("c1", "invoice"))))
		assert.Equal(t, 1, a.Created)
		assert.Equal(t, sqlterms.ImportReport{Created: 1}, b, "the second file's c1 is a concept of its own")
		assert.Equal(t, "text editor", concept(t, st, "term:en:text-editor:c1").Terms[0].Text, "the first file's c1 is unchanged")
		assert.Equal(t, "invoice", concept(t, st, "term:en:invoice:c1").Terms[0].Text)
	}},
	{"two people importing files with the same name", func(t *testing.T, st sqlterms.Store) {
		runImport(t, st, newImport("terms.csv", "ann"), csvRows(t, "Save,Lagre\n"))
		before := revisionsOf(t, st)
		report := runImport(t, st, newImport("terms.csv", "bob"), csvRows(t, "Save,Spare\n"))
		assert.Zero(t, report.Imported())
		require.Len(t, report.Conflicts, 1)
		assert.Equal(t, 1, report.Conflicts[0].Row)
		assert.Contains(t, report.Conflicts[0].Reason, "belongs to the import of terms.csv by ann on 2026-11-23")
		assert.Contains(t, report.Conflicts[0].Reason, "import this file as an update of that import")
		assert.Equal(t, before, revisionsOf(t, st), "nothing was written")
		assert.Equal(t, "Lagre", concept(t, st, "term:en:save").Terms[1].Text)
	}},
	{"a person updates their own earlier import by naming it", func(t *testing.T, st sqlterms.Store) {
		first := newImport("terms.csv", "ann")
		runImport(t, st, first, csvRows(t, "Save,Lagre\n"))
		report := runImport(t, st, updateOf(first, "terms-v2.csv", "ann"), csvRows(t, "Save,Lagre data\nCancel,Avbryt\n"))
		assert.Equal(t, sqlterms.ImportReport{Created: 1, Updated: 1}, report)
		assert.Equal(t, "Lagre data", concept(t, st, "term:en:save").Terms[1].Text)

		imports, err := st.Imports(t.Context(), 10)
		require.NoError(t, err)
		require.Len(t, imports, 1, "the update stays the one import")
		assert.Equal(t, first.ID, imports[0].ID)
		assert.Equal(t, "terms-v2.csv", imports[0].Name, "listed by its latest file")
		assert.Equal(t, "ann", imports[0].CreatedBy)
		assert.Equal(t, "ann", imports[0].UpdatedBy)
	}},
	{"someone else updating an import keeps who created it", func(t *testing.T, st sqlterms.Store) {
		first := newImport("terms.csv", "ann")
		runImport(t, st, first, csvRows(t, "Save,Lagre\n"))
		runImport(t, st, updateOf(first, "terms.csv", "bob"), csvRows(t, "Save,Lagre data\n"))
		r, ok, err := st.GetImport(t.Context(), first.ID)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, "ann", r.CreatedBy, "the creator stays")
		assert.Equal(t, "bob", r.UpdatedBy)
		assert.True(t, r.UpdatedAt.After(r.CreatedAt))
	}},
	{"an import that writes nothing is still listed", func(t *testing.T, st sqlterms.Store) {
		handMade(t, st, "csv-3", "Save", "Spare")
		src := newImport("homonyms.csv", "ann")
		report := runImport(t, st, src, csvRows(t, "Save,Lagre\n"))
		assert.Zero(t, report.Imported())
		imports, err := st.Imports(t.Context(), 10)
		require.NoError(t, err)
		require.Len(t, imports, 1)
		assert.Equal(t, src.ID, imports[0].ID)
	}},
	{"an update of an import whose concept a person edited leaves the edit", func(t *testing.T, st sqlterms.Store) {
		first := newImport("terms.csv", "ann")
		runImport(t, st, first, csvRows(t, "Save,Lagre\n"))
		editDefinition(t, st, "term:en:save", "a person's edit")

		report := runImport(t, st, updateOf(first, "terms.csv", "ann"), csvRows(t, "Save,Lagre data\n"))
		assert.Zero(t, report.Imported())
		require.Len(t, report.Conflicts, 1)
		assert.Contains(t, report.Conflicts[0].Reason, "was edited after it was last imported")
		got := concept(t, st, "term:en:save")
		assert.Equal(t, "a person's edit", got.Definition)
		assert.Equal(t, "Lagre", got.Terms[1].Text)
	}},
	{"an id that names a concept a person made is reported, not followed", func(t *testing.T, st sqlterms.Store) {
		handMade(t, st, "hm1", "Archive", "Arkiv")
		before := revisionsOf(t, st)
		report := runImport(t, st, newImport("ids.csv", "ann"), csvRows(t,
			"source,target,domain,definition,status,term_source,competitor_term,advisory,concept_id\nArchive,Arkivet,,,approved,,,,hm1\n"))
		assert.Zero(t, report.Imported())
		require.Len(t, report.Conflicts, 1)
		assert.Equal(t, 2, report.Conflicts[0].Row)
		assert.Contains(t, report.Conflicts[0].Reason, "is also the id of concept hm1 in the workspace")
		assert.Equal(t, before, revisionsOf(t, st))
	}},
	{"the same file twice changes nothing", func(t *testing.T, st sqlterms.Store) {
		rows := csvRows(t, "Save,Lagre\nCancel,Avbryt\n")
		assert.Equal(t, 2, runImport(t, st, newImport("terms.csv", "ann"), rows).Created)
		before := revisionsOf(t, st)
		assert.Equal(t, sqlterms.ImportReport{Unchanged: 2}, runImport(t, st, newImport("terms.csv", "ann"), rows))
		assert.Equal(t, before, revisionsOf(t, st), "nothing was written")

		doc := tbxRows(t, tbxDoc(tbxEntry("c1", "text editor")))
		runImport(t, st, newImport("a.tbx", "ann"), doc)
		assert.Equal(t, sqlterms.ImportReport{Unchanged: 1}, runImport(t, st, newImport("a.tbx", "ann"), doc))
	}},
	{"a homonym is reported with its remedy", func(t *testing.T, st sqlterms.Store) {
		handMade(t, st, "csv-3", "Save", "Spare")
		report := runImport(t, st, newImport("terms.csv", "ann"), csvRows(t, "Save,Lagre\n"))
		require.Len(t, report.Conflicts, 1)
		assert.Contains(t, report.Conflicts[0].Reason, `"Save" is already a term of concept csv-3`)
		assert.Equal(t, "Spare", concept(t, st, "csv-3").Terms[1].Text)
	}},
	{"a workspace export edited and imported back updates at its revisions", func(t *testing.T, st sqlterms.Store) {
		handMade(t, st, "csv-3", "Save", "Spare")
		doc := exportJSON(t, st)
		doc.Concepts[0].Terms[1].Text = "Lagre"
		assert.Equal(t, sqlterms.ImportReport{Updated: 1}, runImport(t, st, newImport("export.json", "ann"), jsonRows(t, doc)))
		assert.Equal(t, "Lagre", concept(t, st, "csv-3").Terms[1].Text)
		assert.Equal(t, sqlterms.ImportReport{Unchanged: 1}, runImport(t, st, newImport("export.json", "ann"), jsonRows(t, doc)))

		// An export edited while someone changes the concept in Bowrain.
		stale := exportJSON(t, st)
		editDefinition(t, st, "csv-3", "changed in Bowrain")
		stale.Concepts[0].Terms[1].Text = "Lagre data"
		report := runImport(t, st, newImport("export.json", "ann"), jsonRows(t, stale))
		require.Len(t, report.Conflicts, 1)
		assert.Contains(t, report.Conflicts[0].Reason, "changed in Bowrain after this file was exported")
		assert.Equal(t, "changed in Bowrain", concept(t, st, "csv-3").Definition)
	}},
	{"a file with workspace ids and no or stale revisions updates nothing", func(t *testing.T, st sqlterms.Store) {
		handMade(t, st, "c-a", "Save", "Spare")
		handMade(t, st, "c-b", "Cancel", "Avbryt")
		doc := exportJSON(t, st)
		for i := range doc.Concepts {
			doc.Concepts[i].Definition = "rewritten by the file"
		}
		before := revisionsOf(t, st)

		bare := doc
		bare.Revisions = nil
		report := runImport(t, st, newImport("bare.json", "mallory"), jsonRows(t, bare))
		assert.Zero(t, report.Imported())
		assert.Len(t, report.Conflicts, 2, "every row is reported")

		stale := doc
		stale.Revisions = map[string]string{"c-a": "not-a-revision", "c-b": "not-a-revision"}
		report = runImport(t, st, newImport("stale.json", "mallory"), jsonRows(t, stale))
		assert.Zero(t, report.Imported())
		assert.Len(t, report.Conflicts, 2, "every row is reported")
		assert.Equal(t, before, revisionsOf(t, st), "nothing was written")
		assert.Equal(t, "made in Bowrain", concept(t, st, "c-a").Definition)
	}},
	{"the import tells of each concept it writes, as it is stored", func(t *testing.T, st sqlterms.Store) {
		handMade(t, st, "c-a", "Save", "Spare")
		limited, rev, _, err := st.GetConceptAt(t.Context(), "c-a")
		require.NoError(t, err)
		limited.Properties = map[string]string{"projects": "p1"}
		_, err = st.UpdateConcept(t.Context(), limited, "", rev)
		require.NoError(t, err)
		doc := exportJSON(t, st)
		doc.Concepts[0].Terms[1].Text = "Lagre"
		doc.Concepts[0].Properties = nil

		written := map[string]bool{}
		first := newImport("terms.json", "ann")
		first.Wrote = func(row sqlterms.ImportedRow) {
			c := row.Concept
			written[c.ID] = row.Created
			assert.False(t, row.Suggested, c.ID)
			assert.Equal(t, concept(t, st, c.ID).Properties, c.Properties, c.ID)
			assert.Equal(t, concept(t, st, c.ID).Terms, c.Terms, c.ID)
		}
		runImport(t, st, first, jsonRows(t, doc))
		runImport(t, st, updateOf(first, "terms.csv", "ann"), csvRows(t, "Cancel,Avbryt\nSave,Spare\n"))
		runImport(t, st, updateOf(first, "terms.csv", "ann"), csvRows(t, "Cancel,Avbryt\n"))
		assert.Equal(t, map[string]bool{"c-a": false, "term:en:cancel": true}, written)
	}},
	{"an import that ends with an error leaves nothing", func(t *testing.T, st sqlterms.Store) {
		earlier := newImport("terms.csv", "ann")
		runImport(t, st, earlier, csvRows(t, "Save,Lagre\n"))
		before, records := revisionsOf(t, st), importsOf(t, st)

		cause := errors.New("the file could not be decided")
		term := func(text string, status model.TermStatus) sqlterms.ImportedConcept {
			return sqlterms.ImportedConcept{Concept: termtypes.Concept{ID: "c-" + text, Terms: []termtypes.Term{{Text: text, Locale: "en", Status: status}}}}
		}
		for _, src := range []sqlterms.ImportSource{newImport("other.csv", "bob"), updateOf(earlier, "other.csv", "bob")} {
			err := st.WriteImport(t.Context(), src, func(sqlterms.HeldTerms) ([]sqlterms.ImportedConcept, error) { return nil, cause })
			require.ErrorIs(t, err, sqlterms.ErrNothingImported)
			require.ErrorIs(t, err, cause)
			// The first concept can be written, and the second can't.
			err = st.WriteImport(t.Context(), src, func(sqlterms.HeldTerms) ([]sqlterms.ImportedConcept, error) {
				return []sqlterms.ImportedConcept{term("open", model.TermApproved), term("close", "no-such-status")}, nil
			})
			require.ErrorIs(t, err, sqlterms.ErrNothingImported)
			assert.Equal(t, before, revisionsOf(t, st), "no concept is written")
			assert.Equal(t, records, importsOf(t, st), "and the import has no record")
		}
	}},
	{"new concepts are one write, all of them or none", func(t *testing.T, st sqlterms.Store) {
		handMade(t, st, "c-a", "Save", "Lagre")
		before := revisionsOf(t, st)
		term := func(id, text string, status model.TermStatus) termtypes.Concept {
			return termtypes.Concept{ID: id, Terms: []termtypes.Term{{Text: text, Locale: "en", Status: status}}}
		}
		open := term("c-open", "open", model.TermApproved)
		require.ErrorIs(t, st.CreateConcepts(t.Context(), []termtypes.Concept{open, term("c-a", "stow", model.TermApproved)}), sqlterms.ErrConceptExists)
		require.ErrorIs(t, st.CreateConcepts(t.Context(), []termtypes.Concept{open, open}), sqlterms.ErrConceptExists, "an id that is given twice")
		require.ErrorContains(t, st.CreateConcepts(t.Context(), []termtypes.Concept{open, term("c-close", "close", "no-such-status")}), "c-close")
		require.NoError(t, st.CreateConcepts(t.Context(), nil))
		assert.Equal(t, before, revisionsOf(t, st), "no concept is written")

		require.NoError(t, st.CreateConcepts(t.Context(), []termtypes.Concept{open, term("c-close", "close", model.TermApproved)}))
		after := revisionsOf(t, st)
		assert.Len(t, after, 3)
		assert.Equal(t, before["c-a"], after["c-a"])
		assert.False(t, concept(t, st, "c-close").CreatedAt.IsZero())
	}},
	{"an update of an import that has no record", func(t *testing.T, st sqlterms.Store) {
		wrote := false
		src := updateOf(newImport("terms.csv", "ann"), "terms.csv", "ann")
		src.Wrote = func(sqlterms.ImportedRow) { wrote = true }
		_, err := sqlterms.ImportRows(t.Context(), st, csvRows(t, "Save,Lagre\n"), src)
		require.ErrorIs(t, err, sqlterms.ErrImportNotFound)
		assert.False(t, wrote)
		assert.Empty(t, revisionsOf(t, st))
	}},
	{"a row with an unknown status is reported, and the others are written", func(t *testing.T, st sqlterms.Store) {
		doc := fw.JSONStore{Concepts: []termtypes.Concept{
			{ID: "a", Terms: []termtypes.Term{{Text: "Save", Locale: "en", Status: "no-such-status"}}},
			{ID: "b", Terms: []termtypes.Term{{Text: "Cancel", Locale: "en", Status: model.TermApproved}}},
		}}
		report := runImport(t, st, newImport("terms.json", "ann"), jsonRows(t, doc))
		assert.Equal(t, 1, report.Created)
		require.Len(t, report.Conflicts, 1)
		assert.Equal(t, 1, report.Conflicts[0].Row)
		assert.Equal(t, `the term "Save" has the unknown status "no-such-status"`, report.Conflicts[0].Reason)
	}},
	{"a person's edit during an import is never overwritten", func(t *testing.T, st sqlterms.Store) {
		first := newImport("terms.csv", "ann")
		runImport(t, st, first, csvRows(t, "Save,Lagre\nCancel,Avbryt\n"))
		edit := &editMeanwhile{Store: st, id: "term:en:save"}
		report := runImport(t, edit, updateOf(first, "terms.csv", "ann"), csvRows(t, "Save,Lagre data\nCancel,Avbestill\n"))
		stored := concept(t, st, "term:en:save")
		assert.Equal(t, "Avbestill", concept(t, st, "term:en:cancel").Terms[1].Text, "the other row is applied")
		if err := <-edit.done; err == nil {
			// The edit was stored first, and the import found it.
			require.Len(t, report.Conflicts, 1)
			assert.Contains(t, report.Conflicts[0].Reason, "was edited after it was last imported")
			assert.Equal(t, "a person's edit", stored.Definition)
			assert.Equal(t, "Lagre", stored.Terms[1].Text)
			return
		} else {
			// The edit waited, and is reported to its author as made on an older
			// version.
			require.ErrorIs(t, err, storage.ErrStale)
		}
		assert.Equal(t, sqlterms.ImportReport{Updated: 2}, report)
		assert.Equal(t, "Lagre data", stored.Terms[1].Text)
		editDefinition(t, st, "term:en:save", "a person's edit")
		assert.Equal(t, "Lagre data", concept(t, st, "term:en:save").Terms[1].Text)
	}},
	{"two imports at once", func(t *testing.T, st sqlterms.Store) {
		// The files share half of their terms, with another translation in each.
		file := func(from int, target string) []fw.ImportRow {
			var b strings.Builder
			for i := from; i < from+20; i++ {
				fmt.Fprintf(&b, "word %d,%s %d\n", i, target, i)
			}
			return csvRows(t, b.String())
		}
		files := [][]fw.ImportRow{file(0, "ord"), file(10, "glose")}
		sources := []sqlterms.ImportSource{newImport("a.csv", "ann"), newImport("b.csv", "bob")}
		reports, errs := make([]sqlterms.ImportReport, 2), make([]error, 2)
		var wg sync.WaitGroup
		for i := range files {
			wg.Go(func() { reports[i], errs[i] = sqlterms.ImportRows(t.Context(), st, files[i], sources[i]) })
		}
		wg.Wait()
		require.NoError(t, errors.Join(errs...))
		assert.Equal(t, 30, reports[0].Created+reports[1].Created, "each term is created once")
		assert.Equal(t, 10, len(reports[0].Conflicts)+len(reports[1].Conflicts), "and the shared ones are reported to the second")
		assert.True(t, reports[0].Created == 20 || reports[1].Created == 20, "one import is written whole, then the other")
		assert.Len(t, importsOf(t, st), 2)
	}},
	{"a term twice in one file is reported", func(t *testing.T, st sqlterms.Store) {
		report := runImport(t, st, newImport("terms.csv", "ann"), csvRows(t, "Save,Lagre\nSave,Spare\n"))
		assert.Equal(t, 1, report.Created)
		require.Len(t, report.Conflicts, 1)
		assert.Equal(t, 2, report.Conflicts[0].Row)
		assert.Contains(t, report.Conflicts[0].Reason, "appears in more than one row")
	}},
}

func TestImportRows(t *testing.T) {
	for _, sc := range importScenarios {
		t.Run(sc.name, func(t *testing.T) { sc.run(t, termstest.Memory()) })
	}
}

// editMeanwhile is a store where a person saves the concept id while an import is
// being decided: after the import has read the terms, and before it writes. The
// person has read the concept before the import began. done takes what the save
// returned.
type editMeanwhile struct {
	sqlterms.Store
	id   string
	done chan error
}

func (s *editMeanwhile) WriteImport(ctx context.Context, src sqlterms.ImportSource, decide sqlterms.DecideImport) error {
	c, rev, _, err := s.GetConceptAt(ctx, s.id)
	if err != nil {
		return err
	}
	c.Definition = "a person's edit"
	return s.Store.WriteImport(ctx, src, func(held sqlterms.HeldTerms) ([]sqlterms.ImportedConcept, error) {
		if s.done == nil {
			s.done = make(chan error, 1)
			go func() {
				_, err := s.UpdateConcept(ctx, c, "", rev)
				s.done <- err
			}()
		}
		return decide(held)
	})
}
