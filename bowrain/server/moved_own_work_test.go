package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// storePush applies one push by author on the store's own push transaction:
// the blocks of each item, then the edition writes beside them.
func storePush(t *testing.T, srv *Server, pid, author string, files map[string][]*model.Block, writes []venue.EditionWrite) {
	t.Helper()
	applier, ok := srv.ContentStore.(platstore.PushApplyStore)
	require.True(t, ok, "the server's store applies pushes")
	require.NoError(t, applier.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
		for item, blocks := range files {
			if _, err := tx.ReturnItem(t.Context(), pid, item, blocks); err != nil {
				return err
			}
			if err := tx.StoreBlocksForItem(t.Context(), pid, "main", item, blocks); err != nil {
				return err
			}
		}
		_, err := tx.RecordEditionWrites(t.Context(), pid, "main", author, writes)
		return err
	}))
}

// frBlock is the paragraph "hello" of one file, with its French translation.
func frBlock(id, source, french string) *model.Block {
	b := &model.Block{ID: id, Name: "hello", Translatable: true}
	b.SetSourceText(source)
	b.SetTargetText("fr", french)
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
