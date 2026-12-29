package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/neokapi/neokapi/core/state"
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
	// retired is the audit record of the files this push retired.
	retired []platev.Event
	gate    *review.Gate
	permits *review.LanguagePermits
	actor   string
	// selfReviewed holds each translation the pusher approved as work they
	// directed, and whether the approval decided it (noteSelfReview).
	// selfReviews are those it did not decide, which the push records as the
	// pusher's self-reviews (PushApplier.RecordSelfReviews).
	selfReviewed map[unitVariantRef]bool
	selfReviews  []platstore.UnitVariant
	// authority answers the pusher's review permission and the workspace
	// policy, and mode is that policy, read before the transition
	// (preparePushGovernor), with modeErr set when the read failed. A nil
	// authority is a deployment that cannot resolve permissions.
	authority review.Authority
	mode      platauth.SoDMode
	modeErr   error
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
	// left names the units of unitID whose row is held retired.
	left map[unitRef]bool
	// indexed names every row indexRows recorded, under an item or none.
	indexed map[string]bool
	// ledger holds the decisions recorded on the units this push's decisions
	// name. A unit can have one and no row: its block may be retired.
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
	// pushedSource is the source revision of each unit the push carries a
	// block for, so the source a verdict judges is the one the venue holds
	// once the push lands (currentSourceRevision).
	pushedSource map[unitRef]string
	// pushedUnitRevision is the revision of each translation the push
	// carries, by unit, for a block the venue holds no row of yet too.
	pushedUnitRevision map[unitVariantRef]string
	// pushedUnits are the units the push carries a block for. knownEditions
	// are the editions of a unit the push carries as content or as a write,
	// or, for a push the gate judges, the venue records somebody writing, by
	// the names a decision uses.
	pushedUnits   map[unitRef]bool
	knownEditions map[unitVariantRef]bool
	// recordedWriters are the writes the venue records for the items the
	// push's decisions name, read once for knownEditions and the writers.
	recordedWriters []platstore.EditionWriter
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
	// repeatRefused holds the units whose pushed verdict was refused as a copy
	// of one the venue holds on another unit, each with the verdict the venue
	// holds there or nil (push_governance_repeats.go).
	repeatRefused map[unitVariantRef]*venue.UnitDecision
	// repeatTaken counts the rejections the push puts on one more text than
	// they were made on, by document and variant.
	repeatTaken map[repeatRef]int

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
// and one by anybody else ends the earlier author's claim. The records are
// read once the push has moved and returned its files, under the path and the
// key each has then.
//
// It reports an error when the store failed to answer, which fails the push as
// an unreadable authorship does.
func (g *pushGovernor) noteWriters(ctx context.Context, reads pushReads, projectID, stream string, staged []stagedGroup, decisions []venue.UnitDecision, writes []venue.EditionWrite) error {
	if !g.judging() {
		return nil
	}
	known := map[unitVariantRef]handWriter{}
	rows := g.recordedWriters
	if len(decisions) == 0 {
		// judge read them only for a push that carries decisions.
		var err error
		if rows, err = reads.EditionWriters(ctx, projectID, stream, judgedItems(staged, decisions)); err != nil {
			return fmt.Errorf("read who wrote the translations the push judges: %w", err)
		}
	}
	for _, r := range rows {
		known[unitVariantRef{item: r.ItemName, unit: r.Unit, variant: r.Variant}] = handWriter{author: r.Author, revision: r.Revision, directed: r.Directed}
	}
	for _, w := range writes {
		ref := unitVariantRef{item: w.ItemName, unit: w.Unit, variant: w.Variant}
		prev, had := known[ref]
		switch {
		case had && prev.revision == w.Revision:
			// The write an earlier push recorded, sent again.
		case w.ByHand():
			known[ref] = handWriter{author: g.actor, revision: w.Revision, directed: w.Writer == venue.WriterAgent}
		case w.ByARun():
			// A run on the pusher's checkout made it: the pusher directed it.
			known[ref] = handWriter{author: g.actor, revision: w.Revision, directed: true}
		case had:
			delete(known, ref)
		}
	}
	g.writers = known
	return nil
}

// canonicalDecisionVariants rewrites each decision's variant in the one
// spelling the ledger, the stored rows and the content memory key it by, so
// "FR" and "fr" name one edition. A variant that names no edition fails the
// payload: a record about an edition nobody can read cannot be judged.
func canonicalDecisionVariants(decisions []venue.UnitDecision) error {
	for i, d := range decisions {
		if d.Variant == "" {
			continue
		}
		key, err := model.ParseEditionKey(d.Variant)
		if err != nil || key.Locale == "" {
			return fmt.Errorf("decision %s/%s: variant %q names no edition", d.ItemName, d.Unit, d.Variant)
		}
		decisions[i].Variant = variantText(key)
	}
	return nil
}

// canonicalWriteVariants rewrites each edition write's variant in the
// spelling decisions use, so who wrote a translation is found under the
// edition a decision names. A write whose variant names no edition is left as
// it is: the store records no such write, and no decision can name it.
func canonicalWriteVariants(writes []venue.EditionWrite) {
	for i, w := range writes {
		if key, err := model.ParseEditionKey(w.Variant); err == nil && key.Locale != "" {
			writes[i].Variant = variantText(key)
		}
	}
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

// handWriter is who wrote one revision of a translation by hand, or, when
// directed is set, the member an agent wrote it for. They answer for no other
// revision.
type handWriter struct {
	author, revision string
	directed         bool
}

// wrote reports whether somebody is recorded writing revision. An empty
// revision names no wording, so nobody is.
func (w handWriter) wrote(revision string) bool {
	return w.author != "" && revision != "" && w.revision == revision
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
	for _, r := range report.Repeated {
		parts = append(parts, fmt.Sprintf("%d rejection(s) of %s in %s put on another block with the same words", r.Count, r.Variant, r.ItemName))
	}
	return "The platform's review governance: " + strings.Join(parts, ", ")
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

// pushReads are the reads a push is judged from: the push's own transaction
// (store.PushApplier), once its files have moved and returned.
type pushReads interface {
	GetBlocks(ctx context.Context, query platstore.BlockQuery) ([]*venue.StoredBlock, error)
	UnitDecisionsOf(ctx context.Context, projectID, stream string, units []platstore.ItemUnit) ([]venue.UnitDecision, error)
	EditionWriters(ctx context.Context, projectID, stream string, items []string) ([]platstore.EditionWriter, error)
	LastTargetAuthors(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]string, error)
	TargetCredits(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]platstore.TargetCredit, error)
}

// preparePushGovernor resolves, before the transition opens, what the gate
// asks of services other than the content: the workspace's separation-of-duties
// policy and the pusher's review permission for every language the push names.
// languages are those of the translations it brings from files of their own.
// Those lookups use connections of their own, which a push must not wait for
// while it holds its transaction. Everything about the content is read in the
// transition, once the push has moved and returned its files (judge).
//
// It reports an error only when a question could not be asked at all; a
// permission lookup that failed fails the push once the gate asks about its
// language (review.LanguagePermits.Prepare).
func preparePushGovernor(
	ctx context.Context,
	deps *WorkerDeps,
	projectID, workspaceID string,
	source model.LocaleID,
	actor string,
	reach *PushReviewReach,
	staged []stagedGroup,
	decisions []venue.UnitDecision,
	languages []string,
) *pushGovernor {
	tool, _ := platev.ToolFromContext(ctx)
	g := &pushGovernor{
		actor:        actor,
		workspaceID:  workspaceID,
		tool:         tool.Name,
		viaToken:     tool.Name != "" || (reach != nil && reach.APIToken),
		source:       source,
		mode:         platauth.SoDOff,
		rows:         map[unitRef]bool{},
		unitID:       map[unitRef]string{},
		indexed:      map[string]bool{},
		ledger:       map[unitVariantRef]venue.UnitDecision{},
		held:         map[targetRef]heldTranslation{},
		priorSource:  map[string]string{},
		pushedSource: map[unitRef]string{},
		pushedUnits:  map[unitRef]bool{},

		knownEditions: map[unitVariantRef]bool{},

		pushedUnitRevision: map[unitVariantRef]string{},
		pushedRevision:     map[targetRef]string{},
		counts:             map[refusalRef]int{},
		accepted:           map[acceptedKey]acceptedRung{},
		withdrawals:        map[unitVariantRef]int{},

		priorSourceStatus: map[string]model.SourceStatus{},
		writesSource:      map[unitRef]bool{},
		sourceVerdicts:    map[unitRef]sourceVerdict{},
		tokenRefused:      map[unitVariantRef]bool{},
		refusedApprovals:  map[refusedApproval]bool{},
		staleRefused:      map[unitVariantRef]bool{},
		repeatRefused:     map[unitVariantRef]*venue.UnitDecision{},
		repeatTaken:       map[repeatRef]int{},
		left:              map[unitRef]bool{},
		declined:          map[platstore.SourceApprovalKey]bool{},
		proposed:          map[string]int{},
	}
	// A token records no verdict, so nothing is looked up: every verdict and
	// withdrawal is refused (allow, allowWithdrawal).
	if (len(staged) == 0 && len(decisions) == 0 && len(languages) == 0) || g.viaToken || deps == nil || deps.ReviewAuthority == nil {
		return g
	}
	// The member's permissions, and no more than the request that committed
	// the push could exercise.
	g.authority = boundAuthority(deps.ReviewAuthority, reach)
	if actor != "" {
		if mode, err := g.authority.GetSoDMode(ctx, workspaceID); err != nil {
			g.modeErr = err // fails a push that carries a verdict (judge)
		} else {
			g.mode = mode
		}
	}
	g.permits = review.NewLanguagePermits(ctx, g.authority, review.Query{
		ProjectID:   projectID,
		WorkspaceID: workspaceID,
		UserID:      actor,
		Permission:  platauth.PermReview,
	})
	g.permits.Prepare(slices.Compact(slices.Sorted(slices.Values(append(pushLanguages(staged, decisions, source), languages...)))))
	return g
}

// pushLanguages is every language the gate may be asked about for a push: the
// language of each translation its blocks carry, of each of its decision
// records, and its source language when a block claims an approved source.
// Which of them the gate asks about depends on what the venue holds when the
// push applies, so the set covers them all.
func pushLanguages(staged []stagedGroup, decisions []venue.UnitDecision, source model.LocaleID) []string {
	set := map[string]bool{}
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil {
				continue
			}
			auth := b.Authoritative(model.AuthorityPolicy{})
			for key := range b.EachEdition {
				if key != auth {
					set[string(key.Locale)] = true
				}
			}
			if source != "" && claimsSourceApproval(b) {
				set[string(source)] = true
			}
		}
	}
	for _, d := range decisions {
		set[decisionLocale(d)] = true
	}
	delete(set, "")
	return slices.Sorted(maps.Keys(set))
}

// readSoDMode is the separation-of-duties policy read before the transition, or
// the error that read met.
type readSoDMode struct {
	mode platauth.SoDMode
	err  error
}

func (m readSoDMode) GetSoDMode(context.Context, string) (platauth.SoDMode, error) {
	return m.mode, m.err
}

// judge resolves everything else the gate needs, on the push's transaction once
// the push has moved and returned its files: which rows the payload's blocks
// and units name, the rung and the pairing each holds, the decisions on the
// units, and who last wrote each translation by hand. The stream's lock is
// held, so nothing it reads changes before the push writes.
//
// It reports an error when a question could not be ASKED: an unreadable row,
// authorship table, ledger or separation-of-duties policy, or a deployment with
// no way to resolve permissions at all. That fails the push, which is the only
// safe reading: demoting on an unanswerable question would silently discard an
// approval the pusher was entitled to make, and the content is not lost by a
// failed push (the producer still holds it and sends it again).
func (g *pushGovernor) judge(
	ctx context.Context,
	reads pushReads,
	projectID, stream string,
	staged []stagedGroup,
	decisions []venue.UnitDecision,
	writes []venue.EditionWrite,
) error {
	if len(staged) == 0 && len(decisions) == 0 {
		return nil
	}
	// Whether a push withdraws an established unit is a question about the
	// rows the venue holds, so they are read before deciding whether there is
	// anything to judge at all.
	if err := g.loadPriorRows(ctx, reads, projectID, stream, staged, decisions); err != nil {
		return err
	}
	g.indexPushedTargets(staged)
	for _, w := range writes {
		// A translation the push records writing is an edition the unit has.
		g.knownEditions[unitVariantRef{item: w.ItemName, unit: w.Unit, variant: w.Variant}] = true
	}
	if len(decisions) > 0 {
		// Which editions a decision may name is a question for every push
		// that carries one, judged or not, a token's included.
		rows, err := reads.EditionWriters(ctx, projectID, stream, judgedItems(staged, decisions))
		if err != nil {
			return fmt.Errorf("read who wrote the translations the push judges: %w", err)
		}
		g.recordedWriters = rows
		for _, r := range rows {
			// A translation the venue records somebody writing is an
			// edition the unit has.
			g.knownEditions[unitVariantRef{item: r.ItemName, unit: r.Unit, variant: r.Variant}] = true
		}
	}
	g.indexPushedSources(staged)
	approvesSource := g.approvesAnySource(staged)
	if !carriesVerdict(staged, decisions) && !rejectsAny(decisions) && !g.withdrawsAny(staged, decisions) && !approvesSource {
		return nil // nothing to judge; no gate
	}
	if g.viaToken {
		gate, err := review.Open(ctx, review.Config{ProjectID: projectID, WorkspaceID: g.workspaceID, Stream: stream})
		if err != nil {
			return err
		}
		g.gate = gate
		return nil
	}
	if g.authority == nil {
		return errors.New("this deployment cannot resolve review permissions, so a push that contains approvals or rejections, or withdraws an approved translation, is refused")
	}

	locales := verdictVariants(staged, decisions)
	if approvesSource && g.source != "" && !slices.Contains(locales, string(g.source)) {
		locales = append(locales, string(g.source))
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

	gate, err := review.Open(ctx, review.Config{
		Actor:       g.actor,
		WorkspaceID: g.workspaceID,
		ProjectID:   projectID,
		Stream:      stream,
		BlockIDs:    blockIDs,
		Locales:     locales,
		Policy:      readSoDMode{mode: g.mode, err: g.modeErr},
		Solo:        g.soleReviewer(ctx),
		Authors:     reads,
		Permits:     g.permits.Allows,
		// One record for the push, filed with the count, rather than one per
		// unit on a bus that drops what it cannot keep up with.
		Silent: true,
	})
	if err != nil {
		return err
	}
	g.gate = gate
	// A translation somebody wrote by hand on their checkout is theirs to the
	// gate, whichever push carried the write.
	return g.noteWriters(ctx, reads, projectID, stream, staged, decisions, writes)
}

// loadPriorRows reads, once per item, the rows the venue holds: the join
// between what the payload calls a block and what authorship is keyed on, and
// the rung each target sits on now. It runs once the push has moved and
// returned its files, so it reads each row under the name and key the push
// writes it by, with the status the decisions recorded while it was retired
// gave it.
//
// An item the venue has never held has no prior rows and no authorship, which
// is the correct answer for content arriving for the first time. A read that
// fails is an error, because a withdrawal nobody could look for is not one that
// is not there.
func (g *pushGovernor) loadPriorRows(
	ctx context.Context,
	reads pushReads,
	projectID, stream string,
	staged []stagedGroup,
	decisions []venue.UnitDecision,
) error {
	arriving := map[string][]*model.Block{}
	var looseIDs []string
	for _, group := range staged {
		if group.ItemName != "" {
			arriving[group.ItemName] = append(arriving[group.ItemName], group.Blocks...)
			continue
		}
		for _, b := range group.Blocks {
			if b != nil && b.ID != "" {
				looseIDs = append(looseIDs, b.ID)
			}
		}
	}
	for _, itemName := range judgedItems(staged, decisions) {
		rows, err := reads.GetBlocks(ctx, platstore.BlockQuery{ProjectID: projectID, Stream: stream, ItemName: itemName})
		if err != nil {
			return fmt.Errorf("read what the venue holds of %q: %w", itemName, err)
		}
		g.indexRows(itemName, rows)
		if !retires(stream) {
			continue
		}
		left, err := reads.GetBlocks(ctx, platstore.BlockQuery{ProjectID: projectID, Stream: platstore.StreamRetired, ItemName: itemName})
		if err != nil {
			return fmt.Errorf("read what the venue holds retired of %q: %w", itemName, err)
		}
		g.indexLeft(itemName, left, arriving[itemName])
	}
	if err := g.loadLedger(ctx, reads, projectID, stream, decisions); err != nil {
		return err
	}
	return g.loadLooseRows(ctx, reads, projectID, stream, looseIDs)
}

// loadLooseRows reads the rows the blocks that name no item stand for, by id.
//
// On main, a block saved by its row id after its file was retired writes a row
// of main with that id, which stands when the file returns. So a retired row
// with the id is the translation such a block takes over, and the approval it
// would stand in for is judged here, with the status the decisions recorded
// since the row was retired give it. A row with the id that main holds, or that
// is indexed under an item already, is the one the block writes instead.
func (g *pushGovernor) loadLooseRows(ctx context.Context, reads pushReads, projectID, stream string, ids []string) error {
	for chunk := range slices.Chunk(ids, heldRowLookup) {
		rows, err := reads.GetBlocks(ctx, platstore.BlockQuery{
			ProjectID: projectID, Stream: stream, IDs: chunk, Limit: len(chunk),
		})
		if err != nil {
			return fmt.Errorf("read the rows the push names by id: %w", err)
		}
		g.indexRows("", rows)
		if !retires(stream) {
			continue
		}
		retired, err := reads.GetBlocks(ctx, platstore.BlockQuery{
			ProjectID: projectID, Stream: platstore.StreamRetired, IDs: chunk, Limit: len(chunk),
		})
		if err != nil {
			return fmt.Errorf("read the retired rows the push names by id: %w", err)
		}
		retired = slices.DeleteFunc(retired, func(r *venue.StoredBlock) bool {
			return g.indexed[r.ID]
		})
		if err := g.settleRetired(ctx, reads, projectID, stream, retired); err != nil {
			return err
		}
		g.indexRows("", retired)
	}
	return nil
}

// settleRetired gives each translation of rows held retired the status the
// ledger's decision on it gives it, as the store does when a row returns
// (platstore.DecidedStatus): the ledger takes decisions on a unit whose block
// is retired.
func (g *pushGovernor) settleRetired(ctx context.Context, reads pushReads, projectID, stream string, rows []*venue.StoredBlock) error {
	units := make([]platstore.ItemUnit, 0, len(rows))
	for _, row := range rows {
		if row.Block != nil && row.ItemName != "" && row.SourceID != "" {
			units = append(units, platstore.ItemUnit{ItemName: row.ItemName, Unit: row.SourceID})
		}
	}
	if len(units) == 0 {
		return nil
	}
	held, err := reads.UnitDecisionsOf(ctx, projectID, stream, units)
	if err != nil {
		return fmt.Errorf("read the decisions on the retired rows the push names by id: %w", err)
	}
	ledger := make(map[unitVariantRef]venue.UnitDecision, len(held))
	for _, d := range held {
		ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
	}
	for _, row := range rows {
		if row.Block == nil {
			continue
		}
		auth := row.Block.Authoritative(model.AuthorityPolicy{})
		for _, key := range row.Block.EditionKeys() {
			if key == auth {
				continue
			}
			variant := variantText(key)
			d, ok := ledger[unitVariantRef{item: row.ItemName, unit: row.SourceID, variant: variant}]
			if !ok {
				continue
			}
			target, _ := row.Block.Edition(key)
			if status, decided := platstore.DecidedStatus(d, row.SourceRevision, platstore.VariantRevision(variant, target.Runs)); decided {
				row.Block.SetEditionStatus(key, model.Status(status))
			}
		}
	}
	return nil
}

// indexLeft records the retired rows of an item that this push brings nothing
// back of, for the decisions that name their units. No pushed block is judged
// against one: a block that arrives at the key of one is another paragraph,
// and the row it is written to is new.
func (g *pushGovernor) indexLeft(itemName string, left []*venue.StoredBlock, arriving []*model.Block) {
	if len(left) == 0 {
		return
	}
	taken := map[string]bool{}
	for _, b := range arriving {
		if b != nil {
			taken[convergence.BlockKey(b)] = true
		}
	}
	for _, row := range left {
		if _, held := g.unitID[unitRef{item: itemName, unit: row.SourceID}]; row.SourceID == "" || taken[row.SourceID] || held {
			continue
		}
		g.indexRows(itemName, []*venue.StoredBlock{row})
		g.left[unitRef{item: itemName, unit: row.SourceID}] = true
		delete(g.rows, unitRef{item: itemName, unit: row.ID}) // no pushed block is written to it
	}
}

// loadLedger reads the decisions recorded on the units the push's decisions
// name.
func (g *pushGovernor) loadLedger(ctx context.Context, reads pushReads, projectID, stream string, decisions []venue.UnitDecision) error {
	units := make([]platstore.ItemUnit, 0, len(decisions))
	for _, d := range decisions {
		if d.ItemName != "" {
			units = append(units, platstore.ItemUnit{ItemName: d.ItemName, Unit: d.Unit})
		}
	}
	if len(units) == 0 {
		return nil
	}
	held, err := reads.UnitDecisionsOf(ctx, projectID, stream, units)
	if err != nil {
		return fmt.Errorf("read the decisions the push names: %w", err)
	}
	for _, d := range held {
		g.ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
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
		g.indexed[row.ID] = true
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
			held := heldTranslation{status: model.TargetStatus(target.Status), revision: model.RunsRevision(key, target.Runs)}
			if platstore.WrittenByHand(target) {
				held.byHand = &writtenRecord{origin: target.Origin, derived: target.Derived}
			}
			g.held[targetRef{blockID: row.ID, variant: variantText(key)}] = held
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
	// byHand is set for a translation that a person or an agent wrote.
	byHand *writtenRecord
}

// writtenRecord is what a translation written by hand records of how it came to
// be: its writer, and the source it was made from.
type writtenRecord struct {
	origin  model.Origin
	derived *model.Derivation
}

// keepWriters keeps the record of each translation that a person or an agent
// wrote on the stream, where the push brings the same words back without one.
// A project's files hold the words alone, so a translation that was pulled and
// is pushed again has no writer and no source of its own.
func (g *pushGovernor) keepWriters(staged []stagedGroup) {
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil {
				continue
			}
			blockID := g.rowFor(group.ItemName, b)
			for _, key := range b.EditionKeys() {
				held := g.held[targetRef{blockID: blockID, variant: variantText(key)}]
				if held.byHand == nil {
					continue
				}
				e, _ := b.Edition(key)
				if e.Origin.Kind != "" || model.RunsRevision(key, e.Runs) != held.revision {
					continue
				}
				e.Origin = held.byHand.origin
				if e.Derived == nil {
					e.Derived = held.byHand.derived
				}
				b.SetEdition(key, e)
			}
		}
	}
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
//
// A rejection judges the translation the venue holds against the source it
// holds now, as the store reads an empty rejection basis, so it withdraws the
// unit whatever basis it names: one that names no revision judges the
// translation the venue holds.
func withdrawsInRecord(held, d venue.UnitDecision) bool {
	if held.Status != string(model.TargetStatusEstablished) {
		return false
	}
	if model.TargetStatus(d.Status).Rank() >= model.TargetStatusEstablished.Rank() {
		return false
	}
	if d.ReviewState == venue.ReviewStateRejected {
		return d.Revision == "" || d.Revision == held.Revision
	}
	return d.Revision != "" && d.Revision == held.Revision &&
		d.Basis != "" && d.Basis == held.Basis
}

// liftsRejection reports whether the record d would replace the rejection the
// ledger holds of the same wording, so that the translation counts as
// undecided or approved again. A record of another wording, or of the same one
// for another source, is a new translation, which the rejection does not judge.
func liftsRejection(held, d venue.UnitDecision) bool {
	if held.ReviewState != venue.ReviewStateRejected || d.ReviewState == venue.ReviewStateRejected {
		return false
	}
	return held.Revision == "" || d.Revision == "" || platstore.SameWording(held, d)
}

// withdrawsHeldTarget is withdrawsInRecord against the row the venue holds
// rather than its ledger record: the row's rung and translation revision, and
// the source revision stored with it.
func withdrawsHeldTarget(held heldTranslation, priorSource string, d venue.UnitDecision) bool {
	if held.status != model.TargetStatusEstablished ||
		model.TargetStatus(d.Status).Rank() >= model.TargetStatusEstablished.Rank() {
		return false
	}
	if d.ReviewState == venue.ReviewStateRejected {
		return d.Revision == "" || d.Revision == held.revision
	}
	return d.Revision == held.revision && d.Basis == priorSource
}

// withdrawsAny reports whether anything in this push takes back an established
// unit or a rejection, by the rows the venue holds and by the decisions its ledger holds on the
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
		if held, ok := g.ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}]; ok &&
			(withdrawsInRecord(held, d) || liftsRejection(held, d)) {
			return true
		}
		blockID := g.unitID[unitRef{item: d.ItemName, unit: d.Unit}]
		locale := decisionLocale(d)
		if blockID == "" || locale == "" {
			continue
		}
		if withdrawsHeldTarget(g.held[targetRef{blockID: blockID, variant: d.Variant}], g.priorSource[blockID], d) {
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
// revision by hand, it is the pusher's to answer for (RecordDirector). The
// people credited with writing that revision at another path answer for it
// too (platstore.TargetCredit).
func (g *pushGovernor) allow(blockID string, at unitVariantRef, locale, kind, revision string, newRevision bool) (bool, string) {
	if g.viaToken {
		// A token reviews nothing: a person reviews with their own sign-in.
		g.refuseForToken(at, locale, kind)
		return false, venue.RefusedTokenApproval
	}
	key := gateKey(blockID, at.item, at.unit)
	var err error
	switch w := g.writers[at]; {
	case w.wrote(revision) && w.directed:
		// An agent wrote it for the member: theirs to self-review, unless
		// they are credited with writing it by hand at another path.
		err = g.gate.AllowRevisionDirected(key, at.variant, locale, revision, w.author)
	case w.wrote(revision):
		err = g.gate.AllowRevisionBy(key, at.variant, locale, revision, w.author)
	case newRevision:
		// A revision the push declares nothing about is the pusher's own.
		err = g.gate.AllowRevisionBy(key, at.variant, locale, revision, g.actor)
	default:
		err = g.gate.AllowVariant(key, at.variant, locale)
	}
	if err == nil {
		if g.gate.SelfReviewDecided(key, at.variant) {
			g.noteSelfReview(at, true)
		}
		return true, ""
	}
	if refusal, ok := errors.AsType[review.Refusal](err); ok {
		if refusal.SelfReview {
			g.noteSelfReview(at, false)
		}
		return false, refusal.Reason
	}
	return false, venue.RefusedNoReviewPermission
}

// noteSelfReview keeps the pusher's approval of a translation they directed:
// one that decides it (the workspace's only reviewer), or one recorded as
// their self-review for another member to decide. Each translation is kept
// once, however many times the push states the approval.
func (g *pushGovernor) noteSelfReview(at unitVariantRef, decides bool) {
	if g.selfReviewed == nil {
		g.selfReviewed = map[unitVariantRef]bool{}
	}
	if _, seen := g.selfReviewed[at]; seen {
		return
	}
	g.selfReviewed[at] = decides
	if !decides {
		g.selfReviews = append(g.selfReviews, platstore.UnitVariant{ItemName: at.item, Unit: at.unit, Variant: at.variant})
	}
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
// A record that carries no verdict is a basis. For a unit the ledger holds an
// approval on, over the same pairing, it withdraws that approval. One the gate
// refuses is dropped, and the report carries the ledger's record back.
//
// A new rejection takes the review permission for the language, as an approval
// does. One the gate refuses is kept as a basis too, at draft.
//
// A rejection of a translation the venue has since replaced is dropped before
// anything else is asked (dropStaleRejections).
//
// Every accepted verdict is attributed to the authenticated pusher, never to
// a decider the client names.
func (g *pushGovernor) vetDecisions(held []venue.UnitDecision, decisions []venue.UnitDecision) []venue.UnitDecision {
	decisions = g.keepParking(held, decisions)
	decisions = g.dropStaleRejections(held, decisions)
	decisions = g.dropUnboundedInput(held, decisions)
	decisions = g.dropUnheldEditions(held, decisions)
	ledger := make(map[unitVariantRef]venue.UnitDecision, len(held))
	for _, d := range held {
		ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
	}
	decisions = g.attributeRejections(ledger, decisions)
	if g.gate == nil || len(decisions) == 0 {
		return decisions
	}

	out := make([]venue.UnitDecision, 0, len(decisions))
	for _, d := range decisions {
		ref := unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}
		prior, inLedger := ledger[ref]
		if !d.CarriesVerdict() {
			blockID := g.unitID[unitRef{item: d.ItemName, unit: d.Unit}]
			// A rejection withdraws an established row the ledger holds no
			// record for too.
			if (inLedger && withdrawsInRecord(prior, d)) ||
				(d.ReviewState == venue.ReviewStateRejected && blockID != "" &&
					withdrawsHeldTarget(g.held[targetRef{blockID: blockID, variant: d.Variant}], g.priorSource[blockID], d)) {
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
					if inLedger {
						g.attachHeld(d.ItemName, d.Unit, d.Variant, prior)
					}
					continue
				}
				g.noteAccepted(blockID, d.ItemName, d.Unit, locale,
					model.TargetStatusEstablished, model.TargetStatus(d.Status))
			}
			if inLedger && liftsRejection(prior, d) && !g.reviews(decisionLocale(d)) {
				g.refuseWithdrawal(d.ItemName, d.Unit, d.Variant,
					refusalLocale(decisionLocale(d), d.Variant), venue.RefusedRejectionWithdrawal)
				g.attachHeld(d.ItemName, d.Unit, d.Variant, prior)
				continue
			}
			if d.ReviewState == venue.ReviewStateRejected && !(inLedger && sameVerdict(prior, d)) && !g.reviews(decisionLocale(d)) {
				out = g.refuseRejection(out, prior, inLedger, d)
				continue
			}
			out = append(out, d) // a basis, or a rejection by a reviewer
			continue
		}
		// named is the record as the ledger keeps it; the gate judges d as
		// it was sent. A record the ledger holds has its pairing from there
		// (nameVerdicts), and names no wording where that one names none.
		named := d
		if !g.isSourceDecision(d) && !(inLedger && restatesVerdict(prior, d)) {
			named = g.namePairing(d)
		}
		if inLedger && sameVerdict(prior, named) {
			// Already held. Keep the ledger's attribution: the platform
			// recorded who decided, when and why, and a re-push is not a
			// second decision.
			named = g.withLedgerAttribution(named, prior)
			out = append(out, named)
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
		// The gate judges the pairing the ledger records (named): a record
		// that names no revision judges the translation the venue holds
		// once this push lands, a unit's first one included.
		revision := named.Revision
		if revision == "" {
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
			if inLedger && (prior.CarriesVerdict() || liftsRejection(prior, named)) {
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
		allowed, reason := g.allow(blockID, ref, locale, kind, revision, g.judgesNewRevision(target, named.Revision))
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
		named.DecidedBy = g.actor
		out = append(out, named)
	}
	return out
}

// refuseRejection refuses the rejection d by somebody who may not review its
// language. The translation is stored as undecided, at draft where the push
// put it. A decision the venue holds stands, and goes back to the producer.
func (g *pushGovernor) refuseRejection(out []venue.UnitDecision, prior venue.UnitDecision, inLedger bool, d venue.UnitDecision) []venue.UnitDecision {
	ref := unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}
	locale := refusalLocale(decisionLocale(d), d.Variant)
	idx := -1
	if g.viaToken {
		g.refuseForToken(ref, locale, venue.VerdictDemotion)
	} else {
		g.counts[refusalRef{locale: locale, kind: venue.VerdictDemotion, reason: venue.RefusedRejection}]++
		idx = g.noteUnit(d.ItemName, d.Unit, d.Variant, venue.RefusedRejection)
	}
	if inLedger && (prior.ReviewState != "" || prior.CarriesVerdict()) {
		if idx >= 0 {
			g.units[idx].Held = &prior
		}
		return out
	}
	return append(out, d.AsBasis(model.TargetStatusDraft))
}

// attributeRejections attributes each rejection to the authenticated pusher,
// never to a decider the client names. A rejection the ledger already holds
// keeps the ledger's attribution: re-sending it is not a second decision.
func (g *pushGovernor) attributeRejections(ledger map[unitVariantRef]venue.UnitDecision, decisions []venue.UnitDecision) []venue.UnitDecision {
	for i, d := range decisions {
		if d.ReviewState != venue.ReviewStateRejected {
			continue
		}
		if prior, ok := ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}]; ok && sameVerdict(prior, d) {
			decisions[i] = g.withLedgerAttribution(d, prior)
			continue
		}
		decisions[i].DecidedBy = g.actor
	}
	return decisions
}

// withLedgerAttribution is d with the attribution the ledger holds for the
// same verdict (prior): who decided, when, the note, the reasons, the agent
// host and the governing context it was judged under. A producer re-sending a
// verdict carries whatever it holds for these, and none of it is a new
// decision. The parking and the assignee follow keepParking.
func (g *pushGovernor) withLedgerAttribution(d, prior venue.UnitDecision) venue.UnitDecision {
	d.DecidedBy, d.DecidedAt = prior.DecidedBy, prior.DecidedAt
	d.Note, d.Reasons, d.AgentHost = prior.Note, slices.Clone(prior.Reasons), prior.AgentHost
	d.GoverningFingerprint = prior.GoverningFingerprint
	return d
}

// keepParking gives every decision the parking and the assignee the ledger
// holds for its unit, or none where it holds no record, unless the pusher may
// review the decision's language. Parking a unit and assigning it are a
// reviewer's to change, whatever else the record states: a basis, a
// rejection, a verdict, or a record from a token, which reviews nothing.
func (g *pushGovernor) keepParking(held, decisions []venue.UnitDecision) []venue.UnitDecision {
	ledger := make(map[unitVariantRef]venue.UnitDecision, len(held))
	for _, d := range held {
		ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
	}
	for i, d := range decisions {
		if g.reviews(decisionLocale(d)) {
			continue
		}
		prior := ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}]
		decisions[i].Parked, decisions[i].Assignee = prior.Parked, prior.Assignee
	}
	return decisions
}

// reviews reports whether the pusher holds review permission for locale. A
// token reviews nothing.
func (g *pushGovernor) reviews(locale string) bool {
	return g != nil && locale != "" && !g.viaToken && g.permits.Allows(locale)
}

// namePairing fills what a verdict leaves out of its pairing with what it
// judges: a record that names no revision judges the translation the venue
// holds once the push lands, and one that names no basis judges the source
// it holds then. The ledger then records the pairing the gate judged, a
// re-sent verdict matches the one it holds only for that pairing, and the
// content memory promotes an approval only for the source it was given for.
func (g *pushGovernor) namePairing(d venue.UnitDecision) venue.UnitDecision {
	blockID := g.unitID[unitRef{item: d.ItemName, unit: d.Unit}]
	if d.Revision == "" {
		if r, ok := g.pushedUnitRevision[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}]; ok {
			d.Revision = r
		} else if r, ok := g.currentTargetRevision(targetRef{blockID: blockID, variant: d.Variant}); ok && blockID != "" {
			d.Revision = r
		}
	}
	if d.Basis == "" {
		d.Basis = g.currentSourceRevision(d.ItemName, d.Unit, blockID)
	}
	return d
}

// currentSourceRevision is the revision of a unit's source the venue holds
// once this push lands: the one the push writes, or else the one stored now.
func (g *pushGovernor) currentSourceRevision(itemName, unit, blockID string) string {
	if r, ok := g.pushedSource[unitRef{item: itemName, unit: unit}]; ok {
		return r
	}
	return g.priorSource[blockID]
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

// nameVerdicts gives each verdict on a translation that leaves out a part of
// its pairing the part it judged, before anything compares the record with the
// ledger's. A record the ledger holds already, sent again, judged what the
// ledger names for it: a wording that may have been replaced since, or one the
// ledger does not know either. Otherwise it would approve or reject a wording
// written after it. Any other verdict judges what the venue holds once the push
// lands (namePairing). An approval gets that one from vetDecisions, whose gate
// judges the record as it was sent.
//
// A rejection without a wording would not hold back a translation that has a
// draft mark (platstore.RejectsTranslation), and its unit would get no new draft
// (rejectionsToRedraft).
func (g *pushGovernor) nameVerdicts(held, decisions []venue.UnitDecision) []venue.UnitDecision {
	partial := func(d venue.UnitDecision) bool {
		return (d.Revision == "" || d.Basis == "") &&
			(d.ReviewState == venue.ReviewStateRejected || d.CarriesVerdict() && !g.isSourceDecision(d))
	}
	if !slices.ContainsFunc(decisions, partial) {
		return decisions
	}
	ledger := make(map[unitVariantRef]venue.UnitDecision, len(held))
	for _, d := range held {
		ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
	}
	out := slices.Clone(decisions)
	for i, d := range out {
		if !partial(d) {
			continue
		}
		prior, ok := ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}]
		switch {
		case ok && restatesVerdict(prior, d):
			out[i].Revision, out[i].Basis = prior.Revision, prior.Basis
		case d.ReviewState == venue.ReviewStateRejected:
			out[i] = g.namePairing(d)
		}
	}
	return out
}

// restatesVerdict reports whether d is the verdict the ledger holds, prior, sent
// again: nothing it names differs, and it was not recorded later.
func restatesVerdict(prior, d venue.UnitDecision) bool {
	return prior.ReviewState == d.ReviewState && prior.CarriesVerdict() == d.CarriesVerdict() &&
		(d.Revision == "" || d.Revision == prior.Revision) &&
		(d.Basis == "" || d.Basis == prior.Basis) &&
		!state.UpdatedBefore(prior.Updated, d.Updated)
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
			if b == nil {
				continue
			}
			blockID := g.rowFor(group.ItemName, b)
			unit := convergence.BlockKey(b)
			g.pushedUnits[unitRef{item: group.ItemName, unit: unit}] = true
			auth := b.Authoritative(model.AuthorityPolicy{})
			for key, target := range b.EachEdition {
				if key == auth {
					continue
				}
				revision := model.RunsRevision(key, target.Runs)
				g.knownEditions[unitVariantRef{item: group.ItemName, unit: unit, variant: variantText(key)}] = true
				g.pushedUnitRevision[unitVariantRef{item: group.ItemName, unit: unit, variant: variantText(key)}] = revision
				if blockID != "" {
					g.pushedRevision[targetRef{blockID: blockID, variant: variantText(key)}] = revision
				}
			}
		}
	}
}

// dropUnheldEditions refuses a verdict about an edition of a known unit that
// neither the venue nor the push holds, as content or as a recorded write,
// and that the ledger holds no record for. It is reported
// (RefusedUnheldEdition) and not recorded; a token carries no verdicts, so
// one it carried is refused as the token's (refuseForToken). A record that
// states no review state and claims no rung above translated asserts nothing
// and passes. A decision about the source, or about a unit neither side
// holds, is left to the checks that judge those.
func (g *pushGovernor) dropUnheldEditions(held, decisions []venue.UnitDecision) []venue.UnitDecision {
	if len(decisions) == 0 {
		return decisions
	}
	ledger := make(map[unitVariantRef]bool, len(held))
	for _, d := range held {
		ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = true
	}
	out := make([]venue.UnitDecision, 0, len(decisions))
	for _, d := range decisions {
		ref := unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}
		unit := unitRef{item: d.ItemName, unit: d.Unit}
		blockID := g.unitID[unit]
		known := blockID != "" || g.pushedUnits[unit]
		holds := ledger[ref] || g.knownEditions[ref]
		if blockID != "" {
			_, stored := g.held[targetRef{blockID: blockID, variant: d.Variant}]
			holds = holds || stored
		}
		verdictFree := d.ReviewState == "" && !d.CarriesVerdict()
		if !known || holds || verdictFree || g.isSourceDecision(d) {
			out = append(out, d)
			continue
		}
		kind := venue.VerdictApproval
		if d.ReviewState == venue.ReviewStateRejected {
			kind = venue.VerdictDemotion
		}
		locale := refusalLocale(decisionLocale(d), d.Variant)
		if g.viaToken {
			g.refuseForToken(ref, locale, kind)
			continue
		}
		reason := venue.RefusedUnheldEdition
		g.counts[refusalRef{locale: locale, kind: kind, reason: reason}]++
		g.noteUnit(d.ItemName, d.Unit, d.Variant, reason)
	}
	return out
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

// rejectsAny reports whether a push carries a rejection.
func rejectsAny(decisions []venue.UnitDecision) bool {
	return slices.ContainsFunc(decisions, func(d venue.UnitDecision) bool {
		return d.ReviewState == venue.ReviewStateRejected
	})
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
		return venue.PushGovernance{Proposed: g.proposedReport(), Repeated: g.repeatedReport()}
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
		Repeated:       g.repeatedReport(),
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

// recordSelfReviews files one audit record for the whole push of the
// pusher's approvals of work they directed: how many the push recorded as
// self-reviews, and how many decided their translation.
func (g *pushGovernor) recordSelfReviews(deps *WorkerDeps, projectID string) {
	if deps.EventBus == nil || len(g.selfReviewed) == 0 {
		return
	}
	decided := 0
	for _, d := range g.selfReviewed {
		if d {
			decided++
		}
	}
	deps.EventBus.Publish(platev.Event{
		Type:      platev.EventType("review.self_review"),
		Source:    "sync-worker",
		ProjectID: projectID,
		Actor:     g.actor,
		Data: map[string]string{
			"actor":    g.actor,
			"resource": "push:" + projectID,
			"mode":     string(g.mode),
			"count":    strconv.Itoa(len(g.selfReviewed) - decided),
			"decided":  strconv.Itoa(decided),
			"via":      "push",
		},
	})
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

// soleReviewer reports whether the pusher is the workspace's only member who
// may review, so their approval of work they directed decides it
// (review.Config.Solo).
func (g *pushGovernor) soleReviewer(ctx context.Context) bool {
	ss, ok := g.authority.(review.SoloSource)
	return ok && g.mode != platauth.SoDOff && ss.SoleReviewer(ctx, g.workspaceID, g.actor)
}
