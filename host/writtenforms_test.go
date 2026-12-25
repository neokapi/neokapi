package host

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/redaction/redactiontest"
	"github.com/neokapi/neokapi/kpz"
)

// formsFile is a JSON file with one text for each of forms, as plain text and as
// a JSON string of its own.
func formsFile(t *testing.T, forms []redactiontest.Form) (content string, texts map[string]string) {
	t.Helper()
	texts = map[string]string{}
	for i, f := range forms {
		texts[fmt.Sprintf("a%02d", i)] = f.Sentence()
		inner, err := json.Marshal(map[string]string{"t": f.Sentence()})
		require.NoError(t, err)
		texts[fmt.Sprintf("b%02d", i)] = string(inner)
	}
	data, err := json.MarshalIndent(texts, "", "  ")
	require.NoError(t, err)
	return string(data) + "\n", texts
}

// assertTranslated checks that the JSON file at path holds each of texts as it
// was, followed by ", traduit".
func assertTranslated(t *testing.T, path string, texts map[string]string) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var got map[string]string
	require.NoError(t, json.Unmarshal(data, &got))
	require.Len(t, got, len(texts))
	for key, text := range texts {
		assert.Equal(t, text+", traduit", got[key])
	}
}

// An extract shows a value in none of its forms, leaves out no text, and the
// merge gives back what the file writes.
func TestExtract_WithholdsAValueInEveryWrittenForm(t *testing.T) {
	content, texts := formsFile(t, redactiontest.Forms)
	for _, format := range []string{ExtractFormatXLIFF2, extractFormatPO} {
		t.Run(format, func(t *testing.T) {
			a, recipe, dir := extractProject(t, "a.json", "json", content)
			withhold(t, dir, redactiontest.Rules()...)
			path, extract, said := extractOnly(t, a, recipe, dir, format)
			assert.False(t, redactiontest.Shows(extract), extract)
			assert.Empty(t, said)
			require.NoError(t, os.WriteFile(path, []byte(translateWhatIsOwed(extract)), 0o644))
			mergeFile(t, a, recipe, path)
			assertTranslated(t, filepath.Join(dir, "fr", "a.json"), texts)
		})
	}
}

func TestExtractKpz_WithholdsAValueInEveryWrittenForm(t *testing.T) {
	t.Setenv("KAPI_KPZ_CACHE", t.TempDir())
	content, texts := formsFile(t, redactiontest.Forms)
	dir := t.TempDir()
	src, rules, work := filepath.Join(dir, "a.json"), filepath.Join(dir, "redact.yaml"), filepath.Join(dir, "work.kpz")
	require.NoError(t, os.WriteFile(src, []byte(content), 0o644))
	require.NoError(t, (&redaction.RulesFile{Rules: redactiontest.Rules()}).Save(rules))
	a := &App{SourceLang: "en", Quiet: true}
	a.InitRegistries()
	require.NoError(t, a.ExtractRedactedToKpz(t.Context(), []string{src}, work, "fr", "", true, rules))

	pkg, err := LoadWorkspace(work)
	require.NoError(t, err)
	require.Len(t, pkg.Source, 1)
	data, err := kpz.ReadAll(pkg.Source[0].Content)
	require.NoError(t, err)
	assert.False(t, redactiontest.Shows(string(data)), string(data))
	var redacted map[string]string
	require.NoError(t, json.Unmarshal(data, &redacted))
	for i, key := range sortedKeys(redacted) {
		payload, err := json.Marshal(blockstore.TargetOverlay{
			Runs: []model.Run{model.TextR(redacted[key] + ", traduit")}, Status: string(model.TargetStatusDraft), Source: blockstore.SourceStamp(redacted[key]),
		})
		require.NoError(t, err)
		pkg.Overlays = append(pkg.Overlays, kpz.OverlayDoc{
			Kind: blockstore.TargetOverlayKind("fr"), BlockHash: fmt.Sprintf("tu%d", i+1), Payload: payload, Source: kpz.SourceDir + "a.json",
		})
	}
	require.NoError(t, saveWorkspace(pkg, work))
	merged := filepath.Join(dir, "translated")
	require.NoError(t, a.MergeFromKpz(t.Context(), work, merged))
	assertTranslated(t, filepath.Join(merged, "a.json"), texts)
}

// A longer word that begins or ends as a name found only as words of its own is
// extracted as it is.
func TestExtract_LeavesALongerWord(t *testing.T) {
	content, texts := formsFile(t, redactiontest.Longer)
	for _, format := range []string{ExtractFormatXLIFF2, extractFormatPO} {
		t.Run(format, func(t *testing.T) {
			a, recipe, dir := extractProject(t, "a.json", "json", content)
			withhold(t, dir, redactiontest.Rules()...)
			path, extract, said := extractOnly(t, a, recipe, dir, format)
			assert.NotContains(t, extract, "REDACTED")
			assert.Empty(t, said)
			require.NoError(t, os.WriteFile(path, []byte(translateWhatIsOwed(extract)), 0o644))
			mergeFile(t, a, recipe, path)
			assertTranslated(t, filepath.Join(dir, "fr", "a.json"), texts)
		})
	}
	t.Run("kpz", func(t *testing.T) {
		work, err := adHocExtractUnder(t, "a.json", content, redactiontest.Rules()...)
		require.NoError(t, err)
		pkg, err := LoadWorkspace(work)
		require.NoError(t, err)
		require.Len(t, pkg.Source, 1)
		data, err := kpz.ReadAll(pkg.Source[0].Content)
		require.NoError(t, err)
		assert.Equal(t, content, string(data))
	})
}

// An extract runs no step that finds entities, so it refuses a policy that
// detects them.
func TestExtract_RefusesAPolicyThatDetectsEntities(t *testing.T) {
	for _, format := range []string{ExtractFormatXLIFF2, extractFormatPO} {
		t.Run(format, func(t *testing.T) {
			a, recipe, dir := extractProject(t, "a.json", "json", `{"a":"Ask Jane Quimby"}`)
			proj, err := project.Load(recipe)
			require.NoError(t, err)
			proj.Defaults.Redaction = &project.RedactionSpec{Enabled: true, Detectors: []string{"rules", "entities"}, Rules: "redact.yaml"}
			require.NoError(t, project.Save(recipe, proj))
			err = a.RunExtract(bilingualCommand(t, recipe, format))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "the redaction policy at defaults.redaction detects entities, which needs an entity-extract step that an extraction does not run")
			assert.NoDirExists(t, filepath.Join(dir, "out"))
		})
	}
}

// A page wraps its lines, quotes and breaks where it likes, and gets all of it
// back.
func TestExtractThenMerge_KeepsHowAPageWritesAValue(t *testing.T) {
	const page = "See Jane\nQuimby today\n\n> Ask Jane\n> Quimby first\n\nA Jane&nbsp;Quimby and Jane Quim&shy;by page\n\nCall Jane\\\nQuimby or Jane<br>Quimby now\n"
	a, recipe, dir := extractProject(t, "a.md", "markdown", page)
	withhold(t, dir, redactiontest.Rules()...)
	path, extract, said := extractOnly(t, a, recipe, dir, ExtractFormatXLIFF2)
	assert.False(t, redactiontest.Shows(anyTag.ReplaceAllString(extract, "")), extract)
	assert.Empty(t, said)
	require.NoError(t, os.WriteFile(path, []byte(translateWhatIsOwed(extract)), 0o644))
	mergeFile(t, a, recipe, path)
	merged, err := os.ReadFile(filepath.Join(dir, "fr", "a.md"))
	require.NoError(t, err)
	assert.Equal(t, page, strings.ReplaceAll(string(merged), ", traduit", ""))
}
