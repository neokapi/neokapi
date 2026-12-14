package tools

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// parityVector is one case of testdata/placeholder-parity.json, the vectors
// packages/i18n-react's compile test reads as well, so the check kapi runs and
// the compile a build runs agree on whether a translation may ship.
type parityVector struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Target string `json:"target"`
	Sound  bool   `json:"sound"`
}

func TestPlaceholderParityVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/placeholder-parity.json")
	require.NoError(t, err)
	var file struct {
		Vectors []parityVector `json:"vectors"`
	}
	require.NoError(t, json.Unmarshal(raw, &file))
	require.NotEmpty(t, file.Vectors)

	for _, v := range file.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			problems := PlaceholderParityProblems("nb", v.Source, v.Target)
			findings := runPlaceholder(t, v.Source, v.Target, true)
			if v.Sound {
				assert.Empty(t, problems)
				assert.Empty(t, findings)
			} else {
				assert.NotEmpty(t, problems)
				assert.NotEmpty(t, findings)
			}
		})
	}
}

// A made plural is read as carrying only the argument it opens on: what the
// check reports for one that lost something else names that, and nothing the
// plural itself brought.
func TestPlaceholderParity_MadePluralNamesWhatItLost(t *testing.T) {
	tests := []struct {
		name   string
		source string
		target string
		want   []string
	}{
		{
			name:   "another placeholder dropped",
			source: "{count} files for {user}",
			target: "{count, plural, one {# fil} other {# filer}}",
			want:   []string{"Placeholder {user} is missing from the nb target (source 1×, target 0×)"},
		},
		{
			name:   "an argument invented in a branch",
			source: "{count} files",
			target: "{count, plural, one {# fil} other {# filer av {total}}}",
			want:   []string{"Placeholder {total} appears in the nb target but not the source"},
		},
		{
			name:   "a picker on an argument the source never had",
			source: "{count} files",
			target: "{total, plural, other {{count} filer}}",
			want: []string{
				"Placeholder {count} is missing from the nb target (source 1×, target 0×)",
				"Placeholder {total, plural} appears in the nb target but not the source",
			},
		},
		{
			name:   "a # in a select made on the argument",
			source: "{role} view",
			target: "{role, select, admin {# Adminvisning} other {Gjestevisning}}",
			want:   []string{"Placeholder # appears in the nb target but not the source"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, PlaceholderParityProblems("nb", tt.source, tt.target))
		})
	}
}
