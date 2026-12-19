package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMarshalLanguages(t *testing.T) {
	tests := []struct {
		name  string
		langs []string
		want  string
	}{
		{"nil", nil, "[]"},
		{"empty", []string{}, "[]"},
		{"single", []string{"fr"}, `["fr"]`},
		{"multiple", []string{"fr", "de", "es"}, `["fr","de","es"]`},
		{"with-region", []string{"fr-FR", "pt-BR"}, `["fr-FR","pt-BR"]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, marshalLanguages(tt.langs))
		})
	}
}

func TestParseLanguages(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"empty-array", "[]", nil},
		{"spaced-empty-array", " [ ] ", nil},
		{"single", `["fr"]`, []string{"fr"}},
		{"multiple", `["fr","de"]`, []string{"fr", "de"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseLanguages(tt.in)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// A value that is not a JSON array of strings is an error, never the empty
// scope, because the empty scope reaches every language.
func TestParseLanguages_DamagedValueIsAnError(t *testing.T) {
	for _, in := range []string{"", "null", "not json", `{"a":1}`, `[1,2]`, `["fr"`} {
		got, err := parseLanguages(in)
		require.Error(t, err, "input %q", in)
		assert.Nil(t, got, "input %q", in)
	}
}

func TestLanguagesRoundtrip(t *testing.T) {
	// marshal then unmarshal should be identity for non-empty slices.
	cases := [][]string{
		{"fr"},
		{"fr", "de", "es"},
		{"en-US", "zh-Hant"},
	}
	for _, langs := range cases {
		got, err := parseLanguages(marshalLanguages(langs))
		require.NoError(t, err)
		assert.Equal(t, langs, got)
	}
}
