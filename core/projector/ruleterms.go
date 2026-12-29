package projector

import (
	"bytes"
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A term rule that a person keeps is in force through the project's terms:
// every check and every draft reads them, and none reads the ledger. The two
// functions here say what a rule changes in the terms, for a checkout and for a
// server alike, so both write the same concept for the same rule.

// WithRule is the change of a project's terms that puts the term rule r in
// force: each word it avoids with what to write instead, or the word to write
// when it avoids none, in the rule's language and at the point and in the time
// it holds. concepts are the terms the project has, which stay as they are, and
// language is the one the project is written in, for a rule that names none.
//
// moved says that the rule held at another point before, so the concept it is
// in moves with it. The change is empty when the terms say all of it already,
// and for a record that states no term rule. The forms of a word that a person
// accepted with the rule (TermRule.WordForms) go to that word's term, with the
// matching forms of the word to write on its own. A form that differs from the word
// to write only in case is no part of it: the terms fold case, and a check
// enforces that form from the ledger (contextop.SplitForms).
func WithRule(concepts []termtypes.Concept, r contextop.Record, language model.LocaleID, moved bool) TermsChange {
	rule, ok := r.Subject.Rule()
	if !ok {
		return TermsChange{}
	}
	concepts = cloneConcepts(concepts)
	status, replacement := r.Subject.TermStatus(), rule.Replacement
	if len(rule.AllForms()) == 0 {
		replacement = ""
	}
	profile, coordinates := rulePoint(r)
	locale := cmp.Or(r.Subject.Language(), language)
	written := map[int]bool{}
	var order []int
	write := func(i int) {
		if !written[i] {
			written[i] = true
			order = append(order, i)
		}
	}
	for _, form := range ruleForms(rule) {
		var changed []int
		concepts, changed = terms.Place(concepts, terms.Placement{
			Text:        form,
			Locale:      locale,
			Status:      status,
			Replacement: replacement,
			Advisory:    rule.Advisory && status != model.TermDeprecated,
			TextScope:   rule.Scope,
			Competitor:  rule.Competitor,
			Profile:     profile,
			Coordinates: coordinates,
			Move:        moved,
			AllProfiles: r.Scope.AllProfiles,
			Validity:    ruleValidity(r.Scope),
		})
		for _, i := range changed {
			write(i)
		}
	}
	if len(rule.AllForms()) > 0 {
		for _, word := range ruleForms(rule) {
			forms, counterparts := acceptedForms(rule, word)
			if at, changed := terms.AddForms(concepts, word, locale, forms, rule.Exact); changed {
				write(at)
			}
			if at, changed := terms.AddForms(concepts, replacement, locale, counterparts, false); changed {
				write(at)
			}
		}
	}
	var out TermsChange
	for _, i := range order {
		out.PutConcepts = append(out.PutConcepts, concepts[i])
	}
	return out
}

// WithoutRule is the change of a project's terms that takes the term rule r out
// of force. The words go and their concepts stay, because a word kept into a
// concept leaves the other terms of it where they are. A concept with nothing
// left goes with its last word. The languages are those the rule's words are
// looked for in, when the rule names none.
//
// A word that somebody has since given the opposite standing stays: the terms
// say what that person decided, and no longer what the rule says.
func WithoutRule(concepts []termtypes.Concept, r contextop.Record, languages ...model.LocaleID) TermsChange {
	rule, ok := r.Subject.Rule()
	if !ok {
		return TermsChange{}
	}
	if named := r.Subject.Language(); named != "" {
		languages = []model.LocaleID{named}
	}
	concepts = cloneConcepts(concepts)
	changed := map[string]bool{}
	for _, form := range ruleForms(rule) {
		for _, language := range languages {
			language = model.NormalizeLocale(language)
			ci := terms.IndexOfTerm(concepts, form, language)
			if ci < 0 {
				continue
			}
			c := &concepts[ci]
			ti := terms.TermIndex(c, form, language)
			if !opposes(c.Terms[ti], rule) {
				c.Terms = slices.Delete(c.Terms, ti, ti+1)
				changed[c.ID] = true
			}
			break
		}
	}
	var out TermsChange
	for _, c := range concepts {
		switch {
		case !changed[c.ID]:
		case len(c.Terms) == 0:
			out.DeleteConcepts = append(out.DeleteConcepts, c.ID)
		default:
			out.PutConcepts = append(out.PutConcepts, c)
		}
	}
	return out
}

// WordsLeft is the rule was with the words alone that the rule is no longer
// has, for a rule that says something else now. It reports false when none are
// left.
func WordsLeft(was, is contextop.Record) (contextop.Record, bool) {
	before, ok := was.Subject.Rule()
	if !ok {
		return contextop.Record{}, false
	}
	forms := ruleForms(before)
	if now, ok := is.Subject.Rule(); ok && was.Subject.Language() == is.Subject.Language() {
		kept := ruleForms(now)
		forms = slices.DeleteFunc(forms, func(form string) bool {
			return slices.ContainsFunc(kept, func(k string) bool { return strings.EqualFold(k, form) })
		})
	}
	if len(forms) == 0 {
		return contextop.Record{}, false
	}
	if len(before.AllForms()) == 0 {
		return was, true
	}
	before.Term, before.Forms = forms[0], forms[1:]
	was.Subject.Term = &before
	return was, true
}

// SharesWords reports whether two term rules are about a word both have.
func SharesWords(a, b contextop.Record) bool {
	left, ok := WordsLeft(a, b)
	if !ok {
		return true
	}
	ra, _ := a.Subject.Rule()
	rl, _ := left.Subject.Rule()
	return len(ruleForms(rl)) < len(ruleForms(ra))
}

// WidenRule returns the rules.write operation of project key that puts the rule
// r in force across the workspace (contextop.Widen), as recorded at at. held are
// the workspace's rules as the log has them (TermsFold.Rules), and writes is
// false when they hold the rule as it is.
func WidenRule(ctx context.Context, key workspace.ProjectKey, at time.Time, origin Origin, held map[string]workspace.Rule, r contextop.Record) (op workspace.Op, writes bool, err error) {
	var write rulesStep
	if err := contextop.Widen(ctx, &write, r); err != nil {
		return workspace.Op{}, false, err
	}
	for _, rule := range write.step.WidenRules {
		if have, ok := held[rule.ID]; !ok || !bytes.Equal(have.Payload, rule.Payload) {
			op, err = encodeOp(key, KindRules, at.UTC(), origin, write.step)
			return op, true, err
		}
	}
	return workspace.Op{}, false, nil
}

// NarrowRule returns the rules.write operation of project key that takes the
// rule r back out of force across the workspace (contextop.Narrow). writes is
// false when held does not have it.
func NarrowRule(ctx context.Context, key workspace.ProjectKey, at time.Time, origin Origin, held map[string]workspace.Rule, r contextop.Record) (op workspace.Op, writes bool, err error) {
	var write rulesStep
	if err := contextop.Narrow(ctx, &write, r.Project, r.ID); err != nil {
		return workspace.Op{}, false, err
	}
	for _, id := range write.step.NarrowRules {
		if _, ok := held[id]; ok {
			op, err = encodeOp(key, KindRules, at.UTC(), origin, write.step)
			return op, true, err
		}
	}
	return workspace.Op{}, false, nil
}

// rulesStep collects what a write of the workspace's rules changes.
type rulesStep struct{ step step }

var _ contextop.RuleStore = (*rulesStep)(nil)

// WidenedRules implements contextop.RuleStore. The step reads nothing.
func (*rulesStep) WidenedRules(context.Context, string) ([]workspace.Rule, error) { return nil, nil }

// WidenRule implements contextop.RuleStore.
func (s *rulesStep) WidenRule(_ context.Context, rule workspace.Rule) error {
	s.step.WidenRules = append(s.step.WidenRules, rule)
	return nil
}

// NarrowRule implements contextop.RuleStore.
func (s *rulesStep) NarrowRule(_ context.Context, id string) error {
	s.step.NarrowRules = append(s.step.NarrowRules, id)
	return nil
}

// opposes reports a term whose standing is the opposite of what rule gives its
// words. A rule that names one word and no other says too little to tell: kapi
// 1.4 recorded a word to write that way.
func opposes(t termtypes.Term, rule coreprofile.TermRule) bool {
	avoided := t.Status.Discouraged() || t.CompetitorTerm
	if len(rule.AllForms()) == 0 {
		return avoided
	}
	return !avoided && (rule.Replacement != "" || len(rule.AllForms()) > 1)
}

// acceptedForms are the forms of word that a person accepted with the rule, and
// what to write in their place.
func acceptedForms(rule coreprofile.TermRule, word string) (forms, counterparts []string) {
	for _, f := range rule.WordForms {
		if !strings.EqualFold(f.Word, word) {
			continue
		}
		forms = append(forms, f.Form)
		if f.Replacement != "" {
			counterparts = append(counterparts, f.Replacement)
		}
	}
	return forms, counterparts
}

// ruleForms lists the words a term rule has in the terms: the forms it avoids
// that the terms can hold, or the word to write when it avoids none.
func ruleForms(rule coreprofile.TermRule) []string {
	if len(rule.AllForms()) == 0 {
		if strings.TrimSpace(rule.Replacement) == "" {
			return nil
		}
		return []string{rule.Replacement}
	}
	stored, _ := contextop.SplitForms(rule)
	return stored
}

// rulePoint is the profile and the coordinates a rule's concept holds at.
//
// A rule kept where it was seen holds at that profile and those coordinates.
// Widening past an axis drops it from the coordinates, and widening past the
// product axis, which is the profile's own, drops the profile too. A rule a
// person widened to the project or the workspace holds across the project.
func rulePoint(r contextop.Record) (string, map[string]string) {
	if r.Scope.Level == contextop.LevelWorkspace || r.Scope.AllProfiles {
		return "", nil
	}
	profile := r.Basis.Profile
	if _, ok := r.Scope.Coordinates[project.ProductAxis]; !ok {
		profile = ""
	}
	return profile, r.Scope.Coordinates
}

// ruleValidity is a rule's lifetime as the terms hold it, nil for a rule that
// bounds none.
func ruleValidity(s contextop.Scope) *graph.Validity {
	if !s.Windowed() {
		return nil
	}
	return &graph.Validity{ValidFrom: s.ValidFrom, ValidTo: s.ValidTo}
}

// cloneConcepts copies what a change of the concepts writes to.
func cloneConcepts(concepts []termtypes.Concept) []termtypes.Concept {
	out := slices.Clone(concepts)
	for i := range out {
		out[i].Terms = slices.Clone(out[i].Terms)
		out[i].Properties = maps.Clone(out[i].Properties)
	}
	return out
}
