package host

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
)

var updateMintGolden = flag.Bool("update-mint-golden", false,
	"rewrite testdata/identity-mint-golden.json from the current mint")

// mintFixture is a small project as a source scan reads it: prose with a
// repeated paragraph, the same sentence in two documents, and a keyed
// catalog.
func mintFixture() map[string][]*model.Block {
	keyed := func(key, text string) *model.Block {
		b := model.NewBlock(key, text)
		b.Name = key
		b.Type = "string"
		return b
	}
	return map[string][]*model.Block{
		"docs/intro.md": {
			para("h", "Introduction"),
			para("h/p", "Run the installer."),
			para("h/p#2", "See also."),
			para("h/p#2", "See also."),
		},
		"docs/guide/install.md": {
			para("h", "Install"),
			para("h/p", "Run the installer."),
		},
		"locales/en/app.json": {
			keyed("app.title", "Kapimart"),
			keyed("app.save", "Save"),
			keyed("app.cancel", "Cancel"),
		},
	}
}

func keysByPath(docs []ResolvedDocument) map[string][]string {
	out := map[string][]string{}
	for _, d := range docs {
		for _, b := range d.Blocks {
			out[d.Path] = append(out[d.Path], b.Unit)
		}
	}
	return out
}

// A project with no history mints exactly the keys it minted before the mint
// was tied to the document's path. The golden file was written by the mint
// that read the matching scope, so a key a checkout already recorded for a
// file it has not pushed yet is still the key a push resolves.
func TestResolveIdentity_MintMatchesTheGolden(t *testing.T) {
	got := keysByPath(ResolveIdentity(mintFixture(), Priors{}))
	path := filepath.Join("testdata", "identity-mint-golden.json")
	if *updateMintGolden {
		data, err := json.MarshalIndent(got, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, append(data, '\n'), 0o644))
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var want map[string][]string
	require.NoError(t, json.Unmarshal(data, &want))
	assert.Equal(t, want, got)
}

// venueAt is what a venue's tree serves for docs: each item under a row id of
// the venue's own, with the keys and hashes it stores.
func venueAt(rowPrefix string, docs []ResolvedDocument) Priors {
	var p Priors
	for _, d := range docs {
		row := rowPrefix + d.Path
		doc := reconcile.DocUnit{Key: row, Path: d.Path}
		for _, b := range d.Blocks {
			id := reconcile.Identify(row, b.Block)
			doc.Content = append(doc.Content, id.ContentHash)
			p.Units = append(p.Units, reconcile.Prior{
				Key: b.Unit, Scope: row, ContentHash: id.ContentHash, ContextHash: id.ContextHash,
			})
		}
		p.Documents = append(p.Documents, doc)
	}
	return p
}

// A key a venue holds never changes: a re-read against the venue's tree,
// whose items are scoped by row ids rather than by the keys the first read
// minted under, returns every stored key.
func TestResolveIdentity_KeepsEveryStoredKey(t *testing.T) {
	first := ResolveIdentity(mintFixture(), Priors{})
	want := keysByPath(first)

	again := ResolveIdentity(mintFixture(), venueAt("row-main-", first))
	assert.Equal(t, want, keysByPath(again))
	for _, d := range again {
		assert.Equal(t, "row-main-"+d.Path, d.Scope, "the document keeps the venue's id")
	}
}

// A block added to a file the venue already holds mints the same key on every
// stream, whatever row id each stream holds the file under. This is what lets
// a decision made in a pull request's overlay name the block main stores
// after the merge.
func TestResolveIdentity_NewBlockMintsTheSameKeyOnEveryStream(t *testing.T) {
	first := ResolveIdentity(mintFixture(), Priors{})
	withNew := func() map[string][]*model.Block {
		in := mintFixture()
		in["docs/intro.md"] = append(in["docs/intro.md"], para("h/p#3", "A new paragraph."))
		return in
	}
	onMain := ResolveIdentity(withNew(), venueAt("row-main-", first))
	inOverlay := ResolveIdentity(withNew(), venueAt("row-pr-", first))
	fresh := ResolveIdentity(withNew(), Priors{})

	added := func(docs []ResolvedDocument) ResolvedBlock {
		return unitsByText(docs)["A new paragraph."]
	}
	require.Equal(t, reconcile.New, added(onMain).Kind)
	assert.Equal(t, added(onMain).Unit, added(inOverlay).Unit,
		"two streams holding the file under two rows mint one key for the new block")
	assert.Equal(t, added(fresh).Unit, added(onMain).Unit,
		"and it is the key the block mints in a project with no history")
}

// A file that moved keeps the keys of the blocks it held, and a block new in
// it is minted from its new path, so the same new paragraph at the old path
// would be another key.
func TestResolveIdentity_MovedFileMintsNewBlocksFromItsNewPath(t *testing.T) {
	v1 := ResolveIdentity(map[string][]*model.Block{
		"docs/intro.md": {para("p", "Alpha"), para("p#2", "Bravo")},
	}, Priors{})
	before := unitsByText(v1)

	v2 := ResolveIdentity(map[string][]*model.Block{
		"docs/getting-started.md": {para("p", "Alpha"), para("p#2", "Bravo"), para("p#3", "Charlie")},
	}, venueAt("row-", v1))
	after := unitsByText(v2)
	require.Equal(t, "row-docs/intro.md", v2[0].Scope, "the rename is recognised")
	assert.Equal(t, before["Alpha"].Unit, after["Alpha"].Unit)
	assert.Equal(t, before["Bravo"].Unit, after["Bravo"].Unit)
	require.Equal(t, reconcile.New, after["Charlie"].Kind)

	atOldPath := unitsByText(ResolveIdentity(map[string][]*model.Block{
		"docs/intro.md": {para("p#3", "Charlie")},
	}, Priors{}))
	atNewPath := unitsByText(ResolveIdentity(map[string][]*model.Block{
		"docs/getting-started.md": {para("p#3", "Charlie")},
	}, Priors{}))
	assert.Equal(t, atNewPath["Charlie"].Unit, after["Charlie"].Unit, "the new block is minted from the new path")
	assert.NotEqual(t, atOldPath["Charlie"].Unit, after["Charlie"].Unit, "and so re-keys with the move")
}
