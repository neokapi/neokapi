package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/ref/refcache"
	"github.com/neokapi/neokapi/core/registry"
	bowrainconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newServerProject scaffolds a project whose recipe carries the given server
// block, with one JSON content entry on disk.
func newServerProject(t *testing.T, server *bproject.ServerSpec, content []coreproj.Collection) (*bproject.Project, *registry.FormatRegistry) {
	t.Helper()
	root := t.TempDir()

	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)

	if content == nil {
		content = []coreproj.Collection{
			{Path: "locales/en.json", Format: &coreproj.FormatSpec{Name: "json"}},
		}
	}
	recipe := &bproject.Recipe{
		Defaults: coreproj.Defaults{
			SourceLanguage:  "en",
			TargetLanguages: []model.LocaleID{"fr"},
		},
		Collections: content,
		Server:      server,
	}
	proj, err := bproject.InitProject(t.Context(), root, recipe)
	require.NoError(t, err)

	abs := filepath.Join(root, "locales", "en.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
	require.NoError(t, os.WriteFile(abs, []byte(`{"greeting":"Hello","farewell":"Goodbye"}`), 0o644))

	return proj, reg
}

func TestNewSourceConnector_RequiresServerBlock(t *testing.T) {
	proj, reg := newDiffTestProject(t, `{"greeting":"Hello"}`)

	_, err := NewSourceConnector(t.Context(), &host.App{}, proj, reg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "server")
}

func TestNewSourceConnector_RequiresProjectID(t *testing.T) {
	proj, reg := newServerProject(t, &bproject.ServerSpec{URL: "https://bowrain.example"}, nil)

	_, err := NewSourceConnector(t.Context(), &host.App{}, proj, reg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project ID")
}

func TestNewSourceConnector_ClaimTokenFromCache(t *testing.T) {
	proj, reg := newServerProject(t, &bproject.ServerSpec{
		URL:    "https://bowrain.example/projects/proj123",
		Stream: "main",
	}, nil)

	// A persisted claim token must be enough to construct the connector —
	// no keychain or auth.json involved.
	cache := bproject.LoadSyncCache(proj.Layout)
	cache.ClaimToken = "clm_test"
	cache.ServerURL, cache.ProjectID = "https://bowrain.example", "proj123"
	require.NoError(t, cache.Save(proj.Layout))

	conn, err := NewSourceConnector(t.Context(), &host.App{}, proj, reg)
	require.NoError(t, err)
	defer conn.Close()

	assert.Equal(t, "bowrain-source", conn.ID())
	assert.NotEmpty(t, conn.Name())
	assert.Equal(t, "main", conn.stream)
	t.Logf("KAPI_PROJECT_CONNECTOR %s %s", conn.ID(), conn.Category())
}

// TestSyncCache_Persistence covers the round-trip the connector relies on:
// the claim token and the per-file block hashes survive Save + reload. Where
// the stream stands is not here — that is the freshness ref, in its own
// destination-keyed file.
func TestSyncCache_Persistence(t *testing.T) {
	proj, _ := newDiffTestProject(t, `{"greeting":"Hello"}`)

	cache := bproject.LoadSyncCache(proj.Layout)
	cache.ClaimToken = "clm_persist"
	cache.Files["locales/en.json"] = &bproject.FileCache{Blocks: map[string]string{"b1": "h1"}}
	require.NoError(t, cache.Save(proj.Layout))

	reloaded := bproject.LoadSyncCache(proj.Layout)
	assert.Equal(t, "clm_persist", reloaded.ClaimToken)
	require.Contains(t, reloaded.Files, "locales/en.json")
	assert.Equal(t, "h1", reloaded.Files["locales/en.json"].Blocks["b1"])

	refs := refcache.Load(proj.Layout, "https://bowrain.example", "proj123")
	refs.Consume("main", 42)
	require.NoError(t, refs.Save(proj.Layout))
	assert.Equal(t, int64(42),
		refcache.Load(proj.Layout, "https://bowrain.example", "proj123").Ref("main").Content)
}

// TestListFiles_ContentIteration covers content iteration with the unified
// Recipe type: the connector lists exactly the files the recipe's content
// entries match, with their resolved format.
func TestListFiles_ContentIteration(t *testing.T) {
	proj, reg := newDiffTestProject(t, `{"greeting":"Hello"}`)

	conn := mustLocalConnector(t, &host.App{}, proj, reg)
	defer conn.Close()

	files, err := conn.ListFiles(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, "locales/en.json", files[0].Path)
	assert.Equal(t, "json", files[0].Format)
}

func TestResolveTargetPath(t *testing.T) {
	tests := []struct {
		name    string
		content []coreproj.Collection
		item    string
		locale  string
		want    string
	}{
		{
			name: "an item with no target has no destination",
			content: []coreproj.Collection{
				{Path: "locales/en.json", Format: &coreproj.FormatSpec{Name: "json"}},
			},
			item:   "locales/en.json",
			locale: "fr",
			want:   "",
		},
		{
			name: "a lang template maps the source file",
			content: []coreproj.Collection{
				{Path: "locales/en.json", Target: "locales/{lang}.json", Format: &coreproj.FormatSpec{Name: "json"}},
			},
			item:   "locales/en.json",
			locale: "fr",
			want:   "locales/fr.json",
		},
		{
			// The pull maps targets with the same vocabulary the local
			// engine uses (project.ResolveTargetPath) — a directory-mirror
			// is {relpath}, not a glob-shaped target.
			name: "lang pattern mirrors the subtree",
			content: []coreproj.Collection{
				{Path: "src/{lang}/**/*.json", Target: "src/{lang}/{relpath}", Format: &coreproj.FormatSpec{Name: "json"}},
			},
			item:   "src/en/foo/bar.json",
			locale: "fr",
			want:   "src/fr/foo/bar.json",
		},
		{
			name: "filename token maps a name-preserving target",
			content: []coreproj.Collection{
				{Path: "locales/en.json", Target: "out/{lang}/{filename}", Format: &coreproj.FormatSpec{Name: "json"}},
			},
			item:   "locales/en.json",
			locale: "fr",
			want:   "out/fr/en.json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			reg := registry.NewFormatRegistry()
			formats.RegisterAll(reg)

			recipe := &bproject.Recipe{
				Defaults: coreproj.Defaults{
					SourceLanguage:  "en",
					TargetLanguages: []model.LocaleID{"fr"},
				},
				Collections: tt.content,
			}
			proj, err := bproject.InitProject(t.Context(), root, recipe)
			require.NoError(t, err)

			conn := mustLocalConnector(t, &host.App{}, proj, reg)
			defer conn.Close()

			assert.Equal(t, tt.want, conn.resolveTargetPath(tt.item, tt.locale))
		})
	}
}

// TestStatus_CountsPendingPushAndPull covers Status end to end: local blocks
// not in the sync cache count as pending pushes, and a server with rich pull
// blocks past the cursor counts as pending pulls.
func TestStatus_CountsPendingPushAndPull(t *testing.T) {
	srv := pullTestServer(t, "proj123", []string{"fr"}, 7)
	conn := newPullTestConnector(t, srv, []string{"fr"}, 5)
	defer conn.Close()

	status, err := conn.Status(context.Background())
	require.NoError(t, err)

	assert.Equal(t, "bowrain-source", status.ConnectorID)
	assert.Equal(t, 1, status.FileCount)
	assert.Equal(t, 2, status.ItemCount, "two blocks scanned from locales/en.json")
	assert.Equal(t, 2, status.PendingPush, "nothing in the sync cache yet, both blocks pending")
	assert.Equal(t, 2, status.PendingPull, "server reports two blocks past the cursor")
	assert.Positive(t, status.WordCount)
}

// TestStatus_CleanAfterSeededCache is the quiet-state counterpart: with the
// cache seeded from the current scan and no cursor, nothing is pending.
func TestStatus_CleanAfterSeededCache(t *testing.T) {
	srv := pullTestServer(t, "proj123", []string{"fr"}, 7)
	conn := newPullTestConnector(t, srv, []string{"fr"}, 0)
	defer conn.Close()

	seedCacheFromScan(t, conn.project, conn.formatReg, nil)
	conn.cache = bproject.LoadSyncCache(conn.project.Layout)

	status, err := conn.Status(context.Background())
	require.NoError(t, err)
	assert.Zero(t, status.PendingPush)
	assert.Zero(t, status.PendingPull, "cursor 0 means no remote probe")
}

// TestPush_DryRunAndUpToDate covers the push paths that need no Merkle
// endpoints: a dry run reports what would be pushed without contacting the
// server, and a fully cached project (with no cursor) reports up to date.
func TestPush_DryRunAndUpToDate(t *testing.T) {
	srv := pullTestServer(t, "proj123", []string{"fr"}, 7)
	conn := newPullTestConnector(t, srv, []string{"fr"}, 0)
	defer conn.Close()

	dry, err := conn.Push(context.Background(), bowrainconn.PushOptions{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, 2, dry.BlocksPushed)
	assert.Equal(t, 1, dry.FilesScanned)
	assert.Positive(t, dry.WordCount)

	seedCacheFromScan(t, conn.project, conn.formatReg, nil)
	conn.cache = bproject.LoadSyncCache(conn.project.Layout)

	res, err := conn.Push(context.Background(), bowrainconn.PushOptions{})
	require.NoError(t, err)
	assert.Zero(t, res.BlocksPushed)
	assert.Equal(t, 1, res.FilesScanned)
}

// TestDetectFormat_CompoundExtension pins the reader-parity contract for
// KBF catalogs: a recipe item with no declared format must resolve ".kbf.json"
// to the KBF reader — the same reader the review path uses — not the generic
// JSON reader filepath.Ext's ".json" suffix selects. Two readers for one item
// means two identity vocabularies, and a decision recorded on a KBF unit could
// never join its server block.
func TestDetectFormat_CompoundExtension(t *testing.T) {
	root := t.TempDir()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)

	recipe := &bproject.Recipe{
		Defaults: coreproj.Defaults{
			SourceLanguage:  "en",
			TargetLanguages: []model.LocaleID{"nb"},
		},
		Collections: []coreproj.Collection{
			// No format: — detection must resolve it, exactly as the
			// dogfood recipe leaves its catalog items.
			{Path: "i18n/**/*.kbf.json"},
		},
	}
	proj, err := bproject.InitProject(t.Context(), root, recipe)
	require.NoError(t, err)

	abs := filepath.Join(root, "i18n", "en.kbf.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
	require.NoError(t, os.WriteFile(abs, []byte(`{"kind":"kapi-block-format","blocks":[]}`), 0o644))

	conn := mustLocalConnector(t, &host.App{}, proj, reg)
	defer conn.Close()

	assert.Equal(t, "kbf", conn.detectFormat(abs),
		"a compound suffix must out-rank its tail: .kbf.json is the KBF reader, not json")
}
