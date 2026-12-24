package jobs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"math"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bowrainmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/memory/leverage"
	"github.com/neokapi/neokapi/terms"
)

// MemoryResolver returns the project's server content memory for a workspace.
// It mirrors the server's workspaceStores.getMemory: a per-workspace, PostgreSQL-
// backed Store keyed by the workspace slug. It is optional on WorkerDeps,
// when nil (self-hosted without a content memory, or a bare worker) the convergence job
// degrades to the previous AI-only behavior. Errors are treated as "no content memory
// available" by the caller, never fatal to a translation job.
type MemoryResolver interface {
	GetMemory(workspaceSlug string) (memory.Store, error)
}

// MemoryResolverFunc adapts a plain function to the MemoryResolver interface.
type MemoryResolverFunc func(workspaceSlug string) (memory.Store, error)

// GetMemory implements MemoryResolver.
func (f MemoryResolverFunc) GetMemory(workspaceSlug string) (memory.Store, error) {
	return f(workspaceSlug)
}

// recycleResult reports how a recycle pass split the input blocks: which blocks
// were filled from the content memory (and must skip the AI translate step) and which
// remain for AI. Counts are block counts, matching the convergence loop's
// block-count denominators.
type recycleResult struct {
	// filled holds the blocks whose target was set from a content-memory match; they are
	// persisted as-is and never sent to the AI translator.
	filled []*model.Block
	// remainder holds the blocks with no usable content-memory match; only these go to AI.
	remainder []*model.Block
	// memoryCount is len(filled), blocks attributed to content memory in ViaMemory reporting.
	memoryCount int
}

// recycleTermRules resolves the term rules a recycle pass holds its matches to.
// It is the derivation the translate step renders into its prompt
// (TermRulesFromConcepts), so recycle and drafting answer to the same rules. A
// terms read that fails is logged and yields no rules: terminology never fails
// a translation. The project's recipe term rules for the target join them, as
// they join the drafting step's (TranslateBinding.termRules).
func recycleTermRules(ctx context.Context, tb terms.Terminology, proj *store.Project, source, target model.LocaleID) []coreprofile.TermRule {
	declared := store.RecipeTermRulesOf(proj).For(string(target))
	projectID := ""
	if proj != nil {
		projectID = proj.ID
	}
	rules, err := TermRulesFromConcepts(ctx, tb, projectID, source, target)
	if err != nil {
		slog.WarnContext(ctx, "terms read failed; recycling without term rules",
			"project_id", projectID, "target", string(target), "error", err)
		return declared
	}
	return coreprofile.WithDeclaredTermRules(rules, declared)
}

// recycleBlocks runs the one framework recycle tool over the stored blocks and
// partitions them into content memory-filled vs. remainder, in the built-in
// `translate` flow's recycle→translate order.
//
// The pass reuses an entry approved for the same source (the plain,
// structural or generalized key) or for a cosmetic edit of it, and nothing
// else (recycleLookups). A block whose words changed goes to the drafter, and
// one whose links alone changed is filled with its own links
// (fwmemory.ReuseFor). A block counts as filled when the pass put a target on
// it (settled). A cosmetic match is reused whatever it scores.
//
// ledger is the stream's recorded bases, which decide which blocks are
// candidates at all: see decisionLedger.needsDraft. termRules are the rules the
// run's drafter is given (recycleTermRules). A match that breaks one is not
// filled, so its unit stays in the remainder and is drafted.
func recycleBlocks(ctx context.Context, tm memory.Store, storedBlocks []*venue.StoredBlock, sourceLocale, targetLocale model.LocaleID, ledger decisionLedger, termRules []coreprofile.TermRule) (recycleResult, error) {

	// A block whose target for this locale translates the source the project
	// holds now is neither recycled nor re-translated. It is done, so keep it out
	// of both buckets so we never re-pay or double-count it. A block whose
	// recorded basis names wording that has since been rewritten is candidate
	// work, and so is one with no target at all.
	var candidates []*venue.StoredBlock
	prior := map[string]heldTargets{}
	for _, sb := range storedBlocks {
		if sb == nil || sb.Block == nil {
			continue
		}
		if !ledger.needsDraft(sb, targetLocale) {
			continue
		}
		candidates = append(candidates, sb)
		// The pass runs over the block without its previous translation, so a
		// target it holds afterwards is one the pass put there.
		prior[sb.Block.ID] = takeTargets(sb.Block, targetLocale)
	}

	lookups, err := recycleLookups(ctx, tm, candidates, sourceLocale)
	if err != nil {
		return recycleResult{}, err
	}

	//nolint:contextcheck // the recycle tool threads its operation context through the tool VariantView, not this constructor
	memoryTool := leverage.NewTool(lookups, sourceLocale, targetLocale, termRules)

	parts := storedBlocksToParts(candidates)
	outParts, err := runToolOnParts(ctx, memoryTool, parts)
	if err != nil {
		return recycleResult{}, err
	}

	// A stale candidate the memory does not answer goes to the translator with
	// its previous translation back on it.
	units := make(map[string]*venue.StoredBlock, len(candidates))
	for _, sb := range candidates {
		units[sb.Block.ID] = sb
	}
	var res recycleResult
	for _, b := range partsToBlocks(outParts) {
		held := prior[b.ID]
		if ledger.settledBy(units[b.ID], b, held, targetLocale) {
			res.filled = append(res.filled, b)
		} else {
			res.remainder = append(res.remainder, b)
		}
		held.putBack(b)
	}
	res.memoryCount = len(res.filled)
	return res, nil
}

// heldTargets are the translations a block held in one locale, and the keys of
// those its document holds as well (model.Block.NativeEditions).
type heldTargets struct {
	editions map[model.EditionKey]model.Edition
	native   []model.EditionKey
}

// takeTargets takes the translations b holds in locale off it.
func takeTargets(b *model.Block, locale model.LocaleID) heldTargets {
	held := heldTargets{editions: map[model.EditionKey]model.Edition{}}
	auth := b.Authoritative(model.AuthorityPolicy{})
	for key, t := range b.EachEdition {
		if key.Locale == locale && key != auth {
			held.editions[key] = t
		}
	}
	for _, key := range b.NativeEditions() {
		if _, taken := held.editions[key]; taken {
			held.native = append(held.native, key)
		}
	}
	for key := range held.editions {
		b.RemoveEdition(key)
	}
	return held
}

// putBack puts each translation taken back on b that b holds no other for. A
// translation the document holds stays native where the pass filled it: the
// document has a place for it, and the pass gave it new content, as an edit
// does.
func (h heldTargets) putBack(b *model.Block) {
	for key, t := range h.editions {
		if _, ok := b.Edition(key); !ok {
			b.SetEdition(key, t)
		}
	}
	for _, key := range h.native {
		b.MarkNative(key)
	}
}

// settledBy reports whether the target the pass put on b, the block of sb,
// answers what the unit was owed. It does not when the pass put none there, or
// put the wording the block already held on a unit a reviewer turned down.
// The same wording on a unit whose source moved is an answer: the memory gives
// it for the source the unit holds now, and the ledger marks the unit drafted.
// A unit with no ledger record takes no such mark, so the translator answers
// it.
func (l decisionLedger) settledBy(sb *venue.StoredBlock, b *model.Block, held heldTargets, locale model.LocaleID) bool {
	key := model.Variant(locale)
	put, ok := b.TargetEdition(locale)
	if !ok || !model.RunsHaveContent(put.Runs) {
		return false
	}
	was, had := held.editions[key]
	if !had || !bytes.Equal(model.CanonicalRunsJSON(was.Runs), model.CanonicalRunsJSON(put.Runs)) {
		return true
	}
	d, ok := l.record(sb, key)
	return ok && d.ReviewState != venue.ReviewStateRejected
}

// recycleLookups is the content memory the recycle pass asks: the exact tiers
// and cosmetic matches only. The estimate and the run both come through
// recycleBlocks, so they ask the same questions and split the work the same
// way.
//
// The server's PostgreSQL memory reads the answers for every candidate block
// up front, a few queries in all. Any other memory is asked block by block,
// with its answers narrowed to the same two kinds (exactAndCosmetic).
func recycleLookups(ctx context.Context, tm memory.Store, candidates []*venue.StoredBlock, sourceLocale model.LocaleID) (memory.ContentMemory, error) {
	pg, ok := tm.(*bowrainmemory.PostgresStore)
	if !ok {
		return exactAndCosmetic{tm}, nil
	}
	rm := pg.NewRecycleMemory()
	blocks := make([]*model.Block, len(candidates))
	for i, sb := range candidates {
		blocks[i] = sb.Block
	}
	if err := rm.Prepare(ctx, blocks, sourceLocale); err != nil {
		return nil, err
	}
	return rm, nil
}

// exactAndCosmetic narrows a content memory's answers to exact-tier matches
// and cosmetic matches (an entry whose source has the query's words), ranked
// as the memory ranked them.
type exactAndCosmetic struct {
	memory.ContentMemory
}

func (m exactAndCosmetic) Lookup(ctx context.Context, source *model.Block, sourceLocale, targetLocale model.LocaleID, opts memory.LookupOptions) ([]memory.Match, error) {
	if source == nil {
		return nil, nil
	}
	src, _ := source.Edition(source.Authoritative(model.AuthorityPolicy{}))
	limit, opts := widen(opts)
	matches, err := m.ContentMemory.Lookup(ctx, source, sourceLocale, targetLocale, opts)
	return narrow(matches, model.FlattenRuns(src.Runs), model.RunsText(src.Runs), sourceLocale, targetLocale, limit), err
}

func (m exactAndCosmetic) LookupSegment(ctx context.Context, source *model.Block, segmentIdx int, sourceLocale, targetLocale model.LocaleID, opts memory.LookupOptions) ([]memory.Match, error) {
	if source == nil {
		return nil, nil
	}
	limit, opts := widen(opts)
	matches, err := m.ContentMemory.LookupSegment(ctx, source, segmentIdx, sourceLocale, targetLocale, opts)
	return narrow(matches, model.FlattenRuns(source.SourceSegmentRuns(segmentIdx)), model.RunsText(source.SourceSegmentRuns(segmentIdx)), sourceLocale, targetLocale, limit), err
}

func (m exactAndCosmetic) LookupText(ctx context.Context, source string, sourceLocale, targetLocale model.LocaleID, opts memory.LookupOptions) ([]memory.Match, error) {
	limit, opts := widen(opts)
	matches, err := m.ContentMemory.LookupText(ctx, source, sourceLocale, targetLocale, opts)
	return narrow(matches, source, source, sourceLocale, targetLocale, limit), err
}

// widen asks for every match, so narrowing keeps the best of the two kinds
// rather than whatever survives the caller's limit.
func widen(opts memory.LookupOptions) (int, memory.LookupOptions) {
	limit := memory.ApplyDefaults(opts).MaxResults
	opts.MaxResults = math.MaxInt32
	return limit, opts
}

// narrow keeps the exact and cosmetic matches whose target writes the
// source text's placeholders (bowrainmemory.SameTextPlaceholders).
func narrow(matches []memory.Match, text, placeholderText string, sourceLocale, targetLocale model.LocaleID, limit int) []memory.Match {
	key := edit.WordsKey(text)
	var out []memory.Match
	for _, m := range matches {
		if !bowrainmemory.SameTextPlaceholders(placeholderText, m.Entry.Variant(targetLocale)) {
			continue
		}
		if m.MatchType.IsExact() || (key != "" && edit.WordsKey(m.Entry.VariantText(sourceLocale)) == key) {
			out = append(out, m)
		}
	}
	return memory.LimitResults(out, limit)
}

// hasLocaleTarget reports whether the block carries a non-empty target for the
// locale (any variant tone/channel under that locale counts). A target whose
// only run is an inline code is one, as convergence.TargetState reads it.
func hasLocaleTarget(b *model.Block, locale model.LocaleID) bool {
	if b == nil {
		return false
	}
	auth := b.Authoritative(model.AuthorityPolicy{})
	for key, t := range b.EachEdition {
		if key.Locale != locale || key == auth {
			continue
		}
		if model.RunsHaveContent(t.Runs) {
			return true
		}
	}
	return false
}

// localeTargetRuns returns the target runs for a locale, or nil when the block
// has no target for it. The locale's own edition comes before its tone and
// channel variants.
func localeTargetRuns(b *model.Block, locale model.LocaleID) []model.Run {
	if b == nil {
		return nil
	}
	var variant []model.Run
	auth := b.Authoritative(model.AuthorityPolicy{})
	for key, t := range b.EachEdition {
		if key.Locale != locale || key == auth || len(t.Runs) == 0 {
			continue
		}
		if isLanguageEdition(key) {
			return t.Runs
		}
		if variant == nil {
			variant = t.Runs
		}
	}
	return variant
}

// isLanguageEdition reports whether key names a language's own edition, with
// no tone and no channel.
func isLanguageEdition(key model.EditionKey) bool {
	return key.Tone == "" && key.Channel == ""
}

// memoryEntryID derives a deterministic, content-addressed entry ID from the
// language pair and the flattened source/target text. Two ingests of the same
// translation therefore hit the same row (Add upserts by ID) and never
// duplicate, the "add idempotently, content-hash keyed" contract. A pair with
// links of its own has linkedEntryID, and one promoted before that ID was
// used stays under this one (promotedEntryID).
func memoryEntryID(sourceLocale, targetLocale model.LocaleID, sourceRuns, targetRuns []model.Run) string {
	sum := sha256.Sum256([]byte(partjoin.NUL(string(sourceLocale), string(targetLocale), model.RunsText(sourceRuns), model.RunsText(targetRuns))))
	return "tmseed-" + hex.EncodeToString(sum[:])[:32]
}

// linkedEntryID is the entry ID of a pair whose codes hold something, such as
// where a link leads: the words of memoryEntryID, and what the codes of both
// texts hold (edit.CodesKey). It is memoryEntryID for any other pair.
func linkedEntryID(sourceLocale, targetLocale model.LocaleID, sourceRuns, targetRuns []model.Run) string {
	source, target := edit.CodesKey(sourceRuns), edit.CodesKey(targetRuns)
	if source == "" && target == "" {
		return memoryEntryID(sourceLocale, targetLocale, sourceRuns, targetRuns)
	}
	sum := sha256.Sum256([]byte(partjoin.NUL(string(sourceLocale), string(targetLocale),
		model.RunsText(sourceRuns), model.RunsText(targetRuns), source, target)))
	return "tmseed-" + hex.EncodeToString(sum[:])[:32]
}

// resolveJobMemory returns the project content memory for a job's workspace via the deps'
// resolver, or nil when no resolver is configured or resolution fails (a content memory is
// optional; its absence degrades to AI-only, never an error).
func resolveJobMemory(deps *WorkerDeps, job *TranslationJob) memory.Store {
	if deps == nil || deps.MemoryResolver == nil {
		return nil
	}
	slug := job.WorkspaceSlug
	if slug == "" {
		slug = "_anon"
	}
	tm, err := deps.MemoryResolver.GetMemory(slug)
	if err != nil || tm == nil {
		return nil
	}
	return tm
}

// filterStoredByRemainder returns the subset of stored blocks whose IDs appear
// in the remainder set, preserving the original StoredBlock wrapper (with its
// store metadata) the AI translate loop expects.
func filterStoredByRemainder(stored []*venue.StoredBlock, remainder []*model.Block) []*venue.StoredBlock {
	keep := make(map[string]struct{}, len(remainder))
	for _, b := range remainder {
		if b != nil {
			keep[b.ID] = struct{}{}
		}
	}
	out := make([]*venue.StoredBlock, 0, len(remainder))
	for _, sb := range stored {
		if sb == nil || sb.Block == nil {
			continue
		}
		if _, ok := keep[sb.Block.ID]; ok {
			out = append(out, sb)
		}
	}
	return out
}
