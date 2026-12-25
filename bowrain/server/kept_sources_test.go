package server

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/screens/screentypes"
)

// textReads counts the reads of a stream's texts, and calls after once one has
// them all.
type textReads struct {
	*bstore.PostgresStore
	mu    sync.Mutex
	reads int
	after func()
}

func (s *textReads) EachSourceText(ctx context.Context, q platstore.SourceTextQuery, fn func(platstore.SourceText) error) (platstore.SourceMark, error) {
	mark, err := s.PostgresStore.EachSourceText(ctx, q, fn)
	s.mu.Lock()
	s.reads++
	after := s.after
	s.mu.Unlock()
	if after != nil {
		after()
	}
	return mark, err
}

// during is how many reads do makes.
func (s *textReads) during(do func()) int {
	count := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.reads
	}
	before := count()
	do()
	return count() - before
}

// keptFixture is the parity project on PostgreSQL, whose marks the kept texts
// go by.
func keptFixture(t *testing.T, caller *decideCaller) (*echo.Echo, *Server, *textReads, string) {
	t.Helper()
	pg, err := bstore.NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	cs := &textReads{PostgresStore: pg}
	e, srv := decideServer(caller, cs)
	return e, srv, cs, seedDecideParity(t, e, cs)
}

// blockSaying is the block of a document whose source is text.
func blockSaying(t *testing.T, cs platstore.BlockWriteStore, pid, stream, item, text string) *venue.StoredBlock {
	t.Helper()
	blocks, err := cs.ItemBlocks(t.Context(), pid, stream, item, nil)
	require.NoError(t, err)
	for _, b := range blocks {
		if b.Block.SourceText() == text {
			return b
		}
	}
	require.Failf(t, "no such block", "%s holds no %q", item, text)
	return nil
}

// After each thing that can change, a server that keeps the texts answers what
// one that has read nothing yet answers. It reads the texts again when they or
// the points they sit at have changed, and at no other time.
func TestKeptSources_AfterEachChange(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, _, cs, pid := keptFixture(t, caller)
	ctx := t.Context()
	name := decisionOf(t, readDecideView(t, e, pid), "name")

	// write changes a block the way a draft, an edit and a decision do.
	write := func(stream, item, text string, change func(*model.Block)) func() {
		return func() {
			w, err := cs.BeginBlockWrite(ctx, pid, stream)
			require.NoError(t, err)
			defer func() { _ = w.Rollback() }()
			held, err := w.Hold(ctx, item, []string{blockSaying(t, cs, pid, stream, item, text).Block.ID})
			require.NoError(t, err)
			require.Len(t, held, 1)
			change(held[0].Block)
			require.NoError(t, w.Store(ctx, held))
			require.NoError(t, w.Commit())
		}
	}
	collection := func(name string) *platstore.Collection {
		c, err := cs.GetCollectionByName(ctx, pid, name, "main")
		require.NoError(t, err)
		return c
	}
	item := func(name string) *platstore.Item {
		it, err := cs.GetItem(ctx, pid, "main", name)
		require.NoError(t, err)
		return it
	}
	document := func(name string, collection string, texts ...string) {
		require.NoError(t, cs.StoreItem(ctx, pid, "main", &platstore.Item{Name: name, Format: "markdown", ItemType: "file", CollectionID: collection}))
		var blocks []*model.Block
		for _, text := range texts {
			blocks = append(blocks, model.NewBlock(name+text, text))
		}
		require.NoError(t, cs.StoreBlocksForItem(ctx, pid, "main", name, blocks))
	}
	const from, account, first = "Sign In from the menu.", "Sign in with your account.", "Please Sign In first."
	for _, tc := range []struct {
		what   string
		stream string
		change func()
		reads  int
	}{
		{"nothing", "main", func() {}, 0},
		{"a draft", "main", write("main", "docs/a.md", first, func(b *model.Block) { b.SetTargetText("fr", "Connectez-vous") }), 0},
		{"its approval", "main", write("main", "docs/a.md", first, func(b *model.Block) {
			b.StampTargetProvenance("fr", model.TargetStatusEstablished, model.Origin{Kind: "human"})
		}), 0},
		{"a block only its owner may edit", "main", func() {
			require.NoError(t, cs.SetBlockAccess(ctx, pid, "main", blockSaying(t, cs, pid, "main", "docs/a.md", first).Block.ID, "restricted", "ada"))
		}, 0},
		{"another language", "main", func() {
			p, err := cs.GetProject(ctx, pid)
			require.NoError(t, err)
			p.TargetLanguages = append(p.TargetLanguages, "de")
			require.NoError(t, cs.UpdateProject(ctx, p))
		}, 0},
		{"a word of a text", "main", write("main", "docs/b.md", account, func(b *model.Block) { b.SetSourceText("SignIn with your account.") }), 1},
		{"a new document", "main", func() { document("docs/d.md", collection("docs").ID, "Sign-in is quick.", "We utilise it.") }, 1},
		{"a document in another collection", "main", func() {
			it := item("docs/d.md")
			it.CollectionID = collection("help").ID
			require.NoError(t, cs.StoreItem(ctx, pid, "main", it))
		}, 1},
		{"where a collection sits", "main", func() {
			c := collection("help")
			c.Context = map[string]string{"brand": "acme", "surface": "docs"}
			require.NoError(t, cs.UpdateCollection(ctx, c))
		}, 1},
		{"a document's name", "main", func() {
			id := item("docs/d.md").ID
			require.NoError(t, cs.ApplyPush(ctx, func(tx platstore.PushApplier) error { return tx.RenameItem(ctx, pid, "main", id, "docs/0.md") }))
		}, 1},
		{"the order of a document", "main", func() {
			require.NoError(t, cs.SetBlockOrder(ctx, pid, "main", "docs/0.md", []string{
				blockSaying(t, cs, pid, "main", "docs/0.md", "We utilise it.").SourceID,
				blockSaying(t, cs, pid, "main", "docs/0.md", "Sign-in is quick.").SourceID,
			}))
		}, 1},
		{"a text that is code now", "main", write("main", "docs/a.md", first, func(b *model.Block) { b.Translatable = false }), 1},
		{"a text that goes", "main", func() {
			require.NoError(t, cs.DeleteBlock(ctx, pid, "main", blockSaying(t, cs, pid, "main", "help/c.md", from).Block.ID))
		}, 1},
		{"a document that goes", "main", func() { require.NoError(t, cs.DeleteItem(ctx, pid, "main", "docs/0.md")) }, 1},
		{"a preview of its own", "preview", func() {
			require.NoError(t, cs.CreateStream(ctx, &platstore.Stream{ProjectID: pid, Name: "preview", Parent: "main", Kind: platstore.StreamKindOverlay}))
			require.NoError(t, cs.CopyItemsFromParent(ctx, pid, "preview", []string{"docs/b.md"}))
		}, 1},
		{"a text of the preview", "preview", write("preview", "docs/b.md", "We utilise the widget.", func(b *model.Block) { b.SetSourceText("Sign-in, then utilise the widget.") }), 1},
		{"a text of its parent", "preview", write("main", "docs/b.md", "We utilise the widget.", func(b *model.Block) { b.SetSourceText("The widget is used.") }), 0},
		{"the parent after that", "main", func() {}, 1},
	} {
		t.Run(tc.what, func(t *testing.T) {
			ask := func(e *echo.Echo) (view screentypes.RulesDecideViewDTO, typed screentypes.RuleConsequenceDTO) {
				require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, pid, "/rules/"+tc.stream+"/decide", nil, &view))
				require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/"+tc.stream+"/decide/consequence", map[string]string{"id": name.ID, "form": "Sign-in"}, &typed))
				return view, typed
			}
			tc.change()
			var view screentypes.RulesDecideViewDTO
			var typed screentypes.RuleConsequenceDTO
			assert.Equal(t, tc.reads, cs.during(func() { view, typed = ask(e) }))
			another, _ := decideServer(caller, cs)
			wantView, wantTyped := ask(another)
			assert.Equal(t, wantView, view)
			assert.Equal(t, wantTyped, typed)
		})
	}
}

// A question whose wordings were all read for is answered from the kept texts.
// One with another wording is read for, however close it is to one of those:
// which spellings are one wording is not for the kept set to say. The wordings
// here differ in case, in how they fold and in where their words end.
func TestKeptSources_AnswerTheWordingsTheyWereReadFor(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, _, cs, pid := keptFixture(t, caller)
	require.NoError(t, cs.StoreItem(t.Context(), pid, "main", &platstore.Item{Name: "docs/w.md", Format: "markdown", ItemType: "file"}))
	var blocks []*model.Block
	for _, text := range []string{
		"Die Straße ist offen.", "DIE STRASSE IST OFFEN.", "The İstanbul office.", "The istanbul office.", "The ISTANBUL office.",
		"Ο λόγος του σας.", "Ο ΛΟΓΟΣ ΣΑΣ.", "กรุณาเข้าสู่ระบบ", "เข้าสู่ระบบ อีกครั้ง", "PLEASE SIGN IN", "please \u017fign in", "sign  in",
	} {
		blocks = append(blocks, model.NewBlock(text, text))
	}
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), pid, "main", "docs/w.md", blocks))
	view := readDecideView(t, e, pid)
	name := decisionOf(t, view, "name")
	for _, form := range []string{"Sign-in", "SIGN IN", "\u017fign in", "Signing in", "ΣΑΣ"} {
		var got, want screentypes.RuleConsequenceDTO
		ask := func(e *echo.Echo, out any) {
			require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide/consequence", map[string]string{"id": name.ID, "form": form}, out), form)
		}
		assert.Zero(t, cs.during(func() { ask(e, &got) }), "a form a person types is one no text has to change for")
		another, _ := decideServer(caller, cs)
		ask(another, &want)
		assert.Equal(t, want, got, form)
	}

	same := func(reads int, what string) {
		t.Helper()
		var got screentypes.RulesDecideViewDTO
		assert.Equal(t, reads, cs.during(func() { got = readDecideView(t, e, pid) }), what)
		another, _ := decideServer(caller, cs)
		assert.Equal(t, readDecideView(t, another, pid), got, what)
	}
	d := newDesktop(t, "prj_decideparityaaaaaaaa")
	remote := &routeRemote{h: e, base: "/api/v1/ws/" + pid + "/context/objects"}
	for _, w := range []struct {
		term, replacement string
		reads             int
	}{
		{"SIGN IN", "log in", 1}, {"\u017fign in", "log in", 1}, {"Straße", "Gasse", 1}, {"STRASSE", "Gasse", 1}, {"straße", "Gasse", 1},
		{"İstanbul", "Ankara", 1}, {"istanbul", "Ankara", 1}, {"ISTANBUL", "Ankara", 1}, {"σας", "μας", 1}, {"ΣΑΣ", "μας", 1},
		{"เข้าสู่ระบบ", "ล็อกอิน", 1}, {"ระบบ", "ล็อกอิน", 1}, {"straße", "STRASSE", 0}, {"Sign-in", "SIGN IN", 0},
	} {
		d.observeAt(t, w.replacement, w.term, map[string]string{"brand": "acme"})
		require.NoError(t, remote.Put(t.Context(), d.push(t)...))
		same(w.reads, w.term+" / "+w.replacement)
		same(0, w.term+" once more")
	}
}

// What one member's count left answers another who may see the project, and
// nobody who may not, whether they never could or no longer can.
func TestKeptSources_ServeWhoMaySeeTheProject(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, _, cs, pid := keptFixture(t, caller)
	mine := readDecideView(t, e, pid)
	name := decisionOf(t, mine, "name")
	assert.Zero(t, cs.during(func() {
		for _, who := range []struct {
			decideCaller
			status int
		}{
			{decideCaller{userID: "member-b", perms: platauth.PermViewContent}, http.StatusOK},
			{decideCaller{userID: "stranger"}, http.StatusForbidden},
			{decideCaller{userID: "translator", perms: platauth.PermTranslate}, http.StatusForbidden},
			{decideCaller{userID: "member-b"}, http.StatusForbidden},
			{decideCaller{userID: "member-a"}, http.StatusForbidden},
		} {
			*caller = who.decideCaller
			var view screentypes.RulesDecideViewDTO
			var typed screentypes.RuleConsequenceDTO
			assert.Equal(t, who.status, decideRoute(t, e, http.MethodGet, pid, "/rules/main/decide", nil, &view), who.userID)
			assert.Equal(t, who.status, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide/consequence", map[string]string{"id": name.ID, "form": "Sign in"}, &typed), who.userID)
			if who.status != http.StatusOK {
				assert.Empty(t, view, who.userID)
				assert.Empty(t, typed, who.userID)
				continue
			}
			require.Len(t, view.Decisions, len(mine.Decisions))
			for i := range view.Decisions {
				assert.Equal(t, mine.Decisions[i].Consequence, view.Decisions[i].Consequence)
				assert.Equal(t, mine.Decisions[i].Reported, view.Decisions[i].Reported)
			}
		}
	}))
}

// A text that is written after a read had the texts, and before it was done, is
// in the next answer: in that of somebody who asked meanwhile and waited for
// the same read, and in that of the next to ask.
func TestKeptSources_AWriteDuringTheRead(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	for what, meanwhile := range map[string]bool{"somebody asks meanwhile": true, "somebody asks after": false} {
		t.Run(what, func(t *testing.T) {
			e, srv, cs, pid := keptFixture(t, caller)
			another, _ := decideServer(caller, cs)
			before := readDecideView(t, another, pid)

			has, finish := make(chan struct{}), make(chan struct{})
			var once sync.Once
			cs.after = func() { once.Do(func() { close(has); <-finish }) }
			var all sync.WaitGroup
			var first, second screentypes.RulesDecideViewDTO
			ask := func(view *screentypes.RulesDecideViewDTO) {
				assert.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodGet, pid, "/rules/main/decide", nil, view))
			}
			all.Go(func() { ask(&first) })
			<-has
			b := blockSaying(t, cs, pid, "main", "docs/b.md", "We utilise the widget.")
			_, err := cs.UpdateBlock(t.Context(), pid, "main", b.Block.ID, func(sb *venue.StoredBlock) error {
				sb.Block.SetSourceText("Sign-in, then utilise the widget.")
				return nil
			})
			require.NoError(t, err)
			if meanwhile {
				all.Go(func() { ask(&second) })
				require.Eventually(t, func() bool {
					srv.sourceReads.mu.Lock()
					defer srv.sourceReads.mu.Unlock()
					for _, one := range srv.sourceReads.open {
						return one.waiting == 2
					}
					return false
				}, 10*time.Second, time.Millisecond)
			}
			close(finish)
			all.Wait()
			if !meanwhile {
				ask(&second)
			}
			fresh, _ := decideServer(caller, cs)
			want := readDecideView(t, fresh, pid)
			assert.NotEqual(t, want, before, "the write changes the counts")
			assert.Equal(t, before, first, "the first asked before the write")
			assert.Equal(t, want, second)
			assert.Zero(t, cs.during(func() { assert.Equal(t, want, readDecideView(t, e, pid)) }))
		})
	}
}

// What is kept stays under the limit. A stream may take its share and no more,
// the one longest without use goes first, and none stays that nobody uses.
func TestKeptSources_Limits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var kept keptSources
		of := func(size int) *keptSource {
			w := rulesview.Wanted{Files: []string{"a.md"}}
			return &keptSource{wanted: w, source: rulesview.SourceOf(w, []rulesview.Block{{Path: "a.md", Text: strings.Repeat("a", size)}})}
		}
		stream := func(name string) sourceStream { return sourceStream{project: name, stream: "main"} }
		has := func() (names []string) {
			synctest.Wait()
			kept.mu.Lock()
			defer kept.mu.Unlock()
			assert.LessOrEqual(t, kept.size, maxKeptSources)
			for s := range kept.sets {
				names = append(names, s.project)
			}
			slices.Sort(names)
			return names
		}
		const share = maxKeptSource - 1<<10
		for _, name := range []string{"a", "b", "c", "d"} {
			kept.keep(stream(name), of(share))
			time.Sleep(time.Minute)
		}
		assert.Equal(t, []string{"a", "b", "c", "d"}, has())
		kept.keep(stream("large"), of(maxKeptSource))
		assert.Equal(t, []string{"a", "b", "c", "d"}, has(), "a stream over its share takes nobody's place")

		require.NotNil(t, kept.of(stream("a")))
		time.Sleep(time.Minute)
		kept.keep(stream("e"), of(share))
		assert.Equal(t, []string{"a", "c", "d", "e"}, has(), "b was longest without use")

		kept.keep(stream("c"), of(maxKeptSource))
		assert.Equal(t, []string{"a", "d", "e"}, has(), "a stream that has outgrown its share leaves nothing old")

		time.Sleep(keptSourceFor - time.Second)
		require.NotNil(t, kept.of(stream("e")))
		time.Sleep(time.Minute)
		assert.Equal(t, []string{"e"}, has(), "what nobody used is gone")
		time.Sleep(keptSourceFor)
		assert.Empty(t, has())
		assert.Zero(t, kept.size)
	})
}
