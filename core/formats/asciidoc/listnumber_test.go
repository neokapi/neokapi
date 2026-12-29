package asciidoc_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestListNumbers(t *testing.T) {
	for _, tt := range []struct {
		name, doc string
		want      []string
	}{
		{"bullets", "* Tea\n* Milk\n", []string{"Tea", "Milk"}},
		{"numbers", ". Boil\n. Pour\n\nThen:\n\n. Drink\n", []string{"1. Boil", "2. Pour", "Then:", "1. Drink"}},
		{"levels", ". Boil\n.. Fill\n.. Heat\n... Slowly\n. Pour\n.. Slowly\n", []string{"1. Boil", "a. Fill", "b. Heat", "i. Slowly", "2. Pour", "a. Slowly"}},
		{"mixed", ". Boil\n* Water\n. Pour\n", []string{"1. Boil", "Water", "2. Pour"}},
		{"first number", "[start=4]\n. Boil\n. Pour\n", []string{"4. Boil", "5. Pour"}},
		{"first number beside a style", "[loweralpha, start=\"3\"]\n. Boil\n", []string{"c. Boil"}},
		{"styles", "[upperroman]\n. Boil\n. Pour\n", []string{"I. Boil", "II. Pour"}},
	} {
		var got []string
		for _, b := range readBlocks(t, tt.doc) {
			got = append(got, strings.TrimSpace(b.ListMarker()+" "+b.SourceText()))
		}
		assert.Equal(t, tt.want, got, tt.name)
	}
}
