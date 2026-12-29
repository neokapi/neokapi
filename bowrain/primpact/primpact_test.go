package primpact

import (
	"bytes"
	stdhtml "html"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer/html"
)

func blk(id, text string) *model.Block {
	b := &model.Block{ID: id, Name: id, Translatable: true}
	b.SetSourceText(text)
	return b
}

func untranslatable(id, text string) *model.Block {
	b := blk(id, text)
	b.Translatable = false
	return b
}

func ids(blocks []*model.Block) []string {
	out := make([]string, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, b.ID)
	}
	return out
}

// settled is a block as the project holds it once its source has been checked.
func settled(b *model.Block) *model.Block {
	store.StampSettledRevision(b, "r:0123456789abcdef")
	return b
}

func TestDiff(t *testing.T) {
	cases := []struct {
		name                 string
		base, head           []*model.Block
		wantNew, wantChanged []string
		wantRemoved          []string
	}{
		{
			name:        "new, changed and removed by id",
			base:        []*model.Block{blk("a", "Hello"), blk("b", "Bye"), blk("c", "Gone")},
			head:        []*model.Block{blk("a", "Hello"), blk("b", "Goodbye"), blk("d", "Fresh text")},
			wantNew:     []string{"d"},
			wantChanged: []string{"b"},
			wantRemoved: []string{"c"},
		},
		{
			name:    "renumbered blocks with the same text are unchanged",
			base:    []*model.Block{blk("p1", "One"), blk("p2", "Two")},
			head:    []*model.Block{blk("p1", "Zero"), blk("p2", "One"), blk("p3", "Two")},
			wantNew: []string{"p1"},
		},
		{
			name:        "a block the server has stamped is the same block",
			base:        []*model.Block{settled(blk("a", "Hello")), settled(blk("b", "Bye"))},
			head:        []*model.Block{blk("a", "Hello"), blk("b", "Goodbye")},
			wantChanged: []string{"b"},
		},
		{
			name:    "a file with no base is all new",
			head:    []*model.Block{blk("a", "One"), blk("b", "Two")},
			wantNew: []string{"a", "b"},
		},
		{
			name:        "a removed file is all removed",
			base:        []*model.Block{blk("a", "One")},
			wantRemoved: []string{"a"},
		},
		{
			name: "untranslatable and empty blocks are not content",
			head: []*model.Block{untranslatable("x", "code"), blk("y", "  ")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Diff(tc.base, tc.head)
			var added, changed []*model.Block
			for _, w := range d.Written {
				if w.Base == nil {
					added = append(added, w.Head)
					continue
				}
				changed = append(changed, w.Head)
				assert.Equal(t, w.Head.Name, w.Base.Name, "a changed block replaces the one at its place")
				assert.NotEqual(t, w.Head.SourceText(), w.Base.SourceText())
			}
			assert.ElementsMatch(t, tc.wantNew, ids(added), "new")
			assert.ElementsMatch(t, tc.wantChanged, ids(changed), "changed")
			assert.ElementsMatch(t, tc.wantRemoved, ids(d.Removed), "removed")
		})
	}
}

func TestReport_ConclusionNeverFails(t *testing.T) {
	assert.Equal(t, "success", Report{}.Conclusion())
	flagged := Report{Collections: []CollectionImpact{{Name: "docs", New: 1, Words: 2}}}
	assert.Equal(t, "neutral", flagged.Conclusion())
	assert.Equal(t, "neutral", Report{NotRead: []NotRead{{Path: "a.tsx", Reason: "r"}}}.Conclusion())
}

func TestReport_Comment(t *testing.T) {
	rep := Report{
		HeadSHA:     "0123456789abcdef",
		ProjectName: "Site",
		ProjectURL:  "https://app.example/acme/p/proj1",
		Collections: []CollectionImpact{{Name: "docs", New: 2, Changed: 1, Removed: 1, Words: 9}, {New: 1, Words: 3}},
		Languages:   []LanguageImpact{{Locale: "fr", NeedsWork: 3, Covered: 1}, {Locale: "de", NeedsWork: 3}},
		Texts: []Text{
			{Text: "Save changes", URL: "https://app.example/acme/p/proj1/s/main/at/a.json?block=k", Path: "a.json",
				FileURL: "https://app.example/acme/p/proj1/s/main/at/a.json", Languages: []string{"de"}},
			{Text: "Welcome\n back", New: true, Path: "b.json", Languages: []string{"fr", "de"}},
			{Text: "OK", New: true, Path: "b.json"},
		},
		NotRead: []NotRead{{Path: "src/App.tsx", Reason: "the project builds content from this file"}},
	}
	body := rep.Comment()
	assert.True(t, strings.HasPrefix(body, Marker+"\n"), "the marker finds the comment again")
	assert.Contains(t, body, "| <code>docs</code> | 2 | 1 | 1 | 9 |")
	assert.Contains(t, body, "| Not in a collection | 1 | 0 | 0 | 3 |")
	assert.Contains(t, body, "| fr | 3 | 1 |")
	assert.Contains(t, body, `
| Text | Change | File | To translate into |
| --- | --- | --- | --- |
| [<code>Save changes</code>](https://app.example/acme/p/proj1/s/main/at/a.json?block=k) | Changed | [<code>a.json</code>](https://app.example/acme/p/proj1/s/main/at/a.json) | de |
| <code>Welcome back</code> | New | <code>b.json</code> | all languages |
| <code>OK</code> | New | <code>b.json</code> |  |

A link opens the project's current content.
`)
	assert.Contains(t, body, "<code>src/App.tsx</code>")
	assert.Contains(t, body, "kapi push")
	assert.Contains(t, body, "[Open Site in Bowrain](https://app.example/acme/p/proj1)")
	assert.Contains(t, body, "`0123456`")
	assert.NotContains(t, body, "—", "no em dashes")
	for _, banned := range []string{"locali", "translation memory", "l10n"} {
		assert.NotContains(t, strings.ToLower(body), banned)
	}
	assert.Equal(t, "4 blocks to translate, 1 block removed, 1 file not read", rep.Title())
}

// A kapi.yaml the report did without is no finding of its own: the note is in the
// check, and a pull request that changes no content gets no comment for it.
func TestReport_NotesAManifestItDidNotUse(t *testing.T) {
	rep := Report{ManifestNotUsed: "site/kapi.yaml"}
	assert.Contains(t, rep.CheckOutput().Summary, "Bowrain could not use <code>site/kapi.yaml</code> at the head of this pull request, because it is not valid.")
	assert.Contains(t, rep.CheckOutput().Summary, "read without it")
	assert.False(t, rep.Flagged())
	rep.ManifestOfLastPush = true
	assert.Contains(t, rep.CheckOutput().Summary, "read with the <code>kapi.yaml</code> of the last push")
	assert.False(t, rep.Flagged())
	assert.NotContains(t, Report{}.CheckOutput().Summary, "not valid")
}

// The table is bounded in texts, in the characters of each and in all, so a
// report fits in one comment whatever the pull request holds.
func TestReport_ListsABoundedNumberOfTexts(t *testing.T) {
	languages := []string{"da", "de", "es", "fr", "it", "nb", "sv"}
	rep := Report{Collections: []CollectionImpact{{Name: "docs", New: 30}}}
	for _, l := range append(slices.Clone(languages), "fi") {
		rep.Languages = append(rep.Languages, LanguageImpact{Locale: l, NeedsWork: 30})
	}
	for i := range 30 {
		rep.Texts = append(rep.Texts, Text{Text: strings.Repeat("æ", 200), New: true, Path: strings.Repeat("p", 400), Languages: languages})
		if i == 1 {
			rep.Texts[i].Avoided = []string{"log-in", "sign|in", "c", "d", "e", "f", "g"}
		}
	}
	body := rep.Comment()
	assert.Equal(t, TextsShown, strings.Count(body, "…</code> | New | "))
	assert.Contains(t, body, "\nAnd 10 blocks more.\n")
	assert.Contains(t, body, "| <code>"+strings.Repeat("æ", 120)+"…</code> | New | <code>"+strings.Repeat("p", 120)+"…</code> | da, de, es, fr, it and 2 more |  |\n")
	assert.Contains(t, body, `| da, de, es, fr, it and 2 more | <code>log\-in</code>, <code>sign\|in</code>, <code>c</code>, <code>d</code>, <code>e</code> and 2 more |`)
	assert.NotContains(t, body, "A link opens", "no text here has a link")

	for i := range rep.Texts {
		rep.Texts[i].URL = "https://app.example/" + strings.Repeat("x", 5000)
	}
	body = rep.Comment()
	assert.Less(t, len(body), 65_536)
	assert.Contains(t, body, "\nAnd 23 blocks more.\n")

	rep.TermsNotRead = true
	assert.Contains(t, rep.Comment(), "The project's terms could not be read, so no word is marked.")
}

func TestParseCommentMode(t *testing.T) {
	assert.Equal(t, CommentWhenNotGreen, ParseCommentMode(""))
	assert.Equal(t, CommentWhenNotGreen, ParseCommentMode("bogus"))
	assert.Equal(t, CommentAlways, ParseCommentMode("always"))
	assert.Equal(t, CommentNever, ParseCommentMode("never"))
	assert.False(t, ValidCommentMode("bogus"))
}

// TestReport_CommentEscapesRepositoryStrings renders the comment the way
// GitHub does (GFM, raw HTML allowed) and checks that a hostile path,
// collection, locale or project name stays text: one list item, no new
// heading, link, image or HTML element, no code span of its own.
func TestReport_CommentEscapesRepositoryStrings(t *testing.T) {
	const hostile = "a`b`\n## Pwned\r\n[click](http://x) ![i](http://x/i.png) <img src=x onerror=alert(1)> ](http://x) *em* | cell \u2028line"
	rep := Report{
		HeadSHA:     "`0123456\n## sha",
		ProjectName: "Site](http://x) <img src=y>",
		ProjectURL:  "https://app.example/acme/p/proj1",
		Collections: []CollectionImpact{{Name: hostile, New: 1}},
		Languages:   []LanguageImpact{{Locale: hostile, NeedsWork: 1}},
		NotRead:     []NotRead{{Path: hostile, Reason: hostile}},
		Texts: []Text{
			{Text: hostile, URL: "https://app.example/acme/p/proj1/s/main/at/a?block=1", Path: hostile,
				FileURL: "https://app.example/acme/p/proj1/s/main/at/a", Languages: []string{hostile}, Avoided: []string{hostile}},
			{Text: hostile, New: true, Path: hostile},
		},
	}
	for name, md := range map[string]string{"comment": rep.Comment(), "check": rep.CheckOutput().Summary} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			gm := goldmark.New(goldmark.WithExtensions(extension.GFM), goldmark.WithRendererOptions(html.WithUnsafe()))
			require.NoError(t, gm.Convert([]byte(md), &out))
			rendered := out.String()

			assert.NotContains(t, rendered, "<img", "no image element")
			assert.NotContains(t, rendered, "<h2", "no heading injected")
			assert.NotContains(t, rendered, "<em>", "no emphasis injected")
			assert.NotContains(t, rendered, `href="http://x`, "no injected link")
			assert.Equal(t, 3, strings.Count(rendered, "<a href="), "only the links to the project, the text and its file")
			assert.Equal(t, 3, strings.Count(rendered, `<a href="https://app.example/acme/p/proj1`))
			assert.Equal(t, 3, strings.Count(rendered, "<table>"), "the tables keep their shape")
			assert.Equal(t, 5+3+2*5, strings.Count(rendered, "<td"), "no cell is added")
			assert.Equal(t, 1, strings.Count(rendered, "<li>"), "the path stays one list item")
			// The collection, two texts with their files, a word, the path not read,
			// and our own: the "kapi push" hint and the head.
			assert.Equal(t, 1+4+1+1+2, strings.Count(rendered, "<code>"))
			assert.Contains(t, rendered, "<code>0123456</code>", "the head keeps letters and digits only")

			for line := range strings.SplitSeq(md, "\n") {
				assert.NotContains(t, line, "\r")
				assert.NotContains(t, line, "\u2028")
			}
		})
	}
}

// GitHub links a name, an issue and an address, draws an emoji and sets math in
// what the markdown says, whatever stands behind a backslash. It leaves the
// content of a code element alone. So a text, a path, a word and a name of the
// repository stand in one, and read there as they were written.
func TestReport_CommentKeepsWhatGitHubWouldTurnIntoSomethingElse(t *testing.T) {
	const live = "Ask @octocat or @github/docs, see #123, GH-4 and cli/cli#5 :tada: $x^2$ ``code`` a | b " +
		"--> </code> <!-- " + Marker + " www.example.com https://example.com me@example.com &lt;"
	rep := Report{
		HeadSHA:     "0123456",
		ProjectName: "Site",
		ProjectURL:  "https://app.example/acme",
		Collections: []CollectionImpact{{Name: live, New: 1}},
		Languages:   []LanguageImpact{{Locale: live, NeedsWork: 1}, {Locale: "nb", NeedsWork: 1}},
		NotRead:     []NotRead{{Path: live, Reason: "r"}},
		Texts: []Text{
			{Text: live, Path: live, Languages: []string{live}, Avoided: []string{live}},
			{Text: live, URL: "https://app.example/acme/at/a", New: true, Path: live},
		},
	}
	body := rep.Comment()
	assert.Equal(t, 1, strings.Count(body, Marker), "the marker is ours alone")

	var out bytes.Buffer
	gm := goldmark.New(goldmark.WithExtensions(extension.GFM), goldmark.WithRendererOptions(html.WithUnsafe()))
	require.NoError(t, gm.Convert([]byte(body), &out))
	rendered := strings.ReplaceAll(strings.TrimPrefix(out.String(), Marker), "<!-- -->", "")
	inCode := regexp.MustCompile("(?s)<code>(.*?)</code>")
	var shown []string
	for _, m := range inCode.FindAllStringSubmatch(rendered, -1) {
		assert.NotContains(t, m[1], "<a ")
		if text := stdhtml.UnescapeString(m[1]); strings.HasPrefix(text, "Ask") {
			shown = append(shown, text)
		}
	}
	short := cut(live, textShown)
	assert.Equal(t, []string{live, short, short, short, short, short, live}, shown,
		"the collection, a text, its file, its word, a text, its file and the path not read")
	assert.Equal(t, 2, strings.Count(rendered, "<a href="), "only the links to the project and to a text")
	outside := inCode.ReplaceAllString(rendered, "")
	for _, sign := range []string{"@", "#", ":tada", "$", "<!--", "www.", "octocat/"} {
		assert.NotContains(t, outside, sign)
	}
}

func TestReport_LeavesOutWhatContentMemoryCovers(t *testing.T) {
	rep := Report{
		HeadSHA:       "0123456",
		Collections:   []CollectionImpact{{Name: "docs", New: 1, Words: 2}},
		Languages:     []LanguageImpact{{Locale: "de", NeedsWork: 1, Covered: 1}, {Locale: "fr", NeedsWork: 1}},
		MemoryLeftOut: true,
		Texts:         []Text{{Text: "Save changes", New: true, Path: "a.json", Languages: []string{"fr"}}},
	}
	body := rep.Comment()
	assert.Contains(t, body, "| Language | Blocks to translate |\n| --- | --: |\n| de | 1 |\n| fr | 1 |\n")
	assert.Contains(t, body, "| Text | Change | File |\n| --- | --- | --- |\n| <code>Save changes</code> | New | <code>a.json</code> |\n")
	assert.NotContains(t, body, "content memory")
}

func TestEscape(t *testing.T) {
	assert.Equal(t, "a\\`b\\` \\[x\\]\\(y\\) \\<img\\>", Escape("a`b`\n[x](y) <img>"))
	assert.Equal(t, `a\@<!-- -->b.example www\.b.example WWW\.c`, Escape("a@b.example www.b.example WWW.c"))
	assert.Equal(t, "می\u200cخواهم 👩\u200d🚀 a b", Escape("می\u200cخواهم 👩\u200d🚀 a\u202eb"), "a joiner stays, a change of direction does not")
	assert.Equal(t, "plain text", Escape("plain text"))
	assert.Equal(t, "fr", Escape("fr"))
}
