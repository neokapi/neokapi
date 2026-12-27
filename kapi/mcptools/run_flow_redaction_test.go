package mcptools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// A project flow run over MCP redacts the file it runs over under the policy
// that governs that file. Here only the legal collection declares one, and
// the flow's redact step names no rules, so the provider never reads the
// name the collection withholds.
func TestHandleRunFlowRedactsUnderTheFilesCollectionPolicy(t *testing.T) {
	t.Setenv("KAPI_NO_PROJECT", "1")
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
	for _, vars := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "MISTRAL_API_KEY"} {
		t.Setenv(vars, "")
	}

	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	write(project.RecipeFileName, "version: v1\nname: mcp-redact\ndefaults:\n  source_language: en\n  target_languages: [fr]\n"+
		"flows:\n  secure:\n    steps:\n      - tool: redact\n      - tool: translate\n        config:\n          provider: demo\n      - tool: unredact\n"+
		"collections:\n"+
		"  - name: legal\n    redaction:\n      enabled: true\n      rules: legal.yaml\n      detectors: [rules]\n    content:\n      - path: \"legal/*.json\"\n"+
		"  - name: docs\n    content:\n      - path: \"docs/*.json\"\n")
	write("legal.yaml", "version: v1\nrules:\n  - term: Project Nightfall\n    category: product\n")
	write("legal/memo.json", `{"line": "Ada Lovelace leads Project Nightfall."}`+"\n")

	var (
		mu   sync.Mutex
		sent strings.Builder
	)
	remove := aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) {
		mu.Lock()
		defer mu.Unlock()
		for _, m := range ex.Messages {
			sent.WriteString(m.Text())
			sent.WriteString("\n")
		}
	})
	t.Cleanup(remove)

	a := testApp()
	_, _, err := handleRunFlow(t.Context(), a, RunFlowInput{
		FlowName:   "secure",
		Project:    filepath.Join(dir, project.RecipeFileName),
		TargetLang: "fr",
		Path:       filepath.Join(dir, "legal", "memo.json"),
		OutputPath: filepath.Join(dir, "legal", "memo.fr.json"),
	})
	require.NoError(t, err)

	mu.Lock()
	got := sent.String()
	mu.Unlock()
	require.Contains(t, got, "Ada Lovelace leads", "the run asked the provider about the block")
	assert.NotContains(t, got, "Project Nightfall", "the legal collection's policy withholds the name")
}

// A project flow that holds texts back holds them over MCP too: the text with a
// word the project's rules forbid is never sent, and the other one is.
func TestHandleRunFlowHoldsAForbiddenWord(t *testing.T) {
	t.Setenv("KAPI_NO_PROJECT", "1")
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")

	dir := t.TempDir()
	for rel, body := range map[string]string{
		project.RecipeFileName: "version: v1\nname: mcp-hold\ndefaults:\n  source_language: en\n  target_languages: [fr]\n" +
			"flows:\n  ready:\n    steps:\n      - tool: translate-after\n      - tool: translate\n        config:\n          provider: demo\n" +
			"collections:\n  - name: docs\n    path: docs/*.json\n",
		".kapi/voice.yaml": "name: Plain\nterms:\n  - term: account\n    replacement: profile\n",
		"docs/en.json":     `{"first": "Alpha greets you.", "second": "The account of Alpha."}`,
	} {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	recipe := filepath.Join(dir, project.RecipeFileName)
	a := testApp()
	importer := &host.App{}
	importer.InitRegistries()
	importer.ActAs(host.TestPerson)
	t.Cleanup(importer.Shutdown)
	_, err := importer.ImportProjectContext(t.Context(), recipe, host.ContextImportRequest{})
	require.NoError(t, err)

	var (
		mu   sync.Mutex
		sent strings.Builder
	)
	t.Cleanup(aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) {
		mu.Lock()
		defer mu.Unlock()
		for _, m := range ex.Messages {
			sent.WriteString(m.Text() + "\n")
		}
	}))
	_, _, err = handleRunFlow(t.Context(), a, RunFlowInput{
		FlowName: "ready", Project: recipe, TargetLang: "fr",
		Path: filepath.Join(dir, "docs", "en.json"), OutputPath: filepath.Join(dir, "docs", "fr.json"),
	})
	require.NoError(t, err)
	mu.Lock()
	defer mu.Unlock()
	assert.Contains(t, sent.String(), "Alpha greets you.")
	assert.NotContains(t, sent.String(), "The account of Alpha.")
}

// A built-in flow over MCP applies the redaction policy of the project the call
// is for, whichever project the server started in.
func TestHandleRunFlowBuiltInRedactsUnderTheProjectOfTheCall(t *testing.T) {
	const page = `{"line": "Ada Lovelace leads Project Nightfall."}` + "\n"
	write := func(t *testing.T, redaction string) string {
		t.Helper()
		dir := t.TempDir()
		for rel, body := range map[string]string{
			project.RecipeFileName: "version: v1\nname: mcp-builtin\ndefaults:\n  source_language: en\n  target_languages: [fr]\n" + redaction +
				"  tools:\n    translate:\n      provider: demo\ncollections:\n  - name: docs\n    path: docs/*.json\n",
			"redact.yaml":    "version: v1\nrules:\n  - term: Project Nightfall\n    category: product\n",
			"docs/memo.json": page,
		} {
			path := filepath.Join(dir, filepath.FromSlash(rel))
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		}
		return dir
	}
	const policy = "  redaction:\n    enabled: true\n    rules: redact.yaml\n"
	for name, tc := range map[string]struct {
		start string // the policy of the project the server started in
		call  string // the policy of the project of the call
		flow  string
		stops string
	}{
		"no start project":                {"none", policy, "secure-translate", ""},
		"a start project without policy":  {"", policy, "secure-translate", ""},
		"translate stops":                 {"", policy, "translate", "run: kapi run secure-translate"},
		"secure-translate without policy": {policy, "", "secure-translate", "there are none for"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("KAPI_NO_PROJECT", "1")
			t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
			t.Setenv("KAPI_DATA_DIR", t.TempDir())
			t.Setenv("XDG_DATA_HOME", t.TempDir())
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
			for _, vars := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "MISTRAL_API_KEY"} {
				t.Setenv(vars, "")
			}
			var (
				mu   sync.Mutex
				sent strings.Builder
			)
			t.Cleanup(aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) {
				mu.Lock()
				defer mu.Unlock()
				for _, m := range ex.Messages {
					sent.WriteString(m.Text() + "\n")
				}
			}))

			a := testApp()
			if tc.start != "none" {
				start := filepath.Join(write(t, tc.start), project.RecipeFileName)
				proj, err := project.Load(start)
				require.NoError(t, err)
				a.ProjectContext = project.NewProjectContext(proj, start)
			}
			dir := write(t, tc.call)
			out := filepath.Join(dir, "docs", "memo.fr.json")
			_, _, err := handleRunFlow(t.Context(), a, RunFlowInput{
				FlowName: tc.flow, Project: filepath.Join(dir, project.RecipeFileName), TargetLang: "fr",
				Path: filepath.Join(dir, "docs", "memo.json"), OutputPath: out,
			})
			mu.Lock()
			defer mu.Unlock()
			if tc.stops != "" {
				require.ErrorContains(t, err, tc.stops)
				assert.Empty(t, sent.String(), "the provider is not asked")
				assert.NoFileExists(t, out)
				return
			}
			require.NoError(t, err)
			require.Contains(t, sent.String(), "Ada Lovelace leads", "the run asked the provider about the block")
			assert.NotContains(t, sent.String(), "Project Nightfall")
			raw, err := os.ReadFile(out)
			require.NoError(t, err)
			assert.Contains(t, string(raw), "Project Nightfall", "the output carries the name again")
		})
	}
}
