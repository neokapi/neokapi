package host

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/tool"
)

// The staleness gate detects content produced or approved under superseded
// governing context.
//
// Producers record model.Origin.ContextFingerprint from the voice guidance and
// term rules supplied to them. The gate compares it with the context resolved
// for each file. Staleness can fail a release gate, never an ordinary build.
//
// The comparison uses state.UnitState.GoverningBasis: an approval's fingerprint
// when present, otherwise the producer's stamp. Approval under the current
// context clears staleness; rejection leaves the producer's stamp in force.
//
// An empty fingerprint matches an ungoverned context. Under a governing
// context, a target without one (older or hand-written content) is reported
// and never failed.

// gateStaleness is the gate's id. There is no flag to tune it, because a stamp
// either matches the context in force or it does not.
const gateStaleness = "staleness"

// stalenessScope is one (file, locale) pair's standing against the context
// governing it.
type stalenessScope struct {
	unit VerifyUnit
	// stale is how many of the scope's targets carry a superseded stamp, of
	// produced targets in total.
	stale int
	// redraftable is how many of the stale targets a tool produced and no
	// person decided: the ones a convergence pass drafts again. A decided
	// target is a person's wording, and a moved context sends it to review.
	redraftable int
	produced    int
	// moved names the ref component the divergence belongs to, and detail is
	// the human half of it.
	moved  ref.Component
	detail string
}

// verifyStaleness evaluates every produced target against the context governing
// its source file, and returns the gate result plus whether there was anything
// to judge at all.
//
// A project that holds no produced target contributes no gate row. Such a
// project has no stamp or decision in its state store and no stamped flow write
// in its block history. A row with no findings would read as a gate that ran
// and passed.
func (a *App) verifyStaleness(cmd Command, proj *project.KapiProject, root string, units []VerifyUnit, unread *UnreadSet) (verifyGateResult, bool, error) {
	gate := verifyGateResult{Gate: gateStaleness, Pass: true, Findings: []verifyFinding{}}
	scan, err := a.scanStaleness(cmd, proj, root, units, unread)
	if err != nil || !scan.recorded {
		return gate, false, err
	}

	for _, s := range scan.scopes {
		gate.Pass = false
		gate.Findings = append(gate.Findings, verifyFinding{
			Gate:   gateStaleness,
			File:   s.unit.DisplayPath,
			Locale: s.unit.Locale,
			Fails:  true,
			Message: fmt.Sprintf("%d of %d targets were produced under a superseded context: %s moved (%s)",
				s.stale, s.produced, s.moved, s.detail),
			Suggestion: "run `kapi up` to reproduce them under the context now in force",
		})
	}

	// The informational half, once for the run rather than once per file: it is
	// a statement about the project's history, and repeating it per scope would
	// bury the findings that are actually actionable.
	if scan.unstamped > 0 {
		gate.Findings = append(gate.Findings, verifyFinding{
			Gate:       gateStaleness,
			Message:    fmt.Sprintf("%d targets have no governing-context stamp, produced before the stamp existed or written by hand", scan.unstamped),
			Suggestion: "they are reported, never failed; the next `kapi up` stamps what it reproduces",
		})
	}

	// A store that records produced targets makes a gate row whether or not
	// they match a unit the project holds now; a block history that holds
	// changes makes one only when a flow's write answered for a unit, since
	// most of what it holds is not a produced target.
	return gate, scan.judged || scan.anyRecord, nil
}

// supersededTargets counts, per locale, the targets a tool produced, and no
// person decided, that the staleness gate holds to a superseded context: work
// a convergence pass owes, as an untranslated unit is, though coverage reads
// the target file and calls the locale complete.
func (a *App) supersededTargets(cmd Command, proj *project.KapiProject, root string, units []VerifyUnit, unread *UnreadSet) (map[string]int, error) {
	scan, err := a.scanStaleness(cmd, proj, root, units, unread)
	if err != nil || len(scan.scopes) == 0 {
		return nil, err
	}
	var out map[string]int
	for _, s := range scan.scopes {
		if s.redraftable == 0 {
			continue
		}
		if out == nil {
			out = map[string]int{}
		}
		out[s.unit.Locale] += s.redraftable
	}
	return out, nil
}

// stalenessScan is what scanStaleness found: the scopes holding superseded
// targets, the targets that carry no stamp, and whether there was anything to
// judge.
type stalenessScan struct {
	scopes    []stalenessScope
	unstamped int
	// judged reports a produced target matched a unit the project holds;
	// anyRecord that the state store records one at all; recorded that the
	// project has produced targets or a flow's writes to read.
	judged, anyRecord, recorded bool
}

// scanStaleness evaluates every produced target against the context governing
// its block: the scan the staleness gate reports and a convergence pass reads
// its owed work from.
func (a *App) scanStaleness(cmd Command, proj *project.KapiProject, root string, units []VerifyUnit, unread *UnreadSet) (stalenessScan, error) {
	ctx := CmdContext(cmd)
	var scan stalenessScan

	st, err := a.OpenProjectState(ctx, root)
	if err != nil {
		return scan, err
	}
	recorded, err := st.All(ctx)
	if err != nil {
		return scan, err
	}
	produced := producedTargets(recorded)
	byDocument := map[reviewDocument][]state.UnitState{}
	for _, u := range recorded {
		doc := reviewDocument{u.Scope, string(u.Variant.Locale)}
		byDocument[doc] = append(byDocument[doc], u)
	}
	source := model.LocaleID(a.SourceLocale())
	// The translations a flow wrote carry their producer's stamp in the block
	// history (host/loopbasis.go).
	loop := a.newLoopWrites(ctx, root)
	if len(produced) == 0 && !loop.recorded() {
		return scan, nil
	}
	scan.recorded, scan.anyRecord = true, len(produced) > 0

	current, err := newContextFingerprints(a, cmd, proj, root)
	if err != nil {
		return scan, err
	}
	defer current.close()

	docs := a.documentIndexOrEmpty(ctx, root)
	blocks := newSourceBlockCache(a, ctx)
	rf := a.newReviewFeedbackIndex(proj, root)
	unstamped := 0
	judged := false
	var scopes []stalenessScope

	for _, u := range units {
		bl, berr := blocks.forUnit(u)
		if unread.skipUnit(nil, berr, root, u) {
			continue
		}
		if berr != nil {
			return scan, berr
		}
		point := a.unitGovernancePoint(root, u)

		scope := stalenessScope{unit: u}
		document := docs.Scope(root, u.SourcePath)
		// A unit a reviewer rejected was drafted again under its feedback, and
		// the draft carries it in its stamp (tool.FeedbackFingerprint), so the
		// comparison folds in the feedback the unit has now: a rejection of
		// another draft makes that unit stale and no other.
		feedback, ferr := rf.forInputs(ctx, u.Locale, []string{u.SourcePath})
		if ferr != nil {
			return scan, ferr
		}
		rel := blockstore.SourceNamespace(root, u.SourcePath)
		// What the project recorded about each text, whatever name it had then.
		decided := followSources(byDocument[reviewDocument{document, u.Locale}], bl, source)
		drafted := followSources(loop.written(document, u.Locale), bl, source)
		for _, b := range bl {
			if !b.Translatable {
				continue
			}
			var p producedProvenance
			unit, ok := decided.Recorded(blockKey(b))
			if ok {
				p, ok = produced[reviewUnitKey(document, unit, u.Locale)]
			}
			// A rejection is about the draft it turned down. The draft on disk
			// is the one a pass wrote after it, and its own stamp answers.
			if !ok || p.rejected {
				if unit, ok = drafted.Recorded(blockKey(b)); ok {
					p, ok = loopProvenance(loop, document, unit, model.LocaleID(u.Locale))
				}
			}
			if !ok {
				// Nothing was produced here. Whether that is a gap is the ship
				// gate's question, and answering it twice in two vocabularies
				// is how two gates come to disagree.
				continue
			}
			// A block a recipe selector places at a point of its own was
			// drafted under that point's context.
			want, ferr := current.forBlock(ctx, point, u.Locale, b)
			if ferr != nil {
				return scan, ferr
			}
			unitFeedback := feedback[tool.FeedbackUnitKey(rel, blockKey(b))]
			if unitFeedback.Held {
				// Rejected tool.MaxRejections times: a person writes it, and the
				// loop has nothing to redraft.
				continue
			}
			judged = true
			scope.produced++
			switch {
			case want.produced(p.fingerprint, unitFeedback):
				// Produced under the context in force, an ungoverned one
				// included: both stamps are empty there.
			case p.fingerprint == "":
				unstamped++
			default:
				scope.stale++
				if !p.decided {
					scope.redraftable++
				}
				scope.moved, scope.detail = movedComponent(p.origin, want)
			}
		}
		if scope.stale > 0 {
			scopes = append(scopes, scope)
		}
	}

	scan.scopes, scan.unstamped, scan.judged = scopes, unstamped, judged
	return scan, nil
}

// loopProvenance is the provenance of the translation a flow last wrote for
// the block recorded as unit, from the producer's stamp the block history keeps
// for it. The gate reads the source alone, as it reads a record, so the latest
// change to the edition answers: a person's or an agent's carries no producer,
// and a write that carries no stamp is no provenance, as a record with none is
// not.
func loopProvenance(loop *loopWrites, document, unit string, locale model.LocaleID) (producedProvenance, bool) {
	row, ok := loop.last(document, unit, editionText(model.EditionKey{Locale: locale}.Canonical()))
	if !ok || row.Actor != string(change.ActorTool) || row.Producer == (model.Origin{}) {
		return producedProvenance{}, false
	}
	return producedProvenance{origin: row.Producer, fingerprint: row.Producer.ContextFingerprint}, true
}

// producedProvenance is what one record says about the governance of the target
// it describes: the fingerprint to judge (its governing basis) and the
// producer's own stamp, which carries the profile identity the divergence is
// attributed from.
type producedProvenance struct {
	origin      model.Origin
	fingerprint string
	// rejected marks a reviewer's rejection: it describes the draft it turned
	// down, not the one a later pass wrote over it.
	rejected bool
	// decided marks a person's decision on the target, which answers for it
	// in place of its producer.
	decided bool
}

// producedTargets indexes the state store by document, unit and locale, keeping
// only the records that carry PROVENANCE: a stamp saying what governed the
// target, or a decision saying a person judged it.
//
// A unit with neither is one the project has a record of and has not judged. It has
// no provenance to be stale, and counting it would report every untranslated
// string in the project as unstamped. The basis a convergence pass records for a
// target it wrote is not provenance either: it says which source the target
// translates, which is the drift question, and answering the governance question
// with it would report the whole project as produced under no context at all.
func producedTargets(recorded []state.UnitState) map[reviewUnit]producedProvenance {
	out := make(map[reviewUnit]producedProvenance, len(recorded))
	for _, u := range recorded {
		if u.Origin == (model.Origin{}) && u.Decision.ReviewState == "" {
			continue
		}
		out[reviewUnitKey(u.Scope, u.Unit, string(u.Variant.Locale))] = producedProvenance{
			origin: u.Origin, fingerprint: u.GoverningBasis(),
			rejected: u.Decision.ReviewState == ReviewDecisionRejected,
			decided:  u.Decision.ReviewState != "",
		}
	}
	return out
}

// governingContext is the context in force at one point, for one locale: the
// fingerprint a producer running there now would stamp, plus the profile stamp
// it would carry alongside it.
type governingContext struct {
	fingerprint string
	// own is fingerprint without the words of a language beneath
	// (coreprofile.Stamp.OwnFP).
	own            string
	profileID      string
	profileVersion string
}

// produced reports whether a target stamped with fingerprint, of a unit with
// the review feedback fb, was produced under this context. A target made
// without the words of a language beneath was.
func (g governingContext) produced(fingerprint string, fb tool.UnitReviewFeedback) bool {
	return fingerprint == tool.FeedbackFingerprint(g.fingerprint, fb) || fingerprint == tool.FeedbackFingerprint(g.own, fb)
}

// movedComponent attributes a divergence to a ref component, from the stamps a
// producer left.
//
// The fingerprint alone cannot say what moved. It folds the voice guidance and
// the terminology into one hash, so that targets written under one context
// fall stale together whichever half changed. The profile stamp beside it
// separates them: a changed profile id or revision is the context component,
// and an unchanged one with a moved fingerprint means the terminology moved.
func movedComponent(stamped model.Origin, want governingContext) (ref.Component, string) {
	switch {
	case stamped.Profile != want.profileID:
		return ref.ComponentContext, fmt.Sprintf("the governing voice profile is now %s, was %s",
			orNone(want.profileID), orNone(stamped.Profile))
	case stamped.ProfileVersion != want.profileVersion:
		return ref.ComponentContext, fmt.Sprintf("voice profile %s is now revision %s, was %s",
			orNone(want.profileID), orNone(want.profileVersion), orNone(stamped.ProfileVersion))
	default:
		return ref.ComponentTerms, "the terminology in force has changed since they were written"
	}
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// contextFingerprints resolves the context in force at a point, for a locale,
// once per pair.
//
// It resolves through exactly the ladder resolveProjectBindings uses, and folds
// through exactly the function every producer stamps with. That is the whole
// correctness condition of this gate: reproduce the inputs, not an
// approximation of them. A resolution that differed by one entry would report
// the entire project stale against a context nobody had touched.
type contextFingerprints struct {
	app     *App
	cmd     Command
	proj    *project.KapiProject
	root    string
	store   coreprofile.Store
	release func()
	cache   map[[4]string]governingContext
	// placements memoizes, per file point, the points its content item's
	// selectors place blocks at (blockPlacements).
	placements map[placementsKey]filePlacements
	// source is the language the project's content is written in, which the
	// term rules are derived from. Empty is the App's (SourceLocale).
	source string
}

func newContextFingerprints(a *App, cmd Command, proj *project.KapiProject, root string) (*contextFingerprints, error) {
	a.AttachContextAssets(CmdContext(cmd), root, proj)
	store, release, err := a.VoiceLookupStore(cmd)
	if err != nil {
		return nil, err
	}
	return &contextFingerprints{
		app: a, cmd: cmd, proj: proj, root: root, store: store, release: release,
		cache: map[[4]string]governingContext{},
	}, nil
}

// close releases the voice store, if this run opened one of its own. Inside a
// project the store is the shared pool's and the release is a no-op.
func (c *contextFingerprints) close() {
	if c != nil && c.release != nil {
		c.release()
	}
}

// governanceAt is the governance at the point marker names: the file's own
// for the empty marker, else the placement's.
func (fp filePlacements) governanceAt(marker string) coreprofile.Governance {
	for _, p := range fp.placements {
		if p.Point == marker {
			return p.Governance
		}
	}
	return fp.own
}

// filePlacements is a file's placements as the gate reads them: the
// file's own governance and each placement's, with the point each names
// under the marker PlacedAt hands back in Governance.Point.
type filePlacements struct {
	own        coreprofile.Governance
	placements []coreprofile.Placement
	points     map[string]project.GovernancePoint
}

// placementsKey names a file's placements for one locale: the term rules
// at each point are resolved per locale.
type placementsKey struct {
	point  project.GovernancePoint
	locale string
}

// blockPlacements resolves the placements of the file at point for the
// locale, once per pair: the constraint and the term rules at the file's
// point and at each placement, and the voice at each, which are what PlacedAt
// combines. A run outside
// a project, or a file whose content item places nothing, has none.
func (c *contextFingerprints) blockPlacements(ctx context.Context, point project.GovernancePoint, locale string) (filePlacements, error) {
	key := placementsKey{point, locale}
	if fp, ok := c.placements[key]; ok {
		return fp, nil
	}
	var fp filePlacements
	if c.proj != nil {
		if places := c.proj.BlockPlacements(point); len(places) > 0 {
			governance := func(at project.GovernancePoint, marker string) (coreprofile.Governance, error) {
				rc, err := c.proj.ResolveGovernanceFor(at)
				if err != nil {
					return coreprofile.Governance{}, err
				}
				rules, err := c.app.resolveTermRulesIn(c.cmd, c.proj, c.root, c.sourceLocale(), locale, at)
				if err != nil {
					return coreprofile.Governance{}, err
				}
				voice, _, found, err := c.app.resolveVoiceForGovernance(ctx, c.root, c.store, rc, VoiceResolveOptions{Store: c.store, Point: at})
				if err != nil {
					return coreprofile.Governance{}, err
				}
				if !found {
					voice = nil
				}
				return coreprofile.Governance{Profile: voice, Constraints: rc.Constraints, TermRules: rules, Point: marker}, nil
			}
			var err error
			if fp.own, err = governance(point, ""); err != nil {
				return filePlacements{}, err
			}
			fp.points = map[string]project.GovernancePoint{"": point}
			for _, place := range places {
				at := place.At(point)
				g, err := governance(at, place.Channel)
				if err != nil {
					return filePlacements{}, err
				}
				fp.points[place.Channel] = at
				fp.placements = append(fp.placements, coreprofile.Placement{Rules: place.Rules, Governance: g})
			}
		}
	}
	if c.placements == nil {
		c.placements = map[placementsKey]filePlacements{}
	}
	c.placements[key] = fp
	return fp, nil
}

// sourceLocale is the language the term rules are derived from.
func (c *contextFingerprints) sourceLocale() string {
	if c.source != "" {
		return c.source
	}
	return c.app.SourceLocale()
}

// forBlock resolves the context a block's target was produced under. That is the
// context at the file's point. A block a recipe selector places elsewhere has
// the context the producers drafted it under (coreprofile.PlacedAt): the voice
// of the point PlacedAt names, with the constraint, the term rules and the
// keep_span rules it combines.
func (c *contextFingerprints) forBlock(ctx context.Context, point project.GovernancePoint, locale string, b *model.Block) (governingContext, error) {
	fp, err := c.blockPlacements(ctx, point, locale)
	if err != nil || len(fp.placements) == 0 {
		if err != nil {
			return governingContext{}, err
		}
		return c.at(ctx, point, locale)
	}
	g, placed := coreprofile.PlacedAt(fp.own, fp.placements, constraint.BlockOf(b))
	if placed == "" {
		return c.at(ctx, point, locale)
	}
	at := fp.points[g.Point]
	key := [4]string{at.Collection, at.Path, at.Channel + "\x00" + placed, locale}
	if gc, ok := c.cache[key]; ok {
		return gc, nil
	}
	rc, err := c.proj.ResolveGovernanceFor(at)
	if err != nil {
		return governingContext{}, err
	}
	combined := *rc
	combined.Constraints = g.Constraints
	// The term rules PlacedAt combines past the ones at the point it names,
	// in the order it combines them.
	own := coreprofile.UnionTermRules(fp.governanceAt(g.Point).TermRules)
	extra := coreprofile.UnionTermRules(own, g.TermRules)[len(own):]
	gc, err := c.resolveWith(ctx, at, &combined, locale, extra)
	if err != nil {
		return governingContext{}, err
	}
	// The keep_span rules of the other points' voices masked the draft too.
	gc.fingerprint = coreprofile.KeepSpansContext(gc.fingerprint, g.KeepSpansFrom, locale)
	gc.own = coreprofile.KeepSpansContext(gc.own, g.KeepSpansFrom, locale)
	c.cache[key] = gc
	return gc, nil
}

func (c *contextFingerprints) at(ctx context.Context, point project.GovernancePoint, locale string) (governingContext, error) {
	key := [4]string{point.Collection, point.Path, point.Channel, locale}
	if g, ok := c.cache[key]; ok {
		return g, nil
	}
	var rc *project.ResolvedGovernance
	if c.proj != nil {
		var err error
		if rc, err = c.proj.ResolveGovernanceFor(point); err != nil {
			return governingContext{}, err
		}
	}
	g, err := c.resolve(ctx, point, rc, locale)
	if err != nil {
		return governingContext{}, err
	}
	c.cache[key] = g
	return g, nil
}

// resolve folds the context at point, governed by rc, for the locale.
func (c *contextFingerprints) resolve(ctx context.Context, point project.GovernancePoint, rc *project.ResolvedGovernance, locale string) (governingContext, error) {
	return c.resolveWith(ctx, point, rc, locale, nil)
}

// resolveWith is resolve with term rules in force past the point's own.
func (c *contextFingerprints) resolveWith(ctx context.Context, point project.GovernancePoint, rc *project.ResolvedGovernance, locale string, extra []coreprofile.TermRule) (governingContext, error) {
	g, _, err := c.app.governingContextAt(ctx, c.cmd, c.proj, c.root, c.store, c.sourceLocale(), point, rc, locale, extra)
	return g, err
}

// sourceBlockCache reads each source file once for a run. Two locales of one
// file ask the same question of the same bytes, and a project's content is read
// enough times by one gate run already.
type sourceBlockCache struct {
	app    *App
	ctx    context.Context
	blocks map[string][]*model.Block
}

func newSourceBlockCache(a *App, ctx context.Context) *sourceBlockCache {
	return &sourceBlockCache{app: a, ctx: ctx, blocks: map[string][]*model.Block{}}
}

// forUnit reads a unit's source file under the format and reader config the
// recipe declares for it, the binding the run that produced its targets read
// it under.
func (s *sourceBlockCache) forUnit(u VerifyUnit) ([]*model.Block, error) {
	if b, ok := s.blocks[u.SourcePath]; ok {
		return b, nil
	}
	b, err := s.app.readSource(s.ctx, u)
	if err != nil {
		return nil, err
	}
	s.blocks[u.SourcePath] = b
	return b, nil
}
