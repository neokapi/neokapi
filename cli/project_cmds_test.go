package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/preset"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newAppForTest builds a minimally-wired App for exercising the
// init/snapshot/open commands. These commands don't touch the tool
// or plugin registries, so bare InitRegistries is sufficient.
func newAppForTest(t *testing.T) *App {
	t.Helper()
	app := &App{}
	app.InitRegistries()
	return app
}

func TestInitCmd_scaffoldsProject(t *testing.T) {
	app := newAppForTest(t)
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "docs", "guide"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Demo\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docs", "install.md"), []byte("# Install\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docs", "guide", "usage.md"), []byte("# Usage\n"), 0o644))

	cmd := NewInitCmd(app)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--dir", dir, "--name", "my-app", "--source-locale", "en"})
	require.NoError(t, cmd.Execute())

	recipe := filepath.Join(dir, project.RecipeFileName)
	info, err := os.Stat(recipe)
	require.NoError(t, err)
	assert.False(t, info.IsDir())

	// The checkout's state lives outside it: the only file init writes into
	// `.kapi/` is the project's agent rules, which are committed.
	state, err := os.ReadDir(filepath.Join(dir, ".kapi"))
	require.NoError(t, err)
	require.Len(t, state, 1)
	assert.Equal(t, "rules.md", state[0].Name())
	assert.NotContains(t, out.String(), "state:", "the project's state does not live in .kapi/")

	// The recipe reads the content found in the tree, needs no flow to be
	// checked, and binds no voice.
	p, err := project.Load(recipe)
	require.NoError(t, err)
	assert.Equal(t, "en", string(p.Defaults.SourceLanguage))
	assert.Empty(t, p.Defaults.TargetLanguages)
	assert.Nil(t, p.Defaults.Voice, "a scaffolded project binds no voice")
	assert.Empty(t, p.Flows, "kapi check runs with no flow declared")
	var paths []string
	for _, c := range p.Collections {
		paths = append(paths, c.Path)
	}
	assert.Equal(t, []string{"README.md", "docs/**/*.md"}, paths)
	assert.Contains(t, out.String(), "docs/**/*.md")

	recipeText, err := os.ReadFile(recipe)
	require.NoError(t, err)
	assert.Contains(t, string(recipeText), "# docs/: 2 Markdown files")
	assert.NotContains(t, string(recipeText), "store.db")
}

// A re-run leaves the person's collections alone and prints what no
// collection reads yet, as lines to paste and as kapi add commands.
func TestInitCmd_rerunPrintsUncoveredContent(t *testing.T) {
	app := newAppForTest(t)
	dir := t.TempDir()
	recipe := filepath.Join(dir, project.RecipeFileName)
	const own = "version: v1\nname: mine\ncollections:\n  - path: README.md\n    format: markdown\n"
	require.NoError(t, os.WriteFile(recipe, []byte(own), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Demo\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "guides"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "guides", "intro.md"), []byte("# Intro\n"), 0o644))

	cmd := NewInitCmd(app)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--dir", dir, "--agents", "none"})
	require.NoError(t, cmd.Execute())

	body, err := os.ReadFile(recipe)
	require.NoError(t, err)
	assert.Equal(t, own, string(body), "a re-run writes nothing into the recipe")
	assert.Contains(t, out.String(), `- path: "guides/*.md"`)
	assert.Contains(t, out.String(), "kapi add 'guides/*.md' --format markdown")
	assert.NotContains(t, out.String(), "kapi add 'README.md'", "a covered file is not proposed again")
}

// A folder of translations is named as left out: in the new kapi.yaml on the
// first run, and as lines to paste on a project that has one.
func TestInitCmd_namesTheTranslationsItLeavesOut(t *testing.T) {
	run := func(t *testing.T, own string) (output, recipe string) {
		t.Helper()
		app := newAppForTest(t)
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "help", "fr"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "help", "guide"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "help", "guide", "sync.md"), []byte("# Sync\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "help", "start.md"), []byte("# Start\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "help", "fr", "start.md"), []byte("# Début\n"), 0o644))
		path := filepath.Join(dir, project.RecipeFileName)
		if own != "" {
			require.NoError(t, os.WriteFile(path, []byte(own), 0o644))
		}
		cmd := NewInitCmd(app)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"--dir", dir, "--agents", "none"})
		require.NoError(t, cmd.Execute())
		body, err := os.ReadFile(path)
		require.NoError(t, err)
		return out.String(), string(body)
	}
	const lines = "  exclude:\n    - \"help/fr/**\"\n"

	out, recipe := run(t, "")
	assert.Contains(t, recipe, lines)
	assert.Contains(t, out, "help/**/*.md  markdown, 2 files\n  left out, as translations of these files:\n    help/fr/**\n")

	const own = "version: v1\nname: mine\ncollections: []\n"
	out, recipe = run(t, own)
	assert.Equal(t, own, recipe)
	assert.Contains(t, out, "add these lines under defaults: in kapi.yaml:\n")
	assert.Contains(t, out, lines)
}

func TestInitCmd_translationScaffold(t *testing.T) {
	app := newAppForTest(t)
	dir := t.TempDir()

	cmd := NewInitCmd(app)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	// --target-locale opts into the translation scaffold.
	cmd.SetArgs([]string{"--dir", dir, "--name", "my-app", "--source-locale", "en", "--target-locale", "fr"})
	require.NoError(t, cmd.Execute())

	// Recipe loads with source/target locales populated under defaults: — the
	// schema the loader actually reads (not top-level sourceLocale). The
	// translation scaffold does not bind a voice pack.
	recipe := filepath.Join(dir, project.RecipeFileName)
	p, err := project.Load(recipe)
	require.NoError(t, err)
	assert.Equal(t, "en", string(p.Defaults.SourceLanguage))
	var targets []string
	for _, l := range p.Defaults.TargetLanguages {
		targets = append(targets, string(l))
	}
	assert.Contains(t, targets, "fr")
	assert.Nil(t, p.Defaults.Voice)
}

func TestInitCmd_framework(t *testing.T) {
	app := newAppForTest(t)
	dir := t.TempDir()

	cmd := NewInitCmd(app)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--dir", dir, "--name", "demo", "--framework", "flutter", "--target-locale", "fr"})
	require.NoError(t, cmd.Execute())

	recipe := filepath.Join(dir, project.RecipeFileName)
	// The scaffolded recipe must parse and carry the framework's content mapping.
	p, err := project.Load(recipe)
	require.NoError(t, err)
	require.Len(t, p.Collections, 1)

	items := p.Collections[0].EffectiveItems()
	require.Len(t, items, 1)
	assert.Equal(t, "lib/l10n/app_en.arb", items[0].Path)
	require.NotNil(t, items[0].Format)
	assert.Equal(t, "arb", items[0].Format.Name, "ARB catalogs read with the arb format")
	assert.Equal(t, "lib/l10n/app_{lang}.arb", items[0].Target)
}

// Every built-in framework preset maps its catalogs to a format this build
// registers, with both a reader and a writer, so a recipe `kapi init
// --framework` scaffolds reads and writes its content.
func TestFrameworkPresets_MapToRegisteredFormats(t *testing.T) {
	app := newAppForTest(t)
	reg := preset.NewPresetRegistry()
	preset.RegisterBuiltins(reg)

	for _, p := range reg.ListFrameworkPresets() {
		for _, m := range p.Mappings {
			id := registry.FormatID(m.Format)
			assert.True(t, app.FormatReg.HasReader(id), "preset %s maps %s to %q, which has no reader", p.Name, m.Local, m.Format)
			assert.True(t, app.FormatReg.HasWriter(id), "preset %s maps %s to %q, which has no writer", p.Name, m.Local, m.Format)
		}
	}
}

func TestInitCmd_frameworkNeokapiI18nScaffoldsCleanLayout(t *testing.T) {
	app := newAppForTest(t)
	dir := t.TempDir()

	cmd := NewInitCmd(app)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--dir", dir, "--framework", "neokapi-i18n"})
	require.NoError(t, cmd.Execute())

	// The recipe is written and encodes the clean nested i18n/{lang} layout:
	// source in i18n/src/ and per-locale targets in i18n/{lang}/.
	recipe, err := project.Load(filepath.Join(dir, project.RecipeFileName))
	require.NoError(t, err)
	require.Len(t, recipe.Collections, 1)
	assert.Equal(t, "i18n/src/**/*.kbf.json", recipe.Collections[0].Path)
	assert.Equal(t, "i18n/{lang}/{path}.kbf.json", recipe.Collections[0].Target)
	// A voice and terms are bound by name once the project's store holds
	// them; the scaffold names no file for either.
	assert.Nil(t, recipe.Defaults.Voice)
}

func TestInitCmd_frameworkUnknown(t *testing.T) {
	app := newAppForTest(t)
	dir := t.TempDir()

	cmd := NewInitCmd(app)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--dir", dir, "--framework", "nope"})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown framework")
}

func TestInitCmd_idempotentOnExistingRecipe(t *testing.T) {
	app := newAppForTest(t)
	dir := t.TempDir()
	// Pre-create the recipe file under the fixed name init uses (kapi.yaml).
	require.NoError(t, os.WriteFile(filepath.Join(dir, project.RecipeFileName), []byte("version: v1\nname: existing\n"), 0o644))

	cmd := NewInitCmd(app)
	cmd.SetArgs([]string{"--dir", dir, "--name", "existing"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	// Idempotent: re-running init on an existing project is not an error, so
	// plugin contributions (e.g. connecting to a server) can run on top of it.
	// The recipe filename is fixed, so an existing recipe is always adopted.
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "already initialized")
}

// A scaffolded recipe carries a stable id, and the ordinary run says nothing
// about it: the recipe is where it is read.
func TestInitCmd_scaffoldWritesAStableID(t *testing.T) {
	app := newAppForTest(t)
	dir := t.TempDir()

	cmd := NewInitCmd(app)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--dir", dir, "--name", "my-app"})
	require.NoError(t, cmd.Execute())

	p, err := project.Load(filepath.Join(dir, project.RecipeFileName))
	require.NoError(t, err)
	require.NoError(t, project.ValidateID(p.ID))
	assert.Equal(t, p.ID, p.Identity())
	assert.NotContains(t, out.String(), p.ID, "an ordinary init reports the recipe, not the id")
}

// --mint-id gives an existing recipe an id, prints it, and leaves the rest of
// the file as the author wrote it. Running it again finds the id already there.
func TestInitCmd_mintID(t *testing.T) {
	app := newAppForTest(t)
	dir := t.TempDir()
	recipePath := filepath.Join(dir, project.RecipeFileName)
	const recipe = "version: v1\n# the label\nname: existing\n\ndefaults:\n  source_language: en\n"
	require.NoError(t, os.WriteFile(recipePath, []byte(recipe), 0o644))

	run := func() string {
		cmd := NewInitCmd(app)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"--dir", dir, "--mint-id"})
		require.NoError(t, cmd.Execute())
		return out.String()
	}

	first := run()
	p, err := project.Load(recipePath)
	require.NoError(t, err)
	require.NoError(t, project.ValidateID(p.ID))
	assert.Equal(t, "existing", p.Name)
	assert.Contains(t, first, p.ID)
	assert.Contains(t, first, "written to kapi.yaml")

	body, err := os.ReadFile(recipePath)
	require.NoError(t, err)
	assert.Contains(t, string(body), "# the label")
	assert.Contains(t, string(body), "name: existing")
	assert.Contains(t, string(body), "source_language: en")

	second := run()
	assert.Contains(t, second, "already set")
	after, err := os.ReadFile(recipePath)
	require.NoError(t, err)
	assert.Equal(t, string(body), string(after), "a second mint writes nothing")
}

// kapi init writes the project's rules where agents load them: .kapi/rules.md,
// holding the voice a recipe binds, loaded by one import line in AGENTS.md and
// CLAUDE.md at the root. A CLAUDE.md already there keeps its own text, and
// --no-rules-files writes nothing.
func TestInitCmd_rulesFiles(t *testing.T) {
	const packRecipe = "version: v1\nname: my-app\ndefaults:\n  source_language: en\n  voice:\n    pack: professional-b2b\n"

	tests := []struct {
		name   string
		args   []string
		recipe string
		files  map[string]string
		// want says whether the rules files are written.
		want bool
		// wantVoice is a line the root's section must carry.
		wantVoice string
	}{
		{
			name:      "a bound voice is stated in both files",
			args:      []string{"--name", "my-app"},
			recipe:    packRecipe,
			want:      true,
			wantVoice: "Voice: Professional B2B.",
		},
		{
			name:      "an existing CLAUDE.md keeps its own text",
			args:      []string{"--name", "my-app"},
			recipe:    packRecipe,
			files:     map[string]string{"CLAUDE.md": "# Rules\n"},
			want:      true,
			wantVoice: "Voice: Professional B2B.",
		},
		{
			name:   "--no-rules-files skips them",
			args:   []string{"--name", "my-app", "--no-rules-files"},
			recipe: packRecipe,
		},
		{
			name: "a scaffold with no context still names the check",
			args: []string{"--name", "my-app"},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newAppForTest(t)
			dir := t.TempDir()
			if tt.recipe != "" {
				require.NoError(t, os.WriteFile(
					filepath.Join(dir, project.RecipeFileName), []byte(tt.recipe), 0o644))
			}
			for rel, body := range tt.files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, rel), []byte(body), 0o644))
			}

			cmd := NewInitCmd(app)
			var out, errOut bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)
			cmd.SetArgs(append([]string{"--dir", dir}, tt.args...))
			require.NoError(t, cmd.Execute())
			assert.Empty(t, errOut.String(), "no warning on the happy path")

			rules, rerr := os.ReadFile(filepath.Join(dir, ".kapi", "rules.md"))
			if tt.want {
				require.NoError(t, rerr)
				assert.Contains(t, string(rules), "`kapi check <file>`")
				if tt.wantVoice != "" {
					assert.Contains(t, string(rules), tt.wantVoice)
				}
				assert.Contains(t, out.String(), "rules:  .kapi/rules.md (created)")
			} else {
				assert.True(t, os.IsNotExist(rerr), "no .kapi/rules.md is written")
			}
			for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
				body, err := os.ReadFile(filepath.Join(dir, name))
				if !tt.want {
					assert.True(t, os.IsNotExist(err), "no %s is created", name)
					continue
				}
				require.NoError(t, err)
				assert.NotContains(t, string(body), "kapi:rules", "no rules section is written into %s", name)
				assert.Contains(t, string(body), "@.kapi/rules.md\n", "%s loads the rules", name)
				if seed, ok := tt.files[name]; ok {
					assert.Equal(t, seed+"\n@.kapi/rules.md\n", string(body), "hand-written content in %s survives", name)
				}
				assert.Contains(t, out.String(), "rules:  "+name)
			}
			if !tt.want {
				assert.NotContains(t, out.String(), "rules:")
			}
		})
	}
}

// A re-run on an initialized project keeps the rules files as they are and
// says nothing about them; a voice changed in between is reflected in place.
func TestInitCmd_rulesFilesOnRerun(t *testing.T) {
	app := newAppForTest(t)
	dir := t.TempDir()
	recipe := filepath.Join(dir, project.RecipeFileName)
	require.NoError(t, os.WriteFile(recipe, []byte("version: v1\nname: my-app\ndefaults:\n  source_language: en\n  voice:\n    pack: professional-b2b\n"), 0o644))

	run := func() string {
		cmd := NewInitCmd(app)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"--dir", dir, "--name", "my-app"})
		require.NoError(t, cmd.Execute())
		return out.String()
	}

	run()
	first, err := os.ReadFile(filepath.Join(dir, ".kapi", "rules.md"))
	require.NoError(t, err)
	assert.Contains(t, string(first), "Voice: Professional B2B.")

	out := run()
	assert.Contains(t, out, "already initialized")
	assert.NotContains(t, out, "rules:", "unchanged rules files earn no line on a re-run")
	second, err := os.ReadFile(filepath.Join(dir, ".kapi", "rules.md"))
	require.NoError(t, err)
	assert.Equal(t, string(first), string(second))

	require.NoError(t, os.WriteFile(recipe, []byte("version: v1\nname: my-app\ndefaults:\n  source_language: en\n  voice:\n    pack: technical-docs\n"), 0o644))
	out = run()
	assert.Contains(t, out, "rules:  .kapi/rules.md (updated)")
	assert.NotContains(t, out, "rules:  AGENTS.md", "the hand-written files already load the rules")
	third, err := os.ReadFile(filepath.Join(dir, ".kapi", "rules.md"))
	require.NoError(t, err)
	assert.Contains(t, string(third), "Voice: Technical Documentation.")
	assert.NotContains(t, string(third), "Professional B2B")
}
