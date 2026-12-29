package openxml

// okapi-filter: openxml

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An edit of a word changes that word. Every other character keeps the
// properties of the run it is in: its color, its size, its language.

// symbolChar stands for a <w:sym> among the characters of a part.
const symbolChar = '\uFFFC'

// formattedChar is one character of a part, with the properties of its run and
// the number of its paragraph.
type formattedChar struct {
	char  rune
	props string
	para  int
}

// formattedChars lists the characters of a part's <t> elements in order, for
// WordprocessingML, DrawingML and SpreadsheetML alike: each of them holds text
// in a run's <t>, and the run's properties in its <rPr>. A tab and a break count
// as characters.
func formattedChars(t *testing.T, part []byte) []formattedChar {
	t.Helper()
	require.NoError(t, xmlError(string(part)))
	d := xml.NewDecoder(bytes.NewReader(part))
	var out []formattedChar
	type level struct {
		name  string
		props string
		para  int
	}
	var stack []level
	paras := 0
	add := func(c rune, props string) {
		out = append(out, formattedChar{c, props, stack[len(stack)-1].para})
	}
	props := func() string {
		for _, l := range slices.Backward(stack) {
			if l.name == "r" || l.name == "fld" || l.name == "br" {
				return l.props
			}
		}
		return ""
	}
	for {
		tok, err := d.Token()
		if err != nil {
			return out
		}
		switch e := tok.(type) {
		case xml.StartElement:
			if e.Name.Local == "rPr" && len(stack) > 0 {
				stack[len(stack)-1].props += canonicalProps(t, d, e)
				continue
			}
			l := level{name: e.Name.Local}
			if len(stack) > 0 {
				l.para = stack[len(stack)-1].para
			}
			if l.name == "p" || l.name == "si" || l.name == "is" {
				paras++
				l.para = paras
			}
			stack = append(stack, l)
			if l.name == "tab" && len(stack) > 1 && stack[len(stack)-2].name == "r" {
				add('\t', props())
			}
			if l.name == "sym" {
				add(symbolChar, props()+"\nsym "+canonicalAttrs(e))
			}
		case xml.EndElement:
			if e.Name.Local == "br" {
				p := stack[len(stack)-1].props
				if p == "" {
					stack[len(stack)-1].name = ""
					p = props()
				}
				add('\n', p)
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 && stack[len(stack)-1].name == "t" {
				p := props()
				for _, c := range string(e) {
					add(c, p)
				}
			}
		}
	}
}

// canonicalProps reads an <rPr> element into its properties, one per line and
// sorted: the order of properties says nothing.
func canonicalProps(t *testing.T, d *xml.Decoder, start xml.StartElement) string {
	t.Helper()
	var lines []string
	if a := canonicalAttrs(start); a != "" {
		lines = append(lines, "@"+a)
	}
	depth := 0
	for {
		tok, err := d.Token()
		require.NoError(t, err)
		switch e := tok.(type) {
		case xml.StartElement:
			line := e.Name.Local + " " + canonicalAttrs(e)
			if depth == 0 {
				lines = append(lines, line)
			} else {
				lines[len(lines)-1] += " > " + line
			}
			depth++
		case xml.EndElement:
			if depth == 0 {
				slices.Sort(lines)
				return strings.Join(lines, "\n")
			}
			depth--
		}
	}
}

func canonicalAttrs(e xml.StartElement) string {
	var out []string
	for _, a := range e.Attr {
		out = append(out, a.Name.Local+"="+a.Value)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// editMark replaces each character of a word the test edits, so the part has
// as many characters after the edit as before.
const editMark = 'ж'

// editOneWord replaces a word of the block, one near the middle of its text,
// the way a change set does: model.ApplyTextEdits over the block's runs. It
// reports false for a block with no word of three letters.
func editOneWord(b *model.Block) bool {
	var text []rune
	ends := map[int]bool{} // the places a code stands
	for _, r := range b.SourceRuns() {
		switch {
		case r.Text != nil:
			text = append(text, []rune(r.Text.Text)...)
		default:
			ends[len(text)] = true
		}
	}
	best := [2]int{-1, -1}
	for i := 0; i < len(text); {
		j := i
		for j < len(text) && unicode.IsLetter(text[j]) && text[j] < 0x2000 && (j == i || !ends[j]) {
			j++
		}
		if j-i >= 3 && (best[0] < 0 || i <= len(text)/2) {
			best = [2]int{i, j}
		}
		i = max(j, i+1)
	}
	if best[0] < 0 {
		return false
	}
	b.EditSourceRuns(model.ApplyTextEdits(b.SourceRuns(), []model.TextEdit{{
		Start: best[0], End: best[1], Replacement: strings.Repeat(string(editMark), best[1]-best[0]),
	}}))
	return true
}

// editFormatting is what an edit of one word in every paragraph of a file did
// to the properties of its characters.
type editFormatting struct {
	paragraphs int             // the paragraphs that hold an edit
	chars      int             // the characters compared
	differing  int             // the characters whose properties changed
	changed    []string        // each property a character lost or gained, by part
	inParas    map[string]bool // the paragraphs with a character that changed
	otherText  []string        // the parts whose text is not the text as read with the edits
	otherParts []string        // the parts that changed and hold no edited word
	refused    error
}

// checkEditFormatting edits one word of every paragraph of a file and compares
// each character's run properties before and after. It reports false for a file
// the writer refuses to edit as a whole.
func checkEditFormatting(t *testing.T, original []byte, name string) (editFormatting, bool) {
	t.Helper()
	probe := NewWriter()
	probe.SetOriginalContent(original)
	if err := probe.CheckEdit(); err != nil {
		return editFormatting{}, false
	}
	out := editFormatting{inParas: map[string]bool{}}
	edited, err := tryEditSourceInPlace(t, original, name, func(b *model.Block) {
		if b.Type != "property" && b.Type != "table-column" && b.Type != ommlNorBlockType && editOneWord(b) {
			out.paragraphs++
		}
	})
	if err != nil {
		out.refused = err
		return out, true
	}
	for part, before := range zipEntries(t, original) {
		after := zipPart(t, edited, part)
		if bytes.Equal(before, after) {
			continue
		}
		if !bytes.ContainsRune(after, editMark) {
			out.otherParts = append(out.otherParts, part)
		}
		if !strings.HasSuffix(part, ".xml") {
			continue
		}
		a, b := formattedChars(t, before), formattedChars(t, after)
		if len(a) != len(b) {
			out.otherText = append(out.otherText, fmt.Sprintf("%s: %d characters, now %d", part, len(a), len(b)))
			continue
		}
		seen := map[string]bool{}
		var word []string
		for i := range a {
			want := a[i].props
			if b[i].char == editMark {
				// New text has the properties of text it replaces.
				if i == 0 || b[i-1].char != editMark {
					word = nil
					for k := i; k < len(b) && b[k].char == editMark; k++ {
						word = append(word, a[k].props)
					}
				}
				if slices.Contains(word, b[i].props) {
					want = b[i].props
				}
			} else if a[i].char != b[i].char {
				out.otherText = append(out.otherText, fmt.Sprintf("%s: %q became %q", part, a[i].char, b[i].char))
				break
			}
			out.chars++
			if b[i].props == want {
				continue
			}
			out.differing++
			out.inParas[fmt.Sprint(part, a[i].para)] = true
			for _, d := range propsDiff(want, b[i].props) {
				if !seen[d] {
					seen[d] = true
					out.changed = append(out.changed, part+": "+d)
				}
			}
		}
	}
	return out, true
}

// propsDiff lists the properties one side has and the other has not.
func propsDiff(want, got string) []string {
	a, b := strings.Split(want, "\n"), strings.Split(got, "\n")
	var out []string
	for _, p := range a {
		if p != "" && !slices.Contains(b, p) {
			out = append(out, "-"+p)
		}
	}
	for _, p := range b {
		if p != "" && !slices.Contains(a, p) {
			out = append(out, "+"+p)
		}
	}
	return out
}

// officeFiles calls fn for every Office file below dir.
func officeFiles(t *testing.T, dir string, fn func(t *testing.T, path string, data []byte)) {
	t.Helper()
	exts := []string{".docx", ".docm", ".dotx", ".dotm", ".pptx", ".pptm", ".potx", ".xlsx", ".xlsm", ".xltx"}
	require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !slices.Contains(exts, strings.ToLower(filepath.Ext(path))) {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		t.Run(filepath.Base(path), func(t *testing.T) { fn(t, path, data) })
		return nil
	}))
}

// runsInText names the public files with a run inside a <w:t>, where the schema
// allows only text. An edit of such a paragraph is refused.
var runsInText = []string{"Outsample.docx", "Peeksample.docx", "Tagsample.docx"}

// drawnApart names the public files with a SmartArt graphic that another program
// translated in its data alone, and the finished drawing that still has the old
// words or their runs. An edit puts the words of the data into it.
var drawnApart = map[string]string{
	"Out1174.pptx":       "ppt/diagrams/drawing5.xml",
	"Trandiagrams.pptx":  "ppt/diagrams/drawing1.xml",
	"Transmart_art.docx": "word/diagrams/drawing1.xml",
}

// TestEditKeepsFormatting edits a word in every paragraph of the public Office
// files at once.
func TestEditKeepsFormatting(t *testing.T) {
	check := func(t *testing.T, path string, data []byte) {
		got, ok := checkEditFormatting(t, data, filepath.Base(t.Name()))
		if !ok {
			t.Skip("the writer refuses to edit this file as a whole")
		}
		if slices.Contains(runsInText, filepath.Base(path)) {
			require.ErrorIs(t, got.refused, errEditNotPlaced)
			return
		}
		require.NoError(t, got.refused)
		if drawing, ok := drawnApart[filepath.Base(path)]; ok {
			differences := slices.Concat(got.otherText, got.changed)
			assert.NotEmpty(t, differences, "the drawing now matches its data: remove the file from drawnApart")
			for _, d := range differences {
				assert.True(t, strings.HasPrefix(d, drawing+": "), d)
			}
			return
		}
		assert.Empty(t, got.otherText)
		assert.Zero(t, got.differing, "characters whose run properties changed: %v", got.changed)
		if ext := strings.ToLower(filepath.Ext(path)); !strings.HasPrefix(ext, ".do") {
			// The comments, the log of a shared workbook, the charts and the
			// pictures. The write of a Word file cleans other parts too.
			assert.Empty(t, got.otherParts)
		}
	}
	t.Run("testdata", func(t *testing.T) { officeFiles(t, "testdata", check) })
	t.Run("okapi-testdata", func(t *testing.T) { officeFiles(t, testdataDir(t), check) })
}

// noRoomAtAnEnd names the public files with paragraphs that take no text at one of
// their ends, and how many: the end stands in a field that goes on in the next
// paragraph, or beside hidden text.
var noRoomAtAnEnd = map[string]int{
	"1083-date-and-hyperlink-instructions.docx": 2,
	"1172.docx":  1,
	"830-4.docx": 1,
	"Out1083-date-and-hyperlink-instructions.docx": 2,
	"Out830-3.docx":   1,
	"Out830-4.docx":   2,
	"Out830-5.docx":   1,
	"PeekHidden.docx": 2,
	"TagHidden.docx":  2,
}

// TestTextAddedAtTheEnds adds a word in front of every paragraph of the public
// Word files and one behind it, and reads the paragraphs again.
func TestTextAddedAtTheEnds(t *testing.T) {
	add := map[string]func([]model.Run) []model.Run{
		"in front": func(runs []model.Run) []model.Run { return slices.Insert(slices.Clone(runs), 0, model.TextR("NEW ")) },
		"behind":   func(runs []model.Run) []model.Run { return append(slices.Clone(runs), model.TextR(" NEW")) },
	}
	wordFiles(t, func(t *testing.T, name string, data []byte) {
		refused := 0
		for where, edit := range add {
			got := editEveryParagraph(t, data, name, func(b *model.Block) bool {
				b.EditSourceRuns(edit(b.SourceRuns()))
				return true
			})
			refused += len(got.refused)
			for _, b := range readBlocksWith(t, got.file, name, nil) {
				if want, ok := got.edited[b.ID]; ok {
					assert.Equal(t, codeShape(want), codeShape(b.SourceRuns()), "%s of %s", where, b.ID)
				}
			}
		}
		assert.Equal(t, noRoomAtAnEnd[name], refused)
	})
}

// wordEdits are edits that change how much text a paragraph has. Each gives the
// stretch it replaces in text whose words are at the places given.
var wordEdits = map[string]func(text []rune, words [][2]int) (model.TextEdit, bool){
	"a word deleted with the space before": func(text []rune, words [][2]int) (model.TextEdit, bool) {
		if len(words) < 3 {
			return model.TextEdit{}, false
		}
		w := words[len(words)/2]
		return model.TextEdit{Start: w[0] - 1, End: w[1]}, text[w[0]-1] == ' '
	},
	"a word added": func(_ []rune, words [][2]int) (model.TextEdit, bool) {
		if len(words) < 2 {
			return model.TextEdit{}, false
		}
		w := words[len(words)/2]
		return model.TextEdit{Start: w[1], End: w[1], Replacement: strings.Repeat(string(editMark), 5)}, true
	},
	"two words replaced": func(_ []rune, words [][2]int) (model.TextEdit, bool) {
		if len(words) < 4 {
			return model.TextEdit{}, false
		}
		i := len(words) / 2
		return model.TextEdit{Start: words[i][0], End: words[i+1][1], Replacement: strings.Repeat(string(editMark), 20)}, true
	},
	"the whole text replaced": func(text []rune, words [][2]int) (model.TextEdit, bool) {
		return model.TextEdit{Start: 0, End: len(text), Replacement: strings.Repeat(string(editMark), 15)}, len(words) > 1
	},
}

// TestEditOfAnyLengthKeepsFormatting makes each of the wordEdits in every
// paragraph of the public Word files. The text that stays has its properties, and
// the paragraphs read as the edit gave them.
func TestEditOfAnyLengthKeepsFormatting(t *testing.T) {
	wordFiles(t, func(t *testing.T, name string, data []byte) {
		for kind, edit := range wordEdits {
			got := editEveryParagraph(t, data, name, func(b *model.Block) bool {
				text := []rune(model.RunsText(b.SourceRuns()))
				var words [][2]int
				for i := 0; i < len(text); {
					j := i
					for j < len(text) && unicode.IsLetter(text[j]) {
						j++
					}
					if j > i {
						words = append(words, [2]int{i, j})
					}
					i = max(j, i+1)
				}
				e, ok := edit(text, words)
				if ok {
					b.EditSourceRuns(model.ApplyTextEdits(b.SourceRuns(), []model.TextEdit{e}))
				}
				return ok
			})
			for id, reason := range got.refused {
				require.ErrorIs(t, reason, errEditMovesCodes, "%s in %s", kind, id)
			}
			for _, b := range readBlocksWith(t, got.file, name, nil) {
				if want, ok := got.edited[b.ID]; ok {
					assert.Equal(t, model.RunsText(want), model.RunsText(b.SourceRuns()), "%s in %s", kind, b.ID)
				}
			}
			for part, before := range zipEntries(t, data) {
				after := zipPart(t, got.file, part)
				if !strings.HasSuffix(part, ".xml") || bytes.Equal(before, after) {
					continue
				}
				read := formattedChars(t, before)
				for _, c := range formattedChars(t, after) {
					if c.char == editMark {
						continue
					}
					i := slices.Index(read, c)
					if !assert.GreaterOrEqual(t, i, 0, "%s: %s has %q with %q, which it did not have there", kind, part, c.char, c.props) {
						break
					}
					read = read[i+1:]
				}
			}
		}
	})
}

// wordFiles calls check for every public Word file that takes edits.
func wordFiles(t *testing.T, check func(t *testing.T, name string, data []byte)) {
	run := func(t *testing.T, path string, data []byte) {
		probe := NewWriter()
		probe.SetOriginalContent(data)
		name := filepath.Base(path)
		if probe.CheckEdit() != nil || !strings.HasPrefix(filepath.Ext(name), ".do") || slices.Contains(runsInText, name) {
			t.Skip("no Word file to edit")
		}
		check(t, name, data)
	}
	t.Run("testdata", func(t *testing.T) { officeFiles(t, "testdata", run) })
	t.Run("okapi-testdata", func(t *testing.T) { officeFiles(t, testdataDir(t), run) })
}

// everyParagraph is a file with an edit in every paragraph that takes it: the
// content of each block the edit gave, and the reason of each one refused.
type everyParagraph struct {
	file    []byte
	edited  map[string][]model.Run
	refused map[string]error
}

// editEveryParagraph writes a file with edit in every paragraph. One the writer
// refuses is left as it is. The edit reports false for a paragraph it is not for.
func editEveryParagraph(t *testing.T, data []byte, name string, edit func(*model.Block) bool) everyParagraph {
	t.Helper()
	out := everyParagraph{refused: map[string]error{}}
	for {
		out.edited = map[string][]model.Run{}
		file, err := tryEditSourceInPlace(t, data, name, func(b *model.Block) {
			if b.Type == "paragraph" && out.refused[b.ID] == nil && edit(b) {
				out.edited[b.ID] = b.SourceRuns()
			}
		})
		refusal, ok := format.AsBlockRefusal(err)
		if !ok || out.refused[refusal.BlockID] != nil {
			require.NoError(t, err)
			out.file = file
			return out
		}
		out.refused[refusal.BlockID] = refusal.Reason
	}
}

// codeShape writes runs as their text, with each code as its type.
func codeShape(runs []model.Run) string {
	var out strings.Builder
	for _, r := range runs {
		if c, ok := editCodeOf(r); ok {
			fmt.Fprintf(&out, "<%c %s>", c.kind, c.typ)
			continue
		}
		out.WriteString(r.Text.Text)
	}
	return out.String()
}

// editedBody returns the body of a document whose block with the text of from
// holds that of to after the edit.
func editedBody(t *testing.T, body string, edits ...string) string {
	t.Helper()
	out := editSourceInPlace(t, replayDocx(t, body), "a.docx", func(b *model.Block) { editFirst(b, edits...) })
	part := string(zipPart(t, out, "word/document.xml"))
	require.NoError(t, xmlError(part))
	return strings.TrimSuffix(strings.TrimPrefix(part, replayDocHead), replayDocTail)
}

// editFirst replaces the first place of each odd string in the block's text by
// the string after it, the way a change set does.
func editFirst(b *model.Block, edits ...string) {
	for i := 0; i < len(edits); i += 2 {
		before, _, ok := strings.Cut(model.RunsText(b.SourceRuns()), edits[i])
		if !ok {
			continue
		}
		start := len([]rune(before))
		b.EditSourceRuns(model.ApplyTextEdits(b.SourceRuns(), []model.TextEdit{{
			Start: start, End: start + len([]rune(edits[i])), Replacement: edits[i+1],
		}}))
	}
}

const (
	redRun  = `<w:r w:rsidR="001"><w:rPr><w:noProof/><w:color w:val="FF0000"/><w:u w:val="single" w:color="00FF00"/><w:lang w:val="en-GB"/></w:rPr><w:t xml:space="preserve">Red words </w:t></w:r>`
	markRun = `<w:r><w:rPr><w:highlight w:val="yellow"/></w:rPr><w:t>marked</w:t></w:r>`
	lastRun = `<w:r><w:t xml:space="preserve"> and last.</w:t></w:r>`
	mixed   = `<w:p w:rsidR="00A1"><w:pPr><w:pStyle w:val="Normal"/></w:pPr><w:proofErr w:type="spellStart"/>` + redRun + markRun + lastRun + `</w:p>`
)

func TestEditInAParagraphOfSeveralFormats(t *testing.T) {
	for _, tc := range []struct {
		name     string
		edits    []string
		from, to string // in the paragraph's XML
	}{
		{"a word", []string{"words", "letters"}, "Red words ", "Red letters "},
		{"several words", []string{"words", "letters", "last", "done"}, "", ""},
		{"text added at the start of the paragraph", []string{"Red", "The Red"}, "Red words ", "The Red words "},
		{"text added between two runs", []string{"words ", "words so "}, "Red words ", "Red words so "},
		{"text added at the end", []string{"last.", "last. More."}, "last.", "last. More."},
		{"text over two runs", []string{"words marked", "one"}, "Red words </w:t></w:r>" + markRun, "Red one</w:t></w:r>"},
		{"a word added behind underlined text", []string{"words marked", "words so marked"}, "marked", "so marked"},
		{"text over two runs, the first word stays", []string{"words marked", "words shown"}, "marked", "shown"},
		{"a whole run removed", []string{"marked", ""}, markRun, ""},
		{"a character that needs an escape", []string{"last", "<last>"}, "last", "&lt;last&gt;"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := strings.Replace(mixed, tc.from, tc.to, 1)
			if tc.from == "" {
				want = strings.NewReplacer("Red words ", "Red letters ", "last", "done").Replace(mixed)
			}
			assert.Equal(t, want, editedBody(t, mixed, tc.edits...))
		})
	}
}

// A link the edit removes with its text goes, and the rest of the paragraph
// keeps its bytes.
func TestEditThatRemovesALink(t *testing.T) {
	const link = `<w:hyperlink w:anchor="a"><w:r><w:rPr><w:color w:val="0000FF"/></w:rPr><w:t>marked</w:t></w:r></w:hyperlink>`
	body := `<w:p>` + redRun + link + lastRun + `</w:p>`
	assert.Equal(t, `<w:p>`+redRun+lastRun+`</w:p>`, editedBody(t, body, "marked and", " and"))
}

// textBox is a drawing with its fallback copy, as Word writes it, around the
// paragraphs of a text box.
func textBox(shown, fallback string) string {
	return `<w:r><w:rPr><w:noProof/></w:rPr><mc:AlternateContent><mc:Choice Requires="wps"><w:drawing><wp:inline><wp:docPr id="1" name="Text Box 1"/><a:graphic><a:graphicData uri="http://schemas.microsoft.com/office/word/2010/wordprocessingShape">` +
		`<wps:wsp><wps:txbx><w:txbxContent>` + shown + `</w:txbxContent></wps:txbx></wps:wsp></a:graphicData></a:graphic></wp:inline></w:drawing></mc:Choice>` +
		`<mc:Fallback><w:pict><v:shape><v:textbox><w:txbxContent>` + fallback + `</w:txbxContent></v:textbox></v:shape></w:pict></mc:Fallback></mc:AlternateContent></w:r>`
}

// An edit that takes out a link and its words leaves what else the link holds,
// whether the reader shows it or not, and then the link stays around it.
func TestEditThatRemovesALinkKeepsWhatElseItHolds(t *testing.T) {
	plain := func(text string) string { return `<w:r><w:t xml:space="preserve">` + text + `</w:t></w:r>` }
	const guide = `<w:r><w:rPr><w:u w:val="single"/></w:rPr><w:t xml:space="preserve">user guide </w:t></w:r>`
	for name, held := range map[string][2]string{
		"a bookmark":              {`<w:bookmarkStart w:id="1" w:name="a"/>`, `<w:bookmarkEnd w:id="1"/>`},
		"one end of a bookmark":   {`<w:bookmarkStart w:id="1" w:name="a"/>`, ``},
		"the end of a comment":    {``, `<w:commentRangeEnd w:id="4"/>`},
		"a bookmark of Word's":    {`<w:bookmarkStart w:id="1" w:name="_GoBack"/>`, `<w:bookmarkEnd w:id="1"/>`},
		"the start of permission": {`<w:permStart w:id="2" w:edGrp="everyone"/>`, ``},
		"hidden words":            {``, `<w:r><w:rPr><w:vanish/></w:rPr><w:t>draft</w:t></w:r>`},
		"a page number":           {``, `<w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText>PAGE</w:instrText></w:r><w:r><w:fldChar w:fldCharType="separate"/></w:r><w:r><w:t>7</w:t></w:r><w:r><w:fldChar w:fldCharType="end"/></w:r>`},
		"a tab":                   {`<w:r><w:tab/></w:r>`, ``},
	} {
		link := func(content string) string {
			return `<w:hyperlink w:anchor="b">` + held[0] + content + held[1] + `</w:hyperlink>`
		}
		body := `<w:p>` + plain("Read the ") + link(guide) + plain("first and last") + `</w:p>`
		want := `<w:p>` + plain("Read manual") + link("") + plain(" and last") + `</w:p>`
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, want, editedBody(t, body, "the user guide first", "manual"))
		})
		t.Run(name+", without the link's codes", func(t *testing.T) {
			out := editSourceInPlace(t, replayDocx(t, body), "a.docx", func(b *model.Block) {
				editFirst(b, "the user guide first", "manual")
				b.EditSourceRuns(slices.DeleteFunc(slices.Clone(b.SourceRuns()), func(r model.Run) bool {
					return r.PcOpen != nil || r.PcClose != nil
				}))
			})
			assert.Equal(t, replayDocHead+want+replayDocTail, string(zipPart(t, out, "word/document.xml")))
		})
	}
}

// Text beside a translated text box is rendered, so an edit of it would lose
// formatting.
func TestEditBesideATranslationIsRefused(t *testing.T) {
	box := `<w:r><w:pict><v:shape xmlns:v="urn:schemas-microsoft-com:vml"><v:textbox><w:txbxContent><w:p><w:r><w:t>In the box</w:t></w:r></w:p></w:txbxContent></v:textbox></v:shape></w:pict></w:r>`
	body := `<w:p><w:r><w:t xml:space="preserve">Red </w:t></w:r><w:r><w:rPr><w:color w:val="FF0000"/></w:rPr><w:t>words</w:t></w:r>` + box + `</w:p>`
	write := func(host, inBox func(*model.Block)) (string, error) {
		out, err := tryWriteEdited(t, replayDocx(t, body), "a.docx", "fr", func(b *model.Block) {
			if strings.Contains(model.RunsText(b.SourceRuns()), "box") {
				inBox(b)
			} else {
				host(b)
			}
		})
		if err != nil {
			return "", err
		}
		return string(zipPart(t, out, "word/document.xml")), nil
	}
	edit := func(b *model.Block) { editFirst(b, "words", "text") }
	translate := func(b *model.Block) { b.SetTargetText("fr", "Traduit") }
	same := func(*model.Block) {}

	_, err := write(edit, translate)
	refusal, ok := format.AsBlockRefusal(err)
	require.True(t, ok, "%v", err)
	require.ErrorIs(t, refusal.Reason, errEditBesideTranslation)

	got, err := write(edit, same)
	require.NoError(t, err)
	assert.Contains(t, got, `<w:color w:val="FF0000"/></w:rPr><w:t>text</w:t>`)
	got, err = write(same, translate)
	require.NoError(t, err)
	assert.Contains(t, got, `<w:color w:val="FF0000"/></w:rPr><w:t>words</w:t>`)
	assert.Contains(t, got, "Traduit")
}

// An icon keeps its run byte for byte, in both forms Word writes, wherever the
// edit is. New text beside it goes into a run of text: in the icon's run it
// would be drawn in the icon's font.
func TestEditBesideAnIcon(t *testing.T) {
	const before, after = `<w:r><w:rPr><w:b/></w:rPr><w:t>Press</w:t></w:r>`, `<w:r><w:t>to call us</w:t></w:r>`
	for name, icon := range map[string]string{
		"w:sym":                          `<w:r w:rsidR="02"><w:rPr><w:color w:val="FF0000"/></w:rPr><w:sym w:font="Wingdings" w:char="F028"/></w:r>`,
		"a character in the symbol font": `<w:r w:rsidR="02"><w:rPr><w:rFonts w:ascii="Wingdings" w:hAnsi="Wingdings"/><w:sz w:val="40"/></w:rPr><w:t>` + "\uF028" + `</w:t></w:r>`,
		"written as a reference":         `<w:r><w:rPr><w:rFonts w:ascii="Webdings" w:hAnsi="Webdings"/></w:rPr><w:t>&#xF028;</w:t></w:r>`,
	} {
		t.Run(name, func(t *testing.T) {
			body := `<w:p>` + before + icon + after + `</w:p>`
			for _, tc := range []struct {
				name  string
				edits []string
				texts [2]string
			}{
				{"before it", []string{"Press", "Dial"}, [2]string{"Dial", "to call us"}},
				{"after it", []string{"call", "ring"}, [2]string{"Press", "to ring us"}},
				{"on both sides", []string{"Press", "Dial", "us", "me"}, [2]string{"Dial", "to call me"}},
				{"text added right before it", []string{"Press", "Press on"}, [2]string{"Press on", "to call us"}},
				{"text added right after it", []string{"to", "now to"}, [2]string{"Press", "now to call us"}},
				{"a space added right after it", []string{"to", " to"}, [2]string{"Press", " to call us"}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					want := `<w:p>` + strings.Replace(before, "Press", tc.texts[0], 1) + icon + strings.Replace(after, "to call us", tc.texts[1], 1) + `</w:p>`
					want = strings.Replace(want, `<w:t> `, `<w:t xml:space="preserve"> `, 1)
					assert.Equal(t, want, editedBody(t, body, tc.edits...))
				})
			}
			t.Run("at the start of the paragraph", func(t *testing.T) {
				assert.Equal(t, `<w:p>`+icon+strings.Replace(after, "to", "now to", 1)+`</w:p>`,
					editedBody(t, `<w:p>`+icon+after+`</w:p>`, "to", "now to"))
			})
		})
	}
}

// Text beside an icon alone gets a run of its own, without the font of the icon.
func TestTextAddedToAnIconAlone(t *testing.T) {
	icon := `<w:r><w:rPr><w:rFonts w:ascii="Wingdings"/><w:sz w:val="40"/></w:rPr><w:t>` + "\uF028" + `</w:t></w:r>`
	run := func(text string) string {
		return `<w:r><w:rPr><w:sz w:val="40"/></w:rPr><w:t xml:space="preserve">` + text + `</w:t></w:r>`
	}
	got := editSourceInPlace(t, replayDocx(t, `<w:p>`+icon+`</w:p>`), "a.docx", func(b *model.Block) {
		b.EditSourceRuns([]model.Run{model.TextR("Please \uF028 call us")})
	})
	assert.Equal(t, replayDocHead+`<w:p>`+run("Please ")+icon+run(" call us")+`</w:p>`+replayDocTail, string(zipPart(t, got, "word/document.xml")))
}

func requireEditRefused(t *testing.T, body string, reason error, edit func(*model.Block)) {
	t.Helper()
	_, err := tryEditSourceInPlace(t, replayDocx(t, body), "a.docx", edit)
	refusal, ok := format.AsBlockRefusal(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, reason, refusal.Reason)
}

func TestEditInATextBox(t *testing.T) {
	inBox := `<w:p><w:r><w:t>First line.</w:t></w:r></w:p>` + mixed
	host := `<w:p>` + textBox(inBox, inBox) + `<w:r><w:rPr><w:lang w:val="en-GB"/></w:rPr><w:t>Beside the box.</w:t></w:r></w:p>`

	t.Run("both copies", func(t *testing.T) {
		assert.Equal(t, strings.ReplaceAll(host, "Red words", "Red letters"), editedBody(t, host, "words", "letters"))
	})
	t.Run("in the box and beside it", func(t *testing.T) {
		assert.Equal(t, strings.NewReplacer("Red words", "Red letters", "Beside", "Next to").Replace(host),
			editedBody(t, host, "words", "letters", "Beside", "Next to"))
	})
	t.Run("beside it alone", func(t *testing.T) {
		assert.Equal(t, strings.Replace(host, "Beside", "Next to", 1), editedBody(t, host, "Beside", "Next to"))
	})
	t.Run("a paragraph that holds the box and no text", func(t *testing.T) {
		alone := `<w:p>` + textBox(inBox, inBox) + `</w:p>`
		assert.Equal(t, strings.ReplaceAll(alone, "Red words", "Red letters"), editedBody(t, alone, "words", "letters"))
	})
	t.Run("the drawing's name", func(t *testing.T) {
		assert.Equal(t, strings.Replace(host, "Text Box 1", "Notes &amp; more", 1), editedBody(t, host, "Text Box 1", "Notes & more"))
	})
	t.Run("the drawing's name in single quotes", func(t *testing.T) {
		single := strings.Replace(host, `"Text Box 1"`, `'Text Box 1'`, 1)
		assert.Equal(t, strings.Replace(single, "Text Box 1", "Ann&apos;s notes", 1), editedBody(t, single, "Text Box 1", "Ann's notes"))
	})
	t.Run("a fallback with other text goes", func(t *testing.T) {
		other := `<w:p>` + textBox(inBox, `<w:p><w:r><w:t>First line. Red words</w:t></w:r></w:p>`) + `</w:p>`
		got := editedBody(t, other, "words", "letters")
		assert.Contains(t, got, strings.Replace(mixed, "words", "letters", 1))
		assert.NotContains(t, got, "Red words")
		assert.NotContains(t, got, "mc:Fallback")
	})
}

// A simple field in a text box is a code, as it is in the body, and an edit
// beside it leaves it.
func TestSimpleFieldInATextBox(t *testing.T) {
	inBox := `<w:p><w:r><w:t xml:space="preserve">Page </w:t></w:r><w:fldSimple w:instr=" PAGE "><w:r><w:t>7</w:t></w:r></w:fldSimple></w:p>`
	host := `<w:p>` + textBox(inBox, inBox) + `</w:p>`
	for _, b := range readBlocksWith(t, replayDocx(t, host), "a.docx", nil) {
		assert.NotContains(t, model.RunsText(b.SourceRuns()), "fldSimple")
	}
	assert.Equal(t, strings.ReplaceAll(host, "Page ", "Sheet "), editedBody(t, host, "Page", "Sheet"))
}

// Text an edit adds where the paragraph has no run for it gets a run of its own,
// in its place among the codes and with the properties of the text there.
func TestTextAddedBesideACode(t *testing.T) {
	r := func(props, content string) string {
		if props != "" {
			props = "<w:rPr>" + props + "</w:rPr>"
		}
		return "<w:r>" + props + content + "</w:r>"
	}
	text := func(s string) string {
		if strings.Trim(s, " ") != s {
			return `<w:t xml:space="preserve">` + s + `</w:t>`
		}
		return `<w:t>` + s + `</w:t>`
	}
	const red, link = `<w:color w:val="FF0000"/>`, `<w:rStyle w:val="Hyperlink"/><w:color w:val="0563C1"/><w:u w:val="single"/>`
	mark := func(s string) string { return `<w:bookmark` + s + ` w:id="1"/>` }
	field := func(kind string) string { return r("", `<w:fldChar w:fldCharType="`+kind+`"/>`) }
	drawing := r("", `<w:drawing><wp:inline><wp:docPr id="1" name="Shape"/></wp:inline></w:drawing>`)
	new := func(props string) string { return r(props, text("NEW")) }
	for _, tc := range []struct {
		name string
		at   int // the run of the block the text goes in front of
		want string
	}{
		{"behind bold text, as the plain text is", 4, r(red, text("Red ")) + r(red+`<w:b/>`, text("bold")) + new(red)},
		{"in front of bold text, as the plain text is", 0, new(red) + r(red+`<w:b/><w:bCs/>`, text("Bold")) + r(red, text(" red"))},
		{"behind bold text alone", 3, r(`<w:b/><w:bCs/><w:sz w:val="40"/>`, text("Bold")) + new(`<w:sz w:val="40"/>`)},
		{"between bold and italic text", 3, r(`<w:b/>`, text("Bold")) + new("") + r(`<w:i/>`, text("italic")) + r("", text(" plain"))},
		{"behind a bookmark", 2, r(red, text("Heading")) + mark("End") + new(red)},
		{"in front of a bookmark", 0, new(red) + mark("Start") + r(red, text("Heading"))},
		{"between two bookmarks", 1, mark("Start") + new(red) + mark("Start") + r(red, text("Heading"))},
		{"behind a tab", 2, r(red, text("Name")+"<w:tab/>") + new(red)},
		{"between two tabs of one run", 2, r(red, text("Name")+"<w:tab/>"+text("NEW")+"<w:tab/>")},
		{"behind a drawing", 2, r(red, text("See ")) + drawing + new(red)},
		{"in front of a drawing", 0, new(red) + drawing + r(red, text("above"))},
		{"behind a link", 6, r(red, text("See ")) + `<w:hyperlink w:anchor="a">` + r(link, text("this")) + `</w:hyperlink>` + new(red)},
		{"behind a link alone", 5, `<w:hyperlink w:anchor="a">` + r(link+`<w:sz w:val="40"/>`, text("this")) + `</w:hyperlink>` + new(`<w:sz w:val="40"/>`)},
		{"behind a page number", 6, r(red, text("Page ")) + field("begin") + r("", `<w:instrText> PAGE </w:instrText>`) + field("separate") + r("", text("7")) + field("end") + new(red)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.NewReplacer(new(red), "", new(""), "", new(`<w:sz w:val="40"/>`), "", text("NEW"), "").Replace(tc.want)
			got := editedParagraph(t, body, func(b *model.Block) {
				b.EditSourceRuns(slices.Insert(slices.Clone(b.SourceRuns()), min(tc.at, len(b.SourceRuns())), model.TextR("NEW")))
			})
			assert.Equal(t, tc.want, got)
		})
	}
	page := r("", text("Page ")) + field("begin") + r("", `<w:instrText> PAGE </w:instrText>`) + field("separate") + r("", text("7")) + field("end")
	const symbols = `<w:rFonts w:ascii="Wingdings"/>`
	for _, tc := range []struct {
		name, body string
		at         int
	}{
		{"in the instruction of a field", page, 2},
		{"in a page number", page, 4},
		{"between an icon and a tab of its run", r(symbols, text("\uF028")+"<w:tab/>"+text("\uF029")), 1},
		{"between a symbol and a tab of its run", r("", text("Call")+`<w:sym w:font="Wingdings" w:char="F028"/><w:tab/>`), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireEditRefused(t, `<w:p>`+tc.body+`</w:p>`, errEditHasNoRoom, func(b *model.Block) {
				b.EditSourceRuns(slices.Insert(slices.Clone(b.SourceRuns()), tc.at, model.TextR("NEW")))
			})
		})
	}
}

func editedParagraph(t *testing.T, content string, edit func(*model.Block)) string {
	t.Helper()
	first := true
	out := editSourceInPlace(t, replayDocx(t, `<w:p>`+content+`</w:p>`), "a.docx", func(b *model.Block) {
		if first && b.Type == "paragraph" {
			first = false
			edit(b)
		}
	})
	part := strings.TrimPrefix(string(zipPart(t, out, "word/document.xml")), replayDocHead+`<w:p>`)
	return strings.TrimSuffix(part, `</w:p>`+replayDocTail)
}

// New text for a whole paragraph takes the run of the text where it stands among
// the codes. A space both texts have does not hold it to the run of that space.
func TestEditOfTheWholeText(t *testing.T) {
	run := func(props, text string) string {
		return `<w:r><w:rPr>` + props + `</w:rPr><w:t xml:space="preserve">` + text + `</w:t></w:r>`
	}
	const red, blue = `<w:color w:val="FF0000"/>`, `<w:color w:val="0000FF"/>`
	const from, to = `<w:commentRangeStart w:id="0"/>`, `<w:commentRangeEnd w:id="0"/>`
	field := func(text string) string { return `<w:sdt><w:sdtContent>` + text + `</w:sdtContent></w:sdt>` }
	for _, tc := range []struct{ name, body, want string }{
		{"over the start of a comment", run(red, "A few ") + from + run(blue, "words") + to, run(red, "Another sentence.") + from + to},
		{"with a word that was in front of the comment", run(red, "The sentence ") + from + run(red, "is short") + to, run(red, "Another sentence.") + from + to},
		{"beside a comment", run(red, "Another ") + from + run(blue, "word") + to + run(red, "."), run(red, "Another ") + from + run(blue, "sentence") + to + run(red, ".")},
		{"over a line break", run(red, "One line") + `<w:r><w:br/></w:r>` + run(blue, "and one more"), run(red, "Another sentence.") + `<w:r><w:br/></w:r>`},
		{"over a link", run(red, "See ") + `<w:hyperlink w:anchor="a">` + run(blue, "the guide") + `</w:hyperlink>` + run(red, " first"), run(red, "Another sentence.")},
		{"over a content control", run(red, "Fill in ") + field(run(blue, "your  name")) + run(red, " here"), run(red, "Another sentence.")},
		{"over text of three formats", run(red, "One ") + run(blue, "two ") + run(red, "three") + run(blue, " four"), run(red, "Another sentence.")},
		{"word by word", run(red, "One") + run(blue, " two"), run(red, "Another") + run(blue, " sentence.")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, editedParagraph(t, tc.body, func(b *model.Block) {
				b.EditSourceRuns(model.ApplyTextEdits(b.SourceRuns(), []model.TextEdit{{
					End: len([]rune(model.RunsText(b.SourceRuns()))), Replacement: "Another sentence.",
				}}))
			}))
		})
	}
}

// An edit that writes a word into other formatting than it had changes how the
// word looks, and so does one that takes the formatting off. An edit over the
// same runs that leaves each word in its place is written.
func TestEditThatMovesFormattingIsRefused(t *testing.T) {
	colors := `<w:p><w:r><w:rPr><w:color w:val="FF0000"/></w:rPr><w:t xml:space="preserve">Red words </w:t></w:r><w:bookmarkStart w:id="1" w:name="a"/><w:r><w:t>and plain</w:t></w:r></w:p>`
	assert.Equal(t, strings.Replace(colors, "and plain", "so plain", 1), editedBody(t, colors, "words and plain", "words so plain"))
	requireEditRefused(t, colors, errEditMovesCodes, func(b *model.Block) { editFirst(b, "words and plain", "all plain things") })
	requireEditRefused(t, mixed, errEditMovesCodes, func(b *model.Block) { editFirst(b, "words marked", "marked things") })
	requireEditRefused(t, mixed, errEditMovesCodes, func(b *model.Block) {
		b.EditSourceRuns([]model.Run{{Text: &model.TextRun{Text: b.SourceText()}}})
	})
}

// A paragraph whose text the reader and the bytes do not agree on takes no
// edit. Here a run stands inside a <w:t>, where the schema allows only text.
func TestEditThatHasNoPlaceIsRefused(t *testing.T) {
	body := `<w:p><w:r><w:rPr><w:color w:val="FF0000"/></w:rPr><w:t>Red words</w:t></w:r><w:r><w:t><w:r><w:t>inside</w:t></w:r></w:t></w:r></w:p>`
	requireEditRefused(t, body, errEditNotPlaced, func(b *model.Block) { editFirst(b, "words", "letters") })

	_, err := tryEditSourceInPlace(t, replayDocx(t, body), "a.docx", func(*model.Block) {})
	assert.NoError(t, err, "a document with no edit is written")
}

// The source as read comes from the file again when the block does not hold
// it: a caller changed it with SetSourceRuns, or it crossed a wire.
func TestEditOfABlockWithoutItsSourceAsRead(t *testing.T) {
	out := editSourceInPlace(t, replayDocx(t, mixed), "a.docx", replaceInSource("words", "letters"))
	assert.Equal(t, replayDocHead+strings.Replace(mixed, "words", "letters", 1)+replayDocTail, string(zipPart(t, out, "word/document.xml")))
}
