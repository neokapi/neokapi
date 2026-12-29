package jobs

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// This file is the side-effect-free pre-flight estimator behind the convergence
// ESTIMATE endpoint (roadmap epic 019, theme B). It answers "what would a run
// cost" without starting a run or calling any AI provider. It partitions the
// stream's source blocks by the source-first gate (settle-then-translate).
// For the ready source it computes, per locale, the pending units, the units
// a content memory recycle would cover, and the paid-AI remainder with a token
// estimate. It reuses the recycleBlocks the translation job uses, so the
// "content memory N · AI M" split it reports is the split the run produces. It
// counts the tokens of the requests the job makes for the remainder
// (estimateRequests), so the estimate and the ledger count the same thing.
//
// A person waits for the answer, and most texts of a project need nothing. So
// the originals are read alone, in one query, and only the texts that may have
// open work are read with their translations.

// EstimateLocaleWork is the estimated work for one target locale over the
// READY source: pending units (owed a draft), the content memory-recyclable subset, the
// remaining paid-AI subset, and about how many tokens that AI work bills.
type EstimateLocaleWork struct {
	Locale        string `json:"locale"`
	Pending       int    `json:"pending"`        // translatable ready-source blocks the locale still owes a draft
	ViaMemory     int    `json:"via_memory"`     // pending blocks a content memory recycle would fill (free)
	ViaAI         int    `json:"via_ai"`         // pending blocks left for paid AI
	TokenEstimate int    `json:"token_estimate"` // tokens of the AI requests, input and output
}

// SourceReadiness reports how the project's source blocks split against its
// translate_after level: how many translatable source blocks are ready to
// translate vs. held below the level (need settling / source review).
type SourceReadiness struct {
	Gate  model.TranslateAfterLevel `json:"gate"`  // resolved translate_after level
	Total int                       `json:"total"` // translatable source blocks a run would translate
	Ready int                       `json:"ready"` // blocks at or above the level
	Held  int                       `json:"held"`  // blocks below the level (settle first)
}

// ConvergenceEstimate is the full pre-flight: source readiness first, then the
// per-locale translation work for the ready source, with totals. It is
// provider-free and starts no run.
type ConvergenceEstimate struct {
	Source SourceReadiness `json:"source"`
	// Locales is the per-locale work over the READY source. When the source is
	// fully held it is empty (nothing to estimate translating yet).
	Locales []EstimateLocaleWork `json:"locales"`
	// Totals rolls up Locales: pending, content memory, AI, and tokens across all locales.
	Totals EstimateTotals `json:"totals"`
	// Note documents the estimation basis for agents reading the JSON.
	Note string `json:"note"`

	// Unread is why the first read that failed did, where the count went on
	// without what it reads. Nil when everything was read.
	Unread error `json:"-"`
}

// goOnWithout records that the count goes on without something it could not
// read, and logs it.
func (e *ConvergenceEstimate) goOnWithout(ctx context.Context, proj *store.Project, stream string, err error) {
	if err == nil {
		return
	}
	if e.Unread == nil {
		e.Unread = err
	}
	slog.WarnContext(ctx, "estimate: a read failed, and the count goes on without it",
		"project", proj.ID, "stream", stream, "error", err)
}

// EstimateTotals is the cross-locale rollup of the per-locale work.
type EstimateTotals struct {
	Pending       int `json:"pending"`
	ViaMemory     int `json:"via_memory"`
	ViaAI         int `json:"via_ai"`
	TokenEstimate int `json:"token_estimate"`
	// NeedsPerson is the texts that lack a translation and that a run leaves
	// to a person, over all locales. They are not in Pending.
	NeedsPerson int `json:"needs_person,omitempty"`
}

// estimateNote is the estimation-method disclosure carried in the estimate. It
// mirrors the CLI plan note so both surfaces describe the same basis.
const estimateNote = "Source readiness is evaluated against defaults.translate_after; only the ready source is estimated for translation. Content-memory leverage counts exact matches and cosmetic edits of an approved source; the token estimate is about what the AI requests for the remainder bill: the instructions, the blocks and their translations. It leaves out reasoning tokens, which some models bill too. No AI provider is called and no run is started."

// EstimateConvergence computes the side-effect-free pre-flight estimate for a
// run of one stream of a project ("" is main), the stream a run started from
// the same surface converges.
//
// It reads the stream's originals one after another
// (store.ContentStore.EachOriginal), settles each as a run would
// (StreamChecks.SettleSource) and holds them by source status against the
// project's translate_after level. Of the ready ones it reads those with open
// work in full, a batch at a time, and estimates per-locale pending/content
// memory/AI work. So it holds one batch of blocks and the ids of the open ones,
// whatever the stream's size.
//
// It counts the texts a run hands out: none of a source-only collection
// (store.SourceOnlyItems), and none without an item. An item that skip reports
// for a language is left to a person: its open texts count as NeedsPerson, and
// as no work of a run.
//
// tm may be nil (no content-memory leverage: every pending unit reads as AI
// work). It never writes to the store and never calls an AI provider. tb is the
// workspace terms: a match that breaks one of its rules is priced as AI work,
// as the run drafts it. tb may be nil. binding is where the wording rules that
// hold a source are read from.
func EstimateConvergence(ctx context.Context, cs store.ContentStore, tm memory.Store, tb terms.Terminology, binding PointCheckBinding, proj *store.Project, stream string, skip ...func(item string, locale model.LocaleID) bool) (ConvergenceEstimate, error) {
	est := ConvergenceEstimate{Note: estimateNote}
	if proj == nil {
		return est, nil
	}

	gate := store.TranslateAfterFor(proj)
	est.Source.Gate = gate

	if stream == "" {
		stream = "main"
	}

	leftToAPerson := func(item string, locale model.LocaleID) bool {
		return slices.ContainsFunc(skip, func(s func(string, model.LocaleID) bool) bool { return s(item, locale) })
	}

	source := proj.DefaultSourceLanguage
	locales := make([]*estimateLocale, len(proj.TargetLanguages))
	for i, loc := range proj.TargetLanguages {
		locales[i] = &estimateLocale{work: EstimateLocaleWork{Locale: string(loc)}, target: loc}
	}

	var rules *StreamChecks
	if gate != model.TranslateAfterNone {
		var err error
		if rules, err = NewStreamChecks(ctx, binding, proj, stream); err != nil {
			return est, fmt.Errorf("estimate: %w", err)
		}
		if err := rules.ReadSources(ctx); err != nil {
			return est, fmt.Errorf("estimate: %w", err)
		}
	}

	sourceOnly, err := store.SourceOnlyItems(ctx, cs, proj.ID, stream)
	if err != nil {
		return est, fmt.Errorf("estimate: %w", err)
	}

	// Partition source blocks by the gate. A disabled gate (none) admits every
	// block, so Ready == Total and nothing is held. The estimate then covers
	// the whole corpus, matching the run's raw-MT behavior.
	files := readyFiles{}
	query := store.OriginalsQuery{ProjectID: proj.ID, Stream: stream, Languages: proj.TargetLanguages}
	err = cs.EachOriginal(ctx, query, func(sb *venue.StoredBlock, at store.OriginalState) error {
		if sb.ItemName == "" || sourceOnly[sb.ItemName] {
			return nil
		}
		est.Source.Total++
		// A run settles the source before it holds any of it, so a text that
		// arrived since the last run, or whose rules changed since, is judged
		// here as that run will judge it.
		if gate != model.TranslateAfterNone {
			rules.SettleSource(ctx, sb)
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if !store.SourceReady(gate, sb) {
			est.Source.Held++
			return nil
		}
		est.Source.Ready++
		// An empty original asks for no translation. The gate holds nothing
		// where it is none, so one can be ready.
		if sb.Block.AsksForTranslation() {
			files[sb.ItemName] = append(files[sb.ItemName], readyText{
				id: sb.Block.ID, position: at.Position, tokens: tools.TokensBeside(sb.Block), open: at.Open,
			})
		}
		return nil
	})
	if err != nil {
		return est, err
	}

	if rules != nil && est.Unread == nil {
		est.Unread = rules.unread
	}

	// Per-locale translation work over the READY source only: a held block
	// never translates regardless of scope, so it must not inflate the credit
	// estimate the user consents to. This is the source-readiness-first
	// ordering (epic 019 acceptance #5): the ready portion is what carries a
	// real credit cost.
	//
	// The recorded bases are read once for every locale. The pending predicate
	// is the run's own (decisionLedger.needsDraft), so a stale unit is priced
	// here exactly because the run will re-draft it.
	if open := files.open(); len(open) > 0 {
		ledger, err := readDecisionLedger(ctx, cs, proj.ID, stream)
		est.goOnWithout(ctx, proj, stream, err)
		requests := newEstimateRequests(binding, cs, proj, stream, files)
		for ids := range slices.Chunk(open, store.DefaultBlockBatch) {
			ready, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: proj.ID, Stream: stream, IDs: ids})
			if err != nil {
				return est, fmt.Errorf("read the texts with open work: %w", err)
			}
			place := make(map[string]int, len(ids))
			for i, id := range ids {
				place[id] = i
			}
			slices.SortFunc(ready, func(a, b *venue.StoredBlock) int { return cmp.Compare(place[a.Block.ID], place[b.Block.ID]) })
			for _, loc := range locales {
				work := make([]*venue.StoredBlock, 0, len(ready))
				for _, sb := range ready {
					switch {
					case !leftToAPerson(sb.ItemName, loc.target):
						work = append(work, sb)
					case ledger.needsDraft(sb, loc.target):
						est.Totals.NeedsPerson++
					}
				}
				if err := loc.add(ctx, tm, tb, proj, source, ledger, requests, work); err != nil {
					return est, err
				}
			}
		}
		drafting := 0
		for _, loc := range locales {
			if loc.work.ViaAI > 0 {
				drafting++
			}
		}
		for _, loc := range locales {
			loc.work.TokenEstimate = loc.requests.tokens(drafting)
			est.goOnWithout(ctx, proj, stream, loc.unread)
		}
	}

	for _, loc := range locales {
		work := loc.work
		if work.Pending == 0 {
			continue // locale already fully covered over the ready source
		}
		est.Locales = append(est.Locales, work)
		est.Totals.Pending += work.Pending
		est.Totals.ViaMemory += work.ViaMemory
		est.Totals.ViaAI += work.ViaAI
		est.Totals.TokenEstimate += work.TokenEstimate
	}
	return est, nil
}

// WithoutAI returns the estimate of a run that calls no AI: the same pending
// work, with no unit left for AI.
func (e ConvergenceEstimate) WithoutAI() ConvergenceEstimate {
	e.Locales = slices.Clone(e.Locales)
	for i := range e.Locales {
		e.Locales[i].ViaAI, e.Locales[i].TokenEstimate = 0, 0
	}
	e.Totals.ViaAI, e.Totals.TokenEstimate = 0, 0
	return e
}

// estimateLocale accumulates one target locale's work across the batches of
// an estimate. It asks the content memory whether it holds the pair, and the
// terms for the rules a recycle applies, on the first batch that owes the
// locale a draft, and keeps both answers for the batches after it.
type estimateLocale struct {
	work   EstimateLocaleWork
	target model.LocaleID

	requests requestCounts

	resolved bool
	recycle  bool
	rules    []coreprofile.TermRule

	// unread is why the content memory could not be read for a batch.
	unread error
}

// add counts one batch of ready blocks into the locale's work.
func (l *estimateLocale) add(ctx context.Context, tm memory.Store, tb terms.Terminology, proj *store.Project, source model.LocaleID, ledger decisionLedger, requests *estimateRequests, ready []*venue.StoredBlock) error {
	// Pending = ready blocks the locale still owes a draft: no target, or one
	// whose recorded basis names source wording the block no longer holds.
	var pending []*venue.StoredBlock
	for _, sb := range ready {
		if ledger.needsDraft(sb, l.target) {
			pending = append(pending, sb)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	l.work.Pending += len(pending)

	if !l.resolved {
		l.resolved = true
		l.recycle = tm != nil && memoryHoldsPair(ctx, tm, source, l.target)
		if l.recycle {
			var err error
			if l.rules, err = RecycleTermRules(ctx, tb, proj, source, l.target); err != nil {
				return err
			}
		}
	}

	// Use the run's recycle partition to estimate content-memory reuse.
	// A missing store or lookup error assigns the batch's work to AI.
	remainder := pending
	if l.recycle {
		res, rerr := recycleBlocks(ctx, tm, pending, source, l.target, ledger, l.rules)
		// A lookup the request's cancellation cut short answers "no match",
		// so a partial pass would price the blocks it never reached as AI
		// work. The estimate fails instead of reporting that.
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if rerr == nil {
			l.work.ViaMemory += res.memoryCount
			remainder = filterStoredByRemainder(pending, res.remainder)
		} else {
			l.unread = fmt.Errorf("read the content memory: %w", rerr)
		}
	}
	l.work.ViaAI += len(remainder)
	return l.requests.add(ctx, requests, l.target, remainder)
}

// memoryHoldsPair reports whether the content memory holds any entry in both
// the source and the target locale. A lookup only answers with an entry that
// carries the target, so a memory without the pair fills nothing and the
// estimate skips a lookup per block. A memory that cannot say is treated as
// holding the pair.
func memoryHoldsPair(ctx context.Context, tm memory.Store, source, target model.LocaleID) bool {
	stats, err := tm.LocaleStats(ctx)
	if err != nil {
		return true
	}
	held := func(loc model.LocaleID) bool {
		want := model.NormalizeLocale(loc)
		for _, s := range stats {
			if s.Count > 0 && model.NormalizeLocale(model.LocaleID(s.Locale)) == want {
				return true
			}
		}
		return false
	}
	return held(source) && held(target)
}
