package host

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
)

// shareText renders a share the way `kapi share` prints it.
func shareText(t *testing.T, res *ShareResult) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, res.FormatText(&b))
	return b.String()
}

// contentFolder is a folder with one Markdown file and no recipe, the way a
// person's docs folder looks before kapi has been run in it.
func contentFolder(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "docs"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "docs", "guide.md"), []byte("# Guide\n\nWe utilise the widget.\n"), 0o600))
	return root
}

// TestShare_NoPlacePrintsTheLadder: a folder whose recipe names no place, or
// that has no recipe at all, prints the two rungs with the first marked and
// writes nothing.
func TestShare_NoPlacePrintsTheLadder(t *testing.T) {
	app, _ := contextOpsApp(t)
	for _, tt := range []struct {
		name string
		root string
	}{
		{name: "no recipe", root: contentFolder(t)},
		{name: "a recipe with no place", root: contextOpsProject(t, "share-ladder")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before, _ := os.ReadFile(recipeOf(tt.root))
			res, err := app.Share(t.Context(), ShareRequest{Project: recipeOf(tt.root)})
			require.NoError(t, err)
			assert.Equal(t, ShareRungMachine, res.Rung)
			assert.Nil(t, res.Sync, "nothing to sync with")
			require.Len(t, res.Ladder, 2)
			assert.True(t, res.Ladder[0].Current)
			assert.False(t, res.Ladder[1].Current)
			assert.False(t, res.BowrainPlugin)

			out := shareText(t, res)
			assert.True(t, strings.HasPrefix(out, "How far your rules reach\n"), out)
			assert.Contains(t, out, "  * "+machineLabel())
			assert.Contains(t, out, "your rules, your assistants")
			assert.NotContains(t, out, "With your team")
			assert.Contains(t, out, "    Managed on Bowrain   kapi share --via bowrain <server-url>  (needs the kapi-bowrain plugin)\n")

			after, _ := os.ReadFile(recipeOf(tt.root))
			assert.Equal(t, before, after, "the ladder writes nothing")
		})
	}
}

// TestShare_RefusesWhatItCannotUse: a place that needs a value the person did
// not give, a place this folder cannot use and a name that is no place each
// fail before anything is written.
func TestShare_RefusesWhatItCannotUse(t *testing.T) {
	app, _ := contextOpsApp(t)
	for _, tt := range []struct {
		name string
		req  ShareRequest
		want string
		code int
	}{
		{name: "no such place", req: ShareRequest{Via: "ftp"}, want: `--via "ftp" is not a place to share through; use bowrain <server-url>`},
		{name: "a folder", req: ShareRequest{Via: "folder", Location: "/tmp/x"}, want: `--via "folder" is not a place to share through; use bowrain <server-url>`},
		{name: "git", req: ShareRequest{Via: "git"}, want: `--via "git" is not a place to share through; use bowrain <server-url>`},
		{name: "a value with no place", req: ShareRequest{Location: "/tmp/x"}, want: "give it with --via"},
		{name: "bowrain without the plugin", req: ShareRequest{Via: ShareViaBowrain, Location: "https://bowrain.example"},
			want: "needs the kapi-bowrain plugin, which is not installed: install it with `kapi plugin install bowrain` or `brew install neokapi/tap/bowrain-cli`",
			code: ExitError},
		{name: "a place with --status", req: ShareRequest{Via: ShareViaBowrain, Location: "https://bowrain.example", Status: true}, want: "--status"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			tt.req.Project = recipeOf(root)
			_, err := app.Share(t.Context(), tt.req)
			require.ErrorContains(t, err, tt.want)
			code := tt.code
			if code == 0 {
				code = ExitUsage
			}
			assert.Equal(t, code, ExitCode(nil, err))
			assert.NoFileExists(t, recipeOf(root), "nothing is written")
		})
	}
}

// TestShare_JSON: --json gives the rung, the place and the sync as data.
func TestShare_JSON(t *testing.T) {
	app, _ := contextOpsApp(t)
	standInBowrainRemote(t)
	root := contextOpsProject(t, "share-json")
	recipe, err := os.ReadFile(recipeOf(root))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(recipeOf(root), append(recipe, []byte("bowrain:\n  url: https://bowrain.example/acme/site\n")...), 0o600))
	res, err := app.Share(t.Context(), ShareRequest{Project: recipeOf(root)})
	require.NoError(t, err)
	data, err := json.Marshal(res)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(data, &got))
	assert.Equal(t, "bowrain", got["rung"])
	assert.Equal(t, "https://bowrain.example/acme/site", got["server"])
	assert.Equal(t, false, got["bowrain_plugin"])
	backend, ok := got["backend"].(map[string]any)
	require.True(t, ok, "the place is in the data: %s", data)
	assert.Equal(t, "bowrain", backend["kind"])
	assert.Equal(t, "https://bowrain.example/acme/site", backend["location"])
	assert.Equal(t, "venue", backend["from"])
	sync, ok := got["sync"].(map[string]any)
	require.True(t, ok, "the sync is in the data: %s", data)
	assert.Contains(t, sync, "pull")
	assert.Contains(t, sync, "push")
}

// TestShare_ARecipeConnectedToBowrain reads the plugin's block, which a
// binary without the plugin keeps as an unknown key, as the second rung.
func TestShare_ARecipeConnectedToBowrain(t *testing.T) {
	app, _ := contextOpsApp(t)
	standInBowrainRemote(t)
	root := contextOpsProject(t, "share-bowrain")
	recipe, err := os.ReadFile(recipeOf(root))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(recipeOf(root), append(recipe, []byte("bowrain:\n  url: https://bowrain.example/acme/site\n")...), 0o600))

	res, err := app.Share(t.Context(), ShareRequest{Project: recipeOf(root)})
	require.NoError(t, err)
	assert.Equal(t, ShareRungBowrain, res.Rung)
	assert.Nil(t, res.Ladder)
	rung, err := RecipeRung(recipeOf(root))
	require.NoError(t, err)
	assert.Equal(t, ShareRungBowrain, rung)
	assert.Equal(t, "Managed on Bowrain · https://bowrain.example/acme/site\n"+
		"  pushed none · pulled none · last sync just now\n"+
		"  send with kapi push · bring back with kapi pull\n", shareText(t, res))
}

// TestShareResult_When reads the time of the last sync in a person's words.
func TestShareResult_When(t *testing.T) {
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	r := &ShareResult{now: now}
	for _, tt := range []struct {
		ago  time.Duration
		want string
	}{
		{ago: 10 * time.Second, want: "just now"},
		{ago: time.Minute, want: "1 minute ago"},
		{ago: 5 * time.Minute, want: "5 minutes ago"},
		{ago: 3 * time.Hour, want: "3 hours ago"},
	} {
		assert.Equal(t, tt.want, r.when(now.Add(-tt.ago)))
	}
	assert.Equal(t, "never", r.when(time.Time{}))
	assert.True(t, strings.HasPrefix(r.when(now.Add(-72*time.Hour)), "on "))

	r.Status = &workspace.SyncStatus{ToPush: 2}
	assert.Equal(t, "2 changes to push · never synced", r.statusLine())
}

// TestRecipeRung_NoRecipeStaysOnThisMachine: a folder with no recipe, or one
// that names no place, keeps its rules on this machine.
func TestRecipeRung_NoRecipeStaysOnThisMachine(t *testing.T) {
	rung, err := RecipeRung(recipeOf(contentFolder(t)))
	require.NoError(t, err)
	assert.Equal(t, ShareRungMachine, rung)

	rung, err = RecipeRung(recipeOf(contextOpsProject(t, "rung-local")))
	require.NoError(t, err)
	assert.Equal(t, ShareRungMachine, rung)
}
