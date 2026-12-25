package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/workspace"
)

// contextUsage counts, for each suggestion and each established rule a check of
// the whole project meets, how often the content writes the preferred form and
// how often it writes a form the rule avoids. The counts are recorded as usage
// signals when the check ends. For a suggestion they add to its standing, and
// content moving to an avoided form counts against it (core/contextop
// settling). For an established rule they are what the digest reads as drift:
// content moving away from the rule after it came into force.
type contextUsage struct {
	mu sync.Mutex
	// byTerm maps the form a rule avoids first to the newest suggestion
	// stating it, the one the resolution answers with.
	byTerm map[string]contextop.Record
	// established are the project's rules in force, counted wherever their
	// scope covers the point a text sits at.
	established []contextop.Record
	counts      map[string]*usageCount
	// space types the project's axes, so a rule scoped to a region is
	// counted at a country inside it.
	space axis.Space
	match map[string][2]*regexp.Regexp
	// root is the usage a fork counts for, which holds the matchers every
	// fork shares; nil for a usage that is no fork.
	root *contextUsage
	// matchMu guards match on a usage that is no fork.
	matchMu sync.Mutex
}

// usageCount is one suggestion's uses in the content a check read.
type usageCount struct {
	record              contextop.Record
	preferred, rejected int
}

// newContextUsage indexes the suggestions and the established rules a check of
// one project can meet at the instant at. A rule outside its window holds
// nowhere then, so content writing its forms is no evidence about it.
func newContextUsage(records []contextop.Record, project workspace.ProjectKey, space axis.Space, at time.Time) *contextUsage {
	u := &contextUsage{byTerm: map[string]contextop.Record{}, counts: map[string]*usageCount{}, match: map[string][2]*regexp.Regexp{}, space: space}
	for _, r := range records {
		rule, ok := r.CheckedRule()
		if !ok || rule.Replacement == "" || r.Project != project || !r.Kind.Bears() || !r.Scope.InForce(at) {
			continue
		}
		if r.Established && r.Status == optypes.StatusEstablished {
			u.established = append(u.established, r)
			continue
		}
		if !r.Status.Advisory() || r.Established {
			continue
		}
		if key := suggestionKey(rule.Term); key != "" {
			if _, held := u.byTerm[key]; !held {
				u.byTerm[key] = r
			}
		}
	}
	return u
}

// empty reports a project with nothing to count.
func (u *contextUsage) empty() bool {
	return u == nil || (len(u.byTerm) == 0 && len(u.established) == 0)
}

// count adds one text's uses of the advisory rules in force where it sits.
func (u *contextUsage) count(advisory []profile.TermRule, text string) {
	if u == nil || len(u.byTerm) == 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, rule := range advisory {
		key := suggestionKey(rule.Term)
		r, ok := u.byTerm[key]
		if !ok {
			continue
		}
		u.add(r, rule, text)
	}
}

// countEstablished adds one text's uses of the established rules whose scope
// covers the point at the coordinates given.
func (u *contextUsage) countEstablished(coordinates map[string]string, text string) {
	if u == nil || len(u.established) == 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, r := range u.established {
		if !r.Scope.CoversIn(u.space, coordinates) {
			continue
		}
		rule, _ := r.Rule()
		u.add(r, rule, text)
	}
}

// add counts one rule's forms in one text. The caller holds the lock.
func (u *contextUsage) add(r contextop.Record, rule profile.TermRule, text string) {
	m := u.matchers(r, rule)
	preferred, rejected := countUses(text, m[0]), countUses(text, m[1])
	if preferred == 0 && rejected == 0 {
		return
	}
	c := u.counts[r.ID]
	if c == nil {
		c = &usageCount{record: r}
		u.counts[r.ID] = c
	}
	c.preferred += preferred
	c.rejected += rejected
}

// matchers returns the preferred and the avoided form matchers of one rule,
// compiled once for the usage and every fork of it.
func (u *contextUsage) matchers(r contextop.Record, rule profile.TermRule) [2]*regexp.Regexp {
	owner := u
	if u.root != nil {
		owner = u.root
	}
	owner.matchMu.Lock()
	defer owner.matchMu.Unlock()
	m, ok := owner.match[r.ID]
	if !ok {
		m = [2]*regexp.Regexp{
			rulesview.FormMatcher([]string{rule.Replacement}, rule.MatchesCase()),
			rulesview.FormMatcher(append([]string{rule.Term}, rule.Forms...), rule.MatchesCase()),
		}
		owner.match[r.ID] = m
	}
	return m
}

// fork returns a usage that counts against u's suggestions and rules and
// keeps its own counts, so one file's counts can be kept apart and added to u
// with absorb. A nil usage forks to nil.
func (u *contextUsage) fork() *contextUsage {
	if u == nil {
		return nil
	}
	return &contextUsage{byTerm: u.byTerm, established: u.established, counts: map[string]*usageCount{}, space: u.space, root: u}
}

// usageDelta is the uses of one rule's forms that one file's texts write.
type usageDelta struct {
	ID        string `json:"id"`
	Preferred int    `json:"preferred"`
	Rejected  int    `json:"rejected"`
}

// deltas lists the counts u holds, by rule id.
func (u *contextUsage) deltas() []usageDelta {
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]usageDelta, 0, len(u.counts))
	for id, c := range u.counts {
		out = append(out, usageDelta{ID: id, Preferred: c.preferred, Rejected: c.rejected})
	}
	slices.SortFunc(out, func(a, b usageDelta) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// absorb adds counts a fork of u, or a fork of a usage with the same index
// (indexFingerprint), recorded. A count for a rule u does not index is
// dropped.
func (u *contextUsage) absorb(deltas []usageDelta) {
	if u == nil || len(deltas) == 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, d := range deltas {
		c := u.counts[d.ID]
		if c == nil {
			r, ok := u.record(d.ID)
			if !ok {
				continue
			}
			c = &usageCount{record: r}
			u.counts[d.ID] = c
		}
		c.preferred += d.Preferred
		c.rejected += d.Rejected
	}
}

// record returns the suggestion or the established rule u indexes under id.
func (u *contextUsage) record(id string) (contextop.Record, bool) {
	for _, r := range u.byTerm {
		if r.ID == id {
			return r, true
		}
	}
	for _, r := range u.established {
		if r.ID == id {
			return r, true
		}
	}
	return contextop.Record{}, false
}

// indexFingerprint is a digest of the suggestions and rules u counts, so
// counts recorded against one index are added only to a usage with the same
// one. A nil usage has the fingerprint "".
func (u *contextUsage) indexFingerprint() string {
	if u == nil {
		return ""
	}
	b, err := json.Marshal(struct {
		ByTerm      map[string]contextop.Record `json:"by_term"`
		Established []contextop.Record          `json:"established"`
	}{u.byTerm, u.established})
	if err != nil {
		return unfingerprinted
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// countUses counts the uses of a form in a text.
func countUses(text string, re *regexp.Regexp) int {
	if re == nil {
		return 0
	}
	return len(re.FindAllStringIndex(text, -1))
}

// usageActor is who records usage counts: the check that counted them.
var usageActor = optypes.Actor{Kind: optypes.ActorTool, Name: "check"}

// recordContextUsage records the counts a whole-project check gathered as
// usage signals, and brings the stores in line with what they settle. A signal
// only adds to standing or counts against a rule, so it establishes nothing;
// against a rule settled on evidence it takes the rule back out of force.
//
// A rule's counts are recorded only when they differ from the latest ones
// recorded for it. Standing and drift read the latest recorded counts, so a run
// over unchanged content adds nothing to the log, however often it runs.
//
// Every failure is swallowed: a count is advice, and not worth failing a check
// to record.
func (a *App) recordContextUsage(ctx context.Context, recipe string, u *contextUsage) {
	if u == nil || len(u.counts) == 0 || recipe == "" {
		return
	}
	s, err := a.contextOps(ctx, recipe)
	if err != nil {
		return
	}
	before, err := s.ledger.Records(ctx, contextop.Filter{Project: s.key, Subjects: true})
	if err != nil {
		return
	}
	signals, err := s.ledger.Records(ctx, contextop.Filter{Project: s.key, Kinds: []contextop.Kind{contextop.KindSignal}})
	if err != nil {
		return
	}
	// latest is the newest usage count recorded for each rule. Records come
	// newest first, so the first one seen per rule is it.
	latest := map[string]*contextop.Signal{}
	for _, r := range signals {
		if r.Signal == nil || r.Signal.Source != contextop.SignalUsage || !r.Status.Answers() {
			continue
		}
		if _, seen := latest[r.Target]; !seen {
			latest[r.Target] = r.Signal
		}
	}
	ids := make([]string, 0, len(u.counts))
	for id := range u.counts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		c := u.counts[id]
		if prev := latest[id]; prev != nil && prev.Within == "" && prev.Preferred == c.preferred && prev.Rejected == c.rejected {
			continue
		}
		if _, err := s.ledger.Append(ctx, contextop.Record{
			Actor:   usageActor,
			Kind:    contextop.KindSignal,
			Target:  id,
			Project: c.record.Project,
			Signal:  &contextop.Signal{Source: contextop.SignalUsage, Preferred: c.preferred, Rejected: c.rejected},
		}); err != nil {
			return
		}
	}
	_, _ = s.reconcile(ctx, before)
}

// countProjectUsage reads the source content a `kapi up` run converged and
// records how it writes each suggestion's and each established rule's forms, as
// a whole-project check does. A project with neither reads nothing. Every failure is swallowed, for
// the reason recordContextUsage gives.
func (a *App) countProjectUsage(ctx context.Context, cmd Command, recipe string, files []project.ResolvedFile) {
	rules, err := a.newContextRules(cmd, recipe)
	if err != nil || rules == nil {
		return
	}
	usage := newContextUsage(rules.records, rules.key, rules.proj.AxisSpace(), a.GovernanceInstant())
	if usage.empty() {
		return
	}
	formats, err := a.newCheckFormats(cmd)
	if err != nil {
		return
	}
	for _, rf := range files {
		point := project.GovernancePoint{Path: filepath.ToSlash(rf.Relative)}
		at, rerr := rules.at(point)
		if rerr != nil {
			continue
		}
		coordinates, cerr := rules.coordinatesAt(point)
		if cerr != nil || (len(at.Advisory) == 0 && len(usage.established) == 0) {
			continue
		}
		name, cfg := formats.forFile(a, rf.Path)
		blocks, berr := a.readBlocksAs(ctx, filepath.Dir(recipe), rf.Path, name, cfg, a.SourceLocale())
		if berr != nil {
			continue
		}
		for _, b := range blocks {
			usage.count(at.Advisory, b.SourceText())
			usage.countEstablished(coordinates, b.SourceText())
		}
	}
	a.recordContextUsage(ctx, recipe, usage)
}

// applyActor is who records that an agent's edit followed a suggestion: the
// apply that wrote it.
var applyActor = optypes.Actor{Kind: optypes.ActorTool, Name: "apply"}

// noteAgentEdits records that an agent's applied edits write the form a
// suggestion prefers, one signal per suggestion and file. It adds to the
// suggestion's standing and establishes nothing: an agent following a
// suggestion is no person's signal. Every failure is swallowed, as
// recordContextUsage's are.
func (a *App) noteAgentEdits(ctx context.Context, recipe string, actor optypes.Actor, texts map[string][]editWording) {
	if actor.Kind != optypes.ActorAgent || len(texts) == 0 {
		return
	}
	s, err := a.contextOps(ctx, recipe)
	if err != nil {
		return
	}
	records, err := s.ledger.Records(ctx, contextop.Filter{Project: s.key, Subjects: true})
	if err != nil {
		return
	}
	usage := newContextUsage(records, s.key, s.proj.AxisSpace(), a.GovernanceInstant())
	if len(usage.byTerm) == 0 {
		return
	}
	files := make([]string, 0, len(texts))
	for file := range texts {
		files = append(files, file)
	}
	sort.Strings(files)
	for _, file := range files {
		rel := file
		if filepath.IsAbs(file) {
			rel = relSlash(s.root, file)
		}
		_, point := s.basisAt([]optypes.Evidence{{Path: rel}})
		for _, key := range slices.Sorted(maps.Keys(usage.byTerm)) {
			r := usage.byTerm[key]
			rule, _ := r.Rule()
			if !r.Scope.CoversIn(s.proj.AxisSpace(), point.Coordinates) {
				continue
			}
			use := rulesview.FormMatcher([]string{rule.Replacement}, rule.MatchesCase())
			// Only the uses an edit introduced count: a use the text
			// already held before the edit is the files', not the edit's.
			n := 0
			for _, w := range texts[file] {
				n += max(0, countUses(w.After, use)-countUses(w.Before, use))
			}
			if n == 0 {
				continue
			}
			if _, err := s.ledger.Append(ctx, contextop.Record{
				Actor:   applyActor,
				Kind:    contextop.KindSignal,
				Target:  r.ID,
				Project: r.Project,
				Signal: &contextop.Signal{
					Source: contextop.SignalApplied, Preferred: n, Within: rel, Session: actor.Session,
				},
			}); err != nil {
				return
			}
		}
	}
}
