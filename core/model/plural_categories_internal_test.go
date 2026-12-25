package model

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A locale reaches PluralCategories from a request, so the cache is keyed by
// base language and holds only known languages: distinct locale strings that
// name no language, or name a known one in another spelling, add nothing.
func TestPluralCategoriesCacheStaysBounded(t *testing.T) {
	size := func() int {
		n := 0
		categoriesOf.Range(func(any, any) bool { n++; return true })
		return n
	}
	for _, l := range []string{"nb", "ja", "pl"} {
		_, known := PluralCategories(l)
		assert.True(t, known, l)
	}
	before := size()

	for i := range 10000 {
		for _, l := range []string{
			fmt.Sprintf("zz%d", i),
			fmt.Sprintf("qaa-x-p%d", i),
			fmt.Sprintf("nb-NO-x-p%d", i),
			fmt.Sprintf("ja_JP-x-p%d", i),
		} {
			PluralCategories(l)
		}
	}
	assert.Equal(t, before, size())

	got, known := PluralCategories("nb-NO-x-p9999")
	assert.True(t, known)
	assert.Equal(t, []PluralForm{PluralOne, PluralOther}, got)
}

func TestOneNumberForm(t *testing.T) {
	tests := []struct {
		locale string
		one    []PluralForm
		more   []PluralForm
	}{
		{"de", []PluralForm{PluralOne, "=0", "=1", "=2"}, []PluralForm{PluralOther}},
		{"fr", []PluralForm{"=1"}, []PluralForm{PluralOne, PluralOther}},
		{"pt-PT", []PluralForm{PluralOne}, []PluralForm{PluralOther}},
		{"pt-BR", nil, []PluralForm{PluralOne, PluralOther}},
		{"ar", []PluralForm{PluralZero, PluralOne, PluralTwo}, []PluralForm{PluralFew, PluralMany, PluralOther}},
		{"he_IL", []PluralForm{PluralOne, PluralTwo}, []PluralForm{PluralOther}},
		{"cy", []PluralForm{PluralZero, PluralOne, PluralTwo, PluralFew, PluralMany}, []PluralForm{PluralOther}},
		{"ru", nil, []PluralForm{PluralOne, PluralFew, PluralMany, PluralOther}},
		{"lv", nil, []PluralForm{PluralZero, PluralOne, PluralOther}},
		{"sl", nil, []PluralForm{PluralOne, PluralTwo, PluralFew, PluralOther}},
		{"ja", []PluralForm{"=1"}, []PluralForm{PluralOne, PluralOther}},
		{"qps", []PluralForm{"=1"}, []PluralForm{PluralOne, PluralOther}},
		{"", []PluralForm{"=1"}, []PluralForm{PluralOne, PluralOther}},
	}
	for _, tc := range tests {
		t.Run(tc.locale, func(t *testing.T) {
			for _, f := range tc.one {
				assert.True(t, OneNumberForm(tc.locale, f), f)
			}
			for _, f := range tc.more {
				assert.False(t, OneNumberForm(tc.locale, f), f)
			}
		})
	}
}
