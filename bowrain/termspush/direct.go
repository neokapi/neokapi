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

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/storage"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termsinput"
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
	// Removed holds the ids of the relations the ledger removes.
	Removed map[string]bool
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

var errNoRelationRead = errors.New("terms: the workspace's terms store cannot read a relation by its id")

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
// suggested when admission left the write standing as a suggestion. applied
// reports that it took effect.
func (a *applier) write(ctx context.Context, id string, fn func(context.Context) error) (applied bool, err error) {
	ctx, outcome := termslog.WithOutcome(ctx)
	if err := fn(ctx); err != nil {
		return false, err
	}
	if outcome.Suggested() {
		a.out.Suggested = append(a.out.Suggested, id)
		for _, name := range outcome.Outside() {
			if !slices.Contains(a.out.OutsideRegion, name) {
				a.out.OutsideRegion = append(a.out.OutsideRegion, name)
			}
		}
		return false, nil
	}
	return true, nil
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
// is left as it is when it equals the create, and is edited otherwise: it gets
// what it lacks of the create, and the push is refused where it says something
// else.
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
			// The push knows of no concept under this id, so all of the create
			// is a change.
			changes, err := venue.ConceptChanges(termtypes.Concept{}, termtypes.Concept{
				Domain: c.Domain, Definition: c.Definition, Terms: venue.EditedTerms(nil, venue.TermEdits(c.Terms)),
			})
			if err != nil {
				return editError("create", c.ID, err)
			}
			return a.edit(ctx, held, base, changes)
		case isCarried && c.ProjectID == "" && !termscope.Workspace(held):
			// The ledger puts a concept in its own project. The create is for
			// the whole workspace.
			termscope.Widen(&held)
			if applied, err := a.write(ctx, c.ID, func(ctx context.Context) error {
				_, err := a.writer.UpdateConcept(ctx, held, a.stream(), base)
				return err
			}); err != nil {
				return editError("create", c.ID, err)
			} else if !applied {
				return nil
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
		// The ledger's own entry waits for review where the concept is
		// governed, whatever the create says of it.
		if concept.DoNotTranslate || terms.GovernedCreate(concept.Terms) {
			return fmt.Errorf("%w: create concept %s: the context log carries it with a governed term or flag", ErrGoverned, c.ID)
		}
	}
	concept.ID, concept.CreatedAt, concept.UpdatedAt = c.ID, a.now, a.now
	if applied, err := a.write(ctx, c.ID, func(ctx context.Context) error {
		if s, ok := a.st.(streamer); ok && a.stream() != "" {
			return s.AddConceptWithStream(ctx, concept, a.stream())
		}
		return a.st.AddConcept(ctx, concept)
	}); err != nil {
		return editError("create", c.ID, err)
	} else if !applied {
		return nil
	}
	a.out.ConceptsApplied++
	a.event(knowledge.EventConceptCreated, c.ID)
	return nil
}

// update makes the changes of one edit in the concept the workspace holds. An
// edit that names no changes comes from a kapi that sends the whole concept,
// and nobody can tell what of it the person changed. It is refused where it
// differs from what the workspace holds, and nothing of it is written.
func (a *applier) update(ctx context.Context, existing termtypes.Concept, base string, e apiclient.ConceptEdit) error {
	if len(e.Changes) > 0 {
		return a.edit(ctx, existing, base, e.Changes)
	}
	whole := existing
	whole.Domain, whole.Definition = e.Concept.Domain, e.Concept.Definition
	whole.Terms = venue.EditedTerms(existing.Terms, venue.TermEdits(e.Concept.Terms))
	if e.Concept.DoNotTranslate != nil {
		whole.DoNotTranslate = *e.Concept.DoNotTranslate
	}
	differs, err := venue.ConceptChanges(existing, whole)
	if err != nil {
		return editError("edit", existing.ID, err)
	}
	if len(differs) > 0 {
		return fmt.Errorf("edit concept %s: this kapi is too old to change it; update kapi, then push again", existing.ID)
	}
	return nil
}

// edit makes changes in what the workspace holds under existing's id, unless
// that makes a governed change or replaces what somebody else wrote.
func (a *applier) edit(ctx context.Context, existing termtypes.Concept, base string, changes []venue.FieldChange) error {
	next, merge, err := venue.MergeConcept(existing, changes)
	if err != nil {
		return editError("edit", existing.ID, err)
	}
	if len(merge.Conflicts) > 0 {
		return fmt.Errorf("edit concept %s: %w", existing.ID, &admission.BothChangedError{})
	}
	if err := termsinput.Concept(next); err != nil {
		return editError("edit", existing.ID, err)
	}
	if why := terms.GovernedEdit(existing, next); why != "" {
		return fmt.Errorf("%w: concept %s: %s; pull, then push again", ErrGoverned, existing.ID, why)
	}
	if merge.Changed {
		next.UpdatedAt = a.now
		// The changes land only on the concept as read here; a write that
		// landed in between refuses the push, and the person pulls and decides
		// again.
		if applied, err := a.write(ctx, existing.ID, func(ctx context.Context) error {
			_, err := a.writer.UpdateConcept(ctx, next, "", base)
			return err
		}); err != nil {
			return editError("edit", existing.ID, err)
		} else if !applied {
			return nil
		}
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
		return errNoRelationRead
	}
	named := map[string]bool{}
	for _, e := range adds {
		named[e.Relation.ID] = true
	}
	for _, e := range adds {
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
			if applied, err := a.write(ctx, rel.ID, func(ctx context.Context) error {
				return a.st.AddRelation(ctx, rel)
			}); err != nil {
				return fmt.Errorf("add relation from %s: %w", rel.SourceID, err)
			} else if !applied {
				continue
			}
		}
		a.out.RelationsApplied++
		a.event(knowledge.EventConceptRelationAdded, rel.SourceID)
	}
	return nil
}

// removes takes out the relations a push removes. The push's context ledger can
// have removed one already, and so can somebody else. One the ledger removes
// and the workspace still holds stands as a suggestion there, or waits for
// review. Removing a REPLACED_BY relation takes a rule out of force, so a push
// proposes it.
func (a *applier) removes(ctx context.Context, removes []apiclient.RelationRemoval) error {
	if len(removes) == 0 {
		return nil
	}
	store, ok := a.st.(relationReader)
	if !ok {
		return errNoRelationRead
	}
	for _, r := range removes {
		held, found, err := store.GetRelation(ctx, r.RelationID)
		if err != nil {
			return fmt.Errorf("read relation %s: %w", r.RelationID, err)
		}
		governed := found && held.RelationType == graph.LabelReplacedBy
		switch carried := a.p.Carried.Removed[r.RelationID]; {
		case carried && !found:
		case !found:
			continue
		case carried:
			if !governed {
				a.out.Suggested = append(a.out.Suggested, r.RelationID)
			}
			continue
		case governed:
			return fmt.Errorf("%w: relation %s is a REPLACED_BY relation; pull, then push again", ErrGoverned, r.RelationID)
		default:
			if applied, err := a.write(ctx, r.RelationID, func(ctx context.Context) error {
				return a.st.DeleteRelation(ctx, r.RelationID)
			}); err != nil {
				return fmt.Errorf("remove relation %s: %w", r.RelationID, err)
			} else if !applied {
				continue
			}
		}
		a.out.RelationsApplied++
		a.event(knowledge.EventConceptRelationRemoved, r.SourceID)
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
		TargetID: r.TargetID, RelationType: r.RelationType, Note: r.Note, Validity: sqlterms.StoredValidity(r.Validity),
	}})
	if err != nil {
		return "", fmt.Errorf("compare relation %s: %w", r.ID, err)
	}
	return string(key), nil
}
