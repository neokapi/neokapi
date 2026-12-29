package workhome_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/change/changetest"
	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/workhome"
)

// apartLayout is keptLayout for a language whose file exists while a gate
// withholds the new translations: a block is the workspace home's where the file
// has no translation of it, the text of the original, or a translation that
// outdated names.
type apartLayout struct {
	keptLayout
	outdated map[string]bool
	pairs    func(ctx context.Context, doc, file []*model.Block) filehome.Pairs
}

func (l apartLayout) Locate(ctx context.Context, doc string) (filehome.Doc, error) {
	d, err := l.keptLayout.Locate(ctx, doc)
	if err != nil {
		return filehome.Doc{}, err
	}
	kept := d.EditionFile
	d.EditionFile = func(k model.EditionKey) (filehome.EditionFile, bool) {
		f, ok := kept(k)
		f.Bilingual, f.Pairs = filepath.Ext(f.Path) == ".po", l.pairs
		f.Apart = func(_ context.Context, blocks []filehome.TwoPlaces) ([]bool, error) {
			out := make([]bool, len(blocks))
			for i, b := range blocks {
				out[i] = b.File == nil || model.RunsText(b.File.Runs) == b.Block.SourceText() || l.outdated[change.BlockKey(b.Block)]
			}
			return out, nil
		}
		return f, ok
	}
	return d, nil
}

// brokenKeeper is a workspace home whose commit fails as fail says, or calls
// landed once it is through.
type brokenKeeper struct {
	filehome.Keeper
	fail   error
	landed func()
}

func (k brokenKeeper) Commit(ctx context.Context, w filehome.KeptWrite) (string, error) {
	if k.fail != nil {
		return "", k.fail
	}
	id, err := k.Keeper.Commit(ctx, w)
	if err == nil && k.landed != nil {
		k.landed()
	}
	return id, err
}

// apartFixture is a document whose German edition is in a file and in the
// workspace home: the file has the greeting and an outdated farewell, and the
// workspace home the new farewell, the thanks that the file lacks, and an earlier
// draft of the greeting.
type apartFixture struct {
	*keptFixture
	recorded []change.Record
	pairs    func(ctx context.Context, doc, file []*model.Block) filehome.Pairs
}

// earlierDraft is what the workspace home has of the greeting. The file has a
// current translation of it, so no read shows this one.
const earlierDraft = "Grüezi"

const apartSource = `{"greeting": "Hello there", "farewell": "Goodbye now", "thanks": "Thank you"}` + "\n"

// apartFile is the German file: its layout and its unknown key stay with every
// change to the file.
const apartFile = `{
    "greeting": "Hallo",
    "farewell": "Tschau"
}
`

func newApartFixture(t *testing.T, opts filehome.Options, keeper func(filehome.Keeper) filehome.Keeper) *apartFixture {
	t.Helper()
	m := newMachine(t, t.TempDir())
	f := &apartFixture{keptFixture: &keptFixture{dir: t.TempDir(), m: m}}
	require.NoError(t, os.MkdirAll(filepath.Join(f.dir, "de"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "a.json"), []byte(apartSource), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "de", "a.json"), []byte(apartFile), 0o644))
	de := model.EditionKey{Locale: "de"}
	none, err := m.home.Edition(context.Background(), "a.json", de)
	require.NoError(t, err)
	_, err = m.home.Commit(context.Background(), filehome.KeptWrite{Doc: "a.json", Edition: de, Token: none.Token, Record: &change.Record{Actor: person, Origin: "apply"},
		Changes: []filehome.KeptChange{{Block: "greeting", Before: model.AbsentRevision, Edition: &model.Edition{Runs: []model.Run{model.TextR(earlierDraft)}}}}})
	require.NoError(t, err)
	f.serve(opts, m.home)
	f.draft(t, "a.json", map[string]string{"thanks": "Danke"})
	f.edit(t, map[string]string{"farewell": "Auf Wiedersehen"})
	require.Equal(t, apartFile, f.file(t))
	if keeper != nil {
		f.serve(opts, keeper(m.home))
	}
	f.recorded = nil
	return f
}

// serve makes f's change service, over the workspace home keeper.
func (f *apartFixture) serve(opts filehome.Options, keeper filehome.Keeper) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	home := filehome.New(apartLayout{keptLayout{root: f.dir, reg: reg, home: keeper}, map[string]bool{"farewell": true}, f.pairs}, opts)
	f.svc = change.NewService(filehome.Formats{Registry: reg}, change.OneHome(home), change.WithRecorder(f))
}

// Record implements change.Recorder.
func (f *apartFixture) Record(_ context.Context, r change.Record) (string, error) {
	f.recorded = append(f.recorded, r)
	return "recorded", nil
}

// file is the German file's content.
func (f *apartFixture) file(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, "de", "a.json"))
	require.NoError(t, err)
	return string(data)
}

// kept is the German that the workspace home has, by block.
func (f *apartFixture) kept(t *testing.T) map[string]string {
	t.Helper()
	k, err := f.m.home.Edition(context.Background(), "a.json", model.EditionKey{Locale: "de"})
	require.NoError(t, err)
	out := map[string]string{}
	for key, ed := range k.Blocks {
		out[key] = model.RunsText(ed.Runs)
	}
	return out
}

// shows is the German a read of the document has, by block.
func (f *apartFixture) shows(t *testing.T) map[string]string {
	t.Helper()
	page, err := f.svc.Read(context.Background(), change.ReadRequest{Doc: "a.json", Editions: []model.EditionKey{{Locale: "de"}}})
	require.NoError(t, err)
	out := map[string]string{}
	for _, b := range page.Blocks {
		if ed, ok := b.Editions["de"]; ok {
			out[b.Ref.Block] = ed.Text
		}
	}
	return out
}

// ops set the German of each block, over the revision a read has now.
func (f *apartFixture) ops(t *testing.T, texts map[string]string) []change.Op {
	t.Helper()
	page, err := f.svc.Read(context.Background(), change.ReadRequest{Doc: "a.json", Editions: []model.EditionKey{{Locale: "de"}}})
	require.NoError(t, err)
	var ops []change.Op
	for _, b := range page.Blocks {
		text, ok := texts[b.Ref.Block]
		if !ok {
			continue
		}
		rev := model.AbsentRevision
		if ed, held := b.Editions["de"]; held {
			rev = ed.Rev
		}
		at := b.Ref
		at.Edition = model.EditionKey{Locale: "de"}
		ops = append(ops, change.Op{Kind: change.KindSetContent, At: at, IfMatch: rev, Body: &change.SetContent{Text: &text}})
	}
	require.Len(t, ops, len(texts))
	return ops
}

func (f *apartFixture) send(t *testing.T, ops []change.Op) *change.Result {
	t.Helper()
	res, err := f.svc.Apply(context.Background(), change.Set{Ops: ops}, person)
	require.NoError(t, err)
	return res
}

func (f *apartFixture) edit(t *testing.T, texts map[string]string) *change.Result {
	t.Helper()
	res := f.send(t, f.ops(t, texts))
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	return res
}

// places are the documents of a result that hold the German edition, by home.
func places(res *change.Result) map[string]change.DocResult {
	out := map[string]change.DocResult{}
	for _, d := range res.Docs {
		if d.Edition == "de" {
			out[d.Home] = d
		}
	}
	return out
}

// A read shows each block's translation from the place that has it.
func TestApart_AReadShowsEachBlockFromItsPlace(t *testing.T) {
	f := newApartFixture(t, filehome.Options{}, nil)
	assert.Equal(t, map[string]string{"greeting": "Hallo", "farewell": "Auf Wiedersehen", "thanks": "Danke"}, f.shows(t))
	page, err := f.svc.Read(t.Context(), change.ReadRequest{Doc: "de/a.json"})
	require.NoError(t, err)
	assert.Equal(t, "file", page.Home)
}

// The file's translations are joined by guess where it has another number of
// blocks. What the workspace home has is keyed by the block, so it is no guess.
func TestApart_AWithheldTranslationIsNoGuess(t *testing.T) {
	f := newApartFixture(t, filehome.Options{}, nil)
	f.pairs = func(_ context.Context, _, file []*model.Block) filehome.Pairs {
		p := filehome.Pairs{}
		for i := range file {
			p.At, p.Guess = append(p.At, i), append(p.Guess, true)
		}
		return p
	}
	f.serve(filehome.Options{}, f.m.home)
	page, err := f.svc.Read(t.Context(), change.ReadRequest{Doc: "a.json", Editions: []model.EditionKey{{Locale: "de"}}})
	require.NoError(t, err)
	guessed := map[string]bool{}
	for _, b := range page.Blocks {
		guessed[b.Ref.Block] = b.Editions["de"].Guessed
	}
	assert.Equal(t, map[string]bool{"greeting": true, "farewell": false, "thanks": false}, guessed)
}

// One change set changes a block in each place. The file keeps its other bytes,
// and the outdated translation in it.
func TestApart_AChangeSetWritesToBothPlaces(t *testing.T) {
	f := newApartFixture(t, filehome.Options{}, nil)
	res := f.edit(t, map[string]string{"greeting": "Servus", "farewell": "Bis bald", "thanks": "Vielen Dank"})

	assert.Equal(t, "{\n    \"greeting\": \"Servus\",\n    \"farewell\": \"Tschau\"\n}\n", f.file(t))
	assert.Equal(t, map[string]string{"greeting": earlierDraft, "farewell": "Bis bald", "thanks": "Vielen Dank"}, f.kept(t))
	assert.Equal(t, map[string]string{"greeting": "Servus", "farewell": "Bis bald", "thanks": "Vielen Dank"}, f.shows(t))

	at := places(res)
	require.Len(t, at, 2)
	for home, d := range at {
		assert.True(t, d.Written, home)
		require.NotNil(t, d.After, home)
		assert.NotEqual(t, d.Before, *d.After, home)
	}
	assert.Contains(t, at, workhome.Name)
	require.Len(t, f.recorded, 1, "the workspace home records its own blocks")
	require.Len(t, f.recorded[0].Transitions, 1)
	assert.Equal(t, "greeting", f.recorded[0].Transitions[0].Ref.Block)
}

// A change to blocks of one place leaves the other as it was.
func TestApart_AChangeInOnePlaceLeavesTheOther(t *testing.T) {
	f := newApartFixture(t, filehome.Options{}, nil)
	before := f.kept(t)
	at := places(f.edit(t, map[string]string{"greeting": "Servus"}))
	assert.False(t, at[workhome.Name].Written)
	assert.Equal(t, before, f.kept(t))

	written := f.file(t)
	res := f.edit(t, map[string]string{"thanks": "Merci"})
	assert.True(t, places(res)[workhome.Name].Written)
	assert.Equal(t, written, f.file(t))
	assert.Len(t, f.recorded, 1, "the recorder gets the change to the file alone")

	res = f.send(t, f.ops(t, map[string]string{"greeting": "Servus", "thanks": "Merci"}))
	require.Equal(t, change.SetApplied, res.Status)
	for _, op := range res.Ops {
		assert.Equal(t, change.OpUnchanged, op.Status)
	}
}

// Another writer changes a block in either place between the stage and the
// commit. The change set applies to what is there now, and is refused as a whole
// where it would replace that writer's block.
func TestApart_AMovedHeadInEitherPlace(t *testing.T) {
	for _, moved := range []string{"greeting", "farewell"} {
		for _, same := range []bool{false, true} {
			t.Run(moved, func(t *testing.T) {
				var hook func()
				opts := filehome.Options{BeforeSettle: func(string) {
					if fn := hook; fn != nil {
						hook = nil
						fn()
					}
				}}
				f := newApartFixture(t, opts, nil)
				texts := map[string]string{"greeting": "Servus", "thanks": "Merci"}
				if moved == "farewell" {
					texts = map[string]string{"greeting": "Servus", "farewell": "Bis bald"}
				}
				if !same {
					delete(texts, moved)
				}
				if len(texts) == 1 {
					// A change in the other place, so the set needs both.
					texts[map[string]string{"greeting": "farewell", "farewell": "greeting"}[moved]] = "Grüß Gott"
				}
				ops, theirs := f.ops(t, texts), f.ops(t, map[string]string{moved: "Moin"})
				hook = func() { require.Equal(t, change.SetApplied, f.send(t, theirs).Status) }
				res := f.send(t, ops)

				shown := f.shows(t)
				if same {
					require.Equal(t, change.SetRefused, res.Status)
					assert.Equal(t, "Moin", shown[moved])
					for key, text := range texts {
						assert.NotEqual(t, text, shown[key], "nothing of the change set lands")
					}
					return
				}
				require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
				texts[moved] = "Moin"
				for key, text := range texts {
					assert.Equal(t, text, shown[key])
				}
			})
		}
	}
}

// The workspace home finds at its commit that its head has moved. Nothing lands,
// and the file is as it was.
func TestApart_ARefusedCommitLeavesTheFile(t *testing.T) {
	f := newApartFixture(t, filehome.Options{}, func(k filehome.Keeper) filehome.Keeper {
		return brokenKeeper{Keeper: k, fail: &change.Error{Code: change.CodeDocChanged, Message: "moved"}}
	})
	before := f.shows(t)
	res := f.send(t, f.ops(t, map[string]string{"greeting": "Servus", "thanks": "Merci"}))
	require.Equal(t, change.SetRefused, res.Status)
	assert.Equal(t, apartFile, f.file(t))
	assert.Equal(t, before, f.shows(t))
	assert.Empty(t, f.recorded)

	f = newApartFixture(t, filehome.Options{}, func(k filehome.Keeper) filehome.Keeper {
		return brokenKeeper{Keeper: k, fail: errors.New("the disk is gone")}
	})
	_, err := f.svc.Apply(t.Context(), change.Set{Ops: f.ops(t, map[string]string{"greeting": "Servus", "thanks": "Merci"})}, person)
	require.ErrorContains(t, err, "the disk is gone")
	assert.Equal(t, apartFile, f.file(t))
}

// The file cannot be written once the workspace home has its share. The result
// has each operation as it landed.
func TestApart_AFailedFileLeavesItsOperationsUnapplied(t *testing.T) {
	var target string
	f := newApartFixture(t, filehome.Options{}, func(k filehome.Keeper) filehome.Keeper {
		return brokenKeeper{Keeper: k, landed: func() {
			// A folder is in the place of the file.
			_ = os.Remove(target)
			_ = os.MkdirAll(filepath.Join(target, "x"), 0o755)
		}}
	})
	target = filepath.Join(f.dir, "de", "a.json")
	ops := f.ops(t, map[string]string{"greeting": "Servus", "thanks": "Merci"})
	res := f.send(t, ops)

	assert.Equal(t, change.SetPartial, res.Status)
	status := map[string]change.OpStatus{}
	for i, op := range res.Ops {
		status[ops[i].At.Block] = op.Status
	}
	assert.Equal(t, map[string]change.OpStatus{"greeting": change.OpNotApplied, "thanks": change.OpApplied}, status)
	at := places(res)
	assert.True(t, at[workhome.Name].Written)
	assert.Equal(t, "Merci", f.kept(t)["thanks"])
	assert.Empty(t, f.recorded, "nothing landed outside the workspace home")
}

// A translation is removed from the place a read shows it from.
func TestApart_ARemovalTakesTheTranslationFromItsPlace(t *testing.T) {
	f := newApartFixture(t, filehome.Options{}, nil)
	ops := f.ops(t, map[string]string{"greeting": "", "thanks": ""})
	for i := range ops {
		ops[i].Kind, ops[i].Body = change.KindRemoveEdition, &change.RemoveEdition{}
	}
	res := f.send(t, ops)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	assert.NotContains(t, f.kept(t), "thanks")
	assert.Equal(t, map[string]string{"greeting": earlierDraft, "farewell": "Auf Wiedersehen"}, f.shows(t), "the file no longer has a greeting")
	assert.NotContains(t, f.file(t), "greeting")
	assert.Contains(t, f.file(t), "Tschau")
}

// A block is added with its translation. The gate withholds it, so it is not in
// the file. A block that is removed leaves the file.
func TestApart_ANewBlockGoesToTheWorkspaceHome(t *testing.T) {
	f := newApartFixture(t, filehome.Options{}, nil)
	en, de := "Please", "Bitte"
	page, err := f.svc.Read(t.Context(), change.ReadRequest{Doc: "a.json", Blocks: []string{"farewell"}, Editions: []model.EditionKey{{Locale: "de"}}})
	require.NoError(t, err)
	revs := map[string]string{"en": page.Blocks[0].Rev, "de": page.Blocks[0].Editions["de"].Rev}
	res := f.send(t, []change.Op{
		{Kind: change.KindInsertBlock, At: change.Ref{Doc: "a.json"}, Body: &change.InsertBlock{Name: "please", After: "greeting",
			Editions: map[string]change.Content{"en": {Text: &en}, "de": {Text: &de}}}},
		{Kind: change.KindDeleteBlock, At: change.Ref{Doc: "a.json", Block: "farewell"}, Body: &change.DeleteBlock{IfMatch: revs}},
	})
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	assert.Equal(t, "{\n    \"greeting\": \"Hallo\"\n}\n", f.file(t))
	assert.Equal(t, map[string]string{"greeting": "Hallo", "please": "Bitte", "thanks": "Danke"}, f.shows(t))
}

// A write of the whole file from the document leaves the withheld translations
// out of it.
func TestApart_AFileWrittenFromTheDocumentLeavesTheWithheldOut(t *testing.T) {
	f := newApartFixture(t, filehome.Options{}, nil)
	f.serve(filehome.Options{Materialize: true}, f.m.home)
	f.edit(t, map[string]string{"greeting": "Servus", "thanks": "Merci"})
	assert.Equal(t, `{"greeting": "Servus", "farewell": "Tschau", "thanks": "Thank you"}`+"\n", f.file(t), "the original is in the place of a missing translation")
	assert.Equal(t, map[string]string{"greeting": "Servus", "farewell": "Auf Wiedersehen", "thanks": "Merci"}, f.shows(t))
}

// A reference to the file reaches a block that the file does not have yet.
func TestApart_AReferenceToTheFileReachesAWithheldBlock(t *testing.T) {
	f := newApartFixture(t, filehome.Options{}, nil)
	for _, key := range []string{"greeting", "thanks"} {
		page, err := f.svc.Read(t.Context(), change.ReadRequest{Doc: "de/a.json", Blocks: []string{key}})
		require.NoError(t, err)
		require.Len(t, page.Blocks, 1)
		text := "Neu"
		res := f.send(t, []change.Op{{Kind: change.KindSetContent, At: change.Ref{Doc: "de/a.json", Block: key}, IfMatch: page.Blocks[0].Rev,
			Body: &change.SetContent{Text: &text}}})
		require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
		assert.Equal(t, "Neu", f.shows(t)[key])
	}
	assert.NotContains(t, f.file(t), "thanks")
}

// A catalog has an entry for each block, and an empty one is no translation.
func TestApart_ACatalogWithAnEmptyEntry(t *testing.T) {
	f := newApartFixture(t, filehome.Options{}, nil)
	german := "msgid \"\"\nmsgstr \"\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n\"Language: de\\n\"\n\nmsgid \"Hello\"\nmsgstr \"Hallo\"\n\nmsgid \"Bye\"\nmsgstr \"\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "c.po"), []byte("msgid \"\"\nmsgstr \"\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n\"Language: en\\n\"\n\nmsgid \"Hello\"\nmsgstr \"\"\n\nmsgid \"Bye\"\nmsgstr \"\"\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "de", "c.po"), []byte(german), 0o644))
	de := model.EditionKey{Locale: "de"}
	page, err := f.svc.Read(t.Context(), change.ReadRequest{Doc: "c.po", Editions: []model.EditionKey{de}})
	require.NoError(t, err)
	require.Len(t, page.Blocks, 2)
	var ops []change.Op
	for i, text := range []string{"Servus", "Tschüss"} {
		at := page.Blocks[i].Ref
		at.Edition = de
		rev := model.AbsentRevision
		if ed, ok := page.Blocks[i].Editions["de"]; ok {
			rev = ed.Rev
		}
		ops = append(ops, change.Op{Kind: change.KindSetContent, At: at, IfMatch: rev, Body: &change.SetContent{Text: &text}})
	}
	require.Equal(t, change.SetApplied, f.send(t, ops).Status)
	data, err := os.ReadFile(filepath.Join(f.dir, "de", "c.po"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "msgstr \"Servus\"")
	assert.NotContains(t, string(data), "Tschüss")
	page, err = f.svc.Read(t.Context(), change.ReadRequest{Doc: "c.po", Editions: []model.EditionKey{de}})
	require.NoError(t, err)
	assert.Equal(t, "Tschüss", page.Blocks[1].Editions["de"].Text)
}

// The conformance suite of the change service passes for editions that have their
// first block in a file and the others in the workspace home.
func TestApart_Conformance(t *testing.T) {
	changetest.Run(t, func(t *testing.T) changetest.Env {
		var hook func(string)
		f := newApartFixture(t, filehome.Options{BeforeSettle: func(doc string) {
			if hook != nil {
				hook(doc)
			}
		}}, nil)
		require.NoError(t, os.WriteFile(filepath.Join(f.dir, "b.json"), []byte(`{"title": "Welcome"}`+"\n"), 0o644))
		f.draft(t, "b.json", map[string]string{"title": "Willkommen"})
		require.NoError(t, os.MkdirAll(filepath.Join(f.dir, "fr"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(f.dir, "fr", "a.json"), []byte(`{"greeting": "Bonjour"}`+"\n"), 0o644))
		return changetest.Env{
			SetBeforeSettle: func(fn func(string)) { hook = fn },
			Service:         f.svc,
			DocA:            "de/a.json",
			DocB:            "de/b.json",
			Translated:      "a.json",
			TranslationFile: "fr/a.json",
			Translations:    []changetest.Translation{{Doc: "b.json", File: "fr/b.json"}},
			Snapshot: func(t *testing.T, doc string) []byte {
				data, err := os.ReadFile(filepath.Join(f.dir, filepath.FromSlash(doc)))
				if !errors.Is(err, os.ErrNotExist) {
					require.NoError(t, err)
				}
				if locale, of, ok := strings.Cut(doc, "/"); ok {
					data = append(data, f.snapshotOf(t, of, model.EditionKey{Locale: model.LocaleID(locale)})...)
				}
				return data
			},
		}
	})
}
