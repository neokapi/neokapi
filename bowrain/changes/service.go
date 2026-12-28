package changes

import (
	"context"
	"slices"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/venue"
)

// Origin is the surface the server's change service reports in each record.
const Origin = "server"

// streamOps are the operations a row keeps whatever the item's format: the
// content in either form, an edition removed, and stand-off annotations, which
// a row stores beside the content.
var streamOps = []change.Kind{
	change.KindSetContent, change.KindReplaceText, change.KindRemoveEdition,
	change.KindAnnotate, change.KindUnannotate,
}

// Describe is what a stream holds of the contract for an item of format f:
// the operations every row keeps, and what the format's writer declares it can
// write (set_attribute, mark, new codes), which an export of the item writes.
// A stream adds and removes no block through a change set: its blocks come
// from a push or an upload.
func Describe(f change.FormatFacts) change.Description {
	edit := f.Edit.Clone()
	edit.Structural = nil
	return change.FormatOps(change.FormatDecl{
		Format:   f.Name,
		Editions: change.EditionsInFile,
		Base:     slices.Clone(streamOps),
		Edit:     edit,
	})
}

// NewService returns the change service over home: the formats reg declares,
// the stream's description of them, the history of each edition home records,
// and opts (the policy, the commit check, the recorder and the decisions the
// caller brings).
func NewService(home *Home, reg *registry.FormatRegistry, opts ...change.Option) *change.Service {
	base := []change.Option{change.WithDescriber(Describe), change.WithOrigin(Origin), change.WithHistories(home), change.WithEditionStates(RowStates{})}
	return change.NewService(filehome.Formats{Registry: reg}, change.OneHome(home), append(base, opts...)...)
}

// RowStates reads the rows that a read already has, which record the status
// of each edition and what it was made from.
type RowStates struct{}

func (RowStates) Document(context.Context, change.DocInfo, int) change.DocumentStates {
	return RowStates{}
}

func (RowStates) EditionState(*model.Block, model.EditionKey) (change.EditionState, bool) {
	return change.EditionState{}, false
}

// Approves reads the row's status: a row keeps an approval only while it holds
// for the source of the row (store.DecisionProjects).
func (RowStates) Approves(b *model.Block, k model.EditionKey) bool {
	e, ok := b.Edition(k)
	return ok && e.Status == model.Status(model.TargetStatusEstablished)
}

// Outdated compares what the row records about the original of its translation
// with the original it has now. A stream that has a decision ledger reads both
// (venue.TranslationStale).
func (RowStates) Outdated(b *model.Block, k model.EditionKey) (bool, error) {
	return venue.TranslationStale(b, k, venue.UnitDecision{}, model.EditionRevision(b, model.EditionKey{})), nil
}

// Replaced is false for every edition. A new translation replaces the one in the
// row, so a stream has one translation of a text in each language.
func (RowStates) Replaced(*model.Block, model.EditionKey) (bool, error) { return false, nil }
