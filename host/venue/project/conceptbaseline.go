package project

import (
	"sort"
	"strings"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// ConceptBaseline is the snapshot a concept pull records into the sync cache:
// the governed concepts and typed relations fetched from the workspace
// knowledge graph and written into the project's bound terms. A later concept
// push diffs the local terms against it to decide what changed and how to
// route it. Ordinary edits go up directly; governed edits go as one reviewed
// change-set. The baseline carries only the fields a diff needs.
//
// It carries no timestamp. Freshness is the ref's terms component, an identity
// of the workspace terminology compared for equality. A timestamp says
// nothing about whether what was snapshotted has moved.
type ConceptBaseline struct {
	// Concepts holds the pulled concepts keyed by concept ID.
	Concepts map[string]BaselineConcept `json:"concepts,omitempty"`

	// Relations holds the pulled typed relations keyed by relation ID.
	Relations map[string]BaselineRelation `json:"relations,omitempty"`

	// LogPosition is the workspace log's local position when the snapshot was
	// taken (workspace.Op.Seq). A terms write the log received after it can
	// be newer than the snapshot.
	LogPosition int64 `json:"log_position,omitempty"`
}

// BaselineConcept is the diff-relevant state of one pulled concept.
type BaselineConcept struct {
	Domain         string         `json:"domain,omitempty"`
	Definition     string         `json:"definition,omitempty"`
	DoNotTranslate bool           `json:"do_not_translate,omitempty"`
	Terms          []BaselineTerm `json:"terms,omitempty"`
}

// BaselineTerm is the diff-relevant state of one term within a concept.
// Status is the lifecycle status string; together with the term identity
// (locale + lowered text) it lets a push tell a governed status transition
// from an ordinary edit.
type BaselineTerm struct {
	Text           string          `json:"text"`
	Locale         string          `json:"locale"`
	Status         string          `json:"status"`
	PartOfSpeech   string          `json:"part_of_speech,omitempty"`
	Gender         string          `json:"gender,omitempty"`
	Note           string          `json:"note,omitempty"`
	Forms          []string        `json:"forms,omitempty"`
	Exact          bool            `json:"exact,omitempty"`
	CompetitorTerm bool            `json:"competitor_term,omitempty"`
	Validity       *graph.Validity `json:"validity,omitempty"`
}

// BaselineRelation is the diff-relevant state of one typed relation.
type BaselineRelation struct {
	SourceID     string `json:"source_id"`
	TargetID     string `json:"target_id"`
	RelationType string `json:"relation_type"`
	Note         string `json:"note,omitempty"`
	// Pulled is the whole relation as the workspace held it. A proposal that
	// changes the relation names it as the content it replaces. It is absent
	// from a cache an earlier release wrote, until the next pull.
	Pulled *termtypes.ConceptRelation `json:"pulled,omitempty"`
}

// TermIdentity keys a term within its concept by locale + lowered text, the
// same identity the server's governed-transition check uses. It is exported so
// the concept-sync diff and its tests share one definition of term identity.
func (t BaselineTerm) TermIdentity() termtypes.TermKey {
	return termtypes.TermKey{Locale: t.Locale, Text: strings.ToLower(t.Text)}
}

// SortedConceptIDs returns the baseline's concept IDs in a deterministic order
// so a diff over the baseline produces stable output.
func (b *ConceptBaseline) SortedConceptIDs() []string {
	if b == nil {
		return nil
	}
	ids := make([]string, 0, len(b.Concepts))
	for id := range b.Concepts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
