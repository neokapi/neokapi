package registry

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestExactVersion(t *testing.T) {
	for _, tc := range []struct {
		constraint string
		want       string
		exact      bool
	}{
		{"1.5.0-rc9", "1.5.0-rc9", true},
		{"=1.5.0", "1.5.0", true},
		{"^1.5.0", "", false},
		{"~1.5.0", "", false},
		{">=1.5.0", "", false},
		{"<2.0.0", "", false},
		{"*", "", false},
		{"", "", false},
	} {
		got, ok := ExactVersion(tc.constraint)
		assert.Equal(t, tc.exact, ok, tc.constraint)
		assert.Equal(t, tc.want, got, tc.constraint)
	}
}
