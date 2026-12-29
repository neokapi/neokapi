package tools

import (
	"slices"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
)

// TermRuleIndexes holds an index for each set of term rules a run checks texts
// against, built the first time a text is checked against the set. The configs of
// a run share one (TermCheckConfig.Indexes), so the same rules are indexed once
// however many files and languages they hold for. The zero value is ready to use,
// by several goroutines at once.
type TermRuleIndexes struct {
	mu    sync.Mutex
	built []*termRuleIndex
}

// possible lists the rules of cfg whose term can occur in a source text, by their
// position and in that order: every rule when x is nil. prose and kept are the
// readings of the text the terms are matched in (sourceUses).
func (x *TermRuleIndexes) possible(cfg *TermCheckConfig, prose, kept *check.PreparedText) []int {
	switch {
	case len(cfg.TermRules) == 0:
		return nil
	case x == nil:
		every := make([]int, len(cfg.TermRules))
		for i := range every {
			every[i] = i
		}
		return every
	default:
		return x.of(cfg).possible(cfg, prose, kept)
	}
}

// of returns the index of cfg's rules. The rules are compared with what each index
// was built from, so a rule that was changed since is indexed again and never
// missed.
func (x *TermRuleIndexes) of(cfg *TermCheckConfig) *termRuleIndex {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, index := range x.built {
		if index.holds(cfg) {
			return index
		}
	}
	index := indexTermRules(cfg)
	x.built = append(x.built, index)
	return index
}

// termRuleIndex finds the rules that can apply to a source text, so the check
// looks for their terms alone. It keeps a copy of what it was built from.
type termRuleIndex struct {
	english bool
	rules   []indexedRule
	forms   *check.FormIndex
}

type indexedRule struct {
	term  string
	forms []string
	exact bool
}

func indexTermRules(cfg *TermCheckConfig) *termRuleIndex {
	x := &termRuleIndex{english: englishSource(cfg), rules: make([]indexedRule, len(cfg.TermRules))}
	for i, rule := range cfg.TermRules {
		x.rules[i] = indexedRule{term: rule.Term, forms: slices.Clone(rule.Forms), exact: rule.Exact}
	}
	x.forms = check.NewFormIndex(func(yield func([]string) bool) {
		for _, rule := range cfg.TermRules {
			if !yield(sourceForms(rule, x.english)) {
				return
			}
		}
	})
	return x
}

// holds reports whether the index was built from the rules cfg has now.
func (x *termRuleIndex) holds(cfg *TermCheckConfig) bool {
	if len(x.rules) != len(cfg.TermRules) || x.english != englishSource(cfg) {
		return false
	}
	for i := range x.rules {
		was, is := &x.rules[i], &cfg.TermRules[i]
		if was.term != is.Term || was.exact != is.Exact || !slices.Equal(was.forms, is.Forms) {
			return false
		}
	}
	return true
}

// possible looks for a do-not-translate rule in kept and for the others in prose.
// kept is nil where there is no such rule.
func (x *termRuleIndex) possible(cfg *TermCheckConfig, prose, kept *check.PreparedText) []int {
	var out []int
	for _, i := range x.forms.Candidates(prose) {
		if !cfg.TermRules[i].DoNotTranslate {
			out = append(out, i)
		}
	}
	if kept == nil {
		return out
	}
	for _, i := range x.forms.Candidates(kept) {
		if cfg.TermRules[i].DoNotTranslate {
			out = append(out, i)
		}
	}
	slices.Sort(out)
	return out
}

func englishSource(cfg *TermCheckConfig) bool { return terms.BaseLanguage(cfg.SourceLocale) == "en" }

// sourceForms are the shapes a rule's term is looked for in a source text: the
// term and its declared forms, and in an English source its regular inflections
// too, unless the rule's list of forms is complete. A rule without a term has
// none.
func sourceForms(rule profile.TermRule, english bool) []string {
	switch {
	case strings.TrimSpace(rule.Term) == "":
		return nil
	case english && !rule.Exact:
		return append(check.EnglishInflections(rule.Term), rule.Forms...)
	default:
		return rule.AllForms()
	}
}
