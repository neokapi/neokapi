package contextnav

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tool"
)

// Impact answers what a proposed governance change would do before anyone
// makes it (the freshness and the composite ref AD, "Impact: freshness before a change").
//
// The comparison is the staleness gate's: an approval's governing basis
// against the fingerprint profile.GovernanceContext folds the context in force
// to. The venue resolves that fingerprint per collection and language over
// what it holds and over an in-memory copy with the change applied. This file
// counts the approvals whose basis matches the first and not the second.

// ChangeKind names what a proposed change alters.
type ChangeKind string

const (
	// ChangeMove moves a collection to another point (`profile/channel`).
	ChangeMove ChangeKind = "move"
	// ChangeVoice binds another voice profile where a recipe profile, or
	// defaults.voice, binds one.
	ChangeVoice ChangeKind = "voice"
	// ChangeTermRule adds a term rule: a term, the wording to use instead, the
	// profile it holds under and the language it is for.
	ChangeTermRule ChangeKind = "term_rule"
	// ChangeConstraint names a proposed constraint edit. Impact accounts
	// for the existing limit but cannot simulate changing it directly.
	ChangeConstraint ChangeKind = "constraint"
)

// DefaultsVoice is how a voice change names defaults.voice instead of a
// recipe profile.
const DefaultsVoice = "defaults"

// Change is one proposed change. Kind says which fields are read.
type Change struct {
	Kind ChangeKind `json:"kind"`
	// Collection and To are a move: the collection, and the point it moves
	// to, written `profile/channel`.
	Collection string `json:"collection,omitempty"`
	To         string `json:"to,omitempty"`
	// Profile and Voice are a voice change: the recipe profile whose voice is
	// re-bound (DefaultsVoice for defaults.voice), and the voice profile it
	// binds, by name, or `pack:<name>` for a starter pack.
	Profile string `json:"profile,omitempty"`
	Voice   string `json:"voice,omitempty"`
	// Term, Replacement, Scope and Locale are an added term rule. Scope is the
	// recipe profile the rule holds under, empty for everywhere. Locale is the
	// target language the replacement is written in, empty for every target
	// language.
	Term        string `json:"term,omitempty"`
	Replacement string `json:"replacement,omitempty"`
	Scope       string `json:"scope,omitempty"`
	Locale      string `json:"locale,omitempty"`
	// Constraint describes the proposed change at one point.
	Constraint *ConstraintChange `json:"constraint,omitempty"`
}

// ConstraintChange binds or edits a constraint at a point, such as a length
// limit. Impact returns the reason it cannot evaluate this proposal.
type ConstraintChange struct {
	Point      string `json:"point"`
	Constraint string `json:"constraint"`
	Value      string `json:"value,omitempty"`
}

// ParseMove reads `collection=profile/channel`.
func ParseMove(s string) (Change, error) {
	coll, to, ok := strings.Cut(s, "=")
	coll, to = strings.TrimSpace(coll), strings.TrimSpace(to)
	if !ok || coll == "" || to == "" {
		return Change{}, fmt.Errorf("write a move as <collection>=<profile/channel>, not %q", s)
	}
	return Change{Kind: ChangeMove, Collection: coll, To: to}, nil
}

// ParseVoiceChange reads `profile=voice`, with DefaultsVoice as the profile
// for defaults.voice.
func ParseVoiceChange(s string) (Change, error) {
	prof, voice, ok := strings.Cut(s, "=")
	prof, voice = strings.TrimSpace(prof), strings.TrimSpace(voice)
	if !ok || prof == "" || voice == "" {
		return Change{}, fmt.Errorf("write a voice change as <profile>=<voice> (or %s=<voice> for defaults.voice), not %q", DefaultsVoice, s)
	}
	return Change{Kind: ChangeVoice, Profile: prof, Voice: voice}, nil
}

// ParseTermRule reads `term=replacement`.
func ParseTermRule(s string) (Change, error) {
	term, repl, ok := strings.Cut(s, "=")
	term, repl = strings.TrimSpace(term), strings.TrimSpace(repl)
	if !ok || term == "" || repl == "" {
		return Change{}, fmt.Errorf("write a term rule as <term>=<replacement>, not %q", s)
	}
	return Change{Kind: ChangeTermRule, Term: term, Replacement: repl}, nil
}

// Validate reports a change that names too little to evaluate.
func (c Change) Validate() error {
	switch c.Kind {
	case ChangeMove:
		if c.Collection == "" || c.To == "" {
			return errors.New("a move needs a collection and the point it moves to")
		}
	case ChangeVoice:
		if c.Profile == "" || c.Voice == "" {
			return errors.New("a voice change needs a profile (or defaults) and a voice")
		}
	case ChangeTermRule:
		if c.Term == "" || c.Replacement == "" {
			return errors.New("a term rule needs a term and its replacement")
		}
	case ChangeConstraint:
		if c.Constraint == nil {
			return errors.New("a constraint change needs the constraint")
		}
	default:
		return fmt.Errorf("unknown change kind %q: use move, voice or term_rule", c.Kind)
	}
	return nil
}

// TermRule is the rule an added-term-rule change adds.
func (c Change) TermRule() profile.TermRule {
	return profile.TermRule{Term: c.Term, Replacement: c.Replacement}
}

// AddsTermRuleAt reports whether an added-term-rule change holds where a
// profile governs, for a target language. Both venues ask it, so a rule's
// scope reads the same on each.
func (c Change) AddsTermRuleAt(governingProfile, locale string) bool {
	if c.Kind != ChangeTermRule {
		return false
	}
	if c.Scope != "" && c.Scope != governingProfile {
		return false
	}
	return c.Locale == "" || model.NormalizeLocale(model.LocaleID(c.Locale)) == model.NormalizeLocale(model.LocaleID(locale))
}

// Describe is the change in one line.
func (c Change) Describe() string {
	switch c.Kind {
	case ChangeMove:
		return fmt.Sprintf("Move %s to %s", c.Collection, c.To)
	case ChangeVoice:
		if c.Profile == DefaultsVoice {
			return fmt.Sprintf("Bind voice %s as defaults.voice", c.Voice)
		}
		return fmt.Sprintf("Bind voice %s to profile %s", c.Voice, c.Profile)
	case ChangeTermRule:
		s := fmt.Sprintf("Add term rule %q → %q", c.Term, c.Replacement)
		if c.Scope != "" {
			s += " under " + c.Scope
		}
		if c.Locale != "" {
			s += " for " + c.Locale
		}
		return s
	case ChangeConstraint:
		return "Change a constraint"
	}
	return string(c.Kind)
}

// FingerprintPair is the governing fingerprint in force at a place for one
// language now, and the one the change would put in force.
type FingerprintPair struct {
	Before string `json:"before"`
	After  string `json:"after"`
	// Others are the other fingerprints that a current approval can have
	// recorded now, each with the one the change would put in its place
	// (PairOf). An answer leaves them empty.
	Others [5]FingerprintMove `json:"-"`
}

// FingerprintMove is one governing fingerprint now and after a change.
type FingerprintMove struct{ Before, After string }

// PairOf is the pair for the stamp of a place now and the one after a change.
// An approval can have recorded the context without the words of a language
// beneath (profile.Stamp.OwnFP), or the voice as an earlier version of kapi
// resolved it (profile.Stamp.Earlier), and is current with either.
func PairOf(before, after profile.Stamp) FingerprintPair {
	p := FingerprintPair{Before: before.ContextFP, After: after.ContextFP}
	p.Others[0] = FingerprintMove{before.OwnFP, after.OwnFP}
	for i, was := range before.Earlier {
		then := after.Earlier[i]
		if then == (profile.EarlierStamp{}) {
			then = profile.EarlierStamp{ContextFP: after.ContextFP, OwnFP: after.OwnFP}
		}
		p.Others[1+2*i] = FingerprintMove{was.ContextFP, then.ContextFP}
		p.Others[2+2*i] = FingerprintMove{was.OwnFP, then.OwnFP}
	}
	return p
}

// Changed reports whether the change moves the fingerprint.
func (p FingerprintPair) Changed() bool { return p.Before != p.After }

// grade reports whether an approval that recorded basis is current now, and
// whether the change makes it stale.
func (p FingerprintPair) grade(basis string) (current, stales bool) {
	if basis == p.Before {
		return true, p.Changed()
	}
	for _, o := range p.Others {
		if basis != "" && basis == o.Before {
			return true, o.Before != o.After
		}
	}
	return false, false
}

// ScopeGovernance is what governs a collection: the point its content
// resolves to and the voice bound there.
type ScopeGovernance struct {
	Point string `json:"point,omitempty"`
	Voice string `json:"voice,omitempty"`
}

// CollectionDelta is one collection's governance before and after a change,
// and its fingerprint per target language.
type CollectionDelta struct {
	Collection   string                     `json:"collection"`
	Before       ScopeGovernance            `json:"before"`
	After        ScopeGovernance            `json:"after"`
	Fingerprints map[string]FingerprintPair `json:"fingerprints"`
}

// GovernanceDelta is a venue's resolution of a change: every collection's
// governance before and after, and the files that sit at a point of their
// own.
type GovernanceDelta struct {
	// Unsupported says why the venue cannot evaluate this kind of change.
	// The rest of the delta is empty when it is set.
	Unsupported string
	// Locales are the target languages fingerprints were resolved for.
	Locales []string
	// Collections is every collection the venue places.
	Collections []CollectionDelta
	// Documents holds the fingerprints of the asked documents that sit at a
	// point other than their collection's (a file whose item declares its own
	// channel), per target language. A document absent here is graded at its
	// collection's fingerprints.
	Documents map[string]map[string]FingerprintPair
	// Notes says what the venue wants the reader to know about its
	// resolution, such as a voice it could not find.
	Notes []string
}

// GovernanceResolver resolves the governing context a venue holds before and
// after a change, through the resolution its producers stamp with and the
// staleness gate compares against (profile.GovernanceContext). documents
// names the files the venue holds approvals in, so it can resolve the ones
// that sit at a point of their own.
type GovernanceResolver interface {
	ResolveChange(ctx context.Context, change Change, documents []DocumentRef) (*GovernanceDelta, error)
}

// DocumentRef places a document in its collection.
type DocumentRef struct {
	Collection string
	Document   string
}

// GoverningTally counts the approvals (and the stamped drafts) on one file in
// one language that stand under one governing basis.
type GoverningTally struct {
	Collection string
	Document   string
	Locale     string
	// Basis is the fingerprint the staleness gate judges these records by:
	// what the approval vouches for, or the producer's stamp on a draft.
	Basis     string
	Approvals int
	Drafts    int
}

// GoverningTallies is a venue's tally of its ledger by file, language and
// governing basis.
type GoverningTallies struct {
	Rows []GoverningTally
	// Drafts reports that the venue counts stamped drafts beside approvals.
	Drafts bool
}

// ApprovalIndex tallies a venue's ledger by file, language and governing
// basis, in one grouped query.
type ApprovalIndex interface {
	GoverningTallies(ctx context.Context) (GoverningTallies, error)
}

// ImpactAnswer is what a change would do.
type ImpactAnswer struct {
	Change Change `json:"change"`
	// Evaluated is false when the venue cannot evaluate this kind of change;
	// Unsupported then says why.
	Evaluated   bool     `json:"evaluated"`
	Unsupported string   `json:"unsupported,omitempty"`
	Locales     []string `json:"locales"`
	// Scopes lists every collection the change re-governs, then every
	// collection it leaves as it was.
	Scopes []ImpactScope `json:"scopes"`
	Totals ImpactTotals  `json:"totals"`
	// Unavailable names each measure the venue could not give, and why.
	Unavailable []string `json:"unavailable"`
	Notes       []string `json:"notes"`
}

// ImpactScope is one collection under a change.
type ImpactScope struct {
	Collection string          `json:"collection"`
	Before     ScopeGovernance `json:"before"`
	After      ScopeGovernance `json:"after"`
	// Changed reports that the change moves the collection's point or voice,
	// or its fingerprint in at least one language. A move between two points
	// governed alike changes the point and leaves every approval current.
	Changed      bool `json:"changed"`
	Blocks       int  `json:"blocks"`
	Translatable int  `json:"translatable"`
	// SourceTokens is about how many tokens the source of the collection's
	// translatable blocks has (tool.EstimateTokens).
	SourceTokens int            `json:"source_tokens"`
	Locales      []LocaleImpact `json:"locales"`
}

// LocaleImpact is one collection in one target language under a change.
type LocaleImpact struct {
	Locale      string          `json:"locale"`
	Fingerprint FingerprintPair `json:"fingerprint"`
	Changed     bool            `json:"changed"`
	// Current counts the approvals standing under the context in force now.
	Current int `json:"current"`
	// WouldStale counts the current approvals the change would make stale:
	// their basis matches the fingerprint now and not the one after.
	WouldStale int `json:"would_stale"`
	// AlreadyStale counts the approvals already made under another context.
	AlreadyStale int `json:"already_stale"`
	// Unstamped counts the approvals that carry no governing basis. The gate
	// reports those and never fails them, and so does this answer.
	Unstamped int `json:"unstamped"`
	// Drafts counts the stamped drafts the change would make stale, nil where
	// the venue does not grade drafts.
	Drafts *int `json:"drafts,omitempty"`
	// TokenEstimate is about how many tokens re-drafting what the change would
	// make stale takes (Sources.Drafting).
	TokenEstimate int `json:"token_estimate"`
}

// ImpactTotals sums the scopes.
type ImpactTotals struct {
	// Collections counts the collections the change re-governs.
	Collections int `json:"collections"`
	// Blocks counts the blocks in those collections.
	Blocks        int  `json:"blocks"`
	WouldStale    int  `json:"would_stale"`
	AlreadyStale  int  `json:"already_stale"`
	Unstamped     int  `json:"unstamped"`
	Drafts        *int `json:"drafts,omitempty"`
	TokenEstimate int  `json:"token_estimate"`
}

// DraftCounter counts the tokens of the AI requests that draft texts, input and
// output (aitools.RequestTokens).
type DraftCounter interface {
	// Add counts a text of a document.
	Add(document string, b *model.Block)
	// Total is the number of tokens for the texts so far.
	Total() int
}

// impactSample caps the blocks read per collection to price a re-draft. A
// collection with no more translatable blocks than this is priced exactly.
const impactSample = 100

// Impact answers what a change would do over one venue's sources.
func Impact(ctx context.Context, src Sources, change Change) (*ImpactAnswer, error) {
	if err := change.Validate(); err != nil {
		return nil, err
	}
	ans := &ImpactAnswer{
		Change: change, Locales: []string{}, Scopes: []ImpactScope{},
		Unavailable: []string{}, Notes: []string{},
	}
	if change.Kind == ChangeConstraint {
		ans.Unsupported = "impact cannot preview a constraint change. Existing constraints still apply when comparing governance"
		return ans, nil
	}
	if src.Governance == nil {
		ans.Unsupported = src.venue() + " cannot resolve its governing context"
		return ans, nil
	}

	var tallies GoverningTallies
	if src.Approvals != nil {
		var err error
		if tallies, err = src.Approvals.GoverningTallies(ctx); err != nil {
			return nil, err
		}
	} else {
		ans.Unavailable = append(ans.Unavailable,
			fmt.Sprintf("approvals: %s does not grade its ledger by governing basis.", src.venue()))
	}
	docs := documentsOf(tallies.Rows)
	delta, err := src.Governance.ResolveChange(ctx, change, docs)
	if err != nil {
		return nil, err
	}
	if delta.Unsupported != "" {
		ans.Unsupported = delta.Unsupported
		return ans, nil
	}
	ans.Evaluated = true
	ans.Locales = append(ans.Locales, delta.Locales...)
	ans.Notes = append(ans.Notes, delta.Notes...)
	if src.Approvals != nil && !tallies.Drafts {
		ans.Unavailable = append(ans.Unavailable,
			fmt.Sprintf("drafts: %s grades approvals only; `kapi up --plan` prices the drafts after the change.", src.venue()))
	}

	counts := map[string]blockstore.BlockCount{}
	if cat := src.catalog(); cat != nil {
		rows, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByCollection})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			counts[r.Collection] = r
		}
	} else {
		ans.Unavailable = append(ans.Unavailable,
			fmt.Sprintf("blocks and tokens: %s cannot count blocks.", src.venue()))
	}

	byCollection := map[string]int{}
	for _, cd := range delta.Collections {
		sc := ImpactScope{
			Collection: cd.Collection, Before: cd.Before, After: cd.After,
			Blocks: counts[cd.Collection].Blocks, Translatable: counts[cd.Collection].Translatable,
			Locales: []LocaleImpact{}, Changed: cd.Before != cd.After,
		}
		for _, loc := range delta.Locales {
			fp := cd.Fingerprints[loc]
			li := LocaleImpact{Locale: loc, Fingerprint: FingerprintPair{Before: fp.Before, After: fp.After}, Changed: fp.Changed()}
			if tallies.Drafts {
				li.Drafts = new(0)
			}
			sc.Changed = sc.Changed || li.Changed
			sc.Locales = append(sc.Locales, li)
		}
		byCollection[cd.Collection] = len(ans.Scopes)
		ans.Scopes = append(ans.Scopes, sc)
	}

	split := 0
	for _, t := range tallies.Rows {
		i, ok := byCollection[t.Collection]
		if !ok {
			continue
		}
		sc := &ans.Scopes[i]
		li := localeOf(sc, t.Locale)
		if li == nil {
			continue
		}
		fp := delta.Collections[i].Fingerprints[t.Locale]
		if own, ok := delta.Documents[t.Document][t.Locale]; ok {
			fp = own
			split++
		}
		current, stales := fp.grade(t.Basis)
		switch {
		case t.Basis == "":
			li.Unstamped += t.Approvals
		case !current:
			li.AlreadyStale += t.Approvals
		default:
			li.Current += t.Approvals
			if stales {
				li.WouldStale += t.Approvals
				if li.Drafts != nil {
					*li.Drafts += t.Drafts
				}
				// A file at a point of its own can move while its collection
				// does not, and the collection then holds approvals the change
				// reaches.
				sc.Changed = true
			}
		}
	}
	if split > 0 {
		ans.Notes = append(ans.Notes,
			"Some files are at a point of their own; their approvals are graded at that point, not their collection's.")
	}

	if err := priceScopes(ctx, src, ans); err != nil {
		return nil, err
	}
	totalScopes(ans)
	sort.SliceStable(ans.Scopes, func(i, j int) bool {
		if ans.Scopes[i].Changed != ans.Scopes[j].Changed {
			return ans.Scopes[i].Changed
		}
		return ans.Scopes[i].Collection < ans.Scopes[j].Collection
	})
	if ans.Totals.Collections == 0 {
		ans.Notes = append(ans.Notes, "The change leaves every collection's governing context as it is.")
	}
	return ans, nil
}

// documentsOf lists the files a tally names, once each.
func documentsOf(rows []GoverningTally) []DocumentRef {
	seen := map[DocumentRef]bool{}
	out := []DocumentRef{}
	for _, r := range rows {
		d := DocumentRef{Collection: r.Collection, Document: r.Document}
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

func localeOf(sc *ImpactScope, locale string) *LocaleImpact {
	want := model.NormalizeLocale(model.LocaleID(locale))
	for i := range sc.Locales {
		if model.NormalizeLocale(model.LocaleID(sc.Locales[i].Locale)) == want {
			return &sc.Locales[i]
		}
	}
	return nil
}

// priceScopes prices re-drafting each changed collection the way the plan of a
// run does. The rate comes from a bounded read of the collection's translatable
// blocks, which is all of them when the collection has no more than
// impactSample.
func priceScopes(ctx context.Context, src Sources, ans *ImpactAnswer) error {
	if src.Blocks == nil {
		return nil
	}
	sampled := false
	for i := range ans.Scopes {
		sc := &ans.Scopes[i]
		if !sc.Changed || sc.Translatable == 0 {
			continue
		}
		blocks, err := sampleBlocks(ctx, src.Blocks, sc.Collection)
		if err != nil {
			return err
		}
		if len(blocks) == 0 {
			continue
		}
		tokens := 0
		for _, b := range blocks {
			tokens += tool.EstimateTokens(model.RunsText(b.SourceRuns()))
		}
		rate := float64(tokens) / float64(len(blocks))
		sampled = sampled || len(blocks) < sc.Translatable
		sc.SourceTokens = int(math.Round(rate * float64(sc.Translatable)))
		for j := range sc.Locales {
			li := &sc.Locales[j]
			stale := li.WouldStale
			if li.Drafts != nil {
				stale += *li.Drafts
			}
			if stale == 0 {
				continue
			}
			drafting, err := src.draftRate(ctx, sc.Collection, li.Locale, blocks[:min(stale, len(blocks))])
			if err != nil {
				return err
			}
			if drafting == 0 {
				drafting = rate
			}
			li.TokenEstimate = int(math.Round(drafting * float64(stale)))
		}
	}
	if sampled {
		ans.Notes = append(ans.Notes, fmt.Sprintf(
			"Token estimates are priced from up to %d blocks per collection, as `kapi up --plan` prices a block, before content-memory reuse.", impactSample))
	}
	return nil
}

// draftRate is the mean number of tokens that drafting one of the blocks takes,
// or 0 where the venue does not count its requests. The blocks are as many as
// the change makes stale, because a request with few texts takes more tokens
// for each.
func (s Sources) draftRate(ctx context.Context, collection, locale string, blocks []*blockstore.Block) (float64, error) {
	if s.Drafting == nil {
		return 0, nil
	}
	counter, err := s.Drafting(ctx, collection, locale)
	if err != nil || counter == nil {
		return 0, err
	}
	for _, b := range blocks {
		counter.Add(b.Properties.File, model.NewRunsBlock(b.ID, b.SourceRuns()))
	}
	return float64(counter.Total()) / float64(len(blocks)), nil
}

// sampleBlocks reads the first translatable blocks of a collection, at most
// impactSample of them.
func sampleBlocks(ctx context.Context, store blockstore.Store, collection string) ([]*blockstore.Block, error) {
	sess, err := store.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	yes := true
	var blocks []*blockstore.Block
	for b, err := range sess.Blocks(blockstore.BlockFilter{Collection: collection, Translatable: &yes, Limit: impactSample}) {
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, b)
	}
	return blocks, nil
}

func totalScopes(ans *ImpactAnswer) {
	t := ImpactTotals{}
	drafts := false
	for _, sc := range ans.Scopes {
		if sc.Changed {
			t.Collections++
			t.Blocks += sc.Blocks
		}
		for _, li := range sc.Locales {
			t.WouldStale += li.WouldStale
			t.AlreadyStale += li.AlreadyStale
			t.Unstamped += li.Unstamped
			t.TokenEstimate += li.TokenEstimate
			if li.Drafts != nil {
				drafts = true
				if t.Drafts == nil {
					t.Drafts = new(0)
				}
				*t.Drafts += *li.Drafts
			}
		}
	}
	if !drafts {
		t.Drafts = nil
	}
	ans.Totals = t
}
