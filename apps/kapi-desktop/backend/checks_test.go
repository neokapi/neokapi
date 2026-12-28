package backend

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// houseVoiceYAML is the fixture profile: one forbidden term, "utilize" → "use".
const houseVoiceYAML = `id: house
name: House Style
vocabulary:
  forbidden_terms:
    - term: utilize
      replacement: use
`

// setupCheckProject writes a project with one JSON content file and the house
// voice profile bound as the project default, reads its context in, and opens
// it. Returns the tab ID and the absolute path of the source JSON file.
func setupCheckProject(t *testing.T, app *App, sourceJSON string) (tabID, srcPath string) {
	t.Helper()
	return setupCheckProjectVoiced(t, app, sourceJSON, houseVoiceYAML)
}

// setupCheckProjectVoiced is setupCheckProject with the profile the project
// binds spelled out. An empty voiceYAML binds no voice at all, for the runs
// that assert a project with nothing to check against.
//
// The profile is written to the checkout and then read into the project's
// store, which is where a gate resolves it from.
func setupCheckProjectVoiced(t *testing.T, app *App, sourceJSON, voiceYAML string) (tabID, srcPath string) {
	t.Helper()
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "locales")
	require.NoError(t, os.MkdirAll(srcDir, 0o755))

	srcPath = filepath.Join(srcDir, "en.json")
	require.NoError(t, os.WriteFile(srcPath, []byte(sourceJSON), 0o644))

	proj := &project.KapiProject{
		Version:  project.CurrentVersion,
		Defaults: project.Defaults{SourceLanguage: "en"},
		Collections: []project.Collection{
			{Path: "locales/en.json", Target: "locales/{lang}.json"},
		},
	}
	if voiceYAML != "" {
		// The import reads the profile from the layout and binds it by name.
		require.NoError(t, os.MkdirAll(filepath.Join(dir, project.StateDirName), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, project.RelStatePath("voice.yaml")), []byte(voiceYAML), 0o644))
	}
	projPath := filepath.Join(dir, "proj.kapi")
	require.NoError(t, project.Save(projPath, proj))
	readContextAt(t, projPath)

	tab, err := app.OpenProject(projPath)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	return tab.ID, srcPath
}

func TestRunChecksFindsVoiceVocab(t *testing.T) {
	app := newTestApp(t)
	tabID, _ := setupCheckProject(t, app, `{"greeting":"Please utilize the dashboard"}`)

	res, err := app.RunChecks(tabID, ProjectFilter{})
	require.NoError(t, err)
	require.NotNil(t, res)

	// A forbidden term fails the check and lowers the score.
	assert.False(t, res.Pass, "a forbidden term is a failing finding")
	assert.Less(t, res.Score, 100, "the forbidden term should lower the roll-up score")

	require.Len(t, res.Files, 1)
	findings := res.Files[0].Findings
	require.NotEmpty(t, findings)

	var vocab *DesktopFinding
	for i := range findings {
		if findings[i].OriginalText == "utilize" {
			vocab = &findings[i]
			break
		}
	}
	require.NotNil(t, vocab, "expected a finding on the forbidden term %q", "utilize")
	assert.Equal(t, "source", vocab.Field)
	assert.Equal(t, "en", vocab.Locale, "a source-side finding carries the project's source locale")
	assert.Equal(t, "use", vocab.Replacement)
	require.NotEmpty(t, vocab.Fix, "a forbidden term with a replacement carries the operation that applies it")
	var fix change.Op
	require.NoError(t, json.Unmarshal([]byte(vocab.Fix), &fix), "the fix is a kapi.change/v1 operation")
	assert.Equal(t, change.KindReplaceText, fix.Kind)
	assert.Equal(t, change.Ref{Doc: "locales/en.json", Block: "greeting"}, fix.At)
	assert.NotEmpty(t, vocab.BlockID)
	// The finding travels with the text it was raised on, so the panel can show
	// the words in place with the position marked over them.
	assert.Equal(t, "Please utilize the dashboard", model.RunsText(vocab.SourceRuns))
	assert.Empty(t, vocab.TargetRuns, "a source-side finding names no target")
	assert.Equal(t, "utilize", model.RunsText(vocab.Position.ExtractRuns(vocab.SourceRuns)),
		"the position marks the offending words in the source runs")
}

func TestRunChecksTargetFindingCarriesTargetLocale(t *testing.T) {
	app := newTestApp(t)
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "locales")
	require.NoError(t, os.MkdirAll(srcDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(srcDir, "en.json"),
		[]byte(`{"greeting":"Hello {name}"}`), 0o644))
	// The target drops the placeholder, a placeholder-integrity finding.
	require.NoError(t, os.WriteFile(
		filepath.Join(srcDir, "de-DE.json"),
		[]byte(`{"greeting":"Hallo"}`), 0o644))

	proj := &project.KapiProject{
		Version:  project.CurrentVersion,
		Defaults: project.Defaults{SourceLanguage: "en"},
		Collections: []project.Collection{
			{Path: "locales/en.json", Target: "locales/{lang}.json"},
		},
	}
	projPath := filepath.Join(dir, "proj.kapi")
	require.NoError(t, project.Save(projPath, proj))

	tab, err := app.OpenProject(projPath)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })

	res, err := app.RunChecks(tab.ID, ProjectFilter{Languages: []string{"de-DE"}})
	require.NoError(t, err)
	require.Len(t, res.Files, 1)

	var placeholder *DesktopFinding
	for i := range res.Files[0].Findings {
		if res.Files[0].Findings[i].Field == "target" {
			placeholder = &res.Files[0].Findings[i]
			break
		}
	}
	require.NotNil(t, placeholder, "the de-DE translation dropped {name}")
	assert.Equal(t, "de-DE", placeholder.Locale, "a target-side finding carries the checked target locale")
	// Both sides travel with a target-side finding: the source the position is
	// anchored to, and the target the finding is about.
	assert.Equal(t, "Hello {name}", model.RunsText(placeholder.SourceRuns))
	assert.Equal(t, "Hallo", model.RunsText(placeholder.TargetRuns))
}

// applyFix sends a finding's fix to Apply, as the Checks panel does.
func applyFix(t *testing.T, app *App, tabID string, f DesktopFinding) change.Result {
	t.Helper()
	require.NotEmpty(t, f.Fix, "the finding carries a fix")
	raw, err := app.Apply(tabID, `{"ops": [`+f.Fix+`]}`)
	require.NoError(t, err)
	var res change.Result
	require.NoError(t, json.Unmarshal([]byte(raw), &res))
	return res
}

// fixableFinding is the first finding of a run that carries a fix.
func fixableFinding(t *testing.T, res *CheckRunResult) DesktopFinding {
	t.Helper()
	for _, file := range res.Files {
		for _, f := range file.Findings {
			if f.Fix != "" {
				return f
			}
		}
	}
	require.FailNow(t, "expected a finding with a fix")
	return DesktopFinding{}
}

func TestCheckFixAppliesThroughTheChangeService(t *testing.T) {
	app := newTestApp(t)
	tabID, srcPath := setupCheckProject(t, app, `{"greeting":"Please utilize the dashboard"}`)

	res, err := app.RunChecks(tabID, ProjectFilter{})
	require.NoError(t, err)
	vocab := fixableFinding(t, res)

	applied := applyFix(t, app, tabID, vocab)
	require.Equal(t, change.SetApplied, applied.Status, "%+v", applied.Ops)
	require.NotNil(t, applied.Record, "the fix is recorded as the person's edit")

	// The file on disk now uses the preferred term.
	data, rerr := os.ReadFile(srcPath)
	require.NoError(t, rerr)
	assert.Contains(t, string(data), "use the dashboard")
	assert.NotContains(t, string(data), "utilize")

	// Re-running checks resolves the finding.
	res2, err := app.RunChecks(tabID, ProjectFilter{})
	require.NoError(t, err)
	require.Len(t, res2.Files, 1)
	for _, f := range res2.Files[0].Findings {
		assert.NotEqual(t, "utilize", f.OriginalText, "the forbidden term should be gone after the fix")
	}
	assert.Equal(t, 100, res2.Score, "score should be perfect once the only finding is fixed")
}

// A fix inside a formatted block keeps the markup around the words it
// replaces: it names the words by their run range, never by rewriting the
// block as plain text.
func TestCheckFixKeepsTheMarkupOfAFormattedBlock(t *testing.T) {
	app := newTestApp(t)
	tab := setupMarkupBlock(t, app, `<html><body><p>Please <b>utilize</b> it</p></body></html>`, houseVoiceYAML)

	res, err := app.RunChecks(tab.tabID, ProjectFilter{})
	require.NoError(t, err)
	applied := applyFix(t, app, tab.tabID, fixableFinding(t, res))
	require.Equal(t, change.SetApplied, applied.Status, "%+v", applied.Ops)

	data, err := os.ReadFile(tab.path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "<p>Please <b>use</b> it</p>")
}

// Words with a link among them get no fix: the replacement is plain text, and
// applying it would delete the link with the words. The finding is still
// reported, for the person to edit.
func TestCheckFixIsNotOfferedForWordsThatSpanALink(t *testing.T) {
	app := newTestApp(t)
	voice := `id: house
name: House Style
vocabulary:
  forbidden_terms:
    - term: read the setup guide
      replacement: follow the setup guide
`
	tab := setupMarkupBlock(t, app,
		`<html><body><p>First read the <a href="https://example.com/setup">setup guide</a> carefully.</p></body></html>`, voice)

	res, err := app.RunChecks(tab.tabID, ProjectFilter{})
	require.NoError(t, err)
	var found *DesktopFinding
	for _, file := range res.Files {
		for i, f := range file.Findings {
			if f.OriginalText == "read the setup guide" {
				found = &file.Findings[i]
			}
		}
	}
	require.NotNil(t, found, "the check reports the words: %+v", res.Files)
	assert.Empty(t, found.Fix, "a fix over the link would delete it")
}

// A fix names the revision the check read; a block that changed since is
// refused with the text it holds now, and the file is left as the other
// writer left it.
func TestCheckFixOnAChangedBlockIsStale(t *testing.T) {
	app := newTestApp(t)
	tabID, srcPath := setupCheckProject(t, app, `{"greeting":"Please utilize the dashboard"}`)
	res, err := app.RunChecks(tabID, ProjectFilter{})
	require.NoError(t, err)
	vocab := fixableFinding(t, res)

	changed := `{"greeting":"Please do utilize the dashboard"}`
	require.NoError(t, os.WriteFile(srcPath, []byte(changed), 0o644))
	applied := applyFix(t, app, tabID, vocab)
	require.Equal(t, change.SetRefused, applied.Status)
	require.NotNil(t, applied.Ops[0].Error)
	assert.Equal(t, change.CodeStale, applied.Ops[0].Error.Code)
	require.NotNil(t, applied.Ops[0].Current)
	assert.Equal(t, "Please do utilize the dashboard", applied.Ops[0].Current.Text)
	data, err := os.ReadFile(srcPath)
	require.NoError(t, err)
	assert.Equal(t, changed, string(data))
}

type markupFixture struct {
	tabID   string
	path    string
	blockID string
}

// setupMarkupBlock writes an HTML file, page, whose paragraph holds inline
// markup (so the block has multiple runs) under the voice voiceYAML, opens the
// project, and returns the block id of that paragraph.
func setupMarkupBlock(t *testing.T, app *App, page, voiceYAML string) markupFixture {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "page.html")
	require.NoError(t, os.WriteFile(path, []byte(page), 0o644))

	proj := &project.KapiProject{
		Version:     project.CurrentVersion,
		Defaults:    project.Defaults{SourceLanguage: "en"},
		Collections: []project.Collection{{Path: "page.html"}},
	}
	require.NoError(t, os.MkdirAll(filepath.Join(dir, project.StateDirName), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, project.RelStatePath("voice.yaml")), []byte(voiceYAML), 0o644))
	projPath := filepath.Join(dir, "proj.kapi")
	require.NoError(t, project.Save(projPath, proj))
	readContextAt(t, projPath)
	tab, err := app.OpenProject(projPath)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })

	// Read the block to learn its ID and confirm it is multi-run.
	blocks, err := app.readBlocksForChecks(context.Background(), path, "", nil, "en")
	require.NoError(t, err)
	require.NotEmpty(t, blocks)
	var multi *model.Block
	for _, b := range blocks {
		if len(b.SourceRuns()) > 1 {
			multi = b
			break
		}
	}
	require.NotNil(t, multi, "expected a block with inline markup (multiple runs)")
	return markupFixture{tabID: tab.ID, path: path, blockID: multi.ID}
}

// TestResolveTargetPathMatchesRunner asserts that the checks panel resolves
// translated-file paths through the same canonical resolver the runner uses
// (project.ResolveTargetPath), so checks probe exactly the paths the runner
// writes, including item bases, multi-segment `**` globs, and directory
// targets that the old hand-rolled expansion mishandled.
func TestResolveTargetPathMatchesRunner(t *testing.T) {
	root := t.TempDir()
	projPath := filepath.Join(root, "proj.kapi")

	cases := []struct {
		name     string
		itemPath string
		base     string
		target   string
		relative string // source path relative to the project root
		lang     string
		want     string // expected path relative to the project root
	}{
		{
			name:     "lang template",
			itemPath: "locales/en.json",
			target:   "locales/{lang}.json",
			relative: "locales/en.json",
			lang:     "fr",
			want:     filepath.Join("locales", "fr.json"),
		},
		{
			name:     "base dir with directory target mirrors subtree",
			itemPath: "src/**/*.md",
			base:     "src",
			target:   "out/{lang}/",
			relative: filepath.Join("src", "docs", "guide.md"),
			lang:     "fr",
			want:     filepath.Join("out", "fr", "docs", "guide.md"),
		},
		{
			name:     "multi-segment glob with star target",
			itemPath: "content/**/*.md",
			target:   "translated/{lang}/*.md",
			relative: filepath.Join("content", "blog", "post.md"),
			lang:     "de",
			want:     filepath.Join("translated", "de", "post.md"),
		},
		{
			name:     "multi-segment glob with relpath token",
			itemPath: "content/**/*.md",
			target:   "translated/{lang}/{relpath}",
			relative: filepath.Join("content", "blog", "post.md"),
			lang:     "de",
			want:     filepath.Join("translated", "de", "blog", "post.md"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := &project.ContentItem{Path: tc.itemPath, Base: tc.base, Target: tc.target}
			op := &openProject{
				ID:   "tab",
				Path: projPath,
				Project: &project.KapiProject{
					Version:  project.CurrentVersion,
					Defaults: project.Defaults{SourceLanguage: "en"},
					Collections: []project.Collection{
						{Path: tc.itemPath, Target: tc.target},
					},
				},
			}
			app := &App{projects: map[string]*openProject{"tab": op}}

			rf := project.ResolvedFile{
				Path:     filepath.Join(root, tc.relative),
				Relative: tc.relative,
				Item:     item,
			}

			got := app.resolveTargetPath(rf, op, tc.lang)
			assert.Equal(t, filepath.Join(root, tc.want), got)

			// Parity with the canonical resolver, the same
			// project.ResolveTargetPath the flow runner now reaches through
			// the shared cli orchestrator (cli.App.RunFlowAllLocales), so
			// checks-side and runner-side resolution cannot diverge.
			relSlash := filepath.ToSlash(tc.relative)
			resolved, err := project.ResolveTargetPath(tc.itemPath, tc.base, tc.target, relSlash, tc.lang)
			require.NoError(t, err)
			canonical := filepath.Join(root, resolved)
			assert.Equal(t, canonical, got, "checks-side resolution must equal project.ResolveTargetPath")
		})
	}
}

// TestResolveTargetPathNoTemplate covers the empty cases: no item or no target
// template means no path to probe.
func TestResolveTargetPathNoTemplate(t *testing.T) {
	app := &App{}
	op := &openProject{Path: filepath.Join(t.TempDir(), "proj.kapi")}
	assert.Empty(t, app.resolveTargetPath(project.ResolvedFile{Relative: "a.json"}, op, "fr"))
	assert.Empty(t, app.resolveTargetPath(project.ResolvedFile{Relative: "a.json", Item: &project.ContentItem{Path: "a.json"}}, op, "fr"))
}

// TestRunChecksReportsWhatItCouldNotRead covers the files a run meets and
// cannot read, which it reports as `kapi check` does. A source that cannot be
// read is a failing finding, so the run never shows a pass over it. A
// directory where a translation belongs holds no translation, as every
// measurement of the project reads it, so the translation is pending work.
func TestRunChecksReportsWhatItCouldNotRead(t *testing.T) {
	t.Run("source", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("requires POSIX read permissions as an unprivileged user")
		}
		app := newTestApp(t)
		tabID, src := setupCheckProject(t, app, `{"greeting":"Hello world"}`)
		require.NoError(t, os.Chmod(src, 0o000))
		t.Cleanup(func() { _ = os.Chmod(src, 0o644) })
		result, err := app.RunChecks(tabID, ProjectFilter{})
		require.NoError(t, err)
		assert.Equal(t, "failed", result.Verdict, "an unread source never reads as a pass")
		require.Len(t, result.Files, 1)
		require.Len(t, result.Files[0].Findings, 1)
		assert.Equal(t, "structure", result.Files[0].Findings[0].Check)
		assert.True(t, result.Files[0].Findings[0].Fails)
	})
	t.Run("target", func(t *testing.T) {
		app := newTestApp(t)
		tabID, src := setupCheckProject(t, app, `{"greeting":"Hello world"}`)
		require.NoError(t, os.Mkdir(filepath.Join(filepath.Dir(src), "fr.json"), 0o755))
		result, err := app.RunChecks(tabID, ProjectFilter{Languages: []string{"fr"}})
		require.NoError(t, err)
		for _, f := range result.Files {
			for _, d := range f.Findings {
				assert.NotEqual(t, "target", d.Field, "a directory holds no translation to check: %s", d.Message)
			}
		}
	})
}

// TestRunChecksResolvesAVoiceBoundByName: a recipe that names its profile
// instead of pointing at a file has nothing in the checkout to fall back on,
// so the panel produces vocabulary findings only when the run asks the
// project's voice store for the profile the recipe names.
func TestRunChecksResolvesAVoiceBoundByName(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "locales")
	require.NoError(t, os.MkdirAll(srcDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "en.json"),
		[]byte(`{"greeting":"Please utilize the dashboard"}`), 0o644))

	// The profile reaches the store through the layout an import reads; the
	// recipe then selects it by the id it was filed under.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, project.StateDirName), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, project.RelStatePath("voice.yaml")), []byte(houseVoiceYAML), 0o644))

	projPath := filepath.Join(dir, "proj.kapi")
	require.NoError(t, project.Save(projPath, &project.KapiProject{
		Version: project.CurrentVersion,
		Defaults: project.Defaults{
			SourceLanguage: "en",
			Voice:          &project.VoiceBinding{Profile: "house"},
		},
		Collections: []project.Collection{
			{Path: "locales/en.json", Target: "locales/{lang}.json"},
		},
	}))
	readContextAt(t, projPath)

	app := newTestApp(t)
	tab, err := app.OpenProject(projPath)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })

	res, err := app.RunChecks(tab.ID, ProjectFilter{})
	require.NoError(t, err)
	require.Len(t, res.Files, 1)
	require.NotEmpty(t, res.Files[0].Findings, "the named profile governs the file")
	assert.Equal(t, "utilize", res.Files[0].Findings[0].Rule)
	assert.Equal(t, "terms", res.Files[0].Findings[0].Check)
}

// TestRunChecksIgnoresAMalformedProfileInTheCheckout: a gate answers from the
// store, so a voice profile the checkout cannot parse changes nothing about
// the run.
func TestRunChecksIgnoresAMalformedProfileInTheCheckout(t *testing.T) {
	app := newTestApp(t)
	tabID, src := setupCheckProject(t, app, `{"greeting":"Please utilize the dashboard"}`)
	require.NoError(t, os.WriteFile(
		filepath.Join(filepath.Dir(filepath.Dir(src)), "voice.yaml"), []byte(`tone: [`), 0o644))

	res, err := app.RunChecks(tabID, ProjectFilter{})
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Len(t, res.Files, 1)
	assert.NotEmpty(t, res.Files[0].Findings, "the stored profile still governs the file")
}

func TestRunChecksAbsentTargetRemainsPendingWork(t *testing.T) {
	app := newTestApp(t)
	tabID, _ := setupCheckProject(t, app, `{"greeting":"Hello world"}`)
	result, err := app.RunChecks(tabID, ProjectFilter{Languages: []string{"fr"}})
	require.NoError(t, err)
	assert.True(t, result.Pass)
}

// TestRunChecksVerdictRecordsCanaries asserts a clean run passes with the proof
// that its checker could fail: the voice analyzer caught its canary.
func TestRunChecksVerdictRecordsCanaries(t *testing.T) {
	app := newTestApp(t)
	tabID, _ := setupCheckProject(t, app, `{"greeting":"Hello world"}`)

	res, err := app.RunChecks(tabID, ProjectFilter{})
	require.NoError(t, err)
	assert.Equal(t, "passed", res.Verdict)
	assert.True(t, res.Pass)
	assert.Empty(t, res.DidNotRunCause)
}

// TestRunChecksNeverPassesOverNothing verifies that empty content is reported
// as not checked rather than passing. Content with blocks is always checked:
// the hygiene analyzer runs over every file and proves it can fail, as it does
// for `kapi check`, so a project with no voice and no terms still has a
// verdict.
func TestRunChecksNeverPassesOverNothing(t *testing.T) {
	t.Run("content with no blocks", func(t *testing.T) {
		app := newTestApp(t)
		tabID, _ := setupCheckProject(t, app, `{}`)
		res, err := app.RunChecks(tabID, ProjectFilter{})
		require.NoError(t, err)
		assert.Equal(t, "did_not_run", res.Verdict)
		assert.False(t, res.Pass)
		assert.Equal(t, "nothing_to_check", res.DidNotRunCause)
	})

	t.Run("no voice profile and no languages", func(t *testing.T) {
		app := newTestApp(t)
		tabID, _ := setupCheckProjectVoiced(t, app, `{"greeting":"Hello world"}`, "")
		res, err := app.RunChecks(tabID, ProjectFilter{})
		require.NoError(t, err)
		assert.Equal(t, "passed", res.Verdict, "the hygiene analyzer checked the content")
		assert.Empty(t, res.DidNotRunCause)
	})

	t.Run("a voice profile with nothing to catch", func(t *testing.T) {
		app := newTestApp(t)
		tabID, _ := setupCheckProjectVoiced(t, app, `{"greeting":"Hello world"}`,
			"id: house\nname: House Style\n")
		res, err := app.RunChecks(tabID, ProjectFilter{})
		require.NoError(t, err)
		assert.Equal(t, "passed", res.Verdict, "the hygiene analyzer checked the content")
		assert.Empty(t, res.DidNotRunCause)
	})
}

// A run names the files it found no text in. A project of such files alone did
// not run, and stays so once the one failing finding, in a title, is fixed.
func TestRunChecksNamesFilesWithNoContent(t *testing.T) {
	app := newTestApp(t)
	tabID, src := setupCheckProject(t, app, `{}`)
	res, err := app.RunChecks(tabID, ProjectFilter{})
	require.NoError(t, err)
	want := []check.NoContentFile{{Path: "locales/en.json"}}
	assert.Equal(t, want, res.NoContent)
	assert.Equal(t, []string{"locales/en.json contains no text kapi can read"}, res.DidNotRun)

	failed := &CheckRunResult{Verdict: "failed", NoContent: want,
		Files: []CheckFileResult{{Path: src, Findings: []DesktopFinding{{Category: "vocabulary", Fails: true}}}}}
	op := app.getOpenProject(tabID)
	op.recordCheck(failed, time.Now())
	op.replaceCheckedFile(src, &CheckRunResult{Files: []CheckFileResult{{Path: src}}})
	last, err := app.LastProjectChecks(tabID)
	require.NoError(t, err)
	assert.Equal(t, "did_not_run", last.Verdict)
	assert.False(t, last.Pass)
	assert.Equal(t, check.CauseNothingToCheck, last.DidNotRunCause)
	assert.Equal(t, res.DidNotRun, last.DidNotRun)
}
