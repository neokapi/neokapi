//go:build !js

package host

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/review"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/memory"
)

// versionProject is a project of a document whose texts a person translated
// under a voice, and a run then read.
func versionProject(t *testing.T, f followFormat, texts, want []string) *followProject {
	t.Helper()
	p := newTranslatedProject(t, f, texts, nil)
	p.bindVoice("technical-docs")
	for i, text := range texts {
		p.typeAs(blockReading(t, p.read(), text), want[i], change.Actor{Kind: change.ActorPerson, Name: "test"})
	}
	p.converge(recycleOnce)
	return p
}

// said is the previous version of each text in the review pane, as "source /
// translation", by the text it has now.
func (p *followProject) said() map[string]string {
	p.t.Helper()
	return p.saidBy(p.a)
}

// saidBy is said in the review pane that a opens.
func (p *followProject) saidBy(a *App) map[string]string {
	p.t.Helper()
	root := filepath.Dir(p.recipe)
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	units, err := p.a.UnitsFromProject(proj, root, "fr")
	require.NoError(p.t, err)
	i := slices.IndexFunc(units, func(u VerifyUnit) bool { return u.SourcePath == filepath.Join(root, filepath.FromSlash(p.source())) })
	require.GreaterOrEqual(p.t, i, 0)
	blocks, _, err := p.a.bilingualBlocks(p.t.Context(), units[i])
	require.NoError(p.t, err)
	out := map[string]string{}
	for _, b := range blocks {
		h := a.reviewHistory(p.t.Context(), &review.Point{}, ReviewContextRequest{
			Root: root, SourcePath: p.source(), Locale: "fr", SourceLang: "en", Blocks: blocks, Key: blockKey(b),
			Memory: p.a.ReviewMemory(p.t.Context(), root),
		}, b, "fr")
		if h.Prior != nil {
			out[b.SourceText()] = h.Prior.Source + " / " + h.Prior.Target
		}
	}
	return out
}

// told lists the previous versions a run gives the model, as "source /
// translation".
func told(sent string) []string {
	var out []string
	source := ""
	for line := range strings.SplitSeq(sent, "\n") {
		if s, ok := strings.CutPrefix(line, "previous source: "); ok {
			source = s
		} else if s, ok := strings.CutPrefix(line, "previous translation: "); ok {
			out = append(out, source+" / "+s)
		}
	}
	return out
}

// A changed text is reviewed, and drafted when a person asks for it, beside what
// it said before. A text added above it takes its name, and has no previous
// version of its own.
func TestATextHasItsOwnPreviousVersion(t *testing.T) {
	const changed = "Unload the heavy crates before noon."
	for _, f := range placeFormats {
		t.Run(f.ext, func(t *testing.T) {
			texts := []string{"Moor the boat.", "Unload the crates.", "Sign the list."}
			p := versionProject(t, f, texts, french(texts))
			p.writeSource("Wear a vest.", "Moor the boat.", changed, "Sign the list.")
			own := "Unload the crates. / Déchargez les caisses."
			assert.Equal(t, map[string]string{changed: own}, p.said(), "beside the outdated translation")

			sent := providerSaw(t)
			p.run()
			assert.Empty(t, told(sent()), "the run drafts the added text alone")
			p.asks(changed)
			assert.Equal(t, []string{own}, told(sent()))
			assert.Equal(t, map[string]string{changed: own}, p.said(), "beside the new draft")

			p.writeSource("Close the gate.", "Wear a vest.", "Moor the boat.", changed, "Sign the list.")
			assert.Equal(t, map[string]string{changed: own}, p.said(), "under another name")
		})
	}
}

// The review pane and context navigation open an App that nothing has loaded the
// formats of. Where they cannot be loaded, the answer is an error.
func TestAPreviousVersionNeedsNothingLoaded(t *testing.T) {
	const changed = "Unload the heavy crates before noon."
	texts := []string{"Moor the boat.", "Unload the crates."}
	p := versionProject(t, followFormats[0], texts, french(texts))
	p.writeSource("Moor the boat.", changed)
	fresh := func(a *App) *App { t.Cleanup(a.Shutdown); return a }
	assert.Equal(t, map[string]string{changed: "Unload the crates. / Déchargez les caisses."}, p.saidBy(fresh(&App{})))

	mem := p.a.ReviewMemory(t.Context(), filepath.Dir(p.recipe))
	versions, err := fresh(&App{}).newTextVersions(p.recipe, mem).inEveryLanguage(t.Context(), p.source(), p.texts()[1].key)
	require.NoError(t, err)
	assert.Len(t, versions, 1)
	_, err = fresh(&App{ToolReg: registry.NewToolRegistry()}).newTextVersions(p.recipe, mem).inEveryLanguage(t.Context(), p.source(), "p")
	assert.ErrorContains(t, err, "no format is registered")
}

// Two files of a project can hold a text under one key. Neither has the
// other's previous version.
func TestATextOfAnotherFileIsNoPreviousVersion(t *testing.T) {
	titled := followFormat{"json", func(p []string) string { return `{"title": "` + p[0] + `"}` + "\n" }}
	p := versionProject(t, titled, []string{"Moor the boat."}, []string{"Amarrez le bateau."})
	writePairingFile(t, p.recipe, "docs/quay.json", titled.write([]string{"Close the gate."}))

	sent := providerSaw(t)
	p.run()
	assert.Contains(t, sent(), "Close the gate.")
	assert.Empty(t, told(sent()))

	p.converge(recycleOnce)
	assert.Empty(t, p.said(), "the other file's title is newer in the content memory")
	p.writeSource("Moor the boat at six.")
	own := "Moor the boat. / Amarrez le bateau."
	assert.Equal(t, map[string]string{"Moor the boat at six.": own}, p.said())
	sent = providerSaw(t)
	p.asks("Moor the boat at six.")
	assert.Equal(t, []string{own}, told(sent()))
}

// The words of a previous version come from the content memory, which holds the
// codes they had.
func TestAPreviousVersionOfATextWithCodes(t *testing.T) {
	p := newTranslatedProject(t, followFormats[0], []string{"Read [the **list**](list.md) first."}, nil)
	p.bindVoice("technical-docs")
	text := p.read()[0]
	p.typeAs(text, strings.NewReplacer("Read", "Lisez", "the ", "la ", "list<", "liste<", "first", "d'abord").Replace(text.Text),
		change.Actor{Kind: change.ActorPerson, Name: "test"})
	p.converge(recycleOnce)
	p.writeSource("Read [the **long list**](list.md) first, and sign it.")
	own := "Read the list first. / Lisez la liste d'abord."
	assert.Equal(t, map[string]string{"Read the long list first, and sign it.": own}, p.said())
	sent := providerSaw(t)
	p.asks(p.read()[0].Text)
	assert.Equal(t, []string{own}, told(sent()))
	assert.Equal(t, map[string]string{"Read the long list first, and sign it.": own}, p.said())
}

// A translation a reviewer turned down is told as a rejected draft, never as
// what the text said before.
func TestARejectedTranslationIsNoPreviousVersion(t *testing.T) {
	texts := []string{"Moor the boat."}
	p := versionProject(t, followFormats[0], texts, french(texts))
	p.decide(p.texts()[0].key, ReviewDecisionRejected)
	assert.Empty(t, p.said())
	sent := providerSaw(t)
	p.run()
	assert.Empty(t, told(sent()))
	assert.Contains(t, sent(), "Amarrez le bateau.", "the draft is told what was turned down")
}

// A rejection from before records had a revision names no translation. The one
// it turned down is no previous version either, once another replaced it.
func TestATranslationRejectedWithoutANameIsNoPreviousVersion(t *testing.T) {
	texts := []string{harbor[0], harbor[1]}
	for _, reject := range []bool{false, true} {
		p := versionProject(t, followFormats[0], texts, french(texts))
		if reject {
			p.rejectUnnamed()
		}
		p.typeAs(blockReading(t, p.read(), harbor[1]), "Videz les caisses.", change.Actor{Kind: change.ActorPerson, Name: "test"})
		want := map[string]string{harbor[1]: harbor[1] + " / " + french(texts)[1]}
		if reject {
			want = map[string]string{}
		}
		assert.Equal(t, want, p.said())
	}
}

// Two texts had one translation, and both have changed. In a format that names
// a text by its place the record does not say which of the two sources is whose,
// so neither text shows one. A key says it.
func TestTextsThatHadOneTranslation(t *testing.T) {
	parallelProjects(t)
	const first, one, two = "Moor the boat.", "Close the gate.", "Shut the gate."
	keyed := followFormat{"json", func(p []string) string {
		keys := map[string]string{first: "moor", one: "close", two: "shut", "Wear a vest.": "vest"}
		var fields []string
		for _, text := range p {
			fields = append(fields, `"`+keys[strings.TrimSuffix(text, " Now.")]+`": "`+text+`"`)
		}
		return "{" + strings.Join(fields, ", ") + "}\n"
	}}
	for _, f := range []followFormat{followFormats[0], keyed} {
		for _, above := range [][]string{nil, {"Wear a vest."}} {
			t.Run(f.ext+strings.Join(above, ""), func(t *testing.T) {
				t.Parallel()
				p := versionProject(t, f, []string{first, one, two}, []string{"Amarrez le bateau.", "Fermez la porte.", "Fermez la porte."})
				want := map[string]string{}
				if f.ext == keyed.ext {
					want = map[string]string{one + " Now.": one + " / Fermez la porte.", two + " Now.": two + " / Fermez la porte."}
				}
				p.writeSource(append(above, first, one+" Now.", two+" Now.")...)
				assert.Equal(t, want, p.said())
				p.run()
				assert.Equal(t, want, p.said())
			})
		}
	}
}

// A text keeps its translation through a change of its source, and the next
// change finds both sources in the record of one text.
func TestAPreviousVersionThatWasMadeForTwoSources(t *testing.T) {
	person := change.Actor{Kind: change.ActorPerson, Name: "test"}
	p := versionProject(t, followFormats[0], []string{"Moor the boat."}, []string{"Amarrez le bateau."})
	p.writeSource("Moor the boat!")
	p.run()
	p.typeAs(p.read()[0], "Amarrez le bateau.", person)
	p.converge(recycleOnce)
	p.writeSource("Moor the boat at six.")
	assert.Contains(t, p.said()["Moor the boat at six."], " / Amarrez le bateau.")
}

// The navigation of a project lists the same versions.
func TestThePreviousVersionsShelfReadsTheRecord(t *testing.T) {
	texts := []string{"Moor the boat.", "Unload the crates."}
	p := versionProject(t, followFormats[0], texts, french(texts))
	p.writeSource("Wear a vest.", "Moor the boat.", "Unload the heavy crates.")
	p.run()

	cmd := NewEnvCommand(t.Context(), "context")
	AddProjectFlag(cmd)
	require.NoError(t, cmd.Flags().Set(projectFlagName, p.recipe))
	shelves := func(kind contextnav.Kind, id string) []contextnav.Shelf {
		ans, err := p.a.ContextNeighbours(t.Context(), cmd, contextnav.NeighboursRequest{Node: contextnav.Ref{Kind: kind, ID: id}})
		require.NoError(t, err)
		return ans.Shelves
	}
	versions := func(text string) []string {
		var out []string
		found := false
		for _, s := range shelves(contextnav.KindDocument, p.source()) {
			for _, block := range s.Items {
				if block.Ref.Kind != contextnav.KindBlock || !strings.Contains(block.Text, text) || found {
					continue
				}
				found = true
				for _, s := range shelves(contextnav.KindBlock, block.Ref.ID) {
					if s.Relation != "previous_versions" {
						continue
					}
					for _, it := range s.Items {
						out = append(out, it.Locale+": "+it.Text+" / "+it.Target)
					}
				}
			}
		}
		require.True(t, found, text)
		return out
	}
	assert.Equal(t, []string{"fr: Unload the crates. / Déchargez les caisses."}, versions("heavy crates"))
	assert.Empty(t, versions("vest"))
}

// countedMemory answers as the content memory does and counts what it returns.
type countedMemory struct {
	memory.ContentMemory
	says, of map[string][]memory.Entry
	returned int
}

func (m *countedMemory) FullScoreEntries(_ context.Context, runs []model.Run, _ model.LocaleID) ([]memory.Entry, error) {
	found := m.says[model.FlattenRuns(runs)]
	m.returned += len(found)
	return found, nil
}

func (m *countedMemory) Versions(_ context.Context, q memory.VersionQuery, _ string) ([]memory.Version, error) {
	var out []memory.Version
	for _, e := range m.of[q.Unit] {
		out = append(out, memory.Version{Entry: e})
	}
	m.returned += len(out)
	return out, nil
}

// A run asks for the previous version of every changed text, and a table can
// hold one translation in thousands of cells. Four times the cells may cost
// about four times as much: each write, each decision and each pair of the
// memory is looked at a few times however many texts ask.
func TestThePreviousVersionsOfATableGrowWithItsTexts(t *testing.T) {
	db, err := storage.OpenWith(filepath.Join(t.TempDir(), "context.db"), storage.ProjectOptions())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	hist, err := history.Open(db)
	require.NoError(t, err)

	cell := func(i int, source, french string) *model.Block {
		b := gradeBlock(source, "")
		b.Name = fmt.Sprintf("c%d", i)
		b.ID = b.Name
		b.SetTargetText("fr", french)
		return b
	}
	const na = "N/A"
	same := func(int) string { return na }
	cases := []struct {
		name string
		// byKey is a format that names each text by its key.
		byKey bool
		// source and french are what the cell i said before it changed, and
		// after is what it was translated as since, where it was.
		source, french, after func(i int) string
		// wants is how many previous versions a cell has.
		wants int
	}{
		{"keys, one translation of a source each", true, strconv.Itoa, same, nil, 1},
		{"keys, one translation of one source", true, same, same, nil, 1},
		{"keys, one translation, then another", true, strconv.Itoa, same, func(int) string { return "n.a." }, 2},
		{"places, one translation of one source", false, same, same, nil, 1},
		{"places, one translation of a source each", false, strconv.Itoa, same, nil, 0},
		{"places, a translation each", false, strconv.Itoa, strconv.Itoa, nil, 1},
	}
	for c, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			looked := func(n int) int {
				doc := fmt.Sprintf("d-%d-%d", c, n)
				mem := &countedMemory{says: map[string][]memory.Entry{}, of: map[string][]memory.Entry{}}
				var rows []history.Row
				blocks := make([]*model.Block, n)
				for i := range blocks {
					before := model.AbsentRevision
					write := func(op int, source, french string) {
						b := cell(i, source, french)
						read := state.ReadTarget(b, "fr", "")
						id := fmt.Sprintf("op-%d-%d-%d", c, n, op)
						rows = append(rows, history.Row{Op: id, Address: "a" + id, Doc: doc, Block: b.Name, Edition: "fr",
							Before: before, After: read.Revision, Basis: read.Basis, ContentHash: read.ContentHash, Actor: "tool", Origin: "apply"})
						before = read.Revision
						e := memory.Entry{ID: fmt.Sprintf("%d-%d", op, i), Unit: b.Name,
							Variants: map[model.LocaleID][]model.Run{"en": b.SourceRuns(), "fr": b.TargetRuns("fr")}}
						mem.says[french], mem.of[b.Name] = append(mem.says[french], e), append(mem.of[b.Name], e)
					}
					write(1, tt.source(i), tt.french(i))
					blocks[i] = cell(i, "changed "+strconv.Itoa(i), tt.french(i))
					if tt.after != nil {
						write(2, "since "+strconv.Itoa(i), tt.after(i))
						blocks[i].SetTargetText("fr", tt.after(i))
					}
				}
				require.NoError(t, hist.Put(t.Context(), rows))
				loop := (&App{}).newLoopWrites(t.Context(), t.TempDir())
				loop.once.Do(func() { loop.hist = hist })
				v := (&App{}).newTextVersions("", mem)
				d := newVersionedDocument(reviewedIndex{loop: loop, source: "en"}.document(doc, blocks, "fr"), tt.byKey)
				for _, b := range blocks {
					said := d.said(b)
					require.Len(t, said, tt.wants)
					for _, s := range said {
						_, ok, err := v.worded(t.Context(), d, b, s)
						require.NoError(t, err)
						require.True(t, ok)
					}
				}
				return d.looked + mem.returned
			}
			few, many := looked(500), looked(2000)
			t.Logf("500 cells: %d looked at; 2,000 cells: %d", few, many)
			assert.LessOrEqual(t, many, 5*few)
			assert.LessOrEqual(t, many, 12*2000)
		})
	}
}
