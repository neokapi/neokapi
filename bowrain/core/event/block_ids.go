package event

import "strings"

// BlockIDs lists the blocks a block event names: every id in its block_ids
// data (comma-separated), or its one block_id. A write of many blocks
// announces them in batches under block_ids; a one-block write names its block
// in block_id. It answers nothing for an event that names an item only.
func BlockIDs(ev Event) []string {
	if ids := ev.Data["block_ids"]; ids != "" {
		return strings.Split(ids, ",")
	}
	if id := ev.Data["block_id"]; id != "" {
		return []string{id}
	}
	return nil
}
