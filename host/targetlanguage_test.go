package host

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/po"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/safeio"
	"github.com/neokapi/neokapi/core/tool"
)

// spelledProject is a loop project over files, by path, whose flow keeps the
// translations a file holds and drafts the missing ones with the demo provider.
func spelledProject(t *testing.T, targets []model.LocaleID, files map[string]string, items ...project.ContentItem) (*App, *EnvCommand, string, string) {
	t.Helper()
	a, cmd, recipe, dir := newLoopProject(t, nil)
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	changeRecipe(t, recipe, func(proj *project.KapiProject) {
		proj.Defaults.TargetLanguages = targets
		proj.Collections = []project.Collection{{Name: "app", Content: items}}
		proj.Flows["translate"] = &flow.StepsSpec{Steps: []flow.FlowStep{
			{Tool: "recycle"},
			{Tool: "translate", Config: map[string]any{"provider": "demo", "skip_matched": true}},
		}}
	})
	return a, cmd, recipe, dir
}

func changeRecipe(t *testing.T, recipe string, edit func(*project.KapiProject)) {
	t.Helper()
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	edit(proj)
	require.NoError(t, project.Save(recipe, proj))
}

// poInLanguage is a PO file with the three texts of these tests, in language and
// with their translations. A language of "" writes no Language field.
func poInLanguage(language string, translations ...string) string {
	var b strings.Builder
	b.WriteString("msgid \"\"\nmsgstr \"\"\n")
	if language != "" {
		b.WriteString("\"Language: " + language + "\\n\"\n")
	}
	b.WriteString("\"Content-Type: text/plain; charset=UTF-8\\n\"\n")
	for i, source := range []string{"Save the file", "Close", "Open"} {
		translation := ""
		if i < len(translations) {
			translation = translations[i]
		}
		b.WriteString("\nmsgid \"" + source + "\"\nmsgstr \"" + translation + "\"\n")
	}
	return b.String()
}

func xliff2In(trgLang string, units ...[2]string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" version="2.0" srcLang="en"`)
	if trgLang != "" {
		b.WriteString(` trgLang="` + trgLang + `"`)
	}
	b.WriteString(">\n  <file id=\"f1\">\n")
	for i, u := range units {
		b.WriteString(`    <unit id="u` + string(rune('1'+i)) + `"><segment><source>` + u[0] + `</source>`)
		if u[1] != "" {
			b.WriteString(`<target>` + u[1] + `</target>`)
		}
		b.WriteString("</segment></unit>\n")
	}
	b.WriteString("  </file>\n</xliff>\n")
	return b.String()
}

// leftOutProject has three targets that take no Portuguese, beside one that
// does and four that take German: pt.po holds Brazilian Portuguese, and one PO
// file and one JSON file are the target of both languages.
func leftOutProject(t *testing.T) (*App, *EnvCommand, string, string) {
	return spelledProject(t, []model.LocaleID{"de", "pt"}, map[string]string{
		"po/app.pot":     poInLanguage(""),
		"po/de.po":       poInLanguage("de_DE", "Datei sichern", "Zu"),
		"po/pt.po":       poInLanguage("pt_BR", "Salvar o arquivo", "Fechar"),
		"shared/app.pot": poInLanguage(""),
		"js/en.json":     `{"search":"Search","send":"Send"}`,
		"js/menu.json":   `{"print":"Print"}`,
	},
		project.ContentItem{Path: "po/app.pot", Target: "po/{lang}.po", Format: &project.FormatSpec{Name: "po"}},
		project.ContentItem{Path: "shared/app.pot", Target: "shared/app.po", Format: &project.FormatSpec{Name: "po"}},
		project.ContentItem{Path: "js/en.json", Target: "js/out.json"},
		project.ContentItem{Path: "js/menu.json", Target: "js/{lang}/menu.json"},
	)
}

func requireLeftOut(t *testing.T, warnings []check.Warning) {
	t.Helper()
	var got []string
	for _, w := range warnings {
		if w.Code == check.WarningTargetLanguage {
			got = append(got, w.Source)
		}
	}
	assert.ElementsMatch(t, []string{"po/app.pot", "shared/app.pot", "js/en.json"}, got, "%+v", warnings)
}

// A run leaves a translated file in another language as it is and writes every
// other one. The run, status, the ship gate and a merge name the file, and
// none counts its translations.
func TestAFileInAnotherLanguageIsLeftAsItIs(t *testing.T) {
	a, cmd, recipe, dir := leftOutProject(t)
	brazilian := fileText(t, filepath.Join(dir, "po", "pt.po"))

	t.Run("plan", func(t *testing.T) {
		plan, err := a.UpPlan(t.Context(), recipe, "en")
		require.NoError(t, err)
		requireLeftOut(t, plan.Warnings)
		for _, s := range plan.Scopes {
			if s.Locale == "pt" {
				assert.Equal(t, 1, s.MissingTarget, "%+v", s)
			}
		}
	})

	var printed bytes.Buffer
	cmd.SetOut(&printed)
	err := a.ExecuteUp(cmd, recipe)
	require.Error(t, err, "a run that left a file out does not exit zero")
	assert.Contains(t, err.Error(), "3 translated files")
	for _, want := range []string{"po/pt.po", "pt-BR", "shared/app.po", "js/out.json", "{lang}"} {
		assert.Contains(t, printed.String(), want)
	}
	assert.NotContains(t, printed.String(), "Up to date")

	// written is what each file holds after the run.
	written := func(t *testing.T) {
		assert.Equal(t, brazilian, fileText(t, filepath.Join(dir, "po", "pt.po")))
		german := fileText(t, filepath.Join(dir, "po", "de.po"))
		assert.Contains(t, german, `"Language: de_DE\n"`)
		assert.Contains(t, german, `msgstr "Datei sichern"`)
		assert.Contains(t, german, `msgstr "Zu"`)
		assert.NotContains(t, german, `msgstr ""`+"\n\n"+`msgid "Open"`)
		assert.Contains(t, fileText(t, filepath.Join(dir, "shared", "app.po")), `"Language: de\n"`)
		assert.FileExists(t, filepath.Join(dir, "js", "out.json"))
		assert.NotContains(t, fileText(t, filepath.Join(dir, "js", "pt", "menu.json")), `"Print"`)
	}
	written(t)

	t.Run("a second run changes nothing", func(t *testing.T) {
		before := fileText(t, filepath.Join(dir, "shared", "app.po"))
		out := converge(t, a, cmd, recipe)
		requireLeftOut(t, out.Warnings)
		assert.False(t, out.Converged)
		written(t)
		assert.Equal(t, before, fileText(t, filepath.Join(dir, "shared", "app.po")))
	})

	t.Run("status", func(t *testing.T) {
		out := statusJSONFor(t, recipe)
		requireLeftOut(t, out.Warnings)
		totals := map[string]int{}
		for _, l := range out.Locales {
			totals[l.Locale] = l.Total
			assert.Equal(t, 100, l.Pct["translated"], "%+v", l)
		}
		assert.Equal(t, map[string]int{"de": 9, "pt": 1}, totals)
	})

	t.Run("report", func(t *testing.T) {
		report, err := a.ProjectConvergence(t.Context(), recipe, "en")
		require.NoError(t, err)
		requireLeftOut(t, report.Warnings)
	})

	t.Run("ship gate", func(t *testing.T) {
		out, err := (&App{}).computeVerify(sourceShipCommand(t, dir), nil)
		require.NoError(t, err)
		assert.False(t, out.Pass)
		ship, ok := gateByName(out, gateShip)
		require.True(t, ok)
		assert.False(t, ship.Pass)
		var files []string
		for _, f := range ship.Findings {
			assert.Equal(t, "pt", f.Locale)
			assert.True(t, f.Fails)
			files = append(files, f.File)
		}
		assert.ElementsMatch(t, []string{"po/pt.po", "shared/app.po", "js/out.json"}, files)
	})

	t.Run("merge", func(t *testing.T) {
		proj, err := project.Load(recipe)
		require.NoError(t, err)
		require.NoError(t, os.Remove(filepath.Join(dir, "po", "de.po")))
		_, stale, err := a.materializeProject(context.Background(), io.Discard, proj, recipe, []model.LocaleID{"de", "pt"}, true, nil)
		require.NoError(t, err)
		requireLeftOut(t, stale.Unnamed)
		assert.Equal(t, brazilian, fileText(t, filepath.Join(dir, "po", "pt.po")))
		assert.Contains(t, fileText(t, filepath.Join(dir, "po", "de.po")), `msgstr "Datei sichern"`)
	})
}

// The ways out that a message names work: the file's language in kapi.yaml, and
// a target with {lang}.
func TestAFileInAnotherLanguageIsTranslatedOnceTheProjectNamesIt(t *testing.T) {
	a, cmd, recipe, dir := leftOutProject(t)
	converge(t, a, cmd, recipe)
	changeRecipe(t, recipe, func(proj *project.KapiProject) {
		proj.Defaults.TargetLanguages = []model.LocaleID{"de", "pt-BR"}
		items := proj.Collections[0].Content
		items[0].Target = "po/{lang}.po"
		items[1].Target = "shared/{lang}/app.po"
		items[2].Target = "js/{lang}.json"
	})
	require.NoError(t, os.Rename(filepath.Join(dir, "po", "pt.po"), filepath.Join(dir, "po", "pt-BR.po")))

	b, up := freshApp(t, recipe)
	out := converge(t, b, up, recipe)
	assert.Empty(t, out.Warnings)
	assert.True(t, out.Converged)
	brazilian := fileText(t, filepath.Join(dir, "po", "pt-BR.po"))
	assert.Contains(t, brazilian, `"Language: pt_BR\n"`)
	assert.Contains(t, brazilian, `msgstr "Salvar o arquivo"`)
	assert.NotContains(t, brazilian, `msgid "Open"`+"\n"+`msgstr ""`)
	assert.FileExists(t, filepath.Join(dir, "shared", "pt-BR", "app.po"))
	assert.FileExists(t, filepath.Join(dir, "js", "pt-BR.json"))
}

// A file that spells the project's language another way is that language. A run
// drafts what is missing and keeps every other translation and the spelling, in
// each format that names its language and wherever the translation is delivered.
func TestAnotherSpellingOfTheProjectsLanguageIsThatLanguage(t *testing.T) {
	german := map[string]struct{ source, target, label string }{
		"po":     {poInLanguage(""), poInLanguage("de_DE", "Datei sichern", "Zu"), `"Language: de_DE\n"`},
		"xliff2": {xliff2In("", [2]string{"Save the file"}, [2]string{"Close"}, [2]string{"Open"}), xliff2In("de-DE", [2]string{"Save the file", "Datei sichern"}, [2]string{"Close", "Zu"}, [2]string{"Open"}), `trgLang="de-DE"`},
	}
	for name, tc := range german {
		for _, materialize := range []string{"", project.MaterializeOnConverge} {
			t.Run(name+" "+materialize, func(t *testing.T) {
				a, cmd, recipe, dir := spelledProject(t, []model.LocaleID{"de"}, map[string]string{
					"l/en.txt": tc.source, "l/de.txt": tc.target, "js/menu.json": `{"print":"Print"}`,
				},
					project.ContentItem{Path: "l/en.txt", Target: "l/{lang}.txt", Format: &project.FormatSpec{Name: name}},
					project.ContentItem{Path: "js/menu.json", Target: "js/{lang}/menu.json"})
				changeRecipe(t, recipe, func(proj *project.KapiProject) { proj.Defaults.Materialize = materialize })
				out := converge(t, a, cmd, recipe)
				assert.Empty(t, out.Warnings)
				got := fileText(t, filepath.Join(dir, "l", "de.txt"))
				assert.Contains(t, got, tc.label)
				assert.Contains(t, got, "Datei sichern")
				assert.Contains(t, got, "Zu")
				assert.NotEqual(t, tc.target, got, "the missing translation is drafted")
			})
		}
	}
}

// Several files of one format keep that format: the version of XLIFF a file is
// written in is its source's, however many files a run writes.
func TestARunOverSeveralFilesKeepsTheFormat(t *testing.T) {
	units := [][2]string{{"Cancel"}, {"Help"}}
	a, cmd, recipe, dir := spelledProject(t, []model.LocaleID{"de"}, map[string]string{
		"xl/a.xlf": xliff2In("", units...), "xl/b.xlf": xliff2In("", units...),
	}, project.ContentItem{Path: "xl/*.xlf", Target: "out/{lang}/{name}.xlf", Format: &project.FormatSpec{Name: "xliff2"}})
	converge(t, a, cmd, recipe)
	for _, name := range []string{"a.xlf", "b.xlf"} {
		got := fileText(t, filepath.Join(dir, "out", "de", name))
		assert.Contains(t, got, "urn:oasis:names:tc:xliff:document:2.0")
		assert.Contains(t, got, `trgLang="de"`)
	}
}

// A run writes a target where the rest of kapi reads it: in the project's
// spelling of a language in paths.
func TestARunWritesTheTargetThatLocaleFormatNames(t *testing.T) {
	a, cmd, recipe, dir := spelledProject(t, []model.LocaleID{"pt-BR"}, map[string]string{"po/app.pot": poInLanguage("")},
		project.ContentItem{Path: "po/app.pot", Target: "po/{lang}.po", Format: &project.FormatSpec{Name: "po"}})
	changeRecipe(t, recipe, func(proj *project.KapiProject) { proj.Defaults.LocaleFormat = "posix" })
	out := converge(t, a, cmd, recipe)
	assert.True(t, out.Converged)
	assert.FileExists(t, filepath.Join(dir, "po", "pt_BR.po"))
	assert.NoFileExists(t, filepath.Join(dir, "po", "pt-BR.po"))
}

// A file that holds every language takes the project's language beside another
// spelling of it, and the run says that the file now has both.
func TestACatalogWithTwoSpellingsOfOneLanguageIsNamed(t *testing.T) {
	const memory = `<?xml version="1.0" encoding="UTF-8"?>
<tmx version="1.4"><header srclang="en" segtype="sentence" o-tmf="x" adminlang="en" datatype="plaintext" creationtool="x" creationtoolversion="1"/><body>
<tu tuid="1"><tuv xml:lang="en"><seg>Close</seg></tuv><tuv xml:lang="de-DE"><seg>Zu</seg></tuv></tu>
</body></tmx>
`
	for _, targets := range [][]model.LocaleID{{"de"}, {"de", "de-DE"}} {
		t.Run(joinLocales(targets), func(t *testing.T) {
			a, cmd, recipe, dir := spelledProject(t, targets, map[string]string{"m/all.tmx": memory},
				project.ContentItem{Path: "m/all.tmx", Target: "m/all.tmx"})
			out := converge(t, a, cmd, recipe)
			got := fileText(t, filepath.Join(dir, "m", "all.tmx"))
			assert.Contains(t, got, `<tuv xml:lang="de-DE"><seg>Zu</seg></tuv>`)
			assert.Contains(t, got, `<tuv xml:lang="de">`)
			if len(targets) > 1 {
				assert.Empty(t, out.Warnings, "a project that names both means both")
				return
			}
			require.Len(t, out.Warnings, 1)
			assert.Equal(t, check.WarningTwoSpellings, out.Warnings[0].Code)
			assert.Contains(t, out.Warnings[0].Message, "de and de-DE")
			assert.Zero(t, out.leftOut(), "nothing was left out")
		})
	}
}

// A run over files named on the command line writes the others too, and reports
// the refused one at its end.
func TestARunOverNamedFilesWritesTheOthers(t *testing.T) {
	a, _, recipe, dir := leftOutProject(t)
	brazilian := fileText(t, filepath.Join(dir, "po", "pt.po"))
	changeRecipe(t, recipe, func(proj *project.KapiProject) { proj.Defaults.TargetLanguages = []model.LocaleID{"pt"} })
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	a.ProjectContext = project.NewProjectContext(proj, recipe)
	a.TargetLang = "pt"
	_, _, err = a.projectItemTargetPath(filepath.Join(dir, "po", "app.pot"), "pt")
	require.Error(t, err)
	assert.True(t, isLeftOut(err))
	assert.Contains(t, err.Error(), "po/pt.po")
	assert.Contains(t, err.Error(), "pt-BR")
	assert.Equal(t, brazilian, fileText(t, filepath.Join(dir, "po", "pt.po")))

	var other *format.OtherLanguageError
	assert.NotErrorAs(t, err, &other, "the refusal names the way out, which the format's error cannot")
}

// unreadPO reads PO files whose language it can't read, as one over the limit
// of a read, where they hold Brazilian Portuguese.
type unreadPO struct{ *po.Reader }

func (u unreadPO) TranslationLanguages(in io.Reader) ([]model.LocaleID, error) {
	named, err := u.Reader.TranslationLanguages(in)
	if err == nil && slices.Contains(named, "pt-BR") {
		return nil, safeio.ErrByteBudget
	}
	return named, err
}

// A target whose language can't be read can hold any language. A run leaves
// it as it is, names it, and writes every other file.
func TestAFileWhoseLanguageCantBeReadIsLeftAsItIs(t *testing.T) {
	a, cmd, recipe, dir := leftOutProject(t)
	a.FormatReg.RegisterReader("po", func() format.DataFormatReader { return unreadPO{po.NewReader()} }, po.NewReader().Signature(), "PO")
	brazilian := fileText(t, filepath.Join(dir, "po", "pt.po"))

	plan, err := a.UpPlan(t.Context(), recipe, "en")
	require.NoError(t, err)
	requireLeftOut(t, plan.Warnings)

	var printed bytes.Buffer
	cmd.SetOut(&printed)
	err = a.ExecuteUp(cmd, recipe)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "3 translated files")
	assert.Contains(t, printed.String(), "po/pt.po can't be read for its language, so po/app.pot gets no pt translation there")
	assert.Equal(t, brazilian, fileText(t, filepath.Join(dir, "po", "pt.po")))
	assert.NotContains(t, fileText(t, filepath.Join(dir, "po", "de.po")), `msgstr ""`+"\n\n"+`msgid "Open"`)

	// A command that is told the file by name refuses it too.
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	a.ProjectContext = project.NewProjectContext(proj, recipe)
	_, _, err = a.projectItemTargetPath(filepath.Join(dir, "po", "app.pot"), "pt")
	require.ErrorIs(t, err, safeio.ErrByteBudget)
	assert.True(t, isLeftOut(err))
}

// catalogIn are the four formats whose files name one language for their
// translations. Each writes the texts, given with their translations, into a
// file that is in English and names language.
var catalogIn = map[string]func(language string, texts ...[2]string) string{
	"po": func(language string, texts ...[2]string) string {
		var b strings.Builder
		b.WriteString("msgid \"\"\nmsgstr \"\"\n\"Language: " + language + "\\n\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n")
		for _, x := range texts {
			b.WriteString("\nmsgid \"" + x[0] + "\"\nmsgstr \"" + x[1] + "\"\n")
		}
		return b.String()
	},
	"xliff2": xliff2In,
	"xliff": func(language string, texts ...[2]string) string {
		var b strings.Builder
		b.WriteString(`<xliff xmlns="urn:oasis:names:tc:xliff:document:1.2" version="1.2"><file original="a" source-language="en" target-language="` + language + `" datatype="plaintext"><body>`)
		for i, x := range texts {
			b.WriteString(`<trans-unit id="` + string(rune('1'+i)) + `"><source>` + x[0] + `</source>`)
			if x[1] != "" {
				b.WriteString(`<target>` + x[1] + `</target>`)
			}
			b.WriteString("</trans-unit>\n")
		}
		return b.String() + "</body></file></xliff>\n"
	},
	"ts": func(language string, texts ...[2]string) string {
		var b strings.Builder
		b.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<!DOCTYPE TS>\n<TS version=\"2.1\" sourcelanguage=\"en\" language=\"" + language + "\">\n<context>\n    <name>App</name>\n")
		for _, x := range texts {
			b.WriteString("    <message>\n        <source>" + x[0] + "</source>\n        <translation>" + x[1] + "</translation>\n    </message>\n")
		}
		return b.String() + "</context>\n</TS>\n"
	},
}

// A file whose header names its source language holds the translations of the
// language whose target it is: a run keeps them. A translation that repeats
// its source is none, and is drafted. The text beside the source in a file
// whose translations have a file of their own is no translation either.
func TestAFileThatNamesItsSourceLanguage(t *testing.T) {
	parallelProjects(t)
	untranslated := [][2]string{{"Save the file"}, {"Close"}, {"Open"}}
	texts := [][2]string{{"Save the file", "Datei sichern"}, {"Close", "Close"}, {"Open", "Auf"}}
	for name, catalog := range catalogIn {
		format := &project.FormatSpec{Name: name}
		for _, materialize := range []string{"", project.MaterializeOnConverge} {
			t.Run(name+" its own file "+materialize, func(t *testing.T) {
				t.Parallel()
				a, cmd, recipe, dir := spelledProject(t, []model.LocaleID{"de"}, map[string]string{
					"l/en.txt": catalog("en", untranslated...), "l/de.txt": catalog("en", texts...),
				}, project.ContentItem{Path: "l/en.txt", Target: "l/{lang}.txt", Format: format})
				changeRecipe(t, recipe, func(proj *project.KapiProject) { proj.Defaults.Materialize = materialize })
				require.NoError(t, a.ExecuteUp(cmd, recipe))
				requireKept(t, fileText(t, filepath.Join(dir, "l", "de.txt")), texts[1][0])
			})
			t.Run(name+" in place "+materialize, func(t *testing.T) {
				t.Parallel()
				a, cmd, recipe, dir := spelledProject(t, []model.LocaleID{"de"}, map[string]string{
					"app.txt": catalog("en", texts...),
				}, project.ContentItem{Path: "app.txt", Target: "app.txt", Format: format})
				changeRecipe(t, recipe, func(proj *project.KapiProject) { proj.Defaults.Materialize = materialize })
				require.NoError(t, a.ExecuteUp(cmd, recipe))
				requireKept(t, fileText(t, filepath.Join(dir, "app.txt")), texts[1][0])
			})
			t.Run(name+" keys with their English text "+materialize, func(t *testing.T) {
				t.Parallel()
				english := catalog("en", [2]string{"button.save", "Save the file"}, [2]string{"button.close", "Close"})
				a, cmd, recipe, dir := spelledProject(t, []model.LocaleID{"de"}, map[string]string{
					"en/a.txt": english, "en/b.txt": english,
				}, project.ContentItem{Path: "en/*.txt", Target: "{lang}/{name}.txt", Format: format})
				changeRecipe(t, recipe, func(proj *project.KapiProject) { proj.Defaults.Materialize = materialize })
				require.NoError(t, a.ExecuteUp(cmd, recipe))
				for _, file := range []string{"a.txt", "b.txt"} {
					german := fileText(t, filepath.Join(dir, "de", file))
					assert.Contains(t, german, "button.save")
					assert.NotContains(t, german, "Save the file")
					assert.Equal(t, english, fileText(t, filepath.Join(dir, "en", file)))
				}
			})
		}
		// The other ways a source file is read for a run: into every language
		// of the project, as a preview, and beside the translations the
		// absorber learns from.
		english := catalog("en", [2]string{"button.save", "Save the file"}, [2]string{"button.close", "Close"})
		item := project.ContentItem{Path: "l/en.txt", Target: "l/{lang}.txt", Format: format}
		t.Run(name+" a run into every language", func(t *testing.T) {
			t.Parallel()
			a, _, recipe, dir := spelledProject(t, []model.LocaleID{"de"}, map[string]string{"l/en.txt": english}, item)
			proj, err := project.Load(recipe)
			require.NoError(t, err)
			source := filepath.Join(dir, "l", "en.txt")
			_, err = a.RunFlowAllLocales(t.Context(), FlowRunOptions{FlowName: "translate", Project: proj, ProjectPath: recipe, InputPaths: []string{source}}, nil)
			require.NoError(t, err)
			assert.NotContains(t, fileText(t, filepath.Join(dir, "l", "de.txt")), "Save the file")
		})
		t.Run(name+" a preview", func(t *testing.T) {
			t.Parallel()
			a, _, recipe, dir := spelledProject(t, []model.LocaleID{"de"}, map[string]string{"l/en.txt": english}, item)
			proj, err := project.Load(recipe)
			require.NoError(t, err)
			var out bytes.Buffer
			require.NoError(t, a.WriteBack(t.Context(), WriteBackOptions{Project: proj, ProjectPath: recipe, SourcePath: filepath.Join(dir, "l", "en.txt"), Locale: "de"}, &out))
			assert.Contains(t, out.String(), "button.save")
			assert.NotContains(t, out.String(), "Save the file")
		})
		t.Run(name+" an extract", func(t *testing.T) {
			t.Parallel()
			for _, as := range []string{ExtractFormatXLIFF2, "po"} {
				a, _, recipe, _ := spelledProject(t, []model.LocaleID{"de"}, map[string]string{"l/en.txt": english}, item)
				named := t.TempDir()
				cmd := NewEnvCommand(t.Context(), "extract")
				addKpzExtractFlags(cmd, recipe)
				cmd.Flags().String("format", as, "")
				cmd.Flags().String("xliff-version", "", "")
				cmd.Flags().Bool("force", false, "")
				require.NoError(t, cmd.Flags().Set("out-dir", named))
				require.NoError(t, a.RunExtract(cmd))
				files, err := filepath.Glob(filepath.Join(named, "*"))
				require.NoError(t, err)
				require.NotEmpty(t, files)
				for _, file := range files {
					if info, serr := os.Stat(file); serr == nil && !info.IsDir() {
						assert.NotContains(t, fileText(t, file), "Save the file", file)
					}
				}
			}
		})
		t.Run(name+" a tool run", func(t *testing.T) {
			t.Parallel()
			a, _, recipe, dir := spelledProject(t, []model.LocaleID{"de"}, map[string]string{"l/en.txt": english}, item)
			proj, err := project.Load(recipe)
			require.NoError(t, err)
			a.ProjectContext = project.NewProjectContext(proj, recipe)
			out := filepath.Join(dir, "l", "de.txt")
			require.NoError(t, a.RunToolOnFiles(t.Context(), ToolRunConfig{
				ToolName: "passes", Files: []string{filepath.Join(dir, "l", "en.txt")}, OutputTemplate: out, TargetLang: "de",
				FormatMappings: []FormatMapping{{Pattern: "*.txt", Format: name}},
				NewTool:        func() (tool.Tool, error) { return &tool.BaseTool{ToolName: "passes"}, nil },
			}))
			assert.NotContains(t, fileText(t, out), "Save the file")
		})
		t.Run(name+" a text the translated file lacks", func(t *testing.T) {
			t.Parallel()
			a, cmd, recipe, dir := spelledProject(t, []model.LocaleID{"de"}, map[string]string{
				"l/en.txt": english, "l/de.txt": catalog("de", [2]string{"button.save", "Datei sichern"}),
			}, item)
			require.NoError(t, a.ExecuteUp(cmd, recipe))
			german := fileText(t, filepath.Join(dir, "l", "de.txt"))
			assert.Contains(t, german, "Datei sichern")
			assert.Contains(t, german, "button.close")
			assert.NotRegexp(t, `[>"]Close[<"]`, german)
		})
	}
}

// requireKept checks a German file of TestAFileThatNamesItsSourceLanguage: its
// two translations are there, and the text that repeated its source, repeated,
// was drafted.
func requireKept(t *testing.T, got, repeated string) {
	t.Helper()
	assert.Contains(t, got, "Datei sichern")
	assert.Contains(t, got, "Auf")
	assert.Equal(t, 1, strings.Count(got, ">"+repeated+"<")+strings.Count(got, `"`+repeated+`"`), "only the source reads %q: %s", repeated, got)
}

// A command over one language counts the files left out in that language alone,
// so a German check doesn't fail for the Portuguese file.
func TestAFileIsLeftOutInItsLanguageOnly(t *testing.T) {
	a, _, recipe, dir := leftOutProject(t)
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	for locale, count := range map[string]int{"de": 0, "pt": 3, "": 3} {
		left, err := a.leftOutOf(proj, dir, nil, locale)
		require.NoError(t, err)
		assert.Len(t, left, count, locale)
		assert.Len(t, a.unsafeTargetWarnings(proj, dir, locale), count, locale)
	}
}

// A run of one tool over a file keeps the translations it holds, whether the
// file names the language of the run, another spelling of it, its source
// language or none.
func TestAToolRunKeepsTheTranslationsAFileHolds(t *testing.T) {
	isolateKapiEnv(t)
	for name, catalog := range catalogIn {
		for _, language := range []string{"de", "de-DE", "en", ""} {
			t.Run(name+" "+language, func(t *testing.T) {
				file := filepath.Join(t.TempDir(), "app"+map[string]string{"po": ".po", "ts": ".ts"}[name])
				if filepath.Ext(file) == "" {
					file += ".xlf"
				}
				require.NoError(t, os.WriteFile(file, []byte(catalog(language, [2]string{"Save the file", "Datei sichern"}, [2]string{"Open"})), 0o644))
				a := &App{SourceLang: "en"}
				a.InitRegistries()
				require.NoError(t, a.RunToolOnFiles(t.Context(), ToolRunConfig{
					ToolName: "passes", Files: []string{file}, OutputTemplate: file, TargetLang: "de",
					NewTool: func() (tool.Tool, error) { return &tool.BaseTool{ToolName: "passes"}, nil },
				}))
				assert.Contains(t, fileText(t, file), "Datei sichern")
			})
		}
	}
}
