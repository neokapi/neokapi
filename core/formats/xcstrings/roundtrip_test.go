package xcstrings_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	xcstrings "github.com/neokapi/neokapi/core/formats/xcstrings"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readParts reads a fixture file and returns its parts.
func readParts(t *testing.T, path string) ([]*model.Part, []byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)

	r := xcstrings.NewReader()
	doc := &model.RawDocument{
		URI:          path,
		SourceLocale: "",
		Encoding:     "UTF-8",
		Reader:       ioNopCloser(data),
	}
	require.NoError(t, r.Open(t.Context(), doc))
	defer r.Close()
	parts := testutil.CollectParts(t, r.Read(t.Context()))
	return parts, data
}

// ioNopCloser wraps bytes in a ReadCloser.
func ioNopCloser(data []byte) *nopCloser {
	return &nopCloser{Reader: bytes.NewReader(data)}
}

type nopCloser struct{ *bytes.Reader }

func (nopCloser) Close() error { return nil }

// writeParts feeds parts through the writer (no locale set → preserve existing
// values) and returns the produced bytes.
func writeParts(t *testing.T, parts []*model.Part, locale model.LocaleID) []byte {
	t.Helper()
	w := xcstrings.NewWriter()
	var buf bytes.Buffer
	require.NoError(t, w.SetOutputWriter(&buf))
	if locale != "" {
		w.SetLocale(locale)
	}

	ch := make(chan *model.Part, len(parts))
	for _, p := range parts {
		ch <- p
	}
	close(ch)
	require.NoError(t, w.Write(t.Context(), ch))
	require.NoError(t, w.Close())
	return buf.Bytes()
}

func fixtures() []string {
	return []string{
		"simple.xcstrings",
		"plural.xcstrings",
		"device.xcstrings",
		"substitutions.xcstrings",
		"untranslated.xcstrings",
	}
}

// TestByteFaithfulRoundTrip verifies that reading then writing an unchanged
// catalog reproduces the original bytes exactly.
func TestByteFaithfulRoundTrip(t *testing.T) {
	for _, name := range fixtures() {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join("testdata", name)
			parts, original := readParts(t, path)
			out := writeParts(t, parts, "")
			assert.Equal(t, string(original), string(out),
				"round-trip must reproduce original bytes for %s", name)
		})
	}
}

// TestReaderImplementsInterface ensures the reader/writer satisfy the format
// interfaces.
func TestReaderImplementsInterface(t *testing.T) {
	var _ format.DataFormatReader = xcstrings.NewReader()
	var _ format.DataFormatWriter = xcstrings.NewWriter()
}

// TestSimpleModeling checks notes, state, locales, and placeholder handling.
func TestSimpleModeling(t *testing.T) {
	parts, _ := readParts(t, filepath.Join("testdata", "simple.xcstrings"))
	blocks := testutil.FilterBlocks(parts)

	// Cancel and Hello, each in German and French, and Settings in no language.
	require.Len(t, blocks, 3)

	byName := make(map[string]*model.Block)
	for _, b := range blocks {
		byName[b.Name] = b
	}

	require.NotNil(t, byName["Settings/en"])
	assert.Empty(t, byName["Settings/en"].TargetLocales())

	cancel := byName["Cancel/en"]
	require.NotNil(t, cancel)
	assert.Equal(t, "Cancel", model.RenderRunsWithData(cancel.SourceRuns()))
	assert.Equal(t, "Abbrechen", model.RenderRunsWithData(cancel.TargetRuns("de")))
	assert.Equal(t, "Annuler", model.RenderRunsWithData(cancel.TargetRuns("fr")))
	assert.Equal(t, []model.EditionKey{{Locale: "en"}, model.Variant("de"), model.Variant("fr")}, cancel.NativeEditions())
	assert.Equal(t, "translated", cancel.Properties["@xcstrings.state.de"])
	assert.NotContains(t, cancel.Properties, "state", "the file has no English value")
	notes := cancel.Notes()
	require.Len(t, notes, 1)
	note := notes[0]
	assert.Equal(t, "Button title to dismiss the sheet", note.Text)
	assert.Equal(t, "developer", note.From)

	// Placeholder %@ must be preserved as an inline code, not flattened text.
	hello := byName["Hello, %@!/en"]
	require.NotNil(t, hello)
	assert.Equal(t, "Bonjour, %@ !", model.RenderRunsWithData(hello.TargetRuns("fr")))
	// The %@ specifier should be a placeholder run in the source.
	hasPh := false
	for _, run := range hello.SourceRuns() {
		if run.Ph != nil {
			hasPh = true
			assert.Equal(t, "%@", run.Ph.Data)
		}
	}
	assert.True(t, hasPh, "expected a placeholder run for %%@")
	assert.Equal(t, "manual", hello.Properties["xcstrings.extractionState"])
}

// TestPluralModeling verifies plural-category leaves become distinct blocks.
func TestPluralModeling(t *testing.T) {
	parts, _ := readParts(t, filepath.Join("testdata", "plural.xcstrings"))
	blocks := testutil.FilterBlocks(parts)

	byName := make(map[string]*model.Block)
	for _, b := range blocks {
		byName[b.Name] = b
	}

	// English has one and other, Russian few and many too. A form English lacks
	// has the English text for the rest as its source.
	require.Len(t, blocks, 4)
	other := byName["%lld items selected/en/other"]
	require.NotNil(t, other)
	assert.Equal(t, "%lld items selected", model.RenderRunsWithData(other.SourceRuns()))
	assert.True(t, other.HasTarget("ru"))

	many := byName["%lld items selected/en/many"]
	require.NotNil(t, many)
	assert.Equal(t, "%lld items selected", model.RenderRunsWithData(many.SourceRuns()))
	assert.Equal(t, "Выбрано %lld элементов", model.RenderRunsWithData(many.TargetRuns("ru")))
	assert.Equal(t, "plural", many.Properties["xcstrings.kind"])
	assert.Equal(t, "many", many.Properties["xcstrings.category"])
}

// TestDeviceModeling verifies device-class variations.
func TestDeviceModeling(t *testing.T) {
	parts, _ := readParts(t, filepath.Join("testdata", "device.xcstrings"))
	blocks := testutil.FilterBlocks(parts)

	byName := make(map[string]*model.Block)
	for _, b := range blocks {
		byName[b.Name] = b
	}

	mac := byName["Tap to continue/en/mac"]
	require.NotNil(t, mac)
	assert.Equal(t, "Click to continue", mac.SourceText())
	assert.Equal(t, "Cliquez pour continuer", mac.TargetText("fr"))
	assert.Equal(t, "device", mac.Properties["xcstrings.kind"])
	assert.Equal(t, "mac", mac.Properties["xcstrings.category"])
	assert.False(t, byName["Tap to continue/en/appletv"].HasTarget("fr"))
}

// TestSubstitutionModeling verifies substitution plural leaves.
func TestSubstitutionModeling(t *testing.T) {
	parts, _ := readParts(t, filepath.Join("testdata", "substitutions.xcstrings"))
	blocks := testutil.FilterBlocks(parts)

	byName := make(map[string]*model.Block)
	for _, b := range blocks {
		byName[b.Name] = b
	}

	require.Len(t, blocks, 3) // the string, and one + other of photo_count
	whole := byName["%1$@ has %2$lld photos in %3$@/en"]
	require.NotNil(t, whole)
	assert.Equal(t, "%1$@ has %#@photo_count@ in %3$@", model.RenderRunsWithData(whole.SourceRuns()))
	one := byName["%1$@ has %2$lld photos in %3$@/en/photo_count/one"]
	require.NotNil(t, one)
	assert.Equal(t, "subPlural", one.Properties["xcstrings.kind"])
	assert.Equal(t, "photo_count", one.Properties["xcstrings.sub"])
	assert.Equal(t, "one", one.Properties["xcstrings.category"])
	assert.Equal(t, "%arg photo", model.RenderRunsWithData(one.SourceRuns()))
}

// TestUntranslatedModeling verifies empty localizations and new/needs_review
// states round-trip and are modeled.
func TestUntranslatedModeling(t *testing.T) {
	parts, original := readParts(t, filepath.Join("testdata", "untranslated.xcstrings"))
	blocks := testutil.FilterBlocks(parts)

	byName := make(map[string]*model.Block)
	for _, b := range blocks {
		byName[b.Name] = b
	}

	// Done has an empty Spanish value in state new, Welcome one to review.
	done := byName["Done/en"]
	require.NotNil(t, done)
	assert.Equal(t, "new", done.Properties["@xcstrings.state.es"])
	assert.False(t, done.HasTarget("es"))

	welcome := byName["Welcome to %@/en"]
	require.NotNil(t, welcome)
	assert.Equal(t, "needs_review", welcome.Properties["@xcstrings.state.es"])
	assert.Equal(t, "Bienvenido a %@", model.RenderRunsWithData(welcome.TargetRuns("es")))

	// No language has a value for "About". Its key is its text.
	about := byName["About/en"]
	require.NotNil(t, about)
	assert.Equal(t, "About", about.SourceText())
	assert.True(t, about.Translatable)

	out := writeParts(t, parts, "")
	assert.Equal(t, string(original), string(out))
}

// TestTranslationUpdate verifies that changing a target value rewrites only
// that value and leaves all other bytes intact.
func TestTranslationUpdate(t *testing.T) {
	parts, original := readParts(t, filepath.Join("testdata", "simple.xcstrings"))

	// Mutate the German translation of "Cancel".
	for _, p := range parts {
		if p.Type != model.PartBlock {
			continue
		}
		b := p.Resource.(*model.Block)
		if b.Name == "Cancel/en" {
			b.SetTargetText("de", "Abbruch")
		}
	}

	out := writeParts(t, parts, "de")
	assert.NotEqual(t, string(original), string(out))
	assert.Contains(t, string(out), "Abbruch")
	assert.NotContains(t, string(out), "Abbrechen")
	// French value untouched.
	assert.Contains(t, string(out), "Annuler")
	// The output must still parse.
	r := xcstrings.NewReader()
	require.NoError(t, r.Open(t.Context(), &model.RawDocument{
		URI: "out", Encoding: "UTF-8", Reader: ioNopCloser(out),
	}))
	defer r.Close()
	_ = testutil.CollectParts(t, r.Read(t.Context()))
}

// TestStateUpdate verifies that updating both value and state rewrites both.
func TestStateUpdate(t *testing.T) {
	parts, _ := readParts(t, filepath.Join("testdata", "untranslated.xcstrings"))
	for _, p := range parts {
		if p.Type != model.PartBlock {
			continue
		}
		b := p.Resource.(*model.Block)
		if b.Name == "Welcome to %@/en" {
			b.SetTargetText("es", "Le damos la bienvenida")
			b.Properties["@xcstrings.state.es"] = "translated"
		}
	}
	out := string(writeParts(t, parts, "es"))
	assert.Contains(t, out, "Le damos la bienvenida")
	assert.NotContains(t, out, "needs_review")
	assert.Equal(t, 1, strings.Count(out, `"state" : "translated"`))
}

// TestArgTokenSingleRun ensures %arg is treated as a single opaque placeholder
// rather than split into "%a" + "rg".
func TestArgTokenSingleRun(t *testing.T) {
	parts, _ := readParts(t, filepath.Join("testdata", "substitutions.xcstrings"))
	blocks := testutil.FilterBlocks(parts)
	phs := map[string][]string{}
	for _, b := range blocks {
		phs[b.Properties["xcstrings.category"]] = phOf(b.SourceRuns())
	}
	assert.Equal(t, []string{"%arg"}, phs["one"])
	assert.Equal(t, []string{"%1$@", "%#@photo_count@", "%3$@"}, phs[""])
}

// TestWriteFromScratch verifies that the writer can emit a valid catalog when
// no original document was read (synthetic pipeline). The output must be
// re-readable.
func TestWriteFromScratch(t *testing.T) {
	layer := &model.Layer{
		ID:     "doc1",
		Format: "xcstrings",
		Properties: map[string]string{
			"xcstrings.sourceLanguage": "en",
			"xcstrings.version":        "1.0",
		},
	}
	mkBlock := func(id, key, lang, value, state string, src model.LocaleID) *model.Block {
		b := model.NewBlock(id, value)
		b.SourceLocale = src
		// Mirror the property scheme the reader uses (see path.go).
		b.Properties["xcstrings.key"] = key
		b.Properties["xcstrings.lang"] = lang
		b.Properties["xcstrings.kind"] = "stringUnit"
		b.Properties["state"] = state
		if model.LocaleID(lang) != src {
			b.SetTargetText(model.LocaleID(lang), value)
		}
		return b
	}

	parts := []*model.Part{
		{Type: model.PartLayerStart, Resource: layer},
		{Type: model.PartBlock, Resource: mkBlock("tu1", "Hello", "fr", "Bonjour", "translated", "en")},
		{Type: model.PartLayerEnd, Resource: layer},
	}

	out := writeParts(t, parts, "fr")
	// Re-read.
	r := xcstrings.NewReader()
	require.NoError(t, r.Open(t.Context(), &model.RawDocument{
		URI: "out", Encoding: "UTF-8", Reader: ioNopCloser(out),
	}))
	defer r.Close()
	blocks := testutil.CollectBlocks(t, r.Read(t.Context()))
	require.Len(t, blocks, 1)
	assert.Equal(t, "Bonjour", model.RenderRunsWithData(blocks[0].TargetRuns("fr")))
	assert.Contains(t, string(out), `"version" : "1.0"`)
	assert.Contains(t, string(out), `"sourceLanguage" : "en"`)
}
