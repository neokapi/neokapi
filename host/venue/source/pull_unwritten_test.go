package source

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/format"
	jsonfmt "github.com/neokapi/neokapi/core/formats/json"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/ref/refcache"
	bowrainconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// keepingWriter is a JSON writer that writes the translation of the keys in
// keep as the wording keep gives, whatever translation the block holds: a
// writer that drops a change. The change service refuses a change that leaves
// its file as it was.
//
// It also refuses, for each key in refuse, the wording refuse gives as its
// translation, as a writer refuses one block whose content its format cannot
// hold (format.BlockRefusedError), and writes nothing then.
type keepingWriter struct {
	*jsonfmt.Writer
	keep   map[string]string
	refuse map[string]string
}

// errRefusedWording is the reason keepingWriter refuses a wording with.
var errRefusedWording = errors.New("the value cannot hold this wording")

func (w keepingWriter) Write(ctx context.Context, parts <-chan *model.Part) error {
	var all []*model.Part
	var refused error
	for p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && !w.Locale.IsEmpty() && b.HasTarget(w.Locale) {
			if text, ok := w.keep[b.Name]; ok {
				b.SetTargetRuns(w.Locale, []model.Run{model.TextR(text)})
			}
			if wording, ok := w.refuse[b.Name]; ok && refused == nil && b.TargetText(w.Locale) == wording {
				refused = format.RefuseBlock("json", w.Locale, b, errRefusedWording)
			}
		}
		all = append(all, p)
	}
	if refused != nil {
		return refused
	}
	kept := make(chan *model.Part, len(all))
	for _, p := range all {
		kept <- p
	}
	close(kept)
	return w.Writer.Write(ctx, kept)
}

// unwrittenProject is a project of three JSON catalogs translated into
// French, connected to a server that answers a pull with the blocks in served
// at cursor. Two of its translations cannot be written:
//
//   - site/en.json keeps its body key out of translation, so the change
//     service refuses the translation of it the server holds;
//   - the JSON writer keeps the French wording of the keys in keep, so a new
//     translation of help/en.json's topic leaves its file as it was.
type unwrittenProject struct {
	root   string
	conn   *BowrainSourceConnector
	served []apiclient.SyncBlock
	cursor int64
	keep   map[string]string
	// asked are the positions the server was asked to serve from, one for
	// each pull request.
	asked []int64
	// refuse names the keys the writer refuses a wording for, each with that
	// wording.
	refuse map[string]string
}

const (
	unwrittenSite = `{"title": "Bienvenue", "body": "Read this first", "last": "Terminé"}` + "\n"
	unwrittenHelp = `{"topic": "Premiers pas"}` + "\n"
)

func newUnwrittenProject(t *testing.T) *unwrittenProject {
	t.Helper()
	p := &unwrittenProject{root: t.TempDir(), cursor: 42, keep: map[string]string{"topic": "Premiers pas"}, refuse: map[string]string{}}
	for name, body := range map[string]string{
		"site/en.json": `{"title": "Welcome", "body": "Read this first", "last": "Done"}` + "\n",
		"site/fr.json": `{"title": "Bienvenue", "body": "Read this first", "last": "Fini"}` + "\n",
		"help/en.json": `{"topic": "Getting started"}` + "\n",
		"help/fr.json": unwrittenHelp,
		"faq/en.json":  `{"why": "Why?"}` + "\n",
		"faq/fr.json":  `{"why": "Pourquoi ?"}` + "\n",
	} {
		path := filepath.Join(p.root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	}

	app := testApp(t)
	app.InitRegistries()
	app.FormatReg.RegisterWriter("json", func() format.DataFormatWriter {
		return keepingWriter{Writer: jsonfmt.NewWriter(), keep: p.keep, refuse: p.refuse}
	})

	mux := http.NewServeMux()
	metaPath := "/api/v1/projects/proj123"
	mux.HandleFunc(metaPath, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.ProjectMetadata{ID: "proj123", DefaultSourceLanguage: "en", TargetLanguages: []string{"fr"}})
	})
	mux.HandleFunc(metaPath+"/sync/main/pull", func(w http.ResponseWriter, r *http.Request) {
		// The feed is forward-only: a client at the server's position is
		// served nothing.
		blocks := p.served
		at, _ := strconv.ParseInt(r.URL.Query().Get("cursor"), 10, 64)
		p.asked = append(p.asked, at)
		if at >= p.cursor {
			blocks = nil
		}
		_ = json.NewEncoder(w).Encode(apiclient.RichPullResponse{Cursor: p.cursor, Blocks: blocks})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	item := func(dir string, cfg map[string]any) coreproj.Collection {
		return coreproj.Collection{Path: dir + "/en.json", Target: dir + "/{lang}.json", Format: &coreproj.FormatSpec{Name: "json", Config: cfg}}
	}
	proj, err := bproject.InitProject(t.Context(), p.root, &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []coreproj.Collection{
			item("site", map[string]any{"exceptions": "^body$"}), item("help", nil), item("faq", nil),
		},
		Server: &bproject.ServerSpec{URL: srv.URL + "/projects/proj123", Stream: "main"},
	})
	require.NoError(t, err)
	client := apiclient.NewProjectBearerClient(srv.URL, "proj123", "test-token")
	client.SetStream("main")
	p.conn = &BowrainSourceConnector{
		app: app, project: proj, client: client, formatReg: app.FormatReg,
		cache: bproject.LoadSyncCache(proj.Layout), refs: refcache.Load(proj.Layout, config.NormalizeServerURL(srv.URL), "proj123"),
		stream: "main", maxBatch: 1000,
	}
	t.Cleanup(func() { _ = p.conn.Close() })
	return p
}

// serve makes the server hold french as the translation of each key of the
// item, for the next pull.
func (p *unwrittenProject) serve(t *testing.T, item string, french map[string]string) {
	t.Helper()
	blocks, err := p.conn.readBlocks(context.Background(), filepath.Join(p.root, filepath.FromSlash(item)), "json")
	require.NoError(t, err)
	served := 0
	for _, b := range blocks {
		if text, ok := french[b.Name]; ok {
			b.SetTargetRuns("fr", []model.Run{model.TextR(text)})
			p.served = append(p.served, apiclient.BlockToSyncBlock(b, item))
			served++
		}
	}
	require.Equal(t, len(french), served, "%s holds a block for every key", item)
}

func (p *unwrittenProject) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(p.root, filepath.FromSlash(name)))
	require.NoError(t, err)
	return string(b)
}

// TestPull_WritesTheRestAndReportsAnEditionItCannotWrite pins a pull that
// meets translations the change service refuses. The pull writes every other
// translation, of the same file and of every other file, reports each refused
// one with its file, block, language and reason, and succeeds. The project's
// position moves, so the server sends nothing twice. A refused translation is
// kept beside the position and tried again on every later pull of its
// language, until it is written or the server sends a newer one.
func TestPull_WritesTheRestAndReportsAnEditionItCannotWrite(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.serve(t, "site/en.json", map[string]string{"title": "Bienvenue", "body": "Lisez ceci d'abord", "last": "Terminé"})
	p.serve(t, "help/en.json", map[string]string{"topic": "Pour commencer"})
	p.serve(t, "faq/en.json", map[string]string{"why": "Pourquoi donc ?"})

	res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, unwrittenSite, p.read(t, "site/fr.json"), "the other translation of the file is written, and the refused one is not")
	assert.Equal(t, unwrittenHelp, p.read(t, "help/fr.json"), "the file the writer does not change stays")
	assert.Equal(t, `{"why": "Pourquoi donc ?"}`+"\n", p.read(t, "faq/fr.json"), "the other file is written")
	require.Len(t, res.Unwritten, 2)
	topic, body := res.Unwritten[0], res.Unwritten[1]
	assert.Equal(t, bowrainconn.UnwrittenEdition{File: "help/fr.json", Block: "topic", Language: "fr", Reason: topic.Reason}, topic)
	assert.Contains(t, topic.Reason, "would be dropped")
	assert.Equal(t, bowrainconn.UnwrittenEdition{File: "site/fr.json", Block: "body", Language: "fr", Reason: body.Reason}, body)
	assert.Contains(t, body.Reason, "content an edit does not change")
	assert.Equal(t, 5, res.BlocksPulled)
	assert.EqualValues(t, 42, p.conn.refs.Ref("main").Content, "the position moves past what the server sent")

	t.Run("the next pull is served nothing and tries them again", func(t *testing.T) {
		res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
		require.NoError(t, err)
		assert.Zero(t, res.BlocksPulled, "the server sends nothing twice")
		assert.Equal(t, []bowrainconn.UnwrittenEdition{topic, body}, res.Unwritten)
		assert.Equal(t, unwrittenSite, p.read(t, "site/fr.json"))
		assert.Equal(t, unwrittenHelp, p.read(t, "help/fr.json"))
	})

	t.Run("a pull of another language leaves them held", func(t *testing.T) {
		res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{Locales: []model.LocaleID{"de"}})
		require.NoError(t, err)
		assert.Empty(t, res.Unwritten, "the pull did not try them")
		res, err = p.conn.Pull(ctx, bowrainconn.PullOptions{})
		require.NoError(t, err)
		assert.Len(t, res.Unwritten, 2, "and the next pull of their language does")
	})

	t.Run("a newer translation from the server takes a held one's place", func(t *testing.T) {
		p.served, p.cursor = nil, 43
		p.serve(t, "help/en.json", map[string]string{"topic": "Pour bien commencer"})
		res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
		require.NoError(t, err)
		assert.Len(t, res.Unwritten, 2)
		assert.EqualValues(t, 43, p.conn.refs.Ref("main").Content)
	})

	t.Run("a held translation is written once the writer takes it", func(t *testing.T) {
		delete(p.keep, "topic")
		res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
		require.NoError(t, err)
		assert.Equal(t, []bowrainconn.UnwrittenEdition{body}, res.Unwritten)
		assert.Equal(t, `{"topic": "Pour bien commencer"}`+"\n", p.read(t, "help/fr.json"), "the file holds the newer translation")

		res, err = p.conn.Pull(ctx, bowrainconn.PullOptions{})
		require.NoError(t, err)
		assert.Equal(t, []bowrainconn.UnwrittenEdition{body}, res.Unwritten, "the other one is still held")
	})
}

// TestPull_WritesTheRestAndReportsABlockTheWriterRefuses pins a pull that
// meets a translation the format's writer refuses: content the format cannot
// hold. The writer names the block, so the pull leaves that one translation
// out, writes the other translation of the same file and every other file,
// and reports the refused one with the writer's reason.
func TestPull_WritesTheRestAndReportsABlockTheWriterRefuses(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.refuse["title"] = "Soyez les bienvenus"
	p.serve(t, "site/en.json", map[string]string{"title": "Soyez les bienvenus", "last": "Terminé"})
	p.serve(t, "faq/en.json", map[string]string{"why": "Pourquoi donc ?"})

	res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
	require.NoError(t, err, "a block the writer refuses does not stop the pull")
	assert.Equal(t, `{"title": "Bienvenue", "body": "Read this first", "last": "Terminé"}`+"\n", p.read(t, "site/fr.json"),
		"the other translation of the file is written, and the refused one is not")
	assert.Equal(t, `{"why": "Pourquoi donc ?"}`+"\n", p.read(t, "faq/fr.json"), "the other file is written")
	require.Len(t, res.Unwritten, 1)
	title := res.Unwritten[0]
	assert.Equal(t, bowrainconn.UnwrittenEdition{File: "site/fr.json", Block: "title", Language: "fr", Reason: title.Reason}, title)
	assert.Contains(t, title.Reason, "the json writer cannot write block title")
	assert.Contains(t, title.Reason, errRefusedWording.Error())
	assert.EqualValues(t, 42, p.conn.refs.Ref("main").Content, "the position moves past what the server sent")

	t.Run("it is written once the writer takes it", func(t *testing.T) {
		delete(p.refuse, "title")
		res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
		require.NoError(t, err)
		assert.Empty(t, res.Unwritten)
		assert.Contains(t, p.read(t, "site/fr.json"), `"title": "Soyez les bienvenus"`)
	})
}

// TestPull_AForcedPullDropsWhatWasHeld pins that a pull which restarts the
// stream forgets the translations kept for another try: the server sends
// every translation again.
func TestPull_AForcedPullDropsWhatWasHeld(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.serve(t, "help/en.json", map[string]string{"topic": "Pour commencer"})
	res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
	require.NoError(t, err)
	require.Len(t, res.Unwritten, 1)
	held := bproject.LoadSyncCache(p.conn.project.Layout).Unwritten
	require.Len(t, held["main"], 1, "the translation is kept in the checkout's sync cache")

	// The server no longer holds the translation, so a replay sends none.
	p.served, p.cursor = nil, 44
	res, err = p.conn.Pull(ctx, bowrainconn.PullOptions{Force: true})
	require.NoError(t, err)
	assert.Empty(t, res.Unwritten)
	assert.Empty(t, bproject.LoadSyncCache(p.conn.project.Layout).Unwritten)
}

// TestPull_AFailureThatIsNoRefusalStillStopsThePull pins what stays a
// failure: a translation whose file cannot be written at all, here because
// its place is taken by a directory, fails the pull and leaves the position
// where it was.
func TestPull_AFailureThatIsNoRefusalStillStopsThePull(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.serve(t, "faq/en.json", map[string]string{"why": "Pourquoi donc ?"})
	blocked := filepath.Join(p.root, "faq", "fr.json")
	require.NoError(t, os.Remove(blocked))
	require.NoError(t, os.MkdirAll(filepath.Join(blocked, "taken"), 0o755))

	_, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cursor not advanced")
	assert.Zero(t, p.conn.refs.Ref("main").Content)
}

// second builds another connector on the project, as another process that
// works on the checkout holds one, with the sync cache it loaded.
func (p *unwrittenProject) second(cache *bproject.SyncCache) *BowrainSourceConnector {
	c := *p.conn
	c.cache = cache
	c.noteCache()
	c.refs = refcache.Load(p.conn.project.Layout, p.conn.refs.ServerURL, p.conn.refs.ProjectID)
	c.noteRefs()
	c.baselineSet = false
	return &c
}

// kept reads the translations the checkout's sync cache file holds.
func (p *unwrittenProject) kept() []bproject.HeldEdition {
	return bproject.LoadSyncCache(p.conn.project.Layout).Unwritten["main"]
}

// TestPull_ReadsTheKeptTranslationsUnderItsLock pins that a pull works from
// the kept translations the sync cache file holds, read once it holds the
// checkout's sync lock. Another connector loaded its sync cache before a pull
// kept a translation, and reads the position after it. Its own pull tries the
// kept translation again and keeps it. Working from the list it loaded, it
// would save an empty one beside the new position, and the translation would
// be gone.
func TestPull_ReadsTheKeptTranslationsUnderItsLock(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.serve(t, "help/en.json", map[string]string{"topic": "Pour commencer"})
	loadedEarly := bproject.LoadSyncCache(p.conn.project.Layout)

	res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
	require.NoError(t, err)
	require.Len(t, res.Unwritten, 1)
	require.Len(t, p.kept(), 1)

	other := p.second(loadedEarly)
	require.EqualValues(t, 42, other.refs.Ref("main").Content, "it read the position the pull saved")
	res, err = other.Pull(ctx, bowrainconn.PullOptions{})
	require.NoError(t, err)
	assert.Len(t, res.Unwritten, 1, "the pull tried the kept translation again")
	assert.Len(t, p.kept(), 1, "and it is still kept")
}

// TestPull_WaitsForTheCheckoutsSyncLock pins that one pull at a time works on
// a checkout: a pull waits while the lock on the sync state is held.
func TestPull_WaitsForTheCheckoutsSyncLock(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.serve(t, "faq/en.json", map[string]string{"why": "Pourquoi donc ?"})

	held, err := filehome.Lock(ctx, bproject.SyncCachePathFor(p.conn.project.Layout))
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the pull finished while another writer held the sync lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	assert.Equal(t, `{"why": "Pourquoi ?"}`+"\n", p.read(t, "faq/fr.json"), "and wrote nothing meanwhile")

	held.Unlock()
	require.NoError(t, held.Close())
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the pull did not go on once the lock was free")
	}
	assert.Equal(t, `{"why": "Pourquoi donc ?"}`+"\n", p.read(t, "faq/fr.json"))
}

// TestClose_KeepsTheTranslationsAPullKept pins that only a pull changes the
// kept translations. A connector that loaded its sync cache before a pull
// kept one saves the list the file holds when it closes, and not its own.
func TestClose_KeepsTheTranslationsAPullKept(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.serve(t, "help/en.json", map[string]string{"topic": "Pour commencer"})
	other := p.second(bproject.LoadSyncCache(p.conn.project.Layout))

	res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
	require.NoError(t, err)
	require.Len(t, res.Unwritten, 1)

	require.NoError(t, other.Close())
	assert.Len(t, p.kept(), 1, "the translation the pull kept is still in the file")
}

// position reads the stream's position from the checkout's ref file.
func (p *unwrittenProject) position() int64 {
	return refcache.Load(p.conn.project.Layout, p.conn.refs.ServerURL, p.conn.refs.ProjectID).Ref("main").Content
}

// TestClose_KeepsThePositionAPullMovedTo pins that a connector which consumed
// nothing saves the position the ref file holds. One connector loads the
// position, another pulls and moves it on, and the first closes. The position
// stays where the pull left it, so the next pull asks the server from there,
// is served nothing, and writes nothing into the tree a second time. Saving
// the position it loaded, the closing connector would send the next pull back
// to the start of the feed.
func TestClose_KeepsThePositionAPullMovedTo(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.serve(t, "faq/en.json", map[string]string{"why": "Pourquoi donc ?"})
	older := p.second(bproject.LoadSyncCache(p.conn.project.Layout))

	res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
	require.NoError(t, err)
	require.Equal(t, 1, res.BlocksPulled)
	require.Equal(t, int64(42), p.position(), "the pull moved the position on")
	written := p.read(t, "faq/fr.json")
	require.Contains(t, written, "Pourquoi donc ?")

	require.NoError(t, older.Close())
	assert.Equal(t, int64(42), p.position(), "the closing connector left the position where the pull moved it")

	later := p.second(bproject.LoadSyncCache(p.conn.project.Layout))
	res, err = later.Pull(ctx, bowrainconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, []int64{0, 42}, p.asked, "the next pull asks from the later position")
	assert.Zero(t, res.BlocksPulled, "and nothing is pulled a second time")
	assert.Equal(t, written, p.read(t, "faq/fr.json"))
}

// TestClose_KeepsAPositionAForcedPullStartedAgain pins the same rule the other
// way. A forced pull starts the stream again against a server whose feed now
// ends below the recorded position. A connector that loaded the higher
// position and consumed nothing closes, and the lower position stands.
// Saving the one it loaded would put the position past the end of the feed,
// and every later pull would be served nothing.
func TestClose_KeepsAPositionAForcedPullStartedAgain(t *testing.T) {
	ctx := context.Background()
	p := newUnwrittenProject(t)
	p.serve(t, "faq/en.json", map[string]string{"why": "Pourquoi donc ?"})
	_, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
	require.NoError(t, err)
	require.Equal(t, int64(42), p.position())
	older := p.second(bproject.LoadSyncCache(p.conn.project.Layout))

	p.cursor = 7
	_, err = p.conn.Pull(ctx, bowrainconn.PullOptions{Force: true})
	require.NoError(t, err)
	require.Equal(t, int64(7), p.position(), "the forced pull started the stream again")

	require.NoError(t, older.Close())
	assert.Equal(t, int64(7), p.position(), "the closing connector left the position the forced pull recorded")
}

// TestPull_ReportsAKeptTranslationItCanNoLongerTry pins that a kept
// translation never leaves the list unseen. One whose block was not kept with
// it, or no longer reads, cannot be tried again. The pull lists it as
// unwritten, with the reason it was refused for and that it is no longer held,
// and then holds it no longer.
func TestPull_ReportsAKeptTranslationItCanNoLongerTry(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		block json.RawMessage
	}{
		{"its block was not kept", nil},
		{"its block no longer reads", json.RawMessage(`"not a block"`)},
		{"its block holds no translation", json.RawMessage(`{"item_name": "help/en.json", "name": "topic"}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newUnwrittenProject(t)
			p.serve(t, "help/en.json", map[string]string{"topic": "Pour commencer"})
			_, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
			require.NoError(t, err)

			cache := bproject.LoadSyncCache(p.conn.project.Layout)
			require.Len(t, cache.Unwritten["main"], 1)
			cache.Unwritten["main"][0].Block = tc.block
			require.NoError(t, cache.Save(p.conn.project.Layout))

			res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
			require.NoError(t, err)
			require.Len(t, res.Unwritten, 1, "the pull lists it")
			u := res.Unwritten[0]
			assert.Equal(t, "help/fr.json", u.File)
			assert.Equal(t, "topic", u.Block)
			assert.Contains(t, u.Reason, "would be dropped", "with the reason it was refused for")
			assert.Contains(t, u.Reason, "cannot be tried again and is no longer held")
			assert.Empty(t, p.kept())

			res, err = p.conn.Pull(ctx, bowrainconn.PullOptions{})
			require.NoError(t, err)
			assert.Empty(t, res.Unwritten, "it was listed once, as it left")
		})
	}
}

// refusedFileXLIFF is a bilingual XLIFF file of two units translated into
// French. The file holds note in two segments, and a translation the server
// sends undivided cannot be written to them, so the XLIFF writer refuses it
// by name (TestWriter_SegmentsThatLeaveOutTheSpaceBetweenAreRefused in
// core/formats/xliff); plain holds an ordinary translation.
const refusedFileXLIFF = `<?xml version="1.0" encoding="UTF-8"?>
<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">
  <file original="note.txt" source-language="en" target-language="fr" datatype="plaintext">
    <body>
      <trans-unit id="note">
        <source>This is one. This is two.</source>
        <seg-source><mrk mtype="seg" mid="1">This is one.</mrk> <mrk mtype="seg" mid="2">This is two.</mrk></seg-source>
        <target><mrk mtype="seg" mid="1">Ceci est un.</mrk> <mrk mtype="seg" mid="2">Ceci est deux.</mrk></target>
      </trans-unit>
      <trans-unit id="plain">
        <source>Hello</source>
        <target>Bonjour</target>
      </trans-unit>
    </body>
  </file>
</xliff>
`

// refusedFilePull is a project of refusedFileXLIFF with the target
// out/{lang}/{path}.xlf, connected to a server that answers a pull with the
// blocks in served at cursor 7.
type refusedFilePull struct {
	root   string
	conn   *BowrainSourceConnector
	served []apiclient.SyncBlock
}

func newRefusedFilePull(t *testing.T) *refusedFilePull {
	t.Helper()
	p := &refusedFilePull{root: t.TempDir()}
	require.NoError(t, os.WriteFile(filepath.Join(p.root, "note.xlf"), []byte(refusedFileXLIFF), 0o644))
	app := testApp(t)
	app.InitRegistries()

	const cursor = 7
	mux := http.NewServeMux()
	metaPath := "/api/v1/projects/proj123"
	mux.HandleFunc(metaPath, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.ProjectMetadata{ID: "proj123", DefaultSourceLanguage: "en", TargetLanguages: []string{"fr"}})
	})
	mux.HandleFunc(metaPath+"/sync/main/pull", func(w http.ResponseWriter, r *http.Request) {
		blocks := p.served
		if at, _ := strconv.ParseInt(r.URL.Query().Get("cursor"), 10, 64); at >= cursor {
			blocks = nil
		}
		_ = json.NewEncoder(w).Encode(apiclient.RichPullResponse{Cursor: cursor, Blocks: blocks})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	proj, err := bproject.InitProject(t.Context(), p.root, &bproject.Recipe{
		Defaults:    coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []coreproj.Collection{{Path: "note.xlf", Target: "out/{lang}/{path}.xlf"}},
		Server:      &bproject.ServerSpec{URL: srv.URL + "/projects/proj123", Stream: "main"},
	})
	require.NoError(t, err)
	client := apiclient.NewProjectBearerClient(srv.URL, "proj123", "test-token")
	client.SetStream("main")
	p.conn = &BowrainSourceConnector{
		app: app, project: proj, client: client, formatReg: app.FormatReg,
		cache: bproject.LoadSyncCache(proj.Layout), refs: refcache.Load(proj.Layout, config.NormalizeServerURL(srv.URL), "proj123"),
		stream: "main", maxBatch: 1000,
	}
	t.Cleanup(func() { _ = p.conn.Close() })
	return p
}

// serve makes the server hold french as the translation of each unit, for
// the next pull.
func (p *refusedFilePull) serve(t *testing.T, french map[string]string) {
	t.Helper()
	blocks, err := p.conn.readBlocks(context.Background(), filepath.Join(p.root, "note.xlf"), "xliff")
	require.NoError(t, err)
	for _, b := range blocks {
		if text, ok := french[b.ID]; ok {
			b.SetTargetRuns("fr", []model.Run{model.TextR(text)})
			p.served = append(p.served, apiclient.BlockToSyncBlock(b, "note.xlf"))
		}
	}
	require.Len(t, p.served, len(french))
}

// TestPull_ReportsEveryTranslationOfAFileItDidNotWrite pins the report of a
// file the pull could not write at all. The server sends a new translation of
// note, which the XLIFF writer refuses, so the file's change set writes
// nothing and out/fr/note.xlf is not created. The translation of plain the
// file would hold is missing with it, so the report lists both translations,
// and its summary sentence holds: every translation it leaves out was
// written.
func TestPull_ReportsEveryTranslationOfAFileItDidNotWrite(t *testing.T) {
	ctx := context.Background()
	p := newRefusedFilePull(t)
	p.serve(t, map[string]string{"note": "Voici une phrase."})
	target := filepath.Join(p.root, "out", "fr", "note.xlf")

	check := func(t *testing.T, res *bowrainconn.PullResult) {
		t.Helper()
		assert.NoFileExists(t, target, "the file is not written")
		assert.Zero(t, res.FilesWritten)
		require.Len(t, res.Unwritten, 2, "both translations of the file are reported: %+v", res.Unwritten)
		note, plain := res.Unwritten[0], res.Unwritten[1]
		assert.Equal(t, bowrainconn.UnwrittenEdition{File: "out/fr/note.xlf", Block: "note", Language: "fr", Reason: note.Reason}, note)
		assert.Contains(t, note.Reason, "the xliff writer cannot write block note")
		assert.Equal(t, bowrainconn.UnwrittenEdition{File: "out/fr/note.xlf", Block: "plain", Language: "fr", Reason: plain.Reason}, plain)
		assert.Contains(t, plain.Reason, "out/fr/note.xlf was not written, because the translation of block note could not be written")

		var text strings.Builder
		bowrainconn.WriteUnwritten(&text, res.Unwritten)
		assert.Contains(t, text.String(), "2 translations were not written.")
		assert.Contains(t, text.String(), "out/fr/note.xlf (fr), block plain: out/fr/note.xlf was not written")
	}

	res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, res.BlocksPulled)
	check(t, res)

	t.Run("the next pull tries the held one again and reports the file the same way", func(t *testing.T) {
		res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
		require.NoError(t, err)
		assert.Zero(t, res.BlocksPulled, "the server sends nothing twice")
		check(t, res)
		require.Len(t, bproject.LoadSyncCache(p.conn.project.Layout).Unwritten["main"], 1, "only the refused translation is held")
	})
}

// TestPull_WritesTheOtherNewTranslationOfAFileThatExists pins the case
// beside it: out/fr/note.xlf exists, and one pull brings new translations of
// both units. The writer refuses note's, so the pull sends plain's again
// without it (pullEdition), and plain's is written. The report lists note
// alone, and its summary sentence holds.
func TestPull_WritesTheOtherNewTranslationOfAFileThatExists(t *testing.T) {
	ctx := context.Background()
	p := newRefusedFilePull(t)
	target := filepath.Join(p.root, "out", "fr", "note.xlf")
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o755))
	require.NoError(t, os.WriteFile(target, []byte(refusedFileXLIFF), 0o644))
	p.serve(t, map[string]string{"note": "Voici une phrase.", "plain": "Salut"})

	res, err := p.conn.Pull(ctx, bowrainconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, res.FilesWritten)
	require.Len(t, res.Unwritten, 1, "only the refused translation is reported: %+v", res.Unwritten)
	assert.Equal(t, "note", res.Unwritten[0].Block)
	written, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Contains(t, string(written), "<target>Salut</target>", "the other new translation is written")
	assert.Contains(t, string(written), `<mrk mtype="seg" mid="1">Ceci est un.</mrk> <mrk mtype="seg" mid="2">Ceci est deux.</mrk>`, "the refused unit keeps what the file held")
}
