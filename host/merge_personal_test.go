package host

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/devenvtest"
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

// TestMerge_AStoredDraftNeverReplacesAPersonsTranslation: a stored draft stays
// in the store after a person approved or wrote other wording. `kapi merge`
// leaves that wording in the file while it is of the present original, and
// writes the draft over everything else, as before.
func TestMerge_AStoredDraftNeverReplacesAPersonsTranslation(t *testing.T) {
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
		{"an agent wrote it", func(p *draftedFile) { p.writes(agent, "Le terminal") }, storedDraft, 0},
		{"a tool wrote it, a person approved it, and the draft was made again", func(p *draftedFile) {
			p.writes(change.Actor{Kind: change.ActorTool, Name: "translate"}, "Le terminal")
			p.decides("establish")
			p.draft("Terminal", "Le terminal maritime")
		}, "Le terminal", 1},
		{"a tool wrote it and the draft was made again", func(p *draftedFile) {
			p.writes(change.Actor{Kind: change.ActorTool, Name: "translate"}, "Le terminal")
			p.draft("Terminal", "Le terminal maritime")
		}, "Le terminal maritime", 0},
		{"the original changed after the approval", func(p *draftedFile) {
			p.decides("establish")
			p.source("Quay")
			p.draft("Quay", "Quai")
		}, "Quai", 0},
		{"the original changed after a person wrote it", func(p *draftedFile) {
			p.writes(changePerson, "Terminal du port")
			p.source("Quay")
			p.draft("Quay", "Quai")
		}, "Quai", 0},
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
					assert.NotContains(t, []string{storedDraft, "Le terminal maritime"}, e.VariantText("fr"), "the content memory gets no draft that the merge left out")
				}
			}
			// A second merge finds the same.
			again, second := p.merge()
			assert.Equal(t, tt.want, again)
			assert.Equal(t, tt.left, second.LeftAsWritten)
		})
	}
}

// The hand edit is on record after the merge read it, so it stays when the
// original changes back and forth, and a hand edit made beside an earlier
// original is replaced.
func TestMerge_AHandEditIsOfTheOriginalItWasSeenBeside(t *testing.T) {
	p := newDraftedFile(t)
	p.writes(change.Actor{Kind: change.ActorTool, Name: "translate"}, "Le terminal")
	p.file("Terminal du port")
	got, out := p.merge()
	require.Equal(t, "Terminal du port", got)
	require.Equal(t, 1, out.LeftAsWritten)

	p.source("Quay")
	p.draft("Quay", "Quai")
	got, out = p.merge()
	assert.Equal(t, "Quai", got)
	assert.Zero(t, out.LeftAsWritten)
}

// A person's wording for a held-back language is in the workspace home until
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

func TestMergeStoreOutput_TextsLeftAsWritten(t *testing.T) {
	text := func(left int) string {
		var out bytes.Buffer
		require.NoError(t, output.MergeStoreOutput{Written: 1, LeftAsWritten: left, FromProjectStore: true}.FormatText(&out))
		return out.String()
	}
	const head = "\nMerge complete. wrote=1 file(s) from the project store.\n"
	assert.Equal(t, head, text(0))
	assert.Equal(t, head+"  1 text left as it is: a person wrote or approved its translation, and the stored draft is different.\n", text(1))
	assert.Equal(t, head+"  2 texts left as they are: a person wrote or approved their translations, and the stored drafts are different.\n", text(2))
}
