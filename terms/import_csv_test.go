package terms

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// parseCSVRows parses a CSV terms file in English and French.
func parseCSVRows(t *testing.T, body string, opts CSVImportOptions) []ImportRow {
	t.Helper()
	opts.SourceLocale, opts.TargetLocale = model.LocaleEnglish, model.LocaleFrench
	rows, err := ParseCSV(strings.NewReader(body), opts)
	require.NoError(t, err)
	return rows
}

// The names in the first row decide which column is which, in any order, with
// and without the header option.
func TestParseCSV_ColumnsByNameInAnyOrder(t *testing.T) {
	bodies := map[string]string{
		"names of an export": "concept_id,advisory,competitor_term,term_source,status,definition,domain,target,source\n" +
			"ui-berth,true,true,brand_vocabulary,preferred,A place to moor,harbour,poste,berth\n",
		"other spellings": "Definition,Target term,Source-Term, status ,domain,competitor,term_source,ADVISORY,concept_id,\n" +
			"A place to moor,poste,berth,preferred,harbour,true,brand_vocabulary,true,ui-berth,\n",
		"a byte-order mark and quotes": "\ufeff\"target\",\"source\",domain,definition,status,term_source,competitor_term,advisory,concept_id\n" +
			"poste,berth,harbour,A place to moor,preferred,brand_vocabulary,true,true,ui-berth\n",
	}
	for name, body := range bodies {
		for _, header := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				rows := parseCSVRows(t, body, CSVImportOptions{HasHeader: header})
				require.Len(t, rows, 1)
				row, c := rows[0], rows[0].Concept
				assert.Equal(t, 2, row.Row)
				assert.True(t, row.IDGiven)
				assert.Equal(t, "berth", row.SourceTerm)
				assert.Equal(t, "ui-berth", c.ID)
				assert.Equal(t, "harbour", c.Domain)
				assert.Equal(t, "A place to moor", c.Definition)
				assert.Equal(t, "brand_vocabulary", string(c.Source))
				assert.True(t, c.Advisory)
				require.Len(t, c.Terms, 2)
				assert.Equal(t, "berth", c.Terms[0].Text)
				assert.Equal(t, model.LocaleEnglish, c.Terms[0].Locale)
				assert.Equal(t, "poste", c.Terms[1].Text)
				assert.Equal(t, model.LocaleFrench, c.Terms[1].Locale)
				assert.Equal(t, model.TermPreferred, c.Terms[1].Status)
				assert.True(t, c.Terms[1].CompetitorTerm)
				assert.False(t, row.assumes(1), "the file gives the status")
			})
		}
	}
}

// A column with a name kapi does not use is ignored, and a column the file does
// not have is empty.
func TestParseCSV_OtherAndAbsentColumns(t *testing.T) {
	for _, header := range []bool{true, false} {
		rows := parseCSVRows(t, "notes,target,source\nask Kari,poste,berth\nrow without a target\n",
			CSVImportOptions{HasHeader: header, Domain: "harbour"})
		require.Len(t, rows, 1)
		c := rows[0].Concept
		assert.Equal(t, "berth", c.Terms[0].Text)
		assert.Equal(t, "harbour", c.Domain, "the domain option stands in for the column")
		assert.Empty(t, c.Definition)
		assert.Equal(t, model.TermApproved, c.Terms[1].Status)
		assert.True(t, rows[0].assumes(1), "the file gives no status")
	}
}

func TestParseCSV_MonolingualColumnsByName(t *testing.T) {
	for name, body := range map[string]string{
		"term":                          "status,definition,term\nforbidden,A place to moor,berth\n",
		"source, as an export names it": "source,target,definition,status\nberth,poste,A place to moor,forbidden\n",
	} {
		t.Run(name, func(t *testing.T) {
			rows := parseCSVRows(t, body, CSVImportOptions{HasHeader: true, Monolingual: true})
			require.Len(t, rows, 1)
			c := rows[0].Concept
			require.Len(t, c.Terms, 1)
			assert.Equal(t, "berth", c.Terms[0].Text)
			assert.Equal(t, "A place to moor", c.Definition)
			assert.Equal(t, model.TermForbidden, c.Terms[0].Status)
			assert.False(t, rows[0].assumes(0))
		})
	}
}

// Without the names of the term columns the order of the columns is fixed.
func TestParseCSV_ByPositionWithoutTheNames(t *testing.T) {
	tests := map[string]struct {
		body   string
		opts   CSVImportOptions
		source []string
	}{
		"no first row of names": {"berth,poste,harbour,A place to moor\n", CSVImportOptions{}, []string{"berth"}},
		"other headings":        {"English,French,Domain,Definition\nberth,poste,harbour,A place to moor\n", CSVImportOptions{HasHeader: true}, []string{"berth"}},
		// Without the header option, one known name can be a term of the list.
		"one term":            {"term\nberth\n", CSVImportOptions{Monolingual: true}, []string{"term", "berth"}},
		"a term and its text": {"source,Where a river starts\nberth,A place to moor\n", CSVImportOptions{Monolingual: true}, []string{"source", "berth"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rows := parseCSVRows(t, tt.body, tt.opts)
			var source []string
			for _, r := range rows {
				source = append(source, r.SourceTerm)
			}
			require.Equal(t, tt.source, source)
			if last := rows[len(rows)-1].Concept; !tt.opts.Monolingual {
				assert.Equal(t, "poste", last.Terms[1].Text)
				assert.Equal(t, "harbour", last.Domain)
				assert.Equal(t, "A place to moor", last.Definition)
			}
		})
	}
}
