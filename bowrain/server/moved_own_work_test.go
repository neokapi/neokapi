package server

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// storePush applies one push by author on the store's own push transaction:
// the blocks of each item, the credits they give, the edition writes beside
// them, and the pusher as the member who answers for the rest, in the order
// the worker records them.
func storePush(t *testing.T, srv *Server, pid, author string, files map[string][]*model.Block, writes []venue.EditionWrite) {
	t.Helper()
	storePushTo(t, srv, pid, "main", author, files, writes)
}

// storePushTo is storePush to one stream.
func storePushTo(t *testing.T, srv *Server, pid, stream, author string, files map[string][]*model.Block, writes []venue.EditionWrite) {
	t.Helper()
	applier, ok := srv.ContentStore.(platstore.PushApplyStore)
	require.True(t, ok, "the server's store applies pushes")
	require.NoError(t, applier.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
		items := make([]string, 0, len(files))
		for item := range files {
			items = append(items, item)
		}
		before, err := tx.WritersOf(t.Context(), pid, stream, items)
		if err != nil {
			return err
		}
		var touched []platstore.TranslationRef
		for item, blocks := range files {
			if stream == "main" {
				if _, err := tx.ReturnItem(t.Context(), pid, item, blocks); err != nil {
					return err
				}
			}
			if err := tx.StoreBlocksForItem(t.Context(), pid, stream, item, blocks); err != nil {
				return err
			}
			for _, b := range blocks {
				touched = append(touched, platstore.TranslationRef{ItemName: item, Unit: b.Name, Variant: "fr"})
			}
		}
		if err := tx.CreditMovedWriters(t.Context(), pid, stream, author, touched, before); err != nil {
			return err
		}
		if _, err := tx.RecordEditionWrites(t.Context(), pid, stream, author, writes); err != nil {
			return err
		}
		_, err = tx.RecordDirector(t.Context(), pid, stream, author)
		return err
	}))
}

// frBlock is the paragraph "hello" of one file, with its French translation.
func frBlock(id, source, french string) *model.Block {
	b := &model.Block{ID: id, Name: "hello", Translatable: true}
	b.SetSourceText(source)
	b.SetTargetText("fr", french)
	b.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusDraft))
	return b
}

func TestTheWriterOfAMovedTranslationCannotApproveItOnTheWeb(t *testing.T) {
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	require.NoError(t, srv.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	write := func(item, french string) venue.EditionWrite {
		return venue.EditionWrite{ItemName: item, Unit: "hello", Variant: "fr", Revision: textRevision("fr", french),
			Writer: venue.WriterPerson, Origin: "apply"}
	}

	storePush(t, srv, pid, "u-writer", map[string][]*model.Block{
		"en.json": {frBlock("e1", "Hello", "Bonjour")},
		"b.json":  {frBlock("b1", "Good evening", "Bonsoir")},
	}, []venue.EditionWrite{write("b.json", "Bonsoir")})
	storePush(t, srv, pid, "u-mover", map[string][]*model.Block{
		"en.json": {frBlock("e1", "Good evening", "Bonsoir")},
		"b.json":  {frBlock("b1", "Hello", "Bonjour")},
	}, []venue.EditionWrite{write("en.json", "Bonsoir")})

	rows, err := srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: pid, Stream: "main", ItemName: "en.json"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	bid := rows[0].ID
	body := `{"target_locale":"fr","reviewed":true,"item_name":"en.json"}`
	rec := callReviewBlockGoverned(t, srv, "test-ws", pid, bid, body, testReviewer, "u-writer")
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), venue.RefusedMovedOwnWork)

	rec = callReviewBlockGoverned(t, srv, "test-ws", pid, bid, body, testReviewer, "u-mover")
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), sodRefusal, "the pusher who brought it counts too")

	rec = callReviewBlockGoverned(t, srv, "test-ws", pid, bid, body, testReviewer, "u-other")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// The review deck marks the wording a reviewer wrote in another file as their
// own work, so they are not offered an approval the gate refuses.
func TestTheReviewDeckMarksAMovedTranslationAsItsWritersOwnWork(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	proj := &platstore.Project{Name: "Moved", WorkspaceID: wsID, DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, Properties: map[string]string{"translate_after": "none"}}
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), proj))
	write := func(item, french string) venue.EditionWrite {
		return venue.EditionWrite{ItemName: item, Unit: "hello", Variant: "fr", Revision: textRevision("fr", french),
			Writer: venue.WriterPerson, Origin: "apply"}
	}
	storePush(t, s, proj.ID, "u-reviewer", map[string][]*model.Block{
		"en.json": {frBlock("e1", "Hello", "Bonjour")},
		"b.json":  {frBlock("b1", "Good evening", "Bonsoir")},
	}, []venue.EditionWrite{write("b.json", "Bonsoir")})
	storePush(t, s, proj.ID, "u-mover", map[string][]*model.Block{
		"en.json": {frBlock("e1", "Good evening", "Bonsoir")},
		"b.json":  {frBlock("b1", "Hello", "Bonjour")},
	}, []venue.EditionWrite{write("en.json", "Bonsoir")})

	own := map[string]bool{}
	for _, card := range readDeck(t, s, wsID, proj.ID, url.Values{"locale": {"fr"}}).Cards {
		own[card.ItemName] = card.OwnWork
	}
	require.Len(t, own, 2)
	assert.True(t, own["en.json"], "the reviewer wrote this wording in b.json")
	assert.False(t, own["b.json"])
}
