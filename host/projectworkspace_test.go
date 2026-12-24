package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/venue/config"
)

// seedProjectStore opens a project's store the way a command does, through an
// App, and hands it to seed.
//
// Tests that put terms, voice profiles or decisions into a project before
// running a command have to go through here. A store opened with no workspace
// keeps its context tables beside the projection in the checkout, which is the
// embedded layout and not where any command looks.
func seedProjectStore(t *testing.T, root string, seed func(db *projectdb.DB)) {
	t.Helper()
	a := &App{}
	defer a.Shutdown()
	db, err := a.ProjectDB(t.Context(), root)
	require.NoError(t, err)
	seed(db)
}

// writeWorkspaceProject scaffolds a checkout with a recipe carrying the given
// identity, and returns its root.
func writeWorkspaceProject(t *testing.T, dir, id, name string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	recipe := "version: 1\n"
	if id != "" {
		recipe += "id: " + id + "\n"
	}
	recipe += "name: " + name + "\ndefaults:\n  source_language: en\n  target_languages: [nb]\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, project.RecipeFileName), []byte(recipe), 0o644))
	require.NoError(t, project.EnsureLayout(project.LayoutAt(dir)))
	return dir
}

func TestWorkspace_TwoCheckoutsOfOneProjectShareTheirContext(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "workspaces", "shared")

	const id = "prj_aaaabbbbccccddddeeee"
	first := writeWorkspaceProject(t, filepath.Join(base, "clone-a"), id, "Docs")
	second := writeWorkspaceProject(t, filepath.Join(base, "clone-b"), id, "Docs")

	a := &App{}
	a.SetWorkspaceRoot(root)
	defer a.Shutdown()

	ctx := t.Context()
	dbA, err := a.ProjectDB(ctx, first)
	require.NoError(t, err)
	dbB, err := a.ProjectDB(ctx, second)
	require.NoError(t, err)

	assert.Equal(t, dbA.ContextPath(), dbB.ContextPath(), "one project, one context store")
	assert.NotEqual(t, dbA.Path(), dbB.Path(), "each checkout keeps its own projection")

	require.NoError(t, dbA.Terms().AddConcept(ctx, termtypes.Concept{
		ID:    "c1",
		Terms: []termtypes.Term{{Text: "content memory", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
	}))
	has, err := dbB.HasTerms(ctx)
	require.NoError(t, err)
	assert.True(t, has, "the second checkout reads what was authored in the first")
}

func TestWorkspace_RegistersEveryProjectItOpens(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "workspaces", "registry")
	docs := writeWorkspaceProject(t, filepath.Join(base, "docs"), "prj_aaaabbbbccccddddeeee", "Docs")
	app := writeWorkspaceProject(t, filepath.Join(base, "app"), "prj_ffffgggghhhhiiiijjjj", "App")

	a := &App{}
	a.SetWorkspaceRoot(root)
	defer a.Shutdown()

	ctx := t.Context()
	_, err := a.ProjectDB(ctx, docs)
	require.NoError(t, err)
	_, err = a.ProjectDB(ctx, app)
	require.NoError(t, err)

	ws, err := a.Workspace(ctx)
	require.NoError(t, err)
	projects, err := ws.Projects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 2, "two projects register in one workspace")

	byKey := map[workspace.ProjectKey]workspace.Registration{}
	for _, p := range projects {
		byKey[p.Key] = p
	}
	require.Contains(t, byKey, workspace.ProjectKey("prj_aaaabbbbccccddddeeee"))
	reg := byKey["prj_aaaabbbbccccddddeeee"]
	assert.Equal(t, "Docs", reg.Name)
	assert.Equal(t, []string{NormalizeCheckoutPath(docs)}, reg.Checkouts)
	assert.False(t, reg.LastActive.IsZero())
}

func TestWorkspace_ARecipeWithNoIdentityIsKeyedByItsCheckout(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "workspaces", "anonymous")
	// Two checkouts, neither stating an id or a name.
	one := writeWorkspaceProject(t, filepath.Join(base, "one"), "", "")
	two := writeWorkspaceProject(t, filepath.Join(base, "two"), "", "")

	a := &App{}
	a.SetWorkspaceRoot(root)
	defer a.Shutdown()

	ctx := t.Context()
	dbOne, err := a.ProjectDB(ctx, one)
	require.NoError(t, err)
	dbTwo, err := a.ProjectDB(ctx, two)
	require.NoError(t, err)
	assert.NotEqual(t, dbOne.ContextPath(), dbTwo.ContextPath(),
		"a project stating no identity claims no other checkout's context")
}

func TestWorkspace_TheContextStoreIsOutsideTheCheckout(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "workspaces", "outside")
	checkout := writeWorkspaceProject(t, filepath.Join(base, "docs"), "prj_aaaabbbbccccddddeeee", "Docs")

	a := &App{}
	a.SetWorkspaceRoot(root)
	defer a.Shutdown()

	db, err := a.ProjectDB(t.Context(), checkout)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(db.ContextPath(), root),
		"the context store is in the workspace, at %s", db.ContextPath())
	assert.False(t, strings.HasPrefix(db.ContextPath(), checkout),
		"and nothing of it is left in the checkout")
	assert.True(t, strings.HasPrefix(db.Path(), project.LayoutAt(checkout).LocalStateDir()),
		"the projection is the checkout's own, in its state directory")
}

func TestDataDirNeverResolvesToTheRealUserRootInATest(t *testing.T) {
	// The isolation contract's variables, minus KAPI_DATA_DIR: the case a test
	// that has not named a data root falls into.
	t.Setenv(EnvDataDir, "")
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	dir := DataDir()
	assert.True(t, strings.HasPrefix(dir, os.TempDir()),
		"a test binary's data root is under the system temporary directory, got %s", dir)

	home, _ := os.UserHomeDir()
	assert.NotEqual(t, filepath.Join(home, "Library", "Application Support", "kapi"), dir)
	assert.NotEqual(t, filepath.Join(home, ".local", "share", "kapi"), dir)

	assert.True(t, strings.HasPrefix(DefaultWorkspaceDir(), dir),
		"and the default workspace is inside it")

	// Naming a root is still honoured, which is how the isolation env pins one.
	named := t.TempDir()
	t.Setenv(EnvDataDir, named)
	assert.Equal(t, named, DataDir())
}

// TestIsolationEnvironmentsNameEveryRoot reads the isolation environments the
// repository maintains and asserts each pins $KAPI_DATA_DIR, $KAPI_CONFIG_DIR
// and $KAPI_SERVER_CONFIG_DIR.
//
// $KAPI_DATA_DIR wins over $XDG_DATA_HOME, so an environment that sets only the
// latter leaves a developer's exported KAPI_DATA_DIR in force and an in-repo
// kapi writing into their own workspace. $KAPI_SERVER_CONFIG_DIR, which names
// the place of the server sign-in, wins over $KAPI_CONFIG_DIR in the same way,
// and an exported $KAPI_SERVER_TOKEN signs in before that file is read, so each
// environment also clears the token and the server's address. These surfaces launch a
// binary that is not a test binary and resolves the platform default, so the
// variables are the only thing standing between them and the developer's
// context and account.
func TestIsolationEnvironmentsNameEveryRoot(t *testing.T) {
	// Relative to the host module, which sits one level under the repository
	// root.
	files := []struct {
		name string
		path string
		// unsetsKapi is the line that unsets every KAPI_ variable the shell
		// exports, for an environment that clears the token that way.
		unsetsKapi string
	}{
		{name: "the Makefile's KAPI_ISO_ENV", path: filepath.Join("..", "Makefile")},
		{name: "kapi/e2e's isoEnv", path: filepath.Join("..", "kapi", "e2e", "e2e_test.go")},
		{name: "the harness's kapiIsolationEnv", path: filepath.Join("..", "harness", "src", "lib", "paths.ts")},
		{name: "the harness's desktop recorder", path: filepath.Join("..", "harness", "src", "driver", "record-desktop.ts")},
		{name: "the verify skill's kapi-sandbox.sh", path: filepath.Join("..", ".claude", "skills", "verify", "scripts", "kapi-sandbox.sh"),
			unsetsKapi: "compgen -e | grep '^KAPI_'"},
	}
	for _, f := range files {
		t.Run(f.name, func(t *testing.T) {
			body, err := os.ReadFile(f.path)
			if os.IsNotExist(err) {
				t.Skipf("%s is not in this checkout", f.path)
			}
			require.NoError(t, err)
			for _, name := range []string{EnvDataDir, "KAPI_CONFIG_DIR", config.ConfigDirEnvVar} {
				// The variable given a value: NAME=/dir in a shell or a Go
				// environment, NAME: dir in TypeScript. Naming it, or emptying
				// it, is not enough.
				assert.Regexp(t, name+`(: |=)["$]?[^\s,]`, string(body),
					"%s must pin %s; see the isolation contract in CLAUDE.md", f.name, name)
			}
			if f.unsetsKapi != "" {
				assert.Contains(t, string(body), f.unsetsKapi, "%s must unset every KAPI_ variable", f.name)
				return
			}
			for _, name := range []string{config.TokenEnvVar, config.ServerURLEnvVar} {
				// Given an empty value: NAME= before a space or a quote,
				// NAME: "" in TypeScript.
				assert.Regexp(t, name+`(=[ "]|: "",)`, string(body),
					"%s must clear %s; see the isolation contract in CLAUDE.md", f.name, name)
			}
		})
	}
}

// The gates that check this repository's prose first pull its context from the
// server, and a CI job signs that pull in with a token. The import therefore
// leaves the server settings out of the isolation, and no other target does.
func TestOnlyTheContextImportKeepsTheCallersSignIn(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "Makefile"))
	if os.IsNotExist(err) {
		t.Skip("the Makefile is not in this checkout")
	}
	require.NoError(t, err)

	const keeps = "$(filter-out KAPI_SERVER_% KAPI_CONFIG_DIR=%,$(KAPI_ISO_ENV))"
	var target string
	var kept []string
	for line := range strings.Lines(string(body)) {
		if name, _, isRule := strings.Cut(line, ":"); isRule && !strings.HasPrefix(line, "\t") && !strings.HasPrefix(line, "#") {
			target = name
		}
		if strings.Contains(line, keeps) {
			kept = append(kept, target)
		}
	}
	assert.Equal(t, []string{"import-dogfood-context"}, kept)
}
