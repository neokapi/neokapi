package commands

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/host/venue/source"
	"github.com/neokapi/neokapi/host/venue/transfer"
)

// Every command that would push a project with a redaction rule refuses before
// the first request, and before it takes the server's identity into kapi.yaml
// or runs a pre-push automation.
func TestARedactedProjectIsNotPushed(t *testing.T) {
	isolateKapi(t)
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	t.Setenv("KAPI_SERVER_TOKEN", "test-token")
	srv, asked := countingVenue(t)
	t.Setenv("KAPI_SERVER_URL", srv.URL)
	root := serverRecipe(t, srv.URL, "harbour", "rest01", "")
	recipe := filepath.Join(root, coreproj.RecipeFileName)
	data, err := os.ReadFile(recipe)
	require.NoError(t, err)
	data = append(data, []byte("collections:\n  - name: legal\n    redaction: {enabled: true, rules: no-such-file.yaml}\n    content: [{path: legal.json, format: {name: json}}]\n")...)
	require.NoError(t, os.WriteFile(recipe, data, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "legal.json"), []byte(`{"line":"Hello"}`), 0o644))
	proj, err := project.Load(root)
	require.NoError(t, err)

	automationApp(t)
	run := func(args ...string) error {
		t.Cleanup(func() { pushDryRun, pushPreview, pushStream, upLocal = false, false, "", false })
		_, err := runPluginCommand(t, append(args, "-p", root)...)
		return err
	}
	for name, push := range map[string]func() error{
		"push":           func() error { return run("push") },
		"push --dry-run": func() error { return run("push", "--dry-run") },
		"push --preview": func() error { return run("push", "--preview", "--stream", "try") },
		"up":             func() error { return run("server-up") },
		"up --local":     func() error { return run("server-up", "--local") },
		"context sync": func() error {
			_, err := app.SyncProjectContext(t.Context(), host.ContextSyncRequest{Project: recipe})
			return err
		},
		"push from an automation": func() error {
			c := &cobra.Command{}
			c.SetContext(t.Context())
			return executeLocalAction(c, project.ActionConfig{Type: project.ActionPush}, proj)
		},
		"the push the daemon and the MCP tool run": func() error {
			c := &cobra.Command{}
			c.SetContext(t.Context())
			conn, err := source.NewSourceConnector(t.Context(), app, proj, app.FormatReg)
			require.NoError(t, err)
			defer conn.Close()
			_, err = PushProject(c, proj, conn, transfer.PushOptions{})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			pushDryRun, pushPreview, pushStream, upLocal = false, false, "", false
			var refused *coreproj.RedactedPushError
			require.ErrorAs(t, push(), &refused)
			assert.Zero(t, asked.Load(), "the server received a request")
			now, err := os.ReadFile(recipe)
			require.NoError(t, err)
			assert.Equal(t, string(data), string(now), "kapi.yaml is as it was")
		})
	}
}
