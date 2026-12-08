package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// A re-draft drafts the one block a person names again, in the one language,
// through the project's own flow, and leaves every other block as it is.

const redraftSource = `{
  "title": "Tide window",
  "subtitle": "When the forecast allows this movement",
  "cta": "Plan a crossing"
}
`

// redraftProject writes a one-locale project that drafts through the
// deterministic demo provider, runs it once, and returns the app, the recipe
// and the target file.
func redraftProject(t *testing.T) (*App, string, string) {
	t.Helper()
	devenvtest.DataRoot(t)
	dir := t.TempDir()
	// Dogfood isolation contract (CLAUDE.md).
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
	t.Setenv("KAPI_PLUGINS_DIR", t.TempDir())
	t.Setenv("KAPI_NO_PROJECT", "1")

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "src"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "en.json"), []byte(redraftSource), 0o644))
	proj := &project.KapiProject{
		Version: project.CurrentVersion,
		Name:    "RedraftTest",
		Defaults: project.Defaults{
			SourceLanguage:  "en",
			TargetLanguages: []model.LocaleID{"nb"},
			Flow:            "translate",
			TranslateAfter:  string(model.TranslateAfterNone),
		},
		Collections: []project.Collection{
			{Name: "site", Path: "src/en.json", Target: "site/locales/{lang}.json"},
		},
		Flows: map[string]*flow.StepsSpec{
			"translate": {Steps: []flow.FlowStep{
				{Tool: "recycle"},
				{Tool: "translate", Config: map[string]any{"provider": "demo", "skip_matched": true}},
			}},
		},
	}
	recipe := filepath.Join(dir, project.RecipeFileName)
	require.NoError(t, project.Save(recipe, proj))
	layout, err := project.LayoutFor(recipe)
	require.NoError(t, err)
	require.NoError(t, project.EnsureLayout(layout))
	t.Chdir(dir)

	a := &App{}
	a.InitRegistries()
	_, err = a.RunUp(context.Background(), recipe, "en", UpOptions{MaxPasses: 1, NoChecks: true})
	require.NoError(t, err)
	target := filepath.Join(dir, "site", "locales", "nb.json")
	require.FileExists(t, target)
	return a, recipe, target
}

func readTargets(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	out := map[string]string{}
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func TestRedraft_DraftsTheNamedBlockAndNoOther(t *testing.T) {
	a, recipe, target := redraftProject(t)
	drafted := readTargets(t, target)
	require.NotEmpty(t, drafted["title"])

	// A person rewrites two translations in the file. An ordinary run keeps
	// both: the committed wording answers them.
	edited := map[string]string{
		"title":    "Tidevindu, skrevet av en person",
		"subtitle": drafted["subtitle"],
		"cta":      "Planlegg en overfart, skrevet av en person",
	}
	raw, err := json.MarshalIndent(edited, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(target, append(raw, '\n'), 0o644))
	_, err = a.RunUp(context.Background(), recipe, "en", UpOptions{MaxPasses: 1, NoChecks: true})
	require.NoError(t, err)
	require.Equal(t, edited, readTargets(t, target), "an ordinary run drafts nothing a person wrote")

	res, err := a.Redraft(context.Background(), recipe, RedraftRequest{Decision: "decision:src/en.json|title|nb"})
	require.NoError(t, err)
	assert.Equal(t, "src/en.json", res.Document)
	assert.Equal(t, "title", res.Unit)
	assert.Equal(t, "nb", res.Locale)
	assert.Equal(t, drafted["title"], res.Target, "the demo provider drafts the same source the same way")
	assert.Equal(t, string(model.TargetStatusDraft), res.Status, "the draft waits for review")
	assert.Equal(t, model.OriginAI, res.Producer)
	assert.Equal(t, redraftFlowName, res.Flow)

	after := readTargets(t, target)
	assert.Equal(t, drafted["title"], after["title"], "the named block holds the new draft")
	assert.Equal(t, edited["cta"], after["cta"], "no other block is drafted")
	assert.Equal(t, edited["subtitle"], after["subtitle"])

	// The edit is recorded as the re-draft's, for the one block.
	var redrafted []string
	for _, r := range flowHistory(t, a, filepath.Dir(recipe)) {
		if r.Origin == "flow:"+redraftFlowName {
			redrafted = append(redrafted, r.Block)
		}
	}
	assert.Equal(t, []string{"title"}, redrafted)
}

func TestRedraft_RefusesWhatItCannotDraft(t *testing.T) {
	a, recipe, _ := redraftProject(t)
	ctx := context.Background()
	tests := []struct {
		name string
		req  RedraftRequest
		want string
	}{
		{name: "a block with no language", req: RedraftRequest{Block: "block:k1_unknown"}, want: "name the language"},
		{name: "nothing named", req: RedraftRequest{}, want: "name a decision"},
		{name: "a language the project does not translate into", req: RedraftRequest{Decision: "src/en.json|title|de"}, want: "not one of the project's target languages"},
		{name: "a file the project does not translate", req: RedraftRequest{Decision: "src/other.json|title|nb"}, want: "not a file this project translates"},
		{name: "a unit the file does not hold", req: RedraftRequest{Decision: "src/en.json|nowhere|nb"}, want: "no block nowhere in src/en.json was drafted"},
		{name: "a block key nothing holds", req: RedraftRequest{Block: "k1_unknown", Locale: "nb"}, want: "no block with the content key"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.Redraft(ctx, recipe, tc.req)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}
