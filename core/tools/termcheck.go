package tools

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/terms"
)

// Terminology check property keys.
const (
	PropTermCheckPassed = "term-check-passed"
	PropTermCheckErrors = "term-check-errors"
	// PropTermCheckWarnings carries the violations that do not fail the check:
	// rules marked advisory, which say a reader should look rather than that
	// the content is wrong. Separate from the errors property so a gate can
	// report both while failing on one.
	PropTermCheckWarnings = "term-check-warnings"
)

// TermCheckConfig holds configuration for the terminology check tool.
//
// TermRules is the same type the voice profile writes its vocabulary with, and
// it reads the same way: when the text contains Term, it should say Replacement
// instead. What differs is only WHICH text — TargetLocale says the replacement
// is required in the translation rather than in the same language, so one rule
// shape serves a monolingual style rule and a cross-language terminology
// requirement.
type TermCheckConfig struct {
	TermRules []profile.TermRule `json:"term_rules,omitempty"    schema:"-"`
	// SourceLocale is the language the source is written in. An English source
	// finds a term with its regular inflections; any other finds a term as a
	// whole word under its text and declared forms.
	SourceLocale  model.LocaleID `json:"source_locale,omitempty"  schema:"-"`
	TargetLocale  model.LocaleID `json:"target_locale,omitempty"  schema:"-"`
	CaseSensitive bool           `json:"case_sensitive,omitempty" schema:"title=Case Sensitive,description=Whether term matching is case-sensitive"`

	// Indexes finds the rules that can apply to a text. Set the same one in every
	// config of a run. Without it the check looks for the term of every rule, which
	// is the cheaper way for a few texts. The findings are the same.
	Indexes *TermRuleIndexes `json:"-" schema:"-"`
}

// casedFor reports whether a bilingual rule matches in its own casing: when
// the tool or the rule says so. The replacement is written in the target
// language, so its capitalisation says nothing about how the source term is
// written, and TermRule.MatchesCase's default does not apply here.
func casedFor(cfg *TermCheckConfig, rule profile.TermRule) bool {
	return cfg.CaseSensitive || (rule.CaseSensitive != nil && *rule.CaseSensitive)
}

// ToolName returns the tool name this config applies to.
func (c *TermCheckConfig) ToolName() string { return "term-check" }

// Reset restores default values.
func (c *TermCheckConfig) Reset() {
	c.TermRules = nil
	c.SourceLocale = ""
	c.TargetLocale = ""
	c.CaseSensitive = false
}

// Validate checks configuration validity.
func (c *TermCheckConfig) Validate() error {
	if c.TargetLocale.IsEmpty() {
		return errors.New("term-check: TargetLocale is required")
	}
	for i, rule := range c.TermRules {
		if rule.Term == "" {
			return fmt.Errorf("term-check: term rule %d has no term", i)
		}
		if rule.Replacement == "" && !rule.DoNotTranslate {
			return fmt.Errorf("term-check: term rule %d (%q) has no replacement: a rule here needs both the term and its replacement", i, rule.Term)
		}
	}
	return nil
}

// NewTermCheckFromConfig creates a term-check tool from a config map.
func NewTermCheckFromConfig(config map[string]any, targetLang string) (tool.Tool, error) {
	var cfg TermCheckConfig
	if err := schema.ApplyConfig(config, &cfg); err != nil {
		return nil, fmt.Errorf("term-check config: %w", err)
	}
	if targetLang != "" {
		cfg.TargetLocale = model.LocaleID(targetLang)
	}
	return NewTermCheckTool(&cfg), nil
}

// NewTermCheckTool creates a tool that holds a translation to the renderings
// its term rules require.
//
// A rule is demanded when the source uses its term. The source is read as terms
// are matched (check.TermText), so a placeholder's name, inline code, a quoted
// kapi command and a flag name do not use a term. A do-not-translate rule reads
// the source with only its placeholders overwritten, so a term inside a command
// still has to be kept. The target is read with its
// placeholders overwritten (check.PlaceholderText), so a placeholder's name
// does not satisfy a rule and a rendering the target writes anywhere else does.
// The source is matched per word: an English source
// finds a term with its regular inflections unless the rule declares forms of
// its own, and any other source finds the term and its declared forms as whole
// words. Where the terms of two rules cover the same words, only the longer is
// demanded. A demanded rule is satisfied when the target contains its
// replacement, an accepted rendering, or a declared form of either. The target
// is matched by containment, so a compound or a derivation that contains a
// rendering satisfies the rule as well. A do-not-translate rule names no
// replacement: it is satisfied when the target keeps the term verbatim, as the
// term, a declared form or the source's own occurrence, in that casing.
func NewTermCheckTool(cfg *TermCheckConfig) *tool.BaseTool {
	if cfg.Indexes == nil {
		cfg.Indexes = &TermRuleIndexes{}
	}
	t := &tool.BaseTool{
		ToolName:        "term-check",
		ToolDescription: "Verifies terminology usage in translations against the project's term rules",
		Cfg:             cfg,
	}
	t.Annotate = func(v tool.BlockView) error {
		conf := t.Cfg.(*TermCheckConfig)
		var passed string
		var errs, warns []string
		if v.Translatable() && len(conf.TermRules) > 0 && v.HasTarget(conf.TargetLocale) {
			errs, warns = TermCheckRunViolations(conf, v.SourceRuns(), v.TargetRuns(conf.TargetLocale))
			passed = strconv.FormatBool(len(errs) == 0)
		}
		set := func(key, value string) {
			if v.Property(key) != value {
				v.SetProperty(key, value)
			}
		}
		set(PropTermCheckPassed, passed)
		set(PropTermCheckErrors, strings.Join(errs, "; "))
		set(PropTermCheckWarnings, strings.Join(warns, "; "))

		return nil
	}
	return t
}

// TermCheckViolations is term-check's decision for one source and target
// text: the messages of the demanded rules the target does not satisfy, sorted
// into the violations that fail and those that only warn. A surface that holds
// content to term rules outside a pipeline calls it, so it reports exactly
// what the tool reports.
func TermCheckViolations(cfg *TermCheckConfig, source, target string) (errs, warns []string) {
	return usesViolations(cfg, TermCheckUses(cfg, source, target))
}

// usesViolations sorts the uses the target does not satisfy into the messages
// that fail and those that only warn.
func usesViolations(cfg *TermCheckConfig, uses []TermUse) (errs, warns []string) {
	for _, use := range uses {
		if use.Satisfied {
			continue
		}
		var msg string
		if use.Rule.DoNotTranslate {
			msg = doNotTranslateViolation(use.Rule)
		} else {
			msg = violation(use.Rule, use.Rule.Renderings(), cfg.TargetLocale)
		}
		// A rule fails unless it is marked advisory. Rules resolved from the
		// terms store are established terms and fail.
		if !use.Rule.Advisory {
			errs = append(errs, msg)
		} else {
			warns = append(warns, msg)
		}
	}
	return errs, warns
}

// TermUse is one rule term-check holds a translation to, with where the
// decision found it: the byte ranges of the term in the source, and of each
// rendering (or, for a do-not-translate rule, of the kept term) in the target.
// Satisfied is the verdict, and it is true exactly when Target holds a range.
type TermUse struct {
	// Index is the rule's position in TermCheckConfig.TermRules.
	Index     int
	Rule      profile.TermRule
	Source    [][2]int
	Target    [][2]int
	Satisfied bool
}

// TermCheckUses is term-check's decision for one source and target text,
// rule by rule, with positions. TermCheckViolations reports from it and
// TermCheckOverlays draws from it, so a surface that shows where a term sits
// shows what the check decided.
func TermCheckUses(cfg *TermCheckConfig, source, target string) []TermUse {
	return termUses(cfg, profile.SearchText{Text: source}, profile.SearchText{Text: target})
}

// uses is TermCheckUses for a pair of readings. Both are read in their search
// text (profile.SearchText), where a character reference, a line break and a
// tab are the characters the page shows, so a term beside one is a use of it.
// The ranges index the readings' texts.
func (r termReading) uses(cfg *TermCheckConfig) []TermUse {
	return termUses(cfg, profile.NewSearchText(r.source.Text, r.source.Runs()), profile.NewSearchText(r.target.Text, r.target.Runs()))
}

// termUses is the decision for two search texts, with the ranges of the texts
// they were built from.
func termUses(cfg *TermCheckConfig, source, target profile.SearchText) []TermUse {
	targetText := check.PlaceholderText(target.Text)
	uses := sourceUses(source.Text, cfg)
	out := make([]TermUse, 0, len(uses))
	for _, use := range uses {
		rule := cfg.TermRules[use.index]
		var hits [][2]int
		if rule.DoNotTranslate {
			hits = verbatimSpans(targetText, rule, use.texts)
		} else {
			hits = renderingSpans(targetText, rule.Renderings(), casedFor(cfg, rule))
		}
		out = append(out, TermUse{
			Index: use.index, Rule: rule, Satisfied: len(hits) > 0,
			Source: textSpans(source, use.spans), Target: textSpans(target, hits),
		})
	}
	return out
}

// textSpans maps ranges of a search text to the text it was built from.
func textSpans(s profile.SearchText, spans [][2]int) [][2]int {
	for i, sp := range spans {
		spans[i] = [2]int{s.ToText(sp[0]), s.ToText(sp[1])}
	}
	return spans
}

// termReading pairs a reading of the source with the reading of the
// translation held to it. A translation's form is held to the source's form of
// the same key (its `one` to the source's `one`), and to the source's default
// form when the source has no such form: a Polish `few` renders what English
// says in `other`.
type termReading struct {
	source, target model.FormReading
	// form is the form the pair stands for, empty when neither side holds a
	// plural or select.
	form string
}

// termReadings returns the pairs that together read every form of the
// translation, and every form of the source when the translation holds no
// plural or select of its own.
func termReadings(sourceRuns, targetRuns []model.Run) []termReading {
	sources := model.FormReadings(sourceRuns)
	targets := model.FormReadings(targetRuns)
	if len(targets[0].Choices) == 0 {
		out := make([]termReading, len(sources))
		for i, src := range sources {
			out[i] = termReading{source: src, target: targets[0], form: src.Form()}
		}
		return out
	}
	out := make([]termReading, len(targets))
	for i, target := range targets {
		src := sources[0]
		choice := target.Varied
		if choice == nil && len(target.Choices) == 1 {
			choice = &target.Choices[0]
		}
		if choice != nil {
			src = model.FormReadingFor(sourceRuns, choice.Pivot, choice.Key)
		}
		out[i] = termReading{source: src, target: target, form: target.Form()}
	}
	return out
}

// TermCheckRunViolations is term-check's decision over a source's and a
// translation's runs, form by form. A plural or select holds one sequence per
// form, and the flat text holds only one of them, so each form of the
// translation is checked against the matching form of the source
// (termReadings), and a violation in one form names it. For content with no
// plural or select it reports exactly what TermCheckViolations reports over the
// texts a page shows.
func TermCheckRunViolations(cfg *TermCheckConfig, sourceRuns, targetRuns []model.Run) (errs, warns []string) {
	seen := map[string]bool{}
	add := func(list *[]string, msgs []string, form string) {
		for _, m := range msgs {
			if form != "" {
				m += " (in the " + form + " form)"
			}
			if !seen[m] {
				seen[m] = true
				*list = append(*list, m)
			}
		}
	}
	for _, r := range termReadings(sourceRuns, targetRuns) {
		e, w := usesViolations(cfg, r.uses(cfg))
		add(&errs, e, r.form)
		add(&warns, w, r.form)
	}
	return errs, warns
}

// TermCheckRunMissed returns the demanded rules that some form of the
// translation does not satisfy, in TermRules order, each once. Advisory rules
// are left out, so the result is the rules behind TermCheckRunViolations'
// errs. A surface that groups failures by rule reads it.
func TermCheckRunMissed(cfg *TermCheckConfig, sourceRuns, targetRuns []model.Run) []profile.TermRule {
	missed := make([]bool, len(cfg.TermRules))
	for _, r := range termReadings(sourceRuns, targetRuns) {
		for _, use := range r.uses(cfg) {
			if !use.Satisfied && !use.Rule.Advisory {
				missed[use.Index] = true
			}
		}
	}
	var out []profile.TermRule
	for i, rule := range cfg.TermRules {
		if missed[i] {
			out = append(out, rule)
		}
	}
	return out
}

// TermCheckOverlays draws term-check's decision as term overlays: one over
// the source runs, a span for each place the source uses a demanded term, and
// one over the translation in cfg.TargetLocale, a span for each rendering the
// target holds. Each form of a plural or select is checked (termReadings), and
// a span inside a form is anchored to that form. The spans of one rule share
// an id ("term-check:<n>", n its index in TermRules), and each carries the rule
// as a TermAnnotation and, in its props, the verdict ("satisfied", false when
// any form misses the term), the forms that miss it ("missing_forms", comma
// separated, when the content has forms), the source term ("term"), the
// rendering it requires ("replacement") and the concept ("concept_id"), so a
// reader of the wire form, which keeps props, can pair a source term with its
// rendering, tell a missing one, and open the concept. It returns nil when the
// source uses no demanded term.
func TermCheckOverlays(cfg *TermCheckConfig, sourceRuns, targetRuns []model.Run) []model.Overlay {
	return TermCheckOverlaysBeside(cfg, sourceRuns, targetRuns, nil)
}

// TermCheckOverlaysBeside is TermCheckOverlays for a translation that contains
// words to avoid, which AvoidedWords found. The longest recorded term applies,
// as in every lookup of terms: a rendering inside a word to avoid ("panier" in
// "panier d'achat") is no use of the rendering and gets no span. A term the
// translation renders in no other place is not satisfied, and its spans have the
// prop "avoided". The finding there is the one on the word to avoid, so the
// term is no second finding.
func TermCheckOverlaysBeside(cfg *TermCheckConfig, sourceRuns, targetRuns []model.Run, avoided []check.Finding) []model.Overlay {
	type ruleSpans struct {
		rule        profile.TermRule
		src, tgt    []model.Anchor
		seen        map[string]bool
		missing     []string
		unsatisfied bool
		avoided     bool
	}
	inAvoided := func(a model.Anchor) bool {
		return slices.ContainsFunc(avoided, func(f check.Finding) bool { return anchorCovers(f.Position, a) })
	}
	byRule := map[int]*ruleSpans{}
	var order []int
	add := func(rs *ruleSpans, list *[]model.Anchor, a model.Anchor) {
		key := fmt.Sprintf("%p:%+v", list, a)
		if !rs.seen[key] {
			rs.seen[key] = true
			*list = append(*list, a)
		}
	}
	for _, r := range termReadings(sourceRuns, targetRuns) {
		for _, use := range r.uses(cfg) {
			rs, ok := byRule[use.Index]
			if !ok {
				rs = &ruleSpans{rule: use.Rule, seen: map[string]bool{}}
				byRule[use.Index] = rs
				order = append(order, use.Index)
			}
			for _, h := range use.Source {
				add(rs, &rs.src, r.source.Anchor(h[0], h[1]))
			}
			covered := 0
			for _, h := range use.Target {
				a := r.target.Anchor(h[0], h[1])
				if inAvoided(a) {
					covered++
					continue
				}
				add(rs, &rs.tgt, a)
			}
			onlyAvoided := covered > 0 && covered == len(use.Target)
			rs.avoided = rs.avoided || onlyAvoided
			rs.unsatisfied = rs.unsatisfied || !use.Satisfied
			if !use.Satisfied || onlyAvoided {
				if r.form != "" && !slices.Contains(rs.missing, r.form) {
					rs.missing = append(rs.missing, r.form)
				}
			}
		}
	}
	if len(order) == 0 {
		return nil
	}
	slices.Sort(order)
	src := model.Overlay{Type: model.OverlayTerm}
	tgt := model.Overlay{Type: model.OverlayTerm, Edition: model.Variant(cfg.TargetLocale)}
	for _, idx := range order {
		rs := byRule[idx]
		id := fmt.Sprintf("term-check:%d", idx)
		ann := termAnnotation(rs.rule, cfg.TargetLocale)
		props := map[string]string{"satisfied": strconv.FormatBool(!rs.unsatisfied && !rs.avoided), "term": rs.rule.Term}
		if rs.avoided && !rs.unsatisfied {
			props["avoided"] = "true"
		}
		if len(rs.missing) > 0 {
			props["missing_forms"] = strings.Join(rs.missing, ",")
		}
		if rs.rule.ConceptID != "" {
			props["concept_id"] = rs.rule.ConceptID
		}
		if rs.rule.Replacement != "" {
			props["replacement"] = rs.rule.Replacement
		}
		if rs.rule.Advisory {
			props["advisory"] = "true"
		}
		if rs.rule.DoNotTranslate {
			props["do_not_translate"] = "true"
		}
		for _, a := range rs.src {
			src.Spans = append(src.Spans, model.Span{ID: id, Range: a, Props: props, Value: ann})
		}
		for _, a := range rs.tgt {
			tgt.Spans = append(tgt.Spans, model.Span{ID: id, Range: a, Props: props, Value: ann})
		}
	}
	out := []model.Overlay{src}
	if len(tgt.Spans) > 0 {
		out = append(out, tgt)
	}
	return out
}

// anchorCovers reports whether outer, a range over the same runs as inner,
// covers all of it.
func anchorCovers(outer, inner model.Anchor) bool {
	if outer.Kind != model.AnchorRange || inner.Kind != model.AnchorRange || outer.IsEmpty() || !slices.Equal(outer.Path, inner.Path) {
		return false
	}
	before := func(a, b model.RunPos) bool { return a.Run < b.Run || a.Run == b.Run && a.Offset <= b.Offset }
	return before(outer.Start, inner.Start) && before(inner.End, outer.End)
}

// termAnnotation is a rule as a term annotation: the source term, its concept,
// and the renderings that satisfy it in target. A do-not-translate rule's
// rendering is the term itself.
func termAnnotation(rule profile.TermRule, target model.LocaleID) *model.TermAnnotation {
	ann := &model.TermAnnotation{SourceTerm: rule.Term, ConceptID: rule.ConceptID, Score: 1}
	if rule.DoNotTranslate {
		ann.TargetTerms = []model.TermRef{{Text: rule.Term, Locale: target}}
		return ann
	}
	for i, r := range rule.Renderings() {
		ref := model.TermRef{Text: r.Text, Locale: target}
		if i == 0 {
			ref.Status = model.TermPreferred
		}
		ann.TargetTerms = append(ann.TargetTerms, ref)
	}
	return ann
}

// sourceUse is a rule the source uses, with the text of each place it does.
type sourceUse struct {
	index int
	texts []string
	spans [][2]int
}

// sourceUses returns, in rule order, every rule the target is held to whose
// term the source uses: a rule that names a replacement, and a do-not-translate
// rule.
//
// A rule that names a replacement reads the source as terms are matched
// (check.TermText), so a command the target keeps as written demands no
// rendering. A do-not-translate rule reads it with only its placeholders
// overwritten (check.PlaceholderText): a target that keeps the command keeps
// the term inside it, and one that drops the command has dropped the term.
//
// Every rule that names a term takes part in the longest-declared-match rule,
// because each is a declaration about which words belong to which term. Both
// readings keep every offset, so their spans compare.
//
// With an index of the rules (TermRuleIndexes), only the terms that can occur in
// the source are looked for. The result is the same.
func sourceUses(source string, conf *TermCheckConfig) []sourceUse {
	prose := check.PrepareText(check.TermText(source))
	var kept *check.PreparedText
	if slices.ContainsFunc(conf.TermRules, func(r profile.TermRule) bool { return r.DoNotTranslate }) {
		kept = check.PrepareText(check.PlaceholderText(source))
	}
	english := englishSource(conf)
	var spans []check.DeclaredSpan
	for _, i := range conf.Indexes.possible(conf, prose, kept) {
		rule := conf.TermRules[i]
		if strings.TrimSpace(rule.Term) == "" {
			continue
		}
		p := prose
		if rule.DoNotTranslate {
			p = kept
		}
		cased := casedFor(conf, rule)
		var hits [][2]int
		if english && len(rule.Forms) == 0 {
			hits = check.FindEnglishInflectionsIn(p, rule.Term, cased)
		} else {
			hits = check.FindTermFormsIn(p, rule.AllForms(), cased)
		}
		for _, h := range hits {
			spans = append(spans, check.DeclaredSpan{Start: h[0], End: h[1], Index: i})
		}
	}

	uses := map[int]*sourceUse{}
	var order []int
	for _, s := range check.KeepLongestDeclared(spans) {
		rule := conf.TermRules[s.Index]
		if rule.Replacement == "" && !rule.DoNotTranslate {
			continue
		}
		use, ok := uses[s.Index]
		if !ok {
			use = &sourceUse{index: s.Index}
			uses[s.Index] = use
			order = append(order, s.Index)
		}
		use.texts = append(use.texts, source[s.Start:s.End])
		use.spans = append(use.spans, [2]int{s.Start, s.End})
	}
	slices.Sort(order)
	out := make([]sourceUse, 0, len(order))
	for _, i := range order {
		out = append(out, *uses[i])
	}
	return out
}

// keptVerbatim reports whether target keeps a do-not-translate term as written:
// the term or a declared form in its own casing, or the source's own occurrence
// of it, so a term the source capitalises at the start of a sentence is kept
// when the target capitalises it the same way.
func keptVerbatim(target string, rule profile.TermRule, occurrences []string) bool {
	return len(verbatimSpans(target, rule, occurrences)) > 0
}

// verbatimSpans returns the byte ranges where target keeps a do-not-translate
// term as keptVerbatim reads it.
func verbatimSpans(target string, rule profile.TermRule, occurrences []string) [][2]int {
	var hits [][2]int
	for _, s := range append(rule.AllForms(), occurrences...) {
		hits = append(hits, check.FindContained(target, s, true)...)
	}
	return outermostSpans(hits)
}

// doNotTranslateViolation words a do-not-translate rule the target does not
// keep. It never contains "; ", which separates findings.
func doNotTranslateViolation(rule profile.TermRule) string {
	msg := fmt.Sprintf("do-not-translate term %q found in source but missing verbatim in target", rule.Term)
	if rule.ConceptID != "" {
		msg += " (concept " + rule.ConceptID + ")"
	}
	return msg
}

// rendered reports whether target contains one of the renderings or a declared
// form of one.
func rendered(target string, renderings []profile.Rendering, caseSensitive bool) bool {
	return len(renderingSpans(target, renderings, caseSensitive)) > 0
}

// renderingSpans returns the byte ranges where target contains one of the
// renderings or a declared form of one. The match is containment, as rendered
// decides it, so a compound holding a rendering is a range.
func renderingSpans(target string, renderings []profile.Rendering, caseSensitive bool) [][2]int {
	var hits [][2]int
	for _, r := range renderings {
		hits = append(hits, check.FindContained(target, r.Text, caseSensitive)...)
		for _, f := range r.Forms {
			hits = append(hits, check.FindContained(target, f, caseSensitive)...)
		}
	}
	return outermostSpans(hits)
}

// violation words a demanded rule the target does not satisfy. It opens the way
// every term-check finding has, and adds what a reviewer needs to tell a
// missing form from a different word: the concept, the other renderings the
// rule accepts, and whether the target language needs forms that the rule
// does not declare. It never contains "; ", which separates findings.
func violation(rule profile.TermRule, renderings []profile.Rendering, target model.LocaleID) string {
	msg := fmt.Sprintf("term %q found in source but required translation %q missing in target", rule.Term, rule.Replacement)
	var notes []string
	if rule.ConceptID != "" {
		notes = append(notes, "concept "+rule.ConceptID)
	}
	if len(renderings) > 1 {
		accepted := make([]string, 0, len(renderings)-1)
		for _, r := range renderings[1:] {
			accepted = append(accepted, fmt.Sprintf("%q", r.Text))
		}
		notes = append(notes, "also accepted: "+strings.Join(accepted, ", "))
	}
	if !declaresForms(renderings) && terms.LanguageInflects(target) {
		notes = append(notes, "no forms declared in "+terms.BaseLanguage(target))
	}
	if len(notes) == 0 {
		return msg
	}
	return msg + " (" + strings.Join(notes, ", ") + ")"
}

func declaresForms(renderings []profile.Rendering) bool {
	for _, r := range renderings {
		if len(r.Forms) > 0 {
			return true
		}
	}
	return false
}

// outermostSpans sorts ranges by position and drops any range that lies
// inside one already kept, so a declared form and its rendering covering the
// same word are one range.
func outermostSpans(hits [][2]int) [][2]int {
	slices.SortFunc(hits, func(a, b [2]int) int {
		if a[0] != b[0] {
			return a[0] - b[0]
		}
		return b[1] - a[1]
	})
	var out [][2]int
	for _, h := range hits {
		if n := len(out); n > 0 && h[1] <= out[n-1][1] {
			continue
		}
		out = append(out, h)
	}
	return out
}

// TermCheckMatching describes how term-check matches under cfg, for the verdict
// to record per target language.
func TermCheckMatching(cfg *TermCheckConfig) check.TermMatching {
	m := check.TermMatching{
		Locale: string(cfg.TargetLocale),
		Source: check.TermSourceWholeWord,
		Target: check.TermTargetContainment,
	}
	if terms.BaseLanguage(cfg.SourceLocale) == "en" {
		m.Source = check.TermSourceEnglishInflection
	}
	for _, r := range cfg.TermRules {
		if r.Replacement == "" && !r.DoNotTranslate {
			continue
		}
		m.Rules++
		if declaresForms(r.Renderings()) {
			m.RulesWithForms++
		}
	}
	if m.RulesWithForms > 0 {
		m.Target = check.TermTargetContainmentForms
	}
	return m
}

// TermCheckCanaries is the known-bad input the term-check tool must flag under
// cfg. For the first rule that names a required translation: a block whose
// target lacks every rendering of the rule, and a block whose target holds a
// word that opens like the replacement and ends differently. The second is the
// shape of "Kaiplan" for "kaiplass", and fails a checker that matches a
// rendering by its opening characters. For the first do-not-translate rule: a
// block whose target does not keep the term. With neither kind of rule there is
// nothing to catch, and uncheckable says so.
func TermCheckCanaries(cfg *TermCheckConfig) ([]check.Canary, string) {
	var canaries []check.Canary
	replacement, doNotTranslate := false, false
	for _, rule := range cfg.TermRules {
		if strings.TrimSpace(rule.Term) == "" {
			continue
		}
		switch {
		case rule.DoNotTranslate && !doNotTranslate:
			doNotTranslate = true
			canaries = append(canaries, doNotTranslateCanary(cfg, rule))
		case !rule.DoNotTranslate && rule.Replacement != "" && !replacement:
			replacement = true
			canaries = append(canaries, replacementCanaries(cfg, rule)...)
		}
	}
	if len(canaries) == 0 {
		return nil, "no term rule has a required translation or a do-not-translate term"
	}
	return canaries, ""
}

// replacementCanaries is the known-bad input for a rule that names a required
// translation.
func replacementCanaries(cfg *TermCheckConfig, rule profile.TermRule) []check.Canary {
	renderings := rule.Renderings()
	cased := casedFor(cfg, rule)

	absent := "0"
	if rendered(absent, renderings, cased) {
		absent = "1"
	}
	deleted := check.CanaryBlock(rule.Term)
	deleted.SetTargetText(cfg.TargetLocale, absent)
	canaries := []check.Canary{{Name: fmt.Sprintf("term %q without %q", rule.Term, rule.Replacement), Block: deleted}}

	if clipped := check.ClipWord(rule.Replacement); clipped != "" && !rendered(clipped, renderings, cased) {
		b := check.CanaryBlock(rule.Term)
		b.SetTargetText(cfg.TargetLocale, clipped)
		canaries = append(canaries, check.Canary{
			Name:  fmt.Sprintf("term %q with %q in place of %q", rule.Term, clipped, rule.Replacement),
			Block: b,
		})
	}
	return canaries
}

// doNotTranslateCanary is the known-bad input for a do-not-translate rule: a
// block whose target does not keep the term.
func doNotTranslateCanary(cfg *TermCheckConfig, rule profile.TermRule) check.Canary {
	absent := "0"
	if keptVerbatim(absent, rule, nil) {
		absent = "1"
	}
	b := check.CanaryBlock(rule.Term)
	b.SetTargetText(cfg.TargetLocale, absent)
	return check.Canary{Name: fmt.Sprintf("do-not-translate term %q not kept", rule.Term), Block: b}
}
