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
	// Profile and Coordinates are the point the term's concept is limited to.
	Profile     string            `json:"profile,omitempty"`
	Coordinates map[string]string `json:"coordinates,omitempty"`
}

// addStandings adds the terms of a concept.
func (f InForce) addStandings(c WorkspaceConcept) error {
	return putTerms(f, c, func(t termtypes.Term) (standing, bool) {
		return standing{ruleOf(c, t), t.Note, c.Concept.Profile(), c.Concept.Coordinates()}, true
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
// alone, without their note and the point they hold at.
func EarlierRule(kind RuleKind, says string) string {
	render := func(v any) string {
		data, err := json.Marshal(v)
		if err != nil {
			return says
		}
		return string(data)
	}
	switch kind {
	case RuleTerm:
		var held []termRule
		if json.Unmarshal([]byte(says), &held) != nil {
			return says
		}
		held = slices.DeleteFunc(held, func(t termRule) bool {
			return !terms.IsGovernedTerm(termtypes.Term{Text: t.Text, Status: t.Status, CompetitorTerm: t.Competitor})
		})
		if len(held) == 0 {
			return ""
		}
		return render(held)
	case RuleLedger:
		var rule ledgerRule
		if json.Unmarshal([]byte(says), &rule) != nil || rule.Profile == "" {
			return says
		}
		rule.Profile = ""
		return render(rule)
	}
	return says
}

// markStated marks the differences that a ledger rule among them states: a term
// that comes to be exactly as the rule writes it where the project has none of
// its words. Whoever read the rule read those too. A term that had a
// standing before, that goes, or that differs from the rule in anything else
// has to be read by itself. project is the one whose log changes, and language
// the one it is written in.
func markStated(diffs []Difference, project string, language model.LocaleID) error {
	type word struct{ locale, text string }
	states := map[word][]statedTerm{}
	for _, d := range diffs {
		if d.Key.Kind != RuleLedger || d.After == "" {
			continue
		}
		var rule ledgerRule
		if err := json.Unmarshal([]byte(d.After), &rule); err != nil {
			return fmt.Errorf("admission: read the rule %s: %w", d.Key.ID, err)
		}
		writes := InForce{}
		change := projector.WithRule(nil, contextop.Record{
			ID: d.Key.ID, Subject: rule.Subject, Scope: rule.Scope, Basis: contextop.Basis{Profile: rule.Profile},
		}, language, false)
		for _, c := range change.PutConcepts {
			if err := writes.addStandings(WorkspaceConcept{Concept: c, Projects: []string{project}}); err != nil {
				return err
			}
		}
		for k, says := range writes {
			w := word{k.Locale, k.Text}
			states[w] = append(states[w], statedTerm{says, rule.Subject})
		}
	}
	for i, d := range diffs {
		if d.Key.Kind != RuleTerm || d.Before != "" {
			continue
		}
		for _, says := range states[word{d.Key.Locale, d.Key.Text}] {
			diffs[i].Stated = diffs[i].Stated || says.states(d.After)
		}
	}
	return nil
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
	rule, _ := s.about.Rule()
	named := rule.AllForms()
	if len(named) == 0 {
		return false
	}
	var puts, says []standing
	if json.Unmarshal([]byte(after), &puts) != nil || json.Unmarshal([]byte(s.rule), &says) != nil {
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
	return sameJSON(puts, says)
}
