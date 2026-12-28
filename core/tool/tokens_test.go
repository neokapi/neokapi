package tool

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRoundEstimate(t *testing.T) {
	for n, want := range map[int]int{0: 0, 7: 7, 99: 99, 100: 100, 104: 100, 105: 110, 1249: 1200, 1250: 1300, 22159: 22000, 996000: 1000000} {
		assert.Equal(t, want, RoundEstimate(n), n)
	}
}
