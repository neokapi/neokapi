// Package contextnav answers the navigation questions over a project's context
// graph (the context retrieval AD): what a node links to, what is like a block, and how a
// project's content sits on its points.
//
// Each question is written once here, against narrow read interfaces that the
// local project and the server both satisfy, so a person at a terminal, an
// agent over MCP and someone on the web walk one graph and read one answer. The
// venue supplies the reads (Sources); this package decides the shape of the
// answer, its grouping, its ranking and its paging.
//
// Every question is a read. Nothing here writes to a store, a cache or the
// operation log, and each answer is assembled from bounded queries: a page of a
// relation and its count, never the whole of it.
package contextnav

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/memory"
)

// Kind is the kind of node a reference names. The spellings match the
// explorer's RelationSubject kinds (packages/context-explorer).
type Kind string

// The node kinds navigation starts from and steps to.
const (
	KindBlock      Kind = "block"
	KindConcept    Kind = "concept"
	KindPoint      Kind = "point"
	KindCollection Kind = "collection"
	KindDocument   Kind = "document"
	KindVoice      Kind = "voice"
	KindDecision   Kind = "decision"
	KindPerson     Kind = "person"
	// KindVersion is a previous answer the content memory holds for a block.
	// It is listed on a block's page and is not a node to step to.
	KindVersion Kind = "version"
	// KindRule is one rule of a voice profile, listed on the voice's page.
	KindRule Kind = "rule"
	// KindOperation is one context operation, listed on a voice's page.
	KindOperation Kind = "operation"
	// KindPeriod is the kind of a time strip's tile: a period, named by its
	// first day, which opens the feed for that period.
	KindPeriod Kind = "period"
	// KindCoordinate is the kind of a map tile that holds one value of an
	// axis.
	KindCoordinate Kind = "coordinate"
)

// Ref names one node: its kind and its id within the project. It is written
// `kind:id` on the command line and in a tool's arguments, and it is the
// RelationSubject the explorer renders.
type Ref struct {
	Kind  Kind   `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
}

// String is the `kind:id` form ParseRef reads.
func (r Ref) String() string { return string(r.Kind) + ":" + r.ID }

// ParseRef reads a `kind:id` reference. `term:` is accepted for a concept,
// since a person names a term and the graph holds its concept. A point is
// written `profile/channel`, and the project's default point as `point:`
// with nothing after the colon.
func ParseRef(s string) (Ref, error) {
	kind, id, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok {
		return Ref{}, fmt.Errorf("name a node as kind:id (block, concept, point, collection, document, voice, decision or person), not %q", s)
	}
	k := Kind(strings.ToLower(strings.TrimSpace(kind)))
	if k == "term" {
		k = KindConcept
	}
	switch k {
	case KindBlock, KindConcept, KindCollection, KindDocument, KindVoice, KindDecision:
		if id == "" {
			return Ref{}, fmt.Errorf("%s: an id is required after the colon", k)
		}
	case KindPoint, KindPerson:
		// An empty point is the project default; an empty person is the person
		// at the keyboard of a single-player project.
	default:
		return Ref{}, fmt.Errorf("unknown node kind %q: use block, concept, point, collection, document, voice, decision or person", kind)
	}
	return Ref{Kind: k, ID: id}, nil
}

// Item is one node an answer lists: a reference to step to, and what a reader
// needs to recognise it without stepping.
type Item struct {
	Ref Ref `json:"ref"`
	// Text is the block's source text, shortened, for a block item, and the
	// source a previous version translated, for a version.
	Text string `json:"text,omitempty"`
	// Target is a previous version's approved translation.
	Target string `json:"target,omitempty"`
	// Document and Collection place a block or a decision.
	Document   string `json:"document,omitempty"`
	Collection string `json:"collection,omitempty"`
	// Point is the point the item sits at, written `profile/channel`, empty
	// for the project default.
	Point string `json:"point,omitempty"`
	// Kind is a block's type, as its reader set it.
	Kind string `json:"kind,omitempty"`
	// Locale is a decision's variant or a use's language.
	Locale string `json:"locale,omitempty"`
	// Status is a term's status in a use, or a decision's verdict.
	Status string `json:"status,omitempty"`
	// Weight is how strongly the item relates: occurrences of a term, terms
	// shared with a block, matched words, blocks in a collection.
	Weight int `json:"weight,omitempty"`
	// At is when a decision or an operation was recorded.
	At *time.Time `json:"at,omitempty"`
	// Actor is who recorded an operation.
	Actor string `json:"actor,omitempty"`
}

// Shelf is one kind of connection from a node, with how many there are and a
// page of them. The explorer draws one shelf per relation.
type Shelf struct {
	// Relation names the connection, from the subject's side: uses_term,
	// used_in, in_collection, sits_at, holds, governs, blessed_by, blesses,
	// decided_by, decided, same_document, binds.
	Relation string `json:"relation"`
	// Kind is the kind of node the items are.
	Kind Kind `json:"kind"`
	// Total is how many nodes the relation reaches. Floor is set when the
	// venue could only count a lower bound.
	Total int  `json:"total"`
	Floor bool `json:"floor,omitempty"`
	// Offset is where this page starts within Total.
	Offset int    `json:"offset,omitempty"`
	Items  []Item `json:"items"`
	// Note says what limits the shelf, when something does.
	Note string `json:"note,omitempty"`
	// Empty says why a shelf with no items has none, when the venue knows a
	// reason other than that nothing matched: EmptyNoTerms.
	Empty string `json:"empty,omitempty"`
}

// EmptyNoTerms marks a uses_term shelf that is empty because the terms store
// holds no concept, so there was no term for the block to use.
const EmptyNoTerms = "no_terms"

// Placement is where one collection sits: the point its content resolves to
// and the voice bound there. A venue resolves it from what it holds (the
// recipe locally, the collection's recorded context on the server).
type Placement struct {
	Collection string `json:"collection"`
	Profile    string `json:"profile,omitempty"`
	Channel    string `json:"channel,omitempty"`
	Voice      string `json:"voice,omitempty"`
}

// Point is the placement's point, written `profile/channel`, empty for the
// project default.
func (p Placement) Point() string { return PointKey(p.Profile, p.Channel) }

// PointKey writes a point the way TermUse.point does: `profile/channel`, the
// half that is set when only one is, and empty for the project default.
func PointKey(profile, channel string) string {
	switch {
	case profile == "" && channel == "":
		return ""
	case channel == "":
		return profile
	case profile == "":
		return channel
	}
	return profile + "/" + channel
}

// Decision is one recorded decision, as a venue's ledger holds it.
type Decision struct {
	Document string `json:"document"`
	// Path is the file the document key names, where the venue knows it.
	Path        string    `json:"path,omitempty"`
	Unit        string    `json:"unit"`
	Variant     string    `json:"variant"`
	Status      string    `json:"status,omitempty"`
	ReviewState string    `json:"review_state,omitempty"`
	Actor       string    `json:"actor,omitempty"`
	At          time.Time `json:"at"`
	// GoverningFingerprint is the governing context the decision was recorded
	// under (core/profile.GovernanceContext), empty when the record carries
	// none.
	GoverningFingerprint string `json:"governing_fingerprint,omitempty"`
}

// The separator and escape of a decision's id. A part holding neither is
// written as it is, so an ordinary id reads `document|unit|variant`.
const (
	decisionSep byte = '|'
	decisionEsc byte = '~'
)

// DecisionRefID is a decision's id within a project: the block it was made on
// and the variant, `document|unit|variant`, each part escaped so that no two
// decisions share an id (core/partjoin).
func DecisionRefID(document, unit, variant string) string {
	return partjoin.Join(decisionSep, decisionEsc, document, unit, variant)
}

// ParseDecisionRefID reads a DecisionRefID back into its parts.
func ParseDecisionRefID(id string) (document, unit, variant string, err error) {
	parts := strings.Split(id, string(decisionSep))
	if len(parts) != 3 {
		return "", "", "", fmt.Errorf("a decision is named document|unit|variant, not %q", id)
	}
	for i, p := range parts {
		parts[i] = strings.NewReplacer(
			string([]byte{decisionEsc, '0'}), string(decisionSep),
			string([]byte{decisionEsc, '1'}), string(decisionEsc),
		).Replace(p)
	}
	return parts[0], parts[1], parts[2], nil
}

// DecisionIndex reads a venue's decision ledger one bounded question at a
// time.
type DecisionIndex interface {
	// DecisionsBy returns a page of the decisions one person recorded, the
	// newest first, and how many there are in all. An empty actor is the
	// person at the keyboard of a single-player project.
	DecisionsBy(ctx context.Context, actor string, limit int) ([]Decision, int, error)
	// DecisionsOn returns the decisions held for one block, one per variant.
	DecisionsOn(ctx context.Context, document, unit string) ([]Decision, error)
}

// DecisionReader reads one recorded decision, nil with no error when the
// ledger holds none.
type DecisionReader interface {
	DecisionOf(ctx context.Context, document, unit, variant string) (*Decision, error)
}

// decisionOf reads one decision through whichever reader the venue offers.
func (s Sources) decisionOf(ctx context.Context, document, unit, variant string) (*Decision, error) {
	if s.Decision != nil {
		return s.Decision.DecisionOf(ctx, document, unit, variant)
	}
	if s.Decisions == nil {
		return nil, fmt.Errorf("contextnav: %s does not read its decision ledger here", s.venue())
	}
	ds, err := s.Decisions.DecisionsOn(ctx, document, unit)
	if err != nil {
		return nil, err
	}
	for i := range ds {
		if ds[i].Variant == variant {
			return &ds[i], nil
		}
	}
	return nil, nil
}

// Sources is what one venue offers the questions. Every field but Scope may be
// nil; a question that needs a missing source says so in its notes rather than
// answering as if the source held nothing.
type Sources struct {
	// Scope is the project (and stream) the graph's rows were written under.
	Scope contextgraph.Scope
	// Graph is the context graph, read for term uses and decisions.
	Graph contextgraph.EdgeReader
	// Terms counts the concepts the project's terms store holds, so a block
	// with no term uses says whether there was any term to use.
	Terms TermsCounter
	// Blocks is the block store. Navigation needs blockstore.Catalog for
	// counts, pages and reading one block by its key, and
	// blockstore.TextSearcher for similar wording.
	Blocks blockstore.Store
	// Placements is where each collection sits.
	Placements []Placement
	// Decisions reads the decision ledger.
	Decisions DecisionIndex
	// Health counts stale approvals and blocks awaiting review per file.
	Health HealthIndex
	// HealthUnavailable says why a venue that grades decisions cannot grade
	// them now, when Health is nil for that reason.
	HealthUnavailable string
	// Governance resolves the governing context before and after a proposed
	// change, for impact.
	Governance GovernanceResolver
	// Approvals tallies the ledger by governing basis, for impact.
	Approvals ApprovalIndex
	// Drafting returns a counter for the tokens of the AI requests that draft
	// texts of a collection in a language, for impact. Where it is nil or
	// returns nil, impact counts the source of the texts alone.
	Drafting func(ctx context.Context, collection, locale string) (DraftCounter, error)
	// Decision reads one decision without listing its block's variants. A
	// venue sets it, Decisions, or both.
	Decision DecisionReader
	// Governance traces governance resolution at a point. A venue that holds
	// no recipe leaves it nil.
	Trace GovernanceTracer
	// At is the instant governance resolves at, the run's clock. The zero
	// instant is the as-declared view.
	At time.Time
	// History reconstructs the governing context at an instant, for the
	// decision context.
	History ContextHistory
	// Versions reads a block's previous answers from the content memory's
	// version chain, for the block's previous versions.
	Versions memory.VersionReader
	// Recorded reads a block's previous answers from the venue's own record of
	// its file, newest first in each language, each holding the source and one
	// translation. A venue whose blocks have no durable key sets it, and it is
	// asked in place of Versions.
	Recorded func(ctx context.Context, b *blockstore.Block) ([]memory.Version, error)
	// SourceLocale is the project's source language, which names a block's
	// source text and picks it out of a previous answer.
	SourceLocale model.LocaleID
	// Constraints resolves the limit that binds at a block's place. A venue
	// that holds no governance leaves it nil.
	Constraints ConstraintResolver
	// OverLimits counts the blocks over a limit per file, as the venue last
	// checked them, for the map.
	OverLimits OverLimitIndex
	// Coordinates resolves the point each file sits at, for the map's
	// slices. A venue that holds no governance leaves it nil, and a file then
	// sits where its collection's placement puts it.
	Coordinates CoordinateResolver
	// CoordinateIndex is the venue's per-file coordinates table, which a
	// slice reads when it was filled under the governance Coordinates names.
	CoordinateIndex CoordinateIndex
	// Axes is the project's typed axes, which a slice's filters compare
	// values by. The zero space compares every value by equality.
	Axes axis.Space
	// TermUses tallies the term uses per concept, for the terms lens.
	TermUses TermUseIndex
	// Concepts reads a concept from the terms store of the project, for its
	// title and the statuses of its terms.
	Concepts ConceptReader
	// DecisionTallies counts decisions per person or day, for the people and
	// time lenses.
	DecisionTallies DecisionTallyIndex
	// Reviews counts the reviews waiting on each person. A venue that
	// assigns no reviews leaves it nil.
	Reviews ReviewQueueIndex
	// FileChecks reads the last check of each file, for the voices lens and
	// a voice's findings.
	FileChecks FileCheckIndex
	// Pushes counts pushes per day, for the time lens.
	Pushes PushIndex
	// Voices reads a voice profile, for a voice's rules.
	Voices VoiceReader
	// Venue names the venue in notes: "this project", "the server".
	Venue string
}

// TermsCounter counts the concepts a terms store holds.
type TermsCounter interface {
	Count(ctx context.Context) (int, error)
}

// ErrNotFound is returned when the node a question starts at does not exist.
var ErrNotFound = errors.New("contextnav: no such node")

// RequestError is a question the caller asked wrongly, such as a slice by a
// name that is not an axis. A venue answers it as the caller's mistake
// rather than its own failure.
type RequestError struct{ Msg string }

func (e *RequestError) Error() string { return e.Msg }

func badRequest(format string, args ...any) error {
	return &RequestError{Msg: fmt.Sprintf(format, args...)}
}

// catalog returns the block store's catalog, or nil.
func (s Sources) catalog() blockstore.Catalog {
	c, _ := s.Blocks.(blockstore.Catalog)
	return c
}

func (s Sources) venue() string {
	if s.Venue == "" {
		return "this venue"
	}
	return s.Venue
}

// placementOf returns the placement of a collection, the project default when
// the venue records none for it.
func (s Sources) placementOf(collection string) Placement {
	for _, p := range s.Placements {
		if p.Collection == collection {
			return p
		}
	}
	return Placement{Collection: collection}
}

// collectionsAt returns the collections whose content sits at a point.
func (s Sources) collectionsAt(point string) []string {
	out := []string{}
	for _, p := range s.Placements {
		if p.Point() == point {
			out = append(out, p.Collection)
		}
	}
	return out
}

// blockByKey reads one block by its content key through the catalog, with the
// collection it is stored under.
func blockByKey(ctx context.Context, cat blockstore.Catalog, key string) (*blockstore.Block, string, error) {
	l, err := listedByKey(ctx, cat, key)
	if err != nil {
		return nil, "", err
	}
	return l.Block, l.Collection, nil
}

// listedByKey is blockByKey with the unit key the store indexed the block by
// (blockstore.Listed.UnitOf), which is the key a decision names it with.
func listedByKey(ctx context.Context, cat blockstore.Catalog, key string) (blockstore.Listed, error) {
	listed, _, err := cat.ListBlocks(ctx, blockstore.ListQuery{Hashes: []string{key}, Limit: 1})
	if err != nil {
		return blockstore.Listed{}, err
	}
	if len(listed) == 0 {
		return blockstore.Listed{}, fmt.Errorf("%w: block %s", ErrNotFound, key)
	}
	return listed[0], nil
}

// blockItem describes a block for a list. collection is the collection the
// caller found the block in; a block read by its key alone carries none, and
// its point is then left unstated rather than guessed.
func (s Sources) blockItem(b *blockstore.Block, collection string) Item {
	it := Item{
		Ref:        Ref{Kind: KindBlock, ID: b.Hash, Label: b.ID},
		Text:       snippet(model.RunsDisplayText(b.SourceRuns())),
		Document:   b.Properties.File,
		Collection: collection,
		Point:      s.placementOf(collection).Point(),
		Kind:       string(b.Type),
	}
	if collection == "" {
		it.Point = ""
	}
	return it
}

// snippetRunes caps the text an item carries.
const snippetRunes = 120

func snippet(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= snippetRunes {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:snippetRunes-1])) + "…"
}

// pageBounds clamps a requested page.
func pageBounds(limit, max int) int {
	if limit <= 0 {
		return DefaultLimit
	}
	if limit > max {
		return max
	}
	return limit
}

// DefaultLimit is the page size of a shelf when the caller names none, and
// MaxLimit the largest page a caller may ask for.
const (
	DefaultLimit = 10
	MaxLimit     = 100
)
