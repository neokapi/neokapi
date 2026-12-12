// Package primpact computes and renders what a pull request means for a
// project's multilingual content: the blocks it adds, changes and removes per
// collection, and per target language the blocks that need translating and
// how many of them content memory already covers.
//
// The package holds no I/O. The server reads the pull request's files and the
// base stream's blocks, and this package diffs them and writes the check run
// summary and the pull request comment.
package primpact

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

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
// the head of a pull request. New and Changed hold head blocks, Removed holds
// base blocks.
type BlockDiff struct {
	New     []*model.Block
	Changed []*model.Block
	Removed []*model.Block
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
	take := func(cands []*model.Block, prefer string) bool {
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
			return false
		}
		used[cands[pick]] = true
		return true
	}
	var rest []*model.Block
	for _, h := range translatable(head) {
		if !take(byText[h.SourceText()], place(h)) {
			rest = append(rest, h)
		}
	}
	var d BlockDiff
	for _, h := range rest {
		if take(byPlace[place(h)], "") {
			d.Changed = append(d.Changed, h)
			continue
		}
		d.New = append(d.New, h)
	}
	for _, b := range translatable(base) {
		if !used[b] {
			d.Removed = append(d.Removed, b)
		}
	}
	return d
}

// place is where a block sits in its file: the context half of its identity.
func place(b *model.Block) string {
	return model.ComputeIdentity(b).ContextHash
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

// Words counts the words of the blocks' source text.
func Words(blocks []*model.Block) int {
	n := 0
	for _, b := range blocks {
		n += model.CountWords(b.SourceText())
	}
	return n
}

// CollectionImpact is one collection's row of the report. Words counts the
// words of the new and changed blocks, the text that needs translating.
type CollectionImpact struct {
	Name    string
	New     int
	Changed int
	Removed int
	Words   int
}

// Add folds a file's diff into the row.
func (c *CollectionImpact) Add(d BlockDiff) {
	c.New += len(d.New)
	c.Changed += len(d.Changed)
	c.Removed += len(d.Removed)
	c.Words += Words(d.New) + Words(d.Changed)
}

// LanguageImpact is one target language's row: the new and changed blocks
// that need translating, and how many content memory covers with an exact or
// cosmetic match.
type LanguageImpact struct {
	Locale    string
	NeedsWork int
	Covered   int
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
	NotRead     []NotRead
	// Truncated reports that the pull request changes more files than the
	// report reads.
	Truncated bool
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
		b.WriteString("This pull request changes no content the project holds.\n")
	case t.New+t.Changed+t.Removed == 0:
		b.WriteString("This pull request changes no content Bowrain could read.\n")
	default:
		fmt.Fprintf(&b, "This pull request adds %s, changes %d and removes %d (%s to translate).\n",
			plural(t.New, "block", "blocks"), t.Changed, t.Removed, plural(t.Words, "word", "words"))
	}

	if t.New+t.Changed+t.Removed > 0 {
		b.WriteString("\n| Collection | New | Changed | Removed | Words |\n|---|--:|--:|--:|--:|\n")
		rows := slices.Clone(r.Collections)
		slices.SortFunc(rows, func(a, b CollectionImpact) int { return strings.Compare(a.Name, b.Name) })
		for _, c := range rows {
			if c.New+c.Changed+c.Removed == 0 {
				continue
			}
			fmt.Fprintf(&b, "| %s | %d | %d | %d | %d |\n", Escape(c.Name), c.New, c.Changed, c.Removed, c.Words)
		}
	}

	if t.New+t.Changed > 0 && len(r.Languages) > 0 {
		b.WriteString("\n| Language | Blocks to translate | Covered by content memory |\n|---|--:|--:|\n")
		for _, l := range r.Languages {
			fmt.Fprintf(&b, "| %s | %d | %d |\n", Escape(l.Locale), l.NeedsWork, l.Covered)
		}
	}

	if len(r.NotRead) > 0 || r.Truncated {
		b.WriteString("\n**Not read here**\n\n")
		const shown = 10
		for i, n := range r.NotRead {
			if i == shown {
				fmt.Fprintf(&b, "- and %d more\n", len(r.NotRead)-shown)
				break
			}
			fmt.Fprintf(&b, "- <code>%s</code>: %s\n", Escape(n.Path), Escape(n.Reason))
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

// Escape makes a string that came from a repository (a path, a collection
// or project name, a locale) safe to write anywhere in the report's markdown:
// table cells, list items and inline HTML alike. Line breaks and control and
// format characters become spaces, so the string stays on its line, and every
// ASCII punctuation character with a meaning in inline markdown is
// backslash-escaped, so it renders as itself and never opens a link, an
// image, an HTML tag or entity, a code span, emphasis, a mention, an emoji or
// math. The few left as they are (plainText) mean nothing mid-line.
// Every repository-derived string in the report passes through it.
func Escape(s string) string {
	var b strings.Builder
	b.Grow(len(s) + len(s)/4)
	for _, r := range s {
		switch {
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
