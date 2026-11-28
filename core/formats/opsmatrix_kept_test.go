package formats_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The kept-content cells hold every format of the matrix to what it keeps of
// a block's content. A format that reads content back without a space or a
// line break it was written with must say so (format.ContentKeeper), or the
// change service refuses every later write of that content as dropped.

// Each cell takes one edge and one block of a fixture: it adds the edge to
// that block alone, writes the document and reads it back. The block holds
// when it reads back as given, or as the writer's KeptRuns gives it.

// A fixture names the kinds of block that do not hold a cell in its unkept
// map, each with the ways a block of the kind fails (lossKind) and why. The
// matrix asserts both directions. A block must hold, or fail in a way the map
// names for its kind. Each way the map names must still happen, so an entry
// is taken out when the format keeps the edge or declares what it keeps. The
// map can only get shorter.

// lossKind is the way a block fails a kept-content cell.
type lossKind string

const (
	// lossRefused: the writer refuses the document, and nothing is written.
	lossRefused lossKind = "the writer refuses the document"
	// lossUnreadable: the writer writes a document its reader fails on.
	lossUnreadable lossKind = "the written document does not read"
	// lossOtherBlocks: the written document reads as another number of
	// blocks. No entry can name it.
	lossOtherBlocks lossKind = "the written document reads as other blocks"
	// lossEdge: the block reads back as it was before the edit, without the
	// edge.
	lossEdge lossKind = "the block reads back without the edge"
	// lossOtherContent: the block reads back as content that is neither
	// what it was given nor what it was before.
	lossOtherContent lossKind = "the block reads back as other content"
)

// unkeptLoss is one way a kind of block is known to fail a cell, and why.
type unkeptLoss struct {
	how lossKind
	why string
}

func refusesDocument(why string) []unkeptLoss  { return []unkeptLoss{{lossRefused, why}} }
func doesNotRead(why string) []unkeptLoss      { return []unkeptLoss{{lossUnreadable, why}} }
func readsBackWithout(why string) []unkeptLoss { return []unkeptLoss{{lossEdge, why}} }
func readsBackOther(why string) []unkeptLoss   { return []unkeptLoss{{lossOtherContent, why}} }

// contentEdge is white space added at one end of a block's content.
type contentEdge struct {
	name          string
	before, after string
}

var contentEdges = []contentEdge{
	{name: "space_after", after: " "},
	{name: "line_break_after", after: "\n"},
	{name: "space_before", before: " "},
}

// key names the cell in a fixture's unkept map.
func (e contentEdge) key(edition editionRole) string { return e.name + "@" + string(edition) }

// untyped is the kind of a block its reader gives no type: a catalog value,
// or a paragraph of a document format.
const untyped = ""

// kindName names a block kind in a message.
func kindName(kind string) string {
	if kind == untyped {
		return "an untyped block"
	}
	return "a " + kind + " block"
}

// editions lists the editions a fixture's documents hold.
func (fx opsFixture) editions() []editionRole {
	if fx.target == "" {
		return []editionRole{sourceEdition}
	}
	return []editionRole{sourceEdition, targetEdition}
}

// tryRead reads data as readEditable does and returns the error a reader
// reports, for a document a cell may have left unreadable.
func (fx opsFixture) tryRead(t *testing.T, data []byte, locale model.LocaleID) (blocks []*model.Block, err error) {
	t.Helper()
	ctx := context.Background()
	reader, writer := fx.newPair(t)
	store, err := format.NewWiredSkeleton(reader, writer)
	require.NoError(t, err)
	require.NotNil(t, store, "%s has no skeleton pair", fx.format)
	defer store.Close()
	if err := reader.Open(ctx, &model.RawDocument{
		URI:          "opsmatrix." + string(fx.format),
		SourceLocale: model.LocaleEnglish,
		TargetLocale: locale,
		Reader:       io.NopCloser(bytes.NewReader(data)),
	}); err != nil {
		return nil, err
	}
	for res := range reader.Read(ctx) {
		if res.Error != nil {
			err = res.Error
			continue
		}
		if res.Part == nil {
			continue
		}
		if b, ok := res.Part.Resource.(*model.Block); ok {
			blocks = append(blocks, b)
		}
	}
	if cerr := reader.Close(); err == nil {
		err = cerr
	}
	return blocks, err
}

// edgeLoss is one block that did not hold an edge: the way it failed, and
// what happened in words.
type edgeLoss struct {
	kind, block string
	how         lossKind
	what        string
}

// edgeLosses gives edge to each block of edition in turn and returns the
// blocks that did not hold it, with what happened instead. A block that does
// not hold a letter added at its end either takes no edit of its own, as the
// translation's copy of a source string in a string catalog does not, and is
// left to the cells of the operations matrix.
func (fx opsFixture) edgeLosses(t *testing.T, edition editionRole, edge contentEdge) []edgeLoss {
	t.Helper()
	doc := fx.render(t, nil)
	var readLoc, writeLoc model.LocaleID
	key := model.EditionKey{}
	if edition == targetEdition {
		readLoc, writeLoc = fx.target, fx.target
		key = model.EditionKey{Locale: writeLoc}.Canonical()
	}
	_, keeper := fx.newPair(t)
	before := fx.readEditable(t, doc.input, readLoc)

	// give sets the block at index at to given, writes the document and
	// reads it back. It reports how the block failed and what happened when
	// the block did not read back as given or as the writer says the format
	// keeps it, and whether the block took the edit at all.
	give := func(at int, given []model.Run) (how lossKind, lost string, applied bool) {
		var holds []string
		i := -1
		out, werr := fx.editDocument(t, doc.input, readLoc, writeLoc, func(b *model.Block, env change.BlockEnv) {
			if i++; i != at {
				return
			}
			res := change.ApplyBlock(b, []change.Op{{
				Kind: change.KindSetContent, At: change.Ref{Doc: "opsmatrix", Block: b.ID, Edition: key},
				IfMatch: change.AnyRevision, Body: &change.SetContent{Runs: given},
			}}, env)
			if res[0].Status != change.OpApplied {
				return
			}
			set, _ := editionRuns(b, edition, readLoc)
			holds = []string{editionContent(set)}
			if k, ok := keeper.(format.ContentKeeper); ok {
				holds = append(holds, editionContent(k.KeptRuns(b, set)))
			}
		})
		if holds == nil {
			return "", "", false
		}
		if werr != nil {
			return lossRefused, fmt.Sprintf("the writer refuses the document: %v", werr), true
		}
		back, err := fx.tryRead(t, out, readLoc)
		switch {
		case err != nil:
			return lossUnreadable, fmt.Sprintf("the document the writer wrote does not read: %v", err), true
		case len(back) != len(before):
			return lossOtherBlocks, fmt.Sprintf("the document reads back as %d blocks, not %d", len(back), len(before)), true
		}
		runs, _ := editionRuns(back[at], edition, readLoc)
		got := editionContent(runs)
		if slices.Contains(holds, got) {
			return "", "", true
		}
		how = lossOtherContent
		if was, _ := editionRuns(before[at], edition, readLoc); got == editionContent(was) {
			how = lossEdge
		}
		return how, fmt.Sprintf("given %q, it reads back %q", holds[0], got), true
	}

	var losses []edgeLoss
	tried := 0
	for at, read := range before {
		runs, ok := editionRuns(read, edition, readLoc)
		if !ok || !read.Translatable || len(runs) == 0 || model.HasStructuredRuns(runs) {
			continue
		}
		if how, _, applied := give(at, append(slices.Clone(runs), model.TextR("x"))); !applied || how != "" {
			continue
		}
		given := slices.Clone(runs)
		if edge.before != "" {
			given = append([]model.Run{model.TextR(edge.before)}, given...)
		}
		if edge.after != "" {
			given = append(given, model.TextR(edge.after))
		}
		tried++
		if how, lost, _ := give(at, given); how != "" {
			losses = append(losses, edgeLoss{kind: read.Type, block: read.ID, how: how, what: lost})
		}
	}
	require.Positive(t, tried, "the fixture holds no block that takes content")
	return losses
}

// losses lists the ways an entry names, for a message.
func losses(listed []unkeptLoss) string {
	var hows []string
	for _, u := range listed {
		hows = append(hows, string(u.how))
	}
	return strings.Join(hows, "; ")
}

// TestOperationsMatrixKeepsContentOrDeclaresWhatItKeeps runs the kept-content
// cells.
func TestOperationsMatrixKeepsContentOrDeclaresWhatItKeeps(t *testing.T) {
	for _, fx := range opsMatrix() {
		t.Run(fx.id(), func(t *testing.T) {
			cells := map[string]bool{}
			for _, edition := range fx.editions() {
				for _, edge := range contentEdges {
					cell := edge.key(edition)
					cells[cell] = true
					t.Run(cell, func(t *testing.T) {
						named := fx.unkept[cell]
						type failure struct {
							kind string
							how  lossKind
						}
						found := map[failure]bool{}
						for _, l := range fx.edgeLosses(t, edition, edge) {
							found[failure{l.kind, l.how}] = true
							listed := named[l.kind]
							switch {
							case len(listed) == 0:
								t.Errorf("%s does not keep %s in %s (%s) and does not say so: %s.\nKeep the content, or implement format.ContentKeeper on the writer with what the format keeps",
									fx.id(), cell, kindName(l.kind), l.block, l.what)
							case !slices.ContainsFunc(listed, func(u unkeptLoss) bool { return u.how == l.how }):
								t.Errorf("%s does not keep %s in %s (%s), in a way its entry does not name. The entry names: %s. Found: %s (%s).\nAn entry covers only the failure it names",
									fx.id(), cell, kindName(l.kind), l.block, losses(listed), l.how, l.what)
							}
						}
						for _, kind := range slices.Sorted(maps.Keys(named)) {
							require.NotEmpty(t, named[kind], "%s lists %s for %s with no failure", fx.id(), kindName(kind), cell)
							for _, u := range named[kind] {
								if !found[failure{kind, u.how}] {
									t.Errorf("%s lists %s as one that does not keep %s (%s: %s), and no such block fails that way now: take the entry out",
										fx.id(), kindName(kind), cell, u.how, u.why)
								}
							}
						}
					})
				}
			}
			for cell := range fx.unkept {
				assert.True(t, cells[cell], "%s names a kept-content cell %q the matrix does not run", fx.id(), cell)
			}
		})
	}
}

// TestOperationsMatrixKeepsWhatItReads pins the other half of a ContentKeeper's
// declaration: content the reader gave is content the format keeps, so
// KeptRuns returns every block of every fixture as it was read.
func TestOperationsMatrixKeepsWhatItReads(t *testing.T) {
	for _, fx := range opsMatrix() {
		_, writer := fx.newPair(t)
		keeper, ok := writer.(format.ContentKeeper)
		if !ok {
			continue
		}
		t.Run(fx.id(), func(t *testing.T) {
			for _, edition := range fx.editions() {
				var locale model.LocaleID
				if edition == targetEdition {
					locale = fx.target
				}
				for _, b := range fx.readEditable(t, fx.render(t, nil).input, locale) {
					runs, ok := editionRuns(b, edition, locale)
					if !ok {
						continue
					}
					assert.Equal(t, editionContent(runs), editionContent(keeper.KeptRuns(b, runs)),
						"block %s (%s) is content the reader gave", b.ID, b.Type)
				}
			}
		})
	}
}
