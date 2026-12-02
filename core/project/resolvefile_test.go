package project

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFileResolver_AnswersAsResolveContent asks a FileResolver about every path in
// a tree, the ones content resolution lists and the ones it leaves out, and
// compares each answer with ResolveContent's.
func TestFileResolver_AnswersAsResolveContent(t *testing.T) {
	dir := t.TempDir()
	for _, rel := range []string{
		"docs/guide.md", "docs/api/ref.md", "docs/api/ref.json", "docs/drafts/wip.md",
		"docs/.hidden.md", "docs/Upper.MD", "web/i18n/en.json", "web/i18n/nb.json",
		"web/src/app.ts", "web/node_modules/pkg/readme.md", "build/out.md",
		"src/main.go", "src/util/strings.go", "src/util/strings_test.go",
		"notes.md", "README.md", "ignored-dir/a.md", "skip.tmp.md", "a..b/c.md",
	} {
		createFile(t, dir, rel, "# x\n")
	}
	createFile(t, dir, ".kapiignore", "ignored-dir/\n*.tmp.md\n")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "docs", "empty.md"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(dir, "docs", "guide.md"), filepath.Join(dir, "docs", "linked.md")))
	require.NoError(t, os.Symlink(filepath.Join(dir, "docs", "api"), filepath.Join(dir, "docs", "linkdir")))
	require.NoError(t, os.Symlink(filepath.Join(dir, "missing.md"), filepath.Join(dir, "docs", "dangling.md")))

	reg := registry.NewFormatRegistry()
	registerBuiltIn(reg, "markdown", ".md")
	registerBuiltIn(reg, "json", ".json")
	proj := &KapiProject{
		Version: CurrentVersion,
		Defaults: Defaults{
			Exclude: []string{"web/node_modules/**", "docs/drafts/*", "build/**"},
		},
		Collections: []Collection{
			{Name: "Docs", Content: []ContentItem{
				{Path: "docs/api/ref.md", Format: &FormatSpec{Name: "markdown"}},
				{Path: "docs/**/*.{md,json}"},
				{Path: "*.md"},
				{Path: "a..b/*.md"},
			}},
			{Name: "Code", Content: []ContentItem{
				{Path: "src/**/*.go", Comments: ContentComments{Declared: true, Only: true}},
				{Path: "src/util/*.go"},
			}},
			{Name: "App", Content: []ContentItem{
				{Path: "web/i18n/en.json", Target: "web/i18n/{lang}.json"},
				{Path: "web/**/*.md"},
			}},
		},
	}
	ctx := NewProjectContext(proj, filepath.Join(dir, "kapi.yaml"))

	resolver := ctx.NewFileResolver(reg)
	all, err := ctx.ResolveContent(reg)
	require.NoError(t, err)
	byRel := map[string]ResolvedFile{}
	for _, rf := range all {
		byRel[filepath.ToSlash(rf.Relative)] = rf
	}
	require.NotEmpty(t, byRel)

	asked, inexact := 0, 0
	require.NoError(t, filepath.WalkDir(dir, func(p string, _ fs.DirEntry, werr error) error {
		require.NoError(t, werr)
		rel, rerr := filepath.Rel(dir, p)
		require.NoError(t, rerr)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		asked++
		got, found, exact := resolver.Resolve(rel)
		if !exact {
			inexact++
			return nil
		}
		want, listed := byRel[rel]
		assert.Equal(t, listed, found, rel)
		if listed && found {
			assert.Equal(t, want, got, rel)
		}
		return nil
	}))
	assert.Greater(t, asked, 20)

	// A link is left to the walk; a spelling the tree does not hold is not
	// listed.
	for _, rel := range []string{"docs/linked.md", "docs/linkdir/ref.md", "docs/dangling.md"} {
		_, _, exact := resolver.Resolve(rel)
		assert.False(t, exact, rel)
	}
	for _, rel := range []string{"Docs/guide.md", "docs/GUIDE.md", "docs/missing.md", "../x.md", "docs/../notes.md"} {
		_, found, _ := resolver.Resolve(rel)
		assert.False(t, found, rel)
	}
	assert.Equal(t, 2, inexact, "only the links a pattern matches are left to the walk")
}

// TestFileResolver_LeavesABadPatternToTheWalk keeps the error ResolveContent
// returns for a pattern that will not expand.
func TestFileResolver_LeavesABadPatternToTheWalk(t *testing.T) {
	dir := t.TempDir()
	createFile(t, dir, "docs/a.md", "# a")
	reg := registry.NewFormatRegistry()
	registerBuiltIn(reg, "markdown", ".md")
	for _, pattern := range []string{"docs/[a.md", "docs//*.md", "./docs/*.md", "{docs,}/*.md"} {
		proj := &KapiProject{Version: CurrentVersion, Collections: []Collection{{Content: []ContentItem{{Path: pattern}, {Path: "docs/*.md"}}}}}
		ctx := NewProjectContext(proj, filepath.Join(dir, "kapi.yaml"))
		_, _, exact := ctx.NewFileResolver(reg).Resolve("docs/a.md")
		assert.False(t, exact, pattern)
	}
}
