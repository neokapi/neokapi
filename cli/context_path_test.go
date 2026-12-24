package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/host/progresstest"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `kapi context <path>`, the by-location half of the retrieval surface, on the
// command line. These assert that the verb prints the host answer's own
// rendering rather than a second one: the `context://` MCP resources serve the
// same bytes, and the parity between the two surfaces is a test, not a
// convention.

// writeGovernedProject builds one governed collection with a voice and a
// vocabulary, plus a file no collection claims.
func writeGovernedProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}

	write("kapi.yaml", `version: v1
name: acme
defaults:
  source_language: en
  target_languages: [nb]
profiles:
  acme:
    channels: [docs]
collections:
  - name: acme-docs
    channel: acme/docs
    content:
      - path: "docs/**/*.md"
`)
	write(".kapi/voice.yaml", `name: Acme
description: Plain, exact writing.
tone:
  personality: [clear, restrained]
  formality: neutral
`)
	write(".kapi/terms.json", `{
  "schemaVersion": "1.0",
  "kind": "kapi-terms",
  "concepts": [
    {
      "id": "c-memory",
      "terms": [
        {"text": "content memory", "locale": "en", "status": "preferred"},
        {"text": "translation memory", "locale": "en", "status": "deprecated"}
      ],
      "created_at": "2026-01-01T00:00:00Z",
      "updated_at": "2026-01-01T00:00:00Z"
    }
  ]
}
`)
	write("docs/guide.md", "# Guide\n")
	readProjectContext(t, root)
	t.Chdir(root)
	return root
}

// runContext executes `kapi context` with the given arguments and returns what
// it wrote to stdout.
func runContext(t *testing.T, a *App, args ...string) string {
	t.Helper()
	out, err := runContextE(t, a, args...)
	require.NoError(t, err)
	return out
}

// runContextE is runContext for the cases where the refusal is the result.
func runContextE(t *testing.T, a *App, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "kapi"}
	AddCommandGroups(a, root)
	output.AddPersistentFlags(root.PersistentFlags())
	root.AddCommand(NewContextCmd(a))
	root.SetArgs(append([]string{"context"}, args...))
	root.SilenceUsage, root.SilenceErrors = true, true

	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	err := root.Execute()
	return out.String(), err
}

// runStore executes `kapi store` with the given arguments and returns what it
// wrote to stdout.
func runStore(t *testing.T, a *App, args ...string) string {
	t.Helper()
	out, err := runStoreE(t, a, args...)
	require.NoError(t, err)
	return out
}

// runStoreE is runStore for the cases where the refusal is the result.
func runStoreE(t *testing.T, a *App, args ...string) (string, error) {
	t.Helper()
	out, _, err := runStoreIO(t, a, args...)
	return out, err
}

// runStoreIO executes `kapi store` and returns stdout and stderr apart.
func runStoreIO(t *testing.T, a *App, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := &cobra.Command{Use: "kapi"}
	AddCommandGroups(a, root)
	output.AddPersistentFlags(root.PersistentFlags())
	root.AddCommand(NewStoreCmd(a))
	root.SetArgs(append([]string{"store"}, args...))
	root.SilenceUsage, root.SilenceErrors = true, true

	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	err = root.Execute()
	return out.String(), errOut.String(), err
}

// TestContextPath_PrintsTheHostRender is the CLI leg of the parity contract:
// the verb prints the answer's own FormatText, which is the body the
// `context://` resource serves. Two renderings of one answer is how the
// surfaces came to disagree before.
func TestContextPath_PrintsTheHostRender(t *testing.T) {
	writeGovernedProject(t)
	a := &App{}

	got := runContext(t, a, "docs/guide.md")

	cmd := host.NewEnvCommand(t.Context(), "context")
	req := host.ContextPointRequest{Path: "docs/guide.md"}
	src, cleanup := a.ContextSourcesAt(cmd, req)
	defer cleanup()
	answer, err := host.ResolveContextAt(t.Context(), src, req)
	require.NoError(t, err)

	var want bytes.Buffer
	require.NoError(t, answer.FormatText(&want))
	assert.Equal(t, want.String(), got)
}

// TestContextPath_AnswersWhatAppliesHere: the voice in force and the words to
// use there, in one document, which is the question a writer has. --explain
// adds how the answer was reached.
func TestContextPath_AnswersWhatAppliesHere(t *testing.T) {
	writeGovernedProject(t)

	got := runContext(t, &App{}, "docs/guide.md")

	assert.Contains(t, got, "# Writing docs/guide.md")
	assert.Contains(t, got, "Voice: Acme.")
	assert.Contains(t, got, "Say this, not that:\n- content memory, not \"translation memory\"")
	assert.NotContains(t, got, "Point `acme/docs`", "where the file sits is for --explain")
	assert.NotContains(t, got, "Answered from this project alone")

	explained := runContext(t, &App{}, "docs/guide.md", "--explain")
	assert.True(t, strings.HasPrefix(explained, got), "--explain adds to the answer and changes none of it")
	assert.Contains(t, explained, "Point `acme/docs`: profile `acme`, channel `docs`, collection `acme-docs`, coordinates channel=`docs`, product=`acme`.")
	assert.Contains(t, explained, "Answered from this project alone")
}

// TestContextPath_JSONIsTheSameDocument: --json is the structured rendering of
// the answer the markdown renders, so a program and a model read one thing.
func TestContextPath_JSONIsTheSameDocument(t *testing.T) {
	writeGovernedProject(t)

	raw := runContext(t, &App{}, "docs/guide.md", "--json")

	var got host.ContextAnswer
	require.NoError(t, json.Unmarshal([]byte(raw), &got))
	assert.Equal(t, "acme/docs", got.Point.Ref)
	assert.Equal(t, map[string]string{"channel": "docs", "product": "acme"}, got.Point.Coordinates)
	assert.Equal(t, host.ScopeProject, got.Scope)
	require.NotNil(t, got.Voice)
	assert.Equal(t, "Acme", got.Voice.Name)
	assert.NotEmpty(t, got.Voice.Guide, "the guidance travels in the structured shape too")
}

// TestContextPath_UnclaimedPathSaysSo: a location no collection claims is
// governed by the project default, which is an answer, and a different one
// from "no governance exists".
func TestContextPath_UnclaimedPathSaysSo(t *testing.T) {
	writeGovernedProject(t)

	got := runContext(t, &App{}, "README.md", "--explain")

	assert.Contains(t, got, "This location sits at the project's default point: no profile claims it.")
}

// TestContextPath_NoAddressShowsHelp: `kapi context` on its own is not a
// question, so it explains the two that are rather than answering neither.
func TestContextPath_NoAddressShowsHelp(t *testing.T) {
	writeGovernedProject(t)

	got := runContext(t, &App{})

	assert.Contains(t, got, "kapi context <path>")
	assert.Contains(t, got, "kapi context search <word>")
}

// writeTwoVoiceProject builds a project whose profile binds its own voice file,
// distinct from the one `defaults.voice` binds. Two voices is what makes a
// misresolved point visible: an answer at the wrong point does not merely name
// the wrong ref, it hands back the wrong guidance under the same confident
// wording. It leaves the working directory alone, since these tests choose it.
func writeTwoVoiceProject(t *testing.T) string {
	t.Helper()
	// Every root the run could otherwise inherit is pinned to a throwaway dir,
	// so a profile in the developer's own voice store can never answer here.
	// KAPI_NO_PROJECT is deliberately NOT set: discovery from cwd is half of
	// what these tests compare, and every one of them stands in a temp
	// directory, where an upward walk reaches no recipe of ours.
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
	t.Setenv("KAPI_PLUGINS_DIR", t.TempDir())

	root := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}

	write("kapi.yaml", `version: v1
name: acme
defaults:
  source_language: en
  target_languages: [nb]
profiles:
  guides:
    channels: [docs]
    voice: acme-guides
collections:
  - name: acme-guides
    channel: guides/docs
    content:
      - path: "docs/**/*.md"
`)
	write(".kapi/voice.yaml", `name: Acme Default
description: The voice at the project's default point.
`)
	write(".kapi/profiles/guides/voice.yaml", `name: Acme Guides
description: The voice the guides profile binds.
`)
	write("docs/guide.md", "# Guide\n")
	readProjectContext(t, root)
	return root
}

// foreignCwd puts the test in a directory with nothing to do with the project,
// where every caller that binds a project by -p stands: an agent runner, a CI
// step, an editor extension.
func foreignCwd(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	return dir
}

// TestContextPath_RelativePathBoundByFlagResolvesAgainstTheProject: a relative
// location named alongside -p means what the recipe means by it. Read against a
// foreign working directory it lands outside the project, and answering it from
// the default point returns another location's voice. The caller that binds by
// -p is the one that cannot see that failure.
func TestContextPath_RelativePathBoundByFlagResolvesAgainstTheProject(t *testing.T) {
	root := writeTwoVoiceProject(t)
	foreignCwd(t)

	got := runContext(t, &App{}, "docs/guide.md", "-p", root, "--explain")

	assert.Contains(t, got, "# Writing docs/guide.md")
	assert.Contains(t, got, "Point `guides/docs`: profile `guides`, channel `docs`, collection `acme-guides`, coordinates channel=`docs`, product=`guides`.")
	assert.Contains(t, got, "Voice `Acme Guides`, bound by `profiles.guides.voice`")
	assert.NotContains(t, got, "default point")
	assert.NotContains(t, got, "Acme Default")
}

// TestContextPath_FlagAndCwdAgree: the same location asked about from inside the
// project answers the same point, so -p is a way to stand somewhere rather than
// a second resolution.
func TestContextPath_FlagAndCwdAgree(t *testing.T) {
	// The runs are compared, and a run that passes host.ProgressDelay draws a
	// progress line into the output.
	progresstest.Hide(t)
	root := writeTwoVoiceProject(t)
	foreignCwd(t)
	byFlag := runContext(t, &App{}, "docs/guide.md", "-p", root)

	t.Chdir(root)
	byCwd := runContext(t, &App{}, "docs/guide.md")

	assert.Equal(t, byCwd, byFlag)
}

// TestContextPath_RelativePathFromASubdirectoryStillReadsAgainstCwd: standing in
// the tree, a relative location means what a person standing there means by it.
func TestContextPath_RelativePathFromASubdirectoryStillReadsAgainstCwd(t *testing.T) {
	root := writeTwoVoiceProject(t)
	t.Chdir(filepath.Join(root, "docs"))

	got := runContext(t, &App{}, "guide.md", "-p", root, "--explain")

	assert.Contains(t, got, "# Writing docs/guide.md")
	assert.Contains(t, got, "Point `guides/docs`: profile `guides`, channel `docs`, collection `acme-guides`, coordinates channel=`docs`, product=`guides`.")
}

// TestContextPath_LocationOutsideTheProjectIsRefused: a location the recipe's
// coordinate space does not contain has no point, and the project's default
// point is a different location's answer. Refusing says so; answering does not.
func TestContextPath_LocationOutsideTheProjectIsRefused(t *testing.T) {
	root := writeTwoVoiceProject(t)
	outside := foreignCwd(t)

	_, err := runContextE(t, &App{}, filepath.Join(outside, "elsewhere.md"), "-p", root)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "elsewhere.md is not inside this project")
	assert.Contains(t, err.Error(), "Name a location inside it")
}

// TestContextPath_EscapingRelativePathIsRefused: `../` out of the project is the
// same refusal, whichever directory the relative form was read against.
func TestContextPath_EscapingRelativePathIsRefused(t *testing.T) {
	root := writeTwoVoiceProject(t)
	foreignCwd(t)

	_, err := runContextE(t, &App{}, "../elsewhere.md", "-p", root)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not inside this project")
}

// TestContextPath_LocationInAMissingDirectoryIsRefused: a location whose
// directory does not exist is a typo, not a file anybody is about to write, so
// it is refused with the location named rather than answered from the default
// point.
func TestContextPath_LocationInAMissingDirectoryIsRefused(t *testing.T) {
	root := writeTwoVoiceProject(t)
	foreignCwd(t)

	_, err := runContextE(t, &App{}, "does/not/exist.md", "-p", root)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "does/not/exist.md does not exist, and neither does its directory does/not")
}

// TestContextPath_PlannedNewFileIsAnswered: a file that does not exist yet in a
// directory that does is a file about to be written, and is answered at the
// point it will sit at.
func TestContextPath_PlannedNewFileIsAnswered(t *testing.T) {
	root := writeTwoVoiceProject(t)
	foreignCwd(t)

	got := runContext(t, &App{}, "docs/new-page.md", "-p", root, "--explain")

	assert.Contains(t, got, "# Writing docs/new-page.md")
	assert.Contains(t, got, "Point `guides/docs`")
}

// TestContextPath_UnknownProfileIsAnError: a profile declared nowhere has no
// answer, and saying so as the answer's body would exit 0 on a typo.
func TestContextPath_UnknownProfileIsAnError(t *testing.T) {
	root := writeTwoVoiceProject(t)
	foreignCwd(t)

	_, err := runContextE(t, &App{}, "--profile", "nope", "-p", root)

	require.Error(t, err)
	assert.Contains(t, err.Error(), `no profile named "nope"`)
}

// TestContextPath_RetiredVerbNamesTheNewCommand: a verb that moved out of
// `kapi context` would otherwise read as a planned file at the project root,
// so a script still running it would get an answer for a file nobody meant,
// and exit 0. Each is refused as a usage error naming where it went, and a
// file that really has the name is still answered for as ./<name>.
func TestContextPath_RetiredVerbNamesTheNewCommand(t *testing.T) {
	root := writeGovernedProject(t)
	a := &App{}

	for verb, want := range map[string]string{
		"import":   "kapi context import moved: use kapi store import",
		"export":   "use kapi store export",
		"rebuild":  "use kapi store rebuild",
		"locales":  "use kapi store locales",
		"observe":  "use kapi context note",
		"correct":  "kapi context note --from",
		"withdraw": "kapi context note --withdraw",
		"keep":     "kapi context review --keep",
		"drop":     "kapi context review --drop",
		"widen":    "--widen-to",
		"digest":   "use kapi context review",
		"revert":   "kapi context reset --before",
		"pull":     "kapi context sync --no-push",
		"push":     "use kapi context sync",
		"settle":   "kapi context sync --merged",
		"backend":  "kapi context sync --status",
	} {
		_, err := runContextE(t, a, verb)
		require.Errorf(t, err, "kapi context %s", verb)
		assert.Containsf(t, err.Error(), want, "kapi context %s", verb)
		assert.Equalf(t, host.ExitUsage, host.ExitCode(nil, err), "kapi context %s exits 2", verb)
	}

	require.NoError(t, os.WriteFile(filepath.Join(root, "import"), []byte("Import notes.\n"), 0o644))
	assert.Contains(t, runContext(t, a, "./import"), "# Writing import")
	_, err := runContextE(t, a, "import")
	require.Error(t, err, "the bare verb stays refused when a file has its name")
}

// kapi context sync refuses a recipe whose server block has its earlier key,
// and prints nothing about where the context is shared.
func TestContextSync_RefusesARetiredServerKey(t *testing.T) {
	recipe := writeRecipe(t, "version: v1\nbowrain:\n  url: https://bowrain.example/acme/p123\n")
	a := &App{}
	for _, args := range [][]string{
		{"sync", "--status"},
		{"sync", "--status", "--json"},
		{"sync", "--no-push"},
		{"sync"},
	} {
		out, err := runContextE(t, a, append(args, "-p", recipe)...)
		require.ErrorContainsf(t, err, "bowrain: is no longer a recipe key. Use server", "kapi context %v", args)
		assert.Emptyf(t, out, "kapi context %v", args)
	}
}
