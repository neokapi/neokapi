package project

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/model"
)

func TestKapiProject_FrozenLanguages(t *testing.T) {
	parse := func(t *testing.T, defaults string) (KapiProject, error) {
		t.Helper()
		var p KapiProject
		require.NoError(t, yaml.Unmarshal([]byte("version: v1\ndefaults:\n"+defaults), &p))
		return p, p.Validate()
	}

	_, err := parse(t, "  source_language: en\n  target_languages: [qpa]\n  frozen_languages: [nb, de-DE, nb]\n")
	require.Error(t, err, "a language listed twice is refused")
	assert.Contains(t, err.Error(), "listed twice")

	p, err := parse(t, "  source_language: en\n  target_languages: [qpa]\n  frozen_languages: [nb, de-de]\n")
	require.NoError(t, err)
	assert.Equal(t, []model.LocaleID{"de-DE", "nb"}, p.Defaults.ResolvedFrozenLanguages())
	assert.Empty(t, p.Defaults.Extras, "frozen_languages is a known key")

	_, err = parse(t, "  source_language: en\n  target_languages: [qpa, nb]\n  frozen_languages: [nb]\n")
	require.Error(t, err, "a language is a target or frozen, not both")
	assert.Contains(t, err.Error(), "defaults.frozen_languages: nb")

	_, err = parse(t, "  source_language: en\n  frozen_languages: [en]\n")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "source language")
}
