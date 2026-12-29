package markdown_test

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
		{"bullets", "- Tea\n- Milk\n", []string{"Tea", "Milk"}},
		{"counted from the first number", "1. Boil\n1. Pour\n1. Drink\n", []string{"1. Boil", "2. Pour", "3. Drink"}},
		{"another first number", "4) Boil\n5) Pour\n", []string{"4) Boil", "5) Pour"}},
		{"two lists", "1. Boil\n2. Pour\n\n1) Drink\n", []string{"1. Boil", "2. Pour", "1) Drink"}},
		{"an empty item counts", "1. Boil\n2.\n3. Drink\n", []string{"1. Boil", "3. Drink"}},
		{"lists inside", "1. Boil\n   - Water\n   - Milk\n2. Pour\n   1. Cup\n", []string{"1. Boil", "Water", "Milk", "2. Pour", "1. Cup"}},
		{"in a quote", "> 1. Boil\n> 2. Pour\n", []string{"1. Boil", "2. Pour"}},
	} {
		var got []string
		for _, b := range readBlocks(t, tt.doc) {
			got = append(got, strings.TrimSpace(b.ListMarker()+" "+b.SourceText()))
		}
		assert.Equal(t, tt.want, got, tt.name)
	}
}
