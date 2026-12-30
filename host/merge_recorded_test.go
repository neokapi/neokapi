package host

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/output"
)

// draftedFile is a project with two texts, "Terminal" and "Save", a French
// file and a stored draft of the first text that differs from the file.
type draftedFile struct {
	t      *testing.T
	a      *App
	recipe string
	dir    string
}

const (
	storedDraft  = "Borne"
	fileTerminal = "Terminal"
)

func newDraftedFile(t *testing.T) *draftedFile {
	t.Helper()
	devenvtest.DataRoot(t)
	a, recipe, dir := newProcessOnlyProject(t)
	// As in `kapi merge`: only the project names the language of the originals.
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.SourceLanguage = "en-GB"
	require.NoError(t, project.Save(recipe, proj))
	a.SourceLang = ""
	p := &draftedFile{t: t, a: a, recipe: recipe, dir: dir}
	p.source("Terminal")
	p.file(fileTerminal)
	p.draft("Terminal", storedDraft)
	return p
}

func (p *draftedFile) source(text string) {
	p.t.Helper()
	p.write("en.json", map[string]string{"terminal": text, "save": "Save"})
}

// file writes the French file as an editor does, outside kapi.
func (p *draftedFile) file(text string) {
	p.t.Helper()
	p.write("fr.json", map[string]string{"terminal": text, "save": "Enregistrer"})
}

func (p *draftedFile) write(name string, texts map[string]string) {
	p.t.Helper()
	data, err := json.Marshal(texts)
	require.NoError(p.t, err)
	require.NoError(p.t, os.WriteFile(filepath.Join(p.dir, "src", name), data, 0o644))
}

// draft stores a draft of the first text, made from source.
func (p *draftedFile) draft(source, text string) {
	p.t.Helper()
	b := readStampedBlocks(p.t, p.a, p.dir)["terminal"]
	require.NotNil(p.t, b)
	payload, err := json.Marshal(blockstore.TargetOverlay{Text: text, Status: string(model.TargetStatusDraft), Source: blockstore.SourceStamp(source)})
	require.NoError(p.t, err)
	db, err := p.a.ProjectDB(p.t.Context(), p.dir)
	require.NoError(p.t, err)
	sess, err := db.BlocksAutocommit().Begin(p.t.Context())
	require.NoError(p.t, err)
	require.NoError(p.t, sess.PutOverlay(blockstore.Overlay{
		Kind:      blockstore.TargetOverlayKind("fr"),
		BlockHash: blockstore.StoreKey(filepath.Join("src", "en.json"), b.ID, b.SourceText()),
		Payload:   payload,
	}))
	require.NoError(p.t, sess.Commit())
}

// as applies one operation to the French translation of the first text.
func (p *draftedFile) as(who change.Actor, op func(at change.Ref, rev, basis string) change.Op) {
	p.t.Helper()
	svc, err := p.a.ChangeService(p.t.Context(), ChangeServiceOptions{Project: p.recipe, Origin: "desktop"})
	require.NoError(p.t, err)
	page, err := svc.Read(p.t.Context(), change.ReadRequest{Doc: "src/en.json", Blocks: []string{"terminal"}, Editions: []model.EditionKey{{Locale: "fr"}}})
	require.NoError(p.t, err)
	require.Len(p.t, page.Blocks, 1)
	b := page.Blocks[0]
	require.NotEmpty(p.t, b.Editions)
	at := b.Ref
	at.Edition = model.EditionKey{Locale: "fr"}
	res, err := svc.Apply(p.t.Context(), change.Set{Ops: []change.Op{op(at, b.Editions["fr"].Rev, b.Rev)}}, who)
	require.NoError(p.t, err)
	require.Equal(p.t, change.SetApplied, res.Status, "%+v", res.Ops)
}

func (p *draftedFile) writes(who change.Actor, text string) {
	p.t.Helper()
	p.as(who, func(at change.Ref, rev, _ string) change.Op { return setTo(at, rev, text) })
}

func (p *draftedFile) decides(outcome change.Outcome) {
	p.t.Helper()
	p.as(changePerson, func(at change.Ref, rev, basis string) change.Op {
		return change.Op{Kind: change.KindDecide, At: at, IfMatch: rev, Basis: basis, Body: &change.Decide{Outcome: outcome}}
	})
}

// merge runs `kapi merge` and returns the first text in the French file and
// the report.
func (p *draftedFile) merge() (string, output.MergeStoreOutput) {
	p.t.Helper()
	cmd, stdout, stderr := mergeCommand(p.t, p.recipe)
	require.NoError(p.t, p.a.MergeFromProjectStore(cmd), stderr.String())
	var out output.MergeStoreOutput
	require.NoError(p.t, json.Unmarshal(stdout.Bytes(), &out), stdout.String())
	data, err := os.ReadFile(filepath.Join(p.dir, "src", "fr.json"))
	require.NoError(p.t, err)
	var got map[string]string
	require.NoError(p.t, json.Unmarshal(data, &got))
	require.Equal(p.t, "Enregistrer", got["save"], "a text with no stored draft stays as it is")
	return got["terminal"], out
}

// A stored draft stays in the store after a person or an agent approved or wrote
// other wording. `kapi merge` leaves an edit in the file, whichever original it
// was made for, and an approved wording for its own original. It writes the draft
// over everything else.
func TestMerge_AStoredDraftNeverReplacesAnEditOrAnApproval(t *testing.T) {
	agent := change.Actor{Kind: change.ActorAgent, Name: "helper"}
	tests := []struct {
		name string
		do   func(p *draftedFile)
		want string
		left int
	}{
		{"nobody decided and nothing is recorded", func(*draftedFile) {}, storedDraft, 0},
		{"a person approved the text that reads like its original", func(p *draftedFile) { p.decides("establish") }, fileTerminal, 1},
		{"a person rejected it", func(p *draftedFile) { p.decides("reject") }, storedDraft, 0},
		{"a person approved it and rejected it after", func(p *draftedFile) {
			p.decides("establish")
			p.decides("reject")
		}, storedDraft, 0},
		{"a person wrote it in kapi", func(p *draftedFile) { p.writes(changePerson, "Terminal du port") }, "Terminal du port", 1},
		{"a person wrote it in kapi and rejected it after", func(p *draftedFile) {
			p.writes(changePerson, "Terminal du port")
			p.decides("reject")
		}, storedDraft, 0},
		{"a person edited the file by hand, with an earlier change on record", func(p *draftedFile) {
			p.writes(change.Actor{Kind: change.ActorTool, Name: "translate"}, "Le terminal")
			p.file("Terminal du port")
		}, "Terminal du port", 1},
		{"a person edited the file by hand, with nothing on record", func(p *draftedFile) { p.file("Terminal du port") }, storedDraft, 0},
		{"a tool wrote it", func(p *draftedFile) {
			p.writes(change.Actor{Kind: change.ActorTool, Name: "translate"}, "Le terminal")
		}, storedDraft, 0},
		{"an agent wrote it", func(p *draftedFile) { p.writes(agent, "Le terminal") }, "Le terminal", 1},
		{"an agent wrote it and the original changed after", func(p *draftedFile) {
			p.writes(agent, "Le terminal")
			p.source("Quay")
			p.draft("Quay", "Quai")
		}, "Le terminal", 1},
		{"a person edited the file by hand and the original changed, and kapi read neither", func(p *draftedFile) {
			p.writes(change.Actor{Kind: change.ActorTool, Name: "translate"}, "Le terminal")
			p.file("Terminal du port")
			p.source("Quay")
			p.draft("Quay", "Quai")
		}, "Terminal du port", 1},
		{"an agent wrote it and a person rejected it", func(p *draftedFile) {
			p.writes(agent, "Le terminal")
			p.decides("reject")
		}, storedDraft, 0},
		{"a tool wrote it, a person approved it, and the draft was made again", func(p *draftedFile) {
			p.writes(change.Actor{Kind: change.ActorTool, Name: "translate"}, "Le terminal")
			p.decides("establish")
			p.draft("Terminal", "Le terminal maritime")
		}, "Le terminal", 1},
		{"a tool wrote it and the draft was made again", func(p *draftedFile) {
			p.writes(change.Actor{Kind: change.ActorTool, Name: "translate"}, "Le terminal")
			p.draft("Terminal", "Le terminal maritime")
		}, "Le terminal maritime", 0},
		{"a tool wrote it, a person approved it, and the original changed after", func(p *draftedFile) {
			p.writes(change.Actor{Kind: change.ActorTool, Name: "translate"}, "Le terminal")
			p.decides("establish")
			p.source("Quay")
			p.draft("Quay", "Quai")
		}, "Quai", 0},
		{"a person approved what no change on record left, and the original changed after", func(p *draftedFile) {
			p.decides("establish")
			p.source("Quay")
			p.draft("Quay", "Quai")
		}, fileTerminal, 1},
		{"a person wrote it and rejected it, and the original changed after", func(p *draftedFile) {
			p.writes(changePerson, "Terminal du port")
			p.decides("reject")
			p.source("Quay")
			p.draft("Quay", "Quai")
		}, "Quai", 0},
		{"the original changed after a person wrote it", func(p *draftedFile) {
			p.writes(changePerson, "Terminal du port")
			p.source("Quay")
			p.draft("Quay", "Quai")
		}, "Terminal du port", 1},
		{"the file has the stored draft and a person approved it", func(p *draftedFile) {
			p.writes(changePerson, storedDraft)
			p.decides("establish")
		}, storedDraft, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newDraftedFile(t)
			tt.do(p)
			got, out := p.merge()
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.left, out.LeftAsWritten)
			if tt.left > 0 {
				assert.Empty(t, out.Note, "the merge does not report that the file contains the stored draft")
			}
			if tt.left > 0 {
				for _, e := range memoryEntries(t, p.a, p.recipe) {
					assert.NotContains(t, []string{storedDraft, "Le terminal maritime", "Quai"}, e.VariantText("fr"), "the content memory gets no draft that the merge left out")
				}
			}
			// A second merge finds the same.
			again, second := p.merge()
			assert.Equal(t, tt.want, again)
			assert.Equal(t, tt.left, second.LeftAsWritten)
		})
	}
}

// The hand edit is on record after the merge read it. It stays when its original
// changes, also where the store has a draft of the new one.
func TestMerge_LeavesAHandEditOnceItsOriginalChanges(t *testing.T) {
	p := newDraftedFile(t)
	p.writes(change.Actor{Kind: change.ActorTool, Name: "translate"}, "Le terminal")
	p.file("Terminal du port")
	got, out := p.merge()
	require.Equal(t, "Terminal du port", got)
	require.Equal(t, 1, out.LeftAsWritten)

	p.source("Quay")
	p.draft("Quay", "Quai")
	for range 2 {
		got, out = p.merge()
		assert.Equal(t, "Terminal du port", got)
		assert.Equal(t, 1, out.LeftAsWritten)
	}
}

// An edit in a withheld language is in the workspace home until
// the first merge writes it. The draft it replaced is still in the store, and
// the second merge leaves the wording in the file.
func TestMerge_ASecondMergeLeavesTheWordingTheFirstOneDelivered(t *testing.T) {
	a, cmd, recipe, dir := parkedReviewProject(t)
	parkedReviewPass(t, a, cmd, recipe)
	svc, err := a.ChangeService(t.Context(), ChangeServiceOptions{Project: recipe, Origin: "desktop"})
	require.NoError(t, err)
	page, err := svc.Read(t.Context(), change.ReadRequest{Doc: "site/locales/nl.json", Blocks: []string{"cta"}})
	require.NoError(t, err)
	res, err := svc.Apply(t.Context(), change.Set{Ops: []change.Op{setTo(page.Blocks[0].Ref, page.Blocks[0].Rev, "Plan een oversteek")}}, changePerson)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)

	proj, err := project.Load(recipe)
	require.NoError(t, err)
	for range 2 {
		_, err := a.materializeFromProjectStore(t.Context(), os.Stderr, proj, recipe, []model.LocaleID{"nl"}, false)
		require.NoError(t, err)
		body, err := os.ReadFile(filepath.Join(dir, "site", "locales", "nl.json"))
		require.NoError(t, err)
		assert.Contains(t, string(body), "Plan een oversteek")
	}
}

func TestReplacedEditsLine(t *testing.T) {
	assert.Equal(t, "Replaced 1 translation that somebody made. "+
		"It was rejected, it failed a check, no record shows which original it belongs to, or an approved translation of the same text took its place.",
		output.ReplacedEditsLine(1))
	assert.Equal(t, "Replaced 3 translations that somebody made. "+
		"They were rejected, they failed a check, no record shows which originals they belong to, or an approved translation of the same text took their place.",
		output.ReplacedEditsLine(3))
}

func TestMergeStoreOutput_TextsLeftAsWritten(t *testing.T) {
	text := func(left int) string {
		var out bytes.Buffer
		require.NoError(t, output.MergeStoreOutput{Written: 1, LeftAsWritten: left, FromProjectStore: true}.FormatText(&out))
		return out.String()
	}
	const head = "\nMerge complete. wrote=1 file(s) from the project store.\n"
	assert.Equal(t, head, text(0))
	assert.Equal(t, head+"  1 block left as it is: its translation was edited or approved, and the stored draft is different.\n", text(1))
	assert.Equal(t, head+"  2 blocks left as they are: their translations were edited or approved, and the stored drafts are different.\n", text(2))
}

// editedLoop is a project with the texts "Fleet" and "Save" in one file, the
// built-in convergence flow, and a Norwegian file that a run wrote.
type editedLoop struct {
	t      *testing.T
	a      *App
	cmd    *EnvCommand
	recipe string
	dir    string
}

func newEditedLoop(t *testing.T) *editedLoop {
	t.Helper()
	p := newUntranslatedLoop(t)
	p.up()
	require.NotEqual(t, "Hele flåten", p.file()["fleet"])
	return p
}

// newUntranslatedLoop is the project of newEditedLoop before the first run. It
// has no Norwegian file.
func newUntranslatedLoop(t *testing.T) *editedLoop {
	t.Helper()
	a, cmd, recipe, dir := newLoopProject(t, map[string]string{"app.json": `{"fleet":"Fleet","save":"Save"}`})
	a.SourceLang = "" // the project sets it
	p := &editedLoop{t: t, a: a, cmd: cmd, recipe: recipe, dir: dir}
	p.project(func(proj *project.KapiProject) {
		proj.Defaults.Materialize = project.MaterializeOnConverge
		proj.Defaults.SourceLanguage = "en-GB"
		proj.Defaults.TargetLanguages = []model.LocaleID{"nb"}
		proj.Flows["translate"].Steps[1].Config["skip_matched"] = true
	})
	return p
}

func (p *editedLoop) project(change func(*project.KapiProject)) {
	p.t.Helper()
	proj, err := project.Load(p.recipe)
	require.NoError(p.t, err)
	change(proj)
	require.NoError(p.t, project.Save(p.recipe, proj))
}

func (p *editedLoop) up() ConvergeOutput {
	p.t.Helper()
	return converge(p.t, p.a, p.cmd, p.recipe)
}

func (p *editedLoop) target() string { return filepath.Join(p.dir, "out", "nb", "app.json") }

func (p *editedLoop) file() map[string]string { p.t.Helper(); return p.fileOf("app.json") }

func (p *editedLoop) fileOf(name string) map[string]string {
	p.t.Helper()
	data, err := os.ReadFile(filepath.Join(p.dir, "out", "nb", name))
	require.NoError(p.t, err)
	var texts map[string]string
	require.NoError(p.t, json.Unmarshal(data, &texts))
	return texts
}

func (p *editedLoop) source(fleet, save string) {
	p.t.Helper()
	data, err := json.Marshal(map[string]string{"fleet": fleet, "save": save})
	require.NoError(p.t, err)
	require.NoError(p.t, os.WriteFile(filepath.Join(p.dir, "src", "app.json"), data, 0o644))
}

// types puts wording into the Norwegian file as an editor does, outside kapi.
func (p *editedLoop) types(fleet string) {
	p.t.Helper()
	texts := p.file()
	texts["fleet"] = fleet
	data, err := json.Marshal(texts)
	require.NoError(p.t, err)
	require.NoError(p.t, os.WriteFile(p.target(), data, 0o644))
}

// applies writes the wording through the change service, as `kapi apply`, Kapi
// Desktop and the MCP tools do.
func (p *editedLoop) applies(who change.Actor, fleet string) {
	p.t.Helper()
	p.writes(p.t.Context(), "apply", who, fleet)
}

// pulls writes the wording as `kapi pull` does with a translation made on the
// server.
func (p *editedLoop) pulls(made model.Origin, fleet string) {
	p.t.Helper()
	at := change.Ref{Doc: "src/app.json", Block: "fleet", Edition: model.EditionKey{Locale: "nb"}}
	ctx := WithStatedOrigins(WithStatedBases(p.t.Context(), change.Set{}), []StatedOrigin{{At: at, Origin: made}})
	p.writes(ctx, history.OriginPull, change.Actor{Kind: change.ActorTool, Name: "pull"}, fleet)
}

func (p *editedLoop) writes(ctx context.Context, origin string, who change.Actor, fleet string) {
	p.t.Helper()
	svc, err := p.a.ChangeService(ctx, ChangeServiceOptions{Project: p.recipe, Origin: origin})
	require.NoError(p.t, err)
	page, err := svc.Read(ctx, change.ReadRequest{Doc: "src/app.json", Blocks: []string{"fleet"}, Editions: []model.EditionKey{{Locale: "nb"}}})
	require.NoError(p.t, err)
	require.Len(p.t, page.Blocks, 1)
	at := page.Blocks[0].Ref
	at.Edition = model.EditionKey{Locale: "nb"}
	res, err := svc.Apply(ctx, change.Set{Ops: []change.Op{setTo(at, page.Blocks[0].Editions["nb"].Rev, fleet)}}, who)
	require.NoError(p.t, err)
	require.Equal(p.t, change.SetApplied, res.Status, "%+v", res.Ops)
}

// A run stores each draft it makes. Wording that a person or an agent put in
// place of a draft stays in the file in every later run while its original is
// the same, whether a ship gate withholds the language or not. A run that finds
// nothing to do changes no file, and a run for another text of the file leaves
// the wording too.
func TestUp_LeavesAnEdit(t *testing.T) {
	parallelProjects(t)
	edits := []struct {
		name string
		do   func(p *editedLoop, text string)
	}{
		{"typed into the file", (*editedLoop).types},
		{"applied by a person", func(p *editedLoop, text string) { p.applies(changePerson, text) }},
		{"applied by an agent", func(p *editedLoop, text string) {
			p.applies(change.Actor{Kind: change.ActorAgent, Name: "helper"}, text)
		}},
		{"written by a person on the server", func(p *editedLoop, text string) { p.pulls(model.Origin{Kind: model.OriginHuman}, text) }},
		{"written by an agent on the server", func(p *editedLoop, text string) { p.pulls(model.Origin{Kind: model.OriginAgent}, text) }},
	}
	for _, edit := range edits {
		for _, withheld := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, withheld %t", edit.name, withheld), func(t *testing.T) {
				t.Parallel()
				p := newEditedLoop(t)
				if withheld {
					p.project(func(proj *project.KapiProject) { proj.ShipGate["established"] = gate.Threshold{Pct: 100} })
				}
				edit.do(p, "Hele flåten")
				written, err := os.ReadFile(p.target())
				require.NoError(t, err)
				for range 2 {
					out := p.up()
					again, err := os.ReadFile(p.target())
					require.NoError(t, err)
					require.Equal(t, string(written), string(again), "a run with nothing to do changes no file")
					assert.Zero(t, out.ReplacedEdits)
				}

				p.source("Fleet", "Save the plan")
				saved := p.file()["save"]
				out := p.up()
				assert.Equal(t, "Hele flåten", p.file()["fleet"], "another text of the file changed")
				assert.Equal(t, withheld, saved == p.file()["save"], "the changed text has its new draft once the language ships")
				assert.Zero(t, out.ReplacedEdits)

				cmd, _, stderr := mergeCommand(t, p.recipe)
				require.NoError(t, p.a.MergeFromProjectStore(cmd), stderr.String())
				assert.Equal(t, "Hele flåten", p.file()["fleet"], "after `kapi merge`")
				assert.NotEqual(t, saved, p.file()["save"])
			})
		}
	}
}

// A run drafts a rejected edit again. The report counts the edit that a draft
// replaced, in the command that writes the file: `kapi up` or, for a language that
// a ship gate withholds, `kapi merge`.
func TestUp_ReportsAnEditThatADraftReplaced(t *testing.T) {
	for _, withheld := range []bool{false, true} {
		t.Run(fmt.Sprintf("withheld %t", withheld), func(t *testing.T) {
			p := newEditedLoop(t)
			if withheld {
				p.project(func(proj *project.KapiProject) { proj.ShipGate["established"] = gate.Threshold{Pct: 100} })
			}
			p.applies(changePerson, "Hele flåten")
			p.up()
			p.decides(change.OutcomeReject)
			out := p.up()
			cmd, stdout, stderr := mergeCommand(t, p.recipe)
			require.NoError(t, p.a.MergeFromProjectStore(cmd), stderr.String())
			var merged output.MergeStoreOutput
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &merged), stdout.String())

			assert.NotEqual(t, "Hele flåten", p.file()["fleet"])
			assert.Equal(t, 1, out.ReplacedEdits+merged.ReplacedEdits)
			assert.Equal(t, withheld, merged.ReplacedEdits == 1)
			var text bytes.Buffer
			require.NoError(t, out.FormatText(&text))
			assert.Equal(t, !withheld, strings.Contains(text.String(), output.ReplacedEditsLine(1)), text.String())
		})
	}
}

// A correction is made for the original beside it, also an approved one. Another
// file can have the new original of the corrected text. Its translation is a
// draft of that original, and not the correction.
func TestUp_AnApprovedCorrectionIsForItsOriginalOnly(t *testing.T) {
	parallelProjects(t)
	const correction = "Hele flåten"
	for made, corrects := range corrections {
		for name, ship := range shipGates {
			t.Run(made+", "+name, func(t *testing.T) {
				t.Parallel()
				p := newEditedLoop(t)
				p.project(func(proj *project.KapiProject) { proj.ShipGate = ship })
				corrects(p, correction)
				p.source("Our fleet", "Save")
				p.up()

				p.adds("title.json", `{"fleet":"Our fleet"}`)
				for range 2 {
					p.up()
					p.merge()
					assert.Contains(t, p.fileOf("title.json")["fleet"], "Our", "the draft of the new original")
					assert.Equal(t, correction, p.file()["fleet"], "the draft for the other file does not replace it")
				}
			})
		}
	}
}

// A run learns pairs from the translated files, again after each change of a
// file. A correction that kapi read beside its original is no pair with a later
// one, whether somebody approved it or not.
func TestUp_LearnsNoCorrectionOfAnEarlierOriginal(t *testing.T) {
	parallelProjects(t)
	const correction = "Hele flåten"
	for name, ship := range map[string]gate.Gate{
		"no gate":          nil,
		"translated: 100":  {"translated": {Pct: 100}},
		"established: 100": {"established": {Pct: 100}},
	} {
		for _, approved := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, approved %t", name, approved), func(t *testing.T) {
				t.Parallel()
				p := newEditedLoop(t)
				p.project(func(proj *project.KapiProject) { proj.ShipGate = ship })
				p.types(correction)
				p.up()
				if approved {
					p.approves()
				}
				p.source("Our fleet", "Save")
				p.up()
				p.up()

				p.source("Our fleet", "Our fleet")
				p.up()
				p.merge()
				assert.Contains(t, p.file()["save"], "Our", "the other text has a draft of its original")
			})
		}
	}
}

// The present original can also have been there before the one that a correction
// was approved for, and the store then has a draft of it. The approval has the
// original that the correction is for, so the text is marked and the correction
// stays.
func TestMerge_LeavesACorrectionApprovedForAnotherOriginal(t *testing.T) {
	const correction = "Hele flåten"
	p := newEditedLoop(t)
	p.source("Our fleet", "Save")
	p.up()
	drafted := p.file()["fleet"]
	require.Contains(t, drafted, "Our")

	p.source("Fleet", "Save")
	original := p.original()
	p.types(correction)
	p.approvesWording(correction, original)
	p.source("Our fleet", "Save")
	p.stores("fleet", drafted)
	assert.Equal(t, 1, p.merge().LeftAsWritten)
	assert.Equal(t, correction, p.file()["fleet"])
	assert.Equal(t, marked("fleet"), p.stands())
}

// Somebody can put an earlier correction back after a requested draft of the new
// original took its place. The wording stays then as well.
func TestMerge_LeavesACorrectionThatSomebodyPutBack(t *testing.T) {
	const correction = "Hele flåten"
	p := newEditedLoop(t)
	p.types(correction)
	p.approvedEarlier()
	p.source("Our fleet", "Save")
	p.asks()
	p.merge()
	require.Contains(t, p.file()["fleet"], "Our")

	p.types(correction)
	assert.Equal(t, 1, p.merge().LeftAsWritten)
	p.up()
	assert.Equal(t, correction, p.file()["fleet"])
}

// A file can have copies of the originals where translations are missing. After a
// run translated them, `git checkout` can bring the copies back. Nobody edited
// those texts, so the next run or merge writes the translations again.
func TestUp_TranslatesACopyOfTheOriginalThatCameBack(t *testing.T) {
	const copies = `{"fleet":"Fleet","save":"Lagre"}`
	nothing := func(*editedLoop) {}
	tests := []struct {
		name   string
		before func(p *editedLoop) // after the first run
		after  func(p *editedLoop) // after the copies came back
	}{
		{"the original is the same", nothing, nothing},
		{"the original changed before", func(p *editedLoop) { p.source("Our fleet", "Save"); p.up() }, nothing},
		{"kapi read the file", nothing, func(p *editedLoop) {
			p.reads()
			require.True(p.t, p.onRecord("Fleet"))
		}},
		{"the original changed before and kapi read the file", func(p *editedLoop) { p.source("Our fleet", "Save"); p.up() }, func(p *editedLoop) {
			p.reads()
			require.True(p.t, p.onRecord("Fleet"))
		}},
	}
	for _, tt := range tests {
		for _, command := range []string{"up", "merge"} {
			t.Run(tt.name+"/"+command, func(t *testing.T) {
				p := newUntranslatedLoop(t)
				p.puts(copies)
				p.up()
				tt.before(p)
				want := p.file()
				require.NotEqual(t, "Fleet", want["fleet"])
				require.Equal(t, "Lagre", want["save"])

				for range 2 {
					p.puts(copies)
					tt.after(p)
					if command == "up" {
						p.up()
					} else {
						assert.Zero(t, p.merge().LeftAsWritten)
					}
					assert.Equal(t, want, p.file())
				}
			})
		}
	}
}

// A translation can have the words of its original. Such an edit stays where the
// draft it corrects was made for a missing text, or where somebody wrote it in
// kapi or approved it.
func TestUp_LeavesAnEditWithTheWordsOfTheOriginal(t *testing.T) {
	const copies = `{"fleet":"Fleet","save":"Lagre"}`
	agent := change.Actor{Kind: change.ActorAgent, Name: "helper"}
	tests := []struct {
		name  string
		first string // the Norwegian file before the first run
		edit  func(p *editedLoop)
	}{
		{"typed into the file, where a text was missing", `{"save":"Lagre"}`, func(p *editedLoop) { p.types("Fleet") }},
		{"typed into the file, where a text was missing, and kapi read it", `{"save":"Lagre"}`, func(p *editedLoop) {
			p.types("Fleet")
			p.reads()
			require.True(p.t, p.onRecord("Fleet"))
		}},
		{"an agent wrote it in kapi, where a copy was", copies, func(p *editedLoop) { p.applies(agent, "Fleet") }},
		{"a person approved it, where a copy was", copies, func(p *editedLoop) { p.types("Fleet"); p.approves() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newUntranslatedLoop(t)
			p.puts(tt.first)
			p.up()
			require.NotEqual(t, "Fleet", p.file()["fleet"])

			tt.edit(p)
			p.up()
			assert.Equal(t, "Fleet", p.file()["fleet"])
			p.merge()
			assert.Equal(t, "Fleet", p.file()["fleet"])
		})
	}
}

// Somebody can correct a translation in its file and change the original before
// kapi reads either. Nothing on record shows which came first, and the correction
// stays where the store has a draft of the new original.
func TestMerge_LeavesACorrectionWhoseOriginalChangedBeforeKapiReadIt(t *testing.T) {
	const correction = "Hele flåten"
	p := newEditedLoop(t)
	p.types(correction)
	p.source("Our fleet", "Save")
	p.stores("fleet", "Vår flåte")
	for range 2 {
		merged := p.merge()
		assert.Equal(t, correction, p.file()["fleet"])
		assert.Zero(t, merged.ReplacedEdits)
		assert.Equal(t, 1, merged.LeftAsWritten)
		p.up()
		assert.Equal(t, correction, p.file()["fleet"])
	}
}

// The same holds for a file that names its texts by their place. A run drafted the
// new original and a ship gate withheld the draft, when somebody corrected the
// file.
func TestMerge_LeavesACorrectionOfAParagraphWhoseOriginalChangedBefore(t *testing.T) {
	const correction = "Betal i kassen."
	p := newUntranslatedLoop(t)
	p.project(func(proj *project.KapiProject) {
		proj.Collections = append(proj.Collections, project.Collection{Name: "docs", Path: "docs/*.md", Target: "out/{lang}/{path}.md"})
	})
	source, target := filepath.Join(p.dir, "docs", "guide.md"), filepath.Join(p.dir, "out", "nb", "guide.md")
	writes := func(path string, paragraphs ...string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(strings.Join(paragraphs, "\n\n")+"\n"), 0o644))
	}
	translated := func() []string {
		t.Helper()
		data, err := os.ReadFile(target)
		require.NoError(t, err)
		return strings.Split(strings.TrimSpace(string(data)), "\n\n")
	}
	writes(source, "# Harbor", "Pay at the desk.", "Leave the key.")
	p.up()
	p.project(func(proj *project.KapiProject) { proj.ShipGate = shipGates["established: 100"] })
	writes(source, "# Harbor", "Pay at the gate.", "Leave the key here.")
	p.up()
	was := translated()
	writes(target, was[0], correction, was[2])

	for range 2 {
		assert.Zero(t, p.merge().ReplacedEdits)
		now := translated()
		require.Len(t, now, 3)
		assert.Equal(t, correction, now[1])
		assert.Contains(t, now[2], "here", "the draft of the other text is in the file")
		p.up()
	}
}

// Two files can have the same original with a different edit in each, and the
// content memory has one answer for it. A run that writes both files again
// leaves each edit in its own file.
func TestUp_LeavesTheEditOfEachFile(t *testing.T) {
	a, cmd, recipe, dir := newLoopProject(t, map[string]string{
		"menu.json":  `{"fleet":"Fleet","save":"Save"}`,
		"title.json": `{"fleet":"Fleet","save":"Save"}`,
	})
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.TargetLanguages = []model.LocaleID{"nb"}
	proj.Flows["translate"].Steps[1].Config["skip_matched"] = true
	require.NoError(t, project.Save(recipe, proj))
	converge(t, a, cmd, recipe)

	edits := map[string]string{"menu.json": "Hele flåten", "title.json": "Flåten vår"}
	for name, text := range edits {
		target := filepath.Join(dir, "out", "nb", name)
		data, err := os.ReadFile(target)
		require.NoError(t, err)
		var texts map[string]string
		require.NoError(t, json.Unmarshal(data, &texts))
		texts["fleet"] = text
		data, err = json.Marshal(texts)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(target, data, 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "src", name), []byte(`{"fleet":"Fleet","save":"Save the plan"}`), 0o644))
	}
	for range 2 {
		out := converge(t, a, cmd, recipe)
		assert.Zero(t, out.ReplacedEdits)
		for name, text := range edits {
			data, err := os.ReadFile(filepath.Join(dir, "out", "nb", name))
			require.NoError(t, err)
			assert.Contains(t, string(data), text, name)
			assert.Contains(t, string(data), "plan", "%s has a draft of the changed text", name)
		}
	}
}

// Two texts can have the same original, and a run can write the words of an edit
// into the other one, from the content memory. The edit is still an edit.
func TestMerge_LeavesAnEditThatARunCopiedIntoAnEqualText(t *testing.T) {
	const edit = "Hele flåten"
	p := newEditedLoop(t)
	p.source("Fleet", "Fleet")
	p.up()
	drafted := p.file()["fleet"]
	p.project(func(proj *project.KapiProject) { proj.ShipGate["established"] = gate.Threshold{Pct: 100} })
	p.types(edit)
	p.up()
	p.merge()
	require.Equal(t, map[string]string{"fleet": edit, "save": edit}, p.file(), "the run copied the edit")

	// A later run stores a draft again that differs from the edit.
	p.stores("fleet", drafted)
	assert.Equal(t, 1, p.merge().LeftAsWritten)
	assert.Equal(t, edit, p.file()["fleet"])
}

// stores puts a draft of a text into the block store.
func (p *editedLoop) stores(name, text string) {
	p.t.Helper()
	db, err := p.a.ProjectDB(p.t.Context(), p.dir)
	require.NoError(p.t, err)
	sess, err := db.BlocksAutocommit().Begin(p.t.Context())
	require.NoError(p.t, err)
	defer sess.Close()
	svc, err := p.a.ChangeService(p.t.Context(), ChangeServiceOptions{Project: p.recipe})
	require.NoError(p.t, err)
	_, err = svc.ReadEach(p.t.Context(), change.ReadRequest{Doc: "src/app.json", Blocks: []string{name}}, func(b *model.Block, _ change.BlockRead) error {
		payload, err := json.Marshal(blockstore.TargetOverlay{Text: text, Status: string(model.TargetStatusDraft), Source: blockstore.SourceStamp(b.SourceText())})
		if err != nil {
			return err
		}
		return sess.PutOverlay(blockstore.Overlay{Kind: blockstore.TargetOverlayKind("nb"),
			BlockHash: blockstore.StoreKey(filepath.Join("src", "app.json"), b.ID, b.SourceText()), Payload: payload})
	})
	require.NoError(p.t, err)
	require.NoError(p.t, sess.Commit())
}

// A person can ask for a new draft of a text that somebody edited. The request
// is about the wording that is there, so the draft takes its place, also when a
// ship gate withholds the language and `kapi merge` writes it. Wording that
// somebody writes or approves after the request stays.
func TestMerge_ARequestedDraftReplacesWhatItWasAskedFor(t *testing.T) {
	parallelProjects(t)
	const edit = "Hele flåten"
	runs := func(p *editedLoop) {
		p.up()
		p.up()
	}
	for name, tc := range map[string]struct {
		before func(p *editedLoop)
		then   func(p *editedLoop)
		want   string // empty: the new draft
		stored bool   // a run stored the wording of the file, so the merge has no other draft
	}{
		"nothing happens after the request": {then: func(*editedLoop) {}},
		"approved before the request":       {before: (*editedLoop).approvedEarlier, then: func(*editedLoop) {}},
		"approved again after the request": {before: (*editedLoop).approvedEarlier, then: func(p *editedLoop) {
			p.types("Flåten vår")
			p.approves()
			p.types(edit)
			p.approves()
		}, want: edit},
		"edited again after the request":                     {then: func(p *editedLoop) { p.types("Flåten vår") }, want: "Flåten vår"},
		"approved after the request":                         {then: (*editedLoop).approves, want: edit},
		"two runs after the request":                         {then: runs},
		"approved before the request, and two runs after it": {before: (*editedLoop).approvedEarlier, then: runs},
		"edited again after a run": {then: func(p *editedLoop) {
			p.up()
			p.types("Flåten vår")
			p.up()
		}, want: "Flåten vår", stored: true},
		"approved after a run": {then: func(p *editedLoop) {
			p.up()
			p.approves()
			p.up()
		}, want: edit},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newEditedLoop(t)
			p.project(func(proj *project.KapiProject) { proj.ShipGate["established"] = gate.Threshold{Pct: 100} })
			p.types(edit)
			p.up()
			if tc.before != nil {
				tc.before(p)
			}
			// The request is a command of its own, so it starts with no language set.
			p.a.SourceLang = ""
			res, err := p.a.Redraft(t.Context(), p.recipe, RedraftRequest{Decision: "decision:src/app.json|fleet|nb"})
			require.NoError(t, err)
			require.NotEqual(t, edit, res.Target)
			require.Equal(t, edit, p.file()["fleet"], "the language is withheld")

			tc.then(p)
			left := p.merge()
			assert.Zero(t, left.ReplacedEdits, "somebody asked for it")
			if tc.want != "" {
				assert.Equal(t, tc.want, p.file()["fleet"])
				assert.Equal(t, !tc.stored, left.LeftAsWritten == 1, "%d", left.LeftAsWritten)
			} else {
				assert.Equal(t, res.Target, p.file()["fleet"])
				assert.Zero(t, left.LeftAsWritten)
			}

			p.types(edit)
			assert.Equal(t, 1, p.merge().LeftAsWritten)
			assert.Equal(t, edit, p.file()["fleet"], "the merge answered the request, so wording put back later stays")
		})
	}
}

// A request is for the original it was made beside. When the original changes
// before the merge, the correction stays and waits for a person, who can ask
// again.
func TestMerge_ARequestEndsWhenTheOriginalChanges(t *testing.T) {
	p := newEditedLoop(t)
	p.project(func(proj *project.KapiProject) { proj.ShipGate["established"] = gate.Threshold{Pct: 100} })
	p.types("Hele flåten")
	p.up()
	p.a.SourceLang = "" // the request is a command of its own
	res, err := p.a.Redraft(t.Context(), p.recipe, RedraftRequest{Decision: "decision:src/app.json|fleet|nb"})
	require.NoError(t, err)

	p.source("Our ships", "Save")
	p.up()
	p.merge()
	require.NotEqual(t, "Hele flåten", res.Target)
	assert.Equal(t, "Hele flåten", p.file()["fleet"])
	assert.Equal(t, marked("fleet"), p.stands())

	p.asks()
	p.merge()
	assert.Contains(t, p.file()["fleet"], "ships")
}

// puts replaces the Norwegian file outside kapi, as `git checkout` does.
func (p *editedLoop) puts(texts string) {
	p.t.Helper()
	require.NoError(p.t, os.MkdirAll(filepath.Dir(p.target()), 0o755))
	require.NoError(p.t, os.WriteFile(p.target(), []byte(texts), 0o644))
}

// reads reads the translation through the change service, as `kapi inspect` and
// Kapi Desktop do. A change made outside kapi is then on record.
func (p *editedLoop) reads() {
	p.t.Helper()
	svc, err := p.a.ChangeService(p.t.Context(), ChangeServiceOptions{Project: p.recipe})
	require.NoError(p.t, err)
	_, err = svc.Read(p.t.Context(), change.ReadRequest{Doc: "src/app.json", Editions: []model.EditionKey{{Locale: "nb"}}})
	require.NoError(p.t, err)
}

// merge runs `kapi merge` and returns its report.
func (p *editedLoop) merge() output.MergeStoreOutput {
	p.t.Helper()
	cmd, stdout, stderr := mergeCommand(p.t, p.recipe)
	require.NoError(p.t, p.a.MergeFromProjectStore(cmd), stderr.String())
	var out output.MergeStoreOutput
	require.NoError(p.t, json.Unmarshal(stdout.Bytes(), &out), stdout.String())
	return out
}

// approves records a person's approval of the wording the file has.
func (p *editedLoop) approves() { p.t.Helper(); p.decides(change.OutcomeEstablish) }

// decides records a person's decision on the wording the file has.
func (p *editedLoop) decides(outcome change.Outcome) {
	p.t.Helper()
	svc, err := p.a.ChangeService(p.t.Context(), ChangeServiceOptions{Project: p.recipe, Origin: "desktop"})
	require.NoError(p.t, err)
	page, err := svc.Read(p.t.Context(), change.ReadRequest{Doc: "src/app.json", Blocks: []string{"fleet"}, Editions: []model.EditionKey{{Locale: "nb"}}})
	require.NoError(p.t, err)
	require.Len(p.t, page.Blocks, 1)
	ref := page.Blocks[0].Ref
	ref.Edition = model.EditionKey{Locale: "nb"}
	res, err := svc.Apply(p.t.Context(), change.Set{Ops: []change.Op{{Kind: change.KindDecide, At: ref,
		IfMatch: page.Blocks[0].Editions["nb"].Rev, Basis: page.Blocks[0].Rev, Body: &change.Decide{Outcome: outcome}}}}, changePerson)
	require.NoError(p.t, err)
	require.Equal(p.t, change.SetApplied, res.Status, "%+v", res.Ops)
}

// original is the revision of the English text, read without its translation.
func (p *editedLoop) original() string {
	p.t.Helper()
	svc, err := p.a.ChangeService(p.t.Context(), ChangeServiceOptions{Project: p.recipe})
	require.NoError(p.t, err)
	page, err := svc.Read(p.t.Context(), change.ReadRequest{Doc: "src/app.json", Blocks: []string{"fleet"}})
	require.NoError(p.t, err)
	require.Len(p.t, page.Blocks, 1)
	return page.Blocks[0].Rev
}

// revisionOf is the revision of a Norwegian wording.
func (p *editedLoop) revisionOf(text string) string {
	return model.RunsRevision(model.EditionKey{Locale: "nb"}, []model.Run{{Text: &model.TextRun{Text: text}}})
}

// approvesWording records a person's approval of a wording for an original
// without a read of the translation, as `kapi apply` does with a change set that
// somebody prepared.
func (p *editedLoop) approvesWording(text, original string) {
	p.t.Helper()
	svc, err := p.a.ChangeService(p.t.Context(), ChangeServiceOptions{Project: p.recipe, Origin: "apply"})
	require.NoError(p.t, err)
	res, err := svc.Apply(p.t.Context(), change.Set{Ops: []change.Op{{Kind: change.KindDecide,
		At:      change.Ref{Doc: "src/app.json", Block: "fleet", Edition: model.EditionKey{Locale: "nb"}},
		IfMatch: p.revisionOf(text), Basis: original, Body: &change.Decide{Outcome: change.OutcomeEstablish}}}}, changePerson)
	require.NoError(p.t, err)
	require.Equal(p.t, change.SetApplied, res.Status, "%+v", res.Ops)
}

// onRecord reports whether the history has a change that left the wording.
func (p *editedLoop) onRecord(text string) bool {
	p.t.Helper()
	loop := p.a.newLoopWrites(p.t.Context(), p.dir)
	doc := p.a.documentIndexOrEmpty(p.t.Context(), p.dir).Key("src/app.json")
	require.True(p.t, loop.changed(doc, "nb"))
	_, recorded := loop.edited(doc, "nb", "fleet", p.revisionOf(text))
	return recorded
}

// adds puts another source file into the project.
func (p *editedLoop) adds(name, texts string) {
	p.t.Helper()
	require.NoError(p.t, os.WriteFile(filepath.Join(p.dir, "src", name), []byte(texts), 0o644))
}

// approvedEarlier is approves, an hour ago. A record has its time in whole
// seconds, so two approvals of one test have the same time otherwise.
func (p *editedLoop) approvedEarlier() {
	p.t.Helper()
	p.approves()
	db, err := p.a.ProjectDB(p.t.Context(), p.dir)
	require.NoError(p.t, err)
	all, err := db.Work().All(p.t.Context())
	require.NoError(p.t, err)
	require.Len(p.t, all, 1)
	all[0].Decision.At = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	require.NoError(p.t, db.Work().Put(p.t.Context(), all[0]))
}
