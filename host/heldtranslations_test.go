package host

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// officeFile is a zipped file of the given parts, each a name and its content.
func officeFile(parts ...string) string {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := 0; i < len(parts); i += 2 {
		w, err := zw.Create(parts[i])
		if err == nil {
			_, err = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>` + parts[i+1]))
		}
		if err != nil {
			panic(err)
		}
	}
	if err := zw.Close(); err != nil {
		panic(err)
	}
	return buf.String()
}

const (
	ooxmlTypes = `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/`
	ooxmlRels  = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/`
	ooxmlMain  = `application/vnd.openxmlformats-officedocument.`
)

// placeFormats are formats that name a text by its place, Office files with
// them.
var placeFormats = append(slices.Clone(followFormats),
	followFormat{"docx", func(p []string) string {
		return officeFile(
			"[Content_Types].xml", ooxmlTypes+`word/document.xml" ContentType="`+ooxmlMain+`wordprocessingml.document.main+xml"/></Types>`,
			"_rels/.rels", ooxmlRels+`officeDocument" Target="word/document.xml"/></Relationships>`,
			"word/document.xml", `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>`+
				strings.Join(p, `</w:t></w:r></w:p><w:p><w:r><w:t>`)+`</w:t></w:r></w:p></w:body></w:document>`)
	}},
	followFormat{"pptx", func(p []string) string {
		return officeFile(
			"[Content_Types].xml", ooxmlTypes+`ppt/presentation.xml" ContentType="`+ooxmlMain+`presentationml.presentation.main+xml"/>`+
				`<Override PartName="/ppt/slides/slide1.xml" ContentType="`+ooxmlMain+`presentationml.slide+xml"/></Types>`,
			"_rels/.rels", ooxmlRels+`officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
			"ppt/presentation.xml", `<p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:sldIdLst><p:sldId id="256" r:id="rId1"/></p:sldIdLst></p:presentation>`,
			"ppt/_rels/presentation.xml.rels", ooxmlRels+`slide" Target="slides/slide1.xml"/></Relationships>`,
			"ppt/slides/slide1.xml", `<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:bodyPr/><a:p><a:r><a:t>`+
				strings.Join(p, `</a:t></a:r></a:p><a:p><a:r><a:t>`)+`</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`)
	}},
)

// read is the French of the document as the change service shows it, which is
// what an agent and Kapi Desktop edit.
func (p *followProject) read() []change.BlockRead {
	p.t.Helper()
	page, err := changeService(p.t, p.a, p.recipe).Read(p.t.Context(),
		change.ReadRequest{Doc: p.source(), Editions: []model.EditionKey{model.Variant("fr")}})
	require.NoError(p.t, err)
	return page.Blocks
}

// blockReading is the block of a read that holds a source text.
func blockReading(t *testing.T, blocks []change.BlockRead, text string) change.BlockRead {
	t.Helper()
	i := slices.IndexFunc(blocks, func(b change.BlockRead) bool { return b.Text == text })
	require.GreaterOrEqual(t, i, 0, text)
	return blocks[i]
}

// send changes the French beside b, as whoever read b sends it.
func (p *followProject) send(b change.BlockRead, text string) change.OpResult {
	p.t.Helper()
	at := b.Ref
	at.Edition = model.Variant("fr")
	op := change.Op{Kind: change.KindSetContent, At: at, IfMatch: model.AbsentRevision, Body: &change.SetContent{Text: &text}}
	if ed, ok := b.Editions["fr"]; ok {
		op.IfMatch = ed.Rev
	}
	res, err := changeService(p.t, p.a, p.recipe).Apply(p.t.Context(), change.Set{Ops: []change.Op{op}},
		change.Actor{Kind: change.ActorAgent, Name: "test"})
	require.NoError(p.t, err)
	require.Len(p.t, res.Ops, 1)
	return res.Ops[0]
}

// held is the translated file as its reader gives it, text by text.
func (p *followProject) held() []string {
	p.t.Helper()
	path := filepath.Join(filepath.Dir(p.recipe), filepath.FromSlash(p.target()))
	blocks, err := p.a.ReadBlocksForCheck(p.t.Context(), path, "", nil, "fr")
	require.NoError(p.t, err)
	var out []string
	for _, b := range blocks {
		if b.Translatable {
			out = append(out, b.SourceText())
		}
	}
	return out
}

func (p *followProject) targetBytes() string {
	p.t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(p.recipe), filepath.FromSlash(p.target())))
	require.NoError(p.t, err)
	return string(data)
}

// A person and an agent see each translation beside its own text after a
// paragraph was added above it, and a change to one leaves every other alone.
func TestAnEditStaysWithItsText(t *testing.T) {
	parallelProjects(t)
	for _, f := range placeFormats {
		t.Run(f.ext, func(t *testing.T) {
			t.Parallel()
			p := newTranslatedProject(t, f, harbor, french(harbor))
			before := blockReading(t, p.read(), "Unload the crates.")
			p.writeSource(append([]string{"Wear a vest."}, harbor...)...)

			// What was read before names a text that has another key now.
			stale := p.send(before, "Déchargez toutes les caisses.")
			require.Equal(t, change.OpRefused, stale.Status)
			assert.Equal(t, change.CodeStale, stale.Error.Code)
			assert.Equal(t, french(harbor), p.held())
			// The refusal names the block the text is in now. It offers no other
			// text to send the change over.
			now := blockReading(t, p.read(), "Unload the crates.")
			require.NotEqual(t, before.Ref.Block, now.Ref.Block)
			assert.Contains(t, stale.Error.Message, now.Ref.Block+" has the block you read as "+before.Ref.Block)
			assert.Nil(t, stale.Current)

			// Sent again from a fresh read, it reaches the text it is about.
			got := p.send(blockReading(t, p.read(), "Unload the crates."), "Déchargez toutes les caisses.")
			require.Equal(t, change.OpApplied, got.Status, "%+v", got.Error)
			want := french(harbor)
			want[1] = "Déchargez toutes les caisses."
			assert.Equal(t, want, p.held(), "the file keeps its shape, and one text changes")

			// The new paragraph has no place in the file, which is written from
			// the source again with every translation at its text.
			vest := blockReading(t, p.read(), "Wear a vest.")
			assert.NotContains(t, vest.Editions, "fr")
			got = p.send(vest, "Portez un gilet.")
			require.Equal(t, change.OpApplied, got.Status, "%+v", got.Error)
			assert.Equal(t, append([]string{"Portez un gilet."}, want...), p.held())
			for i, x := range p.texts() {
				assert.Equal(t, append([]string{"Portez un gilet."}, want...)[i], x.target, x.source)
			}
		})
	}
}

// Nothing says which text a translation belongs to in a file kapi has no record
// of, when the document has more texts than the file. A change to one is refused
// until a person approved the pairs that are right.
func TestAnEditOfAGuessedPairIsRefused(t *testing.T) {
	for _, f := range placeFormats {
		t.Run(f.ext, func(t *testing.T) {
			p := newUnrecordedProject(t, f)
			before := p.targetBytes()
			for _, text := range []string{"Wear a vest.", "Moor the boat."} {
				b := blockReading(t, p.read(), text)
				got := p.send(b, "Portez un gilet.")
				require.Equal(t, change.OpRefused, got.Status, text)
				assert.Contains(t, got.Error.Message, p.target())
				assert.Contains(t, got.Error.Message, "kapi up")
				assert.Contains(t, got.Error.Message, "Review")
			}
			assert.Equal(t, before, p.targetBytes())
		})
	}
}

// newUnrecordedProject is a project of three texts whose translated file, made
// without kapi, lacks the first.
func newUnrecordedProject(t *testing.T, f followFormat) *followProject {
	t.Helper()
	t.Setenv("KAPI_NO_PROJECT", "1")
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	texts := harbor[:2]
	a, recipe := changeProject(t, project.ContentItem{Path: "docs/*." + f.ext, Target: "i18n/{lang}/*." + f.ext},
		map[string]string{
			"docs/harbor." + f.ext:    f.write(append([]string{"Wear a vest."}, texts...)),
			"i18n/fr/harbor." + f.ext: f.write(french(texts)),
		},
		func(p *project.KapiProject) { p.Defaults.TargetLanguages = []model.LocaleID{"fr"} })
	t.Cleanup(a.Shutdown)
	return &followProject{t: t, a: a, recipe: recipe, f: f}
}

// The same holds for the document's own text, and for a decision.
func TestAChangeFromAnOldReadNamesWhereTheTextIs(t *testing.T) {
	p := newTranslatedProject(t, followFormats[0], harbor, french(harbor))
	before := blockReading(t, p.read(), "Unload the crates.")
	p.writeSource(append([]string{"Wear a vest."}, harbor...)...)
	text, fr := "Unload every crate.", before.Ref
	fr.Edition = model.Variant("fr")
	for _, op := range []change.Op{
		{Kind: change.KindSetContent, At: before.Ref, IfMatch: before.Rev, Body: &change.SetContent{Text: &text}},
		{Kind: change.KindDecide, At: fr, IfMatch: before.Editions["fr"].Rev, Body: &change.Decide{Outcome: change.OutcomeEstablish}},
	} {
		res, err := changeService(t, p.a, p.recipe).Apply(t.Context(), change.Set{Ops: []change.Op{op}}, change.Actor{Kind: change.ActorPerson, Name: "test"})
		require.NoError(t, err)
		require.Equal(t, change.OpRefused, res.Ops[0].Status, op.Kind)
		assert.Equal(t, change.CodeStale, res.Ops[0].Error.Code)
		assert.Contains(t, res.Ops[0].Error.Message, "p#3 has the block you read as p#2")
		assert.Nil(t, res.Ops[0].Current)
	}
}

// A text that stands in many blocks is named a few times.
func TestAChangeFromAnOldReadNamesAFewBlocks(t *testing.T) {
	yes := slices.Repeat([]string{"Yes."}, 6)
	p := newTranslatedProject(t, followFormats[0], append([]string{"Is the gate closed?"}, yes...), nil)
	first := blockReading(t, p.read(), "Yes.")
	p.writeSource(append([]string{"Wear a vest.", "Is the gate closed?"}, yes...)...)
	text := "No."
	res, err := changeService(t, p.a, p.recipe).Apply(t.Context(), change.Set{Ops: []change.Op{
		{Kind: change.KindSetContent, At: first.Ref, IfMatch: first.Rev, Body: &change.SetContent{Text: &text}},
	}}, change.Actor{Kind: change.ActorPerson, Name: "test"})
	require.NoError(t, err)
	require.Equal(t, change.CodeStale, res.Ops[0].Error.Code)
	assert.Contains(t, res.Ops[0].Error.Message, "p#3 or p#4 or p#5 or another has the block you read as p#2")
}

// A text somebody else changed in place is shown as it stands, and so is one
// under a key of its own, where another key can hold the same words.
func TestAChangeFromAnOldReadShowsTheTextThatChanged(t *testing.T) {
	refused := func(p *followProject, b change.BlockRead) *change.Current {
		text := "Unload every crate."
		res, err := changeService(t, p.a, p.recipe).Apply(t.Context(), change.Set{Ops: []change.Op{
			{Kind: change.KindSetContent, At: b.Ref, IfMatch: b.Rev, Body: &change.SetContent{Text: &text}},
		}}, change.Actor{Kind: change.ActorPerson, Name: "test"})
		require.NoError(t, err)
		require.Equal(t, change.CodeStale, res.Ops[0].Error.Code)
		require.NotNil(t, res.Ops[0].Current)
		return res.Ops[0].Current
	}
	p := newTranslatedProject(t, followFormats[0], harbor, french(harbor))
	before := blockReading(t, p.read(), "Unload the crates.")
	p.writeSource("Moor the boat.", "Unload the boat.", "Sign the list.")
	assert.Equal(t, "Unload the boat.", refused(p, before).Text)

	// Two texts have the same translation, and somebody else changed one. The
	// basis of the edit says that its block still has the text it was made for.
	p = newTranslatedProject(t, followFormats[0], harbor[:3], []string{"Voilà.", "Voilà.", "Signez la liste."})
	twin := blockReading(t, p.read(), "Unload the crates.")
	require.Equal(t, change.OpApplied, p.send(twin, "Déchargez les caisses.").Status)
	at, text := twin.Ref, "Déchargez tout."
	at.Edition = model.Variant("fr")
	res, err := changeService(t, p.a, p.recipe).Apply(t.Context(), change.Set{Ops: []change.Op{
		{Kind: change.KindSetContent, At: at, IfMatch: twin.Editions["fr"].Rev, Basis: twin.Rev, Body: &change.SetContent{Text: &text}},
	}}, change.Actor{Kind: change.ActorPerson, Name: "test"})
	require.NoError(t, err)
	require.Equal(t, change.CodeStale, res.Ops[0].Error.Code)
	require.NotNil(t, res.Ops[0].Current)
	assert.Equal(t, "Déchargez les caisses.", res.Ops[0].Current.Text)

	keyed := followFormat{"json", func(texts []string) string {
		return `{"moor": "` + texts[0] + `", "unload": "` + texts[1] + `"}` + "\n"
	}}
	p = newTranslatedProject(t, keyed, harbor[:2], french(harbor[:2]))
	before = blockReading(t, p.read(), "Unload the crates.")
	p.writeSource("Unload the crates.", "Unload the boat.")
	assert.Equal(t, "Unload the boat.", refused(p, before).Text)
}

// A read of a document whose texts took other names records no edit made outside
// kapi, and still says which translation is out of date.
func TestAMovedTranslationIsNoOutsideEdit(t *testing.T) {
	p := newTranslatedProject(t, followFormats[0], harbor, french(harbor))
	p.writeSource("Wear a vest.", "Moor the boat.", "Unload the heavy crates.", "Sign the list.", "Close the gate.", "Close the gate.")
	root := filepath.Dir(p.recipe)
	hist := p.a.existingProjectDB(t.Context(), root).History()
	_, scope := p.ledger()
	for range 2 {
		stale := map[string]bool{}
		for _, b := range p.read() {
			stale[b.Text] = b.Editions["fr"].Stale
		}
		assert.Equal(t, map[string]bool{"Wear a vest.": false, "Moor the boat.": false, "Unload the heavy crates.": true,
			"Sign the list.": false, "Close the gate.": false}, stale)
		assert.Equal(t, 1, p.standing().Stale)
	}
	rows, err := hist.Document(t.Context(), scope)
	require.NoError(t, err)
	for _, r := range rows {
		assert.False(t, r.Origin == history.OriginObserved && r.Edition == "fr", "%s: %s", r.Block, r.After)
	}
}

// A translation somebody removes in an editor is still recorded as an edit made
// outside kapi, and so is one they change.
func TestAnOutsideEditOfATranslationIsRecorded(t *testing.T) {
	p := newTranslatedProject(t, followFormats[3], harbor[:3], french(harbor[:3]))
	writePairingFile(t, p.recipe, p.target(), p.f.write([]string{"Amarrez le bateau.", "Déchargez tout."}))
	p.read()
	_, scope := p.ledger()
	rows, err := p.a.existingProjectDB(t.Context(), filepath.Dir(p.recipe)).History().Document(t.Context(), scope)
	require.NoError(t, err)
	var observed []string
	for _, r := range rows {
		if r.Origin == history.OriginObserved && r.Edition == "fr" {
			observed = append(observed, r.Block)
		}
	}
	assert.Len(t, observed, 2)
}

// passes are the runs that make no translation of a text the content memory
// does not answer.
var passes = []struct {
	name string
	run  func(p *followProject)
}{
	{"kapi up --recycle-only", func(p *followProject) { p.converge(ConvergeOptions{MaxPasses: 1, noChecks: true, recycleOnly: true}) }},
	{"source below translate_after", func(p *followProject) {
		proj, err := project.Load(p.recipe)
		require.NoError(p.t, err)
		proj.Defaults.TranslateAfter = string(model.TargetStatusEstablished)
		require.NoError(p.t, project.Save(p.recipe, proj))
		p.run()
	}},
	{"Kapi Desktop recycles", func(p *followProject) {
		res, err := p.a.RecycleExactMatches(p.t.Context(), p.recipe, "", RecycleOptions{})
		require.NoError(p.t, err)
		require.Positive(p.t, res.Blocks)
	}},
}

// converge runs the project's flow and returns the outcome.
func (p *followProject) converge(opts ConvergeOptions) ConvergeOutput {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	cmd := NewEnvCommand(p.t.Context(), "up")
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	AddProjectFlag(cmd)
	require.NoError(p.t, cmd.Flags().Set(projectFlagName, p.recipe))
	var out ConvergeOutput
	opts.capture = &out
	require.NoError(p.t, p.a.RunDefaultFlowConverge(cmd, proj, p.recipe, opts))
	return out
}

// A run that makes no new translation of a text leaves the one the file holds,
// and an outdated translation stays outdated and a rejected one rejected.
func TestARunKeepsWhatItDoesNotTranslate(t *testing.T) {
	parallelProjects(t)
	for _, f := range placeFormats {
		for _, pass := range passes {
			t.Run(f.ext+"/"+pass.name, func(t *testing.T) {
				t.Parallel()
				texts := harbor[:4]
				fr := french(texts)
				p := newTranslatedProject(t, f, texts, fr)
				p.decide(p.texts()[0].key, ReviewDecisionApproved)
				p.decide(p.texts()[1].key, ReviewDecisionRejected)
				p.decide(p.texts()[3].key, ReviewDecisionApproved)
				// The content memory learns the approved ones.
				p.converge(ConvergeOptions{MaxPasses: 1, noChecks: true, recycleOnly: true})
				require.Equal(t, fr, p.held())

				p.writeSource("Wear a vest.", texts[0], texts[1], "Sign the whole list.", texts[3], texts[0])
				pass.run(p)

				held := p.held()
				require.Len(t, held, 6)
				assert.Equal(t, fr, held[1:5], "every translation is still there")
				got := p.standing()
				assert.Equal(t, 1, got.Stale)
				assert.Equal(t, 1, got.RejectedAwaitingDraft)
				assert.GreaterOrEqual(t, got.AtLeast[string(model.TargetStatusEstablished)], 2)
				assert.Empty(t, got.UnpairedFiles)

				// Another run changes nothing.
				before := p.targetBytes()
				p.converge(ConvergeOptions{MaxPasses: 1, noChecks: true, recycleOnly: true})
				assert.Equal(t, before, p.targetBytes())
				assert.Equal(t, 1, p.standing().Stale)
			})
		}
	}
}

// A run that cannot translate leaves a file alone when nothing says which text
// each of its translations belongs to. The run and kapi status name the file
// and the way out in the same words.
func TestARunLeavesAGuessedFileAlone(t *testing.T) {
	for _, f := range placeFormats {
		t.Run(f.ext, func(t *testing.T) {
			p := newUnrecordedProject(t, f)
			before := p.targetBytes()
			out := p.converge(ConvergeOptions{MaxPasses: 1, noChecks: true, recycleOnly: true})
			assert.Equal(t, before, p.targetBytes())
			require.Len(t, out.Locales, 1)
			assert.Equal(t, []string{p.target()}, out.Locales[0].UnpairedFiles)
			assert.Equal(t, []string{p.target()}, p.standing().UnpairedFiles)

			var said strings.Builder
			writeUnpairedFiles(&said, out.Locales[0].UnpairedFiles)
			for _, words := range []string{p.target(), "kapi up", "Review"} {
				assert.Contains(t, said.String(), words)
			}
		})
	}
}

// Approving the translations that are right settles which text each belongs to.
func TestApprovalsSettleAGuessedFile(t *testing.T) {
	p := newUnrecordedProject(t, followFormats[0])
	writePairingFile(t, p.recipe, p.target(), p.f.write([]string{"Portez un gilet.", "Amarrez le bateau."}))
	for _, x := range p.texts() {
		if x.target != "" {
			p.decide(x.key, ReviewDecisionApproved)
		}
	}
	assert.Empty(t, p.standing().UnpairedFiles)
	p.converge(ConvergeOptions{MaxPasses: 1, noChecks: true, recycleOnly: true})
	assert.Equal(t, []string{"Portez un gilet.", "Amarrez le bateau.", "Unload the crates."}, p.held())
}

// A file a translator returned with some of its entries filled in. The entries
// left out keep the translation of their own text. Where kapi cannot tell which
// that is, the merge writes nothing unless every entry is filled in.
func TestAMergeKeepsTheEntriesLeftOut(t *testing.T) {
	merge := func(p *followProject, fill map[string]string) (mergeStats, error) {
		proj, err := project.Load(p.recipe)
		require.NoError(t, err)
		layout, err := project.LayoutFor(p.recipe)
		require.NoError(t, err)
		svc := changeService(t, p.a, p.recipe)
		revs, err := interchangeRevisions(t.Context(), svc, p.source(), "fr")
		require.NoError(t, err)
		rf := &returnedFile{input: "return.xliff", doc: p.source(), locale: "fr"}
		_, err = svc.ReadEach(t.Context(), change.ReadRequest{Doc: p.source()}, func(b *model.Block, r change.BlockRead) error {
			if text, ok := fill[r.Text]; ok {
				rf.blocks = append(rf.blocks, returnedUnit(b.ID, text, revs[b.ID]))
			}
			return nil
		})
		require.NoError(t, err)
		stats, _, err := p.a.mergeReturned(t.Context(), mergeTask{layout: layout, ctx: project.NewProjectContext(proj, p.recipe),
			project: proj, recipe: p.recipe, policy: project.ConflictPolicyTranslatorWins, input: rf.input}, rf)
		return stats, err
	}
	vest := map[string]string{"Wear a vest.": "Portez un gilet."}
	for _, f := range placeFormats {
		t.Run(f.ext, func(t *testing.T) {
			p := newTranslatedProject(t, f, harbor[:2], french(harbor[:2]))
			p.writeSource("Wear a vest.", harbor[0], harbor[1])
			stats, err := merge(p, vest)
			require.NoError(t, err)
			assert.Equal(t, 1, stats.Applied)
			assert.Equal(t, append([]string{"Portez un gilet."}, french(harbor[:2])...), p.held())

			p = newUnrecordedProject(t, f)
			before := p.targetBytes()
			_, err = merge(p, vest)
			require.ErrorContains(t, err, p.target())
			assert.Equal(t, before, p.targetBytes())
			_, err = merge(p, map[string]string{"Wear a vest.": "Portez un gilet.", harbor[0]: "Amarrez le bateau.", harbor[1]: "Déchargez tout."})
			require.NoError(t, err)
			assert.Equal(t, []string{"Portez un gilet.", "Amarrez le bateau.", "Déchargez tout."}, p.held())
		})
	}
}
