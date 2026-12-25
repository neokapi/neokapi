package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// linkedPages is a project of Markdown pages with their Norwegian translation.
func linkedPages(t *testing.T, files map[string]string) (*App, string) {
	t.Helper()
	item := project.ContentItem{Path: "docs/*.md", Target: "out/{lang}/{name}.md"}
	return changeProject(t, item, files, func(p *project.KapiProject) {
		p.Defaults.TargetLanguages = []model.LocaleID{"nb"}
	})
}

// boatsAndKayaks has two pages that say the same with links and a picture of
// their own, and the translation of the first one used for both.
func boatsAndKayaks() map[string]string {
	const (
		words = "Read [the guide](%) before **you** leave.\n\n![The bay](img/%.png)\n"
		svar  = "Les [veiledningen](%) før **du** drar.\n\n![Bukta](img/%.png)\n"
	)
	return map[string]string{
		"docs/boats.md":     strings.ReplaceAll(words, "%", "boats"),
		"docs/kayaks.md":    strings.ReplaceAll(words, "%", "kayaks"),
		"out/nb/boats.md":   strings.ReplaceAll(svar, "%", "boats"),
		"out/nb/kayaks.md":  strings.ReplaceAll(svar, "%", "boats"),
		"docs/unrelated.md": "Pack light.\n", "out/nb/unrelated.md": "Pakk lett.\n",
	}
}

// linkFindings are the findings on links in ds, by the address the translation
// has, the one the source has and the file the first one is from.
func linkFindings(ds []check.Diagnostic) [][3]string {
	out := [][3]string{}
	for _, d := range ds {
		if d.Rule == "links.wrong-address" {
			out = append(out, [3]string{d.Location.Snippet, d.Suggestion, d.Metadata["other_file"]})
		}
	}
	return out
}

// checkTranslationOf runs `kapi check docs/<page>.md --target out/nb/<page>.md`.
func checkTranslationOf(t *testing.T, a *App, recipe, page string) check.Report {
	t.Helper()
	root := filepath.Dir(recipe)
	cmd := newCheckCmd(t, root)
	require.NoError(t, cmd.Flags().Set("target", filepath.Join(root, "out", "nb", page+".md")))
	require.NoError(t, cmd.Flags().Set("target-lang", "nb"))
	report, err := a.ComputeCheck(cmd, []string{filepath.Join(root, "docs", page+".md")})
	require.NoError(t, err)
	return report
}

var kayaksWithTheLinksOfBoats = [][3]string{
	{"boats", "kayaks", "docs/boats.md"},
	{"img/boats.png", "img/kayaks.png", "docs/boats.md"},
}

// A translation whose link and picture are the ones of the same words on another
// page is reported with the address of its own source, and passes the check.
func TestCheckFindsTheLinkOfAnotherText(t *testing.T) {
	a, recipe := linkedPages(t, boatsAndKayaks())
	root := filepath.Dir(recipe)

	out, err := a.computeVerify(sourceShipCommand(t, root), nil)
	require.NoError(t, err)
	gate, ok := gateByName(out, gateChecks)
	require.True(t, ok)
	assert.True(t, gate.Pass, "a wrong link reports and never fails")
	var found [][3]string
	for _, f := range gate.Findings {
		assert.Equal(t, "links.wrong-address", f.Rule)
		assert.Equal(t, "out/nb/kayaks.md", filepath.ToSlash(f.File))
		assert.Equal(t, "nb", f.Locale)
		assert.False(t, f.Fails)
		assert.Contains(t, f.Message, "docs/boats.md")
		found = append(found, [3]string{f.Quote, f.Suggestion, "docs/boats.md"})
	}
	assert.Equal(t, kayaksWithTheLinksOfBoats, found)

	run, err := a.ComputeProjectCheck(t.Context(), ProjectCheckRequest{
		Recipe: recipe,
		Files: []ProjectCheckFileRef{
			// The page the links are from is read last.
			{Path: filepath.Join(root, "docs", "unrelated.md")},
			{Path: filepath.Join(root, "docs", "kayaks.md"), Targets: []ProjectCheckTargetRef{{Locale: "nb", Path: filepath.Join(root, "out", "nb", "kayaks.md")}}},
			{Path: filepath.Join(root, "docs", "boats.md"), Targets: []ProjectCheckTargetRef{{Locale: "nb", Path: filepath.Join(root, "out", "nb", "boats.md")}}},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, kayaksWithTheLinksOfBoats, linkFindings(run.Report.Findings))
	assert.NotEqual(t, check.VerdictFailed, run.Report.Verdict)
	for _, f := range run.Files {
		want := [][3]string{}
		if filepath.Base(f.Path) == "kayaks.md" {
			want = kayaksWithTheLinksOfBoats
		}
		for _, target := range f.Targets {
			assert.Equal(t, want, linkFindings(target.Findings), f.Path)
		}
	}
}

// A check of one page knows the other pages from the project's store. It reads
// none of them, and says nothing where the store holds nothing.
func TestCheckOfOneFileTakesTheOtherTextsFromTheStore(t *testing.T) {
	a, recipe := linkedPages(t, boatsAndKayaks())
	root := filepath.Dir(recipe)

	report := checkTranslationOf(t, a, recipe, "kayaks")
	assert.Empty(t, linkFindings(report.Findings), "no store holds the other page")

	extractNow(t, a, recipe)
	report = checkTranslationOf(t, a, recipe, "kayaks")
	assert.Equal(t, kayaksWithTheLinksOfBoats, linkFindings(report.Findings))
	assert.NotEqual(t, check.VerdictFailed, report.Verdict)
	assert.Empty(t, linkFindings(checkTranslationOf(t, a, recipe, "boats").Findings))

	_, mcpReport, err := a.checkFileMCP(t.Context(), checkFileInput{
		File: filepath.Join(root, "docs", "kayaks.md"), Target: filepath.Join(root, "out", "nb", "kayaks.md"), TargetLang: "nb", Project: recipe,
	})
	require.NoError(t, err)
	assert.Equal(t, kayaksWithTheLinksOfBoats, linkFindings(mcpReport.Findings))

	// What the store still holds of a page that is gone explains nothing.
	require.NoError(t, os.Remove(filepath.Join(root, "docs", "boats.md")))
	assert.Empty(t, linkFindings(checkTranslationOf(t, a, recipe, "kayaks").Findings))
}

// An address that is no other text's is the translator's own, and stays
// unreported, as does a sentence that puts its links in another order.
func TestCheckLeavesOtherAddressesAlone(t *testing.T) {
	const ask = "Ask [the shop](shop.md) or [the harbour](harbour.md).\n"
	for _, tc := range []struct {
		name, page, translation string
		want                    [][3]string
	}{
		{"its own link", "See [prices](a.md).\n\nSee [prices](b.md).\n", "Se [priser](a.md).\n\nSe [priser](b.md).\n", nil},
		{"the link of the text below", "See [prices](a.md).\n\nSee [prices](b.md).\n", "Se [priser](b.md).\n\nSe [priser](b.md).\n", [][3]string{{"b.md", "a.md", "docs/page.md"}}},
		{"a page in the translation's language", "See [prices](a.md).\n\nSee [prices](b.md).\n", "Se [priser](/nb/a).\n\nSe [priser](/nb/b).\n", nil},
		{"the link of another text", "See [prices](a.md).\n\nSee [boats](b.md).\n", "Se [priser](b.md).\n\nSe [båter](b.md).\n", nil},
		{"two links in another order", ask, "Spør [havna](harbour.md) eller [butikken](shop.md).\n", nil},
		{"two links in another order, as another text has them", ask + "\nAsk [the shop](harbour.md) or [the harbour](shop.md).\n", "Spør [havna](harbour.md) eller [butikken](shop.md).\n\nSpør [butikken](harbour.md) eller [havna](shop.md).\n", nil},
		{
			"one link of two", ask + "\nAsk [the shop](store.md) or [the harbour](harbour.md).\n",
			"Spør [butikken](shop.md) eller [havna](harbour.md).\n\nSpør [butikken](shop.md) eller [havna](harbour.md).\n",
			[][3]string{{"shop.md", "store.md", "docs/page.md"}},
		},
		{"a lost link", "See [prices](a.md).\n\nSee [prices](b.md).\n", "Se priser.\n\nSe [priser](b.md).\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, recipe := linkedPages(t, map[string]string{"docs/page.md": tc.page, "out/nb/page.md": tc.translation})
			report := checkTranslationOf(t, a, recipe, "page")
			if tc.want == nil {
				tc.want = [][3]string{}
			}
			assert.Equal(t, tc.want, linkFindings(report.Findings))
			for _, d := range report.Findings {
				if d.Rule == "links.wrong-address" {
					assert.Contains(t, d.Message, "elsewhere in this file")
					assert.Equal(t, "1", d.Metadata["code"], "the code set_attribute writes the address to")
				}
			}
		})
	}
}

// A file that holds its translations is compared with the other files of the
// run, also with those the check cache answers for.
func TestCheckComparesLinksWithFilesFromTheCache(t *testing.T) {
	catalog := func(body string) string {
		return `<?xml version="1.0"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2"><file source-language="en" target-language="nb" datatype="html" original="page.html"><body>
<trans-unit id="1">` + body + `</trans-unit></body></file></xliff>
`
	}
	link := func(to, text string) string {
		return `<bpt id="1">&lt;a href="https://example.com/` + to + `"&gt;</bpt>` + text + `<ept id="1">&lt;/a&gt;</ept>`
	}
	item := project.ContentItem{Path: "cat/*.xlf"}
	a, recipe := changeProject(t, item, map[string]string{
		"cat/a.xlf": catalog("<source>Read " + link("kayaks", "the terms") + "</source><target>Les " + link("boats", "vilkårene") + "</target>"),
		"cat/b.xlf": catalog("<source>Read " + link("boats", "the terms") + "</source>"),
	}, func(p *project.KapiProject) {
		p.Defaults.TargetLanguages = []model.LocaleID{"nb"}
	})
	report := requireEquivalent(t, a, filepath.Dir(recipe), nil)
	assert.Equal(t, [][3]string{{"https://example.com/boats", "https://example.com/kayaks", "cat/b.xlf"}}, linkFindings(report.Findings))
}

// The check records that it ran on each translation with a link, and that it
// catches what it looks for.
func TestCheckRecordsTheLinkCheck(t *testing.T) {
	a, recipe := linkedPages(t, map[string]string{
		"docs/page.md": "See [prices](a.md).\n", "out/nb/page.md": "Se [priser](a.md).\n",
		"docs/plain.md": "Pack light.\n", "out/nb/plain.md": "Pakk lett.\n",
	})
	for page, want := range map[string]check.AnalyzerStatus{"page": check.AnalyzerPassed, "plain": check.AnalyzerNotRequested} {
		var got []check.AnalyzerExecution
		for _, e := range checkTranslationOf(t, a, recipe, page).Execution.Analyzers {
			if e.ID == analyzerLinks {
				got = append(got, e)
			}
		}
		require.Len(t, got, 1, page)
		assert.Equal(t, want, got[0].Status, page)
		if want == check.AnalyzerPassed {
			require.NotNil(t, got[0].Canary)
			assert.Equal(t, check.CanaryCaught, got[0].Canary.Status)
		}
	}
}
