package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
)

// These tests cover the change contract's reads on a stream: read, describe
// and history, each sent to its route the way the router calls it, against the
// real PostgreSQL content store.

// viewCaller may read the project's content and do nothing else.
var viewCaller = changeCaller{user: "user-3", name: "Vic", perms: platauth.PermViewContent}

// noViewCaller holds every permission but viewing content.
var noViewCaller = changeCaller{user: "user-4", name: "Nia", perms: platauth.PermAll &^ platauth.PermViewContent}

// newReadTestServer is newReviewTestServer with the built-in formats, which
// describe answers from.
func newReadTestServer(t *testing.T) (*Server, *bstore.PostgresStore) {
	t.Helper()
	srv, cs := newReviewTestServer(t)
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	srv.FormatRegistry = reg
	return srv, cs
}

// postRead sends body to the main stream's read route named verb
// (read, describe or history) as who, and returns the response.
func postRead(t *testing.T, srv *Server, pid, verb string, who changeCaller, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	e := echo.New()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/acme/projects/"+pid+"/streams/main/changes/"+verb, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := e.NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: pid}, {Name: "stream", Value: "main"}})
	setCallerPermissions(c, who.perms)
	c.Set("user_id", who.user)
	c.Set("workspace_id", "ws-1")
	handler := map[string]echo.HandlerFunc{
		"read":     srv.HandleReadChanges,
		"describe": srv.HandleDescribeChanges,
		"history":  srv.HandleChangeHistory,
	}[verb]
	require.NotNil(t, handler, verb)
	if err := handler(c); err != nil {
		require.ErrorIs(t, err, errAccessDenied)
	}
	return rec
}

// readPage reads one page of the item as who and requires a 200.
func readPage(t *testing.T, srv *Server, pid string, who changeCaller, q change.ReadRequest) change.Page {
	t.Helper()
	rec := postRead(t, srv, pid, "read", who, q)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var page change.Page
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	return page
}

// readRefusalCode is the change contract's code a refused read was answered with.
func readRefusalCode(t *testing.T, rec *httptest.ResponseRecorder) change.Code {
	t.Helper()
	var body changeReadRefusal
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	require.NotNil(t, body.Refusal, rec.Body.String())
	assert.Equal(t, string(body.Refusal.Code), body.Code)
	return body.Refusal.Code
}

// seedReadItem seeds a project (en → fr, de) whose one item, greetings.txt in
// the plain-text format, holds n translatable blocks, each with a French
// translation. It returns the project id and each block's row id keyed by its
// source text.
func seedReadItem(t *testing.T, cs *bstore.PostgresStore, n int) (string, map[string]string) {
	t.Helper()
	ctx := t.Context()
	blocks := make([]*model.Block, n)
	for i := range blocks {
		b := &model.Block{ID: fmt.Sprintf("b%d", i), Translatable: true}
		b.SetSourceText(fmt.Sprintf("Line %d", i))
		b.SetTargetText("fr", fmt.Sprintf("Ligne %d", i))
		blocks[i] = b
	}
	proj := &platstore.Project{Name: "read-proj", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr", "de"}, WorkspaceID: "ws-1"}
	require.NoError(t, cs.CreateProject(ctx, proj))
	require.NoError(t, cs.StoreItem(ctx, proj.ID, "main", &platstore.Item{Name: "greetings.txt", Format: "plaintext", ItemType: "file"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", "greetings.txt", blocks))
	stored, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: "main", ItemName: "greetings.txt"})
	require.NoError(t, err)
	ids := make(map[string]string, len(stored))
	for _, sb := range stored {
		ids[sb.Block.SourceText()] = sb.Block.ID
	}
	return proj.ID, ids
}

// A read holds one page of one item: 100 blocks when it names no limit, never
// more than 1000 whatever it names, and the cursor walks the rest of the item
// with no block shown twice and none left out.
func TestReadChanges_APageIsBoundedAndTheCursorWalksTheItem(t *testing.T) {
	srv, cs := newReadTestServer(t)
	const total = maxProtocolReadLimit + 3
	pid, _ := seedReadItem(t, cs, total)

	page := readPage(t, srv, pid, viewCaller, change.ReadRequest{Doc: "greetings.txt"})
	assert.Len(t, page.Blocks, defaultProtocolReadLimit, "no limit reads the default page")
	assert.NotEmpty(t, page.Next)
	assert.Equal(t, "greetings.txt", page.Doc)
	assert.NotEmpty(t, page.Head)

	page = readPage(t, srv, pid, viewCaller, change.ReadRequest{Doc: "greetings.txt", Limit: 1_000_000})
	assert.Len(t, page.Blocks, maxProtocolReadLimit, "a limit past the bound reads the bound")
	require.NotEmpty(t, page.Next, "the rest of the item is a cursor away")
	last := readPage(t, srv, pid, viewCaller, change.ReadRequest{Doc: "greetings.txt", Cursor: page.Next, Limit: 1_000_000})
	assert.Len(t, last.Blocks, total-maxProtocolReadLimit)
	assert.Empty(t, last.Next, "the last page ends the read")

	seen := map[string]bool{}
	q := change.ReadRequest{Doc: "greetings.txt", Limit: 400}
	for pages := 0; ; pages++ {
		require.Less(t, pages, 10, "the walk ends")
		p := readPage(t, srv, pid, viewCaller, q)
		assert.LessOrEqual(t, len(p.Blocks), 400)
		for _, b := range p.Blocks {
			assert.False(t, seen[b.Ref.Block], "block %s is shown once", b.Ref.Block)
			seen[b.Ref.Block] = true
		}
		if p.Next == "" {
			break
		}
		q.Cursor = p.Next
	}
	assert.Len(t, seen, total)
}

// A read shows each block as an operation addresses it: the reference and
// revision a change set sends, and each translation with its revision.
func TestReadChanges_ABlockIsShownAsAChangeAddressesIt(t *testing.T) {
	srv, cs := newReadTestServer(t)
	pid, ids := seedReadItem(t, cs, 2)

	page := readPage(t, srv, pid, viewCaller, change.ReadRequest{Doc: "greetings.txt"})
	require.Len(t, page.Blocks, 2)
	var b change.BlockRead
	for _, r := range page.Blocks {
		if r.Text == "Line 0" {
			b = r
		}
	}
	require.Equal(t, "Line 0", b.Text, "the block is read: %+v", page.Blocks)
	fr, ok := b.Editions["fr"]
	require.True(t, ok, "the French translation is listed: %+v", b.Editions)
	assert.Equal(t, "Ligne 0", fr.Text)
	stored := getStoredBlock(t, cs, pid, ids["Line 0"])
	assert.Equal(t, model.EditionRevision(stored, model.EditionKey{Locale: "fr"}), fr.Rev,
		"the revision is the if_match a save of the translation sends")
	assert.Contains(t, b.Ops, change.KindSetContent)

	// Naming blocks reads only those.
	one := readPage(t, srv, pid, viewCaller, change.ReadRequest{Doc: "greetings.txt", Blocks: []string{page.Blocks[1].Ref.Block}})
	require.Len(t, one.Blocks, 1)
	assert.Equal(t, page.Blocks[1].Ref, one.Blocks[0].Ref)
}

// A read that names no item, an item the stream does not hold, too many
// blocks, or a cursor from a page of an item that has changed since is
// refused with the contract's code and the status it maps to.
func TestReadChanges_Refusals(t *testing.T) {
	srv, cs := newReadTestServer(t)
	pid, ids := seedReadItem(t, cs, 3)

	rec := postRead(t, srv, pid, "read", viewCaller, change.ReadRequest{})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, change.CodeInvalid, readRefusalCode(t, rec), "a read names its item")

	rec = postRead(t, srv, pid, "read", viewCaller, change.ReadRequest{Doc: "missing.txt"})
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, change.CodeNotFound, readRefusalCode(t, rec))

	many := make([]string, maxProtocolReadLimit+1)
	for i := range many {
		many[i] = fmt.Sprintf("k%d", i)
	}
	rec = postRead(t, srv, pid, "read", viewCaller, change.ReadRequest{Doc: "greetings.txt", Blocks: many})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, change.CodeInvalid, readRefusalCode(t, rec))

	first := readPage(t, srv, pid, viewCaller, change.ReadRequest{Doc: "greetings.txt", Limit: 1})
	require.NotEmpty(t, first.Next)
	changeTargetText(t, cs, pid, ids["Line 2"], "fr", "Changée")
	rec = postRead(t, srv, pid, "read", viewCaller, change.ReadRequest{Doc: "greetings.txt", Cursor: first.Next})
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, change.CodeStale, readRefusalCode(t, rec), "the item changed under the cursor")

	rec = postRead(t, srv, "no-such-project", "read", viewCaller, change.ReadRequest{Doc: "greetings.txt"})
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// A caller who may not view the project's content is refused every read, as
// they are refused the content anywhere else, and is shown none of it.
func TestReadChanges_ACallerWhoMayNotViewContentIsRefused(t *testing.T) {
	srv, cs := newReadTestServer(t)
	pid, _ := seedReadItem(t, cs, 2)
	bid := readPage(t, srv, pid, viewCaller, change.ReadRequest{Doc: "greetings.txt"}).Blocks[0].Ref.Block

	for verb, body := range map[string]any{
		"read":     change.ReadRequest{Doc: "greetings.txt"},
		"describe": change.DescribeRequest{Doc: "greetings.txt"},
		"history":  change.HistoryRequest{Ref: at("greetings.txt", bid, "fr")},
	} {
		rec := postRead(t, srv, pid, verb, noViewCaller, body)
		assert.Equal(t, http.StatusForbidden, rec.Code, verb)
		assert.NotContains(t, rec.Body.String(), "Ligne", verb)
	}
}

// Describe says what the stream accepts for an item's format, or for a format
// named outright; a format nobody registered is not found.
func TestDescribeChanges_DescribesAFormatOrAnItemsFormat(t *testing.T) {
	srv, cs := newReadTestServer(t)
	pid, _ := seedReadItem(t, cs, 1)

	rec := postRead(t, srv, pid, "describe", viewCaller, change.DescribeRequest{Doc: "greetings.txt"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var desc change.Description
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &desc))
	assert.Equal(t, "plaintext", desc.Format)
	assert.Contains(t, desc.Supported(), change.KindSetContent)

	rec = postRead(t, srv, pid, "describe", viewCaller, change.DescribeRequest{Format: "json"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = postRead(t, srv, pid, "describe", viewCaller, change.DescribeRequest{Format: "no-such-format"})
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, change.CodeNotFound, readRefusalCode(t, rec))
}

// History lists the changes to a translation, most recent first: who saved
// each, the change set it landed in, and the revisions around it, the newest
// ending at the revision the translation holds now. A limit bounds it.
func TestChangeHistory_ListsTheSavesOfATranslation(t *testing.T) {
	srv, cs := newReadTestServer(t)
	pid, ids := seedReadItem(t, cs, 1)
	bid := readPage(t, srv, pid, viewCaller, change.ReadRequest{Doc: "greetings.txt"}).Blocks[0].Ref.Block
	ref := at("greetings.txt", bid, "fr")

	rev := targetRev(t, cs, pid, ids["Line 0"], "fr")
	for _, text := range []string{"Ligne zéro", "La ligne zéro"} {
		rec, res := sendChanges(t, srv, pid, translateCaller, change.Set{Ops: []change.Op{setText(ref, rev, text)}})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		rev = res.Ops[0].After
	}

	rec := postRead(t, srv, pid, "history", viewCaller, change.HistoryRequest{Ref: ref})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var hist change.History
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &hist))
	assert.Equal(t, rev, hist.Rev)
	require.Len(t, hist.Entries, 3, "the seeded translation and two saves")
	newest := hist.Entries[0]
	assert.Equal(t, rev, newest.After, "the newest change left the revision the translation holds")
	assert.Equal(t, hist.Entries[1].After, newest.Before)
	require.NotNil(t, newest.Actor)
	assert.Equal(t, translateCaller.user, newest.Actor.Name)
	assert.NotEmpty(t, newest.Record)
	assert.Equal(t, model.AbsentRevision, hist.Entries[2].Before, "the oldest row added the translation")

	rec = postRead(t, srv, pid, "history", viewCaller, change.HistoryRequest{Ref: ref, Limit: 1})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &hist))
	require.Len(t, hist.Entries, 1)
	assert.Equal(t, newest.Before, hist.Entries[0].Before, "a bounded history still knows what its oldest change replaced")

	// The source keeps no history on a stream, and a block the item does not
	// hold is not found.
	rec = postRead(t, srv, pid, "history", viewCaller, change.HistoryRequest{Ref: at("greetings.txt", bid, "")})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &hist))
	assert.Empty(t, hist.Entries)
	rec = postRead(t, srv, pid, "history", viewCaller, change.HistoryRequest{Ref: at("greetings.txt", "nope", "fr")})
	assert.Equal(t, http.StatusNotFound, rec.Code)
}
