package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/governing"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	coreproject "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/memory/leverage"
	"github.com/neokapi/neokapi/terms"
)

// TranslateScopeStore is what the binding reads: the project, stream and
// collection the voice ladder walks, plus the item whose collection places the
// content. store.ContentStore satisfies it.
type TranslateScopeStore interface {
	voicescope.ScopeStore
	GetItem(ctx context.Context, projectID, stream, itemName string) (*store.Item, error)
}

// TranslateBinding is where a server-side AI translation reads its governing
// context from.
//
// One struct for every server-side surface: the interactive editor translate,
// the worker's queued jobs, and the model sweep that measures under the context
// those jobs run with. A translation started from a keystroke and one started
// from the queue carry the same content under the same governance, so both read
// it from here.
//
// Every field is optional. A zero binding produces a bare config, and a store
// that cannot answer leaves its field unset rather than failing the
// translation: the governing context is advisory, and the checks still report
// what the model got wrong.
type TranslateBinding struct {
	// Store reads the project, stream, collection and item.
	Store TranslateScopeStore
	// Voice resolves a bound voice profile id. Nil translates without voice.
	Voice coreprofile.Store
	// WorkspaceDefault is the base rung of the voice ladder: the workspace's
	// own default profile. Nil skips that rung.
	WorkspaceDefault voicescope.WorkspaceDefault
	// Terms holds the concepts the per-locale term rules derive from. Nil
	// translates without terminology.
	Terms terms.Terminology
	// Memory is the workspace content memory. It answers what a block said
	// before, so an edited source carries its settled wording into the prompt
	// instead of being translated afresh. Nil translates without that history.
	Memory memory.ContentMemory

	// Project supplies the source locale and the do-not-translate terms.
	Project *store.Project

	WorkspaceID string
	ProjectID   string
	// Stream scopes the voice ladder and the item read. Empty means "main".
	Stream string
	// ItemName is the item being translated. It names the collection, which is
	// what places the content in the project's context space.
	ItemName string

	TargetLocale     model.LocaleID
	BatchSize        int
	BatchConcurrency int

	// Blocks are the stored blocks this translation drafts. A unit among them
	// that a reviewer rejected is drafted with the rejection's reasons and
	// note (reviewFeedback). Nil drafts without review feedback.
	Blocks []*venue.StoredBlock
}

// BuildTranslateConfig configures server-side translation with:
//   - the voice profile resolved by collection, stream, project or workspace;
//   - per-locale term rules from workspace terms;
//   - do-not-translate terms protected by masking;
//   - content memory scoped to the block's context;
//   - surrounding blocks to help disambiguate short text;
//   - the reviewers' feedback on each rejected unit among b.Blocks.
func BuildTranslateConfig(ctx context.Context, b TranslateBinding) tools.AITranslateConfig {
	var source model.LocaleID
	if b.Project != nil {
		source = b.Project.DefaultSourceLanguage
	}
	col := b.Collection(ctx)

	cfg := tools.AITranslateConfig{
		SourceLocale:     source,
		TargetLocale:     b.TargetLocale,
		BatchSize:        b.BatchSize,
		BatchConcurrency: b.BatchConcurrency,
		Profile:          b.VoiceProfile(ctx, col),
		TermRules:        b.termRules(ctx, source),
		DNT:              ProjectDNTTerms(b.Project),
		// Where this content sits, so the block's history is read from its own
		// place. A wording approved for one collection must not steer another.
		Point: CollectionPoint(col),
		// The block's own previously approved translation, when the corpus
		// holds one and the rules it was approved under still hold.
		Reuse: tools.ReusePrior,
		// The blocks either side, as reference the model reads and does not
		// translate. Both surfaces hand the tool one item's blocks in document
		// order, which is the neighbourhood a reader of the item sees.
		Context:        tools.ContextNeighbours,
		ContextWindow:  tools.DefaultContextWindow,
		ReviewFeedback: b.reviewFeedback(ctx),
		// The constraints the recipe declares at the collection's point, as the
		// push carried them, so a hosted draft fits the limit a local one does.
		Constraints: b.constraints(ctx, col),
		// The points the block entries of the file's context file place some
		// of the item's blocks at, so each such block is drafted and stamped under its own point's
		// governance (coreprofile.PlacedAt), as a checkout drafts it.
		Placements: b.placements(ctx, col, source),
	}
	if provider := b.memoryProvider(); provider != nil {
		cfg.Memory = provider
	}
	return cfg
}

// GoverningFingerprint identifies the resolved voice profile and per-locale
// term rules using coreprofile.GovernanceContext. Producers and reviewers record
// this value so staleness checks use the same context definition.
//
// The value is empty when no voice or terms apply. Resolution is best-effort:
// unavailable stores are omitted without failing the decision.
func (b TranslateBinding) GoverningFingerprint(ctx context.Context) string {
	return b.GoverningFingerprintAt(ctx, b.Collection(ctx), nil)
}

// GoverningFingerprintAt is GoverningFingerprint for content in a collection
// the caller already holds, with extra term rules after the ones in force. An
// impact question asks it with a proposed rule as extra and discards the
// answer, so the fingerprint it predicts is the one an approval would record
// once the rule is in force.
func (b TranslateBinding) GoverningFingerprintAt(ctx context.Context, col *store.Collection, extra []coreprofile.TermRule) string {
	var source model.LocaleID
	if b.Project != nil {
		source = b.Project.DefaultSourceLanguage
	}
	rules := b.termRules(ctx, source)
	if len(extra) > 0 {
		rules = append(slices.Clone(rules), extra...)
	}
	_, _, fingerprint := coreprofile.GovernanceContext(b.VoiceProfile(ctx, col), rules, b.constraints(ctx, col).For(string(b.TargetLocale)))
	return fingerprint
}

// Stamps is the stamp of each block of the item for the target language:
// the governance at the item's point, and for a block a context file's block entry
// places at a point of its own, the governance there (coreprofile.PlacedAt).
// A draft BuildTranslateConfig configures is stamped with it, and a decision
// records it, so the two name one context per block.
func (b TranslateBinding) Stamps(ctx context.Context) *coreprofile.PlacedStamps {
	var source model.LocaleID
	if b.Project != nil {
		source = b.Project.DefaultSourceLanguage
	}
	col := b.Collection(ctx)
	own := coreprofile.Governance{Profile: b.VoiceProfile(ctx, col), TermRules: b.termRules(ctx, source), Constraints: b.constraints(ctx, col)}
	return coreprofile.NewPlacedStamps(own, b.placements(ctx, col, source), string(b.TargetLocale))
}

// placements resolves the points the block entries of the file's context file
// place blocks at, in the stream's governance document
// (project.BlockPlacements): at each, the voice the recipe binds there, the
// term rules of the translation, and the constraint at the point. A document
// whose item places nothing, or a stream with no governance document, has
// none. Resolution is best-effort, like the rest of the binding: a placement
// whose voice cannot be read is drafted without one, and logged.
func (b TranslateBinding) placements(ctx context.Context, col *store.Collection, source model.LocaleID) []coreprofile.Placement {
	if b.Store == nil || b.ProjectID == "" || b.ItemName == "" {
		return nil
	}
	doc, err := store.GovernanceProject(ctx, b.Store, b.ProjectID, b.stream())
	if err != nil || doc == nil {
		return nil
	}
	if withAssets, err := store.WithProjectContextAssets(ctx, b.Store, b.ProjectID, doc); err == nil {
		doc = withAssets
	}
	point := coreproject.GovernancePoint{Path: b.ItemName, At: time.Now().UTC()}
	if col != nil {
		point.Collection = col.Name
	}
	places := doc.BlockPlacements(point)
	if len(places) == 0 {
		return nil
	}
	rules := b.termRules(ctx, source)
	out := make([]coreprofile.Placement, 0, len(places))
	for _, place := range places {
		rc, err := doc.ResolveGovernanceFor(place.At(point))
		if err != nil || rc == nil {
			continue
		}
		out = append(out, coreprofile.Placement{Rules: place.Rules,
			Profile: b.voiceAt(ctx, rc), TermRules: rules, Constraints: rc.Constraints, Point: place.Channel})
	}
	return out
}

// voiceAt is the voice the recipe binds at a resolved point, read from the
// binding's voice store as a checkout reads it (governing.LoadVoice), or nil
// when none is bound or it cannot be read.
func (b TranslateBinding) voiceAt(ctx context.Context, rc *coreproject.ResolvedGovernance) *coreprofile.VoiceProfile {
	if b.Voice == nil {
		return nil
	}
	voice, _, found, err := governing.LoadVoice(ctx, b.Voice, rc, governing.VoiceOptions{})
	if err != nil {
		slog.WarnContext(ctx, "voice profile at a placed point not read; drafting it without voice",
			"project_id", b.ProjectID, "channel", rc.Channel, "error", err)
		return nil
	}
	if !found {
		return nil
	}
	composed, err := governing.ComposeVoice(ctx, voice, rc, "", "", "")
	if err != nil {
		return nil
	}
	return composed
}

// CollectionPoint renders where a collection's content sits, as the content
// memory records it: the product, the channel it ships on, and the collection
// itself, coarsest first.
//
// The three rungs are the ones kapi writes beside every answer it learns from a
// committed translation, so a lookup made from the platform names the same
// place a lookup made from the CLI does. The structural axes travel on the push
// wire in the collection's coordinates (core/project: a profile IS the product
// value, a channel IS the channel value); the channel falls back to the key
// core/profile reads on the collection for a row written before the coordinates
// were declared. A collection that declares nothing renders as the empty point,
// which is the project's default place rather than a missing one.
func CollectionPoint(col *store.Collection) string {
	if col == nil {
		return ""
	}
	channel := col.Context[coreproject.ChannelAxis]
	if channel == "" {
		channel = col.ConnectorConfig[coreprofile.PropertyChannel]
	}
	return memory.NewPoint(col.Context[coreproject.ProductAxis], channel, col.Name)
}

// constraints is the constraint the stream's governance document binds at the
// item's point (store.ItemConstraints).
func (b TranslateBinding) constraints(ctx context.Context, col *store.Collection) constraint.Constraint {
	return store.ItemConstraints(ctx, b.Store, b.ProjectID, b.stream(), col, b.ItemName)
}

// stream is the stream this binding reads, defaulting to main.
func (b TranslateBinding) stream() string {
	if b.Stream == "" {
		return "main"
	}
	return b.Stream
}

// Collection returns the collection the item belongs to, or nil when the item
// names none, is not stored, or cannot be read. A translation never fails
// because its place could not be resolved: it runs at the project's default
// point instead.
func (b TranslateBinding) Collection(ctx context.Context) *store.Collection {
	if b.Store == nil || b.ProjectID == "" || b.ItemName == "" {
		return nil
	}
	item, err := b.Store.GetItem(ctx, b.ProjectID, b.stream(), b.ItemName)
	if err != nil || item == nil || item.CollectionID == "" {
		return nil
	}
	col, err := b.Store.GetCollection(ctx, b.ProjectID, item.CollectionID)
	if err != nil {
		return nil
	}
	return col
}

// VoiceProfile resolves the voice profile this translation carries, through the
// platform's hierarchical ladder scoped to the item's own collection and the
// request's stream. The target locale selects the profile's locale override, so
// a per-locale formality adjustment reaches the prompt.
//
// Returns nil (and logs) on any resolution failure: voice must never fail a
// translation.
func (b TranslateBinding) VoiceProfile(ctx context.Context, col *store.Collection) *coreprofile.VoiceProfile {
	if b.Voice == nil {
		return nil
	}
	scope := voicescope.Scope{
		WorkspaceID: b.WorkspaceID,
		ProjectID:   b.ProjectID,
		Stream:      b.stream(),
		Locale:      b.TargetLocale,
	}
	if col != nil {
		scope.CollectionID = col.ID
	}
	profile, err := voicescope.Resolve(ctx, b.Store, b.WorkspaceDefault, b.Voice, scope)
	if err != nil {
		slog.WarnContext(ctx, "voice profile resolution failed; translating without voice",
			"project_id", b.ProjectID, "error", err)
		return nil
	}
	return profile
}

// VoiceUnresolved says why the voice bound for this translation is left out:
// a binding names a profile the workspace does not hold. It is empty when the
// voice resolves, when nothing is bound, and when resolution failed for
// another reason, which VoiceProfile logs.
func (b TranslateBinding) VoiceUnresolved(ctx context.Context) string {
	if b.Voice == nil {
		return ""
	}
	scope := voicescope.Scope{WorkspaceID: b.WorkspaceID, ProjectID: b.ProjectID, Stream: b.stream(), Locale: b.TargetLocale}
	if col := b.Collection(ctx); col != nil {
		scope.CollectionID = col.ID
	}
	_, err := voicescope.Resolve(ctx, b.Store, b.WorkspaceDefault, b.Voice, scope)
	var unresolved *coreprofile.UnresolvedBindingError
	if !errors.As(err, &unresolved) {
		return ""
	}
	return fmt.Sprintf("the voice profile %q bound at the %s is not held in this workspace", unresolved.ID, unresolved.Tier)
}

// termRules builds the terminology governing this translation from the bound
// terms, via the derivation every server-side surface shares, and the term
// rules the project's recipe declares for the target locale, which the ship
// gate holds the translation to as well (store.RecipeTermRulesOf).
//
// A terms read that fails is logged and leaves the recipe's rules alone:
// terminology must never fail a translation.
func (b TranslateBinding) termRules(ctx context.Context, source model.LocaleID) []coreprofile.TermRule {
	if source == "" || b.TargetLocale == "" {
		return nil
	}
	declared := store.RecipeTermRulesOf(b.Project).For(string(b.TargetLocale))
	if b.Terms == nil {
		return declared
	}
	rules, err := TermRulesFromConcepts(ctx, b.Terms, b.ProjectID, source, b.TargetLocale)
	if err != nil {
		slog.WarnContext(ctx, "terms read failed; translating without terminology",
			"project_id", b.ProjectID, "error", err)
		return declared
	}
	return coreprofile.WithDeclaredTermRules(rules, declared)
}

// memoryProvider wraps the content memory as the provider the framework's
// producers ask, or nil when the run has none.
func (b TranslateBinding) memoryProvider() corememory.Provider {
	if b.Memory == nil {
		return nil
	}
	return leverage.NewProvider(b.Memory).ForProject(b.ProjectID)
}
