package host

import (
	"bytes"
	"encoding/json"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/memory"
)

// extractProject is a project with one source file under a rule that withholds
// "Project Nightfall".
func extractProject(t *testing.T, name, format, content string) (a *App, recipe, dir string) {
	t.Helper()
	a, recipe, dir = vaultProject(t)
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "src")))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "src"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", name), []byte(content), 0o644))
	withhold(t, dir, redaction.Rule{Term: "Project Nightfall", Category: "Name", Flags: []string{redaction.FlagIgnoreCase}})
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Collections = []project.Collection{{
		Path: "src/" + name, Format: &project.FormatSpec{Name: format}, Target: "{lang}/" + name,
	}}
	require.NoError(t, project.Save(recipe, proj))
	return a, recipe, dir
}

// withhold writes the project's rules file.
func withhold(t *testing.T, dir string, rules ...redaction.Rule) {
	t.Helper()
	require.NoError(t, (&redaction.RulesFile{Rules: rules}).Save(filepath.Join(dir, "redact.yaml")))
}

// warningsOf returns what run writes on standard error.
func warningsOf(t *testing.T, run func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	was := os.Stderr
	os.Stderr = w
	said := make(chan string)
	go func() {
		data, _ := io.ReadAll(r)
		said <- string(data)
	}()
	func() {
		defer func() { os.Stderr = was; w.Close() }()
		run()
	}()
	return <-said
}

// extractOnly runs the extract and returns the one file it wrote, and what it
// said.
func extractOnly(t *testing.T, a *App, recipe, dir, format string) (path, content, said string) {
	t.Helper()
	var files []string
	said = warningsOf(t, func() { files = extractBilingual(t, a, recipe, dir, format) })
	require.Len(t, files, 1, said)
	data, err := os.ReadFile(files[0])
	require.NoError(t, err)
	return files[0], string(data), said
}

var anyTag = regexp.MustCompile(`<[^>]*>`)

// assertHoldsNoNightfall searches every byte of an extract, as it is written
// and with its escapes and its markup read, for either word of the name.
func assertHoldsNoNightfall(t *testing.T, content string) {
	t.Helper()
	unescaped := html.UnescapeString(html.UnescapeString(content))
	for _, s := range []string{content, unescaped, anyTag.ReplaceAllString(unescaped, ""), strings.ReplaceAll(content, "\"\n\"", "")} {
		assert.NotContains(t, strings.ToLower(s), "nightfall")
	}
	assert.Contains(t, content, "stays", "the texts beside it are extracted")
}

// xliffWith is an XLIFF 1.2 file whose first unit holds source, target and more.
func xliffWith(source, target, more string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="app" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="1"><source>` + source + `</source><target>` + target + `</target>` + more + `</trans-unit>
      <trans-unit id="2"><source>This one stays</source></trans-unit>
    </body>
  </file>
</xliff>
`
}

// poWith is a PO file with entry and one other entry.
func poWith(entry string) string {
	return "msgid \"\"\nmsgstr \"\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n\"Language: fr\\n\"\n\n" +
		entry + "\n\nmsgid \"This one stays\"\nmsgstr \"\"\n"
}

func TestExtract_HoldsNoWithheldValue(t *testing.T) {
	for name, tc := range map[string]struct {
		file, format, content string
		// left says that the text has to be left out: the extract cannot show
		// it without the value.
		left bool
	}{
		"in a text":                {file: "a.json", format: "json", content: `{"a": "Project Nightfall ships", "b": "This one stays"}`},
		"in a key":                 {file: "a.json", format: "json", content: `{"project_nightfall": "It ships", "b": "This one stays"}`},
		"with emphasis marks":      {file: "a.json", format: "json", content: `{"a": "Project **Nightfall** ships", "b": "This one stays"}`, left: true},
		"with tags in the text":    {file: "a.json", format: "json", content: `{"a": "Project <b>Nightfall</b> ships", "b": "This one stays"}`, left: true},
		"as character references":  {file: "a.json", format: "json", content: `{"a": "Project &#78;ightfall ships", "b": "This one stays"}`, left: true},
		"across a tag":             {file: "a.html", format: "html", content: `<p>Project <b>Nightfall</b> ships</p><p>This one stays</p>`},
		"in a title of a link":     {file: "a.html", format: "html", content: `<p>See <a href="/x" title="Project Nightfall">the plan</a></p><p>This one stays</p>`},
		"in the address of a link": {file: "a.html", format: "html", content: `<p>See <a href="/project-nightfall">the plan</a></p><p>This one stays</p>`},
		"in Markdown":              {file: "a.md", format: "markdown", content: "# Project Nightfall\n\nThis one stays.\n\nProject *Nightfall* ships, see [the plan](https://example.com/x \"Project Nightfall\").\n\n![Project Nightfall](x.png)\n"},
		"in a translation":         {file: "a.xlf", format: "xliff", content: xliffWith("It ships", "Project Nightfall arrive", "")},
		"in a note":                {file: "a.xlf", format: "xliff", content: xliffWith("It ships", "", "<note>Say Project Nightfall</note>")},
		"in an earlier wording":    {file: "a.xlf", format: "xliff", content: xliffWith("It ships", "Il arrive", "<alt-trans><source>Project Nightfall ships</source><target>Project Nightfall arrive</target></alt-trans>")},
		"in a PO comment":          {file: "fr.po", format: "po", content: poWith("#. About Project Nightfall\n#: src/project_nightfall.c:12\nmsgid \"It ships\"\nmsgstr \"\"")},
		"in a PO context":          {file: "fr.po", format: "po", content: poWith("msgctxt \"project nightfall\"\nmsgid \"It ships\"\nmsgstr \"\"")},
		"in a PO entry":            {file: "fr.po", format: "po", content: poWith("msgid \"Project Nightfall ships\"\nmsgstr \"Project Nightfall arrive\"")},
	} {
		for _, format := range []string{ExtractFormatXLIFF2, extractFormatPO} {
			t.Run(name+"/"+format, func(t *testing.T) {
				a, recipe, dir := extractProject(t, tc.file, tc.format, tc.content)
				_, content, said := extractOnly(t, a, recipe, dir, format)
				assertHoldsNoNightfall(t, content)
				assert.NotContains(t, strings.ToLower(said), "nightfall")
				if tc.left {
					assert.Contains(t, said, "src/"+tc.file+" → fr: left out 1 of its texts (by number: 1)")
				}
			})
		}
	}
}

// The translation of a redacted text comes back whole: a value a tag splits, a
// value the translation held before, and two values in another order. A text the
// extract left out keeps what the file says.
func TestExtractThenMerge_RestoresEveryWithheldValue(t *testing.T) {
	both := []string{ExtractFormatXLIFF2, extractFormatPO}
	// A PO entry holds no inline codes, so a merge has none to put back.
	withCodes := []string{ExtractFormatXLIFF2}
	for name, tc := range map[string]struct {
		file, format, content string
		as                    []string
		// merged is what the file kapi merge writes holds.
		merged []string
	}{
		"across a tag": {
			file: "a.html", format: "html", as: withCodes,
			content: `<p>Project <b>Nightfall</b> ships</p><p>This one stays</p>`,
			merged:  []string{"<p>Project <b>Nightfall</b> ships, traduit</p>"},
		},
		"in Markdown": {
			file: "a.md", format: "markdown", as: withCodes,
			content: "# Project Nightfall\n\nProject *Nightfall* ships, see [the plan](https://example.com/x \"Project Nightfall\")\n\nThis one stays\n",
			merged:  []string{"# Project Nightfall, traduit", `Project *Nightfall* ships, see [the plan](https://example.com/x "Project Nightfall")`},
		},
		"in a translation": {
			file: "a.xlf", format: "xliff", as: both,
			content: xliffWith("It ships", "Project Nightfall arrive", ""),
			merged:  []string{"<source>It ships</source>", "Project Nightfall arrive</target>"},
		},
		"two values in another order": {
			file: "a.xlf", format: "xliff", as: both,
			content: xliffWith("Project Nightfall and Project Daybreak", "Project Daybreak et Project Nightfall", ""),
			merged:  []string{"<source>Project Nightfall and Project Daybreak</source>", "Project Daybreak et Project Nightfall</target>"},
		},
		"left out": {
			file: "a.json", format: "json", as: both,
			content: `{"a": "Project **Nightfall** ships", "b": "This one stays"}`,
			merged:  []string{`"Project **Nightfall** ships"`, `"This one stays, traduit"`},
		},
	} {
		for _, format := range tc.as {
			t.Run(name+"/"+format, func(t *testing.T) {
				a, recipe, dir := extractProject(t, tc.file, tc.format, tc.content)
				withhold(t, dir,
					redaction.Rule{Term: "Project Nightfall", Category: "Name"},
					redaction.Rule{Term: "Project Daybreak", Category: "Name"})
				path, content, _ := extractOnly(t, a, recipe, dir, format)
				assertHoldsNoNightfall(t, content)
				require.NoError(t, os.WriteFile(path, []byte(translateWhatIsOwed(content)), 0o644))
				mergeFile(t, a, recipe, path)

				merged, err := os.ReadFile(filepath.Join(dir, "fr", tc.file))
				require.NoError(t, err)
				for _, want := range tc.merged {
					assert.Contains(t, string(merged), want)
				}
				assert.NotContains(t, string(merged), "REDACTED")
			})
		}
	}
}

var (
	xliffOwedRe = regexp.MustCompile(`<source>([^\n]*)</source>(\s*</segment>)`)
	poOwedRe    = regexp.MustCompile(`(?m)^msgid "([^"\n]+)"\nmsgstr ""$`)
)

// translateWhatIsOwed gives every unit with no translation its own text and
// ", traduit", and leaves the translations the extract holds.
func translateWhatIsOwed(content string) string {
	content = xliffOwedRe.ReplaceAllString(content, "<source>$1</source><target>$1, traduit</target>$2")
	return poOwedRe.ReplaceAllString(content, "msgid \"$1\"\nmsgstr \"$1, traduit\"")
}

// One visible token stands for one value in the text and in its translation,
// whichever of them names it first: a PO entry shows the token alone.
func TestExtract_OneTokenStandsForOneValueInBothLanguages(t *testing.T) {
	a, recipe, dir := extractProject(t, "a.xlf", "xliff",
		xliffWith("Project Nightfall and Project Daybreak", "Project Daybreak et Project Nightfall", ""))
	withhold(t, dir,
		redaction.Rule{Term: "Project Nightfall", Category: "Name"},
		redaction.Rule{Term: "Project Daybreak", Category: "Name"})
	_, content, _ := extractOnly(t, a, recipe, dir, extractFormatPO)
	assert.Contains(t, content, `msgid "[REDACTED:Name]#1 and [REDACTED:Name]#2"`)
	assert.Contains(t, content, `msgstr "[REDACTED:Name]#2 et [REDACTED:Name]#1"`)
}

// A rule added after an extract reaches the next one, though no source file
// changed.
func TestExtract_AChangedRuleWritesTheExtractAgain(t *testing.T) {
	a, recipe, dir := extractProject(t, "a.json", "json", `{"a": "Project Nightfall ships", "b": "This one stays"}`)
	withhold(t, dir, redaction.Rule{Term: "Project Daybreak", Category: "Name"})
	_, content, _ := extractOnly(t, a, recipe, dir, ExtractFormatXLIFF2)
	assert.Contains(t, content, "Project Nightfall")

	withhold(t, dir, redaction.Rule{Term: "Project Nightfall", Category: "Name"})
	_, content, _ = extractOnly(t, a, recipe, dir, ExtractFormatXLIFF2)
	assertHoldsNoNightfall(t, content)
	_, again, _ := extractOnly(t, a, recipe, dir, ExtractFormatXLIFF2)
	assert.Equal(t, content, again, "with nothing changed the earlier extract is used again")
}

// The person who sends the files has to know what is missing from them, on every
// run: also when the extract is one an earlier run wrote.
func TestExtract_NamesTheTextsItLeftOutWhenItReusesAnExtract(t *testing.T) {
	a, recipe, dir := extractProject(t, "a.json", "json", `{"a": "Project **Nightfall** ships", "b": "This one stays"}`)
	const left = "src/a.json → fr: left out 1 of its texts (by number: 1)"
	run := func() (res output.ExtractOutput, said string) {
		cmd := extractCommand(t, recipe)
		cmd.Flags().Bool("json", true, "")
		var out bytes.Buffer
		cmd.SetOut(&out)
		said = warningsOf(t, func() { require.NoError(t, a.RunExtract(cmd)) })
		require.NoError(t, json.Unmarshal(out.Bytes(), &res), out.String())
		return res, said
	}
	want := []output.ExtractLeftOut{{File: "src/a.json", TargetLocale: "fr", Texts: []int{1}}}

	first, said := run()
	assert.Contains(t, said, left)
	assert.Equal(t, want, first.LeftOut)
	assert.Zero(t, first.Reused)

	again, said := run()
	assert.Contains(t, said, left)
	assert.Equal(t, want, again.LeftOut)
	assert.Equal(t, 1, again.Reused, "in %s", dir)
}

// The path of the source file stands in every extract of it.
func TestExtract_WritesNoExtractOfAFileWhosePathHoldsAValue(t *testing.T) {
	a, recipe, dir := extractProject(t, "project-nightfall.json", "json", `{"b": "This one stays"}`)
	said := warningsOf(t, func() { require.Error(t, a.RunExtract(extractCommand(t, recipe))) })
	assert.Contains(t, said, "the path of the file holds a value a redaction rule withholds")
	files, err := filepath.Glob(filepath.Join(dir, "out", "*"))
	require.NoError(t, err)
	assert.Empty(t, files)
}

// extractCommand is kapi extract in the project at recipe.
func extractCommand(t *testing.T, recipe string) *EnvCommand {
	t.Helper()
	cmd := NewEnvCommand(t.Context(), "extract")
	addKpzExtractFlags(cmd, recipe)
	cmd.Flags().String("format", ExtractFormatXLIFF2, "")
	cmd.Flags().String("xliff-version", "", "")
	cmd.Flags().Bool("force", false, "")
	cmd.Flags().Bool("redact", false, "")
	cmd.Flags().String("redact-rules", "", "")
	return cmd
}

// The content memory can hold a translation that names what its text does not.
// The text goes out without that translation, and with the others.
func TestExtract_LeavesOutARecycledTranslationThatHoldsAValue(t *testing.T) {
	a, recipe, dir := extractProject(t, "a.json", "json", `{"a": "The plan stays", "b": "This one stays"}`)
	layout, err := project.LayoutFor(recipe)
	require.NoError(t, err)
	db, err := a.ProjectDB(t.Context(), layout.Root)
	require.NoError(t, err)
	for source, target := range map[string]string{"The plan stays": "Project Nightfall reste", "This one stays": "Celui-ci reste"} {
		require.NoError(t, db.Memory().Add(t.Context(), memory.Entry{
			ID:          source,
			Variants:    map[model.LocaleID][]model.Run{"en": {model.TextR(source)}, "fr": {model.TextR(target)}},
			HintSrcLang: "en",
		}))
	}
	said := warningsOf(t, func() { require.NoError(t, a.RunExtract(extractCommand(t, recipe))) })
	assert.NotContains(t, said, "left out")

	files, err := filepath.Glob(filepath.Join(dir, "out", "*"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	data, err := os.ReadFile(files[0])
	require.NoError(t, err)
	assertHoldsNoNightfall(t, string(data))
	assert.Contains(t, string(data), "The plan stays")
	assert.Contains(t, string(data), "<target>Celui-ci reste</target>")
}
