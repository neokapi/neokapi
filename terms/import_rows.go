package terms

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// ImportRow is one concept a terms file holds, and where it came from.
type ImportRow struct {
	// Row is where the concept sits in the file: the CSV line, counted from
	// 1 with any header line included, or the entry's position, from 1, in
	// a JSON or TBX file.
	Row int
	// Concept is the concept as the file states it.
	Concept termtypes.Concept
	// IDGiven reports that the file names the concept's id: a concept_id
	// column, a JSON id, or a TBX entry id. Otherwise the id is ImportID of
	// SourceTerm, so the same file imported twice names the same concepts.
	IDGiven bool
	// SourceTerm and SourceLocale are the term the concept is known by in
	// the file, which a derived id is made from.
	SourceTerm   string
	SourceLocale model.LocaleID
	// Document is the name the file declares for itself (a JSON file's
	// name), for display. BaseRevision is the revision the concept had when
	// the file was exported (JSONStore.Revisions), empty when the file says
	// none.
	Document     string
	BaseRevision string
	// assumed says of each term of Concept that its status there is not one the
	// file gives that term, so it doesn't change a term the store has.
	assumed []bool
	// prefers says that the file's preferred terms are the only ones of their
	// concept in their languages (ImportProjectConcepts).
	prefers bool
}

// assumes reports whether the status of term i of the row's concept is assumed.
func (r ImportRow) assumes(i int) bool { return i < len(r.assumed) && r.assumed[i] }

// ImportID is the id an imported concept takes when its file names none:
// the id a decision on its source term opens (DecisionConceptID), so an
// import and a decision about the same term meet on one concept. A term
// with no letter or digit the id can keep, such as one in a script other
// than Latin, takes a digest of the term instead, so two such terms never
// share an id.
func ImportID(text string, locale model.LocaleID) string {
	if slug(text) != "" {
		return DecisionConceptID(text, locale)
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return "term:" + string(model.NormalizeLocale(locale)) + ":h-" + hex.EncodeToString(sum[:6])
}

// ParseCSV reads a CSV file of terms into concepts, without writing any.
// The layout is ImportCSV's: by column name when the first row holds the names
// (csvHeader), by position otherwise. With a header, a column named concept_id
// (the one ExportCSV writes) gives each concept its id in both.
func ParseCSV(reader io.Reader, opts CSVImportOptions) ([]ImportRow, error) {
	// A spreadsheet can start its file with a byte-order mark, which would
	// otherwise be part of the first column's name.
	_, body, err := format.SplitBOMReader(reader)
	if err != nil {
		return nil, fmt.Errorf("read CSV: %w", err)
	}
	csvReader := csv.NewReader(body)
	if opts.Delimiter != 0 {
		csvReader.Comma = opts.Delimiter
	}
	csvReader.FieldsPerRecord = -1 // allow variable field count
	csvReader.TrimLeadingSpace = true

	records, err := csvReader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read CSV: %w", err)
	}
	if len(records) == 0 {
		return nil, nil
	}

	startIdx := 0
	idColumn := -1
	columns, named := csvHeader(records[0], opts)
	if opts.HasHeader || named {
		startIdx = 1
		for i, name := range records[0] {
			if strings.EqualFold(strings.TrimSpace(name), "concept_id") {
				idColumn = i
			}
		}
	}

	var rows []ImportRow
	for i := startIdx; i < len(records); i++ {
		row := records[i]
		id, given := "", false
		if idColumn >= 0 && idColumn < len(row) {
			id = strings.TrimSpace(row[idColumn])
			given = id != ""
		}
		if named {
			row = inLayout(row, columns)
		}
		source := ""
		if len(row) > 0 {
			source = strings.TrimSpace(row[0])
		}
		if !given {
			id = ImportID(source, opts.SourceLocale)
		}

		var (
			concept termtypes.Concept
			ok      bool
			assumed []bool
		)
		if opts.Monolingual {
			concept, ok = monolingualConcept(row, id, opts)
			assumed = []bool{!givesStatus(row, 3)}
		} else {
			// The status is the translation's. A source term that is new takes it too.
			concept, ok = bilingualConcept(row, id, opts)
			assumed = []bool{true, !givesStatus(row, 4)}
		}
		if !ok {
			continue
		}
		rows = append(rows, ImportRow{
			Row: i + 1, Concept: concept, IDGiven: given,
			SourceTerm: source, SourceLocale: opts.SourceLocale, assumed: assumed,
		})
	}
	return rows, nil
}

// The columns of a CSV terms file, in the order a file without column names has
// them. Each column lists the names it is known by, the one ExportCSV writes
// first.
var (
	bilingualColumns = [][]string{
		{"source", "source_term"}, {"target", "target_term"}, {"domain"}, {"definition"},
		{"status"}, {"term_source"}, {"competitor_term", "competitor"}, {"advisory"},
	}
	monolingualColumns = [][]string{
		{"term", "source", "source_term"}, {"definition"}, {"domain"},
		{"status"}, {"term_source"}, {"competitor_term", "competitor"}, {"advisory"},
	}
)

// csvHeader finds the columns of the layout by their names in the first row of
// a CSV file: for each column of the layout its position in the file, or -1.
// ok is false when the row does not have the names of all term columns, so the
// file is read by position. Without HasHeader a row with one known name could be
// a row of terms, so it takes two.
func csvHeader(first []string, opts CSVImportOptions) (columns []int, ok bool) {
	layout, termColumns := bilingualColumns, 2
	if opts.Monolingual {
		layout, termColumns = monolingualColumns, 1
	}
	at := make(map[string]int, len(first))
	for i, cell := range first {
		name := strings.NewReplacer(" ", "_", "-", "_").Replace(strings.ToLower(strings.TrimSpace(cell)))
		if _, repeated := at[name]; !repeated {
			at[name] = i
		}
	}
	columns = make([]int, len(layout))
	known := 0
	for i, names := range layout {
		columns[i] = -1
		for _, name := range names {
			if position, found := at[name]; found {
				columns[i] = position
				known++
				break
			}
		}
		if i < termColumns && columns[i] < 0 {
			return nil, false
		}
	}
	if !opts.HasHeader && known < 2 {
		return nil, false
	}
	return columns, true
}

// inLayout returns a row's cells in the order of the layout, with an empty cell
// for a column the file does not have.
func inLayout(row []string, columns []int) []string {
	out := make([]string, len(columns))
	for i, position := range columns {
		if position >= 0 && position < len(row) {
			out[i] = row[position]
		}
	}
	return out
}

// givesStatus reports whether a CSV row has a status in a column.
func givesStatus(row []string, column int) bool {
	return len(row) > column && parseTermStatus(strings.TrimSpace(row[column])) != ""
}

// ParseJSON reads a JSON terms file into concepts, without writing any. A
// concept that names no id takes ImportID of its first term.
func ParseJSON(reader io.Reader) ([]ImportRow, error) {
	var doc JSONStore
	if err := json.NewDecoder(reader).Decode(&doc); err != nil {
		return nil, fmt.Errorf("parse JSON terms: %w", err)
	}
	rows := make([]ImportRow, 0, len(doc.Concepts))
	for i, concept := range doc.Concepts {
		if concept.ID == "" && len(concept.Terms) == 0 {
			// Nothing to know the concept by, and nothing to import.
			continue
		}
		row := rowOf(i+1, concept)
		row.Document = doc.Name
		if row.IDGiven {
			row.BaseRevision = doc.Revisions[concept.ID]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// rowOf is the import row of a concept read from a file whose entries name
// their id or not, known by its first term.
func rowOf(position int, concept termtypes.Concept) ImportRow {
	row := ImportRow{Row: position, IDGiven: concept.ID != ""}
	if len(concept.Terms) > 0 {
		row.SourceTerm = strings.TrimSpace(concept.Terms[0].Text)
		row.SourceLocale = concept.Terms[0].Locale
	}
	if !row.IDGiven {
		concept.ID = ImportID(row.SourceTerm, row.SourceLocale)
	}
	row.Concept = concept
	return row
}
