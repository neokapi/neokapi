package openxml

import (
	"bytes"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wordWithEveryPart is a Word file with text in each part the reader follows.
func wordWithEveryPart(t *testing.T) []byte {
	t.Helper()
	p := func(text string) string { return `<w:p><w:r><w:t>` + text + `</w:t></w:r></w:p>` }
	part := func(root, body string) string { return `<w:` + root + ` ` + wmlNS + `>` + body + `</w:` + root + `>` }
	return docxWithParts(t, map[string]string{
		"word/document.xml":          part("document", `<w:body><w:p><w:pPr><w:pStyle w:val="Top"/></w:pPr><w:r><w:t>Body</w:t></w:r></w:p></w:body>`),
		"word/header1.xml":           part("hdr", p("Header")),
		"word/footer1.xml":           part("ftr", p("Footer")),
		"word/footnotes.xml":         part("footnotes", `<w:footnote w:id="1">`+p("Footnote")+`</w:footnote>`),
		"word/endnotes.xml":          part("endnotes", `<w:endnote w:id="1">`+p("Endnote")+`</w:endnote>`),
		"word/comments.xml":          part("comments", `<w:comment w:id="1">`+p("Comment")+`</w:comment>`),
		"word/glossary/document.xml": part("glossaryDocument", `<w:docParts><w:docPart><w:docPartBody>`+p("Building block")+`</w:docPartBody></w:docPart></w:docParts>`),
		"word/styles.xml":            part("styles", `<w:style w:type="paragraph" w:styleId="Top"><w:name w:val="heading 1"/></w:style>`),
		"word/settings.xml":          part("settings", `<w:themeFontLang w:val="en-US"/>`),
		"docProps/core.xml": `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" ` +
			`xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Title</dc:title></cp:coreProperties>`,
		"_rels/.rels": relsOf(relTypeMainDoc, "word/document.xml", relTypeCoreProps, "docProps/core.xml"),
		"word/_rels/document.xml.rels": relsOf(relTypeHeader, "header1.xml", relTypeFooter, "footer1.xml",
			relTypeFootnotes, "footnotes.xml", relTypeEndnotes, "endnotes.xml", relTypeComments, "comments.xml",
			relTypeGlossaryDocument, "glossary/document.xml", relTypeStyles, "styles.xml", relTypeSettings, "settings.xml"),
	})
}

// strictNamespaces are the Strict names of ISO/IEC 29500-1 §A.1 for the
// Transitional ones Office writes by default.
var strictNamespaces = strings.NewReplacer(
	transitionalRelTypes, strictRelTypes,
	"http://schemas.openxmlformats.org/officeDocument/2006/relationships", "http://purl.oclc.org/ooxml/officeDocument/relationships",
	"http://schemas.openxmlformats.org/wordprocessingml/2006/main", "http://purl.oclc.org/ooxml/wordprocessingml/main",
	"http://schemas.openxmlformats.org/spreadsheetml/2006/main", "http://purl.oclc.org/ooxml/spreadsheetml/main",
	"http://schemas.openxmlformats.org/presentationml/2006/main", "http://purl.oclc.org/ooxml/presentationml/main",
	"http://schemas.openxmlformats.org/drawingml/2006/main", "http://purl.oclc.org/ooxml/drawingml/main",
)

// A package names its parts by relationships, and may write a target relative
// to the part that names it or from the root of the package, in a Transitional
// or a Strict package. Every form reads the same text, and is written back as it
// was.
func TestEveryFormOfARelationshipReadsTheSame(t *testing.T) {
	target := regexp.MustCompile(` Target="([^"]*)"`)
	fromRoot := func(name string, data []byte) (string, []byte) {
		if !strings.HasSuffix(name, ".rels") {
			return name, data
		}
		return name, []byte(target.ReplaceAllStringFunc(string(data), func(attr string) string {
			to := target.FindStringSubmatch(attr)[1]
			if strings.Contains(to, ":") || strings.HasPrefix(to, "/") {
				return attr
			}
			return ` Target="/` + path.Join(path.Dir(path.Dir(name)), to) + `"`
		}))
	}
	strict := func(name string, data []byte) (string, []byte) {
		return name, []byte(strictNamespaces.Replace(string(data)))
	}
	// Part names are compared without regard to case, and as URIs.
	otherCase := func(name string, data []byte) (string, []byte) {
		if dir, base := path.Split(name); strings.HasSuffix(name, ".rels") && base != ".rels" {
			return dir + strings.ToUpper(base[:1]) + base[1:], data
		} else if dir != "" && base != ".rels" {
			return dir + strings.ToUpper(base), data
		}
		return name, data
	}
	encoded := func(name string, data []byte) (string, []byte) {
		if strings.HasSuffix(name, ".rels") {
			return name, regexp.MustCompile(`(Target="[^":]*)\.xml"`).ReplaceAll(data, []byte(`$1%2Exml"`))
		}
		return name, data
	}

	workbook, err := os.ReadFile("testdata/EksempelFiltrering.xlsx")
	require.NoError(t, err)
	deck, err := os.ReadFile("testdata/table.pptx")
	require.NoError(t, err)
	for _, file := range []struct {
		name string
		data []byte
	}{{"a.docx", wordWithEveryPart(t)}, {"a.xlsx", workbook}, {"a.pptx", deck}} {
		want := readBlocksWith(t, file.data, file.name, nil)
		content := 0
		for _, b := range want {
			if !strings.HasPrefix(b.Properties["partPath"], "docProps/") {
				content++
			}
		}
		require.NotZero(t, content)
		for _, form := range []struct {
			name string
			part func(string, []byte) (string, []byte)
		}{{"targets from the root", fromRoot}, {"strict", strict}, {"entries in another case", otherCase}, {"targets as URIs", encoded}} {
			t.Run(file.name+" "+form.name, func(t *testing.T) {
				pkg := rebuild(t, file.data, form.part)
				require.NotEqual(t, rebuild(t, file.data, func(n string, d []byte) (string, []byte) { return n, d }), pkg)
				got := readBlocksWith(t, pkg, file.name, nil)
				assert.Equal(t, lower(described(want)), lower(described(got)), "a name is the entry's own spelling")
				back := zipEntries(t, skeletonRoundtripBytes(t, pkg, file.name))
				for name, data := range zipEntries(t, pkg) {
					assert.Equal(t, string(data), string(back[name]), name)
				}
			})
		}
	}
}

func lower(lines []string) string { return strings.ToLower(strings.Join(lines, "\n")) }

// described lists what a reader of the blocks sees: the name, the text and the
// role of each.
func described(blocks []*model.Block) []string {
	var out []string
	for _, b := range blocks {
		out = append(out, b.Name+" | "+b.SourceText()+" | "+b.SemanticRole())
	}
	return out
}

// Word on the web, for one, gives parts names of its own. What a part is follows
// from the relationship that names it.
func TestPartsOfOtherNames(t *testing.T) {
	t.Run("Word", func(t *testing.T) {
		names := strings.NewReplacer("document.xml", "document2.xml", "styles.xml", "styles2.xml", "settings.xml", "settings2.xml", "docProps/core.xml", "package/services/a1.psmdcp")
		pkg := rebuild(t, wordWithEveryPart(t), func(name string, data []byte) (string, []byte) {
			if name == "[Content_Types].xml" || strings.HasSuffix(name, ".rels") {
				data = []byte(names.Replace(string(data)))
			}
			return names.Replace(name), data
		})
		var texts []string
		for _, b := range readBlocksWith(t, pkg, "a.docx", nil) {
			texts = append(texts, b.SourceText())
			if b.SourceText() == "Body" {
				assert.Equal(t, model.RoleHeading, b.SemanticRole(), "the role comes from styles2.xml")
			}
		}
		assert.Equal(t, []string{"Body", "Header", "Footer", "Footnote", "Endnote", "Comment", "Building block", "Title"}, texts)
		out := roundTripDocxLang(t, pkg, "en", "fr")
		assert.Contains(t, string(zipPartBytes(t, out, "word/settings2.xml")), `w:val="fr"`)
	})
	t.Run("Excel", func(t *testing.T) {
		data, err := os.ReadFile("testdata/EksempelFiltrering.xlsx")
		require.NoError(t, err)
		names := strings.NewReplacer("workbook.xml", "book.xml", "sharedStrings.xml", "strings.xml", "worksheets/sheet", "pages/p", "tables/table", "lists/l")
		pkg := rebuild(t, data, func(name string, data []byte) (string, []byte) {
			if name == "[Content_Types].xml" || strings.HasSuffix(name, ".rels") {
				data = []byte(names.Replace(string(data)))
			}
			return names.Replace(name), data
		})
		var want, got []string
		for _, b := range readBlocksWith(t, data, "a.xlsx", nil) {
			want = append(want, b.SourceText())
		}
		for _, b := range readBlocksWith(t, pkg, "a.xlsx", nil) {
			got = append(got, b.SourceText())
		}
		assert.Equal(t, want, got)
	})
}

// A part that a relationship names and the package does not hold is an error
// that says which: the reader would otherwise leave its text out unsaid.
func TestAPartThePackageLacksIsAnError(t *testing.T) {
	deck, err := os.ReadFile("testdata/table.pptx")
	require.NoError(t, err)
	workbook, err := os.ReadFile("testdata/EksempelFiltrering.xlsx")
	require.NoError(t, err)
	word := wordWithEveryPart(t)
	for _, tc := range []struct {
		uri  string
		data []byte
		part string
	}{
		{"a.docx", word, "word/document.xml"},
		{"a.docx", word, "word/header1.xml"},
		{"a.xlsx", workbook, "xl/workbook.xml"},
		{"a.xlsx", workbook, "xl/worksheets/sheet2.xml"},
		{"a.pptx", deck, "ppt/slides/slide2.xml"},
	} {
		t.Run(tc.part, func(t *testing.T) {
			pkg := rebuild(t, tc.data, func(name string, data []byte) (string, []byte) {
				if name == tc.part {
					return "", nil
				}
				return name, data
			})
			assert.ErrorContains(t, readError(t, pkg, tc.uri), tc.part)
		})
	}
	t.Run("no main part named", func(t *testing.T) {
		pkg := withPart(t, word, "_rels/.rels", relsOf(relTypeCoreProps, "docProps/core.xml"))
		assert.ErrorContains(t, readError(t, pkg, "a.docx"), "has no main part in _rels/.rels")
	})
}

// Files other programs wrote: one from the .NET packaging library, whose
// targets start at the root of the package, and two that Office saved as Strict
// Open XML.
func TestFilesOfOtherWritersAreRead(t *testing.T) {
	for file, want := range map[string]string{
		"open-xml-sdk/NoDocProps.docx": "Video provides a powerful way to help you prove your point.",
		"test_859.xlsx":                "Cell 1A",
		"test_859.pptx":                "Subtitle 1",
	} {
		t.Run(file, func(t *testing.T) {
			pkg, err := os.ReadFile("testdata/" + file)
			require.NoError(t, err)
			var text strings.Builder
			for _, b := range readBlocksWith(t, pkg, file, nil) {
				if !strings.HasPrefix(b.Properties["partPath"], "docProps/") {
					text.WriteString(b.SourceText() + "\n")
				}
			}
			assert.Contains(t, text.String(), want)

			// An edit changes the one part it is in, and the next read has it.
			edited := editSourceInPlace(t, pkg, file, replaceInSource(want, "Another text"))
			before, after := zipEntries(t, pkg), zipEntries(t, edited)
			var changed []string
			for name, data := range before {
				if !bytes.Equal(data, after[name]) {
					changed = append(changed, name)
				}
			}
			assert.Len(t, changed, 1)
			assert.Contains(t, strings.Join(described(readBlocksWith(t, edited, file, nil)), "\n"), "Another text")
		})
	}
}

// readError is the first error a read of the file gives.
func readError(t *testing.T, data []byte, uri string) error {
	t.Helper()
	reader := NewReader()
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromReader(bytes.NewReader(data), uri, model.LocaleEnglish)))
	defer reader.Close()
	var err error
	for r := range reader.Read(t.Context()) {
		if err == nil {
			err = r.Error
		}
	}
	return err
}
