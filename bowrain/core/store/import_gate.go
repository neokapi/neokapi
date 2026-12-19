package store

import (
	"context"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A file uploaded in the editor and a connector fetch store each translation
// the file carries (ReplaceItem). A status in a file is never a verdict, so
// they follow the rules a push follows (jobs.pushGovernor) for what the file
// states about review:
//
//  1. A translation arriving above translated is stored at translated, unless
//     the store already holds the same wording.
//  2. The same wording keeps the status the store holds, whatever the file
//     says.
//  3. New wording over an approved translation lands at translated when the
//     person who uploaded the file may review its language. Otherwise the
//     approved translation stays and the file's wording is not taken. A
//     fetch has no person, so it never replaces an approved translation.
//  4. The block history attributes an upload's translations to the uploader,
//     the request's actor, and a fetch's to nobody.
//  5. The upload and the fetch report each translation they did not take.

// ImportGate is who one upload or fetch comes from, and what it did not take.
// ReplaceItem and ReplaceItemBlocks apply it to every call: the gate the
// context carries (WithImportGate), or a fetch's when it carries none, so a
// caller that names nobody gets the strictest rules. The zero value is a
// fetch's: nobody may review.
type ImportGate struct {
	// Reviews reports whether the uploader holds review permission for a
	// language. Nil for a fetch.
	Reviews func(locale string) bool

	kept []KeptTranslation
}

// KeptTranslation is one translation an upload or a fetch did not take: the
// store kept the approved one it holds.
type KeptTranslation struct {
	ItemName string `json:"item"`
	Unit     string `json:"unit"`
	Locale   string `json:"locale"`
	Reason   string `json:"reason"`
}

// Reasons a translation in a file is not taken.
const (
	// KeptForReview: the uploader may not review the language, and the store
	// holds an approved translation with other wording.
	KeptForReview = "an approved translation is kept: replacing it needs review permission for the language"
	// KeptForFetch: a fetch brought other wording for an approved translation.
	KeptForFetch = "an approved translation is kept: a fetch does not replace one"
)

type importGateKey struct{}

// WithImportGate carries g on ctx for the ReplaceItem it is passed to.
func WithImportGate(ctx context.Context, g *ImportGate) context.Context {
	return context.WithValue(ctx, importGateKey{}, g)
}

// Governed is ctx carrying an import gate, and that gate: the one ctx
// carries, or a fetch's added when it carries none. ReplaceItem calls it
// before it stores anything, so the store's writes see the gate as well.
func Governed(ctx context.Context) (context.Context, *ImportGate) {
	if g, ok := ImportGateOn(ctx); ok {
		return ctx, g
	}
	g := &ImportGate{}
	return WithImportGate(ctx, g), g
}

// ImportGateOn is the gate ctx carries, if it carries one.
func ImportGateOn(ctx context.Context) (*ImportGate, bool) {
	g, ok := ctx.Value(importGateKey{}).(*ImportGate)
	return g, ok && g != nil
}

// AnonymousImport reports whether ctx carries a fetch's gate: the translations
// it stores are written by nobody, whoever asked for the fetch.
func AnonymousImport(ctx context.Context) bool {
	g, ok := ImportGateOn(ctx)
	return ok && g.Reviews == nil
}

// Kept is what the upload or fetch did not take, in the order it met them.
func (g *ImportGate) Kept() []KeptTranslation {
	if g == nil {
		return nil
	}
	return g.kept
}

// Govern applies the rules to the blocks a read of itemName stores, against
// the rows the store holds for the item, keyed by unit (StoredBlock.SourceID).
// The blocks' keys must be resolved (ResolveItemBlockKeys). It changes the
// blocks' translations in place.
func (g *ImportGate) Govern(itemName string, blocks []*model.Block, held map[string]*model.Block) {
	for _, b := range blocks {
		if b == nil {
			continue
		}
		keys := b.EditionKeys()
		if len(keys) < 2 {
			continue // the source alone
		}
		prior := held[b.Key]
		for _, k := range keys[1:] {
			in, ok := b.Edition(k)
			if !ok {
				continue
			}
			var have model.Edition
			holds := false
			if prior != nil {
				have, holds = prior.Edition(k)
			}
			switch {
			case holds && model.EditionRevision(prior, k) == model.EditionRevision(b, k):
				in.Status = have.Status
			case holds && model.TargetStatus(have.Status) == model.TargetStatusEstablished:
				if g.Reviews == nil || !g.Reviews(string(k.Locale)) {
					reason := KeptForFetch
					if g.Reviews != nil {
						reason = KeptForReview
					}
					g.kept = append(g.kept, KeptTranslation{ItemName: itemName, Unit: b.Key, Locale: string(k.Locale), Reason: reason})
					in = have
					break
				}
				in.Status = capAtTranslated(in.Status)
			default:
				in.Status = capAtTranslated(in.Status)
			}
			b.SetEdition(k, in)
		}
	}
}

// capAtTranslated is s, or translated for a status above it.
func capAtTranslated(s model.Status) model.Status {
	if model.TargetStatus(s).Rank() > model.TargetStatusTranslated.Rank() {
		return model.Status(model.TargetStatusTranslated)
	}
	return s
}

// HeldByUnit indexes an item's stored rows by the key Govern looks a block up
// by: the row's source id, or its row id for a row stored without one.
func HeldByUnit(rows []*venue.StoredBlock) map[string]*model.Block {
	out := make(map[string]*model.Block, len(rows))
	for _, sb := range rows {
		if sb == nil || sb.Block == nil {
			continue
		}
		key := sb.SourceID
		if key == "" {
			key = sb.ID
		}
		out[key] = sb.Block
	}
	return out
}
