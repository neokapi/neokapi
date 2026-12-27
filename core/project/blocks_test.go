package project

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// contextRecipe ships two strings files and a docs tree. Its context files
// (contextTree) state facts at every scope.
const contextRecipe = `version: v1
name: context-files
defaults:
  source_language: en
  target_languages: [nb]
axes:
  market:
    kind: category
profiles:
  app:
    channels:
      - id: mobile
        surface: phone
      - desktop
      - phone
      - tablet
collections:
  - name: ui
    channel: app/desktop
    coordinates: {market: global}
    content:
      - path: ui/strings.json
      - path: ui/settings/*.json
      - path: res/values/strings.xml
        channel: app/phone
  - name: docs
    content:
      - path: docs/**/*.md
`

// contextTree holds a context file at each scope: the project root, a
// folder, a nested folder and single files, one with block entries.
var contextTree = fstest.MapFS{
	".kapictx.yaml":    {Data: []byte("note: Product copy.\n")},
	"ui/.kapictx.yaml": {Data: []byte("kind: body\nmax_chars: 80\n")},
	"ui/strings.json.kapictx.yaml": {Data: []byte(`kind: label
max_chars: 120
blocks:
  - keys: ["tabs.*"]
    kind: tab
    max_chars: 12
    channel: app/mobile
  - keys: ["shared.*"]
    channel: app/mobile
  - keys: ["shared.*"]
    channel: app/desktop
    coordinates: {market: nordics}
  - keys: ["legal.*"]
    translate: false
`)},
	"ui/settings/.kapictx.yaml":             {Data: []byte("coordinates: {market: nordics}\nchannel: app/mobile\nmax_chars: 60\n")},
	"ui/settings/account.json.kapictx.yaml": {Data: []byte("max_chars: 200\nnote: Account page.\n")},
	"res/values/strings.xml.kapictx.yaml": {Data: []byte(`blocks:
  - signals: {androidxml.product: tablet}
    channel: app/tablet
  - keys: ["tab_*"]
    signals: {androidxml.product: "*"}
    max_chars: 10
`)},
	"node_modules/x/.kapictx.yaml": {Data: []byte("kind: ignored\n")},
	"elsewhere/.kapictx.yaml":      {Data: []byte("kind: never-read\n")},
}

func loadContext(t *testing.T) *KapiProject {
	t.Helper()
	p := loadRecipe(t, contextRecipe)
	require.NoError(t, p.LoadContextFiles(contextTree))
	return p
}

// Only the context files on the way to the content, and beneath the fixed
// directory of a pattern, are read.
func TestLoadContextFilesReadsWhereTheContentIs(t *testing.T) {
	p := loadContext(t)
	var names []string
	for name := range p.ContextFiles {
		names = append(names, name)
	}
	assert.ElementsMatch(t, []string{
		".kapictx.yaml", "ui/.kapictx.yaml", "ui/strings.json.kapictx.yaml",
		"ui/settings/.kapictx.yaml", "ui/settings/account.json.kapictx.yaml",
		"res/values/strings.xml.kapictx.yaml",
	}, names, "node_modules and folders no collection reads are not read")
}

// Single-valued facts come from the narrowest scope, and limits from every
// scope at once, the strictest applying.
func TestContextFilesResolveNarrowestFirst(t *testing.T) {
	p := loadContext(t)

	rc, err := p.ResolveGovernanceFor(GovernancePoint{Path: "ui/strings.json"})
	require.NoError(t, err)
	assert.Equal(t, "label", rc.Constraints.Kind, "the file's kind over its folder's")
	assert.Equal(t, 80, rc.Constraints.MaxChars, "the folder's 80 is stricter than the file's 120")
	assert.Equal(t, "Product copy.", rc.Constraints.Note, "the root's note carries down")
	assert.Equal(t, []string{".kapictx.yaml", "ui/.kapictx.yaml", "ui/strings.json.kapictx.yaml", "ui/strings.json.kapictx.yaml: blocks"}, rc.ConstraintFields)
	assert.Equal(t, "desktop", rc.Channel)

	tab := constraint.Resolve(rc.Constraints, constraint.Constraint{}, constraint.BlockRef{Key: "tabs.home"})
	assert.Equal(t, "tab", tab.Kind, "the block entry's kind over the file's")
	assert.Equal(t, 12, tab.MaxChars)
	element := constraint.Resolve(rc.Constraints, constraint.Constraint{Kind: "button"}, constraint.BlockRef{Key: "tabs.home"})
	assert.Equal(t, "button", element.Kind, "the element's own kind over every context file")
	assert.False(t, constraint.Resolve(rc.Constraints, constraint.Constraint{}, constraint.BlockRef{Key: "legal.terms"}).Translates())
	assert.True(t, constraint.Resolve(rc.Constraints, constraint.Constraint{}, constraint.BlockRef{Key: "title"}).Translates())

	rc, err = p.ResolveGovernanceFor(GovernancePoint{Path: "ui/settings/account.json"})
	require.NoError(t, err)
	assert.Equal(t, "body", rc.Constraints.Kind, "the outer folder's kind")
	assert.Equal(t, 60, rc.Constraints.MaxChars, "the nearer folder's 60; the file's 200 cannot loosen it")
	assert.Equal(t, "Account page.", rc.Constraints.Note, "the file's note over the root's")
	assert.Equal(t, "mobile", rc.Channel, "the folder's channel over the collection's")
	assert.Equal(t, "phone", rc.Constraints.Surface, "and brings its surface")
	assert.Equal(t, map[string]string{"market": "nordics", ProductAxis: "app", ChannelAxis: "mobile"},
		p.CoordinatesAt(GovernancePoint{Path: "ui/settings/account.json"}, rc), "the folder's coordinates over the collection's")

	trace, err := p.TraceGovernance(GovernancePoint{Path: "ui/settings/account.json"})
	require.NoError(t, err)
	require.NotEmpty(t, trace.Rungs)
	assert.Equal(t, "ui/settings/.kapictx.yaml: channel", trace.Rungs[0].Field, "the trace names the context file")
}

// Block entries place blocks at channels and coordinates of their own, by
// key or by a reader's signal.
func TestContextFileBlockEntriesPlaceBlocks(t *testing.T) {
	p := loadContext(t)
	file := GovernancePoint{Path: "ui/strings.json"}

	places := p.BlockPlacements(file)
	require.Len(t, places, 2)
	assert.Equal(t, "app/mobile", places[0].Channel)
	assert.Equal(t, []constraint.BlockRule{{Keys: []string{"tabs.*"}}, {Keys: []string{"shared.*"}}}, places[0].Rules)
	assert.Equal(t, "ui/strings.json.kapictx.yaml: blocks[0]", places[0].Field)
	assert.Equal(t, "app/desktop", places[1].Channel)
	assert.Equal(t, map[string]string{"market": "nordics"}, places[1].Coordinates)
	assert.True(t, places[1].Matches(constraint.BlockRef{Key: "shared.ok"}))
	assert.False(t, places[1].Matches(constraint.BlockRef{Key: "tabs.home"}))

	rc, err := p.ResolveGovernanceFor(places[0].At(file))
	require.NoError(t, err)
	assert.Equal(t, "mobile", rc.Channel, "the entry's channel before the file's")
	assert.Equal(t, "phone", rc.Constraints.Surface)
	assert.Equal(t, 80, rc.Constraints.MaxChars, "the file's limits still apply")

	at := places[1].At(file)
	rc, err = p.ResolveGovernanceFor(at)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"market": "nordics", ProductAxis: "app", ChannelAxis: "desktop"}, p.CoordinatesAt(at, rc),
		"the entry's coordinates over the collection's")
	assert.Empty(t, p.BlockPlacements(at), "a placed point places nothing further")

	android := GovernancePoint{Path: "res/values/strings.xml"}
	places = p.BlockPlacements(android)
	require.Len(t, places, 1)
	assert.Equal(t, "app/tablet", places[0].Channel)
	assert.True(t, places[0].Matches(constraint.BlockRef{Key: "title", Props: map[string]string{"androidxml.product": "tablet"}}))
	assert.False(t, places[0].Matches(constraint.BlockRef{Key: "title"}), "a block without the signal sits at the file's point")
	rc, err = p.ResolveGovernanceFor(android)
	require.NoError(t, err)
	tab := constraint.BlockRef{Key: "tab_home", Props: map[string]string{"androidxml.product": "phone"}}
	assert.Equal(t, 10, constraint.Resolve(rc.Constraints, constraint.Constraint{}, tab).MaxChars, "key and signal both match")

	assert.Len(t, p.BlockEntries(file), 4)
	assert.Empty(t, p.BlockPlacements(GovernancePoint{Path: "ui/strings.json", Comments: true}), "comments are placed by comments.channel")
	assert.Empty(t, p.BlockPlacements(GovernancePoint{Path: "README.md"}))
}

// A context file is checked against the recipe when it is read.
func TestContextFilesValidateAgainstTheRecipe(t *testing.T) {
	for name, tc := range map[string]struct{ file, data, want string }{
		"unknown channel":  {"ui/.kapictx.yaml", "channel: app/tv", "ui/.kapictx.yaml: channel"},
		"bare channel":     {"ui/.kapictx.yaml", "channel: mobile", "must name its profile"},
		"undeclared axis":  {"ui/.kapictx.yaml", "coordinates: {region: eu}", "declares no axis \"region\""},
		"structural axis":  {"ui/.kapictx.yaml", "coordinates: {channel: mobile}", "derived from the channel"},
		"blocks in folder": {"ui/.kapictx.yaml", "blocks:\n  - keys: [a]\n    kind: tab", "a folder's context file applies to whole files"},
		"governance key":   {"ui/.kapictx.yaml", "voice: {profile: house}", "a context file binds no governance"},
		"unknown key":      {"ui/.kapictx.yaml", "maxchars: 3", "unknown key"},
		"bad kind":         {"ui/.kapictx.yaml", "kind: Big Button", "kind"},
		"negative":         {"ui/.kapictx.yaml", "max_lines: -1", "max_lines"},
		"no matcher":       {"ui/strings.json.kapictx.yaml", "blocks:\n  - kind: tab", "blocks[0]: name the blocks"},
		"says nothing":     {"ui/strings.json.kapictx.yaml", "blocks:\n  - keys: [a]", "state a fact"},
		"plural channels":  {"ui/strings.json.kapictx.yaml", "blocks:\n  - keys: [a]\n    channels: [app/mobile]", "a context file has one point"},
		"empty signal":     {"ui/strings.json.kapictx.yaml", "blocks:\n  - signals: {androidxml.product: \"\"}\n    kind: tab", "an empty glob"},
	} {
		t.Run(name, func(t *testing.T) {
			p := loadRecipe(t, contextRecipe)
			err := p.LoadContextFiles(fstest.MapFS{tc.file: {Data: []byte(tc.data)}})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// A context file that describes no file of any collection is reported.
func TestUnusedContextFiles(t *testing.T) {
	p := loadContext(t)
	assert.Equal(t, []string{"res/values/strings.xml.kapictx.yaml", "ui/settings/account.json.kapictx.yaml"},
		p.UnusedContextFiles([]string{"ui/strings.json", "ui/settings/other.json"}))
	assert.Empty(t, p.UnusedContextFiles([]string{"ui/strings.json", "ui/settings/account.json", "res/values/strings.xml"}))
}

// The facts a context file states change the fingerprint of the point, so a
// draft written before the change is stale after it.
func TestContextFileFactsMoveTheFingerprint(t *testing.T) {
	fingerprint := func(note string) string {
		p := loadRecipe(t, contextRecipe)
		require.NoError(t, p.LoadContextFiles(fstest.MapFS{"ui/strings.json.kapictx.yaml": {Data: []byte("note: " + note + "\n")}}))
		rc, err := p.ResolveGovernanceFor(GovernancePoint{Path: "ui/strings.json"})
		require.NoError(t, err)
		return rc.Constraints.For("nb").Fingerprint()
	}
	assert.NotEqual(t, fingerprint("Tab label."), fingerprint("Menu item."))
}

// TestKeepAsWrittenFollowsTheNarrowestTranslate: a block entry's `translate:
// false` marks its blocks not translatable, a file-level value applies to the
// rest of the file, and a narrower `translate: true` wins over a wider false.
func TestKeepAsWrittenFollowsTheNarrowestTranslate(t *testing.T) {
	p := loadContext(t)

	legal := &model.Block{Name: "legal.terms", Translatable: true}
	p.KeepAsWritten("ui/strings.json", legal)
	assert.False(t, legal.Translatable, "the legal.* entry keeps the block as written")

	tab := &model.Block{Name: "tabs.home", Translatable: true}
	p.KeepAsWritten("ui/strings.json", tab)
	assert.True(t, tab.Translatable, "no scope says translate for tabs.*")

	f := false
	p.ContextFiles["ui/.kapictx.yaml"].Translate = &f
	body := &model.Block{Name: "body.intro", Translatable: true}
	p.KeepAsWritten("ui/strings.json", body)
	assert.False(t, body.Translatable, "the folder's translate: false reaches every file below it")

	tr := true
	p.ContextFiles["ui/strings.json.kapictx.yaml"].Blocks[0].Translate = &tr
	tab = &model.Block{Name: "tabs.home", Translatable: true}
	p.KeepAsWritten("ui/strings.json", tab)
	assert.True(t, tab.Translatable, "the block entry is narrower than the folder")

	code := &model.Block{Name: "legal.code", Translatable: false}
	p.ContextFiles["ui/.kapictx.yaml"].Translate = nil
	p.KeepAsWritten("ui/strings.json", code)
	assert.False(t, code.Translatable, "a block the format keeps stays kept")
}

// A load reuses what an earlier one saw in an unchanged folder, and still
// sees a context file added to a folder, and an edit to one it read before.
func TestLoadContextFilesAtSeesAddedAndEditedFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	write("ui/a/en.json", "{}")
	write("ui/.kapictx.yaml", "kind: body\n")
	p := loadRecipe(t, "version: v1\nname: x\ndefaults:\n  source_language: en\ncollections:\n  - name: ui\n    content:\n      - path: \"ui/**/*.json\"\n")

	require.NoError(t, p.LoadContextFilesAt(dir))
	assert.Equal(t, []string{"ui/.kapictx.yaml"}, slices.Sorted(maps.Keys(p.ContextFiles)))

	write("ui/a/en.json.kapictx.yaml", "max_chars: 10\n")
	write("ui/.kapictx.yaml", "kind: label\n")
	require.NoError(t, p.LoadContextFilesAt(dir))
	assert.Equal(t, []string{"ui/.kapictx.yaml", "ui/a/en.json.kapictx.yaml"}, slices.Sorted(maps.Keys(p.ContextFiles)))
	assert.Equal(t, "label", p.ContextFiles["ui/.kapictx.yaml"].Kind)
}

// Discovery walks only the folders a content pattern can reach: each brace
// alternative from its own fixed folder, and no deeper than a pattern with no
// `**` can match.
func TestContextWalksFollowThePatterns(t *testing.T) {
	tests := []struct {
		name     string
		patterns []string
		want     []contentDir
	}{
		{"braces", []string{"{core,host}/**/*.go"}, []contentDir{{prefix: "core", depth: -1}, {prefix: "host", depth: -1}}},
		{"root files", []string{"*.md"}, []contentDir{{prefix: ".", depth: 0}}},
		{"one level", []string{"*/*.yaml", "*.yaml"}, []contentDir{{prefix: ".", depth: 1}}},
		{"inside a deep walk", []string{"web/**/*.md", "web/docs/*.mdx", "web/a/**/*.md"}, []contentDir{{prefix: "web", depth: -1}}},
		{"wildcard in a segment", []string{"ui/en*.json"}, []contentDir{{prefix: "ui", depth: 0}}},
		{"one file", []string{"ui/en.json"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			b.WriteString("version: v1\nname: x\ndefaults:\n  source_language: en\ncollections:\n  - name: c\n    content:\n")
			for _, p := range tc.patterns {
				fmt.Fprintf(&b, "      - path: %q\n", p)
			}
			p := loadRecipe(t, b.String())
			assert.Equal(t, tc.want, contextWalks(p.contentDirs()))
		})
	}
}

// A context file in a folder the content patterns reach is found; one in a
// folder below where any matching file can sit is not.
func TestLoadContextFilesWalksOnlyWhereContentCanBe(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"README.md":                   "# x\n",
		"README.md.kapictx.yaml":      "kind: body\n",
		"deep/sub/.kapictx.yaml":      "kind: label\n",
		"b/x/y.json":                  "{}",
		"b/x/.kapictx.yaml":           "max_chars: 10\n",
		"other/x/y.json.kapictx.yaml": "max_chars: 10\n",
	} {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	p := loadRecipe(t, "version: v1\nname: x\ndefaults:\n  source_language: en\ncollections:\n  - name: c\n    content:\n      - path: \"*.md\"\n      - path: \"{a,b}/**/*.json\"\n")
	require.NoError(t, p.LoadContextFilesAt(dir))
	assert.Equal(t, []string{"README.md.kapictx.yaml", "b/x/.kapictx.yaml"}, slices.Sorted(maps.Keys(p.ContextFiles)))
}

// Discovery skips a folder the recipe excludes, as content resolution does.
func TestLoadContextFilesSkipsExcludedFolders(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"docs/a/.kapictx.yaml", "docs/fixtures/.kapictx.yaml"} {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte("kind: body\n"), 0o644))
	}
	p := loadRecipe(t, "version: v1\nname: x\ndefaults:\n  source_language: en\n  exclude: [\"**/fixtures/**\"]\ncollections:\n  - name: c\n    content:\n      - path: \"docs/**/*.md\"\n")
	require.NoError(t, p.LoadContextFilesAt(dir))
	assert.Equal(t, []string{"docs/a/.kapictx.yaml"}, slices.Sorted(maps.Keys(p.ContextFiles)))
}

// While discovery is held, a load finds the context files the first one
// found, with each file's content read again; after the release it lists
// the folders afresh.
func TestHoldContextDiscoveryListsTheFoldersOnce(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	write("ui/.kapictx.yaml", "kind: body\n")
	p := loadRecipe(t, "version: v1\nname: x\ndefaults:\n  source_language: en\ncollections:\n  - name: ui\n    content:\n      - path: \"ui/**/*.json\"\n")

	release := HoldContextDiscovery()
	require.NoError(t, p.LoadContextFilesAt(dir))
	write("ui/a/en.json.kapictx.yaml", "max_chars: 10\n")
	write("ui/.kapictx.yaml", "kind: label\n")
	require.NoError(t, p.LoadContextFilesAt(dir))
	assert.Equal(t, []string{"ui/.kapictx.yaml"}, slices.Sorted(maps.Keys(p.ContextFiles)))
	assert.Equal(t, "label", p.ContextFiles["ui/.kapictx.yaml"].Kind)
	release()
	release()

	require.NoError(t, p.LoadContextFilesAt(dir))
	assert.Equal(t, []string{"ui/.kapictx.yaml", "ui/a/en.json.kapictx.yaml"}, slices.Sorted(maps.Keys(p.ContextFiles)))
}

// A folder a walk lists needs no read of its own: it sits within the walk's
// depth, and no folder on the way down is skipped.
func TestWalkedByCoversTheFoldersAWalkLists(t *testing.T) {
	walks := []contentDir{{prefix: "web", depth: -1}, {prefix: ".", depth: 1}}
	prune := func(rel string) bool { return rel == "web/build" }
	for dir, want := range map[string]bool{
		".":            true,
		"core":         true,
		"core/project": false,
		"web":          true,
		"web/docs/a":   true,
		"web/build/x":  false,
		"web/.cache":   false,
		"webx/docs":    false,
		"node_modules": false,
	} {
		assert.Equal(t, want, walkedBy(walks, dir, prune), dir)
	}
}

// A pattern whose braces multiply out past the cap is refused after the cap,
// not after building every alternative: twenty sets of ten would be 10^20.
func TestExpandBracesUpToStopsAtTheCap(t *testing.T) {
	huge := strings.Repeat("{0,1,2,3,4,5,6,7,8,9}", 20) + "/*.json"
	start := time.Now()
	got, ok := ExpandBraces(huge, maxBraceExpansions)
	assert.False(t, ok)
	assert.Nil(t, got)
	assert.Less(t, time.Since(start), time.Second)

	got, ok = ExpandBraces("{a,b}/{c,d}/*.json", maxBraceExpansions)
	assert.True(t, ok)
	assert.Equal(t, []string{"a/c/*.json", "a/d/*.json", "b/c/*.json", "b/d/*.json"}, got)

	// Discovery then walks such a pattern from its fixed prefix to any depth.
	p := loadRecipe(t, "version: v1\nname: x\ndefaults:\n  source_language: en\ncollections:\n  - name: c\n    content:\n      - path: \"ui/"+huge+"\"\n")
	assert.Equal(t, []contentDir{{prefix: "ui", depth: -1}}, contextWalks(p.contentDirs()))
}
