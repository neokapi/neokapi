package jobs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/review"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A push moves content. It does not decide.
//
// Whoever ran `kapi push` wrote the rungs and the decision records it
// carries. So every rung above translated and every verdict is put to the
// questions the web's review surfaces ask (bowrain/review): does this user
// hold review permission for the language, and does separation of duties
// pass.
//
// What fails is demoted, not dropped: the content lands at translated.
// Lowering an established target is a withdrawal and needs review permission. A refused withdrawal keeps
// the venue's record and sends it back. A different translation or source is
// an edit and lands at translated.

// pushGovernor holds one push's answer: the gate, the identities the answer is
// about, and the report of what it refused.
type pushGovernor struct {
	// governance is the audit record of the governance this push changed
	// (materializeGovernance).
	governance []platev.Event
	gate       *review.Gate
	permits    *review.LanguagePermits
	actor      string
	// tool is the tool whose token made the push, empty for any other push.
	tool string
	// viaToken reports that an API token made the push: a tool's token, or
	// any other. Such a push carries no verdict. Every approval and withdrawal
	// in it is refused whatever the token's scopes and its issuer's
	// permissions, because a token does not show who approved. The refusal of
	// an approval is counted under venue.RefusedTokenApproval and names no
	// unit, so the producer keeps its approval records.
	viaToken bool
	// source is the project's source language, which the revision of a
	// pushed block's source is taken under, as the store takes the revision
	// of the source it holds (venue.SourceRevision).
	source model.LocaleID

	// rows holds the rows the venue has of the items this push names, by item
	// and row id, which is what authorship is keyed on. A block the venue does
	// not hold yet is absent: nobody has written that translation here, so
	// nobody can be conflicted about it.
	rows map[unitRef]bool
	// unitID maps an (item, unit), as a block or a decision names it, to the
	// same row.
	unitID map[unitRef]string
	// ledger holds the decisions recorded on the units this push's decisions
	// name, under the path each has once the push has moved its files. A unit
	// can have one and no row.
	ledger map[unitVariantRef]venue.UnitDecision
	// held is each translation the venue holds, by row and variant: what an
	// approval or a withdrawal the push carries is compared with, and the
	// audit trail's rung before the change.
	held map[targetRef]heldTranslation
	// priorSource is the revision of each stored row's source: with held, the
	// pairing a standing decision blessed. A pushed target that keeps both and
	// lowers the rung is a withdrawal; one that changes either, an inline code
	// included, is an edit.
	priorSource map[string]string
	// pushedRevision is the revision of each translation this push writes over
	// a stored target. A decision in the same push is judged against it rather
	// than against held, because it is the translation the venue holds once
	// the push lands.
	pushedRevision map[targetRef]string

	counts   map[refusalRef]int
	units    []venue.RefusedUnit
	accepted map[acceptedKey]acceptedRung
	// withdrawals indexes each refused withdrawal by unit into units, or -1
	// when the list was full. A push states a withdrawal twice, on the block
	// and in its decision record, and the report counts it once and attaches
	// the venue's standing record to it.
	withdrawals map[unitVariantRef]int
	// writers names who wrote by hand, on their checkout, the translation of
	// each unit this push's verdicts judge (noteWriters). The gate judges an
	// approval of it as that person's, as it judges a person who edits and
	// approves in one change in the editor.
	writers map[unitVariantRef]handWriter

	// priorSourceStatus is the status each stored row's source holds now.
	priorSourceStatus map[string]model.SourceStatus
	// writesSource names the units whose source wording this push writes
	// (indexPushedSources).
	writesSource map[unitRef]bool
	// sourceVerdicts is the answer about each source approval this push
	// carries, and refusedSources the approvals it did not accept, in the
	// order they were judged (push_governance_source.go).
	sourceVerdicts map[unitRef]sourceVerdict
	refusedSources []refusedSourceApproval
	// unnamed counts the refusals the report names no unit for by design: a
	// source approval, and an approval a token pushed. tokenRefused holds the
	// units counted for the second.
	unnamed      int
	tokenRefused map[unitVariantRef]bool
	// refusedApprovals holds the refused approvals already counted.
	refusedApprovals map[refusedApproval]bool
	// staleRefused holds the units whose pushed verdict was refused for a
	// newer one the venue holds (push_governance_verdicts.go).
	staleRefused map[unitVariantRef]bool

	// The proposed source approvals (push_governance_proposals.go). proposing
	// is set when the push's transaction records them; declined names the
	// approvals a reviewer already declined; proposed counts, per language,
	// the approvals this push sends for review; filed is what the
	// transaction recorded.
	proposing   bool
	workspaceID string
	declined    map[platstore.SourceApprovalKey]bool
	proposed    map[string]int
	filed       []platstore.FiledSourceApproval

	// staged are the audit events written on the push's transaction
	// (push_governance_audit.go), published once it has committed.
	staged []platev.Event
}

// refusedSourceApprovals are the source approvals this push carried and the
// venue did not accept, each with its pusher, its unit and the revision of the
// source it blessed.
func (g *pushGovernor) refusedSourceApprovals() []refusedSourceApproval {
	return g.refusedSources
}

// noteWriters resolves who wrote by hand the translations this push's
// verdicts judge: what earlier pushes recorded (platstore.EditionWriterStore),
// updated by the edition writes this push carries. A write of a revision an
// earlier push recorded keeps that push's author, so a checkout that pulled a
// colleague's record and sends it again is not taken for its author. A write
// of another revision by hand is the pusher's (venue.EditionWrite.ByHand),
// and one by anybody else ends the earlier author's claim. A file this push
// moves has the writers recorded at the path it moves from (movedFrom), as it
// has once the push has moved it.
//
// It reports an error when a store that keeps the writers failed to answer,
// which fails the push as an unreadable authorship does.
func (g *pushGovernor) noteWriters(ctx context.Context, deps *WorkerDeps, projectID, stream string, staged []stagedGroup, decisions []venue.UnitDecision, writes []venue.EditionWrite, movedFrom map[string]string) error {
	if !g.judging() {
		return nil
	}
	known := map[unitVariantRef]handWriter{}
	if ws, ok := deps.ContentStore.(platstore.EditionWriterStore); ok {
		items := judgedItems(staged, decisions)
		for _, item := range items {
			if from := movedFrom[item]; from != "" && !slices.Contains(items, from) {
				items = append(items, from)
			}
		}
		rows, err := ws.EditionWriters(ctx, projectID, stream, items)
		if err != nil {
			return fmt.Errorf("read who wrote the translations the push judges: %w", err)
		}
		recordedAt := func(r platstore.EditionWriter) string { return r.ItemName }
		for path, r := range afterMoves(rows, recordedAt, movedFrom) {
			ref := unitVariantRef{item: path, unit: r.Unit, variant: r.Variant}
			if _, stands := known[ref]; !stands {
				known[ref] = handWriter{author: r.Author, revision: r.Revision}
			}
		}
	}
	for _, w := range writes {
		ref := unitVariantRef{item: w.ItemName, unit: w.Unit, variant: w.Variant}
		prev, had := known[ref]
		switch {
		case had && prev.revision == w.Revision:
			// The write an earlier push recorded, sent again.
		case w.ByHand():
			known[ref] = handWriter{author: g.actor, revision: w.Revision}
		case had:
			delete(known, ref)
		}
	}
	g.writers = known
	return nil
}

// standingDecisions leaves one record for each unit and variant: the one the
// ledger would hold after taking them in order. The later by record time
// stands, and of two with one time, or with none, the later in the list, as
// the store has it (DecisionStore.UpsertUnitDecisions). The gate then judges
// the record that is written and no other.
func standingDecisions(decisions []venue.UnitDecision) []venue.UnitDecision {
	at := make(map[unitVariantRef]int, len(decisions))
	out := make([]venue.UnitDecision, 0, len(decisions))
	for _, d := range decisions {
		ref := unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}
		i, seen := at[ref]
		if !seen {
			at[ref] = len(out)
			out = append(out, d)
			continue
		}
		if prior := out[i]; prior.Updated != "" && d.Updated != "" && d.Updated < prior.Updated {
			continue
		}
		out[i] = d
	}
	return out
}

// handWriter is who wrote one revision of a translation by hand. They are not
// the author of any other revision.
type handWriter struct{ author, revision string }

// wrote reports whether somebody is recorded writing revision. An empty
// revision names no wording, so nobody is.
func (w handWriter) wrote(revision string) bool {
	return w.author != "" && revision != "" && w.revision == revision
}

// afterMoves yields each record with the path it is at once the push has moved
// its files: the new path for a record at a path a file moves from, and its own
// path for any other. The records of moving files come first, so where two have
// the same path, unit and variant, the first is the one the rename keeps.
func afterMoves[R any](records []R, recordedAt func(R) string, movedFrom map[string]string) iter.Seq2[string, R] {
	movedTo := make(map[string]string, len(movedFrom))
	for to, from := range movedFrom {
		movedTo[from] = to
	}
	return func(yield func(string, R) bool) {
		for _, moving := range []bool{true, false} {
			for _, r := range records {
				at := recordedAt(r)
				to, moves := movedTo[at]
				if moves == moving && !yield(cmp.Or(to, at), r) {
					return
				}
			}
		}
	}
}

// judgedItems names the items a push's verdicts are about: the items its
// blocks and its decisions belong to.
func judgedItems(staged []stagedGroup, decisions []venue.UnitDecision) []string {
	seen := map[string]bool{}
	var out []string
	add := func(item string) {
		if item != "" && !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	for _, group := range staged {
		add(group.ItemName)
	}
	for _, d := range decisions {
		add(d.ItemName)
	}
	sort.Strings(out)
	return out
}

// gateKey is what the gate judges one unit's translation by: the row the venue
// holds, or, for a unit arriving for the first time, the unit itself.
func gateKey(blockID, item, unit string) string {
	if blockID != "" {
		return blockID
	}
	// The item and unit are quoted, so no two pairs share a key.
	return "unit:" + strconv.Quote(item) + strconv.Quote(unit)
}

// recordPushGovernance stores what the review gate refused on the push's job
// row, where the status endpoint reads it back for the waiting `kapi push`.
//
// Best-effort: the content has landed and the transition has committed, so a
// failure here must not fail the push. It is logged rather than dropped,
// because a report that never arrives is a producer that goes on re-sending
// the same refused verdicts, and nothing anywhere saying why.
func recordPushGovernance(ctx context.Context, deps *WorkerDeps, jobID string, report venue.PushGovernance) {
	if (report.Empty() && len(report.Verdicts) == 0) || deps.JobStore == nil {
		return
	}
	payload, err := json.Marshal(report)
	if err != nil {
		slog.WarnContext(ctx, "could not render the push governance report", "job_id", jobID, "error", err)
		return
	}
	if err := deps.JobStore.SetPushGovernance(ctx, jobID, string(payload)); err != nil {
		slog.WarnContext(ctx, "could not record what the push governance refused; the producer will not be told",
			"job_id", jobID, "error", err)
	}
}

// judging reports whether this push carries anything the gate has to judge.
func (g *pushGovernor) judging() bool { return g != nil && g.gate != nil }

// err reports a permission question that could not be answered. It is checked
// inside the transition, so a push whose governance could not be resolved rolls
// back rather than landing with its verdicts silently demoted.
func (g *pushGovernor) err() error {
	if g == nil || g.permits == nil {
		return nil
	}
	return g.permits.Err()
}

// summary is the one line a push's log carries when the gate refused anything.
func (g *pushGovernor) summary() string {
	report := g.report()
	if report.Empty() {
		return ""
	}
	parts := make([]string, 0, len(report.Refusals))
	for _, p := range report.Proposed {
		parts = append(parts, fmt.Sprintf("%d source approval(s) for %s sent for review", p.Count, p.Locale))
	}
	for _, r := range report.Refusals {
		parts = append(parts, fmt.Sprintf("%d %s(s) for %s (%s)", r.Count, r.Kind, r.Locale, r.Reason))
	}
	return "Not accepted by the platform's review governance: " + strings.Join(parts, ", ")
}

// unitRef names a decision's unit within the item that scopes its identity.
type unitRef struct{ item, unit string }

// refusalRef is one line of the report: a language, a kind of verdict and the
// reason it was refused.
type refusalRef struct{ locale, kind, reason string }

// acceptedRung is one rung change this push made that the audit trail records:
// which target moved, from where to where.
//
// The target is named twice over. blockID is the venue's row when the push
// found one; item and unit are the durable identity, which is all a block
// arriving for the first time has until the transition stores it. The audit
// entry names the row, so an unresolved one is looked up after the commit.
type acceptedRung struct {
	blockID  string
	item     string
	unit     string
	locale   string
	from, to model.TargetStatus
}

// acceptedKey is one target, however the push named it: a push states a
// promotion twice (on the block and in the decision record) and the audit trail
// records the change rather than the statements of it.
type acceptedKey struct{ blockID, item, unit, locale string }

// newPushGovernor resolves everything the gate needs before the transition
// opens: which rows the payload's blocks and units name, the rung and the
// pairing each holds, who last wrote each target by hand, the workspace policy,
// and the pusher's review permission for each language a verdict or a
// withdrawal names.
//
// It reports an error when a question could not be ASKED: an unreadable
// authorship table, a permission lookup that failed, a deployment with no way
// to resolve permissions at all. That fails the push, which is the only safe
// reading: demoting on an unanswerable question would silently discard an
// approval the pusher was entitled to make, and the content is not lost by a
// failed push (the producer still holds it and sends it again).
//
// movedFrom names the files this push moves, by the path it puts each at, with
// the path the venue holds it at until the transition (identityPlan.MovedFrom).
// The rows and the permissions are read here rather than after the move,
// because the lookups use connections of their own, which a push must not wait
// for while it holds its transaction. The transaction reads the rows again and
// judges by those (judgeBy).
//
// needed is nil for the first judgement. A push judged again has what its last
// one was not prepared for: the gate opens whatever the rows say, and has an
// answer for each language in it.
func newPushGovernor(
	ctx context.Context,
	deps *WorkerDeps,
	projectID, stream, workspaceID string,
	source model.LocaleID,
	actor string,
	reach *PushReviewReach,
	staged []stagedGroup,
	decisions []venue.UnitDecision,
	movedFrom map[string]string,
	needed *judgeAgainError,
) (*pushGovernor, error) {
	tool, _ := platev.ToolFromContext(ctx)
	g := &pushGovernor{
		actor:       actor,
		workspaceID: workspaceID,
		tool:        tool.Name,
		viaToken:    tool.Name != "" || (reach != nil && reach.APIToken),
		source:      source,
		ledger:      map[unitVariantRef]venue.UnitDecision{},
		counts:      map[refusalRef]int{},
		accepted:    map[acceptedKey]acceptedRung{},
		withdrawals: map[unitVariantRef]int{},

		sourceVerdicts:   map[unitRef]sourceVerdict{},
		tokenRefused:     map[unitVariantRef]bool{},
		refusedApprovals: map[refusedApproval]bool{},
		staleRefused:     map[unitVariantRef]bool{},
		declined:         map[platstore.SourceApprovalKey]bool{},
		proposed:         map[string]int{},
	}
	g.clearRows()
	if len(staged) == 0 && len(decisions) == 0 {
		return g, nil
	}
	// Whether a push withdraws an established unit is a question about the rows the
	// venue holds, so they are read before deciding whether there is anything
	// to judge at all.
	if err := g.loadPriorRows(ctx, deps, projectID, stream, staged, decisions, movedFrom); err != nil {
		return nil, err
	}
	g.indexPushedTargets(staged)
	g.indexPushedSources(staged)
	approvesSource := g.approvesAnySource(staged)
	if needed == nil && !carriesVerdict(staged, decisions) && !g.withdrawsAny(staged, decisions) && !approvesSource {
		return g, nil // nothing to judge; no permission lookups, no gate
	}
	if g.viaToken {
		// A token records no verdict, so no permission is looked up: every
		// verdict and withdrawal is refused (allow, allowWithdrawal) and the
		// rest of the push lands, with or without a review authority.
		gate, err := review.Open(ctx, review.Config{ProjectID: projectID, WorkspaceID: workspaceID, Stream: stream})
		if err != nil {
			return nil, err
		}
		g.gate = gate
		return g, nil
	}
	if deps.ReviewAuthority == nil {
		return nil, errors.New("this deployment cannot resolve review permissions, so a push carrying approvals or withdrawing an approved translation is refused")
	}
	// The member's permissions, and no more than the request that committed
	// the push could exercise.
	authority := boundAuthority(deps.ReviewAuthority, reach)

	locales := verdictVariants(staged, decisions)
	if approvesSource && source != "" && !slices.Contains(locales, string(source)) {
		locales = append(locales, string(source))
		sort.Strings(locales)
	}

	blockIDs := make([]string, 0, len(g.rows))
	seen := map[string]bool{}
	for row := range g.rows {
		if !seen[row.unit] {
			seen[row.unit] = true
			blockIDs = append(blockIDs, row.unit)
		}
	}
	for _, id := range g.unitID {
		if id != "" && !seen[id] {
			seen[id] = true
			blockIDs = append(blockIDs, id)
		}
	}
	sort.Strings(blockIDs)

	g.permits = review.NewLanguagePermits(ctx, authority, review.Query{
		ProjectID:   projectID,
		WorkspaceID: workspaceID,
		UserID:      actor,
		Permission:  platauth.PermReview,
	})
	cfg := review.Config{
		Actor:       actor,
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		Stream:      stream,
		BlockIDs:    blockIDs,
		Locales:     locales,
		Policy:      authority,
		Permits:     g.permits.Allows,
		// One record for the push, filed with the count, rather than one per
		// unit on a bus that drops what it cannot keep up with.
		Silent: true,
	}
	if authors, ok := deps.ContentStore.(platstore.TargetAuthorStore); ok {
		cfg.Authors = authors
	}
	gate, err := review.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	g.gate = gate
	// Every permission the transition may ask for is looked up here, before it
	// opens, because a lookup uses a connection of its own.
	judged := g.judgedLanguages(staged, decisions, locales)
	if needed != nil {
		judged = append(judged, needed.locales...)
	}
	for _, locale := range judged {
		g.permits.Allows(locale)
	}
	if err := g.err(); err != nil {
		return nil, err
	}
	return g, nil
}

// judgedLanguages is every language this push states something about that the
// gate may be asked about: the languages of its verdicts, of the translations
// it withdraws an approval from, and of every decision record, because the
// ledger may hold an approval of any of them by the time the push applies.
func (g *pushGovernor) judgedLanguages(staged []stagedGroup, decisions []venue.UnitDecision, verdicts []string) []string {
	set := map[string]bool{}
	for _, v := range verdicts {
		set[decisionLocale(venue.UnitDecision{Variant: v})] = true
	}
	for _, d := range decisions {
		set[decisionLocale(d)] = true
	}
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil {
				continue
			}
			blockID := g.rowFor(group.ItemName, b)
			for key, target := range b.EachEdition {
				if g.withdrawsEstablished(blockID, b, key, target) {
					set[string(key.Locale)] = true
				}
			}
		}
	}
	delete(set, "")
	return slices.Sorted(maps.Keys(set))
}

// errJudgeAgain reports that the translations or the decisions the venue holds
// have changed since the push was judged, so that the gate was not prepared for
// something it has to answer now. The push is judged again from the start,
// outside the transition.
var errJudgeAgain = errors.New("the translations or decisions changed while this push was judged; push again")

// judgeAgainError is errJudgeAgain with the languages the next judgement needs
// an answer for.
type judgeAgainError struct{ locales []string }

func (*judgeAgainError) Error() string        { return errJudgeAgain.Error() }
func (*judgeAgainError) Is(target error) bool { return target == errJudgeAgain }

// judgedRowItems is how many items one read of the rows a push is judged by
// covers.
const judgedRowItems = 100

// judgeBy makes the gate judge by what the venue holds on the push's
// transaction: the rows as they stand under the stream's write lock, with the
// files this push moves at their new paths, and the ledger in held. Nothing can
// change either before the push commits. The rows newPushGovernor read are only
// what the gate was prepared by.
//
// It reports errJudgeAgain when the gate was not prepared for what it has to
// judge now. It runs before the gate changes anything the push carries, so a
// second judgement starts from what the push sent.
func (g *pushGovernor) judgeBy(ctx context.Context, tx platstore.PushApplier, projectID, stream string, staged []stagedGroup, decisions, held []venue.UnitDecision) error {
	if len(decisions) == 0 && !carriesTranslation(staged) && !g.claimsAnySource(staged) {
		return nil // the rows decide nothing about this push
	}
	prepared := g.held
	g.clearRows()
	for items := range slices.Chunk(judgedItems(staged, decisions), judgedRowItems) {
		rows, err := tx.JudgedBlocks(ctx, projectID, stream, items, nil)
		if err != nil {
			return fmt.Errorf("read what the venue holds of the pushed files: %w", err)
		}
		byItem := map[string][]*venue.StoredBlock{}
		for _, row := range rows {
			byItem[row.ItemName] = append(byItem[row.ItemName], row)
		}
		for item, rows := range byItem {
			g.indexRows(item, rows)
		}
	}
	if ids := looseIDs(staged); len(ids) > 0 {
		rows, err := tx.JudgedBlocks(ctx, projectID, stream, nil, ids)
		if err != nil {
			return fmt.Errorf("read the rows the push names by id: %w", err)
		}
		g.indexRows("", rows)
	}
	g.ledger = make(map[unitVariantRef]venue.UnitDecision, len(held))
	for _, d := range held {
		g.ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
	}
	g.indexPushedTargets(staged)
	g.indexPushedSources(staged)
	return g.prepared(staged, decisions, prepared)
}

// prepared reports errJudgeAgain when the gate cannot answer for what the push
// carries: it never opened and there is something to judge, it has no answer
// about a language, or a translation a verdict is about is not the one whose
// author it read. was is the translations it was prepared by.
func (g *pushGovernor) prepared(staged []stagedGroup, decisions []venue.UnitDecision, was map[targetRef]heldTranslation) error {
	if g.viaToken && g.gate != nil {
		return nil // a token's verdicts are refused whatever the venue holds
	}
	approvesSource := g.approvesAnySource(staged)
	if g.gate == nil && !approvesSource && !g.withdrawsAny(staged, decisions) {
		return nil
	}
	locales := g.judgedLanguages(staged, decisions, verdictVariants(staged, decisions))
	if approvesSource && g.source != "" && !slices.Contains(locales, string(g.source)) {
		locales = append(locales, string(g.source))
	}
	again := &judgeAgainError{locales: locales}
	if g.gate == nil {
		return again
	}
	for _, locale := range locales {
		if !g.permits.Answered(locale) {
			return again
		}
	}
	for ref := range g.verdictTargets(staged, decisions) {
		if g.held[ref].revision != was[ref].revision {
			return again
		}
	}
	return nil
}

// verdictTargets yields each stored translation a verdict in this push is
// about.
func (g *pushGovernor) verdictTargets(staged []stagedGroup, decisions []venue.UnitDecision) iter.Seq[targetRef] {
	return func(yield func(targetRef) bool) {
		for _, group := range staged {
			for _, b := range group.Blocks {
				blockID := g.rowFor(group.ItemName, b)
				if blockID == "" {
					continue
				}
				auth := b.Authoritative(model.AuthorityPolicy{})
				for key, target := range b.EachEdition {
					if key == auth || model.TargetStatus(target.Status).Rank() <= model.TargetStatusTranslated.Rank() {
						continue
					}
					if !yield(targetRef{blockID: blockID, variant: variantText(key)}) {
						return
					}
				}
			}
		}
		for _, d := range decisions {
			blockID := g.unitID[unitRef{item: d.ItemName, unit: d.Unit}]
			if blockID == "" || !d.CarriesVerdict() {
				continue
			}
			if !yield(targetRef{blockID: blockID, variant: d.Variant}) {
				return
			}
		}
	}
}

// carriesTranslation reports whether any pushed block has a translation.
func carriesTranslation(staged []stagedGroup) bool {
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil {
				continue
			}
			auth := b.Authoritative(model.AuthorityPolicy{})
			for key := range b.EachEdition {
				if key != auth {
					return true
				}
			}
		}
	}
	return false
}

// claimsAnySource reports whether any pushed block arrives with an approved
// source.
func (g *pushGovernor) claimsAnySource(staged []stagedGroup) bool {
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b != nil && claimsSourceApproval(b) {
				return true
			}
		}
	}
	return false
}

// looseIDs are the row ids of the pushed blocks that name no item.
func looseIDs(staged []stagedGroup) []string {
	var ids []string
	for _, group := range staged {
		if group.ItemName != "" {
			continue
		}
		for _, b := range group.Blocks {
			if b != nil && b.ID != "" {
				ids = append(ids, b.ID)
			}
		}
	}
	return ids
}

// clearRows forgets every stored row, and what the push was found to change
// in them.
func (g *pushGovernor) clearRows() {
	g.rows = map[unitRef]bool{}
	g.unitID = map[unitRef]string{}
	g.held = map[targetRef]heldTranslation{}
	g.priorSource = map[string]string{}
	g.priorSourceStatus = map[string]model.SourceStatus{}
	g.pushedRevision = map[targetRef]string{}
	g.writesSource = map[unitRef]bool{}
}

// loadPriorRows reads, once per item, the rows the venue already holds: the
// join between what the payload calls a block and what authorship is keyed on,
// and the rung each target sits on now.
//
// An item the venue has never held has no prior rows and no authorship, which
// is the correct answer for content arriving for the first time. A read that
// fails is an error, because a withdrawal nobody could look for is not one that
// is not there.
func (g *pushGovernor) loadPriorRows(
	ctx context.Context,
	deps *WorkerDeps,
	projectID, stream string,
	staged []stagedGroup,
	decisions []venue.UnitDecision,
	movedFrom map[string]string,
) error {
	for _, itemName := range judgedItems(staged, decisions) {
		rows, err := deps.ContentStore.GetBlocks(ctx, platstore.BlockQuery{
			ProjectID: projectID, Stream: stream, ItemName: cmp.Or(movedFrom[itemName], itemName),
		})
		if err != nil {
			return fmt.Errorf("read what the venue holds of %q: %w", itemName, err)
		}
		g.indexRows(itemName, rows)
	}
	if ids := looseIDs(staged); len(ids) > 0 {
		rows, err := deps.ContentStore.GetBlocks(ctx, platstore.BlockQuery{
			ProjectID: projectID, Stream: stream, IDs: ids, Limit: len(ids),
		})
		if err != nil {
			return fmt.Errorf("read the rows the push names by id: %w", err)
		}
		g.indexRows("", rows)
	}
	return g.loadLedger(ctx, deps, projectID, stream, decisions, movedFrom)
}

// loadLedger reads the decisions recorded on the units the push's decisions
// name, and files each under the path it is recorded at once the push has moved
// its files.
func (g *pushGovernor) loadLedger(ctx context.Context, deps *WorkerDeps, projectID, stream string, decisions []venue.UnitDecision, movedFrom map[string]string) error {
	units := make([]platstore.ItemUnit, 0, len(decisions))
	for _, d := range decisions {
		if d.ItemName == "" {
			continue
		}
		units = append(units, platstore.ItemUnit{ItemName: d.ItemName, Unit: d.Unit})
		if from := movedFrom[d.ItemName]; from != "" {
			units = append(units, platstore.ItemUnit{ItemName: from, Unit: d.Unit})
		}
	}
	if len(units) == 0 {
		return nil
	}
	index, ok := platstore.DecisionIndex(deps.ContentStore)
	if !ok {
		return errors.New("this deployment cannot look up the decisions a push names")
	}
	held, err := index.UnitDecisionsOf(ctx, projectID, stream, units)
	if err != nil {
		return err
	}
	recordedAt := func(d venue.UnitDecision) string { return d.ItemName }
	for path, d := range afterMoves(held, recordedAt, movedFrom) {
		ref := unitVariantRef{item: path, unit: d.Unit, variant: d.Variant}
		if _, stands := g.ledger[ref]; !stands {
			d.ItemName = path
			g.ledger[ref] = d
		}
	}
	return nil
}

// indexRows records one item's rows under every name the payload may use for
// them, the rung each of their targets holds, and the pairing each holds: the
// translation's revision and the source's. A language's
// tone and channel variants each have an entry of their own.
func (g *pushGovernor) indexRows(itemName string, rows []*venue.StoredBlock) {
	for _, row := range rows {
		if row == nil || row.ID == "" {
			continue
		}
		g.rows[unitRef{item: itemName, unit: row.ID}] = true
		if itemName != "" && row.SourceID != "" {
			g.unitID[unitRef{item: itemName, unit: row.SourceID}] = row.ID
		}
		if row.Block == nil {
			continue
		}
		g.priorSource[row.ID] = row.SourceRevision
		auth := row.Block.Authoritative(model.AuthorityPolicy{})
		if src, held := row.Block.Edition(auth); held {
			g.priorSourceStatus[row.ID] = model.SourceStatus(src.Status)
		}
		for key, target := range row.Block.EachEdition {
			if key == auth {
				continue
			}
			g.held[targetRef{blockID: row.ID, variant: variantText(key)}] = heldTranslation{
				status: model.TargetStatus(target.Status), revision: model.RunsRevision(key, target.Runs),
			}
		}
	}
}

// targetRef names one translation of a stored row: a language's own, or one
// of its tone or channel variants.
type targetRef struct{ blockID, variant string }

// heldTranslation is the rung of a stored translation and the revision of the
// wording it was given to.
type heldTranslation struct {
	status   model.TargetStatus
	revision string
}

// withdrawsEstablished reports whether a pushed target takes back an established unit the
// venue holds: the row sits at established, the push lowers it, and the pairing
// is the one the decision blessed (the same translation of the same source).
// A pushed target that changes the translation or arrives with a moved source
// is an edit, and the web's editor lowers an edited target without asking
// anybody, so the worker does too.
func (g *pushGovernor) withdrawsEstablished(blockID string, b *model.Block, key model.EditionKey, target model.Edition) bool {
	held := g.held[targetRef{blockID: blockID, variant: variantText(key)}]
	if held.status != model.TargetStatusEstablished || model.TargetStatus(target.Status).Rank() >= model.TargetStatusEstablished.Rank() {
		return false
	}
	return held.revision == model.RunsRevision(key, target.Runs) &&
		g.priorSource[blockID] == venue.SourceRevision(b, g.source)
}

// withdrawsInRecord reports whether a decision record takes back an established unit the
// venue's ledger holds for its unit: the same test as withdrawsEstablished, read
// off the record's own pairing against the ledger's.
func withdrawsInRecord(held, d venue.UnitDecision) bool {
	if held.Status != string(model.TargetStatusEstablished) {
		return false
	}
	if model.TargetStatus(d.Status).Rank() >= model.TargetStatusEstablished.Rank() {
		return false
	}
	return d.Revision != "" && d.Revision == held.Revision &&
		d.Basis != "" && d.Basis == held.Basis
}

// withdrawsAny reports whether anything in this push takes back an established
// unit, by the rows the venue holds and by the decisions its ledger holds on the
// units the push names. A unit can have a decision and no row, because its block
// was removed or never stored. It decides whether the gate opens for a push that
// carries no verdict; the transition then judges each record against the ledger
// it reads itself (vetDecisions).
func (g *pushGovernor) withdrawsAny(staged []stagedGroup, decisions []venue.UnitDecision) bool {
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil {
				continue
			}
			blockID := g.rowFor(group.ItemName, b)
			auth := b.Authoritative(model.AuthorityPolicy{})
			for key, target := range b.EachEdition {
				if key == auth {
					continue
				}
				if g.withdrawsEstablished(blockID, b, key, target) {
					return true
				}
			}
		}
	}
	for _, d := range decisions {
		if d.CarriesVerdict() {
			continue
		}
		if held, ok := g.ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}]; ok && withdrawsInRecord(held, d) {
			return true
		}
		blockID := g.unitID[unitRef{item: d.ItemName, unit: d.Unit}]
		locale := decisionLocale(d)
		if blockID == "" || locale == "" {
			continue
		}
		held := g.held[targetRef{blockID: blockID, variant: d.Variant}]
		if held.status == model.TargetStatusEstablished &&
			model.TargetStatus(d.Status).Rank() < model.TargetStatusEstablished.Rank() &&
			d.Revision == held.revision && d.Basis == g.priorSource[blockID] {
			return true
		}
	}
	return false
}

// rowFor resolves the row of itemName a payload block names, as the store
// resolves it: by row id, then by the durable key within the item. A block
// with no item names a row by its id alone.
func (g *pushGovernor) rowFor(itemName string, b *model.Block) string {
	if b == nil {
		return ""
	}
	if g.rows[unitRef{item: itemName, unit: b.ID}] {
		return b.ID
	}
	if itemName == "" {
		return ""
	}
	return g.unitID[unitRef{item: itemName, unit: convergence.BlockKey(b)}]
}

// allow puts one translation to the gate: the permission is for its language,
// and the author is the one who wrote this variant. The caller counts a refusal
// (refuseApproval). A translation somebody wrote by hand on their checkout is
// judged as theirs.
//
// revision is the revision of the translation the verdict judges, and
// newRevision says the venue did not hold it before this push. Unless somebody is recorded writing that
// revision by hand, it is the pusher's to answer for (RecordDirector).
func (g *pushGovernor) allow(blockID string, at unitVariantRef, locale, kind, revision string, newRevision bool) (bool, string) {
	if g.viaToken {
		// A token reviews nothing: a person reviews with their own sign-in.
		g.refuseForToken(at, locale, kind)
		return false, venue.RefusedTokenApproval
	}
	key := gateKey(blockID, at.item, at.unit)
	var err error
	switch w := g.writers[at]; {
	case w.wrote(revision):
		err = g.gate.AllowVariantBy(key, at.variant, locale, w.author)
	case newRevision:
		// Whatever the push declared about how it was written.
		err = g.gate.AllowVariantBy(key, at.variant, locale, g.actor)
	default:
		err = g.gate.AllowVariant(key, at.variant, locale)
	}
	if err == nil {
		return true, ""
	}
	if refusal, ok := errors.AsType[review.Refusal](err); ok {
		return false, refusal.Reason
	}
	return false, venue.RefusedNoReviewPermission
}

// refusedApproval names one refused verdict: the unit, the revision of the
// translation it judges, and whether it rejects it.
type refusedApproval struct {
	at       unitVariantRef
	revision string
	rejects  bool
}

// refuseApproval counts one refused verdict, and reports whether it is the
// first time: a push states an approval on the block and in its decision
// record, and the report counts it once and names its unit once. What a token
// carried is counted by refuseForToken.
func (g *pushGovernor) refuseApproval(v refusedApproval, locale, reason string) bool {
	if g.viaToken {
		return false
	}
	if g.refusedApprovals[v] {
		return false
	}
	g.refusedApprovals[v] = true
	g.counts[refusalRef{locale: locale, kind: venue.VerdictApproval, reason: reason}]++
	return true
}

// refuseForToken counts an approval a token pushed, once for its unit: a push
// states an approval on the block and in its decision record, and the report
// says how many approvals the push could not carry.
func (g *pushGovernor) refuseForToken(at unitVariantRef, locale, kind string) {
	if g.tokenRefused[at] {
		return
	}
	g.tokenRefused[at] = true
	g.counts[refusalRef{locale: locale, kind: kind, reason: venue.RefusedTokenApproval}]++
	g.unnamed++
}

// allowWithdrawal puts one language to the gate's withdrawal question.
func (g *pushGovernor) allowWithdrawal(locale string) (bool, string) {
	if g.viaToken {
		return false, venue.RefusedEstablishedWithdrawal
	}
	err := g.gate.AllowWithdrawal(locale)
	if err == nil {
		return true, ""
	}
	reason := venue.RefusedEstablishedWithdrawal
	if refusal, ok := errors.AsType[review.Refusal](err); ok {
		reason = refusal.Reason
	}
	return false, reason
}

// refuseWithdrawal counts one refused withdrawal and names its unit, once,
// whichever half of the push stated it first.
func (g *pushGovernor) refuseWithdrawal(itemName, unit, variant, locale, reason string) {
	ref := unitVariantRef{item: itemName, unit: unit, variant: variant}
	if _, seen := g.withdrawals[ref]; seen {
		return
	}
	g.counts[refusalRef{locale: locale, kind: venue.VerdictDemotion, reason: reason}]++
	g.withdrawals[ref] = g.noteUnit(itemName, unit, variant, reason)
}

// attachHeld puts the venue's standing record on a refused withdrawal's line
// in the report, so the producer can write the same record and agree with the
// venue without a pull.
func (g *pushGovernor) attachHeld(itemName, unit, variant string, held venue.UnitDecision) {
	idx, seen := g.withdrawals[unitVariantRef{item: itemName, unit: unit, variant: variant}]
	if !seen || idx < 0 {
		return
	}
	g.units[idx].Held = &held
}

// refusalLocale is the language a refusal is reported against, falling back to
// the raw variant when it is one this venue cannot read.
func refusalLocale(locale, variant string) string {
	if locale == "" {
		return variant
	}
	return locale
}

// noteAccepted records a rung this push moved, for the audit trail. A rung the
// venue already holds moved nothing and is not recorded; a target stated twice
// is recorded once.
func (g *pushGovernor) noteAccepted(blockID, item, unit, locale string, from, to model.TargetStatus) {
	if from == to {
		return
	}
	key := acceptedKey{blockID: blockID, locale: locale}
	if blockID == "" {
		if unit == "" {
			return // nothing to name the target by
		}
		key.item, key.unit = item, unit
	}
	g.accepted[key] = acceptedRung{
		blockID: blockID, item: item, unit: unit, locale: locale, from: from, to: to,
	}
}

// noteUnit records which unit a refusal was about, up to the bound the report
// carries, and reports its index in the list, or -1 when it made no list. The
// counts stay exact whether or not the unit made the list.
//
// A refusal made because a token pushed names no unit. A producer retires the
// approval record of a unit the report names, and an approval a token could
// not carry stays in the producer's record for a person to push.
func (g *pushGovernor) noteUnit(itemName, unit, variant, reason string) int {
	if reason == venue.RefusedTokenApproval {
		return -1
	}
	if unit == "" || len(g.units) >= venue.RefusedUnitLimit {
		return -1
	}
	g.units = append(g.units, venue.RefusedUnit{
		ItemName: itemName, Unit: unit, Variant: variant, Reason: reason,
	})
	return len(g.units) - 1
}

// vetTargets demotes every pushed target whose rung the gate refuses, and
// restores every pushed target whose withdrawal of an established unit the gate refuses.
//
// The content lands either way. A refused target keeps its translation and
// sits at translated, the rung a translation nobody has blessed occupies, or
// stays at draft when there is nothing to translate. A refused withdrawal keeps
// the rung the venue holds.
func (g *pushGovernor) vetTargets(staged []stagedGroup) {
	if g.gate == nil {
		return
	}
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil {
				continue
			}
			blockID := g.rowFor(group.ItemName, b)
			unit := convergence.BlockKey(b)
			auth := b.Authoritative(model.AuthorityPolicy{})
			for key, target := range b.EachEdition {
				if key == auth {
					continue
				}
				status := model.TargetStatus(target.Status)
				locale := string(key.Locale)
				held := g.held[targetRef{blockID: blockID, variant: variantText(key)}]
				if g.withdrawsEstablished(blockID, b, key, target) {
					allowed, reason := g.allowWithdrawal(locale)
					if allowed {
						g.noteAccepted(blockID, group.ItemName, unit, locale, held.status, status)
						continue
					}
					g.refuseWithdrawal(group.ItemName, unit, variantText(key), locale, reason)
					target.Status = model.Status(held.status)
					b.SetEdition(key, target)
					continue
				}
				if status.Rank() <= model.TargetStatusTranslated.Rank() {
					continue
				}
				revision := model.RunsRevision(key, target.Runs)
				newWording := held.revision != revision
				if newWording {
					// The rung the venue holds was given to other wording, or
					// the venue holds no translation here. It says nothing
					// about this one, which lands as unreviewed if refused.
					held = heldTranslation{}
				}
				if blockID != "" && !newWording && g.priorSource[blockID] != venue.SourceRevision(b, g.source) {
					// The approval was of the earlier source. The store takes
					// it off when the source changes, and would not for a
					// second copy of the block in the same push. A new
					// approval of this pairing comes as a decision record.
					target.Status = model.Status(refusedRung(target.Runs, ""))
					b.SetEdition(key, target)
					continue
				}
				if status.Rank() <= held.status.Rank() {
					// The venue already holds this wording at this rung, or a
					// higher one. The push claims nothing new, so there is
					// nothing to judge, and judging it would let a pusher
					// without review permission UNDO an approval by sending it
					// back.
					continue
				}
				at := unitVariantRef{item: group.ItemName, unit: unit, variant: variantText(key)}
				allowed, reason := g.allow(blockID, at, locale, venue.VerdictApproval, revision, blockID != "" && newWording)
				if allowed {
					g.noteAccepted(blockID, group.ItemName, unit, locale, held.status, status)
					continue
				}
				if g.refuseApproval(refusedApproval{at: at, revision: revision}, locale, reason) {
					g.noteUnit(group.ItemName, unit, variantText(key), reason)
				}
				target.Status = model.Status(refusedRung(target.Runs, held.status))
				b.SetEdition(key, target)
			}
		}
	}
}

// refusedRung is where a refused target lands: the rung a translation nobody
// has approved sits on (translated when it carries a translation, draft when
// it does not), or the rung the venue already holds, whichever is higher.
//
// Never lower than the venue's own. A refusal withholds what the push asked
// for; it does not undo what somebody with the right to decide already did.
func refusedRung(runs []model.Run, prior model.TargetStatus) model.TargetStatus {
	landing := model.TargetStatusTranslated
	if model.RunsText(runs) == "" {
		landing = model.TargetStatusDraft
	}
	if prior.Rank() > landing.Rank() {
		return prior
	}
	return landing
}

// vetDecisions returns the decision records this push may write.
//
// A record whose verdict the gate refuses is kept as the basis it carries and
// nothing more. A record the ledger already holds passes whatever the gate
// says: re-sending what the platform decided is not a decision.
//
// A record that carries no verdict is a basis, and a basis for a unit the
// ledger holds an established unit on, over the same pairing, is that decision's
// withdrawal. One the gate refuses is dropped, so the ledger's record stands,
// and that record goes into the report for the producer to hold too.
//
// A rejection of a translation the venue has since replaced judges nothing the
// venue holds, so it is dropped before anything else is asked, and the report
// carries the ledger's record back (see dropStaleRejections).
//
// Every accepted verdict is attributed to the authenticated pusher, never to
// a decider the client names.
func (g *pushGovernor) vetDecisions(held []venue.UnitDecision, decisions []venue.UnitDecision) []venue.UnitDecision {
	decisions = g.dropStaleRejections(held, decisions)
	decisions = g.dropUnboundedInput(held, decisions)
	if g.gate == nil || len(decisions) == 0 {
		return decisions
	}
	ledger := make(map[unitVariantRef]venue.UnitDecision, len(held))
	for _, d := range held {
		ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
	}

	out := make([]venue.UnitDecision, 0, len(decisions))
	for _, d := range decisions {
		ref := unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}
		prior, inLedger := ledger[ref]
		if !d.CarriesVerdict() {
			if inLedger && withdrawsInRecord(prior, d) {
				locale := decisionLocale(d)
				allowed := false
				reason := venue.RefusedEstablishedWithdrawal
				if locale != "" {
					// A variant this venue cannot read is a language it cannot
					// check a permission for, and the unit stays established.
					allowed, reason = g.allowWithdrawal(locale)
				}
				if !allowed {
					g.refuseWithdrawal(d.ItemName, d.Unit, d.Variant, refusalLocale(locale, d.Variant), reason)
					g.attachHeld(d.ItemName, d.Unit, d.Variant, prior)
					continue
				}
				blockID := g.unitID[unitRef{item: d.ItemName, unit: d.Unit}]
				g.noteAccepted(blockID, d.ItemName, d.Unit, locale,
					model.TargetStatusEstablished, model.TargetStatus(d.Status))
			}
			out = append(out, d) // a basis, not a verdict
			continue
		}
		if inLedger && sameVerdict(prior, d) {
			// Already held. Keep the ledger's decider: the platform recorded
			// who decided, and a re-push is not a second decision.
			d.DecidedBy = prior.DecidedBy
			d.DecidedAt = prior.DecidedAt
			out = append(out, d)
			continue
		}

		if g.isSourceDecision(d) {
			// A source approval, which the block states too: one answer for
			// both (push_governance_source.go).
			out = g.vetSourceDecision(out, prior, inLedger, d)
			continue
		}

		locale := decisionLocale(d)
		blockID := g.unitID[unitRef{item: d.ItemName, unit: d.Unit}]
		target := targetRef{blockID: blockID, variant: d.Variant}
		revision := d.Revision
		if revision == "" {
			// A record that names no revision judges the translation the
			// venue holds once this push lands.
			revision, _ = g.currentTargetRevision(target)
		}
		kind := venue.VerdictApproval
		refuse := func(reason string) {
			first := false
			if g.viaToken {
				// Whatever else is wrong with the record, a token carried
				// it: one reason, counted once for the unit, no unit named.
				reason = venue.RefusedTokenApproval
				g.refuseForToken(ref, refusalLocale(locale, d.Variant), kind)
			} else {
				first = g.refuseApproval(refusedApproval{at: ref, revision: revision, rejects: d.ReviewState == venue.ReviewStateRejected},
					refusalLocale(locale, d.Variant), reason)
			}
			if inLedger && prior.CarriesVerdict() {
				// The venue holds a verdict of its own here. Writing the basis
				// would erase it, which is how a refusal turns into the very
				// override it exists to prevent. The venue's record stands, and
				// the unit is not offered for the producer to retire: the
				// producer's copy is the stale one, and a pull is what settles
				// it.
				return
			}
			if first {
				g.noteUnit(d.ItemName, d.Unit, d.Variant, reason)
			}
			out = append(out, d.AsBasis(model.TargetStatusTranslated))
		}
		if locale == "" {
			// A variant this venue cannot read is a language it cannot check a
			// permission for. Refuse the verdict rather than guess at it.
			refuse(venue.RefusedNoReviewPermission)
			continue
		}
		allowed, reason := g.allow(blockID, ref, locale, kind, revision, g.judgesNewRevision(target, d.Revision))
		if !allowed {
			refuse(reason)
			continue
		}
		d.DecidedBy = g.actor
		// The rung the venue holds counts as the one before only when it was
		// given to the pairing this verdict is about.
		held := g.held[targetRef{blockID: blockID, variant: d.Variant}]
		if (d.Revision != "" && d.Revision != held.revision) || (d.Basis != "" && d.Basis != g.priorSource[blockID]) {
			held = heldTranslation{}
		}
		g.noteAccepted(blockID, d.ItemName, d.Unit, locale, held.status, model.TargetStatus(d.Status))
		out = append(out, d)
	}
	return out
}

// unitVariantRef is the ledger's key for a record.
type unitVariantRef struct{ item, unit, variant string }

// sameVerdict reports whether the venue already holds this exact verdict for
// this unit: the same rung, the same review state, and the same pairing of
// translation and source, by revision. The decider and the time are not part
// of it: a producer re-sending a record it pulled carries the platform's own
// attribution back and a producer that never pulled carries its own, and
// neither is a new decision about a verdict the ledger already holds.
func sameVerdict(a, b venue.UnitDecision) bool {
	return !platstore.VerdictChanged(a, b)
}

// rejectionsToRedraft names the units whose draft mark this push's rejections
// clear, the way a rejection in the editor clears it
// (server.reviewLedger.clearDraftBasis). written is what the push records after
// vetDecisions, so a rejection the gate refused is not in it, and held is the
// ledger before the push. A rejection clears the mark only when it is a new
// decision and judges the translation the venue holds now: a record sent again
// decides nothing, and a rejection of a translation since replaced judges
// nothing a new draft would replace.
func (g *pushGovernor) rejectionsToRedraft(held, written []venue.UnitDecision) []platstore.DraftBasis {
	ledger := make(map[unitVariantRef]venue.UnitDecision, len(held))
	for _, d := range held {
		ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
	}
	var clears []platstore.DraftBasis
	for _, d := range written {
		if d.ReviewState != venue.ReviewStateRejected || d.Revision == "" {
			continue
		}
		if prior, ok := ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}]; ok && sameVerdict(prior, d) {
			continue
		}
		blockID := g.unitID[unitRef{item: d.ItemName, unit: d.Unit}]
		locale := decisionLocale(d)
		if blockID == "" || locale == "" {
			continue
		}
		if current, ok := g.currentTargetRevision(targetRef{blockID: blockID, variant: d.Variant}); !ok || current != d.Revision {
			continue
		}
		clears = append(clears, platstore.DraftBasis{ItemName: d.ItemName, Unit: d.Unit, Variant: d.Variant})
	}
	return clears
}

// indexPushedTargets records the revision of each translation the push writes
// over a target the venue already holds, as indexRows does.
func (g *pushGovernor) indexPushedTargets(staged []stagedGroup) {
	for _, group := range staged {
		for _, b := range group.Blocks {
			blockID := g.rowFor(group.ItemName, b)
			if blockID == "" {
				continue
			}
			auth := b.Authoritative(model.AuthorityPolicy{})
			for key, target := range b.EachEdition {
				if key == auth {
					continue
				}
				g.pushedRevision[targetRef{blockID: blockID, variant: variantText(key)}] = model.RunsRevision(key, target.Runs)
			}
		}
	}
}

// bringsNewRevision reports whether the push writes a revision of the target
// the venue does not hold now.
func (g *pushGovernor) bringsNewRevision(ref targetRef) bool {
	pushed, ok := g.pushedRevision[ref]
	return ok && pushed != g.held[ref].revision
}

// judgesNewRevision reports whether a decision judges a revision of the
// target the venue did not hold before this push: one the push writes, or
// one the venue never stored. A decision that names no revision judges the
// one the push writes.
func (g *pushGovernor) judgesNewRevision(ref targetRef, revision string) bool {
	if revision == "" {
		return g.bringsNewRevision(ref)
	}
	return revision != g.held[ref].revision
}

// currentTargetRevision is the revision of the translation the venue holds for
// a target once this push lands: the one the push writes, or else the one
// stored now. It reports false when the venue holds no translation for it.
func (g *pushGovernor) currentTargetRevision(ref targetRef) (string, bool) {
	if r, ok := g.pushedRevision[ref]; ok {
		return r, true
	}
	held, ok := g.held[ref]
	return held.revision, ok
}

// dropStaleRejections removes every rejection that names a translation other
// than the one the venue holds for its unit, and reports each one. A rejection
// judges one translation: recording it would replace the unit's ledger record,
// an approval included, with a verdict on text the venue no longer carries. So
// the ledger's record stands and travels back in the report for the producer to
// take. A rejection for a unit the venue holds no translation of passes, as a
// decision for content not yet stored does.
func (g *pushGovernor) dropStaleRejections(held, decisions []venue.UnitDecision) []venue.UnitDecision {
	if len(decisions) == 0 {
		return decisions
	}
	ledger := make(map[unitVariantRef]venue.UnitDecision, len(held))
	for _, d := range held {
		ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
	}
	out := make([]venue.UnitDecision, 0, len(decisions))
	for _, d := range decisions {
		if d.ReviewState != venue.ReviewStateRejected || d.Revision == "" {
			out = append(out, d)
			continue
		}
		blockID := g.unitID[unitRef{item: d.ItemName, unit: d.Unit}]
		locale := decisionLocale(d)
		current, ok := g.currentTargetRevision(targetRef{blockID: blockID, variant: d.Variant})
		if blockID == "" || locale == "" || !ok || current == d.Revision {
			out = append(out, d)
			continue
		}
		g.counts[refusalRef{locale: locale, kind: venue.VerdictDemotion, reason: venue.RefusedStaleRejection}]++
		idx := g.noteUnit(d.ItemName, d.Unit, d.Variant, venue.RefusedStaleRejection)
		if prior, inLedger := ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}]; inLedger && idx >= 0 {
			g.units[idx].Held = &prior
		}
	}
	return out
}

// dropUnboundedInput drops each decision that states a note or a reason no
// decision may carry (venue.CheckStatedInput), counts it and names its unit,
// and lets every other decision in the push through. Only what a record
// states anew is checked: a record echoing what the ledger holds passes,
// whatever note or reasons it carries. The ledger keeps the record it held,
// and the report carries that record back where there is one.
func (g *pushGovernor) dropUnboundedInput(held, decisions []venue.UnitDecision) []venue.UnitDecision {
	if len(decisions) == 0 {
		return decisions
	}
	ledger := make(map[unitVariantRef]venue.UnitDecision, len(held))
	for _, d := range held {
		ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
	}
	out := make([]venue.UnitDecision, 0, len(decisions))
	for _, d := range decisions {
		ref := unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}
		var stored *venue.UnitDecision
		if prior, ok := ledger[ref]; ok {
			stored = &prior
		}
		bad := venue.CheckStatedInput(stored, d)
		if bad == nil {
			out = append(out, d)
			continue
		}
		reason := venue.RefusedUnknownReason
		if bad.Field == "note" {
			reason = venue.RefusedNoteTooLong
		}
		kind := venue.VerdictApproval
		if d.ReviewState == venue.ReviewStateRejected {
			kind = venue.VerdictDemotion
		}
		g.counts[refusalRef{locale: refusalLocale(decisionLocale(d), d.Variant), kind: kind, reason: reason}]++
		if idx := g.noteUnit(d.ItemName, d.Unit, d.Variant, reason); idx >= 0 && stored != nil {
			held := *stored
			g.units[idx].Held = &held
		}
	}
	return out
}

// decisionLocale reads the language out of a decision's variant.
func decisionLocale(d venue.UnitDecision) string {
	var key model.EditionKey
	if err := key.UnmarshalText([]byte(d.Variant)); err != nil {
		return ""
	}
	return string(key.Locale)
}

// carriesVerdict reports whether a push claims any rung above translated or any
// review state, in its blocks or in its decision records. A push that claims
// none needs no gate, no authorship query and no permission lookup.
func carriesVerdict(staged []stagedGroup, decisions []venue.UnitDecision) bool {
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil {
				continue
			}
			auth := b.Authoritative(model.AuthorityPolicy{})
			for key, target := range b.EachEdition {
				if key != auth && model.TargetStatus(target.Status).Rank() > model.TargetStatusTranslated.Rank() {
					return true
				}
			}
		}
	}
	for _, d := range decisions {
		if d.CarriesVerdict() {
			return true
		}
	}
	return false
}

// verdictVariants is every language, and every tone or channel variant, that a
// verdict in this push names, for the one authorship query the gate opens with.
func verdictVariants(staged []stagedGroup, decisions []venue.UnitDecision) []string {
	set := map[string]bool{}
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil {
				continue
			}
			auth := b.Authoritative(model.AuthorityPolicy{})
			for key, target := range b.EachEdition {
				if key != auth && model.TargetStatus(target.Status).Rank() > model.TargetStatusTranslated.Rank() {
					set[variantText(key)] = true
				}
			}
		}
	}
	for _, d := range decisions {
		if !d.CarriesVerdict() {
			continue
		}
		if decisionLocale(d) != "" {
			set[d.Variant] = true
		}
	}
	out := make([]string, 0, len(set))
	for locale := range set {
		out = append(out, locale)
	}
	sort.Strings(out)
	return out
}

// report renders what the gate refused, in the shape the push status endpoint
// hands back to the producer.
func (g *pushGovernor) report() venue.PushGovernance {
	if len(g.counts) == 0 {
		return venue.PushGovernance{Proposed: g.proposedReport()}
	}
	refusals := make([]venue.DecisionRefusal, 0, len(g.counts))
	for ref, count := range g.counts {
		refusals = append(refusals, venue.DecisionRefusal{
			Locale: ref.locale, Kind: ref.kind, Reason: ref.reason, Count: count,
		})
	}
	sort.Slice(refusals, func(i, j int) bool {
		if refusals[i].Locale != refusals[j].Locale {
			return refusals[i].Locale < refusals[j].Locale
		}
		if refusals[i].Kind != refusals[j].Kind {
			return refusals[i].Kind < refusals[j].Kind
		}
		return refusals[i].Reason < refusals[j].Reason
	})
	total := 0
	for _, r := range refusals {
		total += r.Count
	}
	return venue.PushGovernance{
		Refusals: refusals,
		Units:    g.units,
		// A refusal that names no unit by design is not a truncated list.
		UnitsTruncated: total-g.unnamed > len(g.units),
		Proposed:       g.proposedReport(),
	}
}

// logRefusals writes one line per refused language, so a refusal is visible to
// whoever runs the venue and not only to whoever ran the push.
func (g *pushGovernor) logRefusals(ctx context.Context, projectID, stream string) {
	for _, r := range g.report().Refusals {
		slog.InfoContext(ctx, "push carried a review verdict the platform did not accept",
			"project", projectID, "stream", stream, "locale", r.Locale,
			"kind", r.Kind, "reason", r.Reason, "count", r.Count, "actor", g.actor)
	}
	if v := g.gate.Violations(); v > 0 {
		slog.InfoContext(ctx, "push carried verdicts on work the pusher wrote",
			"project", projectID, "stream", stream, "count", v,
			"policy", string(g.gate.Mode()), "actor", g.actor)
	}
}

// emitAudit publishes the audit record of the rungs this push moved
// (rungSummaryEvents) when the push's transaction could not record it: a
// staged record is published with the push's other staged events
// (emitProposals).
//
// After the transition, never inside it: an audit line for a rung change that
// rolled back would be a record of something that did not happen.
func (g *pushGovernor) emitAudit(ctx context.Context, deps *WorkerDeps, projectID, stream string) {
	if deps.EventBus == nil || g.staged != nil {
		return
	}
	for _, ev := range g.rungSummaryEvents(projectID, stream, "") {
		deps.EventBus.Publish(ev)
	}
}

// recordSoDViolations files one audit record for the whole push when the
// workspace policy caught verdicts on the pusher's own work.
func (g *pushGovernor) recordSoDViolations(deps *WorkerDeps, projectID string) {
	if deps.EventBus == nil || g.gate == nil || g.gate.Violations() == 0 {
		return
	}
	deps.EventBus.Publish(platev.Event{
		Type:      platev.EventType("sod.violation"),
		Source:    "sync-worker",
		ProjectID: projectID,
		Actor:     g.actor,
		Effect:    "deny",
		Data: map[string]string{
			"actor":    g.actor,
			"resource": "push:" + projectID,
			"mode":     string(g.gate.Mode()),
			"targets":  strconv.Itoa(g.gate.Violations()),
			"via":      "push",
		},
	})
}
