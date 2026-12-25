// Package state holds a project's authored workflow decisions: the review
// ladder (draft, translated, established), who established a unit and
// when, parking, notes, and the pairing of source and translation each decision
// blessed. None of it is derivable from the content, so all of it is kept.
//
// A decision pairs two revisions (model.EditionRevision): the revision of the
// edition it blesses and the basis, the revision of the authoritative edition
// that edition was made from. A record written before revisions were recorded
// carries the two content hashes alone (TargetHash and SourceHash), and is read
// by them; every reader takes a record by revision where it carries one and by
// hash where it does not (Reading).
//
// Decisions live in an append-only, content-addressed ledger (WorkStore). A
// decision is durable the moment it is recorded, and an entry answers for a
// unit exactly where the pairing it blessed appears, which is how one ledger
// serves several checkouts of a project that sit on different branches.
//
// The JSON Lines shards under a project's `.kapi/state/` are a checkout's
// export of that ledger and an import source for it: git tracks them, a
// reviewer reads them in a diff, and a fresh clone restores its decisions from
// them.
//
// The content memory is a separate store, keyed by content rather than by unit,
// and the document cache is derived and rebuildable. See the architecture note
// The block state and the decision record AD (web/docs/contribute/architecture/context).
package state

import (
	"cmp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// TargetHash is the content hash of the translation a decision blesses: the
// hash of the trimmed target text. One definition, used by every party that
// records or verifies a decision: the host when it records, a server when it
// checks freshness at ingest. A second implementation of this composition is
// how two ends of a protocol drift. A record that carries a Revision is read by
// it, and the hash is what a record written before revisions is read by.
func TargetHash(targetText string) string {
	return project.HashBytes([]byte(strings.TrimSpace(targetText)))
}

// SourceHash is the BASIS a decision blesses: the hash of the source wording a
// reviewer had in front of them. It is model.ComputeContentHash, the same
// normalization core/reconcile matches identity on, so a unit's basis and its
// identity signal are one number, and a decision recorded on one path is
// comparable with a source read on another.
//
// Target hash and basis are the two halves of one pairing: an approval is about
// a specific translation OF a specific source. Editing the translation
// invalidates the decision through TargetHash; editing the source invalidates it
// through this one. A record that carries a Basis revision is read by it
// instead.
func SourceHash(sourceText string) string {
	return model.ComputeContentHash(sourceText)
}

// Reading is what a reader holds of one unit: the revision and the content
// hash of the edition a record is about, and of the authoritative edition
// beside it, the basis. A record is read by its revisions where it carries
// them and by its hashes where it does not, so a decision recorded before
// revisions keeps answering as it always did, and one recorded since binds to
// the content, inline codes included.
type Reading struct {
	// Basis is the authoritative edition's revision, under the key the block
	// files it by.
	Basis string
	// Bases are the revisions of the same content under every key a reader
	// of the document may have taken one under (model.Block.SourceRevisions),
	// Basis first. Readers of one document disagree on that key, so a record
	// whose basis is any of them was made against this content (HoldsBasis).
	Bases []string
	// Revision is the revision of the edition the record is about; empty for
	// a reading of the authoritative edition alone (ReadSource).
	Revision string
	// ContentHash is the authoritative edition's content hash (SourceHash).
	ContentHash string
	// TargetHash is the content hash of the edition the record is about
	// (TargetHash); empty for a reading of the authoritative edition alone.
	TargetHash string
}

// HoldsBasis reports whether rev is a revision of the authoritative edition as
// the reader holds it, under any key a reader of the document may have taken
// it under.
func (r Reading) HoldsBasis(rev string) bool {
	return rev == r.Basis || slices.Contains(r.Bases, rev)
}

// ReadTarget returns the reading of the translation of b filed under locale,
// beside the edition b was read in. source is the language the project names
// that edition by, empty outside a project (ReadSource).
func ReadTarget(b *model.Block, locale, source model.LocaleID) Reading {
	r := ReadSource(b, source)
	r.Revision = model.TargetRevision(b, locale)
	r.TargetHash = TargetHash(b.TargetText(locale))
	return r
}

// ReadSource returns the reading of the edition b was read in, the one a
// source approval is about: the basis halves only. source is the language the
// project names that edition by, empty outside a project: a basis a project
// read took is taken under it.
func ReadSource(b *model.Block, source model.LocaleID) Reading {
	bases := b.SourceRevisions(source)
	return Reading{
		Basis:       bases[0],
		Bases:       bases,
		ContentHash: SourceHash(b.SourceText()),
	}
}

// ReadingOf returns the reading a record makes of the content it was recorded
// against: its own pairing.
func ReadingOf(s UnitState) Reading {
	return Reading{Basis: s.Basis, Revision: s.Revision, ContentHash: s.ContentHash, TargetHash: s.TargetHash}
}

// UnitState is the workflow state of one translatable unit in one locale variant.
type UnitState struct {
	// Unit is the unit identity: the block's content hash / stable id, the same
	// key the document cache and overlays address it by.
	Unit string `json:"unit"`
	// Variant is the locale (and optional tone/channel) this state applies to.
	Variant model.EditionKey `json:"variant"`
	// Status is the target ladder position (draft→translated→established).
	Status model.TargetStatus `json:"status,omitempty"`
	// SourceStatus is the source ladder position (written→established).
	SourceStatus model.SourceStatus `json:"sourceStatus,omitempty"`
	// Origin is the provenance of the current target (engine/tool/reference).
	Origin model.Origin `json:"origin,omitzero"`
	// TargetHash is the content hash of the translation this state blesses, so an
	// edit to the translation invalidates a stale decision (e.g. an approval). It
	// does NOT duplicate the translation text; that lives in the deliverable.
	TargetHash string `json:"targetHash,omitempty"`
	// Revision is the revision of the edition this state is about
	// (model.EditionRevision): the translation a decision blesses. It binds the
	// decision to the content, inline codes included, where TargetHash binds it
	// to the trimmed text, and a record that carries it is read by it. Empty on
	// a record written before revisions were recorded, and on a source
	// approval, which is about the authoritative edition and carries its
	// revision as Basis.
	Revision string `json:"revision,omitempty"`
	// Basis is the revision of the authoritative edition the record was made
	// against: the source a decision blessed a translation for, or the source
	// wording a source approval blessed. It is the revision a derived
	// edition's derivation names (model.Derivation.Rev), and a record that
	// carries it is read by it rather than by ContentHash. Empty on a record
	// written before revisions were recorded.
	Basis string `json:"basis,omitempty"`
	// Decision is the person's workflow decision recorded for the unit.
	Decision Decision `json:"decision,omitzero"`
	// AIReview is the last pre-review an agent or model recorded for the unit:
	// advisory only, never a decision. It informs the review queue (score and
	// reasons).
	AIReview *AIReview `json:"aiReview,omitempty"`
	// Updated is when this record last changed (RFC 3339).
	Updated string `json:"updated,omitempty"`

	// Scope, ContentHash and ContextHash are the identity signals core/reconcile
	// matches a unit by when a source file is re-read.
	//
	// A decision is recorded against the same unit identity is matched on, so
	// the two live together and cannot drift apart. A block removed in one
	// revision and restored in a later one comes back to its own history.
	//
	// ContentHash is also the decision's basis by hash: the source wording the
	// decision blessed (state.SourceHash), which Basis names by revision. A
	// record whose basis no longer matches the unit's source is stale
	// (SourceStale), so an approval does not outlive the sentence it approved.
	//
	// Scope is the document's resolved key, never its path, so renaming a file
	// does not disturb the units inside it. It is also half of the record's
	// identity: see Key.
	Scope       string `json:"scope,omitempty"`
	ContentHash string `json:"contentHash,omitempty"`
	ContextHash string `json:"contextHash,omitempty"`

	// GoverningFingerprint is the governing context this record's answer stands
	// under: tool.ContextFingerprint over the voice guidance and the term rules
	// in force at the unit's point for its locale, the same value every
	// translation producer stamps on model.Origin.ContextFingerprint. A decision
	// records the context the decider approved the translation under; a basis
	// the loop wrote for its own output records the producer's stamp. Empty when
	// that context was ungoverned (no voice, no terms) or when the record was
	// written before the field existed.
	//
	// ContextHash identifies which block this is and moves with the block's
	// surroundings. GoverningFingerprint identifies what governed the answer
	// and moves with the voice or the terminology.
	//
	// The record is the durable carrier of this value. Most delivered formats
	// (a JSON catalog, a .properties file) hold strings and nothing else.
	GoverningFingerprint string `json:"governingFingerprint,omitempty"`
}

// GoverningContext is the governing context the record's answer stands under:
// GoverningFingerprint where the record carries one, and otherwise the
// producer's own stamp on Origin, which is all a record written before the
// field existed has to say about it. Empty reads as ungoverned.
func (s UnitState) GoverningContext() string {
	if s.GoverningFingerprint != "" {
		return s.GoverningFingerprint
	}
	return s.Origin.ContextFingerprint
}

// GoverningBasis is the fingerprint a reader judging the unit's governance
// compares against: what an APPROVAL on the record vouches for where the record
// carries one, and otherwise the producer's own stamp.
//
// An approval is a person saying this answer stands, made under the context in
// force where they made it, so it speaks for the answer more recently than the
// run that drafted it. A rejection and a plain basis record vouch for nothing,
// and read through to the stamp the producer left.
func (s UnitState) GoverningBasis() string {
	if s.Status == model.TargetStatusEstablished {
		if s.Decision.ReviewState != "" && s.GoverningFingerprint != "" {
			return s.GoverningFingerprint
		}
	}
	return s.Origin.ContextFingerprint
}

// Decision is the authored workflow decision recorded for a unit.
type Decision struct {
	ReviewState string `json:"reviewState,omitempty"` // approved | rejected | …
	// By is the person's identity where a hosted surface knows it; empty for
	// the person at the keyboard. An agent never records a decision: the
	// change service refuses a decide other than prereview from one.
	By   string `json:"by,omitempty"`
	At   string `json:"at,omitempty"` // RFC 3339
	Note string `json:"note,omitempty"`
	// Reasons are the reason codes chosen with a rejection or a correction
	// (venue.DecisionReasons), sorted: "wrong_term", "meaning", "tone",
	// "placeholder", "grammar".
	Reasons  []string `json:"reasons,omitempty"`
	Parked   bool     `json:"parked,omitempty"`
	Assignee string   `json:"assignee,omitempty"`
	// AgentHost is the agent host whose shell a person declared themselves in to
	// record the decision (KAPI_ACTOR=person), such as "claude-code". Empty
	// for anyone else. Note never carries it.
	AgentHost string `json:"agent_host,omitempty"`
}

// Said is the decision's note as the person typed it, and the agent host they
// recorded it from. A record a released client wrote carries the host inside
// its note, and is read the same way (change.SplitNote); the record itself is
// never rewritten.
func (d Decision) Said() (note, host string) {
	if d.AgentHost != "" {
		return d.Note, d.AgentHost
	}
	return change.SplitNote(d.Note)
}

// AIIdentityPrefix marks an identity that is an AI model ("ai/<model>").
const AIIdentityPrefix = "ai/"

// AIReview is an advisory AI pre-review annotation: the structured output of
// the ai review tool ({score 0-100, findings}), bound to the translation it
// judged so an edit invalidates it. It never moves the unit on the ladder.
type AIReview struct {
	Score int `json:"score"`
	// Model identifies the reviewer model (the "<model-id>" the "ai/<model-id>"
	// decision identity would carry).
	Model    string            `json:"model,omitempty"`
	Findings []AIReviewFinding `json:"findings,omitempty"`
	// TargetHash is the content hash of the translation this review judged.
	TargetHash string `json:"targetHash,omitempty"`
	// Revision is the revision of the translation this review judged; empty on
	// a review recorded before revisions, which is read by TargetHash.
	Revision string `json:"revision,omitempty"`
	At       string `json:"at,omitempty"` // RFC 3339
}

// AIReviewFinding is one issue an AI review reported (mirrors the review tool's
// output contract).
type AIReviewFinding struct {
	Severity   string `json:"severity,omitempty"` // critical | major | minor | info
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

// Fresh reports whether the review still judges the translation the reader
// holds: by revision where the review carries one, by hash where it does not.
// An unset half on either side is treated as fresh (no content to compare).
func (r *AIReview) Fresh(in Reading) bool {
	if r == nil {
		return false
	}
	if r.Revision != "" && in.Revision != "" {
		return r.Revision == in.Revision
	}
	return r.TargetHash == "" || in.TargetHash == "" || r.TargetHash == in.TargetHash
}

// Key uniquely identifies a UnitState within a project.
//
// Scope is part of the identity, not a payload beside it. A unit id is unique
// inside its document and nowhere wider: a reader names blocks by what the
// format gives it, so every markdown page in a collection carries an `h`, a `p`
// and an `fm_title`. Keyed on (unit, variant) alone, the second page's decision
// overwrote the first's: a reviewer's approvals were accepted, reported applied,
// and all but one document's silently discarded.
type Key struct {
	Scope   string
	Unit    string
	Variant model.EditionKey
}

// Key returns the unit's identity key.
func (s UnitState) Key() Key { return Key{Scope: s.Scope, Unit: s.Unit, Variant: s.Variant} }

// Decides reports whether the record decides something about its unit: a
// review state (an approval or a rejection, of a translation or of source
// wording), a rung above translated, a parked unit, an assignee or a note, or
// an agent's pre-review (a decide prereview). A record that says only what was
// produced (a translation, the source it was made from, the rung its producer
// put it on) decides nothing. The block history holds that, beside every
// other change to the edition, and the ledger holds decisions only.
func (s UnitState) Decides() bool {
	d := s.Decision
	return d.ReviewState != "" || d.Parked || d.Assignee != "" || d.Note != "" || len(d.Reasons) > 0 ||
		s.Status.Rank() > model.TargetStatusTranslated.Rank() ||
		s.SourceStatus == model.SourceStatusEstablished ||
		s.AIReview != nil
}

// NamesTranslation reports whether the record says which translation it is
// about, by revision or by hash. A decision on the source names none, and
// neither does a decision a venue holds without knowing what it judged.
func (s UnitState) NamesTranslation() bool { return s.Revision != "" || s.TargetHash != "" }

// ApprovesUnknown reports whether the record approves a translation without
// saying which one. Nobody is known to have approved the one that is there, so
// the record approves none.
func (s UnitState) ApprovesUnknown() bool {
	return s.Status.Rank() >= model.TargetStatusEstablished.Rank() && !s.NamesTranslation()
}

// RejectsUnknown reports whether the record rejects a translation without
// saying which one. It holds back the one that is there until somebody writes
// another or decides again, so that a text a reviewer turned down is not taken
// for a good one.
func (s UnitState) RejectsUnknown() bool {
	return s.Status == model.TargetStatusDraft && !s.NamesTranslation()
}

// DecidedAt is when the record's decision was made, or when the record last
// changed where the decision carries no time (RFC 3339).
func (s UnitState) DecidedAt() string { return cmp.Or(s.Decision.At, s.Updated) }

// approves reports whether the record approves its translation or its source
// wording.
func (s UnitState) approves() bool {
	return s.Status != model.TargetStatusDraft && (s.Decision.ReviewState == "approved" ||
		s.Status == model.TargetStatusEstablished || s.SourceStatus == model.SourceStatusEstablished)
}

// sameVerdict reports whether two records leave their unit in the same state,
// whoever decided it and whenever.
func (s UnitState) sameVerdict(o UnitState) bool {
	return s.Decision.ReviewState == o.Decision.ReviewState && s.Decision.Parked == o.Decision.Parked &&
		s.Status == o.Status && s.SourceStatus == o.SourceStatus
}

// Stale reports whether this state was recorded against a different translation
// than the one the reader holds: the translation changed since the decision, so
// the decision (an approval) no longer applies and the unit drops back down
// the ladder. A record that carries a Revision is compared by revision, so an
// edit to an inline code alone moves it; one written before revisions is
// compared by TargetHash. An unset half on either side is treated as "not
// stale" (no content to compare), with one exception: an approval that does not
// say which translation it approved (ApprovesUnknown) approves none that the
// reader holds.
func (s UnitState) Stale(r Reading) bool {
	if s.ApprovesUnknown() {
		return r.Revision != "" || r.TargetHash != ""
	}
	if s.Revision != "" && r.Revision != "" {
		return s.Revision != r.Revision
	}
	return s.TargetHash != "" && r.TargetHash != "" && s.TargetHash != r.TargetHash
}

// SourceStale reports whether this state was recorded against a different
// SOURCE than the one the reader holds: the basis it blessed is gone, so the
// translation under it renders a sentence the project no longer has and the
// decision no longer applies. A record that carries a Basis revision is
// compared by it; one written before revisions is compared by ContentHash.
//
// An unset basis on either side is NOT stale but UNKNOWN: a record written
// before the basis was tracked says nothing about the source it blessed, and
// reading silence as drift would demote every decision a project already holds.
// Such a record keeps its rung and is counted as unknown where that count is
// reported, until the next decision on the unit supplies a basis.
func (s UnitState) SourceStale(r Reading) bool {
	if s.Basis != "" && r.Basis != "" {
		return !r.HoldsBasis(s.Basis)
	}
	return s.ContentHash != "" && r.ContentHash != "" && s.ContentHash != r.ContentHash
}

// BasisKnown reports whether the record names the source it was made
// against, by revision or by hash. A record that names none is graded
// unknown, never stale.
func (s UnitState) BasisKnown() bool { return s.Basis != "" || s.ContentHash != "" }

// Fresh reports whether the decision still applies to the pairing in front of
// the reader: the translation it blessed and the source it blessed it for.
func (s UnitState) Fresh(r Reading) bool {
	return !s.Stale(r) && !s.SourceStale(r)
}

// Established reports whether the unit is established for a fresh
// translation (its decision blesses the translation the reader holds, not a
// stale one).
func (s UnitState) Established(r Reading) bool {
	if s.Stale(r) {
		return false
	}
	return s.Status == model.TargetStatusEstablished
}
