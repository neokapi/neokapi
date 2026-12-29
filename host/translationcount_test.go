package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// written empties the translations given as "-", which the fixtures would leave
// out, and takes away the language of a file that names "".
var written = strings.NewReplacer(">-<", "><", `msgstr "-"`, `msgstr ""`,
	`"Language: \n"`+"\n", "", ` target-language=""`, "", ` language=""`, "")

// extensions are the names the files of each format of catalogIn go by.
var extensions = map[string]string{"po": ".po", "xliff": ".xlf", "xliff2": ".xlf", "ts": ".ts"}

// countedProject translates one file of the named format into German: from a
// file of its own, or in place.
func countedProject(t *testing.T, name, body string, inPlace bool) (a *App, cmd *EnvCommand, recipe, dir string) {
	t.Helper()
	german, english := "de"+extensions[name], "en"+extensions[name]
	item := project.ContentItem{Path: german, Target: german, Format: &project.FormatSpec{Name: name}}
	files := map[string]string{german: body}
	if !inPlace {
		item.Path = english
		files[english] = catalogIn[name]("en", [2]string{"Save the file"}, [2]string{"Close"})
	}
	a, cmd, recipe, dir = spelledProject(t, []model.LocaleID{"de"}, files, item)
	changeRecipe(t, recipe, func(proj *project.KapiProject) {
		proj.ShipGate = gate.Gate{"translated": {Pct: 100}}
	})
	return a, cmd, recipe, dir
}

// shipFindings are the failing findings of `kapi check --ship`, on the whole
// project or on files, and whether it passes.
func shipFindings(t *testing.T, dir string, files ...string) (messages []string, pass bool) {
	t.Helper()
	out, err := (&App{}).computeVerify(sourceShipCommand(t, dir), files)
	require.NoError(t, err)
	for _, g := range out.Gates {
		for _, f := range g.Findings {
			if f.Fails {
				messages = append(messages, f.File+" "+f.Block+": "+f.Message+" "+f.Suggestion)
			}
		}
	}
	return messages, out.Pass
}

// A finished file passes the ship check whatever its header says: the
// project's language, the source language, or none.
func TestAFinishedFileShips(t *testing.T) {
	parallelProjects(t)
	for name, catalog := range catalogIn {
		for _, language := range []string{"de", "en", ""} {
			for _, inPlace := range []bool{false, true} {
				t.Run(name+" names "+language+" in place "+map[bool]string{true: "yes", false: "no"}[inPlace], func(t *testing.T) {
					t.Parallel()
					body := written.Replace(catalog(language, [2]string{"Save the file", "Datei sichern"}, [2]string{"Close", "Zu"}))
					_, _, recipe, dir := countedProject(t, name, body, inPlace)
					locales := statusJSONFor(t, recipe).Locales
					require.Len(t, locales, 1)
					assert.Equal(t, 100, locales[0].Pct["translated"])
					for _, files := range [][]string{nil, {filepath.Join(dir, "de"+extensions[name])}} {
						failing, pass := shipFindings(t, dir, files...)
						assert.Empty(t, failing)
						assert.True(t, pass)
					}
				})
			}
		}
	}
}

// An entry with no translation is open: status does not count it, the ship
// check fails for it and calls it empty, and a run drafts it. The same goes for
// an entry that repeats its source in a file that names its source language. An
// entry whose source is empty too needs no translation.
func TestAnEmptyTranslationIsOpen(t *testing.T) {
	parallelProjects(t)
	for name, catalog := range catalogIn {
		for _, tc := range []struct{ title, language, translation string }{
			{"empty", "de", "-"},
			{"missing", "de", ""},
			{"empty in a file that names no language", "", "-"},
			{"repeats its source", "en", "Close"},
		} {
			for _, inPlace := range []bool{false, true} {
				t.Run(name+" "+tc.title+" in place "+map[bool]string{true: "yes", false: "no"}[inPlace], func(t *testing.T) {
					t.Parallel()
					body := written.Replace(catalog(tc.language, [2]string{"Save the file", "Datei sichern"}, [2]string{"Close", tc.translation}))
					a, cmd, recipe, dir := countedProject(t, name, body, inPlace)
					locales := statusJSONFor(t, recipe).Locales
					require.Len(t, locales, 1)
					assert.Equal(t, 50, locales[0].Pct["translated"])
					for _, files := range [][]string{nil, {filepath.Join(dir, "de"+extensions[name])}} {
						failing, pass := shipFindings(t, dir, files...)
						assert.False(t, pass)
						require.Len(t, failing, 2, "the entry, and the coverage: %v", failing)
						assert.Contains(t, failing[0], "Target is empty")
					}
					require.NoError(t, a.ExecuteUp(cmd, recipe))
					out := statusJSONFor(t, recipe).Locales
					require.Len(t, out, 1)
					assert.Equal(t, 100, out[0].Pct["translated"])
					assert.Contains(t, fileText(t, filepath.Join(dir, "de"+extensions[name])), "Datei sichern")
				})
			}
		}
		t.Run(name+" nothing to translate", func(t *testing.T) {
			t.Parallel()
			body := written.Replace(strings.ReplaceAll(catalog("de", [2]string{"Save the file", "Datei sichern"}, [2]string{"", "-"}), "<source></source>", "<source/>"))
			_, _, recipe, dir := countedProject(t, name, body, true)
			assert.Equal(t, 100, statusJSONFor(t, recipe).Locales[0].Pct["translated"])
			failing, pass := shipFindings(t, dir)
			assert.Empty(t, failing)
			assert.True(t, pass)
		})
	}
}

// A check that can't tell the language of a file's translations says so, names
// the file and what is missing in it, and `kapi check --ship` does not pass.
func TestACheckNamesAFileWhoseLanguageNobodyNames(t *testing.T) {
	parallelProjects(t)
	missing := map[string]string{"po": `"Language: de\n"`, "xliff": `target-language="de"`, "xliff2": `trgLang="de"`, "ts": `language="de"`}
	unnamed := func(t *testing.T, warnings []check.Warning, line string) {
		t.Helper()
		require.Len(t, warnings, 1)
		assert.Equal(t, check.WarningNoLanguage, warnings[0].Code)
		assert.True(t, strings.HasPrefix(filepath.Base(warnings[0].Source), "de."), warnings[0].Source)
		assert.Contains(t, warnings[0].Message, line)
	}
	for name, catalog := range catalogIn {
		body := written.Replace(catalog("", [2]string{"Save the file", "Datei sichern"}, [2]string{"Close", "Zu"}))
		// A check of its translation fails.
		lost := written.Replace(catalog("", [2]string{"Save {count} files", "Dateien sichern"}, [2]string{"Close", "Zu"}))
		// A .ts file on its own is TypeScript, so there the format is given.
		alone := func() *App {
			a := &App{SourceLang: "en"}
			if name == "ts" {
				a.FormatFlag = name
			}
			return a
		}
		t.Run(name+" outside a project", func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "de"+extensions[name])
			require.NoError(t, os.WriteFile(file, []byte(lost), 0o644))
			report, err := alone().ComputeCheck(executionCommand(t), []string{file})
			require.NoError(t, err)
			unnamed(t, report.Warnings, missing[name])
			assert.Empty(t, report.Findings)
		})
		t.Run(name+" with no target", func(t *testing.T) {
			t.Parallel()
			_, _, recipe, dir := countedProject(t, name, body, true)
			changeRecipe(t, recipe, func(proj *project.KapiProject) { proj.Collections[0].Content[0].Target = "" })
			file := filepath.Join(dir, "de"+extensions[name])
			for _, args := range [][]string{nil, {file}} {
				report, err := (&App{}).ComputeCheck(newCheckCmd(t, dir), args)
				require.NoError(t, err)
				unnamed(t, report.Warnings, missing[name])
				failing, pass := shipFindings(t, dir, args...)
				assert.False(t, pass)
				require.Len(t, failing, 1)
				assert.Contains(t, failing[0], "de"+extensions[name])
				assert.Contains(t, failing[0], missing[name])
			}
		})
		// The project says the language of a target, and the translation there
		// is checked as one.
		t.Run(name+" that the project names", func(t *testing.T) {
			t.Parallel()
			for _, inPlace := range []bool{false, true} {
				if name == "ts" && !inPlace {
					continue // read as TypeScript, see alone
				}
				for _, validate := range []string{"", "report"} {
					_, _, _, dir := countedProject(t, name, lost, inPlace)
					cmd := newCheckCmd(t, dir)
					cmd.Flags().String("validate", validate, "")
					report, err := (&App{}).ComputeCheck(cmd, []string{filepath.Join(dir, "de"+extensions[name])})
					require.NoError(t, err)
					assert.Empty(t, report.Warnings)
					assert.Equal(t, check.VerdictFailed, report.Verdict, "%+v", report.Findings)
				}
			}
		})
		// A file without translations has no language to name, and the text
		// beside each source of a file whose translations are elsewhere is no
		// translation.
		t.Run(name+" where nothing is missing", func(t *testing.T) {
			t.Parallel()
			for _, inPlace := range []bool{false, true} {
				_, _, _, dir := countedProject(t, name, body, inPlace)
				if !inPlace {
					english := written.Replace(catalog("", [2]string{"button.save", "Save the file"}))
					require.NoError(t, os.WriteFile(filepath.Join(dir, "en"+extensions[name]), []byte(english), 0o644))
				}
				report, err := (&App{}).ComputeCheck(newCheckCmd(t, dir), nil)
				require.NoError(t, err)
				assert.Empty(t, report.Warnings)
			}
			file := filepath.Join(t.TempDir(), "de"+extensions[name])
			require.NoError(t, os.WriteFile(file, []byte(written.Replace(catalog("", [2]string{"Save the file", "-"}))), 0o644))
			report, err := alone().ComputeCheck(executionCommand(t), []string{file})
			require.NoError(t, err)
			assert.Empty(t, report.Warnings)
		})
	}
}
