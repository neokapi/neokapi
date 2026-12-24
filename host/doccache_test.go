package host

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/jsx"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDocCache_StreamingRoundTrip records a parsed document (blocks + a skeleton)
// through the streaming sink and replays it through the streaming source, with no
// whole-document buffering: parts come back one at a time, and the skeleton is
// opened lazily from its file (a process-only consumer never opens it).
func TestDocCache_StreamingRoundTrip(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "m.json")
	require.NoError(t, os.WriteFile(src, []byte(`{"a":"Apple","b":"Banana"}`), 0o644))

	c, err := OpenDocCache(filepath.Join(dir, "cache"))
	require.NoError(t, err)
	defer c.Close()

	// Miss → record a document streaming: two blocks + a skeleton entry.
	require.Nil(t, c.OpenDocument(src, "k"), "cold cache is a miss")
	rec := c.RecordDocument(src, "k", "json")
	require.NotNil(t, rec)
	rec.SkeletonStore().WriteText([]byte("{"))
	for _, b := range []*model.Block{mkBlock("a", "Apple"), mkBlock("b", "Banana")} {
		require.NoError(t, rec.Add(&model.Part{Type: model.PartBlock, Resource: b}))
		rec.SkeletonStore().WriteRef(b.ID)
	}
	rec.SkeletonStore().WriteText([]byte("}"))
	require.NoError(t, rec.Commit())

	// Hit → stream parts back one at a time.
	doc := c.OpenDocument(src, "k")
	require.NotNil(t, doc, "after record, the document is a hit")
	defer doc.Close()
	ch := make(chan *model.Part, 1)
	go func() { _ = doc.Feed(context.Background(), ch) }()
	var got []string
	for p := range ch {
		if b, ok := p.Resource.(*model.Block); ok {
			got = append(got, b.SourceText())
		}
	}
	assert.Equal(t, []string{"Apple", "Banana"}, got, "parts replay in order from the streamed log")

	// The skeleton is a real file, opened lazily and streamed entry-by-entry.
	skel, serr := doc.OpenSkeleton()
	require.NoError(t, serr)
	require.NotNil(t, skel, "a recorded skeleton is available to a writer")
	defer skel.Close()
	refs := 0
	for {
		e, err := skel.Next()
		if err != nil {
			break
		}
		if e.Type == format.SkeletonRef {
			refs++
		}
	}
	assert.Equal(t, 2, refs, "skeleton streams its block refs from the file")

	// Staleness: change the source → miss (re-parse).
	require.NoError(t, os.WriteFile(src, []byte(`{"a":"Cherry"}`), 0o644))
	assert.Nil(t, c.OpenDocument(src, "k"), "a changed source is a miss")
}

// An empty file is neither recorded nor served, so the read itself finds it
// empty each time, also when an entry was recorded for the file before.
func TestDocCache_NeverServesAnEmptyFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "empty.txt")
	require.NoError(t, os.WriteFile(src, nil, 0o644))
	app := &App{SourceLang: "en"}
	app.InitRegistries()
	c, err := OpenDocCache(filepath.Join(dir, "cache"))
	require.NoError(t, err)
	t.Cleanup(c.Close)
	app.docCache = c

	assert.Nil(t, c.RecordDocument(src, "k", "plaintext"))
	for range 2 {
		ctx := observeEmptyReads(t.Context())
		blocks, err := app.readBlocksAs(ctx, "", src, "", nil, "en")
		require.NoError(t, err)
		assert.Empty(t, blocks)
		assert.True(t, emptyReadsFrom(ctx).has(src))
	}
}

// #1449 (same family). A recorded-but-missing skeleton is an ERROR, not "this
// document has no skeleton". Conflating the two made a run reconstruct the file
// from the content model alone (losing the source's exact formatting) and
// report success.
func TestDocCache_RecordedSkeletonMissing_IsAnError(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "m.json")
	require.NoError(t, os.WriteFile(src, []byte(`{"a":"Apple"}`), 0o644))

	c, err := OpenDocCache(filepath.Join(dir, "cache"))
	require.NoError(t, err)
	defer c.Close()

	rec := c.RecordDocument(src, "k", "json")
	require.NotNil(t, rec)
	rec.SkeletonStore().WriteText([]byte("{"))
	require.NoError(t, rec.Add(&model.Part{Type: model.PartBlock, Resource: mkBlock("a", "Apple")}))
	rec.SkeletonStore().WriteRef("a")
	require.NoError(t, rec.Commit())

	doc := c.OpenDocument(src, "k")
	require.NotNil(t, doc)
	defer doc.Close()

	// Delete the skeleton the index promised.
	cd, ok := doc.(*cachedDocument)
	require.True(t, ok)
	require.NotEmpty(t, cd.skeletonPath, "the entry must have recorded a skeleton for this to be meaningful")
	require.NoError(t, os.Remove(cd.skeletonPath))

	skel, serr := doc.OpenSkeleton()
	require.Error(t, serr, "a promised-but-absent skeleton must not read as 'no skeleton'")
	assert.Nil(t, skel)
	assert.Contains(t, serr.Error(), cd.skeletonPath)
}

// The other half: a document that recorded NO skeleton (a generative format)
// still reports (nil, nil), the guard refuses faults, not skeleton-less formats.
func TestDocCache_NoSkeletonRecorded_IsNotAnError(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "m.json")
	require.NoError(t, os.WriteFile(src, []byte(`{"a":"Apple"}`), 0o644))

	c, err := OpenDocCache(filepath.Join(dir, "cache"))
	require.NoError(t, err)
	defer c.Close()

	rec := c.RecordDocument(src, "k", "json")
	require.NotNil(t, rec)
	// No SkeletonStore() calls at all, a lean, skeleton-less recording.
	require.NoError(t, rec.Add(&model.Part{Type: model.PartBlock, Resource: mkBlock("a", "Apple")}))
	require.NoError(t, rec.Commit())

	doc := c.OpenDocument(src, "k")
	require.NotNil(t, doc)
	defer doc.Close()

	skel, serr := doc.OpenSkeleton()
	require.NoError(t, serr)
	assert.Nil(t, skel)
}

// TestDocCache_PreservesBlockAnnotations guards a real corruption bug: the
// streaming cache serializes each block's stand-off annotations and, on replay,
// drops any whose payload type is not registered (see fromCachedAnnotations). A
// block served from cache must come back with its annotations intact. The
// jsx/.kbf.json reader stashes the block's content hash (plus placeholders and
// preview) in a KBFAnnotation. If that type is not registered, cache replay
// strips it and reconstructed .kbf.json targets lose their hashes. `kapi up`
// then fails at random, since its per-locale converge workers share the cache
// and race on the same cached source document.
func TestDocCache_PreservesBlockAnnotations(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "App.kbf.json")
	require.NoError(t, os.WriteFile(src, []byte(`{"schemaVersion":"1.0"}`), 0o644))

	c, err := OpenDocCache(filepath.Join(dir, "cache"))
	require.NoError(t, err)
	defer c.Close()

	block := mkBlock("src/App.tsx:38:0", "Home")
	block.SetAnno(jsx.AnnotationType, &jsx.KBFAnnotation{
		Hash: "kRS4Hxwnmv9", DocumentID: "src/App.tsx", DocumentPath: "src/App.tsx",
	})

	require.Nil(t, c.OpenDocument(src, "k"), "cold cache is a miss")
	rec := c.RecordDocument(src, "k", "kbf")
	require.NotNil(t, rec)
	require.NoError(t, rec.Add(&model.Part{Type: model.PartBlock, Resource: block}))
	require.NoError(t, rec.Commit())

	doc := c.OpenDocument(src, "k")
	require.NotNil(t, doc, "after record, the document is a hit")
	defer doc.Close()
	ch := make(chan *model.Part, 1)
	go func() { _ = doc.Feed(context.Background(), ch) }()
	var got *model.Block
	for p := range ch {
		if b, ok := p.Resource.(*model.Block); ok {
			got = b
		}
	}
	require.NotNil(t, got, "the block replays from cache")

	raw, ok := got.Anno(jsx.AnnotationType)
	require.True(t, ok, "the KBFAnnotation must survive the cache round-trip (payload type must be registered)")
	ann, ok := raw.(*jsx.KBFAnnotation)
	require.True(t, ok, "the rehydrated annotation is a *KBFAnnotation")
	assert.Equal(t, "kRS4Hxwnmv9", ann.Hash, "the block content hash must survive cache replay")
}

// TestDocCache_EntryFromAnotherBuildIsAMiss pins that an entry another build
// recorded is re-parsed rather than replayed. What a reader emits from a file is
// decided by the reader's code as much as by the bytes. A release that names
// blocks differently, or emits a new annotation, produces a different part
// stream from the same content hash. Replaying the previous release's parse
// measures content the current reader would not produce.
func TestDocCache_EntryFromAnotherBuildIsAMiss(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "m.json")
	require.NoError(t, os.WriteFile(src, []byte(`{"a":"Apple"}`), 0o644))

	c, err := OpenDocCache(filepath.Join(dir, "cache"))
	require.NoError(t, err)
	defer c.Close()

	recorded := version.Version
	t.Cleanup(func() { version.Version = recorded })

	rec := c.RecordDocument(src, "k", "json")
	require.NotNil(t, rec)
	require.NoError(t, rec.Add(&model.Part{Type: model.PartBlock, Resource: mkBlock("a", "Apple")}))
	require.NoError(t, rec.Commit())

	doc := c.OpenDocument(src, "k")
	require.NotNil(t, doc, "the build that recorded the entry replays it")
	doc.Close()

	version.Version = recorded + "+next"
	assert.Nil(t, c.OpenDocument(src, "k"),
		"another build must re-parse rather than replay a stream it did not produce")
}

// TestDocCache_KeepsEveryEdition pins that a block replays from the cache with
// every edition it was recorded with: the edition it was read in, a target, a
// same-language channel edition, a translation filed under no language, the
// editions its document holds natively, and a derivation.
func TestDocCache_KeepsEveryEdition(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "m.json")
	require.NoError(t, os.WriteFile(src, []byte(`{"a":"Apple"}`), 0o644))

	c, err := OpenDocCache(filepath.Join(dir, "cache"))
	require.NoError(t, err)
	defer c.Close()

	b := mkBlock("a", "Apple")
	b.SourceLocale = "en"
	b.SetEditionStatus(model.EditionKey{}, model.Status(model.SourceStatusEstablished))
	fr := model.Variant("fr")
	b.SetEdition(fr, model.Edition{
		Runs:    []model.Run{model.TextR("Pomme")},
		Status:  model.Status(model.TargetStatusTranslated),
		Origin:  model.Origin{Kind: model.OriginAI, Engine: "e"},
		Score:   0.5,
		Derived: &model.Derivation{From: model.Variant("en"), Rev: "r1"},
	})
	b.MarkNative(fr)
	short := model.EditionKey{Locale: "en", Channel: "short"}
	b.SetEdition(short, model.Edition{Runs: []model.Run{model.TextR("App")}})
	b.SetTargetRuns("", []model.Run{model.TextR("under no "), model.TextR("language")})
	noLanguageSpans := []model.Span{
		{ID: "n0", Range: model.SpanAnchor(model.RunPos{Run: 0}, model.RunPos{Run: 1})},
		{ID: "n1", Range: model.SpanAnchor(model.RunPos{Run: 1}, model.RunPos{Run: 2})},
	}
	b.SetTargetSegmentation("", noLanguageSpans)

	rec := c.RecordDocument(src, "k", "json")
	require.NotNil(t, rec)
	require.NoError(t, rec.Add(&model.Part{Type: model.PartBlock, Resource: b}))
	require.NoError(t, rec.Commit())

	doc := c.OpenDocument(src, "k")
	require.NotNil(t, doc)
	defer doc.Close()
	ch := make(chan *model.Part, 1)
	go func() { _ = doc.Feed(context.Background(), ch) }()
	var got *model.Block
	for p := range ch {
		if gb, ok := p.Resource.(*model.Block); ok {
			got = gb
		}
	}
	require.NotNil(t, got)

	want := maps.Collect(b.EachEdition)
	assert.Equal(t, want, maps.Collect(got.EachEdition), "every edition replays as recorded")
	assert.Equal(t, b.EditionKeys(), got.EditionKeys())
	assert.Equal(t, []model.EditionKey{{Locale: "en"}, fr}, got.NativeEditions())
	unlabelled, ok := got.TargetEdition("")
	require.True(t, ok, "the translation filed under no language replays")
	assert.Equal(t, "under no language", model.RunsText(unlabelled.Runs))
	seg := got.TargetSegmentation("")
	require.NotNil(t, seg, "the overlays on the translation filed under no language replay")
	assert.Equal(t, noLanguageSpans, seg.Spans)
	assert.Nil(t, got.SourceSegmentation())
}

// TestDocCache_KeyNamesTheRecordShape pins that the key carries the shape of
// the records, so a development build, whose version never moves, reads an
// entry of another shape as a miss.
func TestDocCache_KeyNamesTheRecordShape(t *testing.T) {
	assert.Equal(t, partsFormat, buildKey("k").partsFormat)
}

// TestDocCache_KeysKeepPartsApart pins that two keys whose parts would join to
// the same string with a delimiter between them are two entries and name two
// recordings.
func TestDocCache_KeysKeepPartsApart(t *testing.T) {
	a := docKey{build: "v1", partsFormat: "f", config: "a\x00b"}
	b := docKey{build: "v1", partsFormat: "f\x00a", config: "b"}
	assert.NotEqual(t, a, b)
	assert.NotEqual(t, recordingBase(a, "h"), recordingBase(b, "h"))
}

// TestDocCache_OpensACacheOfTheFirstSchema pins that a cache written with the
// joined config key opens under the split key: its entries are dropped and a
// new recording is filed and found again.
func TestDocCache_OpensACacheOfTheFirstSchema(t *testing.T) {
	cacheDir := t.TempDir()
	dir := filepath.Join(cacheDir, "docs")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	db, err := storage.Open(filepath.Join(dir, "index.db"))
	require.NoError(t, err)
	require.NoError(t, storage.Migrate(db, "doc_cache_migrations", docCacheMigrations[:1]))
	_, err = db.Exec(`INSERT INTO documents VALUES ('a.json', 'dev', 'h', 1, 1, 'p', 's', 'json')`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	c, err := OpenDocCache(cacheDir)
	require.NoError(t, err)
	defer c.Close()
	var n int
	require.NoError(t, c.DB.QueryRow(`SELECT COUNT(*) FROM documents`).Scan(&n))
	assert.Zero(t, n, "the entries of the first schema are dropped")

	src := filepath.Join(t.TempDir(), "a.json")
	require.NoError(t, os.WriteFile(src, []byte(`{"k":"v"}`), 0o644))
	rec := c.newRecorder(src, "cfg", "json")
	require.NotNil(t, rec)
	require.NoError(t, rec.Commit())
	f, st, err := c.openSource(src)
	require.NoError(t, err)
	defer f.Close()
	_, found := c.lookup(src, "cfg", f, st)
	assert.True(t, found, "a recording under the split key is found again")
}

// A part log replaced after the entry was checked is not what the replay
// reads: the log is checked and replayed through one handle.
func TestDocCache_ReplayReadsTheLogItChecked(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "m.json")
	require.NoError(t, os.WriteFile(src, []byte(`{"a":"Apple"}`), 0o644))
	c, err := OpenDocCache(filepath.Join(dir, "cache"))
	require.NoError(t, err)
	defer c.Close()

	rec := c.RecordDocument(src, "k", "json")
	require.NotNil(t, rec)
	require.NoError(t, rec.Add(&model.Part{Type: model.PartBlock, Resource: mkBlock("a", "Apple")}))
	require.NoError(t, rec.Commit())

	doc := c.OpenDocument(src, "k")
	require.NotNil(t, doc)
	defer doc.Close()
	cd, ok := doc.(*cachedDocument)
	require.True(t, ok)
	logPath := cd.log.Name()
	other, err := toCachedParts([]*model.Part{{Type: model.PartBlock, Resource: mkBlock("a", "Swapped")}})
	require.NoError(t, err)
	line, err := json.Marshal(other[0])
	require.NoError(t, err)
	swap := logPath + ".swap"
	require.NoError(t, os.WriteFile(swap, append(line, '\n'), 0o600))
	require.NoError(t, os.Rename(swap, logPath))

	for range 2 {
		ch := make(chan *model.Part, 1)
		go func() { _ = doc.Feed(context.Background(), ch) }()
		var got []string
		for p := range ch {
			if b, ok := p.Resource.(*model.Block); ok {
				got = append(got, b.SourceText())
			}
		}
		assert.Equal(t, []string{"Apple"}, got, "the replay reads the log that was checked, on every feed")
	}
}

func mkBlock(id, text string) *model.Block {
	b := model.NewBlock(id, text)
	b.Translatable = true
	return b
}

// The check of a log decodes every part in it, and a log small enough to keep
// hands those parts to the first feed, so a document is decoded once. A later
// feed reads the log again and sends the same parts.
func TestDocCache_FeedSendsThePartsTheCheckDecoded(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "m.json")
	require.NoError(t, os.WriteFile(src, []byte(`{"a":"Apple","b":"Banana"}`), 0o644))
	c, err := OpenDocCache(filepath.Join(dir, "cache"))
	require.NoError(t, err)
	defer c.Close()

	rec := c.RecordDocument(src, "k", "json")
	require.NotNil(t, rec)
	for _, b := range []*model.Block{mkBlock("a", "Apple"), mkBlock("b", "Banana")} {
		require.NoError(t, rec.Add(&model.Part{Type: model.PartBlock, Resource: b}))
	}
	require.NoError(t, rec.Commit())

	doc := c.OpenDocument(src, "k")
	require.NotNil(t, doc)
	defer doc.Close()
	cd, ok := doc.(*cachedDocument)
	require.True(t, ok)
	assert.Len(t, cd.parts, 2, "the check keeps the parts it decoded")

	for feed := range 2 {
		ch := make(chan *model.Part, 1)
		go func() { _ = doc.Feed(context.Background(), ch) }()
		var got []string
		for p := range ch {
			if b, ok := p.Resource.(*model.Block); ok {
				got = append(got, b.ID+"="+b.SourceText())
			}
		}
		assert.Equal(t, []string{"a=Apple", "b=Banana"}, got, "feed %d sends every part in order", feed+1)
		assert.Nil(t, cd.parts, "the kept parts are sent once")
	}
}
