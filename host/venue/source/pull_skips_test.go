package source

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/ref/refcache"
	"github.com/neokapi/neokapi/core/registry"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// skipsFixture is a checkout with two collections, and a server that holds
// translations for four items. docs/en/guide.md is here. docs/en/gone.md is
// not, while another file under its pattern is. The app catalogs are not
// here at all: no file matches their pattern, as when this checkout did not
// generate them.
func skipsFixture(t *testing.T) (*Connector, string) {
	t.Helper()
	root := t.TempDir()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	guide := filepath.Join(root, "docs", "en", "guide.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(guide), 0o755))
	require.NoError(t, os.WriteFile(guide, []byte("Hello.\n"), 0o644))

	var blocks []apiclient.SyncBlock
	mux := http.NewServeMux()
	metaPath := "/api/v1/projects/proj123"
	mux.HandleFunc(metaPath, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.ProjectMetadata{ID: "proj123", DefaultSourceLanguage: "en", TargetLanguages: []string{"fr"}})
	})
	mux.HandleFunc(metaPath+"/sync/main/pull", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.RichPullResponse{Cursor: 42, Blocks: blocks})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	proj, err := bproject.InitProject(t.Context(), root, &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []coreproj.Collection{
			{Name: "docs", Path: "docs/en/*.md", Target: "docs/{lang}/{filename}", Format: &coreproj.FormatSpec{Name: "markdown"}},
			{Name: "app", Path: "app/i18n/*.json", Target: "app/i18n-{lang}/{filename}", Format: &coreproj.FormatSpec{Name: "json"}},
		},
		Server: &bproject.ServerSpec{URL: srv.URL + "/projects/proj123", Stream: "main"},
	})
	require.NoError(t, err)
	client := apiclient.NewProjectBearerClient(srv.URL, "proj123", "test-token")
	client.SetStream("main")
	conn := &Connector{
		app: testApp(t), project: proj, client: client, formatReg: reg,
		cache: bproject.LoadSyncCache(proj.Layout), refs: refcache.Load(proj.Layout, config.NormalizeServerURL(srv.URL), "proj123"),
		stream: "main", maxBatch: 1000,
	}
	t.Cleanup(func() { _ = conn.Close() })

	// Each item's block is the guide's, so the guide's translation matches
	// the block a read of it finds.
	local, err := conn.readBlocks(context.Background(), guide, "markdown")
	require.NoError(t, err)
	require.Len(t, local, 1)
	local[0].SetTargetRuns("fr", []model.Run{{Text: &model.TextRun{Text: "Bonjour."}}})
	for _, item := range []string{"docs/en/guide.md", "docs/en/gone.md", "app/i18n/home.json", "app/i18n/menu.json"} {
		blocks = append(blocks, apiclient.BlockToSyncBlock(local[0], item))
	}
	return conn, root
}

// A pull names each item whose source is not here, with its collection and
// why: a pattern that matched no file, or a file gone from under a pattern
// that still matches others.
func TestPull_NamesEachSkippedItemWithItsCollectionAndReason(t *testing.T) {
	conn, root := skipsFixture(t)

	res, err := conn.Pull(context.Background(), venueconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, 4, res.BlocksPulled)
	assert.Equal(t, 3, res.ItemsRetired)
	assert.ElementsMatch(t, []venueconn.SkippedItem{
		{Item: "docs/en/gone.md", Language: "fr", Collection: "docs", Reason: venueconn.SkipGone},
		{Item: "app/i18n/home.json", Language: "fr", Collection: "app", Reason: venueconn.SkipNoMatch},
		{Item: "app/i18n/menu.json", Language: "fr", Collection: "app", Reason: venueconn.SkipNoMatch},
	}, res.Skipped)
	assert.FileExists(t, filepath.Join(root, "docs", "fr", "guide.md"))
	assert.EqualValues(t, 42, conn.refs.Ref("main").Content, "a pull of every collection moves the position")
}

// The skips are reported once per collection and reason, not once per item
// and language.
func TestPullSkips_ReportsOneLinePerCollectionAndReason(t *testing.T) {
	s := &pullSkips{items: []venueconn.SkippedItem{
		{Item: "app/i18n/home.json", Language: "fr", Collection: "app", Reason: venueconn.SkipNoMatch},
		{Item: "app/i18n/home.json", Language: "nb", Collection: "app", Reason: venueconn.SkipNoMatch},
		{Item: "app/i18n/menu.json", Language: "fr", Collection: "app", Reason: venueconn.SkipNoMatch},
		{Item: "docs/en/gone.md", Language: "fr", Collection: "docs", Reason: venueconn.SkipGone},
	}}
	var out bytes.Buffer
	got := s.report(&out)
	assert.Len(t, got, 4)
	assert.Equal(t,
		"pull: skipped 2 item(s) of collection app in 2 language(s): no file in this checkout matches their pattern, as for files this checkout did not generate; the server keeps them\n"+
			"pull: skipped 1 item(s) of collection docs in 1 language(s): the server still holds them, and other files under their pattern are here, so their source files are gone from this checkout\n",
		out.String())
}

// A pull that names a collection writes only its files and skips only its
// items, and it leaves the checkout's position where it was, so a later pull
// of every collection still writes the others.
func TestPull_ACollectionPullWritesOnlyItsFilesAndKeepsThePosition(t *testing.T) {
	conn, root := skipsFixture(t)

	res, err := conn.Pull(context.Background(), venueconn.PullOptions{Collections: []string{"docs"}})
	require.NoError(t, err)
	assert.Equal(t, 2, res.BlocksPulled, "only the docs blocks are counted")
	assert.Equal(t, []venueconn.SkippedItem{
		{Item: "docs/en/gone.md", Language: "fr", Collection: "docs", Reason: venueconn.SkipGone},
	}, res.Skipped)
	assert.FileExists(t, filepath.Join(root, "docs", "fr", "guide.md"))
	assert.Zero(t, conn.refs.Ref("main").Content, "a pull of some collections leaves the position")
}

// A collection the recipe does not declare is refused, with the ones it does.
func TestPull_RefusesACollectionTheRecipeDoesNotDeclare(t *testing.T) {
	conn, root := skipsFixture(t)

	_, err := conn.Pull(context.Background(), venueconn.PullOptions{Collections: []string{"site"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `no collection named "site". It declares: app, docs`)
	assert.NoFileExists(t, filepath.Join(root, "docs", "fr", "guide.md"))
}
