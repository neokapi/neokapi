package source

import (
	"regexp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/icu"
	"github.com/neokapi/neokapi/core/model"
	coretools "github.com/neokapi/neokapi/core/tools"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// The pull gate. A pull writes a translation from the server into a file a
// build ships, with no person reading it first. So before a translation is
// written, the pull asks whether it carries what its source carries: the
// inline codes and the plural or select it chooses by, the interpolation
// placeholders, the tags, links and template actions, and an ICU message that
// still parses, measured against the source this checkout reads (see
// pull_gate_trust.go for what the gate takes from the server). A translation
// that does not is held: the pull leaves it unwritten, the file keeps what it
// held for the block (its source, in a checkout no earlier pull wrote), and
// the pull reports it with the reason.
//
// A held translation is never an error. The language lags for that one
// string, which is the pending state the loop absorbs, so it does not make a
// pull exit non-zero, --fail-on-unwritten included.
//
// The rules are the ones the build compiles and checks by
// (packages/i18n-react compile, scripts/check-derived-content.mjs), so a
// translation the pull writes is one they accept:
//
//   - A translation may open a plural or select on an argument its flat
//     source holds as a placeholder (the editor's Make plural), and then owes
//     every other code the source holds.
//   - A source plural is held to the forms the translation writes, plus
//     other: Japanese writes other alone, so a code only the source's one
//     form holds is not Japanese's to carry.

// Rules a held translation names, in the report and in --json.
const (
	gateSource       = "source"
	gateStale        = venueconn.HeldStale
	gateRejected     = venueconn.HeldRejected
	gateCodes        = "codes"
	gatePlaceholders = "placeholders"
	gateMarkup       = "markup"
	gateMessage      = "message"
)

// gateHold is why the pull gate holds a translation back.
type gateHold struct {
	Rule   string
	Detail string
}

func (h *gateHold) Error() string { return h.Detail }

// pullGate reports why the translation target of a block whose source is
// source must not be written, or nil when it may.
func pullGate(source, target []model.Run, locale model.LocaleID) *gateHold {
	held := heldSource(source, target)
	if d := codeDelta(held, source, target); d != "" {
		return &gateHold{Rule: gateCodes, Detail: d}
	}
	if d := codeIdentityDelta(source, target); d != "" {
		return &gateHold{Rule: gateCodes, Detail: d}
	}
	srcText, tgtText := model.RunsText(held), model.RunsText(target)
	if problems := coretools.PlaceholderParityProblems(locale, srcText, parityText(source, target)); len(problems) > 0 {
		return &gateHold{Rule: gatePlaceholders, Detail: strings.Join(problems, "; ")}
	}
	if d := markupDelta(model.RenderRunsWithData(held), model.RenderRunsWithData(target)); d != "" {
		return &gateHold{Rule: gateMarkup, Detail: d}
	}
	if d := textMarkupDelta(model.RunsText(source), tgtText); d != "" {
		return &gateHold{Rule: gateMarkup, Detail: d}
	}
	if strings.Contains(srcText, "{") {
		if _, err := icu.Parse(srcText); err == nil {
			if _, err := icu.Parse(tgtText); err != nil {
				return &gateHold{Rule: gateMessage, Detail: "the source is an ICU message and the translation does not parse as one: " + err.Error()}
			}
		}
	}
	return nil
}

// heldSource is the source as a translation is held to it. A translation that
// writes a plural owes what the source says in the forms it writes and in
// other, and nothing a form it does not write says.
func heldSource(source, target []model.Run) []model.Run {
	written := map[string]map[model.PluralForm]bool{}
	walkRuns(target, func(r model.Run) {
		if r.Plural == nil {
			return
		}
		forms := written[r.Plural.Pivot]
		if forms == nil {
			forms = map[model.PluralForm]bool{model.PluralOther: true}
			written[r.Plural.Pivot] = forms
		}
		for f := range r.Plural.Forms {
			forms[f] = true
		}
	})
	if len(written) == 0 {
		return source
	}
	out := model.CloneRuns(source)
	for i := range out {
		p := out[i].Plural
		if p == nil {
			continue
		}
		keep, ok := written[p.Pivot]
		if !ok {
			continue
		}
		for f := range p.Forms {
			if !keep[f] {
				delete(p.Forms, f)
			}
		}
	}
	return out
}

// walkRuns calls fn for each run of runs and of every branch inside them.
func walkRuns(runs []model.Run, fn func(model.Run)) {
	for _, r := range runs {
		fn(r)
		switch {
		case r.Plural != nil:
			for _, f := range sortedForms(r.Plural.Forms) {
				walkRuns(r.Plural.Forms[f], fn)
			}
		case r.Select != nil:
			for _, c := range sortedKeys(r.Select.Cases) {
				walkRuns(r.Select.Cases[c], fn)
			}
		}
	}
}

// codeTokens is what a run sequence carries that a translation must keep: its
// inline codes, counted where they sit outside every branch (frame) and by
// presence inside one (inner), and the pivot of each plural and select.
type codeTokens struct {
	frame  map[string]int
	inner  map[string]bool
	pivots map[string]bool
}

func tokensOf(runs []model.Run) codeTokens {
	t := codeTokens{frame: map[string]int{}, inner: map[string]bool{}, pivots: map[string]bool{}}
	t.collect(runs, false)
	return t
}

func (t codeTokens) collect(runs []model.Run, inner bool) {
	add := func(tok string) {
		if inner {
			t.inner[tok] = true
			return
		}
		t.frame[tok]++
	}
	for _, r := range runs {
		switch {
		case r.Ph != nil:
			add("ph " + r.Ph.ID)
		case r.PcOpen != nil:
			add("open " + r.PcOpen.ID)
		case r.PcClose != nil:
			add("close " + r.PcClose.ID)
		case r.Sub != nil:
			add("sub " + r.Sub.ID)
		case r.Plural != nil:
			t.pivots["plural "+r.Plural.Pivot] = true
			for _, f := range r.Plural.Forms {
				t.collect(f, true)
			}
		case r.Select != nil:
			t.pivots["select "+r.Select.Pivot] = true
			for _, c := range r.Select.Cases {
				t.collect(c, true)
			}
		}
	}
}

func (t codeTokens) has(tok string) bool { return t.frame[tok] > 0 || t.inner[tok] }

// codeDelta names the codes and pivots target lost or invented against held,
// the source held to the forms target writes, or "" when it carries them.
// full is the whole source, which says whether a code is the source's at all.
func codeDelta(held, full, target []model.Run) string {
	src, all, tgt := tokensOf(held), tokensOf(full), tokensOf(target)
	made := madePivots(full, target)
	madeArg := map[string]bool{}
	for _, tok := range made {
		madeArg[tok] = true
	}

	var missing, extra []string
	for _, p := range sortedKeys(src.pivots) {
		if !tgt.pivots[p] {
			missing = append(missing, p)
		}
	}
	for _, p := range sortedKeys(tgt.pivots) {
		if !src.pivots[p] && !all.pivots[p] && !madeArg[p] {
			extra = append(extra, p)
		}
	}
	// A code outside every branch is counted, and one that moved into a
	// branch has not been lost.
	for _, tok := range sortedKeys(src.frame) {
		if tgt.frame[tok] < src.frame[tok] && !tgt.inner[tok] {
			missing = append(missing, tok)
		}
	}
	for _, tok := range sortedKeys(src.inner) {
		if !tgt.has(tok) {
			missing = append(missing, tok)
		}
	}
	for _, tok := range sortedKeys(tgt.frame) {
		if !all.has(tok) {
			extra = append(extra, tok)
		}
	}
	for _, tok := range sortedKeys(tgt.inner) {
		if !all.has(tok) {
			extra = append(extra, tok)
		}
	}
	slices.Sort(extra)
	extra = slices.Compact(extra)
	if len(missing) == 0 && len(extra) == 0 {
		return ""
	}
	var parts []string
	if len(missing) > 0 {
		parts = append(parts, "the translation drops "+strings.Join(missing, ", "))
	}
	if len(extra) > 0 {
		parts = append(parts, "the translation adds "+strings.Join(extra, ", "))
	}
	return strings.Join(parts, "; ")
}

// madePivots are the pivots target opens a plural or select on that a flat
// source holds as a plain placeholder: a placeholder run whose equivalent text
// names the argument, or a braced {arg} in the source's text. Only a flat
// source makes one: a source plural's pivot is owed as it stands.
func madePivots(source, target []model.Run) []string {
	src := tokensOf(source)
	if len(src.pivots) > 0 {
		return nil
	}
	args := map[string]bool{}
	walkRuns(source, func(r model.Run) {
		if r.Ph != nil {
			args[strings.Trim(r.Ph.Equiv, "{}")] = true
		}
	})
	for _, m := range braced.FindAllStringSubmatch(model.RunsText(source), -1) {
		args[m[1]] = true
	}
	var out []string
	for p := range tokensOf(target).pivots {
		_, arg, _ := strings.Cut(p, " ")
		if args[arg] {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// parityText is the text of target the placeholder comparison reads. It is
// model.RunsText, except that a plural or select the target opens on an argument
// the flat source holds as text ({count}) is spelled as the ICU message it
// stands for, {count, plural, one {...} other {...}}, so the comparison reads
// the made picker as carrying the argument, as it reads one the translation
// wrote as text. RunsText reads the other branch alone, which has lost it.
func parityText(source, target []model.Run) string {
	if len(madePivots(source, target)) == 0 {
		return model.RunsText(target)
	}
	textArgs := map[string]bool{}
	for _, m := range braced.FindAllStringSubmatch(model.RunsText(source), -1) {
		textArgs[m[1]] = true
	}
	var b strings.Builder
	writeParityText(&b, target, textArgs)
	return b.String()
}

func writeParityText(b *strings.Builder, runs []model.Run, textArgs map[string]bool) {
	for _, r := range runs {
		switch {
		case r.Plural != nil && textArgs[r.Plural.Pivot]:
			b.WriteString("{" + r.Plural.Pivot + ", plural,")
			for _, f := range sortedForms(r.Plural.Forms) {
				b.WriteString(" " + string(f) + " {")
				writeParityText(b, r.Plural.Forms[f], textArgs)
				b.WriteString("}")
			}
			b.WriteString("}")
		case r.Select != nil && textArgs[r.Select.Pivot]:
			b.WriteString("{" + r.Select.Pivot + ", select,")
			for _, c := range sortedKeys(r.Select.Cases) {
				b.WriteString(" " + c + " {")
				writeParityText(b, r.Select.Cases[c], textArgs)
				b.WriteString("}")
			}
			b.WriteString("}")
		default:
			b.WriteString(model.RunsText([]model.Run{r}))
		}
	}
}

// braced is an interpolation argument in text: {count}.
var braced = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_.-]*)\}`)

// Markup a translation must carry over from its source unchanged: template
// actions ({{.Link}}, which the mailer executes at send time), HTML tags with
// their attribute names and the values of the attributes that point somewhere
// or run something, and URLs. Translatable attribute values (alt, title) may
// differ; their names may not. The same reading as
// scripts/check-derived-content.mjs.
var (
	markupAction  = regexp.MustCompile(`\{\{[^{}]*\}\}`)
	markupTag     = regexp.MustCompile(`<(/?)([A-Za-z][A-Za-z0-9-]*)((?:\s+[^\s=>/]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+))?)*)\s*/?>`)
	markupAttr    = regexp.MustCompile(`([^\s=>/]+)(?:\s*=\s*("[^"]*"|'[^']*'|[^\s>]+))?`)
	locatingAttr  = regexp.MustCompile(`(?i)^(href|src|srcset|action|formaction|xlink:href|style)$|^on`)
	markupLink    = regexp.MustCompile(`(?i)\b(?:https?://|mailto:|tel:)[^\s"'<>)\]]+`)
	trailingPunct = regexp.MustCompile(`[.,;:!?]+$`)
	whitespace    = regexp.MustCompile(`\s+`)
)

func markupTokens(text string) []string {
	var out []string
	for _, m := range markupAction.FindAllString(text, -1) {
		out = append(out, whitespace.ReplaceAllString(m, " "))
	}
	for _, m := range markupTag.FindAllStringSubmatch(text, -1) {
		var kept []string
		for _, a := range markupAttr.FindAllStringSubmatch(m[3], -1) {
			name := strings.ToLower(a[1])
			if locatingAttr.MatchString(name) {
				kept = append(kept, name+"="+strings.Trim(a[2], `"'`))
				continue
			}
			kept = append(kept, name)
		}
		slices.Sort(kept)
		tok := "<" + m[1] + strings.ToLower(m[2])
		if len(kept) > 0 {
			tok += " " + strings.Join(kept, " ")
		}
		out = append(out, tok+">")
	}
	for _, m := range markupLink.FindAllString(text, -1) {
		out = append(out, trailingPunct.ReplaceAllString(m, ""))
	}
	slices.Sort(out)
	return out
}

// markupDelta names the markup target lost or added against source, or "".
// A message with a plural or select repeats markup per branch, so it is
// compared by set.
func markupDelta(source, target string) string {
	want, got := markupTokens(source), markupTokens(target)
	if icuPicker.MatchString(source) || icuPicker.MatchString(target) {
		want, got = slices.Compact(want), slices.Compact(got)
	}
	rest := slices.Clone(got)
	var missing []string
	for _, tok := range want {
		if i := slices.Index(rest, tok); i >= 0 {
			rest = slices.Delete(rest, i, i+1)
			continue
		}
		missing = append(missing, tok)
	}
	if len(missing) == 0 && len(rest) == 0 {
		return ""
	}
	var parts []string
	if len(missing) > 0 {
		parts = append(parts, "the translation drops "+strings.Join(missing, ", "))
	}
	if len(rest) > 0 {
		parts = append(parts, "the translation adds "+strings.Join(rest, ", "))
	}
	return strings.Join(parts, "; ")
}

// icuPicker is an ICU plural, select or selectordinal head in text.
var icuPicker = regexp.MustCompile(`\{\s*[A-Za-z_][A-Za-z0-9_.-]*\s*,\s*(plural|select|selectordinal)\s*[,}]`)

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func sortedForms(m map[model.PluralForm][]model.Run) []model.PluralForm {
	out := make([]model.PluralForm, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
