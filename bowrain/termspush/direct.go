package termspush

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/storage"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Carried is what a push's context ledger puts in the terms store, by id.
//
// A push carries a new concept twice: as an edit, and in the ledger as the
// operation that recorded it. The edit of a client that sends no id is
// matched to the concept here that equals it whole, so both name one concept.
type Carried struct {
	Concepts  map[string]termtypes.Concept
	Relations map[string]termtypes.ConceptRelation
}

// maxIDLength bounds an id a client sends. An id derived from a term's text
// is the longest kind.
const maxIDLength = 1024

// wellFormedID reports whether a client's id may name a concept or relation:
// empty, or printable text of a bounded length with no space at its ends.
func wellFormedID(s string) bool {
	if s == "" {
		return true
	}
	return len(s) <= maxIDLength && utf8.ValidString(s) && strings.TrimSpace(s) == s &&
		!strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

// streamer is a terms store that files a concept under a stream.
type streamer interface {
	AddConceptWithStream(ctx context.Context, concept termtypes.Concept, stream string) error
}

// relationReader is a terms store that finds a relation by its id, whichever
// namespace the id sits in.
type relationReader interface {
	GetRelation(ctx context.Context, id string) (termtypes.ConceptRelation, bool, error)
}

// applier writes the direct edits of one push.
type applier struct {
	st     terms.Store
	writer sqlterms.ConceptWriter
	p      Params
	out    *venue.PushTermsOutcome
	event  func(knowledge.EventType, string)
	now    time.Time
}

// write runs one write of the concept or relation under id, and records id as
// suggested when admission left the write standing as a suggestion.
func (a *applier) write(ctx context.Context, id string, fn func(context.Context) error) error {
	ctx, outcome := termslog.WithOutcome(ctx)
	if err := fn(ctx); err != nil {
		return err
	}
	if outcome.Suggested() {
		a.out.Suggested = append(a.out.Suggested, id)
	}
	return nil
}

// waits reports a concept that is not in force and that the project's log
// holds.
func (a *applier) waits(conceptID string) bool {
	return a.p.Waits != nil && a.p.Waits(conceptID)
}

// stream is the stream a new concept is filed under, empty for main.
func (a *applier) stream() string {
	if a.p.Stream == "main" {
		return ""
	}
	return a.p.Stream
}

// creates stores the new concepts, each under its own id.
func (a *applier) creates(ctx context.Context, creates []apiclient.CreateConceptParams) error {
	// The carried concepts each content names, for the creates with no id.
	// Each carried concept answers for one create.
	byContent := map[string][]string{}
	named := map[string]bool{}
	for _, c := range creates {
		named[c.ID] = true
	}
	for id, c := range a.p.Carried.Concepts {
		if named[id] {
			continue
		}
		key, err := contentKey(paramsOf(c))
		if err != nil {
			return err
		}
		byContent[key] = append(byContent[key], id)
	}
	for _, ids := range byContent {
		slices.Sort(ids)
	}
	for _, c := range creates {
		if c.ID == "" {
			key, err := contentKey(c)
			if err != nil {
				return err
			}
			if ids := byContent[key]; len(ids) > 0 {
				c.ID, byContent[key] = ids[0], ids[1:]
			}
		}
		if err := a.create(ctx, c); err != nil {
			return err
		}
	}
	return nil
}

// create stores one new concept. A concept the workspace holds under the id
// is left as it is when it equals the create, and is edited otherwise.
func (a *applier) create(ctx context.Context, c apiclient.CreateConceptParams) error {
	if c.ID == "" {
		c.ID = id.New()
	}
	want, err := contentKey(c)
	if err != nil {
		return err
	}
	carried, isCarried := a.p.Carried.Concepts[c.ID]
	if isCarried {
		key, err := contentKey(paramsOf(carried))
		if err != nil {
			return err
		}
		isCarried = key == want
	}

	held, base, ok, err := a.writer.GetConceptAt(ctx, c.ID)
	if err != nil {
		return fmt.Errorf("read concept %s: %w", c.ID, err)
	}
	if ok {
		same := paramsOf(held)
		same.ProjectID = c.ProjectID
		key, err := contentKey(same)
		if err != nil {
			return err
		}
		switch {
		case key != want:
			// The pusher's right to a create limited to one project covers that
			// project. An edit of a concept that applies further needs more.
			if c.ProjectID != "" && !slices.Equal(termscope.Projects(held), []string{c.ProjectID}) {
				return fmt.Errorf("create concept %s: the workspace holds a concept under that id beyond project %s; pull, then push again", c.ID, c.ProjectID)
			}
			return a.edit(ctx, held, base, apiclient.UpdateConceptParams{
				Domain: c.Domain, Definition: c.Definition, Terms: c.Terms,
			})
		case isCarried && c.ProjectID == "" && !termscope.Workspace(held):
			// The ledger puts a concept in its own project. The create is for
			// the whole workspace.
			termscope.Widen(&held)
			if err := a.write(ctx, c.ID, func(ctx context.Context) error {
				_, err := a.writer.UpdateConcept(ctx, held, a.stream(), base)
				return err
			}); err != nil {
				return editError("create", c.ID, err)
			}
		case !isCarried:
			return nil
		}
		a.out.ConceptsApplied++
		a.event(knowledge.EventConceptCreated, c.ID)
		return nil
	}

	concept := termtypes.Concept{
		ProjectID:  c.ProjectID,
		Domain:     c.Domain,
		Definition: c.Definition,
		Terms:      venue.EditedTerms(nil, venue.TermEdits(c.Terms)),
	}
	if isCarried {
		// The ledger's copy holds the fields a create cannot name, such as
		// where the concept came from. Where it applies is the create's to
		// say: the commit handler checked the pusher's rights by it.
		concept = carried
		termscope.Limit(&concept, c.ProjectID)
	}
	concept.ID, concept.CreatedAt, concept.UpdatedAt = c.ID, a.now, a.now
	if err := a.write(ctx, c.ID, func(ctx context.Context) error {
		if s, ok := a.st.(streamer); ok && a.stream() != "" {
			return s.AddConceptWithStream(ctx, concept, a.stream())
		}
		return a.st.AddConcept(ctx, concept)
	}); err != nil {
		return editError("create", c.ID, err)
	}
	a.out.ConceptsApplied++
	a.event(knowledge.EventConceptCreated, c.ID)
	return nil
}

// edit replaces what the workspace holds under existing's id with u, unless
// that makes a governed change.
func (a *applier) edit(ctx context.Context, existing termtypes.Concept, base string, u apiclient.UpdateConceptParams) error {
	next := venue.EditedTerms(existing.Terms, venue.TermEdits(u.Terms))
	if terms.GovernedUpdate(existing.Terms, next) {
		return fmt.Errorf("%w: concept %s: a term status transition to or from forbidden or preferred; pull, then push again", ErrGoverned, existing.ID)
	}
	if u.DoNotTranslate != nil && *u.DoNotTranslate != existing.DoNotTranslate {
		return fmt.Errorf("%w: concept %s: its do-not-translate flag", ErrGoverned, existing.ID)
	}
	existing.Domain = u.Domain
	existing.Definition = u.Definition
	existing.Terms = next
	existing.UpdatedAt = a.now
	// The edit is the person's, made against what they pulled. It lands
	// only on the concept as read here; a write that landed in between
	// refuses the push, and the person pulls and decides again.
	if err := a.write(ctx, existing.ID, func(ctx context.Context) error {
		_, err := a.writer.UpdateConcept(ctx, existing, "", base)
		return err
	}); err != nil {
		return editError("edit", existing.ID, err)
	}
	a.out.ConceptsApplied++
	a.event(knowledge.EventConceptUpdated, existing.ID)
	return nil
}

// editError says what a refused write of a concept means to the person who
// pushed. Another write that landed since the concept was read, or one that
// took a new concept's id, is theirs to pull.
func editError(verb, id string, err error) error {
	if errors.Is(err, storage.ErrStale) || errors.Is(err, sqlterms.ErrConceptExists) {
		return fmt.Errorf("%s concept %s: it changed on the server while this push was applied; pull, then push again", verb, id)
	}
	return fmt.Errorf("%s concept %s: %w", verb, id, err)
}

// relations stores the new relations, each under its own id.
func (a *applier) relations(ctx context.Context, adds []apiclient.RelationEdit) error {
	if len(adds) == 0 {
		return nil
	}
	store, ok := a.st.(relationReader)
	if !ok {
		return errors.New("terms: the workspace's terms store cannot read a relation by its id")
	}
	named := map[string]bool{}
	for _, e := range adds {
		named[e.Relation.ID] = true
	}
	for _, e := range adds {
		// A relation takes effect with the concepts it joins.
		if a.waits(e.SourceID) || a.waits(e.Relation.TargetID) {
			a.out.Suggested = append(a.out.Suggested, e.Relation.ID)
			continue
		}
		rel := termtypes.ConceptRelation{
			ID:           e.Relation.ID,
			SourceID:     e.SourceID,
			TargetID:     e.Relation.TargetID,
			RelationType: e.Relation.RelationType,
			Note:         e.Relation.Note,
			Validity:     e.Relation.Validity,
			CreatedAt:    a.now,
		}
		if rel.ID == "" {
			found, err := a.carriedRelation(rel, named)
			if err != nil {
				return err
			}
			rel.ID = found
		}
		if rel.ID == "" {
			rel.ID = id.New()
		}
		named[rel.ID] = true
		_, carried := a.p.Carried.Relations[rel.ID]
		at, held, err := store.GetRelation(ctx, rel.ID)
		if err != nil {
			return fmt.Errorf("read relation %s: %w", rel.ID, err)
		}
		same := false
		if held {
			if same, err = sameRelation(at, rel); err != nil {
				return err
			}
		}
		switch {
		case same:
			if !carried {
				continue
			}
		case held && at.RelationType == graph.LabelReplacedBy:
			return fmt.Errorf("%w: relation %s is a REPLACED_BY relation; pull, then push again", ErrGoverned, rel.ID)
		default:
			if err := a.write(ctx, rel.ID, func(ctx context.Context) error {
				return a.st.AddRelation(ctx, rel)
			}); err != nil {
				return fmt.Errorf("add relation from %s: %w", rel.SourceID, err)
			}
		}
		a.out.RelationsApplied++
		a.event(knowledge.EventConceptRelationAdded, rel.SourceID)
	}
	return nil
}

// carriedRelation is the id of the first carried relation that equals rel and
// that no other add names, empty when there is none.
func (a *applier) carriedRelation(rel termtypes.ConceptRelation, named map[string]bool) (string, error) {
	for _, id := range slices.Sorted(maps.Keys(a.p.Carried.Relations)) {
		if named[id] {
			continue
		}
		same, err := sameRelation(a.p.Carried.Relations[id], rel)
		if err != nil {
			return "", err
		}
		if same {
			return id, nil
		}
	}
	return "", nil
}

// paramsOf is a stored concept as the create that would make it.
func paramsOf(c termtypes.Concept) apiclient.CreateConceptParams {
	return apiclient.CreateConceptParams{
		ProjectID: c.ProjectID, Domain: c.Domain, Definition: c.Definition,
		DoNotTranslate: c.DoNotTranslate, Terms: venue.TermInfos(c.Terms),
	}
}

// contentKey is everything a create says about a concept but its id. Two
// creates with one key are one concept; the same spelling under another
// definition is another concept.
func contentKey(c apiclient.CreateConceptParams) (string, error) {
	ts := venue.EditedTerms(nil, venue.TermEdits(c.Terms))
	slices.SortStableFunc(ts, func(a, b termtypes.Term) int {
		return cmp.Or(cmp.Compare(a.Locale, b.Locale), cmp.Compare(a.Text, b.Text))
	})
	c.ID, c.Terms = "", venue.TermInfos(ts)
	key, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("compare concept: %w", err)
	}
	return string(key), nil
}

// sameRelation reports whether two relations say the same but for their ids.
func sameRelation(a, b termtypes.ConceptRelation) (bool, error) {
	x, err := relationKey(a)
	if err != nil {
		return false, err
	}
	y, err := relationKey(b)
	return x == y, err
}

// relationKey is everything an add says about a relation but its id.
func relationKey(r termtypes.ConceptRelation) (string, error) {
	key, err := json.Marshal(apiclient.RelationEdit{SourceID: r.SourceID, Relation: apiclient.AddRelationParams{
		TargetID: r.TargetID, RelationType: r.RelationType, Note: r.Note, Validity: storedValidity(r.Validity),
	}})
	if err != nil {
		return "", fmt.Errorf("compare relation %s: %w", r.ID, err)
	}
	return string(key), nil
}

// storedValidity is v as the terms store gives it back: in one time zone, to
// the microsecond, and nil when it limits nothing.
func storedValidity(v *graph.Validity) *graph.Validity {
	if v == nil || (v.ValidFrom == nil && v.ValidTo == nil && len(v.Tags) == 0) {
		return nil
	}
	at := func(t *time.Time) *time.Time {
		if t == nil {
			return nil
		}
		u := t.UTC().Truncate(time.Microsecond)
		return &u
	}
	return &graph.Validity{ValidFrom: at(v.ValidFrom), ValidTo: at(v.ValidTo), Tags: v.Tags}
}
