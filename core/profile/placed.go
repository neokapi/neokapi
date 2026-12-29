package profile

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
)

// PlacementsConfigKey is the tool config key a host injects a file's
// placements under. Every producer that stamps a governance context takes it,
// so a block a recipe selector places at a point of its own is drafted, and
// stamped, under that point's governance.
const PlacementsConfigKey = "placements"

// Governance is what governs a producer at one point: the voice profile, the
// term rules, the constraint in force, and the point as the content memory
// names it.
type Governance struct {
	Profile     *VoiceProfile
	TermRules   []TermRule
	Constraints constraint.Constraint
	Point       string
	// KeepSpansFrom are further voice profiles whose keep_span rules hold
	// beside Profile's: for a block at several points, the voice of each
	// (PlacedAt).
	KeepSpansFrom []*VoiceProfile
}

// KeepSpans returns the keep_span rules g holds for the target language: its
// own voice's and those of KeepSpansFrom, each rule once.
func (g Governance) KeepSpans(targetLocale string) []Constraint {
	var out []Constraint
	seen := map[string]bool{}
	for _, p := range append([]*VoiceProfile{g.Profile}, g.KeepSpansFrom...) {
		if p == nil {
			continue
		}
		for _, c := range KeepSpanRules(p.AtLocale(model.LocaleID(targetLocale))) {
			key, err := json.Marshal(c)
			if err != nil || seen[string(key)] {
				continue
			}
			seen[string(key)] = true
			out = append(out, c)
		}
	}
	return out
}

// Placement is one point a content item's selectors place blocks at
// (project.BlockPlacements): the selectors that name it, and the governance
// resolved there.
type Placement struct {
	Rules []constraint.BlockRule
	Governance
}

// Matches reports whether the block sits at the placement.
func (p Placement) Matches(b constraint.BlockRef) bool {
	return slices.ContainsFunc(p.Rules, func(r constraint.BlockRule) bool { return r.Matches(b) })
}

// PlacedAt returns the governance a block is drafted under, given the file's
// own governance and the file's placements, and a key naming the result: the
// indexes of the placements the block sits at, empty for the file's own point.
// Two blocks with one key are drafted under one governance.
//
// A block no placement matches is drafted under the file's own governance. A
// block one placement matches is drafted under that placement's. A block at
// several points is drafted under the file's own voice and point, held to the
// strictest of the placements' constraints (constraint.Strictest), and to every
// term rule and keep_span rule in force at any of its points (UnionTermRules,
// KeepSpansFrom): a rule at any point applies. The choice of voice depends on no selector order. The check reports
// the conflict between the points' voices (voice.points-conflict), and a person
// decides which wording serves them all. The draft's origin names the voice it
// was drafted under (Governance.Profile).
//
// Every producer and the staleness gate call this one function, so a draft is
// stamped under the governance the gate recomputes.
func PlacedAt(own Governance, placements []Placement, b constraint.BlockRef) (Governance, string) {
	var at []int
	for i, p := range placements {
		if p.Matches(b) {
			at = append(at, i)
		}
	}
	switch len(at) {
	case 0:
		return own, ""
	case 1:
		return placements[at[0]].Governance, strconv.Itoa(at[0])
	}
	cs := make([]constraint.Constraint, len(at))
	keys := make([]string, len(at))
	rules := [][]TermRule{own.TermRules}
	for i, k := range at {
		cs[i] = placements[k].Constraints
		keys[i] = strconv.Itoa(k)
		rules = append(rules, placements[k].TermRules)
	}
	g := own
	g.Constraints = constraint.Strictest(cs...)
	g.TermRules = UnionTermRules(rules...)
	for _, k := range at {
		if p := placements[k].Profile; p != nil {
			g.KeepSpansFrom = append(g.KeepSpansFrom, p)
		}
	}
	return g, strings.Join(keys, ",")
}

// UnionTermRules returns the rules of every list, in order, each rule once. A
// rule that one list has for the languages themselves is not marked
// FromLanguage, whatever the other lists have.
func UnionTermRules(lists ...[]TermRule) []TermRule {
	var out []TermRule
	at := map[string]int{}
	for _, list := range lists {
		for _, r := range list {
			key, err := json.Marshal(r)
			if err != nil {
				continue
			}
			if i, seen := at[string(key)]; seen {
				out[i].FromLanguage = out[i].FromLanguage && r.FromLanguage
				continue
			}
			at[string(key)] = len(out)
			out = append(out, r)
		}
	}
	return out
}

// Stamp is the governance a producer records on a target it writes
// (GovernanceContext): the profile, its revision and the context fingerprint.
type Stamp struct {
	ProfileID      string
	ProfileVersion string
	ContextFP      string
	// OwnFP is ContextFP under the rules of the two languages themselves
	// (OwnTermRules), and equal to it when no other rule holds. A target
	// stamped with it is current: a word from a language beneath does not
	// supersede a translation made without it.
	OwnFP string
	// VoiceLocale is the language the voice was resolved for
	// (VoiceProfile.ResolvedLocale), empty with no voice. A producer records it
	// beside the fingerprint (model.Origin.VoiceLocale).
	VoiceLocale model.LocaleID
	// Earlier are ContextFP and OwnFP under the voice as earlier versions of
	// kapi resolved it for the language (VoiceProfile.EarlierReadings), and
	// empty where they are the same. Fingerprints reads them.
	Earlier [2]EarlierStamp
}

// EarlierStamp is what an earlier version of kapi stamped a target with.
type EarlierStamp struct{ ContextFP, OwnFP string }

// StampOf is the stamp of g for the target language.
func StampOf(g Governance, targetLocale string) Stamp {
	id, version, fp := g.Context(targetLocale)
	s := Stamp{ProfileID: id, ProfileVersion: version, VoiceLocale: g.Profile.ResolvedLocale()}
	s.ContextFP, s.OwnFP = fp, g.ownContext(fp, targetLocale)
	for i, voice := range g.Profile.EarlierReadings() {
		g.Profile = voice
		if _, _, fp = g.Context(targetLocale); fp != s.ContextFP {
			s.Earlier[i] = EarlierStamp{fp, g.ownContext(fp, targetLocale)}
		}
	}
	return s
}

// ownContext is the context fingerprint of g under the rules of the two
// languages themselves (OwnTermRules). fp is the one under all its rules.
func (g Governance) ownContext(fp, targetLocale string) string {
	own := OwnTermRules(g.TermRules)
	if len(own) == len(g.TermRules) {
		return fp
	}
	g.TermRules = own
	_, _, fp = g.Context(targetLocale)
	return fp
}

// Fingerprints returns the context fingerprints that a current target can have,
// ContextFP first and each one once. voiceLocale is the language its voice was
// resolved for (model.Origin.VoiceLocale).
//
// A target with no such language was made by a version of kapi that left out
// what a voice sets for a language, or some of it, or under no voice. It is
// judged by the voice as that version resolved it, so the part supersedes no
// translation that was made before it applied. The current fingerprints hold for
// it as well: a decision on the target can have been recorded since.
func (s Stamp) Fingerprints(voiceLocale model.LocaleID) []string {
	fps := []string{s.ContextFP, s.OwnFP}
	if voiceLocale == "" {
		for _, e := range s.Earlier {
			if e != (EarlierStamp{}) {
				fps = append(fps, e.ContextFP, e.OwnFP)
			}
		}
	}
	out := fps[:0:0]
	for _, fp := range fps {
		if !slices.Contains(out, fp) {
			out = append(out, fp)
		}
	}
	return out
}

// Governs reports whether a target with the context fingerprint fp and the voice
// locale voiceLocale is current under this context. fb is the review feedback of
// its unit, which a draft made under it has in its fingerprint
// (tool.FeedbackFingerprint).
func (s Stamp) Governs(fp string, voiceLocale model.LocaleID, fb tool.UnitReviewFeedback) bool {
	return slices.ContainsFunc(s.Fingerprints(voiceLocale), func(have string) bool {
		return fp == tool.FeedbackFingerprint(have, fb)
	})
}

// Served is the origin a producer records on a block that it gives a stored
// target: origin, the one of a target it makes now, with the governing context
// that the stored one was made under while that is current (Governs).
func (s Stamp) Served(origin model.Origin, stored blockstore.TargetOverlay, fb tool.UnitReviewFeedback) model.Origin {
	if s.Governs(stored.ContextFingerprint(), stored.VoiceLocale(), fb) {
		origin.ContextFingerprint, origin.VoiceLocale = stored.ContextFingerprint(), stored.VoiceLocale()
	}
	return origin
}

// HasWordsBeneath reports whether fp is a fingerprint of this context with the
// words of a language beneath in it. A draft made under review feedback has
// another fingerprint (tool.FeedbackFingerprint) and is not counted.
func (s Stamp) HasWordsBeneath(fp string) bool {
	return s.ContextFP != s.OwnFP && (fp == s.ContextFP ||
		slices.ContainsFunc(s.Earlier[:], func(e EarlierStamp) bool { return e.ContextFP != "" && fp == e.ContextFP }))
}

// Context is the governing context g stamps for the target language: the
// voice, term rules and limit through GovernanceContext, and the keep_span
// rules of KeepSpansFrom (KeepSpansContext), which mask the draft as well.
func (g Governance) Context(targetLocale string) (profileID, profileVersion, contextFP string) {
	profileID, profileVersion, contextFP = GovernanceContext(g.Profile, g.TermRules, g.Constraints.For(targetLocale))
	return profileID, profileVersion, KeepSpansContext(contextFP, g.KeepSpansFrom, targetLocale)
}

// KeepSpansContext folds the keep_span rules of the voices in from, resolved
// for the target language, into a context fingerprint. With no such rule it
// returns fp unchanged, so a block whose other points keep no span is stamped
// as its own point stamps it. The producers stamp through it and the staleness
// gate recomputes through it, so a keep_span change at any of a block's points
// makes its draft stale.
func KeepSpansContext(fp string, from []*VoiceProfile, targetLocale string) string {
	spans := Governance{KeepSpansFrom: from}.KeepSpans(targetLocale)
	if len(spans) == 0 {
		return fp
	}
	b, err := json.Marshal(spans)
	if err != nil {
		return fp
	}
	return tool.OverlayConfigFingerprint(fp, "keep_spans", string(b))
}

// PlacedStamps answers the stamp a producer records for each block: the
// stamp of the governance the block is drafted under (PlacedAt). It computes
// each distinct stamp once and is safe for concurrent use.
type PlacedStamps struct {
	own        Governance
	placements []Placement
	locale     string

	mu    sync.Mutex
	cache map[string]Stamp
}

// NewPlacedStamps returns the stamps for a file governed by own, with the
// given placements, for the target language.
func NewPlacedStamps(own Governance, placements []Placement, targetLocale string) *PlacedStamps {
	return &PlacedStamps{own: own, placements: placements, locale: targetLocale,
		cache: map[string]Stamp{"": StampOf(own, targetLocale)}}
}

// Translates reports whether the block is translated: false when a context
// file keeps it as written (`translate: false`), for the file, its folder or
// the block's entry, at the point the block is placed at.
func (s *PlacedStamps) Translates(b constraint.BlockRef) bool {
	g := s.own
	if len(s.placements) > 0 {
		g, _ = PlacedAt(s.own, s.placements, b)
	}
	return g.Constraints.AtBlock(b).Translates()
}

// Own is the stamp at the file's own point.
func (s *PlacedStamps) Own() Stamp { return s.For(constraint.BlockRef{}) }

// For is the stamp for the block.
func (s *PlacedStamps) For(b constraint.BlockRef) Stamp {
	key := ""
	var g Governance
	if len(s.placements) > 0 {
		g, key = PlacedAt(s.own, s.placements, b)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.cache[key]; ok {
		return st
	}
	st := StampOf(g, s.locale)
	s.cache[key] = st
	return st
}
