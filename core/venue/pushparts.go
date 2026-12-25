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
	// OutsideRegion is PushLedgerOutcome's, for the edits in Suggested.
	OutsideRegion []string `json:"outside_region,omitempty"`
	// Waiting names the governed terms whose change waits for review in
	// ChangesetID: the change takes effect when the change-set merges.
	Waiting []string `json:"waiting,omitempty"`
}

// Empty reports whether the terminology part did nothing.
func (o *PushTermsOutcome) Empty() bool {
	return o == nil || (o.ConceptsApplied == 0 && o.RelationsApplied == 0 && o.ConceptsProposed == 0 && len(o.Waiting) == 0 && len(o.Suggested) == 0)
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
	// LeftToReview names the rules the push answered whose answer the venue
	// recorded as a suggestion, because a change somebody else sent to them
	// waits for a reviewer.
	LeftToReview []string `json:"left_to_review,omitempty"`
	// OutsideRegion names the terms the push sent for a point outside the
	// region the pusher manages terms in. The venue recorded each change
	// that holds one as a suggestion, whole.
	OutsideRegion []string `json:"outside_region,omitempty"`
	// InEffect names the terms and rules the push changed that would wait for a
	// reviewer, and took effect because the pusher owns the workspace and
	// nobody else could approve them.
	InEffect []string `json:"in_effect,omitempty"`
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
	// Retired names, in path order, the files this push found gone from the
	// source. The venue hides them and keeps their translations. Returned
	// names the files it had retired earlier that this push brought back.
	Retired  []string `json:"retired,omitempty"`
	Returned []string `json:"returned,omitempty"`
	// Outside is what the venue holds that no pattern of the recipe mentions:
	// files of a pattern or collection that left the recipe, and items made on
	// the venue or by a connector. The push left them as they were. Nil when
	// there are none, and for a push of named paths.
	Outside *PushOutside `json:"outside_recipe,omitempty"`
	// Merges is what the push left of the source texts somebody changed on
	// the venue since their files last pushed them. Nil when it met none.
	Merges *PushMerges `json:"merges,omitempty"`
	// Translations is what the venue did with the translations the push sent
	// from the files. Nil when it sent none.
	Translations *PushTranslations `json:"translations,omitempty"`
}

// PushOutside counts the items outside the recipe and names the first of them
// in path order.
type PushOutside struct {
	Count int      `json:"count"`
	Items []string `json:"items"`
}

// outsideNamed bounds how many items PushOutside names. Each push records it,
// and a project filled by a connector may hold thousands.
const outsideNamed = 20

// OutsideOf returns the items of held that no pattern of scope mentions and
// declared does not have, or nil when there are none.
func OutsideOf(held, declared Tree, scope Scope) *PushOutside {
	out := &PushOutside{}
	for _, p := range held.paths() {
		if _, ok := declared[p]; ok || scope.Mentions(p) {
			continue
		}
		out.Count++
		if len(out.Items) < outsideNamed {
			out.Items = append(out.Items, p)
		}
	}
	if out.Count == 0 {
		return nil
	}
	return out
}

// Empty reports whether the push carried none of its parts.
func (p PushParts) Empty() bool {
	return p.Terms == nil && p.Ledger == nil && len(p.VoiceLeft) == 0 &&
		len(p.Retired) == 0 && len(p.Returned) == 0 && p.Outside == nil && p.Merges.Empty() && p.Translations.Empty()
}

// PushMerges is what a push left of the source texts somebody changed on the
// venue. It names blocks and never their text.
type PushMerges struct {
	// Kept counts the blocks whose source stays as the venue holds it,
	// because the push still sends the version from before that change. The
	// push changed nothing of their source, and KeptUnits names the first
	// MergedUnitLimit of them.
	Kept      int          `json:"kept,omitempty"`
	KeptUnits []MergedUnit `json:"kept_units,omitempty"`
	// Conflicts counts the blocks with an open conflict: changed on the venue
	// and in the file since they last agreed, to two different texts, or
	// removed from the file after a change on the venue. The venue keeps its
	// own text until a person decides. ConflictUnits names the first
	// MergedUnitLimit of them.
	Conflicts     int            `json:"conflicts,omitempty"`
	ConflictUnits []ConflictUnit `json:"conflict_units,omitempty"`
}

// MergedUnitLimit bounds each list of PushMerges, which every push records.
const MergedUnitLimit = 1000

// MergedUnit names one block by its item and its durable key.
type MergedUnit struct {
	Item string `json:"item"`
	Unit string `json:"unit"`
}

// ConflictUnit names one block with an open conflict.
type ConflictUnit struct {
	MergedUnit
	// ID is the conflict's own id.
	ID string `json:"id"`
	// Field is what the conflict is about: "source", or "removed" for a
	// block the file no longer holds.
	Field string `json:"field"`
}

// Empty reports whether the push met no source changed on the venue.
func (m *PushMerges) Empty() bool { return m == nil || (m.Kept == 0 && m.Conflicts == 0) }
