package server

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/review"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// When a pull request merges into the tracked branch, nothing of its overlay
// is merged into main: the push on main after the merge brings the content,
// and content memory recycles there the translations it recycled in the
// overlay (#4487, stage 6). What a reviewer decided on those recycled
// translations in the overlay is the one thing main would otherwise lose, so
// it is carried onto main's decision ledger.
//
// Main takes a carried decision only as it would take the same decision made
// on main:
//   - the record is an approval that holds a verdict
//     (venue.UnitDecision.CarriesVerdict) or a rejection;
//   - it blesses the translation the overlay holds, which content memory
//     recycled; main drafts its own in place of one drafted in the overlay;
//   - main holds the block with the source the overlay held and the same
//     translation (its target revision is the one the decision blesses);
//   - the server recorded it as written by a member's authenticated review
//     action in the overlay (platstore.DecisionProvenance.ReviewedBy). The
//     decider the record names is never read: a client names it;
//   - that member is still a member of the project's workspace, holds main's
//     review permission for the language now, and passes the
//     separation-of-duties gate on main's block;
//   - main wrote no decision on the unit after the review, by the server's
//     clock. Main's newer decision stands.
//
// A carried record is rebuilt from the overlay's unit, variant, revision,
// review state, rung and note, attributed to the member's account, and
// stamped with the server's time.
//
// Main does not hold the content of a file the pull request added, or the
// new source of a string it changed, until main's next push, and holds no
// translation of it until content memory recycles one there. The overlay is
// deleted with the pull request, so a decision on such content is held as a
// pending carry (platstore.PendingCarry) with what the record is rebuilt
// from and the review the server recorded. Each time main's convergence
// goes quiet, and on an hourly sweep, the pending carries are judged again
// by the same gate. A record main takes or refuses is deleted; one main
// still cannot judge waits until platstore.PendingCarryExpiry, and is then
// dropped and logged. A decision on main's block with the overlay's source
// and another translation is refused, as at the merge.

// heldDecision is a decision from an overlay as main judges it: the record
// main would write, the source it was made against and the review the
// server recorded.
type heldDecision struct {
	overlay        string
	d              venue.UnitDecision
	sourceRevision string
	reviewedBy     string
	reviewedAt     time.Time
}

func (h heldDecision) key() platstore.DecisionKey {
	return platstore.DecisionKey{Item: h.d.ItemName, Unit: h.d.Unit, Variant: h.d.Variant}
}

func (h heldDecision) pending(projectID string) platstore.PendingCarry {
	return platstore.PendingCarry{
		ProjectID: projectID, Overlay: h.overlay,
		ItemName: h.d.ItemName, Unit: h.d.Unit, Variant: h.d.Variant,
		Revision: h.d.Revision, SourceRevision: h.sourceRevision,
		ReviewState: h.d.ReviewState, Status: h.d.Status, Note: h.d.Note,
		ReviewedBy: h.reviewedBy, ReviewedAt: h.reviewedAt,
	}
}

func heldFromPending(p platstore.PendingCarry) heldDecision {
	return heldDecision{
		overlay: p.Overlay,
		d: venue.UnitDecision{
			ProjectID: p.ProjectID, ItemName: p.ItemName, Unit: p.Unit, Variant: p.Variant,
			Revision: p.Revision, ReviewState: p.ReviewState, Status: p.Status, Note: p.Note,
		},
		sourceRevision: p.SourceRevision,
		reviewedBy:     p.ReviewedBy,
		reviewedAt:     p.ReviewedAt,
	}
}

// standingDecisions reports which of the decisions a pass judges are still the
// ones held. It is nil for decisions read from the overlay itself.
type standingDecisions func(ctx context.Context) (map[platstore.DecisionKey]bool, error)

// carryOutcome is what main made of a set of held decisions.
type carryOutcome struct {
	carried, dropped int
	// waiting are the decisions on content main does not hold yet.
	waiting []heldDecision
	// settled are the decisions main took or refused.
	settled []platstore.DecisionKey
}

// promoteOverlayDecisions carries an overlay's decisions on recycled
// translations onto main's ledger, and holds those on content main does not
// hold yet as pending carries. It reports how many main took, how many were
// dropped and how many are held.
func (s *Server) promoteOverlayDecisions(ctx context.Context, proj *platstore.Project, st *platstore.Stream) (carried, dropped, held int, err error) {
	ledger, ok := s.ContentStore.(platstore.DecisionStore)
	if !ok {
		return 0, 0, 0, errors.New("this server keeps no decision ledger")
	}
	blocks, ok := s.ContentStore.(platstore.BlockWriteStore)
	if !ok {
		return 0, 0, 0, errors.New("this server cannot read an overlay's blocks by key")
	}
	provenance, ok := s.ContentStore.(platstore.DecisionProvenanceStore)
	if !ok {
		return 0, 0, 0, errors.New("this server records no decision provenance")
	}
	decisions, err := ledger.ListUnitDecisions(ctx, proj.ID, st.Name)
	if err != nil {
		return 0, 0, 0, err
	}
	reviewed, err := provenance.DecisionProvenance(ctx, proj.ID, st.Name)
	if err != nil {
		return 0, 0, 0, err
	}
	byItem := map[string][]venue.UnitDecision{}
	for _, d := range decisions {
		if d.ItemName == "" || d.Unit == "" || !holdsVerdict(d) {
			continue
		}
		p := reviewed[platstore.DecisionKey{Item: d.ItemName, Unit: d.Unit, Variant: d.Variant}]
		if p.ReviewedBy == "" || p.ReviewedAt.IsZero() {
			dropped++
			logCarryDrop(ctx, proj.ID, st.Name, d, "no member's review action recorded the decision")
			continue
		}
		byItem[d.ItemName] = append(byItem[d.ItemName], d)
	}
	var list []heldDecision
	for _, item := range slices.Sorted(maps.Keys(byItem)) {
		ds := byItem[item]
		units := make([]string, 0, len(ds))
		for _, d := range ds {
			units = append(units, d.Unit)
		}
		inOverlay, err := blocks.ItemBlocks(ctx, proj.ID, st.Name, item, units)
		if err != nil {
			return 0, 0, 0, err
		}
		bySource := bySourceID(inOverlay)
		for _, d := range ds {
			sb := bySource[d.Unit]
			if !recycledAndBlessed(sb, d) {
				continue
			}
			p := reviewed[platstore.DecisionKey{Item: d.ItemName, Unit: d.Unit, Variant: d.Variant}]
			list = append(list, heldDecision{
				overlay: st.Name, d: d, sourceRevision: sb.SourceRevision,
				reviewedBy: p.ReviewedBy, reviewedAt: p.ReviewedAt,
			})
		}
	}
	out, err := s.carryOntoMain(ctx, proj, list, nil)
	if err != nil {
		return 0, 0, 0, err
	}
	if len(out.waiting) > 0 {
		pc, ok := platstore.PendingCarries(s.ContentStore)
		if !ok {
			for _, h := range out.waiting {
				logCarryDrop(ctx, proj.ID, st.Name, h.d, "main does not hold the content yet, and this server keeps no pending carries")
			}
			return out.carried, out.dropped + dropped + len(out.waiting), 0, nil
		}
		pending := make([]platstore.PendingCarry, 0, len(out.waiting))
		for _, h := range out.waiting {
			pending = append(pending, h.pending(proj.ID))
		}
		if err := pc.HoldPendingCarries(ctx, pending); err != nil {
			return out.carried, out.dropped + dropped, 0, err
		}
	}
	return out.carried, out.dropped + dropped, len(out.waiting), nil
}

// decidedSince is why a decision is not carried onto a unit whose own record
// on main stands against it.
const decidedSince = "main's own decision on the unit stands"

// mainStands reports whether main's own record of a held decision's unit
// stands against it (platstore.Verdict.Replaces).
func mainStands(onMain map[platstore.DecisionKey]platstore.DecisionProvenance, h heldDecision) bool {
	p, ok := onMain[h.key()]
	if !ok {
		return false
	}
	held := platstore.Verdict{Decision: p.Verdict, At: p.VerdictAt, Written: p.UpdatedAt}
	return !(platstore.Verdict{Decision: h.d, At: h.reviewedAt}).Replaces(held)
}

// carryOntoMain judges held decisions against main and writes those main
// takes onto its ledger. A decision on content main does not hold yet is
// returned as waiting; every other decision is settled, carried or dropped.
func (s *Server) carryOntoMain(ctx context.Context, proj *platstore.Project, list []heldDecision, standing standingDecisions) (carryOutcome, error) {
	var out carryOutcome
	if len(list) == 0 {
		return out, nil
	}
	blocks, ok := s.ContentStore.(platstore.BlockWriteStore)
	if !ok {
		return out, errors.New("this server cannot read main's blocks by key")
	}
	provenance, ok := s.ContentStore.(platstore.DecisionProvenanceStore)
	if !ok {
		return out, errors.New("this server records no decision provenance")
	}
	onMainBy, err := provenance.DecisionProvenance(ctx, proj.ID, mainStream)
	if err != nil {
		return out, err
	}
	drop := func(h heldDecision, why string) {
		out.dropped++
		out.settled = append(out.settled, h.key())
		logCarryDrop(ctx, proj.ID, h.overlay, h.d, why)
	}
	type candidate struct {
		h       heldDecision
		blockID string
	}
	byItem := map[string][]heldDecision{}
	for _, h := range list {
		byItem[h.d.ItemName] = append(byItem[h.d.ItemName], h)
	}
	byDecider := map[string][]candidate{}
	for _, item := range slices.Sorted(maps.Keys(byItem)) {
		hs := byItem[item]
		units := make([]string, 0, len(hs))
		for _, h := range hs {
			units = append(units, h.d.Unit)
		}
		onMain, err := blocks.ItemBlocks(ctx, proj.ID, mainStream, item, units)
		if err != nil {
			return out, err
		}
		mainBySource := bySourceID(onMain)
		for _, h := range hs {
			msb := mainBySource[h.d.Unit]
			if mainCannotJudgeYet(msb, h) {
				out.waiting = append(out.waiting, h)
				continue
			}
			switch {
			case platstore.TargetRevision(msb, model.LocaleID(h.d.Variant)) != h.d.Revision:
				drop(h, "main holds another translation")
			case mainStands(onMainBy, h):
				drop(h, decidedSince)
			default:
				byDecider[h.reviewedBy] = append(byDecider[h.reviewedBy], candidate{h: h, blockID: msb.Block.ID})
			}
		}
	}
	// A push can move the file a decision waits on, and drop the decision for
	// a later one at the new path. Main's blocks at that path are readable only
	// once the push has committed, so a decision judged against them is checked
	// again here. One that no longer stands is left for the next pass.
	if standing != nil && len(byDecider) > 0 {
		stands, err := standing(ctx)
		if err != nil {
			return out, err
		}
		for by, cands := range byDecider {
			byDecider[by] = slices.DeleteFunc(cands, func(c candidate) bool {
				if stands[c.h.key()] {
					return false
				}
				out.waiting = append(out.waiting, c.h)
				return true
			})
		}
	}
	// Then main's gate, once per decider, over main's blocks.
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var carry []platstore.CarriedDecision
	taken := map[platstore.DecisionKey]heldDecision{}
	for _, by := range slices.Sorted(maps.Keys(byDecider)) {
		cands := byDecider[by]
		blockIDs := make([]string, 0, len(cands))
		locales := make([]string, 0, len(cands))
		for _, c := range cands {
			blockIDs = append(blockIDs, c.blockID)
			if !slices.Contains(locales, c.h.d.Variant) {
				locales = append(locales, c.h.d.Variant)
			}
		}
		g := s.openPromotionGate(ctx, proj, by, blockIDs, locales)
		for _, c := range cands {
			if why := g.refuses(c.blockID, c.h.d); why != "" {
				drop(c.h, why)
				continue
			}
			d := c.h.d
			carry = append(carry, platstore.CarriedDecision{
				Decision: venue.UnitDecision{
					ProjectID: proj.ID, Stream: mainStream,
					ItemName: d.ItemName, Unit: d.Unit, Variant: d.Variant,
					Revision: d.Revision, ReviewState: d.ReviewState, Status: d.Status, Note: d.Note,
					DecidedBy: g.attribution, DecidedAt: now, Updated: now,
				},
				ReviewedAt: c.h.reviewedAt,
			})
			taken[c.h.key()] = c.h
		}
	}
	if len(carry) == 0 {
		return out, nil
	}
	// Main can have decided a unit since it was read above. The store compares
	// again as it writes, and main's later record stands.
	n, later, err := provenance.CarryDecisions(ctx, proj.ID, mainStream, carry)
	if err != nil {
		return out, err
	}
	out.carried = n
	for _, k := range later {
		drop(taken[k], decidedSince)
		delete(taken, k)
	}
	out.settled = append(out.settled, slices.Collect(maps.Keys(taken))...)
	return out, nil
}

// mainCannotJudgeYet reports whether main has yet to receive what a held
// decision was made on: it holds no block for the unit, holds it with
// another source than the overlay did, or holds no translation for the
// variant yet.
func mainCannotJudgeYet(msb *venue.StoredBlock, h heldDecision) bool {
	if msb == nil || msb.Block == nil {
		return true
	}
	if h.sourceRevision != "" && msb.SourceRevision != h.sourceRevision {
		return true
	}
	return platstore.TargetRevision(msb, model.LocaleID(h.d.Variant)) == model.AbsentRevision
}

// logCarryDrop logs a decision main did not take.
func logCarryDrop(ctx context.Context, projectID, overlay string, d venue.UnitDecision, why string) {
	slog.InfoContext(ctx, "overlay: a decision was not carried onto main",
		"project", projectID, "stream", overlay, "item", d.ItemName, "unit", d.Unit,
		"variant", d.Variant, "reason", why)
}

// bySourceID indexes blocks by their durable key.
func bySourceID(blocks []*venue.StoredBlock) map[string]*venue.StoredBlock {
	out := make(map[string]*venue.StoredBlock, len(blocks))
	for _, sb := range blocks {
		out[sb.SourceID] = sb
	}
	return out
}

// holdsVerdict reports whether a record is a verdict main may take: an
// approval that carries a verdict (venue.UnitDecision.CarriesVerdict), or a
// rejection, which lands the translation on draft and so lowers what main
// trusts.
func holdsVerdict(d venue.UnitDecision) bool {
	switch d.ReviewState {
	case venue.ReviewStateApproved:
		return d.CarriesVerdict()
	case venue.ReviewStateRejected:
		return true
	}
	return false
}

// recycledAndBlessed reports whether a decision blesses the translation the
// block holds for its variant, and content memory recycled that translation.
func recycledAndBlessed(sb *venue.StoredBlock, d venue.UnitDecision) bool {
	if sb == nil || sb.Block == nil {
		return false
	}
	locale := model.LocaleID(d.Variant)
	ed, ok := sb.Block.TargetEdition(locale)
	if !ok || ed.Origin.Kind != model.OriginMemory {
		return false
	}
	return d.Revision != "" && d.Revision == platstore.TargetRevision(sb, locale)
}

// promotionGate is main's review gate for one decider of an overlay's
// decisions, resolved once: why every decision of theirs is refused, or the
// member's permission, separation-of-duties gate and attribution.
type promotionGate struct {
	refused     string
	allows      func(platauth.Permission, string) bool
	sod         *review.Gate
	attribution string
}

// openPromotionGate opens main's gate for the member whose review action the
// server recorded, who must still be a member of the project's workspace,
// and judges separation of duties against main's targets.
func (s *Server) openPromotionGate(ctx context.Context, proj *platstore.Project, userID string, blockIDs, locales []string) *promotionGate {
	if s.AuthStore == nil {
		return &promotionGate{refused: "this server keeps no members to check the decider against"}
	}
	user, err := s.AuthStore.GetUser(ctx, userID)
	if err != nil || user == nil {
		return &promotionGate{refused: "the decider is not a known account"}
	}
	if m, err := s.AuthStore.GetMembership(ctx, proj.WorkspaceID, user.ID); err != nil || m == nil {
		return &promotionGate{refused: "the decider is not a member of the workspace"}
	}
	sender, err := s.userSender(ctx, user.ID, proj)
	if err != nil {
		return &promotionGate{refused: "the decider's permissions could not be read"}
	}
	cfg := review.Config{
		Actor:       user.ID,
		WorkspaceID: proj.WorkspaceID,
		ProjectID:   proj.ID,
		Stream:      mainStream,
		BlockIDs:    blockIDs,
		Locales:     locales,
		Permits:     func(locale string) bool { return sender.allows(platauth.PermReview, locale) },
		Policy:      s.AuthStore,
		Silent:      true,
	}
	if ts, ok := s.ContentStore.(platstore.TargetAuthorStore); ok {
		cfg.Authors = ts
	}
	gate, err := review.Open(ctx, cfg)
	if err != nil {
		return &promotionGate{refused: "the separation-of-duties policy could not be read"}
	}
	attribution := user.ID
	if user.Email != "" {
		attribution = user.Email
	}
	return &promotionGate{allows: sender.allows, sod: gate, attribution: attribution}
}

// refuses says why main would not take one decision from the gate's
// decider now, or "" when it would.
func (g *promotionGate) refuses(blockID string, d venue.UnitDecision) string {
	if g.refused != "" {
		return g.refused
	}
	// An approval and a rejection pass the same gate: the review
	// permission for the language, which is stricter for a rejection than
	// the translate permission a rejection on main asks, and separation of
	// duties on main's target.
	if !g.allows(platauth.PermReview, d.Variant) {
		return "the decider may no longer review this language"
	}
	if err := g.sod.Allow(blockID, d.Variant); err != nil {
		return err.Error()
	}
	return ""
}

// promoteOverlaysOf carries the decisions of an overlay of a merged pull
// request onto main. A failure is logged: the overlay is closed either way,
// and its decisions go with it.
func (s *Server) promoteOverlaysOf(ctx context.Context, proj *platstore.Project, st *platstore.Stream) {
	carried, dropped, held, err := s.promoteOverlayDecisions(ctx, proj, st)
	if err != nil {
		slog.WarnContext(ctx, "overlay: carrying the review onto main failed",
			"project", proj.ID, "stream", st.Name, "error", err)
		return
	}
	slog.InfoContext(ctx, "overlay: carried the review onto main",
		"project", proj.ID, "stream", st.Name, "decisions", carried, "dropped", dropped, "held", held)
}
