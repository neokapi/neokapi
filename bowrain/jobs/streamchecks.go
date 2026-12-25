package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
)

// ErrVoiceUnresolved is the error for a place whose bound voice cannot be
// used, so nothing says whether a translation there passes.
var ErrVoiceUnresolved = errors.New("the voice bound here cannot be used")

// StreamChecks holds the translations of one stream to the checks at their
// places, for a walk over a whole project. It reads the terms once, each item
// once, and each place once: the items of a collection share their terms and
// their voice, and only the limits are an item's own. It is not safe for
// concurrent use.
type StreamChecks struct {
	binding     PointCheckBinding
	projectID   string
	stream      string
	workspaceID string
	// terms are the workspace's terms that apply in the project, in memory.
	terms terms.Terminology
	// governance resolves each item's limits, nil where the stream has none.
	governance *project.KapiProject
	now        time.Time

	items  map[string]string              // item name to collection id
	names  map[string]string              // collection id to name
	places map[streamPlaceKey]streamPlace // what is in force there
}

type streamPlaceKey struct {
	collection string
	locale     model.LocaleID
}

// streamPlace is what a translation is held to in one collection and language.
// checks holds the texts the project keeps (PointChecks.Kept) in place of its
// terms, which mandated and the voice answer for.
type streamPlace struct {
	checks   PointChecks
	mandated []coreprofile.TermRule
	voice    *coreprofile.VoiceProfile
}

// NewStreamChecks reads what the checks of a project's stream share.
func NewStreamChecks(ctx context.Context, b PointCheckBinding, proj *store.Project, stream string) (*StreamChecks, error) {
	c := &StreamChecks{
		projectID: proj.ID, stream: stream, workspaceID: proj.WorkspaceID, now: time.Now().UTC(),
		items: map[string]string{}, names: map[string]string{}, places: map[streamPlaceKey]streamPlace{},
	}
	if b.Terms != nil {
		held, err := b.Terms(ctx)
		if err != nil {
			return nil, fmt.Errorf("check terms: %w", err)
		}
		if c.terms, err = termsInMemory(ctx, held, proj.ID); err != nil {
			return nil, fmt.Errorf("check terms: %w", err)
		}
	}
	// The places are resolved without the terms, which c.terms holds.
	b.Terms = nil
	c.binding = b
	var err error
	if c.governance, err = store.ItemGovernance(ctx, b.Store, proj.ID, stream); err != nil {
		return nil, fmt.Errorf("check constraints: %w", err)
	}
	return c, nil
}

// termsInMemory copies the terms that apply in a project, or returns nil when
// there are none.
func termsInMemory(ctx context.Context, tb terms.Terminology, projectID string) (terms.Terminology, error) {
	if tb == nil {
		return nil, nil
	}
	concepts, err := termscope.View(tb, projectID).Concepts(ctx)
	if err != nil || len(concepts) == 0 {
		return nil, err
	}
	mem := terms.NewInMemoryStore()
	for _, concept := range concepts {
		if err := mem.AddConcept(ctx, concept); err != nil {
			return nil, fmt.Errorf("concept %s: %w", concept.ID, err)
		}
	}
	return mem, nil
}

// Failing names the rule behind each failing finding on a block's translation
// into locale: the standard checks at its place, the item's limits, the terms
// and the voice. A finding about the source text is none of the translation's,
// and an older prompt says nothing about its words, so neither counts here.
//
// A place whose voice cannot be used answers ErrVoiceUnresolved.
func (c *StreamChecks) Failing(ctx context.Context, sb *venue.StoredBlock, locale model.LocaleID) ([]string, error) {
	at, err := c.place(ctx, sb.ItemName, locale)
	if err != nil {
		return nil, err
	}
	findings, err := StandardFindings(ctx, sb.Block, at.checks)
	if err != nil {
		return nil, err
	}
	var failing []string
	for _, f := range findings {
		if f.Fails && !f.Suggested {
			failing = append(failing, f.Category)
		}
	}
	verdict, rule := BlockTermVerdictUnder(ctx, sb.Block, at.checks.SourceLocale, locale, c.terms, at.voice, at.mandated)
	if verdict == store.TermComplianceViolation {
		failing = append(failing, rule.Rule)
	}
	return failing, nil
}

// place is what is in force where an item sits, with the item's own limits.
func (c *StreamChecks) place(ctx context.Context, item string, locale model.LocaleID) (streamPlace, error) {
	collection, ok := c.items[item]
	if !ok {
		row, err := c.binding.Store.GetItem(ctx, c.projectID, c.stream, item)
		if err != nil {
			return streamPlace{}, fmt.Errorf("check item %q: %w", item, err)
		}
		collection = row.CollectionID
		c.items[item] = collection
	}
	key := streamPlaceKey{collection, locale}
	at, ok := c.places[key]
	if !ok {
		checks, err := ResolvePointChecks(ctx, c.binding, c.projectID, c.stream, item, c.workspaceID, locale)
		if err != nil {
			return streamPlace{}, err
		}
		if checks.VoiceUnresolved != "" {
			return streamPlace{}, fmt.Errorf("%w: %s", ErrVoiceUnresolved, checks.VoiceUnresolved)
		}
		at = streamPlace{
			mandated: MandatedTermRules(ctx, c.terms, checks.TermRules, checks.SourceLocale, locale),
			voice:    checks.Voice,
		}
		checks.Kept, checks.TermRules = coreprofile.ProtectedTerms(at.mandated), nil
		at.checks = checks
		c.places[key] = at
	}
	if collection == "" {
		return at, nil
	}
	name, err := c.collectionName(ctx, collection)
	if err != nil {
		return streamPlace{}, err
	}
	at.checks.Constraints = store.GovernanceConstraints(c.governance, name, item, c.now)
	return at, nil
}

func (c *StreamChecks) collectionName(ctx context.Context, id string) (string, error) {
	if name, ok := c.names[id]; ok {
		return name, nil
	}
	col, err := c.binding.Store.GetCollection(ctx, c.projectID, id)
	if err != nil {
		return "", fmt.Errorf("check collection: %w", err)
	}
	c.names[id] = col.Name
	return col.Name, nil
}
