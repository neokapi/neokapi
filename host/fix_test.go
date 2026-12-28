package host

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// fixVoice is the voice of the fix fixture. Its word rules move into the
// project's terms when the context is read: "utilize", "e-mail" and "mail
// address" fail and name a replacement, the last two over part of the same
// words; "login" is advisory. Its one pattern names no replacement.
const fixVoice = `name: Fix Voice
style:
  prohibited_patterns:
    - regex: '(?i)\bsimply\b'
      description: Say what to do without minimising it
      fails: true
terms:
  - term: utilize
    replacement: use
  - term: e-mail
    replacement: email
  - term: mail address
    replacement: postal address
  - term: login
    replacement: sign in
    advisory: true
`

const fixRecipe = `version: v1
id: %s
name: fixfixture
defaults:
  source_language: en
  target_languages: [fr]
collections:
  - name: docs
    content:
      - path: "docs/*.md"
        target: "docs/{lang}/*.md"
      - path: "strings/*.json"
        target: "strings/{lang}/*.json"
`

const (
	fixGuide = "# Guide\n\nWe **utilize** the widget and utilize it, as the [manual](https://example.com/manual) says.\n\n" +
		"Simply send an e-mail address. Use your login.\n\n- Keep this line as it is.\n"
	fixGuideFixed = "# Guide\n\nWe **use** the widget and use it, as the [manual](https://example.com/manual) says.\n\n" +
		"Simply send an email address. Use your login.\n\n- Keep this line as it is.\n"
	fixStrings      = "{\n  \"title\": \"Please utilize the widget\",\n  \"body\":   \"Nothing to change here\"\n}\n"
	fixStringsFixed = "{\n  \"title\": \"Please use the widget\",\n  \"body\":   \"Nothing to change here\"\n}\n"
	fixFrench       = "# Guide\n\nNous utilize le widget.\n"
)

// fixFixture is a project whose voice and terms govern a markdown guide and a
// JSON file, with a French translation of the guide.
type fixFixture struct {
	app                 *App
	root, recipe        string
	guide, strs, french string
}

func newFixFixture(t *testing.T) fixFixture {
	t.Helper()
	isolateCheckExecution(t)
	root := t.TempDir()
	recipe := filepath.Join(root, project.RecipeFileName)
	require.NoError(t, os.WriteFile(recipe, []byte(strings.Replace(fixRecipe, "%s", projectIDFor("fix"+t.Name()), 1)), 0o644))
	f := fixFixture{
		root: root, recipe: recipe,
		guide:  filepath.Join(root, "docs", "guide.md"),
		strs:   filepath.Join(root, "strings", "en.json"),
		french: filepath.Join(root, "docs", "fr", "guide.md"),
	}
	for path, content := range map[string]string{f.guide: fixGuide, f.strs: fixStrings, f.french: fixFrench} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	require.NoError(t, os.WriteFile(layoutVoicePath(t, root), []byte(fixVoice), 0o644))
	readProjectContext(t, root)
	f.app = &App{SourceLang: "en"}
	t.Cleanup(f.app.Shutdown)
	t.Chdir(root)
	return f
}

// command is a kapi fix command in the fixture's project, printing to out.
func (f fixFixture) command(t *testing.T, out *bytes.Buffer) *EnvCommand {
	t.Helper()
	cmd := commitCommand(t, f.recipe)
	if out != nil {
		cmd.SetOut(out)
	}
	return cmd
}

func fixedBytes(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

// kapi fix over the project applies every fix of a failing finding through
// the change service, and every byte outside the replaced words stays: the
// bold around a replaced word, the link, and the JSON
// alignment. A fix over the words another fix changed is refused and
// reported, the advisory term and the translation are left alone, and the
// finding with no replacement is listed as needing a rewrite.
func TestFixFiles_AppliesEachFixAndKeepsFormatting(t *testing.T) {
	f := newFixFixture(t)

	var out bytes.Buffer
	err := f.app.RunFix(f.command(t, &out), FixOptions{})
	assert.Equal(t, ExitError, ExitCode(nil, err), "a refused fix exits 1")

	assert.Equal(t, fixGuideFixed, fixedBytes(t, f.guide))
	assert.Equal(t, fixStringsFixed, fixedBytes(t, f.strs))
	assert.Equal(t, fixFrench, fixedBytes(t, f.french), "the translation is not touched")

	assert.Equal(t, `4 fixed in 2 files
  docs/guide.md    3 fixed: utilize → use, utilize → use, e-mail → email
  strings/en.json  1 fixed: utilize → use
1 finding needs a rewrite, with no automatic fix (voice.style). Edit by hand.
1 finding not fixed. Edit by hand:
  docs/guide.md guide/p#2 "mail address": another fix changes the same words
kapi check: 1 failing finding remains (voice)
`, out.String())
}

// The result names each file, its fixed pairs and its change set result, and
// counts what remains for a person.
func TestFixFiles_Result(t *testing.T) {
	f := newFixFixture(t)

	res, err := f.app.FixFiles(f.command(t, nil), FixOptions{})
	require.NoError(t, err)
	assert.Equal(t, 4, res.Fixed)
	require.Len(t, res.Files, 2)
	assert.Equal(t, "docs/guide.md", res.Files[0].Doc)
	assert.Equal(t, 3, res.Files[0].Fixed)
	assert.Equal(t, []FixPair{{"utilize", "use"}, {"utilize", "use"}, {"e-mail", "email"}}, res.Files[0].Pairs)
	assert.Equal(t, change.SetApplied, res.Files[0].Result.Status)
	assert.True(t, fileWritten(res.Files[0].Result))

	require.Len(t, res.NotFixed, 1)
	assert.Equal(t, "mail address", res.NotFixed[0].Finding.Location.Snippet)
	require.NotNil(t, res.NotFixed[0].Error)
	assert.Equal(t, change.SubcodeOverlap, res.NotFixed[0].Error.Subcode)

	require.Len(t, res.NeedsRewrite, 1)
	assert.Equal(t, "voice.style", res.NeedsRewrite[0].Rule)

	require.NotNil(t, res.Remaining)
	assert.Equal(t, 1, res.Remaining.Failing)
	assert.Equal(t, []string{"voice"}, res.Remaining.Checks)
}

// --dry-run computes every change set, prints each file's diff and writes
// nothing.
func TestFixFiles_DryRunWritesNothing(t *testing.T) {
	f := newFixFixture(t)

	var out bytes.Buffer
	cmd := f.command(t, &out)
	err := f.app.RunFix(cmd, FixOptions{DryRun: true})
	assert.Equal(t, ExitError, ExitCode(nil, err))

	assert.Equal(t, fixGuide, fixedBytes(t, f.guide))
	assert.Equal(t, fixStrings, fixedBytes(t, f.strs))
	text := out.String()
	assert.Contains(t, text, "-We **utilize** the widget")
	assert.Contains(t, text, "+We **use** the widget")
	assert.Contains(t, text, "4 to fix in 2 files; nothing written (--dry-run)\n")
	assert.NotContains(t, text, "kapi check:", "a dry run checks nothing again")

	res, err := f.app.FixFiles(f.command(t, nil), FixOptions{DryRun: true})
	require.NoError(t, err)
	assert.True(t, res.DryRun)
	assert.Equal(t, 4, res.Fixed)
	assert.Nil(t, res.Remaining)
	for _, file := range res.Files {
		assert.Equal(t, change.SetPreviewed, file.Result.Status)
		assert.False(t, fileWritten(file.Result))
	}
	assert.Equal(t, fixGuide, fixedBytes(t, f.guide))
}

// The JSON result carries the schema, each file's change set result as kapi
// apply --json prints it, the findings not fixed with the refusal, and the
// findings that need a rewrite.
func TestFixFiles_JSON(t *testing.T) {
	f := newFixFixture(t)

	res, err := f.app.FixFiles(f.command(t, nil), FixOptions{})
	require.NoError(t, err)
	raw, err := json.Marshal(res)
	require.NoError(t, err)
	var wire struct {
		Schema string `json:"schema"`
		Fixed  int    `json:"fixed"`
		Files  []struct {
			File   string `json:"file"`
			Doc    string `json:"doc"`
			Fixed  int    `json:"fixed"`
			Pairs  []struct{ From, To string }
			Result struct {
				Schema string `json:"schema"`
				Status string `json:"status"`
			} `json:"result"`
		} `json:"files"`
		NotFixed []struct {
			Finding struct {
				Rule string `json:"rule"`
			} `json:"finding"`
			Reason string `json:"reason"`
			Error  struct {
				Code string `json:"code"`
			} `json:"error"`
		} `json:"not_fixed"`
		NeedsRewrite []struct {
			Rule string `json:"rule"`
		} `json:"needs_rewrite"`
		Remaining struct {
			Failing int `json:"failing"`
		} `json:"remaining"`
	}
	require.NoError(t, json.Unmarshal(raw, &wire), "%s", raw)
	assert.Equal(t, FixResultSchemaID, wire.Schema)
	assert.Equal(t, 4, wire.Fixed)
	require.Len(t, wire.Files, 2)
	assert.Equal(t, change.ResultSchemaID, wire.Files[0].Result.Schema)
	assert.Equal(t, "applied", wire.Files[0].Result.Status)
	require.Len(t, wire.NotFixed, 1)
	assert.Equal(t, "terms.vocabulary", wire.NotFixed[0].Finding.Rule)
	assert.Equal(t, "guard", wire.NotFixed[0].Error.Code)
	assert.Equal(t, "another fix changes the same words", wire.NotFixed[0].Reason)
	require.Len(t, wire.NeedsRewrite, 1)
	assert.Equal(t, 1, wire.Remaining.Failing)
}

// kapi fix exits 0 when every fix landed, also when findings with no fix
// remain, and when there is nothing to fix.
func TestRunFix_ExitsZeroWhenEveryFixLanded(t *testing.T) {
	f := newFixFixture(t)

	var out bytes.Buffer
	require.NoError(t, f.app.RunFix(f.command(t, &out), FixOptions{Paths: []string{"strings/en.json"}}))
	assert.Equal(t, "1 fixed in 1 file\n  strings/en.json  1 fixed: utilize → use\nkapi check: no failing findings\n", out.String())
	assert.Equal(t, fixStringsFixed, fixedBytes(t, f.strs))
	assert.Equal(t, fixGuide, fixedBytes(t, f.guide), "a file kapi fix was not given is not written")

	out.Reset()
	require.NoError(t, f.app.RunFix(f.command(t, &out), FixOptions{Paths: []string{"strings/en.json"}}))
	assert.Equal(t, "Nothing to fix: no failing findings.\nkapi check: no failing findings\n", out.String())
}

// A check that did not run exits as kapi check does, 4, and writes nothing.
func TestRunFix_CheckThatDidNotRun(t *testing.T) {
	f := newFixFixture(t)
	empty := filepath.Join(f.root, "docs", "empty.md")
	require.NoError(t, os.WriteFile(empty, nil, 0o644))

	err := f.app.RunFix(f.command(t, nil), FixOptions{Paths: []string{"docs/empty.md"}})
	require.ErrorIs(t, err, ErrCheckNotRun)
	assert.Equal(t, ExitNotRun, ExitCode(nil, err))
}

// The file of a translation, named explicitly, gets no fix: the check holds
// its words to the source language's rules, and the change service reads the
// file as the translation. Its finding is listed as not fixed, with where to
// act on it, and the file stays as it is.
func TestFixFiles_ANamedTranslationIsNotWritten(t *testing.T) {
	f := newFixFixture(t)

	var out bytes.Buffer
	err := f.app.RunFix(f.command(t, &out), FixOptions{Paths: []string{"docs/fr/guide.md"}})
	assert.Equal(t, ExitError, ExitCode(nil, err))
	assert.Contains(t, out.String(), "  docs/fr/guide.md guide/p \"utilize\": a translation's file; edit the source or review it in kapi status --review\n")
	assert.Equal(t, fixFrench, fixedBytes(t, f.french))

	res, err := f.app.FixFiles(f.command(t, nil), FixOptions{Paths: []string{"docs/fr/guide.md"}})
	require.NoError(t, err)
	assert.Equal(t, 0, res.Fixed)
	assert.Empty(t, res.Files)
	assert.Empty(t, res.NeedsRewrite)
	require.Len(t, res.NotFixed, 1)
	assert.Equal(t, "terms.vocabulary", res.NotFixed[0].Finding.Rule)
	assert.Equal(t, fixReasonTranslation, res.NotFixed[0].Reason)
}

// A file the change service cannot write without changing bytes beside the
// fixed words is not written. The JSON writer patches an edited value only
// when it can split the value into its characters; an escape JSON does not
// define (\x41) is read as its two characters, so the value is encoded whole
// and its backslash respelled. kapi fix lists the fix as not fixed and leaves
// the file as it is.
func TestFixFiles_AFileWrittenWithOtherChangesIsNotWritten(t *testing.T) {
	f := newFixFixture(t)
	escaped := filepath.Join(f.root, "other", "cafe.json")
	const content = "{\n  \"title\": \"Please utilize the \\x41PI\"\n}\n"
	require.NoError(t, os.MkdirAll(filepath.Dir(escaped), 0o755))
	require.NoError(t, os.WriteFile(escaped, []byte(content), 0o644))

	var out bytes.Buffer
	err := f.app.RunFix(f.command(t, &out), FixOptions{Paths: []string{"other/cafe.json"}})
	assert.Equal(t, ExitError, ExitCode(nil, err))
	assert.Equal(t, content, fixedBytes(t, escaped), "the file is not written")
	assert.Contains(t, out.String(), "  other/cafe.json title \"utilize\": kapi cannot write this file without changing other bytes\n")

	res, err := f.app.FixFiles(f.command(t, nil), FixOptions{Paths: []string{"other/cafe.json"}, DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, 0, res.Fixed)
	require.Len(t, res.NotFixed, 1)
	assert.Equal(t, fixReasonOtherBytes, res.NotFixed[0].Reason)
}

// A block that changed between the check and the write is refused by the
// change service as stale, not written over: its fixes are listed as not
// fixed, the edit made in between stays, and the fixes of other blocks land.
func TestFixFiles_AStaleBlockIsRefusedNotForced(t *testing.T) {
	f := newFixFixture(t)
	cmd := f.command(t, nil)
	report, err := f.app.ComputeCheck(cmd, []string{"docs/guide.md"})
	require.NoError(t, err)

	edited := strings.Replace(fixGuide, "Simply send", "Then simply send", 1)
	require.NoError(t, os.WriteFile(f.guide, []byte(edited), 0o644))

	res, err := f.app.fixReport(cmd, FixOptions{Paths: []string{"docs/guide.md"}}, report)
	require.NoError(t, err)
	var stale []string
	for _, u := range res.NotFixed {
		if u.Error != nil && u.Error.Code == change.CodeStale {
			stale = append(stale, u.Finding.Location.Snippet)
		}
	}
	assert.Equal(t, []string{"e-mail", "mail address"}, stale, "both fixes of the edited block are refused as stale: %+v", res.NotFixed)
	assert.Equal(t, 2, res.Fixed, "the block nobody edited is fixed")
	assert.Equal(t, strings.Replace(edited, "**utilize** the widget and utilize it", "**use** the widget and use it", 1), fixedBytes(t, f.guide))
}

// No finding kapi check raises reaches the ambiguous-quote refusal: every word
// rule's finding carries the run range of its words (profile.HitsToFindings
// over the block's runs), so its fix names the words by position, and
// check.Fix falls back to a quoted find only for a finding with no range. The
// refusal is covered where a find is sent (core/change).

// onlyPairsDiffer accepts a text that differs from the original in the fixed
// words alone, and refuses one that differs anywhere else.
func TestOnlyPairsDiffer(t *testing.T) {
	use := []FixPair{{"utilize", "use"}}
	assert.True(t, onlyPairsDiffer("We utilize it.", "We use it.", use))
	assert.True(t, onlyPairsDiffer("utilize and utilize", "use and use", []FixPair{{"utilize", "use"}, {"utilize", "use"}}))
	assert.True(t, onlyPairsDiffer("an e-mail and a login", "an email and a sign in", []FixPair{{"login", "sign in"}, {"e-mail", "email"}}))
	assert.False(t, onlyPairsDiffer("We utilize  it.", "We use it.", use), "a collapsed space")
	assert.False(t, onlyPairsDiffer("caf\\u00e9 utilize", "café use", use), "a decoded escape")
	assert.False(t, onlyPairsDiffer("We utilize it.", "We utilize it.", use), "a fix that changed nothing")
	assert.False(t, onlyPairsDiffer("<p>utilize</p>", "<meta charset=\"utf-8\"><p>use</p>", use), "an added element")
}

// A form of a rejected word takes the matching form of the word to use, and a
// form the rule gives no counterpart for is left for a person. The rules reach
// kapi fix through the project's terms and through a voice file alike.
func TestFixFiles_AFormTakesTheMatchingForm(t *testing.T) {
	const voice = `name: Forms Voice
terms:
  - term: client
    forms: [clients]
    replacement: guest
    replacement_forms: [guests]
  - term: vendor
    forms: [vendors]
    replacement: supplier
`
	const (
		guide = "Clients book online. Each client gets a mail, and clients' vendors do too.\n\nAsk your vendor.\n"
		fixed = "Guests book online. Each guest gets a mail, and guests' vendors do too.\n\nAsk your supplier.\n"
	)
	check := func(t *testing.T, res *FixResult, path string) {
		t.Helper()
		assert.Equal(t, fixed, fixedBytes(t, path))
		assert.Equal(t, 4, res.Fixed)
		assert.Empty(t, res.NotFixed)
		require.Len(t, res.NeedsRewrite, 1)
		left := res.NeedsRewrite[0]
		assert.Equal(t, "vendors", left.Location.Snippet)
		assert.Nil(t, left.Fix)
		assert.Equal(t, `Use the matching form of "supplier" instead`, left.Suggestion)
		require.NotNil(t, res.Remaining)
		assert.Equal(t, 1, res.Remaining.Failing)
	}

	t.Run("in a project", func(t *testing.T) {
		f := newFixFixture(t)
		require.NoError(t, os.WriteFile(layoutVoicePath(t, f.root), []byte(voice), 0o644))
		readProjectContext(t, f.root)
		require.NoError(t, os.WriteFile(f.guide, []byte(guide), 0o644))
		res, err := f.app.FixFiles(f.command(t, nil), FixOptions{Paths: []string{f.guide}})
		require.NoError(t, err)
		check(t, res, f.guide)
	})

	t.Run("with a voice file", func(t *testing.T) {
		isolateCheckExecution(t)
		dir := t.TempDir()
		t.Chdir(dir)
		require.NoError(t, os.WriteFile("voice.yaml", []byte(voice), 0o644))
		require.NoError(t, os.WriteFile("guide.md", []byte(guide), 0o644))
		app := &App{SourceLang: "en"}
		t.Cleanup(app.Shutdown)
		cmd := commitCommand(t, "")
		cmd.Flags().String("profile-file", "voice.yaml", "")
		res, err := app.FixFiles(cmd, FixOptions{Paths: []string{"guide.md"}})
		require.NoError(t, err)
		check(t, res, "guide.md")
	})
}

// Words in capitals get the word to use in capitals. The replacement of an
// acronym that the rule lists, and one with capitals of its own, are written as
// the rules have them. The rules reach kapi fix through the project's terms and
// through a voice file alike.
func TestFixFiles_WordsInCapitals(t *testing.T) {
	const voice = `name: Capitals Voice
terms:
  - term: utilize
    replacement: use
  - term: client
    forms: [clients]
    replacement: guest
    replacement_forms: [guests]
  - term: TM
    replacement: content memory
  - term: phone app
    replacement: iPhone app
    case_sensitive: false
`
	const (
		guide = "# UTILIZE IT\n\nCLIENTS UTILIZE THE TM. Utilize it.\n\n- PHONE APP\n"
		fixed = "# USE IT\n\nGUESTS USE THE content memory. Use it.\n\n- iPhone app\n"
	)

	t.Run("in a project", func(t *testing.T) {
		f := newFixFixture(t)
		require.NoError(t, os.WriteFile(layoutVoicePath(t, f.root), []byte(voice), 0o644))
		readProjectContext(t, f.root)
		require.NoError(t, os.WriteFile(f.guide, []byte(guide), 0o644))
		res, err := f.app.FixFiles(f.command(t, nil), FixOptions{Paths: []string{f.guide}})
		require.NoError(t, err)
		assert.Equal(t, fixed, fixedBytes(t, f.guide))
		assert.Empty(t, res.NotFixed)
		assert.Empty(t, res.NeedsRewrite)
	})

	// The capitals are those of the language of the text.
	for lang, file := range map[model.LocaleID][3]string{
		"en": {voice, guide, fixed},
		"de": {"name: V\nterms:\n  - term: gasse\n    replacement: straße\n", "# DIE GASSE\n\nDie Gasse.\n", "# DIE STRASSE\n\nDie Straße.\n"},
		"tr": {"name: V\nterms:\n  - term: vazgeç\n    replacement: iptal\n", "# VAZGEÇ\n\nVazgeç.\n", "# İPTAL\n\nİptal.\n"},
	} {
		t.Run("with a voice file, "+string(lang), func(t *testing.T) {
			isolateCheckExecution(t)
			t.Chdir(t.TempDir())
			require.NoError(t, os.WriteFile("voice.yaml", []byte(file[0]), 0o644))
			require.NoError(t, os.WriteFile("guide.md", []byte(file[1]), 0o644))
			app := &App{SourceLang: string(lang)}
			t.Cleanup(app.Shutdown)
			cmd := commitCommand(t, "")
			cmd.Flags().String("profile-file", "voice.yaml", "")
			_, err := app.FixFiles(cmd, FixOptions{Paths: []string{"guide.md"}})
			require.NoError(t, err)
			assert.Equal(t, file[2], fixedBytes(t, "guide.md"))
		})
	}
}

// A word beside a line break is found and written, and the break stays.
func TestFixFiles_AWordBesideALineBreak(t *testing.T) {
	const voice = "name: Breaks Voice\nterms:\n  - term: client\n    replacement: guest\n"
	files := map[string][2]string{
		"page.html":   {"<p>One<br>client<br/>and more</p>\n", "<p>One<br>guest<br/>and more</p>\n"},
		"guide.md":    {"One<br>client<br/>more\n\nOne  \nclient and\\\nclient more\n", "One<br>guest<br/>more\n\nOne  \nguest and\\\nguest more\n"},
		"strings.xml": {"<resources><string name=\"a\">One<br/>client</string></resources>\n", "<resources><string name=\"a\">One<br/>guest</string></resources>\n"},
	}
	for name, file := range files {
		t.Run(name, func(t *testing.T) {
			isolateCheckExecution(t)
			t.Chdir(t.TempDir())
			require.NoError(t, os.WriteFile("voice.yaml", []byte(voice), 0o644))
			require.NoError(t, os.WriteFile(name, []byte(file[0]), 0o644))
			app := &App{SourceLang: "en"}
			t.Cleanup(app.Shutdown)
			cmd := commitCommand(t, "")
			cmd.Flags().String("profile-file", "voice.yaml", "")
			res, err := app.FixFiles(cmd, FixOptions{Paths: []string{name}})
			require.NoError(t, err)
			assert.Equal(t, file[1], fixedBytes(t, name))
			assert.Empty(t, res.NotFixed)
			assert.Empty(t, res.NeedsRewrite)
		})
	}
}
