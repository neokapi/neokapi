package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/bowrain/changes"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
)

// This file re-checks approved translations when the terms or the voice rules
// change (RV-E and RV-F), demotes the ones that now violate the change and
// returns their locales to review. A target violates a concept change in one
// of two directions:
//
//   - Presence (RV-E): the target contains a forbidden or competitor term.
//   - Absence (RV-F): the source uses the concept, which mandates a rendering
//     for the target locale, and the target does not use it.
//
// Both use the shared terminology matchers. Nothing is published onto the bus
// and no run starts; the review-completion path takes the work on.

// reviewRecheckGroup is the durable consumer-group name for the re-check. It
// stays fixed (see reviewCompletionGroup and convergeOnPushGroup) because the
// group's acknowledged position on the Redis bus is keyed by it. An event
// dropped during a deploy is then delivered again rather than lost: a term
// forbidden during a rollover still pulls its translations back.
const reviewRecheckGroup = "review-recheck"

// recheckOracle reports whether an established block's target for tgtLoc now
// violates a governed change and must be pulled back. It receives the whole
// stored block and the project's source locale. The presence direction reads
// only the target text. The absence direction also needs the source text and
// its locale, to know that the concept is used and which rendering it
// mandates.
type recheckOracle func(sb *venue.StoredBlock, srcLoc, tgtLoc model.LocaleID) bool

// subscribeReviewRecheck wires the re-check: a durable consumer group that
// reacts to
//
//   - concept.created, concept.updated and concept.term.status_changed, the
//     events a governed change-set publishes after it applies; and
//   - voice.rule_promoted and rule_auto_promoted, from the correction-learning
//     loop.
//
// A replayed event changes nothing. Only established targets are demoted, and
// a demoted target is below established, so a second pass leaves it alone;
// createReviewTasksForLocales makes one task per open locale. The re-check
// cannot trigger itself: demoted blocks and review tasks publish no event this
// group reads, and it publishes no concept, voice or review.completed event.
// Its effect is to raise the pending-review count.
//
// One re-check answers for a burst of concept events (recheckQueue). The queue
// hears each concept event from a fan-out subscription as it is published, so
// the group's first delivery of a burst checks every concept in it.
func (s *Server) subscribeReviewRecheck() {
	if s.EventBus == nil {
		return
	}
	if s.recheckQueue == nil {
		s.recheckQueue = newRecheckQueue()
	}
	s.EventBus.SubscribeAll(s.recheckQueue.note)
	s.EventBus.SubscribeGroup(reviewRecheckGroup, s.handleReviewRecheckEvent)
}

// handleReviewRecheckEvent type-dispatches a governance event to the right
// re-check. Group handlers see every event; only the concept and brand-rule
// changes below do anything.
//
// The work runs synchronously and its failure is reported, so the consumer
// group acknowledges the event only once the re-check has actually run: neither
// a crash nor a store that refused mid-re-check strands the translations a
// governed change has invalidated. Redelivery is safe because a target already
// demoted is below reviewed, and the re-check only touches approved ones.
func (s *Server) handleReviewRecheckEvent(ev platev.Event) error {
	ctx := context.Background()
	switch ev.Type {
	case knowledge.EventConceptCreated, knowledge.EventConceptUpdated, knowledge.EventConceptTermStatusChanged:
		// Concept events carry the workspace on WorkspaceID and the concept on
		// Data["concept_id"] (publishKnowledgeEvents). A term-status change, a
		// new concept and any other governed edit are handled the same way.
		conceptID := ev.Data["concept_id"]
		if ev.WorkspaceID == "" || conceptID == "" {
			return nil
		}
		if s.recheckQueue == nil {
			return s.recheckConceptViolations(ctx, ev.WorkspaceID, []string{conceptID}, ev.Actor)
		}
		covered, batch := s.recheckQueue.take(ev, ev.WorkspaceID, conceptID)
		if covered {
			return nil // a completed recheck already checked this change
		}
		if err := s.recheckConceptViolations(ctx, ev.WorkspaceID, batch.concepts, ev.Actor); err != nil {
			return err
		}
		s.recheckQueue.cover(batch)
		return nil
	case EventVoiceRulePromoted, EventVoiceRuleAutoPromoted:
		// Brand rule events stash the workspace id on ProjectID and the promoted
		// term on Data["term"] (publishVoiceRuleEvent); WorkspaceID wins if a future
		// publisher sets it. A promotion that also minted a knowledge-graph concept
		// additionally fires concept.created (handled above); idempotency makes the
		// overlap a no-op on the second pass.
		wsID := ev.WorkspaceID
		if wsID == "" {
			wsID = ev.ProjectID
		}
		term := ev.Data["term"]
		if wsID == "" || strings.TrimSpace(term) == "" {
			return nil
		}
		return s.recheckRuleViolations(ctx, wsID, ev.Data["profile_id"], term, ev.Actor)
	}
	return nil
}

// recheckConceptViolations re-checks the workspace's established targets
// against the changed concepts, in one pass over each project. A target that
// violates any of them in either direction is demoted and its locale returned
// to review. The oracle is the concept usage approach
// (knowledge.Engine.ConceptUsage): a terms store holding one concept, matched
// with LookupAll.
func (s *Server) recheckConceptViolations(ctx context.Context, wsID string, conceptIDs []string, actor string) error {
	tb, err := s.workspaceTermsByID(ctx, wsID)
	if err != nil || tb == nil {
		slog.WarnContext(ctx, "review recheck: workspace terms unavailable", "workspace", wsID, "error", err)
		if err == nil {
			err = fmt.Errorf("no terms store for workspace %s", wsID)
		}
		return err
	}
	// A target can violate a concept that carries a forbidden or competitor term
	// (by presence) or a preferred or approved term (by absence). A concept with
	// neither, such as one whose definition changed, cannot be violated. Nor can
	// a concept deleted between the event and this read.
	type checked struct {
		concept terms.Concept
		// A terms store holding only this concept, as ConceptUsage uses
		// behind GET /concepts/:cid/blast-radius, so a target that trips only
		// an older, unrelated term is not swept up.
		tb terms.Terminology
	}
	var changed []checked
	for _, conceptID := range conceptIDs {
		concept, ok, err := tb.GetConcept(ctx, conceptID)
		if err != nil {
			return fmt.Errorf("read concept %s: %w", conceptID, err)
		}
		if !ok || (!conceptHasForbiddenTerm(concept) && !conceptHasMandatedTerm(concept)) {
			continue
		}
		cTB := terms.NewInMemoryStore()
		if err := cTB.AddConcept(ctx, concept); err != nil {
			return fmt.Errorf("build single-concept terms: %w", err)
		}
		changed = append(changed, checked{concept: concept, tb: cTB})
	}
	if len(changed) == 0 {
		return nil
	}
	// A target violates a concept when blockTermCompliance, against a store
	// holding only that concept, says so: the predicate the ship gate and bulk
	// approve-passing use. No voice profile applies to a concept change.
	// Demoting a target that violates any changed concept is what checking the
	// concepts one after another would do.
	//
	// A target is re-checked only in a locale the workspace terms govern
	// (terms.RuleForConcept), and a project only against the concepts that
	// apply in it (termscope.AppliesIn).
	workspaceConcepts, err := tb.Concepts(ctx)
	if err != nil {
		return fmt.Errorf("read workspace concepts: %w", err)
	}
	oracleFor := func(proj *platstore.Project) recheckOracle {
		var applies []terms.Terminology
		for _, c := range changed {
			if termscope.AppliesIn(c.concept, proj.ID) {
				applies = append(applies, c.tb)
			}
		}
		if len(applies) == 0 {
			return nil
		}
		projectConcepts := termscope.Filter(workspaceConcepts, proj.ID)
		governs := map[[2]model.LocaleID]bool{}
		governed := func(srcLoc, tgtLoc model.LocaleID) bool {
			key := [2]model.LocaleID{srcLoc, tgtLoc}
			if g, ok := governs[key]; ok {
				return g
			}
			g := false
			for i := range projectConcepts {
				if _, ok := terms.RuleForConcept(projectConcepts[i], srcLoc, tgtLoc); ok {
					g = true
					break
				}
			}
			governs[key] = g
			return g
		}
		return func(sb *venue.StoredBlock, srcLoc, tgtLoc model.LocaleID) bool {
			if !governed(srcLoc, tgtLoc) {
				return false
			}
			for _, cTB := range applies {
				if blockTermCompliance(ctx, sb.Block, srcLoc, tgtLoc, cTB, nil) == platstore.TermComplianceViolation {
					return true
				}
			}
			return false
		}
	}
	ids := make([]string, 0, len(changed))
	for _, c := range changed {
		ids = append(ids, c.concept.ID)
	}
	return s.recheckWorkspaceTargets(ctx, wsID, "concept:"+strings.Join(ids, ","), oracleFor, actor)
}

// recheckRuleViolations re-checks existing established targets against a
// newly promoted forbidden term, scoped to that term so an existing target that
// only tripped an OLDER rule is not swept up. The oracle is the workspace terms
// store's word rule for the term, in whatever language the store holds it,
// matched through the target's runs (targetUsesRules).
func (s *Server) recheckRuleViolations(ctx context.Context, wsID, profileID, term, actor string) error {
	lowerTerm := strings.ToLower(strings.TrimSpace(term))
	if lowerTerm == "" {
		return nil
	}
	slug := s.workspaceSlug(ctx, "", wsID)
	// The rules are read per project: a term limited to some projects of the
	// workspace (termscope) re-checks only those.
	var readErr error
	oracleFor := func(proj *platstore.Project) recheckOracle {
		rules, err := s.workspaceWordRules(ctx, slug, proj.ID, "")
		if err != nil {
			readErr = fmt.Errorf("read the word rules of workspace %s: %w", wsID, err)
			return nil
		}
		var promoted []coreprofile.TermRule
		for _, r := range rules {
			if strings.ToLower(r.Term) == lowerTerm {
				promoted = append(promoted, r)
			}
		}
		if len(promoted) == 0 {
			return nil
		}
		sets := voicescope.WordRuleSets(promoted)
		return func(sb *venue.StoredBlock, _, tgtLoc model.LocaleID) bool {
			return targetUsesRules(sets, sb.Block, tgtLoc)
		}
	}
	err := s.recheckWorkspaceTargets(ctx, wsID, "rule:"+profileID+":"+lowerTerm, oracleFor, actor)
	return errors.Join(readErr, err)
}

// targetUsesRules reports whether the block's target in tgtLoc uses a term the
// rule sets name, found through the target's runs as `kapi check` finds it
// (core/profile.MatchTermRulesInRuns). A term a character reference spells an
// edge of is a use too.
func targetUsesRules(sets []coreprofile.TermRuleSet, b *model.Block, tgtLoc model.LocaleID) bool {
	return len(coreprofile.MatchTermRulesInRuns(sets, b.TargetText(tgtLoc), b.TargetRuns(tgtLoc))) > 0
}

// recheckWorkspaceTargets walks the governed projects of one workspace and
// re-checks their targets with the oracle oracleFor gives for each project,
// demoting + re-queuing the failures. A project oracleFor gives no oracle for
// is skipped.
// The scan is bounded to each project's "main" stream (the same bound the
// dashboard ship-state pass and ConceptUsage's default walk apply); non-governed
// projects are skipped because they have no review queue to pull work back into.
func (s *Server) recheckWorkspaceTargets(ctx context.Context, wsID, reason string, oracleFor func(*platstore.Project) recheckOracle, actor string) error {
	if s.ContentStore == nil {
		return nil
	}
	projects, err := workspaceProjects(ctx, s.ContentStore, wsID)
	if err != nil {
		slog.WarnContext(ctx, "review recheck: list projects failed", "reason", reason, "error", err)
		return fmt.Errorf("list projects: %w", err)
	}
	// Every project is attempted even when one fails, and the failures travel
	// together: a redelivery re-checks the whole workspace, and the projects
	// that already succeeded find nothing left to demote.
	var failed []error
	for _, proj := range projects {
		if proj == nil || proj.WorkspaceID != wsID {
			continue
		}
		if !workflowReviewEnabled(proj) {
			continue
		}
		violates := oracleFor(proj)
		if violates == nil {
			continue
		}
		if err := s.recheckProjectTargets(ctx, proj, reason, violates, actor); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// recheckProjectTargets re-checks one project's established targets,
// demotes the failures to draft, persists them, and re-queues the affected
// locales for review. A conforming target is never touched (no needless churn),
// and a project with no failure produces no store write, no task, and no event.
func (s *Server) recheckProjectTargets(ctx context.Context, proj *platstore.Project, reason string, violates recheckOracle, actor string) error {
	changed := map[string]*venue.StoredBlock{} // by block id: one store write per block
	states := map[string]changes.BlockState{}  // each changed block as the pass read it
	affected := map[model.LocaleID]bool{}

	// A batch at a time. What outlives a batch is only what this pass demoted,
	// which on a conforming project is nothing, so memory holds a page rather
	// than the corpus. The re-check sweeps every project of the workspace.
	err := platstore.EachBlockBatch(ctx, s.ContentStore,
		platstore.BlockQuery{ProjectID: proj.ID, Stream: "main"},
		platstore.DefaultBlockBatch,
		func(batch []*venue.StoredBlock) error {
			for _, sb := range batch {
				if sb == nil || sb.Block == nil || !sb.Block.Translatable {
					continue
				}
				for _, loc := range proj.TargetLanguages {
					t, ok := sb.Block.TargetEdition(loc)
					if !ok {
						continue
					}
					// Only established work is pulled back. A target below it is
					// already pending review, and leaving it alone makes a replay
					// change nothing.
					if model.TargetStatus(t.Status).Rank() < model.TargetStatusEstablished.Rank() {
						continue
					}
					if strings.TrimSpace(sb.Block.TargetText(loc)) == "" {
						continue
					}
					if !violates(sb, proj.DefaultSourceLanguage, loc) {
						continue // still conforms
					}
					// Demote to draft, as a decide reject does (applyBlockReview):
					// the translation is now wrong (it carries a forbidden term), so it
					// re-enters the work queue, not merely re-review.
					if _, seen := states[sb.Block.ID]; !seen {
						states[sb.Block.ID] = changes.Snapshot(sb.Block, proj.DefaultSourceLanguage)
					}
					t.Status = model.Status(model.TargetStatusDraft)
					sb.Block.SetTargetEdition(model.Variant(loc), t)
					changed[sb.Block.ID] = sb
					affected[loc] = true
				}
			}
			return nil
		})
	if err != nil {
		slog.WarnContext(ctx, "review recheck: load blocks failed", "project", proj.ID, "error", err)
		return fmt.Errorf("load blocks for %s: %w", proj.ID, err)
	}
	if len(changed) == 0 {
		return nil
	}

	// The demotions land on the rows held, and only on a translation that still
	// reads as the pass judged it at the rung it judged: one a person rewrote
	// or decided on since the read keeps what it holds.
	drafts := make([]changes.Draft, 0, len(changed))
	for id, sb := range changed {
		drafts = append(drafts, changes.Draft{Doc: sb.ItemName, Before: states[id], After: sb.Block})
	}
	home := &changes.Home{Store: s.ContentStore, ProjectID: proj.ID, Stream: "main", SourceLocale: proj.DefaultSourceLanguage}
	moved, err := home.WriteMeta(ctx, drafts)
	if err != nil {
		slog.WarnContext(ctx, "review recheck: store demoted blocks failed", "project", proj.ID, "error", err)
		return fmt.Errorf("store demoted blocks for %s: %w", proj.ID, err)
	}
	for _, m := range moved {
		delete(changed, m.Block)
	}
	s.shipInputsChanged(ctx, proj.WorkspaceID, proj.ID, "main")
	for _, sb := range changed {
		s.publishEditorBlockChange(proj.ID, sb.Block.ID, sb.ItemName, "main", "updated", actor, "")
	}

	locales := sortedLocales(affected)
	slog.InfoContext(ctx, "review recheck: demoted approved targets that now violate a governed change; re-queued for review",
		"project", proj.ID, "reason", reason, "blocks", len(changed), "locales", locales)

	// Re-queue the affected locales into the review queue, reusing the review-core
	// task creation (owner-fallback assignment + per-locale dedup). The block-derived
	// pending-review count already reflects the demotions above; the tasks are the
	// human-routing "for you" projection on top.
	ev := platev.Event{ProjectID: proj.ID, Data: map[string]string{"mode": "review"}}
	s.createReviewTasksForLocales(ctx, proj, locales, event.AutomationAction{Config: map[string]string{"mode": "review"}}, ev, "")
	return nil
}

// workspaceTermsByID resolves the workspace terms from a workspace ID. The
// event bus carries the workspace id, but the per-workspace content memory/terms stores are
// keyed by slug, so this bridges id → slug via the auth store.
func (s *Server) workspaceTermsByID(ctx context.Context, wsID string) (terms.Store, error) {
	if s.AuthStore == nil || s.wsStores == nil {
		return nil, errKnowledgeUnavailable
	}
	ws, err := s.AuthStore.GetWorkspace(ctx, wsID)
	if err != nil {
		return nil, err
	}
	slug := ws.Slug
	if slug == "" {
		slug = wsID
	}
	return s.wsStores.getTerms(ctx, slug)
}

// conceptHasForbiddenTerm reports whether a concept carries a forbidden or
// competitor term, the only kind a target violates by containing it.
func conceptHasForbiddenTerm(c terms.Concept) bool {
	for _, term := range c.Terms {
		if term.Status == model.TermForbidden || term.CompetitorTerm {
			return true
		}
	}
	return false
}

// conceptHasMandatedTerm reports whether a concept carries a preferred or
// approved term, a rendering a translation must use, so a target can violate
// it by absence. It lets the re-check skip the workspace for a concept nothing
// can violate. The per-block check (blockTermCompliance) narrows the mandate
// to the target locale.
func conceptHasMandatedTerm(c terms.Concept) bool {
	for _, term := range c.Terms {
		if term.Status == model.TermPreferred || term.Status == model.TermApproved {
			return true
		}
	}
	return false
}

// sortedLocales returns the keys of the affected-locale set in a stable order.
func sortedLocales(set map[model.LocaleID]bool) []model.LocaleID {
	out := make([]model.LocaleID, 0, len(set))
	for loc := range set {
		out = append(out, loc)
	}
	slices.SortFunc(out, func(a, b model.LocaleID) int { return strings.Compare(string(a), string(b)) })
	return out
}

// workspaceProjects lists one workspace's active projects, in the query when
// the store beneath cs's decorators can (platstore.WorkspaceProjectLister),
// and otherwise by filtering ListProjects.
func workspaceProjects(ctx context.Context, cs platstore.ContentStore, wsID string) ([]*platstore.Project, error) {
	for inner := cs; inner != nil; {
		if l, ok := inner.(platstore.WorkspaceProjectLister); ok {
			return l.ListWorkspaceProjects(ctx, wsID)
		}
		w, ok := inner.(interface{ Unwrap() platstore.ContentStore })
		if !ok {
			break
		}
		inner = w.Unwrap()
	}
	all, err := cs.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*platstore.Project, 0, len(all))
	for _, p := range all {
		if p != nil && p.WorkspaceID == wsID {
			out = append(out, p)
		}
	}
	return out, nil
}
