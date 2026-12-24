package source

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/ref/refcache"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// gateCatalog is a React catalog as the extractor writes it: a flat message
// with a {count} placeholder, and a source plural on count. Neither block has
// a name, so each is matched by its source text, which leaves the placeholder
// out: " files" and " items".
const gateCatalog = `{
  "schemaVersion": "1.0",
  "kind": "kapi-bundle",
  "generator": {"id": "neokapi", "version": "1.0"},
  "project": {"id": "files", "sourceLocale": "en"},
  "documents": [
    {
      "id": "Files.tsx",
      "documentType": "jsx",
      "path": "Files.tsx",
      "blocks": [
        {
          "id": "Files.tsx:1:0",
          "hash": "flatCount01",
          "translatable": true,
          "type": "jsx:element",
          "source": [
            {"ph": {"id": "1", "type": "jsx:var", "data": "{count}", "equiv": "count"}},
            {"text": " files"}
          ]
        },
        {
          "id": "Files.tsx:2:0",
          "hash": "pluralCnt02",
          "translatable": true,
          "type": "jsx:element",
          "source": [
            {"plural": {"pivot": "count", "forms": {
              "one": [{"text": "One item"}],
              "other": [{"ph": {"id": "2", "type": "jsx:var", "data": "{count}", "equiv": "count"}}, {"text": " items"}]
            }}}
          ]
        }
      ]
    }
  ]
}
`

// gateProject is a project of a JSON catalog and a React catalog translated
// into Norwegian and Japanese, connected to a server that answers a pull with
// served. A test adds collections of its own.
type gateProject struct {
	root   string
	conn   *Connector
	served []apiclient.SyncBlock
	// down makes the server drop every pull without an answer; status
	// makes it answer every pull with that status. The test goroutine sets
	// them while the server's handler goroutines read them, and a dropped
	// pull can be retried after the test has moved on.
	down   atomic.Bool
	status atomic.Int32
	// tagged is what each release tag holds, for a pull at it. ignoresAt
	// makes the server one too old to know a pull at a tag: it serves the
	// live stream instead.
	tagged    map[string][]apiclient.SyncBlock
	ignoresAt atomic.Bool
	// feed, when set, answers a pull from cursor in place of served. The test
	// sets it before its first pull.
	feed func(cursor string) apiclient.RichPullResponse
}

func newGateProject(t *testing.T, more ...coreproj.Collection) *gateProject {
	t.Helper()
	p := &gateProject{root: t.TempDir(), tagged: map[string][]apiclient.SyncBlock{}}
	for name, body := range map[string]string{
		"msgs/en.json":            `{"saved": "Saved to {path}", "done": "Done"}` + "\n",
		"app/i18n/Files.kbf.json": gateCatalog,
	} {
		path := filepath.Join(p.root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	}

	app := testApp(t)
	app.InitRegistries()

	mux := http.NewServeMux()
	metaPath := "/api/v1/projects/proj123"
	mux.HandleFunc(metaPath, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.ProjectMetadata{ID: "proj123", DefaultSourceLanguage: "en", TargetLanguages: []string{"nb", "ja"}})
	})
	mux.HandleFunc(metaPath+"/sync/main/pull", func(w http.ResponseWriter, r *http.Request) {
		if p.down.Load() {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		if status := int(p.status.Load()); status != 0 {
			http.Error(w, http.StatusText(status), status)
			return
		}
		if at := r.URL.Query().Get("at"); at != "" && !p.ignoresAt.Load() {
			tagged, ok := p.tagged[at]
			if !ok {
				http.Error(w, "no tag "+at, http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(apiclient.RichPullResponse{Cursor: int64(len(tagged)), At: at, Blocks: tagged})
			return
		}
		if p.feed != nil {
			_ = json.NewEncoder(w).Encode(p.feed(r.URL.Query().Get("cursor")))
			return
		}
		blocks := p.served
		if r.URL.Query().Get("cursor") == "7" {
			blocks = nil
		}
		_ = json.NewEncoder(w).Encode(apiclient.RichPullResponse{Cursor: 7, Blocks: blocks})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	proj, err := bproject.InitProject(t.Context(), p.root, &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb", "ja"}},
		Collections: append([]coreproj.Collection{
			{Path: "msgs/en.json", Target: "msgs/{lang}.json", Format: &coreproj.FormatSpec{Name: "json"}},
			{Path: "app/i18n/*.kbf.json", Target: "app/i18n-{lang}/{filename}"},
		}, more...),
		Server: &bproject.ServerSpec{URL: srv.URL + "/projects/proj123", Stream: "main"},
	})
	require.NoError(t, err)
	client := apiclient.NewProjectBearerClient(srv.URL, "proj123", "test-token")
	client.SetStream("main")
	p.conn = &Connector{
		app: app, project: proj, client: client, formatReg: app.FormatReg,
		cache: bproject.LoadSyncCache(proj.Layout), refs: refcache.Load(proj.Layout, config.NormalizeServerURL(srv.URL), "proj123"),
		stream: "main", maxBatch: 1000,
	}
	t.Cleanup(func() { _ = p.conn.Close() })
	return p
}

// serve makes the server hold, for each block of item it names, the runs
// given as its translation into locale.
func (p *gateProject) serve(t *testing.T, item, formatName string, locale model.LocaleID, targets map[string][]model.Run) {
	t.Helper()
	blocks, err := p.conn.readBlocks(context.Background(), filepath.Join(p.root, filepath.FromSlash(item)), formatName)
	require.NoError(t, err)
	served := 0
	for _, b := range blocks {
		runs, ok := targets[b.Name]
		if !ok {
			runs, ok = targets[b.SourceText()]
		}
		if !ok {
			continue
		}
		b.SetTargetRuns(locale, runs)
		p.served = append(p.served, apiclient.BlockToSyncBlock(b, item))
		served++
	}
	require.Equal(t, len(targets), served, "%s holds a block for every key", item)
}

func (p *gateProject) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(p.root, filepath.FromSlash(name)))
	require.NoError(t, err)
	return string(b)
}

// targetRuns reads the translation into locale of the block of the KBF file
// at name whose source text is source.
func (p *gateProject) targetRuns(t *testing.T, name, source string, locale model.LocaleID) []model.Run {
	t.Helper()
	blocks, err := p.conn.readBlocks(context.Background(), filepath.Join(p.root, filepath.FromSlash(name)), "kbf")
	require.NoError(t, err)
	for _, b := range blocks {
		if b.SourceText() == source {
			return b.TargetRuns(locale)
		}
	}
	t.Fatalf("%s holds no block with source %q", name, source)
	return nil
}

// TestPull_GateHoldsBackAnUnsoundTranslation pins the gate in kapi pull. A
// translation that dropped its source's placeholder is not written: the file
// carries the source for that key and the translation for every other one.
// It is reported under Held with its rule, never under Unwritten, so
// --fail-on-unwritten does not fail on it.
func TestPull_GateHoldsBackAnUnsoundTranslation(t *testing.T) {
	ctx := context.Background()
	p := newGateProject(t)
	p.serve(t, "msgs/en.json", "json", "nb", map[string][]model.Run{
		"saved": {model.TextR("Lagret")},
		"done":  {model.TextR("Ferdig")},
	})

	res, err := p.conn.Pull(ctx, venueconn.PullOptions{Locales: []model.LocaleID{"nb"}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"saved": "Saved to {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"),
		"the held translation is not written and its source is used; the sound one is written")
	assert.Empty(t, res.Unwritten)
	require.Len(t, res.Held, 1)
	assert.Equal(t, "msgs/nb.json", res.Held[0].File)
	assert.Equal(t, "saved", res.Held[0].Block)
	assert.Equal(t, "nb", res.Held[0].Language)
	assert.Equal(t, gatePlaceholders, res.Held[0].Rule)
	assert.Contains(t, res.Held[0].Reason, "{path}")
	require.NoError(t, venueconn.UnwrittenError(res.Unwritten, true), "a held translation never fails a pull")

	t.Run("the next pull reports it again", func(t *testing.T) {
		res, err := p.conn.Pull(ctx, venueconn.PullOptions{Locales: []model.LocaleID{"nb"}})
		require.NoError(t, err)
		require.Len(t, res.Held, 1)
		assert.Equal(t, "saved", res.Held[0].Block)
		assert.Empty(t, res.Unwritten)
	})
}

// TestPull_GateHoldsATranslationOfAnotherSource pins that the gate measures
// against the checkout's source: a translation the server made from a source
// the checkout no longer holds is held, and the block keeps the checkout's
// source.
func TestPull_GateHoldsATranslationOfAnotherSource(t *testing.T) {
	p := newGateProject(t)
	p.serve(t, "msgs/en.json", "json", "nb", map[string][]model.Run{
		"saved": {model.TextR("Lagret i {path}")},
		"done":  {model.TextR("Ferdig")},
	})
	require.NoError(t, os.WriteFile(filepath.Join(p.root, "msgs", "en.json"),
		[]byte(`{"saved": "Stored at {path}", "done": "Done"}`+"\n"), 0o644))

	res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"saved": "Stored at {path}", "done": "Ferdig"}`, p.read(t, "msgs/nb.json"))
	require.Len(t, res.Held, 1)
	assert.Equal(t, "saved", res.Held[0].Block)
	assert.Equal(t, gateSource, res.Held[0].Rule)
}

// TestPull_GateWritesAPluralMadeOverAFlatPlaceholder pins #4371's rule
// through a pull: a translation that opens a plural on the argument its flat
// source holds as a placeholder is written.
func TestPull_GateWritesAPluralMadeOverAFlatPlaceholder(t *testing.T) {
	p := newGateProject(t)
	count := model.Run{Ph: &model.PlaceholderRun{ID: "1", Type: "jsx:var", Data: "{count}", Equiv: "count"}}
	made := []model.Run{{Plural: &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{
		"one":   {model.TextR("Én fil")},
		"other": {count, model.TextR(" filer")},
	}}}}
	p.serve(t, "app/i18n/Files.kbf.json", "kbf", "nb", map[string][]model.Run{" files": made})

	res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}})
	require.NoError(t, err)
	assert.Empty(t, res.Held)
	assert.Empty(t, res.Unwritten)
	got := p.targetRuns(t, "app/i18n-nb/Files.kbf.json", " files", "nb")
	require.Len(t, got, 1)
	require.NotNil(t, got[0].Plural, "the written translation is the plural")
	assert.Equal(t, "count", got[0].Plural.Pivot)
	assert.Contains(t, got[0].Plural.Forms, model.PluralForm("one"))
}

// TestPull_GateWritesAJapanesePluralOfOtherAlone pins the forms rule through a
// pull: Japanese writes other alone, and owes nothing only the source's one
// form holds.
func TestPull_GateWritesAJapanesePluralOfOtherAlone(t *testing.T) {
	p := newGateProject(t)
	count := model.Run{Ph: &model.PlaceholderRun{ID: "2", Type: "jsx:var", Data: "{count}", Equiv: "count"}}
	other := []model.Run{{Plural: &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{
		"other": {count, model.TextR("個の項目")},
	}}}}
	p.serve(t, "app/i18n/Files.kbf.json", "kbf", "ja", map[string][]model.Run{" items": other})

	res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"ja"}})
	require.NoError(t, err)
	assert.Empty(t, res.Held)
	assert.Empty(t, res.Unwritten)
	got := p.targetRuns(t, "app/i18n-ja/Files.kbf.json", " items", "ja")
	require.Len(t, got, 1)
	require.NotNil(t, got[0].Plural)
	assert.Equal(t, []model.PluralForm{"other"}, sortedForms(got[0].Plural.Forms))
}
