package event

import (
	"cmp"
	"strconv"
	"strings"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/model"
)

// blockEventBatch is how many block ids one block.updated names at most.
const blockEventBatch = 1000

// blockUpdatedEvents is what one write of many blocks announces: a
// block.updated per blockEventBatch blocks, rather than one per block. Each
// names its blocks in block_ids (comma-separated) and how many in
// block_count, so a write of 29,000 blocks publishes 29 events and the audit
// trail records 29 rows. The per-block detail of the write is in the change
// log, under the correlation id the event carries (enrich).
//
// An event for a single block also names it in block_id, the field the
// one-block events (UpdateBlock) carry, so a consumer reading block_id keeps
// working for those.
func blockUpdatedEvents(projectID, stream, itemName string, ids []string) []platev.Event {
	evs := make([]platev.Event, 0, (len(ids)+blockEventBatch-1)/blockEventBatch)
	for start := 0; start < len(ids); start += blockEventBatch {
		chunk := ids[start:min(start+blockEventBatch, len(ids))]
		data := map[string]string{
			"block_ids":   strings.Join(chunk, ","),
			"block_count": strconv.Itoa(len(chunk)),
		}
		if len(chunk) == 1 {
			data["block_id"] = chunk[0]
		}
		if itemName != "" {
			data["item_name"] = itemName
		}
		evs = append(evs, blockEvent(platev.EventBlockUpdated, projectID, stream, data))
	}
	return evs
}

// blockEvent is an event about blocks of a stream. It names the stream, because
// another one can hold a block with the same id.
func blockEvent(typ platev.EventType, projectID, stream string, data map[string]string) platev.Event {
	data["stream"] = cmp.Or(stream, "main")
	return platev.Event{Type: typ, Source: "store", ProjectID: projectID, Data: data}
}

// blockIDs lists the ids of blocks, skipping nil entries.
func blockIDs(blocks []*model.Block) []string {
	ids := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b != nil {
			ids = append(ids, b.ID)
		}
	}
	return ids
}
