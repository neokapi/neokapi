// Package tools provides additional tools for the neokapi pipeline.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/imageops"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/pseudo"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
)

// PseudoConfig holds configuration for the pseudo-translation tool.
type PseudoConfig struct {
	ExpansionPercent int            `json:"expansion_percent,omitempty" schema:"title=Expansion Percent,description=Extra padding percentage added to simulate translation expansion (0 = no padding),default=0,min=0"`
	Prefix           string         `json:"prefix,omitempty"           schema:"title=Prefix,description=Characters prepended before each translated block"`
	Suffix           string         `json:"suffix,omitempty"           schema:"title=Suffix,description=Characters appended after each translated block"`
	TargetLocale     model.LocaleID `json:"target_locale,omitempty"     schema:"-"`
	// TermRules is the project's terminology, the same key and shape every
	// governed step takes. Only the do-not-translate rules are read here: a
	// product name has to come through the probe intact, or every string that
	// mentions one reads as a bug. A rule with a replacement is a translation
	// decision and has nothing to say about a locale that is not a language.
	TermRules []profile.TermRule `json:"term_rules,omitempty" schema:"-"`
}

// ToolName returns the tool name this config applies to.
func (c *PseudoConfig) ToolName() string { return "pseudo-translate" }

// Reset restores default values.
func (c *PseudoConfig) Reset() {
	c.ExpansionPercent = 0
	c.Prefix = "\u2592 "
	c.Suffix = " \u2592"
	c.TargetLocale = ""
	c.TermRules = nil
}

// Validate checks configuration validity.
func (c *PseudoConfig) Validate() error {
	if c.ExpansionPercent < 0 {
		return errors.New("pseudo: ExpansionPercent must be >= 0")
	}
	if c.TargetLocale.IsEmpty() {
		return errors.New("pseudo: TargetLocale is required")
	}
	return nil
}

// PseudoTranslateSchema returns the auto-generated schema for the pseudo-translate tool.
func PseudoTranslateSchema() *schema.ComponentSchema {
	return schema.FromStruct(&PseudoConfig{}, schema.ToolMeta{
		ID:          "pseudo-translate",
		Category:    schema.CategoryTranslation,
		DisplayName: "Pseudo Translate",
		Description: "Generate pseudo-translations for localization testing",
		Requires:    []string{schema.RequiresTargetLanguage},
	})
}

// NewPseudoTranslateFromConfig creates a pseudo-translate tool from a config map.
func NewPseudoTranslateFromConfig(config map[string]any, targetLang string) (tool.Tool, error) {
	var cfg PseudoConfig
	// Start from the declared defaults so an explicitly empty prefix or suffix
	// in the config map overrides them. Applying onto a zero struct cannot tell
	// "the caller asked for no markers" from "the caller said nothing".
	cfg.Reset()
	if err := schema.ApplyConfig(config, &cfg); err != nil {
		return nil, fmt.Errorf("pseudo-translate config: %w", err)
	}
	if targetLang != "" {
		cfg.TargetLocale = model.LocaleID(targetLang)
	}
	return NewPseudoTranslateTool(&cfg), nil
}

// NewPseudoTranslateTool creates a new pseudo-translation tool.
// It replaces ASCII characters with accented equivalents, wraps text
// with brackets, and adds padding for string length testing.
// PseudoTranslateTool implements both tool.Tool (via embedded
// tool.BaseTool) and tool.SessionTool. When the executor opens a
// session, SessionProcess routes through it: for each block we
// check a `targets/<locale>` overlay first (skip if present), emit
// the pseudo-translated block, and write an overlay so downstream
// sessions can see the target without re-running the tool. When
// there's no session (pure streaming callers), BaseTool.Process
// handles the work unchanged.
type PseudoTranslateTool struct {
	*tool.BaseTool
	cfg *PseudoConfig
	// root is the project directory, when the run has one (SetProjectRoot).
	// One tool serves every file of a run, and the runner sets the root for
	// each file it starts, so the field is read and written atomically.
	root atomic.Pointer[string]
}

// SetProjectRoot sets the project directory. An image Media that names its
// bytes by URI is then read only when the URI lies beneath it.
func (t *PseudoTranslateTool) SetProjectRoot(root string) { t.root.Store(&root) }

// projectRoot is the directory SetProjectRoot set, or "" when none was.
func (t *PseudoTranslateTool) projectRoot() string {
	if root := t.root.Load(); root != nil {
		return *root
	}
	return ""
}

// Compile-time assertion: this type satisfies SessionTool.
var _ tool.SessionTool = (*PseudoTranslateTool)(nil)

// NewPseudoTranslateTool creates a new pseudo-translation tool.
// It replaces ASCII characters with accented equivalents, wraps text
// with brackets, and adds padding for string length testing.
// The caller owns the defaults: cfg is taken as given, including empty markers.
// Reset() declares what unset means, and the callers that cannot tell set from
// unset apply it themselves.
func NewPseudoTranslateTool(cfg *PseudoConfig) *PseudoTranslateTool {
	base := &tool.BaseTool{
		ToolName:        "pseudo-translate",
		ToolDescription: "Generates pseudo-translations for testing localization readiness",
		Cfg:             cfg,
	}
	// Media: pseudo-localize images (a clearly-visible watermark + color wash) so
	// a swapped/localized image is unmistakable in a UI or build — the visual
	// analog of the text transform. Non-image media passes through.
	t := &PseudoTranslateTool{BaseTool: base, cfg: cfg}
	base.HandleMediaFn = func(part *model.Part) (*model.Part, error) {
		pseudoLocalizeMedia(part, cfg, t.projectRoot())
		return part, nil
	}
	// Translate: pseudo-translate writes a target; source is read-only.
	base.Produce = func(v tool.VariantView) error {
		if !v.Translatable() {
			return nil
		}
		runs := v.SourceRuns()
		if !hasPseudoText(runs) {
			return nil
		}
		if shouldWalkRuns(runs, cfg) {
			targetRuns := pseudoTranslateRuns(runs, cfg)
			v.SetTargetRuns(cfg.TargetLocale, targetRuns)
		} else {
			sourceText := v.SourceText()
			if sourceText == "" {
				return nil
			}
			v.SetTargetText(cfg.TargetLocale, pseudoTranslate(sourceText, cfg))
		}
		// Pseudo output is a placeholder, not a real translation: stamp it
		// `draft` so coverage/ship gates never count it as `translated`. It takes
		// no governing context and carries no Profile/ContextFingerprint — there is
		// nothing for it to be stale against, so the governance half of Origin is
		// deliberately left empty (unlike AI/MT/recycle).
		v.StampTargetProvenance(cfg.TargetLocale, model.TargetStatusDraft, model.Origin{Tool: cfg.ToolName()})
		return nil
	}
	return t
}

// hasPseudoText reports whether a block has text to pseudo-translate. A block
// of whitespace and inline codes alone is left untranslated: wrapping it in
// markers would put text where the document has none, and a reader can then
// see different structure when the output is read again (an HTML layout
// element between two blocks becomes part of one mixed-content block).
func hasPseudoText(runs []model.Run) bool {
	return strings.TrimSpace(model.RunsText(runs)) != ""
}

// applyPseudo runs the deterministic pseudo-translation on a block
// part. Factored out so SessionProcess can call it after checking
// the overlay cache. It writes through a tool view, as the dispatched
// handler does.
func applyPseudo(ctx context.Context, part *model.Part, conf *PseudoConfig) (*model.Part, error) {
	block, ok := part.Resource.(*model.Block)
	if !ok {
		return part, nil
	}
	if !block.Translatable {
		return part, nil
	}
	runs := block.SourceRuns()
	if !hasPseudoText(runs) {
		return part, nil
	}
	err := tool.WriteAs(ctx, block, conf.ToolName(), func(v tool.VariantView) error {
		if shouldWalkRuns(runs, conf) {
			// Pseudo-translate text runs in place, leaving paired
			// codes and placeholders untouched (inline markup is
			// protected).
			v.SetTargetRuns(conf.TargetLocale, pseudoTranslateRuns(runs, conf))
		} else {
			sourceText := v.SourceText()
			if sourceText == "" {
				return nil
			}
			v.SetTargetText(conf.TargetLocale, pseudoTranslate(sourceText, conf))
		}
		v.StampTargetProvenance(conf.TargetLocale, model.TargetStatusDraft, model.Origin{Tool: conf.ToolName()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return part, nil
}

// SessionProcess reads prior targets/<locale> overlays to skip
// already-translated blocks, runs the pseudo translator, and writes
// the target back as an overlay so subsequent sessions can consult
// it.
func (t *PseudoTranslateTool) SessionProcess(
	ctx context.Context,
	sess blockstore.Session,
	in <-chan *model.Part,
	out chan<- *model.Part,
) error {
	overlayKind := pseudoOverlayKind(t.cfg.TargetLocale)
	caps := sess.Capabilities()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-in:
			if !ok {
				return nil
			}
			if err := t.processOne(ctx, sess, caps.RandomAccess, overlayKind, part); err != nil {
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

func (t *PseudoTranslateTool) processOne(
	ctx context.Context,
	sess blockstore.Session,
	randomAccess bool,
	overlayKind string,
	part *model.Part,
) error {
	block, ok := part.Resource.(*model.Block)
	if !ok || block == nil || !block.Translatable {
		// Pass through unchanged.
		_, err := applyPseudo(ctx, part, t.cfg)
		return err
	}
	if block.ID == "" {
		_, err := applyPseudo(ctx, part, t.cfg)
		return err
	}
	// Key overlays globally-unique per source file (falls back to the raw id for
	// ad-hoc single-document runs) so multi-file projects don't collide.
	hash := blockstore.OverlayKey(ctx, block.ID, block.SourceText())

	// Consult existing overlay when the provider supports random
	// access. If one exists, hydrate the block from it and skip the
	// translator.
	configFP := pseudoConfigFingerprint(t.cfg)
	stamp := blockstore.BlockSourceStamp(block)
	if randomAccess {
		if sc, err := sess.GetOverlay(overlayKind, hash); err == nil && len(sc.Payload) > 0 {
			var cached pseudoCache
			if err := json.Unmarshal(sc.Payload, &cached); err == nil && cached.Target != "" && cached.Config == configFP && cached.Source == stamp {
				return tool.WriteAs(ctx, block, t.cfg.ToolName(), func(v tool.VariantView) error {
					v.SetTargetText(t.cfg.TargetLocale, cached.Target)
					v.StampTargetProvenance(t.cfg.TargetLocale, model.TargetStatusDraft, model.Origin{Tool: t.cfg.ToolName()})
					return nil
				})
			}
		}
	}

	if _, err := applyPseudo(ctx, part, t.cfg); err != nil {
		return err
	}

	// Write the freshly-computed target back as an overlay so future
	// runs can skip the work. Pure text cache — runs-level targets
	// round-trip through the block model itself.
	if target := block.TargetText(t.cfg.TargetLocale); target != "" {
		payload, err := json.Marshal(pseudoCache{Target: target, Config: configFP, Source: stamp})
		if err != nil {
			return fmt.Errorf("pseudo-translate: encode overlay: %w", err)
		}
		if err := sess.PutOverlay(blockstore.Overlay{
			Kind:      overlayKind,
			BlockHash: hash,
			Payload:   payload,
		}); err != nil {
			// Ignore read-only stores (e.g. FormatReaderStore) — the
			// in-flight block already carries the target; the overlay
			// write is best-effort caching for next time.
			if !errors.Is(err, blockstore.ErrReadOnly) {
				return fmt.Errorf("pseudo-translate: write overlay: %w", err)
			}
		}
	}
	return nil
}

// pseudoOverlayKind returns the "targets/<locale>" kind used for the
// overlay written by pseudo-translate. Shared with AI translate /
// MT translate so any locale target is discoverable under one key.
func pseudoOverlayKind(locale model.LocaleID) string {
	return blockstore.TargetOverlayKind(locale)
}

// pseudoCache is the JSON payload stored in a pseudo-translate
// overlay. Small and focused; richer fields (runs, provenance) are
// a follow-up.
type pseudoCache struct {
	Target string `json:"target"`
	// Config is the tool-config fingerprint at write time; a cached target is
	// reused only when it matches the current config (prefix/suffix/expansion/
	// locale), so changing the pseudo style re-runs rather than serving stale.
	Config string `json:"config,omitempty"`
	// Source is the stamp of the source the target was made from
	// (blockstore.BlockSourceStamp), the field a merge reads from a
	// targets/<locale> overlay (blockstore.TargetOverlay.Source). A cached
	// target is reused only while it names the block's source.
	Source string `json:"source,omitempty"`
}

// pseudoConfigFingerprint hashes the pseudo settings that change a block's
// output — every field of the config does — so the session overlay cache reuses
// a cached target only when the style is unchanged.
func pseudoConfigFingerprint(cfg *PseudoConfig) string {
	return tool.OverlayConfigFingerprint(
		"pseudo",
		strconv.Itoa(cfg.ExpansionPercent),
		cfg.Prefix,
		cfg.Suffix,
		string(cfg.TargetLocale),
	)
}

// pseudoLocalizeMedia pseudo-localizes an image Media part in place: it replaces
// the image with a clearly-visible watermarked variant (tint + border + band)
// and pseudo-translates the alt-text. It is best-effort: non-image media, or a
// transform/decode failure, leaves the part unchanged. Bytes come from the
// Media's own content (inline or deferred) or, for a URI reference, the
// source file. The file is read here because pseudo-localization is an
// explicit pixel transform, distinct from the OCR path that keeps image bytes
// out of the host. The URI is content, so with a project root it must lie
// beneath the root.
func pseudoLocalizeMedia(part *model.Part, cfg *PseudoConfig, root string) {
	m, ok := part.Resource.(*model.Media)
	if !ok || m == nil || !isImageMedia(m) {
		return
	}
	var data []byte
	switch {
	case m.HasContent():
		b, err := m.Bytes()
		if err != nil {
			return
		}
		data = b
	case m.URI != "":
		b, err := rootpath.ReadFileWithin(root, m.URI)
		if err != nil {
			return
		}
		data = b
	}
	if len(data) == 0 {
		return
	}
	out, err := imageops.PseudoLocalize(data, imageops.PseudoOptions{})
	if err != nil {
		return
	}
	// The watermarked image replaces whatever the slice pointed at, so any
	// deferred accessor into the source document is now stale.
	m.Data = out
	m.Open = nil
	m.MimeType = "image/png"
	m.Size = int64(len(out))
	if m.Properties == nil {
		m.Properties = map[string]string{}
	}
	m.Properties["pseudo"] = "true"
	if m.AltText != "" {
		m.AltText = pseudoTranslate(m.AltText, cfg)
	}
}

// isImageMedia reports whether a Media part is a raster image (by MIME type, or
// by filename extension as a fallback).
func isImageMedia(m *model.Media) bool {
	if strings.HasPrefix(m.MimeType, "image/") {
		return true
	}
	name := strings.ToLower(m.Filename)
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif"} {
		if strings.HasSuffix(name, ext) {
			return true
		}
	}
	return false
}

// shouldWalkRuns reports whether a block has to go through the run walk instead
// of the shortcut that flattens it to one string.
//
// The walk is the capable route: it is the only one that can leave part of a
// block alone. Flattening is an optimization for a block with nothing to
// preserve, and a project that declares do-not-translate terms has something to
// preserve in any sentence that might name one.
//
// It lives in one function because the decision is made in two places — the
// tool's Produce and its streaming block handler — and they disagreed: a
// heading naming the product came out mangled while the same name in a
// paragraph beside a code span survived.
func shouldWalkRuns(runs []model.Run, cfg *PseudoConfig) bool {
	return runsHaveInline(runs) || len(dntTerms(cfg)) > 0
}

// runsHaveInline reports whether the run sequence contains any
// non-text run (placeholder, paired code, subblock reference, or
// structured plural/select construct). Used by pseudo-translate to
// pick between the text-only fast path and the Run-walker path.
func runsHaveInline(runs []model.Run) bool {
	for _, r := range runs {
		if r.Text == nil {
			return true
		}
		// A sequence of nothing but text runs still has to go the run route
		// when one of them is protected. The text route flattens the block to
		// SourceText() and mangles the lot, which loses the marking without a
		// trace — a table cell reading "`docker compose up` + `make dev-server`"
		// is all text runs, and that is how those commands reached the docs site
		// mangled while the same span in a sentence survived.
		if r.Text.NoTranslate {
			return true
		}
	}
	return false
}

// pseudoOptions is the shared transform's configuration for this tool's
// settings: the above-accent style of the qps locale, with the configured
// markers, expansion and do-not-translate terms.
func pseudoOptions(cfg *PseudoConfig) pseudo.Options {
	return pseudo.Options{
		Style:            pseudo.Above,
		Prefix:           cfg.Prefix,
		Suffix:           cfg.Suffix,
		ExpansionPercent: cfg.ExpansionPercent,
		DoNotTranslate:   dntTerms(cfg),
	}
}

// pseudoTranslateRuns pseudo-translates a run sequence through the shared
// transform: text runs are accented, every other run passes through, and the
// markers wrap the whole sequence once.
func pseudoTranslateRuns(runs []model.Run, cfg *PseudoConfig) []model.Run {
	return pseudo.Runs(runs, pseudoOptions(cfg))
}

// pseudoTranslate pseudo-translates a single string with no inline runs.
func pseudoTranslate(text string, cfg *PseudoConfig) string {
	return pseudo.Text(text, pseudoOptions(cfg))
}

// dntTerms collects the do-not-translate strings from the project's term rules,
// longest first so a term that contains another is matched whole: "neokapi"
// before "kapi", or the probe would protect four letters of it and mangle the
// rest.
func dntTerms(cfg *PseudoConfig) []string {
	if cfg == nil || len(cfg.TermRules) == 0 {
		return nil
	}
	var out []string
	for _, rule := range cfg.TermRules {
		if rule.DoNotTranslate && rule.Term != "" {
			out = append(out, rule.Term)
		}
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}
