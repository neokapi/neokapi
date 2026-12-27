package manifest

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// base returns a minimal valid manifest the model-section tests extend.
func base() *Manifest {
	return &Manifest{ManifestVersion: "1", Plugin: "llm", Version: "0.1.1", Binary: "kapi-llm"}
}

const goodSHA = "2d8c8a2bcc30e8ded7f636967c2a58a346116583356dd933720b005fc88079c4"

func validModel() ModelAsset {
	return ModelAsset{
		ID:      "gemma-4-e2b",
		Version: "1",
		Default: true,
		License: "Gemma",
		Files: []ModelFile{
			{Path: "decoder_model_merged_q4.onnx", URL: "https://h/resolve/abc123/onnx/decoder_model_merged_q4.onnx", SHA256: goodSHA, Size: 647599},
			{Path: "tokenizer.json", URL: "https://h/resolve/abc123/tokenizer.json", SHA256: goodSHA},
		},
	}
}

func TestModelsValidate_OK(t *testing.T) {
	m := base()
	m.Models = []ModelAsset{validModel()}
	require.NoError(t, m.Validate())
}

func TestModelsValidate_Errors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(a *ModelAsset)
		substr string
	}{
		{"missing id", func(a *ModelAsset) { a.ID = "" }, "id is required"},
		{"bad id", func(a *ModelAsset) { a.ID = "Gemma_BAD" }, "invalid id"},
		{"missing version", func(a *ModelAsset) { a.Version = "" }, "version is required"},
		{"no files", func(a *ModelAsset) { a.Files = nil }, "at least one file"},
		{"file no path", func(a *ModelAsset) { a.Files[0].Path = "" }, "path is required"},
		{"file dir path", func(a *ModelAsset) { a.Files[0].Path = "onnx/x.onnx" }, "bare basename"},
		{"file backslash path", func(a *ModelAsset) { a.Files[0].Path = "onnx\\x.onnx" }, "bare basename"},
		{"file no url", func(a *ModelAsset) { a.Files[0].URL = "" }, "url is required"},
		{"file no sha", func(a *ModelAsset) { a.Files[0].SHA256 = "" }, "sha256 is required"},
		{"file short sha", func(a *ModelAsset) { a.Files[0].SHA256 = "abc" }, "sha256 is required"},
		{"dup file path", func(a *ModelAsset) { a.Files[1].Path = a.Files[0].Path }, "duplicate file path"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := base()
			a := validModel()
			tc.mutate(&a)
			m.Models = []ModelAsset{a}
			err := m.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.substr)
		})
	}
}

func TestModelsValidate_Bundled(t *testing.T) {
	m := base()
	// Bundled files ship in the tarball, so they need only a path — no url/sha.
	m.Models = []ModelAsset{{
		ID: "ppocrv5", Version: "1", Bundled: true,
		Files: []ModelFile{{Path: "det.onnx"}, {Path: "rec.onnx"}},
	}}
	require.NoError(t, m.Validate())

	// The same path-only files without Bundled must fail (pins are required).
	m.Models[0].Bundled = false
	require.Error(t, m.Validate())
}

func TestModelsValidate_DuplicateIDAndMultiDefault(t *testing.T) {
	m := base()
	a, b := validModel(), validModel()
	m.Models = []ModelAsset{a, b}
	require.ErrorContains(t, m.Validate(), "duplicate model id")

	b.ID = "gemma-4-e4b" // distinct id, but both default
	m.Models = []ModelAsset{a, b}
	require.ErrorContains(t, m.Validate(), "at most one model may be marked default")
}

func TestDefaultModelAndLookup(t *testing.T) {
	m := base()
	// No models → no default.
	_, ok := m.DefaultModel()
	assert.False(t, ok)

	// Single undeclared-default model is unambiguously the default.
	single := validModel()
	single.Default = false
	m.Models = []ModelAsset{single}
	got, ok := m.DefaultModel()
	require.True(t, ok)
	assert.Equal(t, "gemma-4-e2b", got.ID)

	// Explicit default among several wins.
	a := validModel()
	a.Default = false
	a.ID = "small"
	b := validModel()
	b.Default = true
	b.ID = "big"
	m.Models = []ModelAsset{a, b}
	got, ok = m.DefaultModel()
	require.True(t, ok)
	assert.Equal(t, "big", got.ID)

	byID, ok := m.Model("small")
	require.True(t, ok)
	assert.Equal(t, "small", byID.ID)
	_, ok = m.Model("nope")
	assert.False(t, ok)
}

// A models section parses end-to-end through Parse (JSON → validated Manifest).
func TestParseWithModels(t *testing.T) {
	raw := `{
      "manifest_version": "1",
      "plugin": "llm",
      "version": "0.1.1",
      "binary": "kapi-llm",
      "models": [{
        "id": "gemma-4-e2b",
        "version": "1",
        "default": true,
        "license": "Gemma",
        "files": [
          {"path": "decoder.onnx", "url": "https://h/resolve/abc/decoder.onnx", "sha256": "` + goodSHA + `", "size": 10}
        ]
      }]
    }`
	m, err := Parse([]byte(raw))
	require.NoError(t, err)
	require.Len(t, m.Models, 1)
	assert.True(t, strings.HasPrefix(m.Models[0].Files[0].URL, "https://"))
	d, ok := m.DefaultModel()
	require.True(t, ok)
	assert.Equal(t, "gemma-4-e2b", d.ID)
}

func TestModelCredits(t *testing.T) {
	model := func(credits string) string {
		return `{"manifest_version":"1","plugin":"check","version":"1","binary":"kapi-check","models":[
			{"id":"other","version":"1","files":[{"path":"a","url":"https://example.com/a","sha256":"` + strings.Repeat("a", 64) + `"}]},
			{"id":"parser","version":"2","purpose":"grammar","license":"Apache-2.0","credits":` + credits + `,
			 "files":[{"path":"a","url":"https://example.com/a","sha256":"` + strings.Repeat("a", 64) + `"}]}]}`
	}
	m, err := Parse([]byte(model(`[{"role":"model","name":"Parser","license":"Apache-2.0"},
		{"role":"training_data","name":"Treebank","author":"A university","license":"CC BY-SA 4.0","url":"https://example.com"}]`)))
	require.NoError(t, err)
	asset, ok := m.ModelFor("grammar")
	require.True(t, ok)
	assert.Equal(t, "parser", asset.ID)
	assert.Equal(t, ModelCredit{Role: CreditTrainingData, Name: "Treebank", Author: "A university", License: "CC BY-SA 4.0", URL: "https://example.com"}, asset.Credits[1])
	_, ok = m.ModelFor("voice")
	assert.False(t, ok)

	for credits, want := range map[string]string{
		`[{"role":"author","name":"Parser","license":"MIT"}]`: `role "author" is not model, base_model, training_data or tokenizer`,
		`[{"role":"model","name":"Parser"}]`:                  "name and license are required",
		`[{"role":"model","license":"MIT"}]`:                  "name and license are required",
	} {
		_, err := Parse([]byte(model(credits)))
		require.ErrorContains(t, err, want)
	}
}
