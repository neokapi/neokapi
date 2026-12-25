package server

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The owner of a workspace who decides alone is not asked about their own
// decision a second time. Two things show one. The log records each decision that
// nobody else could have approved (admission.DecidedAlone), and it settles the
// item for every reader from then on. What the reader wrote by hand settles it
// for them, as long as nobody else can decide it.
//
// Either holds only while the item stands as they left it. A change by anybody
// else, an agent in the owner's checkout included, makes it a card again, and so
// does whatever the log cannot show.

// settlesAlone marks the cards that nobody is asked about because the owner
// decided them alone.
func (s *Server) settlesAlone(ctx context.Context, src deckSource, rv deckReviewer, cards []contextDeckCard, reviews map[contextop.ItemRef]*contextop.Review) error {
	admitted, reader, err := s.admittedLog(ctx, src)
	if err != nil || reader == nil {
		return err
	}
	inForce := make(map[string]admission.Entry, len(admitted))
	for _, e := range admitted {
		inForce[e.Op.ID] = e
	}
	decidedRule, hands := src.settledAlone(inForce), &handWrites{entries: inForce}
	var older []string
	var voices []int
	runs := map[int][]*decidedRun{}
	for i := range cards {
		card := &cards[i]
		if card.Reviewed || len(card.waiting) > 0 || card.Lapsed != nil {
			continue
		}
		mine := card.OwnWork && card.Basis == contextop.BasisSoloOwner
		switch card.Kind {
		case deckKindTermRule, deckKindNote:
			card.Reviewed = card.Status == string(optypes.StatusEstablished) &&
				(decidedRule(card.Item.ID, card.Revision) || mine && hands.by(card.Revision) == rv.userID)
		case deckKindVoiceRule:
			if mine {
				voices = append(voices, i)
			}
		case deckKindConcept:
			if card.Proposed {
				continue
			}
			for _, run := range []*decidedRun{card.runs.alone, card.runs.hand} {
				if run == nil || run == card.runs.hand && (!mine || run.by != rv.userID) || !run.leaves(card.stands) {
					continue
				}
				review := reviews[card.Item]
				if run.created || review != nil && run.stoodAt(review.Revision) {
					card.Reviewed = true
					break
				}
				if review != nil && strings.HasPrefix(review.Revision, mergedRevisionPrefix) {
					runs[i], older = append(runs[i], run), append(older, card.Item.ID)
				}
			}
		}
	}
	if err := s.settlesReviewed(ctx, src, cards, reviews, runs, older); err != nil {
		return err
	}
	if len(voices) == 0 {
		return nil
	}
	wrote := voiceHands(ctx, admitted, reader, hands)
	for _, i := range voices {
		card := &cards[i]
		last := wrote[voiceRuleKey{card.Item.Profile, card.Item.ID}]
		card.Reviewed = rv.userID != "" && last.by == rv.userID && last.revision == card.Revision
	}
	return nil
}

// settlesReviewed marks the concepts, among those of older, that were reviewed
// at a change-set revision which said what the concept did at some point of its
// run.
func (s *Server) settlesReviewed(ctx context.Context, src deckSource, cards []contextDeckCard, reviews map[contextop.ItemRef]*contextop.Review, runs map[int][]*decidedRun, older []string) error {
	if len(older) == 0 || s.KnowledgeStore == nil {
		return nil
	}
	revisions, err := s.KnowledgeStore.RevisionsOf(ctx, src.wsID, older)
	if err != nil {
		return err
	}
	for i, runs := range runs {
		at := reviews[cards[i].Item].Revision
		for _, rev := range revisions[cards[i].Item.ID] {
			if said := rev.Concept(); said != nil && mergedRevision(rev) == at &&
				slices.ContainsFunc(runs, func(r *decidedRun) bool { return r.said(*said) }) {
				cards[i].Reviewed = true
			}
		}
	}
	return nil
}

// settledAlone returns a test for a rule in force that stands at a revision as
// the owner of the workspace decided it alone, whether they wrote it, changed it
// or kept it. inForce is the project's log as admittedLog reads it. A change that
// took effect after a keep is none that the owner decided with it. A rule that
// stands as it was recorded is what the keep is about, and one that was only
// suggested is in force because of it.
func (src deckSource) settledAlone(inForce map[string]admission.Entry) func(id, revision string) bool {
	kept := map[string]string{}
	if len(src.decidedAlone) > 0 {
		for _, r := range src.records {
			if r.Kind == contextop.KindKeep && r.Status != optypes.StatusReset && src.decidedAlone[r.ID] {
				kept[r.Target] = max(kept[r.Target], r.ID)
			}
		}
	}
	return func(id, revision string) bool {
		stands, held := inForce[revision]
		if held && src.decidedAlone[revision] {
			return true
		}
		keep, decided := inForce[kept[id]]
		if !decided || revision == "" {
			return false
		}
		return revision == id || held && keep.Op.ID > revision && acceptOrder(stands, keep) < 0
	}
}

// handWrites tells which operations of a log a member made by hand, in Bowrain or
// in their checkout. The server stamps a write that an agent made in a checkout
// with the member who pushed it, and the write itself names the agent.
type handWrites struct {
	entries map[string]admission.Entry
}

// by is the member who made the operation id by hand, empty where the log does
// not show that somebody did.
func (h *handWrites) by(id string) string {
	e, held := h.entries[id]
	if !held || e.PushedBy.Tool != "" || e.PushedBy.Server {
		return ""
	}
	if e.Writer != admission.Writer || strings.HasPrefix(e.Op.Kind, contextop.OpKindPrefix) || contextop.PayloadActor(e.Op).Kind != "" {
		if admission.ByAPerson(e.Op) {
			return e.PushedBy.UserID
		}
		return ""
	}
	origin, err := projector.OriginOf(e.Op)
	if err != nil {
		return ""
	}
	if origin.By == projector.OriginKeep && e.Op.Kind == projector.KindTerms {
		return e.PushedBy.UserID
	}
	if origin.By != admission.Writer {
		return ""
	}
	if origin.Cause == "" {
		return e.PushedBy.UserID
	}
	// The write of a voice in Bowrain carries out the edit that the log records
	// before it. Any other cause is a rule, or a write in another project.
	if cause, ok := h.entries[origin.Cause]; e.Op.Kind == projector.KindVoice && ok && cause.Op.Kind != e.Op.Kind {
		return h.by(cause.Op.ID)
	}
	return ""
}

// decidedRun are the latest changes of a concept, as far back as one member
// decided each of them.
type decidedRun struct {
	by string
	// created says that the first of them created the concept.
	created bool
	// states are the concept before the first of them, where the log shows it,
	// and after each.
	states []termtypes.Concept
}

// leaves reports whether the concept stands as the run left it. The log says
// what a concept is, and the workspace which projects hold it.
func (r *decidedRun) leaves(cp termtypes.Concept) bool {
	return len(r.states) > 0 && reads(cp, r.states[len(r.states)-1])
}

// said reports whether the concept was cp at some point of the run.
func (r *decidedRun) said(cp termtypes.Concept) bool {
	return slices.ContainsFunc(r.states, func(at termtypes.Concept) bool { return reads(cp, at) })
}

// stoodAt reports whether the concept was at some point of the run what a write
// left at revision (writtenRevision).
func (r *decidedRun) stoodAt(revision string) bool {
	return slices.ContainsFunc(r.states, func(at termtypes.Concept) bool { return !at.UpdatedAt.IsZero() && writtenRevision(at) == revision })
}

// reads reports whether cp is the concept that the log holds as logged.
func reads(cp, logged termtypes.Concept) bool {
	return cp.ID == logged.ID && sameConcept(admission.PlacedAs(cp, logged), logged)
}

// decidedRuns follows the changes of the concepts of a log in the order the server
// accepted them, and holds the run each ends in.
type decidedRuns struct {
	of map[string]*decidedRun
	// unsure are the concepts that somebody changed in a way that their states do
	// not show, and gap says the same of all of them.
	unsure map[string]bool
	gap    bool
}

func newDecidedRuns() *decidedRuns {
	return &decidedRuns{of: map[string]*decidedRun{}, unsure: map[string]bool{}}
}

// change follows one that by decided, or that nobody did who counts where by is
// empty. It left the concept, which was before where held, as now.
func (d *decidedRuns) change(by string, was termtypes.Concept, held bool, now termtypes.Concept) {
	run := d.of[now.ID]
	if held && sameConcept(was, now) {
		if run != nil {
			run.states = append(run.states, now)
		}
		return
	}
	if by == "" {
		delete(d.of, now.ID)
		return
	}
	run = d.start(by, was, held, now.ID)
	run.states = append(run.states, now)
}

// start returns the run of by's that a change of the concept id belongs to.
func (d *decidedRuns) start(by string, was termtypes.Concept, held bool, id string) *decidedRun {
	if run := d.of[id]; run != nil && run.by == by {
		return run
	}
	sure := !d.gap && !d.unsure[id]
	run := &decidedRun{by: by, created: !held && sure}
	if held && sure {
		run.states = []termtypes.Concept{was}
	}
	d.of[id] = run
	return run
}

// spread follows a change of where the concept applies, which its states do not
// show.
func (d *decidedRuns) spread(by string, was termtypes.Concept, held bool, id string) {
	if by != "" && held {
		d.start(by, was, held, id)
		return
	}
	delete(d.of, id)
	d.unsure[id] = true
}

func (d *decidedRuns) remove(id string) { delete(d.of, id) }

// unread follows a write that nobody can read. It may have changed any concept.
func (d *decidedRuns) unread() { d.of, d.gap = map[string]*decidedRun{}, true }

// ownerAlone names the owner of the workspace in a run of the decisions they made
// alone, whoever that was at the time.
const ownerAlone = "owner"

// conceptRuns are the runs a concept's changes end in: those that the owner of
// the workspace decided alone, as the log records it, and those that one member
// made by hand.
type conceptRuns struct{ alone, hand *decidedRun }

// voiceRuleKey names a voice rule by its profile and its id.
type voiceRuleKey struct{ profile, rule string }

// voiceHand is the revision a voice rule has, and who made the write by hand that
// gave it. by is empty where nobody is shown to have.
type voiceHand struct{ revision, by string }

// voiceHands reads who wrote each voice rule as it reads now, from what the
// project's log has in force.
func voiceHands(ctx context.Context, admitted []admission.Entry, reader *contextLog, hands *handWrites) map[voiceRuleKey]voiceHand {
	out := map[voiceRuleKey]voiceHand{}
	for _, e := range admitted {
		if e.Op.Kind != projector.KindVoice {
			continue
		}
		change, err := projector.VoiceChangeOf(ctx, reader, e.Op)
		if err != nil {
			// It may have written any rule.
			clear(out)
			continue
		}
		for _, id := range change.Remove {
			maps.DeleteFunc(out, func(key voiceRuleKey, _ voiceHand) bool { return key.profile == id })
		}
		for _, p := range change.Put {
			if p == nil {
				continue
			}
			held := map[voiceRuleKey]bool{}
			for list, patterns := range patternLists(p) {
				for _, pattern := range patterns {
					id, rev := patternIdentity(list, pattern)
					key := voiceRuleKey{p.ID, id}
					held[key] = true
					if out[key].revision != rev {
						out[key] = voiceHand{revision: rev, by: hands.by(e.Op.ID)}
					}
				}
			}
			maps.DeleteFunc(out, func(key voiceRuleKey, _ voiceHand) bool { return key.profile == p.ID && !held[key] })
		}
	}
	return out
}

// The revision of a concept is its latest change-set revision, or the time it
// was last written where no change-set changed it.
const mergedRevisionPrefix = "r"

func mergedRevision(rev *knowledge.ConceptRevision) string {
	return mergedRevisionPrefix + strconv.FormatInt(rev.Rev, 10)
}

func writtenRevision(cp termtypes.Concept) string {
	return "u" + strconv.FormatInt(cp.UpdatedAt.Truncate(time.Microsecond).UnixNano(), 10)
}

// widened reads the concepts that an operation puts in force across the workspace
// or takes back from it.
func widened(ctx context.Context, log projector.LogReader, op workspace.Op) ([]string, error) {
	ids, _, err := projector.WidenedConceptsOf(ctx, log, op)
	return ids, err
}

// admittedLog is what of the project's log is in force, in the order it took
// effect: an operation that waited for review did when it was released. The reader
// is nil for a project that keeps no log.
func (s *Server) admittedLog(ctx context.Context, src deckSource) ([]admission.Entry, *contextLog, error) {
	entries, reader, err := s.deckLog(ctx, src)
	if err != nil || reader == nil {
		return nil, nil, err
	}
	judged, err := admission.ReadJudged(ctx, reader.objects, reader.project)
	if err != nil {
		return nil, nil, fmt.Errorf("read what the project admitted: %w", err)
	}
	var gate admission.Gate
	admitted, _ := gate.Admit(entries, judged)
	slices.SortStableFunc(admitted, acceptOrder)
	return admitted, reader, nil
}

// acceptOrder sorts entries in the order the server accepted them.
func acceptOrder(a, b admission.Entry) int {
	return cmp.Or(cmp.Compare(a.AcceptedAt, b.AcceptedAt), cmp.Compare(a.Accepted, b.Accepted))
}
