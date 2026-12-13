// Package termtypes holds the terms types that cross the wire. It imports no
// store, so an API client can decode them without linking SQLite.
package termtypes

import (
	"time"

	"github.com/neokapi/neokapi/core/graph"
)

// ConceptRelation is a persisted, typed relationship between two concepts:
// the edge of the brand knowledge graph (AD-021). Each relation may carry a
// Validity: a half-open time interval plus free tags evaluated against a
// query-time scope, so the same edge can hold in one market and be absent in
// another.
type ConceptRelation struct {
	ID           string          `json:"id"`
	SourceID     string          `json:"source_id"`
	TargetID     string          `json:"target_id"`
	RelationType string          `json:"relation_type"` // Uses graph.Label* constants
	Note         string          `json:"note,omitempty"`
	Validity     *graph.Validity `json:"validity,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
}
