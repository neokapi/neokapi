package store

import (
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
)

// BlockIdentity is what one block of an item is recognised by: the durable key
// its producer gave it and the two hashes identity resolution matches on
// (core/reconcile).
type BlockIdentity struct {
	Key         string
	ContentHash string
	ContextHash string
}

// IdentitiesOf returns the identity of each block, in order.
func IdentitiesOf(blocks []*model.Block) []BlockIdentity {
	out := make([]BlockIdentity, len(blocks))
	for i, b := range blocks {
		if b == nil {
			continue
		}
		id := model.ComputeIdentity(b)
		out[i] = BlockIdentity{
			Key:         convergence.BlockKey(b),
			ContentHash: id.ContentHash,
			ContextHash: id.ContextHash,
		}
	}
	return out
}

// MatchRetired pairs the blocks a file arrives with to the blocks retired with
// it, and returns, for each arriving block, the index of its retired block or
// -1.
//
// A producer resolves block keys against the content tree, which leaves a
// retired item out. A file that returns is therefore read as a new one, and a
// paragraph that was edited before the file was retired arrives under another
// key than the one its translation is filed under. The words decide first, as
// they do in core/reconcile: the same key with the same words, the same words
// in the same place, and the same words anywhere in the file.
//
// edited also pairs what is left by key and then by place, which is how a
// paragraph that returns reworded keeps its history. Its translation is then
// one of the earlier words, and the store grades it stale as it does after any
// edit.
//
// Each block is paired at most once, so no two blocks share a translation.
func MatchRetired(arriving, retired []BlockIdentity, edited bool) []int {
	out := make([]int, len(arriving))
	for i := range out {
		out[i] = -1
	}
	taken := make([]bool, len(retired))
	pair := func(signal func(BlockIdentity) (BlockIdentity, bool)) {
		pool := map[BlockIdentity][]int{}
		for i, r := range retired {
			if taken[i] {
				continue
			}
			if k, ok := signal(r); ok {
				pool[k] = append(pool[k], i)
			}
		}
		for i, a := range arriving {
			if out[i] >= 0 {
				continue
			}
			k, ok := signal(a)
			if !ok || len(pool[k]) == 0 {
				continue
			}
			out[i], pool[k] = pool[k][0], pool[k][1:]
			taken[out[i]] = true
		}
	}
	pair(func(b BlockIdentity) (BlockIdentity, bool) {
		return BlockIdentity{Key: b.Key, ContentHash: b.ContentHash}, b.Key != "" && b.ContentHash != ""
	})
	pair(func(b BlockIdentity) (BlockIdentity, bool) {
		return BlockIdentity{ContentHash: b.ContentHash, ContextHash: b.ContextHash}, b.ContentHash != "" && b.ContextHash != ""
	})
	pair(func(b BlockIdentity) (BlockIdentity, bool) {
		return BlockIdentity{ContentHash: b.ContentHash}, b.ContentHash != ""
	})
	if !edited {
		return out
	}
	pair(func(b BlockIdentity) (BlockIdentity, bool) {
		return BlockIdentity{Key: b.Key}, b.Key != ""
	})
	pair(func(b BlockIdentity) (BlockIdentity, bool) {
		return BlockIdentity{ContextHash: b.ContextHash}, b.ContextHash != ""
	})
	return out
}

// ItemReturn is what came back of one item.
type ItemReturn struct {
	// Retired says the item was retired, and is not any more.
	Retired bool
	// Blocks is how many retired blocks returned to main.
	Blocks int
}

// HeldBlock is one stored block of an item: its row id, and what it is
// recognised by.
type HeldBlock struct {
	ID string
	BlockIdentity
}

// Returning says how one retired block returns to main.
type Returning struct {
	// Retired is its index among the retired blocks.
	Retired int
	// Key is the key it returns under.
	Key string
	// Into is the row of main that takes what it lacks from the retired
	// block, or "" when the retired row itself returns.
	Into string
}

// PlanReturn decides which retired blocks of an item return to main when the
// arriving blocks are written, under which keys, and into which rows.
//
// It is the one place that decides it. The store returns the blocks it names
// (PushApplier.ReturnItem) before a push's gate judges the push, so an approval
// that comes back is in front of the gate. The worker asks it too, to keep the
// properties a push does not declare on the rows that will return.
//
// itemRetired says the item itself is retired. live are main's rows of the
// item, retired its retired ones, each in document order. loose names the
// retired ids main also holds a row of that names no item: an editor that read
// a block before it was retired and saved it after writes one. What was saved
// stands, and the row takes what it lacks.
//
// While the item is retired, a retired block returns reworded as well
// (MatchRetired), and main's own rows count as arriving: a server of an
// earlier release writes a second copy of a returning file, and the copy is
// joined even when the push carries nothing for the item. Where main holds
// other words at the key, the retired block stays retired. In an item that is
// not retired only a block at a key main does not hold takes a retired one
// back, and only for the same words.
func PlanReturn(itemRetired bool, arriving []*model.Block, live, retired []HeldBlock, loose map[string]bool) []Returning {
	if len(retired) == 0 {
		return nil
	}
	liveAt, liveID := map[string]string{}, map[string]bool{}
	for _, b := range live {
		liveID[b.ID] = true
		if b.Key != "" {
			liveAt[b.Key] = b.ID
		}
	}
	var fresh []BlockIdentity
	seen := map[string]bool{}
	for i, id := range IdentitiesOf(arriving) {
		// A block read out of the store names its row by id and needs no match.
		if arriving[i] == nil || liveID[arriving[i].ID] || seen[id.Key] {
			continue
		}
		if !itemRetired && liveAt[id.Key] != "" {
			continue
		}
		seen[id.Key] = true
		fresh = append(fresh, id)
	}
	if itemRetired {
		for _, b := range live {
			if !seen[b.Key] {
				fresh = append(fresh, b.BlockIdentity)
			}
		}
	}
	held := make([]BlockIdentity, len(retired))
	for i, r := range retired {
		held[i] = r.BlockIdentity
	}
	var out []Returning
	for i, j := range MatchRetired(fresh, held, itemRetired) {
		if j < 0 {
			continue
		}
		r := Returning{Retired: j, Key: fresh[i].Key, Into: liveAt[fresh[i].Key]}
		if r.Into != "" && fresh[i].ContentHash != held[j].ContentHash {
			continue
		}
		if r.Into == "" && loose[retired[j].ID] {
			r.Into = retired[j].ID
		}
		out = append(out, r)
	}
	return out
}

// Rekeyed maps the key each returning block was retired under to the key it
// returns under, for the blocks whose key changes. What is recorded against a
// block by its key, its decisions among them, follows the block.
//
// A block that fills another row (Into at a key main holds) moves nothing: the
// row it fills has a record of its own.
func Rekeyed(plan []Returning, retired []HeldBlock) map[string]string {
	out := map[string]string{}
	for _, r := range plan {
		from := retired[r.Retired]
		if r.Into != "" && r.Into != from.ID {
			continue
		}
		if from.Key != "" && from.Key != r.Key {
			out[from.Key] = r.Key
		}
	}
	return out
}
