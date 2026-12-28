package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/changes"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/knowledge"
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
// stored block: the presence direction reads only the target text, and the
// absence direction also the source text, which uses the concept or does not.
type recheckOracle func(sb *venue.StoredBlock, tgtLoc model.LocaleID) (bool, error)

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
// the group's first delivery of a burst checks every concept in it, also when
// they are written one after another, as an import does.
func (s *Server) subscribeReviewRecheck() {
	if s.EventBus == nil {
		return
	}
	if s.recheckQueue == nil {
		s.recheckQueue = newRecheckQueue()
		s.recheckQueue.quiet, s.recheckQueue.sleep = recheckQuiet, s.stopping.sleep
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
		return s.recheckQueue.run(ev, ev.WorkspaceID, conceptID, func(concepts []string) error {
			return s.recheckConceptViolations(ctx, ev.WorkspaceID, concepts, ev.Actor)
		})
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
// to review.
//
// The rules are those of the ship check (projectTermGate): the terms that apply in
// the project, together with the rules its recipe declares. Each target is looked up
// in them once, however many concepts changed, and it is pulled back when a rule it
// breaks is one of a changed concept (changedTerms). So a target that breaks only
// an older rule stays approved. No voice profile applies to a concept change.
func (s *Server) recheckConceptViolations(ctx context.Context, wsID string, conceptIDs []string, actor string) error {
	oracleFor := func(proj *platstore.Project) (recheckOracle, error) {
		gate, err := s.projectTermGate(ctx, proj, wsID)
		if err != nil {
			return nil, err
		}
		changed := changedTermsIn(gate.concepts, conceptIDs)
		if changed == nil {
			return nil, nil
		}
		return func(sb *venue.StoredBlock, tgtLoc model.LocaleID) (bool, error) {
			// Terms are checked only in a language they govern (conceptsGovern).
			if !gate.snapshotGoverns(tgtLoc) {
				return false, nil
			}
			avoided, missed, err := jobs.BrokenTermRules(ctx, sb.Block, gate.tb, gate.mandatedCheck(tgtLoc))
			return changed.broken(tgtLoc, avoided, missed), err
		}, nil
	}
	return s.recheckWorkspaceTargets(ctx, wsID, conceptsReason(conceptIDs), oracleFor, actor)
}

// reasonConcepts is the most concepts the log lists by id for one re-check.
const reasonConcepts = 5

// conceptsReason is what the log shows as the reason of a re-check: the changed
// concepts, or their number when there are many, as after an import.
func conceptsReason(ids []string) string {
	if len(ids) > reasonConcepts {
		return fmt.Sprintf("%d concepts", len(ids))
	}
	return "concept:" + strings.Join(ids, ",")
}

// changedTerms are the changed concepts that apply in one project, by what a
// broken rule shows of its concept.
type changedTerms struct {
	ids map[string]bool
	// avoided are the words to avoid of these concepts, in lower case, for each
	// language. A lookup reports a word that two concepts avoid once, for one of
	// them, and that can be a concept that did not change.
	avoided map[model.LocaleID]map[string]bool
}

// changedTermsIn returns the concepts of a project's terms that are in ids. It is
// nil when none of them has a term that a target can violate: a forbidden or
// competitor term by presence, or a preferred or approved one by absence. A concept
// that was deleted, or that does not apply in the project, is not among them.
func changedTermsIn(concepts []termtypes.Concept, ids []string) *changedTerms {
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	c := changedTerms{ids: map[string]bool{}, avoided: map[model.LocaleID]map[string]bool{}}
	for _, concept := range concepts {
		if !wanted[concept.ID] || (!conceptHasForbiddenTerm(concept) && !conceptHasMandatedTerm(concept)) {
			continue
		}
		c.ids[concept.ID] = true
		for _, t := range concept.Terms {
			// An advisory concept only reports, so its words take back no approval.
			if concept.Advisory || (t.Status != model.TermForbidden && !t.CompetitorTerm) {
				continue
			}
			if c.avoided[t.Locale] == nil {
				c.avoided[t.Locale] = map[string]bool{}
			}
			c.avoided[t.Locale][strings.ToLower(t.Text)] = true
		}
	}
	if len(c.ids) == 0 {
		return nil
	}
	return &c
}

// broken reports whether one of the rules that a target in tgtLoc breaks
// (jobs.BrokenTermRules) is a rule of a changed concept.
func (c *changedTerms) broken(tgtLoc model.LocaleID, avoided []platstore.RuleTally, missed []coreprofile.TermRule) bool {
	return slices.ContainsFunc(missed, func(r coreprofile.TermRule) bool { return c.ids[r.ConceptID] }) ||
		slices.ContainsFunc(avoided, func(r platstore.RuleTally) bool {
			return c.ids[r.ConceptID] || slices.ContainsFunc(terms.LookupLocales(tgtLoc), func(l model.LocaleID) bool {
				return c.avoided[l][strings.ToLower(r.Subject)]
			})
		})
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
	oracleFor := func(proj *platstore.Project) (recheckOracle, error) {
		rules, err := s.workspaceWordRules(ctx, slug, proj.ID, "")
		if err != nil {
			return nil, fmt.Errorf("read the word rules of workspace %s: %w", wsID, err)
		}
		var promoted []coreprofile.TermRule
		for _, r := range rules {
			// A rule that only reports takes no approval back.
			if strings.ToLower(r.Term) == lowerTerm && !r.Advisory {
				promoted = append(promoted, r)
			}
		}
		if len(promoted) == 0 {
			return nil, nil
		}
		sets := voicescope.WordRuleSets(promoted)
		return func(sb *venue.StoredBlock, tgtLoc model.LocaleID) (bool, error) {
			return targetUsesRules(sets, sb.Block, tgtLoc), nil
		}, nil
	}
	return s.recheckWorkspaceTargets(ctx, wsID, "rule:"+profileID+":"+lowerTerm, oracleFor, actor)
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
func (s *Server) recheckWorkspaceTargets(ctx context.Context, wsID, reason string, oracleFor func(*platstore.Project) (recheckOracle, error), actor string) error {
	if s.ContentStore == nil {
		return nil
	}
	projects, err := s.ContentStore.ListWorkspaceProjects(ctx, wsID)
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
		violates, err := oracleFor(proj)
		if err != nil {
			failed = append(failed, fmt.Errorf("project %s: %w", proj.ID, err))
			continue
		}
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
					if back, err := violates(sb, loc); err != nil {
						return err
					} else if !back {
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
		s.publishEditorBlockChange(editorBlockChange(proj.ID, sb.Block.ID, sb.ItemName, "main", "updated", actor, ""))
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

// workspaceTermsByID returns the terms of the workspace with the id.
func (s *Server) workspaceTermsByID(ctx context.Context, wsID string) (terms.Store, error) {
	if s.wsStores == nil {
		return nil, errKnowledgeUnavailable
	}
	return s.wsStores.termsOf(ctx, wsID)
}

// conceptHasForbiddenTerm reports whether a concept carries a forbidden or
// competitor term, the only kind a target violates by containing it.
func conceptHasForbiddenTerm(c termtypes.Concept) bool {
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
func conceptHasMandatedTerm(c termtypes.Concept) bool {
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
