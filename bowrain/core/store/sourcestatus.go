package store

import (
	"cmp"
	"context"
	"maps"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// PropSourceStatus is the reserved block-property key that carries a Block's
// source-authoring status (written→established) through the store's
// properties JSON. The ContentStore serializes only Block.Properties for a
// block's source-side metadata, and it has no SourceStatus column, so the
// source-first convergence hold would lose the status it stamps unless the
// stores fold it into properties on write and lift it back out on read. The key
// is identical to the one core/venue uses on the wire, so the value
// round-trips losslessly across push → store → read.
const PropSourceStatus = "__source_status"

// PropSettledRevision is the block-property key under which source settlement
// records the revision of the source it judged (StoredBlock.SourceRevision).
// The venue writes it and no producer does. A push must not carry it from the
// stored row onto the block it stores: the store hashes a pushed block's
// properties into its context hash, and a stamp the producer never had makes
// that hash differ from the producer's on every later push.
const PropSettledRevision = "__source_settled_revision"

// VenueOwnedProperty reports whether key is a property the venue stamps on a
// stored block, as opposed to one a producer reads from a document.
func VenueOwnedProperty(key string) bool {
	return key == PropSourceStatus || key == PropSettledRevision
}

// SettleSource gives a block the source status its current source earns. It
// runs the provider-free source checks the local converge's translate-after
// stage runs (check.SettleSourceStatus), so the server and the CLI hold a block
// on the same findings, and stamps the revision it judged. A status stamped
// against another revision goes back to the authored baseline first, a person's
// approval included, because it describes a source the block no longer holds.
//
// wording is what the word rules and the voice at the item's place find in the
// source (jobs.StreamChecks.SettleSource resolves them).
//
// It changes sb and writes nothing. A run settles a stream this way and
// persists what moved; an estimate settles what it reads and drops it.
func SettleSource(ctx context.Context, sb *venue.StoredBlock, wording ...check.Finding) {
	b := sb.Block
	if sourceChangedSinceSettle(sb) {
		b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusNew))
	}
	check.SettleSourceStatus(ctx, b, wording...)
	StampSettledRevision(b, cmp.Or(sb.SourceRevision, bareRevision(b)))
}

// SourceSettled reports whether the source status of sb was stamped against
// the source it holds now.
func SourceSettled(sb *venue.StoredBlock) bool {
	at := SettledRevision(sb.Block)
	return at != "" && (at == sb.SourceRevision || at == bareRevision(sb.Block))
}

// bareRevision is the revision of the source wording under no language: what a
// row is settled at when the store has given it no revision, because its source
// was last written before the store kept them. The store gives it one with the
// next write, of a translation too, and the wording is then still the one that
// was judged.
func bareRevision(b *model.Block) string {
	return venue.SourceRevision(b, "")
}

// SourceReady reports whether a project at level lets the source of sb be
// translated: it was settled at the wording it holds now, and the level admits
// what settling found. A status stamped on another wording says nothing about
// this one, so a text whose rules could not be read since it changed waits.
func SourceReady(level model.TranslateAfterLevel, sb *venue.StoredBlock) bool {
	return level == model.TranslateAfterNone || (SourceSettled(sb) && level.AdmitsBlock(sb.Block))
}

// sourceChangedSinceSettle reports whether the source of sb differs from the one
// its source status was last stamped against. A block with no committed status
// (New) has nothing stale to reset. A block with a committed status but no
// recorded revision is a status that has not yet been through a settle pass, e.g.
// an approval pushed from the wire (core/venue carries __source_status but not the
// settled revision). It reads as unchanged, so the first settle verifies the
// approval instead of dropping it, and records the revision that shows any later
// change.
func sourceChangedSinceSettle(sb *venue.StoredBlock) bool {
	b := sb.Block
	if src, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{})); src.Status == model.Status(model.SourceStatusNew) {
		return false
	}
	return SettledRevision(b) != "" && !SourceSettled(sb)
}

// SettledRevision reads the source revision a block's source status was last
// stamped against (empty when never settled).
func SettledRevision(b *model.Block) string {
	return b.Properties[PropSettledRevision]
}

// StampSettledRevision records the source revision a block's source status was
// judged against, so the next settle can detect a source change.
func StampSettledRevision(b *model.Block, currentRevision string) {
	if currentRevision == "" {
		return
	}
	if b.Properties == nil {
		b.Properties = map[string]string{}
	}
	b.Properties[PropSettledRevision] = currentRevision
}

// DropSourceStatusProperty takes PropSourceStatus off the properties of blocks
// handed to a store's StoreBlocks or StoreBlocksForItem: a push, an upload, a
// flow run. A block's source status travels as the status of its authoritative
// edition, which this leaves alone, and a block read from a store never holds
// the key, so a block that names it is setting a status the store would read
// back as the block's own. The key is deleted in place, and a block it was the
// only property of is left with none.
//
// The settle stamp is not dropped here. A writer that reads a row, changes its
// source and stores it again must carry the stamp, or settlement cannot tell
// that an approved source changed. The stamp comes off a pushed block where a
// push is staged.
func DropSourceStatusProperty(blocks []*model.Block) {
	for _, b := range blocks {
		if b == nil {
			continue
		}
		if _, named := b.Properties[PropSourceStatus]; !named {
			continue
		}
		delete(b.Properties, PropSourceStatus)
		if len(b.Properties) == 0 {
			b.Properties = nil
		}
	}
}

// TranslateAfterProperty is the project Properties key that holds the recipe's
// `defaults.translate_after` level (written | established | none). A push
// carries the recipe's level and ApplyRecipeSettings writes it here; once
// written, the server reads this property and nothing else.
const TranslateAfterProperty = "translate_after"

// TranslateAfterFor resolves a project's translate_after level from its
// settings, applying the default (`written`) when unset. A value the recipe
// schema does not recognize falls back to the default rather than silently
// disabling the hold. It is the single reader both the server orchestrator and
// the translation worker consult, so the hold is enforced identically at the
// fan-out decision and at the per-block translation.
func TranslateAfterFor(proj *Project) model.TranslateAfterLevel {
	raw := ""
	if proj != nil && proj.Properties != nil {
		raw = proj.Properties[TranslateAfterProperty]
	}
	level, _ := model.ResolveTranslateAfter(raw)
	return level
}

// PropsForStore returns the block's Properties augmented with the status of its
// authoritative edition, under the reserved PropSourceStatus key, ready to
// serialize into the store's properties JSON. It never mutates the block's own
// map (copy-on-write). A block whose source carries no committed status returns
// its Properties unchanged, so the common case carries no extra key.
func PropsForStore(b *model.Block) map[string]string {
	if b == nil {
		return nil
	}
	src, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{}))
	if src.Status == "" {
		return b.Properties
	}
	props := make(map[string]string, len(b.Properties)+1)
	maps.Copy(props, b.Properties)
	props[PropSourceStatus] = string(src.Status)
	return props
}

// ApplySourceStatusFromProps lifts the reserved PropSourceStatus key out of a
// block's freshly-scanned Properties onto the status of its authoritative
// edition, and strips it, so the status never leaks back out as an ordinary
// property. It is the read-side counterpart of PropsForStore. The status is
// part of the block as stored, so it is set alone: the source content and its
// origin stay as the scan produced them.
func ApplySourceStatusFromProps(b *model.Block) {
	if b == nil || b.Properties == nil {
		return
	}
	status, ok := b.Properties[PropSourceStatus]
	if !ok {
		return
	}
	b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(status))
	delete(b.Properties, PropSourceStatus)
	if len(b.Properties) == 0 {
		b.Properties = nil
	}
}
