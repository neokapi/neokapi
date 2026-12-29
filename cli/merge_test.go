package cli

import (
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/host"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mergeProjectFixture builds a project with a JSON source + locale target
// template suitable for the extract→merge round-trip.
func mergeProjectFixture(t *testing.T, dir string) string {
	t.Helper()
	recipe := filepath.Join(dir, "app.kapi")
	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "MergeTest",
		Defaults: project.Defaults{
			SourceLanguage:  "en-US",
			TargetLanguages: []model.LocaleID{"fr-FR"},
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

// runMergeCmd drives the merge command with the given flags and returns
// combined stdout/stderr.
func runMergeCmd(t *testing.T, recipe string, flags ...string) (string, error) {
	t.Helper()
	a := newExtractApp(t)
	cmd := NewMergeCmd(a, MergeCmdOptions{})
	args := append([]string{"--project", recipe}, flags...)
	cmd.SetArgs(args)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.Execute()
	return out.String(), err
}

// editXLIFFTarget edits the first <segment> in an XLIFF 2 file to include
// <target>translation</target> (inserted after <source>), simulating a
// translator's return. The kapi extract writer does not emit an empty
// <target>; each block's target is populated by the translator.
func editXLIFFTarget(t *testing.T, path, translation string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	s := string(raw)

	// If a <target> already exists, replace its inner text.
	if open := strings.Index(s, "<target>"); open != -1 {
		close := strings.Index(s[open:], "</target>")
		require.GreaterOrEqual(t, close, 0)
		close += open
		updated := s[:open] + "<target>" + translation + s[close:]
		require.NoError(t, os.WriteFile(path, []byte(updated), 0o644))
		return
	}

	// Otherwise insert a <target> right after the first </source>.
	idx := strings.Index(s, "</source>")
	require.GreaterOrEqual(t, idx, 0, "no </source> found; input was:\n%s", s)
	insertAt := idx + len("</source>")
	updated := s[:insertAt] + "<target>" + translation + "</target>" + s[insertAt:]
	require.NoError(t, os.WriteFile(path, []byte(updated), 0o644))

	// Sanity: still parses as XML.
	var v any
	require.NoError(t, xml.Unmarshal([]byte(updated), &v))
}

func TestMerge_RoundTripAppliesTranslatorTarget(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := mergeProjectFixture(t, real)
	writeJSONSource(t, real, "src/locales/en/app.json", `{"greeting":"Hello"}`)

	// Extract.
	out, err := runExtractCmd(t, recipe)
	require.NoError(t, err, "extract stdout: %s", out)

	// Edit the XLIFF to simulate a translator's return.
	entries, err := os.ReadDir(filepath.Join(real, "out"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	xliffPath := filepath.Join(real, "out", entries[0].Name())
	editXLIFFTarget(t, xliffPath, "Bonjour")

	// Merge.
	mergeOut, err := runMergeCmd(t, recipe, "-i", xliffPath, "--no-memory-update")
	require.NoError(t, err, "merge stdout: %s", mergeOut)

	// The translated output should land at src/locales/fr-FR/app.json
	// per the recipe's Target template.
	mergedPath := filepath.Join(real, "src", "locales", "fr-FR", "app.json")
	data, err := os.ReadFile(mergedPath)
	require.NoError(t, err, "expected merged file at %s", mergedPath)
	assert.Contains(t, string(data), "Bonjour")
}

func TestMerge_MultipleInputsInOnePass(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := filepath.Join(real, "app.kapi")
	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "MultiInput",
		Defaults: project.Defaults{
			SourceLanguage:  "en-US",
			TargetLanguages: []model.LocaleID{"fr-FR", "de-DE"},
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
	require.NoError(t, os.MkdirAll(filepath.Join(real, project.StateDirName), 0o755))
	writeJSONSource(t, real, "src/locales/en/app.json", `{"k":"Hello"}`)

	// Extract to both fr and de.
	_, err = runExtractCmd(t, recipe)
	require.NoError(t, err)

	// Edit both xliffs.
	outDir := filepath.Join(real, "out")
	entries, err := os.ReadDir(outDir)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	var frFile, deFile string
	for _, e := range entries {
		if strings.Contains(e.Name(), "fr-FR") {
			frFile = filepath.Join(outDir, e.Name())
		}
		if strings.Contains(e.Name(), "de-DE") {
			deFile = filepath.Join(outDir, e.Name())
		}
	}
	require.NotEmpty(t, frFile)
	require.NotEmpty(t, deFile)
	editXLIFFTarget(t, frFile, "Bonjour")
	editXLIFFTarget(t, deFile, "Hallo")

	// Merge both in one invocation.
	out, err := runMergeCmd(t, recipe, "-i", frFile, "-i", deFile, "--no-memory-update")
	require.NoError(t, err, "merge stdout: %s", out)

	frContent, err := os.ReadFile(filepath.Join(real, "src", "locales", "fr-FR", "app.json"))
	require.NoError(t, err)
	assert.Contains(t, string(frContent), "Bonjour")
	deContent, err := os.ReadFile(filepath.Join(real, "src", "locales", "de-DE", "app.json"))
	require.NoError(t, err)
	assert.Contains(t, string(deContent), "Hallo")
}

func TestMerge_StaleSourceIsSkippedNotApplied(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := mergeProjectFixture(t, real)
	writeJSONSource(t, real, "src/locales/en/app.json", `{"k":"Hello"}`)

	_, err = runExtractCmd(t, recipe)
	require.NoError(t, err)

	entries, err := os.ReadDir(filepath.Join(real, "out"))
	require.NoError(t, err)
	xliffPath := filepath.Join(real, "out", entries[0].Name())
	editXLIFFTarget(t, xliffPath, "Bonjour")

	// Modify the source AFTER extract so the block's source text differs
	// from the XLIFF's <source>. This is the per-block stale case.
	writeJSONSource(t, real, "src/locales/en/app.json", `{"k":"Hello world"}`)

	out, err := runMergeCmd(t, recipe, "-i", xliffPath, "--no-memory-update")
	require.NoError(t, err, "merge stdout: %s", out)
	assert.Contains(t, out, "stale=1")

	// No fr-FR output should have been written (we only had 1 block).
	_, err = os.Stat(filepath.Join(real, "src", "locales", "fr-FR", "app.json"))
	// File may exist (writer emits structure from skeleton) but target
	// text should not contain "Bonjour".
	if err == nil {
		data, _ := os.ReadFile(filepath.Join(real, "src", "locales", "fr-FR", "app.json"))
		assert.NotContains(t, string(data), "Bonjour")
	}
}

func TestMerge_ConflictPolicyExistingWins(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	recipe := filepath.Join(real, "app.kapi")
	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "ExistingWins",
		Defaults: project.Defaults{
			SourceLanguage:  "en-US",
			TargetLanguages: []model.LocaleID{"fr-FR"},
			Merge:           project.MergeDefaults{ConflictPolicy: project.ConflictPolicyExistingWins},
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
	require.NoError(t, os.MkdirAll(filepath.Join(real, project.StateDirName), 0o755))
	writeJSONSource(t, real, "src/locales/en/app.json", `{"k":"Hello"}`)

	// Extract.
	_, err = runExtractCmd(t, recipe)
	require.NoError(t, err)

	// Pre-existing translated output that merge must NOT overwrite.
	existingPath := filepath.Join(real, "src", "locales", "fr-FR", "app.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(existingPath), 0o755))
	require.NoError(t, os.WriteFile(existingPath, []byte(`{"k":"Déjà traduit"}`), 0o644))

	// Translator returns "Bonjour".
	entries, err := os.ReadDir(filepath.Join(real, "out"))
	require.NoError(t, err)
	xliffPath := filepath.Join(real, "out", entries[0].Name())
	editXLIFFTarget(t, xliffPath, "Bonjour")

	// The unit was extracted when the project held no French for it, and the
	// French written since wins under existing-wins: the returned target is
	// skipped and the file keeps what it holds.
	out, err := runMergeCmd(t, recipe, "-i", xliffPath, "--no-memory-update")
	require.NoError(t, err, "merge stdout: %s", out)
	assert.Contains(t, out, "existing-wins")
	assert.Contains(t, out, "applied=0 stale=0 skipped=1")
	data, err := os.ReadFile(existingPath)
	require.NoError(t, err)
	assert.Equal(t, `{"k":"Déjà traduit"}`, string(data))
}

// TestMerge_SourceEditedAfterExtractIsStaleWithoutTheManifest pins that a
// returned file carries what each unit was extracted against: a unit whose
// source changed since is reported stale and left out, the other units land,
// and none of it needs the extraction manifest, which is deleted here.
func TestMerge_SourceEditedAfterExtractIsStaleWithoutTheManifest(t *testing.T) {
	for _, tc := range []struct {
		format    string
		translate func(t *testing.T, path string)
	}{
		{format: "xliff2", translate: func(t *testing.T, path string) {
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			s := strings.Replace(string(raw), "<source>Hello</source>", "<source>Hello</source><target>Bonjour</target>", 1)
			s = strings.Replace(s, "<source>Goodbye</source>", "<source>Goodbye</source><target>Au revoir</target>", 1)
			require.NoError(t, os.WriteFile(path, []byte(s), 0o644))
		}},
		{format: "po", translate: func(t *testing.T, path string) {
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			s := strings.Replace(string(raw), "msgid \"Hello\"\nmsgstr \"\"", "msgid \"Hello\"\nmsgstr \"Bonjour\"", 1)
			s = strings.Replace(s, "msgid \"Goodbye\"\nmsgstr \"\"", "msgid \"Goodbye\"\nmsgstr \"Au revoir\"", 1)
			require.NoError(t, os.WriteFile(path, []byte(s), 0o644))
		}},
	} {
		t.Run(tc.format, func(t *testing.T) {
			real, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			recipe := mergeProjectFixture(t, real)
			writeJSONSource(t, real, "src/locales/en/app.json", `{"a":"Hello","b":"Goodbye"}`)
			_, err = runExtractCmd(t, recipe, "--format", tc.format)
			require.NoError(t, err)
			entries, err := os.ReadDir(filepath.Join(real, "out"))
			require.NoError(t, err)
			require.Len(t, entries, 1)
			returned := filepath.Join(real, "out", entries[0].Name())
			tc.translate(t, returned)

			layout, err := project.LayoutFor(recipe)
			require.NoError(t, err)
			require.NoError(t, os.RemoveAll(project.ExtractionsRoot(layout)), "the extraction manifest is lost")
			writeJSONSource(t, real, "src/locales/en/app.json", `{"a":"Hello there","b":"Goodbye"}`)

			out, err := runMergeCmd(t, recipe, "-i", returned, "--no-memory-update")
			require.NoError(t, err, "merge stdout: %s", out)
			assert.Contains(t, out, "applied=1 stale=1 skipped=0")
			data, err := os.ReadFile(filepath.Join(real, "src", "locales", "fr-FR", "app.json"))
			require.NoError(t, err)
			assert.Equal(t, `{"a":"Hello there","b":"Au revoir"}`, string(data))
		})
	}
}

// TestMerge_APOFileWhoseHeaderAnotherToolRewrote pins how merge settles the
// language of a returned PO file whose Language header an editor rewrote: a
// spelling of a target language merges into that language as the recipe
// spells it, a header naming another language gives way to the extraction
// that wrote the file, and with no such extraction the merge is refused.
func TestMerge_APOFileWhoseHeaderAnotherToolRewrote(t *testing.T) {
	for _, tc := range []struct {
		name, header string
		lostManifest bool
		refused      string
	}{
		{name: "another spelling of the target language", header: "fr_FR"},
		{name: "another language, with the extraction that wrote it", header: "de"},
		{name: "another language, with no extraction", header: "de", lostManifest: true, refused: "none of the project's target languages (fr-FR)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			real, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			recipe := mergeProjectFixture(t, real)
			writeJSONSource(t, real, "src/locales/en/app.json", `{"a":"Hello"}`)
			_, err = runExtractCmd(t, recipe, "--format", "po")
			require.NoError(t, err)
			returned := filepath.Join(real, "out", "src-locales-en-app.json.en-US-to-fr-FR.po")
			raw, err := os.ReadFile(returned)
			require.NoError(t, err)
			s := strings.Replace(string(raw), `"Language: fr-FR\n"`, `"Language: `+tc.header+`\n"`, 1)
			s = strings.Replace(s, "msgid \"Hello\"\nmsgstr \"\"", "msgid \"Hello\"\nmsgstr \"Bonjour\"", 1)
			require.NoError(t, os.WriteFile(returned, []byte(s), 0o644))
			if tc.lostManifest {
				layout, err := project.LayoutFor(recipe)
				require.NoError(t, err)
				require.NoError(t, os.RemoveAll(project.ExtractionsRoot(layout)))
			}

			// A file that fails is reported on the process's stderr.
			r, w, err := os.Pipe()
			require.NoError(t, err)
			stderr := os.Stderr
			os.Stderr = w
			out, err := runMergeCmd(t, recipe, "-i", returned, "--no-memory-update")
			os.Stderr = stderr
			require.NoError(t, w.Close())
			reported, rerr := io.ReadAll(r)
			require.NoError(t, rerr)
			if tc.refused != "" {
				require.Error(t, err)
				assert.Contains(t, string(reported), tc.refused)
				assert.NoDirExists(t, filepath.Join(real, "src", "locales", "de"))
				return
			}
			require.NoError(t, err, "merge stdout: %s", out)
			data, err := os.ReadFile(filepath.Join(real, "src", "locales", "fr-FR", "app.json"))
			require.NoError(t, err)
			assert.Equal(t, `{"a":"Bonjour"}`, string(data))
		})
	}
}

// TestMerge_EachTargetLanguagesUnitsLandOnTheirOwnBlocks pins that every
// target language's units carry the IDs and the source revisions of the
// blocks they translate. An HTML reader numbers an attribute's block after its
// paragraph only while it captures the page's skeleton, which extract does
// for the first target language alone; the German return translated here is
// the second. Each unit lands in its own block or is refused, and none lands
// in another block.
func TestMerge_EachTargetLanguagesUnitsLandOnTheirOwnBlocks(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	recipe := filepath.Join(real, "kapi.yaml")
	require.NoError(t, project.Save(recipe, &project.KapiProject{
		Version: project.CurrentVersion, Name: "HTMLMerge",
		Defaults:    project.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr", "de"}},
		Collections: []project.Collection{{Path: "site/en/*.html", Target: "site/{lang}/*.html"}},
	}))
	const page = "<html><body>\n<p>First paragraph with <a href=\"/x\" title=\"Link title\">a link</a> inside.</p>\n" +
		"<p><img src=\"a.png\" alt=\"An image\"> Second paragraph.</p>\n<p>Third paragraph.</p>\n</body></html>\n"
	writeJSONSource(t, real, "site/en/index.html", page)
	_, err = runExtractCmd(t, recipe)
	require.NoError(t, err)

	unitsOf := func(name string) map[string]string {
		raw, err := os.ReadFile(filepath.Join(real, "out", name))
		require.NoError(t, err)
		units := map[string]string{}
		for _, m := range regexp.MustCompile(`(?s)<unit id="([^"]+)">.*?<source>(.*?)</source>`).FindAllStringSubmatch(string(raw), -1) {
			units[m[1]] = m[2]
		}
		return units
	}
	assert.Equal(t, unitsOf("site-en-index.html.en-to-fr.xliff"), unitsOf("site-en-index.html.en-to-de.xliff"),
		"each unit carries the same block in every target language")

	returned := filepath.Join(real, "out", "site-en-index.html.en-to-de.xliff")
	raw, err := os.ReadFile(returned)
	require.NoError(t, err)
	translated := regexp.MustCompile(`(?s)<source>(.*?)</source>`).ReplaceAllString(string(raw), "<source>$1</source><target>DE $1</target>")
	require.NoError(t, os.WriteFile(returned, []byte(translated), 0o644))
	out, err := runMergeCmd(t, recipe, "-i", returned, "--no-memory-update")
	require.NoError(t, err, "merge stdout: %s", out)

	data, err := os.ReadFile(filepath.Join(real, "site", "de", "index.html"))
	require.NoError(t, err)
	got := string(data)
	assert.Contains(t, got, `<a href="/x" title="DE Link title">a link</a>`, "the link's title lands in the link, which stays")
	assert.Contains(t, got, `<img src="a.png" alt="DE An image">`, "the image's text lands in the image, which stays")
	assert.Contains(t, got, `<p>DE Third paragraph.</p>`)
	assert.Equal(t, 5, strings.Count(got, "<p>")+strings.Count(got, "<a ")+strings.Count(got, "<img "), "no element is replaced by another block's text:\n%s", got)
}

// A file argument that merge does not read is a usage error with the command
// that reads it. Without the error merge writes the stored translations and exits
// with 0, and the returned file is ignored.
func TestMerge_RejectsAFileItDoesNotRead(t *testing.T) {
	recipe := mergeProjectFixture(t, t.TempDir())
	run := "kapi merge -p " + termtext.ShellArg(recipe)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"a returned file without -i", []string{"returned.xliff"}, run + " -i returned.xliff"},
		{"a second file after -i", []string{"-i", "a.xliff", "b.xliff"}, run + " -i a.xliff -i b.xliff"},
		{"a file name with a space", []string{"from Oslo.po"}, run + " -i " + termtext.ShellArg("from Oslo.po")},
		{"two .kpz files", []string{"a.kpz", "b.kpz"}, run + " a.kpz"},
		{"a .kpz file beside -i", []string{"work.kpz", "-i", "a.xliff"}, run + " work.kpz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runMergeCmd(t, recipe, tc.args...)
			require.Error(t, err)
			assert.Equal(t, ExitUsage, host.ExitCode(nil, err))
			assert.Contains(t, err.Error(), "nothing is merged")
			assert.True(t, strings.HasSuffix(err.Error(), "Run "+tc.want), err.Error())
		})
	}
}
