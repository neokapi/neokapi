package admission

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// What waits for a review is decided on the governed rules it changes (InForce).
// The reviewer is shown more: every term it changes, whatever its standing. An
// approval puts a rule in the place of what somebody decided about the word
// before, and that can be a word they approved or retired, which governs
// nothing.

// standing is what a term of the workspace says, whether or not it governs
// content.
type standing struct {
	termRule
	Note string `json:"note,omitempty"`
	point
}

// addStandings adds the terms of a concept.
func (f InForce) addStandings(c WorkspaceConcept) error {
	return putTerms(f, c, func(t termtypes.Term) (standing, bool) {
		return standing{ruleOf(c, t), t.Note, pointOf(c.Concept)}, true
	})
}

// withStandings is f with every term of w in the place of the governed ones.
func (f InForce) withStandings(w WorkspaceTerms) (InForce, error) {
	out := make(InForce, len(f))
	for k, says := range f {
		if k.Kind != RuleTerm {
			out[k] = says
		}
	}
	for _, c := range w.Concepts {
		if err := out.addStandings(c); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// EarlierRule is one side of a Difference (Before, After) as a change listed it
// before a reviewer was shown every standing of a term: the governed terms
// alone, without their note. A change from then named no point that a rule holds
// at. The point stays in what this returns, so a rule that holds at one is no
// rule that such a change listed, and its reviewer is asked again.
func EarlierRule(kind RuleKind, says string) string {
	var held []governedTerm
	if kind != RuleTerm || json.Unmarshal([]byte(says), &held) != nil {
		return says
	}
	held = slices.DeleteFunc(held, func(t governedTerm) bool {
		return !terms.IsGovernedTerm(termtypes.Term{Text: t.Text, Status: t.Status, CompetitorTerm: t.Competitor})
	})
	if len(held) == 0 {
		return ""
	}
	data, err := json.Marshal(held)
	if err != nil {
		return says
	}
	return string(data)
}

// markStated marks the differences that a ledger rule among them states: a term
// that comes to be exactly as the rule writes it where the project has none of
// its words. Whoever read the rule read those too. A term that had a
// standing before, that goes, or that differs from the rule in anything else
// has to be read by itself. project is the one whose log changes, and language
// the one it is written in.
func markStated(diffs []Difference, project string, language model.LocaleID) error {
	rules := statedTerms{}
	for _, d := range diffs {
		if d.Key.Kind != RuleLedger || d.After == "" {
			continue
		}
		var rule ledgerRule
		if err := json.Unmarshal([]byte(d.After), &rule); err != nil {
			return fmt.Errorf("admission: read the rule %s: %w", d.Key.ID, err)
		}
		if err := rules.add(d.Key.ID, rule, project, language); err != nil {
			return err
		}
	}
	for i, d := range diffs {
		if d.Key.Kind != RuleTerm || d.Before != "" {
			continue
		}
		for _, says := range rules[wordOf(d)] {
			diffs[i].Stated = diffs[i].Stated || says.states(d.After)
		}
	}
	return nil
}

// statedTerms are terms as rules write them, by their word.
type statedTerms map[statedWord][]statedTerm

type statedWord struct{ locale, text string }

func wordOf(d Difference) statedWord { return statedWord{d.Key.Locale, d.Key.Text} }

// add adds the terms that the rule id of a project states, which is written in
// language.
func (s statedTerms) add(id string, rule ledgerRule, project string, language model.LocaleID) error {
	writes := InForce{}
	change := projector.WithRule(nil, contextop.Record{
		ID: id, Subject: rule.Subject, Scope: rule.Scope, Basis: contextop.Basis{Profile: rule.Profile},
	}, language, false)
	for _, c := range change.PutConcepts {
		if err := writes.addStandings(WorkspaceConcept{Concept: c, Projects: []string{project}}); err != nil {
			return err
		}
	}
	for k, says := range writes {
		w := statedWord{k.Locale, k.Text}
		s[w] = append(s[w], statedTerm{says, rule.Subject})
	}
	return nil
}

// mentioned reports that change puts a term with one of the words.
func (s statedTerms) mentioned(change projector.TermsChange) bool {
	return slices.ContainsFunc(change.PutConcepts, func(c termtypes.Concept) bool {
		return slices.ContainsFunc(c.Terms, func(t termtypes.Term) bool {
			id := termtypes.TermIdentity(t)
			_, stated := s[statedWord{id.Locale, id.Text}]
			return stated
		})
	})
}

// bring reports that d gives its word what one of the rules states, whatever
// the word had before and wherever its concept is used.
func (s statedTerms) bring(d Difference) (bool, error) {
	if d.Key.Kind != RuleTerm {
		return false, nil
	}
	read := func(says string) (out []standing, err error) {
		if says == "" {
			return nil, nil
		}
		if err := json.Unmarshal([]byte(says), &out); err != nil {
			return nil, fmt.Errorf("admission: read the term %s: %w", d.Key.Text, err)
		}
		return out, nil
	}
	before, err := read(d.Before)
	if err != nil {
		return false, err
	}
	after, err := read(d.After)
	if err != nil {
		return false, err
	}
	after = slices.DeleteFunc(after, func(t standing) bool {
		return slices.ContainsFunc(before, func(b standing) bool { return sameJSON(b, t) })
	})
	for _, t := range after {
		t.Where = where{}
		if !slices.ContainsFunc(s[wordOf(d)], func(says statedTerm) bool { return says.isOne(t) }) {
			return false, nil
		}
	}
	return len(after) > 0, nil
}

// statedTerm is a term as a rule writes it, in the form an InForce holds it, and
// what the rule is about.
type statedTerm struct {
	rule  string
	about optypes.Subject
}

// states reports that after is the same term. The terms may hold the
// other forms of a word to avoid with it, where the rule writes each as a term:
// a form that the rule names is no difference.
func (s statedTerm) states(after string) bool {
	if after == s.rule {
		return true
	}
	var puts, says []standing
	if json.Unmarshal([]byte(after), &puts) != nil || json.Unmarshal([]byte(s.rule), &says) != nil {
		return false
	}
	return s.same(puts, says)
}

// isOne reports that t, which names no place, is a term that the rule writes.
func (s statedTerm) isOne(t standing) bool {
	var says []standing
	if json.Unmarshal([]byte(s.rule), &says) != nil {
		return false
	}
	return slices.ContainsFunc(says, func(rule standing) bool {
		rule.Where = where{}
		return sameJSON(t, rule) || s.same([]standing{t}, []standing{rule})
	})
}

func (s statedTerm) same(puts, says []standing) bool {
	rule, _ := s.about.Rule()
	named := rule.Wordings()
	if len(named) == 0 {
		return false
	}
	for i, t := range puts {
		unnamed := func(form string) bool {
			return !slices.ContainsFunc(named, func(n string) bool { return strings.EqualFold(n, form) })
		}
		if (t.Status.Discouraged() || t.Competitor) && !slices.ContainsFunc(t.Forms, unnamed) {
			puts[i].Forms = nil
		}
	}
	for i, t := range says {
		if t.Status.Discouraged() || t.Competitor {
			says[i].Forms = nil
		}
	}
	return sameJSON(puts, says)
}
