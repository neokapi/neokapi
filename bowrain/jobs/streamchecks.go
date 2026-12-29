package jobs

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// ErrVoiceUnresolved is the error for a place whose bound voice cannot be
// used, so nothing says whether a translation there passes.
var ErrVoiceUnresolved = errors.New("the voice bound here cannot be used")

// StreamChecks holds the translations and the sources of one stream to the
// checks at their places, for a walk over a whole project. It reads the terms once, each item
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

	indexes coretools.TermRuleIndexes // shared by the term checks of the places

	sources map[string]sourcePlace // collection id to what its sources are held to

	// source is the project's source language.
	source model.LocaleID
	// whole is true after ReadSources: items and sources are complete, so
	// settling a source makes no query.
	whole bool
	// unread is why SettleSource could not read the rules at the first place
	// where it could not. The log has one line for it.
	unread error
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
	mandated *coretools.TermCheckConfig
	voice    *coreprofile.VoiceProfile
}

// sourcePlace is what the source texts of one collection are held to, and a
// digest of the terms and the voice among it.
type sourcePlace struct {
	checks PointChecks
	rules  string
	// err is why the place could not be read, for a place ReadSources read.
	err error
}

// NewStreamChecks reads what the checks of a project's stream share.
func NewStreamChecks(ctx context.Context, b PointCheckBinding, proj *store.Project, stream string) (*StreamChecks, error) {
	c := &StreamChecks{
		projectID: proj.ID, stream: stream, workspaceID: proj.WorkspaceID, now: time.Now().UTC(),
		items: map[string]string{}, names: map[string]string{}, places: map[streamPlaceKey]streamPlace{},
		sources: map[string]sourcePlace{}, source: proj.DefaultSourceLanguage,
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
	verdict, rule, err := BlockTermVerdictUnder(ctx, sb.Block, c.terms, at.voice, at.mandated)
	if err != nil {
		return nil, err
	}
	if verdict == store.TermComplianceViolation {
		failing = append(failing, rule.Rule)
	}
	return failing, nil
}

// place is what is in force where an item sits, with the item's own limits.
func (c *StreamChecks) place(ctx context.Context, item string, locale model.LocaleID) (streamPlace, error) {
	collection, err := c.collectionOf(ctx, item)
	if err != nil {
		return streamPlace{}, err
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
		mandated, err := MandatedTermRules(ctx, c.terms, checks.TermRules, checks.SourceLocale, locale)
		if err != nil {
			return streamPlace{}, err
		}
		at = streamPlace{
			mandated: &coretools.TermCheckConfig{TermRules: mandated, SourceLocale: checks.SourceLocale, TargetLocale: locale, Indexes: &c.indexes},
			voice:    checks.Voice,
		}
		checks.Kept, checks.TermRules = coreprofile.ProtectedTerms(mandated), nil
		at.checks = checks
		c.places[key] = at
	}
	at.checks.Constraints, err = c.limits(ctx, item, collection)
	return at, err
}

// ReadItems reads the collection of every item of the stream at once, for a
// walk over the whole of it. A walk over some items reads each as it comes.
func (c *StreamChecks) ReadItems(ctx context.Context) error {
	items, err := c.binding.Store.ListItems(ctx, c.projectID, c.stream)
	if err != nil {
		return fmt.Errorf("check items: %w", err)
	}
	for _, it := range items {
		c.items[it.Name] = it.CollectionID
	}
	return nil
}

// ReadSources reads the rules for the sources of every item of the stream.
// SettleSource makes no query after it. When the rules of a place cannot be
// read, ReadSources still succeeds, and the sources there are not settled.
func (c *StreamChecks) ReadSources(ctx context.Context) error {
	if err := c.ReadItems(ctx); err != nil {
		return err
	}
	// One item stands for its collection. A text without one is held to what
	// is in force for the project.
	in := map[string]string{"": ""}
	for item, collection := range c.items {
		if collection != "" {
			in[collection] = item
		}
	}
	for collection, item := range in {
		if _, err := c.sourceAt(ctx, item, collection, c.source); err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			c.sources[collection] = sourcePlace{err: err}
		}
	}
	c.whole = true
	return nil
}

// collectionOf is the id of the collection an item sits in.
func (c *StreamChecks) collectionOf(ctx context.Context, item string) (string, error) {
	if collection, ok := c.items[item]; ok {
		return collection, nil
	}
	if c.whole {
		return "", fmt.Errorf("check item %q: %w", item, sql.ErrNoRows)
	}
	row, err := c.binding.Store.GetItem(ctx, c.projectID, c.stream, item)
	if err != nil {
		return "", fmt.Errorf("check item %q: %w", item, err)
	}
	c.items[item] = row.CollectionID
	return row.CollectionID, nil
}

// SettleSource gives a block the status its source earns under the checks
// (store.SettleSource) and the wording rules in force at its item's place: the
// rules SourceFindings reports by. A voice that is bound there and cannot be
// used says nothing about the text, so it holds nothing.
//
// A source whose rules cannot be read is not settled and keeps what it holds,
// so one that was held stays held, and one nothing has judged at its present
// wording is not ready (store.SourceReady) until a later run judges it. That is
// logged once.
func (c *StreamChecks) SettleSource(ctx context.Context, sb *venue.StoredBlock) {
	wording, err := c.sourceWording(ctx, sb)
	if err != nil {
		if c.unread == nil {
			c.unread = err
			slog.WarnContext(ctx, "settle source: the rules at an item's place could not be read",
				"project", c.projectID, "stream", c.stream, "item", sb.ItemName, "error", err)
		}
		return
	}
	store.SettleSource(ctx, sb, wording...)
}

// sourceWording is what the wording rules at the block's place find in its
// source text.
func (c *StreamChecks) sourceWording(ctx context.Context, sb *venue.StoredBlock) ([]check.Finding, error) {
	// A text outside a collection, or stored without an item, sits at the
	// project's own place.
	item, collection := "", ""
	if sb.ItemName != "" {
		var err error
		collection, err = c.collectionOf(ctx, sb.ItemName)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if collection != "" {
			item = sb.ItemName
		}
	}
	at, err := c.sourceAt(ctx, item, collection, c.source)
	if err != nil || (at.checks.Voice == nil && at.checks.Terms == nil) {
		return nil, err
	}
	return vocabularyFindings(ctx, sb.Block, at.checks)
}

// limits are an item's own length limits.
func (c *StreamChecks) limits(ctx context.Context, item, collection string) (constraint.Constraint, error) {
	if collection == "" {
		return constraint.Constraint{}, nil
	}
	name, err := c.collectionName(ctx, collection)
	if err != nil {
		return constraint.Constraint{}, err
	}
	return store.GovernanceConstraints(c.governance, name, item, c.now), nil
}

// ofSource is the checks the source texts of an item are held to, and a digest
// of the rules among them. A voice that cannot be used is a finding there
// (PointChecks.VoiceUnresolved).
func (c *StreamChecks) ofSource(ctx context.Context, it *store.Item, source model.LocaleID) (PointChecks, string, error) {
	at, err := c.sourceAt(ctx, it.Name, it.CollectionID, source)
	if err != nil {
		return PointChecks{}, "", err
	}
	checks := at.checks
	if checks.Constraints, err = c.limits(ctx, it.Name, it.CollectionID); err != nil {
		return PointChecks{}, "", err
	}
	rules, err := digestOf(at.rules, checks.Constraints)
	return checks, rules, err
}

// sourceAt is what the source texts of a collection are held to, resolved once
// at item, one of its items.
func (c *StreamChecks) sourceAt(ctx context.Context, item, collection string, source model.LocaleID) (sourcePlace, error) {
	if at, ok := c.sources[collection]; ok {
		return at, at.err
	}
	checks, err := ResolvePointChecks(ctx, c.binding, c.projectID, c.stream, item, c.workspaceID, source)
	if err != nil {
		return sourcePlace{}, err
	}
	checks.Terms = c.terms
	at := sourcePlace{checks: checks}
	words, err := sourceTerms(ctx, c.terms, source)
	if err != nil {
		return sourcePlace{}, err
	}
	rules := []any{sourceCheckRevision, source, checks.Voice, checks.VoiceUnresolved, words}
	if checks.PartOfSpeech {
		// Only then, so the results of every other project stay as they are.
		rules = append(rules, check.MetaPartOfSpeech)
	}
	if at.rules, err = digestOf(rules...); err != nil {
		return sourcePlace{}, err
	}
	c.sources[collection] = at
	return at, nil
}

// sourceTerm is what the check of a source text reads of a concept.
type sourceTerm struct {
	ID       string
	Scope    string
	Advisory bool
	Keep     bool
	Terms    []termtypes.Term
}

// sourceTerms are the concepts with a term in the source language, by id. A
// change of a concept in another language leaves them as they are.
func sourceTerms(ctx context.Context, tb terms.Terminology, source model.LocaleID) ([]sourceTerm, error) {
	if tb == nil {
		return nil, nil
	}
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		return nil, fmt.Errorf("check terms: %w", err)
	}
	languages := terms.LookupLocales(source)
	var out []sourceTerm
	for _, c := range concepts {
		held := sourceTerm{ID: c.ID, Scope: c.TextScope(), Advisory: c.Advisory, Keep: c.DoNotTranslate}
		for _, t := range c.Terms {
			if terms.InLocales(t.Locale, languages) {
				held.Terms = append(held.Terms, t)
			}
		}
		if len(held.Terms) == 0 {
			continue
		}
		slices.SortFunc(held.Terms, func(a, b termtypes.Term) int {
			return cmp.Or(cmp.Compare(a.Locale, b.Locale), cmp.Compare(a.Text, b.Text))
		})
		out = append(out, held)
	}
	slices.SortFunc(out, func(a, b sourceTerm) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

// digestOf is a digest of what the parts say in JSON.
func digestOf(parts ...any) (string, error) {
	h := sha256.New()
	if err := json.NewEncoder(h).Encode(parts); err != nil {
		return "", fmt.Errorf("digest the rules in force: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)[:16]), nil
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
