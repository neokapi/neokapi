package source

import (
	"context"
	"fmt"
	"log/slog"
	"sort"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
)

// The edition writes a push carries beside the decisions.
//
// What a run on this checkout made, and from which source, is in the project's
// block history, which a venue does not read. So a push sends, for each
// translation the checkout holds of the documents it scans, the recorded write
// that left it as it is (venue.EditionWrite). By its source a venue grades the
// translation stale, and by its writer it asks for a second reviewer.
//
// Every branch of the checkout writes to one history, so the push looks up the
// write by the revision a translation holds now, not the latest one.

// localBlockKeys keeps the key each scanned block had before the push
// resolved it against the venue's identities: the key the block history
// records its changes under.
func localBlockKeys(blockMap map[string][]*model.Block) map[*model.Block]string {
	out := map[*model.Block]string{}
	for _, blocks := range blockMap {
		for _, b := range blocks {
			out[b] = change.BlockKey(b)
		}
	}
	return out
}

// projectEditionWrites reads, for each document the push scanned, the
// recorded write that left every translation the checkout holds of its blocks
// as it is, named as the venue names the unit. A block the scan no longer
// finds, a translation the checkout no longer holds, and the document's own
// edition are left out. A document whose translations cannot be read sends
// none.
//
// made says, for the translations a run, a person or an agent made here, how
// each was made: the model or the content memory behind it, or the agent.
func (c *Connector) projectEditionWrites(ctx context.Context, blockMap map[string][]*model.Block, local map[*model.Block]string) (writes []venue.EditionWrite, made map[[3]string]model.Origin, err error) {
	if c.app == nil || len(blockMap) == 0 {
		return nil, nil, nil
	}
	db, err := c.app.ProjectDB(ctx, c.project.Root)
	if err != nil {
		return nil, nil, fmt.Errorf("open the project store: %w", err)
	}
	hist := db.History()
	empty, err := hist.Empty(ctx)
	if err != nil || empty {
		return nil, nil, err
	}
	docs, err := c.app.DocumentIndex(ctx, c.project.Root)
	if err != nil {
		return nil, nil, fmt.Errorf("read the project's documents: %w", err)
	}
	items := make([]string, 0, len(blockMap))
	for item := range blockMap {
		items = append(items, item)
	}
	sort.Strings(items)

	made = map[[3]string]model.Origin{}
	for _, item := range items {
		key := docs.Key(item)
		rows, err := hist.Latest(ctx, key)
		if err != nil {
			return nil, nil, fmt.Errorf("read the block history of %s: %w", item, err)
		}
		if len(rows) == 0 {
			continue
		}
		byKey := make(map[string]*model.Block, len(blockMap[item]))
		for _, b := range blockMap[item] {
			byKey[local[b]] = b
		}
		var asked []model.EditionKey
		seen := map[string]bool{}
		for _, r := range rows {
			k, err := model.ParseEditionKey(r.Edition)
			if err != nil || k.Locale == "" || seen[r.Edition] {
				continue
			}
			seen[r.Edition] = true
			asked = append(asked, k)
		}
		held, err := c.app.EditionRevisions(ctx, c.project.RecipePath(), item, asked)
		if err != nil {
			slog.DebugContext(ctx, "read the translations a push describes", "item", item, "error", err)
			continue
		}
		for _, r := range rows {
			b := byKey[r.Block]
			if b == nil {
				continue
			}
			k, err := model.ParseEditionKey(r.Edition)
			if err != nil || k.Locale == "" || b.IsSourceEdition(k) {
				continue
			}
			rev, ok := held[history.EditionRef{Block: r.Block, Edition: r.Edition}]
			if !ok || rev == model.AbsentRevision {
				continue
			}
			if r.After != rev {
				wrote, found, err := hist.Wrote(ctx, key, r.Block, r.Edition, rev)
				if err != nil {
					return nil, nil, fmt.Errorf("read the block history of %s: %w", item, err)
				}
				if !found {
					continue
				}
				r = wrote
			}
			if host.FoundByFlow(r) {
				// A run came to a wording that the file had. Whoever wrote it
				// did so before.
				if r, err = c.beforeFlow(ctx, hist, key, r); err != nil {
					return nil, nil, fmt.Errorf("read the block history of %s: %w", item, err)
				}
			}
			w := venue.EditionWrite{
				ItemName: item, Unit: convergence.BlockKey(b), Variant: variantText(k),
				Revision: r.After, Writer: r.Actor, Origin: r.Origin,
			}
			if r.Actor == string(change.ActorTool) {
				w.GoverningFingerprint = r.Producer.ContextFingerprint
			}
			if r.Origin != history.OriginPull {
				// The revision of the source the write was made from. The
				// history holds it under the key the run's reader filed the
				// source by, and it travels as the venue takes the revision
				// of the source it holds (venue.Basis).
				w.Basis = venue.Basis(b, c.sourceLanguage(), r.Basis)
			}
			if w.KnowsNoBasis() {
				w.Basis = besideSource(b, c.sourceLanguage(), k, r)
			}
			writes = append(writes, w)
			if o := r.Producer; (o.Kind != "" || o.Tool != "") && (w.ByARun() || w.ByHand()) {
				made[[3]string{w.ItemName, w.Unit, w.Variant}] = o
			}
		}
	}
	return writes, made, nil
}

// beforeFlow returns the change that left the wording that a run came to at r. A
// wording that nothing on record left was in the file before kapi read it: somebody
// wrote it outside kapi, beside the original the run found it with.
func (c *Connector) beforeFlow(ctx context.Context, hist *history.Store, doc string, r history.Row) (history.Row, error) {
	rows, err := hist.Edition(ctx, doc, r.Block, r.Edition, maxChangesRead)
	if err != nil {
		return r, err
	}
	for _, earlier := range rows {
		if earlier.After == r.After && !host.FoundByFlow(earlier) {
			return earlier, nil
		}
	}
	r.Actor, r.Origin, r.Producer = venue.WriterExternal, history.OriginObserved, model.Origin{}
	return r, nil
}

// unsentWrites returns the writes whose identity differs from what this
// client last saw a venue apply for the same translation, and the writes of
// translations the push carries to a venue that has none.
func (c *Connector) unsentWrites(writes []venue.EditionWrite, translations map[[3]string]bool) []venue.EditionWrite {
	var out []venue.EditionWrite
	for _, w := range writes {
		if c.cache.WritesSent[w.ItemName][w.Edition()] != w.Identity() || translations[[3]string{w.ItemName, w.Unit, w.Variant}] {
			out = append(out, w)
		}
	}
	return out
}

// noteWritesSent records what a push sent. Once the venue applied it, each
// scanned item's record is the writes the push found for it, which forgets a
// translation that has none any more. A push the venue did not confirm
// forgets the writes it carried, so the next push sends them again.
func (c *Connector) noteWritesSent(blockMap map[string][]*model.Block, current, sent []venue.EditionWrite, applied bool) {
	if !applied {
		for _, w := range sent {
			delete(c.cache.WritesSent[w.ItemName], w.Edition())
		}
		return
	}
	if c.cache.WritesSent == nil {
		c.cache.WritesSent = map[string]map[string]string{}
	}
	for item := range blockMap {
		delete(c.cache.WritesSent, item)
	}
	for _, w := range current {
		m := c.cache.WritesSent[w.ItemName]
		if m == nil {
			m = map[string]string{}
			c.cache.WritesSent[w.ItemName] = m
		}
		m[w.Edition()] = w.Identity()
	}
}
