package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/changes"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// ApprovePassingRequest scopes a bulk approve-passing pass. Every field is
// optional: an empty stream defaults to the project's default stream (then
// "main"), and an empty Locales approves across every target language the caller
// may review.
//
// Item, Collection, Pinned and CoAuthored narrow the pass as the same scopes
// narrow the review queue the person read, and a translation outside them stays
// pending, so the pass never approves outside what the person saw.
type ApprovePassingRequest struct {
	Stream  string   `json:"stream,omitempty"`
	Locales []string `json:"locales,omitempty"`
	// Collection narrows the pass to the items of one collection, as the
	// queue's ?collection= does. An empty string is the items in no
	// collection; an absent field takes every item.
	Collection *string `json:"collection,omitempty"`
	// Pinned narrows the pass to a pinned collection's blocks, by the
	// collection's id, as the queue's ?pinned= does.
	Pinned string `json:"pinned,omitempty"`
	// Item narrows the pass to the blocks of one item, by its name, as the
	// review session's item filter narrows the queue it shows.
	Item string `json:"item,omitempty"`
	// CoAuthored narrows the pass as it narrows the review queue the person
	// read (?coauthored=): "agent" takes only the translations an agent or an
	// AI model wrote, "mine" only those of them the caller pushed. The pass
	// leaves every other translation pending, so it never approves outside
	// what the person saw.
	CoAuthored string `json:"coauthored,omitempty"`
	// DryRun answers with the numbers the pass would, and changes nothing.
	DryRun bool `json:"dry_run,omitempty"`
}

// ApprovePassingResponse reports what the bulk pass did. RemainingPending is
// the count of targets still awaiting review after the pass. ReviewCompleted
// is true when this pass emptied the project's whole review queue and started
// the completing convergence run and delivery.
//
// The Skipped* fields name the bar each excluded target missed, the same bars
// the review queue's entries carry. A target that misses several is counted
// against the first in gate order: checks, then terminology, then voice.
// SkippedTermsNotChecked and SkippedVoiceNotChecked count targets in a locale
// that dimension governs with no verdict or score yet. SkippedSelfAuthored
// counts translations the caller wrote, in a workspace whose
// separation-of-duties policy blocks self-approval. SkippedOriginalChanged
// counts translations that miss no bar and whose original has changed since
// they were made: a person reads both texts and approves such a one by itself.
// The seven sum to Skipped.
//
// SelfReviewed counts translations the caller directed, in a team under a
// warn or block policy, that the pass recorded as the caller's self-review: a
// self-review already recorded at the same wording is not counted again. Each
// stays pending, a peer's approval decides it, and none is in Skipped.
type ApprovePassingResponse struct {
	Approved               int  `json:"approved"`
	Skipped                int  `json:"skipped"`
	SkippedFailingChecks   int  `json:"skipped_failing_checks"`
	SkippedTermViolations  int  `json:"skipped_term_violations"`
	SkippedTermsNotChecked int  `json:"skipped_terms_not_checked"`
	SkippedBelowVoiceBar   int  `json:"skipped_below_voice_bar"`
	SkippedVoiceNotChecked int  `json:"skipped_voice_not_checked"`
	SkippedSelfAuthored    int  `json:"skipped_self_authored"`
	SkippedOriginalChanged int  `json:"skipped_original_changed"`
	SelfReviewed           int  `json:"self_reviewed"`
	RemainingPending       int  `json:"remaining_pending"`
	ReviewCompleted        bool `json:"review_completed"`
}

// HandleApprovePassing bulk-approves every block whose target for a locale is
// awaiting review and clears the ship bar: no error-severity finding from the
// project's checks, term-compliant for the locale, and at or above the voice
// compliance bar. A block that misses a bar, or lacks a result for a bar that
// governs the locale, is left pending for a person, and so is a translation
// whose original has changed since it was made. When the whole review
// queue empties, the loop continues to a completing convergence run and
// delivery.
//
// Every promotion is a decide operation sent through the stream's change
// service as the caller, bound to the translation the pass read. It reaches
// the decision ledger and the workspace content memory as any other approval
// does. A translation that moved since the pass read it stays pending, as
// does one the caller wrote under a separation-of-duties policy that blocks
// self-approval.
//
// POST /:ws/:id/review/approve-passing { "stream"?: "main", "locales"?: ["fr"], "collection"?: "c-docs", "pinned"?: "<id>", "item"?: "app.json", "coauthored"?: "agent" | "mine", "dry_run"?: true }
func (s *Server) HandleApprovePassing(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermReview); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	var req ApprovePassingRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	proj, err := s.requestProject(c)
	if err != nil {
		return err
	}
	stream := refParamWithProject(c, proj)
	if req.Stream != "" {
		stream = req.Stream
	}
	switch req.CoAuthored {
	case "", platstore.CoAuthoredAgent, platstore.CoAuthoredMine:
	default:
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: fmt.Sprintf("coauthored %q is neither agent nor mine", req.CoAuthored)})
	}

	scope := approveScope{collection: req.Collection, item: req.Item, coAuthored: req.CoAuthored, dryRun: req.DryRun}
	if req.Pinned != "" {
		pin, handled, err := s.pinnedScopeByID(c, strings.TrimSpace(req.Pinned))
		if handled || err != nil {
			return err
		}
		scope.contentKeys = map[string]bool{}
		for _, k := range pin.contentKeys() {
			scope.contentKeys[k] = true
		}
	}

	resp, err := s.approvePassing(c, proj, stream, req.Locales, nil, nil, scope)
	if err != nil {
		return gateErr(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}

// approveScope is the part of the review queue a pass works on: the scopes the
// queue the person read was narrowed by (ApprovePassingRequest). The zero
// value takes every translation.
type approveScope struct {
	// collection keeps the items of one collection; "" the items in none.
	collection *string
	// item keeps the blocks of the item of this name; "" takes every item.
	item string
	// contentKeys keeps the blocks of a pinned collection by content key.
	// Nil takes every block.
	contentKeys map[string]bool
	// coAuthored keeps the translations an agent wrote, or those of them the
	// caller pushed (inCoAuthoredScope).
	coAuthored string
	// dryRun counts what the pass would do and records nothing.
	dryRun bool
}

// approvePassing runs one approve-passing pass over the stream, in the
// project's target languages narrowed to wantedLocales (all when empty) and to
// the caller's language scope. Each decision carries reasons in the ledger:
// the review plan's settle step passes venue.ReasonReviewPolicy. The items of
// skipCollections are left alone ("" names the items in no collection).
// scope narrows the candidates as the review queue's scopes do; a candidate
// outside it is counted as pending.
func (s *Server) approvePassing(c *echo.Context, proj *platstore.Project, stream string, wantedLocales, reasons, skipCollections []string, scope approveScope) (ApprovePassingResponse, error) {
	ctx := c.Request().Context()
	pid := proj.ID
	coAuthored := scope.coAuthored
	skipItems, err := itemsInCollections(ctx, s.ContentStore, pid, stream, skipCollections)
	if err != nil {
		return ApprovePassingResponse{}, err
	}
	var inCollection map[string]bool
	if scope.collection != nil {
		if inCollection, err = itemsInCollections(ctx, s.ContentStore, pid, stream, []string{*scope.collection}); err != nil {
			return ApprovePassingResponse{}, err
		}
	}
	// Candidate locales: the project's target languages, narrowed by the optional
	// locales filter and by the caller's own language scope (a reviewer scoped to
	// fr cannot approve de). project_languages empty = all languages allowed.
	wanted := map[string]bool{}
	for _, l := range wantedLocales {
		wanted[l] = true
	}
	allowed := callerLanguages(c)
	allowedSet := map[string]bool{}
	for _, l := range allowed {
		allowedSet[l] = true
	}
	var locales []model.LocaleID
	for _, loc := range proj.TargetLanguages {
		ls := string(loc)
		if len(wanted) > 0 && !wanted[ls] {
			continue
		}
		if len(allowedSet) > 0 && !allowedSet[ls] {
			continue
		}
		locales = append(locales, loc)
	}

	// The same gate the dashboard ship/compliant pass uses, resolved once: a
	// pending draft that uses a forbidden term, misses a mandated one, or whose
	// present words score under the bar of the voice in force where they sit
	// must not be auto-approved. Nil gate (no terms/voice store) is a no-op.
	wsID, _ := c.Get("workspace_id").(string)
	gate, err := s.resolveTermGate(ctx, proj, stream, wsID, locales)
	if err != nil {
		return ApprovePassingResponse{}, err
	}

	approved, skipped, remaining := 0, 0, 0
	skippedBy := map[approveBlocker]int{}
	touchedSet := map[model.LocaleID]bool{}
	perLocale := map[model.LocaleID]int{}
	sodRefused, sodViolations := 0, 0
	// The translations the caller directed: self-reviewed for a peer, or, as
	// the workspace's only reviewer, approved by the caller's self-review.
	selfReviewed := map[model.LocaleID]int{}
	selfDecided := map[model.LocaleID]int{}
	sodActor, _ := c.Get("user_id").(string)
	sodMode := platauth.SoDOff

	// The decisions of the whole pass go through one change of the stream:
	// its ledger resolves the decider and the workspace memory once, and one
	// authorship query per batch answers the separation-of-duties policy. A
	// block whose translation the caller wrote themselves is left pending
	// under a blocking policy, the same outcome a failing check produces. The
	// review loop continues once, after the pass.
	sc := s.newStreamChange(ctx, c, proj, stream, wsID, c.Param("ws"), requestSender(c))
	sc.holdLoop = true
	sc.decide.quiet = true
	person := change.Actor{Kind: change.ActorPerson, Name: sc.sender.userID}
	localeStrings := make([]string, 0, len(locales))
	for _, loc := range locales {
		localeStrings = append(localeStrings, string(loc))
	}

	// A batch at a time: decide it, write back the blocks it changed, count
	// what it leaves pending, drop it. Reading a whole project's blocks, and
	// holding every modified one until the end, runs the server out of memory
	// on a large corpus.
	//
	// A failure part-way leaves the earlier batches approved. The operation is
	// idempotent: running it again approves what is still pending.

	// Safe to write during the walk: the cursor is keyed on block id and an
	// approval changes a target's status, never an id, so the page boundary the
	// next query resumes from cannot move underneath it.
	walkErr := platstore.EachBlockBatch(ctx, s.ContentStore,
		platstore.BlockQuery{ProjectID: pid, Stream: stream},
		platstore.DefaultBlockBatch,
		func(batch []*venue.StoredBlock) error {
			blockIDs := make([]string, 0, len(batch))
			for _, sb := range batch {
				if sb != nil && sb.Block != nil {
					blockIDs = append(blockIDs, sb.Block.ID)
				}
			}
			sod, err := s.newReviewSoD(ctx, c, pid, stream, blockIDs, localeStrings)
			if err != nil {
				return err
			}
			sod.quiet()
			sc.decide.sod = sod
			// Under "mine", the member each translation's last attributed
			// write names, as the review queue reads it.
			var wrote map[platstore.TargetRef]string
			var credits map[platstore.TargetRef]platstore.TargetCredit
			if coAuthored == platstore.CoAuthoredMine {
				authors, ok := s.ContentStore.(platstore.TargetAuthorStore)
				if !ok {
					return errors.New("approve passing: this store cannot say who wrote a translation")
				}
				if wrote, err = authors.LastTargetAuthors(ctx, pid, stream, blockIDs, localeStrings); err != nil {
					return err
				}
				if credits, err = authors.TargetCredits(ctx, pid, stream, blockIDs, localeStrings); err != nil {
					return err
				}
			}

			// What the caller already self-reviewed at its current wording is
			// not recorded again.
			var seen map[platstore.TargetRef]platstore.SelfReview
			authorStore, _ := s.ContentStore.(platstore.TargetAuthorStore)
			if authorStore != nil {
				if seen, err = authorStore.SelfReviews(ctx, pid, stream, blockIDs, localeStrings); err != nil {
					return err
				}
			}

			// A rejected translation waits for a new draft: approving it with
			// the ones that pass would undo a reviewer's decision.
			rejected, err := rejectedAwaitingDraft(ctx, s.ContentStore, pid, stream, blockIDs)
			if err != nil {
				return err
			}

			outdated, err := outdatedTranslations(ctx, s.ContentStore, pid, stream, batch, locales)
			if err != nil {
				return err
			}

			// The checks judged each translation beside its original as this
			// batch read it, so an approval binds to that original too.
			set := change.Set{RequireBasis: true}
			pending := 0
			for _, sb := range batch {
				if sb == nil || sb.Block == nil || !sb.Block.Translatable || skipItems[sb.ItemName] {
					continue
				}
				inScope := (scope.item == "" || sb.ItemName == scope.item) &&
					(scope.collection == nil || inCollection[sb.ItemName]) &&
					(scope.contentKeys == nil || scope.contentKeys[sb.ContentHash])
				for _, loc := range locales {
					if !targetPendingReview(sb.Block, loc, rejected) {
						continue // untranslated, or already decided: not a candidate
					}
					if !inScope || !inCoAuthoredScope(sb.Block, loc, coAuthored, wrote, credits, sodActor) {
						pending++ // outside what the person reviewed: left for later
						continue
					}
					blocker := blockApproveBlocker(ctx, sb.Block, sb.ItemName, loc, gate)
					if blocker == approveBlockerNone && outdated[platstore.TargetRef{BlockID: sb.Block.ID, Locale: string(loc)}] {
						blocker = approveBlockerOriginal
					}
					var refused error
					if blocker == approveBlockerNone {
						refused = sod.vet(sb.Block.ID, string(loc))
					}
					switch {
					case blocker != approveBlockerNone:
						// Left pending for a person, and counted by the bar it
						// missed, or as one whose original changed.
						skipped++
						skippedBy[blocker]++
						pending++
					case selfReviewRefusal(refused):
						// The caller directed this translation, in a team: the
						// pass records their self-review, and a peer decides.
						text := sb.Block.TargetText(loc)
						ref := platstore.TargetRef{BlockID: sb.Block.ID, Locale: string(loc)}
						if prior, ok := seen[ref]; authorStore != nil && (!ok || prior.By != sodActor || prior.Text != text) {
							if !scope.dryRun {
								if err := authorStore.RecordSelfReview(ctx, pid, stream, sb.Block.ID, string(loc), sodActor, text); err != nil {
									return err
								}
							}
							selfReviewed[loc]++
						}
						pending++
					case refused != nil:
						// The caller wrote this translation and the workspace
						// blocks self-approval: left pending for someone else.
						sodRefused++
						pending++
					default:
						if sod.selfDecided(sb.Block.ID, string(loc)) {
							selfDecided[loc]++
						}
						set.Ops = append(set.Ops, change.Op{Kind: change.KindDecide,
							At:      change.Ref{Doc: sb.ItemName, Block: sb.Block.ID, Edition: model.EditionKey{Locale: loc}},
							IfMatch: platstore.TargetRevision(sb, loc),
							Basis:   sb.SourceRevision,
							Body:    &change.Decide{Outcome: change.OutcomeEstablish, Reasons: reasons}})
					}
				}
			}
			sodViolations += sod.violations()
			sodMode = sod.mode()
			if scope.dryRun {
				approved += len(set.Ops)
			}
			if len(set.Ops) == 0 || scope.dryRun {
				remaining += pending
				return nil
			}

			res, applied, _, err := sc.applyEach(ctx, set, person)
			if err != nil {
				return err
			}
			// What this batch leaves pending: the excluded targets, and an
			// approval the change service refused because its translation or
			// its original moved since the pass read it.
			landed := 0
			if res != nil && res.Status != change.SetRefused {
				for i, op := range res.Ops {
					if op.Status != change.OpApplied && op.Status != change.OpUnchanged {
						continue
					}
					landed++
					if op.Status == change.OpApplied {
						loc := applied[i].At.Edition.Locale
						approved++
						perLocale[loc]++
						touchedSet[loc] = true
					}
				}
			}
			remaining += pending + len(set.Ops) - landed
			if changes.Busy(res) != nil {
				return platstore.ErrStreamBusy
			}
			return nil
		})
	// A push that takes the stream during the pass ends it. The approvals made
	// before it stand and are followed up below; the caller is asked to run the
	// pass again for the rest.
	busy := errors.Is(walkErr, platstore.ErrStreamBusy)
	if walkErr != nil && !busy {
		return ApprovePassingResponse{}, walkErr
	}

	selfReviewedTotal := 0
	for _, n := range selfReviewed {
		selfReviewedTotal += n
	}
	resp := ApprovePassingResponse{
		Approved:               approved,
		Skipped:                skipped + sodRefused,
		SkippedFailingChecks:   skippedBy[approveBlockerChecks],
		SkippedTermViolations:  skippedBy[approveBlockerTerms],
		SkippedTermsNotChecked: skippedBy[approveBlockerTermsNotChecked],
		SkippedBelowVoiceBar:   skippedBy[approveBlockerVoice],
		SkippedVoiceNotChecked: skippedBy[approveBlockerVoiceNotChecked],
		SkippedSelfAuthored:    sodRefused,
		SkippedOriginalChanged: skippedBy[approveBlockerOriginal],
		SelfReviewed:           selfReviewedTotal,
		RemainingPending:       remaining,
	}
	if scope.dryRun {
		return resp, nil
	}

	touched := make([]model.LocaleID, 0, len(touchedSet))
	for loc := range touchedSet {
		touched = append(touched, loc)
	}
	actor, _ := c.Get("user_id").(string)
	resp.ReviewCompleted = s.advanceReviewLoop(ctx, proj, stream, touched, actor)

	s.shipInputsChanged(ctx, wsID, pid, stream)

	// One separation-of-duties record for the pass, with how many targets it
	// covered. A record per block would flood the bus a corpus-sized pass
	// shares with every other subscriber.
	if sodViolations > 0 {
		s.recordSoDViolation(c, sodActor, "approve_passing:"+pid+":"+stream, sodMode, sodViolations)
	}

	// One audit record per locale the pass promoted. The unit is the pass
	// because that is what the person decided: they approved a rule, and the
	// server applied it to whatever cleared the bar. Which blocks it took, and
	// who took them, is the decision ledger written above, block by block.
	for loc, n := range perLocale {
		s.emitAudit(c, auditEvent{
			Type:         platev.EventReviewBulkApproved,
			ProjectID:    pid,
			ResourceType: "project",
			ResourceID:   pid,
			Data: map[string]string{
				"locale":                string(loc),
				"stream":                stream,
				"approved":              strconv.Itoa(n),
				"skipped":               strconv.Itoa(skipped + sodRefused),
				"skipped_self_authored": strconv.Itoa(sodRefused),
			},
			After: map[string]string{"status": string(model.TargetStatusEstablished)},
		})
	}

	// One self-review record per locale the pass self-reviewed or decided
	// by self-review, with how many translations it covered.
	for loc, n := range selfReviewed {
		s.emitAudit(c, auditEvent{
			Type: platev.EventType(eventTranslationSelfReview), ProjectID: pid,
			ResourceType: "project", ResourceID: pid, Effect: "allow",
			Data: map[string]string{"actor": sodActor, "locale": string(loc), "stream": stream,
				"mode": string(sodMode), "decides": "false", "count": strconv.Itoa(n)},
		})
	}
	for loc, n := range selfDecided {
		s.emitAudit(c, auditEvent{
			Type: platev.EventType(eventTranslationSelfReview), ProjectID: pid,
			ResourceType: "project", ResourceID: pid, Effect: "allow",
			Data: map[string]string{"actor": sodActor, "locale": string(loc), "stream": stream,
				"mode": string(sodMode), "decides": "true", "count": strconv.Itoa(n)},
		})
	}

	if busy {
		return ApprovePassingResponse{}, walkErr
	}
	return resp, nil
}

// inCoAuthoredScope reports whether a pending translation is one the review
// queue's ?coauthored= value selects: any translation for an empty value; for
// "agent", one an agent or an AI model wrote (coAuthorOf); for "mine", one of
// those whose last attributed write names the caller.
func inCoAuthoredScope(b *model.Block, loc model.LocaleID, coAuthored string, wrote map[platstore.TargetRef]string, credits map[platstore.TargetRef]platstore.TargetCredit, caller string) bool {
	if coAuthored == "" {
		return true
	}
	target, _ := b.TargetEdition(loc)
	if _, ok := coAuthorOf(target.Origin); !ok {
		return false
	}
	if coAuthored == platstore.CoAuthoredMine {
		return wroteBy(wrote, credits, platstore.TargetRef{BlockID: b.ID, Locale: string(loc)}, caller)
	}
	return true
}

// wroteBy reports whether caller wrote the translation ref names: as its last
// writer, or as a person credited with writing its wording in another file of
// the project. The review gate refuses either as its approver under a blocking
// policy.
func wroteBy(wrote map[platstore.TargetRef]string, credits map[platstore.TargetRef]platstore.TargetCredit, ref platstore.TargetRef, caller string) bool {
	return caller != "" && (wrote[ref] == caller || slices.Contains(credits[ref].Authors, caller))
}

// ownWork is wroteBy for a surface that knows which translations the caller
// directed rather than wrote by hand: directed work is not their own unless
// they are credited with writing its wording elsewhere.
func ownWork(wrote map[platstore.TargetRef]string, credits map[platstore.TargetRef]platstore.TargetCredit, directed map[platstore.TargetRef]bool, ref platstore.TargetRef, caller string) bool {
	if caller == "" {
		return false
	}
	if slices.Contains(credits[ref].Authors, caller) {
		return true
	}
	return wrote[ref] == caller && !directed[ref]
}

// selfReviewRefusal reports whether err is the gate's answer to an approval of
// work the caller directed, in a team: a self-review a peer decides.
func selfReviewRefusal(err error) bool {
	fault, ok := errors.AsType[reviewFault](err)
	return ok && fault.msg == selfReviewNotice
}
