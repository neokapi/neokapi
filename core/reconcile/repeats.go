package reconcile

import (
	"slices"

	"github.com/neokapi/neokapi/core/model"
)

// repeats settles the texts a document holds more than once, where a name can
// say the wrong thing. A reader that counts its blocks gives the second of two
// equal texts the name the first one had once a paragraph above them is gone,
// and that name with the same words looks like a block nobody touched.
//
// Equal texts keep the order the document has them in, between the texts around
// them that occur once (Follow). Where the document holds more or fewer of them
// there than before, nothing says which is the odd one. When all their priors say
// the same (Prior.Decided), as many texts as there are priors have them, and one
// more is new. Otherwise the blocks are all new, and Result.Unsettled says why: a
// decision on one of them is dropped, and never moves to another.
//
// It leaves alone every text that occurs once, equal texts that all have the
// names they had, and a block whose name is a key of its file. It needs the
// place of each prior of the document, and does nothing without.
func (d Document) repeats(out []Result, ids []Prior, scope string, prior []Prior, p *pool) {
	was, ok := inPlace(scope, prior, ids)
	if !ok {
		return
	}
	odd := renamedRepeats(was, ids)
	if len(odd) == 0 {
		return
	}

	at := map[string]int{}
	for i, id := range ids {
		if _, twice := at[id.ContextHash]; !twice {
			at[id.ContextHash] = i
		}
	}
	records, own, order := make([]Record, len(was)), make([]int, len(was)), make([]int, len(was))
	for r, u := range was {
		records[r], own[r], order[r] = Record{Source: u.ContentHash}, Lost, r
		if i, ok := at[u.ContextHash]; ok {
			own[r] = i
		}
	}
	doc := make([]Text, len(ids))
	for i, id := range ids {
		doc[i] = Text{Source: []string{id.ContentHash}, Targets: []string{""}}
	}
	f := newFollowing(records, doc, own, order)
	f.whole = true
	if d.Keyed {
		for r, i := range own {
			if i != Lost && !f.taken[i] && ids[i].ContentHash == was[r].ContentHash && !InList(name(out[i].Block)) {
				f.give(r, i)
			}
		}
	}
	f.settle()

	type group struct{ records, blocks []int }
	unsure := map[string]*group{}
	keep := func(r int) bool {
		i, u := f.at[r], was[r]
		if i == Lost || ids[i].ContentHash != u.ContentHash {
			return false
		}
		out[i].Key, out[i].Kind = u.Key, Moved
		if ids[i].ContextHash == u.ContextHash {
			out[i].Kind = Unchanged
		}
		p.taken[u.Key] = true
		return true
	}
	for r, u := range was {
		if !odd[u.ContentHash] || f.guess[r] == 0 && keep(r) {
			continue
		}
		if unsure[u.ContentHash] == nil {
			unsure[u.ContentHash] = &group{}
		}
		unsure[u.ContentHash].records = append(unsure[u.ContentHash].records, r)
	}
	for i, id := range ids {
		if g := unsure[id.ContentHash]; g != nil && out[i].Key == "" {
			g.blocks = append(g.blocks, i)
		}
	}
	for _, g := range unsure {
		if len(g.blocks) == 0 {
			continue
		}
		if agree(was, g.records) {
			for _, r := range g.records {
				keep(r)
			}
			continue
		}
		for _, r := range g.records {
			p.taken[was[r].Key] = true
		}
		for _, i := range g.blocks {
			out[i].Unsettled = true
		}
	}
}

// inPlace lists the priors of one document in the order it had them, each key
// once. A key can come with two versions, the text a venue holds and the text the
// file last had (venue.Tree.Priors), and the one the document holds now counts.
// It is false where the place of one is not known.
func inPlace(scope string, prior, now []Prior) ([]Prior, bool) {
	holds := make(map[string]bool, len(now))
	for _, id := range now {
		holds[id.ContentHash] = true
	}
	var out []Prior
	at := map[string]int{}
	for _, u := range prior {
		if u.Scope != scope {
			continue
		}
		if u.Place == 0 {
			return nil, false
		}
		if i, twice := at[u.Key]; twice {
			if !holds[out[i].ContentHash] && holds[u.ContentHash] {
				out[i] = u
			}
			continue
		}
		at[u.Key] = len(out)
		out = append(out, u)
	}
	slices.SortStableFunc(out, func(a, b Prior) int { return a.Place - b.Place })
	return out, true
}

// renamedRepeats names the texts a document holds or held more than once, by
// their content, whose blocks do not have the names they had.
func renamedRepeats(was, now []Prior) map[string]bool {
	type names struct {
		was, now int
		// left counts the names that only one side has: up for the one, down for
		// the other.
		left map[string]int
	}
	by := map[string]*names{}
	count := func(of []Prior, step int) {
		for _, u := range of {
			n := by[u.ContentHash]
			if n == nil {
				n = &names{left: map[string]int{}}
				by[u.ContentHash] = n
			}
			if step > 0 {
				n.was++
			} else {
				n.now++
			}
			if n.left[u.ContextHash] += step; n.left[u.ContextHash] == 0 {
				delete(n.left, u.ContextHash)
			}
		}
	}
	count(was, 1)
	count(now, -1)
	out := map[string]bool{}
	for content, n := range by {
		if n.was > 0 && n.now > 0 && max(n.was, n.now) > 1 && len(n.left) > 0 {
			out[content] = true
		}
	}
	return out
}

// agree reports whether the priors at records all say that the same was decided,
// so any of them can stand for any other.
func agree(was []Prior, records []int) bool {
	return !slices.ContainsFunc(records, func(r int) bool { return was[r].Decided != was[records[0]].Decided })
}

func name(b *model.Block) string {
	if b == nil {
		return ""
	}
	return b.Name
}
