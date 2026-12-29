package server

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"sync"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
)

// The checks a derive holds a target to (#4398 stage 4): the checks in force
// at the target's point, which are the standard set, the voice and the terms
// bound there, resolved as the editor's check endpoints and the draft jobs
// resolve them (jobs.ResolvePointChecks). A change to the terms, the voice or
// the decisions changes what a target is held to, so it marks the items it
// reaches with a check mark (convergence_context.go), and a recheck that
// fails turns the row into a draft mark of the failing item and language
// (recheckFailures).

// derivePointChecks resolves the checks at each item's point once per derive.
type derivePointChecks struct {
	s         *Server
	proj      *platstore.Project
	projectID string
	stream    string
	workspace string
	slug      string

	mu sync.Mutex
	at map[[2]string]resolvedChecks
	// stamps are the stamps of a draft made now at the points asked about
	// (madeWithWordsOfLanguage), by item and language, nil where what governs
	// the item could not be read.
	stamps map[[2]string]*coreprofile.PlacedStamps
	// warned and voiceWarned say that the log has the one line a derive writes
	// for checks it could not resolve, and for a voice it could not use.
	warned, voiceWarned bool
	// terms is the project's terms as an in-memory snapshot, read once per
	// derive, so no block's check reads the database.
	terms     terms.Terminology
	termsRead bool
}

// newDerivePointChecks starts the checks of one derive of the project's
// stream.
func (o *convergenceOrchestrator) newDerivePointChecks(ctx context.Context, proj *platstore.Project, stream string) *derivePointChecks {
	return o.server.newPointChecks(ctx, proj, stream)
}

// newPointChecks starts a cache of the checks at the points of the project's
// stream. A derive and a classification of the review deck each start one, so
// both hold a translation to the same checks.
func (s *Server) newPointChecks(ctx context.Context, proj *platstore.Project, stream string) *derivePointChecks {
	return &derivePointChecks{
		s: s, proj: proj, projectID: proj.ID, stream: runStream(stream),
		workspace: proj.WorkspaceID, slug: s.workspaceSlugOf(ctx, proj.WorkspaceID),
		at: map[[2]string]resolvedChecks{}, stamps: map[[2]string]*coreprofile.PlacedStamps{},
	}
}

// verdict is what the checks at the item's point say of the block's target for
// the locale. Checks that cannot be resolved fall back to the standard set, and
// the failure to resolve them is logged once per derive.
func (c *derivePointChecks) verdict(ctx context.Context, item string, block *model.Block, loc model.LocaleID) jobs.PointVerdict {
	if c == nil {
		return jobs.CheckAtPoint(ctx, block, jobs.PointChecks{TargetLocale: loc})
	}
	return jobs.CheckAtPoint(ctx, block, c.checks(ctx, item, loc))
}

// resolvedChecks are the checks at one point, or why they could not be
// resolved.
type resolvedChecks struct {
	checks jobs.PointChecks
	err    error
}

// checks are the checks at the item's point, and the standard set where they
// cannot be resolved.
func (c *derivePointChecks) checks(ctx context.Context, item string, loc model.LocaleID) jobs.PointChecks {
	pc, err := c.resolve(ctx, item, loc)
	if err != nil {
		return jobs.PointChecks{TargetLocale: loc}
	}
	return pc
}

// resolve is checks for a caller that reports a point it could not resolve
// rather than checking with less.
func (c *derivePointChecks) resolve(ctx context.Context, item string, loc model.LocaleID) (jobs.PointChecks, error) {
	key := [2]string{item, string(loc)}
	c.mu.Lock()
	defer c.mu.Unlock()
	if r, ok := c.at[key]; ok {
		return r.checks, r.err
	}
	pc, err := jobs.ResolvePointChecks(ctx, c.s.checkBinding(c.slug), c.projectID, c.stream, item, c.workspace, loc)
	if err != nil && !c.warned {
		slog.WarnContext(ctx, "convergence: resolving the checks at an item's point failed",
			"project", c.projectID, "stream", c.stream, "item", item, "error", err)
		c.warned = true
	}
	if pc.VoiceUnresolved != "" && !c.voiceWarned {
		slog.WarnContext(ctx, "convergence: the voice bound at an item's point cannot be used; checking without it",
			"project", c.projectID, "stream", c.stream, "item", item, "reason", pc.VoiceUnresolved)
		c.voiceWarned = true
	}
	if err == nil && pc.Terms != nil {
		if !c.termsRead {
			c.termsRead = true
			if tb, err := c.s.projectTermsByID(ctx, c.workspace, c.projectID); err == nil && tb != nil {
				if snap, err := c.s.termSnapshots.snapshot(ctx, termSnapshotKey(c.workspace, c.projectID), tb); err == nil && snap.terms != nil {
					c.terms = snap.terms
				}
			}
		}
		if c.terms != nil {
			pc.Terms = c.terms
		}
	}
	c.at[key] = resolvedChecks{checks: pc, err: err}
	return pc, err
}

// madeWithWordsOfLanguage reports whether the block's translation was drafted
// under the context in force, with words of a language beneath loc in it. A draft
// from before such a word applied has another stamp.
func (c *derivePointChecks) madeWithWordsOfLanguage(ctx context.Context, sb *venue.StoredBlock, loc model.LocaleID) bool {
	e, ok := sb.Block.TargetEdition(loc)
	if c == nil || !ok || e.Origin.ContextFingerprint == "" {
		return false
	}
	pc := c.checks(ctx, sb.ItemName, loc)
	key := [2]string{sb.ItemName, string(loc)}
	c.mu.Lock()
	defer c.mu.Unlock()
	stamps, ok := c.stamps[key]
	if !ok {
		b := c.s.draftBinding(c.proj, c.stream)
		b.ItemName, b.TargetLocale, b.Terms = sb.ItemName, loc, pc.Terms
		if governs, err := b.Resolve(ctx); err == nil {
			stamps = governs.Stamps()
		}
		c.stamps[key] = stamps
	}
	if stamps == nil {
		return false
	}
	now := stamps.For(constraint.BlockOf(sb.Block))
	return now.ContextFP != now.OwnFP && e.Origin.ContextFingerprint == now.ContextFP
}

// recheckFailures returns the items and languages a derive found failing the
// checks whose rows in the view are check marks (checkMarked). failing counts
// the failing blocks by language and item.
func (vw *viewWork) recheckFailures(failing map[string]map[string]int) []bstore.WorkRow {
	if vw == nil {
		return nil
	}
	vw.mu.Lock()
	defer vw.mu.Unlock()
	var out []bstore.WorkRow
	for locale, items := range failing {
		for item, n := range items {
			if n == 0 || item == "" {
				continue
			}
			if vw.checkMarked(item, locale) {
				out = append(out, bstore.WorkRow{Item: item, Locale: locale})
			}
		}
	}
	slices.SortFunc(out, func(a, b bstore.WorkRow) int {
		if a.Item != b.Item {
			return cmp.Compare(a.Item, b.Item)
		}
		return cmp.Compare(a.Locale, b.Locale)
	})
	return out
}

// addCheckFailedOwed adds to owed, for each pending language the derive did
// not check, the items whose rows a recheck marked failing there and that
// still owe work. A language the derive checked answers for itself: a mark
// whose translations pass there now is owed nothing. A row left to a person
// is not read as needs_work, so a mark whose redraft failed again is never
// owed a second draft.
func (vw *viewWork) addCheckFailedOwed(owed map[string]map[string]bool, pending []string, checked []model.LocaleID) {
	if vw == nil {
		return
	}
	vw.mu.Lock()
	defer vw.mu.Unlock()
	for _, l := range pending {
		if slices.Contains(checked, model.LocaleID(l)) {
			continue
		}
		for k, r := range vw.rows {
			if k.locale != l || k.item == "" || !r.CheckFailed || r.State != bstore.WorkNeedsWork {
				continue
			}
			if owed[l] == nil {
				owed[l] = map[string]bool{}
			}
			owed[l][k.item] = true
		}
	}
}

// checkMarked reports whether a check mark in the view covers the item in the
// language: a mark of the item or of the whole stream, in the language or in
// every language. The caller holds vw.mu.
func (vw *viewWork) checkMarked(item, locale string) bool {
	for _, k := range workMarksOf(item, locale) {
		if r, ok := vw.rows[k]; ok && r.Kind == bstore.WorkCheck {
			return true
		}
	}
	return false
}

// workMarksOf are the keys of the marks that cover the item in the language.
func workMarksOf(item, locale string) [4]workKey {
	return [...]workKey{{item, locale}, {item, ""}, {"", locale}, {"", ""}}
}

// markRecheckFailures turns the check marks a derive found failing into draft
// marks of the failing items and languages, so the view drafts them. It
// returns how many rows it marked: rows a recheck had already marked are not
// counted again.
func (o *convergenceOrchestrator) markRecheckFailures(ctx context.Context, vw *viewWork, failing map[string]map[string]int) int {
	failed := vw.recheckFailures(failing)
	runs := o.server.ConvergenceRunStore
	if len(failed) == 0 || runs == nil {
		return 0
	}
	n, err := runs.MarkCheckFailed(ctx, vw.projectID, vw.stream, failed)
	if err != nil {
		slog.WarnContext(ctx, "convergence: marking failed rechecks failed",
			"project", vw.projectID, "stream", vw.stream, "error", err)
		return 0
	}
	vw.recordCheckFailed(n)
	if n > 0 {
		slog.InfoContext(ctx, "convergence: rechecks failed; the failing items are drafted",
			"project", vw.projectID, "stream", vw.stream, "rows", n)
	}
	return n
}

// redraftsOwed counts, over one derive, the failing translations owed their
// redraft for a failed check (jobs.CheckRedraftOwed) that have not had it
// against the source they hold. The next pass drafts them, so a pass after
// which some are found has not stalled. A stream that drafts nothing owes
// none.
//
// A draft that fails only for words of the language beneath its region is owed
// one when it was made with those words in its prompt, when a decision about one
// of them waits for a check, or when a person has the translations checked again.
// The ledger then has a row for it, which its draft job reads.
type redraftsOwed struct {
	o                 *convergenceOrchestrator
	vw                *viewWork
	projectID, stream string
	ledger            platstore.CheckRedraftLedger
	// done and asked are the translations that have had their redraft, and the
	// ones whose redraft is asked for.
	done, asked map[platstore.CheckRedraftKey]bool

	mu sync.Mutex
	n  int
	// ask are the rows for the ledger.
	ask []platstore.CheckRedraft
	// decided are the terms of the decisions that wait for a check, read once
	// they are needed.
	decided map[string]bool
}

// newRedraftsOwed reads the stream's check redrafts. A store that keeps none,
// or cannot be read, owes none: the derive then counts nothing for them.
func (o *convergenceOrchestrator) newRedraftsOwed(ctx context.Context, vw *viewWork, projectID, stream string) *redraftsOwed {
	ledger, ok := o.server.ContentStore.(platstore.CheckRedraftLedger)
	if !ok {
		return nil
	}
	if none, err := jobs.DraftsNothing(ctx, o.server.ContentStore, projectID, runStream(stream)); err != nil || none {
		return nil
	}
	rows, err := ledger.ListCheckRedrafts(ctx, projectID, runStream(stream), "")
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading the check redrafts failed", "project", projectID, "stream", stream, "error", err)
		return nil
	}
	r := &redraftsOwed{
		o: o, vw: vw, projectID: projectID, stream: runStream(stream), ledger: ledger,
		done: make(map[platstore.CheckRedraftKey]bool, len(rows)), asked: map[platstore.CheckRedraftKey]bool{},
	}
	for _, row := range rows {
		if row.State == platstore.CheckRedraftAsked {
			r.asked[row.Key()] = true
		} else {
			r.done[row.Key()] = true
		}
	}
	return r
}

// note counts the block's target in loc when it is owed its redraft, and reports
// whether it is. The caller has found it failing the checks at its point.
func (r *redraftsOwed) note(ctx context.Context, checks *derivePointChecks, sb *venue.StoredBlock, loc model.LocaleID) bool {
	if r == nil {
		return false
	}
	pc := jobs.PointChecks{TargetLocale: loc}
	if checks != nil {
		pc = checks.checks(ctx, sb.ItemName, loc)
	}
	key := platstore.CheckRedraftKey{ItemName: sb.ItemName, Unit: jobs.CheckRedraftUnit(sb), Variant: jobs.CheckRedraftVariant(loc), Basis: sb.SourceRevision}
	if r.done[key] {
		return false
	}
	ask := false
	v, owed, _ := jobs.CheckRedraftOwed(ctx, sb.Block, pc, func(concepts []string) bool {
		if r.asked[key] {
			return true
		}
		ask = r.vw.askedAgain(sb.ItemName, string(loc)) || r.decidedOn(ctx, concepts) || checks.madeWithWordsOfLanguage(ctx, sb, loc)
		return ask
	})
	if !owed {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if ask {
		r.ask = append(r.ask, platstore.CheckRedraft{
			ItemName: key.ItemName, Unit: key.Unit, Variant: key.Variant, Basis: key.Basis,
			State: platstore.CheckRedraftAsked, Check: v.Failing, Message: v.Message,
		})
	}
	r.n++
	return true
}

// decidedOn reports whether a decision about one of the concepts waits for a check
// of the stream that no view has finished.
func (r *redraftsOwed) decidedOn(ctx context.Context, concepts []string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.decided == nil {
		r.decided = map[string]bool{}
		if runs := r.o.server.ConvergenceRunStore; runs != nil {
			ids, err := runs.ConceptsToCheck(ctx, r.projectID, r.stream)
			if err != nil {
				slog.WarnContext(ctx, "convergence: reading the terms of the decisions to check failed", "project", r.projectID, "stream", r.stream, "error", err)
			}
			for _, id := range ids {
				r.decided[id] = true
			}
		}
	}
	return slices.ContainsFunc(concepts, func(id string) bool { return r.decided[id] })
}

// owed is how many redrafts the derive found owed. It records the ones that are
// asked for, for the jobs of the next pass. One that cannot be recorded is not
// owed yet: the next derive finds it again.
func (r *redraftsOwed) owed(ctx context.Context) int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.ask) == 0 {
		return r.n
	}
	if err := r.ledger.RecordCheckRedrafts(ctx, r.projectID, r.stream, r.ask); err != nil {
		slog.WarnContext(ctx, "convergence: recording the redrafts asked for failed", "project", r.projectID, "stream", r.stream, "error", err)
		return r.n - len(r.ask)
	}
	return r.n
}
