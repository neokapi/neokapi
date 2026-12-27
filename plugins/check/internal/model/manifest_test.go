package model

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type manifestModel struct {
	ID, Version, Purpose, License string
	Default                       bool
	Credits                       []struct{ Role, Name, License, URL string }
	Files                         []struct{ Path, URL, SHA256 string }
}

func manifestModels(t *testing.T) []manifestModel {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "manifest.json"))
	require.NoError(t, err)
	var m struct{ Models []manifestModel }
	require.NoError(t, json.Unmarshal(data, &m))
	return m.Models
}

// Every model of the registry is in the manifest, with the same version, the
// same files and the same default.
func TestTheManifestHasTheModelsOfTheRegistry(t *testing.T) {
	models := manifestModels(t)
	require.Len(t, models, len(Registry))
	for i, spec := range Registry {
		m := models[i]
		assert.Equal(t, spec.Name, m.ID)
		assert.Equal(t, spec.Version, m.Version, spec.Name)
		assert.Equal(t, spec.Default, m.Default, spec.Name)
		want := spec.Files
		if len(want) == 0 {
			want = []string{onnxFile, tokenizerFile}
		}
		var files []string
		for _, f := range m.Files {
			files = append(files, f.Path)
		}
		assert.ElementsMatch(t, want, files, spec.Name)
	}
}

// Every model has a license and the credit of the model itself, and the parser
// also has those of its base model and its training data.
func TestTheManifestCreditsTheModels(t *testing.T) {
	for _, m := range manifestModels(t) {
		assert.NotEmpty(t, m.License, m.ID)
		roles := map[string]int{}
		for _, c := range m.Credits {
			assert.NotEmpty(t, c.License, c.Name)
			assert.NotEmpty(t, c.URL, c.Name)
			roles[c.Role]++
		}
		assert.Equal(t, 1, roles["model"], m.ID)
		if m.Purpose == "grammar" {
			assert.Positive(t, roles["base_model"])
			assert.Positive(t, roles["training_data"])
		}
	}
}

func TestPullCommand(t *testing.T) {
	assert.Equal(t, "kapi models pull check", Registry[0].PullCommand())
	assert.Equal(t, "kapi models pull check/kniv-v8-small-en", Registry[1].PullCommand())
	_, err := ResolveInDir("kniv-v8-small-en", t.TempDir())
	require.ErrorContains(t, err, "run `kapi models pull check/kniv-v8-small-en`")
}
