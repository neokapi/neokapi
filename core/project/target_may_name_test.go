package project

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestTargetMayName_HoldsForEveryFilledTarget fills templates for many source
// paths the way a unit's target is made (ResolveTargetPathIn, joined to the
// root and made relative again) and requires TargetMayName to admit each.
func TestTargetMayName_HoldsForEveryFilledTarget(t *testing.T) {
	root := filepath.FromSlash("/proj")
	items := []struct{ path, base string }{
		{"docs/**/*.md", ""}, {"docs/*.md", ""}, {"web/i18n/en.json", ""}, {"*.md", ""},
		{"demos/*/demo.yaml", ""}, {"src/**/*.{md,mdx}", "src"}, {"a/b/c.kbf.json", ""},
	}
	sources := []string{
		"docs/guide.md", "docs/api/ref.md", "web/i18n/en.json", "README.md", "demos/x/demo.yaml",
		"src/a/b.mdx", "src/c.md", "a/b/c.kbf.json", "docs/.md", "docs/x.y.z.md",
	}
	templates := []string{
		"catalogs/{lang}.json", "i18n-{lang}/{filename}", "i18n/{lang}/current/{path}.md",
		"{lang}/{path}.yaml", "{lang}.json", "i18n/{lang}.json", "{dir}/demo.{lang}.yaml",
		"out/{lang}/", "out/{lang}", "{lang}", "", "x/{relpath}", "x/{dir}/{name}.{ext}",
		"x/{basename}-{lang}.txt", "x/*.{lang}.md", "l10n/{lang}/{dir}/", "x/{name}/",
		"{dir}/{name}.{lang}{ext}", "fixed/file.json", "a{dir}b", "{name}",
	}
	for _, tmpl := range templates {
		for _, it := range items {
			for _, src := range sources {
				if !MatchGlob(it.path, src) {
					continue
				}
				out, err := ResolveTargetPathIn(it.path, it.base, tmpl, src, "nb", "")
				if err != nil {
					continue
				}
				if !filepath.IsAbs(out) {
					out = filepath.Join(root, out)
				}
				rel, err := filepath.Rel(root, out)
				if err != nil {
					continue
				}
				rel = filepath.ToSlash(rel)
				filled := ResolvePathPattern(tmpl, "nb")
				assert.True(t, TargetMayName(filled, rel), "template %q source %q target %q", tmpl, src, rel)
			}
		}
	}
}

// TestTargetMayName_RulesOutOtherFiles answers false for a file no filled
// template can name.
func TestTargetMayName_RulesOutOtherFiles(t *testing.T) {
	for _, c := range []struct{ target, rel string }{
		{"catalogs/nb.json", "web/docs/guide.md"},
		{"i18n/nb/current/{path}.md", "web/docs/guide.md"},
		{"{dir}/demo.nb.yaml", "docs/demo.yaml"},
		{"i18n-nb/{filename}", "i18n/nb/x.json"},
		{"out/nb/", "outside/x.md"},
		{"fixed/file.json", "fixed/other.json"},
	} {
		assert.False(t, TargetMayName(c.target, c.rel), "%q / %q", c.target, c.rel)
	}
	// A template it cannot bound admits every file.
	for _, target := range []string{"../out/{name}.md", "./x/{name}", "/abs/{name}", "a//{name}"} {
		assert.True(t, TargetMayName(target, "anything.md"), target)
	}
}
