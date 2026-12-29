package html_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
)

// numberedTexts are the texts of a page, each one after its number in a list.
func numberedTexts(parts []*model.Part) (texts []string) {
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok {
			texts = append(texts, strings.TrimSpace(b.ListMarker()+" "+strings.TrimSpace(b.SourceText())))
		}
	}
	return texts
}

func TestListNumbers(t *testing.T) {
	for _, tt := range []struct {
		name, page string
		want       []string
	}{
		{"bullets", `<ul><li>Tea</li><li>Milk</li></ul>`, []string{"Tea", "Milk"}},
		{"numbers", `<ol><li>Boil</li><li>Pour</li></ol><ol><li>Drink</li></ol>`, []string{"1. Boil", "2. Pour", "1. Drink"}},
		{"start and value", `<ol start="4"><li>Boil</li><li value="9">Pour</li><li>Drink</li></ol>`, []string{"4. Boil", "9. Pour", "10. Drink"}},
		{"letters and numerals", `<ol type="a"><li>Boil</li></ol><ol type="I" start="4"><li>Pour</li></ol>`, []string{"a. Boil", "IV. Pour"}},
		{"reversed from a number", `<ol reversed start="3"><li>Three</li><li>Two</li></ol>`, []string{"3. Three", "2. Two"}},
		{"reversed without a number", `<ol reversed><li>Two</li><li>One</li></ol>`, []string{"Two", "One"}},
		{"no end tags", `<ol><li>Boil<li>Pour</ol><p>Done.</p>`, []string{"1. Boil", "2. Pour", "Done."}},
		{"an empty item counts", `<ol><li>Boil</li><li></li><li>Pour</li></ol>`, []string{"1. Boil", "3. Pour"}},
		{"bullets inside", `<ol><li>Boil<ul><li>Water</li></ul></li><li>Pour</li></ol>`, []string{"1. Boil", "Water", "2. Pour"}},
		{"numbers inside", `<ol><li>Boil<ol type="i"><li>Fill</li><li>Heat</li></ol></li><li>Pour</li></ol>`, []string{"1. Boil", "i. Fill", "ii. Heat", "2. Pour"}},
		{"in a cell", `<ol><li>Boil</li></ol><table><tr><td><ol><li>Fill</li></ol></td></tr></table>`, []string{"1. Boil", "1. Fill"}},
		{"no list around it", `<li>Tea</li>`, []string{"Tea"}},
	} {
		for _, tags := range []bool{false, true} {
			assert.Equal(t, tt.want, numberedTexts(readPage(t, "<html><body>"+tt.page+"</body></html>", tags)), "%s, tag by tag: %v", tt.name, tags)
		}
	}
}
