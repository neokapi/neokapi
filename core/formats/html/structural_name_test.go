package html_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	htmlfmt "github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
)

// HTML has two readers — a DOM walk (convert / inspect) and a tokenizer that
// keeps the skeleton for byte-exact write-back. Both name blocks by DOM path,
// and both are exercised here, because a block whose name depends on which
// engine read it has no identity at all.
//
// A block's Name is folded into its context hash (core/reconcile), so what these
// tests pin is: an edit in one subtree leaves names in every other subtree
// alone, two blocks with identical text are still told apart, and two reads of
// the same bytes agree.

type htmlReaderMode struct {
	name    string
	newRead func(t *testing.T) *htmlfmt.Reader
}

// htmlModes returns both reader engines. The tokenizer engine is selected by
// giving the reader a skeleton store.
func htmlModes() []htmlReaderMode {
	return []htmlReaderMode{
		{
			name:    "dom",
			newRead: func(*testing.T) *htmlfmt.Reader { return htmlfmt.NewReader() },
		},
		{
			name: "tokenizer",
			newRead: func(t *testing.T) *htmlfmt.Reader {
				t.Helper()
				r := htmlfmt.NewReader()
				store, err := format.NewSkeletonStore()
				require.NoError(t, err)
				t.Cleanup(func() { _ = store.Close() })
				r.SetSkeletonStore(store)
				return r
			},
		},
	}
}

func htmlNames(t *testing.T, mode htmlReaderMode, content string) []string {
	t.Helper()
	ctx := t.Context()
	reader := mode.newRead(t)
	require.NoError(t, reader.Open(ctx, testutil.RawDocFromString(content, model.LocaleEnglish)))
	defer reader.Close()

	var out []string
	for _, b := range testutil.CollectBlocks(t, reader.Read(ctx)) {
		out = append(out, b.Name)
	}
	return out
}

func htmlNamesByText(t *testing.T, mode htmlReaderMode, content string) map[string]string {
	t.Helper()
	ctx := t.Context()
	reader := mode.newRead(t)
	require.NoError(t, reader.Open(ctx, testutil.RawDocFromString(content, model.LocaleEnglish)))
	defer reader.Close()

	out := map[string]string{}
	for _, b := range testutil.CollectBlocks(t, reader.Read(ctx)) {
		if text := b.SourceText(); text != "" {
			out[text] = b.Name
		}
	}
	return out
}

func TestStructuralName_DeletionInAnotherSubtreeDoesNotRename(t *testing.T) {
	const v1 = `<html><body>` +
		`<div class="intro"><p>Alpha</p><p>Bravo</p></div>` +
		`<div class="main"><p>Charlie</p><p>Delta</p></div>` +
		`</body></html>`
	// Bravo goes. Nothing in the second <div> moved.
	const v2 = `<html><body>` +
		`<div class="intro"><p>Alpha</p></div>` +
		`<div class="main"><p>Charlie</p><p>Delta</p></div>` +
		`</body></html>`

	for _, mode := range htmlModes() {
		t.Run(mode.name, func(t *testing.T) {
			before := htmlNamesByText(t, mode, v1)
			after := htmlNamesByText(t, mode, v2)

			require.Equal(t, "div/p", before["Alpha"])
			require.Equal(t, "div/p#2", before["Bravo"])
			require.Equal(t, "div#2/p", before["Charlie"])
			require.Equal(t, "div#2/p#2", before["Delta"])

			assert.Equal(t, before["Charlie"], after["Charlie"],
				"a paragraph in an untouched subtree must keep its name — the ordinal is scoped to its own parent")
			assert.Equal(t, before["Delta"], after["Delta"])
			assert.Equal(t, before["Alpha"], after["Alpha"],
				"removing a LATER sibling must not rename an earlier one")
		})
	}
}

func TestStructuralName_IdenticalTextGetsDistinctNames(t *testing.T) {
	const doc = `<html><body>` +
		`<div><p>Same</p><p>Same</p></div>` +
		`<section><p>Same</p></section>` +
		`</body></html>`

	for _, mode := range htmlModes() {
		t.Run(mode.name, func(t *testing.T) {
			names := htmlNames(t, mode, doc)
			assert.Equal(t, []string{"div/p", "div/p#2", "section/p"}, names)

			seen := map[string]bool{}
			for _, n := range names {
				assert.False(t, seen[n], "duplicate block name %q — two blocks would share one identity", n)
				seen[n] = true
			}
		})
	}
}

func TestStructuralName_StableAcrossTwoReads(t *testing.T) {
	const doc = `<html><body><h1>Title</h1><div><p>Alpha</p><p>Bravo</p></div><p>Tail</p></body></html>`

	for _, mode := range htmlModes() {
		t.Run(mode.name, func(t *testing.T) {
			first, second := htmlNames(t, mode, doc), htmlNames(t, mode, doc)
			assert.Equal(t, first, second,
				"two reads of identical bytes must produce identical names")
			assert.Equal(t, []string{"h1", "div/p", "div/p#2", "p"}, htmlNames(t, mode, doc))
		})
	}
}

// An id is a natural key the author controls: it names the element, and it
// anchors the path of everything beneath it, so moving the subtree elsewhere in
// the document renames nothing inside it.
func TestStructuralName_IDAnchorsThePath(t *testing.T) {
	const shallow = `<html><body><div id="nav"><p>Home</p><p>About</p></div></body></html>`
	const buried = `<html><body><header><section><div id="nav"><p>Home</p><p>About</p></div></section></header></body></html>`

	for _, mode := range htmlModes() {
		t.Run(mode.name, func(t *testing.T) {
			assert.Equal(t, []string{"nav-id/p", "nav-id/p#2"}, htmlNames(t, mode, shallow))
			assert.Equal(t, htmlNames(t, mode, shallow), htmlNames(t, mode, buried),
				"an id anchors the path, so relocating the subtree renames nothing inside it")
		})
	}
}

// A translatable attribute is a separate block from the element's text, and is
// addressed as such.
func TestStructuralName_AttributeBlocksAreAddressed(t *testing.T) {
	const doc = `<html><body><p><img src="a.png" alt="First"><img src="b.png" alt="Second"></p></body></html>`

	for _, mode := range htmlModes() {
		t.Run(mode.name, func(t *testing.T) {
			names := htmlNames(t, mode, doc)
			assert.Contains(t, names, "p/img@alt")
			assert.Contains(t, names, "p/img#2@alt")
		})
	}
}

// html/head/body are dropped from the path: the parser synthesizes them when the
// source omits them, so keeping them would give a fragment and a full document
// different names for the same paragraph.
func TestStructuralName_ImplicitWrappersAreNotPartOfThePath(t *testing.T) {
	for _, mode := range htmlModes() {
		t.Run(mode.name, func(t *testing.T) {
			assert.Equal(t,
				htmlNames(t, mode, `<html><body><p>Alpha</p></body></html>`),
				htmlNames(t, mode, `<p>Alpha</p>`),
				"a fragment and the document it expands to must name the paragraph the same")
		})
	}
}

// A block must never be named by its own text. reconcile.Identify folds the name
// into the CONTEXT hash while the same text is the CONTENT hash, so a
// self-derived name moves both at once: rewording the block grades it New and it
// loses the translation and approval it carried. A heading is where this is
// tempting — its title reads like a natural key — and it is exactly where it is
// wrong. See core/model/structural.go.
//
// This is the end-to-end claim, driven through core/reconcile rather than
// asserted on the name, because the name is only the mechanism.
func TestStructuralName_RewordingAHeadingKeepsItsIdentity(t *testing.T) {
	const v1 = `<html><body><h1>Getting started</h1><p>Body text</p></body></html>`
	const v2 = `<html><body><h1>Getting started, revised</h1><p>Body text</p></body></html>`

	for _, mode := range htmlModes() {
		t.Run(mode.name, func(t *testing.T) {
			// The heading is addressed by its position, not its words.
			assert.Equal(t, "h1", htmlNamesByText(t, mode, v1)["Getting started"],
				"a heading named after its own title collapses the two hashes reconcile grades apart")

			v1Blocks := htmlBlocks(t, mode, v1)
			v1Res := htmlKeys(v1Blocks, nil)
			prior := htmlUnits(v1Blocks, v1Res)

			v2Res := htmlKeys(htmlBlocks(t, mode, v2), prior)

			assert.Equal(t, v1Res["Getting started"].Key, v2Res["Getting started, revised"].Key,
				"the heading was rewritten, not replaced — its history must follow it")
			assert.Equal(t, reconcile.Edited, v2Res["Getting started, revised"].Kind)
			assert.Equal(t, reconcile.Unchanged, v2Res["Body text"].Kind,
				"and the paragraph beneath it did not move")
		})
	}
}

const htmlIdentityScope = "page.html"

func htmlBlocks(t *testing.T, mode htmlReaderMode, content string) []*model.Block {
	t.Helper()
	ctx := t.Context()
	reader := mode.newRead(t)
	require.NoError(t, reader.Open(ctx, testutil.RawDocFromString(content, model.LocaleEnglish)))
	defer reader.Close()

	var out []*model.Block
	for _, b := range testutil.CollectBlocks(t, reader.Read(ctx)) {
		if b.SourceText() != "" {
			out = append(out, b)
		}
	}
	return out
}

func htmlKeys(blocks []*model.Block, prior []reconcile.Prior) map[string]reconcile.Result {
	out := map[string]reconcile.Result{}
	for _, r := range reconcile.Blocks(htmlIdentityScope, htmlIdentityScope, blocks, prior) {
		out[r.Block.SourceText()] = r
	}
	return out
}

func htmlUnits(blocks []*model.Block, res map[string]reconcile.Result) []reconcile.Prior {
	var out []reconcile.Prior
	for _, b := range blocks {
		u := reconcile.Identify(htmlIdentityScope, b)
		u.Key = res[b.SourceText()].Key
		out = append(out, u)
	}
	return out
}

// An element whose end tag is left out is open for the rest of the page. A name
// has no more steps than a page can be deep.
func TestStructuralName_ElementsLeftOpen(t *testing.T) {
	for open, steps := range map[int]int{3: 3, 500: 500, 600: 512} {
		page := `<div id="a"><button><form>` + strings.Repeat("<form>", open-3) + "<p>Text</p>"
		var b *model.Block
		for _, got := range testutil.FilterBlocks(readPage(t, page, true)) {
			b = got
		}
		require.NotNil(t, b)
		assert.True(t, strings.HasPrefix(b.Name, "a-id/button/form"), "%.40s", b.Name)
		assert.True(t, strings.HasSuffix(b.Name, "/p"), "%.40s", b.Name)
		assert.Equal(t, steps, strings.Count(b.Name, "/"), "%d elements", open)
		assert.Equal(t, "button", b.Properties[htmlfmt.PropInteractiveAncestor])
	}
}
