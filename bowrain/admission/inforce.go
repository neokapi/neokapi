package admission

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// RuleKind is where a governed term rule is held.
type RuleKind string

const (
	// RuleTerm is a term a concept forbids, prefers or marks as a rival's.
	RuleTerm RuleKind = "term"
	// RuleDoNotTranslate is a concept whose source term every language keeps.
	RuleDoNotTranslate RuleKind = "do_not_translate"
	// RuleReplacedBy is a relation that names a concept's successor.
	RuleReplacedBy RuleKind = "replaced_by"
	// RuleLedger is a term rule a project's context ledger established.
	RuleLedger RuleKind = "ledger"
	// RuleWidened is a rule put in force across the workspace.
	RuleWidened RuleKind = "widened"
)

// RuleKey names one governed rule. Project is set for a rule one project's log
// holds on its own.
type RuleKey struct {
	Kind    RuleKind
	Project string
	ID      string
	Locale  string
	Text    string
}

// InForce is every governed term rule in force in a workspace, each with its
// whole content as JSON: what it says, where it applies and whether it fails a
// check. Two states of a workspace govern content alike when their InForce is
// equal.
type InForce map[RuleKey]string

// Difference is the governed rules two states of a workspace do not share.
type Difference struct {
	Key           RuleKey
	Before, After string
	// Stated reports a term that a ledger rule among the same differences states
	// in full (markStated), so a reader of the rule needs no line for the term.
	Stated bool
}

// Text names what the difference changes for a reader: a term by its text,
// and a rule a ledger established by what it says, since its key holds no
// text. It is empty for a rule that only its id names.
func (d Difference) Text() string {
	if subject := d.subject(); subject != nil {
		return subject.Phrase()
	}
	return d.Key.Text
}

// Term is the term the difference is about: Text, and for a rule about a term
// that a ledger established the term alone, without what to write instead. A
// rule that avoids nothing is about the word it writes.
func (d Difference) Term() string {
	if subject := d.subject(); subject != nil && subject.Term != nil {
		return cmp.Or(subject.Term.Term, subject.Term.Replacement)
	}
	return d.Text()
}

// subject is what a rule that a ledger established is about, nil for a
// difference that its key names.
func (d Difference) subject() *optypes.Subject {
	if d.Key.Text != "" || d.Key.Kind != RuleLedger {
		return nil
	}
	var rule ledgerRule
	if json.Unmarshal([]byte(cmp.Or(d.After, d.Before)), &rule) != nil {
		return nil
	}
	return &rule.Subject
}

// Differ returns the rules before and after do not share, sorted.
func Differ(before, after InForce) []Difference {
	var out []Difference
	for k, b := range before {
		if a := after[k]; a != b {
			out = append(out, Difference{Key: k, Before: b, After: a})
		}
	}
	for k, a := range after {
		if _, ok := before[k]; !ok {
			out = append(out, Difference{Key: k, After: a})
		}
	}
	slices.SortFunc(out, func(a, b Difference) int { return compareKeys(a.Key, b.Key) })
	return out
}

// repeatedBy reports whether d only adds a rule of a project's context log that
// f holds already, word for word and in the same place, under another id.
func (f InForce) repeatedBy(d Difference) bool {
	if d.Key.Kind != RuleLedger || d.Before != "" {
		return false
	}
	for k, content := range f {
		if k.Kind == RuleLedger && k.Project == d.Key.Project && content == d.After {
			return true
		}
	}
	return false
}

// where is the place a concept's rules apply.
type where struct {
	Projects []string `json:"projects,omitempty"`
	Widened  bool     `json:"widened,omitempty"`
	Stream   string   `json:"stream,omitempty"`
}

// termRule is what a governed term holds content to.
type termRule struct {
	Where      where            `json:"where"`
	Text       string           `json:"text"`
	Locale     model.LocaleID   `json:"locale"`
	Status     model.TermStatus `json:"status"`
	Competitor bool             `json:"competitor,omitempty"`
	Forms      []string         `json:"forms,omitempty"`
	Validity   *graph.Validity  `json:"validity,omitempty"`
	Advisory   bool             `json:"advisory,omitempty"`
	TextScope  string           `json:"text_scope,omitempty"`
}

// point is the part of the content a concept is limited to. The zero value is
// all of it.
type point struct {
	Profile     string            `json:"profile,omitempty"`
	Coordinates map[string]string `json:"coordinates,omitempty"`
}

// pointOf is the point that c is limited to.
func pointOf(c termtypes.Concept) point {
	return point{Profile: c.Profile(), Coordinates: c.Coordinates()}
}

// governedTerm is a governed term with the point it holds at.
type governedTerm struct {
	termRule
	point
}

// keptTerm is a term a do-not-translate concept keeps in every language.
type keptTerm struct {
	Text   string         `json:"text"`
	Locale model.LocaleID `json:"locale"`
	Forms  []string       `json:"forms,omitempty"`
}

// doNotTranslateRule is what a do-not-translate concept holds content to.
type doNotTranslateRule struct {
	Where     where      `json:"where"`
	Keeps     []keptTerm `json:"keeps"`
	TextScope string     `json:"text_scope,omitempty"`
	Advisory  bool       `json:"advisory,omitempty"`
	point
}

// whereOf is where the rules of c apply.
func whereOf(c WorkspaceConcept) where {
	at := where{Stream: c.Stream, Widened: c.Widened}
	if !c.Widened {
		at.Projects = c.Projects
	}
	return at
}

// ruleOf is what the term t of c holds content to.
func ruleOf(c WorkspaceConcept, t termtypes.Term) termRule {
	return termRule{
		Where: whereOf(c), Text: t.Text, Locale: t.Locale, Status: t.Status, Competitor: t.CompetitorTerm,
		Forms: terms.NormalizeForms(t.Text, t.Forms), Validity: sqlterms.StoredValidity(t.Validity),
		Advisory: c.Concept.Advisory, TextScope: c.Concept.TextScope(),
	}
}

// putTerms puts the terms of c that say reports, each as what say makes of it.
func putTerms[T any](f InForce, c WorkspaceConcept, say func(termtypes.Term) (T, bool)) error {
	byKey := map[RuleKey][]T{}
	for _, t := range c.Concept.Terms {
		if says, ok := say(t); ok {
			id := termtypes.TermIdentity(t)
			k := RuleKey{Kind: RuleTerm, ID: c.Concept.ID, Locale: id.Locale, Text: id.Text}
			byKey[k] = append(byKey[k], says)
		}
	}
	for k, says := range byKey {
		if err := f.put(k, says); err != nil {
			return err
		}
	}
	return nil
}

// addConcept adds the rules a concept puts in force.
func (f InForce) addConcept(c WorkspaceConcept) error {
	locales := map[model.LocaleID]bool{}
	for _, t := range c.Concept.Terms {
		locales[t.Locale] = true
	}
	at := pointOf(c.Concept)
	if err := putTerms(f, c, func(t termtypes.Term) (governedTerm, bool) {
		return governedTerm{ruleOf(c, t), at}, terms.IsGovernedTerm(t)
	}); err != nil {
		return err
	}
	if !c.Concept.DoNotTranslate {
		return nil
	}
	rule := doNotTranslateRule{Where: whereOf(c), TextScope: c.Concept.TextScope(), Advisory: c.Concept.Advisory, point: at}
	for _, loc := range slices.Sorted(maps.Keys(locales)) {
		if t := c.Concept.HeadTerm(loc); t != nil {
			rule.Keeps = append(rule.Keeps, keptTerm{t.Text, t.Locale, terms.NormalizeForms(t.Text, t.Forms)})
		}
	}
	return f.put(RuleKey{Kind: RuleDoNotTranslate, ID: c.Concept.ID}, rule)
}

// addRelation adds the rule a relation puts in force.
func (f InForce) addRelation(r WorkspaceRelation) error {
	if r.Relation.RelationType != graph.LabelReplacedBy {
		return nil
	}
	return f.put(RuleKey{Kind: RuleReplacedBy, ID: r.Relation.ID}, struct {
		Source   string          `json:"source"`
		Target   string          `json:"target"`
		Note     string          `json:"note,omitempty"`
		Stream   string          `json:"stream,omitempty"`
		Validity *graph.Validity `json:"validity,omitempty"`
	}{r.Relation.SourceID, r.Relation.TargetID, r.Relation.Note, r.Stream, sqlterms.StoredValidity(r.Relation.Validity)})
}

// ReplacementEnds is the concepts a RuleReplacedBy joins, read from the content
// a Difference holds: the one replaced, then its successor.
func ReplacementEnds(rule string) []string {
	var r struct{ Source, Target string }
	if json.Unmarshal([]byte(rule), &r) != nil {
		return nil
	}
	return []string{r.Source, r.Target}
}

func (f InForce) put(k RuleKey, content any) error {
	data, err := json.Marshal(content)
	if err != nil {
		return fmt.Errorf("admission: render the %s rule of %s: %w", k.Kind, k.ID, err)
	}
	f[k] = string(data)
	return nil
}

// addTerms adds the rules a workspace's concepts and relations put in force.
func (f InForce) addTerms(w WorkspaceTerms) error {
	for _, c := range w.Concepts {
		if err := f.addConcept(c); err != nil {
			return err
		}
	}
	for _, r := range w.Relations {
		if err := f.addRelation(r); err != nil {
			return err
		}
	}
	return nil
}

// addWidened adds the rules a project's log puts in force in every project.
// A widened concept is read from where its own rules apply.
func (f InForce) addWidened(project string, rules map[string]workspace.Rule) error {
	for id, r := range rules {
		if r.Kind == projector.RuleKindConcept {
			continue
		}
		if err := f.put(RuleKey{Kind: RuleWidened, Project: project, ID: id}, struct {
			Kind    string `json:"kind"`
			Origin  string `json:"origin"`
			Payload string `json:"payload"`
		}{r.Kind, string(r.Origin), string(r.Payload)}); err != nil {
			return err
		}
	}
	return nil
}

// ledgerRule is what a rule of a project's context ledger holds content to.
type ledgerRule struct {
	Subject optypes.Subject `json:"subject"`
	Scope   contextop.Scope `json:"scope"`
	// Profile is the voice profile the rule holds under, for one that is limited
	// to a product.
	Profile string `json:"profile,omitempty"`
}

// addLedger adds the term rules a project's context ledger established. A
// contested rule stays established until somebody decides it.
func (f InForce) addLedger(ctx context.Context, l ProjectLog) error {
	ledger, err := l.ledger()
	if err != nil {
		return err
	}
	records, err := ledger.Records(ctx, contextop.Filter{Subjects: true})
	if err != nil {
		return err
	}
	for _, r := range records {
		// A check reads a ledger rule through Record.Rule; a subject that
		// holds none governs nothing.
		if _, ok := r.Rule(); !ok || !r.Established || r.Subject.Kind != optypes.SubjectTerm {
			continue
		}
		rule := ledgerRule{Subject: r.Subject, Scope: r.Scope}
		if _, limited := r.Scope.Coordinates[project.ProductAxis]; limited {
			rule.Profile = r.Basis.Profile
		}
		if err := f.put(RuleKey{Kind: RuleLedger, Project: l.Project.ID, ID: r.ID}, rule); err != nil {
			return err
		}
	}
	return nil
}

// readOnly is a log that records nothing.
type readOnly struct{ projector.LogReader }

func (readOnly) Record(context.Context, ...workspace.Op) ([]workspace.Op, error) {
	return nil, errors.New("admission: this reading of the log records nothing")
}

// ProjectLog is a project's admitted log.
type ProjectLog struct {
	Project Project
	Entries []Entry
	// Suggestions are the open suggestions of the log, where they were read.
	Suggestions []workspace.Op
	// Refused are the operations of the context ledger that the gate refused,
	// such as a rule that an agent wrote (ledger).
	Refused []workspace.Op
	Blobs   ObjectReader
}

// ledger reads the context ledger of the log. An operation the gate refused is a
// suggestion, and once somebody keeps it, what it says is in force. So the
// refused operations that an entry names are in it, as suggestions. Any other
// takes no effect and is left out: one that waits for a review must not back a
// rule before the review.
func (l ProjectLog) ledger() (*contextop.Ledger, error) {
	log := &gatedLog{r: l.Blobs, project: l.Project.ID}
	in, held := map[string]bool{}, make(map[string]workspace.Op, len(l.Refused))
	for _, op := range l.Refused {
		held[op.ID] = op
	}
	for _, e := range l.Entries {
		in[e.Op.ID] = true
		log.ops = append(log.ops, e.Op)
	}
	var refused []string
	for _, e := range l.Entries {
		for op := e.Op; strings.HasPrefix(op.Kind, contextop.OpKindPrefix); {
			_, target := contextop.ScopeOf(op)
			next, ok := held[target]
			if !ok || in[target] {
				break
			}
			in[target] = true
			refused = append(refused, target)
			log.ops = append(log.ops, next)
			op = next
		}
	}
	if len(refused) > 0 {
		verdict, err := workspace.GateVerdict(l.Project.Key, time.Time{}, refused)
		if err != nil {
			return nil, err
		}
		log.ops = append(log.ops, verdict)
	}
	log.sort()
	return contextop.NewLedger(readOnly{log}, nil), nil
}

// RulesInForce folds the admitted logs of a workspace's projects into every
// governed rule they put in force.
func RulesInForce(ctx context.Context, logs []ProjectLog) (InForce, error) {
	out, _, err := inForce(ctx, logs)
	return out, err
}

// inForce is RulesInForce with the terms the rules were read from.
func inForce(ctx context.Context, logs []ProjectLog) (InForce, WorkspaceTerms, error) {
	parts := make([]projectInForce, 0, len(logs))
	for _, l := range logs {
		p, err := l.inForce(ctx)
		if err != nil {
			return nil, WorkspaceTerms{}, err
		}
		parts = append(parts, p)
	}
	return joinInForce(parts)
}

// projectInForce is what one project's log puts in force: the rules it holds
// on its own, and its terms.
type projectInForce struct {
	rules InForce
	terms ProjectTerms
}

func (l ProjectLog) inForce(ctx context.Context) (projectInForce, error) {
	reader := GatedReader(l.Blobs, l.Project.ID, l.Entries)
	fold, err := projector.FoldTerms(ctx, reader, l.Project.Key, time.Time{}, nil)
	if err != nil {
		return projectInForce{}, err
	}
	out := projectInForce{rules: InForce{}, terms: TermsOf(l.Project.ID, fold, l.Entries)}
	return out, errors.Join(out.rules.addWidened(l.Project.ID, fold.Rules), out.rules.addLedger(ctx, l))
}

// joinInForce is what the logs of a workspace's projects put in force
// together.
func joinInForce(parts []projectInForce) (InForce, WorkspaceTerms, error) {
	out := InForce{}
	folds := make([]ProjectTerms, 0, len(parts))
	for _, p := range parts {
		maps.Copy(out, p.rules)
		folds = append(folds, p.terms)
	}
	merged := MergeTerms(folds)
	return out, merged, out.addTerms(merged)
}

func compareKeys(a, b RuleKey) int {
	return cmp.Or(
		cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Project, b.Project), cmp.Compare(a.ID, b.ID),
		cmp.Compare(a.Locale, b.Locale), cmp.Compare(a.Text, b.Text),
	)
}
