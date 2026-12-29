// Package tools provides pipeline tools for machine translation.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/tool"
	mtprovider "github.com/neokapi/neokapi/providers/mt"
)

// Compile-time assertion: this tool implements SessionTool.
var _ tool.SessionTool = (*MTTranslateTool)(nil)

// MTTranslateTool translates Blocks using an MT provider.
type MTTranslateTool struct {
	tool.BaseTool
	provider     mtprovider.MTProvider
	sourceLocale model.LocaleID
	targetLocale model.LocaleID
	vocab        *model.VocabularyRegistry
	// configFP fingerprints the output-affecting config (provider, locales) so the
	// session overlay cache re-translates after a provider/locale change instead
	// of serving a stale cached target. See tool.OverlayConfigFingerprint.
	configFP string
	// stamps is the governing context stamped onto every target's Origin so an
	// MT target records what governed it, per block: a block a recipe selector
	// places at a point of its own is stamped under that point's governance.
	// See mtOrigin.
	stamps *coreprofile.PlacedStamps
	// feedback is the review feedback per unit key. A machine translation
	// engine takes no instructions, so none of it is sent: a unit's draft is
	// stamped with it (tool.FeedbackFingerprint), so a rejection of another
	// draft makes that unit stale on this route as on any other, and a held
	// unit is not drafted.
	feedback tool.ReviewFeedback
	// grant reports a draft that repeated a rejected one, which is not kept.
	grant tool.ReviewFeedbackGrant
	// skipMatched leaves each block that has a translation already.
	skipMatched bool
	// reused counts the blocks this run served from the block store instead of
	// sending to the MT API. See AITranslateTool.ReusedTargets.
	reused atomic.Int64
	// leftOut holds the units kapi sent nothing for (LeftOut).
	leftOut redaction.LeftOut
}

// LeftOut is the units kapi sent no request for, because the text still held a
// value a redaction rule withholds. Each names its unit by its place, and the
// unit stays owed.
func (t *MTTranslateTool) LeftOut() []*redaction.HeldError { return t.leftOut.All() }

// ReusedTargets is how many blocks this tool served from the block store rather
// than translating.
func (t *MTTranslateTool) ReusedTargets() int { return int(t.reused.Load()) }

// ReusesStoredTarget implements tool.StoredTargetReuser: the stored target
// answers this block when it was made from the same source wording by this
// engine for this language pair, under a context that is current for it
// (coreprofile.Stamp.Governs). Every store lookup this tool makes goes through
// here, and so does the plan's.
func (t *MTTranslateTool) ReusesStoredTarget(ctx context.Context, b *model.Block, stored blockstore.TargetOverlay) bool {
	// A unit a person asked to have drafted again is answered afresh. So is one
	// whose stored target is a copy of the translation it replaces.
	if b == nil || t.grant.Redrafts(ctx, b.UnitKey()) || t.grant.CopiedFromFile(ctx, b.UnitKey(), stored) {
		return false
	}
	fb := t.feedback.ForBlock(ctx, b.UnitKey())
	if fb.Held {
		return stored.ReusableFor(b, t.targetLocale, stored.Config, stored.ContextFingerprint())
	}
	st, config := t.stamps.For(constraint.BlockOf(b)), blockstore.ReuseConfig(t.configFP, b)
	return st.Governs(stored.ContextFingerprint(), stored.VoiceLocale(), fb) &&
		stored.ReusableFor(b, t.targetLocale, config, stored.ContextFingerprint())
}

// MTTranslateConfig holds configuration for the MT translate tool.
//
// Locale fields are supplied programmatically by the runner. The credential
// field carries schema/json tags so it surfaces as a CLI flag and flow config;
// it is populated by the shared credential resolver (see
// cli/credentials/resolve.go) or inline in a recipe step. The provider itself
// is fixed by the id routed via --provider, so there is no Provider field.
type MTTranslateConfig struct {
	SourceLocale model.LocaleID `json:"source_locale,omitempty"     schema:"-"`
	TargetLocale model.LocaleID `json:"target_locale,omitempty"     schema:"-"`

	// APIKey is the primary credential for keyed MT providers. Resolved from
	// the keychain by the CLI credential preprocessor, or set inline.
	APIKey string `json:"api_key,omitempty"          schema:"title=API Key,description=API key for the MT provider,group=provider,widget=password"`
	// BaseURL is the endpoint the provider is called at, for a self-hosted or
	// private-cloud deployment.
	//
	// It is HOST-OWNED, not recipe-settable. `schema:"-"` keeps it off the CLI
	// and the form, but `schema` tags have no bearing on what a step's config:
	// map can reach, core/schema.ApplyConfig is a json round-trip, so the json
	// tag alone decides. What actually keeps a recipe out of it is
	// host/credentials.ResolveCredentials, which clears this key on the way in
	// and re-sets it only from a resolved credential's own base_url. The json
	// tag stays so that host-resolved value can bind.
	//
	// The endpoint and the key sent to it are one decision: they are configured
	// together with `kapi credentials add --base-url`, and neither is read from
	// a committable recipe.
	BaseURL string `json:"base_url,omitempty"         schema:"-"`

	// ToolName, when set, fixes the reported tool name
	// regardless of the backing provider. The registry sets this so a tool
	// registered as "translate" but constructed with the offline demo
	// provider as a default still reports its registered name. When empty, the
	// name is derived from the provider id (<provider>-translate).
	ToolName string `json:"-" schema:"-"`

	// Profile and TermRules carry the governing context the flow's bindings
	// inject into the unified translate tool. A classic MT engine takes neither
	// voice guidance nor terminology, so they are never sent to the provider,
	// but they are the context governing the collection, so they are recorded on
	// the target's Origin (Profile/ProfileVersion/ContextFingerprint). That keeps
	// an MT target's governance stamp comparable to an AI or recycled one: all
	// fall stale together when the profile or terms move.
	Profile   *coreprofile.VoiceProfile `json:"-" schema:"-"`
	TermRules []coreprofile.TermRule    `json:"term_rules,omitempty" schema:"-"`

	// Constraints are the length and modality constraints in force at the
	// point, injected by the flow's bindings. They enter the governance stamp
	// resolved for the target language, so a changed limit makes the target
	// stale.
	Constraints constraint.Constraint `json:"constraints,omitzero" schema:"-"`
	// Placements are the points a recipe selector places some of the file's
	// blocks at. A block placed at one is stamped under that point's
	// governance (coreprofile.PlacedAt).
	Placements []coreprofile.Placement `json:"-" schema:"-"`
	// ReviewFeedback is each unit's earlier rejected drafts. Only a host
	// grants it (tool.TakeReviewFeedback), and it is never sent to the engine.
	ReviewFeedback tool.ReviewFeedbackGrant `json:"-" schema:"-"`

	// SkipMatched is the setting of the translate tool with this name
	// (AITranslateConfig.SkipMatched), which holds for either kind of engine.
	SkipMatched bool `json:"skip_matched,omitempty" schema:"-"`
}

// NewMTTranslateTool creates a new MT translation tool.
func NewMTTranslateTool(p mtprovider.MTProvider, cfg MTTranslateConfig) *MTTranslateTool {
	t := &MTTranslateTool{
		provider:     p,
		sourceLocale: cfg.SourceLocale,
		targetLocale: cfg.TargetLocale,
		vocab:        model.DefaultVocabulary(),
		feedback:     cfg.ReviewFeedback.Units,
		grant:        cfg.ReviewFeedback,
		skipMatched:  cfg.SkipMatched,
	}
	name := cfg.ToolName
	if name == "" {
		name = string(p.Name()) + "-translate"
	}
	t.ToolName = name
	t.ToolDescription = "Translates Blocks using " + string(p.Name())
	// The engine's version is left out on purpose. A draft stays valid when the
	// engine that wrote it is upgraded: redrafting a project on an upgrade
	// would spend provider calls to replace text people may have reviewed, and
	// the staleness gate already redrafts when the governing context moves.
	t.configFP = tool.OverlayConfigFingerprint("mt", string(p.Name()), string(cfg.SourceLocale), string(cfg.TargetLocale))
	t.stamps = coreprofile.NewPlacedStamps(coreprofile.Governance{Profile: cfg.Profile, TermRules: cfg.TermRules, Constraints: cfg.Constraints},
		cfg.Placements, string(cfg.TargetLocale))
	// Translate: writes the target locale; source stays read-only.
	t.Produce = t.translate
	return t
}

// translate writes the MT target for one block. Source is read-only (the
// VariantView exposes no source setter). When the source carries inline codes
// it round-trips through RunsSemanticHTML, MT APIs preserve HTML tags
// natively, so semantic tags are the most robust transport for the codes. A
// source holding plurals or selects is translated a sequence at a time
// (tool.TranslateStructures), so every branch is translated and none is lost.
func (t *MTTranslateTool) translate(v tool.VariantView) error {
	// A context file's `translate: false` keeps the text as written.
	if !v.Translatable() || !t.stamps.Translates(constraint.BlockRef{Key: v.Name(), Props: v.Properties()}) {
		return nil
	}

	sourceText := v.SourceText()
	if sourceText == "" {
		return nil
	}
	// While a person's re-draft of one unit is in force, every other unit
	// keeps what it holds and costs no engine call.
	if t.grant.LeavesUndrafted(v.Context(), v.UnitKey()) {
		return nil
	}
	// A unit a reviewer rejected tool.MaxRejections times is not drafted
	// again, unless a person asks for it to be.
	if !t.grant.Redrafts(v.Context(), v.UnitKey()) && t.feedback.ForBlock(v.Context(), v.UnitKey()).Held {
		return nil
	}
	if v.HasTarget(t.targetLocale) && t.grant.KeepsTranslation(v.Context(), v.UnitKey(), t.skipMatched) {
		return nil
	}

	sourceRuns := v.SourceRuns()
	if model.HasStructuredRuns(sourceRuns) || model.RunsHaveInlineCodes(sourceRuns) {
		runs, err := tool.TranslateStructures(sourceRuns, func(seq []model.Run) ([]model.Run, error) {
			return t.translateSequence(v.Context(), seq)
		})
		if t.leftOut.Take(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if t.repeatsRejected(v, model.RunsText(runs)) {
			return nil
		}
		v.SetTargetRuns(t.targetLocale, runs)
		v.StampTargetProvenance(t.targetLocale, model.TargetStatusDraft, t.mtOrigin(v.Context(), v.UnitKey(), constraint.BlockRef{Key: v.Name(), Props: v.Properties()}))
		return nil
	}

	resp, err := t.send(v.Context(), sourceText)
	if t.leftOut.Take(err) {
		return nil
	}
	if err != nil {
		return err
	}

	if t.repeatsRejected(v, resp.Translation) {
		return nil
	}
	v.SetTargetText(t.targetLocale, resp.Translation)
	v.StampTargetProvenance(t.targetLocale, model.TargetStatusDraft, t.mtOrigin(v.Context(), v.UnitKey(), constraint.BlockRef{Key: v.Name(), Props: v.Properties()}))
	return nil
}

// repeatsRejected reports whether text is a draft a reviewer already rejected
// for the unit, by the hash the rejection recorded. Such a draft is not kept:
// the unit stays owed, and the host is told, which counts it towards the
// unit's stop. An engine takes no instructions, so asking again would return
// the same words.
func (t *MTTranslateTool) repeatsRejected(v tool.VariantView, text string) bool {
	fb := t.feedback.ForBlock(v.Context(), v.UnitKey())
	if len(fb.Rejections) == 0 || text == "" {
		return false
	}
	h := state.TargetHash(text)
	for _, r := range fb.Rejections {
		if r.TargetHash != "" && r.TargetHash == h {
			t.grant.ReportRepeated(fb)
			return true
		}
	}
	return false
}

// send asks the engine for text, the finished source of one request. The
// block was redacted before it came here, so its values are placeholders. Text
// that still holds one is not sent (redaction.HeldError).
func (t *MTTranslateTool) send(ctx context.Context, text string) (*mtprovider.TranslateResponse, error) {
	if err := redaction.EgressFrom(ctx).Check(ctx, text); err != nil {
		return nil, err
	}
	resp, err := t.provider.Translate(ctx, mtprovider.TranslateRequest{
		Source:       text,
		SourceLocale: t.sourceLocale,
		TargetLocale: t.targetLocale,
	})
	if err != nil {
		return nil, fmt.Errorf("%s-translate: %w", string(t.provider.Name()), err)
	}
	return resp, nil
}

// translateSequence translates one run sequence that holds no plural or
// select: its text alone, or, when it holds inline codes, through semantic
// HTML.
func (t *MTTranslateTool) translateSequence(ctx context.Context, seq []model.Run) ([]model.Run, error) {
	if !model.RunsHaveInlineCodes(seq) {
		resp, err := t.send(ctx, model.RunsText(seq))
		if err != nil {
			return nil, err
		}
		return []model.Run{model.TextR(resp.Translation)}, nil
	}
	resp, err := t.send(ctx, model.RunsSemanticHTML(seq, t.vocab))
	if err != nil {
		return nil, err
	}
	// Whether a provider honours <code> is the provider's business, and a
	// translated command is worse than an untranslated sentence, so the
	// protected spans are put back rather than asked for.
	translated := model.ParseRunsSemanticHTML(resp.Translation, seq, t.vocab)
	return model.RestoreNonTranslatable(translated, seq), nil
}

// mtOrigin describes a target produced by this MT tool: how it was made (the
// provider) and which context governed it. The engine does not consume the
// context, but a later reader cannot recover it after the fact, the profile is
// edited in place and the terminology carries no version, so it is stamped at
// production time, the same governance half the AI and recycle producers record.
func (t *MTTranslateTool) mtOrigin(ctx context.Context, key string, b constraint.BlockRef) model.Origin {
	st := t.stamps.For(b)
	return model.Origin{
		Kind:               model.OriginMT,
		Engine:             string(t.provider.Name()),
		Profile:            st.ProfileID,
		ProfileVersion:     st.ProfileVersion,
		ContextFingerprint: tool.FeedbackFingerprint(st.ContextFP, t.feedback.ForBlock(ctx, key)),
		VoiceLocale:        st.VoiceLocale,
	}
}

// SessionProcess consults `targets/<locale>` overlays before hitting
// the MT API, same incremental-work story as translate. MT is
// often cheaper than LLMs but still rate-limited and billed per
// request; skipping cached targets avoids both.
func (t *MTTranslateTool) SessionProcess(
	ctx context.Context,
	sess blockstore.Session,
	in <-chan *model.Part,
	out chan<- *model.Part,
) error {
	overlayKind := blockstore.TargetOverlayKind(t.targetLocale)
	caps := sess.Capabilities()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-in:
			if !ok {
				return nil
			}
			if err := t.sessionHandleBlock(ctx, sess, caps.RandomAccess, overlayKind, part); err != nil {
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

func (t *MTTranslateTool) sessionHandleBlock(
	ctx context.Context,
	sess blockstore.Session,
	randomAccess bool,
	overlayKind string,
	part *model.Part,
) error {
	block, ok := part.Resource.(*model.Block)
	if !ok || block == nil || !block.Translatable {
		return nil
	}
	// A translation that stays is not this engine's, so it is not stored as one.
	if block.HasTarget(t.targetLocale) && t.grant.KeepsTranslation(ctx, block.UnitKey(), t.skipMatched) {
		return nil
	}
	if block.ID == "" {
		return tool.WriteAs(ctx, block, t.ToolName, t.translate)
	}
	// Key overlays globally-unique per source file (falls back to the raw id for
	// ad-hoc single-document runs) so multi-file projects don't collide.
	hash := blockstore.OverlayKey(ctx, block.ID, block.SourceText())

	if randomAccess {
		if sc, err := sess.GetOverlay(overlayKind, hash); err == nil && len(sc.Payload) > 0 {
			var cached blockstore.TargetOverlay
			if err := json.Unmarshal(sc.Payload, &cached); err == nil && t.ReusesStoredTarget(ctx, block, cached) {
				cached, _ = cached.For(block, t.targetLocale)
				err := tool.WriteAs(ctx, block, t.ToolName, func(v tool.VariantView) error {
					if len(cached.Runs) > 0 {
						v.SetTargetRuns(t.targetLocale, cached.Runs)
					} else {
						v.SetTargetText(t.targetLocale, cached.TargetText())
					}
					origin := t.mtOrigin(ctx, block.UnitKey(), constraint.BlockOf(block))
					st, fb := t.stamps.For(constraint.BlockOf(block)), t.feedback.ForBlock(ctx, block.UnitKey())
					v.StampTargetProvenance(t.targetLocale, model.TargetStatusDraft, st.Served(origin, cached, fb))
					return nil
				})
				if err != nil {
					return err
				}
				t.reused.Add(1)
				return nil
			}
		}
	}

	if err := tool.WriteAs(ctx, block, t.ToolName, t.translate); err != nil {
		return err
	}

	if target := block.TargetText(t.targetLocale); target != "" {
		if err := blockstore.PutTarget(ctx, sess, block, t.targetLocale, blockstore.TargetOverlay{
			Runs:        block.TargetRuns(t.targetLocale),
			Text:        target,
			Status:      string(model.TargetStatusDraft),
			Provider:    string(t.provider.Name()),
			Config:      blockstore.ReuseConfig(t.configFP, block),
			Source:      blockstore.BlockSourceStamp(block),
			SourceCodes: blockstore.BlockSourceCodes(block),
			Origin:      blockstore.OverlayOrigin(t.mtOrigin(ctx, block.UnitKey(), constraint.BlockOf(block))),
			InPlaceOf:   t.grant.InPlaceOf(ctx, block.UnitKey()),
		}); err != nil {
			return fmt.Errorf("translate: %w", err)
		}
	}
	return nil
}
