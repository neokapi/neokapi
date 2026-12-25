package admission

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/projector"
)

// notAConcept names the fields of projector.TermsChange that name no concept
// or relation it changes: held is what the changes are said over.
var notAConcept = map[string]bool{"Stream": true, "held": true}

// Every field of a terms change that names a concept or a relation is
// enumerated by touchedBy. A field added to projector.TermsChange fails here
// until touchedBy covers it or notAConcept lists it.
func TestTouchedBy_CoversEveryChangeField(t *testing.T) {
	typ := reflect.TypeFor[projector.TermsChange]()
	for i := range typ.NumField() {
		f := typ.Field(i)
		t.Run(f.Name, func(t *testing.T) {
			if notAConcept[f.Name] {
				return
			}
			require.Equal(t, reflect.Slice, f.Type.Kind(), "a field naming concepts or relations is a list of them")
			var c projector.TermsChange
			list := reflect.MakeSlice(f.Type, 1, 1)
			fill(list.Index(0), "x-"+f.Name)
			reflect.ValueOf(&c).Elem().Field(i).Set(list)
			touched := touchedBy(c)
			require.NotEmpty(t, touched, "touchedBy names nothing a %s entry touches", f.Name)
			named := false
			for _, tc := range touched {
				named = named || tc.concept == "x-"+f.Name || tc.relation == "x-"+f.Name
			}
			assert.True(t, named, "touchedBy does not name the %s entry itself", f.Name)
		})
	}
}

// fill sets a list element to id: a string is the id, and a struct gets id in
// each of its string id fields.
func fill(v reflect.Value, id string) {
	switch v.Kind() {
	case reflect.String:
		v.SetString(id)
	case reflect.Struct:
		for _, name := range []string{"ID", "SourceID", "TargetID"} {
			if f := v.FieldByName(name); f.IsValid() && f.Kind() == reflect.String {
				f.SetString(id)
			}
		}
	}
}
