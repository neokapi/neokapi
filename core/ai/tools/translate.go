package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/constraint"

	"github.com/neokapi/neokapi/core/ai/internal/promptcontract"
	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/tool"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// Compile-time assertion: this tool implements SessionTool.
var _ tool.SessionTool = (*AITranslateTool)(nil)

// AITranslateTool translates untranslated Blocks using an LLM provider.
type AITranslateTool struct {
	tool.BaseTool
	usageAccumulator
	provider     aiprovider.LLMProvider
	streaming    aiprovider.StreamingLLMProvider // nil when provider doesn't support streaming
	sourceLocale model.LocaleID
	targetLocale model.LocaleID
	// termRules is the terminology governing this run, kept whole so each call
	// can send the rules its own text could use. See termsFor.
	termRules []coreprofile.TermRule
	// termMap is every rule projected to term→replacement. It is what the
	// context fingerprint is computed over, deliberately the whole set, since
	// the fingerprint is a staleness detector and a rule added about words a
	// block does not contain should still re-check that block.
	termMap map[string]string
	dnt     []string // do-not-translate terms; masked before the model, restored after
	// keepSpans are the keep_span constraints of the voice profile, resolved
	// for the target language: the words of each span one picks are masked
	// like a do-not-translate term in that block and restored after.
	keepSpans   []coreprofile.Constraint
	voiceGuide  string // compact voice profile guidance injected into every prompt
	instruction string // caller-supplied directive injected into every prompt
	// feedback is the review feedback per unit key (tool.ReviewFeedbackKey):
	// earlier drafts a reviewer rejected, which a unit's next draft is told
	// about, and the units the loop no longer drafts.
	feedback tool.ReviewFeedback
	// grant reports a draft that still repeated a rejected one after the retry.
	grant tool.ReviewFeedbackGrant
	// learned holds the wording of a rejected draft the host no longer held,
	// recovered when a new draft came back equal to it (repeatsRejected), so
	// the retry can show the model what was rejected.
	learnedMu sync.Mutex
	learned   map[[2]string]string
	// profileID and profileVersion identify the context profile whose guidance
	// went into voiceGuide, stamped onto every target this tool produces. The
	// guidance itself is rendered once and the profile discarded, so these are
	// kept separately, without them the governing context is unrecoverable
	// after the profile is next edited.
	profileID      string
	profileVersion string
	// contextFP hashes the governing context as it actually reached the model
	// (the rendered voice guidance and the terminology), so a target can be told
	// stale against a context that has since moved. Narrower than configFP on
	// purpose: see tool.ContextFingerprint.
	contextFP string
	// stamp is the governing context with the fingerprints that a stored target
	// of an earlier version of kapi can have (coreprofile.Stamp.Governs).
	// contextFP is its ContextFP.
	stamp         coreprofile.Stamp
	skipMatched   bool
	batchSize     int
	maxBlocks     int
	shared        *SharedFile
	contextPolicy string
	contextWindow int
	document      *nearTexts // the blocks of AITranslateConfig.Document
	concurrency   int
	onProgress    func(aiprovider.ProgressEvent)
	// run is the progress and outcome a run counts. A tool and the tools it
	// drafts placed blocks with share one, so a run reports one count.
	run *translateRun
	// placements are the points a recipe selector places some of a file's
	// blocks at (coreprofile.PlacedAt). A block placed elsewhere is drafted by
	// a tool built for that point's governance (forBlock), from base.
	placements []coreprofile.Placement
	base       AITranslateConfig
	placedMu   sync.Mutex
	placed     map[string]*AITranslateTool
	// corpus answers what a block said before, gated on governance. Nil when the
	// run has no content memory, which is every ad-hoc translate.
	corpus corememory.Provider
	// point is where this run's content sits, so a block's history is read from
	// the place it belongs to rather than from wherever the corpus answers first.
	point string
	// constraints are the point's length and modality constraints; each
	// block's own facts are combined with them (limitOf).
	constraints constraint.Constraint
	// priorCache memoizes prior versions by file and block. See priorFor: one block
	// asks five times in a run, and every asker must get the same answer.
	priorMu    sync.Mutex
	priorCache map[string]*prompt.PriorVersion
	// configFP fingerprints the output-affecting config (provider, model, locales,
	// term rules, voice profile, prompt contract). The session overlay cache stores
	// it so a re-run with a changed model/prompt/voice re-translates instead of
	// serving the stale cached target. See tool.OverlayConfigFingerprint.
	configFP string
	// contract is the prompt contract this tool translates under
	// (prompt.TranslateContract).
	contract int
	// earlier are the other keys that a stored target made with this
	// configuration can have (configKeys). One that matches is served and
	// stamped with configFP (restampConfig).
	earlier []earlierKey
	// olderPrompt is what the tool does with a stored target made under an
	// older contract (tool.OlderPrompt). Empty keeps it.
	olderPrompt tool.OlderPrompt
}

// PromptContract is the prompt contract new tools translate under, and
// stamp on the AI translations they make (model.Origin.PromptContract). It
// is prompt.TranslateContract; toolstest.RaisePromptContract raises it in a
// test to stand for a later release.
func PromptContract() int { return promptcontract.Current() }

// translateRun is what one run of the tool counts, shared by the tools it
// drafts placed blocks with.
type translateRun struct {
	blockIndex  atomic.Int32
	totalBlocks atomic.Int32
	// reused counts the blocks this run served from the store instead of
	// sending to the provider. It is a fact about the run, not about the
	// content, so it lives here rather than on the target's provenance: the
	// translation was made by this engine whenever it was first made, and what
	// the run reports is that it cost nothing this time (#2356).
	reused atomic.Int64
	// unreadable is set when a reply for several texts was not JSON, so the run
	// warns about it once.
	unreadable atomic.Bool
	// failed holds the units whose reply failed draft validation after the
	// corrective retry (FailedDrafts).
	failedMu sync.Mutex
	failed   []FailedDraft
	// leftOut holds the units kapi sent nothing for (LeftOut).
	leftOut redaction.LeftOut
}

// LeftOut is the units kapi sent no request for, because the request still
// held a value a redaction rule withholds. Each names its unit by its place,
// and the unit stays owed.
func (t *AITranslateTool) LeftOut() []*redaction.HeldError { return t.run.leftOut.All() }

// FailedDrafts is the units whose reply failed draft validation after the
// corrective retry, and those whose block can't take the translation, with the
// reason. None of them was given a target by this run: a host reports them and
// leaves each unit owed.
func (t *AITranslateTool) FailedDrafts() []FailedDraft {
	t.run.failedMu.Lock()
	defer t.run.failedMu.Unlock()
	return append([]FailedDraft(nil), t.run.failed...)
}

// ReusedTargets is how many blocks this tool served from the block store rather
// than translating. The convergence run reads it to report the drafts it
// recycled beside the units it recycled from the content memory.
func (t *AITranslateTool) ReusedTargets() int { return int(t.run.reused.Load()) }

// forBlock returns the tool that drafts the block: this one for a block at
// the file's own point, and for a block a recipe selector places elsewhere a
// tool built for that point's governance (coreprofile.PlacedAt), shared by
// every block placed the same way and counting into this tool's run.
func (t *AITranslateTool) forBlock(b constraint.BlockRef) *AITranslateTool {
	if len(t.placements) == 0 {
		return t
	}
	own := coreprofile.Governance{Profile: t.base.Profile, TermRules: t.base.TermRules, Constraints: t.base.Constraints, Point: t.base.Point}
	g, key := coreprofile.PlacedAt(own, t.placements, b)
	if key == "" {
		return t
	}
	return t.placedTool(g, key)
}

// placedTool is the tool that drafts the blocks placed at the governance g,
// which key names (coreprofile.PlacedAt), built once and shared.
func (t *AITranslateTool) placedTool(g coreprofile.Governance, key string) *AITranslateTool {
	t.placedMu.Lock()
	defer t.placedMu.Unlock()
	if p, ok := t.placed[key]; ok {
		return p
	}
	cfg := t.base
	cfg.Profile, cfg.TermRules, cfg.Constraints, cfg.Point = g.Profile, g.TermRules, g.Constraints, g.Point
	cfg.KeepSpansFrom = g.KeepSpansFrom
	cfg.Placements = nil
	p := NewAITranslateTool(t.provider, cfg)
	p.run = t.run
	if t.placed == nil {
		t.placed = map[string]*AITranslateTool{}
	}
	t.placed[key] = p
	return p
}

// forView is forBlock for a block the tool holds through a view.
func (t *AITranslateTool) forView(v tool.BlockReader) *AITranslateTool {
	if len(t.placements) == 0 {
		return t
	}
	return t.forBlock(constraint.BlockRef{Key: v.Name(), Props: v.Properties()})
}

// ReusesStoredTarget implements tool.StoredTargetReuser: the stored target
// answers this block when it was made from the same source wording, under the
// configuration this tool would send now (provider, model, prompt, and the
// block's own reference material), and under the governing context in force. A
// changed model, prompt, voice profile or term rule moves the fingerprint, and an
// edited sentence moves the source stamp; either re-translates. A target made
// before the words of a language beneath, or what the voice sets for a language,
// applied is reused (coreprofile.Stamp.Governs).
//
// Every store lookup this tool makes goes through here, and so does the plan's,
// so the reuse question has one answer per block.
func (t *AITranslateTool) ReusesStoredTarget(ctx context.Context, b *model.Block, stored blockstore.TargetOverlay) bool {
	if p := t.forBlock(constraint.BlockOf(b)); p != t {
		return p.ReusesStoredTarget(ctx, b, stored)
	}
	return t.reuses(ctx, b, stored, t.olderPrompt != tool.OlderPromptRedraft)
}

// OlderPromptContract implements tool.OlderPromptReuser: the prompt contract a
// stored target was made under, when it is older than this tool's and the
// target would serve if it were kept.
func (t *AITranslateTool) OlderPromptContract(ctx context.Context, b *model.Block, stored blockstore.TargetOverlay) (int, bool) {
	if p := t.forBlock(constraint.BlockOf(b)); p != t {
		return p.OlderPromptContract(ctx, b, stored)
	}
	key, _, ok := t.madeUnder(stored.Config)
	if !ok || key.contract >= t.contract {
		return 0, false
	}
	return key.contract, t.reuses(ctx, b, stored, true)
}

// reuses is ReusesStoredTarget for this tool. keepOlder serves a target made
// under an older prompt contract.
func (t *AITranslateTool) reuses(ctx context.Context, b *model.Block, stored blockstore.TargetOverlay, keepOlder bool) bool {
	if b == nil || !cachesTarget(b) {
		return false
	}
	// A unit a person asked to have drafted again is answered afresh.
	// So is one whose stored target is a copy of the translation it replaces.
	if t.grant.Redrafts(ctx, b.UnitKey()) || t.grant.CopiedFromFile(ctx, b.UnitKey(), stored) {
		return false
	}
	fb := t.feedback.ForBlock(ctx, b.UnitKey())
	if fb.Held {
		// A unit rejected tool.MaxRejections times is drafted no more: it
		// keeps the draft it has, under whatever it was made, for a person.
		return stored.ReusableFor(b, t.targetLocale, stored.Config, stored.ContextFingerprint())
	}
	want := t.cacheFingerprint(ctx, b)
	if key, rest, ok := t.madeUnder(stored.Config); ok && (keepOlder || key.contract == t.contract) {
		stored.Config = t.configFP + rest
		if have, was := withoutDigest(rest); was && key.nearby {
			// The digest includes the blocks that were beside the block, so it
			// cannot be compared.
			if now, _ := withoutDigest(strings.TrimPrefix(want, t.configFP)); now == have {
				stored.Config = want
			}
		}
	}
	return t.stamp.Governs(stored.ContextFingerprint(), stored.VoiceLocale(), fb) &&
		stored.ReusableFor(b, t.targetLocale, want, stored.ContextFingerprint())
}

// earlierKey is a key that this tool's configuration had in another version of
// kapi, or with another setting that asks for the same translation.
type earlierKey struct {
	key string
	// contract is the prompt contract of a target with this key. The key over
	// the rendered prompt (prompt.Translate.RenderedFingerprint) is one of
	// contract 1.
	contract int
	// nearby marks the key of `context: neighbours`. It can be followed by a
	// digest that includes the blocks beside the block.
	nearby bool
	// now is the key that a target with this one is stamped with
	// (restampConfig): the current key, and for a target made under an earlier
	// reading of the voice, the key of that reading under the current contract.
	// What the voice sets for the language then never supersedes the target, as
	// the staleness gate judges it (coreprofile.Stamp.Governs).
	now string
}

// madeUnder reads a stored target's configuration as this tool's own under an
// earlier key. It returns that key and what follows it (the digest of the
// block's context, the stamp of a rewritten source). ok is false for the current
// key and for any other configuration.
func (t *AITranslateTool) madeUnder(config string) (key earlierKey, rest string, ok bool) {
	for _, k := range t.earlier {
		if rest, found := strings.CutPrefix(config, k.key); found && (rest == "" || rest[0] == ':') {
			return k, rest, true
		}
	}
	return earlierKey{}, "", false
}

// withoutDigest returns what follows a key in a stored configuration without the
// digest of the block's context, and whether it had one.
func withoutDigest(rest string) (string, bool) {
	if rest == "" || strings.HasPrefix(rest, blockstore.SentPrefix) {
		return rest, false
	}
	if i := strings.Index(rest[1:], ":"); i >= 0 {
		return rest[1+i:], true
	}
	return "", true
}

// restampConfig returns the current key for a stored target this tool keyed
// under an earlier one (madeUnder) and keeps. That is a target made under the
// current contract before it had a key of its own, one made without the term rules
// of a language beneath, or one made under an older contract. A later change of
// the configuration then supersedes that target as it does any other. The
// governing context in the target's provenance stays the one it was made under. ok
// is false for any other configuration, the current key included, so stamping twice
// changes nothing. It is false too for a digest that includes the blocks beside
// the block: only the block shows the current one (serveStored).
func (t *AITranslateTool) restampConfig(config string) (string, bool) {
	key, rest, ok := t.madeUnder(config)
	if !ok || (key.contract < t.contract && t.olderPrompt == tool.OlderPromptRedraft) {
		return "", false
	}
	if _, digest := withoutDigest(rest); digest && key.nearby {
		return "", false
	}
	if config == key.now+rest {
		return "", false
	}
	return key.now + rest, true
}

// restampStored stamps every stored target of the session's target language
// that this tool, or a tool it drafts a single placement with, keyed under an
// earlier key, with the current one. It runs once when the tool opens a session,
// so a stored target the run never reaches is stamped as well. A block placed at
// several points at once is stamped when the run serves it (serveStored). It
// returns how many it stamped.
func (t *AITranslateTool) restampStored(ctx context.Context, sess blockstore.Session) (int, error) {
	if !sess.Capabilities().RandomAccess {
		return 0, nil
	}
	tools := []*AITranslateTool{t}
	for i := range t.placements {
		tools = append(tools, t.placedTool(t.placements[i].Governance, strconv.Itoa(i)))
	}
	kind := blockstore.TargetOverlayKind(t.targetLocale)
	var restamped []blockstore.Overlay
	for o, err := range sess.ListOverlays(kind) {
		if err != nil {
			return 0, fmt.Errorf("translate: read stored targets: %w", err)
		}
		var stored blockstore.TargetOverlay
		if json.Unmarshal(o.Payload, &stored) != nil {
			continue
		}
		for _, tl := range tools {
			if config, ok := tl.restampConfig(stored.Config); ok {
				stored.Config = config
				payload, err := json.Marshal(stored)
				if err != nil {
					return 0, fmt.Errorf("translate: encode stored target: %w", err)
				}
				restamped = append(restamped, blockstore.Overlay{Kind: o.Kind, BlockHash: o.BlockHash, Payload: payload})
				break
			}
		}
	}
	for _, o := range restamped {
		if err := sess.PutOverlay(o); err != nil {
			if errors.Is(err, blockstore.ErrReadOnly) {
				return 0, nil
			}
			return 0, fmt.Errorf("translate: stamp stored target: %w", err)
		}
	}
	if n := len(restamped); n > 0 {
		slog.DebugContext(ctx, "stamped stored AI translations with the current key",
			"count", n, "contract", prompt.TranslateContract, "locale", string(t.targetLocale))
	}
	return len(restamped), nil
}

// serveStored puts a stored target on the block when this tool reuses it, and
// stamps it with the current key when it had an earlier one. It reports whether
// the block was served.
func (t *AITranslateTool) serveStored(ctx context.Context, sess blockstore.Session, o blockstore.Overlay, b *model.Block) bool {
	var cached blockstore.TargetOverlay
	if err := json.Unmarshal(o.Payload, &cached); err != nil || !t.ReusesStoredTarget(ctx, b, cached) {
		return false
	}
	if cached, _ = cached.For(b, t.targetLocale); t.applyStored(ctx, b, cached) != nil {
		return false
	}
	p := t.forBlock(constraint.BlockOf(b))
	config, ok := p.restampConfig(cached.Config)
	if key, _, earlier := p.madeUnder(cached.Config); earlier && key.nearby && !ok {
		config, ok = p.cacheFingerprint(ctx, b), true
	}
	if ok {
		cached.Config = config
		if payload, err := json.Marshal(cached); err == nil {
			if err := sess.PutOverlay(blockstore.Overlay{Kind: o.Kind, BlockHash: o.BlockHash, Payload: payload}); err != nil && !errors.Is(err, blockstore.ErrReadOnly) {
				slog.WarnContext(ctx, "stamp a stored AI translation with the current key", "error", err)
			}
		}
	}
	return true
}

// applyStored puts a stored target on the block and counts the reuse. The
// provenance is the AI producer's, because that is who made the translation;
// the status is the draft rung every producer stamps. A stored target the
// applier refuses is not served.
func (t *AITranslateTool) applyStored(ctx context.Context, block *model.Block, stored blockstore.TargetOverlay) error {
	if p := t.forBlock(constraint.BlockOf(block)); p != t {
		return p.applyStored(ctx, block, stored)
	}
	err := tool.WriteAs(ctx, block, t.ToolName, func(v tool.VariantView) error {
		if len(stored.Runs) > 0 {
			v.SetTargetRuns(t.targetLocale, stored.Runs)
		} else {
			v.SetTargetText(t.targetLocale, stored.TargetText())
		}
		t.carrySpanFacts(v)
		origin := t.stamp.Served(t.aiOrigin(ctx, block.UnitKey()), stored, t.feedback.ForBlock(ctx, block.UnitKey()))
		v.StampTargetProvenance(t.targetLocale, model.TargetStatusDraft, origin)
		return nil
	})
	if err != nil {
		return err
	}
	t.run.reused.Add(1)
	return nil
}

// leavesProducedAlone reports that this tool has nothing to do with a block an
// earlier step of the flow already translated. Under `skip_matched` the drafting
// step is the remainder of the pass, so a recycled unit carrying the project's
// own approved wording keeps it. Without it, a translation that a person approved
// or somebody made stays all the same (tool.ReviewFeedbackGrant.KeepsTranslation).
// The stored-target lookup asks first, because serving a stored draft over a
// recycled target would replace approved wording with an older machine answer and
// stamp it as one. A unit a person asked to have drafted again is drafted over
// whatever an earlier step gave it.
func (t *AITranslateTool) leavesProducedAlone(ctx context.Context, block *model.Block) bool {
	return block.HasTarget(t.targetLocale) && t.grant.KeepsTranslation(ctx, block.UnitKey(), t.skipMatched)
}

// storedTarget is the overlay this tool writes for a block it just translated:
// the runs (so inline markup round-trips), the source it answered and the
// configuration it answered under.
func (t *AITranslateTool) storedTarget(ctx context.Context, block *model.Block, target, configFP string) blockstore.TargetOverlay {
	if p := t.forBlock(constraint.BlockOf(block)); p != t {
		return p.storedTarget(ctx, block, target, configFP)
	}
	return blockstore.TargetOverlay{
		Runs:        block.TargetRuns(t.targetLocale),
		Text:        target,
		Status:      string(model.TargetStatusDraft),
		Provider:    string(t.provider.Name()),
		Config:      configFP,
		Source:      blockstore.BlockSourceStamp(block),
		SourceCodes: blockstore.BlockSourceCodes(block),
		Origin:      blockstore.OverlayOrigin(t.aiOrigin(ctx, block.UnitKey())),
		InPlaceOf:   t.grant.InPlaceOf(ctx, block.UnitKey()),
	}
}

// Default values for AITranslateConfig, used in both the schema tags
// (for UI display) and NewAITranslateTool (for runtime fallback).
const (
	// BatchingAuto lets kapi size each call from the model's output ceiling.
	BatchingAuto = "auto"
	// BatchingSingle translates one block per call: the most reliable and most
	// expensive setting, and what on-device models get regardless.
	BatchingSingle          = "single"
	DefaultBatchConcurrency = 1

	// ContextNone sends the block and nothing else, which leaves a bare "Save"
	// ambiguous between a verb and a noun.
	ContextNone = "none"
	// ContextKey sends the block's key or path and the developer's note.
	ContextKey = "key"
	// ContextNeighbours, the default, also sends the blocks beside the block as
	// reference material, with the translations they have. The model reads them
	// and does not translate them.
	ContextNeighbours = "neighbours"

	// DefaultContextWindow is how many blocks either side ContextNeighbours sends.
	DefaultContextWindow = 2

	// ReusePrior offers a block its own previously approved translation as
	// reference, when the corpus holds one and the rules it was approved under
	// still hold. The default.
	ReusePrior = "prior"
	// ReuseNone sends no reference. The block is translated as if it had no
	// history, which suits a run that re-translates deliberately
	// (a voice change the old wording should not anchor) or when it does not
	// want to pay for the lookup.
	ReuseNone = "none"
)

// AITranslateConfig holds configuration for the AI translate tool.
// Fields are exposed as CLI flags via schema tags and as flow config
// via json tags.
type AITranslateConfig struct {
	SourceLocale model.LocaleID `json:"source_locale,omitempty" schema:"-"`
	TargetLocale model.LocaleID `json:"target_locale,omitempty" schema:"-"`
	Provider     string         `json:"provider,omitempty"     schema:"title=AI Provider,description=AI provider,default=anthropic,group=provider"`
	APIKey       string         `json:"api_key,omitempty"       schema:"title=API Key,description=API key for the AI provider,group=provider"`
	// BaseURL is the endpoint the provider is called at, for a self-hosted or
	// proxied deployment. The host resolves it from the credential the key
	// came from and injects it here; a recipe cannot set it, which is why it
	// is off the form (see host/credentials.stripRecipeEndpoint).
	BaseURL string `json:"base_url,omitempty"      schema:"-"`
	Model   string `json:"model,omitempty"        schema:"title=Model,description=AI model name,group=provider"`
	// TermRules are the terminology constraints governing this translation: for
	// each, when the source says Term the target should say Replacement. The
	// same shape a voice profile's vocabulary uses, so one set of rules can be
	// rendered into the prompt here and checked by term-check afterwards.
	TermRules []coreprofile.TermRule `json:"term_rules,omitempty" schema:"-"`

	// Constraints are the length and modality constraints in force at the
	// point, injected by the flow's bindings. Each block's own format facts
	// are combined with them strictest-wins, and the result, resolved for the
	// target language, reaches the prompt as a limit the draft must fit. The
	// point's constraint also enters the governance stamp.
	Constraints constraint.Constraint `json:"constraints,omitzero" schema:"-"`
	// ReviewFeedback is each unit's earlier rejected drafts, keyed by unit key.
	// Only a host grants it (tool.TakeReviewFeedback); the prompt carries a
	// unit's rejections, and each draft is stamped with them
	// (tool.FeedbackFingerprint).
	ReviewFeedback tool.ReviewFeedbackGrant `json:"-" schema:"-"`
	// OlderPrompt is what the tool does with a stored translation made with an
	// older prompt contract (tool.OlderPrompt), handed by the host under
	// tool.OlderPromptKey. Empty keeps it.
	OlderPrompt tool.OlderPrompt `json:"-" schema:"-"`
	// Instruction is a directive applied while translating, rendered into the
	// prompt's Instruction section. It is the supported way to steer a
	// translation without replacing the prompt: "Informal register", "keep
	// product names in English". Also set programmatically, a reviewer's
	// re-translation guidance, or the findings a fix pass must resolve.
	//
	// It feeds aiConfigFingerprint, so changing it re-translates rather than
	// serving a cached target produced under different guidance.
	Instruction string `json:"instruction,omitempty" schema:"title=Instruction,description=Extra guidance for the model while translating (e.g. 'informal register; keep product names in English'),widget=textarea,group=prompt"`
	// Profile is an optional voice profile. When set, its guidance is
	// injected into the translation prompt so output is on-brand at generation
	// time. Not serializable via the schema/CLI; supplied programmatically or
	// via the .kapi voice binding.
	Profile *coreprofile.VoiceProfile `json:"-" schema:"-"`
	// Placements are the points a recipe selector places some of the file's
	// blocks at, each with the governance resolved there. A block placed at
	// one is drafted and stamped under that point's voice, terms and
	// constraints (coreprofile.PlacedAt). Supplied by the project bindings.
	Placements []coreprofile.Placement `json:"-" schema:"-"`
	// KeepSpansFrom are further voice profiles whose keep_span rules hold
	// beside Profile's, for a block at several points (coreprofile.PlacedAt).
	KeepSpansFrom []*coreprofile.VoiceProfile `json:"-" schema:"-"`

	// PriorVersions supplies what a block said before. When set, a block whose
	// source was edited carries its previously approved translation into the
	// prompt as reference, so the model produces the edit rather than a fresh
	// translation that happens to differ everywhere the last one was settled.
	//
	// Not serializable: it is a live handle on the content memory, supplied the
	// way Profile is. A run without one translates exactly as it did before.
	Memory corememory.Provider `json:"-" schema:"-"`

	// Point is where this run's content sits (product, channel, collection). A
	// block's history is read from its own point, so wording approved for one
	// surface does not steer another. Supplied by the project bindings.
	Point string `json:"point,omitempty" schema:"-"`

	// Reuse selects whether a block's previously approved translation is offered
	// to the model as reference.
	//
	// Its own setting rather than a value of Context, because the two govern
	// different things and `context:` already promises something else. Context
	// is about the material AROUND a block (its key, its neighbours) which is
	// free, comes from the document in hand, and cannot fail. A prior version is
	// the block's OWN history: it costs a corpus read, it is gated on
	// governance, and it is available on paths where neighbours are not. A user
	// setting `context: none` to make a run cheap should not have to discover
	// that it still reads the corpus.
	Reuse string `json:"reuse,omitempty" schema:"title=Reuse Prior Translation,description=Offer a block's previously approved translation to the model as reference,enum=prior|none,default=prior,group=prompt"`

	// DNT are do-not-translate terms (product names, trademarks, code
	// identifiers) that must survive VERBATIM into the target, the enforced
	// counterpart of the advisory TermRules. Where a term rule only asks the
	// model to prefer a rendering, DNT LOCKS the span. Each occurrence in the
	// source is masked with a sentinel placeholder before the model sees it and
	// restored to the exact original after. The term cannot be translated,
	// transliterated, or dropped, whatever the model returns. Sourced from
	// the recipe, a checkset, or terms do-not-translate/forbidden terms.
	//
	// Masking a span is only safe per block (the sentinel must survive a single
	// generation), so a tool configured with DNT terms translates one block per
	// call regardless of the batching setting, correctness over throughput for
	// the (usually small) set of protected terms.
	DNT []string `json:"dnt,omitempty" schema:"-"`

	SkipMatched bool `json:"skip_matched,omitempty"  schema:"title=Skip Matched,description=Skip blocks that already have a target translation"`

	// Batching selects how many blocks share one LLM call.
	//
	// Deliberately not a number. The right block count depends on the model's
	// output ceiling, on how long this project's segments happen to be, and on a
	// quality-vs-batch-size curve nobody has published, none of which a user is
	// in a position to know. The old "Batch Size: 100" field asked them to guess,
	// and a wrong guess truncated the model's reply and failed the run.
	//
	// So the meaningful choice is the one offered here: let kapi size the batch
	// from what the model can emit, or translate one block per call when
	// reliability matters more than cost.
	Batching string `json:"batching,omitempty" schema:"title=Batching,description=How many blocks share one LLM call,enum=auto|single,default=auto,group=provider"`

	// Context is what kapi tells the model about a block besides the block.
	//
	// `key` sends the block's key or path (`app.settings.title`), which is the
	// cheapest disambiguation there is, a bare "Save" is a coin flip between a
	// verb and a noun, and in German between two different words. The developer's
	// note (model.DeveloperNotes) goes with it.
	//
	// `neighbours`, the default, adds the blocks beside the block, with the
	// translations they have, as reference material the model must read and not
	// translate. An edit of one block does not cause new drafts of the blocks beside
	// it, so the setting is no part of the key of a stored translation.
	Context string `json:"context,omitempty" schema:"title=Context,description=What the model receives about a block besides its text. neighbours sends its key and the developer's note and the blocks before and after it with their translations. key sends the key and the note alone,enum=none|key|neighbours,default=neighbours,group=prompt"`

	// ContextWindow is how many blocks on each side to send when Context is
	// `neighbours`.
	ContextWindow int `json:"context_window,omitempty" schema:"title=Context Window,description=How many blocks before and after a block the model receives as reference (with context: neighbours),default=2,min=1,max=10,group=prompt,showIf=context=neighbours"`

	// Document is the blocks of the document, in its order, for a caller that
	// gives the tool only some of them. A request with `context: neighbours` then
	// shows the blocks beside each of its own from here. Without it, a request
	// shows the blocks that the tool is given. A tool with a document runs one
	// Process at a time, and shows the translations of each to the next.
	Document []DocumentBlock `json:"-" schema:"-"`

	// BatchSize pins an exact block count, bypassing the packer. Not a form
	// field: it exists for a recipe that must reproduce a historical run, and for
	// the eval harness sweeping N to measure the quality curve we currently have
	// to take on faith.
	BatchSize int `json:"batch_size,omitempty" schema:"-"`

	// MaxBlocks is the most blocks of a request for a caller that sets it, such as
	// one that gives the tool a number of blocks at a time. A request with long
	// blocks has fewer, as many as the model can reply to. Without it the most is
	// MaxBlocksPerCall.
	MaxBlocks int `json:"-" schema:"-"`

	// Shared lets the tool put its blocks in one request with those of other files
	// that are translated at the same time (SharedRequests).
	Shared *SharedFile `json:"-" schema:"-"`

	BatchConcurrency int `json:"batch_concurrency,omitempty" schema:"title=Batch Concurrency,description=Number of concurrent batch calls (0 or 1 = sequential),default=1,min=1"`

	// OnProgress is called for each block during translation. It receives
	// live thinking summaries when the provider supports streaming.
	OnProgress func(aiprovider.ProgressEvent) `json:"-"`
}

// injectProviderOptions sets the Provider field's options from the canonical
// provider registry, replacing any hardcoded enum values.
func injectProviderOptions(s *schema.ComponentSchema) {
	if s == nil || s.Properties == nil {
		return
	}
	if prop, ok := s.Properties["provider"]; ok {
		var options []schema.OptionItem
		for _, p := range aiprovider.Providers() {
			options = append(options, schema.OptionItem{
				Value: p.Name,
				Label: p.Label,
			})
		}
		prop.Options = options
		s.Properties["provider"] = prop
	}
}

// ProviderFromConfig creates an LLM provider from a provider name and config.
// The provider name is looked up in the global provider registry, which
// built-in providers populate at init time and plugins can extend.
func ProviderFromConfig(name string, cfg aiprovider.Config) (aiprovider.LLMProvider, error) {
	if name == "" {
		name = string(aiprovider.Anthropic)
	}
	return aiprovider.NewProvider(aiprovider.ProviderID(name), cfg)
}

// NewAITranslateFromConfig creates an AI translate tool from a config map.
// Used by the schema-driven CLI path and the flow engine.
//
// The config map may contain an "onProgress" key with a func(ProgressEvent)
// value for live progress reporting. This is extracted before JSON round-trip
// since functions aren't JSON-serializable.
func NewAITranslateFromConfig(config map[string]any, targetLang string) (tool.Tool, error) {
	// Extract non-serializable fields before JSON round-trip.
	injected := TakeInjected(config)
	// A step whose provider has no key is still built (the registry defers
	// the failure for a tool that DefersCredentials): its provider returns
	// the failure on the first call, so a step the content memory answered
	// completely needs no key.
	deferredErr, _ := config[registry.DeferredCredentialErrorKey].(error)
	delete(config, registry.DeferredCredentialErrorKey)
	var onProgress func(aiprovider.ProgressEvent)
	if fn, ok := config["onProgress"].(func(aiprovider.ProgressEvent)); ok {
		onProgress = fn
		delete(config, "onProgress")
	}
	var profile *coreprofile.VoiceProfile
	if pf, ok := config["profile"].(*coreprofile.VoiceProfile); ok {
		profile = pf
		delete(config, "profile")
	}
	var corpus corememory.Provider
	if c, ok := config[corememory.ConfigKey].(corememory.Provider); ok {
		corpus = c
		delete(config, corememory.ConfigKey)
	}
	placements, _ := config[coreprofile.PlacementsConfigKey].([]coreprofile.Placement)
	delete(config, coreprofile.PlacementsConfigKey)

	feedback, err := tool.TakeReviewFeedback(config)
	if err != nil {
		return nil, fmt.Errorf("translate config: %w", err)
	}
	olderPrompt, _ := config[tool.OlderPromptKey].(tool.OlderPrompt)
	delete(config, tool.OlderPromptKey)
	termRules := coreprofile.TypedTermRules(config)

	var cfg AITranslateConfig
	if err := schema.ApplyConfig(config, &cfg); err != nil {
		return nil, fmt.Errorf("translate config: %w", err)
	}
	cfg.ReviewFeedback = feedback
	cfg.OlderPrompt = olderPrompt
	cfg.OnProgress = onProgress
	cfg.Profile = profile
	cfg.Memory = corpus
	cfg.Placements = placements
	if termRules != nil {
		cfg.TermRules = termRules
	}

	if targetLang != "" {
		cfg.TargetLocale = model.LocaleID(targetLang)
	}

	if deferredErr != nil {
		name := cfg.Provider
		if name == "" {
			name = string(aiprovider.Anthropic)
		}
		return NewAITranslateTool(aiprovider.Unavailable(aiprovider.ProviderID(name), deferredErr), cfg), nil
	}
	p, err := providerFor(injected, cfg.Provider, aiprovider.Config{APIKey: cfg.APIKey, BaseURL: cfg.BaseURL, Model: cfg.Model})
	if err != nil {
		return nil, err
	}

	return NewAITranslateTool(p, cfg), nil
}

// NewAITranslateTool creates a new AI translation tool.
func NewAITranslateTool(p aiprovider.LLMProvider, cfg AITranslateConfig) *AITranslateTool {
	p = aiprovider.Redacting(p)
	t := &AITranslateTool{
		provider:     p,
		sourceLocale: cfg.SourceLocale,
		targetLocale: cfg.TargetLocale,
		termRules:    cfg.TermRules,
		termMap:      coreprofile.TermRuleMap(cfg.TermRules),
		dnt:          sanitizeDNT(cfg.DNT),
		keepSpans:    coreprofile.Governance{Profile: cfg.Profile, KeepSpansFrom: cfg.KeepSpansFrom}.KeepSpans(string(cfg.TargetLocale)),
		voiceGuide:   renderVoiceGuide(cfg.Profile),
		instruction:  cfg.Instruction,
		feedback:     cfg.ReviewFeedback.Units,
		grant:        cfg.ReviewFeedback,
		skipMatched:  cfg.SkipMatched,
		batchSize:    cfg.BatchSize,
		maxBlocks:    cfg.MaxBlocks,
		shared:       cfg.Shared,
		concurrency:  cfg.BatchConcurrency,
		onProgress:   cfg.OnProgress,

		corpus:      cfg.Memory,
		point:       cfg.Point,
		constraints: cfg.Constraints,

		run:        &translateRun{},
		placements: cfg.Placements,
		base:       cfg,
	}
	t.base.Document = nil // the tool keeps the blocks alone (givenTexts)
	t.stamp = coreprofile.StampOf(coreprofile.Governance{Profile: cfg.Profile, TermRules: cfg.TermRules,
		Constraints: cfg.Constraints, KeepSpansFrom: cfg.KeepSpansFrom}, string(cfg.TargetLocale))
	t.profileID, t.profileVersion, t.contextFP = t.stamp.ProfileID, t.stamp.ProfileVersion, t.stamp.ContextFP
	if sp, ok := p.(aiprovider.StreamingLLMProvider); ok {
		t.streaming = sp
	}
	t.contextPolicy = cfg.Context
	if t.contextPolicy == "" {
		t.contextPolicy = ContextNeighbours
	}
	t.contextWindow = cfg.ContextWindow
	if t.contextWindow < 1 {
		t.contextWindow = DefaultContextWindow
	}
	if t.contextPolicy == ContextNeighbours {
		t.document = t.givenTexts(cfg.Document)
	}
	if cfg.Reuse == ReuseNone {
		// Dropped here rather than checked at each call site: a reference that
		// is never fetched cannot be sent, cannot enter a cache key, and cannot
		// cost a corpus read. One place to turn it off is one place to be wrong.
		t.corpus = nil
	}

	// Batching intent → packing behaviour. batchSize 0 means "let the packer
	// decide"; an explicit BatchSize pin overrides both.
	if cfg.BatchSize < 1 {
		switch cfg.Batching {
		case BatchingSingle:
			t.batchSize = 1
		default: // BatchingAuto, and the zero value
			t.batchSize = 0
		}
	}
	// On-device models translate far better per-block than batched into one giant
	// structured-JSON generation: a small local model tends to ignore the "return
	// JSON" instruction and emit plain numbered text (the cause of the
	// "unmarshal response" failures), and a 100-block prompt is a very long, slow
	// generation with no intermediate feedback. Force per-block for local
	// providers unless the user deliberately chose a smaller batch. (The schema
	// default of 100 is already applied by here, so this overrides it rather than
	// keying off batchSize < 1.)
	if cfg.BatchSize < 1 && aiprovider.IsLocalProvider(aiprovider.ProviderID(cfg.Provider)) {
		t.batchSize = 1
	}
	// Do-not-translate enforcement masks each protected span with a sentinel
	// that must survive one generation intact, so a tool with DNT terms
	// translates one block per call: a batch packs many sources into one
	// structured-JSON generation where a per-span sentinel cannot be tracked.
	// A keep_span rule masks words per block the same way.
	if len(t.dnt) > 0 || len(t.keepSpans) > 0 {
		t.batchSize = 1
		t.concurrency = 1
	}
	if t.concurrency < 1 {
		t.concurrency = DefaultBatchConcurrency
	}
	t.ToolName = "translate"
	t.ToolDescription = "Translates Blocks using AI/LLM"
	t.contract = promptcontract.Current()
	t.olderPrompt = cfg.OlderPrompt
	t.configFP, t.earlier = configKeys(cfg, t.contract, t.keepSpans, t.stamp.OwnFP != t.stamp.ContextFP)
	// Translate: writes the target locale; source stays read-only. The batched
	// and session paths (Process overrides) reuse translate() via NewVariantView.
	t.Produce = t.translate
	return t
}

// renderVoiceGuide is the voice section of the translate prompt. A test
// rewords it to show that the reuse key does not read it.
var renderVoiceGuide = coreprofile.RenderVoiceGuideCompact

// configKeys returns the key that a tool with this configuration stores its
// translations under, and the other keys that a stored translation of the same
// configuration can have:
//
//   - the key over the rendered prompt text
//     (prompt.Translate.RenderedFingerprint), which a target made under prompt
//     contract 1 can have, and the key of each contract before the current one;
//   - the same keys with `context: neighbours` in them, from kapi 1.5 or an
//     earlier version. The blocks beside a block are not part of a key now, so
//     `neighbours` has the key of `context: key`;
//   - all of these over the term rules of the two languages themselves
//     (coreprofile.OwnTermRules), when a language beneath adds rules (beneath).
//     Such a target was made without the words of that language, and they do not
//     supersede it;
//   - all of these over the voice as earlier versions of kapi resolved it for the
//     target language (coreprofile.VoiceProfile.EarlierReadings), where that
//     differs.
func configKeys(cfg AITranslateConfig, contract int, keepSpans []coreprofile.Constraint, beneath bool) (current string, earlier []earlierKey) {
	// The keys read the voice through VoiceKey, not the prompt's wording of it
	// (renderVoiceGuide), so a rewording of the voice section keeps every key.
	voiceKey := coreprofile.VoiceKey(cfg.Profile)
	termRules := cfg.TermRules
	key := func(contextKey string, promptFP func(prompt.Translate) string) string {
		fp := aiConfigFingerprint(cfg, voiceKey, contextKey, promptFP)
		if len(cfg.KeepSpansFrom) > 0 {
			// Another voice's keep_span rules shape the draft as well, so a cached
			// draft made without them must not be served.
			if spans, err := json.Marshal(keepSpans); err == nil {
				return tool.OverlayConfigFingerprint(fp, string(spans))
			}
		}
		return fp
	}
	at := func(contract int) func(prompt.Translate) string {
		return func(p prompt.Translate) string { return p.FingerprintAt(contract) }
	}
	policies := []string{ContextKey, ContextNeighbours}
	if cfg.Context == ContextNone {
		policies = []string{ContextNone}
	}
	current = key(policies[0], at(contract))
	add := func(now string) {
		for _, policy := range policies {
			nearby := policy == ContextNeighbours
			earlier = append(earlier, earlierKey{key: key(policy, prompt.Translate.RenderedFingerprint), contract: 1, nearby: nearby, now: now})
			for c := 1; c <= contract; c++ {
				if k := key(policy, at(c)); k != current {
					earlier = append(earlier, earlierKey{key: k, contract: c, nearby: nearby, now: now})
				}
			}
		}
	}
	addAll := func(now string) {
		add(now)
		if beneath {
			cfg.TermRules = coreprofile.OwnTermRules(termRules)
			add(now)
			cfg.TermRules = termRules
		}
	}
	addAll(current)
	for _, voice := range cfg.Profile.EarlierReadings() {
		if k := coreprofile.VoiceKey(voice); k != coreprofile.VoiceKey(cfg.Profile) {
			voiceKey = k
			addAll(key(policies[0], at(contract)))
		}
	}
	return current, earlier
}

// aiConfigFingerprint hashes the AI translate settings that change a block's
// output, so the session overlay cache reuses a cached target only when they are
// unchanged. The API key, batch sizing, and progress callback do not shape the
// result and are excluded.
//
// Everything prompt-shaped (the prompt contract, the instruction, the voice
// profile as coreprofile.VoiceKey renders it, the term rules, the locales)
// enters through promptFP, which
// is the prompt builder's Fingerprint (the contract key) or its
// RenderedFingerprint (the key a stored target made under prompt contract 1
// carries). contextKey is what stands for the context policy (configKeys). What
// one block has besides is accounted for by the digest on the cache entry.
func aiConfigFingerprint(cfg AITranslateConfig, voiceKey, contextKey string, promptFP func(prompt.Translate) string) string {
	p := prompt.Translate{
		SourceLocale:   cfg.SourceLocale,
		TargetLocale:   cfg.TargetLocale,
		Instruction:    cfg.Instruction,
		VoiceGuide:     voiceKey,
		PreferredTerms: coreprofile.TermRuleMap(cfg.TermRules),
		DoNotTranslate: coreprofile.DoNotTranslateTerms(cfg.TermRules),
	}
	// The reuse setting changes every prompt that had a reference to carry, so a
	// target cached under one setting must not be served under the other. The
	// per-block reference itself is accounted for by the block's context digest;
	// this is the switch, which is run-wide.
	reuse := cfg.Reuse
	if reuse == "" {
		reuse = ReusePrior
	}
	return tool.OverlayConfigFingerprint(
		"ai",
		cfg.Provider,
		cfg.Model,
		promptFP(p),
		contextKey,
		reuse,
	)
}

// Process translates the blocks of the stream. It sends each text in a request
// of its own when the tool is set to do so (oneByOne), and several to a request
// otherwise (processGroups).
func (t *AITranslateTool) Process(ctx context.Context, in <-chan *model.Part, out chan<- *model.Part) error {
	if t.oneByOne() {
		return t.BaseTool.Process(ctx, in, out)
	}
	return t.processGroups(ctx, nil, in, out)
}

// oneByOne reports whether Process sends each text in a request of its own as
// it arrives. With neighbour context a block waits for the blocks after it, so
// processGroups sends it, in a request of its own too.
func (t *AITranslateTool) oneByOne() bool {
	return t.batchSize == 1 && t.concurrency <= 1 && t.contextPolicy != ContextNeighbours
}

// SessionProcess is Process with the `targets/<locale>` overlays of the
// session. A block with a stored translation that still answers is served from
// there and makes no request, so a re-run costs only what changed. Each new
// translation is stored as soon as it is made.
func (t *AITranslateTool) SessionProcess(
	ctx context.Context,
	sess blockstore.Session,
	in <-chan *model.Part,
	out chan<- *model.Part,
) error {
	if _, err := t.restampStored(ctx, sess); err != nil {
		return err
	}
	stored := storedTargetsOf(sess, t.targetLocale)
	if !t.oneByOne() {
		return t.processGroups(ctx, stored, in, out)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-in:
			if !ok {
				return nil
			}
			if err := t.sessionHandleBlock(ctx, stored, part); err != nil {
				return err
			}
			select {
			case out <- part:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

// sessionHandleBlock translates one block, or serves the translation the
// session has for it. Any other part passes through.
func (t *AITranslateTool) sessionHandleBlock(ctx context.Context, stored *storedTargets, part *model.Part) error {
	block, ok := part.Resource.(*model.Block)
	if !ok || block == nil || !block.Translatable || t.limitOf(block).Untranslated {
		return nil
	}
	if stored.serve(ctx, t, block) {
		return nil
	}
	cacheFP := stored.fingerprint(ctx, t, block)
	if left, err := t.translateAs(ctx, block); err != nil || left {
		return err
	}
	return stored.keep(ctx, t, block, cacheFP)
}

// cachesTarget reports whether the session's target cache may serve or keep
// the translation of block. A block a redact step read may not: its target
// holds tokens until unredact restores them, a token for a value met only
// beside the block is restored from the in-memory entry the request filled,
// and a served target makes no request to fill it.
func cachesTarget(block *model.Block) bool {
	return redaction.EntryOf(block) == nil
}

// ---------------------------------------------------------------------------
// Single-block processing (existing behavior)
// ---------------------------------------------------------------------------

// translate writes the AI target for one block. Source is read-only (the
// VariantView exposes no source setter). Dispatched directly for the
// block-by-block path; the batched and session paths call translateAs.
func (t *AITranslateTool) translate(v tool.VariantView) error {
	_, err := t.draftFor(v)
	return err
}

// translateAs is translate for a block that no dispatcher hands over. It
// reports whether the block is left without the draft it needs (leave): its
// target is then the earlier one, which must not be stored as the new draft.
func (t *AITranslateTool) translateAs(ctx context.Context, b *model.Block) (left bool, err error) {
	d := drafting{t: t}
	err = tool.WriteAs(ctx, b, t.ToolName, d.draft)
	return d.left, err
}

// drafting is one call of draftFor, and what it reported.
type drafting struct {
	t    *AITranslateTool
	left bool
}

func (d *drafting) draft(v tool.VariantView) (err error) {
	d.left, err = d.t.draftFor(v)
	return err
}

// draftFor writes the target of a block that needs one, and reports whether it
// left the block without it.
func (t *AITranslateTool) draftFor(v tool.VariantView) (left bool, err error) {
	if p := t.forView(v); p != t {
		return p.draftFor(v)
	}
	// A context file's `translate: false` keeps the text as written.
	if !v.Translatable() || t.limitOfView(v).Untranslated {
		return false, nil
	}

	// Translate-after hold: a block whose source is below the active
	// translate_after level carries the hold marker set by the leading
	// translate-after stage.
	// Do not translate it, its source is un-settled; it holds until settled or
	// the gate is lowered. The gate is off (or the source cleared) when the
	// marker is absent, so this is a no-op for the ungated path.
	if v.Property(model.PropSourceHeld) == "1" {
		return false, nil
	}

	// While a person's re-draft of one unit is in force, every other unit
	// keeps what it holds and costs no provider call.
	if t.grant.LeavesUndrafted(v.Context(), v.UnitKey()) {
		return false, nil
	}
	redraft := t.grant.Redrafts(v.Context(), v.UnitKey())

	// A unit a reviewer rejected tool.MaxRejections times is not drafted
	// again: a person writes it, or asks for it to be drafted again.
	if !redraft && t.feedback.ForBlock(v.Context(), v.UnitKey()).Held {
		return false, nil
	}

	if v.HasTarget(t.targetLocale) && t.grant.KeepsTranslation(v.Context(), v.UnitKey(), t.skipMatched) {
		return false, nil
	}

	sourceText := v.SourceText()
	// A block that holds nothing but a withheld value is still translated: its
	// placeholder goes to the model and comes back in place.
	if NothingToDraft(v.SourceRuns()) {
		return false, nil
	}

	t.run.blockIndex.Add(1)
	// Signal the block is starting, so the progress line advances when a (slow,
	// on-device) generation begins rather than only when it finishes.
	t.emitProgress(false, "")

	// If the source has inline codes, route through the
	// placeholder-preserving LLM path so the model can keep them
	// intact.
	sourceRuns, keep := t.maskFor(v)
	if len(keep.spans) > 0 {
		sourceText = model.RunsText(sourceRuns)
	}
	if model.HasStructuredRuns(sourceRuns) {
		return t.leave(v.Context(), v, t.carried(v, t.translateStructured(v, sourceRuns, keep)))
	}
	if needsCodedRoute(sourceRuns) {
		return t.leave(v.Context(), v, t.carried(v, t.translateWithInlineCodes(v, sourceRuns, keep)))
	}

	text, resp, err := t.translatePlain(v, sourceText, keep)
	if err != nil {
		return t.leave(v.Context(), v, err)
	}
	v.SetTargetText(t.targetLocale, text)
	if err := written(v); err != nil {
		return t.leave(v.Context(), v, err)
	}
	t.carrySpanFacts(v)
	t.annotateTranslation(v.Context(), v, resp)

	t.emitProgress(true, "")
	return false, nil
}

// written returns the rejection of the translation just set, as a failed draft.
// The block can't take the translation, for example because one of its codes is
// not the one the block has. Another request would get the same result, and the
// other blocks of the run don't depend on it. An error that is not about the
// content stays on the view, and the run fails with it.
func written(v tool.VariantView) error {
	refused, ok := errors.AsType[*change.Error](tool.Refusal(v))
	if !ok {
		return nil
	}
	_ = tool.TakeRefusal(v)
	return fmt.Errorf("%w: %w", errDraftInvalid, &draftRejection{reason: "the block can't take the translation: " + refused.Message})
}

// translatePlain translates text with no inline codes for the block v.
func (t *AITranslateTool) translatePlain(v tool.VariantView, sourceText string, keep blockMask) (string, *aiprovider.TranslateResponse, error) {
	// Do-not-translate enforcement: mask each protected span before the model
	// sees it and restore it verbatim after, so a DNT term cannot be translated
	// or dropped (epic 019, item 4). No-op when no DNT terms are configured.
	maskedSource, restore := keep.mask(sourceText)
	original := keep.original(sourceText)

	ctx := aiprovider.WithMaxOutputTokens(v.Context(), blockOutputBudget(maskedSource))
	req := aiprovider.TranslateRequest{
		Source:         maskedSource,
		SourceLanguage: t.sourceLocale,
		TargetLocale:   t.targetLocale,
		PreferredTerms: t.termsFor(maskedSource),
		DoNotTranslate: t.keptVerbatimFor(maskedSource),
		VoiceGuide:     t.voiceGuide,
		Instruction:    t.instruction,
		BlockContext:   t.contextFor(ctx, viewKey(v), viewNote(v), v.UnitKey(), v.ChainKey(), t.limitOfView(v)),
	}
	valid := func(resp *aiprovider.TranslateResponse) error {
		return validateDraft(t.targetLocale, original, restore(resp.Translation), nil, nil, model.ModelCodes{})
	}
	resp, err := t.draft(ctx, req, valid)
	if err != nil {
		return "", nil, err
	}
	// A draft equal to one a reviewer rejected is asked for once more, with
	// that wording now shown as rejected.
	if t.repeatsRejected(ctx, v.UnitKey(), []model.Run{model.TextR(restore(resp.Translation))}) {
		req.BlockContext = t.contextFor(ctx, viewKey(v), viewNote(v), v.UnitKey(), v.ChainKey(), t.limitOfView(v))
		again, rerr := t.draft(ctx, req, valid)
		if rerr != nil {
			return "", nil, rerr
		}
		resp = again
		if t.repeatsRejected(ctx, v.UnitKey(), []model.Run{model.TextR(restore(resp.Translation))}) {
			return "", nil, errRepeatsRejected
		}
	}
	return restore(resp.Translation), resp, nil
}

// translateStructured translates a block whose source holds plurals or
// selects one sequence at a time (tool.TranslateStructures): the text around
// each structure, then each branch, each through the path a block of that
// content takes. Every branch is translated and the target keeps the
// source's structures, where translating the whole source as text would keep
// one branch.
func (t *AITranslateTool) translateStructured(v tool.VariantView, sourceRuns []model.Run, keep blockMask) error {
	runs, err := tool.TranslateStructures(sourceRuns, func(seq []model.Run) ([]model.Run, error) {
		if needsCodedRoute(seq) {
			out, _, err := t.translateCoded(v.Context(), seq, t.contextFor(v.Context(), viewKey(v), viewNote(v), v.UnitKey(), v.ChainKey(), t.limitOfView(v)), keep)
			return out, err
		}
		text, _, err := t.translatePlain(v, model.RunsText(seq), keep)
		if err != nil {
			return nil, err
		}
		return []model.Run{model.TextR(text)}, nil
	})
	if err != nil {
		return err
	}
	v.SetTargetRuns(t.targetLocale, keep.restoreRuns(runs))
	if err := written(v); err != nil {
		return err
	}
	v.StampTargetProvenance(t.targetLocale, model.TargetStatusDraft, t.aiOrigin(v.Context(), v.UnitKey()))
	t.emitProgress(true, "")
	return nil
}

// translateBlock translates text using streaming when available (for live
// thinking progress), falling back to the standard Translate method.
//
// A reply cut off at the model's output cap is refused here rather than returned:
// a fragment of a translation is indistinguishable from a translation once it is
// committed as the target, and every caller of this function commits what it gets
// back. The block is already alone in its call with a budget sized for it, so
// there is no smaller request left to make, the run stops and says so.
func (t *AITranslateTool) translateBlock(ctx context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
	resp, err := t.translateBlockRaw(ctx, req)
	if _, held := errors.AsType[*redaction.HeldError](err); held && (req.BlockContext.Note != "" || len(req.BlockContext.Before)+len(req.BlockContext.After) > 0) {
		// Nothing was sent. The value can be in the note or in the blocks beside
		// the block, and they are no reason to leave the block without a
		// translation.
		req.BlockContext.Note, req.BlockContext.Before, req.BlockContext.After = "", nil, nil
		resp, err = t.translateBlockRaw(ctx, req)
	}
	if err != nil {
		return nil, err
	}
	if resp.Truncated {
		return nil, fmt.Errorf("%w: this block alone exceeds what %s can emit in one reply",
			aiprovider.ErrOutputTruncated, t.provider.Name())
	}
	return resp, nil
}

// draft asks for one block's translation and holds the reply to valid. A
// reply that fails, or that does not hold the structured object a structured
// provider was asked for, is asked for once more with the rejected reply and
// the reason shown to the model. A second failure is errDraftInvalid, which
// the caller turns into a failed draft (leave): the reply is never
// written as a translation.
func (t *AITranslateTool) draft(ctx context.Context, req aiprovider.TranslateRequest, valid func(*aiprovider.TranslateResponse) error) (*aiprovider.TranslateResponse, error) {
	var rejection *draftRejection
	for attempt := 0; ; attempt++ {
		if rejection != nil {
			req.BlockContext = correctiveContext(req.BlockContext, rejection)
		}
		resp, err := t.translateBlock(ctx, req)
		var verr error
		switch {
		case errors.Is(err, aiprovider.ErrUnstructuredReply):
			verr = &draftRejection{reason: "the reply was not the requested JSON object"}
		case err != nil:
			return nil, fmt.Errorf("translate: %w", err)
		default:
			t.addUsage(resp.Usage)
			verr = valid(resp)
		}
		if verr == nil {
			return resp, nil
		}
		if !errors.As(verr, &rejection) {
			return nil, verr
		}
		if attempt > 0 {
			return nil, fmt.Errorf("%w: %w", errDraftInvalid, verr)
		}
	}
}

// translateBlockRaw performs the call, over the streaming API when one is
// available (for live thinking progress) and the plain Translate otherwise.
func (t *AITranslateTool) translateBlockRaw(ctx context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
	ctx = aiprovider.WithoutPromptCache(ctx)
	if t.streaming == nil || t.onProgress == nil {
		return t.provider.Translate(ctx, req)
	}

	// Same prompt Translate would build, rendered from the one builder rather
	// than restated here, so the streaming and non-streaming paths cannot drift.
	p := req.Prompt()
	turns := p.SingleWithContext(req.Source, req.PreserveTags, req.BlockContext)
	ctx = prompt.WithMeta(ctx, p.Meta(prompt.IDTranslateSingle))
	onEvent := func(e aiprovider.ChatStreamEvent) {
		if e.Type == aiprovider.StreamEventThinking {
			t.emitProgress(false, e.Content)
		}
	}

	// A provider whose Translate holds the reply to the translation schema is
	// held to it here too, or the streaming path would accept the free text
	// the blocking path refuses.
	structured := aiprovider.TranslatesStructured(t.provider.Name())
	var resp *aiprovider.ChatResponse
	var err error
	if structured {
		resp, err = t.streaming.ChatStructuredStream(ctx, aiprovider.MessagesFromTurns(turns), aiprovider.SingleTranslationSchema(), onEvent)
	} else {
		resp, err = t.streaming.ChatStream(ctx, aiprovider.MessagesFromTurns(turns), onEvent)
	}
	if err != nil {
		return nil, err
	}

	out := &aiprovider.TranslateResponse{
		Translation: resp.Content,
		Confidence:  0.85,
		Model:       resp.Model,
		Usage:       resp.Usage,
		Truncated:   resp.Truncated,
	}
	if structured && !resp.Truncated {
		text, derr := aiprovider.DecodeSingleTranslation(resp.Content)
		if derr != nil {
			return nil, derr
		}
		out.Translation = text
	}
	return out, nil
}

// translateWithInlineCodes translates a block that contains inline codes
// (translateCoded) and writes the target.
func (t *AITranslateTool) translateWithInlineCodes(v tool.VariantView, sourceRuns []model.Run, keep blockMask) error {
	targetRuns, resp, err := t.translateCoded(v.Context(), sourceRuns, t.contextFor(v.Context(), viewKey(v), viewNote(v), v.UnitKey(), v.ChainKey(), t.limitOfView(v)), keep)
	if err != nil {
		return err
	}
	// A draft equal to one a reviewer rejected is asked for once more, with
	// that wording now shown as rejected.
	if t.repeatsRejected(v.Context(), v.UnitKey(), targetRuns) {
		again, againResp, rerr := t.translateCoded(v.Context(), sourceRuns, t.contextFor(v.Context(), viewKey(v), viewNote(v), v.UnitKey(), v.ChainKey(), t.limitOfView(v)), keep)
		if rerr != nil {
			return rerr
		}
		targetRuns, resp = again, againResp
		if t.repeatsRejected(v.Context(), v.UnitKey(), targetRuns) {
			return errRepeatsRejected
		}
	}
	v.SetTargetRuns(t.targetLocale, targetRuns)
	if err := written(v); err != nil {
		return err
	}
	t.annotateTranslation(v.Context(), v, resp)

	t.emitProgress(true, "")
	return nil
}

// translateCoded translates a run sequence that holds inline codes. It
// renders the runs as tagged text whose codes carry plain ids
// (model.RunsModelText) so the LLM can preserve tag positions, then
// reconstructs the target runs from the response.
func (t *AITranslateTool) translateCoded(ctx context.Context, sourceRuns []model.Run, bc prompt.Context, keep blockMask) ([]model.Run, *aiprovider.TranslateResponse, error) {
	sourceRuns = model.BracketNoTranslate(sourceRuns)
	sourceText, codes := model.RunsModelText(sourceRuns)
	// A value the block withholds shows in the instruction and term rules as
	// the tag the model sees for it in the text.
	ctx = redaction.WithPhTags(ctx, codes.PhTag)

	// DNT enforcement (epic 019, item 4): mask protected spans in the
	// placeholder text before translation and restore them in the model's reply
	// before it is parsed back into runs, the sentinels ride through as plain
	// text runs, so restoration lands the exact original term in the target.
	maskedSource, restore := keep.mask(sourceText)

	// Source is the content to translate, never an instruction: PreserveTags
	// carries the tag rule into the prompt. An instruction passed as Source
	// would be wrapped in a second instruction by standardTranslate, and the
	// model would be handed a prompt to translate.
	ctx = aiprovider.WithMaxOutputTokens(ctx, blockOutputBudget(maskedSource))
	var targetRuns []model.Run
	resp, err := t.draft(ctx, aiprovider.TranslateRequest{
		Source:         maskedSource,
		SourceLanguage: t.sourceLocale,
		TargetLocale:   t.targetLocale,
		PreferredTerms: t.termsFor(maskedSource),
		DoNotTranslate: t.keptVerbatimFor(maskedSource),
		VoiceGuide:     t.voiceGuide,
		Instruction:    t.instruction,
		PreserveTags:   true,
		BlockContext:   bc,
	}, func(resp *aiprovider.TranslateResponse) error {
		reply := restore(resp.Translation)
		// The DNT masking above protects configured TERMS. A code span is
		// protected structurally instead (the reader marked its runs) so it is
		// restored from the source rather than matched by string, which cannot
		// over-match a command that also appears in the prose.
		// A kept span inside such a code comes back from the source runs as
		// its sentinel, which restoreRuns replaces with its words.
		parsed := readCodedReply(codes, reply, sourceRuns)
		if err := validateDraft(t.targetLocale, keep.original(sourceText), reply, sourceRuns, parsed, codes); err != nil {
			return err
		}
		targetRuns = keep.restoreRuns(model.UnbracketNoTranslate(parsed))
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return targetRuns, resp, nil
}

// readCodedReply reads a model's reply to the tagged text of sourceRuns
// (model.RunsModelText) back into runs. For each code span and other text the
// source marked NoTranslate, it puts the source's bytes in place of whatever the
// reply holds. sourceRuns has been through model.BracketNoTranslate, so every
// protected byte sits inside a code the restore finds it by. The restore holds
// for every provider, including one that rewrites the inside of a code.
func readCodedReply(codes model.ModelCodes, reply string, sourceRuns []model.Run) []model.Run {
	return model.RestoreNonTranslatable(codes.ParseRuns(reply, sourceRuns), sourceRuns)
}

// modelText is a run sequence as a request carries it.
type modelText struct {
	text  string           // the text, with its inline codes as tags when coded
	coded bool             // whether the runs take the coded route
	runs  []model.Run      // the runs a reply is read against
	codes model.ModelCodes // the plain ids text names its inline codes by
}

func modelTextOf(runs []model.Run) modelText {
	if !needsCodedRoute(runs) {
		return modelText{text: model.RunsText(runs), runs: runs}
	}
	runs = model.BracketNoTranslate(runs)
	text, codes := model.RunsModelText(runs)
	return modelText{text: text, coded: true, runs: runs, codes: codes}
}

// needsCodedRoute reports whether a run sequence goes to the model as tagged
// text: it holds an inline code, or text marked NoTranslate that the tagged
// route restores from the source.
func needsCodedRoute(runs []model.Run) bool {
	return model.RunsHaveInlineCodes(runs) || model.RunsHaveProtectedText(runs)
}

// decodeFirstJSON decodes the first JSON value in s into v, tolerating a leading
// markdown code fence / prose and any trailing text. Local models frequently pad
// their structured output (a ```json fence, a "Here is the translation:" lead-in,
// or an explanatory note after the JSON), which a strict json.Unmarshal rejects
// with "invalid character ... after top-level value". It errors only when no
// JSON value can be found at all.
func decodeFirstJSON(s string, v any) error {
	s = strings.TrimSpace(s)
	// Unwrap a ```json … ``` (or bare ```) code fence if present.
	if i := strings.Index(s, "```"); i >= 0 {
		s = s[i+3:]
		s = strings.TrimPrefix(s, "json")
		s = strings.TrimPrefix(s, "JSON")
		if j := strings.Index(s, "```"); j >= 0 {
			s = s[:j]
		}
		s = strings.TrimSpace(s)
	}
	// Skip any leading prose to the first JSON object/array.
	switch k := strings.IndexAny(s, "{["); {
	case k > 0:
		s = s[k:]
	case k < 0:
		return errors.New("no JSON object or array found in model output")
	}
	// json.Decoder reads exactly one value and ignores any trailing data.
	return json.NewDecoder(strings.NewReader(s)).Decode(v)
}

// SetTotalBlocks sets the total number of translatable blocks for progress
// reporting. Call this before Process if the count is known.
func (t *AITranslateTool) SetTotalBlocks(n int) {
	t.run.totalBlocks.Store(int32(n))
}

func (t *AITranslateTool) emitProgress(done bool, thinking string) {
	if t.onProgress == nil {
		return
	}
	t.onProgress(aiprovider.ProgressEvent{
		Block:       int(t.run.blockIndex.Load()),
		TotalBlocks: int(t.run.totalBlocks.Load()),
		Thinking:    thinking,
		Done:        done,
	})
}

func (t *AITranslateTool) annotateTranslation(ctx context.Context, v tool.VariantView, resp *aiprovider.TranslateResponse) {
	v.AddAltTranslation(&model.AltTranslation{
		Target:    []model.Run{{Text: &model.TextRun{Text: resp.Translation}}},
		Locale:    t.targetLocale,
		Origin:    "ai:" + string(t.provider.Name()),
		Score:     resp.Confidence,
		MatchType: model.MatchAI,
	})
	// Stamp how the committed target was produced so coverage and ship gates can
	// see it. A fresh machine translation lands at draft (produced, not yet
	// verified); the convergence loop promotes it on a passing check / review.
	v.StampTargetProvenance(t.targetLocale, model.TargetStatusDraft, t.aiOrigin(ctx, v.UnitKey()))
}

// aiOrigin describes a target produced by this AI tool: how it was made (the
// provider), and which context governed it. The context half is stamped here
// because it is only knowable at production time, the profile is edited in
// place and the terminology carries no version at all, so a later reader cannot
// recover what shaped this target.
func (t *AITranslateTool) aiOrigin(ctx context.Context, key string) model.Origin {
	return model.Origin{
		Kind:               model.OriginAI,
		Engine:             string(t.provider.Name()),
		Profile:            t.profileID,
		ProfileVersion:     t.profileVersion,
		ContextFingerprint: tool.FeedbackFingerprint(t.contextFP, t.feedback.ForBlock(ctx, key)),
		PromptContract:     t.contract,
		VoiceLocale:        t.stamp.VoiceLocale,
	}
}

// errRepeatsRejected says a unit's draft still repeated a rejected one after
// the retry. The draft is not kept (leave).
var errRepeatsRejected = errors.New("the draft repeats one a reviewer rejected")

// leave leaves a unit whose draft repeated a rejected one without a new draft,
// so the unit stays owed, and reports it to the host, which counts it towards
// the unit's stop. It reports whether it left the unit, and any other error is
// returned as it is.
//
// A unit whose reply failed draft validation after the corrective retry, or
// whose block can't take the translation (written), is left the same way,
// without a new draft, and recorded with the reason (FailedDrafts).
//
// So is a unit whose request still held a value a redaction rule withholds:
// nothing was sent for it (LeftOut).
func (t *AITranslateTool) leave(ctx context.Context, v tool.VariantView, err error) (left bool, _ error) {
	if t.run.leftOut.Take(err) {
		t.emitProgress(true, "")
		return true, nil
	}
	if errors.Is(err, errDraftInvalid) {
		reason := err.Error()
		if rej, ok := errors.AsType[*draftRejection](err); ok {
			reason = rej.reason
		}
		failed := FailedDraft{BlockID: v.ID(), UnitKey: v.UnitKey(), Reason: reason}
		if entry, ok := v.Annotations()[redaction.SecretAnnotationKey].(*redaction.SecretAnnotation); ok && entry != nil {
			failed.Place = entry.Place
		}
		t.run.failedMu.Lock()
		t.run.failed = append(t.run.failed, failed)
		t.run.failedMu.Unlock()
		t.emitProgress(true, "")
		return true, nil
	}
	if !errors.Is(err, errRepeatsRejected) {
		return false, err
	}
	t.grant.ReportRepeated(t.feedback.ForBlock(ctx, v.UnitKey()))
	t.emitProgress(true, "")
	return true, nil
}

// repeatsRejected reports whether draft is one a reviewer already rejected for
// the unit, by the hash the rejection recorded. The prompt does not always show
// the wording of a rejected draft (rejectionsFor), so a model can return it
// unknowingly; the hash still identifies it. The hash is of the wording with the
// values a redact step withheld, so they are put back before it is compared.
func (t *AITranslateTool) repeatsRejected(ctx context.Context, key string, draft []model.Run) bool {
	fb := t.feedback.ForBlock(ctx, key)
	if len(fb.Rejections) == 0 {
		return false
	}
	text := model.RunsText(redaction.EgressFrom(ctx).Restore(draft))
	if text == "" {
		return false
	}
	h := state.TargetHash(text)
	for _, r := range fb.Rejections {
		if r.TargetHash != "" && r.TargetHash == h {
			t.learnedMu.Lock()
			if t.learned == nil {
				t.learned = map[[2]string]string{}
			}
			t.learned[[2]string{tool.FeedbackUnitKey(blockstore.SourceRel(ctx), key), h}] = text
			t.learnedMu.Unlock()
			return true
		}
	}
	return false
}

// learnedText is the wording repeatsRejected recovered for a rejected draft.
func (t *AITranslateTool) learnedText(ctx context.Context, key, hash string) string {
	t.learnedMu.Lock()
	defer t.learnedMu.Unlock()
	return t.learned[[2]string{tool.FeedbackUnitKey(blockstore.SourceRel(ctx), key), hash}]
}

// rejectionsFor is what the prompt says about a unit's rejected drafts: each
// rejection with its reasons in the words a person reads. A block redacted by the
// names in its text sends the reasons alone, and a wording only when the model
// returned it in this run. Somebody else can have written the draft, the note and
// what a check says, with a name in them that nothing looked for.
func (t *AITranslateTool) rejectionsFor(ctx context.Context, key string) []prompt.Rejection {
	fb := t.feedback.ForBlock(ctx, key)
	if len(fb.Rejections) == 0 {
		return nil
	}
	out := make([]prompt.Rejection, 0, len(fb.Rejections))
	for _, r := range fb.Rejections {
		if redaction.EgressFrom(ctx).BlocksOnly() {
			r.Text, r.Note, r.Check = "", "", ""
		}
		text := r.Text
		if text == "" {
			text = t.learnedText(ctx, key, r.TargetHash)
		}
		pr := prompt.Rejection{Text: text, Note: r.Note}
		for _, code := range r.Reasons {
			pr.Reasons = append(pr.Reasons, tool.RejectionReasonPhrase(code))
		}
		if r.Check != "" {
			pr.Reasons = append(pr.Reasons, r.Check)
		}
		out = append(out, pr)
	}
	return out
}

// ---------------------------------------------------------------------------
// Batch + concurrent processing
// ---------------------------------------------------------------------------

// splitAndRetry halves a batch that the model could not answer in one reply and
// translates each half. Recursion bottoms out at a single block, which takes the
// per-block path with a budget sized for that block alone; a block still too
// large there fails the run rather than committing a fragment.
func (t *AITranslateTool) splitAndRetry(ctx context.Context, entries []blockEntry, keep keepFunc) error {
	mid := len(entries) / 2
	if err := t.translateBatch(ctx, entries[:mid], keep); err != nil {
		return err
	}
	return t.translateBatch(ctx, entries[mid:], keep)
}

// keepFunc stores the translation of a finished text (textGroups.keep).
type keepFunc func(context.Context, blockEntry) error

// batchTranslationSchema returns a JSON schema for structured batch translation output.
func batchTranslationSchema() aiprovider.JSONSchema {
	return aiprovider.JSONSchema{
		Name:        "batch_translations",
		Description: "Batch translation results, one per segment id",
		Strict:      true,
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"translations": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":   map[string]any{"type": "string"},
							"text": map[string]any{"type": "string"},
						},
						"required":             []string{"id", "text"},
						"additionalProperties": false,
					},
				},
			},
			"required":             []string{"translations"},
			"additionalProperties": false,
		},
	}
}

// batchResult is the JSON structure returned by structured batch translation.
type batchResult struct {
	Translations batchTranslations `json:"translations"`
}

// batchTranslation is one segment's result in a batch response.
type batchTranslation struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// batchTranslations decodes the translations array. Some models return the
// array JSON-encoded inside a string ("[{...}]"), or the whole response object
// encoded in one ("{\"translations\": [...]}"). A string whose content decodes
// to either shape is accepted; any other string is an error.
type batchTranslations []batchTranslation

func (b *batchTranslations) UnmarshalJSON(data []byte) error {
	var arr []batchTranslation
	trimmed := strings.TrimSpace(string(data))
	if !strings.HasPrefix(trimmed, `"`) {
		if err := json.Unmarshal(data, &arr); err != nil {
			return err
		}
		*b = arr
		return nil
	}
	var inner string
	if err := json.Unmarshal(data, &inner); err != nil {
		return err
	}
	inner = strings.TrimSpace(inner)
	switch {
	case strings.HasPrefix(inner, "["):
		if err := json.Unmarshal([]byte(inner), &arr); err != nil {
			return fmt.Errorf("translations string is not a JSON array: %w", err)
		}
		*b = arr
		return nil
	case strings.HasPrefix(inner, "{"):
		var obj struct {
			Translations *[]batchTranslation `json:"translations"`
		}
		if err := json.Unmarshal([]byte(inner), &obj); err != nil {
			return fmt.Errorf("translations string is not a JSON object: %w", err)
		}
		if obj.Translations == nil {
			return errors.New("translations string holds an object without a translations array")
		}
		*b = *obj.Translations
		return nil
	default:
		return errors.New("translations is a string that does not contain JSON")
	}
}

// cacheFingerprint is the config a cached target was produced under: the tool
// fingerprint, plus the digest of anything else the prompt carried.
//
// The block's own previously approved translation, its limit and its rejected
// drafts can change while the block stays the same, so they belong in the key.
// The blocks beside the block are left out (prompt.Context.Digest).
//
// The block's *key* is deliberately not in here. A key travels with its block,
// so a cache already keyed by the block accounts for it.
// It asks the context for its digest unconditionally. Context.Digest returns
// "" when nothing beyond the key is present, and a gate on the configured
// context sources would only leave room for the next source to be left out
// of the key.
//
// A source a step rewrote also puts the text sent in the key
// (blockstore.ReuseConfig).
func (t *AITranslateTool) cacheFingerprint(ctx context.Context, b *model.Block) string {
	if p := t.forBlock(constraint.BlockOf(b)); p != t {
		return p.cacheFingerprint(ctx, b)
	}
	if b == nil {
		return t.configFP
	}
	ctx = redaction.BindBlocks(ctx, b) // as the request is made, so priorFor answers the same
	if d := t.contextFor(ctx, blockKey(b), blockNote(b), b.UnitKey(), b.ChainKey(), t.limitOf(b)).Digest(); d != "" {
		return blockstore.ReuseConfig(t.configFP+":"+d, b)
	}
	return blockstore.ReuseConfig(t.configFP, b)
}

// attachPrior adds the block's previous approved translation to the prompt
// context, when there is one and it still stands.
//
// The fingerprint passed is the tool's own (the governance that is about to
// reach the model), so the comparison is between what governed the old answer
// and what governs this one, rather than against anything a caller supplied.
func (t *AITranslateTool) attachPrior(ctx context.Context, unitKey, unit string, pc *prompt.Context) {
	if pv := t.priorFor(ctx, unitKey, unit); pv != nil {
		pc.Prior = pv
	}
}

// priorFor is the memoized corpus read.
//
// One block asks for its prior version five times in a run: the packer asks to
// decide whether to batch it, cacheFingerprint asks three times (the skip check,
// the hit comparison and the write-back), and the translation itself asks once.
// All five must get the same answer, or the draft is stored under a key its
// prompt does not match.
//
// A run has one point and one governing fingerprint, so the file and the block's
// key in it are the whole key: a run serves several files, and two can hold a
// block of one key. A nil entry means asked and answered nothing, so presence in
// the map is the test.
//
// ctx is bound to the block. A block redacted by the names in its text sends no
// earlier version, which can hold other names.
func (t *AITranslateTool) priorFor(ctx context.Context, unitKey, unit string) *prompt.PriorVersion {
	if t.corpus == nil || unitKey == "" || redaction.EgressFrom(ctx).BlocksOnly() {
		return nil
	}
	of := tool.FeedbackUnitKey(blockstore.SourceRel(ctx), unitKey)

	t.priorMu.Lock()
	defer t.priorMu.Unlock()
	if pv, asked := t.priorCache[of]; asked {
		return pv
	}

	// An answer approved without the words of a language beneath, or without what
	// the voice sets for the language, is current as a draft made without them is.
	// The content memory has no record of the language a voice was resolved for.
	var pv *prompt.PriorVersion
	for _, governedBy := range t.stamp.Fingerprints("") {
		if v, ok := t.corpus.PriorVersion(ctx, corememory.VersionRequest{
			Unit:       unit,
			UnitKey:    unitKey,
			Point:      t.point,
			Source:     t.sourceLocale,
			Target:     t.targetLocale,
			GovernedBy: governedBy,
		}); ok && v.Target != "" {
			pv = &prompt.PriorVersion{Source: v.Source, Target: v.Target}
			break
		}
	}
	if t.priorCache == nil {
		t.priorCache = make(map[string]*prompt.PriorVersion)
	}
	t.priorCache[of] = pv
	return pv
}

// termsFor is the terminology one call sends: the rules whose term could appear
// in the text it carries.
//
// Scoped per call rather than per run because that is the grain at which it
// matters, a batch of twenty segments sends the union of what those twenty can
// use, not the four hundred rules the collection is governed by.
//
// The fingerprint is NOT scoped, and the asymmetry is the point: what reaches
// the model is what the model needs, and what detects staleness is everything
// that governs the content. Narrowing the fingerprint here would make a
// governance change invisible to exactly the blocks it was meant to reach.
func (t *AITranslateTool) termsFor(texts ...string) map[string]string {
	if len(t.termRules) == 0 {
		return nil
	}
	return coreprofile.ScopedTermRuleMap(t.termRules, texts...)
}

// keptVerbatimFor is the do-not-translate terms one call sends: the terms of
// the rules whose term the text it carries writes.
//
// Scoped per call like the renderings, and for the same reason. A term already
// masked by the DNT list is absent from the text handed here, so it costs no
// prompt line: the mask has locked it, and the model is told about what it can
// still see.
func (t *AITranslateTool) keptVerbatimFor(texts ...string) []string {
	if len(t.termRules) == 0 {
		return nil
	}
	return coreprofile.ScopedDoNotTranslateTerms(t.termRules, texts...)
}

// contextFor is the reference material for one block: its key, its prior version
// and the blocks beside it (withNearby), as the context policy allows. The
// reviewers' rejections are read by unitKey (model.Block.UnitKey), the key review
// feedback is filed under, and the block's history by both: unit is its chain key
// (model.Block.ChainKey).
//
// limit is the constraint on the block's slot (limitOf). It reaches the model
// whatever the context policy: it is a rule the draft must meet, not reference
// material. So do the rejections: they are why the draft is made.
func (t *AITranslateTool) contextFor(ctx context.Context, name, note, unitKey, unit string, limit constraint.Limit) prompt.Context {
	pc := prompt.Context{Rejections: t.rejectionsFor(ctx, unitKey), Limit: limit}
	if t.contextPolicy == ContextNone {
		return pc
	}
	pc.Key, pc.Note = strings.TrimSpace(name), note
	pc.Before, pc.After = nearbyOf(ctx)
	t.attachPrior(ctx, unitKey, unit, &pc)
	return pc
}

// limitOf resolves what a block's translation is held to: the point's
// constraint and the block's own format facts (constraint.Resolve), for the
// target language.
func (t *AITranslateTool) limitOf(b *model.Block) constraint.Limit {
	if p := t.forBlock(constraint.BlockOf(b)); p != t {
		return p.limitOf(b)
	}
	return constraint.ForBlock(t.constraints, b).For(string(t.targetLocale))
}

// limitOfView is limitOf for a block the tool holds through a view.
func (t *AITranslateTool) limitOfView(v tool.BlockReader) constraint.Limit {
	if p := t.forView(v); p != t {
		return p.limitOfView(v)
	}
	props := v.Properties()
	facts := constraint.FromFacts(v.DisplayHint(), props)
	return constraint.Resolve(t.constraints, facts, constraint.BlockRef{Key: v.Name(), Props: props}).For(string(t.targetLocale))
}

// blockKey is where the block lives in the document, `app.settings.title`, the
// thing that makes a bare "Save" mean something. Readers put it in Name.
//
// A Markdown reader names a block after the headings above it, in their own
// words. Under a redaction policy the block's structural address is sent in
// place of that name (`h/h#2/p`), since a rule cannot find a value in the form a
// heading gives it there. A block redacted by the names in its text sends no key,
// since nothing looked for names in one.
func blockKey(b *model.Block) string {
	if b == nil {
		return ""
	}
	return keyUnder(redaction.EntryOf(b), b.StructuralAddress(), b.Name)
}

// viewKey is blockKey for a block a tool reads through its view.
func viewKey(v tool.BlockView) string {
	ann, address := v.Annotations(), ""
	entry, _ := ann[redaction.SecretAnnotationKey].(*redaction.SecretAnnotation)
	if s, ok := ann[model.AnnoStructure].(*model.StructureAnnotation); ok {
		address = s.Address
	}
	return keyUnder(entry, address, v.Name())
}

// keyUnder is the key a request gives a block with this redaction entry,
// structural address and name.
func keyUnder(entry *redaction.SecretAnnotation, address, name string) string {
	if entry != nil && entry.Policy != nil {
		if entry.Policy.Entities {
			return ""
		}
		if address != "" {
			return address
		}
	}
	return strings.TrimSpace(name)
}

// blockNote is what the developer wrote about the block, as a request sends it.
func blockNote(b *model.Block) string {
	if b == nil {
		return ""
	}
	return noteUnder(redaction.EntryOf(b), model.DeveloperNotes(b.Notes(), b.Properties))
}

// viewNote is blockNote for a block a tool reads through its view.
func viewNote(v tool.BlockView) string {
	ann := v.Annotations()
	entry, _ := ann[redaction.SecretAnnotationKey].(*redaction.SecretAnnotation)
	var held []*model.NoteAnnotation
	if notes, ok := ann[model.AnnoNote].(*model.Notes); ok {
		held = notes.Items
	}
	return noteUnder(entry, model.DeveloperNotes(held, v.Properties()))
}

// noteUnder is the note a request gives a block with this redaction entry. A
// block redacted by the names in its text sends none, since nothing looked for
// names in the note. Under a policy with rules, a note that the prompt would cut
// (prompt.MaxNoteRunes) is not sent either: a rule does not find a part of a
// value.
func noteUnder(entry *redaction.SecretAnnotation, notes []*model.NoteAnnotation) string {
	note := model.NoteText(notes)
	if entry != nil && entry.Policy != nil &&
		(entry.Policy.Entities || utf8.RuneCountInString(note) > prompt.MaxNoteRunes) {
		return ""
	}
	return note
}

// batchFill is the rule by which Process groups the texts of a document. A
// batchSize the caller set (a recipe pin, or the eval harness sweeping N) is
// taken as it is; otherwise kapi sizes a request from what the model can emit.
//
// A block with a previously approved answer batches like any other:
// BatchSegment.Prior carries its reference inside the batch payload. On a
// model migration every approved block has a governed prior, so packing such
// blocks alone would un-batch the whole corpus.
func (t *AITranslateTool) batchFill() batchFill {
	if t.batchSize > 0 {
		return batchFill{maxBlocks: t.batchSize, budget: math.MaxInt}
	}
	return newBatchFill(outputBudget(t.provider), cmp.Or(t.maxBlocks, MaxBlocksPerCall))
}

// shares reports whether the tool offers these blocks for a request with blocks
// of other files (SharedRequests).
func (t *AITranslateTool) shares(ctx context.Context, entries []blockEntry) bool {
	return t.shared != nil && t.sharesRequestOf(len(entries)) && redaction.EgressFrom(ctx) == nil &&
		!slices.ContainsFunc(entries, func(e blockEntry) bool { return t.staysWithItsFile(e.block) })
}

// sharesRequestOf reports whether a request with this many blocks can take blocks
// of other files. A request that is more than half full is sent at once, because
// waiting saves little of it. RequestTokens counts by the same rule.
func (t *AITranslateTool) sharesRequestOf(blocks int) bool {
	return t.batchSize < 1 && 2*blocks <= t.batchFill().maxBlocks
}

// staysWithItsFile reports whether a request with the block has no blocks of other
// files. A request under a redaction policy is checked under that policy alone, so
// it has no blocks of a file with another one. A model keeps a length limit most
// often in a request with few blocks. And a plural is a request for each form.
func (t *AITranslateTool) staysWithItsFile(b *model.Block) bool {
	return model.HasStructuredRuns(b.SourceRuns()) || redaction.EntryOf(b) != nil || t.limitOf(b).Measures()
}

// packsRedacted reports whether redacted blocks share a request with others. By
// default each of them is a request of its own. A caller that sets how many blocks
// a request has gets that many.
func (t *AITranslateTool) packsRedacted() bool { return t.batchSize > 0 || t.maxBlocks > 0 }

// translateBatch translates a batch of blocks in a single LLM call using
// structured output. The response is constrained to a JSON schema with
// index-text pairs, eliminating text parsing ambiguity.
// Falls back to individual translation for any missing entries.
//
// keep is called for each text as soon as it is finished, so a request that
// fails later in the batch loses none of them.
func (t *AITranslateTool) translateBatch(ctx context.Context, entries []blockEntry, keep keepFunc) error {
	around := ctx
	alone := func(entry blockEntry) error {
		ctx := withNearby(ctx, t.nearby(around, []blockEntry{entry})[0])
		if left, err := t.translateAs(ctx, entry.block); err != nil || left {
			return err
		}
		return keep(ctx, entry)
	}
	shares := t.shares(ctx, entries)
	if !shares {
		t.shared.sendsAlone()
	}
	if len(entries) == 1 && !shares {
		return alone(entries[0])
	}

	// One request carries every block of the batch, so it is redacted under
	// the policy that redacted them, with their tokens.
	blocks := make([]*model.Block, len(entries))
	for i, entry := range entries {
		blocks[i] = entry.block
	}
	ctx = redaction.BindBlocks(ctx, blocks...)

	texts := make([]string, len(entries))
	for i, entry := range entries {
		texts[i] = entry.sourceText
	}
	segments := prompt.BatchSegments(texts)
	// Each segment carries the key it lives under and its developer's note; they
	// differ per segment, so they ride in the payload rather than in a shared
	// preamble.
	if t.contextPolicy != ContextNone {
		for i, entry := range entries {
			segments[i].Key, segments[i].Note = blockKey(entry.block), blockNote(entry.block)
		}
	}
	// Each segment carries its own previously approved answer. Per-segment
	// because it is per-block: hoisting it into the shared preamble would offer
	// one block's history to every other block in the call.
	for i, entry := range entries {
		if entry.block == nil {
			continue
		}
		segments[i].Prior = t.priorFor(ctx, entry.block.UnitKey(), entry.block.ChainKey())
		segments[i].RejectedDrafts = t.rejectionsFor(ctx, entry.block.UnitKey())
		segments[i].Limit = prompt.SegmentLimitOf(t.limitOf(entry.block))
	}
	for i, beside := range t.nearby(around, entries) {
		segments[i].Before, segments[i].After = beside.Before, beside.After
	}
	p := prompt.Translate{
		SourceLocale:   t.sourceLocale,
		TargetLocale:   t.targetLocale,
		PreferredTerms: t.termsFor(texts...),
		DoNotTranslate: t.keptVerbatimFor(texts...),
		VoiceGuide:     t.voiceGuide,
		Instruction:    t.instruction,
	}
	if shares {
		part := &sharedPart{provider: t.provider, prompt: p, segments: segments}
		key := tool.OverlayConfigFingerprint(t.configFP, t.voiceGuide, t.instruction, t.contextPolicy)
		usage, err := t.shared.offer(ctx, key, t.batchFill(), part)
		t.addUsage(usage)
		if err != nil {
			return err
		}
		if part.replied {
			return t.applyBatch(ctx, entries, part.translations, part.model, alone, keep)
		}
		if len(entries) == 1 {
			return alone(entries[0])
		}
	}
	turns := p.Batch(segments)
	ctx = prompt.WithMeta(ctx, p.Meta(prompt.IDTranslateBatch))
	// Requests have only their instructions and voice in common, and the terms and
	// blocks after them are different each time.
	ctx = aiprovider.WithoutPromptCache(ctx)

	messages := aiprovider.MessagesFromTurns(turns)
	schema := batchTranslationSchema()

	// Ask for what this batch could plausibly need, not a fixed constant. The
	// provider clamps it to the model's ceiling.
	//
	// Two costs, and both have to be counted. The translation may run longer than
	// its source (German, Finnish), hence the doubling, and every reply item drags
	// its JSON scaffolding and echoed id along with it, a cost that scales with the
	// *number* of segments rather than their length. Budgeting for text alone asks
	// for less than the reply needs on a large batch of short strings, and the
	// truncation retry then re-does the work at double the price.
	need := batchOutputBudget(segments)
	ctx = aiprovider.WithMaxOutputTokens(ctx, need)

	var resp *aiprovider.ChatResponse
	var err error

	if t.streaming != nil && t.onProgress != nil {
		// Use streaming for live thinking progress on batch calls.
		resp, err = t.streaming.ChatStructuredStream(ctx, messages, schema, func(e aiprovider.ChatStreamEvent) {
			if e.Type == aiprovider.StreamEventThinking {
				t.emitProgress(false, e.Content)
			}
		})
	} else {
		resp, err = t.provider.ChatStructured(ctx, messages, schema)
	}
	if err != nil {
		// The model could not emit a reply this large. Halve the batch and try
		// again rather than failing the run: the batch was our choice, not the
		// user's, so its consequences are ours to absorb.
		if errors.Is(err, aiprovider.ErrOutputTruncated) && len(entries) > 1 {
			return t.splitAndRetry(ctx, entries, keep)
		}
		// One block of the batch holds a value a redaction rule withholds.
		// Halving finds it, and the others are translated without it.
		if _, held := errors.AsType[*redaction.HeldError](err); held && len(entries) > 1 {
			return t.splitAndRetry(ctx, entries, keep)
		}
		return fmt.Errorf("translate batch: %w", err)
	}
	t.addUsage(resp.Usage)

	// A reply that stopped at the cap is a fragment, under a JSON schema, invalid
	// JSON. Recognise it as *our* batch being too big rather than reporting it as
	// the model returning garbage.
	if resp.Truncated && len(entries) > 1 {
		return t.splitAndRetry(ctx, entries, keep)
	}

	// A reply without JSON has no translation to use, so each text is drafted on
	// its own (applyBatch).
	translations, err := readBatchReply(resp.Content, segments)
	if err != nil && t.run.unreadable.CompareAndSwap(false, true) {
		slog.WarnContext(ctx, "a reply for several blocks was not JSON, so each of them is translated on its own; `batching: single` avoids such requests", "error", err)
	}
	return t.applyBatch(ctx, entries, translations, resp.Model, alone, keep)
}

// readBatchReply returns the translations of a reply by the index of their
// segment.
//
// Local models often wrap their output in a markdown code fence or pad it with
// prose before/after the JSON, so it decodes the first JSON value tolerantly
// rather than requiring the whole response to be exactly one JSON document.
func readBatchReply(content string, segments []prompt.BatchSegment) (map[int]string, error) {
	var result batchResult
	if err := decodeFirstJSON(content, &result); err != nil {
		return nil, err
	}

	// Map the reply back by the id we asked for, accepting only ids we sent.
	//
	// Keying by id rather than by position is what makes a dropped segment a
	// detectable absence instead of an off-by-one that silently shifts every
	// translation after it, the documented failure mode of batching, and the
	// one an injected instruction in the content would exploit.
	want := make(map[string]int, len(segments))
	for i, seg := range segments {
		want[seg.ID] = i
	}
	translations := make(map[int]string, len(result.Translations))
	for _, tr := range result.Translations {
		i, ok := want[tr.ID]
		if !ok {
			// An id we never sent. Ignore it rather than write it somewhere.
			continue
		}
		translations[i] = tr.Text
	}
	return translations, nil
}

// applyBatch writes the translations of a request, by the index of their entry.
//
// It applies the usable translations first, then makes the individual calls for
// the other texts (alone). A call that fails then loses no translation of this
// reply.
func (t *AITranslateTool) applyBatch(ctx context.Context, entries []blockEntry, translations map[int]string, by string,
	alone func(blockEntry) error, keep keepFunc) error {
	var rest []blockEntry
	for i, entry := range entries {
		text, ok := translations[i]
		var codedRuns, targetRuns []model.Run
		draft := []model.Run{model.TextR(text)}
		if entry.hasInlineCodes {
			codedRuns = entry.sourceRuns
			targetRuns = readCodedReply(entry.codes, text, entry.sourceRuns)
			draft = model.UnbracketNoTranslate(targetRuns)
		}
		if !ok || text == "" || t.repeatsRejected(redaction.BindBlocks(ctx, entry.block), entry.block.UnitKey(), draft) ||
			validateDraft(t.targetLocale, entry.sourceText, text, codedRuns, targetRuns, entry.codes) != nil {
			// Missing, equal to a draft a reviewer rejected, or not usable as a
			// translation: drafted on its own, where the rejected wording is
			// now shown and the reply is held to the same validation.
			rest = append(rest, entry)
			continue
		}

		var left bool
		err := tool.WriteAs(ctx, entry.block, t.ToolName, func(ev tool.VariantView) error {
			if entry.hasInlineCodes {
				ev.SetTargetRuns(t.targetLocale, model.UnbracketNoTranslate(targetRuns))
			} else {
				ev.SetTargetText(t.targetLocale, text)
			}
			if err := written(ev); err != nil {
				t.run.blockIndex.Add(1)
				left, err = t.leave(ctx, ev, err)
				return err
			}
			t.carrySpanFacts(ev)
			t.annotateTranslation(ctx, ev, &aiprovider.TranslateResponse{
				Translation: text,
				Confidence:  0.85,
				Model:       by,
			})
			return nil
		})
		if err != nil {
			return err
		}
		if left {
			continue
		}
		if err := keep(ctx, entry); err != nil {
			return err
		}
		t.run.blockIndex.Add(1)
		t.emitProgress(true, "")
	}
	for _, entry := range rest {
		if err := alone(entry); err != nil {
			return err
		}
	}
	return nil
}

// maskFor is what one block's translation masks: the configured
// do-not-translate terms, and the words of each span on the block that a
// keep_span rule picks, so the model never sees them and the target gets them
// as the source writes them. It returns the source runs with those spans
// already masked, by position (maskKeptSpans), and the mask.
func (t *AITranslateTool) maskFor(v tool.VariantView) ([]model.Run, blockMask) {
	runs := v.SourceRuns()
	m := blockMask{terms: t.dnt}
	if len(t.keepSpans) == 0 {
		return runs, m
	}
	var kept []model.Anchor
	for _, f := range model.SpanFactsFrom(runs, v.OverlaySpans(model.OverlayLanguage), v.OverlaySpans(model.OverlayRole)) {
		if slices.ContainsFunc(t.keepSpans, func(c coreprofile.Constraint) bool { return c.Span.Picks(f, t.sourceLocale) }) {
			kept = append(kept, f.Range)
		}
	}
	runs, m.spans = maskKeptSpans(runs, kept)
	return runs, m
}

// carried records the span facts on the translation a path just wrote, when
// it wrote one.
func (t *AITranslateTool) carried(v tool.VariantView, err error) error {
	if err == nil {
		t.carrySpanFacts(v)
	}
	return err
}

// carrySpanFacts records on the block's new translation the span facts of
// its source that it can locate there (model.Block.CarriedSpanFacts), so a
// check, an editor or a review pane finds the span in the translation rather
// than searching for the source's words. A block with no span facts, whose
// translation carried none, is left as it is.
func (t *AITranslateTool) carrySpanFacts(v tool.VariantView) {
	language, role := v.OverlaySpans(model.OverlayLanguage), v.OverlaySpans(model.OverlayRole)
	key := model.Variant(t.targetLocale)
	had := map[model.OverlayType]bool{}
	for _, o := range v.Overlays() {
		if o.Edition == key && (o.Type == model.OverlayLanguage || o.Type == model.OverlayRole) {
			had[o.Type] = true
		}
	}
	if len(language)+len(role) == 0 && len(had) == 0 {
		return
	}
	scratch := model.NewRunsBlock(v.ID(), v.SourceRuns())
	scratch.Overlays = []model.Overlay{{Type: model.OverlayLanguage, Spans: language}, {Type: model.OverlayRole, Spans: role}}
	scratch.SetTargetRuns(t.targetLocale, v.TargetRuns(t.targetLocale))
	carriedLanguage, carriedRole := scratch.CarriedSpanFacts(t.targetLocale)
	for _, o := range []model.Overlay{
		{Type: model.OverlayLanguage, Edition: key, Spans: carriedLanguage},
		{Type: model.OverlayRole, Edition: key, Spans: carriedRole},
	} {
		if len(o.Spans) > 0 || had[o.Type] {
			v.SetOverlay(o)
		}
	}
}
