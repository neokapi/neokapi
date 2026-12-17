package venue

// A push carries more than content. Beside the blocks it carries the declared
// structure (collections, coordinates, voice), the project's terminology edits
// and, when the project's context lives on the venue, the context ledger
// objects the venue does not hold. The venue applies all of them in one
// transaction. These are what it reports back about the last two, after the
// transaction commits.

// PushTermsOutcome is what the terminology part of a push did. Ordinary edits
// apply directly; governed edits are bundled into one change-set that waits
// for review.
type PushTermsOutcome struct {
	// ConceptsApplied counts the concepts created or edited directly.
	ConceptsApplied int `json:"concepts_applied"`
	// RelationsApplied counts the relations added or removed directly.
	RelationsApplied int `json:"relations_applied"`
	// ConceptsProposed counts the governed operations in the change-set.
	ConceptsProposed int `json:"concepts_proposed"`
	// ChangesetID names the change-set in review, empty when the push
	// proposed nothing.
	ChangesetID string `json:"changeset_id,omitempty"`
	// ChangesetUnchanged reports that the change-set already in review held
	// the same operations, so ChangesetID names that one and nothing new was
	// proposed.
	ChangesetUnchanged bool `json:"changeset_unchanged,omitempty"`
	// KeepsIDs reports that the venue holds every concept and relation the
	// push edited directly under the id the push names, except those in
	// Suggested. A venue that does not report it may hold them under others.
	KeepsIDs bool `json:"keeps_ids,omitempty"`
	// Suggested names the concepts and relations whose edit waits as a
	// suggestion, so the venue's terms do not hold it.
	Suggested []string `json:"suggested,omitempty"`
	// Waiting names the governed changes of this push that are not in force:
	// each takes effect once ChangesetID is approved and merged.
	Waiting []WaitingTerm `json:"waiting,omitempty"`
	// Declined names the governed changes of this push that a reviewer
	// rejected before. They are not proposed again.
	Declined []WaitingTerm `json:"declined,omitempty"`
}

// WaitingTerm is one governed change a review decides.
type WaitingTerm struct {
	// ConceptID names the concept, empty for a relation.
	ConceptID string `json:"concept_id,omitempty"`
	// Term is the text the change is about, when it is about a term.
	Term string `json:"term,omitempty"`
	// Change is the kind of change, as a change-set names its operations. A
	// decision on a rule that no change-set holds has the kind of its
	// operation in the context ledger.
	Change string `json:"change"`
	// ChangesetID is the change-set that decides it, or that declined it.
	ChangesetID string `json:"changeset_id,omitempty"`
}

// Empty reports whether the terminology part did nothing.
func (o *PushTermsOutcome) Empty() bool {
	return o == nil || (o.ConceptsApplied == 0 && o.RelationsApplied == 0 && o.ConceptsProposed == 0 && len(o.Waiting) == 0 && len(o.Declined) == 0)
}

// PushLedgerOutcome is what the context ledger part of a push did.
type PushLedgerOutcome struct {
	// Objects counts the ledger objects (segments and the blobs they name)
	// the push carried.
	Objects int `json:"objects"`
	// Operations counts the ledger operations the venue did not hold before.
	Operations int `json:"operations"`
	// Bound reports that this push bound the venue project's context to the
	// project key the ledger names.
	Bound bool `json:"bound,omitempty"`
}

// PushParts is what a venue reports about the terminology and ledger parts
// of an applied push. A part the push did not carry is nil.
type PushParts struct {
	Terms  *PushTermsOutcome  `json:"terms,omitempty"`
	Ledger *PushLedgerOutcome `json:"ledger,omitempty"`
	// VoiceLeft names the voice profiles the push carried, with content that
	// differs from the venue's, that the venue already holds and so left as
	// they were: a project's voice lives on the venue once it is there, and
	// people edit it there. A profile the venue does not hold is created.
	VoiceLeft []string `json:"voice_left,omitempty"`
}

// Empty reports whether the push carried none of its parts.
func (p PushParts) Empty() bool { return p.Terms == nil && p.Ledger == nil && len(p.VoiceLeft) == 0 }
