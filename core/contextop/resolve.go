package contextop

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
)

// WidenedKind is the kind this package widens rules under, in the workspace's
// rule store. A rule widened by anything else carries a kind of its own and is
// not read here.
const WidenedKind = "contextop.rule"

// RuleStore is where rules widened to the whole workspace live. The
// projector's rule store (core/projector.Rules) satisfies it, and records each
// widening in the workspace's log before applying it.
type RuleStore interface {
	RuleReader
	WidenRule(ctx context.Context, rule workspace.Rule) error
	NarrowRule(ctx context.Context, id string) error
}

// RuleReader reads the rules in force across the workspace.
// *workspace.Workspace satisfies it. A reader that only resolves rules takes
// this, so the store it is handed cannot be written through it.
type RuleReader interface {
	WidenedRules(ctx context.Context, kind string) ([]workspace.Rule, error)
}

// WidenedRule is one rule in force across the workspace, as the workspace holds
// it.
type WidenedRule struct {
	// Operation is the id of the operation whose rule this is, which is also
	// the rule's id in the workspace. Narrowing it takes the rule back out.
	Operation string `json:"operation"`
	// Subject is the rule itself.
	Subject optypes.Subject `json:"subject"`
	// Scope is how far it reaches and at which coordinates.
	Scope Scope `json:"scope"`
	// Project is where the evidence was seen, kept so provenance survives
	// widening.
	Project workspace.ProjectKey `json:"project,omitempty"`
	// At is when it was widened.
	At time.Time `json:"at"`
}

// Widen puts an established rule in force across the workspace.
//
// A project-scoped rule lives in the project's own terms store or voice
// profile, where every reader already looks. A widened one has no project to
// live in, so it lives beside the workspace registry and is read back beneath
// whatever the project itself says.
func Widen(ctx context.Context, store RuleStore, r Record) error {
	if _, ok := r.Rule(); !ok {
		return fmt.Errorf("contextop: operation %s states no rule to widen", r.ID)
	}
	body, err := json.Marshal(WidenedRule{
		Operation: r.ID,
		Subject:   r.Subject,
		Scope:     r.Scope,
		Project:   r.Project,
		At:        r.At,
	})
	if err != nil {
		return fmt.Errorf("contextop: widen %s: %w", r.ID, err)
	}
	return store.WidenRule(ctx, workspace.Rule{
		ID:      widenedID(r.Project, r.ID),
		Kind:    WidenedKind,
		Origin:  r.Project,
		Payload: body,
		At:      r.At,
	})
}

// Narrow takes a widened rule back out of force across the workspace. It is
// what dropping a widened rule does, and narrowing one the
// workspace does not hold is not an error.
func Narrow(ctx context.Context, store RuleStore, project workspace.ProjectKey, id string) error {
	return store.NarrowRule(ctx, widenedID(project, id))
}

// WidenedRules reads back every rule in force across the workspace.
func WidenedRules(ctx context.Context, store RuleReader) ([]WidenedRule, error) {
	held, err := store.WidenedRules(ctx, WidenedKind)
	if err != nil {
		return nil, err
	}
	out := make([]WidenedRule, 0, len(held))
	for _, rule := range held {
		var w WidenedRule
		if err := json.Unmarshal(rule.Payload, &w); err != nil {
			return nil, fmt.Errorf("contextop: read widened rule %s: %w", rule.ID, err)
		}
		if w.At.IsZero() {
			w.At = rule.At
		}
		if w.Project == "" {
			w.Project = rule.Origin
		}
		out = append(out, w)
	}
	return out, nil
}

// widenedID addresses a widened rule in the workspace. Two projects that
// widened their own operation 7 are two rules, so the project goes in the key.
func widenedID(project workspace.ProjectKey, id string) string {
	return partjoin.NUL(string(project), id)
}

// ResolveRequest names the point a resolution answers for.
type ResolveRequest struct {
	// Project is the project being checked. An operation recorded in another
	// project answers here only if it was widened to the workspace.
	Project workspace.ProjectKey
	// Coordinates are the axes of the point (project.CoordinatesAt). A rule
	// scoped to coordinates answers only where they match.
	Coordinates map[string]string
	// Held are the terms the project's own stores already answer for: its terms
	// store and its voice profile. A workspace-wide rule about one of them is
	// left out, because the more specific rule wins.
	Held []string
	// Space types the project's axes (core/axis), so a rule scoped to a region
	// answers at a country inside it. The zero Space compares every axis by
	// equality.
	Space axis.Space
	// At is the instant the resolution answers for: a rule whose lifetime
	// window excludes it does not answer, as a profile outside its window does
	// not govern (the coordinates and governance AD). The zero instant is the as-declared view.
	At time.Time
}

// answers reports whether a rule at scope answers for this request: its point
// covers the request's coordinates and its window holds at the request's
// instant.
func (req ResolveRequest) answers(scope Scope) bool {
	return scope.InForce(req.At) && scope.CoversIn(req.Space, req.Coordinates)
}

// Resolution is what the context operations add to the vocabulary a project's
// own stores already carry.
type Resolution struct {
	// Binding are workspace-wide established rules, and the forms of this
	// project's kept rules the terms store cannot hold (SplitForms). They are
	// in force at the severity each one carries, the same as a rule in the
	// project's own store.
	Binding []profile.TermRule
	// Advisory are the suggestions and the contested rules: advice nobody has
	// established, or that disagrees with another rule. They
	// are reported and can never fail a check.
	Advisory []profile.TermRule
}

// Empty reports that the resolution adds nothing.
func (r Resolution) Empty() bool { return len(r.Binding) == 0 && len(r.Advisory) == 0 }

// RuleSets projects a resolution into the rule sets the vocabulary matcher
// takes, binding rules first.
//
// Both sets are forbidden-term sets: a rule says a word should be written
// another way, which is what a forbidden term with a replacement says. The
// advisory set carries the marker that holds its hits at neutral severity, so a
// suggestion is reported everywhere a rule would be and fails nothing.
func (r Resolution) RuleSets() []profile.TermRuleSet {
	var sets []profile.TermRuleSet
	if len(r.Binding) > 0 {
		sets = append(sets, profile.TermRuleSet{Rules: r.Binding, Kind: profile.VocabForbidden, OtherWords: true})
	}
	if len(r.Advisory) > 0 {
		sets = append(sets, profile.TermRuleSet{Rules: r.Advisory, Kind: profile.VocabForbidden, Suggested: true, OtherWords: true})
	}
	return sets
}

// Resolve answers what the operation log and the workspace's widened rules say
// at one point.
//
// The ladder runs from the most specific source to the least: what the
// project's own stores hold hides a workspace-wide rule about the same term,
// and a suggestion recorded in this project hides a workspace-wide suggestion
// about it. Within one level the newest operation about a term answers, because
// a later suggestion is a revision of an earlier one.
func Resolve(records []Record, widened []WidenedRule, req ResolveRequest) Resolution {
	held := map[string]bool{}
	for _, term := range req.Held {
		if key := termKey(term); key != "" {
			held[key] = true
		}
	}

	var out Resolution

	// Workspace-wide established rules, beneath whatever the project itself says.
	seen := map[string]bool{}
	binding := make([]profile.TermRule, 0, len(widened))
	for _, w := range widened {
		rule, ok := w.Subject.CheckedRule()
		if !ok || !req.answers(w.Scope) {
			continue
		}
		key := termKey(rule.Term)
		if key == "" || held[key] || seen[key] {
			continue
		}
		seen[key] = true
		binding = append(binding, rule)
	}
	// A rule kept in this project lands in its terms store, all but the forms
	// that differ from the form to use only in case, which the store folds onto
	// the preferred term. Those are enforced from here, so a kept rule avoids
	// what it avoided as a suggestion.
	kept := map[string]bool{}
	for _, r := range order(records) {
		if !r.Established || !r.Kind.Bears() || r.Status != optypes.StatusEstablished {
			continue
		}
		if r.Scope.Level == LevelWorkspace || r.Project != req.Project || !req.answers(r.Scope) {
			continue
		}
		rule, ok := r.CheckedRule()
		if !ok {
			continue
		}
		partial, ok := caseOnlyRule(rule)
		if !ok {
			continue
		}
		key := termKey(rule.Replacement)
		if kept[key] {
			continue
		}
		kept[key] = true
		binding = append(binding, partial)
	}
	sortRules(binding)
	out.Binding = binding

	// Suggestions. Records arrive newest first from Ledger.Records, so the first
	// answer about a term is the latest revision of it.
	advisory := make([]profile.TermRule, 0, len(records))
	advised := map[string]bool{}
	for _, r := range order(records) {
		if !r.Status.Advisory() || !r.Kind.Bears() {
			continue
		}
		if !answersIn(r, req.Project) || !req.answers(r.Scope) {
			continue
		}
		rule, ok := r.CheckedRule()
		if !ok {
			continue
		}
		key := termKey(rule.Term)
		if key == "" || advised[key] {
			continue
		}
		advised[key] = true
		advisory = append(advisory, rule)
	}
	sortRules(advisory)
	out.Advisory = advisory
	return out
}

// answersIn reports whether an operation's rule reaches a project: its own
// always, and another's only once widened to the workspace.
func answersIn(r Record, project workspace.ProjectKey) bool {
	if r.Scope.Level == LevelWorkspace {
		return true
	}
	return r.Project == project
}

// order returns the records newest first, whatever order they arrived in, so
// the latest statement about a term is the one that answers.
func order(records []Record) []Record {
	out := make([]Record, len(records))
	copy(out, records)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq > out[j].Seq })
	return out
}

// sortRules orders rules by term so a resolution reads the same twice.
func sortRules(rules []profile.TermRule) {
	sort.SliceStable(rules, func(i, j int) bool { return rules[i].Term < rules[j].Term })
}

// termKey folds a term for comparison, the way the vocabulary matcher folds it.
func termKey(term string) string { return strings.ToLower(strings.TrimSpace(term)) }
