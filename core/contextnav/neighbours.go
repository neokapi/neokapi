package contextnav

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// NeighboursRequest asks for the one-hop links of one node.
type NeighboursRequest struct {
	Node Ref
	// Relation narrows the answer to one shelf, which Offset then pages.
	Relation string
	// Limit is the page size of each shelf.
	Limit  int
	Offset int
}

// NeighboursAnswer is a node and its connections, one shelf per relation.
type NeighboursAnswer struct {
	Subject Item `json:"subject"`
	// Content is a block's text in each language it holds, set when the node
	// is a block.
	Content *BlockContent `json:"content,omitempty"`
	// Limits measures each of a block's editions against the limit it is
	// held to, set when the node is a block and a limit binds at its place.
	Limits  []BlockLimit `json:"limits,omitempty"`
	Shelves []Shelf      `json:"shelves"`
	Notes   []string     `json:"notes"`
}

// coUseSample is how many of a concept's blocks are read for the terms used
// beside it. The shelf says it is a sample.
const coUseSample = 50

// Neighbours answers what one node links to.
func Neighbours(ctx context.Context, src Sources, req NeighboursRequest) (*NeighboursAnswer, error) {
	n := &nav{src: src, limit: pageBounds(req.Limit, MaxLimit), relation: req.Relation, offset: max(req.Offset, 0)}
	ans := &NeighboursAnswer{Shelves: []Shelf{}, Notes: []string{}}
	var err error
	switch req.Node.Kind {
	case KindBlock:
		err = n.block(ctx, req.Node.ID, ans)
	case KindConcept:
		err = n.concept(ctx, req.Node.ID, ans)
	case KindPoint:
		err = n.point(ctx, req.Node.ID, ans)
	case KindCollection:
		err = n.collection(ctx, req.Node.ID, ans)
	case KindDocument:
		err = n.document(ctx, req.Node.ID, ans)
	case KindVoice:
		err = n.voice(ctx, req.Node.ID, ans)
	case KindDecision:
		err = n.decision(ctx, req.Node.ID, ans)
	case KindPerson:
		err = n.person(ctx, req.Node.ID, ans)
	default:
		err = fmt.Errorf("contextnav: unknown node kind %q", req.Node.Kind)
	}
	if err != nil {
		return nil, err
	}
	ans.Notes = append(ans.Notes, n.notes...)
	if req.Relation != "" && len(ans.Shelves) == 0 {
		ans.Notes = append(ans.Notes, fmt.Sprintf("A %s has no %q relation.", req.Node.Kind, req.Relation))
	}
	return ans, nil
}

// nav carries one question's paging and the notes it collects.
type nav struct {
	src      Sources
	limit    int
	relation string
	offset   int
	notes    []string
}

// wants reports whether a shelf is asked for, and the offset it pages from.
func (n *nav) wants(relation string) (bool, int) {
	if n.relation == "" {
		return true, 0
	}
	return n.relation == relation, n.offset
}

func (n *nav) note(format string, args ...any) {
	n.notes = append(n.notes, fmt.Sprintf(format, args...))
}

// page cuts one page out of a list already in order.
func page[T any](all []T, offset, limit int) []T {
	if offset >= len(all) {
		return []T{}
	}
	end := min(offset+limit, len(all))
	return append([]T(nil), all[offset:end]...)
}

// ─── block ──────────────────────────────────────────────────────

func (n *nav) block(ctx context.Context, key string, ans *NeighboursAnswer) error {
	cat := n.src.catalog()
	if cat == nil {
		return fmt.Errorf("contextnav: %s cannot read a block by its key", n.src.venue())
	}
	listed, err := listedByKey(ctx, cat, key)
	if err != nil {
		return err
	}
	b, collection := listed.Block, listed.Collection
	ans.Subject = n.src.blockItem(b, collection)
	ans.Content = contentOf(b, n.src.SourceLocale)
	if err := n.limitsOf(b, collection, ans); err != nil {
		return err
	}
	place := n.src.placementOf(collection)

	if ok, off := n.wants("uses_term"); ok {
		shelf, err := n.termsOfBlock(ctx, key, off)
		if err != nil {
			return err
		}
		ans.Shelves = append(ans.Shelves, shelf)
	}
	if ok, _ := n.wants("in_collection"); ok {
		ans.Shelves = append(ans.Shelves, Shelf{
			Relation: "in_collection", Kind: KindCollection, Total: 1,
			Items: []Item{{Ref: Ref{Kind: KindCollection, ID: collection}, Point: place.Point()}},
		})
	}
	if ok, _ := n.wants("sits_at"); ok {
		ans.Shelves = append(ans.Shelves, Shelf{
			Relation: "sits_at", Kind: KindPoint, Total: 1,
			Items: []Item{pointItem(place.Point())},
			Note:  "This point belongs to the collection. A block selector can place the block on other channels.",
		})
	}
	if ok, off := n.wants("same_document"); ok && b.Properties.File != "" {
		rows, total, err := cat.ListBlocks(ctx, blockstore.ListQuery{
			Collections: []string{collection}, Document: b.Properties.File,
			Limit: n.limit + 1, Offset: off,
		})
		if err != nil {
			return err
		}
		items := []Item{}
		for _, r := range rows {
			if r.Block.Hash == key || len(items) == n.limit {
				continue
			}
			items = append(items, n.src.blockItem(r.Block, r.Collection))
		}
		ans.Shelves = append(ans.Shelves, Shelf{
			Relation: "same_document", Kind: KindBlock, Total: max(total-1, 0), Offset: off, Items: items,
		})
	}
	if ok, off := n.wants("blessed_by"); ok {
		shelf, err := n.decisionsOnBlock(ctx, b.Properties.File, listed.UnitOf(), key, off)
		if err != nil {
			return err
		}
		ans.Shelves = append(ans.Shelves, shelf)
	}
	if ok, off := n.wants("previous_versions"); ok {
		shelf, err := n.previousVersions(ctx, b, off)
		if err != nil {
			return err
		}
		ans.Shelves = append(ans.Shelves, shelf)
	}
	return nil
}

// termsOfBlock is the concepts a block's text uses, read off its uses_term
// edges, one item per concept with the occurrences of every spelling summed.
func (n *nav) termsOfBlock(ctx context.Context, key string, off int) (Shelf, error) {
	shelf := Shelf{Relation: "uses_term", Kind: KindConcept, Items: []Item{}}
	if n.src.Graph == nil {
		shelf.Note = "No context graph is bound, so term uses cannot be read."
		return shelf, nil
	}
	edges, err := n.src.Graph.EdgesOf(ctx, contextgraph.BlockNodeID(n.src.Scope, key), graph.Outgoing, contextgraph.EdgeUsesTerm)
	if err != nil {
		return shelf, fmt.Errorf("contextnav: term uses of block %s: %w", key, err)
	}
	byConcept := map[string]*Item{}
	var order []string
	for _, e := range edges {
		target, ok := contextgraph.ParseNodeID(e.Target)
		if !ok || target.Label != contextgraph.NodeConcept {
			continue
		}
		it, seen := byConcept[target.Local]
		if !seen {
			it = &Item{Ref: Ref{Kind: KindConcept, ID: target.Local, Label: e.Properties[contextgraph.PropTerm]}}
			byConcept[target.Local] = it
			order = append(order, target.Local)
		}
		it.Weight += edgeCount(e)
		if discouragedStatus(e.Properties[contextgraph.PropTermStatus]) {
			it.Status = e.Properties[contextgraph.PropTermStatus]
			it.Ref.Label = e.Properties[contextgraph.PropTerm]
		} else if it.Status == "" {
			it.Status = e.Properties[contextgraph.PropTermStatus]
		}
	}
	all := make([]Item, 0, len(order))
	for _, id := range order {
		all = append(all, *byConcept[id])
	}
	sortItems(all)
	shelf.Total, shelf.Offset, shelf.Items = len(all), off, page(all, off, n.limit)
	shelf.Note = "Term uses are as of the last extraction."
	if len(all) == 0 && n.src.Terms != nil {
		count, err := n.src.Terms.Count(ctx)
		if err != nil {
			return shelf, fmt.Errorf("contextnav: count the terms: %w", err)
		}
		if count == 0 {
			shelf.Empty = EmptyNoTerms
			shelf.Note = "The terms store contains no concepts yet, so no block uses one."
		}
	}
	return shelf, nil
}

// decisionsOnBlock lists the decisions held for a block, one per variant.
func (n *nav) decisionsOnBlock(ctx context.Context, document, unit, key string, off int) (Shelf, error) {
	shelf := Shelf{Relation: "blessed_by", Kind: KindDecision, Items: []Item{}}
	if n.src.Decisions == nil {
		shelf.Note = capitalize(n.src.venue()) + " does not read its decision ledger here."
		return shelf, nil
	}
	ds, err := n.src.Decisions.DecisionsOn(ctx, document, unit)
	if err != nil {
		return shelf, fmt.Errorf("contextnav: decisions on block %s: %w", key, err)
	}
	all := make([]Item, 0, len(ds))
	for _, d := range ds {
		all = append(all, decisionItem(d))
	}
	shelf.Total, shelf.Offset, shelf.Items = len(all), off, page(all, off, n.limit)
	return shelf, nil
}

// ─── concept ────────────────────────────────────────────────────

func (n *nav) concept(ctx context.Context, id string, ans *NeighboursAnswer) error {
	// With no context graph the term's uses cannot be read; the shelves that
	// read them are empty and the answer says why, and who decided on the
	// term still answers from the context operations.
	var edges []*graph.Edge
	if n.src.Graph == nil {
		n.note("%s has no context graph to read term uses from.", capitalize(n.src.venue()))
	} else {
		var err error
		edges, err = n.src.Graph.EdgesOf(ctx, contextgraph.ConceptNodeID(n.src.Scope, id), graph.Incoming, contextgraph.EdgeUsesTerm)
		if err != nil {
			return fmt.Errorf("contextnav: uses of concept %s: %w", id, err)
		}
	}
	type use struct {
		key, collection string
		weight          int
	}
	byBlock := map[string]*use{}
	points := map[string]int{}
	label, labelDiscouraged := "", false
	for _, e := range edges {
		src, ok := contextgraph.ParseNodeID(e.Source)
		if !ok || src.Label != contextgraph.NodeBlock || !n.src.Scope.Contains(src.Scope) {
			continue
		}
		// The concept is labelled by a spelling the project keeps where any
		// use reached for one.
		if term := e.Properties[contextgraph.PropTerm]; term != "" {
			discouraged := discouragedStatus(e.Properties[contextgraph.PropTermStatus])
			if label == "" || (labelDiscouraged && !discouraged) || (labelDiscouraged == discouraged && term < label) {
				label, labelDiscouraged = term, discouraged
			}
		}
		u, seen := byBlock[src.Local]
		if !seen {
			u = &use{key: src.Local, collection: e.Properties[contextgraph.PropCollection]}
			byBlock[src.Local] = u
			points[n.src.placementOf(u.collection).Point()]++
		}
		u.weight += edgeCount(e)
	}
	label, err := n.conceptLabel(ctx, id, label)
	if err != nil {
		return err
	}
	ans.Subject = Item{Ref: Ref{Kind: KindConcept, ID: id, Label: label}, Weight: len(byBlock)}
	uses := make([]*use, 0, len(byBlock))
	for _, u := range byBlock {
		uses = append(uses, u)
	}
	sort.Slice(uses, func(i, j int) bool {
		if uses[i].weight != uses[j].weight {
			return uses[i].weight > uses[j].weight
		}
		return uses[i].key < uses[j].key
	})

	if ok, off := n.wants("used_in"); ok {
		pg := page(uses, off, n.limit)
		items, err := n.blockItems(ctx, func() []string {
			keys := make([]string, len(pg))
			for i, u := range pg {
				keys[i] = u.key
			}
			return keys
		}())
		if err != nil {
			return err
		}
		for i := range items {
			items[i].Weight = byBlock[items[i].Ref.ID].weight
		}
		ans.Shelves = append(ans.Shelves, Shelf{
			Relation: "used_in", Kind: KindBlock, Total: len(uses), Offset: off, Items: items,
			Note: "Term uses are as of the last extraction.",
		})
	}
	if ok, off := n.wants("sits_at"); ok {
		all := make([]Item, 0, len(points))
		for p, c := range points {
			it := pointItem(p)
			it.Weight = c
			all = append(all, it)
		}
		sortItems(all)
		ans.Shelves = append(ans.Shelves, Shelf{
			Relation: "sits_at", Kind: KindPoint, Total: len(all), Offset: off, Items: page(all, off, n.limit),
		})
	}
	if ok, off := n.wants("used_with"); ok {
		sample := uses[:min(len(uses), coUseSample)]
		with := map[string]*Item{}
		for _, u := range sample {
			out, err := n.src.Graph.EdgesOf(ctx, contextgraph.BlockNodeID(n.src.Scope, u.key), graph.Outgoing, contextgraph.EdgeUsesTerm)
			if err != nil {
				return fmt.Errorf("contextnav: terms beside concept %s: %w", id, err)
			}
			seen := map[string]bool{}
			for _, e := range out {
				t, ok := contextgraph.ParseNodeID(e.Target)
				if !ok || t.Label != contextgraph.NodeConcept || t.Local == id || seen[t.Local] {
					continue
				}
				seen[t.Local] = true
				it, ok := with[t.Local]
				if !ok {
					it = &Item{Ref: Ref{Kind: KindConcept, ID: t.Local, Label: e.Properties[contextgraph.PropTerm]}}
					with[t.Local] = it
				}
				it.Weight++
			}
		}
		all := make([]Item, 0, len(with))
		for _, it := range with {
			all = append(all, *it)
		}
		sortItems(all)
		items := page(all, off, n.limit)
		for i := range items {
			if items[i].Ref.Label, err = n.conceptLabel(ctx, items[i].Ref.ID, items[i].Ref.Label); err != nil {
				return err
			}
		}
		shelf := Shelf{Relation: "used_with", Kind: KindConcept, Total: len(all), Offset: off, Items: items}
		if len(uses) > coUseSample {
			shelf.Floor = true
			shelf.Note = fmt.Sprintf("Read from the %d blocks that use it most, of %d.", coUseSample, len(uses))
		}
		ans.Shelves = append(ans.Shelves, shelf)
	}
	if ok, _ := n.wants("decided"); ok {
		sample := uses[:min(len(uses), coUseSample)]
		keys := make([]string, len(sample))
		for i, u := range sample {
			keys[i] = u.key
		}
		shelf, err := n.decisionsOnConcept(ctx, keys, len(uses))
		if err != nil {
			return err
		}
		ans.Shelves = append(ans.Shelves, shelf)
	}
	if ok, _ := n.wants("decided_by"); ok {
		shelf, err := n.conceptDecidedBy(ctx, id)
		if err != nil {
			return err
		}
		ans.Shelves = append(ans.Shelves, shelf)
	}
	return nil
}

// conceptLabel is the title of a concept, as the terms store has it
// (conceptTitle). used is a spelling that a block uses, in any language, for a
// concept that the store does not have.
func (n *nav) conceptLabel(ctx context.Context, id, used string) (string, error) {
	if n.src.Concepts == nil {
		return used, nil
	}
	c, ok, err := n.src.Concepts.GetConcept(ctx, id)
	if err != nil {
		return "", fmt.Errorf("contextnav: read concept %s: %w", id, err)
	}
	if !ok {
		return used, nil
	}
	return conceptTitle(c, n.src.SourceLocale, used), nil
}

// conceptTitle is the term that c is known by in the source language, or else its
// first term, or used for a concept without terms.
func conceptTitle(c termtypes.Concept, source model.LocaleID, used string) string {
	if t := c.HeadTerm(source); t != nil && t.Text != "" {
		return t.Text
	}
	if len(c.Terms) > 0 && c.Terms[0].Text != "" {
		return c.Terms[0].Text
	}
	return used
}

// blockItems reads the blocks with the given keys and describes them, in the
// order given. A key the block store no longer holds is listed by its key.
func (n *nav) blockItems(ctx context.Context, keys []string) ([]Item, error) {
	items := make([]Item, len(keys))
	for i, k := range keys {
		items[i] = Item{Ref: Ref{Kind: KindBlock, ID: k}}
	}
	cat := n.src.catalog()
	if cat == nil || len(keys) == 0 {
		return items, nil
	}
	rows, _, err := cat.ListBlocks(ctx, blockstore.ListQuery{Hashes: keys, Limit: len(keys)})
	if err != nil {
		return nil, err
	}
	byKey := map[string]blockstore.Listed{}
	for _, r := range rows {
		byKey[r.Block.Hash] = r
	}
	for i, k := range keys {
		if r, ok := byKey[k]; ok {
			items[i] = n.src.blockItem(r.Block, r.Collection)
		}
	}
	return items, nil
}

// ─── point, collection, document, voice ─────────────────────────

func (n *nav) point(ctx context.Context, point string, ans *NeighboursAnswer) error {
	collections := n.src.collectionsAt(point)
	ans.Subject = pointItem(point)
	counts, err := n.counts(ctx, blockstore.CountByCollection, collections)
	if err != nil {
		return err
	}
	blocks := 0
	all := make([]Item, 0, len(collections))
	for _, c := range collections {
		blocks += counts[c]
		all = append(all, Item{Ref: Ref{Kind: KindCollection, ID: c}, Point: point, Weight: counts[c]})
	}
	ans.Subject.Weight = blocks
	sortItems(all)
	if ok, off := n.wants("holds"); ok {
		ans.Shelves = append(ans.Shelves, Shelf{
			Relation: "holds", Kind: KindCollection, Total: len(all), Offset: off, Items: page(all, off, n.limit),
		})
	}
	if ok, _ := n.wants("binds"); ok {
		voices := map[string]bool{}
		items := []Item{}
		for _, p := range n.src.Placements {
			if p.Point() == point && p.Voice != "" && !voices[p.Voice] {
				voices[p.Voice] = true
				items = append(items, Item{Ref: Ref{Kind: KindVoice, ID: p.Voice}, Point: point})
			}
		}
		ans.Shelves = append(ans.Shelves, Shelf{Relation: "binds", Kind: KindVoice, Total: len(items), Items: items})
	}
	if len(collections) == 0 {
		n.note("No collection is at this point.")
	}
	return nil
}

func (n *nav) collection(ctx context.Context, name string, ans *NeighboursAnswer) error {
	place := n.src.placementOf(name)
	ans.Subject = Item{Ref: Ref{Kind: KindCollection, ID: name}, Point: place.Point()}
	if ok, _ := n.wants("sits_at"); ok {
		ans.Shelves = append(ans.Shelves, Shelf{Relation: "sits_at", Kind: KindPoint, Total: 1, Items: []Item{pointItem(place.Point())}})
	}
	cat := n.src.catalog()
	if cat == nil {
		n.note("%s cannot count the files in a collection.", capitalize(n.src.venue()))
		return nil
	}
	rows, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByDocument, Collections: []string{name}})
	if err != nil {
		return err
	}
	all := make([]Item, 0, len(rows))
	blocks := 0
	for _, r := range rows {
		blocks += r.Blocks
		all = append(all, Item{Ref: Ref{Kind: KindDocument, ID: r.Document}, Collection: name, Point: place.Point(), Weight: r.Blocks})
	}
	ans.Subject.Weight = blocks
	if ok, off := n.wants("holds"); ok {
		ans.Shelves = append(ans.Shelves, Shelf{Relation: "holds", Kind: KindDocument, Total: len(all), Offset: off, Items: page(all, off, n.limit)})
	}
	return nil
}

func (n *nav) document(ctx context.Context, path string, ans *NeighboursAnswer) error {
	cat := n.src.catalog()
	if cat == nil {
		return fmt.Errorf("contextnav: %s cannot list a file's blocks", n.src.venue())
	}
	_, off := n.wants("holds")
	rows, total, err := cat.ListBlocks(ctx, blockstore.ListQuery{Document: path, Limit: n.limit, Offset: off})
	if err != nil {
		return err
	}
	if total == 0 {
		return fmt.Errorf("%w: document %s", ErrNotFound, path)
	}
	collection := ""
	items := make([]Item, 0, len(rows))
	for _, r := range rows {
		collection = r.Collection
		items = append(items, n.src.blockItem(r.Block, r.Collection))
	}
	place := n.src.placementOf(collection)
	ans.Subject = Item{Ref: Ref{Kind: KindDocument, ID: path}, Collection: collection, Point: place.Point(), Weight: total}
	if ok, _ := n.wants("holds"); ok {
		ans.Shelves = append(ans.Shelves, Shelf{Relation: "holds", Kind: KindBlock, Total: total, Offset: off, Items: items})
	}
	if ok, _ := n.wants("in_collection"); ok && collection != "" {
		ans.Shelves = append(ans.Shelves, Shelf{Relation: "in_collection", Kind: KindCollection, Total: 1,
			Items: []Item{{Ref: Ref{Kind: KindCollection, ID: collection}, Point: place.Point()}}})
	}
	return nil
}

func (n *nav) voicePoints(name string, ans *NeighboursAnswer) int {
	points := map[string]int{}
	for _, p := range n.src.Placements {
		if p.Voice == name {
			points[p.Point()]++
		}
	}
	all := make([]Item, 0, len(points))
	for p, c := range points {
		it := pointItem(p)
		it.Weight = c
		all = append(all, it)
	}
	sortItems(all)
	if ok, off := n.wants("governs"); ok {
		ans.Shelves = append(ans.Shelves, Shelf{Relation: "governs", Kind: KindPoint, Total: len(all), Offset: off, Items: page(all, off, n.limit)})
	}
	if len(all) == 0 {
		n.note("No point in this project binds the voice %q.", name)
	}
	return len(all)
}

// ─── decision, person ───────────────────────────────────────────

func (n *nav) decision(ctx context.Context, id string, ans *NeighboursAnswer) error {
	document, unit, variant, err := ParseDecisionRefID(id)
	if err != nil {
		return fmt.Errorf("contextnav: %w", err)
	}
	d, err := n.src.decisionOf(ctx, document, unit, variant)
	if err != nil {
		return err
	}
	if d == nil {
		return fmt.Errorf("%w: decision %s", ErrNotFound, id)
	}
	ans.Subject = decisionItem(*d)
	if ok, _ := n.wants("blesses"); ok && n.src.Graph != nil {
		edges, err := n.src.Graph.EdgesOf(ctx, contextgraph.UnitStateNodeID(n.src.Scope, d.Document, d.Unit, d.Variant), graph.Outgoing, contextgraph.EdgeBlesses)
		if err != nil {
			return fmt.Errorf("contextnav: block of decision %s: %w", id, err)
		}
		var keys []string
		for _, e := range edges {
			if t, ok := contextgraph.ParseNodeID(e.Target); ok && t.Label == contextgraph.NodeBlock {
				keys = append(keys, t.Local)
			}
		}
		items, err := n.blockItems(ctx, keys)
		if err != nil {
			return err
		}
		shelf := Shelf{Relation: "blesses", Kind: KindBlock, Total: len(items), Items: items}
		if len(items) == 0 {
			shelf.Note = "The context graph links no block to this decision."
		}
		ans.Shelves = append(ans.Shelves, shelf)
	}
	if ok, _ := n.wants("decided_by"); ok {
		ans.Shelves = append(ans.Shelves, Shelf{Relation: "decided_by", Kind: KindPerson, Total: 1,
			Items: []Item{{Ref: personRef(d.Actor)}}})
	}
	return nil
}

func (n *nav) person(ctx context.Context, actor string, ans *NeighboursAnswer) error {
	ans.Subject = Item{Ref: personRef(actor)}
	if n.src.Decisions == nil {
		return fmt.Errorf("contextnav: %s does not read its decision ledger here", n.src.venue())
	}
	ok, _ := n.wants("decided")
	if !ok {
		return nil
	}
	ds, total, err := n.src.Decisions.DecisionsBy(ctx, actor, n.limit)
	if err != nil {
		return err
	}
	items := make([]Item, 0, len(ds))
	for _, d := range ds {
		items = append(items, decisionItem(d))
	}
	ans.Subject.Weight = total
	ans.Shelves = append(ans.Shelves, Shelf{Relation: "decided", Kind: KindDecision, Total: total, Items: items,
		Note: "The newest decisions first."})
	return nil
}

// ─── helpers ────────────────────────────────────────────────────

// counts returns the block count of each named collection.
func (n *nav) counts(ctx context.Context, by blockstore.CountBy, collections []string) (map[string]int, error) {
	out := map[string]int{}
	cat := n.src.catalog()
	if cat == nil {
		n.note("%s cannot count blocks.", capitalize(n.src.venue()))
		return out, nil
	}
	if len(collections) == 0 {
		return out, nil
	}
	rows, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: by, Collections: collections})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.Collection] += r.Blocks
	}
	return out, nil
}

// personRef names a person; the empty actor is the person at the keyboard of a
// single-player project.
func personRef(actor string) Ref {
	r := Ref{Kind: KindPerson, ID: actor}
	if actor == "" {
		r.Label = "the person at the keyboard"
	}
	return r
}

func pointItem(point string) Item {
	label := point
	if label == "" {
		label = "project default"
	}
	return Item{Ref: Ref{Kind: KindPoint, ID: point, Label: label}, Point: point}
}

func decisionItem(d Decision) Item {
	at := d.At
	it := Item{
		Ref:      Ref{Kind: KindDecision, ID: DecisionRefID(d.Document, d.Unit, d.Variant), Label: d.Unit},
		Document: firstNonEmpty(d.Path, d.Document),
		Locale:   d.Variant,
		Status:   firstNonEmpty(d.ReviewState, d.Status),
	}
	if !at.IsZero() {
		it.At = &at
	}
	return it
}

// sortItems orders a shelf: the strongest relation first, then by id, so a
// page boundary falls in the same place on every venue.
func sortItems(items []Item) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Weight != items[j].Weight {
			return items[i].Weight > items[j].Weight
		}
		return items[i].Ref.ID < items[j].Ref.ID
	})
}

func edgeCount(e *graph.Edge) int {
	n, err := strconv.Atoi(e.Properties[contextgraph.PropCount])
	if err != nil || n < 1 {
		return 1
	}
	return n
}

func discouragedStatus(s string) bool { return model.TermStatus(s).Discouraged() }

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
