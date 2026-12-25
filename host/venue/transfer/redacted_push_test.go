package transfer

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/host/venue/source"
)

// A push of a project with a redaction rule is refused before the first
// request, by each of the three functions a push goes through: a push of
// everything, of one file no rule covers, a forced one, a dry run and a
// preview. Its rules file does not exist.
func TestARedactedProjectSendsNoRequest(t *testing.T) {
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	t.Setenv("KAPI_SERVER_TOKEN", "test-token")
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("KAPI_SERVER_URL", srv.URL)

	open := func(t *testing.T, redaction *coreproj.RedactionSpec) (*host.App, *project.Project, *source.Connector) {
		t.Helper()
		root := t.TempDir()
		reg := registry.NewFormatRegistry()
		formats.RegisterAll(reg)
		proj, err := project.InitProject(t.Context(), root, &project.Recipe{
			Version:  coreproj.CurrentVersion,
			Name:     "site",
			ID:       coreproj.NewID(),
			Defaults: coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
			Collections: []coreproj.Collection{
				{Name: "app", Content: []coreproj.ContentItem{{Path: "app.json", Format: &coreproj.FormatSpec{Name: "json"}}}},
				{Name: "legal", Redaction: redaction, Content: []coreproj.ContentItem{{Path: "legal.json", Format: &coreproj.FormatSpec{Name: "json"}}}},
			},
			Server: &project.ServerSpec{URL: project.FormatProjectURL(srv.URL, "harbour", "p1"), Stream: "main"},
		})
		require.NoError(t, err)
		for _, name := range []string{"app.json", "legal.json"} {
			require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(`{"line":"Hello"}`), 0o644))
		}
		app := &host.App{FormatReg: reg}
		conn, err := source.NewSourceConnector(t.Context(), app, proj, reg)
		require.NoError(t, err)
		t.Cleanup(func() { conn.Close() })
		return app, proj, conn
	}
	app, proj, conn := open(t, &coreproj.RedactionSpec{Enabled: true, Rules: "no-such-file.yaml"})
	require.Zero(t, asked.Load(), "opening the connector asks the server nothing")

	preview := venue.OverlayOrigin{Kind: venue.OriginPreview}
	for name, opts := range map[string]PushOptions{
		"everything":    {},
		"another file":  {Paths: []string{"app.json"}},
		"forced":        {Force: true},
		"dry run":       {DryRun: true},
		"preview":       {Preview: true, Stream: "try", Origin: preview},
		"preview dry":   {Preview: true, Stream: "try", Origin: preview, DryRun: true},
		"other stream":  {Stream: "feature"},
		"forced dry":    {Force: true, DryRun: true},
		"file, dry run": {Paths: []string{"legal.json"}, DryRun: true},
	} {
		t.Run(name, func(t *testing.T) {
			var refused *coreproj.RedactedPushError
			_, _, err := Push(t.Context(), app, proj, opts)
			require.ErrorAs(t, err, &refused, "Push")
			_, err = PushProject(t.Context(), app, proj, conn, opts)
			require.ErrorAs(t, err, &refused, "PushProject")
			_, err = conn.Push(t.Context(), connector.PushOptions{Paths: opts.Paths, Force: opts.Force, DryRun: opts.DryRun})
			require.ErrorAs(t, err, &refused, "the connector")
			assert.Equal(t, "collections[1].redaction", refused.At)
			assert.Zero(t, asked.Load(), "the server received a request")
		})
	}

	// The same project with the rule off does ask the server.
	_, _, conn = open(t, &coreproj.RedactionSpec{Enabled: false})
	_, err := conn.Push(t.Context(), connector.PushOptions{DryRun: true})
	require.NoError(t, err)
	assert.NotZero(t, asked.Load(), "a project without a rule is pushed")
}
