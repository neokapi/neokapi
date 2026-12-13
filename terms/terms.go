package terms

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// replacementNotePrefix marks a term note that names the wording to use
// instead. A Term has no dedicated replacement field — the answer to "what
// should this say" is normally the preferred sibling in the term's own concept
// — so a decision recorded against a term standing alone carries it here, and
// one definition of the convention serves both the writer (`kapi apply`) and
// the reader (the vocabulary gate).
const replacementNotePrefix = "use: "

// ReplacementNote renders a suggested replacement as a term note. An empty
// replacement yields an empty note.
func ReplacementNote(replacement string) string {
	if replacement == "" {
		return ""
	}
	return replacementNotePrefix + replacement
}

// ReplacementFromNote reads back the wording a note names as the replacement,
// or "" when the note carries something else.
func ReplacementFromNote(note string) string {
	rest, ok := strings.CutPrefix(note, replacementNotePrefix)
	if !ok {
		return ""
	}
	return strings.TrimSpace(rest)
}

// Replacement is what to say instead of the discouraged term t of c: the
// wording t's note names (ReplacementFromNote), else the concept's preferred
// term in t's language. The note comes first because a person recorded it for
// this term, as in `kapi context review --keep`; the concept's preferred term
// stands for every term of the concept that names nothing of its own.
func Replacement(c termtypes.Concept, t termtypes.Term) string {
	if r := ReplacementFromNote(t.Note); r != "" {
		return r
	}
	if pref := c.PreferredTerm(t.Locale); pref != nil && !strings.EqualFold(pref.Text, t.Text) {
		return pref.Text
	}
	return ""
}

// UsageNote is a term note as a reader sees it beside a finding: the note
// itself, or "" when the note only names the replacement. The replacement is
// reported on its own, so carrying such a note too would print it twice
// ("use: use").
func UsageNote(note string) string {
	if ReplacementFromNote(note) != "" {
		return ""
	}
	return note
}

// NormalizeForms returns the forms a term keeps when it is stored: trimmed,
// with blanks, repeats and the term's own text removed, in the order given. It
// returns nil when nothing remains, so a term with no forms reads back the same
// from every backend.
func NormalizeForms(text string, forms []string) []string {
	surfaces := termtypes.Term{Text: text, Forms: forms}.Surfaces()
	if strings.TrimSpace(text) != "" {
		surfaces = surfaces[1:]
	}
	if len(surfaces) == 0 {
		return nil
	}
	return surfaces
}

// TermMatch represents a term found during lookup.
type TermMatch struct {
	Concept   termtypes.Concept
	Term      termtypes.Term // the matched source term
	Score     float64        // match confidence (1.0 = exact)
	MatchType model.MatchStrategy
	Position  model.TextRange // where in the source text
}

// ProjectScope controls project filtering in term lookups.
type ProjectScope int

const (
	ProjectScopeAll     ProjectScope = iota // workspace-wide, project-scoped takes precedence
	ProjectScopeOnly                        // current project only
	ProjectScopeExclude                     // other projects only
)

// LookupOptions controls term lookup behavior.
type LookupOptions struct {
	SourceLocale  model.LocaleID
	TargetLocale  model.LocaleID
	CaseSensitive bool
	ConceptIDs    map[string]bool // eligible concepts, nil for all concepts
	MinScore      float64         // minimum match score for fuzzy (default 0.8)
	MatchModes    []model.MatchStrategy
	Domains       []string               // restrict to specific domains
	StatusFilter  []model.TermStatus     // only return terms with these statuses
	SourceFilter  []termtypes.TermSource // filter by term source (empty = all)
	ProjectID     string                 // project context for scope filtering
	ProjectScope  ProjectScope           // project filtering mode (default: all)
	Scope         *graph.Scope           // validity scope; nil = no validity filtering
}

func (opts LookupOptions) includesConcept(id string) bool {
	return !IsShadowID(id) && (opts.ConceptIDs == nil || opts.ConceptIDs[id])
}

// TermDesignation represents a term with temporal validity for the status-on-edge model.
type TermDesignation struct {
	Term     termtypes.Term  `json:"term"`
	Validity *graph.Validity `json:"validity,omitempty"`
}

// knownRelationTypes is the concept-to-concept relation vocabulary (AD-021):
// hierarchy, succession, guidance, cross-scheme equivalence, and brand stance.
// Concept-to-term edge labels (HAS_TERM, FORBIDDEN, PREFERRED) are deliberately
// excluded — those are modeled as term statuses, not relations.
var knownRelationTypes = map[string]bool{
	graph.LabelBroader:    true,
	graph.LabelNarrower:   true,
	graph.LabelPartOf:     true,
	graph.LabelHasPart:    true,
	graph.LabelRelated:    true,
	graph.LabelReplacedBy: true,
	graph.LabelUseInstead: true,
	graph.LabelExactMatch: true,
	graph.LabelCloseMatch: true,
	graph.LabelCompetitor: true,
}

// KnownRelationType reports whether relationType is part of the
// concept-relation vocabulary accepted by AddRelation.
func KnownRelationType(relationType string) bool {
	return knownRelationTypes[relationType]
}

// ValidateRelation checks the structural invariants of a relation: a non-empty
// ID, non-empty source and target concept IDs, and a known relation type.
// Backends additionally verify that the referenced concepts exist.
func ValidateRelation(rel termtypes.ConceptRelation) error {
	if rel.ID == "" {
		return errors.New("relation ID is required")
	}
	if rel.SourceID == "" || rel.TargetID == "" {
		return errors.New("relation source and target concept IDs are required")
	}
	if !KnownRelationType(rel.RelationType) {
		return fmt.Errorf("unknown relation type: %q", rel.RelationType)
	}
	return nil
}

// MatchesScope reports whether a validity is active at the given scope.
// A nil scope means no validity filtering: everything matches.
func MatchesScope(v *graph.Validity, scope *graph.Scope) bool {
	if scope == nil {
		return true
	}
	return v.Matches(*scope)
}

// validateConceptTermStatuses rejects terms whose Status is set to a value
// outside the model.Term* lifecycle vocabulary. An empty status is allowed
// (callers may leave it unset). Transitions between statuses are deliberately
// not enforced here — see ValidateTransition.
func validateConceptTermStatuses(concept termtypes.Concept) error {
	for _, t := range concept.Terms {
		if t.Status != "" && !KnownTermStatus(t.Status) {
			return fmt.Errorf("term %q (%s): unknown status %q", t.Text, t.Locale, t.Status)
		}
	}
	return nil
}

// Terminology defines the interface for a terminology database.
type Terminology interface {
	// AddConcept inserts or updates a concept with all its terms.
	AddConcept(ctx context.Context, concept termtypes.Concept) error

	// GetConcept retrieves a concept by ID.
	GetConcept(ctx context.Context, id string) (termtypes.Concept, bool, error)

	// DeleteConcept removes a concept by ID.
	DeleteConcept(ctx context.Context, id string) error

	// Lookup finds terms matching the source text.
	Lookup(ctx context.Context, sourceText string, opts LookupOptions) ([]TermMatch, error)

	// LookupAll finds all terms that appear in the given text.
	// Returns matches sorted by position in the text.
	LookupAll(ctx context.Context, sourceText string, opts LookupOptions) ([]TermMatch, error)

	// Search performs a text search across terms and definitions.
	Search(ctx context.Context, query string, sourceLocale, targetLocale model.LocaleID, offset, limit int) ([]termtypes.Concept, int, error)

	// Count returns the total number of concepts.
	Count(ctx context.Context) (int, error)

	// Concepts returns all concepts (for export).
	Concepts(ctx context.Context) ([]termtypes.Concept, error)

	// AddRelation inserts or updates (by ID) a relation between two concepts.
	// The relation type must be a known graph label and both concepts must exist.
	AddRelation(ctx context.Context, rel termtypes.ConceptRelation) error

	// DeleteRelation removes a relation by ID.
	DeleteRelation(ctx context.Context, id string) error

	// RelationsOf returns all relations touching the concept, in either
	// direction. When scope is non-nil, relations whose validity does not
	// match the scope are filtered out.
	RelationsOf(ctx context.Context, conceptID string, scope *graph.Scope) ([]termtypes.ConceptRelation, error)

	// ListRelations returns all relations (for export). When scope is non-nil,
	// relations whose validity does not match the scope are filtered out.
	ListRelations(ctx context.Context, scope *graph.Scope) ([]termtypes.ConceptRelation, error)

	// Close releases resources.
	Close() error
}

// MarkingAdvisory wraps a store so every concept written through it is marked
// advisory: an import of a terms file whose rules should report without
// failing a check.
func MarkingAdvisory(tb Terminology) Terminology { return advisoryWriter{tb} }

type advisoryWriter struct{ Terminology }

func (w advisoryWriter) AddConcept(ctx context.Context, concept termtypes.Concept) error {
	concept.Advisory = true
	return w.Terminology.AddConcept(ctx, concept)
}
