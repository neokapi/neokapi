package venue_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// fill sets every field of v that a record's JSON names to a value that is not
// the empty one.
func fill(t *testing.T, v reflect.Value, name string) {
	t.Helper()
	switch v.Kind() {
	case reflect.String:
		v.SetString("some " + name)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int:
		v.SetInt(7)
	case reflect.Float64:
		v.SetFloat(0.5)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(t, v.Elem(), name)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(t, v.Index(0), name)
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		key, val := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(t, key, name+" key")
		fill(t, val, name)
		v.SetMapIndex(key, val)
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			v.Set(reflect.ValueOf(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)))
			return
		}
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				fill(t, v.Field(i), v.Type().Field(i).Name)
			}
		}
	default:
		t.Fatalf("%s: a %s is not filled", name, v.Kind())
	}
}

// Every field of a concept is one a checkout's write can change. A field added to
// the concept and left out of the changes would be dropped from every merged one.
func TestReplayConcept_CarriesEveryField(t *testing.T) {
	var full termtypes.Concept
	fill(t, reflect.ValueOf(&full).Elem(), "concept")
	changes, err := venue.ConceptChanges(termtypes.Concept{}, full)
	require.NoError(t, err)
	got, err := venue.ReplayConcept(termtypes.Concept{}, changes)
	require.NoError(t, err)
	// The id names the record, and the times are the write's own.
	got.ID, got.CreatedAt, got.UpdatedAt = full.ID, full.CreatedAt, full.UpdatedAt
	assert.Equal(t, full, got)
}

func TestReplayConcept_TheLaterChangeOfAFieldStands(t *testing.T) {
	was := venue.TermInfo{Text: "Sichern", Locale: "de", Status: "approved", Forms: []string{"sichert"}}
	first, second := was, was
	first.Text = "Speichern"
	second.Status = "deprecated"

	got, err := venue.ReplayConcept(heldConcept(), []venue.FieldChange{change(t, "terms", "", was, first), change(t, "definition", "", "x", "First.")})
	require.NoError(t, err)
	got, err = venue.ReplayConcept(got, []venue.FieldChange{change(t, "terms", "", was, second), change(t, "definition", "", "y", "Second.")})
	require.NoError(t, err)

	assert.Equal(t, "Second.", got.Definition)
	// The second writer started from "Sichern", which has another name by now:
	// both wordings are there and neither was dropped.
	assert.Equal(t, []string{"Save", "Speichern", "Sichern"}, texts(got))
}

func TestReplayConcept_EntriesOfAList(t *testing.T) {
	de := venue.TermInfo{Text: "Sichern", Locale: "de", Status: "approved", Forms: []string{"sichert"}}
	other := venue.TermInfo{Text: "Sichern", Locale: "de", Status: "admitted"}
	en := venue.TermInfo{Text: "Save", Locale: "en", Status: "approved"}
	tests := []struct {
		name string
		c    venue.FieldChange
		want []string
	}{
		{"a new wording keeps the place", change(t, "terms", "", en, venue.TermInfo{Text: "Keep", Locale: "en"}), []string{"Keep", "Sichern"}},
		{"an entry with another status by now", change(t, "terms", "", other, venue.TermInfo{Text: "Speichern", Locale: "de"}), []string{"Save", "Speichern"}},
		{"an entry that is there already", change(t, "terms", "", nil, other), []string{"Save", "Sichern"}},
		{"a wording another entry has", change(t, "terms", "", en, venue.TermInfo{Text: "Sichern", Locale: "de"}), []string{"Sichern"}},
		{"taken out", change(t, "terms", "", de, nil), []string{"Save"}},
		{"taken out with another status by now", change(t, "terms", "", other, nil), []string{"Save"}},
		{"taken out twice", change(t, "terms", "", venue.TermInfo{Text: "Weg", Locale: "de"}, nil), []string{"Save", "Sichern"}},
		{"back again", change(t, "terms", "", venue.TermInfo{Text: "Weg", Locale: "de"}, venue.TermInfo{Text: "Weg", Locale: "de"}), []string{"Save", "Sichern", "Weg"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			held := heldConcept()
			got, err := venue.ReplayConcept(held, []venue.FieldChange{tt.c})
			require.NoError(t, err)
			assert.Equal(t, tt.want, texts(got))
			assert.Equal(t, heldConcept(), held, "the record it started from is untouched")
		})
	}
}

func TestReplayConcept_RefusesAFieldNoConceptHas(t *testing.T) {
	c := []venue.FieldChange{change(t, "colour", "", "a", "b")}
	_, err := venue.ReplayConcept(heldConcept(), c)
	require.ErrorIs(t, err, venue.ErrFieldChange)
	require.ErrorIs(t, venue.OpenConcept(heldConcept()).Make(c), venue.ErrFieldChange)
}

// What only a checkout's write changes is no field of a person's save: the
// properties hold the project a concept is limited to.
func TestMergeConcept_RefusesTheFieldsNoSaveChanges(t *testing.T) {
	for _, c := range []venue.FieldChange{
		change(t, "advisory", "", false, true),
		change(t, "project_id", "", "", "p"),
		change(t, "source", "", "", "terminology"),
		change(t, "properties", "project_id", nil, "p"),
	} {
		_, _, err := venue.MergeConcept(heldConcept(), []venue.FieldChange{c})
		require.ErrorIs(t, err, venue.ErrFieldChange, c.Field)
	}
}

func texts(c termtypes.Concept) (out []string) {
	for _, term := range c.Terms {
		out = append(out, term.Text)
	}
	return out
}

func TestOpenConcept(t *testing.T) {
	de := venue.TermInfo{Text: "Sichern", Locale: "de", Status: "approved", Forms: []string{"sichert"}}
	before := de
	before.Status = "proposed"
	noted := before
	noted.Note = "in menus"
	def := func(was, now string) venue.FieldChange { return change(t, "definition", "", was, now) }
	tests := []struct {
		name string
		// writes are the writer's changes, one list for each write.
		writes [][]venue.FieldChange
		want   func(c *termtypes.Concept)
		// open lists the fields both changed: field, own version, theirs.
		open []string
	}{
		{"nobody else changed it", [][]venue.FieldChange{{def("Keeps the work.", "Mine.")}},
			func(c *termtypes.Concept) { c.Definition = "Mine." }, nil},
		{"changed twice by the writer", [][]venue.FieldChange{{def("Keeps the work.", "Mine.")}, {def("Mine.", "Mine again.")}},
			func(c *termtypes.Concept) { c.Definition = "Mine again." }, nil},
		{"both changed it", [][]venue.FieldChange{{def("Old.", "Mine."), change(t, "domain", "", "editor", "ui")}},
			func(c *termtypes.Concept) { c.Domain = "ui" }, []string{`definition "Mine." "Keeps the work."`}},
		{"changed again without having seen theirs", [][]venue.FieldChange{{def("Old.", "Mine.")}, {def("Mine.", "Mine again.")}},
			nil, []string{`definition "Mine again." "Keeps the work."`}},
		{"a later change that starts from theirs", [][]venue.FieldChange{{def("Old.", "Mine.")}, {def("Keeps the work.", "A third.")}},
			func(c *termtypes.Concept) { c.Definition = "A third." }, nil},
		{"both changed one term", [][]venue.FieldChange{{change(t, "terms", "", before, noted)}},
			nil, []string{`terms {"text":"Sichern","locale":"de","status":"proposed","note":"in menus","forms":["sichert"]} {"text":"Sichern","locale":"de","status":"approved","forms":["sichert"]}`}},
		{"a term they took out", [][]venue.FieldChange{{change(t, "terms", "", venue.TermInfo{Text: "Weg", Locale: "de"}, venue.TermInfo{Text: "Weg", Locale: "de", Note: "mine"})}},
			nil, []string{`terms {"text":"Weg","locale":"de","status":"","note":"mine"} `}},
		{"the same change", [][]venue.FieldChange{{change(t, "terms", "", before, de)}}, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			open := venue.OpenConcept(heldConcept())
			for _, changes := range tt.writes {
				require.NoError(t, open.Make(changes))
			}
			var got []string
			for _, o := range open.Open {
				got = append(got, o.Change.Field+" "+string(o.Change.Now)+" "+string(o.Theirs))
			}
			assert.Equal(t, tt.open, got)
			want := heldConcept()
			if tt.want != nil {
				tt.want(&want)
			}
			assert.Equal(t, want, open.Concept())
		})
	}
}
