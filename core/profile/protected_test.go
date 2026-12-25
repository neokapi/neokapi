package profile

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestProtectedTerms(t *testing.T) {
	tests := []struct {
		name  string
		rules []TermRule
		want  []string
	}{
		{name: "no rules", rules: nil, want: nil},
		{
			name: "a marked rule and a self-replacing rule both count",
			rules: []TermRule{
				{Term: "Bowrain", DoNotTranslate: true},
				{Term: "Kapi", Replacement: "Kapi"},
				{Term: "utilize", Replacement: "use"},
			},
			want: []string{"Bowrain", "Kapi"},
		},
		{
			name: "a term named twice is listed once",
			rules: []TermRule{
				{Term: "Bowrain", DoNotTranslate: true},
				{Term: "Bowrain", Replacement: "Bowrain"},
			},
			want: []string{"Bowrain"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ProtectedTerms(tc.rules))
		})
	}
}
