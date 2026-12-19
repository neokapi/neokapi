package source

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
)

// The decisions content type, client half. A push carries the decisions that
// apply to this checkout, read from the project's ledger; a pull records the
// server's ledger into it. Records reconcile last-writer-wins by their Updated
// stamp in both directions.

// workingStore returns the project's decision ledger and this checkout's view
// of it.
//
// Not opened here and not closed by the caller: the App owns the handle, one per
// project root however many times a push or a pull asks for it. Both directions
// write through the handle the surrounding process already holds, which is the
// only way the in-process write gate can order them against whatever else that
// process is writing.
func (c *Connector) workingStore(ctx context.Context) (*state.WorkStore, error) {
	if c.app == nil {
		return nil, errors.New("connector has no host app, so block state cannot reach the project store")
	}
	return c.app.OpenProjectState(ctx, c.project.Root)
}

// bindRefsToStore ties this project's recorded positions to the store they were
// consumed into, dropping them when that store has been replaced.
//
// Best-effort: a connector with no App and a store that will not open both
// leave the positions where they are. None of
// them is evidence that the store changed, and replaying a change feed on a
// guess would be a full re-pull on every contact.
func (c *Connector) bindRefsToStore(ctx context.Context) {
	if c.app == nil || c.refs == nil {
		return
	}
	db, err := c.app.ProjectDB(ctx, c.project.Root)
	if err != nil {
		return
	}
	id, err := db.InstanceID(ctx)
	if err != nil {
		return
	}
	c.refs.BindStore(id)
}

// variantText renders an EditionKey in its wire text form ("nb", "fr;tone=…").
func variantText(k model.EditionKey) string {
	b, err := k.MarshalText()
	if err != nil {
		return string(k.Locale)
	}
	return string(b)
}

// projectDecisions reads the decisions that apply to this checkout and maps
// them to the wire form.
//
// It reads the ledger rather than the committed shards, so a decision reaches
// the venue as soon as it is made rather than waiting for someone to write the
// record out. What it sends is what the checkout holds: for each unit, the
// entry recorded for the source and the translation the checkout has now.
//
// The item each unit is scoped to is the path of the document its key names
// (itemPaths), and the scope verbatim when the scope is a path already or names
// no document the project holds: the document the unit was decided in, as the
// connector names items.
func (c *Connector) projectDecisions(ctx context.Context) ([]venue.UnitDecision, error) {
	st, err := c.workingStore(ctx)
	if err != nil {
		return nil, fmt.Errorf("open project state: %w", err)
	}
	// The committed shards are read first, so a push carries what a `git pull`
	// brought into this checkout as well as what was decided in it.
	if err := st.Import(ctx); err != nil {
		return nil, fmt.Errorf("read the project's committed record: %w", err)
	}
	units, err := st.All(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the project's decisions: %w", err)
	}
	if len(units) == 0 {
		return nil, nil
	}

	docPaths := c.itemPaths(ctx, st)

	out := make([]venue.UnitDecision, 0, len(units))
	for _, u := range units {
		item := u.Scope
		if p, ok := docPaths[u.Scope]; ok && p != "" {
			item = p
		}
		// The note travels as the person typed it and the agent host as its
		// own field, whichever form the record holds.
		note, host := u.Decision.Said()
		out = append(out, venue.UnitDecision{
			ItemName: item,
			Unit:     u.Unit,
			Variant:  variantText(u.Variant),
			Status:   string(u.Status),
			// The pairing travels by revision, so the venue's ledger names the
			// content the decision was made on as the project's record does,
			// inline codes included.
			Revision:    u.Revision,
			Basis:       u.Basis,
			ReviewState: u.Decision.ReviewState,
			DecidedBy:   u.Decision.By,
			DecidedAt:   u.Decision.At,
			Note:        note,
			AgentHost:   host,
			Reasons:     u.Decision.Reasons,
			Parked:      u.Decision.Parked,
			Assignee:    u.Decision.Assignee,
			// The context the answer stands under travels with the decision,
			// so the venue's ledger says what the project's record says and a
			// pull brings it back to a checkout that never recorded it.
			GoverningFingerprint: u.GoverningFingerprint,
			Updated:              u.Updated,
		})
	}
	return out, nil
}

// itemPaths maps each document key the project's records may name to the
// path of its document. A key this checkout resolved maps to the path it
// resolved it at (state.WorkStore.DocumentPaths), and one the project adopted
// elsewhere to the path of its latest adoption. A source file neither names
// maps under the key its path derives to (reconcile.DocumentKeyFor), which is
// the key the change service files a decision under for a document no
// extraction has resolved yet.
func (c *Connector) itemPaths(ctx context.Context, st *state.WorkStore) map[string]string {
	out := map[string]string{}
	if m, err := st.DocumentPaths(ctx); err == nil {
		maps.Copy(out, m)
	}
	if adopted, err := st.AdoptedDocuments(ctx); err == nil {
		for _, d := range adopted {
			if out[d.Key] == "" && d.Key != "" {
				out[d.Key] = d.Path
			}
		}
	}
	for _, rel := range c.contentPaths() {
		item := filepath.ToSlash(rel)
		if key := reconcile.DocumentKeyFor(item); out[key] == "" {
			out[key] = item
		}
	}
	return out
}

// checkoutKeyed names each pulled decision's unit by the key the checkout's
// records name its block by.
//
// The venue files a unit under the key a push resolved its block to
// (Block.Key), and the checkout names the block by the key its reader gives
// it. A pull resolves the checkout's source against the venue's tree, as a push
// does, and files each decision under the reader's key of the block that
// resolves to its unit, so the change service and a flow read it on the block
// it judges. A decision whose unit no block of the checkout resolves to, and
// every decision when the tree cannot be read, keeps the venue's key.
func (c *Connector) checkoutKeyed(ctx context.Context, pulled []venue.UnitDecision) []venue.UnitDecision {
	if len(pulled) == 0 || c.client == nil {
		return pulled
	}
	tree, err := c.client.Tree(ctx, c.pushScope(nil))
	if err != nil {
		slog.DebugContext(ctx, "read the venue's tree to key pulled decisions", "error", err)
		return pulled
	}
	scan, err := c.scanLocal(ctx, nil)
	if err != nil {
		slog.DebugContext(ctx, "read the source to key pulled decisions", "error", err)
		return pulled
	}
	local := localBlockKeys(scan.blocks)
	fetched := tree.Tree()
	host.ResolveIdentity(scan.blocks, host.Priors{Documents: fetched.Units(), Units: fetched.Priors()})
	type unitAt struct{ item, unit string }
	byVenue := map[unitAt]string{}
	for item, blocks := range scan.blocks {
		for _, b := range blocks {
			byVenue[unitAt{item, convergence.BlockKey(b)}] = local[b]
		}
	}
	out := make([]venue.UnitDecision, len(pulled))
	for i, d := range pulled {
		if k, ok := byVenue[unitAt{d.ItemName, d.Unit}]; ok && k != "" {
			d.Unit = k
		}
		out[i] = d
	}
	return out
}

// recordPulledDecisions reconciles the server's decision ledger into the
// project's: a record newer than the local one (by Updated) is recorded; an
// older or identical one is left alone. `kapi commit` writes it into the
// shards.
//
// Recording is idempotent. An entry is addressed by what it says, so a
// decision the ledger already holds is held once however often it arrives.
// The venue serves its whole ledger on every pull page, so a project whose
// store was deleted gets its decisions back on the next pull. The position is
// bound to the store that consumed it (refcache.Cache.BindStore), so a new
// store replays the feed rather than resuming from a position it never
// reached.
//
// It also counts the records it could not record. A decision whose variant
// does not parse is skipped, which is not fatal, and the count says the
// reviewer's verdict is missing from this checkout.
func (c *Connector) recordPulledDecisions(ctx context.Context, pulled []venue.UnitDecision) (recorded, skipped int, err error) {
	st, err := c.workingStore(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("open project state: %w", err)
	}
	// A record is filed under its document's key, as the change service files
	// a decision made here (host.DocumentIndex.Scope), so the project holds one
	// record for each unit. Records an earlier pull filed under the path move
	// there first.
	docs, err := c.app.DocumentIndex(ctx, c.project.Root)
	if err != nil {
		return 0, 0, fmt.Errorf("read the project's documents: %w", err)
	}
	if err := st.RekeyAddresses(ctx, docs.Key); err != nil {
		return 0, 0, fmt.Errorf("file pulled records under their documents' keys: %w", err)
	}
	if len(pulled) == 0 {
		return 0, 0, nil
	}

	for _, d := range pulled {
		if !d.IsDecision() {
			// A record of what the venue produced (a translation and the
			// source it was made from) decides nothing, and the ledger holds
			// decisions only. The translation itself arrives as content, and
			// the pull records its write in the block history.
			continue
		}
		var variant model.EditionKey
		if err := variant.UnmarshalText([]byte(d.Variant)); err != nil || variant.Locale == "" {
			skipped++
			continue
		}
		// A venue older than AgentHost sends the agent host inside the note.
		d = venue.SplitNote(d)
		scope := d.ItemName
		if scope != "" && !reconcile.IsDocumentKey(scope) {
			scope = docs.Key(scope)
		}
		k := state.Key{Scope: scope, Unit: d.Unit, Variant: variant}
		if prev, ok := st.Get(ctx, k); ok {
			if prev.Updated != "" && d.Updated != "" && !state.UpdatedBefore(prev.Updated, d.Updated) {
				continue // local record is as new or newer: leave it
			}
		}
		next := state.UnitState{
			Unit:    d.Unit,
			Variant: variant,
			Status:  model.TargetStatus(d.Status),
			// The pairing rides down with the decision. Without the basis a
			// pulled approval would arrive with nothing to say which source it
			// blessed, and every unit reviewed on the server would read as
			// current here however far its source had moved since.
			Revision: d.Revision,
			Basis:    d.Basis,
			Decision: state.Decision{
				ReviewState: d.ReviewState,
				By:          d.DecidedBy,
				At:          d.DecidedAt,
				Note:        d.Note,
				AgentHost:   d.AgentHost,
				Reasons:     d.Reasons,
				Parked:      d.Parked,
				Assignee:    d.Assignee,
			},
			GoverningFingerprint: d.GoverningFingerprint,
			Updated:              d.Updated,
			Scope:                scope,
		}
		if err := st.RecordEntry(ctx, next, d.DecidedBy, state.OriginVenue); err != nil {
			return recorded, skipped, fmt.Errorf("record block state %s/%s: %w", d.Unit, d.Variant, err)
		}
		recorded++
	}
	return recorded, skipped, nil
}
