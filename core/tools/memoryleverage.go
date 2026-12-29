package tools

import (
	"errors"
	"fmt"
	"github.com/neokapi/neokapi/core/constraint"
	"strconv"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/edit"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
)

// content-memory leverage property keys stored on Block.Properties.
const (
	PropMemoryMatchScore = "tm-match-score"
	PropMemoryMatchType  = "tm-match-type"
	// PropMemorySegmentMatches records segment-level leverage as "matched/total"
	// (e.g. "3/5") whenever the block carried a multi-segment source
	// segmentation overlay, even when the block target was not filled.
	PropMemorySegmentMatches = "tm-segment-matches"
	// PropMemorySegmentAlts is the annotation key under which the per-segment content memory
	// matches are stored as one AltTranslations collection (each carrying its
	// SegmentIndex).
	PropMemorySegmentAlts = "tm-segment-alts"
	// PropMemoryAltKey is the annotation key for a whole-block content-memory match's
	// AltTranslation (matches the convention used by the memory content memory tool).
	PropMemoryAltKey = "alt-translation"
)

// MemoryLeverageConfig holds configuration for the content-memory leverage tool.
type MemoryLeverageConfig struct {
	TargetLocale model.LocaleID      `json:"target_locale,omitempty"   schema:"-"`
	SourceLocale model.LocaleID      `json:"source_locale,omitempty"   schema:"-"`
	Memory       corememory.Provider `json:"-"                   schema:"-"`

	// Schema-visible properties. There is no score threshold: an exact match
	// or a cosmetic edit of an approved source fills, and nothing else does.
	FillTarget                    bool   `json:"fill_target,omitempty"       schema:"title=Fill Target with Translation,description=Copy an exact match or a cosmetic edit of an approved source into the target content,default=true"`
	FillIfTargetIsEmpty           bool   `json:"fill_if_target_is_empty,omitempty" schema:"title=Only If Target Is Empty,description=Fill the target only when it has no existing content"`
	NoQueryThreshold              int    `json:"no_query_threshold,omitempty" schema:"title=No-Query Threshold,description=Skip content-memory query if existing candidate scores at or above this value (101 = always query),default=101,min=0,max=101"`
	MakeTMX                       bool   `json:"make_tmx,omitempty"          schema:"title=Generate TMX Document,description=Create a TMX file with all leveraged matches"`
	TMXPath                       string `json:"tmx_path,omitempty"         schema:"title=TMX Output Path,description=File path for the generated TMX document,path=file"`
	DowngradeIdenticalBestMatches bool   `json:"downgrade_identical_best_matches,omitempty" schema:"title=Downgrade Identical Exact Matches,description=Reduce score by 1%% when multiple identical exact matches are returned"`

	// Point is where this run's content sits in the project's context space,
	// injected by the flow's bindings. It is a location, not governance: it
	// never enters the context fingerprint, and it is passed to the content
	// memory so a source with more than one approved answer resolves to the
	// approval nearest here rather than to the one the corpus repeats most.
	Point string `json:"point,omitempty" schema:"-"`

	// Profile and TermRules carry the context governing the collection, injected
	// by the flow's bindings. Recycling consults neither for matching. TermRules
	// decide whether a match may fill: one that breaks a rule of the two languages
	// themselves is recorded and left for the drafter (fillBreaksTermRules). A
	// filled target is stamped with both,
	// so a recycled target is as attributable as a freshly translated one. See
	// recycleOrigin for the stamp.
	Profile   *coreprofile.VoiceProfile `json:"-" schema:"-"`
	TermRules []coreprofile.TermRule    `json:"term_rules,omitempty" schema:"-"`

	// Constraints are the length and modality constraints in force at the
	// point, injected by the flow's bindings. They enter the governance stamp
	// resolved for the target language, so a changed limit makes the target
	// stale.
	Constraints constraint.Constraint `json:"constraints,omitzero" schema:"-"`

	// Placements are the points a recipe selector places some of the file's
	// blocks at. A block placed at one is recycled from that point, checked
	// against its term rules and stamped under its governance
	// (coreprofile.PlacedAt).
	Placements []coreprofile.Placement `json:"-" schema:"-"`

	// ReviewFeedback names the units a reviewer rejected a draft of. Only a
	// host grants it (tool.TakeReviewFeedback). Recycling fills none of them:
	// a rejected unit is owed a new draft, and the content memory could only
	// answer it with wording the reviewer has already seen.
	ReviewFeedback tool.ReviewFeedback `json:"-" schema:"-"`
	// Redraft is the host's grant when a person asked for one unit to be
	// drafted again: recycling leaves that unit to the drafting step, as it
	// leaves a rejected one.
	Redraft tool.ReviewFeedbackGrant `json:"-" schema:"-"`
	// Approved is the host's grant of the approved and edited translations in
	// the files (tool.ReviewFeedbackGrant.Approved and Edited). Recycling fills a
	// unit's own before it reads the content memory. It also has the translations
	// that somebody made outside kapi (Found), which keepFound fills.
	Approved tool.ReviewFeedbackGrant `json:"-" schema:"-"`

	// Governing context resolved once at construction from Profile + TermRules
	// and stamped onto every filled target's Origin.
	profileID      string
	profileVersion string
	contextFP      string
	voiceLocale    model.LocaleID
	// fillRules are the rules a fill must keep (coreprofile.OwnTermRules).
	fillRules []coreprofile.TermRule
	// placed holds the configs built for placed blocks (at), one per
	// distinct governance.
	placed *placedConfigs
	// indexes finds the term rules that can apply to a text
	// (fillBreaksTermRules).
	indexes *TermRuleIndexes
}

// placedConfigs is the configs a recycle run built for its placed blocks.
type placedConfigs struct {
	mu sync.Mutex
	by map[string]*MemoryLeverageConfig
}

// at returns the config a block is recycled under: c for a block at the
// file's own point, and for a block a recipe selector places elsewhere a copy
// governed by that point (coreprofile.PlacedAt), built once per run.
func (c *MemoryLeverageConfig) at(b constraint.BlockRef) *MemoryLeverageConfig {
	if len(c.Placements) == 0 {
		return c
	}
	own := coreprofile.Governance{Profile: c.Profile, TermRules: c.TermRules, Constraints: c.Constraints, Point: c.Point}
	g, key := coreprofile.PlacedAt(own, c.Placements, b)
	if key == "" {
		return c
	}
	c.placed.mu.Lock()
	defer c.placed.mu.Unlock()
	if p, ok := c.placed.by[key]; ok {
		return p
	}
	p := &MemoryLeverageConfig{}
	*p = *c
	p.Profile, p.TermRules, p.Constraints, p.Point = g.Profile, g.TermRules, g.Constraints, g.Point
	p.Placements, p.placed = nil, nil
	p.profileID, p.profileVersion, p.contextFP = g.Context(string(p.TargetLocale))
	p.voiceLocale = g.Profile.ResolvedLocale()
	p.fillRules = coreprofile.OwnTermRules(p.TermRules)
	c.placed.by[key] = p
	return p
}

// recycleOrigin describes a target filled from content memory: how it was made
// (this tool) and, resolved at fill time from the context governing the
// collection now, not inherited from the matched entry, what governed it.
//
// The fingerprint is the CURRENT context's, deliberately. A recycled fill
// asserts the matched entry as a valid target under the governance in force now,
// so it must fall stale when that governance moves; carrying the entry's
// original approving fingerprint would make the recycled target immune to drift
// against the profile that actually governs it. That fingerprint is also not
// available here, a memory lookup returns a source/target/score, not the Origin
// of the decision that first approved the entry, so resolving at fill time is
// both the correct semantics and the only reachable one.
func (c *MemoryLeverageConfig) recycleOrigin() model.Origin {
	return model.Origin{
		Kind:               model.OriginMemory,
		Tool:               "recycle",
		Profile:            c.profileID,
		ProfileVersion:     c.profileVersion,
		ContextFingerprint: c.contextFP,
		VoiceLocale:        c.voiceLocale,
	}
}

// ToolName returns the tool name this config applies to.
func (c *MemoryLeverageConfig) ToolName() string { return "recycle" }

// Reset restores default values.
func (c *MemoryLeverageConfig) Reset() {
	c.TargetLocale = ""
	c.SourceLocale = ""
	c.Memory = nil
	// Recycle fills an exact match or a cosmetic edit (a trailing period, an
	// added comma, a capitalised word) and nothing scored below them. A
	// substantive change reaches the translate step as the block's prior
	// version instead: host/flow.go supplies prompt.Context.Prior from the
	// project's content memory, under reuse: prior.
	c.FillTarget = true
	c.FillIfTargetIsEmpty = false
	c.NoQueryThreshold = 101
	c.MakeTMX = false
	c.TMXPath = ""
	c.DowngradeIdenticalBestMatches = false
	c.Point = ""
	c.Profile = nil
	c.TermRules = nil
	c.Constraints = constraint.Constraint{}
	c.Placements = nil
	c.profileID = ""
	c.profileVersion = ""
	c.contextFP = ""
	c.voiceLocale = ""
	c.fillRules = nil
	c.placed = nil
}

// Validate checks configuration validity.
func (c *MemoryLeverageConfig) Validate() error {
	if c.TargetLocale.IsEmpty() {
		return errors.New("recycle: TargetLocale is required")
	}
	if c.Memory == nil {
		return errors.New("recycle: Memory is required")
	}
	return nil
}

// NewMemoryLeverageFromConfig creates a content-memory leverage tool from a config map.
func NewMemoryLeverageFromConfig(config map[string]any, targetLang string) (tool.Tool, error) {
	cfg := &MemoryLeverageConfig{}
	cfg.Reset()
	// The voice profile is injected by the flow bindings as a live pointer, not a
	// serializable value, so it is lifted out before ApplyConfig's JSON round-trip.
	// Lifted before ApplyConfig's JSON round trip, like the voice profile below:
	// both are live values rather than data, so neither survives it.
	if m, ok := config[corememory.ConfigKey].(corememory.Provider); ok {
		cfg.Memory = m
		delete(config, corememory.ConfigKey)
	}
	// SourceLocale is schema:"-" so ApplyConfig will not populate it, and a
	// lookup with an empty source locale matches nothing (WHERE locale = ?).
	// The host knows it; this is where it arrives.
	if src, ok := config[corememory.SourceLocaleKey].(string); ok && src != "" {
		cfg.SourceLocale = model.LocaleID(src)
		delete(config, corememory.SourceLocaleKey)
	}

	var profile *coreprofile.VoiceProfile
	if pf, ok := config["profile"].(*coreprofile.VoiceProfile); ok {
		profile = pf
		delete(config, "profile")
	}
	placements, _ := config[coreprofile.PlacementsConfigKey].([]coreprofile.Placement)
	delete(config, coreprofile.PlacementsConfigKey)
	feedback, err := tool.TakeReviewFeedback(config)
	if err != nil {
		return nil, fmt.Errorf("recycle config: %w", err)
	}
	cfg.ReviewFeedback = feedback.Units
	cfg.Redraft = tool.ReviewFeedbackGrant{Redraft: feedback.Redraft}
	cfg.Approved = tool.ReviewFeedbackGrant{Approved: feedback.Approved, Edited: feedback.Edited, Found: feedback.Found, InFiles: feedback.InFiles}
	if err := schema.ApplyConfig(config, cfg); err != nil {
		return nil, fmt.Errorf("recycle config: %w", err)
	}
	cfg.Profile = profile
	if rules := coreprofile.TypedTermRules(config); rules != nil {
		cfg.TermRules = rules
	}
	cfg.Placements = placements
	if targetLang != "" {
		cfg.TargetLocale = model.LocaleID(targetLang)
	}
	if cfg.Memory == nil {
		// A run with no content memory. The null provider answers every
		// question with "no", so the tool needs no special case for it.
		cfg.Memory = corememory.NullProvider{}
	}
	return NewMemoryLeverageTool(cfg), nil
}

// NewMemoryLeverageTool creates the recycle tool, which pre-fills targets from
// a content memory: an approved answer for the same source, or for a cosmetic
// edit of it. A config built without Reset has FillTarget unset and records
// matches without filling.
func NewMemoryLeverageTool(cfg *MemoryLeverageConfig) *tool.BaseTool {
	cfg.profileID, cfg.profileVersion, cfg.contextFP = coreprofile.GovernanceContext(cfg.Profile, cfg.TermRules, cfg.Constraints.For(string(cfg.TargetLocale)))
	cfg.voiceLocale = cfg.Profile.ResolvedLocale()
	cfg.fillRules = coreprofile.OwnTermRules(cfg.TermRules)
	cfg.placed = &placedConfigs{by: map[string]*MemoryLeverageConfig{}}
	cfg.indexes = &TermRuleIndexes{}

	t := &tool.BaseTool{
		ToolName:        "recycle",
		ToolDescription: "Pre-fills translations from content memory: exact matches and cosmetic edits of an approved source",
		Cfg:             cfg,
	}
	// Translate: recycle writes a target translation from content memory; source is read-only.
	t.Produce = func(v tool.VariantView) error {
		if !v.Translatable() {
			return nil
		}

		// Translate-after hold: skip a block whose source is below the active
		// translate_after level. The leading translate-after stage marked it, and an
		// un-settled source must not be recycled into a target either. No-op when
		// the gate is off or the source cleared (marker absent).
		if v.Property(model.PropSourceHeld) == "1" {
			return nil
		}

		// A block a recipe selector places at a point of its own is recycled
		// from there, under that point's term rules, and stamped with its
		// governance.
		conf := t.Cfg.(*MemoryLeverageConfig).at(constraint.BlockRef{Key: v.Name(), Props: v.Properties()})
		if conf.Memory == nil {
			return nil
		}
		if fb := conf.ReviewFeedback.ForBlock(v.Context(), v.UnitKey()); len(fb.Rejections) > 0 || fb.Held {
			return nil
		}
		if conf.Redraft.Redrafts(v.Context(), v.UnitKey()) {
			return nil
		}

		sourceText := v.SourceText()
		if sourceText == "" {
			return nil
		}

		if fillApproved(conf, v) || keepFound(conf, v) {
			return nil
		}

		// Check no-query threshold: skip content memory query if an existing match scores at/above.
		if conf.NoQueryThreshold <= 101 {
			if existing, ok := v.Annotations()[string(model.AnnoMemoryMatch)].(*MemoryMatchAnnotation); ok && existing.Score >= conf.NoQueryThreshold {
				return nil
			}
		}

		// Segment-aware path: when the block carries a multi-segment source
		// segmentation overlay, leverage the content memory sentence by sentence (content-memory stores
		// segment pairs) and assemble the block target from the per-segment
		// translations. This recovers leverage for multi-sentence (prose) blocks
		// that would never match the sentence-keyed content memory as one unit. Handled and
		// filled here only when every segment matches; otherwise it records
		// partial leverage and falls through so a later stage translates the
		// whole block. Single-segment blocks (most software-localization
		// strings) skip this and use the whole-block path below unchanged.
		if leverageSegments(conf, v) {
			return nil
		}

		// Structure-aware path first. A block form carries the source's inline
		// codes, so a block with icon or markup runs scores 100 only against an
		// entry with the same code structure. The fill keeps the entry's runs as
		// model objects, and the answer is classified against the source it was
		// approved for.
		if leverageBlock(conf, v) {
			return nil
		}

		// Flattened fallback, for entries stored without inline codes. It keys
		// differently, so it can reach what the block form cannot, and it fills
		// on the same rule: an exact match or a cosmetic edit.
		leverageText(conf, v, sourceText)
		return nil
	}
	return t
}

// recordWholeBlockMatch records a whole-block content-memory hit the same auditable way as
// the segment path. The match is attached as an AltTranslation annotation
// (source/target runs, score, match type, provenance) whether or not it fills.
// A filled target is committed as a Target carrying `tm` provenance, the score
// and draft status. The summary properties serve quick gating.
//
// The text path keys on the *flattened* source (inline codes contribute no
// characters), so a code-bearing block can match a legacy entry that was stored
// without codes. Its translation is a bare text run, so filling it would drop
// every placeholder the source carries. Such a match is recorded as a candidate
// for review but never filled, see fillWouldDropCodes.
func recordWholeBlockMatch(v tool.VariantView, conf *MemoryLeverageConfig, translation string, m corememory.Match, score int) {
	targetRuns := []model.Run{{Text: &model.TextRun{Text: translation}}}
	matchType, propType := matchKind(m)
	v.AddAltTranslation(&model.AltTranslation{
		Source:    v.SourceRuns(),
		Target:    targetRuns,
		Locale:    conf.TargetLocale,
		Origin:    "tm",
		Score:     float64(score) / 100,
		MatchType: matchType,
		ToolID:    "recycle",
	})
	if !m.Ambiguous && shouldFillTarget(conf, v, editOf(m)) && !fillWouldDropCodes(v, targetRuns) && !fillBreaksTermRules(conf, v, targetRuns) {
		v.SetEdition(model.Variant(conf.TargetLocale), model.Edition{
			Runs:   targetRuns,
			Status: model.Status(model.TargetStatusDraft),
			Origin: conf.recycleOrigin(),
			Score:  float64(score) / 100,
		})
	}
	v.Annotate(string(model.AnnoMemoryMatch), &MemoryMatchAnnotation{Score: score, Type: propType})
}

// editOf is how a match's source differs from the source its answer was
// approved for. An exact match differs in nothing, whether or not its provider
// said so.
func editOf(m corememory.Match) edit.Kind {
	if m.Edit == "" && m.Exact {
		return edit.None
	}
	return m.Edit
}

// matchKind names a match on the alt-translation it is recorded as and on the
// tm-match annotation: exact, or a cosmetic edit of an approved source.
func matchKind(m corememory.Match) (model.MatchType, string) {
	if m.Exact {
		return model.MatchExact, "exact"
	}
	return model.MatchFuzzy, "cosmetic"
}

// fillWouldDropCodes reports whether committing candidate as v's target would
// lose inline codes the source carries, a dropped `{count}`, `{name}` or icon
// placeholder.
//
// A recycled target whose placeholder set differs from its source's loses
// content: the string renders with a hole where a number or a filename
// belongs, and nothing downstream signals it. Every leverage fill is gated on
// this, leaving such a block untranslated so the locale falls back to source.
//
// The same holds for text the source keeps as written, the inside of a code
// span: an entry whose target changed it (model.MissingProtectedText) would
// put a rewritten command in the block.
func fillWouldDropCodes(v tool.VariantView, candidate []model.Run) bool {
	return model.DiffRunCodes(v.SourceRuns(), candidate).Lossy() ||
		len(model.MissingProtectedText(v.SourceRuns(), candidate)) > 0
}

// fillBreaksTermRules reports whether committing candidate as v's target would
// break a term rule governing the block: the source uses a ruled term and the
// candidate holds none of the renderings the rule accepts, or the candidate
// changes a do-not-translate term. It applies term-check to the texts the ship
// gate reads, and a rule that only warns never prevents a fill.
//
// A rule with a word from a language beneath prevents no fill either
// (coreprofile.OwnTermRules). The content memory has what was approved for the
// region itself, and an approved translation is not drafted again because its
// language has a word it lacks. The gate reports it.
func fillBreaksTermRules(conf *MemoryLeverageConfig, v tool.VariantView, candidate []model.Run) bool {
	if len(conf.fillRules) == 0 {
		return false
	}
	errs, _ := TermCheckRunViolations(&TermCheckConfig{
		TermRules:    conf.fillRules,
		SourceLocale: conf.SourceLocale,
		TargetLocale: conf.TargetLocale,
		Indexes:      conf.indexes,
	}, v.SourceRuns(), candidate)
	return len(errs) > 0
}

// fillApproved fills v with the translation in its own file that was approved or
// edited, and reports whether it did. The content memory answers for a source
// text wherever it occurs, so a wording approved for another file could take
// this one's place. The guards of a recycled match hold here too: a translation
// without the source's codes, or one that breaks a term rule, is left to the
// steps after it.
func fillApproved(conf *MemoryLeverageConfig, v tool.VariantView) bool {
	approved := conf.Approved.ApprovedFor(v.Context(), v.UnitKey())
	if len(approved) == 0 {
		// Nobody has judged an edit, so one that lost a placeholder written as
		// text is left to the steps after it too.
		approved = conf.Approved.EditedFor(v.Context(), v.UnitKey())
		if !PlaceholdersCarried(v.SourceText(), model.RunsText(approved)) {
			return false
		}
	}
	return fillFromFile(conf, v, approved)
}

// fillFromFile fills v with runs, the translation that its own file has, and
// reports whether it did. The guards of a recycled match hold here too.
func fillFromFile(conf *MemoryLeverageConfig, v tool.VariantView, runs []model.Run) bool {
	if len(runs) == 0 || !shouldFillTarget(conf, v, edit.None) ||
		fillWouldDropCodes(v, runs) || fillBreaksTermRules(conf, v, runs) {
		return false
	}
	v.SetEdition(model.Variant(conf.TargetLocale), model.Edition{
		Runs:   model.CloneRuns(runs),
		Status: model.Status(model.TargetStatusDraft),
		Origin: conf.recycleOrigin(),
		Score:  1,
	})
	return true
}

// keepFound fills v with the translation that somebody made outside kapi before
// kapi first read its file (tool.ReviewFeedbackGrant.Found), and reports whether
// it did. Nobody approved that translation, so one that somebody approved for the
// same source takes its place. Any other answer of the content memory does not,
// because nobody chose it for this block. A translation whose placeholders are not
// the ones of the source fails the placeholder check, and is left to the steps
// after it.
func keepFound(conf *MemoryLeverageConfig, v tool.VariantView) bool {
	found := conf.Approved.FoundFor(v.Context(), v.UnitKey())
	if len(found) == 0 || !samePlaceholders(conf, v, found) {
		return false
	}
	if m, ok := lookupBlock(conf, v); ok && chosenInstead(conf, v, m, found) {
		return false
	}
	return fillFromFile(conf, v, found)
}

// chosenInstead reports whether the content memory's answer m takes the place of
// found, a translation that nobody approved. It is an exact answer with other
// words that somebody approved for this source and language in the files
// (tool.ReviewFeedbackGrant.InFiles), and that can be filled.
func chosenInstead(conf *MemoryLeverageConfig, v tool.VariantView, m corememory.Match, found []model.Run) bool {
	if m.Ambiguous || m.Unfit || editOf(m) != edit.None || model.RunsText(m.TargetRuns) == model.RunsText(found) {
		return false
	}
	return conf.Approved.InFiles[tool.FilePairKey(v.SourceRuns(), m.TargetRuns)] &&
		samePlaceholders(conf, v, m.TargetRuns) &&
		model.DiffRunCodes(v.SourceRuns(), m.TargetRuns).Balanced() &&
		len(model.MissingProtectedText(v.SourceRuns(), m.TargetRuns)) == 0 &&
		!fillBreaksTermRules(conf, v, m.TargetRuns)
}

// samePlaceholders reports whether translation has the placeholders of v's source,
// each as often, as the placeholder check compares them.
func samePlaceholders(conf *MemoryLeverageConfig, v tool.VariantView, translation []model.Run) bool {
	return len(PlaceholderParityProblems(conf.TargetLocale, v.SourceText(), model.RunsText(translation))) == 0
}

// lookupBlock returns the content memory's answer for v, by its source with the
// inline codes.
func lookupBlock(conf *MemoryLeverageConfig, v tool.VariantView) (corememory.Match, bool) {
	block := &model.Block{
		ID:           v.ID(),
		Translatable: true,
		SourceLocale: v.SourceLocale(),
	}
	block.SetSourceRuns(v.SourceRuns())
	for key, payload := range v.Annotations() {
		block.SetAnno(key, payload)
	}
	return conf.Memory.Lookup(v.Context(), corememory.Request{
		Block:  block,
		Source: conf.SourceLocale,
		Target: conf.TargetLocale,
		Point:  conf.Point,
	})
}

// leverageBlock performs the structure-aware whole-block leverage. It returns
// true when it has handled the block (filled, or recorded and left for the
// drafter), so the caller skips the text path. It returns false when there is
// no block-level answer, when the answer's inline codes do not line up with
// the source's, or when the answer breaks a term rule; the text path can still
// recover a legacy entry stored without codes.
//
// Fill semantics differ from the text path in two ways:
//   - the target is written as the matched entry's Run sequence, so paired
//     codes and placeholders survive as model objects;
//   - an Ambiguous match (several full-score exacts with differing targets)
//     is recorded as a candidate and never filled, and the text path is
//     skipped too, because it would settle the tie by arbitrary pick.
//
// Every candidate is recorded as an alt-translation before the fill decision.
func leverageBlock(conf *MemoryLeverageConfig, v tool.VariantView) bool {
	m, found := lookupBlock(conf, v)
	if !found || len(m.TargetRuns) == 0 {
		return false
	}

	matchType, propType := matchKind(m)
	targetRuns := model.CloneRuns(m.TargetRuns)
	v.AddAltTranslation(&model.AltTranslation{
		Source:    v.SourceRuns(),
		Target:    targetRuns,
		Locale:    conf.TargetLocale,
		Origin:    "tm",
		Score:     float64(m.Score) / 100,
		MatchType: matchType,
		ToolID:    "recycle",
	})
	v.Annotate(string(model.AnnoMemoryMatch), &MemoryMatchAnnotation{Score: m.Score, Type: propType})
	if m.Unfit || !model.DiffRunCodes(v.SourceRuns(), targetRuns).Balanced() {
		// The entry's inline codes do not line up with the block's source.
		// Either direction disqualifies the fill: extra codes would inject
		// foreign markup, missing codes would silently drop a placeholder the
		// reader needs (the plain tier matches on flattened text, so an entry
		// stored without codes matches a code-bearing source at near-exact
		// score). The candidate stays recorded above so a reviewer can repair
		// it; the block itself falls through to the text path, which keys
		// differently and may recover a legacy entry, under the same guard.
		return false
	}
	if len(model.MissingProtectedText(v.SourceRuns(), targetRuns)) > 0 {
		// The entry rewrote a code span or other text the source keeps as
		// written. Recorded above for a reviewer, never filled.
		return false
	}
	if m.Ambiguous {
		// Recorded as a candidate only. Handled: the text path would
		// resolve the same tie by arbitrary pick.
		return true
	}
	if kind := editOf(m); !shouldFillTarget(conf, v, kind) {
		// A substantive edit is a final refusal: the text path would ask the
		// same corpus about the same words. Any other refusal (an answer the
		// provider did not classify, a target already present) lets the
		// differently keyed text path try, under the same rule.
		return kind == edit.Substantive
	}
	if fillBreaksTermRules(conf, v, targetRuns) {
		// The match breaks a term rule governing the block. The candidate stays
		// recorded for a reviewer and the block is left for the drafter. The text
		// path may still find a differently keyed entry, held to the same rules.
		return false
	}
	v.SetEdition(model.Variant(conf.TargetLocale), model.Edition{
		Runs:   targetRuns,
		Status: model.Status(model.TargetStatusDraft),
		Origin: conf.recycleOrigin(),
		Score:  float64(m.Score) / 100,
	})
	return true
}

// leverageSegments attempts sentence-level content-memory leverage over a
// multi-segment block. It returns true when it has fully handled the block
// (every segment has an exact match or a cosmetic edit and, if permitted, the
// assembled target was written), so the caller should stop. It returns false,
// leaving the block for whole-block leverage and any later translation stage,
// when the block has no usable multi-segment overlay or when at least one
// segment has no such answer.
//
// Assembly preserves inter-segment text by requiring the segment spans to be
// contiguous (their concatenation reproduces the source); when they are not
// (gaps the overlay does not cover), it records partial leverage but does not
// fill, so nothing is silently dropped.
func leverageSegments(conf *MemoryLeverageConfig, v tool.VariantView) bool {
	if v.SourceSegmentation() == nil {
		return false
	}
	n := v.SourceSegmentCount()
	if n < 2 {
		return false
	}

	segTexts := make([]string, n)
	translations := make([]string, n)
	minScore := 101
	matched := 0
	allExact := true
	// kind is the edit the assembled target answers: none while every segment
	// is identical to its approved source, cosmetic once one is a cosmetic
	// edit, and empty when a segment's answer was not classified.
	kind := edit.None
	for seg := range v.SourceSegments(model.LayerPrimary) {
		i := seg.Index()
		segRuns := seg.SourceRuns()
		segTexts[i] = model.RunsText(segRuns)
		if seg.Ignorable() {
			// The content between segments (white space, a code around them)
			// is kept as it is in the target, and is not looked up.
			translations[i] = segTexts[i]
			matched++
			continue
		}
		if segTexts[i] == "" {
			// An empty segment (e.g. a span of only ignorable runs) is treated
			// as a trivial match so it never blocks assembly; nothing to record.
			translations[i] = segTexts[i]
			matched++
			continue
		}
		m, found := conf.Memory.Lookup(v.Context(), corememory.Request{
			Text:     segTexts[i],
			Source:   conf.SourceLocale,
			Target:   conf.TargetLocale,
			Point:    conf.Point,
			Verbatim: true,
		})
		if !found || m.Ambiguous {
			allExact = false
			continue
		}
		tr := model.RunsText(m.TargetRuns)
		translations[i] = tr
		matched++
		score := m.Score
		if m.Exact {
			score = 100
			if conf.DowngradeIdenticalBestMatches {
				score = 99
			}
		}
		if !m.Exact || score < 100 {
			allExact = false
		}
		switch k := editOf(m); {
		case !k.SafeToFill():
			kind = ""
		case k == edit.Cosmetic && kind == edit.None:
			kind = edit.Cosmetic
		}
		if score < minScore {
			minScore = score
		}
		mt, _ := matchKind(m)
		annotateSegmentMatch(v, conf, i, segRuns, tr, score, mt)
	}

	// Always record segment-level leverage for visibility (editor, AI, reports),
	// even when the block target is not filled. The per-segment matches above are
	// recorded as alt-translation annotations regardless of fill, so partial
	// leverage is never lost.
	segMatches := strconv.Itoa(matched) + "/" + strconv.Itoa(n)
	v.Annotate(string(model.AnnoMemoryMatch), &MemoryMatchAnnotation{SegmentMatches: segMatches})

	if matched < n {
		// Partial leverage: leave the block for a later whole-block translation
		// stage. We deliberately do not write a half-translated target here;
		// per-segment fill (mixing content memory and MT within one block) needs
		// segment-aligned target storage and is a separate change. The matched
		// segments survive as alt-translation annotations for that stage / the
		// editor to consume.
		return false
	}

	// Every segment matched. Assemble only when the spans are contiguous, so the
	// concatenated translations reproduce a faithful whole-block target.
	if strings.Join(segTexts, "") != v.SourceText() {
		return false
	}

	if minScore == 101 {
		minScore = 100 // all segments were empty/trivial
	}
	matchType := "segmented-cosmetic"
	if allExact {
		matchType = "segmented-exact"
	}
	assembled := []model.Run{{Text: &model.TextRun{Text: strings.Join(translations, "")}}}
	// The per-segment TM lookups key on flattened segment text, so the
	// assembled target is plain text: it cannot carry any inline code the
	// source has. Filling it would drop them (see fillWouldDropCodes); the
	// segment matches stay recorded as alt-translations either way.
	if shouldFillTarget(conf, v, kind) && !fillWouldDropCodes(v, assembled) && !fillBreaksTermRules(conf, v, assembled) {
		// Commit a target edition carrying provenance and score, not an opaque
		// string: a content memory pre-fill is a reviewable draft assembled from segment
		// matches, so a reviewer/tool can see it came from content memory and at what score.
		v.SetEdition(model.Variant(conf.TargetLocale), model.Edition{
			Runs:   assembled,
			Status: model.Status(model.TargetStatusDraft),
			Origin: conf.recycleOrigin(),
			Score:  float64(minScore) / 100,
		})
	}
	v.Annotate(string(model.AnnoMemoryMatch), &MemoryMatchAnnotation{Score: minScore, Type: matchType, SegmentMatches: segMatches})
	return true
}

// annotateSegmentMatch records a per-segment content-memory hit as an AltTranslation
// annotation anchored by its source runs and segment index, so the leverage is
// auditable and partial matches survive even when the block target is not
// filled. The annotation key carries the segment index; the annotation itself
// carries the matched source/target, score (0-1), match type, and provenance.
func annotateSegmentMatch(v tool.VariantView, conf *MemoryLeverageConfig, idx int, srcRuns []model.Run, translation string, score int, mt model.MatchType) {
	v.AppendAltUnder(PropMemorySegmentAlts, &model.AltTranslation{
		Source:       srcRuns,
		Target:       []model.Run{{Text: &model.TextRun{Text: translation}}},
		Locale:       conf.TargetLocale,
		Origin:       "tm",
		Score:        float64(score) / 100,
		MatchType:    mt,
		ToolID:       "recycle",
		SegmentIndex: idx,
	})
}

// shouldFillTarget decides whether to copy an answer into the target.
//
// The edit kind decides, and no score does. An exact match or a cosmetic edit
// fills however it scores: a full stop on a button label scores 91, and the
// words have not moved. Anything else is refused however high it scores: a
// negation on a long sentence scores 95, and filling it writes the translation
// of the opposite meaning under a badge that stops anyone looking. An answer
// whose provider did not classify it is not filled either.
func shouldFillTarget(conf *MemoryLeverageConfig, v tool.VariantView, kind edit.Kind) bool {
	if !conf.FillTarget || !kind.SafeToFill() {
		return false
	}
	if conf.FillIfTargetIsEmpty {
		// Only fill if target is empty.
		if v.HasTarget(conf.TargetLocale) && v.TargetText(conf.TargetLocale) != "" {
			return false
		}
	}
	return true
}

// leverageText is the flattened fallback: the corpus asked by text rather than
// by block.
//
// It exists for entries stored without inline codes, which a block form cannot
// reach because it matches over runs. The answer is plain text, so a block
// whose source carries inline codes is never filled from it
// (fillWouldDropCodes). It asks at the run's point, and fills on the same rule
// as the block path: an exact match or a cosmetic edit.
func leverageText(conf *MemoryLeverageConfig, v tool.VariantView, sourceText string) bool {
	m, found := conf.Memory.Lookup(v.Context(), corememory.Request{
		Text:     sourceText,
		Source:   conf.SourceLocale,
		Target:   conf.TargetLocale,
		Point:    conf.Point,
		Verbatim: true,
	})
	if !found {
		return false
	}
	score := m.Score
	if m.Exact {
		// The same text, matched plainly. This is not a discount on labour but
		// a guarantee that one string does not render two ways.
		score = 100
		if conf.DowngradeIdenticalBestMatches {
			score = 99
		}
	}
	recordWholeBlockMatch(v, conf, model.RunsText(m.TargetRuns), m, score)
	return true
}
