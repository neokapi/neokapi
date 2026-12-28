package server

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	blockwire "github.com/neokapi/neokapi/bowrain/store/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A decision about the terms or the voice marks the documents it reaches for a
// check (convergence_context.go, convergence_voice.go), and the marks name it.
// The view that reads them counts for it: the translations checked, and the ones
// that failed because of it. The feed shows the numbers with the decision
// (feed_led_to.go).

// decisionID names the decision an event is part of: the change set put into
// effect, the act that published it with others (knowledge.OneDecision), or itself.
func decisionID(data map[string]string, eventID string) string {
	return cmp.Or(data["changeset_id"], data["decision_id"], eventID)
}

// decisionBehind is the decision that made a change to the terms or the voice.
func decisionBehind(ev platev.Event) bstore.Decision {
	return bstore.Decision{ID: decisionID(ev.Data, ev.ID), At: ev.Timestamp}
}

// maxDecisions is how many decisions a view counts for, the latest first. Somebody
// who answers one suggestion after another decides faster than a view runs. The ones
// past it are checked with the rest, and the feed says so in place of their numbers.
// A change to the terms names at most namedDecisions.
const (
	maxDecisions   = 20
	namedDecisions = 200
)

// latestDecisions are the decisions a change names, the latest first, with the ones
// past maxDecisions marked as uncounted.
func latestDecisions(decisions []bstore.Decision) []bstore.Decision {
	slices.SortFunc(decisions, func(a, b bstore.Decision) int {
		return cmp.Or(b.At.Compare(a.At), strings.Compare(a.ID, b.ID))
	})
	decisions = decisions[:min(len(decisions), namedDecisions)]
	for i := min(len(decisions), maxDecisions); i < len(decisions); i++ {
		decisions[i].Uncounted = true
	}
	return decisions
}

// decisionIDs are the ids of the decisions a view counts for, as a mark holds them.
func decisionIDs(decisions []bstore.Decision) string {
	var ids []string
	for _, d := range decisions {
		if !d.Uncounted {
			ids = append(ids, d.ID)
		}
	}
	return strings.Join(ids, ",")
}

// askForDecisions records the decisions that the marks written next will name.
func (o *convergenceOrchestrator) askForDecisions(ctx context.Context, projectID, stream string, decisions []bstore.Decision) {
	if len(decisions) == 0 {
		return
	}
	if err := o.server.ConvergenceRunStore.AskForDecisions(ctx, projectID, stream, decisions); err != nil {
		slog.WarnContext(ctx, "convergence: recording the decisions behind a recheck failed; the feed shows no numbers for them",
			"project", projectID, "stream", stream, "error", err)
	}
}

// decisionTextsKept is how many of the translations checked for a decision a
// reader can list.
const decisionTextsKept = 1000

// viewDecisions counts, over the derives of one view, for the decisions its marks
// name.
type viewDecisions struct {
	// known are the ids read, and open the decisions among them no view has
	// finished, the latest first.
	known map[string]bool
	open  []*viewDecision
	// uncounted are the ones past maxDecisions, which later ones were checked with.
	uncounted []string
}

// viewDecision is one decision a view counts for.
type viewDecision struct {
	bstore.Decision
	// items are the documents marked for it, "" for all, and uses the texts that
	// use its terms (ConceptUses), nil for a decision that can reach any text.
	items map[string]bool
	uses  map[string][]string
	// counted are the documents and languages an earlier derive counted, and now
	// the ones this derive does.
	counted, now map[workKey]bool
	run          bstore.DecisionRun
	failed       []bstore.TranslationRef
}

// decisions returns the count of the view, with the decisions named by the marks
// read last. A derive outside a view counts for none.
func (vw *viewWork) decisions(ctx context.Context) *viewDecisions {
	if vw == nil || vw.o.server.ConvergenceRunStore == nil {
		return nil
	}
	vw.mu.Lock()
	items := map[string]map[string]bool{}
	for k, r := range vw.rows {
		for id := range strings.SplitSeq(r.Decisions, ",") {
			if id != "" {
				if items[id] == nil {
					items[id] = map[string]bool{}
				}
				items[id][k.item] = true
			}
		}
	}
	vw.mu.Unlock()
	if vw.led == nil {
		vw.led = &viewDecisions{known: map[string]bool{}}
	}
	var unread []string
	for id := range items {
		if !vw.led.known[id] {
			vw.led.known[id] = true
			unread = append(unread, id)
		}
	}
	if len(unread) > 0 {
		vw.led.add(vw.openDecisions(ctx, unread))
	}
	for _, d := range vw.led.open {
		for item := range items[d.ID] {
			d.items[item] = true
		}
	}
	return vw.led
}

// openDecisions reads the decisions of ids that no view has finished, each with
// the texts that use its terms. One whose uses cannot be read is left out, and
// stays open for the next view that reads a mark of it.
func (vw *viewWork) openDecisions(ctx context.Context, ids []string) []*viewDecision {
	s := vw.o.server
	open, err := s.ConvergenceRunStore.DecisionsToCheck(ctx, vw.projectID, vw.stream, ids)
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading the decisions behind a recheck failed",
			"project", vw.projectID, "stream", vw.stream, "error", err)
		return nil
	}
	latest := min(maxDecisions, len(open))
	for _, d := range open[latest:] {
		vw.led.uncounted = append(vw.led.uncounted, d.ID)
	}
	out := make([]*viewDecision, 0, latest)
	for _, d := range open[:latest] {
		vd := &viewDecision{Decision: d, items: map[string]bool{}, counted: map[workKey]bool{}, now: map[workKey]bool{},
			run: bstore.DecisionRun{Decision: d.ID}}
		if !d.Everything {
			g, ok := s.GraphStore.(*platgraph.SQLGraphStore)
			if !ok {
				continue
			}
			proj, err := s.ContentStore.GetProject(ctx, vw.projectID)
			if err == nil {
				vd.uses, err = g.ConceptUses(ctx, proj.WorkspaceID, vw.projectID, vw.stream, d.Concepts)
			}
			if err != nil {
				slog.WarnContext(ctx, "convergence: reading the texts a decision is about failed",
					"project", vw.projectID, "stream", vw.stream, "decision", d.ID, "error", err)
				continue
			}
		}
		out = append(out, vd)
	}
	return out
}

// add takes in decisions a later derive read, and keeps the latest maxDecisions.
func (l *viewDecisions) add(open []*viewDecision) {
	l.open = append(l.open, open...)
	slices.SortStableFunc(l.open, func(a, b *viewDecision) int { return b.At.Compare(a.At) })
	for len(l.open) > maxDecisions {
		l.uncounted = append(l.uncounted, l.open[len(l.open)-1].ID)
		l.open = l.open[:len(l.open)-1]
	}
}

// note counts a translation the derive checked, with the verdict on it. redraft
// says it is owed a new draft for what failed.
func (l *viewDecisions) note(sb *venue.StoredBlock, loc model.LocaleID, v jobs.PointVerdict, redraft bool) {
	if l == nil {
		return
	}
	if _, ok := sb.Block.TargetEdition(loc); !ok {
		return
	}
	ref, at := bstore.TranslationRef{BlockID: sb.Block.ID, Locale: string(loc)}, workKey{sb.ItemName, string(loc)}
	claimed := false
	for _, d := range l.open {
		if d.counted[at] || !d.reaches(sb, ref.Locale) {
			continue
		}
		d.now[at] = true
		d.run.Checked++
		if len(d.run.Texts) < decisionTextsKept {
			d.run.Texts = append(d.run.Texts, ref)
		}
		if !claimed && v.Failing != "" && d.madeFail(v, redraft) {
			claimed = true
			d.failed = append(d.failed, ref)
		}
	}
}

// reaches reports whether the decision is about the block's translation.
func (d *viewDecision) reaches(sb *venue.StoredBlock, locale string) bool {
	if d.Everything {
		return d.items[""] || d.items[sb.ItemName]
	}
	in := d.uses[blockwire.ContentKey(sb)]
	return slices.Contains(in, "") || slices.Contains(in, locale)
}

// madeFail reports whether a translation fails because of the decision: it breaks
// the rule of a term the decision changed. A decision that can reach any text
// names no rule. It answers for the translations that are drafted again now, and
// a failure that was there before it is not its doing. A rule that only reports
// makes no translation fail.
func (d *viewDecision) madeFail(v jobs.PointVerdict, redraft bool) bool {
	if d.Everything && redraft || v.TermRule.Fails && slices.Contains(d.Concepts, v.TermRule.ConceptID) {
		return true
	}
	for _, f := range v.Findings {
		if f.Fails && !f.Suggested && slices.Contains(d.Concepts, f.Metadata["concept_id"]) {
			return true
		}
	}
	return false
}

// endDerive closes the count of the documents and languages this derive checked, so
// that a later derive of the view adds none of them again.
func (l *viewDecisions) endDerive() {
	for _, d := range l.open {
		maps.Copy(d.counted, d.now)
		clear(d.now)
	}
}

// recordFailedFor records the translations a derive found failing for each decision,
// before any of them is drafted again.
func (vw *viewWork) recordFailedFor(ctx context.Context) {
	if vw == nil || vw.led == nil {
		return
	}
	vw.led.endDerive()
	for _, d := range vw.led.open {
		if err := vw.o.server.ConvergenceRunStore.RecordFailedFor(ctx, vw.projectID, vw.stream, d.ID, d.failed); err != nil {
			slog.WarnContext(ctx, "convergence: recording the translations that failed for a decision failed",
				"project", vw.projectID, "stream", vw.stream, "decision", d.ID, "error", err)
		}
		d.failed = nil
	}
}

// finishDecisions records what the view checked for each decision.
func (vw *viewWork) finishDecisions(ctx context.Context) {
	if vw.led == nil {
		return
	}
	runs := make([]bstore.DecisionRun, 0, len(vw.led.open)+len(vw.led.uncounted))
	for _, d := range vw.led.open {
		runs = append(runs, d.run)
	}
	for _, id := range vw.led.uncounted {
		runs = append(runs, bstore.DecisionRun{Decision: id, Uncounted: true})
	}
	if err := vw.o.server.ConvergenceRunStore.FinishDecisions(ctx, vw.projectID, vw.stream, runs); err != nil {
		slog.WarnContext(ctx, "convergence: recording what a view checked for its decisions failed",
			"project", vw.projectID, "stream", vw.stream, "error", err)
	}
}
