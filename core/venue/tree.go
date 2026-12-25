package venue

import (
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
)

// A tree represents the items and blocks held by a venue or read by a producer.
// The producer fetches the venue's tree at a known reference and compares it with
// its local scan before transferring changed content. This avoids a separate
// negotiation request for each item.
//
// The declared tree also supplies the complete block set for each item in scope.
// The venue can remove blocks missing from that set, while preserving items
// outside the declared scope. A payload containing only changed blocks cannot
// express those deletions.

// TreeItem is one item's content, reduced to hashes.
//
// The three lists are parallel and in document order. Order is not decoration:
// a rename is recognised by how much of a document's content survived, and a
// map of hashes has no order to compare.
type TreeItem struct {
	Path string `json:"path"`
	// ID is the venue's identity for this item, which keeps it when its name
	// changes. A venue serves it. A producer leaves it empty, because the venue
	// decides which document an entry stands for.
	//
	// Block identity resolves within it. Within the path instead, a renamed
	// file would find no priors, and each of its blocks would get a new key and
	// lose its translations.
	ID string `json:"id,omitempty"`
	// Keys are the durable block keys (what the venue stores as source_id),
	// which is what a prune is expressed in.
	Keys []string `json:"keys"`
	// Content is model.ComputeContentHash of each block's source text, the value
	// the venue stores as a block's content hash. A renamed file is recognized
	// by it.
	Content []string `json:"content"`
	// Record is each block's transfer hash (RecordHash), which folds the
	// content hash, the context hash and the source revision together, and
	// so answers "does the venue already hold this block". Omitted from a
	// producer's declaration, which the venue reads for identity rather than
	// for transfer.
	Record []string `json:"record,omitempty"`
	// Context is each block's context hash, of its name, type and properties.
	// Served by a venue, omitted by a producer.
	//
	// With it a producer resolves block identity against what the venue holds,
	// and not against its own local state. Reconciliation grades content and
	// context separately, and Record joins both in one hash, so it can't stand
	// in for this one.
	Context []string `json:"context,omitempty"`
	// Ordered says that a venue lists the blocks in the order the document has
	// them, which tells its equal texts apart (reconcile.Prior.Place). A venue
	// that does not know the order of every block leaves it false.
	Ordered bool `json:"ordered,omitempty"`
	// Decided names the verdicts a venue holds on each block whose text the document
	// has more than once, equal for blocks with the same verdicts and empty for one
	// without (reconcile.Prior.Decided). Nothing asks for those on the other blocks,
	// whose entries are empty. It is omitted where all entries are.
	Decided []string `json:"decided,omitempty"`
	// Lacks names, by language, the blocks a venue holds no translation of:
	// pairs of the first and the last position in Keys of each stretch. A
	// venue fills it for the languages a producer asked about.
	Lacks map[string][]int `json:"lacks,omitempty"`
}

// Stretches writes ascending positions as pairs of the first and the last
// position of each unbroken stretch.
func Stretches(positions []int) []int {
	var out []int
	for _, p := range positions {
		if n := len(out); n > 0 && out[n-1] == p-1 {
			out[n-1] = p
			continue
		}
		out = append(out, p, p)
	}
	return out
}

// Tree is a stream's items, keyed by path.
type Tree map[string]TreeItem

// TreeFromBlocks reduces what a producer just read to the tree it declares.
//
// Every item scanned appears, including one that read to nothing: a file whose
// last translatable string was deleted is precisely the case a declaration
// exists for, and dropping it would leave the emptiest item the only one that
// never gets cleaned.
func TreeFromBlocks(blocksByItem map[string][]*model.Block) Tree {
	if len(blocksByItem) == 0 {
		return nil
	}
	out := make(Tree, len(blocksByItem))
	for item, blocks := range blocksByItem {
		if item == "" {
			continue
		}
		ti := TreeItem{Path: item}
		for _, b := range blocks {
			if b == nil {
				continue
			}
			key := convergence.BlockKey(b)
			if key == "" {
				continue
			}
			ti.Keys = append(ti.Keys, key)
			ti.Content = append(ti.Content, model.ComputeContentHash(b.SourceText()))
		}
		out[item] = ti
	}
	return out
}

// Units renders the tree as the prior/current shape document reconciliation
// speaks, in path order so two runs over one tree resolve identically.
//
// A venue's tree carries an id per item and so yields keyed priors; a
// producer's declaration carries none and yields the unkeyed "current" side.
// Identity is the venue's to assign, and the shape says so.
func (t Tree) Units() []reconcile.DocUnit {
	units := make([]reconcile.DocUnit, 0, len(t))
	for _, p := range t.paths() {
		units = append(units, reconcile.DocUnit{
			Key: t[p].ID, Path: p, Content: t[p].Content,
		})
	}
	return units
}

// paths is the tree's paths in a stable order.
func (t Tree) paths() []string {
	out := make([]string, 0, len(t))
	for p := range t {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// Holds reports whether the tree has a block under key as record, its transfer
// hash (RecordHash), describes it.
//
// A push asks this of the venue's tree and sends the blocks it does not hold. The
// record alone is not enough: two equal texts under one name, one after the
// other, have the same record, and the venue would keep the first one's name for
// both. A file that moved keeps the keys of its blocks, so nothing in it is sent
// again.
func (t Tree) Holds() func(key, record string) bool {
	type version struct{ key, record string }
	held := map[version]bool{}
	for _, ti := range t {
		for i, r := range ti.Record {
			if r != "" && i < len(ti.Keys) {
				held[version{ti.Keys[i], r}] = true
			}
		}
	}
	return func(key, record string) bool { return held[version{key, record}] }
}

// Lacking answers whether a venue may hold no translation in language of the
// block a producer files under key in item: the venue marked it so
// (TreeItem.Lacks), or lists no such block there. A file that moved is listed
// under its old path, so everything in it is answered as lacking, and the venue
// leaves out what it holds.
func (t Tree) Lacking() func(item, key, language string) bool {
	type place struct{ item, key string }
	at := map[place]int{}
	for path, ti := range t {
		for i, k := range ti.Keys {
			at[place{path, k}] = i
		}
	}
	return func(item, key, language string) bool {
		p, held := at[place{item, key}]
		return !held || inStretches(t[item].Lacks[language], p)
	}
}

// inStretches reports whether p lies in one of stretches (Stretches).
func inStretches(stretches []int, p int) bool {
	n := sort.Search(len(stretches)/2, func(i int) bool { return stretches[2*i+1] >= p })
	return 2*n < len(stretches)-1 && stretches[2*n] <= p
}

// Priors renders the tree as the prior set block reconciliation matches against.
//
// A producer that resolves identity needs to know what the venue holds. The
// producer's own cache can't say: a fresh clone has none, and a push from another
// machine outdates it. With priors from the venue, a fresh clone and an old
// checkout resolve to the same units.
//
// The scope is the item's path, which is what qualifies a context match: a
// block's name is only unique inside its own document.
func (t Tree) Priors() []reconcile.Prior {
	var out []reconcile.Prior
	for _, p := range t.paths() {
		ti := t[p]
		// The document's identity, not its address (TreeItem.ID).
		scope := ti.ID
		if scope == "" {
			scope = p
		}
		for i, key := range ti.Keys {
			if i >= len(ti.Content) || i >= len(ti.Context) {
				// A venue too old to serve context hashes offers no priors to
				// match on. Resolution then mints, which is the same answer a
				// producer reached before it could ask at all.
				break
			}
			prior := reconcile.Prior{
				Key:         key,
				Scope:       scope,
				ContentHash: ti.Content[i],
				ContextHash: ti.Context[i],
			}
			if ti.Ordered {
				prior.Place = i + 1
			}
			if i < len(ti.Decided) {
				prior.Decided = ti.Decided[i]
			}
			out = append(out, prior)
		}
	}
	return out
}

// BlockKeys renders the tree as the item → declared keys map a prune reads.
func (t Tree) BlockKeys() map[string][]string {
	if len(t) == 0 {
		return nil
	}
	out := make(map[string][]string, len(t))
	for p, ti := range t {
		keys := slices.Clone(ti.Keys)
		slices.Sort(keys)
		out[p] = slices.Compact(keys)
	}
	return out
}

// Scope is the set of paths a push is authoritative over: the recipe's globs,
// or the resolved paths of a scoped push.
//
// It says what a missing item means. Without it, an item the venue holds and the
// producer did not mention is either deleted or outside what the push looked at,
// and the venue has to assume the second. With it, an item in scope that is not
// mentioned was deleted.
type Scope []string

// Covers reports whether a path falls inside the scope.
//
// An empty scope covers nothing. A producer too old to declare a scope says
// nothing about what is missing, so its push only adds.
//
// A pattern prefixed with `!` excludes, and an exclusion beats every include, as
// in .gitignore. A scope holds the patterns of a recipe and the exclusions beside
// them. Without those, a build directory that a pattern matches and the recipe
// excludes would read as deleted content.
func (s Scope) Covers(itemPath string) bool {
	included := false
	for _, pat := range s {
		if pat == "" {
			continue
		}
		if negated, found := strings.CutPrefix(pat, "!"); found {
			if matchScope(negated, itemPath) {
				return false
			}
			continue
		}
		if matchScope(pat, itemPath) {
			included = true
		}
	}
	return included
}

// Enumerated returns the scope with every pattern that covers no path of
// declared turned into an exclusion.
//
// A pattern that matched no file says nothing about what is missing: the files
// may be deleted, or never generated in this checkout. An exclusion beats every
// include, so an item a matched pattern also covers is kept as well. declared
// is the whole tree the push read, and none of its paths is excluded by this.
func (s Scope) Enumerated(declared Tree) Scope {
	if len(s) == 0 {
		return s
	}
	out := make(Scope, 0, len(s))
	for _, pat := range s {
		if pat == "" {
			continue
		}
		if !strings.HasPrefix(pat, "!") && !matchesAny(pat, declared) {
			pat = "!" + pat
		}
		out = append(out, pat)
	}
	return out
}

// Mentions reports whether any pattern of the scope matches itemPath, an
// exclusion included. A path no pattern mentions is one the declaration says
// nothing about.
func (s Scope) Mentions(itemPath string) bool {
	for _, pat := range s {
		if pat != "" && matchScope(strings.TrimPrefix(pat, "!"), itemPath) {
			return true
		}
	}
	return false
}

// Gone names, in path order, the items of held that the scope covers and
// declared no longer has. A file that moved is not gone: its item is the same
// document at another path.
func Gone(held, declared Tree, scope Scope) []string {
	moved := map[string]bool{}
	for _, u := range reconcile.DocumentUnits(declared.Units(), held.Units()) {
		if u.Kind != reconcile.New && u.Key != "" {
			moved[u.Key] = true
		}
	}
	var out []string
	for _, p := range held.paths() {
		if _, still := declared[p]; still || moved[held[p].ID] || !scope.Covers(p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// matchesAny reports whether pattern covers a path of tree.
func matchesAny(pattern string, tree Tree) bool {
	for p := range tree {
		if matchScope(pattern, p) {
			return true
		}
	}
	return false
}

// matchScope accepts a glob (path.Match, with `**` meaning any depth) or a
// directory prefix, so a recipe's globs and a `push <dir>` both say what they
// mean without the caller translating between them.
func matchScope(pattern, itemPath string) bool {
	pattern = strings.TrimSuffix(pattern, "/")
	if pattern == "**" || pattern == "." {
		return true
	}
	// A directory names everything under it.
	if !strings.ContainsAny(pattern, "*?[") {
		return itemPath == pattern || strings.HasPrefix(itemPath, pattern+"/")
	}
	if ok, err := path.Match(pattern, itemPath); err == nil && ok {
		return true
	}
	// `**` spans separators, which path.Match does not: compare the literal
	// segments either side of it.
	if before, after, found := strings.Cut(pattern, "**"); found {
		before = strings.TrimSuffix(before, "/")
		after = strings.TrimPrefix(after, "/")
		if before != "" && !strings.HasPrefix(itemPath, before+"/") && itemPath != before {
			return false
		}
		if after == "" {
			return true
		}
		rest := strings.TrimPrefix(strings.TrimPrefix(itemPath, before), "/")
		for rest != "" {
			if ok, err := path.Match(after, rest); err == nil && ok {
				return true
			}
			_, rest, _ = strings.Cut(rest, "/")
		}
		return false
	}
	return false
}
