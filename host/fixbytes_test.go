package host

import (
	"archive/zip"
	"bytes"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// officeVoice is the voice of the Office files in testdata/fix.
const officeVoice = `name: Office Voice
terms:
  - term: Fjord Book
    replacement: Fjordbook
  - term: client
    replacement: guest
`

// xmlTag matches a tag of an XML part.
var xmlTag = regexp.MustCompile(`<[^>]*>`)

// kapi fix writes the words of the project into Word, PowerPoint and Excel
// files, as python-docx, python-pptx and openpyxl write them and as LibreOffice
// saves them, and into the OpenDocument files of LibreOffice. Each file keeps
// its parts and their order, each part with no word to replace keeps its
// compressed bytes, and in the others every tag stays the same, xml:space among
// them. Words that a formatting change divides are left for a person.
func TestFixFiles_OfficeFiles(t *testing.T) {
	cases := []struct {
		file    string
		fixed   int
		rewrite int
		parts   []string // the parts with a word to replace
	}{
		{file: "word.docx", fixed: 12, rewrite: 1, parts: []string{"word/document.xml", "word/footer1.xml", "word/header1.xml"}},
		{file: "libreoffice-word.docx", fixed: 14, rewrite: 1, parts: []string{"word/document.xml", "word/footer2.xml", "word/footer3.xml", "word/header2.xml", "word/header3.xml"}},
		{file: "slides.pptx", fixed: 7, parts: []string{"ppt/notesSlides/notesSlide1.xml", "ppt/slides/slide1.xml", "ppt/slides/slide2.xml"}},
		{file: "libreoffice-slides.pptx", fixed: 7, parts: []string{"ppt/notesSlides/notesSlide1.xml", "ppt/slides/slide1.xml", "ppt/slides/slide2.xml"}},
		{file: "sheet.xlsx", fixed: 7, parts: []string{"xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml"}},
		{file: "libreoffice-sheet.xlsx", fixed: 5, parts: []string{"xl/sharedStrings.xml"}},
		{file: "libreoffice-word.odt", fixed: 12, rewrite: 1, parts: []string{"content.xml", "styles.xml"}},
		{file: "libreoffice-slides.odp", fixed: 7, parts: []string{"content.xml"}},
		{file: "libreoffice-sheet.ods", fixed: 8, parts: []string{"content.xml"}},
	}
	f := newFixFixture(t)
	voice := filepath.Join(f.root, "office.yaml")
	require.NoError(t, os.WriteFile(voice, []byte(officeVoice), 0o644))
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			original, err := os.ReadFile(filepath.Join(checkoutDir, "testdata", "fix", tc.file))
			require.NoError(t, err)
			path := filepath.Join(f.root, tc.file)
			require.NoError(t, os.WriteFile(path, original, 0o644))
			cmd := f.command(t, nil)
			cmd.Flags().String("profile-file", voice, "")

			res, err := f.app.FixFiles(cmd, FixOptions{Paths: []string{tc.file}})
			require.NoError(t, err)
			assert.Empty(t, res.NotFixed)
			assert.Equal(t, tc.fixed, res.Fixed)
			assert.Len(t, res.NeedsRewrite, tc.rewrite)

			was, now := zipFiles(t, original), zipFiles(t, []byte(fixedBytes(t, path)))
			require.Len(t, now, len(was))
			var changed []string
			for i, part := range was {
				require.Equal(t, part.Name, now[i].Name, "the parts keep their order")
				if bytes.Equal(rawPart(t, part), rawPart(t, now[i])) {
					continue
				}
				changed = append(changed, part.Name)
				before, after := partText(t, part), partText(t, now[i])
				assert.Equal(t, xmlTag.FindAllString(before, -1), xmlTag.FindAllString(after, -1), "%s keeps its tags", part.Name)
				want := strings.NewReplacer("Fjord Book", "Fjordbook", "client", "guest", "Client", "Guest").
					Replace(html.UnescapeString(xmlTag.ReplaceAllString(before, "")))
				want = strings.Replace(want, "Half bold: Fjordbook", "Half bold: Fjord Book", 1)
				assert.Equal(t, want, html.UnescapeString(xmlTag.ReplaceAllString(after, "")), part.Name)
			}
			slices.Sort(changed)
			assert.Equal(t, tc.parts, changed)
		})
	}
}

// A word in the markup Word writes around text is fixed in place, or left with
// the paragraph as it is: where a change of formatting or the start of a link
// divides the word, a person decides what the new word looks like, and the
// result of a field is not text of the paragraph.
func TestFixFiles_WordMarkup(t *testing.T) {
	run := func(text string) string { return `<w:r><w:t xml:space="preserve">` + text + `</w:t></w:r>` }
	bold := func(text string) string {
		return `<w:r><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">` + text + `</w:t></w:r>`
	}
	link := func(text string) string { return `<w:hyperlink w:anchor="top">` + run(text) + `</w:hyperlink>` }
	field := func(code, result string) string {
		return `<w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText xml:space="preserve"> ` + code + ` </w:instrText></w:r>` +
			`<w:r><w:fldChar w:fldCharType="separate"/></w:r>` + run(result) + `<w:r><w:fldChar w:fldCharType="end"/></w:r>`
	}
	inserted := func(runs string) string {
		return `<w:ins w:id="90" w:author="A" w:date="2026-01-01T00:00:00Z">` + runs + `</w:ins>`
	}
	const accepts = "the file contains tracked changes, and an edit would accept all of them; accept or reject them in Word first"

	cases := []struct {
		name    string
		before  string
		after   string // the paragraph after the fix, or empty where it stays
		rewrite int    // findings with no automatic fix
		reason  string // why the finding is not fixed
	}{
		{name: "divided between runs of one look", before: run("Ask the cli") + run("ent today."), after: run("Ask the gues") + run("t today.")},
		{name: "bold", before: run("Ask the ") + bold("client") + run(" today."), after: run("Ask the ") + bold("guest") + run(" today.")},
		{name: "bold in one part", before: run("Ask the ") + bold("cli") + run("ent today."), rewrite: 1},
		{name: "beside a tab and a line break", before: `<w:r><w:t>One</w:t><w:tab/><w:t>client</w:t><w:br/><w:t>client two</w:t></w:r>`, after: `<w:r><w:t>One</w:t><w:tab/><w:t>guest</w:t><w:br/><w:t>guest two</w:t></w:r>`},
		{name: "in a link", before: run("Open ") + link("the client portal") + run("."), after: run("Open ") + link("the guest portal") + run(".")},
		{name: "divided by the start of a link", before: run("Open cli") + link("ent portal") + run("."), rewrite: 1},
		{name: "in the text of a link field", before: run("Open ") + field(`HYPERLINK "https://example.com/client"`, "the client portal") + run("."), after: run("Open ") + field(`HYPERLINK "https://example.com/client"`, "the guest portal") + run(".")},
		{name: "in the result of a field", before: run("See ") + field("REF client", "client chapter") + run("."), after: ""},
		{name: "beside the result of a field", before: run("See ") + field("REF client", "client chapter") + run(" for a client."), after: run("See ") + field("REF client", "client chapter") + run(" for a guest.")},
		{name: "in a simple field", before: `<w:fldSimple w:instr=" TITLE ">` + run("client guide") + `</w:fldSimple>` + run("."), after: ""},
		{name: "in a content control", before: `<w:sdt><w:sdtPr><w:id w:val="7"/></w:sdtPr><w:sdtContent>` + run("client name") + `</w:sdtContent></w:sdt>` + run("."), after: `<w:sdt><w:sdtPr><w:id w:val="7"/></w:sdtPr><w:sdtContent>` + run("guest name") + `</w:sdtContent></w:sdt>` + run(".")},
		{name: "in an insertion", before: run("Then ") + inserted(run("a client")) + run(" came."), reason: accepts},
		{name: "in a file with a deletion", before: run("The client came. ") + `<w:del w:id="91" w:author="A" w:date="2026-01-01T00:00:00Z"><w:r><w:delText>Late.</w:delText></w:r></w:del>`, reason: accepts},
	}
	word, err := os.ReadFile(filepath.Join("testdata", "fix", "word.docx"))
	require.NoError(t, err)
	f := newFixFixture(t)
	voice := filepath.Join(f.root, "office.yaml")
	require.NoError(t, os.WriteFile(voice, []byte(officeVoice), 0o644))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			original := wordWithParagraph(t, word, tc.before)
			path := filepath.Join(f.root, "markup.docx")
			require.NoError(t, os.WriteFile(path, original, 0o644))
			cmd := f.command(t, nil)
			cmd.Flags().String("profile-file", voice, "")

			res, err := f.app.FixFiles(cmd, FixOptions{Paths: []string{"markup.docx"}})
			require.NoError(t, err)
			assert.Len(t, res.NeedsRewrite, tc.rewrite)
			var reasons []string
			for _, left := range res.NotFixed {
				reasons = append(reasons, left.Reason)
			}
			if tc.reason != "" {
				assert.Equal(t, []string{tc.reason}, reasons)
			} else {
				assert.Empty(t, reasons)
			}
			if tc.after == "" {
				assert.Equal(t, string(original), fixedBytes(t, path), "the file stays as it is")
				return
			}
			assert.Equal(t, wordDocument(t, wordWithParagraph(t, word, tc.after)), wordDocument(t, []byte(fixedBytes(t, path))))
		})
	}
}

// wordWithParagraph is the Word file with one paragraph of the runs given as
// its text.
func wordWithParagraph(t *testing.T, word []byte, runs string) []byte {
	t.Helper()
	body := regexp.MustCompile(`(?s)<w:body>.*(<w:sectPr)`)
	var parts []string
	for _, f := range zipFiles(t, word) {
		text := partText(t, f)
		if f.Name == "word/document.xml" {
			require.Regexp(t, body, text)
			text = body.ReplaceAllString(text, "<w:body><w:p>"+strings.ReplaceAll(runs, "$", "$$")+"</w:p>$1")
		}
		if strings.HasPrefix(f.Name, "word/header") || strings.HasPrefix(f.Name, "word/footer") {
			text = strings.NewReplacer("Fjord Book", "Fjordbook", "client", "guest").Replace(text)
		}
		parts = append(parts, f.Name, text)
	}
	return zipWith(t, zip.Deflate, parts...)
}

func wordDocument(t *testing.T, content []byte) string {
	t.Helper()
	for _, f := range zipFiles(t, content) {
		if f.Name == "word/document.xml" {
			return partText(t, f)
		}
	}
	require.Fail(t, "the file has no word/document.xml")
	return ""
}

// checkoutDir is the folder of this package, for a test that changes the
// working folder.
var checkoutDir = func() string {
	dir, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	return dir
}()

func zipFiles(t *testing.T, content []byte) []*zip.File {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	require.NoError(t, err)
	return zr.File
}

// rawPart is the entry of a part with its compressed bytes and its times. A
// folder has no bytes: LibreOffice stores an empty compressed stream in its
// entry, and safeio.CopyEntry writes the entry without one.
func rawPart(t *testing.T, f *zip.File) []byte {
	t.Helper()
	if strings.HasSuffix(f.Name, "/") {
		assert.Zero(t, f.UncompressedSize64, f.Name)
		return nil
	}
	r, err := f.OpenRaw()
	require.NoError(t, err)
	raw, err := io.ReadAll(r)
	require.NoError(t, err)
	return append(raw, f.Extra...)
}

func partText(t *testing.T, f *zip.File) string {
	t.Helper()
	r, err := f.Open()
	require.NoError(t, err)
	defer r.Close()
	data, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(data)
}

// zipWith is a package of the parts given as name and content.
func zipWith(t *testing.T, method uint16, parts ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := 0; i < len(parts); i += 2 {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: parts[i], Method: method})
		require.NoError(t, err)
		_, err = w.Write([]byte(parts[i+1]))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func TestOnlyPairsDifferInZip(t *testing.T) {
	pairs := []FixPair{{From: "Fjord Book", To: "Fjordbook"}, {From: "client", To: "guest"}}
	const styles = `<styles a="1"/>`
	before := zipWith(t, zip.Deflate, "doc.xml", `<p><t>Fjord Book</t><t> for a client</t></p>`, "styles.xml", styles)
	after := func(doc string) []byte { return zipWith(t, zip.Deflate, "doc.xml", doc, "styles.xml", styles) }
	const fixed = `<p><t>Fjordbook</t><t> for a guest</t></p>`

	assert.True(t, onlyPairsDifferInZip(before, after(fixed), pairs))
	assert.False(t, onlyPairsDifferInZip(before, before, pairs), "the words are still there")
	assert.False(t, onlyPairsDifferInZip(before, after(`<p><t>Fjordbook</t><t> for a client</t></p>`), pairs), "one fix is missing")
	assert.False(t, onlyPairsDifferInZip(before, after(`<p><t>Fjordbook</t><t> for the guest</t></p>`), pairs), "another word changed")
	assert.False(t, onlyPairsDifferInZip(before, after(`<p><t b="1">Fjordbook</t><t> for a guest</t></p>`), pairs), "a tag changed")
	assert.False(t, onlyPairsDifferInZip(before, after(`<p><t>Fjordbook for a guest</t></p>`), pairs), "a tag is gone")
	assert.False(t, onlyPairsDifferInZip(before, zipWith(t, zip.Deflate, "doc.xml", fixed, "styles.xml", `<styles a="2"/>`), pairs), "another part changed")
	assert.False(t, onlyPairsDifferInZip(before, zipWith(t, zip.Deflate, "doc.xml", fixed), pairs), "a part is gone")
	assert.False(t, onlyPairsDifferInZip(before, zipWith(t, zip.Deflate, "styles.xml", styles, "doc.xml", fixed), pairs), "the parts changed places")
	assert.False(t, onlyPairsDifferInZip(before, zipWith(t, zip.Store, "doc.xml", fixed, "styles.xml", styles), pairs), "an unchanged part is stored another way")
	assert.False(t, onlyPairsDifferInZip(before, []byte(fixed), pairs), "the result is no package")
}

func TestTakePairs_Markup(t *testing.T) {
	book := []FixPair{{From: "Fjord Book", To: "Fjordbook"}}
	cases := []struct {
		name, before, after string
		pairs               []FixPair
		want                bool
	}{
		{"tags divide the words", `<t>Fjord</t><t> Book</t>`, `<t>Fjord</t><t>book</t>`, book, true},
		{"the words move before the tags", `<t>Fjord</t><t> Book</t>`, `<t>Fjordbook</t><t></t>`, book, true},
		{"the words move after the tags", `<t>Fjord</t><t> Book</t>`, `<t></t><t>Fjordbook</t>`, book, true},
		{"a tag among the words is gone", `<t>Fjord</t><t> Book</t>`, `<t>Fjordbook</t>`, book, false},
		{"a tag among the words is another", `<t>Fjord</t><t> Book</t>`, `<t>Fjord</t><u>book</t>`, book, false},
		{"an attribute contains a closing bracket", `<t>Fjord</t><t a="x>y"> Book</t>`, `<t>Fjord</t><t a="x>y">book</t>`, book, true},
		{"an escaped character is replaced", `<t>AT&amp;T client</t>`, `<t>ATT client</t>`, []FixPair{{From: "AT&T", To: "ATT"}}, true},
		{"an escaped character is written", `<t>ATT client</t>`, `<t>AT&amp;T client</t>`, []FixPair{{From: "ATT", To: "AT&T"}}, true},
		{"a character reference starts the words", `<t>&#x2019;client</t>`, `<t>guest</t>`, []FixPair{{From: "’client", To: "guest"}}, true},
		{"a character changed its spelling", `<t>client&#8217;s</t>`, `<t>guest’s</t>`, []FixPair{{From: "client", To: "guest"}}, false},
		{"each pair is used once", `<t>client client</t>`, `<t>guest guest</t>`, []FixPair{{From: "client", To: "guest"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			left, ok := takePairs(tc.before, tc.after, tc.pairs, true)
			assert.Equal(t, tc.want, ok && len(left) == 0)
		})
	}
}
