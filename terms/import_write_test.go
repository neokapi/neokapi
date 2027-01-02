package terms

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// holds is what a store has, one line for a concept.
func holds(t *testing.T, tb Terminology) []string {
	t.Helper()
	concepts, err := tb.Concepts(t.Context())
	require.NoError(t, err)
	var out []string
	for _, c := range concepts {
		line := []string{c.ID}
		if c.Advisory {
			line = append(line, "(advisory)")
		}
		for _, term := range c.Terms {
			line = append(line, fmt.Sprintf("%s:%s:%s", term.Locale, term.Text, term.Status))
		}
		out = append(out, strings.Join(line, " "))
	}
	slices.Sort(out)
	return out
}

func concept(id string, terms ...string) termtypes.Concept {
	c := termtypes.Concept{ID: id}
	for _, term := range terms {
		f := strings.Split(term, ":")
		c.Terms = append(c.Terms, termtypes.Term{Locale: model.LocaleID(f[0]), Text: f[1], Status: model.TermStatus(f[2])})
	}
	return c
}

func entry(id string, terms ...string) string {
	out := make([]string, len(terms))
	for i, term := range terms {
		f := strings.Split(term, ":")
		out[i] = `<langSet xml:lang="` + f[0] + `"><tig><term>` + f[1] + `</term></tig></langSet>`
	}
	return `<termEntry id="` + id + `">` + strings.Join(out, "") + `</termEntry>`
}

// An import adds to what the store has. It changes a term where the file says something
// else about it, and removes none.
func TestAnImportAddsToTheStore(t *testing.T) {
	csv := func(target, rows string) func(*testing.T, Terminology) ImportResult {
		return func(t *testing.T, tb Terminology) ImportResult {
			t.Helper()
			got, err := ImportCSV(t.Context(), tb, strings.NewReader(rows), CSVImportOptions{
				SourceLocale: "en", TargetLocale: model.LocaleID(target), Monolingual: target == "",
			})
			require.NoError(t, err)
			return got
		}
	}
	tbx := func(entries ...string) func(*testing.T, Terminology) ImportResult {
		return func(t *testing.T, tb Terminology) ImportResult {
			t.Helper()
			got, err := ImportTBX(t.Context(), tb, strings.NewReader(`<martif type="TBX"><text><body>`+strings.Join(entries, "")+`</body></text></martif>`), TBXImportOptions{})
			require.NoError(t, err)
			return got
		}
	}
	advisory := func(id string, terms ...string) termtypes.Concept {
		c := concept(id, terms...)
		c.Advisory = true
		return c
	}
	scoped := func(id string, terms ...string) termtypes.Concept {
		c := concept(id, terms...)
		c.ScopeToProfile("marketing")
		return c
	}
	for _, tt := range []struct {
		name  string
		held  []termtypes.Concept
		files []func(*testing.T, Terminology) ImportResult
		// last counts the terms of the last file: added, changed, left.
		last [3]int
		want []string
	}{
		{
			name:  "a list for each language",
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "pier,brygge\n"), csv("fr", "pier,jetée\n")},
			last:  [3]int{1, 0, 1},
			want:  []string{"term:en:pier en:pier:approved nb:brygge:approved fr:jetée:approved"},
		},
		{
			name:  "two translations of one term in one file",
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "pier,brygge,,,preferred\npier,kaia,,,forbidden\n")},
			last:  [3]int{3, 0, 1},
			want:  []string{"term:en:pier en:pier:preferred nb:brygge:preferred nb:kaia:forbidden"},
		},
		{
			name:  "a term that is no longer in the file",
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "pier,brygge\nbuoy,bøye\n"), csv("nb", "pier,kai\n")},
			last:  [3]int{1, 0, 1},
			want:  []string{"term:en:buoy en:buoy:approved nb:bøye:approved", "term:en:pier en:pier:approved nb:brygge:approved nb:kai:approved"},
		},
		{
			name:  "the word to write instead of a forbidden one",
			held:  []termtypes.Concept{concept("term:en:quay", "en:quay:forbidden", "en:pier:preferred")},
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "pier,brygge\n")},
			last:  [3]int{1, 0, 1},
			want:  []string{"term:en:quay en:quay:forbidden en:pier:preferred nb:brygge:approved"},
		},
		{
			name:  "a status the file does not give",
			held:  []termtypes.Concept{concept("term:en:pier", "en:pier:preferred", "nb:kai:forbidden")},
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "pier,kai\n")},
			last:  [3]int{0, 0, 2},
			want:  []string{"term:en:pier en:pier:preferred nb:kai:forbidden"},
		},
		{
			name:  "a status the file gives",
			held:  []termtypes.Concept{concept("term:en:pier", "en:pier:preferred", "nb:kai:approved")},
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "pier,kai,,,deprecated\n")},
			last:  [3]int{0, 1, 1},
			want:  []string{"term:en:pier en:pier:preferred nb:kai:deprecated"},
		},
		{
			name:  "a status in a list of one language",
			held:  []termtypes.Concept{concept("term:en:quay", "en:quay:approved", "nb:kai:approved")},
			files: []func(*testing.T, Terminology) ImportResult{csv("", "quay,,,forbidden\n")},
			last:  [3]int{0, 1, 0},
			want:  []string{"term:en:quay en:quay:forbidden nb:kai:approved"},
		},
		{
			name:  "one id for two concepts of two files",
			files: []func(*testing.T, Terminology) ImportResult{tbx(entry("c1", "en:pier", "nb:brygge")), tbx(entry("c1", "en:buoy", "nb:bøye")), tbx(entry("c1", "en:buoy", "fr:bouée"))},
			last:  [3]int{1, 0, 1},
			want:  []string{"c1 en:pier:approved nb:brygge:approved", "term:en:buoy en:buoy:approved nb:bøye:approved fr:bouée:approved"},
		},
		{
			name:  "one id for one concept of two files",
			files: []func(*testing.T, Terminology) ImportResult{tbx(entry("c1", "en:pier", "nb:brygge")), tbx(entry("c1", "fr:jetée", "en:pier"))},
			last:  [3]int{1, 0, 1},
			want:  []string{"c1 en:pier:approved nb:brygge:approved fr:jetée:approved"},
		},
		{
			name:  "a rule that fails beside one that only reports",
			held:  []termtypes.Concept{advisory("term:en:quay", "en:quay:forbidden", "en:pier:preferred")},
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "pier,kaia,,,forbidden\n"), csv("nb", "pier,kaia,,,forbidden\n")},
			last:  [3]int{0, 0, 2},
			want:  []string{"term:en:pier en:pier:forbidden nb:kaia:forbidden", "term:en:quay (advisory) en:quay:forbidden en:pier:preferred"},
		},
		{
			name:  "a rule that only reports beside one that fails",
			held:  []termtypes.Concept{concept("term:en:pier", "en:pier:approved", "nb:kai:forbidden")},
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "pier,kaia,,,forbidden,,,true\n")},
			last:  [3]int{2, 0, 0},
			want:  []string{"term:en:pier en:pier:approved nb:kai:forbidden", "term:en:pier-2 (advisory) en:pier:forbidden nb:kaia:forbidden"},
		},
		{
			name:  "the same rule, now only reporting",
			held:  []termtypes.Concept{concept("term:en:pier", "en:pier:approved", "nb:kai:forbidden")},
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "pier,kai,,,forbidden,,,true\n")},
			last:  [3]int{0, 2, 0},
			want:  []string{"term:en:pier (advisory) en:pier:approved nb:kai:forbidden"},
		},
		{
			name:  "a pair of rules, now only reporting",
			held:  []termtypes.Concept{concept("term:en:quay", "en:quay:forbidden", "nb:kaien:forbidden")},
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "quay,kaien,,,forbidden,,,true\n")},
			last:  [3]int{0, 2, 0},
			want:  []string{"term:en:quay (advisory) en:quay:forbidden nb:kaien:forbidden"},
		},
		{
			name:  "one of two rules, now only reporting",
			held:  []termtypes.Concept{concept("term:en:pier", "en:pier:approved", "nb:kai:forbidden", "nb:kaia:forbidden")},
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "pier,kai,,,forbidden,,,true\n")},
			last:  [3]int{0, 0, 2},
			want:  []string{"term:en:pier en:pier:approved nb:kai:forbidden nb:kaia:forbidden"},
		},
		{
			name:  "a rule that only reports, and a new one that fails",
			held:  []termtypes.Concept{advisory("term:en:quay", "en:quay:forbidden")},
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "quay,kaien,,,forbidden\n")},
			last:  [3]int{2, 0, 0},
			want:  []string{"term:en:quay (advisory) en:quay:forbidden", "term:en:quay-2 en:quay:forbidden nb:kaien:forbidden"},
		},
		{
			name:  "a concept that holds for one profile",
			held:  []termtypes.Concept{scoped("term:en:pier", "en:pier:approved")},
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "pier,brygge\n")},
			last:  [3]int{2, 0, 0},
			want:  []string{"term:en:pier en:pier:approved", "term:en:pier-2 en:pier:approved nb:brygge:approved"},
		},
		{
			name:  "two concepts with the term",
			held:  []termtypes.Concept{concept("c1", "en:bank:approved", "nb:bank:approved"), concept("c2", "en:bank:approved", "nb:banke:approved")},
			files: []func(*testing.T, Terminology) ImportResult{csv("fr", "bank,banque\n"), csv("fr", "bank,banc\n")},
			last:  [3]int{1, 0, 1},
			want:  []string{"c1 en:bank:approved nb:bank:approved", "c2 en:bank:approved nb:banke:approved", "term:en:bank en:bank:approved fr:banque:approved fr:banc:approved"},
		},
		{
			name:  "two terms with one id",
			files: []func(*testing.T, Terminology) ImportResult{csv("nb", "C++,C++\nC#,C#\n")},
			last:  [3]int{4, 0, 0},
			want:  []string{"term:en:c en:C++:approved nb:C++:approved", "term:en:c-2 en:C#:approved nb:C#:approved"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tb := NewInMemoryStore()
			for _, c := range tt.held {
				require.NoError(t, tb.AddConcept(t.Context(), c))
			}
			var got ImportResult
			for _, file := range tt.files {
				got = file(t, tb)
			}
			counts := [3]int{got.Added, got.Changed, got.Left}
			assert.Equal(t, tt.last, counts)
			assert.LessOrEqual(t, got.Concepts, len(tt.want))
			assert.Equal(t, tt.want, holds(t, tb))
		})
	}
}

// What a file says about a stored concept and its terms is added too.
func TestAnImportAddsToAConcept(t *testing.T) {
	pier := func(change func(*termtypes.Concept)) termtypes.Concept {
		c := concept("c1", "en:pier:approved", "nb:brygge:approved")
		change(&c)
		return c
	}
	prose := func(c *termtypes.Concept) { c.SetTextScope("prose"); c.Terms[1].Status = model.TermForbidden }
	for _, tt := range []struct {
		name       string
		held, file termtypes.Concept
		want       []termtypes.Concept
	}{
		{
			name: "forms",
			held: pier(func(c *termtypes.Concept) { c.Terms[1].Forms = []string{"brygga"} }),
			file: pier(func(c *termtypes.Concept) { c.Terms[1].Forms = []string{"brygger"} }),
			want: []termtypes.Concept{pier(func(c *termtypes.Concept) { c.Terms[1].Forms = []string{"brygga", "brygger"} })},
		},
		{
			name: "what the file leaves out",
			held: pier(func(c *termtypes.Concept) { c.Domain, c.Definition, c.Terms[1].Note = "harbor", "Old", "usual" }),
			file: pier(func(c *termtypes.Concept) { c.Definition, c.Terms[1].Gender = "New", "common" }),
			want: []termtypes.Concept{pier(func(c *termtypes.Concept) {
				c.Domain, c.Definition, c.Terms[1].Note, c.Terms[1].Gender = "harbor", "New", "usual", "common"
			})},
		},
		{
			name: "a rule for all text beside one for prose",
			held: pier(prose),
			file: concept("c1", "nb:brygge:forbidden", "nb:kaia:forbidden"),
			want: []termtypes.Concept{pier(prose), concept("term:nb:brygge", "nb:brygge:forbidden", "nb:kaia:forbidden")},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tb := NewInMemoryStore()
			tt.held.UpdatedAt = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
			require.NoError(t, tb.AddConcept(t.Context(), tt.held))
			_, err := ImportConcepts(t.Context(), tb, []termtypes.Concept{tt.file})
			require.NoError(t, err)
			got, err := tb.Concepts(t.Context())
			require.NoError(t, err)
			slices.SortFunc(got, func(a, b termtypes.Concept) int { return strings.Compare(a.ID, b.ID) })
			require.Len(t, got, len(tt.want))
			for i, c := range got {
				assert.True(t, SameConcept(tt.want[i], c), "%+v", c)
			}
			assert.Equal(t, len(tt.want) == 1, got[0].UpdatedAt.After(tt.held.UpdatedAt), "a concept that changed has a new date")
		})
	}
}

// The terms file of a project sets the wording to use. Another term that the store prefers
// in that language stays, as an admitted one. Everything else stays as it is.
func TestTheProjectsOwnTermsFileSetsThePreferredTerm(t *testing.T) {
	held := concept("c1", "en:pier:preferred", "en:quay:forbidden", "nb:brygge:preferred", "fr:jetée:preferred")
	for _, tt := range []struct {
		name string
		file termtypes.Concept
		want string
	}{
		{
			name: "another preferred term in one language",
			file: concept("c1", "en:pier:preferred", "nb:kai:preferred"),
			want: "c1 en:pier:preferred en:quay:forbidden nb:brygge:admitted fr:jetée:preferred nb:kai:preferred",
		},
		{
			name: "a term beside the preferred one",
			file: concept("c1", "en:pier:preferred", "nb:kai:admitted"),
			want: "c1 en:pier:preferred en:quay:forbidden nb:brygge:preferred fr:jetée:preferred nb:kai:admitted",
		},
		{
			name: "two preferred terms in the file",
			file: concept("c1", "en:pier:preferred", "nb:brygge:preferred", "nb:kai:preferred"),
			want: "c1 en:pier:preferred en:quay:forbidden nb:brygge:preferred fr:jetée:preferred nb:kai:preferred",
		},
		{
			name: "the same terms",
			file: concept("c1", "en:pier:preferred", "nb:brygge:preferred"),
			want: "c1 en:pier:preferred en:quay:forbidden nb:brygge:preferred fr:jetée:preferred",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tb := NewInMemoryStore()
			require.NoError(t, tb.AddConcept(t.Context(), held))
			_, err := ImportProjectConcepts(t.Context(), tb, []termtypes.Concept{tt.file})
			require.NoError(t, err)
			assert.Equal(t, []string{tt.want}, holds(t, tb))
		})
	}
	assert.Equal(t, model.TermPreferred, held.Terms[2].Status, "the concept that the caller has stays as it is")
}

// writes counts the concepts written to a store.
type writes struct {
	Terminology
	n int
}

func (w *writes) AddConcept(ctx context.Context, c termtypes.Concept) error {
	w.n++
	return w.Terminology.AddConcept(ctx, c)
}

// What a store exports is what it has, so importing that again writes nothing.
func TestAnExportImportedIntoItsStoreChangesNothing(t *testing.T) {
	tb := &writes{Terminology: NewInMemoryStore()}
	pier := concept("term:en:pier", "en:pier:preferred", "nb:brygge:preferred", "nb:kaia:forbidden", "nb:kai:admitted")
	pier.Domain, pier.Definition = "harbor", "Where boats moor"
	pier.Terms[1].Forms, pier.Terms[1].Note = []string{"brygga", "brygger"}, "the usual word"
	quay := concept("quay", "en:quay:forbidden", "nb:kaien:deprecated")
	quay.Advisory = true
	quay.SetTextScope("prose")
	for _, c := range []termtypes.Concept{pier, quay} {
		require.NoError(t, tb.AddConcept(t.Context(), c))
	}
	before := holds(t, tb)
	for name, both := range map[string][2]func(*bytes.Buffer) error{
		"csv": {
			func(b *bytes.Buffer) error { return ExportCSV(t.Context(), tb, b, "en", "nb", true) },
			func(b *bytes.Buffer) error {
				_, err := ImportCSV(t.Context(), tb, b, CSVImportOptions{SourceLocale: "en", TargetLocale: "nb", HasHeader: true})
				return err
			},
		},
		"json": {
			func(b *bytes.Buffer) error { return ExportJSON(t.Context(), tb, b, "terms") },
			func(b *bytes.Buffer) error { _, err := ImportJSON(t.Context(), tb, b); return err },
		},
		"tbx": {
			func(b *bytes.Buffer) error {
				return ExportTBX(t.Context(), tb, b, TBXExportOptions{SourceLocale: "en"})
			},
			func(b *bytes.Buffer) error { _, err := ImportTBX(t.Context(), tb, b, TBXImportOptions{}); return err },
		},
	} {
		t.Run(name, func(t *testing.T) {
			var file bytes.Buffer
			require.NoError(t, both[0](&file))
			tb.n = 0
			require.NoError(t, both[1](&file))
			assert.Zero(t, tb.n)
			assert.Equal(t, before, holds(t, tb))
		})
	}
}
