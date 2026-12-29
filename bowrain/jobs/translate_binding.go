package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/core/ai/tools"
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
// Every field is optional. A zero binding governs nothing and produces a bare
// config. A store that is wired in and cannot answer is an error (Resolve): a
// translation made without the voice or the terms that hold for it would carry a
// stamp of a context that never applied to it.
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

// GoverningContext is what governs the translation of one item into one
// language: the voice, the term rules and the constraints at the item's point,
// the points some of its blocks are placed at, and where the content sits.
//
// A translation resolves it once (TranslateBinding.Resolve), before it recycles
// or drafts anything. The rules recycling answers to, the prompt and the stamp of
// a draft are all taken from that one value, so none of them names a context
// another did not have. A change of the voice or the terms while the
// translation runs does not matter: it finishes under the value it began with,
// and its drafts are stamped with that one.
type GoverningContext struct {
	coreprofile.Governance
	Source model.LocaleID
	Target model.LocaleID
	// Placements are the points the block entries of the file's context file
	// place some of the item's blocks at, each with its own governance.
	Placements []coreprofile.Placement
	// Place is where the content sits, as the content memory records it
	// (CollectionPoint).
	Place string
	// LeftOut names each thing that is bound here and does not govern the
	// translation, with the reason and what puts it right: a voice the workspace
	// does not hold or whose own rule cannot be used, or the rules at a point of
	// kapi.yaml that does not resolve. Empty means that everything bound here is
	// in the value.
	LeftOut []string
}

// Stamps is the stamp of each block of the item: the governance at the item's
// point, and for a block a context file's block entry places at a point of its
// own, the governance there (coreprofile.PlacedAt). A draft BuildTranslateConfig
// configures is stamped with it, and a decision records it, so the two name one
// context per block.
func (g GoverningContext) Stamps() *coreprofile.PlacedStamps {
	return coreprofile.NewPlacedStamps(g.Governance, g.Placements, string(g.Target))
}

// Fingerprint identifies the voice, the term rules and the constraints at the
// item's point (coreprofile.GovernanceContext), with extra term rules after the
// ones in force. An impact question asks it with a proposed rule as extra and
// discards the answer, so the fingerprint it predicts is the one an approval
// would record once the rule is in force.
func (g GoverningContext) Fingerprint(extra ...coreprofile.TermRule) string {
	return g.Stamp(extra...).ContextFP
}

// Stamp is the stamp of the context, with extra rules after the ones in force.
func (g GoverningContext) Stamp(extra ...coreprofile.TermRule) coreprofile.Stamp {
	return coreprofile.StampOf(coreprofile.Governance{Profile: g.Profile, TermRules: slices.Concat(g.TermRules, extra), Constraints: g.Constraints}, string(g.Target))
}

// ContextUnreadError reports a part of the governing context that could not be
// read. Its text names the part and the project and never carries what the store
// answered, which Unwrap has.
type ContextUnreadError struct {
	// Part is what could not be read, as a sentence names it: "the terms", "the
	// voice profile \"formal\" bound at the project".
	Part string
	// Project is the project's name.
	Project string
	Err     error
}

func (e *ContextUnreadError) Error() string {
	return fmt.Sprintf("%s could not be read for the project %q", e.Part, e.Project)
}

func (e *ContextUnreadError) Unwrap() error { return e.Err }

// ContextUnread returns the part of the governing context err says could not be
// read, or nil when err is about something else.
func ContextUnread(err error) *ContextUnreadError {
	unread, _ := errors.AsType[*ContextUnreadError](err)
	return unread
}

// unread is the error for a part of the governing context that could not be
// read. The log has what the store answered.
func (b TranslateBinding) unread(ctx context.Context, part string, err error) error {
	name := b.ProjectID
	if b.Project != nil && b.Project.Name != "" {
		name = b.Project.Name
	}
	slog.WarnContext(ctx, "governing context not read",
		"project_id", b.ProjectID, "stream", b.stream(), "item", b.ItemName, "part", part, "error", err)
	return &ContextUnreadError{Part: part, Project: name, Err: err}
}

// TermsUnread is the error of a binding whose terms could not be opened.
func (b TranslateBinding) TermsUnread(ctx context.Context, err error) error {
	return b.unread(ctx, "the terms", err)
}

// Resolve reads what governs the translation of the item into the target
// language. The answer is complete, or an error (ContextUnreadError). A project
// without terms, an item in no collection, a stream without a row of its own
// and a point with no voice are answers: there is nothing to read there.
func (b TranslateBinding) Resolve(ctx context.Context) (GoverningContext, error) {
	col, err := b.Collection(ctx)
	if err != nil {
		return GoverningContext{}, err
	}
	return b.ResolveAt(ctx, col)
}

// ResolveAt is Resolve for content in a collection the caller already holds.
func (b TranslateBinding) ResolveAt(ctx context.Context, col *store.Collection) (GoverningContext, error) {
	g := GoverningContext{Target: b.TargetLocale, Place: CollectionPoint(col)}
	if b.Project != nil {
		g.Source = b.Project.DefaultSourceLanguage
	}
	voice, why, err := b.voice(ctx, col)
	if err != nil {
		return GoverningContext{}, err
	}
	g.Profile = voice
	leftOut := []string{why}
	if g.TermRules, err = b.termRules(ctx, g.Source); err != nil {
		return GoverningContext{}, err
	}
	doc, err := store.ItemGovernance(ctx, b.Store, b.ProjectID, b.stream())
	if err != nil {
		return GoverningContext{}, b.unread(ctx, "the kapi.yaml of the stream", err)
	}
	collection := ""
	if col != nil {
		collection = col.Name
	}
	if doc != nil {
		point := coreproject.GovernancePoint{Collection: collection, Path: b.ItemName, At: time.Now().UTC()}
		unresolved, err := b.rulesAt(ctx, &g, doc, point)
		if err != nil {
			return GoverningContext{}, err
		}
		leftOut = append(leftOut, unresolved...)
	}
	leftOut = slices.DeleteFunc(leftOut, func(why string) bool { return why == "" })
	slices.Sort(leftOut)
	g.LeftOut = slices.Compact(leftOut)
	return g, nil
}

// rulesAt puts into g what doc, the stream's kapi.yaml, binds at the item's
// point: the constraints there, and the governance of each point the block
// entries of the file's context file place some of its blocks at. leftOut says
// what is bound and not in g. Reading a stored kapi.yaml checks every reference
// in it, so a point that does not resolve is a defect: g goes without its rules
// and leftOut names the point.
func (b TranslateBinding) rulesAt(ctx context.Context, g *GoverningContext, doc *coreproject.KapiProject, point coreproject.GovernancePoint) (leftOut []string, err error) {
	unresolved := func(whose string, err error) {
		leftOut = append(leftOut, fmt.Sprintf("%s cannot be resolved (%v); correct kapi.yaml and push it", whose, err))
	}
	if rc, err := doc.ResolveGovernanceFor(point); err != nil {
		unresolved("the limits for this file", err)
	} else {
		g.Constraints = rc.Constraints
	}
	if b.ItemName == "" {
		return leftOut, nil
	}
	for _, place := range doc.BlockPlacements(point) {
		rc, err := doc.ResolveGovernanceFor(place.At(point))
		if err != nil {
			unresolved(fmt.Sprintf("the rules for the texts named under %q", place.Field), err)
			continue
		}
		voice, why, err := b.voiceAt(ctx, rc)
		if err != nil {
			return nil, err
		}
		leftOut = append(leftOut, why)
		g.Placements = append(g.Placements, coreprofile.Placement{Rules: place.Rules,
			Profile: voice, TermRules: g.TermRules, Constraints: rc.Constraints, Point: place.Channel})
	}
	return leftOut, nil
}

// BuildTranslateConfig configures a server-side translation of the item from
// the context that governs it, with:
//   - the voice, the term rules and the constraints in force there, and the
//     governance of the blocks placed at a point of their own;
//   - do-not-translate terms protected by masking;
//   - content memory scoped to the block's context;
//   - surrounding blocks to help disambiguate short text;
//   - the reviewers' feedback on each rejected unit among b.Blocks.
func BuildTranslateConfig(ctx context.Context, b TranslateBinding, g GoverningContext) tools.AITranslateConfig {
	cfg := tools.AITranslateConfig{
		SourceLocale:     g.Source,
		TargetLocale:     g.Target,
		BatchSize:        b.BatchSize,
		BatchConcurrency: b.BatchConcurrency,
		Profile:          g.Profile,
		TermRules:        g.TermRules,
		DNT:              ProjectDNTTerms(b.Project),
		// Where this content sits, so the block's history is read from its own
		// place. A wording approved for one collection must not steer another.
		Point: g.Place,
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
		Constraints: g.Constraints,
		// Each placed block is drafted and stamped under its own point's
		// governance (coreprofile.PlacedAt), as a checkout drafts it.
		Placements: g.Placements,
	}
	if provider := b.memoryProvider(); provider != nil {
		cfg.Memory = provider
	}
	return cfg
}

// voiceAt is the voice the recipe binds at a resolved point, read from the
// binding's voice store as a checkout reads it (governing.LoadVoice), nil when
// none is bound. leftOut says why a bound one cannot be used.
func (b TranslateBinding) voiceAt(ctx context.Context, rc *coreproject.ResolvedGovernance) (voice *coreprofile.VoiceProfile, leftOut string, err error) {
	if b.Voice == nil {
		return nil, "", nil
	}
	voices := voicescope.InWorkspace(b.Voice, b.WorkspaceID)
	bound, _, found, err := governing.LoadVoice(ctx, voices, rc, governing.VoiceOptions{})
	place := "a point of its own"
	if rc.Channel != "" {
		place = fmt.Sprintf("the channel %q", rc.Channel)
	}
	switch {
	case errors.Is(err, governing.ErrVoiceProfileNotFound):
		return nil, "a voice profile bound at " + place + " is not in this workspace; the next push from the project's kapi.yaml sends it again", nil
	case err != nil:
		return nil, "", b.unread(ctx, "the voice profile bound at "+place, err)
	case !found:
		return nil, "", nil
	}
	if voice, err = governing.ComposeVoice(ctx, bound, rc, "", "", ""); err != nil {
		return nil, fmt.Sprintf("the voice profile %q bound at %s has a rule that cannot be used; correct the voice (%v)", bound.Name, place, err), nil
	}
	return voice, "", nil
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

// stream is the stream this binding reads, defaulting to main.
func (b TranslateBinding) stream() string {
	if b.Stream == "" {
		return "main"
	}
	return b.Stream
}

// Collection returns the collection the item belongs to, or nil when the item
// names none or is not stored. One that cannot be read is an error: the content
// sits somewhere, and the project's default point would answer with another
// place's voice, rules and history.
func (b TranslateBinding) Collection(ctx context.Context) (*store.Collection, error) {
	if b.Store == nil || b.ProjectID == "" || b.ItemName == "" {
		return nil, nil
	}
	item, err := b.Store.GetItem(ctx, b.ProjectID, b.stream(), b.ItemName)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, b.unread(ctx, fmt.Sprintf("the collection of %q", b.ItemName), err)
	case item == nil || item.CollectionID == "":
		return nil, nil
	}
	col, err := b.Store.GetCollection(ctx, b.ProjectID, item.CollectionID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, b.unread(ctx, fmt.Sprintf("the collection of %q", b.ItemName), err)
	}
	return col, nil
}

// voice resolves the voice profile this translation carries, through the
// platform's hierarchical ladder scoped to the item's own collection and the
// request's stream. The target locale selects the profile's locale override, so
// a per-locale formality adjustment reaches the prompt. It is nil when nothing
// is bound. leftOut says why a bound one cannot be used (voicescope.LeftOut): the
// translation then runs without a voice.
func (b TranslateBinding) voice(ctx context.Context, col *store.Collection) (voice *coreprofile.VoiceProfile, leftOut string, err error) {
	if b.Voice == nil {
		return nil, "", nil
	}
	scope := voicescope.Scope{
		WorkspaceID: b.WorkspaceID,
		ProjectID:   b.ProjectID,
		Project:     b.Project,
		Stream:      b.stream(),
		Collection:  col,
		Locale:      b.TargetLocale,
	}
	collection := ""
	if col != nil {
		scope.CollectionID, collection = col.ID, col.Name
	}
	voice, err = voicescope.Resolve(ctx, b.Store, b.WorkspaceDefault, b.Voice, scope)
	if err == nil {
		return voice, "", nil
	}
	if why := voicescope.LeftOut(err, collection); why != "" {
		return nil, why + "; " + voicescope.Remedy(err, collection), nil
	}
	return nil, "", b.unread(ctx, voicescope.Named(err, collection), err)
}

// termRules builds the terminology governing this translation from the bound
// terms, via the derivation every server-side surface shares, and the term
// rules the project's recipe declares for the target locale, which the ship
// gate holds the translation to as well (store.RecipeTermRulesOf).
func (b TranslateBinding) termRules(ctx context.Context, source model.LocaleID) ([]coreprofile.TermRule, error) {
	if source == "" || b.TargetLocale == "" {
		return nil, nil
	}
	declared := store.RecipeTermRulesOf(b.Project).For(string(b.TargetLocale))
	if b.Terms == nil {
		return declared, nil
	}
	rules, err := TermRulesFromConcepts(ctx, b.Terms, b.ProjectID, source, b.TargetLocale)
	if err != nil {
		return nil, b.unread(ctx, "the terms", err)
	}
	return coreprofile.WithDeclaredTermRules(rules, declared), nil
}

// memoryProvider wraps the content memory as the provider the framework's
// producers ask, or nil when the run has none.
func (b TranslateBinding) memoryProvider() corememory.Provider {
	if b.Memory == nil {
		return nil
	}
	return leverage.NewProvider(b.Memory).ForProject(b.ProjectID)
}
