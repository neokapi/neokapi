package host

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests recycle a translation into a file with the same words and other
// links and images, and read the bytes of the file the run wrote.

// linkedDoc writes a document of one format: a sentence with a link and one
// with an image, in English or Norwegian.
type linkedDoc struct {
	format registry.FormatID
	ext    string
	write  func(t *testing.T, nb bool, link, image string) string
	// ownCodes says that a file of the format always leads where its source
	// does, whatever address the translation has: a Word link names its address
	// by a number of its own file, and the XLIFF writer places a translation in
	// the codes of the unit's source.
	ownCodes bool
	// reads returns the links and images a written file holds.
	reads func(t *testing.T, file string) []string
}

func inLanguage(nb bool, english, norwegian string) string {
	if nb {
		return norwegian
	}
	return english
}

var linkedDocs = []linkedDoc{
	{
		format: "markdown", ext: ".md",
		write: func(_ *testing.T, nb bool, link, image string) string {
			return fmt.Sprintf(inLanguage(nb,
				"Read [the guide](%s) first.\n\nSee ![a chart](%s) here.\n",
				"Les [guiden](%s) først.\n\nSe ![et diagram](%s) her.\n"), link, image)
		},
		reads: func(t *testing.T, file string) []string {
			body, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.Contains(t, string(body), "Les [guiden](", "the words are recycled")
			return submatches(`\]\(([^)]*)\)`, string(body))
		},
	},
	{
		format: "html", ext: ".html",
		write: func(_ *testing.T, nb bool, link, image string) string {
			return fmt.Sprintf(inLanguage(nb,
				`<html><body><p>Read <a href="%s">the guide</a> first.</p><p>See <img src="%s" alt="a chart"> here.</p></body></html>`,
				`<html><body><p>Les <a href="%s">guiden</a> først.</p><p>Se <img src="%s" alt="et diagram"> her.</p></body></html>`), link, image)
		},
		reads: func(t *testing.T, file string) []string {
			body, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.Contains(t, string(body), ">guiden</a>", "the words are recycled")
			assert.Contains(t, string(body), "<p>Se <img", "the words are recycled")
			assert.Contains(t, string(body), `alt="et diagram"`, "the description is a text of its own")
			return submatches(`(?:href|src)="([^"]*)"`, string(body))
		},
	},
	{
		format: "xliff", ext: ".xlf", ownCodes: true,
		write: func(_ *testing.T, nb bool, link, image string) string {
			unit := func(id, english, norwegian, address string) string {
				return fmt.Sprintf(`<trans-unit id="%s"><source>%s</source></trans-unit>`, id, fmt.Sprintf(inLanguage(nb, english, norwegian), address))
			}
			return `<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2"><file original="a" source-language="en" target-language="nb" datatype="html"><body>` +
				unit("1", `Read <bpt id="1">&lt;a href="%s"&gt;</bpt>the guide<ept id="1">&lt;/a&gt;</ept> first.`,
					`Les <bpt id="1">&lt;a href="%s"&gt;</bpt>guiden<ept id="1">&lt;/a&gt;</ept> først.`, link) +
				unit("2", `See <ph id="1">&lt;img src="%s"&gt;</ph> here.`, `Se <ph id="1">&lt;img src="%s"&gt;</ph> her.`, image) +
				`</body></file></xliff>`
		},
		reads: func(t *testing.T, file string) []string {
			body, err := os.ReadFile(file)
			require.NoError(t, err)
			targets := strings.Join(submatches(`(?s)<target[^>]*>(.*?)</target>`, string(body)), "\n")
			assert.Contains(t, targets, "guiden", "the words are recycled")
			return submatches(`(?:href|src)="([^"]*)"`, targets)
		},
	},
	{
		format: "openxml", ext: ".docx", ownCodes: true,
		write: func(t *testing.T, nb bool, link, image string) string {
			// The document's first link has the number the other document gives
			// to the link of the sentence.
			return wordFile(t, []wordLink{{"rId1", "https://a.example/first"}, {"rId2", link}, {"rId3", image}},
				inLanguage(nb,
					`<w:p>`+wordRun("Start ")+wordHyperlink("rId1", "here")+wordRun(".")+`</w:p><w:p>`+wordRun("Read ")+wordHyperlink("rId2", "the guide")+wordRun(" first.")+`</w:p><w:p>`+wordRun("See ")+wordHyperlink("rId3", "a chart")+wordRun(" here.")+`</w:p>`,
					`<w:p>`+wordRun("Les ")+wordHyperlink("rId2", "guiden")+wordRun(" først.")+`</w:p><w:p>`+wordRun("Se ")+wordHyperlink("rId3", "et diagram")+wordRun(" her.")+`</w:p>`))
		},
		reads: func(t *testing.T, file string) []string {
			body, targets := readWordFile(t, file)
			assert.Contains(t, body, "guiden", "the words are recycled")
			var out []string
			for _, id := range submatches(`<w:hyperlink [^>]*r:id="([^"]*)"`, body)[1:] {
				out = append(out, targets[id])
			}
			return out
		},
	},
}

func submatches(pattern, s string) []string {
	var out []string
	for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

type wordLink struct{ id, target string }

func wordRun(text string) string {
	return `<w:r><w:t xml:space="preserve">` + text + `</w:t></w:r>`
}

func wordHyperlink(id, text string) string {
	return `<w:hyperlink r:id="` + id + `">` + wordRun(text) + `</w:hyperlink>`
}

func wordFile(t *testing.T, links []wordLink, body string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, content string) {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + content))
		require.NoError(t, err)
	}
	const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	add("[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`)
	add("_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="`+rel+`/officeDocument" Target="word/document.xml"/></Relationships>`)
	var rels strings.Builder
	for _, l := range links {
		fmt.Fprintf(&rels, `<Relationship Id="%s" Type="%s/hyperlink" Target="%s" TargetMode="External"/>`, l.id, rel, l.target)
	}
	add("word/_rels/document.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+rels.String()+`</Relationships>`)
	add("word/document.xml", `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="`+rel+`"><w:body>`+body+`</w:body></w:document>`)
	require.NoError(t, zw.Close())
	return buf.String()
}

// readWordFile returns the document part of a Word file, and where each of its
// relationships leads.
func readWordFile(t *testing.T, file string) (string, map[string]string) {
	t.Helper()
	zr, err := zip.OpenReader(file)
	require.NoError(t, err)
	defer zr.Close()
	part := func(name string) string {
		f, err := zr.Open(name)
		require.NoError(t, err)
		defer f.Close()
		b, err := io.ReadAll(f)
		require.NoError(t, err)
		return string(b)
	}
	targets := map[string]string{}
	for _, r := range submatches(`(<Relationship [^>]*>)`, part("word/_rels/document.xml.rels")) {
		targets[submatches(` Id="([^"]*)"`, r)[0]] = submatches(` Target="([^"]*)"`, r)[0]
	}
	return part("word/document.xml"), targets
}

// readRuns reads the source runs of a document's texts, in order, as a project
// reads them.
func readRuns(t *testing.T, a *App, format registry.FormatID, doc string) [][]model.Run {
	t.Helper()
	r, err := a.FormatReg.NewReader(format)
	require.NoError(t, err)
	project.WireReadSkeleton(a.FormatReg, string(format), r)
	require.NoError(t, r.Open(t.Context(), &model.RawDocument{
		SourceLocale: "en", TargetLocale: "nb", Encoding: "UTF-8", Reader: io.NopCloser(strings.NewReader(doc)),
	}))
	defer r.Close()
	var out [][]model.Run
	for res := range r.Read(t.Context()) {
		require.NoError(t, res.Error)
		if b, ok := res.Part.Resource.(*model.Block); ok && b.Translatable {
			out = append(out, b.SourceRuns())
		}
	}
	return out
}

// approve puts the pairs of two documents in the project's content memory.
func approve(t *testing.T, a *App, recipe, id string, english, norwegian [][]model.Run) {
	t.Helper()
	require.Len(t, norwegian, len(english))
	layout, err := project.LayoutFor(recipe)
	require.NoError(t, err)
	db, err := a.ProjectDB(context.Background(), layout.Root)
	require.NoError(t, err)
	for i := range english {
		require.NoError(t, db.Memory().Add(context.Background(), memory.Entry{
			ID: fmt.Sprintf("%s-%d", id, i), HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{"en": english[i], "nb": norwegian[i]},
		}))
	}
}

func TestRecycle_AFileKeepsItsOwnLinksAndImages(t *testing.T) {
	const (
		theirLink, theirImage = "https://a.example/one", "one.png"
		link, image           = "https://b.example/two", "two.png"
	)
	for _, doc := range linkedDocs {
		for _, tc := range []struct {
			name string
			// link and image are what the project's file holds, and approvedLink
			// what the approved translation leads to.
			link, image, approvedLink string
			want                      []string
		}{
			{name: "another link and image", link: link, image: image, approvedLink: theirLink, want: []string{link, image}},
			{name: "the same", link: theirLink, image: theirImage, approvedLink: theirLink, want: []string{theirLink, theirImage}},
			{name: "a link changed for the language", link: theirLink, image: theirImage, approvedLink: "https://a.example/nb/one", want: []string{"https://a.example/nb/one", theirImage}},
			{name: "a link changed for the language, another link", link: link, image: image, approvedLink: "https://a.example/nb/one", want: []string{link, image}},
		} {
			t.Run(string(doc.format)+"/"+tc.name, func(t *testing.T) {
				devenvtest.DataRoot(t)
				a, cmd, recipe, dir := recipeFormatProject(t,
					map[string]string{"en/page" + doc.ext: doc.write(t, false, tc.link, tc.image)},
					[]project.Collection{{Name: "pages", Content: []project.ContentItem{{
						Path: "en/*" + doc.ext, Target: "{lang}/*" + doc.ext, Format: &project.FormatSpec{Name: string(doc.format)},
					}}}}, nil)
				// The Word document has a sentence nobody translated.
				gateAt(t, recipe, 50)
				english := withLinks(readRuns(t, a, doc.format, doc.write(t, false, theirLink, theirImage)), "Start")
				norwegian := withLinks(readRuns(t, a, doc.format, doc.write(t, true, tc.approvedLink, theirImage)), "Start")
				approve(t, a, recipe, "approved", english, norwegian)

				converge(t, a, cmd, recipe)
				want := tc.want
				if doc.ownCodes {
					want = []string{tc.link, tc.image}
				}
				assert.Equal(t, want, doc.reads(t, filepath.Join(dir, "nb", "page"+doc.ext)))
			})
		}
	}
}

// withLinks leaves out the texts that start with skip.
func withLinks(texts [][]model.Run, skip string) [][]model.Run {
	var out [][]model.Run
	for _, runs := range texts {
		if !strings.HasPrefix(model.RunsText(runs), skip) {
			out = append(out, runs)
		}
	}
	return out
}

// TestRecycle_AnApprovalStaysWithItsText recycles the translation a reviewer
// approved for one page into a second page with the same words and other
// links. The second page leads where its own source does, and its texts wait
// for a reviewer.
func TestRecycle_AnApprovalStaysWithItsText(t *testing.T) {
	devenvtest.DataRoot(t)
	doc := linkedDocs[0]
	a, cmd, recipe, dir := recipeFormatProject(t, map[string]string{
		"en/page" + doc.ext: doc.write(t, false, "https://a.example/one", "one.png"),
		"nb/page" + doc.ext: doc.write(t, true, "https://a.example/one", "one.png"),
	}, []project.Collection{{Name: "pages", Content: []project.ContentItem{{
		Path: "en/*" + doc.ext, Target: "{lang}/*" + doc.ext, Format: &project.FormatSpec{Name: string(doc.format)},
	}}}}, nil)
	waiting := func(a *App) []ReviewQueueItem {
		q, err := a.ReviewQueue(t.Context(), recipe, "", ReviewQueueOptions{})
		require.NoError(t, err)
		return q.Pending
	}
	items := waiting(a)
	require.Len(t, items, 2)
	for _, it := range items {
		changed, err := decideUnit(t.Context(), a, recipe, ReviewUnitRef{File: it.File, Locale: it.Locale, Key: it.Key}, ReviewDecisionApproved, "")
		require.NoError(t, err)
		require.True(t, changed)
	}
	converge(t, a, cmd, recipe)
	require.Empty(t, waiting(a))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "en", "second"+doc.ext),
		[]byte(doc.write(t, false, "https://a.example/two", "two.png")), 0o644))
	a, cmd = freshApp(t, recipe)
	converge(t, a, cmd, recipe)
	assert.Equal(t, []string{"https://a.example/two", "two.png"}, doc.reads(t, filepath.Join(dir, "nb", "second"+doc.ext)))
	assert.Equal(t, []string{"https://a.example/one", "one.png"}, doc.reads(t, filepath.Join(dir, "nb", "page"+doc.ext)))
	items = waiting(a)
	require.Len(t, items, 2)
	for _, it := range items {
		assert.Equal(t, "en/second"+doc.ext, it.Relative)
	}
}
