package contextop

import (
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"
)

// ItemKind names the store an attested item lives in.
type ItemKind string

const (
	// ItemOp is an operation of this log that carries a subject: a term rule
	// or a note. Its revision is Record.Revision.
	ItemOp ItemKind = "op"
	// ItemConcept is a concept of the terms store. Its revision is the
	// concept's revision there.
	ItemConcept ItemKind = "concept"
	// ItemVoiceRule is one rule of a voice profile. Its ID is the rule's id
	// within the profile, and Profile names the profile.
	ItemVoiceRule ItemKind = "voice_rule"
)

// ItemRef names one item a person can attest, in whichever store holds it.
type ItemRef struct {
	Kind    ItemKind `json:"kind"`
	ID      string   `json:"id"`
	Profile string   `json:"profile,omitempty"`
}

// ReviewBasis is the ground an attestation is valid on, decided by the
// writer that records it and never chosen by the reviewer.
type ReviewBasis string

const (
	// BasisPeer is a review of an item another person wrote.
	BasisPeer ReviewBasis = "peer"
	// BasisAgentAuthored is a review, by the member an agent or a tool ran
	// for, of what that agent or tool wrote.
	BasisAgentAuthored ReviewBasis = "agent_authored"
	// BasisSoloOwner is the workspace owner reviewing their own item where no
	// other member could review it.
	BasisSoloOwner ReviewBasis = "solo_owner"
	// BasisSelfWarned is a reviewer's own item, where the policy lets authors
	// decide about their own work: it is off, or it warns rather than blocks.
	BasisSelfWarned ReviewBasis = "self_warned"
	// BasisUnknownAuthor is a review of an item that no record names an author
	// for, admitted as a reviewer's own is (BasisSelfWarned). The reviewer may
	// be its author, so it is no peer's review.
	BasisUnknownAuthor ReviewBasis = "unknown_author"
	// BasisSelfReview is the member who directed an agent's or a tool's work
	// reviewing it where a peer decides: the member has seen and checked it,
	// and it waits for a peer's keep. It covers no revision (Reviews), and
	// SelfReviews reads it.
	BasisSelfReview ReviewBasis = "self_review"
)

// VerdictKeep is the one verdict an attestation records: the reviewer read
// the item at the revision named and keeps it. Retiring or changing an item
// is an operation of its own and needs no attestation.
const VerdictKeep = "keep"

// Attestation is what an attest operation carries: a person read one item at
// one revision and keeps it. It changes nothing in force.
type Attestation struct {
	Item     ItemRef     `json:"item"`
	Revision string      `json:"revision"`
	Verdict  string      `json:"verdict"`
	Basis    ReviewBasis `json:"basis"`
}

// Review is the latest attestation of an item, as the fold reads it.
type Review struct {
	// ID is the attest operation's id.
	ID       string        `json:"id"`
	By       optypes.Actor `json:"by"`
	At       time.Time     `json:"at"`
	Revision string        `json:"revision"`
	Basis    ReviewBasis   `json:"basis"`
}

// Current reports whether the review covers the item at revision.
func (r *Review) Current(revision string) bool {
	return r != nil && r.Revision != "" && r.Revision == revision
}

// Reviews returns the latest attestation of every item the records attest,
// keyed by ItemRef.Key. The records are read in id order, so a later
// attestation of an item replaces an earlier one. An attestation set aside by
// a reset is left out, and so is one an agent or a tool recorded: only a
// person reviews (PersonDecides), and a server reads an operation a tool
// pushed as the tool's, whatever actor the operation names.
//
// A self-review (BasisSelfReview) decides nothing, so it is not among them.
func Reviews(records []Record) map[ItemRef]*Review {
	return latestAttestations(records, func(b ReviewBasis) bool { return b != BasisSelfReview })
}

// SelfReviews returns the latest self-review of every item the records
// self-review (BasisSelfReview), keyed as Reviews keys them.
func SelfReviews(records []Record) map[ItemRef]*Review {
	return latestAttestations(records, func(b ReviewBasis) bool { return b == BasisSelfReview })
}

// latestAttestations is the latest attestation of each item whose basis
// counts, read as Reviews reads them.
func latestAttestations(records []Record, counts func(ReviewBasis) bool) map[ItemRef]*Review {
	out := map[ItemRef]*Review{}
	var latest map[ItemRef]string
	for _, r := range records {
		if r.Kind != KindAttest || r.Attest == nil || r.Status == optypes.StatusReset {
			continue
		}
		if r.Actor.Kind != "" && r.Actor.Kind != optypes.ActorPerson {
			continue
		}
		if !counts(r.Attest.Basis) {
			continue
		}
		key := r.Attest.Item
		if latest == nil {
			latest = map[ItemRef]string{}
		}
		if prev, ok := latest[key]; ok && prev > r.ID {
			continue
		}
		latest[key] = r.ID
		out[key] = &Review{
			ID:       r.ID,
			By:       r.Actor,
			At:       r.At.UTC(),
			Revision: r.Attest.Revision,
			Basis:    r.Attest.Basis,
		}
	}
	return out
}

// sameScope reports whether two scopes say the same thing, so a keep that
// restates the scope its target already holds leaves the revision alone.
func sameScope(a, b Scope) bool {
	levelOf := func(l Level) Level {
		if l == "" {
			return LevelProject
		}
		return l
	}
	if levelOf(a.Level) != levelOf(b.Level) || a.AllProfiles != b.AllProfiles || len(a.Coordinates) != len(b.Coordinates) {
		return false
	}
	for k, v := range a.Coordinates {
		if b.Coordinates[k] != v {
			return false
		}
	}
	return sameInstant(a.ValidFrom, b.ValidFrom) && sameInstant(a.ValidTo, b.ValidTo)
}

func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}
