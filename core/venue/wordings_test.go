package venue

import (
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
)

func TestWordingHash(t *testing.T) {
	hash := WordingHash("Lagre filen")
	for _, same := range []string{" Lagre  filen", "Lagre\nfilen\n", "Lagre\u00a0filen", "\u3000Lagre\r\n\tfilen"} {
		assert.Equal(t, hash, WordingHash(same), "%q", same)
	}
	for _, other := range []string{"Lagrefilen", "lagre filen", "Lagre filen.", ""} {
		assert.NotEqual(t, hash, WordingHash(other), "%q", other)
	}
}

func TestWordingSpacesHoldsEverySpace(t *testing.T) {
	var want []rune
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if unicode.IsSpace(r) {
			want = append(want, r)
		}
	}
	assert.Equal(t, want, []rune(WordingSpaces))
}
