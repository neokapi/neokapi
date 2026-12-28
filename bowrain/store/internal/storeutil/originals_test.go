package storeutil

import (
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
)

func TestWhiteSpace_IsWhatGoTrims(t *testing.T) {
	var want []rune
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if unicode.IsSpace(r) {
			want = append(want, r)
		}
	}
	assert.Equal(t, string(want), WhiteSpace)
}
