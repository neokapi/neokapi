//go:build !js

package host

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// A run writes a translated file again from the start. What a person approved
// in the file stays in it, whatever another file approved for the same source
// text: the content memory has one answer for a text, and the file has its own.

// approvedText is one approved translation of an approved-files project.
type approvedText struct{ target, key string }

// approvedFilesProject is a project of files, with each of texts approved.
func approvedFilesProject(t *testing.T, collections []project.Collection, files map[string]string, texts []approvedText) (*App, string, string) {
	t.Helper()
	devenvtest.DataRoot(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	for path, content := range files {
		writeDoc(t, root, path, content)
	}
	recipe := filepath.Join(root, project.RecipeFileName)
	require.NoError(t, project.Save(recipe, &project.KapiProject{
		Version:     project.CurrentVersion,
		Name:        "Approved",
		Defaults:    project.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}, Flow: "converge"},
		Collections: collections,
		Flows: map[string]*flow.StepsSpec{"converge": {Steps: []flow.FlowStep{
			{Tool: "recycle"},
			{Tool: "translate", Config: map[string]any{"provider": "demo", "skip_matched": true}},
		}}},
	}))
	t.Chdir(root)
	a, _ := feedbackApp(t, root)
	for _, text := range texts {
		changed, err := decideUnit(t.Context(), a, recipe, ReviewUnitRef{File: text.target, Key: text.key, Locale: "nb"}, ReviewDecisionApproved, "")
		require.NoError(t, err)
		require.True(t, changed, "%s %s", text.target, text.key)
	}
	return a, recipe, root
}

func readDocs(t *testing.T, root string, paths ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, p := range paths {
		raw, err := os.ReadFile(filepath.Join(root, p))
		require.NoError(t, err)
		out[p] = string(raw)
	}
	return out
}

func TestConverge_AnApprovedTranslationStaysInItsFile(t *testing.T) {
	catalog := func(name string) project.Collection {
		return project.Collection{Name: name, Path: name + "/en.json", Target: name + "/{lang}.json"}
	}
	docs := project.Collection{Name: "docs", Path: "docs/*.md", Target: "out/{lang}/{path}.md"}
	const (
		messages       = `{"hello": "Hello {name}, you have {count} messages", "boats": "{count, plural, one {# boat} other {# boats}}"}`
		appMessages    = `{"hello": "Hei {name}, {count} meldinger til deg", "boats": "{count, plural, one {# båt} other {# båter}}"}`
		webMessages    = `{"hello": "Heisann {name}, du har {count} beskjeder", "boats": "{count, plural, one {# skute} other {# skuter}}"}`
		messagesAndNew = `{"hello": "Hello {name}, you have {count} messages", "boats": "{count, plural, one {# boat} other {# boats}}", "pay": "Pay in cash"}`
	)
	cases := []struct {
		name        string
		collections []project.Collection
		files       map[string]string
		approved    []approvedText
		// source and text are the edit: one text more.
		source, text string
		// keeps are the approved texts each translated file still holds, and
		// same the files whose bytes stay as they are.
		keeps map[string][]string
		same  []string
	}{
		{
			name:        "a document and a catalog",
			collections: []project.Collection{docs, catalog("app")},
			files: map[string]string{
				"docs/guide.md": "# Harbor guide\n", "out/nb/guide.md": "# Havneguide\n",
				"app/en.json": `{"title": "Harbor guide"}`, "app/nb.json": `{"title": "Havnehjelp"}`,
			},
			approved: []approvedText{{"out/nb/guide.md", "h"}, {"app/nb.json", "title"}},
			source:   "docs/guide.md", text: "# Harbor guide\n\nPay in cash.\n",
			keeps: map[string][]string{"out/nb/guide.md": {"# Havneguide\n"}, "app/nb.json": {"Havnehjelp"}},
			same:  []string{"app/nb.json"},
		},
		{
			name:        "two documents of one collection",
			collections: []project.Collection{docs},
			files: map[string]string{
				"docs/a.md": "# Harbor guide\n", "out/nb/a.md": "# Havneguide\n",
				"docs/b.md": "# Harbor guide\n", "out/nb/b.md": "# Havnehjelp\n",
			},
			approved: []approvedText{{"out/nb/a.md", "h"}, {"out/nb/b.md", "h"}},
			source:   "docs/a.md", text: "# Harbor guide\n\nPay in cash.\n",
			keeps: map[string][]string{"out/nb/a.md": {"# Havneguide\n"}, "out/nb/b.md": {"# Havnehjelp\n"}},
			same:  []string{"out/nb/b.md"},
		},
		{
			name:        "two equal texts of one document",
			collections: []project.Collection{docs},
			files: map[string]string{
				"docs/a.md":   "Open\n\nMoor the boat.\n\nOpen\n",
				"out/nb/a.md": "Åpen\n\nFortøy båten.\n\nÅpne\n",
			},
			approved: []approvedText{{"out/nb/a.md", "p"}, {"out/nb/a.md", "p#2"}, {"out/nb/a.md", "p#3"}},
			source:   "docs/a.md", text: "Open\n\nMoor the boat.\n\nOpen\n\nPay in cash.\n",
			keeps: map[string][]string{"out/nb/a.md": {"Åpen\n\nFortøy båten.\n\nÅpne\n"}},
		},
		{
			name:        "placeholders and plural forms",
			collections: []project.Collection{catalog("app"), catalog("web")},
			files: map[string]string{
				"app/en.json": messages, "app/nb.json": appMessages, "web/en.json": messages, "web/nb.json": webMessages,
			},
			approved: []approvedText{{"app/nb.json", "hello"}, {"app/nb.json", "boats"}, {"web/nb.json", "hello"}, {"web/nb.json", "boats"}},
			source:   "app/en.json", text: messagesAndNew,
			keeps: map[string][]string{
				"app/nb.json": {"Hei {name}, {count} meldinger til deg", "{count, plural, one {# båt} other {# båter}}"},
				"web/nb.json": {"Heisann {name}, du har {count} beskjeder", "{count, plural, one {# skute} other {# skuter}}"},
			},
			same: []string{"web/nb.json"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, recipe, root := approvedFilesProject(t, tc.collections, tc.files, tc.approved)
			paths := slices.Sorted(maps.Keys(tc.keeps))
			before := readDocs(t, root, paths...)
			writeDoc(t, root, tc.source, tc.text)

			a, _ := feedbackApp(t, root)
			plan, err := a.UpPlan(t.Context(), recipe, "en")
			require.NoError(t, err)
			assert.Equal(t, 1, plan.Totals.AIRemaining, "the plan prices the new text alone")

			a, cmd := feedbackApp(t, root)
			runConverge(t, a, cmd, recipe)
			after := readDocs(t, root, paths...)
			for path, texts := range tc.keeps {
				for _, text := range texts {
					assert.Contains(t, after[path], text, path)
				}
			}
			for _, path := range tc.same {
				assert.Equal(t, before[path], after[path], "%s has no new text", path)
			}

			a, cmd = feedbackApp(t, root)
			runConverge(t, a, cmd, recipe)
			assert.Equal(t, after, readDocs(t, root, paths...), "a second run changes no byte")
		})
	}
}

// An approval is of the words a person saw. Where the file has other words
// since, a run doesn't write the approved ones over them.
func TestConverge_AnApprovalOfOtherWordsIsNotWrittenBack(t *testing.T) {
	_, recipe, root := approvedFilesProject(t,
		[]project.Collection{{Name: "app", Path: "app/en.json", Target: "app/{lang}.json"}},
		map[string]string{"app/en.json": `{"title": "Harbor guide"}`, "app/nb.json": `{"title": "Havnehjelp"}`},
		[]approvedText{{"app/nb.json", "title"}})
	writeDoc(t, root, "app/nb.json", `{"title": "Hjelp i havna"}`)
	writeDoc(t, root, "app/en.json", `{"title": "Harbor guide", "pay": "Pay in cash"}`)

	a, cmd := feedbackApp(t, root)
	runConverge(t, a, cmd, recipe)
	assert.Contains(t, readDocs(t, root, "app/nb.json")["app/nb.json"], "Hjelp i havna")
}

// "waiting for review" counts what a person still has to read: the new texts of
// a withheld file, and not the ones a person approved in it.
func TestConverge_ApprovedTextsAreNotCountedAsWaiting(t *testing.T) {
	_, recipe, root := approvedFilesProject(t,
		[]project.Collection{{Name: "app", Path: "app/en.json", Target: "app/{lang}.json"}},
		map[string]string{
			"app/en.json": `{"title": "Harbor guide", "open": "Open"}`,
			"app/nb.json": `{"title": "Havneguide", "open": "Åpen"}`,
		},
		[]approvedText{{"app/nb.json", "title"}, {"app/nb.json", "open"}})
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	proj.Defaults.Materialize = project.MaterializeOnConverge
	proj.ShipGate = gate.Gate{"established": {Pct: 100}}
	require.NoError(t, project.Save(recipe, proj))
	writeDoc(t, root, "app/en.json", `{"title": "Harbor guide", "open": "Open", "pay": "Pay in cash"}`)

	for _, run := range []string{"first", "second"} {
		a, cmd := feedbackApp(t, root)
		out, events := runConverge(t, a, cmd, recipe)
		require.False(t, out.Converged, "nb waits for a person")
		assert.Equal(t, 1, out.WaitingForReview, "%s run: the new text", run)
		var text bytes.Buffer
		require.NoError(t, out.FormatText(&text))
		assert.Contains(t, text.String(), "1 translation(s) are ready and not in the language files. `kapi merge` writes them to the files without an approval.")
		for _, ev := range events {
			if ev.Type == convergence.EventPassDone {
				assert.Equal(t, 1, ev.WaitingForReview, "%s run, pass %d", run, ev.Pass)
			}
		}
	}
}
