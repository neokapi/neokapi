package termspush

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/terms/termstest"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termsinput"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A pushed edit is a person's, made against what they pulled. It lands only
// on the concept as Apply read it: a write that lands between Apply's read
// and its write refuses the push, and the other write stays.
func TestTermsPush_AnEditLandsOnlyOnTheConceptItRead(t *testing.T) {
	st := termstest.Memory()
	ctx := t.Context()
	_, err := st.CreateConcept(ctx, termtypes.Concept{ID: "c-save", Domain: "ui", Terms: []termtypes.Term{
		{Text: "Save", Locale: "en", Status: model.TermApproved},
	}}, "")
	require.NoError(t, err)
	edits := &apiclient.TermsEdits{Updates: []apiclient.ConceptEdit{{
		ConceptID: "c-save",
		Concept: apiclient.UpdateConceptParams{
			Domain: "pushed",
			Terms:  []apiclient.TermInfo{{Text: "Save", Locale: "en", Status: "approved"}},
		},
		Changes: []venue.FieldChange{{Field: string(venue.ConceptDomain), Was: json.RawMessage(`"ui"`), Now: json.RawMessage(`"pushed"`)}},
	}}}

	raced := termstest.Interleaved(st, termstest.SetDefinition(t, "a person's edit"))
	_, err = Apply(ctx, Stores{Terms: raced}, Params{WorkspaceID: "ws"}, edits)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "changed on the server while this push was applied")

	got, _, _, err := st.GetConceptAt(ctx, "c-save")
	require.NoError(t, err)
	assert.Equal(t, "a person's edit", got.Definition, "the other write stays")

	// Without a write in between, the edit lands.
	_, err = Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, edits)
	require.NoError(t, err)
	got, _, _, err = st.GetConceptAt(ctx, "c-save")
	require.NoError(t, err)
	assert.Equal(t, []string{"pushed", "a person's edit"}, []string{got.Domain, got.Definition})
}

// A create under an id the workspace holds lands only on the concept as Apply
// read it, whether it edits the concept or widens the one the push's ledger
// put in its own project.
func TestTermsPush_ACreateLandsOnlyOnTheConceptItRead(t *testing.T) {
	ledger := conceptOf("c-save", "Keep the work.", "Save", model.TermApproved)
	for _, tc := range []struct {
		name             string
		held, definition string
		carried          Carried
	}{
		{"an edit", "", "pushed", Carried{}},
		{"a widening", ledger.Definition, ledger.Definition, Carried{Concepts: map[string]termtypes.Concept{ledger.ID: ledger}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := termstest.Memory()
			ctx := t.Context()
			held := ledger
			held.Definition = tc.held
			termscope.Limit(&held, "proj-a")
			require.NoError(t, st.AddConcept(ctx, held))
			edits := creates(createOf("c-save", tc.definition, "Save", "approved"))
			p := Params{WorkspaceID: "ws", Carried: tc.carried}

			raced := termstest.Interleaved(st, termstest.SetDefinition(t, "a person's edit"))
			_, err := Apply(ctx, Stores{Terms: raced}, p, edits)
			require.ErrorContains(t, err, "changed on the server while this push was applied")
			got, _, _, err := st.GetConceptAt(ctx, "c-save")
			require.NoError(t, err)
			assert.Equal(t, "a person's edit", got.Definition, "the other write stays")
			assert.Equal(t, []string{"proj-a"}, termscope.Projects(got))
		})
	}
}

// A push makes what it changed in the concept as the workspace holds it. What
// somebody else changed since stays, and where both changed one field the push
// is refused. So is one from a kapi that doesn't say what it changed.
func TestTermsPush_AnEditKeepsWhatSomebodyElseChanged(t *testing.T) {
	ctx := t.Context()
	concept := func(domain, definition string) termtypes.Concept {
		c := conceptOf("c-save", definition, "Save", model.TermApproved)
		c.Domain = domain
		return c
	}
	pulled, local := concept("ui", "Keeps it."), concept("ui", "Keeps your work.")
	changes, err := venue.ConceptChanges(pulled, local)
	require.NoError(t, err)
	whole := apiclient.UpdateConceptParams{Domain: local.Domain, Definition: local.Definition, Terms: venue.TermInfos(local.Terms)}
	for _, tc := range []struct {
		name string
		held termtypes.Concept
		edit apiclient.ConceptEdit
		want termtypes.Concept
		err  string
	}{
		{"another field", concept("files", "Keeps it."), apiclient.ConceptEdit{Concept: whole, Changes: changes}, concept("files", "Keeps your work."), ""},
		{"one field", concept("ui", "Theirs."), apiclient.ConceptEdit{Concept: whole, Changes: changes}, concept("ui", "Theirs."), "pull, then choose a version"},
		{"changes unsaid", concept("ui", "Keeps it."), apiclient.ConceptEdit{Concept: whole}, concept("ui", "Keeps it."), "this kapi is too old to change it; update kapi, then push again"},
		{"nothing to change", local, apiclient.ConceptEdit{Concept: whole}, local, ""},
		{"changed already", local, apiclient.ConceptEdit{Concept: whole, Changes: changes}, local, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := termstest.Memory()
			require.NoError(t, st.AddConcept(ctx, tc.held))
			tc.edit.ConceptID = "c-save"
			_, err := Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, &apiclient.TermsEdits{Updates: []apiclient.ConceptEdit{tc.edit}})
			if tc.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.err)
			}
			got, _, _, err := st.GetConceptAt(ctx, "c-save")
			require.NoError(t, err)
			assert.Equal(t, []string{tc.want.Domain, tc.want.Definition}, []string{got.Domain, got.Definition})
		})
	}
}

// What needs a decision is judged on the concept the changes lead to, and so is
// what a term may hold.
func TestTermsPush_ADirectEditIsJudgedByWhatItWrites(t *testing.T) {
	ctx := t.Context()
	from := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	later := from.AddDate(0, 1, 0)
	plain := venue.TermInfo{Text: "Save", Locale: "en", Status: "approved"}
	dated := venue.TermInfo{Text: "Sichern", Locale: "de", Status: "approved", Validity: &graph.Validity{ValidFrom: &from}}
	rival := venue.TermInfo{Text: "Backup+", Locale: "en", Status: "approved", CompetitorTerm: true}
	avoid := venue.TermInfo{Text: "store away", Locale: "en", Status: "forbidden", Forms: []string{"stored away", "storing away"}}
	texted := func(term venue.TermInfo, text string) *venue.TermInfo { term.Text = text; return &term }
	formed := func(term venue.TermInfo, forms ...string) *venue.TermInfo { term.Forms = forms; return &term }
	at := func(term venue.TermInfo, date *time.Time) *venue.TermInfo {
		term.Validity = &graph.Validity{ValidFrom: date}
		return &term
	}
	marked := func(term venue.TermInfo, mark bool) *venue.TermInfo { term.CompetitorTerm = mark; return &term }
	noted := func(term venue.TermInfo) *venue.TermInfo { term.Note = "in menus"; return &term }
	banned := func(term venue.TermInfo) *venue.TermInfo { term.Status = "forbidden"; return &term }
	change := func(was, now *venue.TermInfo) venue.FieldChange {
		side := func(term *venue.TermInfo) json.RawMessage {
			if term == nil {
				return nil
			}
			b, err := json.Marshal(term)
			require.NoError(t, err)
			return b
		}
		return venue.FieldChange{Field: string(venue.ConceptTerms), Was: side(was), Now: side(now)}
	}
	for _, tc := range []struct {
		name    string
		changes []venue.FieldChange
		refused error
	}{
		{"a validity set", []venue.FieldChange{change(&plain, at(plain, &from))}, ErrGoverned},
		{"another validity", []venue.FieldChange{change(&dated, at(dated, &later))}, ErrGoverned},
		{"taken out and added with another validity", []venue.FieldChange{change(&dated, nil), change(nil, at(dated, &later))}, ErrGoverned},
		{"a new term with a validity", []venue.FieldChange{change(nil, at(venue.TermInfo{Text: "Enregistrer", Locale: "fr"}, &from))}, ErrGoverned},
		{"the mark set", []venue.FieldChange{change(&plain, marked(plain, true))}, ErrGoverned},
		{"the mark cleared", []venue.FieldChange{change(&rival, marked(rival, false))}, ErrGoverned},
		{"taken out and added without the mark", []venue.FieldChange{change(&rival, nil), change(nil, marked(rival, false))}, ErrGoverned},
		{"a rival's name out", []venue.FieldChange{change(&rival, nil)}, ErrGoverned},
		{"a ban", []venue.FieldChange{change(&plain, banned(plain))}, ErrGoverned},
		{"do-not-translate", []venue.FieldChange{{Field: string(venue.ConceptDoNotTranslate), Was: json.RawMessage("false"), Now: json.RawMessage("true")}}, ErrGoverned},
		{"a form of a word to avoid added", []venue.FieldChange{change(&avoid, formed(avoid, "stored away", "storing away", "stores away"))}, ErrGoverned},
		{"a form of a word to avoid out", []venue.FieldChange{change(&avoid, formed(avoid, "stored away"))}, ErrGoverned},
		{"a form of a rival's name", []venue.FieldChange{change(&rival, formed(rival, "Backups+"))}, ErrGoverned},
		{"the case of a word to avoid", []venue.FieldChange{change(&avoid, texted(avoid, "Store away"))}, ErrGoverned},
		{"a date out of range", []venue.FieldChange{change(&dated, at(dated, lateInUTC(t)))}, termsinput.ErrDate},
		{"a term with no language", []venue.FieldChange{change(nil, &venue.TermInfo{Text: "Keep"})}, venue.ErrFieldChange},
		{"where the concept applies", []venue.FieldChange{{Field: "project_id", Now: json.RawMessage(`"p"`)}}, venue.ErrFieldChange},

		{"a note on a term with a validity", []venue.FieldChange{change(&dated, noted(dated))}, nil},
		{"a form of a word in use", []venue.FieldChange{change(&plain, formed(plain, "Saved"))}, nil},
		{"the forms of a word to avoid in another order", []venue.FieldChange{change(&avoid, formed(avoid, "storing away", "stored away"))}, nil},
		{"a term with a validity out", []venue.FieldChange{change(&dated, nil)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := termstest.Memory()
			require.NoError(t, st.AddConcept(ctx, termtypes.Concept{ID: "c-save", Terms: []termtypes.Term{plain.Term(), dated.Term(), rival.Term(), avoid.Term()}}))
			_, before, _, err := st.GetConceptAt(ctx, "c-save")
			require.NoError(t, err)
			_, err = Apply(ctx, Stores{Terms: st}, Params{WorkspaceID: "ws"}, &apiclient.TermsEdits{Updates: []apiclient.ConceptEdit{{ConceptID: "c-save", Changes: tc.changes}}})
			_, after, _, readErr := st.GetConceptAt(ctx, "c-save")
			require.NoError(t, readErr)
			if tc.refused == nil {
				require.NoError(t, err)
				assert.NotEqual(t, before, after)
				return
			}
			require.ErrorIs(t, err, tc.refused)
			assert.Equal(t, before, after, "nothing was written")
		})
	}
}
