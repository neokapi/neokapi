package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/formats/xliff2"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/kpz"
	"github.com/neokapi/neokapi/memory"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	_ "github.com/neokapi/neokapi/core/formats" // register JSON etc.
)

// newExtractApp builds a fresh App with registries populated, as the
// extract command depends on the format registry.
func newExtractApp(t *testing.T) *App {
	t.Helper()
	a := &App{}
	a.InitRegistries()
	return a
}

// writeJSONSource writes a single-key JSON source file and returns both
// absolute and relative paths.
func writeJSONSource(t *testing.T, projectDir, rel string, content string) string {
	t.Helper()
	abs := filepath.Join(projectDir, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
	require.NoError(t, os.WriteFile(abs, []byte(content), 0o644))
	return abs
}

// extractProjectFixture builds a minimal `.kapi` project at `dir` with one
// JSON content pattern and two target locales. Returns the absolute path
// to the recipe file.
func extractProjectFixture(t *testing.T, dir string, targetLanguages []model.LocaleID) string {
	t.Helper()
	recipe := filepath.Join(dir, "app.kapi")
	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "ExtractTest",
		Defaults: project.Defaults{
			SourceLanguage:  "en-US",
			TargetLanguages: targetLanguages,
		},
		Collections: []project.Collection{
			{
				Path:   "src/locales/en/*.json",
				Format: &project.FormatSpec{Name: "json"},
				Target: "src/locales/{lang}/*.json",
			},
		},
	}
	require.NoError(t, project.Save(recipe, proj))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, project.StateDirName), 0o755))
	return recipe
}

// runExtractCmd invokes `kapi extract` with the given flags on a fresh
// cobra command. Stdout is captured and returned.
func runExtractCmd(t *testing.T, recipe string, flags ...string) (string, error) {
	t.Helper()
	a := newExtractApp(t)
	cmd := NewExtractCmd(a, ExtractCmdOptions{})
	// No PersistentPreRun/PostRun is applied by the test harness — we
	// short-circuit by invoking RunExtract directly via Execute.
	args := append([]string{"--project", recipe}, flags...)
	cmd.SetArgs(args)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.Execute()
	return out.String(), err
}

// Two sources that differ in their extension alone have a file each, in every
// format extract writes, and each comes back into its own translation.
func TestExtract_SourcesWithTheSameStem(t *testing.T) {
	for format, ext := range map[string]string{"xliff2": "xliff", "po": "po", "kpz": "kpz"} {
		t.Run(format, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			recipe := filepath.Join(root, "kapi.yaml")
			require.NoError(t, project.Save(recipe, &project.KapiProject{
				Version: project.CurrentVersion, Name: "Guide",
				Defaults: project.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
				Collections: []project.Collection{
					{Path: "en/*.md", Target: "{lang}/*.md"},
					{Path: "en/*.json", Target: "{lang}/*.json"},
				},
			}))
			writeJSONSource(t, root, "en/one.md", "# Open every day\n")
			writeJSONSource(t, root, "en/one.json", `{"title": "Rent a bike"}`)

			_, err = runExtractCmd(t, recipe, "--format", format)
			require.NoError(t, err)
			entries, err := os.ReadDir(filepath.Join(root, "out"))
			require.NoError(t, err)
			names := make([]string, len(entries))
			for i, e := range entries {
				names[i] = e.Name()
			}
			assert.Equal(t, []string{"en-one.json.en-to-fr." + ext, "en-one.md.en-to-fr." + ext}, names)
			if format == "kpz" {
				return
			}

			said := map[string]string{"Open every day": "Ouvert tous les jours", "Rent a bike": "Louez un vélo"}
			for _, name := range names {
				path := filepath.Join(root, "out", name)
				raw, err := os.ReadFile(path)
				require.NoError(t, err)
				s := string(raw)
				for en, fr := range said {
					s = strings.Replace(s, "msgid \""+en+"\"\nmsgstr \"\"", "msgid \""+en+"\"\nmsgstr \""+fr+"\"", 1)
					s = strings.Replace(s, "<source>"+en+"</source>", "<source>"+en+"</source><target>"+fr+"</target>", 1)
				}
				require.NotEqual(t, string(raw), s, "no text in %s", name)
				require.NoError(t, os.WriteFile(path, []byte(s), 0o644))
			}
			out, err := runMergeCmd(t, recipe, "-i", filepath.Join(root, "out"), "--no-memory-update")
			require.NoError(t, err, out)
			for name, want := range map[string]string{"one.md": "# Ouvert tous les jours\n", "one.json": `{"title": "Louez un vélo"}`} {
				got, err := os.ReadFile(filepath.Join(root, "fr", name))
				require.NoError(t, err)
				assert.Equal(t, want, string(got))
			}
		})
	}
}

// docs/a.md and docs-a.md would have one output, so neither is written.
func TestExtract_RefusesSourcesThatShareAnOutput(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	recipe := filepath.Join(root, "kapi.yaml")
	require.NoError(t, project.Save(recipe, &project.KapiProject{
		Version: project.CurrentVersion, Name: "Guide",
		Defaults:    project.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []project.Collection{{Path: "**/*.md", Target: "{lang}/**/*.md"}},
	}))
	writeJSONSource(t, root, "docs/a.md", "# One\n")
	writeJSONSource(t, root, "docs-a.md", "# Two\n")
	for _, format := range []string{"xliff2", "po", "kpz"} {
		_, err = runExtractCmd(t, recipe, "--format", format)
		require.ErrorContains(t, err, "docs/a.md and docs-a.md would both be written to a file named docs-a.md")
		assert.NoDirExists(t, filepath.Join(root, "out"))
	}

	for pattern, dir := range map[string]string{"docs/a.md": "one", "docs-a.md": "two"} {
		_, err = runExtractCmd(t, recipe, "--pattern", pattern, "--out-dir", filepath.Join(root, dir))
		require.NoError(t, err)
		assert.FileExists(t, filepath.Join(root, dir, "docs-a.md.en-to-fr.xliff"))
	}
}

func TestExtract_MultiTargetWritesOneOutputPerPair(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := extractProjectFixture(t, real, []model.LocaleID{"fr-FR", "de-DE"})
	writeJSONSource(t, real, "src/locales/en/messages.json",
		`{"greeting": "Hello, world.", "farewell": "Goodbye."}`)

	out, err := runExtractCmd(t, recipe)
	require.NoError(t, err, "stdout/stderr: %s", out)

	outDir := filepath.Join(real, "out")
	entries, err := os.ReadDir(outDir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	// Two target locales → two bilingual files (one source).
	require.Len(t, names, 2, "expected 2 output files, got %v", names)
	assert.Contains(t, strings.Join(names, " "), "en-US-to-fr-FR.xliff")
	assert.Contains(t, strings.Join(names, " "), "en-US-to-de-DE.xliff")

	// Manifest is written under .kapi/work/cache/extractions/<batch-id>/.
	extractionsRoot := project.LayoutAt(real).ExtractionsDir()
	batches, err := os.ReadDir(extractionsRoot)
	require.NoError(t, err)
	require.Len(t, batches, 1)
	batchID := batches[0].Name()
	manifest, err := project.LoadExtractionManifest(project.Layout{
		Root: real, RecipePath: recipe, StateDir: filepath.Join(real, project.StateDirName),
	}, batchID)
	require.NoError(t, err)
	assert.Equal(t, "kapi-extraction", manifest.Kind)
	assert.Equal(t, batchID, manifest.BatchID)
	assert.Len(t, manifest.Pairs, 2)
	// Every pair has a source → output entry for the one source file.
	for _, pair := range manifest.Pairs {
		require.Len(t, pair.Files, 1)
		assert.Equal(t, "src/locales/en/messages.json", pair.Files[0].Source)
		assert.NotEmpty(t, pair.Files[0].SourceHash)
	}
}

// TestExtractMergeKpzInterchangeRoundTrip exercises the bilingual interchange
// profile (AD-025 §7): `kapi extract --format kpz` writes a
// kind=kapi-interchange package with content memory-pre-filled target overlays + skeleton,
// and `kapi merge <file.kpz>` hydrates those targets and writes translated
// output.
func TestExtractMergeKpzInterchangeRoundTrip(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := extractProjectFixture(t, real, []model.LocaleID{"fr-FR"})
	writeJSONSource(t, real, "src/locales/en/messages.json",
		`{"greeting": "Hello, world."}`)

	// content memory with an exact match for the source text so extract
	// pre-fills a target: the project's own, written through the projector.
	ea := newExtractApp(t)
	t.Cleanup(ea.Shutdown)
	writer, err := ea.Projector(t.Context(), real)
	require.NoError(t, err)
	require.NoError(t, writer.Memory().Add(t.Context(), memory.Entry{
		ID:          "tm-greeting",
		HintSrcLang: "en-US",
		Variants: map[model.LocaleID][]model.Run{
			"en-US": {{Text: &model.TextRun{Text: "Hello, world."}}},
			"fr-FR": {{Text: &model.TextRun{Text: "Bonjour le monde."}}},
		},
	}))

	// Extract --format kpz.
	ecmd := NewExtractCmd(ea, ExtractCmdOptions{})
	var eout bytes.Buffer
	ecmd.SetOut(&eout)
	ecmd.SetErr(&eout)
	ecmd.SetArgs([]string{"--project", recipe, "--format", "kpz"})
	require.NoError(t, ecmd.Execute(), "extract output: %s", eout.String())

	kpzPath := filepath.Join(real, "out", "src-locales-en-messages.json.en-US-to-fr-FR.kpz")
	data, err := os.ReadFile(kpzPath)
	require.NoError(t, err, "extract did not write the interchange .kpz")
	pkg, err := kpz.Unmarshal(data)
	require.NoError(t, err)
	assert.Equal(t, kpz.KindInterchange, pkg.Kind)
	require.NotNil(t, pkg.InterchangeTask)
	assert.Equal(t, "fr-FR", pkg.InterchangeTask.TargetLocale)
	require.NotEmpty(t, pkg.Skeletons, "interchange package must carry a skeleton")
	require.NotEmpty(t, pkg.Overlays, "interchange package must carry content memory-prefilled target overlays")
	rev, ok := pkg.InterchangeTask.Revisions[pkg.Overlays[0].BlockHash]
	require.True(t, ok, "the task records what each unit was extracted against: %+v", pkg.InterchangeTask.Revisions)
	assert.Equal(t, model.AbsentRevision, rev.IfMatch)
	assert.Equal(t, model.RunsRevision(model.EditionKey{Locale: "en-US"}, []model.Run{{Text: &model.TextRun{Text: "Hello, world."}}}), rev.Basis)

	// Merge the interchange .kpz back.
	ma := newExtractApp(t)
	t.Cleanup(ma.Shutdown)
	mcmd := NewMergeCmd(ma, MergeCmdOptions{})
	var mout bytes.Buffer
	mcmd.SetOut(&mout)
	mcmd.SetErr(&mout)
	mcmd.SetArgs([]string{"--project", recipe, kpzPath})
	require.NoError(t, mcmd.Execute(), "merge output: %s", mout.String())
	assert.Contains(t, mout.String(), "applied=1")
	assert.Contains(t, mout.String(), "memory_new=")
	assert.NotContains(t, mout.String(), "tm_", "the content memory is named memory in the report")

	// The merged target file is the translation the recipe's target names,
	// and carries the translated text.
	mergedPath := filepath.Join(real, "src", "locales", "fr-FR", "messages.json")
	merged, err := os.ReadFile(mergedPath)
	require.NoError(t, err, "merge did not write the translated output")
	assert.Contains(t, string(merged), "Bonjour le monde.")

	// A package merged again after its source moved is stale: the task's
	// basis no longer names the source.
	writeJSONSource(t, real, "src/locales/en/messages.json", `{"greeting": "Hello, everyone."}`)
	again := NewMergeCmd(ma, MergeCmdOptions{})
	mout.Reset()
	again.SetOut(&mout)
	again.SetErr(&mout)
	again.SetArgs([]string{"--project", recipe, kpzPath})
	require.NoError(t, again.Execute(), "merge output: %s", mout.String())
	assert.Contains(t, mout.String(), "applied=0 stale=1")
}

func TestExtract_TargetLangFlagSubsetsRecipe(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := extractProjectFixture(t, real, []model.LocaleID{"fr-FR", "de-DE", "es-ES"})
	writeJSONSource(t, real, "src/locales/en/app.json", `{"k": "Hello"}`)

	out, err := runExtractCmd(t, recipe, "--target-lang", "fr-FR,de-DE")
	require.NoError(t, err, "stdout: %s", out)

	outDir := filepath.Join(real, "out")
	entries, err := os.ReadDir(outDir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	require.Len(t, names, 2, "expected 2 output files, got %v", names)
	for _, n := range names {
		assert.NotContains(t, n, "es-ES")
	}
}

func TestExtract_StampsBatchIDAndSourceHashInXLIFFFile(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := extractProjectFixture(t, real, []model.LocaleID{"fr-FR"})
	sourcePath := writeJSONSource(t, real, "src/locales/en/app.json", `{"k":"Hello"}`)

	_, err = runExtractCmd(t, recipe)
	require.NoError(t, err)

	// Find the output xliff file.
	entries, err := os.ReadDir(filepath.Join(real, "out"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	outBytes, err := os.ReadFile(filepath.Join(real, "out", entries[0].Name()))
	require.NoError(t, err)
	s := string(outBytes)

	assert.Contains(t, s, `category="kapi"`)
	assert.Contains(t, s, `id="batch-id"`)
	assert.Contains(t, s, `id="source-file"`)
	assert.Contains(t, s, `id="source-hash"`)

	hashExpected, err := project.HashFile(sourcePath)
	require.NoError(t, err)
	assert.Contains(t, s, hashExpected)
}

// TestExtract_StampsEachUnitWithItsRevisions pins the two revisions every unit
// of a bilingual file carries: the revision of its translation as the project
// holds it (absent where it holds none) and the revision of its source, in
// XLIFF as the unit's metadata and in PO as the entry's comments.
func TestExtract_StampsEachUnitWithItsRevisions(t *testing.T) {
	text := func(s string) []model.Run { return []model.Run{{Text: &model.TextRun{Text: s}}} }
	basisHello := model.RunsRevision(model.EditionKey{Locale: "en-US"}, text("Hello"))
	basisBye := model.RunsRevision(model.EditionKey{Locale: "en-US"}, text("Goodbye"))
	ifMatchHello := model.RunsRevision(model.EditionKey{Locale: "fr-FR"}, text("Bonjour"))

	setup := func(t *testing.T) (string, string) {
		real, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		recipe := extractProjectFixture(t, real, []model.LocaleID{"fr-FR"})
		writeJSONSource(t, real, "src/locales/en/app.json", `{"a":"Hello","b":"Goodbye"}`)
		writeJSONSource(t, real, "src/locales/fr-FR/app.json", `{"a":"Bonjour"}`)
		return real, recipe
	}

	t.Run("xliff", func(t *testing.T) {
		real, recipe := setup(t)
		_, err := runExtractCmd(t, recipe)
		require.NoError(t, err)
		entries, err := os.ReadDir(filepath.Join(real, "out"))
		require.NoError(t, err)
		require.Len(t, entries, 1)
		f, err := os.Open(filepath.Join(real, "out", entries[0].Name()))
		require.NoError(t, err)
		defer f.Close()
		r := xliff2.NewReader()
		require.NoError(t, r.Open(t.Context(), &model.RawDocument{Reader: f, FormatID: "xliff2"}))
		defer r.Close()
		got := map[string][2]string{}
		for res := range r.Read(t.Context()) {
			require.NoError(t, res.Error)
			if b, ok := res.Part.Resource.(*model.Block); ok {
				got[b.SourceText()] = [2]string{
					b.Properties[xliff2.UnitMetaKey(xliff2.FileNoteCategoryKapi, xliff2.UnitMetaIfMatch)],
					b.Properties[xliff2.UnitMetaKey(xliff2.FileNoteCategoryKapi, xliff2.UnitMetaBasis)],
				}
			}
		}
		assert.Equal(t, [2]string{ifMatchHello, basisHello}, got["Hello"])
		assert.Equal(t, [2]string{model.AbsentRevision, basisBye}, got["Goodbye"])
	})

	t.Run("po", func(t *testing.T) {
		real, recipe := setup(t)
		_, err := runExtractCmd(t, recipe, "--format", "po")
		require.NoError(t, err)
		entries, err := os.ReadDir(filepath.Join(real, "out"))
		require.NoError(t, err)
		require.Len(t, entries, 1)
		po, err := ReadPOForMerge(filepath.Join(real, "out", entries[0].Name()))
		require.NoError(t, err)
		assert.Equal(t, "fr-FR", po.Language)
		got := map[string][2]string{}
		for _, e := range po.Blocks {
			got[e.MsgID] = [2]string{e.IfMatch, e.Basis}
		}
		assert.Equal(t, [2]string{ifMatchHello, basisHello}, got["Hello"])
		assert.Equal(t, [2]string{model.AbsentRevision, basisBye}, got["Goodbye"])
	})
}

func TestExtract_MemoryExactPrefillFillsTarget(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := extractProjectFixture(t, real, []model.LocaleID{"fr-FR"})
	writeJSONSource(t, real, "src/locales/en/app.json", `{"k":"Hello"}`)

	// Seed the project content memory with an exact match.
	seedProjectMemory(t, real, memory.Entry{
		ID: "e1",
		Variants: map[model.LocaleID][]model.Run{
			"en-US": {{Text: &model.TextRun{Text: "Hello"}}},
			"fr-FR": {{Text: &model.TextRun{Text: "Bonjour"}}},
		},
	})

	_, err = runExtractCmd(t, recipe)
	require.NoError(t, err)

	entries, err := os.ReadDir(filepath.Join(real, "out"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	outBytes, err := os.ReadFile(filepath.Join(real, "out", entries[0].Name()))
	require.NoError(t, err)
	// Target should be pre-filled with the exact match.
	assert.Contains(t, string(outBytes), "Bonjour")
}

func TestExtract_NoMemorySkipsPrefill(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := extractProjectFixture(t, real, []model.LocaleID{"fr-FR"})
	writeJSONSource(t, real, "src/locales/en/app.json", `{"k":"Hello"}`)

	// Seed content memory with a would-be match.
	seedProjectMemory(t, real, memory.Entry{
		ID: "e1",
		Variants: map[model.LocaleID][]model.Run{
			"en-US": {{Text: &model.TextRun{Text: "Hello"}}},
			"fr-FR": {{Text: &model.TextRun{Text: "Bonjour"}}},
		},
	})

	_, err = runExtractCmd(t, recipe, "--no-memory")
	require.NoError(t, err)

	entries, err := os.ReadDir(filepath.Join(real, "out"))
	require.NoError(t, err)
	outBytes, err := os.ReadFile(filepath.Join(real, "out", entries[0].Name()))
	require.NoError(t, err)
	assert.NotContains(t, string(outBytes), "Bonjour")
}

func TestExtract_NoSourceFilesIsAClearError(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := extractProjectFixture(t, real, []model.LocaleID{"fr-FR"})
	// Intentionally no source files written.

	_, err = runExtractCmd(t, recipe)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no source files matched")
}

func TestExtract_OnlyFiltersByCollectionName(t *testing.T) {
	// Build a recipe with two named collections; --only picks one.
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := filepath.Join(real, "app.kapi")
	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "Two",
		Defaults: project.Defaults{
			SourceLanguage:  "en-US",
			TargetLanguages: []model.LocaleID{"fr-FR"},
		},
		Collections: []project.Collection{
			{
				Name: "web",
				Content: []project.ContentItem{
					{Path: "web/*.json", Format: &project.FormatSpec{Name: "json"}},
				},
			},
			{
				Name: "mobile",
				Content: []project.ContentItem{
					{Path: "mobile/*.json", Format: &project.FormatSpec{Name: "json"}},
				},
			},
		},
	}
	require.NoError(t, project.Save(recipe, proj))
	require.NoError(t, os.MkdirAll(filepath.Join(real, project.StateDirName), 0o755))
	writeJSONSource(t, real, "web/a.json", `{"k":"A"}`)
	writeJSONSource(t, real, "mobile/b.json", `{"k":"B"}`)

	_, err = runExtractCmd(t, recipe, "--only", "mobile")
	require.NoError(t, err)

	entries, err := os.ReadDir(filepath.Join(real, "out"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Contains(t, entries[0].Name(), "mobile")
	assert.NotContains(t, entries[0].Name(), "web")
}

// shim to keep imports stable
var (
	_ = cobra.Command{}
	_ = registry.FormatID("")
	_ = xliff2.FileNote{}
)

// Segmentation overlay — AD-017 / issue #417.

func TestExtract_SegmentationSplitsSourceIntoMultipleSegments(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)

	recipe := filepath.Join(real, "app.kapi")
	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "SegmentationOn",
		Defaults: project.Defaults{
			SourceLanguage:  "en-US",
			TargetLanguages: []model.LocaleID{"fr-FR"},
			Segmentation:    project.SegmentationDefaults{Source: true},
		},
		Collections: []project.Collection{
			{
				Path:   "src/locales/en/*.json",
				Format: &project.FormatSpec{Name: "json"},
			},
		},
	}
	require.NoError(t, project.Save(recipe, proj))
	require.NoError(t, os.MkdirAll(filepath.Join(real, project.StateDirName), 0o755))
	writeJSONSource(t, real, "src/locales/en/app.json",
		`{"k": "This is a sentence. Here is another one."}`)

	_, err = runExtractCmd(t, recipe)
	require.NoError(t, err)

	entries, err := os.ReadDir(filepath.Join(real, "out"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	out, err := os.ReadFile(filepath.Join(real, "out", entries[0].Name()))
	require.NoError(t, err)

	// With segmentation on, the unit should carry multiple <segment>
	// children instead of a single one.
	content := string(out)
	count := strings.Count(content, "<segment ")
	assert.GreaterOrEqual(t, count, 2, "expected multiple segments when segmentation.source=true, got %d in:\n%s", count, content)
}

func TestExtract_IncrementalReuse(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := extractProjectFixture(t, real, []model.LocaleID{"nb"})

	srcDir := filepath.Join(real, "src", "locales", "en")
	require.NoError(t, os.MkdirAll(srcDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "a.json"), []byte(`{"x":"Hello"}`), 0o644))
	outDir := filepath.Join(real, "out")

	// First extract: nothing to reuse.
	out1, err := runExtractCmd(t, recipe, "--out-dir", outDir)
	require.NoError(t, err, out1)
	assert.NotContains(t, out1, "since the last extract")

	// Second extract, source unchanged: reuse it (no re-parse).
	out2, err := runExtractCmd(t, recipe, "--out-dir", outDir)
	require.NoError(t, err, out2)
	assert.Contains(t, out2, "1 of them did not change since the last extract.", "an unchanged source is reused")

	// Change the source: it must re-extract (not reuse a stale result).
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "a.json"), []byte(`{"x":"Hello","y":"World"}`), 0o644))
	out3, err := runExtractCmd(t, recipe, "--out-dir", outDir)
	require.NoError(t, err, out3)
	assert.NotContains(t, out3, "since the last extract", "a changed source re-extracts")

	// Unchanged again: reuse the new (3-key) result — content-addressed, so it
	// must not pick the stale 1-key batch from the same test second.
	out4, err := runExtractCmd(t, recipe, "--out-dir", outDir)
	require.NoError(t, err, out4)
	assert.Contains(t, out4, "1 of them did not change since the last extract.")

	// --force bypasses reuse.
	out5, err := runExtractCmd(t, recipe, "--out-dir", outDir, "--force")
	require.NoError(t, err, out5)
	assert.NotContains(t, out5, "since the last extract")
}

// seedProjectMemory puts entries into the PROJECT's own content memory, which
// extract pre-fills from. It lives in the workspace, one database per project,
// so it is reached through an App rather than opened from the checkout.
func seedProjectMemory(t *testing.T, root string, entries ...memory.Entry) {
	t.Helper()
	withProjectStore(t, root, func(db *projectdb.DB) {
		for _, e := range entries {
			require.NoError(t, db.Memory().Add(t.Context(), e))
		}
	})
}
