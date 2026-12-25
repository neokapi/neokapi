package redaction

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/model"
)

// DefaultPlaceholder is the rendering template used when none is configured.
// It supports two slots: {category} (title-cased category) and {n} (the
// 1-based occurrence number within the block).
const DefaultPlaceholder = "[REDACTED:{category}]"

// DefaultTokenPrefix prefixes the stable placeholder IDs (rdx1, rdx2, …)
// that key the vault and survive a translation roundtrip via the
// PlaceholderRun ID.
const DefaultTokenPrefix = "rdx"

// RedactOptions configures how matches are rendered into placeholders.
type RedactOptions struct {
	// Placeholder is the visible stand-in template shown to translators and
	// models. Empty means DefaultPlaceholder.
	Placeholder string
	// TokenPrefix prefixes the per-occurrence Ph ID. Empty means
	// DefaultTokenPrefix.
	TokenPrefix string
	// After is the token number the sequence continues from: the first token
	// is After+1. A redact step over runs an earlier step already redacted
	// sets it to the highest number the block's entry holds, so the two
	// steps' tokens never share a key. Zero starts at 1.
	After int
	// Taken are the visible tokens the block's entry already holds. A visible
	// token that would equal one gets the next free number instead, so a
	// restore by visible token stays unambiguous.
	Taken []string
	// Known are the replacements made in another edition of the block. A value
	// one of them withheld gets the visible token it has there, and a value they
	// do not hold gets a visible token that none of them has, so one visible
	// token stands for one value in every edition.
	Known []Redacted
}

func (o RedactOptions) placeholder() string {
	if o.Placeholder == "" {
		return DefaultPlaceholder
	}
	return o.Placeholder
}

func (o RedactOptions) tokenPrefix() string {
	if o.TokenPrefix == "" {
		return DefaultTokenPrefix
	}
	return o.TokenPrefix
}

// Redacted records one replacement made within a block: the stable token
// (also the PlaceholderRun ID), the category, the visible placeholder string
// (Disp), and the original sensitive text. Callers persist these to a
// [Vault]; they are the only place the original survives.
type Redacted struct {
	Token    string
	Category string
	Disp     string
	Original string
	// Whole is the value Original is a piece of, when inline codes split the
	// value and each piece has a placeholder of its own.
	Whole string
}

// Redact rewrites a run sequence, replacing each match with a protected
// redaction PlaceholderRun. It returns the new runs, the replacements made, and
// the edits applied to the flattened source text (RunEdits, in rune offsets), by
// which a caller rebases surviving run-anchored overlays onto the redacted runs
// (see model.RemapOverlays). Each redaction replaces matched text with an inline
// placeholder run, which adds nothing to the flattened text, so every edit has
// NewLen 0. Matches are taken relative to the flattened text of the sequence's
// TextRuns (the coordinate space of [TextOf] and model.Block.SourceText), so
// detector offsets line up directly.
//
// A match whose span crosses a non-text (inline-code) run is withheld piece by
// piece: each stretch of text between two codes gets a placeholder of its own,
// and the codes stay where they are. Matches are normalized defensively before
// application.
func Redact(runs []model.Run, matches []Match, opts RedactOptions) ([]model.Run, []Redacted, []model.RunEdit) {
	matches = splitAtCodes(runs, NormalizeMatches(matches))
	if len(runs) == 0 || len(matches) == 0 {
		return runs, nil, nil
	}

	tmpl := opts.placeholder()
	prefix := opts.tokenPrefix()

	// Count occurrences per category so the visible placeholder is unique
	// within the block: a category that appears once renders cleanly
	// ("[REDACTED:Person]"); a repeated category gets a per-category index
	// ("[REDACTED:Person]" + "#1", "#2"). Per-block uniqueness lets a
	// flattened (plain-text) roundtrip be restored by string match.
	catTotal := map[string]int{}
	for _, m := range matches {
		catTotal[m.Category]++
	}
	rd := &redactor{tmpl: tmpl, prefix: prefix, catTotal: catTotal, catSeen: map[string]int{}, taken: map[string]bool{}, known: map[string][]string{}}
	for _, k := range opts.Known {
		rd.taken[k.Disp] = true
		if !slices.Contains(rd.known[k.Original], k.Disp) {
			rd.known[k.Original] = append(rd.known[k.Original], k.Disp)
		}
	}
	for _, d := range opts.Taken {
		rd.taken[d] = true
	}

	var (
		out      []model.Run
		records  []Redacted
		applied  [][2]int     // byte spans [start,end) of applied matches in flattened text
		globalAt int          // byte offset into the flattened text
		mi       int          // index into matches
		counter  = opts.After // token counter
	)

	// Group consecutive TextRuns so a span split across adjacent text runs
	// (with no inline code between) is still matched. Inline runs flush the
	// current group and pass through verbatim.
	var (
		groupText  strings.Builder
		groupStart int
		groupOpen  bool
	)

	flush := func() {
		if !groupOpen {
			return
		}
		text := groupText.String()
		emitted, recs, spans, used := carveGroup(text, groupStart, matches[mi:], rd, &counter)
		out = append(out, emitted...)
		records = append(records, recs...)
		applied = append(applied, spans...)
		mi += used
		groupText.Reset()
		groupOpen = false
	}

	for _, r := range runs {
		if r.Text != nil {
			if !groupOpen {
				groupStart = globalAt
				groupOpen = true
			}
			groupText.WriteString(r.Text.Text)
			globalAt += len(r.Text.Text)
			continue
		}
		// Inline run: flush any pending text group, then pass through.
		flush()
		out = append(out, r)
	}
	flush()

	return out, records, editsFromSpans(model.RunsText(runs), applied)
}

// splitAtCodes cuts each match at the inline codes that sit inside it. A piece
// that is white space alone is left out, since it shows nothing of the value.
func splitAtCodes(runs []model.Run, matches []Match) []Match {
	var cuts []int
	at := 0
	for _, r := range runs {
		if r.Text != nil {
			at += len(r.Text.Text)
			continue
		}
		if at > 0 && (len(cuts) == 0 || cuts[len(cuts)-1] != at) {
			cuts = append(cuts, at)
		}
	}
	if len(cuts) == 0 {
		return matches
	}
	out := make([]Match, 0, len(matches))
	for _, m := range matches {
		start, split := m.Start, false
		piece := func(end int) {
			text := m.Original[start-m.Start : end-m.Start]
			if strings.TrimSpace(text) != "" {
				out = append(out, Match{Start: start, End: end, Category: m.Category, Original: text, whole: cmp.Or(m.whole, m.Original)})
			}
			start = end
		}
		for _, cut := range cuts {
			if cut > start && cut < m.End && len(m.Original) == m.End-m.Start {
				piece(cut)
				split = true
			}
		}
		if !split {
			out = append(out, m)
			continue
		}
		piece(m.End)
	}
	return out
}

// editsFromSpans converts the applied matches' byte spans in the flattened text
// into RunEdits in rune-offset coordinates. Each redacted span is replaced by an
// inline placeholder that contributes nothing to the flattening, so NewLen is 0.
func editsFromSpans(flat string, spans [][2]int) []model.RunEdit {
	if len(spans) == 0 {
		return nil
	}
	edits := make([]model.RunEdit, 0, len(spans))
	for _, sp := range spans {
		edits = append(edits, model.RunEdit{
			Start: utf8.RuneCountInString(byteSlice(flat, sp[0])),
			End:   utf8.RuneCountInString(byteSlice(flat, sp[1])),
		})
	}
	return edits
}

// byteSlice returns flat[:n] clamped to valid bounds.
func byteSlice(flat string, n int) string {
	if n <= 0 {
		return ""
	}
	if n >= len(flat) {
		return flat
	}
	return flat[:n]
}

// carveGroup splits one contiguous text group around the matches that fall
// entirely within it. start is the group's byte offset in the flattened
// text. It returns the emitted runs (text + placeholders), the records for
// replacements made, the flattened-text byte spans [start,end) of the matches it
// replaced, and how many leading entries of matches it consumed.
func carveGroup(text string, start int, matches []Match, rd *redactor, counter *int) ([]model.Run, []Redacted, [][2]int, int) {
	end := start + len(text)
	var (
		out     []model.Run
		records []Redacted
		applied [][2]int
		cursor  = start // byte offset in flattened text
		used    int
	)
	for _, m := range matches {
		if m.Start >= end {
			break // this and later matches belong to a later group
		}
		used++
		// Skip a match that starts before the cursor (already consumed) or
		// extends past this group (splitAtCodes leaves none).
		if m.Start < cursor || m.End > end {
			continue
		}
		if m.Start > cursor {
			out = append(out, textRun(text[cursor-start:m.Start-start]))
		}
		token, disp := rd.next(m, counter)
		out = append(out, redactionRun(token, m.Category, disp))
		records = append(records, Redacted{Token: token, Category: m.Category, Disp: disp, Original: m.Original, Whole: m.whole})
		applied = append(applied, [2]int{m.Start, m.End})
		cursor = m.End
	}
	if cursor < end {
		out = append(out, textRun(text[cursor-start:]))
	}
	return out, records, applied, used
}

// redactor generates a token and a visible placeholder per match, keeping
// the visible string unique within a block.
type redactor struct {
	tmpl     string
	prefix   string
	catTotal map[string]int      // total matches per category in the block
	catSeen  map[string]int      // running count per category
	taken    map[string]bool     // visible tokens already in use
	known    map[string][]string // visible tokens of a value in another edition
}

func (rd *redactor) next(m Match, counter *int) (token, disp string) {
	category := m.Category
	*counter++
	token = fmt.Sprintf("%s%d", rd.prefix, *counter)
	rd.catSeen[category]++
	if disps := rd.known[m.Original]; len(disps) > 0 {
		rd.known[m.Original] = disps[1:]
		return token, disps[0]
	}
	disp = renderPlaceholder(rd.tmpl, category, *counter)
	// Disambiguate repeated categories unless the template already varies by
	// occurrence number.
	if !strings.Contains(rd.tmpl, "{n}") && rd.catTotal[category] > 1 {
		disp = fmt.Sprintf("%s#%d", disp, rd.catSeen[category])
	}
	if rd.taken[disp] {
		base := renderPlaceholder(rd.tmpl, category, *counter)
		for k := 1; rd.taken[disp]; k++ {
			disp = fmt.Sprintf("%s#%d", base, k)
		}
	}
	rd.taken[disp] = true
	return token, disp
}

// RestoreText restores originals into a run sequence by string-replacing each
// entry's visible placeholder (Disp) with its Original in TextRuns. This is
// the fallback for formats that flatten the redaction PlaceholderRun to text
// on write (e.g. JSON, and XLIFF for unknown inline types). The structure is
// gone, and the unique visible token survives and can be matched. It returns
// the rewritten runs and the count of placeholders restored.
func RestoreText(runs []model.Run, entries []RedactedValue) ([]model.Run, int) {
	if len(runs) == 0 || len(entries) == 0 {
		return runs, 0
	}
	restored := 0
	out := make([]model.Run, len(runs))
	copy(out, runs)
	for i := range out {
		if out[i].Text == nil {
			continue
		}
		s := out[i].Text.Text
		for _, e := range entries {
			if e.Disp == "" {
				continue
			}
			if c := strings.Count(s, e.Disp); c > 0 {
				s = strings.ReplaceAll(s, e.Disp, e.Original)
				restored += c
			}
		}
		if s != out[i].Text.Text {
			out[i] = textRun(s)
		}
	}
	return out, restored
}

// Restore replaces redaction placeholders in runs with TextRuns carrying
// their original values, looked up by the placeholder ID (token) via get.
// The vault is the authority: any placeholder whose ID resolves to a stored
// original is restored, whether or not its Type still carries the
// "redaction:" prefix (an XLIFF roundtrip may drop the Type but always
// preserves the <ph> id). Placeholders not found in the vault are left
// untouched. It returns the rewritten runs and the count restored.
func Restore(runs []model.Run, get func(token string) (string, bool)) ([]model.Run, int) {
	if len(runs) == 0 {
		return runs, 0
	}
	out := make([]model.Run, 0, len(runs))
	restored := 0
	for _, r := range runs {
		if r.Ph != nil {
			if original, found := get(r.Ph.ID); found {
				out = append(out, textRun(original))
				restored++
				continue
			}
		}
		out = append(out, r)
	}
	return out, restored
}

// RestorePlan restores originals into a run sequence in one walk. It matches a
// placeholder ID through get, for a carrier that keeps the structure, and the
// visible token text through the Disp of entries, for a carrier that flattened
// the placeholder on write.
//
// It returns the rewritten runs, the count restored, and the structured edits
// applied to the flattened text (model.RunEdit, rune offsets, ascending). The
// edits let the framework applier rebase surviving run-anchored overlays across
// the restore. A placeholder restore is an insertion at the placeholder's
// position, since it added nothing to the flattened text. A token restore
// replaces the token's span.
func RestorePlan(runs []model.Run, get func(token string) (string, bool), entries []RedactedValue) ([]model.Run, int, []model.RunEdit) {
	if len(runs) == 0 {
		return runs, 0, nil
	}
	var (
		out      []model.Run
		edits    []model.RunEdit
		restored int
		at       int // rune offset into the old flattened text
	)
	for _, r := range runs {
		switch {
		case r.Ph != nil:
			if get != nil {
				if original, found := get(r.Ph.ID); found {
					out = append(out, textRun(original))
					edits = append(edits, model.RunEdit{Start: at, End: at, NewLen: utf8.RuneCountInString(original)})
					restored++
					continue
				}
			}
			out = append(out, r)
		case r.Text != nil:
			text := r.Text.Text
			var nb strings.Builder
			cursor := 0 // byte offset into text
			for cursor < len(text) {
				b, e, original, ok := nextTokenMatch(text, cursor, entries)
				if !ok {
					break
				}
				nb.WriteString(text[cursor:b])
				nb.WriteString(original)
				edits = append(edits, model.RunEdit{
					Start:  at + utf8.RuneCountInString(text[:b]),
					End:    at + utf8.RuneCountInString(text[:e]),
					NewLen: utf8.RuneCountInString(original),
				})
				restored++
				cursor = e
			}
			if cursor == 0 {
				out = append(out, r)
			} else {
				nb.WriteString(text[cursor:])
				out = append(out, textRun(nb.String()))
			}
			at += utf8.RuneCountInString(text)
		default:
			out = append(out, r)
		}
	}
	if restored == 0 {
		return runs, 0, nil
	}
	return out, restored, edits
}

// nextTokenMatch finds the earliest occurrence at or after byte offset from of
// any entry's visible token (Disp) in text, returning its byte span and the
// original to restore. Ties at the same position prefer the longest token.
func nextTokenMatch(text string, from int, entries []RedactedValue) (start, end int, original string, ok bool) {
	best := -1
	for _, e := range entries {
		if e.Disp == "" {
			continue
		}
		i := strings.Index(text[from:], e.Disp)
		if i < 0 {
			continue
		}
		pos := from + i
		if best == -1 || pos < best || (pos == best && len(e.Disp) > end-start) {
			best, start, end, original = pos, pos, pos+len(e.Disp), e.Original
		}
	}
	return start, end, original, best != -1
}

// RestoreTree is RestorePlan over a run sequence and over every plural form
// and select case in it, where redact withholds values the same way. A
// sequence holding a plural or a select reports one edit over its whole
// flattened text, since the text of a form has no position in the sequence's
// own.
func RestoreTree(runs []model.Run, get func(token string) (string, bool), entries []RedactedValue) ([]model.Run, int, []model.RunEdit) {
	out, restored, edits := RestorePlan(runs, get, entries)
	if !model.HasStructuredRuns(out) {
		return out, restored, edits
	}
	tree := make([]model.Run, len(out))
	copy(tree, out)
	for i, r := range tree {
		switch {
		case r.Plural != nil:
			forms := make(map[model.PluralForm][]model.Run, len(r.Plural.Forms))
			for form, fr := range r.Plural.Forms {
				nr, n, _ := RestoreTree(fr, get, entries)
				forms[form] = nr
				restored += n
			}
			tree[i] = model.Run{Plural: &model.PluralRun{Pivot: r.Plural.Pivot, Forms: forms}}
		case r.Select != nil:
			cases := make(map[string][]model.Run, len(r.Select.Cases))
			for key, cr := range r.Select.Cases {
				nr, n, _ := RestoreTree(cr, get, entries)
				cases[key] = nr
				restored += n
			}
			tree[i] = model.Run{Select: &model.SelectRun{Pivot: r.Select.Pivot, Cases: cases}}
		}
	}
	if restored == 0 {
		return runs, 0, nil
	}
	oldText, newText := model.RunsText(runs), model.RunsText(tree)
	if oldText == newText {
		return tree, restored, nil
	}
	return tree, restored, []model.RunEdit{{
		Start:  0,
		End:    utf8.RuneCountInString(oldText),
		NewLen: utf8.RuneCountInString(newText),
	}}
}

// SameText reports whether two run sequences hold the same content once
// adjacent text runs are joined, in every plural form and select case too. A
// restore splits a text run around each value it puts back, so the content it
// gives back can equal what was redacted while the runs differ.
func SameText(a, b []model.Run) bool {
	return string(model.CanonicalRunsJSON(joinText(a))) == string(model.CanonicalRunsJSON(joinText(b)))
}

func joinText(runs []model.Run) []model.Run {
	out := make([]model.Run, 0, len(runs))
	for _, r := range runs {
		switch {
		case r.Text != nil:
			if n := len(out); n > 0 && out[n-1].Text != nil {
				prev, next := *out[n-1].Text, *r.Text
				prev.Text, next.Text = "", ""
				if prev == next {
					joined := *out[n-1].Text
					joined.Text += r.Text.Text
					out[n-1] = model.Run{Text: &joined}
					continue
				}
			}
			out = append(out, r)
		case r.Plural != nil:
			forms := make(map[model.PluralForm][]model.Run, len(r.Plural.Forms))
			for form, fr := range r.Plural.Forms {
				forms[form] = joinText(fr)
			}
			out = append(out, model.Run{Plural: &model.PluralRun{Pivot: r.Plural.Pivot, Forms: forms}})
		case r.Select != nil:
			cases := make(map[string][]model.Run, len(r.Select.Cases))
			for key, cr := range r.Select.Cases {
				cases[key] = joinText(cr)
			}
			out = append(out, model.Run{Select: &model.SelectRun{Pivot: r.Select.Pivot, Cases: cases}})
		default:
			out = append(out, r)
		}
	}
	return out
}

// TextOf returns the flattened plain text of a run sequence using only
// TextRun content, which is the coordinate space detectors and [Redact] share.
// It mirrors model.Block.SourceText for a single run slice.
func TextOf(runs []model.Run) string {
	var b strings.Builder
	for _, r := range runs {
		if r.Text != nil {
			b.WriteString(r.Text.Text)
		}
	}
	return b.String()
}

// VisibleText returns the plain text of a run sequence as model.RunsText
// reads it, with each redaction placeholder drawn as its visible token
// (Disp), and the tokens that text holds. A reader that takes text and gives
// text back (a program external-command runs) sees where each value was
// withheld, and [RestoreText] puts the original back wherever the token
// survives in what it returns.
func VisibleText(runs []model.Run) (string, []string) {
	var tokens []string
	text := model.RunsText(showTokens(runs, &tokens))
	// A plural form or select case other than the one RunsText reads holds
	// tokens the text does not.
	var held []string
	for _, tok := range tokens {
		if strings.Contains(text, tok) && !slices.Contains(held, tok) {
			held = append(held, tok)
		}
	}
	return text, held
}

// Tokens returns the visible token of every redaction placeholder in runs,
// in every plural form and select case too, each once.
func Tokens(runs []model.Run) []string {
	var tokens []string
	showTokens(runs, &tokens)
	var out []string
	for _, tok := range tokens {
		if !slices.Contains(out, tok) {
			out = append(out, tok)
		}
	}
	return out
}

// TokenChangeKind names how a text a reader gave back differs from the text
// it read in one redaction placeholder.
type TokenChangeKind string

const (
	// TokenDropped: the output carries the placeholder fewer times than the
	// input held it.
	TokenDropped TokenChangeKind = "dropped"
	// TokenAltered: the output carries a variant of the placeholder that
	// differs from it in letter case only, where the input held it.
	TokenAltered TokenChangeKind = "altered"
	// TokenDuplicated: the output carries the placeholder more times than the
	// input held it.
	TokenDuplicated TokenChangeKind = "duplicated"
	// TokenAdded: the output carries a placeholder of the block that the
	// input did not hold.
	TokenAdded TokenChangeKind = "added"
)

// TokenChange is one redaction placeholder whose occurrences differ between
// the text a reader read and the text it gave back.
type TokenChange struct {
	Kind TokenChangeKind
	// Token is the placeholder's visible token.
	Token string
	// Expected is how many times the input held Token, and Found how many
	// times the output carries it.
	Expected int
	Found    int
	// Variant is the text the output carries in Token's place, for
	// TokenAltered.
	Variant string
}

// CompareTokens compares the redaction placeholders of in, the text a reader
// was given, with those of out, the text it gave back. The tokens argument
// holds the visible tokens of in (VisibleText). The known argument holds the
// tokens of every placeholder the block holds, on any side and in any form,
// so CompareTokens also reports an output that carries a placeholder the
// input did not hold.
//
// Unredact restores each value by its token. A dropped or altered token loses
// the value, a duplicated one repeats it, and an added one puts a value where
// the input had none. The changes come in the order of tokens, then of known.
func CompareTokens(in, out string, tokens, known []string) []TokenChange {
	all := make([]string, 0, len(tokens)+len(known))
	for _, tok := range append(slices.Clone(tokens), known...) {
		if tok != "" && !slices.Contains(all, tok) {
			all = append(all, tok)
		}
	}
	if len(all) == 0 {
		return nil
	}
	held, carried := countTokens(in, all), countTokens(out, all)
	var changes []TokenChange
	for _, tok := range all {
		expected, found := held[tok], carried[tok]
		switch {
		case expected == found:
		case found == 0 && expected > 0:
			if variant := foldVariant(out, tok, all); variant != "" {
				changes = append(changes, TokenChange{Kind: TokenAltered, Token: tok, Expected: expected, Variant: variant})
				continue
			}
			changes = append(changes, TokenChange{Kind: TokenDropped, Token: tok, Expected: expected})
		case found < expected:
			changes = append(changes, TokenChange{Kind: TokenDropped, Token: tok, Expected: expected, Found: found})
		case expected == 0:
			changes = append(changes, TokenChange{Kind: TokenAdded, Token: tok, Found: found})
		default:
			changes = append(changes, TokenChange{Kind: TokenDuplicated, Token: tok, Expected: expected, Found: found})
		}
	}
	return changes
}

// countTokens counts the occurrences of each token in text, reading it left
// to right as RestorePlan does: at each position the longest token wins, so
// "[REDACTED:Person]#1" is not counted inside "[REDACTED:Person]#10".
func countTokens(text string, tokens []string) map[string]int {
	entries := make([]RedactedValue, len(tokens))
	for i, tok := range tokens {
		entries[i] = RedactedValue{Disp: tok, Original: tok}
	}
	counts := map[string]int{}
	for from := 0; from < len(text); {
		_, end, tok, ok := nextTokenMatch(text, from, entries)
		if !ok {
			break
		}
		counts[tok]++
		from = end
	}
	return counts
}

// foldVariant returns the first text in out that equals tok but for letter
// case and is not itself one of tokens, or "" when out carries none.
func foldVariant(out, tok string, tokens []string) string {
	for i := 0; i+len(tok) <= len(out); i++ {
		if !utf8.RuneStart(out[i]) {
			continue
		}
		cand := out[i : i+len(tok)]
		if cand != tok && strings.EqualFold(cand, tok) && !slices.Contains(tokens, cand) {
			return cand
		}
	}
	return ""
}

// showTokens returns runs with each redaction placeholder replaced by a text
// run holding its visible token, in every plural form and select case too,
// and appends each token to tokens. Every other run is kept as it is, so
// model.RunsText reads the result as it reads runs.
func showTokens(runs []model.Run, tokens *[]string) []model.Run {
	out := make([]model.Run, 0, len(runs))
	for _, r := range runs {
		switch {
		case r.Ph != nil && isRedactionPh(r.Ph):
			out = append(out, textRun(r.Ph.Disp))
			*tokens = append(*tokens, r.Ph.Disp)
		case r.Plural != nil:
			forms := make(map[model.PluralForm][]model.Run, len(r.Plural.Forms))
			for form, fr := range r.Plural.Forms {
				forms[form] = showTokens(fr, tokens)
			}
			out = append(out, model.Run{Plural: &model.PluralRun{Pivot: r.Plural.Pivot, Forms: forms}})
		case r.Select != nil:
			cases := make(map[string][]model.Run, len(r.Select.Cases))
			for key, cr := range r.Select.Cases {
				cases[key] = showTokens(cr, tokens)
			}
			out = append(out, model.Run{Select: &model.SelectRun{Pivot: r.Select.Pivot, Cases: cases}})
		default:
			out = append(out, r)
		}
	}
	return out
}

func isRedactionPh(ph *model.PlaceholderRun) bool {
	_, ok := CategoryOf(ph.Type)
	return ok && ph.Disp != ""
}

func textRun(s string) model.Run {
	return model.Run{Text: &model.TextRun{Text: s}}
}

// redactionRun builds a protected placeholder for a redacted span. The
// original text is deliberately absent: Data and Equiv carry only the
// visible stand-in, and the constraints forbid deletion or duplication so a
// translator (human or model) keeps it intact.
func redactionRun(token, category, disp string) model.Run {
	return model.Run{Ph: &model.PlaceholderRun{
		ID:    token,
		Type:  PlaceholderType(category),
		Data:  disp,
		Equiv: disp,
		Disp:  disp,
		Constraints: &model.RunConstraints{
			Deletable:   false,
			Cloneable:   false,
			Reorderable: true,
		},
	}}
}

// renderPlaceholder expands the template's {category} (title-cased) and {n}
// (occurrence number) slots.
func renderPlaceholder(tmpl, category string, n int) string {
	out := strings.ReplaceAll(tmpl, "{category}", titleCase(category))
	out = strings.ReplaceAll(out, "{n}", strconv.Itoa(n))
	return out
}

func titleCase(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}
