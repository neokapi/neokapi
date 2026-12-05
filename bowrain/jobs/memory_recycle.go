package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"math"
	"strconv"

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

// defaultMemoryMinScore is the recycle lookup threshold used when a project does
// not set one, the framework's canonical fuzzy floor (0.7 → the recycle tool's
// default FuzzyThreshold of 70), so the platform and the CLI recycle at the same
// threshold. The lookup floor is not the fill bar: the tool fills only at or
// above its fill threshold (near-exact), so a fuzzy match below that surfaces as
// an alt-translation candidate, not a silent fill.
const defaultMemoryMinScore = 0.7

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
// else (recycleLookups). A block whose words changed goes to the drafter. A
// block counts as filled when the pass put a target on it. minScore is the
// recipe's content memory threshold, or defaultMemoryMinScore; a cosmetic
// match scoring below it is not reused.
//
// ledger is the stream's recorded bases, which decide which blocks are
// candidates at all: see decisionLedger.needsDraft. termRules are the rules the
// run's drafter is given (recycleTermRules). A match that breaks one is not
// filled, so its unit stays in the remainder and is drafted.
func recycleBlocks(ctx context.Context, tm memory.Store, storedBlocks []*venue.StoredBlock, sourceLocale, targetLocale model.LocaleID, minScore float64, ledger decisionLedger, termRules []coreprofile.TermRule) (recycleResult, error) {
	if minScore <= 0 {
		minScore = defaultMemoryMinScore
	}

	// A block whose target for this locale translates the source the project
	// holds now is neither recycled nor re-translated. It is done, so keep it out
	// of both buckets so we never re-pay or double-count it. A block whose
	// recorded basis names wording that has since been rewritten is candidate
	// work, and so is one with no target at all.
	var candidates []*venue.StoredBlock
	priorTarget := map[string]string{}
	for _, sb := range storedBlocks {
		if sb == nil || sb.Block == nil {
			continue
		}
		if !ledger.needsDraft(sb, targetLocale) {
			continue
		}
		candidates = append(candidates, sb)
		priorTarget[sb.Block.ID] = model.RunsText(localeTargetRuns(sb.Block, targetLocale))
	}

	lookups, err := recycleLookups(ctx, tm, candidates, sourceLocale)
	if err != nil {
		return recycleResult{}, err
	}

	//nolint:contextcheck // the recycle tool threads its operation context through the tool VariantView, not this constructor
	memoryTool := leverage.NewTool(lookups, sourceLocale, targetLocale, int(minScore*100), termRules)

	parts := storedBlocksToParts(candidates)
	outParts, err := runToolOnParts(ctx, memoryTool, parts)
	if err != nil {
		return recycleResult{}, err
	}

	// A candidate is filled when the pass PUT a target on it, which is the
	// wording it carries now differing from the wording it carried before. A
	// stale candidate arrives carrying its previous translation, so asking only
	// whether a target exists would count every one of them as recycled and send
	// none of them to the translator that has to redo them.
	var res recycleResult
	for _, b := range partsToBlocks(outParts) {
		text := model.RunsText(localeTargetRuns(b, targetLocale))
		if text != "" && text != priorTarget[b.ID] {
			res.filled = append(res.filled, b)
		} else {
			res.remainder = append(res.remainder, b)
		}
	}
	res.memoryCount = len(res.filled)
	return res, nil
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
// locale (any variant tone/channel under that locale counts).
func hasLocaleTarget(b *model.Block, locale model.LocaleID) bool {
	if b == nil {
		return false
	}
	auth := b.Authoritative(model.AuthorityPolicy{})
	for key, t := range b.EachEdition {
		if key.Locale != locale || key == auth {
			continue
		}
		if len(t.Runs) > 0 && model.RunsText(t.Runs) != "" {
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
// duplicate, the "add idempotently, content-hash keyed" contract.
func memoryEntryID(sourceLocale, targetLocale model.LocaleID, sourceRuns, targetRuns []model.Run) string {
	sum := sha256.Sum256([]byte(partjoin.NUL(string(sourceLocale), string(targetLocale), model.RunsText(sourceRuns), model.RunsText(targetRuns))))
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

// projectMemoryMinScore reads the recycle lookup threshold from the project's
// recipe config. Default is fuzzy at defaultMemoryMinScore (0.7), the same
// threshold the CLI recycle flow uses, so exact and non-ambiguous near-exact
// matches (0.99 tag-mismatch demotions) pre-fill and lower fuzzy matches surface
// as alt-translation candidates. An ambiguous exact is never filled, and no fill
// is committed that would drop an inline code the source carries, so the default
// cannot silently publish a bad target. An explicit `tm_fuzzy_threshold`
// property (0-100) overrides in either direction: 85 maps to a 0.85 minimum
// score, and 100 restores strict exact-only leverage. An unparsable or
// non-positive value falls back to the default.
func projectMemoryMinScore(proj *store.Project) float64 {
	if proj == nil || proj.Properties == nil {
		return defaultMemoryMinScore
	}
	raw := proj.Properties["tm_fuzzy_threshold"]
	if raw == "" {
		return defaultMemoryMinScore
	}
	pct, err := strconv.Atoi(raw)
	if err != nil || pct <= 0 {
		return defaultMemoryMinScore
	}
	if pct > 100 {
		pct = 100
	}
	return float64(pct) / 100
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
