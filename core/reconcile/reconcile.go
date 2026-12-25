// Package reconcile matches a freshly-read set of blocks against the blocks a
// project already knows about, so identity survives ordinary editing.
//
// The problem it solves. Every reader has to name the blocks it emits, and the
// two available answers both fail. Name a block by its position ("para3") and
// deleting an earlier paragraph renames everything below it, so a recorded
// decision silently names a different block. Name it by its content and editing
// a typo renames it, so the block reads as a deletion plus an addition and
// loses the history it should have kept. Choosing between them only picks which
// way identity breaks.
//
// So identity is not a naming scheme here. It is the OUTPUT of matching this
// read against the previous one, the way rename detection works on files: keep
// both signals, independently, and grade the pair.
//
//	content   context   meaning                    what carries over
//	match     match     untouched                  everything
//	match     differ    moved, or reused elsewhere identity and history
//	differ    match     edited in place            identity and history; target is stale
//	differ    differ    genuinely new              nothing
//
// The third row is the one no single key can express, and the reason this
// package exists. The fourth is honest rather than clever: when both signals
// change at once nothing links the new block to the old one, and a guess would
// attach a real decision to the wrong words.
//
// This lives beside the framework rather than inside the readers on purpose.
// AD-003 puts the reconciling of format-native ids into a stable identifier at
// the layer that persists them, and keeps the readers reporting what the format
// actually says. Readers stay unchanged: their positional names are a perfectly
// good CONTEXT signal, and are consumed as one here.
package reconcile

import (
	"slices"
	"strconv"

	"github.com/neokapi/neokapi/core/model"
)

// Prior is a block the project already knows about, as the persisting layer
// remembers it. Callers supply the priors carried forward from earlier reads,
// including priors whose blocks are not in the current read, since that is
// what lets a removed block return to its own history later.
type Prior struct {
	Key string
	// Scope is the document the block belongs to. It qualifies context matching
	// and nothing else, see Identify for why it is carried beside the hashes
	// rather than folded into them.
	Scope       string
	ContentHash string
	ContextHash string
	// Place counts the blocks of the document from 1, and is zero where the
	// caller does not know the order the document had.
	Place int
	// Decided names what was decided about the block, in any form that is equal
	// for equal decisions, and is empty where nothing was. It is read for texts
	// the document holds more than once.
	Decided string
}

// Kind is how a block in the current read relates to what came before.
type Kind int

const (
	// New has no counterpart: either the project has never seen it, or both of
	// its signals changed at once and nothing reliable links it back.
	New Kind = iota
	// Unchanged matched on both signals.
	Unchanged
	// Moved kept its words while its surroundings changed, an earlier block was
	// added or removed, or the same text is reused elsewhere. Any recorded
	// translation still applies.
	Moved
	// Edited kept its place while its words changed. Identity and history follow
	// it, but an existing translation is now stale and has to be redone.
	Edited
)

func (k Kind) String() string {
	switch k {
	case Unchanged:
		return "unchanged"
	case Moved:
		return "moved"
	case Edited:
		return "edited"
	default:
		return "new"
	}
}

// Result is one block's resolved identity.
type Result struct {
	Block *model.Block
	Key   string
	Kind  Kind
	// Unsettled marks a New block whose words were in the document before, once
	// or more, with a decision that nothing assigns to this block or to an equal
	// one beside it.
	Unsettled bool
}

// Identify returns the two hashes reconcile matches on, for one block in one
// document.
//
// scope names the document the block was read from. It exists because a block's
// name is only unique inside its own file: every markdown document has a
// "para1". Without it, a paragraph in one file could claim the history of an
// unrelated paragraph in another.
//
// Scope qualifies the CONTEXT match only. The content match stays document-free
// on purpose, so text moved from one file to another is still recognised as the
// same words and keeps its translation.
//
// The scope is carried beside the hashes, not folded into them, so the two
// hashes are the ones a block carries everywhere else (model.ComputeIdentity,
// the sync wire, a venue's store). The scope appears only in the pool's lookup
// keys.
func Identify(scope string, b *model.Block) Prior {
	id := model.ComputeIdentity(b)
	return Prior{
		Scope:       scope,
		ContentHash: id.ContentHash,
		ContextHash: id.ContextHash,
	}
}

// Blocks resolves each block in current to a stable key, in the order given.
//
// scope names the document these blocks were read from; see Identify. Callers
// reconcile one document at a time, but may pass the whole project's prior
// priors, which is what lets content moved between files keep its identity.
//
// path is the document's project-relative path. A block nothing claims is
// minted from it rather than from scope (see mint), so the same new file reads
// to the same keys wherever it is read: by a producer and by a venue, in a pull
// request's overlay and on main.
//
// Texts the document holds more than once are settled first where their names
// moved (Document.repeats).
//
// Matching then runs strongest signal first: both hashes, then content within the
// block's own document, then content anywhere, then context alone. Each pass
// consumes the priors it claims, so a prior is claimed at most once and two
// blocks can never resolve to the same key, which is what keeps one block's
// approval from silently approving another.
func Blocks(scope, path string, current []*model.Block, prior []Prior) []Result {
	return Document{Path: path, Blocks: current}.Resolve(scope, prior)
}

// Resolve resolves each block of d to a stable key, as Blocks does.
func (d Document) Resolve(scope string, prior []Prior) []Result {
	pool := newPool(prior)
	out := make([]Result, len(d.Blocks))
	ids := make([]Prior, len(d.Blocks))
	for i, b := range d.Blocks {
		ids[i] = Identify(scope, b)
		out[i] = Result{Block: b}
	}
	d.repeats(out, ids, scope, prior, pool)

	// Strongest signal first, so an exact match is never stolen by a weaker one.
	// Both passes below run over the blocks left unresolved by the pass above.
	resolve(out, ids, func(id Prior) (string, bool) {
		return pool.take(bothKey(id.Scope, id.ContentHash, id.ContextHash))
	}, Unchanged)

	// Content within the block's own document before content anywhere. Short
	// strings repeat across a project, and a context change fails the exact
	// match for every one of them at once. A project-wide queue then hands each
	// block the first unclaimed prior with its words, which is often another
	// document's, and the translation and review attached to that prior move to a
	// different file. Matched in its own document first, a block keeps its own
	// key, and repeated text inside one document keeps its keys in document
	// order. Text moved from another document still matches in the next pass.
	resolve(out, ids, func(id Prior) (string, bool) {
		return pool.take(scopedContentKey(id.Scope, id.ContentHash))
	}, Moved)

	// Content before context, because the two signals are not equally strong. A
	// content hash identifies the exact words; a context hash for a prose format
	// is mostly a positional name like "para2", which collides freely across
	// blocks that have nothing to do with each other.

	// The ordering decides a genuinely ambiguous case. A paragraph is deleted, so
	// the one below it slides up into the vacated slot: its words match the old
	// lower block, its position matches the old deleted one. Taking content first
	// reads that as the block moving, which is what happened. Taking context
	// first would read it as the deleted block being rewritten into the words of
	// its neighbour, and would then hand the neighbour's own history to whatever
	// arrived next.

	// An edit in place is not weakened by this: its words have changed, so it has
	// no content match to lose, and the context pass below still claims it.
	resolve(out, ids, func(id Prior) (string, bool) {
		return pool.take(contentKey(id.ContentHash))
	}, Moved)

	resolve(out, ids, func(id Prior) (string, bool) {
		return pool.take(ctxKey(id.Scope, id.ContextHash))
	}, Edited)

	mint(out, ids, mintScope(scope, d.Path), prior)
	return out
}

// resolve fills in every still-unresolved block that lookup can claim.
func resolve(out []Result, ids []Prior, lookup func(Prior) (string, bool), kind Kind) {
	for i := range out {
		if out[i].Key != "" || out[i].Unsettled {
			continue
		}
		if key, ok := lookup(ids[i]); ok {
			out[i].Key, out[i].Kind = key, kind
		}
	}
}

// mint assigns keys to the blocks nothing claimed. Derived from both hashes so
// a project with no history reconciles to the same keys on a second run, with
// an ordinal for blocks that are identical in both signals. A minted key never
// repeats a key another block of the same read resolved to.
//
// The document part of the mint is docScope (mintScope), derived from the
// document's path, and not the scope the blocks match in. That scope is the
// venue's identity for the document: on a server, an item row's id, which
// differs between two streams that hold the same file. A key minted from it
// differs too, so a decision made on a new file in a pull request's overlay
// would name a block main never holds. The path is the same on every stream
// and on both sides of a push, so the mint is too. Matching still runs in the
// document's own scope, so no key a prior holds changes: only a block that
// matches nothing is minted.
//
// The document is part of the mint for the reason scope is part of the
// context lookup: two identical paragraphs in two documents are two blocks,
// and a key derived from content and context alone would give them one.
//
// An unsettled block has the words and often the name of a prior, whose key a
// mint would repeat, so its key is none that a prior holds.
func mint(out []Result, ids []Prior, docScope string, prior []Prior) {
	taken := map[string]bool{}
	held := map[string]bool{}
	if slices.ContainsFunc(out, func(r Result) bool { return r.Unsettled }) {
		for _, u := range prior {
			held[u.Key] = true
		}
	}
	for i := range out {
		if out[i].Key != "" {
			taken[out[i].Key] = true
		}
	}
	for i := range out {
		if out[i].Key != "" {
			continue
		}
		base := "u-" + model.ComputeContentHash(
			docScope + "|" + ids[i].ContentHash + "|" + ids[i].ContextHash)[:16]
		key := base
		for n := 2; taken[key] || out[i].Unsettled && held[key]; n++ {
			key = base + "-" + strconv.Itoa(n)
		}
		taken[key] = true
		out[i].Key, out[i].Kind = key, New
	}
}

// mintScope is the document part of a minted key: the key DocumentKeyFor
// gives the document's path. A producer resolves a document it reads for the
// first time under that key, so a new file mints the same keys it did when
// the mint read the matching scope. A caller with no path mints under scope.
func mintScope(scope, path string) string {
	if path == "" {
		return scope
	}
	return DocumentKeyFor(path)
}

// pool hands out each prior at most once, across all three passes.
type pool struct {
	byKey map[lookupKey][]string // lookup key -> unclaimed prior keys, in order
	taken map[string]bool
}

func newPool(prior []Prior) *pool {
	p := &pool{byKey: map[lookupKey][]string{}, taken: map[string]bool{}}
	for _, u := range prior {
		both := bothKey(u.Scope, u.ContentHash, u.ContextHash)
		ctx := ctxKey(u.Scope, u.ContextHash)
		scoped := scopedContentKey(u.Scope, u.ContentHash)
		content := contentKey(u.ContentHash)
		p.byKey[both] = append(p.byKey[both], u.Key)
		p.byKey[ctx] = append(p.byKey[ctx], u.Key)
		p.byKey[scoped] = append(p.byKey[scoped], u.Key)
		p.byKey[content] = append(p.byKey[content], u.Key)
	}
	return p
}

// take returns the first prior under lookup that no earlier pass has claimed.
// A prior appears under four lookups, so entries already taken are skipped
// rather than removed when claimed elsewhere.
func (p *pool) take(lookup lookupKey) (string, bool) {
	queue := p.byKey[lookup]
	for i, key := range queue {
		if p.taken[key] {
			continue
		}
		p.taken[key] = true
		p.byKey[lookup] = queue[i+1:]
		return key, true
	}
	p.byKey[lookup] = nil
	return "", false
}

// The lookup keys. Scope qualifies the two that involve context, because a
// block's name is only unique inside its own document; the content lookup is
// deliberately scope-free, which is what lets text moved between files keep its
// identity.
func bothKey(scope, content, context string) lookupKey {
	return lookupKey{kind: 'b', scope: scope, content: content, context: context}
}
func ctxKey(scope, context string) lookupKey {
	return lookupKey{kind: 'x', scope: scope, context: context}
}
func scopedContentKey(scope, content string) lookupKey {
	return lookupKey{kind: 's', scope: scope, content: content}
}
func contentKey(content string) lookupKey { return lookupKey{kind: 'c', content: content} }

// lookupKey is one of the four lookups: its kind and the parts it reads.
type lookupKey struct {
	kind                    byte
	scope, content, context string
}
