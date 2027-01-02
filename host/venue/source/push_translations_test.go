package source

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/storage/compression"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// takingVenue holds the texts and the translations of proj1 as a push leaves
// them, says which texts have no translation, and takes one for each of those.
type takingVenue struct {
	*httptest.Server
	tree venue.Tree
	// texts are the texts by document and key.
	texts map[[2]string]*model.Block
	// held are the translations by document, key and language.
	held map[[3]string]string
	// had are the hashes of the wordings each of held has had, and wordings makes
	// the venue answer the question about them.
	had      map[[3]string]map[string]bool
	wordings bool
	// asked counts the wordings it was asked about.
	asked int
	// theirs are the translations that somebody changed on the venue.
	theirs map[[3]string]bool
	// older makes the venue answer as one that knows no such question.
	older bool
	// refused are languages the member may not translate into.
	refused []string
	// silent is a language the venue says nothing about.
	silent string
	// chunks are those of the last push, and commit its manifest.
	chunks []*pb.SyncChunk
	commit apiclient.PushCommitRequest
	// commits counts the pushes, inits those that began.
	commits, inits int
	parts          venue.PushParts
	// merges is what every push leaves of the originals changed on the venue.
	merges *venue.PushMerges
	// trees are the answers to the requests for the tree. One that is
	// unchanged has the tag the request had and no items.
	trees []apiclient.TreeResponse
}

func newTakingVenue(t *testing.T) *takingVenue {
	t.Helper()
	v := &takingVenue{
		tree: venue.Tree{}, held: map[[3]string]string{}, texts: map[[2]string]*model.Block{},
		had: map[[3]string]map[string]bool{}, theirs: map[[3]string]bool{},
	}
	mux := http.NewServeMux()
	base := "/api/v1/projects/proj1"
	answer := func(route string, body func(r *http.Request) any) {
		mux.HandleFunc(base+route, func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(body(r)) })
	}
	answer("", func(*http.Request) any {
		return apiclient.ProjectMetadata{ID: "proj1", DefaultSourceLanguage: "en", TargetLanguages: []string{"fr", "nb"}}
	})
	answer("/sync/main/ref", func(*http.Request) any { return ref.Ref{Content: 1} })
	answer("/sync/main/status", func(*http.Request) any {
		return apiclient.PushStatusResponse{PushID: "p1", Status: "completed", Total: 1, Completed: 1, Translations: v.parts.Translations, Merges: v.merges}
	})
	answer("/sync/main/tree", func(r *http.Request) any {
		var asked struct {
			Scope     []string `json:"scope"`
			Languages []string `json:"languages"`
			Have      string   `json:"have"`
		}
		_ = json.NewDecoder(r.Body).Decode(&asked)
		out := apiclient.TreeResponse{Ref: &ref.Ref{Content: 1}}
		if !v.older && len(asked.Languages) > 0 {
			out.Languages, out.RefusedLanguages = slices.DeleteFunc(asked.Languages, func(l string) bool { return l == v.silent }), v.refused
		}
		out.Ref.Decisions = venue.DecisionsComponent(v.commit.Decisions)
		for _, path := range slices.Sorted(maps.Keys(v.tree)) {
			item := v.tree[path]
			item.ID, item.Path, item.Lacks = "item-"+path, path, map[string][]int{}
			for _, key := range item.Keys {
				b := v.texts[[2]string{path, key}]
				item.Context = append(item.Context, model.ComputeIdentity(b).ContextHash)
				item.Record = append(item.Record, venue.RecordHash(b, "en"))
			}
			for _, l := range out.Languages {
				var gaps []int
				for i, key := range item.Keys {
					if _, ok := v.held[[3]string{path, key, l}]; !ok {
						gaps = append(gaps, i)
					}
				}
				if len(gaps) > 0 {
					item.Lacks[l] = venue.Stretches(gaps)
				}
			}
			out.Items = append(out.Items, item)
		}
		if !v.older {
			data, err := json.Marshal([]any{asked.Scope, asked.Languages, out.Items, out.Languages, out.RefusedLanguages})
			if err != nil {
				t.Error(err)
				return nil
			}
			sum := sha256.Sum256(data)
			out.Tag = hex.EncodeToString(sum[:])
			if asked.Have == out.Tag {
				out = apiclient.TreeResponse{Ref: out.Ref, Tag: out.Tag, Unchanged: true}
			}
		}
		v.trees = append(v.trees, out)
		return out
	})
	answer("/sync/main/push/init", func(*http.Request) any {
		v.inits++
		v.chunks = nil
		return apiclient.PushInitResponse{UploadID: "u1", Status: "diff_computed", Ref: &ref.Ref{Content: 1}}
	})
	answer("/sync/main/push/chunks/", func(r *http.Request) any {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return nil
		}
		if raw, err := compression.NewPool(nil).Decompress(body); err == nil {
			body = raw
		}
		var chunk pb.SyncChunk
		if err := proto.Unmarshal(body, &chunk); err != nil {
			t.Error(err)
			return nil
		}
		v.chunks = append(v.chunks, &chunk)
		return struct{}{}
	})
	mux.HandleFunc(base+"/sync/main/wordings", func(w http.ResponseWriter, r *http.Request) {
		if !v.wordings {
			http.NotFound(w, r)
			return
		}
		var q struct {
			Language string
			Here     bool
			Wordings []venue.AskedWording
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&q))
		assert.True(t, q.Here)
		never := []int{}
		for i, a := range q.Wordings {
			v.asked++
			if !v.had[[3]string{a.Item, a.Unit, q.Language}][a.Hash] {
				never = append(never, i)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"never": never, "here": true})
	})
	mux.HandleFunc(base+"/sync/main/push/commit", func(w http.ResponseWriter, r *http.Request) {
		v.commit = apiclient.PushCommitRequest{}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&v.commit))
		v.commits++
		v.tree, v.parts = v.commit.Tree, venue.PushParts{}
		for _, chunk := range v.chunks {
			for _, sb := range chunk.Blocks {
				b, err := venue.ProtoToBlock(sb)
				assert.NoError(t, err)
				v.texts[[2]string{sb.ItemName, b.Key}] = b
			}
		}
		answer := venue.PushTranslations{Taken: map[string]int{}, Corrected: map[string]int{}, Kept: map[string]int{}}
		for _, st := range v.sent() {
			at := [3]string{st.Item, st.Unit, string(st.Key.Locale)}
			count := answer.Taken
			if _, ok := v.held[at]; ok {
				if !st.Corrects {
					continue
				}
				count = answer.Corrected
				if v.theirs[at] {
					answer.Kept[at[2]]++
					continue
				}
			}
			count[at[2]]++
			v.holds(at, model.RunsText(st.Edition.Runs))
		}
		if !answer.Empty() {
			v.parts.Translations = &answer
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"push_id": "p1", "status": "queued"})
	})
	v.Server = httptest.NewServer(mux)
	t.Cleanup(v.Close)
	return v
}

// holds makes the venue hold words as the translation at.
func (v *takingVenue) holds(at [3]string, words string) {
	v.held[at] = words
	if v.had[at] == nil {
		v.had[at] = map[string]bool{}
	}
	v.had[at][venue.WordingHash(words)] = true
}

// sent are the translations of the last push.
func (v *takingVenue) sent() []venue.FileTranslation {
	var out []venue.FileTranslation
	for _, chunk := range v.chunks {
		for _, st := range chunk.Translations {
			t, err := venue.ProtoToTranslation(st)
			if err == nil {
				out = append(out, t)
			}
		}
	}
	return out
}

// words are the translations of the last push, "language wording" in order.
func (v *takingVenue) words() []string {
	var out []string
	for _, t := range v.sent() {
		out = append(out, string(t.Key.Locale)+" "+model.RunsText(t.Edition.Runs))
	}
	return out
}

// catalogs is a checkout with the texts of an app in one file and their
// translations into French and Norwegian in two others.
func catalogs(t *testing.T, v *takingVenue, files map[string]string) *Connector {
	t.Helper()
	c := checkoutAt(t, v.URL, "/projects/proj1", "proj1", "test-token", "en", files,
		coreproj.Collection{Name: "app", Path: "locales/en.json", Target: "locales/{lang}.json"})
	c.project.Recipe.Defaults.TargetLanguages = []model.LocaleID{"fr", "nb"}
	return c
}

func write(t *testing.T, c *Connector, name, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(c.project.Root, filepath.FromSlash(name)), []byte(body), 0o644))
}

const threeTexts = `{"greeting": "Hello world", "farewell": "Goodbye now", "ok": "OK"}` + "\n"

// The first push of a project brings what its translated files hold: every
// translation but one that repeats the original, each made for the original
// beside it. The next push has none to bring, and one added since goes alone.
func TestPush_BringsTheTranslationsOfTheFiles(t *testing.T) {
	v := newTakingVenue(t)
	c := catalogs(t, v, map[string]string{
		"locales/en.json": threeTexts,
		"locales/fr.json": `{"greeting": "Bonjour", "farewell": "Au revoir", "ok": "OK"}` + "\n",
		"locales/nb.json": `{"greeting": "Hei"}` + "\n",
	})
	want := &venueconn.PushedTranslations{Sent: map[string]int{"fr": 2, "nb": 1}, Refused: map[string]int{}}

	dry, err := c.Push(t.Context(), venueconn.PushOptions{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, want, dry.Translations)
	assert.Zero(t, v.inits, "a dry run sends nothing")

	got, err := c.Push(t.Context(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, want, got.Translations)
	assert.Equal(t, 3, got.BlocksPushed)
	assert.Equal(t, 3, got.BlocksUploaded)
	assert.Equal(t, []string{"fr Au revoir", "fr Bonjour", "nb Hei"}, slices.Sorted(slices.Values(v.words())))
	for _, sent := range v.sent() {
		assert.Contains(t, v.tree["locales/en.json"].Keys, sent.Unit, "under the key the texts are filed by")
		require.NotNil(t, sent.Edition.Derived)
		assert.Contains(t, []string{sourceRev("Hello world"), sourceRev("Goodbye now")}, sent.Edition.Derived.Rev)
	}

	got, err = c.Push(t.Context(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Nil(t, got.Translations)
	assert.Equal(t, 1, v.commits, "nothing is left to push")

	write(t, c, "locales/nb.json", `{"greeting": "Hallo", "farewell": "Ha det"}`+"\n")
	got, err = c.Push(t.Context(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Zero(t, got.BlocksPushed)
	assert.Equal(t, map[string]int{"nb": 1}, got.Translations.Sent)
	assert.Equal(t, []string{"nb Ha det"}, v.words(), "the server has a translation of the other text already")

	// --force sends every text again and still no translation the server has.
	_, err = c.Push(t.Context(), venueconn.PushOptions{Force: true})
	require.NoError(t, err)
	assert.Empty(t, v.words())
}

// A checkout keeps the tree a push fetched. The next push gets it again only if
// it changed, and does the same either way. --force fetches it whole.
func TestPush_KeepsTheTree(t *testing.T) {
	v := newTakingVenue(t)
	c := catalogs(t, v, map[string]string{"locales/en.json": threeTexts, "locales/fr.json": `{"greeting": "Bonjour"}` + "\n"})
	t.Setenv("KAPI_SERVER_TOKEN", "test-token")
	t.Setenv("KAPI_SERVER_URL", v.URL)
	push := func(opts venueconn.PushOptions) (*venueconn.PushResult, bool) {
		t.Helper()
		opened, err := NewSourceConnectorOnStream(t.Context(), c.app, c.project, c.formatReg, "main")
		require.NoError(t, err)
		got, err := opened.Push(t.Context(), opts)
		require.NoError(t, err)
		return got, v.trees[len(v.trees)-1].Unchanged
	}
	got, unchanged := push(venueconn.PushOptions{})
	assert.False(t, unchanged)
	assert.Equal(t, 3, got.BlocksPushed)
	_, unchanged = push(venueconn.PushOptions{})
	assert.False(t, unchanged, "the first push changed it")
	assert.Equal(t, 1, v.commits)

	got, unchanged = push(venueconn.PushOptions{})
	assert.True(t, unchanged)
	assert.Zero(t, got.BlocksPushed)
	assert.Equal(t, 1, v.commits)
	assert.FileExists(t, filepath.Join(c.project.Layout.CacheDir(), treesFileName))

	write(t, c, "locales/en.json", `{"greeting": "Hello again", "farewell": "Goodbye now", "ok": "OK"}`+"\n")
	got, unchanged = push(venueconn.PushOptions{})
	assert.True(t, unchanged)
	assert.Equal(t, 1, got.BlocksPushed, "the push compares its texts with the kept tree")
	assert.Equal(t, 2, v.commits)

	_, unchanged = push(venueconn.PushOptions{DryRun: true})
	assert.False(t, unchanged)
	_, unchanged = push(venueconn.PushOptions{DryRun: true, Force: true})
	assert.False(t, unchanged)
	require.NoError(t, os.RemoveAll(c.project.Layout.CacheDir()))
	_, unchanged = push(venueconn.PushOptions{DryRun: true})
	assert.False(t, unchanged)
	_, unchanged = push(venueconn.PushOptions{DryRun: true})
	assert.True(t, unchanged)
}

// A push of named files brings the translations of those files alone.
func TestPush_OfOneFileBringsItsTranslations(t *testing.T) {
	v := newTakingVenue(t)
	c := checkoutAt(t, v.URL, "/projects/proj1", "proj1", "test-token", "en", map[string]string{
		"en/a.json": `{"a": "First"}`, "fr/a.json": `{"a": "Premier"}`,
		"en/b.json": `{"b": "Second"}`, "fr/b.json": `{"b": "Deuxième"}`,
	}, coreproj.Collection{Name: "app", Path: "en/*.json", Target: "{lang}/{filename}"})
	got, err := c.Push(t.Context(), venueconn.PushOptions{Paths: []string{"en/b.json"}})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"fr": 1}, got.Translations.Sent)
	assert.Equal(t, []string{"fr Deuxième"}, v.words())
}

// A server that does not say what it lacks is sent nothing it did not ask for,
// and the texts go as always.
func TestPush_ToAnOlderServerBringsNoTranslations(t *testing.T) {
	v := newTakingVenue(t)
	v.older = true
	c := catalogs(t, v, map[string]string{"locales/en.json": threeTexts, "locales/fr.json": `{"greeting": "Bonjour"}` + "\n"})
	got, err := c.Push(t.Context(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, 3, got.BlocksPushed)
	assert.Nil(t, got.Translations)
	assert.Empty(t, v.words())

	v = newTakingVenue(t)
	v.silent = "nb"
	c = catalogs(t, v, map[string]string{
		"locales/en.json": threeTexts, "locales/fr.json": `{"greeting": "Bonjour"}` + "\n", "locales/nb.json": `{"greeting": "Hei"}` + "\n",
	})
	_, err = c.Push(t.Context(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"fr Bonjour"}, v.words(), "the server says nothing about nb")
}

// The push counts the translations into a language the member may not write,
// and sends the texts and the other languages.
func TestPush_NamesTheLanguagesItMayNotWrite(t *testing.T) {
	v := newTakingVenue(t)
	v.refused = []string{"fr"}
	c := catalogs(t, v, map[string]string{
		"locales/en.json": threeTexts,
		"locales/fr.json": `{"greeting": "Bonjour", "farewell": "Au revoir"}` + "\n",
		"locales/nb.json": `{"greeting": "Hei"}` + "\n",
	})
	want := &venueconn.PushedTranslations{Sent: map[string]int{"nb": 1}, Refused: map[string]int{"fr": 2}}
	for _, dry := range []bool{true, false} {
		got, err := c.Push(t.Context(), venueconn.PushOptions{DryRun: dry})
		require.NoError(t, err)
		assert.Equal(t, want, got.Translations)
		assert.Equal(t, 3, got.BlocksPushed)
	}
	assert.Equal(t, []string{"nb Hei"}, v.words())

	// With nothing else to send, the push still says what it left.
	got, err := c.Push(t.Context(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, v.commits)
	assert.Equal(t, map[string]int{"fr": 2}, got.Translations.Refused)
	assert.Empty(t, got.Translations.Sent)
}

// A Markdown file whose parts do not line up with the original pairs its texts
// by place alone. The push leaves them out and names the file.
func TestPush_LeavesOutATranslationItCannotPair(t *testing.T) {
	v := newTakingVenue(t)
	c := checkoutAt(t, v.URL, "/projects/proj1", "proj1", "test-token", "en", map[string]string{
		"en/guide.md": "# Guide\n\nFirst paragraph.\n\nSecond paragraph.\n",
		"fr/guide.md": "# Manuel\n\nPremier paragraphe.\n\nUn autre.\n\nDeuxième paragraphe.\n",
	}, coreproj.Collection{Name: "docs", Path: "en/*.md", Target: "{lang}/{filename}"})
	got, err := c.Push(t.Context(), venueconn.PushOptions{})
	require.NoError(t, err)
	require.NotNil(t, got.Translations)
	assert.Equal(t, []string{"fr/guide.md"}, got.Translations.UnpairedFiles)
	assert.NotContains(t, strings.Join(v.words(), "\n"), "Un autre")
}

// A decision about a translation, and the record of who made it, go along with
// the translation, also when the server heard of them before it had one.
func TestPush_SendsTheRecordsOfATranslationAlong(t *testing.T) {
	v := newTakingVenue(t)
	c := catalogs(t, v, map[string]string{"locales/en.json": threeTexts})
	c.project.Recipe.Defaults.TargetLanguages = []model.LocaleID{"fr"}
	up(t, c)
	approve(t, c, "locales/en.json", "greeting", "fr")
	v.older = true // the server hears of the records and is sent no translation
	_, err := c.Push(t.Context(), venueconn.PushOptions{})
	require.NoError(t, err)
	require.NotEmpty(t, v.commit.Writes)
	require.Len(t, v.commit.Decisions, 1)
	_, err = c.Push(t.Context(), venueconn.PushOptions{})
	require.NoError(t, err)
	require.Equal(t, 1, v.commits, "the records are not sent again on their own")

	v.older = false
	got, err := c.Push(t.Context(), venueconn.PushOptions{})
	require.NoError(t, err)
	require.NotNil(t, got.Translations)
	assert.Equal(t, 2, v.commits)
	sent := map[string]bool{}
	for _, tr := range v.sent() {
		sent[tr.Unit] = true
		assert.NotEqual(t, model.Origin{}, tr.Edition.Origin, "the server hears how it was made")
	}
	require.NotEmpty(t, sent)
	written := map[string]bool{}
	for _, w := range v.commit.Writes {
		assert.Equal(t, venue.WriterTool, w.Writer)
		written[w.Unit] = true
	}
	assert.Equal(t, sent, written)
	require.Len(t, v.commit.Decisions, 1)
	assert.Contains(t, sent, v.commit.Decisions[0].Unit)
}

// The draft of a model arrives as a draft, and what the file says itself about
// a translation stands.
func TestStampOrigins(t *testing.T) {
	model1 := model.Origin{Kind: model.OriginAI, Engine: "demo", PromptContract: 1}
	recycled := model.Origin{Kind: model.OriginMemory, Tool: "recycle"}
	stated := model.Origin{Kind: model.OriginHuman}
	texts := []struct {
		held, want model.Edition
		made       model.Origin
	}{
		{made: model1, want: model.Edition{Origin: model1, Status: "draft"}},
		{made: recycled, want: model.Edition{Origin: recycled}},
		{made: model1, held: model.Edition{Status: "reviewed"}, want: model.Edition{Origin: model1, Status: "reviewed"}},
		{made: model1, held: model.Edition{Origin: stated}, want: model.Edition{Origin: stated}},
		{want: model.Edition{}},
	}
	var carried carriedTranslations
	made := map[[3]string]model.Origin{}
	for i, text := range texts {
		unit := strconv.Itoa(i)
		carried.send = append(carried.send, venue.FileTranslation{Item: "a.json", Unit: unit, Key: model.Variant("fr"), Edition: text.held})
		if text.made != (model.Origin{}) {
			made[[3]string{"a.json", unit, "fr"}] = text.made
		}
	}
	carried.stampOrigins(made)
	for i, text := range texts {
		assert.Equal(t, text.want, carried.send[i].Edition, i)
	}
}

// A preview is content alone: it asks about no language.
func TestPush_APreviewBringsNoTranslations(t *testing.T) {
	c := catalogs(t, newTakingVenue(t), map[string]string{"locales/en.json": threeTexts, "locales/fr.json": `{"greeting": "Bonjour"}` + "\n"})
	c.SetPreview(venue.OverlayOrigin{Kind: venue.OriginPreview}, "")
	files, err := c.translatedFiles(t.Context())
	require.NoError(t, err)
	assert.Nil(t, files)
}
