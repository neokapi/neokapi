package filehome_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
)

// pairedLayout is a targetLayout that pairs the blocks itself, with one answer
// for every edition.
type pairedLayout struct {
	filehome.DirLayout
	pairs filehome.Pairs
}

func (l pairedLayout) Locate(ctx context.Context, doc string) (filehome.Doc, error) {
	d, err := targetLayout{l.DirLayout}.Locate(ctx, doc)
	if err != nil {
		return d, err
	}
	place := d.EditionFile
	d.EditionFile = func(k model.EditionKey) (filehome.EditionFile, bool) {
		f, ok := place(k)
		f.Pairs = func(context.Context, []*model.Block, []*model.Block) filehome.Pairs { return l.pairs }
		return f, ok
	}
	return d, nil
}

// newPairedFixture is a page of three texts whose German file, written before
// the first was added, pairs as pairs says.
func newPairedFixture(t *testing.T, pairs filehome.Pairs, opts filehome.Options) *fixture {
	t.Helper()
	f := newFixture(t, map[string]string{
		"guide.md":    "Wear a vest.\n\nMoor the boat.\n\nSign the list.\n",
		"de/guide.md": "Boot festmachen.\n\nListe unterschreiben.\n",
	})
	home := filehome.New(pairedLayout{filehome.DirLayout{Root: f.dir, Formats: f.reg, SourceLocale: "en"}, pairs}, opts)
	f.svc = change.NewService(filehome.Formats{Registry: f.reg}, change.OneHome(home))
	return f
}

// translate applies a German text to each block of a source text, from a fresh
// read of the page.
func translate(t *testing.T, f *fixture, to map[string]string) *change.Result {
	t.Helper()
	de := mustEdition(t, "de")
	page, err := f.svc.Read(t.Context(), change.ReadRequest{Doc: "guide.md", Editions: []model.EditionKey{de}})
	require.NoError(t, err)
	var ops []change.Op
	for _, b := range page.Blocks {
		text, ok := to[b.Text]
		if !ok {
			continue
		}
		at, rev := b.Ref, model.AbsentRevision
		at.Edition = de
		if ed, held := b.Editions["de"]; held {
			rev = ed.Rev
		}
		ops = append(ops, setOp(at, rev, text))
	}
	require.Len(t, ops, len(to))
	res, err := f.svc.Apply(t.Context(), change.Set{Ops: ops}, person)
	require.NoError(t, err)
	return res
}

var (
	// known pairs the two German texts with the second and third of the page.
	known = filehome.Pairs{At: []int{1, 2}, Guess: []bool{false, false}, Rebuild: true}
	// guessed pairs them by place, as nothing says which they translate.
	guessed = filehome.Pairs{At: []int{0, 1}, Guess: []bool{true, true}, Rebuild: true}
)

func TestFileHome_ALayoutThatPairsTheBlocks(t *testing.T) {
	const before = "Boot festmachen.\n\nListe unterschreiben.\n"
	fixed := known
	fixed.Rebuild = false
	tests := []struct {
		name  string
		pairs filehome.Pairs
		to    map[string]string
		// want is the German file after the change. A change that leaves it as it
		// was is refused, with says in the message.
		want, says string
	}{
		{"a text the file holds is changed in place", known, map[string]string{"Moor the boat.": "Boot vertäuen."},
			"Boot vertäuen.\n\nListe unterschreiben.\n", ""},
		{"a text the file has no place for writes the file again", known, map[string]string{"Wear a vest.": "Weste tragen."},
			"Weste tragen.\n\nBoot festmachen.\n\nListe unterschreiben.\n", ""},
		{"a file that cannot be written again refuses it", fixed, map[string]string{"Wear a vest.": "Weste tragen."},
			before, "contains no block that pairs with"},
		{"a guessed pair refuses the change", guessed, map[string]string{"Moor the boat.": "Boot vertäuen."},
			before, filepath.ToSlash("de/guide.md")},
		{"a text that might be the one of a guess refuses it", guessed, map[string]string{"Sign the list.": "Bitte unterschreiben."},
			before, filehome.SettlePairs},
		{"a change to every text leaves no guess to lose", guessed,
			map[string]string{"Wear a vest.": "Weste tragen.", "Moor the boat.": "Boot vertäuen.", "Sign the list.": "Bitte unterschreiben."},
			"Weste tragen.\n\nBoot vertäuen.\n\nBitte unterschreiben.\n", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newPairedFixture(t, tc.pairs, filehome.Options{})
			res := translate(t, f, tc.to)
			assert.Equal(t, tc.want, f.read(t, "de/guide.md"))
			if tc.says == "" {
				assert.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
				return
			}
			require.Equal(t, change.SetRefused, res.Status)
			require.NotNil(t, res.Ops[0].Error)
			assert.Equal(t, change.CodeUnsupported, res.Ops[0].Error.Code)
			assert.Contains(t, res.Ops[0].Error.Message, tc.says)
		})
	}
}

// Options.Materialize writes the whole file, and so every translation in it. It
// leaves a file alone whose pairs are guesses, and brings the others to the
// document's shape.
func TestFileHome_MaterializeCarriesNoGuess(t *testing.T) {
	f := newPairedFixture(t, guessed, filehome.Options{Materialize: true})
	res := translate(t, f, map[string]string{"Moor the boat.": "Boot vertäuen."})
	assert.Equal(t, change.SetRefused, res.Status)
	assert.Equal(t, "Boot festmachen.\n\nListe unterschreiben.\n", f.read(t, "de/guide.md"))

	f = newPairedFixture(t, known, filehome.Options{Materialize: true})
	res = translate(t, f, map[string]string{"Moor the boat.": "Boot vertäuen."})
	assert.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	assert.Equal(t, "Wear a vest.\n\nBoot vertäuen.\n\nListe unterschreiben.\n", f.read(t, "de/guide.md"))
}

// A translation that pairs with no text of the page is nobody's.
func TestFileHome_APairThatIsLostJoinsNothing(t *testing.T) {
	f := newPairedFixture(t, filehome.Pairs{At: []int{reconcile.Lost, 2}, Guess: []bool{false, false}}, filehome.Options{})
	page, err := f.svc.Read(t.Context(), change.ReadRequest{Doc: "guide.md", Editions: []model.EditionKey{mustEdition(t, "de")}})
	require.NoError(t, err)
	got := map[string]string{}
	for _, b := range page.Blocks {
		if ed, ok := b.Editions["de"]; ok {
			got[b.Text] = ed.Text
		}
	}
	assert.Equal(t, map[string]string{"Sign the list.": "Liste unterschreiben."}, got)
}
