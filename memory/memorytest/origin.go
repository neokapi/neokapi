// Package memorytest holds fixtures for the tests of code that stores or
// carries content-memory entries.
package memorytest

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/memory"
)

// FullOrigin returns an origin with a value of its own in every field. A round
// trip that loses one fails its test, and so does one that is not taught a
// field added later.
func FullOrigin(t testing.TB) memory.Origin {
	t.Helper()
	var o memory.Origin
	v := reflect.ValueOf(&o).Elem()
	for i := range v.NumField() {
		f, name := v.Field(i), v.Type().Field(i).Name
		switch {
		case name == "Locale":
			f.SetString("nb")
		case f.Kind() == reflect.String:
			f.SetString("its-" + strings.ToLower(name))
		case f.Type() == reflect.TypeFor[time.Time]():
			f.Set(reflect.ValueOf(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)))
		default:
			t.Fatalf("memory.Origin.%s has a type this fixture gives no value", name)
		}
	}
	return o
}
