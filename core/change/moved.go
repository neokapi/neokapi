package change

import (
	"context"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
)

// namedBlocks is how many blocks a refusal names that hold one text.
const namedBlocks = 3

// followMoved completes the stale refusals of a document whose format counts
// its texts. A text added above a block gives the block another key, so an
// operation made from an earlier read names a text its sender never saw. The
// refusal says which block holds the text the sender read, and leaves out the
// current one: sent again over that, the change would replace another text.
//
// A document that cannot be read leaves the refusals as they are.
func (r *applyRun) followMoved(ctx context.Context) {
	for _, p := range r.plans {
		if p.sess == nil {
			continue
		}
		facts, _ := r.s.facts(p.info.Format)
		moved, stays := map[int][]string{}, map[int]bool{}
		for _, i := range p.ops {
			op, res := r.set.Ops[i], r.res.Ops[i]
			if res.Error == nil || res.Error.Code != CodeStale || res.Error.Field != "if_match" || res.Current == nil ||
				res.At == nil || op.IfMatch == model.AbsentRevision || (facts.NamesBlocksByKey && !reconcile.InList(res.At.Block)) {
				continue
			}
			moved[i] = nil
		}
		if len(moved) == 0 {
			continue
		}
		if _, err := p.sess.Read(ctx, Want{Editions: p.want.Editions}, func(b *model.Block) error {
			for i := range moved {
				op, key := r.set.Ops[i], BlockKey(b)
				switch {
				case key == r.res.Ops[i].At.Block && sameText(b, op.Basis):
					stays[i] = true
				case len(moved[i]) <= namedBlocks && key != r.res.Ops[i].At.Block && model.EditionRevision(b, op.At.Edition) == op.IfMatch:
					moved[i] = append(moved[i], key)
				}
			}
			return nil
		}); err != nil {
			continue
		}
		for i, keys := range moved {
			if len(keys) == 0 || stays[i] {
				continue
			}
			if len(keys) > namedBlocks {
				keys[namedBlocks] = "another"
			}
			res := &r.res.Ops[i]
			res.Current = nil
			res.Error.Message = fmt.Sprintf("%s holds the text you read as %s at %s now: a text added or removed above a block gives it another key. "+
				"Read the document again, and send the change to the block you mean",
				strings.Join(keys, " or "), res.At.Block, r.set.Ops[i].IfMatch)
		}
	}
}

// sameText reports whether the block a sender named is still the one it read:
// reconciliation gave it a key that stays with its text, or the authoritative
// edition is the one the operation says it was made from.
func sameText(b *model.Block, basis string) bool {
	auth := b.EditionKeyOf(b.Authoritative(model.AuthorityPolicy{}))
	return b.Key != "" || (basis != "" && model.EditionRevision(b, auth) == basis)
}
