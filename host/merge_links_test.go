package host

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests change the links and images of a source after its translation
// was made, write the stored translation again with kapi merge, and read the
// bytes of the file it wrote.

// linkedDocProject is a project of one page of doc's format. The Word document
// has a sentence nobody translated, and the gate allows for it.
func linkedDocProject(t *testing.T, doc linkedDoc, files map[string]string) (*App, *EnvCommand, string, string) {
	t.Helper()
	devenvtest.DataRoot(t)
	a, cmd, recipe, dir := recipeFormatProject(t, files, []project.Collection{{Name: "pages", Content: []project.ContentItem{{
		Path: "en/*" + doc.ext, Target: "{lang}/*" + doc.ext, Format: &project.FormatSpec{Name: string(doc.format)},
	}}}}, nil)
	gateAt(t, recipe, 50)
	return a, cmd, recipe, dir
}

// mergeStored runs kapi merge over the project's stored translations, as a
// second process does.
func mergeStored(t *testing.T, recipe string) materializeReport {
	t.Helper()
	a, _ := freshApp(t, recipe)
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	_, report, err := a.materializeProject(t.Context(), io.Discard, proj, recipe, []model.LocaleID{"nb"}, false, nil)
	require.NoError(t, err)
	return report
}

func waitingTexts(t *testing.T, a *App, recipe string) []ReviewQueueItem {
	t.Helper()
	q, err := a.ReviewQueue(t.Context(), recipe, "", ReviewQueueOptions{})
	require.NoError(t, err)
	return q.Pending
}

func approveWaiting(t *testing.T, a *App, recipe string) {
	t.Helper()
	for _, it := range waitingTexts(t, a, recipe) {
		changed, err := decideUnit(t.Context(), a, recipe, ReviewUnitRef{File: it.File, Locale: it.Locale, Key: it.Key}, ReviewDecisionApproved, "")
		require.NoError(t, err)
		require.True(t, changed)
	}
}

func TestMerge_WritesTheLinksOfTheSourceAsItIs(t *testing.T) {
	const (
		firstLink, firstImage = "https://a.example/one", "one.png"
		link, image           = "https://b.example/two", "two.png"
	)
	for _, doc := range linkedDocs {
		for _, tc := range []struct {
			name string
			// written says that the translation's file exists when the link is
			// corrected.
			written bool
		}{{"into a new file", false}, {"over the file", true}} {
			t.Run(string(doc.format)+"/"+tc.name, func(t *testing.T) {
				a, cmd, recipe, dir := linkedDocProject(t, doc, map[string]string{"en/page" + doc.ext: doc.write(t, false, firstLink, firstImage)})
				approve(t, a, recipe, "approved",
					withLinks(readRuns(t, a, doc.format, doc.write(t, false, firstLink, firstImage)), "Start"),
					withLinks(readRuns(t, a, doc.format, doc.write(t, true, firstLink, firstImage)), "Start"))
				converge(t, a, cmd, recipe)
				target := filepath.Join(dir, "nb", "page"+doc.ext)
				require.Equal(t, []string{firstLink, firstImage}, doc.reads(t, target))

				require.NoError(t, os.WriteFile(filepath.Join(dir, "en", "page"+doc.ext), []byte(doc.write(t, false, link, image)), 0o644))
				if !tc.written {
					require.NoError(t, os.Remove(target))
				}
				assert.Zero(t, mergeStored(t, recipe).Blocks)
				before, err := os.ReadFile(target)
				require.NoError(t, err)
				// kapi merge leaves an XLIFF file whose words stand as it is,
				// with the copy of the source it was written beside. The next run
				// writes both.
				if doc.format != "xliff" || !tc.written {
					assert.Equal(t, []string{link, image}, doc.reads(t, target))
				}

				a, cmd = freshApp(t, recipe)
				converge(t, a, cmd, recipe)
				assert.Equal(t, []string{link, image}, doc.reads(t, target))
				if doc.format != "xliff" || !tc.written {
					after, err := os.ReadFile(target)
					require.NoError(t, err)
					assert.Equal(t, string(before), string(after), "the merged file is current")
				}
				assert.Len(t, waitingTexts(t, a, recipe), len(readRuns(t, a, doc.format, doc.write(t, false, link, image))))
			})
		}
	}
}

// TestMerge_AWordFileWithOtherNumbers writes the translation of a Word file
// that was saved again and gave its links other numbers. Each link leads where
// it did.
func TestMerge_AWordFileWithOtherNumbers(t *testing.T) {
	const link, chart = "https://a.example/guide", "https://a.example/chart"
	page := func(first, second, third string) string {
		return wordFile(t, []wordLink{{first, "https://a.example/first"}, {second, link}, {third, chart}},
			`<w:p>`+wordRun("Start ")+wordHyperlink(first, "here")+wordRun(".")+`</w:p><w:p>`+wordRun("Read ")+wordHyperlink(second, "the guide")+wordRun(" first.")+`</w:p><w:p>`+wordRun("See ")+wordHyperlink(third, "a chart")+wordRun(" here.")+`</w:p>`)
	}
	doc := linkedDocs[3]
	a, cmd, recipe, dir := linkedDocProject(t, doc, map[string]string{"en/page.docx": page("rId1", "rId2", "rId3")})
	approve(t, a, recipe, "approved",
		withLinks(readRuns(t, a, doc.format, doc.write(t, false, link, chart)), "Start"),
		withLinks(readRuns(t, a, doc.format, doc.write(t, true, link, chart)), "Start"))
	converge(t, a, cmd, recipe)
	target := filepath.Join(dir, "nb", "page.docx")
	require.Equal(t, []string{link, chart}, doc.reads(t, target))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "en", "page.docx"), []byte(page("rId3", "rId1", "rId2")), 0o644))
	require.NoError(t, os.Remove(target))
	assert.Zero(t, mergeStored(t, recipe).Blocks)
	assert.Equal(t, []string{link, chart}, doc.reads(t, target))
}

// TestMerge_AnApprovedLocalAddressStays writes the translation of a page whose
// link a person changed for the language and approved. It stays while the
// source leads where it did at the approval. Once the source leads elsewhere,
// the translation does too, and waits for a reviewer.
func TestMerge_AnApprovedLocalAddressStays(t *testing.T) {
	const link, localLink, image = "https://a.example/one", "https://a.example/nb/one", "one.png"
	doc := linkedDocs[0]
	a, cmd, recipe, dir := linkedDocProject(t, doc, map[string]string{
		"en/page.md": doc.write(t, false, link, image),
		"nb/page.md": doc.write(t, true, localLink, image),
	})
	require.Len(t, waitingTexts(t, a, recipe), 2)
	approveWaiting(t, a, recipe)
	converge(t, a, cmd, recipe)
	require.Empty(t, waitingTexts(t, a, recipe))
	target := filepath.Join(dir, "nb", "page.md")

	mergeStored(t, recipe)
	assert.Equal(t, []string{localLink, image}, doc.reads(t, target), "over the file")
	require.NoError(t, os.Remove(target))
	a, cmd = freshApp(t, recipe)
	converge(t, a, cmd, recipe)
	assert.Equal(t, []string{localLink, image}, doc.reads(t, target), "recycled")
	require.NoError(t, os.Remove(target))
	mergeStored(t, recipe)
	assert.Equal(t, []string{localLink, image}, doc.reads(t, target), "into a new file")
	a, _ = freshApp(t, recipe)
	assert.Empty(t, waitingTexts(t, a, recipe), "the approval holds")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "en", "page.md"), []byte(doc.write(t, false, "https://a.example/two", image)), 0o644))
	mergeStored(t, recipe)
	assert.Equal(t, []string{"https://a.example/two", image}, doc.reads(t, target), "the source leads elsewhere")
	a, _ = freshApp(t, recipe)
	assert.Len(t, waitingTexts(t, a, recipe), 1)
}

// TestMerge_AKeptDraftTakesTheLinkOfItsText delivers a translation the
// workspace kept while a gate held it back, after the link of the source was
// corrected: a run's draft, and one a person reworded there.
func TestMerge_AKeptDraftTakesTheLinkOfItsText(t *testing.T) {
	for _, reworded := range []bool{false, true} {
		t.Run(fmt.Sprintf("reworded %v", reworded), func(t *testing.T) {
			doc := linkedDocs[0]
			a, cmd, recipe, dir := linkedDocProject(t, doc, map[string]string{"en/page.md": doc.write(t, false, "https://a.example/one", "one.png")})
			proj, err := project.Load(recipe)
			require.NoError(t, err)
			proj.ShipGate = gate.Gate{"established": {Pct: 100}}
			require.NoError(t, project.Save(recipe, proj))
			approve(t, a, recipe, "approved",
				readRuns(t, a, doc.format, doc.write(t, false, "https://a.example/one", "one.png")),
				readRuns(t, a, doc.format, doc.write(t, true, "https://a.example/one", "one.png")))
			converge(t, a, cmd, recipe)
			target := filepath.Join(dir, "nb", "page.md")
			require.NoFileExists(t, target)

			svc, err := a.ChangeService(t.Context(), ChangeServiceOptions{Project: recipe, Origin: "desktop"})
			require.NoError(t, err)
			page, err := svc.Read(t.Context(), change.ReadRequest{Doc: "en/page.md", Editions: []model.EditionKey{editionKey(t, "nb")}})
			require.NoError(t, err)
			require.Len(t, page.Blocks, 2)
			if reworded {
				ed, at := page.Blocks[0].Editions["nb"], page.Blocks[0].Ref
				at.Edition = editionKey(t, "nb")
				res, err := svc.Apply(t.Context(), change.Set{Ops: []change.Op{setTo(at, ed.Rev, strings.Replace(ed.Text, "Les", "Les nå", 1))}}, changePerson)
				require.NoError(t, err)
				require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
			}

			require.NoError(t, os.WriteFile(filepath.Join(dir, "en", "page.md"), []byte(doc.write(t, false, "https://b.example/two", "two.png")), 0o644))
			mergeStored(t, recipe)
			body, err := os.ReadFile(target)
			require.NoError(t, err)
			want := doc.write(t, true, "https://b.example/two", "two.png")
			if reworded {
				want = strings.Replace(want, "Les", "Les nå", 1)
			}
			assert.Equal(t, want, string(body))
		})
	}
}
