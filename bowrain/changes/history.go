package changes

import (
	"context"
	"encoding/json"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

var _ change.EditionHistories = (*Home)(nil)

// EditionHistory returns the recorded changes to the content of edition k of
// b, most recent first and at most limit of them: the rows block_history keeps
// for the translation, each with the revisions around it, who made it and the
// change set it landed in. The stream records no history of the source, so the
// source's history lists nothing, as does a store that keeps none
// (store.EditionHistoryStore).
//
// Before is the revision the next older row left. The oldest row a history
// shows has an older row read for it, so its Before is known too; a row that
// added the translation has Before "absent", and a rewrite with no older row
// recorded has an empty Before.
func (h *Home) EditionHistory(ctx context.Context, _ change.DocInfo, b *model.Block, k model.EditionKey, limit int) ([]change.HistoryEntry, error) {
	hs, ok := h.Store.(store.EditionHistoryStore)
	if !ok || b == nil || b.IsSourceEdition(k) {
		return nil, nil
	}
	key := b.EditionKeyOf(k)
	rows, err := hs.EditionHistory(ctx, h.ProjectID, h.stream(), b.ID, bstore.VariantKeyText(key), limit+1)
	if err != nil {
		return nil, err
	}
	n := min(len(rows), limit)
	out := make([]change.HistoryEntry, 0, n)
	for i := range n {
		r := rows[i]
		e := change.HistoryEntry{
			Record: r.CorrelationID,
			After:  historyRevision(key, r),
			Basis:  r.Basis,
			At:     r.Timestamp,
		}
		switch {
		case i+1 < len(rows):
			e.Before = historyRevision(key, rows[i+1])
		case r.ChangeType == bstore.HistoryTargetAdded:
			e.Before = model.AbsentRevision
		}
		if r.Author != "" {
			e.Actor = &change.Actor{Kind: change.ActorPerson, Name: r.Author}
		}
		out = append(out, e)
	}
	return out, nil
}

// historyRevision is the revision of edition key a history row left: absent
// for a removal, otherwise the revision of the runs the row recorded. A row
// whose runs cannot be read has no revision anybody can name.
func historyRevision(key model.EditionKey, r store.BlockHistoryEntry) string {
	if r.ChangeType == bstore.HistoryTargetRemoved {
		return model.AbsentRevision
	}
	var runs []model.Run
	if r.Coded != "" {
		if err := json.Unmarshal([]byte(r.Coded), &runs); err != nil {
			return ""
		}
	}
	return model.RunsRevision(key, runs)
}
