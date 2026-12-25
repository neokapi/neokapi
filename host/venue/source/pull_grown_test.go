package source

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

// page is a Markdown document of paragraphs, whose texts are named by their
// place.
func page(paragraphs ...string) string { return strings.Join(paragraphs, "\n\n") + "\n" }

// grownProject is a fresh clone of a project of one Markdown page translated
// into French, which has recorded nothing.
type grownProject struct {
	root   string
	conn   *Connector
	served []apiclient.SyncBlock
	cursor int64
}

func newGrownProject(t *testing.T, english, french string) *grownProject {
	t.Helper()
	p := &grownProject{root: t.TempDir(), cursor: 1}
	p.write(t, "en.md", english)
	p.write(t, "fr.md", french)
	mux := http.NewServeMux()
	const meta = "/api/v1/projects/proj123"
	mux.HandleFunc(meta, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.ProjectMetadata{ID: "proj123", DefaultSourceLanguage: "en", TargetLanguages: []string{"fr"}})
	})
	mux.HandleFunc(meta+"/sync/main/pull", func(w http.ResponseWriter, r *http.Request) {
		blocks := p.served
		if at, _ := strconv.ParseInt(r.URL.Query().Get("cursor"), 10, 64); at >= p.cursor {
			blocks = nil
		}
		_ = json.NewEncoder(w).Encode(apiclient.RichPullResponse{Cursor: p.cursor, Blocks: blocks})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	app := testApp(t)
	app.InitRegistries()
	proj, err := bproject.InitProject(t.Context(), p.root, &bproject.Recipe{
		Defaults:    coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []coreproj.Collection{{Path: "en.md", Target: "{lang}.md", Format: &coreproj.FormatSpec{Name: "markdown"}}},
		Server:      &bproject.ServerSpec{URL: srv.URL + "/projects/proj123", Stream: "main"},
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

func (p *grownProject) write(t *testing.T, name, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(p.root, name), []byte(body), 0o644))
}

// serve makes the server hold french, by the English text each is of. only, if
// given, names the English texts the next pull is sent, and the server sends all
// of them otherwise.
func (p *grownProject) serve(t *testing.T, french map[string]string, only ...string) {
	t.Helper()
	blocks, err := p.conn.readBlocks(t.Context(), filepath.Join(p.root, "en.md"), "markdown")
	require.NoError(t, err)
	p.served = nil
	for _, b := range blocks {
		sent := len(only) == 0
		for _, text := range only {
			sent = sent || text == b.SourceText()
		}
		if !sent {
			continue
		}
		if text, ok := french[b.SourceText()]; ok {
			b.SetTargetRuns("fr", []model.Run{model.TextR(text)})
		}
		p.served = append(p.served, apiclient.BlockToSyncBlock(b, "en.md"))
	}
	require.NotEmpty(t, p.served)
}

func (p *grownProject) pull(t *testing.T) (*venueconn.PullResult, string) {
	t.Helper()
	res, err := p.conn.Pull(t.Context(), venueconn.PullOptions{})
	require.NoError(t, err)
	got, err := os.ReadFile(filepath.Join(p.root, "fr.md"))
	require.NoError(t, err)
	return res, string(got)
}

// TestPull_IntoAFileOfAnotherShape pins a pull in a fresh clone, as every CI job
// has one, once the document gained, lost or moved a text since its translation
// was written. The names of the texts then say nothing: the translation of the
// second paragraph stands where the new one is. The clone recorded nothing, and
// the translations the server holds say which text each one in the file belongs
// to.
func TestPull_IntoAFileOfAnotherShape(t *testing.T) {
	french := map[string]string{"One.": "Un.", "Two.": "Deux.", "Three.": "Trois.", "New.": "Nouveau."}
	without := func(texts ...string) map[string]string {
		out := maps.Clone(french)
		for _, text := range texts {
			delete(out, text)
		}
		return out
	}
	cases := map[string]struct {
		english, file string
		server        map[string]string
		want          string
		unwritten     int
	}{
		"it gained a text": {
			english: page("One.", "New.", "Two.", "Three."), file: page("Un.", "Deux.", "Trois."), server: french,
			want: page("Un.", "Nouveau.", "Deux.", "Trois."),
		},
		"it gained a text, and the server has a newer translation of another": {
			english: page("One.", "New.", "Two.", "Three."), file: page("Un.", "Second.", "Trois."), server: french,
			want: page("Un.", "Nouveau.", "Deux.", "Trois."),
		},
		"it gained a text the server has no translation of yet": {
			english: page("One.", "New.", "Two.", "Three."), file: page("Un.", "Deux.", "Trois."), server: without("New."),
			want: page("Un.", "New.", "Deux.", "Trois."),
		},
		"it gained a text, and another one waits in English": {
			english: page("One.", "New.", "Two.", "Three."), file: page("Un.", "Two.", "Trois."), server: without("Two."),
			want: page("Un.", "Nouveau.", "Two.", "Trois."),
		},
		"it lost a text": {
			english: page("One.", "Three."), file: page("Un.", "Deux.", "Trois."), server: french,
			want: page("Un.", "Trois."),
		},
		"it lost the first text and gained one at the end": {
			english: page("Two.", "Three.", "New."), file: page("Un.", "Deux.", "Trois."), server: french,
			want: page("Deux.", "Trois.", "Nouveau."),
		},
		// "Un." can be of "New.", which has no translation on the server.
		"it lost the first text and gained one the server has no translation of yet": {
			english: page("Two.", "Three.", "New."), file: page("Un.", "Deux.", "Trois."), server: without("New."),
			want: page("Un.", "Deux.", "Trois."),
		},
		"two of its texts changed places": {
			english: page("Two.", "One.", "Three."), file: page("Un.", "Deux.", "Trois."), server: french,
			want: page("Deux.", "Un.", "Trois."),
		},
		// "Second." is of "Two." or of "New.", and the server knows neither. Written
		// from the document, the file would lose it.
		"nothing says which text a translation belongs to": {
			english: page("One.", "New.", "Two.", "Three."), file: page("Un.", "Second.", "Trois."), server: without("New."),
			want: page("Un.", "Second.", "Trois."), unwritten: 1,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p := newGrownProject(t, tc.english, tc.file)
			p.serve(t, tc.server)
			res, got := p.pull(t)
			assert.Equal(t, tc.want, got)
			assert.Len(t, res.Unwritten, tc.unwritten, "%+v", res.Unwritten)
		})
	}
}

// TestPull_IntoAFileOfAnotherShapeLater pins the pull after that in the same
// checkout. The first one found every translation in the file already, so it
// wrote and recorded none. The server then sends the new translation alone, and
// what the first pull brought says which text the others belong to.
func TestPull_IntoAFileOfAnotherShapeLater(t *testing.T) {
	french := map[string]string{"One.": "Un.", "Two.": "Deux.", "New.": "Nouveau."}
	p := newGrownProject(t, page("One.", "Two."), page("Un.", "Deux."))
	p.serve(t, french)
	res, got := p.pull(t)
	assert.Equal(t, page("Un.", "Deux."), got)
	assert.Empty(t, res.Unwritten)

	p.write(t, "en.md", page("One.", "New.", "Two."))
	p.serve(t, french, "New.")
	p.cursor = 2
	res, got = p.pull(t)
	assert.Equal(t, page("Un.", "Nouveau.", "Deux."), got)
	assert.Empty(t, res.Unwritten)
}
