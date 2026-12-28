package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/core/project"
)

// siteManifest is the kapi.yaml of a project whose content a push sends: a
// documentation site read as MDX, narration scripts of which some keys are
// text, one catalog per language, a folder of comments and a format that needs
// a plugin.
const siteManifest = `version: v1
id: prj_abcdefghijklmnopqrstuvwxyz
name: Site
defaults:
  source_language: en
  target_languages: [fr, de]
  formats:
    mdx:
      config: {translate_front_matter: true, front_matter_keys: [title]}
    yaml:
      config: {key_path_patterns: [title, narration.*.text]}
  exclude: ["docs/drafts/**"]
collections:
  - name: docs
    base: docs
    content:
      - {path: "**/*.md", format: mdx}
  - name: demos
    content:
      - path: "demos/*.yaml"
  - name: strings
    content:
      - {path: "locales/{lang}.json", target: "locales/{lang}.json"}
  - name: comments
    content:
      - {path: "config/*.yaml", comments: {only: true}}
  - name: slides
    content:
      - path: "slides/*.pdf"
`

const (
	plansMD = "---\ntitle: Plans\nslug: /plans\n---\n\n# Plans {#plans}\n\nEvery plan has a trial.\n\n## Server {#server}\n\nThe server keeps your content.\n"
	demoYML = "id: intro\ntitle: Start here\nnarration:\n  - {id: one, text: Open the project.}\n  - {id: two, text: Read the report.}\n"
)

// pushed stores manifest as the settings a push left on main, and for each file
// the blocks a push reads from it with those settings.
func (e *prImpactEnv) pushed(t *testing.T, manifest string, files map[string]string) {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	recipe := filepath.Join(root, project.RecipeFileName)
	require.NoError(t, os.WriteFile(recipe, []byte(manifest), 0o600))
	p, err := project.Load(recipe)
	require.NoError(t, err)
	doc, digest, err := project.EncodeGovernance(p)
	require.NoError(t, err)
	require.NoError(t, e.cs.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		return tx.(platstore.GovernanceWriter).PutProjectGovernance(ctx, &platstore.ProjectGovernance{
			ProjectID: "proj1", Stream: "main", Digest: digest, Document: doc,
		})
	}))
	pc := project.NewProjectContext(p, recipe)
	collections := map[string]string{}
	for name, text := range files {
		at := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(at), 0o700))
		require.NoError(t, os.WriteFile(at, []byte(text), 0o600))
		item, i, ok := p.ContentItemForPath(name, false)
		require.True(t, ok, name)
		format := pc.DetectFormat(e.s.FormatRegistry, at)
		if item.Format != nil && item.Format.Name != "" {
			format = item.Format.Name
		}
		blocks, _, err := project.ReadSourceBlocks(ctx, e.s.FormatRegistry, root, format, at, "", "", pc.FormatConfigFor(format, &item))
		require.NoError(t, err)
		coll := p.Collections[i].Name
		if collections[coll] == "" {
			c := &platstore.Collection{ProjectID: "proj1", Name: coll, Kind: platstore.CollectionConnected}
			require.NoError(t, e.cs.CreateCollection(ctx, c))
			collections[coll] = c.ID
		}
		_, err = platstore.ReplaceItem(ctx, e.cs, "proj1", "main", &platstore.Item{
			Name: name, Format: format, ItemType: "file", CollectionID: collections[coll], Properties: map[string]string{},
		}, blocks, nil)
		require.NoError(t, err)
	}
}

// prChange is one file of a pull request: its text at the head, and the path it
// was moved from.
type prChange struct{ path, from, text, status string }

// report opens pull request n with changes on a repository whose kapi.yaml is
// manifest at the head, or that has none, and returns its check and comment.
func (e *prImpactEnv) report(t *testing.T, n int, manifest string, changes ...prChange) (forge.CheckRun, string) {
	t.Helper()
	head := fmt.Sprintf("head%04d", n)
	e.gh.set(func() {
		if manifest != "" {
			e.gh.contents["kapi.yaml@"+head] = manifest
		}
		for _, c := range changes {
			f := forge.PullRequestFile{Filename: c.path, PreviousFilename: c.from, Status: c.status}
			if f.Status == "" {
				f.Status = "modified"
			}
			e.gh.files[n] = append(e.gh.files[n], f)
			if f.Status != "removed" {
				e.gh.contents[c.path+"@"+head] = c.text
			}
		}
	})
	e.deliver(t, "opened", n, head, "acme/site")
	e.s.prImpact.wait()

	_, updates, comments, _ := e.gh.snapshot()
	var check forge.CheckRun
	var latest int64
	for id := range updates {
		if id > latest {
			latest, check = id, lastUpdate(updates, id)
		}
	}
	require.NotNil(t, check.Output)
	for id, body := range comments {
		if e.gh.commentPR[id] == n {
			return check, body
		}
	}
	return check, ""
}

// The files a pull request changes are content when an item of the kapi.yaml at
// its head claims their values, and are read with that item's settings.
func TestPRImpact_ReadsThePullRequestsManifest(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.pushed(t, siteManifest, map[string]string{
		"docs/plans.md": plansMD, "docs/start.md": "# Start {#start}\n\nInstall the app.\n", "demos/intro.yaml": demoYML,
	})
	const none = "No content changes"
	for i, tc := range []struct {
		name     string
		manifest string
		changes  []prChange
		title    string
		row      string // of the collection, empty for none
		shows    string
		hides    []string
	}{
		{name: "package.json and a lock file beside content", title: none, changes: []prChange{
			{path: "docs/package.json", text: `{"name": "docs", "version": "1.0.0", "scripts": {"build": "docusaurus build"}}`},
			{path: "docs/pnpm-lock.yaml", text: "lockfileVersion: '9.0'\npackages:\n  react@19.0.0: {resolution: {integrity: sha512-abc}}\n"},
			{path: "pnpm-lock.yaml", text: "lockfileVersion: '9.0'\n"},
			{path: "docs/docusaurus.config.ts", text: "export default {title: 'Site'}\n"},
			{path: "package.json", text: `{"name": "site"}`},
		}},
		{name: "one sentence of a page with heading ids", title: "1 block to translate", row: "| <code>docs</code> | 0 | 1 | 0 |",
			changes: []prChange{{path: "docs/plans.md", text: strings.Replace(plansMD, "has a trial", "starts with a trial", 1)}},
			shows:   "Every plan starts with a trial.", hides: []string{"#plans", "#server", "keeps your content"}},
		{name: "a page that did not change its text", title: none, changes: []prChange{{path: "docs/plans.md", text: plansMD + "\n"}}},
		{name: "a key that is no text", title: "1 block to translate", row: "| <code>demos</code> | 0 | 1 | 0 |",
			changes: []prChange{{path: "demos/intro.yaml", text: strings.NewReplacer("id: intro", "id: begin", "Read the report", "Read the new report").Replace(demoYML)}},
			shows:   "Read the new report.", hides: []string{"begin"}},
		{name: "a new page in a folder of its own", title: "2 blocks to translate", row: "| <code>docs</code> | 2 | 0 | 0 |",
			changes: []prChange{{path: "docs/guides/new.md", status: "added", text: "# New {#new}\n\nA new page.\n"}}},
		{name: "a file the manifest leaves out", title: none,
			changes: []prChange{{path: "docs/drafts/idea.md", status: "added", text: "# Idea\n\nNot ready.\n"}}},
		{name: "a file whose comments alone are declared", title: none,
			changes: []prChange{{path: "config/app.yaml", text: "# The name of the site.\nname: Site\n"}}},
		{name: "a file no item claims, beside content", title: none,
			changes: []prChange{{path: "docs/notes.html", status: "added", text: "<p>Some notes.</p>"}}},
		{name: "a catalog of another language", title: none,
			changes: []prChange{{path: "locales/fr.json", status: "added", text: `{"save": "Enregistrer"}`}}},
		{name: "a format that needs a plugin", title: "1 file not read", shows: "<code>slides/intro.pdf</code>: the server has no reader for it",
			changes: []prChange{{path: "slides/intro.pdf", text: "%PDF-1.7"}}},
		{name: "a page moved within the content", title: none,
			changes: []prChange{{path: "docs/guides/plans.md", from: "docs/plans.md", status: "renamed", text: plansMD}}},
		{name: "a page moved out of the content", title: "2 blocks removed", row: "| <code>docs</code> | 0 | 0 | 2 | 0 |",
			changes: []prChange{{path: "archive/start.md", from: "docs/start.md", status: "renamed", text: "# Start {#start}\n\nInstall the app.\n"}}},
		{name: "a page the pull request deletes", title: "2 blocks removed", row: "| <code>docs</code> | 0 | 0 | 2 | 0 |",
			changes: []prChange{{path: "docs/start.md", status: "removed"}}},
		{name: "a folder the pull request adds to the manifest", title: "1 block to translate", row: "| <code>notes</code> | 1 | 0 | 0 |",
			manifest: siteManifest + "  - name: notes\n    content:\n      - path: \"notes/*.html\"\n",
			changes:  []prChange{{path: "notes/one.html", status: "added", text: "<p>One note.</p>"}, {path: "docs/package.json", text: `{"name": "docs"}`}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := tc.manifest
			if manifest == "" {
				manifest = siteManifest
			}
			check, comment := e.report(t, i+1, manifest, tc.changes...)
			assert.Equal(t, tc.title, check.Output.Title)
			if tc.title == none {
				assert.Equal(t, "success", check.Conclusion)
				assert.Empty(t, comment)
				return
			}
			assert.Contains(t, comment, tc.shows)
			if tc.row == "" {
				assert.NotContains(t, comment, "| Collection |")
			} else {
				assert.Contains(t, comment, tc.row)
			}
			for _, h := range tc.hides {
				assert.NotContains(t, comment, h)
			}
		})
	}
}

// A project in a folder of the repository has its kapi.yaml there, and its item
// names are relative to it. A kapi.yaml of another project applies to no file of
// this one.
func TestPRImpact_FindsTheManifestOfTheProject(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.pushed(t, siteManifest, map[string]string{"docs/plans.md": plansMD})
	other := strings.NewReplacer("prj_abcdefghijklmnopqrstuvwxyz", "prj_zyxwvutsrqponmlkjihgfedcba", "base: docs", "base: site/docs").Replace(siteManifest)
	e.gh.set(func() { e.gh.contents["site/kapi.yaml@head0001"] = siteManifest })
	check, comment := e.report(t, 1, other,
		prChange{path: "site/docs/plans.md", text: strings.Replace(plansMD, "has a trial", "starts with a trial", 1)},
		prChange{path: "site/docs/package.json", text: `{"name": "docs"}`},
		prChange{path: "docs/plans.md", text: "# Of the other project\n"})
	assert.Equal(t, "1 block to translate", check.Output.Title)
	assert.Contains(t, comment, "Every plan starts with a trial.")
	assert.Contains(t, comment, "site/docs/plans.md")
	assert.NotContains(t, comment, "Of the other project")
}

// For a kapi.yaml that cannot be used, the report uses the one of the last push and
// has a note about it.
func TestPRImpact_ReportsAManifestItCannotUse(t *testing.T) {
	e := newPRImpactEnv(t, "always")
	e.pushed(t, siteManifest, map[string]string{"docs/plans.md": plansMD})
	const (
		note     = "could not use <code>kapi.yaml</code>"
		lastPush = "with the <code>kapi.yaml</code> of the last push"
	)
	many := siteManifest + "  - name: many\n    content:\n" + strings.Repeat("      - path: \"{a,b,c,d,e,f,g,h}{a,b,c,d,e,f,g,h}{a,b,c,d,e,f,g,h}{a,b,c,d,e,f,g,h}\"\n", 3)
	for i, tc := range []struct{ name, manifest string }{
		{"another version", strings.Replace(siteManifest, "version: v1", "version: v9 secret words", 1)},
		{"a pattern that is not closed", strings.Replace(siteManifest, "demos/*.yaml", "demos/[a.yaml", 1)},
		{"too many patterns", many},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check, comment := e.report(t, i+1, tc.manifest,
				prChange{path: "docs/package.json", text: `{"name": "docs"}`},
				prChange{path: "docs/plans.md", text: strings.Replace(plansMD, "has a trial", "starts with a trial", 1)})
			for _, text := range []string{check.Output.Summary, comment} {
				assert.Contains(t, text, note)
				assert.Contains(t, text, lastPush)
			}
			assert.NotContains(t, comment, "secret words", "nothing of the file is quoted")
			assert.Equal(t, "1 block to translate", check.Output.Title)
			assert.Contains(t, comment, "Every plan starts with a trial.")
		})
	}

	// A valid kapi.yaml with the id of the project comes before that of the push.
	e.gh.set(func() { e.gh.contents["site/kapi.yaml@head0008"] = siteManifest })
	other, comment := e.report(t, 8, "version: v9\n",
		prChange{path: "site/docs/plans.md", text: strings.Replace(plansMD, "has a trial", "starts with a trial", 1)},
		prChange{path: "docs/plans.md", text: "# Of the other project\n"})
	assert.Equal(t, "1 block to translate", other.Output.Title)
	assert.NotContains(t, other.Output.Summary, note)
	assert.NotContains(t, comment, "Of the other project")
	check, _ := e.report(t, 9, siteManifest, prChange{path: "docs/plans.md", text: plansMD})
	assert.NotContains(t, check.Output.Summary, note)
}

// Without the kapi.yaml of a push, a kapi.yaml that cannot be used leaves the
// report as it is without one.
func TestPRImpact_ReportsAManifestItCannotUseBeforeTheFirstPush(t *testing.T) {
	e := newPRImpactEnv(t, "always")
	cfg, err := e.s.ConnectorConfigStore.Get(t.Context(), "test-ws", "conn1")
	require.NoError(t, err)
	cfg.Config["delivery_only"] = "true"
	_, err = e.s.ConnectorConfigStore.Upsert(t.Context(), &cfg)
	require.NoError(t, err)

	check, comment := e.report(t, 1, "version: v9\n",
		prChange{path: "locales/package.json", text: `{"name": "locales"}`},
		prChange{path: "locales/en.json", text: headEN})
	assert.Equal(t, "2 blocks to translate, 1 block removed", check.Output.Title)
	assert.Contains(t, comment, "could not use <code>kapi.yaml</code>")
	assert.Contains(t, comment, "read without it")
}

// Without the content of a push, a connection reads the repository by its own
// patterns, and so does the report. The files of a package manager are no content.
func TestPRImpact_CountsNoPackageManagerFiles(t *testing.T) {
	e := newPRImpactEnv(t, "")
	ctx := t.Context()
	blocks, err := e.s.readPRFile(ctx, "locales/composer.json", []byte(`{"name": "acme/site"}`))
	require.NoError(t, err)
	_, err = platstore.ReplaceItem(ctx, e.cs, "proj1", "main", &platstore.Item{
		Name: "locales/composer.json", Format: "json", ItemType: "file", Properties: map[string]string{},
	}, blocks, nil)
	require.NoError(t, err)

	check, comment := e.report(t, 1, "",
		prChange{path: "locales/package.json", text: `{"name": "locales", "version": "1.0.0"}`},
		prChange{path: "locales/package-lock.json", text: `{"name": "locales", "lockfileVersion": 3}`},
		prChange{path: "locales/pnpm-lock.yaml", text: "lockfileVersion: '9.0'\n"},
		prChange{path: "locales/composer.json", text: `{"name": "acme/other"}`})
	assert.Equal(t, "No content changes", check.Output.Title)
	assert.Empty(t, comment)

	// The project's own kapi.yaml is not what a connection reads by.
	check, comment = e.report(t, 2, siteManifest,
		prChange{path: "locales/errors.json", status: "added", text: headER},
		prChange{path: "locales/package.json", text: `{"name": "locales"}`})
	assert.Equal(t, "1 block to translate", check.Output.Title)
	assert.Contains(t, comment, "Something went wrong")
}

// The kapi.yaml of a pull request selects files and readers. It starts no
// program and no plugin, reads no file outside the pull request and reaches no
// other host: the GitHub of the test fails on any other request.
func TestPRImpact_AManifestOnlySelectsFilesAndReaders(t *testing.T) {
	tools := t.TempDir()
	ran := filepath.Join(tools, "ran")
	for _, name := range []string{"ffmpeg", "ffprobe", "kapi-hostile", "kapi-okapi"} {
		require.NoError(t, os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\necho \"$0\" >> '"+ran+"'\n"), 0o700))
	}
	t.Setenv("KAPI_AV_DIR", tools)
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	outside := filepath.Join(t.TempDir(), "outside.json")
	require.NoError(t, os.WriteFile(outside, []byte(`{"key": "kept on the server"}`), 0o600))

	e := newPRImpactEnv(t, "always")
	e.pushed(t, siteManifest, map[string]string{"docs/plans.md": plansMD})
	hostile := `version: v1
id: prj_abcdefghijklmnopqrstuvwxyz
name: Site
plugins:
  hostile: {version: ">=1", source: "https://hostile.example/plugin"}
requires: {hostile: ">=1"}
defaults:
  source_language: en
  engine: hostile
  flow: run
  formats:
    json: {config: {subfilters: [{pattern: "clip", format: video}, {pattern: "tool", format: exec}]}}
flows:
  run:
    steps: [{tool: exec, config: {command: "touch ` + ran + `"}}]
collections:
  - name: clips
    content:
      - {path: "clips/*.mp4", format: {name: video, config: {frames: true, asr: true}}}
      - {path: "clips/*.txt", format: {name: exec, config: {command: "touch ` + ran + `"}}}
      - {path: "clips/*.json"}
      - {path: "clips/*.yaml", format: {name: yaml, config: {key_path_patterns: ["` + strings.Repeat("**.", 60) + `none"]}}}
      - {path: "clips/big.properties", format: {name: properties, config: {use_key_condition: true, key_condition: "` + strings.Repeat("k", prManifestMaxSettings) + `"}}}
      - {path: "clips/*.properties", format: {name: properties, config: {use_key_condition: true, key_condition: "("}}}
  - name: outside
    base: ../../../..
    content:
      - path: "**/*.json"
      - path: ` + outside + `
`
	deep := strings.Repeat("a: {", 60) + "b: text" + strings.Repeat("}", 60) + "\n"
	check, comment := e.report(t, 1, hostile,
		prChange{path: "clips/one.mp4", status: "added", text: "\x00\x00\x00\x18ftypmp42"},
		prChange{path: "clips/run.txt", status: "added", text: "Some text."},
		prChange{path: "clips/two.json", status: "added", text: `{"clip": "AAAAGGZ0eXBtcDQy", "tool": "run", "title": "Two clips"}`},
		prChange{path: "clips/deep.yaml", status: "added", text: deep},
		prChange{path: "clips/bad.properties", status: "added", text: "key=A value\n"},
		prChange{path: "clips/big.properties", status: "added", text: "key=A value\n"},
		prChange{path: "docs/plans.md", text: "# Plans\n"})
	require.NotContains(t, check.Output.Title, "not available", check.Output.Summary)
	assert.Contains(t, comment, "<code>clips/one.mp4</code>: the server has no reader for it")
	assert.Contains(t, comment, "<code>clips/run.txt</code>: the server has no reader for it")
	assert.Contains(t, comment, "<code>clips/bad.properties</code>: the server could not read it")
	assert.Contains(t, comment, "<code>clips/big.properties</code>: the server could not read it")
	assert.NotContains(t, comment, "kept on the server")
	assert.NoFileExists(t, ran, "the kapi.yaml of a pull request starts no program")
}
