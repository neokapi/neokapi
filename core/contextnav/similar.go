package contextnav

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
)

// SimilarMode is one way a block can be like another.
type SimilarMode string

const (
	// SimilarPoint is the blocks of the same kind at the same point.
	SimilarPoint SimilarMode = "point"
	// SimilarWording is the blocks that share the block's distinctive words.
	// It is an approximate match, which is why only a person starts it: a
	// run never decides anything on a fuzzy match.
	SimilarWording SimilarMode = "wording"
	// SimilarTerms is the blocks that use the same concepts.
	SimilarTerms SimilarMode = "terms"
)

// SimilarModes lists the modes in the order help prints them.
var SimilarModes = []SimilarMode{SimilarPoint, SimilarWording, SimilarTerms}

// ParseSimilarMode reads a mode name.
func ParseSimilarMode(s string) (SimilarMode, error) {
	for _, m := range SimilarModes {
		if string(m) == s {
			return m, nil
		}
	}
	return "", fmt.Errorf("unknown mode %q: use point, wording or terms", s)
}

// SimilarRequest asks for the blocks like one block.
type SimilarRequest struct {
	// Block is the block's content key.
	Block string
	Mode  SimilarMode
	Limit int
}

// SimilarAnswer is a block and the blocks like it, strongest first.
type SimilarAnswer struct {
	Subject Item        `json:"subject"`
	Mode    SimilarMode `json:"mode"`
	// Approximate is set for a wording match, which a person reads and a run
	// never acts on.
	Approximate bool     `json:"approximate,omitempty"`
	Shelf       Shelf    `json:"shelf"`
	Notes       []string `json:"notes"`
}

// Bounds on the work one similar question does.
const (
	// wordingNeedles is how many of a block's words a wording match looks for.
	wordingNeedles = 4
	// wordingHits caps the candidates each word returns, and wordingPool is
	// the pool size past which no further word is searched.
	wordingHits = 200
	wordingPool = 50
	// termFanout caps the blocks read per shared concept.
	termFanout = 500
)

// Similar answers which blocks are like one block, in one mode.
func Similar(ctx context.Context, src Sources, req SimilarRequest) (*SimilarAnswer, error) {
	cat := src.catalog()
	if cat == nil {
		return nil, fmt.Errorf("contextnav: %s cannot read a block by its key", src.venue())
	}
	listed, _, err := cat.ListBlocks(ctx, blockstore.ListQuery{Hashes: []string{req.Block}, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(listed) == 0 {
		return nil, fmt.Errorf("%w: block %s", ErrNotFound, req.Block)
	}
	b, collection := listed[0].Block, listed[0].Collection
	limit := pageBounds(req.Limit, MaxLimit)
	ans := &SimilarAnswer{Subject: src.blockItem(b, collection), Mode: req.Mode, Notes: []string{}}
	switch req.Mode {
	case SimilarPoint:
		ans.Shelf, err = similarAtPoint(ctx, src, cat, b, collection, limit)
	case SimilarWording:
		ans.Approximate = true
		ans.Shelf, err = similarWording(ctx, src, b, limit)
		ans.Notes = append(ans.Notes, "Matched on shared words, so some results may only look alike.")
	case SimilarTerms:
		ans.Shelf, err = similarTerms(ctx, src, req.Block, limit)
	default:
		return nil, fmt.Errorf("contextnav: unknown similar mode %q", req.Mode)
	}
	if err != nil {
		return nil, err
	}
	return ans, nil
}

// similarAtPoint is the blocks of the block's kind in every collection at its
// point, in reading order.
func similarAtPoint(ctx context.Context, src Sources, cat blockstore.Catalog, b *blockstore.Block, collection string, limit int) (Shelf, error) {
	point := src.placementOf(collection).Point()
	collections := src.collectionsAt(point)
	if len(collections) == 0 {
		collections = []string{collection}
	}
	rows, total, err := cat.ListBlocks(ctx, blockstore.ListQuery{
		Collections: collections, Kind: string(b.Type), ByKind: true, Limit: limit + 1,
	})
	if err != nil {
		return Shelf{}, err
	}
	items := []Item{}
	for _, r := range rows {
		if r.Block.Hash == b.Hash || len(items) == limit {
			continue
		}
		items = append(items, src.blockItem(r.Block, r.Collection))
	}
	shelf := Shelf{Relation: "same_point_kind", Kind: KindBlock, Total: max(total-1, 0), Items: items}
	if b.Type == "" {
		shelf.Note = "The block's reader set no kind, so this lists the blocks at the point with no kind either."
	}
	return shelf, nil
}

// similarWording looks for the block's most distinctive words, each through
// the store's text index, and ranks the blocks by how many of them they hold.
func similarWording(ctx context.Context, src Sources, b *blockstore.Block, limit int) (Shelf, error) {
	shelf := Shelf{Relation: "similar_wording", Kind: KindBlock, Items: []Item{}}
	needles := distinctiveWords(model.FlattenRuns(b.SourceRuns()), wordingNeedles)
	if len(needles) == 0 {
		shelf.Note = "The block has no words long enough to match on."
		return shelf, nil
	}
	type hit struct {
		listed blockstore.Listed
		score  int
	}
	byKey := map[string]*hit{}
	// Candidates come from the most distinctive word first, and from the next
	// only while the pool is short of a page, so a store without a text index
	// (the server scans) pays for one search in the ordinary case. Every
	// candidate is then scored on all the words, in its own text.
	for _, needle := range needles {
		if len(byKey) >= wordingPool {
			break
		}
		hits, err := blockstore.SearchText(ctx, src.Blocks, needle, blockstore.TextSearchOptions{
			Locales: []string{blockstore.SourceLocale}, Limit: wordingHits,
		})
		if err != nil {
			return shelf, fmt.Errorf("contextnav: search %q: %w", needle, err)
		}
		for _, h := range hits {
			if h.Hash == b.Hash || h.Block == nil || byKey[h.Hash] != nil {
				continue
			}
			text := strings.ToLower(h.Text)
			score := 0
			for _, w := range needles {
				if strings.Contains(text, w) {
					score++
				}
			}
			// The index narrows and may overreach; the text decides.
			if score == 0 {
				continue
			}
			byKey[h.Hash] = &hit{listed: blockstore.Listed{Collection: h.Collection, Block: h.Block}, score: score}
		}
	}
	all := make([]*hit, 0, len(byKey))
	for _, h := range byKey {
		all = append(all, h)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].score != all[j].score {
			return all[i].score > all[j].score
		}
		return all[i].listed.Block.Hash < all[j].listed.Block.Hash
	})
	shelf.Total = len(all)
	for _, h := range page(all, 0, limit) {
		it := src.blockItem(h.listed.Block, h.listed.Collection)
		it.Weight = h.score
		shelf.Items = append(shelf.Items, it)
	}
	shelf.Note = fmt.Sprintf("Matched on: %s.", strings.Join(needles, ", "))
	return shelf, nil
}

// similarTerms ranks the blocks by how many of the block's concepts they use.
func similarTerms(ctx context.Context, src Sources, key string, limit int) (Shelf, error) {
	shelf := Shelf{Relation: "same_terms", Kind: KindBlock, Items: []Item{}}
	if src.Graph == nil {
		shelf.Note = "No context graph is bound, so term uses cannot be read."
		return shelf, nil
	}
	out, err := src.Graph.EdgesOf(ctx, contextgraph.BlockNodeID(src.Scope, key), graph.Outgoing, contextgraph.EdgeUsesTerm)
	if err != nil {
		return shelf, fmt.Errorf("contextnav: term uses of block %s: %w", key, err)
	}
	concepts := map[string]bool{}
	for _, e := range out {
		if t, ok := contextgraph.ParseNodeID(e.Target); ok && t.Label == contextgraph.NodeConcept {
			concepts[t.Local] = true
		}
	}
	if len(concepts) == 0 {
		shelf.Note = "The block uses no term the project records."
		return shelf, nil
	}
	ids := make([]string, 0, len(concepts))
	for id := range concepts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	score := map[string]int{}
	floor := false
	for _, id := range ids {
		in, err := src.Graph.EdgesOf(ctx, contextgraph.ConceptNodeID(src.Scope, id), graph.Incoming, contextgraph.EdgeUsesTerm)
		if err != nil {
			return shelf, fmt.Errorf("contextnav: uses of concept %s: %w", id, err)
		}
		seen := map[string]bool{}
		for _, e := range in {
			s, ok := contextgraph.ParseNodeID(e.Source)
			if !ok || s.Label != contextgraph.NodeBlock || s.Local == key || seen[s.Local] || !src.Scope.Contains(s.Scope) {
				continue
			}
			if len(seen) == termFanout {
				floor = true
				break
			}
			seen[s.Local] = true
			score[s.Local]++
		}
	}
	keys := make([]string, 0, len(score))
	for k := range score {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if score[keys[i]] != score[keys[j]] {
			return score[keys[i]] > score[keys[j]]
		}
		return keys[i] < keys[j]
	})
	n := &nav{src: src, limit: limit}
	items, err := n.blockItems(ctx, page(keys, 0, limit))
	if err != nil {
		return shelf, err
	}
	for i := range items {
		items[i].Weight = score[items[i].Ref.ID]
	}
	shelf.Total, shelf.Floor, shelf.Items = len(keys), floor, items
	shelf.Note = fmt.Sprintf("Weighted by how many of the block's %d terms each uses, as of the last extraction.", len(ids))
	return shelf, nil
}

// distinctiveWords picks the block's longest distinct words, the ones most
// likely to identify related wording, lowercased.
func distinctiveWords(text string, n int) []string {
	fields := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '\''
	})
	seen := map[string]bool{}
	var words []string
	for _, f := range fields {
		f = strings.Trim(f, "-'")
		if len([]rune(f)) < 5 || seen[f] {
			continue
		}
		seen[f] = true
		words = append(words, f)
	}
	sort.SliceStable(words, func(i, j int) bool {
		if len([]rune(words[i])) != len([]rune(words[j])) {
			return len([]rune(words[i])) > len([]rune(words[j]))
		}
		return words[i] < words[j]
	})
	return words[:min(n, len(words))]
}
