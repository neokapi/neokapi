package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// A ship gate that withholds a language whose file exists (#5678). The file
// lacks a translation, or has one of an earlier original, and the draft for it
// is in the workspace home. These tests follow such a draft from the run that
// makes it, through status and the review list, to the delivery.

const withheldFile = "site/locales/nl.json"

// withheldFileProject is parkedReviewProject with Dutch alone, delivered when
// established percent of the blocks are approved.
func withheldFileProject(t *testing.T, established int) (*App, *EnvCommand, string, string) {
	t.Helper()
	a, cmd, recipe, dir := parkedReviewProject(t)
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.TargetLanguages = []model.LocaleID{"nl"}
	proj.ShipGate = gate.Gate{"translated": {Pct: 100}, "established": {Pct: established}}
	proj.Flows["translate"].Steps = []flow.FlowStep{
		{Tool: "recycle", Config: map[string]any{"fill_target": true}},
		{Tool: "translate", Config: map[string]any{"provider": "demo", "skip_matched": true}},
	}
	require.NoError(t, project.Save(recipe, proj))
	return a, cmd, recipe, dir
}

// deliveredProject is withheldFileProject after every Dutch translation was
// approved and delivered to its file.
func deliveredProject(t *testing.T) (*App, *EnvCommand, string, string) {
	t.Helper()
	a, cmd, recipe, dir := withheldFileProject(t, 100)
	parkedReviewPass(t, a, cmd, recipe)
	approveDutch(t, a, cmd, recipe, parkedQueueKeys(t, a, recipe, "nl")...)
	out, _ := parkedReviewPass(t, a, cmd, recipe)
	require.True(t, parkedLocaleResult(t, out, "nl").Shippable)
	require.Empty(t, keptDrafts(t, a, dir, "nl"))
	return a, cmd, recipe, dir
}

func approveDutch(t *testing.T, a *App, cmd *EnvCommand, recipe string, keys ...string) {
	t.Helper()
	for _, key := range keys {
		changed, err := decideUnit(cmd.Context(), a, recipe,
			ReviewUnitRef{File: filepath.FromSlash(withheldFile), Key: key, Locale: "nl"}, ReviewDecisionApproved, "")
		require.NoError(t, err)
		require.True(t, changed, "the approval of %s is recorded", key)
	}
}

// editOriginal replaces old in the English document.
func editOriginal(t *testing.T, dir, old, now string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(parkedSource))
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(body), old)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(body), old, now, 1)), 0o644))
}

// dutchTexts reads the Dutch translations through the change service, by block.
func dutchTexts(t *testing.T, a *App, recipe string) map[string]string {
	t.Helper()
	key := model.EditionKey{Locale: "nl"}
	out := map[string]string{}
	_, err := changeService(t, a, recipe).ReadEach(context.Background(), change.ReadRequest{Doc: parkedSource, Editions: []model.EditionKey{key}},
		func(b *model.Block, _ change.BlockRead) error {
			if ed, ok := b.Edition(key); ok {
				out[change.BlockKey(b)] = model.RunsText(ed.Runs)
			}
			return nil
		})
	require.NoError(t, err)
	return out
}

func dutchFile(t *testing.T, dir string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(withheldFile)))
	require.NoError(t, err)
	return string(body)
}

// TestWithheld_ANewBlockIsReviewedBeforeItsFileHasIt is case A: the file is
// complete and approved, and the original gains a block.
func TestWithheld_ANewBlockIsReviewedBeforeItsFileHasIt(t *testing.T) {
	a, cmd, recipe, dir := deliveredProject(t)
	before := dutchFile(t, dir)
	editOriginal(t, dir, `"footer":`, `"note": "Tide tables are estimates",
  "footer":`)

	out, events := parkedReviewPass(t, a, cmd, recipe)
	assert.Equal(t, 1, parkedProviderCalls(events, "nl"))
	assert.False(t, parkedLocaleResult(t, out, "nl").Shippable)
	assert.Equal(t, before, dutchFile(t, dir), "the gate withholds the new translation")

	kept := keptTexts(t, a, dir, "nl")
	require.Len(t, kept, 1, "the workspace home has the block that the file lacks, and no other")
	require.NotEmpty(t, kept["note"])

	cov := parkedCoverage(t, a, cmd, recipe, dir, "nl")
	assert.Equal(t, 100, cov.Pct["translated"])
	assert.Equal(t, 80, cov.Pct["established"])
	assert.Equal(t, "review", shipBlockingLabel(cov))
	assert.Equal(t, []string{"note"}, parkedQueueKeys(t, a, recipe, "nl"))
	assert.Equal(t, kept["note"], dutchTexts(t, a, recipe)["note"])

	_, events = parkedReviewPass(t, a, cmd, recipe)
	assert.Zero(t, parkedProviderCalls(events, "nl"), "the draft is made once")
	assert.Equal(t, kept, keptTexts(t, a, dir, "nl"))

	approveDutch(t, a, cmd, recipe, "note")
	out, events = parkedReviewPass(t, a, cmd, recipe)
	assert.Zero(t, parkedProviderCalls(events, "nl"))
	assert.True(t, parkedLocaleResult(t, out, "nl").Shippable)
	assert.Contains(t, dutchFile(t, dir), kept["note"])
	assert.Empty(t, keptDrafts(t, a, dir, "nl"), "the delivery releases it")
	assert.Empty(t, parkedQueueKeys(t, a, recipe, "nl"))
}

// TestWithheld_AnOutdatedBlockIsReviewedWithItsNewTranslation is case B: the
// original of a translation in the file changes.
func TestWithheld_AnOutdatedBlockIsReviewedWithItsNewTranslation(t *testing.T) {
	a, cmd, recipe, dir := deliveredProject(t)
	was := dutchTexts(t, a, recipe)["footer"]
	before := dutchFile(t, dir)
	editOriginal(t, dir, "every six minutes", "every ten minutes")

	parkedReviewPass(t, a, cmd, recipe)
	assert.Equal(t, before, dutchFile(t, dir))
	kept := keptTexts(t, a, dir, "nl")
	require.Len(t, kept, 1)
	require.Contains(t, kept["footer"], "ten")
	require.NotEqual(t, was, kept["footer"])

	cov := parkedCoverage(t, a, cmd, recipe, dir, "nl")
	assert.Equal(t, 100, cov.Pct["translated"])
	assert.Equal(t, 75, cov.Pct["established"])
	assert.Equal(t, "review", shipBlockingLabel(cov))

	q, err := a.ReviewQueue(context.Background(), recipe, "en", ReviewQueueOptions{Languages: []string{"nl"}})
	require.NoError(t, err)
	require.Len(t, q.Pending, 1)
	assert.Equal(t, "footer", q.Pending[0].Key)
	assert.Equal(t, kept["footer"], q.Pending[0].Target, "the reviewer sees the translation of the present original")

	approveDutch(t, a, cmd, recipe, "footer")
	out, _ := parkedReviewPass(t, a, cmd, recipe)
	assert.True(t, parkedLocaleResult(t, out, "nl").Shippable)
	assert.Contains(t, dutchFile(t, dir), kept["footer"], "the approved translation is the one delivered")
	assert.NotContains(t, dutchFile(t, dir), was)
	assert.Empty(t, keptDrafts(t, a, dir, "nl"))
}

// TestWithheld_AFileWithSomeOfTheTranslations is case C: somebody translated the
// first blocks by hand, and the gate withholds the drafts of the others.
func TestWithheld_AFileWithSomeOfTheTranslations(t *testing.T) {
	a, cmd, recipe, dir := withheldFileProject(t, 100)
	byHand := `{
  "title": "Getijdenvenster",
  "subtitle": "Wanneer de verwachting dit toelaat"
}
`
	writeRel(t, dir, withheldFile, byHand)

	_, events := parkedReviewPass(t, a, cmd, recipe)
	assert.Equal(t, 2, parkedProviderCalls(events, "nl"))
	assert.JSONEq(t, byHand, dutchFile(t, dir))
	kept := keptTexts(t, a, dir, "nl")
	assert.Len(t, kept, 2)
	assert.Contains(t, kept, "cta")
	assert.Contains(t, kept, "footer")

	cov := parkedCoverage(t, a, cmd, recipe, dir, "nl")
	assert.Equal(t, 100, cov.Pct["translated"], "the drafts count where the gate reads them")
	keys := parkedQueueKeys(t, a, recipe, "nl")
	assert.Subset(t, keys, []string{"cta", "footer"})

	approveDutch(t, a, cmd, recipe, keys...)
	out, _ := parkedReviewPass(t, a, cmd, recipe)
	assert.True(t, parkedLocaleResult(t, out, "nl").Shippable)
	file := dutchFile(t, dir)
	assert.Contains(t, file, "Getijdenvenster", "the translation made by hand stays")
	assert.Contains(t, file, kept["cta"])
	assert.Contains(t, file, kept["footer"])
	assert.Empty(t, keptDrafts(t, a, dir, "nl"))
}

// TestWithheld_TheFileHasTheTextOfTheOriginal: a file can have the text of the
// original for a block, copied, or typed because the word is the same in both
// languages. Without a record of it the block counts as untranslated and a run
// drafts it, so the review list has the block once, with the draft. A person who
// puts the word of the original back keeps it: no run drafts the block again, and
// the word is delivered after an approval.
func TestWithheld_TheFileHasTheTextOfTheOriginal(t *testing.T) {
	a, cmd, recipe, dir := withheldFileProject(t, 100)
	original := map[string]string{}
	require.NoError(t, json.Unmarshal([]byte(parkedReviewSource), &original))
	byHand := map[string]string{"title": original["title"], "subtitle": "Wanneer de verwachting dit toelaat", "cta": "Plan een overtocht", "footer": "Elke zes minuten"}
	body, err := json.Marshal(byHand)
	require.NoError(t, err)
	writeRel(t, dir, withheldFile, string(body))

	_, events := parkedReviewPass(t, a, cmd, recipe)
	assert.Equal(t, 1, parkedProviderCalls(events, "nl"))
	kept := keptTexts(t, a, dir, "nl")
	require.Len(t, kept, 1)
	require.NotEqual(t, original["title"], kept["title"])
	assert.Equal(t, []string{"cta", "footer", "subtitle", "title"}, parkedQueueKeys(t, a, recipe, "nl"), "each block is listed once")
	assert.Equal(t, kept["title"], dutchTexts(t, a, recipe)["title"])

	setDutch(t, a, recipe, map[string]string{"title": original["title"]})
	assert.Equal(t, original["title"], dutchTexts(t, a, recipe)["title"])
	assert.Contains(t, parkedQueueKeys(t, a, recipe, "nl"), "title", "it waits for an approval")
	_, events = parkedReviewPass(t, a, cmd, recipe)
	assert.Zero(t, parkedProviderCalls(events, "nl"), "somebody chose the word")
	assert.Equal(t, original["title"], dutchTexts(t, a, recipe)["title"])

	approveDutch(t, a, cmd, recipe, parkedQueueKeys(t, a, recipe, "nl")...)
	out, _ := parkedReviewPass(t, a, cmd, recipe)
	assert.True(t, parkedLocaleResult(t, out, "nl").Shippable)
	delivered := map[string]string{}
	require.NoError(t, json.Unmarshal([]byte(dutchFile(t, dir)), &delivered))
	assert.Equal(t, byHand, delivered)
	assert.Empty(t, keptDrafts(t, a, dir, "nl"))
}

// setDutch writes Dutch translations as a person, in one change set.
func setDutch(t *testing.T, a *App, recipe string, texts map[string]string) {
	t.Helper()
	key := model.EditionKey{Locale: "nl"}
	svc := changeService(t, a, recipe)
	page, err := svc.Read(context.Background(), change.ReadRequest{Doc: parkedSource, Editions: []model.EditionKey{key}})
	require.NoError(t, err)
	var ops []change.Op
	for _, b := range page.Blocks {
		text, ok := texts[b.Ref.Block]
		if !ok {
			continue
		}
		ref := b.Ref
		ref.Edition = key
		ops = append(ops, change.Op{Kind: change.KindSetContent, At: ref, IfMatch: b.Editions["nl"].Rev, Basis: b.Rev, Body: &change.SetContent{Text: &text}})
	}
	require.Len(t, ops, len(texts))
	res, err := svc.Apply(context.Background(), change.Set{Ops: ops}, changePerson)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
}

// TestWithheld_EveryReaderHasTheSameTranslation: status, the change service
// (kapi inspect, Kapi Desktop) and the review list read one translation of each
// block, wherever it is.
func TestWithheld_EveryReaderHasTheSameTranslation(t *testing.T) {
	newBlock := func(t *testing.T, dir string) {
		editOriginal(t, dir, `"footer":`, `"note": "Tide tables are estimates",
  "footer":`)
	}
	for _, tc := range []struct {
		name string
		// arrange changes the delivered project, with a run where it needs one.
		arrange func(t *testing.T, a *App, cmd *EnvCommand, recipe, dir string)
		block   string
		// withheld says that the translation is the one of the workspace home.
		withheld bool
		// want is the translation where it is not the kept draft.
		want string
		// waits says that the block is in the review list.
		waits bool
	}{
		{name: "the file has no translation", block: "note", withheld: true, waits: true,
			arrange: func(t *testing.T, a *App, cmd *EnvCommand, recipe, dir string) {
				newBlock(t, dir)
				parkedReviewPass(t, a, cmd, recipe)
			}},
		{name: "a run made the outdated translation in the file", block: "footer", withheld: true, waits: true,
			arrange: func(t *testing.T, a *App, cmd *EnvCommand, recipe, dir string) {
				editOriginal(t, dir, "every six minutes", "every ten minutes")
				parkedReviewPass(t, a, cmd, recipe)
			}},
		{name: "a person wrote the outdated translation in the file", block: "footer", want: "Elke zes minuten", waits: true,
			arrange: func(t *testing.T, a *App, cmd *EnvCommand, recipe, dir string) {
				setDutch(t, a, recipe, map[string]string{"footer": "Elke zes minuten"})
				editOriginal(t, dir, "every six minutes", "every ten minutes")
				parkedReviewPass(t, a, cmd, recipe)
			}},
		{name: "somebody typed the translation into the file later", block: "note", want: "Getijdentabellen zijn schattingen", waits: true,
			arrange: func(t *testing.T, a *App, cmd *EnvCommand, recipe, dir string) {
				newBlock(t, dir)
				parkedReviewPass(t, a, cmd, recipe)
				require.NotEmpty(t, keptTexts(t, a, dir, "nl")["note"])
				writeRel(t, dir, withheldFile, strings.Replace(dutchFile(t, dir), `"footer":`, `"note": "Getijdentabellen zijn schattingen", "footer":`, 1))
			}},
		{name: "the file has the approved translation", block: "cta",
			arrange: func(t *testing.T, a *App, cmd *EnvCommand, recipe, dir string) {
				newBlock(t, dir)
				parkedReviewPass(t, a, cmd, recipe)
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, cmd, recipe, dir := deliveredProject(t)
			want := tc.want
			if want == "" && !tc.withheld {
				want = dutchTexts(t, a, recipe)[tc.block]
			}
			tc.arrange(t, a, cmd, recipe, dir)
			if tc.withheld {
				want = keptTexts(t, a, dir, "nl")[tc.block]
				assert.NotContains(t, dutchFile(t, dir), want)
			}
			require.NotEmpty(t, want)

			proj, err := project.Load(recipe)
			require.NoError(t, err)
			units, err := a.UnitsFromProject(proj, dir, "")
			require.NoError(t, err)
			require.Len(t, units, 1)
			blocks, missing, over, err := a.bilingualFile(cmd.Context(), units[0])
			require.NoError(t, err)
			require.False(t, missing)
			for _, b := range blocks {
				if change.BlockKey(b) == tc.block {
					assert.Equal(t, want, b.TargetText("nl"), "status reads it")
					assert.Equal(t, tc.withheld, over.Withheld[b])
				}
			}
			assert.Equal(t, want, dutchTexts(t, a, recipe)[tc.block], "the change service reads it")

			q, err := a.ReviewQueue(context.Background(), recipe, "en", ReviewQueueOptions{Languages: []string{"nl"}})
			require.NoError(t, err)
			listed := map[string]string{}
			for _, it := range q.Pending {
				listed[it.Key] = it.Target
			}
			if tc.waits {
				assert.Equal(t, want, listed[tc.block], "the review list has it")
			} else {
				assert.NotContains(t, listed, tc.block)
			}
		})
	}
}

// TestWithheld_OneChangeSetWritesBothPlaces: a person edits a translation of the
// file and a withheld one together. Each stays in its place, and the delivery
// writes the withheld one.
func TestWithheld_OneChangeSetWritesBothPlaces(t *testing.T) {
	a, cmd, recipe, dir := deliveredProject(t)
	editOriginal(t, dir, "every six minutes", "every ten minutes")
	parkedReviewPass(t, a, cmd, recipe)
	require.Contains(t, keptTexts(t, a, dir, "nl"), "footer")

	setDutch(t, a, recipe, map[string]string{"cta": "Plan een overtocht", "footer": "Elke tien minuten"})
	assert.Contains(t, dutchFile(t, dir), "Plan een overtocht")
	assert.NotContains(t, dutchFile(t, dir), "Elke tien minuten", "the gate withholds it")
	assert.Equal(t, map[string]string{"footer": "Elke tien minuten"}, keptTexts(t, a, dir, "nl"))

	_, events := parkedReviewPass(t, a, cmd, recipe)
	assert.Zero(t, parkedProviderCalls(events, "nl"))
	assert.Equal(t, map[string]string{"footer": "Elke tien minuten"}, keptTexts(t, a, dir, "nl"), "the wording of a person stays")

	approveDutch(t, a, cmd, recipe, "cta", "footer")
	out, _ := parkedReviewPass(t, a, cmd, recipe)
	assert.True(t, parkedLocaleResult(t, out, "nl").Shippable)
	assert.Contains(t, dutchFile(t, dir), "Elke tien minuten")
	assert.Empty(t, keptDrafts(t, a, dir, "nl"))
}

// TestWithheld_ARunThatStoppedBeforeTheRelease: a delivery writes the file and
// then releases what the workspace home has. A run that stops between the two
// leaves the translation in both places, and the next run releases it.
func TestWithheld_ARunThatStoppedBeforeTheRelease(t *testing.T) {
	a, cmd, recipe, dir := deliveredProject(t)
	editOriginal(t, dir, `"footer":`, `"note": "Tide tables are estimates",
  "footer":`)
	parkedReviewPass(t, a, cmd, recipe)
	kept := keptTexts(t, a, dir, "nl")["note"]
	require.NotEmpty(t, kept)
	body, err := json.Marshal(kept)
	require.NoError(t, err)
	writeRel(t, dir, withheldFile, strings.Replace(dutchFile(t, dir), `"footer":`, `"note": `+string(body)+`, "footer":`, 1))

	assert.Equal(t, kept, dutchTexts(t, a, recipe)["note"])
	conflicts, err := a.KeptConflicts(cmd.Context(), recipe)
	require.NoError(t, err)
	assert.Empty(t, conflicts)

	_, events := parkedReviewPass(t, a, cmd, recipe)
	assert.Zero(t, parkedProviderCalls(events, "nl"))
	assert.Empty(t, keptDrafts(t, a, dir, "nl"))
	assert.Equal(t, kept, dutchTexts(t, a, recipe)["note"])
}

// TestWithheld_ThePlanCountsEachBlockOnce: one language file has drafts that wait
// for a person, and the workspace home has a block of another file that a gate
// withholds. The plan counts each of them in one place and none as work.
func TestWithheld_ThePlanCountsEachBlockOnce(t *testing.T) {
	a, recipe, dir := heldProject(t, gate.Gate{"established": {Pct: 100}}, "")
	change := func(f func(*project.KapiProject)) {
		proj, err := project.Load(recipe)
		require.NoError(t, err)
		f(proj)
		require.NoError(t, project.Save(recipe, proj))
	}
	change(func(p *project.KapiProject) {
		p.Defaults.Materialize = ""
		p.Collections = append(p.Collections, project.Collection{Name: "help", Path: "src/help.json", Target: "site/help/{lang}.json"})
	})
	writeRel(t, dir, "src/help.json", `{"open": "Open the gate", "close": "Close the gate"}`)
	up(t, a, recipe)
	change(func(p *project.KapiProject) { p.Defaults.Materialize = project.MaterializeOnConverge })
	editOriginal(t, dir, "{", `{ "added": "Tide tables are estimates",`)
	_, viaAI := up(t, a, recipe)
	require.Equal(t, 1, viaAI)
	require.Len(t, keptTexts(t, a, dir, "nb"), 1)

	plan := upPlan(t, a, recipe)
	assert.Equal(t, 1, plan.Totals.Held, "the block that the gate withholds")
	assert.Equal(t, 2, plan.Totals.InFiles, "the drafts of help.json")
	assert.Zero(t, plan.Totals.ToTranslate)
	assert.Zero(t, plan.Totals.LeftForPerson)
	text := planText(t, plan)
	assert.Contains(t, text, "1 translation(s) are ready and not in the language files: nb waits for a person.")
	assert.Contains(t, text, "2 other translation(s) are in the language files already.")
	assert.Equal(t, 1, strings.Count(text, "waits for a person"))
}
