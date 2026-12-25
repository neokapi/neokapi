package source

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/ref/refcache"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// TestPull_AnInlineCodeKeepsItsCode pins that a pull lands the runs the
// server holds, inline codes included: the translation of a Markdown
// paragraph with bold text keeps the bold, and the translation's file is
// written from the source's skeleton through the change service.
func TestPull_AnInlineCodeKeepsItsCode(t *testing.T) {
	const source = "# Title\n\nHello **world** today.\n"
	root := t.TempDir()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)

	srcPath := filepath.Join(root, "docs", "en", "guide.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(srcPath), 0o755))
	require.NoError(t, os.WriteFile(srcPath, []byte(source), 0o644))

	var pulled []apiclient.SyncBlock
	mux := http.NewServeMux()
	metaPath := "/api/v1/projects/proj123"
	mux.HandleFunc(metaPath, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.ProjectMetadata{ID: "proj123", DefaultSourceLanguage: "en", TargetLanguages: []string{"fr"}})
	})
	mux.HandleFunc(metaPath+"/sync/main/pull", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.RichPullResponse{Cursor: 42, Blocks: pulled})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	proj, err := bproject.InitProject(t.Context(), root, &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []coreproj.Collection{
			{Path: "docs/en/guide.md", Target: "docs/{lang}/guide.md", Format: &coreproj.FormatSpec{Name: "markdown"}},
		},
		Server: &bproject.ServerSpec{URL: srv.URL + "/projects/proj123", Stream: "main"},
	})
	require.NoError(t, err)
	serverURL := config.NormalizeServerURL(srv.URL)
	client := apiclient.NewProjectBearerClient(srv.URL, "proj123", "test-token")
	client.SetStream("main")
	conn := &Connector{
		app: testApp(t), project: proj, client: client, formatReg: reg,
		cache: bproject.LoadSyncCache(proj.Layout), refs: refcache.Load(proj.Layout, serverURL, "proj123"),
		stream: "main", maxBatch: 1000,
	}
	defer conn.Close()

	// The server's translation is the source's runs with French text, so it
	// carries the source's bold code as a reader of the file finds it.
	french := map[string]string{"Title": "Titre", "Hello ": "Bonjour ", "world": "le monde", " today.": " aujourd'hui."}
	local, err := conn.readBlocks(context.Background(), srcPath, "markdown")
	require.NoError(t, err)
	for _, b := range local {
		if !b.Translatable {
			continue
		}
		var runs []model.Run
		for _, r := range b.SourceRuns() {
			if r.Text != nil {
				fr, ok := french[r.Text.Text]
				require.True(t, ok, "no French for %q", r.Text.Text)
				r = model.Run{Text: &model.TextRun{Text: fr}}
			}
			runs = append(runs, r)
		}
		b.SetTargetRuns("fr", runs)
		pulled = append(pulled, apiclient.BlockToSyncBlock(b, "docs/en/guide.md"))
	}
	require.Len(t, pulled, 2)

	res, err := conn.Pull(context.Background(), venueconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, res.FilesWritten)
	got, err := os.ReadFile(filepath.Join(root, "docs", "fr", "guide.md"))
	require.NoError(t, err)
	assert.Equal(t, "# Titre\n\nBonjour **le monde** aujourd'hui.\n", string(got))
}

// TestPull_ABlockScalarTranslationKeepsItsEnding pins that a pull lands a
// translation whose ending differs from its source's. The source is a YAML
// literal block scalar, which ends in a line break, and the server holds the
// translation without one. The translation's file already holds the same
// words with the line break. The pull writes the strip indicator, a read of
// the file gives the translation as the server holds it, and a second pull of
// the same translation succeeds and leaves the file as it is.
func TestPull_ABlockScalarTranslationKeepsItsEnding(t *testing.T) {
	const (
		base   = "scripts/gen-refs/nativedocs"
		item   = base + "/tools/script.yaml"
		source = "description: Run a user-supplied ES5 JavaScript script over each part.\n" +
			"parameters:\n" +
			"  script_file:\n" +
			"    description: Path to a JavaScript file.\n" +
			"    help: |\n" +
			"      Path to a `.js` file to load and run, used when `source` is `file`.\n" +
			"      Required in that mode. In a recipe, a relative path is read from the\n" +
			"      project root, the directory that holds `kapi.yaml`.\n" +
			"    values: \"file path\"\n"
		heldHelp = "Sti til en `.js`-fil som skal lastes inn og kjøres når `source` er `file`.\n" +
			"Påkrevd i denne modusen.\n"
		translation = "description: Kjør et brukerspesifisert ES5 JavaScript-skript på hver del.\n" +
			"parameters:\n" +
			"  script_file:\n" +
			"    description: Bane til en JavaScript-fil.\n" +
			"    help: |%s\n" +
			"      Sti til en `.js`-fil som skal lastes inn og kjøres når `source` er `file`.\n" +
			"      Påkrevd i denne modusen.\n" +
			"    values: \"filbane\"\n"
	)
	root := t.TempDir()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)

	srcPath := filepath.Join(root, filepath.FromSlash(item))
	nbPath := filepath.Join(root, filepath.FromSlash(base), "nb", "tools", "script.yaml")
	for path, body := range map[string]string{srcPath: source, nbPath: fmt.Sprintf(translation, "")} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	}

	var pulled []apiclient.SyncBlock
	mux := http.NewServeMux()
	metaPath := "/api/v1/projects/proj123"
	mux.HandleFunc(metaPath, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.ProjectMetadata{ID: "proj123", DefaultSourceLanguage: "en", TargetLanguages: []string{"nb"}})
	})
	mux.HandleFunc(metaPath+"/sync/main/pull", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.RichPullResponse{Cursor: 42, Blocks: pulled})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	proj, err := bproject.InitProject(t.Context(), root, &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}},
		Collections: []coreproj.Collection{{
			Name: "reference", Base: base,
			Content: []coreproj.ContentItem{{Path: "*/*.yaml", Target: "{lang}/{path}.yaml", Format: &coreproj.FormatSpec{Name: "yaml"}}},
		}},
		Server: &bproject.ServerSpec{URL: srv.URL + "/projects/proj123", Stream: "main"},
	})
	require.NoError(t, err)
	serverURL := config.NormalizeServerURL(srv.URL)
	client := apiclient.NewProjectBearerClient(srv.URL, "proj123", "test-token")
	client.SetStream("main")
	conn := &Connector{
		app: testApp(t), project: proj, client: client, formatReg: reg,
		cache: bproject.LoadSyncCache(proj.Layout), refs: refcache.Load(proj.Layout, serverURL, "proj123"),
		stream: "main", maxBatch: 1000,
	}
	defer conn.Close()

	// The server holds what the translation's file holds, except that the
	// help text ends without the line break.
	ctx := context.Background()
	const helpKey = "parameters.script_file.help"
	served := strings.TrimSuffix(heldHelp, "\n")
	held, err := conn.readBlocks(ctx, nbPath, "yaml")
	require.NoError(t, err)
	heldText := map[string]string{}
	for _, b := range held {
		heldText[b.Name] = b.SourceText()
	}
	require.Equal(t, heldHelp, heldText[helpKey])
	local, err := conn.readBlocks(ctx, srcPath, "yaml")
	require.NoError(t, err)
	for _, b := range local {
		text, ok := heldText[b.Name]
		if !b.Translatable || !ok {
			continue
		}
		if b.Name == helpKey {
			text = served
		}
		b.SetTargetRuns("nb", []model.Run{{Text: &model.TextRun{Text: text}}})
		pulled = append(pulled, apiclient.BlockToSyncBlock(b, item))
	}
	require.Len(t, pulled, len(heldText))

	_, err = conn.Pull(ctx, venueconn.PullOptions{})
	require.NoError(t, err)
	got, err := os.ReadFile(nbPath)
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf(translation, "-"), string(got))
	held, err = conn.readBlocks(ctx, nbPath, "yaml")
	require.NoError(t, err)
	for _, b := range held {
		if b.Name == helpKey {
			assert.Equal(t, served, b.SourceText(), "the file holds the translation as the server holds it")
		}
	}

	_, err = conn.Pull(ctx, venueconn.PullOptions{Force: true})
	require.NoError(t, err, "a second pull of the same translation changes nothing and succeeds")
	again, err := os.ReadFile(nbPath)
	require.NoError(t, err)
	assert.Equal(t, string(got), string(again))
}

// pulling is a project whose server answers every pull with the blocks in
// served, at cursor 42.
type pulling struct {
	// wordings answers the question which wordings the server never had. The
	// server is one from before that question where it is nil.
	wordings http.HandlerFunc
	// down makes every pull fail before it reads anything.
	down   atomic.Bool
	root   string
	conn   *Connector
	served []apiclient.SyncBlock
	// decisions are the server's new decisions.
	decisions []venue.UnitDecision
}

// newPulling writes files under a new project root and connects the project,
// with one collection item translated into target, to a server that serves
// what the test puts in served.
func newPulling(t *testing.T, target model.LocaleID, item coreproj.Collection, files map[string]string) *pulling {
	t.Helper()
	devenvtest.DataRoot(t)
	p := &pulling{root: t.TempDir()}
	for name, body := range files {
		path := filepath.Join(p.root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	}
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)

	mux := http.NewServeMux()
	metaPath := "/api/v1/projects/proj123"
	mux.HandleFunc(metaPath, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.ProjectMetadata{ID: "proj123", DefaultSourceLanguage: "en", TargetLanguages: []string{string(target)}})
	})
	mux.HandleFunc(metaPath+"/sync/main/pull", func(w http.ResponseWriter, r *http.Request) {
		if p.down.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(apiclient.RichPullResponse{Cursor: 42, Blocks: p.served, Decisions: p.decisions})
	})
	mux.HandleFunc("POST "+metaPath+"/sync/main/wordings", func(w http.ResponseWriter, r *http.Request) {
		if p.wordings == nil {
			http.NotFound(w, r)
			return
		}
		p.wordings(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	proj, err := bproject.InitProject(t.Context(), p.root, &bproject.Recipe{
		Defaults:    coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{target}},
		Collections: []coreproj.Collection{item},
		Server:      &bproject.ServerSpec{URL: srv.URL + "/projects/proj123", Stream: "main"},
	})
	require.NoError(t, err)
	client := apiclient.NewProjectBearerClient(srv.URL, "proj123", "test-token")
	client.SetStream("main")
	p.conn = &Connector{
		app: testApp(t), project: proj, client: client, formatReg: reg,
		cache: bproject.LoadSyncCache(proj.Layout), refs: refcache.Load(proj.Layout, config.NormalizeServerURL(srv.URL), "proj123"),
		stream: "main", maxBatch: 1000,
	}
	t.Cleanup(func() { _ = p.conn.Close() })
	return p
}

// read returns a file of the project.
func (p *pulling) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(p.root, filepath.FromSlash(name)))
	require.NoError(t, err)
	return string(b)
}

// TestPull_ATranslationTheFormatDoesNotKeepWholeIsHeld pins a pull of a
// translation that differs from the translation's file only in what the
// file's format does not keep. A Markdown or MDX paragraph holds no white
// space at its ends, and the server holds the paragraph with a space or a line
// break there. The file already says all of the translation it can say: the
// pull succeeds, leaves the file as it is and moves the project's position,
// on the first pull and on every later one.
func TestPull_ATranslationTheFormatDoesNotKeepWholeIsHeld(t *testing.T) {
	ctx := context.Background()
	for _, ext := range []string{"md", "mdx"} {
		for _, tc := range []struct{ name, served string }{
			{"a space at the end", "Bonjour le monde. "},
			{"a line break at the end", "Bonjour le monde.\n"},
			{"a space at the start", " Bonjour le monde."},
		} {
			t.Run(ext+"/"+tc.name, func(t *testing.T) {
				const french = "# Titre\n\nBonjour le monde.\n"
				source, translated := "docs/en/guide."+ext, "docs/fr/guide."+ext
				format := map[string]string{"md": "markdown", "mdx": "mdx"}[ext]
				p := newPulling(t, "fr",
					coreproj.Collection{Path: source, Target: "docs/{lang}/guide." + ext, Format: &coreproj.FormatSpec{Name: format}},
					map[string]string{source: "# Title\n\nHello world today.\n", translated: french})

				local, err := p.conn.readBlocks(ctx, filepath.Join(p.root, filepath.FromSlash(source)), format)
				require.NoError(t, err)
				require.Len(t, local, 2)
				local[0].SetTargetRuns("fr", []model.Run{model.TextR("Titre")})
				local[1].SetTargetRuns("fr", []model.Run{model.TextR(tc.served)})
				for _, b := range local {
					p.served = append(p.served, apiclient.BlockToSyncBlock(b, source))
				}

				for _, pull := range []string{"the first pull", "the next pull"} {
					_, err := p.conn.Pull(ctx, venueconn.PullOptions{})
					require.NoError(t, err, pull)
					assert.Equal(t, french, p.read(t, translated), pull)
					assert.EqualValues(t, 42, p.conn.refs.Ref("main").Content, "%s moves the project's position", pull)
				}
			})
		}
	}
}

// TestPull_AnEditionLeftUnchangedLeavesNothingToPush pins that a checkout is
// at rest after a pull that left a translation unchanged because its file's
// format keeps no more of it. The venue holds the French paragraph with a
// space at its end, and the file holds it without. The pull writes nothing
// and records no write of the translation. A push reads the source files and
// the recorded writes of their translations, so it declares the tree the
// venue already took and sends nothing: the file's wording does not travel
// back to the venue as an edit. The same holds
// when the venue's translation is the file's, character for character.
func TestPull_AnEditionLeftUnchangedLeavesNothingToPush(t *testing.T) {
	ctx := context.Background()
	const (
		source = "docs/en/guide.md"
		french = "# Titre\n\nBonjour le monde.\n"
	)
	for _, tc := range []struct{ name, held string }{
		{"the venue holds a space the file does not", "Bonjour le monde. "},
		{"the venue holds what the file holds", "Bonjour le monde."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
			srv.remembers = true
			root := t.TempDir()
			for name, body := range map[string]string{source: "# Title\n\nHello world today.\n", "docs/fr/guide.md": french} {
				path := filepath.Join(root, filepath.FromSlash(name))
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
			}
			proj, err := bproject.InitProject(t.Context(), root, &bproject.Recipe{
				Defaults: coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
				Collections: []coreproj.Collection{
					{Path: source, Target: "docs/{lang}/guide.md", Format: &coreproj.FormatSpec{Name: "markdown"}},
				},
				Server: &bproject.ServerSpec{URL: srv.URL + "/projects/proj1", Stream: "main"},
			})
			require.NoError(t, err)
			reg := registry.NewFormatRegistry()
			formats.RegisterAll(reg)
			client := apiclient.NewProjectBearerClient(srv.URL, "proj1", "test-token")
			client.SetStream("main")
			conn := &Connector{
				app: testApp(t), project: proj, client: client, formatReg: reg,
				cache: bproject.LoadSyncCache(proj.Layout), refs: refcache.Load(proj.Layout, config.NormalizeServerURL(srv.URL), "proj1"),
				stream: "main", maxBatch: 1000,
			}
			defer conn.Close()

			// The venue takes the source, as the push before any pull does.
			_, err = conn.Push(ctx, venueconn.PushOptions{})
			require.NoError(t, err)
			commits, writes := srv.commits, srv.writesSent
			hashes := maps.Clone(conn.cache.Files[source].Blocks)
			require.NotEmpty(t, hashes, "the push recorded what the venue took of the source")

			local, err := conn.readBlocks(ctx, filepath.Join(root, filepath.FromSlash(source)), "markdown")
			require.NoError(t, err)
			require.Len(t, local, 2)
			local[0].SetTargetRuns("fr", []model.Run{model.TextR("Titre")})
			local[1].SetTargetRuns("fr", []model.Run{model.TextR(tc.held)})
			for _, b := range local {
				srv.blocks = append(srv.blocks, apiclient.BlockToSyncBlock(b, source))
			}
			_, err = conn.Pull(ctx, venueconn.PullOptions{})
			require.NoError(t, err)
			got, err := os.ReadFile(filepath.Join(root, "docs", "fr", "guide.md"))
			require.NoError(t, err)
			require.Equal(t, french, string(got), "the pull left the file as it was")

			// The pull recorded no write of the translation, so a push has no
			// edition write to describe it with.
			db, err := conn.app.ProjectDB(ctx, root)
			require.NoError(t, err)
			recorded, err := db.History().Empty(ctx)
			require.NoError(t, err)
			assert.True(t, recorded, "the project's block history holds no write")
			assert.Equal(t, hashes, conn.cache.Files[source].Blocks, "the hashes a push compares are the source's, and the pull left them")

			status, err := conn.Status(ctx)
			require.NoError(t, err)
			assert.Zero(t, status.PendingPush, "nothing waits to be pushed")

			res, err := conn.Push(ctx, venueconn.PushOptions{})
			require.NoError(t, err)
			require.Len(t, srv.roots, 2)
			assert.Equal(t, srv.roots[0], srv.roots[1], "the push declares the source tree the venue already took")
			assert.Zero(t, res.BlocksUploaded, "so it uploads no block")
			assert.Equal(t, commits, srv.commits, "and commits nothing")
			assert.Equal(t, writes, srv.writesSent, "no write of a translation travels")
		})
	}
}
