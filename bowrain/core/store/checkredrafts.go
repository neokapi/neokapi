package store

import "context"

// A translation a model drafted that fails the checks at its point is drafted
// once more, told what failed, for each revision of its source. A redraft
// that fails again leaves that translation for review: the loop drafts it no
// more until its source changes. A translation that lacks only a word its region
// takes from its language is drafted once more when that is asked for. The
// ledger keeps one row per translation and source revision, beside the
// rejections a reviewer records.

// Check redraft states.
const (
	// CheckRedraftAsked: the translation is to be drafted again although it
	// fails only for words of the language beneath its own.
	CheckRedraftAsked = "asked"
	// CheckRedraftDrafted: the translation was drafted again against Basis.
	CheckRedraftDrafted = "drafted"
	// CheckRedraftHeld: the redraft failed the checks again, and the
	// translation waits for review.
	CheckRedraftHeld = "held"
)

// CheckRedraft is one translation's redraft after it failed the checks at its
// point: the unit as the decision ledger names it, the variant, and the
// revision of the source the redraft was made against.
type CheckRedraft struct {
	ItemName string
	Unit     string
	// Variant is the locale (and optional tone or channel) in EditionKey
	// text form, as the decision ledger stores it.
	Variant string
	// Basis is the source revision (StoredBlock.SourceRevision).
	Basis string
	State string
	// Check names the check that failed, as a person reads it, and Message
	// says what it found. For a held row they describe the redraft's
	// failure; otherwise the failure that was fed back to the redraft.
	Check   string
	Message string
}

// Key is the translation and source revision the row bounds.
func (r CheckRedraft) Key() CheckRedraftKey {
	return CheckRedraftKey{ItemName: r.ItemName, Unit: r.Unit, Variant: r.Variant, Basis: r.Basis}
}

// CheckRedraftKey names one translation at one source revision.
type CheckRedraftKey struct {
	ItemName, Unit, Variant, Basis string
}

// CheckRedraftLedger keeps the redrafts. Both persistent stores implement it;
// a producer that finds none redrafts nothing for a failed check.
type CheckRedraftLedger interface {
	// RecordCheckRedrafts writes each row, replacing the row of the same
	// translation and source revision, and removes the rows of the same
	// translation at any other source revision: a changed source is drafted
	// again.
	RecordCheckRedrafts(ctx context.Context, projectID, stream string, rows []CheckRedraft) error
	// ListCheckRedrafts returns the rows of one item on the stream, or
	// every row on the stream when itemName is empty.
	ListCheckRedrafts(ctx context.Context, projectID, stream, itemName string) ([]CheckRedraft, error)
}
