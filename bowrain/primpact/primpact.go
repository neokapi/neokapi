// Package primpact computes and renders what a pull request means for a
// project's multilingual content: the blocks it adds, changes and removes per
// collection, the texts it writes, and per target language the blocks that need
// translating and how many of them content memory already covers.
//
// The package holds no I/O. The server reads the pull request's files and the
// base stream's blocks, and this package diffs them and writes the check run
// summary and the pull request comment.
package primpact

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/core/model"
)

// CheckName is the name of the check run the report appears under.
const CheckName = "Bowrain"

// Marker is the hidden line that identifies the report's comment, so every
// push edits the same comment rather than adding one.
const Marker = "<!-- bowrain:pr-impact -->"

// CommentMode decides when the report's comment appears on a pull request.
type CommentMode string

const (
	// CommentAlways keeps a comment on every pull request the report covers.
	CommentAlways CommentMode = "always"
	// CommentWhenNotGreen comments only while the check has something to
	// report. It is the default.
	CommentWhenNotGreen CommentMode = "not_green"
	// CommentNever leaves the check as the only surface.
	CommentNever CommentMode = "never"
)

// ConfigKey is the forge connector config key that stores the comment mode.
const ConfigKey = "pr_comment"

// ParseCommentMode reads a stored mode. An empty or unknown value is the
// default, CommentWhenNotGreen.
func ParseCommentMode(s string) CommentMode {
	switch CommentMode(s) {
	case CommentAlways, CommentNever:
		return CommentMode(s)
	}
	return CommentWhenNotGreen
}

// ValidCommentMode reports whether s names a mode.
func ValidCommentMode(s string) bool {
	switch CommentMode(s) {
	case CommentAlways, CommentWhenNotGreen, CommentNever:
		return true
	}
	return false
}

// BlockDiff is how a file's translatable blocks moved between the base and
// the head of a pull request.
type BlockDiff struct {
	// Written are the new and the changed blocks, in the order of the file.
	Written []Written
	// Removed are the blocks of the base that the head no longer has.
	Removed []*model.Block
}

// Written is a block as the head of a pull request has it, and the block of the
// base it replaces, which is nil for a new one.
type Written struct {
	Head, Base *model.Block
}

// Diff compares the translatable blocks of one file. A head block whose text
// the base holds is unchanged wherever it sits, so moved blocks count as
// nothing. Of the rest, a head block that sits where a base block sat (the
// same name, type and identifying properties, the context the store
// reconciles block identity on) is changed, and any other is new. Base blocks
// left over are removed.
func Diff(base, head []*model.Block) BlockDiff {
	byText := map[string][]*model.Block{}
	byPlace := map[string][]*model.Block{}
	for _, b := range translatable(base) {
		byText[b.SourceText()] = append(byText[b.SourceText()], b)
		byPlace[place(b)] = append(byPlace[place(b)], b)
	}
	used := map[*model.Block]bool{}
	take := func(cands []*model.Block, prefer string) *model.Block {
		pick := -1
		for i, c := range cands {
			if used[c] {
				continue
			}
			if pick < 0 {
				pick = i
			}
			if prefer != "" && place(c) == prefer {
				pick = i
				break
			}
		}
		if pick < 0 {
			return nil
		}
		used[cands[pick]] = true
		return cands[pick]
	}
	var d BlockDiff
	for _, h := range translatable(head) {
		if take(byText[h.SourceText()], place(h)) == nil {
			d.Written = append(d.Written, Written{Head: h})
		}
	}
	for i, w := range d.Written {
		d.Written[i].Base = take(byPlace[place(w.Head)], "")
	}
	for _, b := range translatable(base) {
		if !used[b] {
			d.Removed = append(d.Removed, b)
		}
	}
	return d
}

// place is where a block sits in its file: the context half of its identity. A
// block the project holds also carries the server's own stamps, which the same
// block read from a file does not have.
func place(b *model.Block) string {
	props := maps.Clone(b.Properties)
	maps.DeleteFunc(props, func(key, _ string) bool { return store.VenueOwnedProperty(key) })
	return model.ComputeContextHash(b.Name, b.Type, props)
}

func translatable(blocks []*model.Block) []*model.Block {
	out := make([]*model.Block, 0, len(blocks))
	for _, b := range blocks {
		if b == nil || !b.Translatable || strings.TrimSpace(b.SourceText()) == "" {
			continue
		}
		out = append(out, b)
	}
	return out
}

// CollectionImpact is one collection's row of the report, or the row of the files
// in none when Name is empty. Words counts the words of the new and changed
// blocks, the text that needs translating.
type CollectionImpact struct {
	Name    string
	New     int
	Changed int
	Removed int
	Words   int
}

// Add folds a file's diff into the row.
func (c *CollectionImpact) Add(d BlockDiff) {
	for _, w := range d.Written {
		if w.Base == nil {
			c.New++
		} else {
			c.Changed++
		}
		c.Words += model.CountWords(w.Head.SourceText())
	}
	c.Removed += len(d.Removed)
}

// LanguageImpact is one target language's row: the new and changed blocks
// that need translating, and how many content memory covers with an exact or
// cosmetic match.
type LanguageImpact struct {
	Locale    string
	NeedsWork int
	Covered   int
}

// Text is one new or changed text of the pull request.
type Text struct {
	// Text is what a reader sees of the text at the head.
	Text string
	// URL opens the text the project holds now in its document, or is "" for a
	// new text.
	URL string
	New bool
	// Path is the file it is in, and FileURL opens the document the project
	// holds for it, or is "" for a file it does not hold.
	Path    string
	FileURL string
	// Languages are the target languages in which content memory does not cover
	// it.
	Languages []string
	// Avoided are the words in it that the project's terms say not to use.
	Avoided []string
}

// NotRead is a changed file the server could not read the way the project
// builds it.
type NotRead struct {
	Path   string
	Reason string
}

// Report is the impact of one pull request head.
type Report struct {
	HeadSHA     string
	ProjectName string
	ProjectURL  string
	Collections []CollectionImpact
	Languages   []LanguageImpact
	// MemoryLeftOut leaves out what content memory covers: the column of the
	// languages, and the languages of each text.
	MemoryLeftOut bool
	// Texts are the texts the pull request writes, in its order. The report
	// shows the first TextsShown.
	Texts []Text
	// TermsNotRead reports that the words to avoid could not be looked up.
	TermsNotRead bool
	NotRead      []NotRead
	// Truncated reports that the pull request changes more files than the
	// report reads.
	Truncated bool
	// ManifestNotUsed is the path of a kapi.yaml at the head that is not valid.
	// The report selected and read the files with the kapi.yaml of the last push
	// (ManifestOfLastPush), or without one.
	ManifestNotUsed    string
	ManifestOfLastPush bool
}

func (r Report) totals() CollectionImpact {
	var t CollectionImpact
	for _, c := range r.Collections {
		t.New += c.New
		t.Changed += c.Changed
		t.Removed += c.Removed
		t.Words += c.Words
	}
	return t
}

// Flagged reports whether the report has anything to show: a block added,
// changed or removed, or a file it could not read.
func (r Report) Flagged() bool {
	t := r.totals()
	return t.New+t.Changed+t.Removed > 0 || len(r.NotRead) > 0 || r.Truncated
}

// Conclusion is the check run conclusion: success with nothing to flag,
// neutral otherwise. The report never fails a check; missing translations
// never block a pull request.
func (r Report) Conclusion() string {
	if r.Flagged() {
		return "neutral"
	}
	return "success"
}

// Title is the one-line check run title.
func (r Report) Title() string {
	t := r.totals()
	if !r.Flagged() {
		return "No content changes"
	}
	n := t.New + t.Changed
	parts := []string{}
	if n > 0 {
		parts = append(parts, plural(n, "block", "blocks")+" to translate")
	}
	if t.Removed > 0 {
		parts = append(parts, plural(t.Removed, "block", "blocks")+" removed")
	}
	if len(r.NotRead) > 0 {
		parts = append(parts, plural(len(r.NotRead), "file", "files")+" not read")
	}
	if len(parts) == 0 {
		return "Some files were not read"
	}
	return strings.Join(parts, ", ")
}

// CheckOutput is the check run's title and markdown summary.
func (r Report) CheckOutput() forge.CheckRunOutput {
	return forge.CheckRunOutput{Title: r.Title(), Summary: r.body(false)}
}

// Comment is the pull request comment, marked so the next push finds it.
func (r Report) Comment() string {
	return Marker + "\n" + r.body(true)
}

// GreenComment replaces an earlier comment once the pull request has no
// pending impact, under the default mode.
func GreenComment(headSHA string) string {
	return Marker + "\n**Bowrain:** no pending content impact as of " + shortSHA(headSHA) + "."
}

func (r Report) body(heading bool) string {
	var b strings.Builder
	if heading {
		b.WriteString("### Bowrain: content impact\n\n")
	}
	t := r.totals()
	switch {
	case t.New+t.Changed+t.Removed == 0 && len(r.NotRead) == 0 && !r.Truncated:
		b.WriteString("This pull request changes no content of the project.\n")
	case t.New+t.Changed+t.Removed == 0:
		b.WriteString("This pull request changes no content Bowrain could read.\n")
	default:
		fmt.Fprintf(&b, "This pull request adds %s, changes %d and removes %d (%s to translate).\n",
			plural(t.New, "block", "blocks"), t.Changed, t.Removed, plural(t.Words, "word", "words"))
	}
	if r.ManifestNotUsed != "" {
		instead := "without it, so the numbers can be wrong"
		if r.ManifestOfLastPush {
			instead = "with the <code>kapi.yaml</code> of the last push, so the numbers do not cover a change to that file"
		}
		fmt.Fprintf(&b, "\nBowrain could not use %s at the head of this pull request, because it is not valid. "+
			"The files were selected and read %s.\n", verbatim(r.ManifestNotUsed), instead)
	}

	if t.New+t.Changed+t.Removed > 0 {
		b.WriteString("\n| Collection | New | Changed | Removed | Words |\n|---|--:|--:|--:|--:|\n")
		rows := slices.Clone(r.Collections)
		slices.SortFunc(rows, func(a, b CollectionImpact) int { return strings.Compare(a.Name, b.Name) })
		for _, c := range rows {
			if c.New+c.Changed+c.Removed == 0 {
				continue
			}
			name := "Not in a collection"
			if c.Name != "" {
				name = verbatim(c.Name)
			}
			fmt.Fprintf(&b, "| %s | %d | %d | %d | %d |\n", name, c.New, c.Changed, c.Removed, c.Words)
		}
	}

	if t.New+t.Changed > 0 && len(r.Languages) > 0 {
		row := func(language, needsWork, covered string) {
			fmt.Fprintf(&b, "| %s | %s |", language, needsWork)
			if !r.MemoryLeftOut {
				fmt.Fprintf(&b, " %s |", covered)
			}
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
		row("Language", "Blocks to translate", "Covered by content memory")
		row("---", "--:", "--:")
		for _, l := range r.Languages {
			row(languageTag(l.Locale), strconv.Itoa(l.NeedsWork), strconv.Itoa(l.Covered))
		}
	}

	r.writeTexts(&b)

	if len(r.NotRead) > 0 || r.Truncated {
		b.WriteString("\n**Not read here**\n\n")
		const shown = 10
		for i, n := range r.NotRead {
			if i == shown {
				fmt.Fprintf(&b, "- and %d more\n", len(r.NotRead)-shown)
				break
			}
			fmt.Fprintf(&b, "- %s: %s\n", verbatim(n.Path), Escape(n.Reason))
		}
		if r.Truncated {
			b.WriteString("- The pull request changes more files than the report reads.\n")
		}
		b.WriteString("\nTo include them, run `kapi push` in the pull request's CI.\n")
	}

	b.WriteString("\n")
	if r.ProjectURL != "" {
		name := r.ProjectName
		if name == "" {
			name = "the project"
		}
		fmt.Fprintf(&b, "[Open %s in Bowrain](%s) · ", Escape(name), r.ProjectURL)
	}
	fmt.Fprintf(&b, "head %s\n", shortSHA(r.HeadSHA))
	return b.String()
}

const (
	// TextsShown bounds the texts a report lists.
	TextsShown = 20
	// textShown and pathShown bound the characters of a text and of a path.
	textShown, pathShown = 120, 120
	// listShown bounds the languages and the words named beside a text.
	listShown = 5
	// textsBytes bounds the table. GitHub takes 65,536 characters in all.
	textsBytes = 40_000
)

// writeTexts lists the texts the pull request writes, each with its link, the
// languages it needs work in and the words in it that the terms say not to use.
func (r Report) writeTexts(b *strings.Builder) {
	if len(r.Texts) == 0 {
		return
	}
	any := func(is func(Text) bool) bool { return slices.ContainsFunc(r.Texts, is) }
	translated := len(r.Languages) > 0 && !r.MemoryLeftOut
	avoided := any(func(t Text) bool { return len(t.Avoided) > 0 })
	row := func(text, change, file, languages, words string) string {
		cells := []string{text, change, file}
		if translated {
			cells = append(cells, languages)
		}
		if avoided {
			cells = append(cells, words)
		}
		return "| " + strings.Join(cells, " | ") + " |\n"
	}
	b.WriteString("\n" + row("Text", "Change", "File", "To translate into", "Words to avoid"))
	b.WriteString(row("---", "---", "---", "---", "---"))
	start, shown := b.Len(), 0
	for _, t := range r.Texts[:min(len(r.Texts), TextsShown)] {
		change := "Changed"
		if t.New {
			change = "New"
		}
		line := row(link(cut(t.Text, textShown), t.URL), change, link(cut(t.Path, pathShown), t.FileURL),
			r.languagesOf(t), list(t.Avoided, func(w string) string { return verbatim(cut(w, textShown)) }))
		if b.Len()-start+len(line) > textsBytes {
			break
		}
		b.WriteString(line)
		shown++
	}
	if more := len(r.Texts) - shown; more > 0 {
		fmt.Fprintf(b, "\nAnd %s more.\n", plural(more, "block", "blocks"))
	}
	if r.TermsNotRead {
		b.WriteString("\nThe project's terms could not be read, so no word is marked. The next push tries again.\n")
	}
	if any(func(t Text) bool { return t.URL != "" || t.FileURL != "" }) {
		b.WriteString("\nA link opens the project's current content.\n")
	}
}

// languagesOf names the languages a text needs work in.
func (r Report) languagesOf(t Text) string {
	if n := len(t.Languages); n > 1 && n == len(r.Languages) {
		return "all languages"
	}
	return list(t.Languages, languageTag)
}

// list writes the first words of a list, and how many more there are.
func list(words []string, write func(string) string) string {
	out := make([]string, 0, listShown)
	for _, w := range words[:min(len(words), listShown)] {
		out = append(out, write(w))
	}
	said := strings.Join(out, ", ")
	if more := len(words) - len(out); more > 0 {
		said += fmt.Sprintf(" and %d more", more)
	}
	return said
}

// link is a label from a repository, and a link of this deployment when there
// is one.
func link(label, url string) string {
	if url == "" {
		return verbatim(label)
	}
	return "[" + verbatim(label) + "](" + url + ")"
}

// cut shortens a text to n characters, on one line.
func cut(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if runes := []rune(s); len(runes) > n {
		return strings.TrimSpace(string(runes[:n])) + "…"
	}
	return s
}

// verbatim writes a string that came from a repository as it stands. GitHub
// turns names, issue numbers, emoji codes and math into links and pictures after
// it has read the markdown, also behind a backslash. It leaves the content of a
// code element alone, so that is where every text, path, name and word stands.
func verbatim(s string) string { return "<code>" + Escape(s) + "</code>" }

// languageTag keeps the characters a language tag is made of.
func languageTag(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_') {
			return r
		}
		return -1
	}, s)
}

// Escape makes a string that came from a repository (a path, a collection
// or project name) safe to write anywhere in the report's markdown:
// table cells, list items and inline HTML alike. Line breaks and control and
// format characters become spaces, so the string stays on its line, and every
// ASCII punctuation character with a meaning in inline markdown is
// backslash-escaped, so it renders as itself and never opens a link, an
// image, an HTML tag or entity, a code span or emphasis. The few left as they
// are (plainText) mean nothing mid-line. A joiner that a script or an emoji is
// written with stays.
//
// What GitHub makes of the rendered text (a mention, an issue, an emoji, math)
// takes a code element or a link around it as well (verbatim).
func Escape(s string) string {
	var b strings.Builder
	b.Grow(len(s) + len(s)/4)
	www := 0
	for _, r := range s {
		dot := r == '.' && www >= 3
		if r == 'w' || r == 'W' {
			www++
		} else {
			www = 0
		}
		switch {
		case dot:
			b.WriteString(`\.`) // an address is a link from its "www." on
		case r == '@':
			b.WriteString(`\@<!-- -->`) // and an email address around its "@"
		case r == '\u200c' || r == '\u200d':
			b.WriteRune(r)
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r),
			unicode.Is(unicode.Zl, r), unicode.Is(unicode.Zp, r):
			b.WriteByte(' ')
		case r < 0x80 && (unicode.IsPunct(r) || unicode.IsSymbol(r)) && !strings.ContainsRune(plainText, r):
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// plainText is the ASCII punctuation Escape leaves alone: none of it starts
// markdown in the middle of a line.
const plainText = ",./'\";?%"

// shortSHA renders a commit id as a code span. The id comes from the webhook
// payload, so only ASCII letters and digits are kept.
func shortSHA(sha string) string {
	id := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return -1
	}, sha)
	if len(id) > 7 {
		id = id[:7]
	}
	return "`" + id + "`"
}

func plural(n int, one, other string) string {
	return fmt.Sprintf("%d %s", n, pluralWord(n, one, other))
}

func pluralWord(n int, one, other string) string {
	if n == 1 {
		return one
	}
	return other
}
