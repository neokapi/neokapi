package change

import (
	"context"

	"github.com/neokapi/neokapi/core/model"
)

// Assets applies the operations that change no document's text: decide, and
// the asset operations term, memory and recipe. A host implements it over its
// decision ledger and its stores. Without one the service refuses these
// operations as unsupported.
type Assets interface {
	// Prepare checks op before anything is written, so that a change set
	// whose asset operation would fail is refused whole. target is set for
	// decide.
	Prepare(ctx context.Context, actor Actor, op Op, target *DecisionTarget) *Error
	// Apply writes op once the change set's content has landed. It returns
	// applied, or unchanged when the store already says that.
	Apply(ctx context.Context, actor Actor, set *Set, op Op, target *DecisionTarget) (OpStatus, *Error)
}

// AssetBatcher is the optional capability of Assets to apply one change set's
// decisions and asset operations as a batch. The service calls Batch once the
// content has landed, applies every operation through the Assets it returns,
// and calls done after the last. A host uses it to read what every decision
// shares once per change set rather than once per decision, and to write the
// batch's records together.
type AssetBatcher interface {
	Batch(ctx context.Context) (batch Assets, done func(context.Context) *Error)
}

// DecisionTarget is the edition a decide operation binds to.
type DecisionTarget struct {
	// Doc is the document the edition belongs to.
	Doc DocInfo
	// Ref is the edition, canonical.
	Ref Ref
	// Place is where the edition lives.
	Place Place
	// Rev is the edition's revision once the change set's content landed:
	// the content the decision is about. SourceRev is the authoritative
	// edition's revision beside it, the basis a decision on a derived edition
	// is recorded against; for a decision on the authoritative edition the two
	// are the same.
	Rev       string
	SourceRev string
	// Text is the edition's plain text at Rev, and SourceText the plain text
	// of the document's own edition beside it: the pairing a decision is
	// recorded against. A host binds the decision to these, which the
	// service read under the commit lock, and never to a later read of the
	// file.
	Text       string
	SourceText string
	// Role is the edition's role in its block.
	Role Role
}

// EditionStates says where a document's derived editions stand: the status
// of each and the basis it was made from. A host answers from its decision
// ledger and its records. A read asks once per document it reads and says
// how many blocks it shows, so a host can look up each block of a short read
// and read its records for the whole document once for a long one. Without
// one a read reports the status the document holds and no basis.
type EditionStates interface {
	// Document returns where the derived editions of doc stand, for one read
	// of it. shows is at most how many blocks the read shows: a page's limit,
	// or the number of blocks it names, and zero for a read of every block.
	Document(ctx context.Context, doc DocInfo, shows int) DocumentStates
}

// DocumentStates says where the derived editions of one document's blocks
// stand.
type DocumentStates interface {
	EditionState(b *model.Block, k model.EditionKey) (EditionState, bool)
	// Approves reports whether somebody has approved edition k of b, as it
	// reads, for the authoritative edition as it reads. Such an edition is
	// not stale, whatever it was made from. A read asks only about an edition
	// made from an authoritative edition that has moved.
	Approves(b *model.Block, k model.EditionKey) bool
	// Outdated reports whether edition k of b, as it reads, was made or
	// decided on for an authoritative edition that has changed since. An error
	// means that the records of the edition could not be read. Read only for an
	// approval.
	Outdated(b *model.Block, k model.EditionKey) (bool, error)
	// Replaced reports whether a newer edition k of b, made for the
	// authoritative one as it reads, is stored outside the document. An error
	// means that the store could not be read. Read only for an approval of an
	// outdated edition.
	Replaced(b *model.Block, k model.EditionKey) (bool, error)
}

// EditionState is where a derived edition stands.
type EditionState struct {
	Status model.Status
	// Basis is the authoritative edition's revision the edition was made
	// from.
	Basis string
	// Stale reports that the edition was made for an earlier authoritative
	// edition although no Basis is known, as for an edit made outside kapi.
	Stale bool
}
