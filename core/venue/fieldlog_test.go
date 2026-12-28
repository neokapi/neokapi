package venue_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/profile"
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

// Every field of a record is one an entry of the log can change, or is named
// here with the reason it is none. A field added to the record and left out of
// the changes would be dropped from every merged one.
func TestReplay_CarriesEveryField(t *testing.T) {
	t.Run("concept", func(t *testing.T) {
		var full termtypes.Concept
		fill(t, reflect.ValueOf(&full).Elem(), "concept")
		changes, err := venue.ConceptChanges(termtypes.Concept{}, full)
		require.NoError(t, err)
		got, err := venue.ReplayConcept(termtypes.Concept{}, changes)
		require.NoError(t, err)
		// The id names the record, and the times are the entry's own.
		got.ID, got.CreatedAt, got.UpdatedAt = full.ID, full.CreatedAt, full.UpdatedAt
		assert.Equal(t, full, got)
	})
	t.Run("voice", func(t *testing.T) {
		var full profile.VoiceProfile
		fill(t, reflect.ValueOf(&full).Elem(), "voice")
		changes, err := venue.VoiceChanges(profile.VoiceProfile{}, full)
		require.NoError(t, err)
		got, err := venue.ReplayVoice(profile.VoiceProfile{}, changes)
		require.NoError(t, err)
		// The id names the record, the store counts the versions, and the
		// rest says who wrote the entry, when and with what note.
		got.ID, got.Scope, got.Version, got.VersionNote = full.ID, full.Scope, full.Version, full.VersionNote
		got.CreatedAt, got.UpdatedAt, got.CreatedBy, got.UpdatedBy = full.CreatedAt, full.UpdatedAt, full.CreatedBy, full.UpdatedBy
		assert.Equal(t, full, got)
	})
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

func TestReplay_RefusesAFieldTheRecordLacks(t *testing.T) {
	_, err := venue.ReplayConcept(heldConcept(), []venue.FieldChange{change(t, "colour", "", "a", "b")})
	require.ErrorIs(t, err, venue.ErrFieldChange)
	_, err = venue.ReplayVoice(profile.VoiceProfile{}, []venue.FieldChange{change(t, "definition", "", "a", "b")})
	require.ErrorIs(t, err, venue.ErrFieldChange)
}

// What only the log changes is no field of a person's save: the properties
// hold the project a concept is limited to.
func TestMerge_RefusesTheFieldsOnlyTheLogChanges(t *testing.T) {
	for _, c := range []venue.FieldChange{
		change(t, "advisory", "", false, true),
		change(t, "project_id", "", "", "p"),
		change(t, "source", "", "", "terminology"),
		change(t, "properties", "project_id", nil, "p"),
	} {
		_, _, err := venue.MergeConcept(heldConcept(), []venue.FieldChange{c})
		require.ErrorIs(t, err, venue.ErrFieldChange, c.Field)
	}
	for _, c := range []venue.FieldChange{
		change(t, "constraints", "", nil, profile.Constraint{ID: "c"}),
		change(t, "autonomy", "", nil, profile.AutonomyConfig{AutoPromoteAtCount: 2}),
	} {
		_, _, err := venue.MergeVoice(profile.VoiceProfile{}, []venue.FieldChange{c})
		require.ErrorIs(t, err, venue.ErrFieldChange, c.Field)
	}
}

func texts(c termtypes.Concept) (out []string) {
	for _, term := range c.Terms {
		out = append(out, term.Text)
	}
	return out
}

func TestOpenFields(t *testing.T) {
	de := venue.TermInfo{Text: "Sichern", Locale: "de", Status: "approved", Forms: []string{"sichert"}}
	before := de
	before.Status = "proposed"
	noted := before
	noted.Note = "in menus"

	type entry struct {
		id      string
		ask     bool
		changes []venue.FieldChange
	}
	def := func(was, now string) venue.FieldChange { return change(t, "definition", "", was, now) }
	tests := []struct {
		name    string
		entries []entry
		// open lists each open field: field, entry, own version, theirs.
		open []string
	}{
		{"nobody else changed it", []entry{{id: "1", changes: []venue.FieldChange{def("Keeps the work.", "Mine.")}}}, nil},
		{"changed twice by the writer", []entry{
			{id: "1", changes: []venue.FieldChange{def("Keeps the work.", "Mine.")}},
			{id: "2", changes: []venue.FieldChange{def("Mine.", "Mine again.")}},
		}, nil},
		{"both changed it", []entry{{id: "1", changes: []venue.FieldChange{def("Old.", "Mine.")}}},
			[]string{`definition 1 "Mine." "Keeps the work."`}},
		{"changed again without having seen theirs", []entry{
			{id: "1", changes: []venue.FieldChange{def("Old.", "Mine.")}},
			{id: "2", changes: []venue.FieldChange{def("Mine.", "Mine again.")}},
		}, []string{`definition 2 "Mine again." "Keeps the work."`}},
		{"another field doesn't answer", []entry{
			{id: "1", changes: []venue.FieldChange{def("Old.", "Mine.")}},
			{id: "2", changes: []venue.FieldChange{change(t, "domain", "", "editor", "ui")}},
		}, []string{`definition 1 "Mine." "Keeps the work."`}},
		{"a later change that starts from theirs answers", []entry{
			{id: "1", changes: []venue.FieldChange{def("Old.", "Mine.")}},
			{id: "2", changes: []venue.FieldChange{def("Keeps the work.", "A third.")}},
		}, nil},
		{"both changed one term", []entry{{id: "1", changes: []venue.FieldChange{change(t, "terms", "", before, noted)}}},
			[]string{`terms 1 {"text":"Sichern","locale":"de","status":"proposed","note":"in menus","forms":["sichert"]} {"text":"Sichern","locale":"de","status":"approved","forms":["sichert"]}`}},
		{"the same change", []entry{{id: "1", changes: []venue.FieldChange{change(t, "terms", "", before, de)}}}, nil},
		{"an entry that doesn't say what it started from", []entry{{id: "1", ask: true, changes: []venue.FieldChange{def("Keeps the work.", "Mine.")}}},
			[]string{`definition 1 "Mine." "Keeps the work."`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			open := venue.OpenConcept(heldConcept())
			for _, e := range tt.entries {
				if e.ask {
					require.NoError(t, open.Ask(e.id, e.changes))
				} else {
					require.NoError(t, open.Make(e.id, e.changes))
				}
			}
			var got []string
			for _, o := range open.Open {
				got = append(got, fmt.Sprintf("%s %s %s %s", o.Change.Field, o.Entry, o.Change.Now, o.Theirs))
			}
			assert.Equal(t, tt.open, got)

			// Either answer closes it, and the record then holds that version.
			for _, own := range []bool{true, false} {
				for _, o := range open.Open {
					again := venue.OpenConcept(heldConcept())
					for _, e := range tt.entries {
						if e.ask {
							require.NoError(t, again.Ask(e.id, e.changes))
						} else {
							require.NoError(t, again.Make(e.id, e.changes))
						}
					}
					answer := o.Choose(own)
					require.NoError(t, again.Make("answer", []venue.FieldChange{answer}))
					assert.Empty(t, again.Open)
					local := heldConcept()
					for _, e := range tt.entries {
						var err error
						local, err = venue.ReplayConcept(local, e.changes)
						require.NoError(t, err)
					}
					local, err := venue.ReplayConcept(local, []venue.FieldChange{answer})
					require.NoError(t, err)
					// The others take in what met no conflict, and the answer.
					server := heldConcept()
					for _, e := range append(slices.Clone(tt.entries), entry{changes: []venue.FieldChange{answer}}) {
						for _, c := range e.changes {
							if e.ask {
								continue
							}
							merged, _, err := venue.MergeConcept(server, []venue.FieldChange{c})
							require.NoError(t, err)
							server = merged
						}
					}
					assert.Equal(t, server, local, "the checkout and the others have one record after the answer")
				}
			}
		})
	}
}

func TestOpenFields_AnEntrySomebodyTookOut(t *testing.T) {
	was := venue.TermInfo{Text: "Weg", Locale: "de", Status: "approved"}
	now := was
	now.Note = "still used"
	open := venue.OpenConcept(heldConcept())
	require.NoError(t, open.Make("1", []venue.FieldChange{change(t, "terms", "", was, now)}))
	require.Len(t, open.Open, 1)
	assert.Empty(t, open.Open[0].Theirs)

	local, err := venue.ReplayConcept(heldConcept(), []venue.FieldChange{change(t, "terms", "", nil, now)})
	require.NoError(t, err)
	kept, err := venue.ReplayConcept(local, []venue.FieldChange{open.Open[0].Choose(true)})
	require.NoError(t, err)
	assert.Equal(t, []string{"Save", "Sichern", "Weg"}, texts(kept))
	dropped, err := venue.ReplayConcept(local, []venue.FieldChange{open.Open[0].Choose(false)})
	require.NoError(t, err)
	assert.Equal(t, []string{"Save", "Sichern"}, texts(dropped))
	require.NoError(t, open.Make("2", []venue.FieldChange{open.Open[0].Choose(false)}))
	assert.Empty(t, open.Open)
}

// Two writers change a record without having seen each other's entry. In
// whatever order somebody receives the entries, the log's order replays them
// to one record, and nothing either wrote in a field of its own is lost.
func TestReplay_OneRecordFromTheEntriesInEveryOrder(t *testing.T) {
	type entry struct {
		id      int
		changes []venue.FieldChange
	}
	en := venue.TermInfo{Text: "Save", Locale: "en", Status: "approved"}
	noted := en
	noted.Note = "on buttons"
	fr := venue.TermInfo{Text: "Enregistrer", Locale: "fr", Status: "approved"}
	entries := []entry{
		{1, []venue.FieldChange{change(t, "definition", "", "Keeps the work.", "First.")}},
		{2, []venue.FieldChange{change(t, "terms", "", nil, fr), change(t, "domain", "", "editor", "ui")}},
		{3, []venue.FieldChange{change(t, "terms", "", en, noted), change(t, "properties", "note", nil, "x")}},
		{4, []venue.FieldChange{change(t, "definition", "", "Keeps the work.", "Second.")}},
	}
	var want []byte
	n := 0
	for _, order := range permutations(entries) {
		n++
		slices.SortFunc(order, func(a, b entry) int { return a.id - b.id })
		c := heldConcept()
		for _, e := range order {
			var err error
			c, err = venue.ReplayConcept(c, e.changes)
			require.NoError(t, err)
		}
		got, err := json.Marshal(c)
		require.NoError(t, err)
		if want == nil {
			want = got
			assert.Equal(t, "Second.", c.Definition)
			assert.Equal(t, "ui", c.Domain)
			assert.Equal(t, []string{"Save", "Sichern", "Enregistrer"}, texts(c))
			assert.Equal(t, "on buttons", c.Terms[0].Note)
		}
		require.JSONEq(t, string(want), string(got))
	}
	assert.Equal(t, 24, n)
}

func permutations[T any](in []T) [][]T {
	if len(in) < 2 {
		return [][]T{slices.Clone(in)}
	}
	var out [][]T
	for i := range in {
		for _, rest := range permutations(slices.Delete(slices.Clone(in), i, i+1)) {
			out = append(out, append([]T{in[i]}, rest...))
		}
	}
	return out
}

// A writer that has the lists of a voice as the log leaves them gets the same
// lists back from its changes, in the same order, wherever it added or removed
// an entry.
func TestReplayVoice_KeepsTheOrderOfAList(t *testing.T) {
	rules := func(names ...string) profile.VoiceProfile {
		p := profile.VoiceProfile{ID: "acme"}
		for _, n := range names {
			p.Style.ProhibitedPatterns = append(p.Style.ProhibitedPatterns, profile.Pattern{Regex: n})
			p.Style.RequiredPatterns = append(p.Style.RequiredPatterns, profile.Pattern{Regex: n, Fails: true})
			p.Examples = append(p.Examples, profile.VoiceExample{Before: n})
			p.Constraints = append(p.Constraints, profile.Constraint{ID: n})
		}
		return p
	}
	all := []string{"a", "b", "c", "d"}
	for _, tt := range []struct{ was, now []string }{
		{all, []string{"b", "c", "d"}},
		{[]string{"b", "c", "d"}, all},
		{all, []string{"a", "c", "d"}},
		{[]string{"a", "c", "d"}, all},
		{[]string{"a", "d"}, all},
		{[]string{"a", "b", "c"}, all},
		{nil, all},
		{[]string{"a", "x", "d"}, all},
		{all, []string{"x", "a", "c", "y", "z", "d", "e"}},
	} {
		t.Run(fmt.Sprint(tt.was, " to ", tt.now), func(t *testing.T) {
			was, now := rules(tt.was...), rules(tt.now...)
			changes, err := venue.VoiceChanges(was, now)
			require.NoError(t, err)
			require.NoError(t, venue.CheckVoiceChanges(now, changes))
			got, err := venue.ReplayVoice(was, changes)
			require.NoError(t, err)
			assert.Equal(t, now, got)
		})
	}

	t.Run("the entry that gives the place is gone", func(t *testing.T) {
		changes, err := venue.VoiceChanges(rules("a", "c"), rules("a", "b", "c"))
		require.NoError(t, err)
		got, err := venue.ReplayVoice(rules("a", "d"), changes)
		require.NoError(t, err)
		assert.Equal(t, rules("a", "d", "b"), got)
	})
	t.Run("without the place, the entry goes to the end", func(t *testing.T) {
		changes, err := venue.VoiceChanges(rules("a", "c"), rules("a", "b", "c"))
		require.NoError(t, err)
		for i := range changes {
			changes[i].Before = ""
		}
		require.NoError(t, venue.CheckVoiceChanges(rules("a", "b", "c"), changes))
		got, err := venue.ReplayVoice(rules("a", "c"), changes)
		require.NoError(t, err)
		assert.Equal(t, rules("a", "c", "b"), got)
	})
}
