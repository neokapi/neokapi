package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// Who wrote a translation is known on every stream that holds it, and on main
// after a merge.
func TestTheWriterOfATranslationIsKnownOnEveryStream(t *testing.T) {
	const stream = "draft"
	write := func(item, french string) venue.EditionWrite {
		return venue.EditionWrite{ItemName: item, Unit: "hello", Variant: "fr", Revision: textRevision("fr", french),
			Writer: venue.WriterPerson, Origin: "apply"}
	}
	// Two pushes: u-writer's wording of b.json moves to en.json with u-mover.
	moved := func(t *testing.T, srv *Server, pid, on string) {
		storePushTo(t, srv, pid, on, "u-writer", map[string][]*model.Block{
			"en.json": {frBlock("e1", "Hello", "Bonjour")},
			"b.json":  {frBlock("b1", "Good evening", "Bonsoir")},
		}, []venue.EditionWrite{write("b.json", "Bonsoir")})
		storePushTo(t, srv, pid, on, "u-mover", map[string][]*model.Block{
			"en.json": {frBlock("e1", "Good evening", "Bonsoir")},
			"b.json":  {frBlock("b1", "Hello", "Bonjour")},
		}, []venue.EditionWrite{write("en.json", "Bonsoir")})
	}
	typed := func(t *testing.T, srv *Server, pid, on string) {
		code := changeOnStream(t, srv, pid, on, "u-writer", func(ref change.Ref, rev string) change.Op { return setText(ref, rev, "Salut") })
		require.Equal(t, http.StatusOK, code, "the writer types a translation")
	}
	again := func(t *testing.T, srv *Server, pid, on string) { // the wording leaves and comes back with nobody's name
		typed(t, srv, pid, on)
		for _, french := range []string{"Bonsoir", "Salut"} {
			storePushTo(t, srv, pid, on, "", map[string][]*model.Block{"en.json": {frBlock("e1", "Hello", french)}}, nil)
		}
	}
	create := func(kind platstore.StreamKind) func(*testing.T, *Server, string) {
		return func(t *testing.T, srv *Server, pid string) {
			require.NoError(t, srv.ContentStore.(platstore.StreamBranchStore).CreateStream(t.Context(),
				&platstore.Stream{ProjectID: pid, Name: stream, Parent: "main", Kind: kind}))
			if kind == platstore.StreamKindOverlay {
				copier, ok := platstore.Capability[platstore.OverlayStore](srv.ContentStore)
				require.True(t, ok)
				require.NoError(t, copier.CopyItemsFromParent(t.Context(), pid, stream, []string{"en.json", "b.json"}))
			}
		}
	}
	merge := func(t *testing.T, srv *Server, pid string) {
		_, err := srv.ContentStore.(platstore.StreamBranchStore).MergeStream(t.Context(), pid, stream, platstore.MergeOptions{})
		require.NoError(t, err)
	}
	onMain := func(f func(*testing.T, *Server, string, string)) func(*testing.T, *Server, string) {
		return func(t *testing.T, srv *Server, pid string) { f(t, srv, pid, "main") }
	}
	onStream := func(f func(*testing.T, *Server, string, string)) func(*testing.T, *Server, string) {
		return func(t *testing.T, srv *Server, pid string) { f(t, srv, pid, stream) }
	}
	branch, preview := create(""), create(platstore.StreamKindOverlay)

	for _, tc := range []struct {
		name    string
		steps   []func(*testing.T, *Server, string)
		at      string
		writers []string
	}{
		{"typed on main, approved on a stream", []func(*testing.T, *Server, string){onMain(typed), branch}, stream, []string{"u-writer"}},
		{"typed on main, approved on a preview", []func(*testing.T, *Server, string){onMain(typed), preview}, stream, []string{"u-writer"}},
		{"moved on main, approved on a stream", []func(*testing.T, *Server, string){onMain(moved), branch}, stream, []string{"u-writer", "u-mover"}},
		{"moved on main, approved on a preview", []func(*testing.T, *Server, string){onMain(moved), preview}, stream, []string{"u-writer", "u-mover"}},
		{"typed on main, brought back on a stream", []func(*testing.T, *Server, string){onMain(typed), branch, func(t *testing.T, srv *Server, pid string) {
			for _, french := range []string{"Bonsoir", "Salut"} {
				storePushTo(t, srv, pid, stream, "", map[string][]*model.Block{"en.json": {frBlock("e1", "Hello", french)}}, nil)
			}
		}}, stream, []string{"u-writer"}},
		{"typed on a stream, approved on main", []func(*testing.T, *Server, string){branch, onStream(typed), merge}, "main", []string{"u-writer"}},
		{"moved on a stream, approved on main", []func(*testing.T, *Server, string){branch, onStream(moved), merge}, "main", []string{"u-writer", "u-mover"}},
		{"typed on main, merged back unchanged", []func(*testing.T, *Server, string){onMain(again), branch, merge}, "main", []string{"u-writer"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, token := newTestServer(t)
			pid := createProject(t, srv, token)
			require.NoError(t, srv.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
			storePush(t, srv, pid, "", map[string][]*model.Block{"en.json": {frBlock("e1", "Hello", "Bonjour")}}, nil)
			for _, step := range tc.steps {
				step(t, srv, pid)
			}
			approve := func(ref change.Ref, rev string) change.Op { return decide(ref, rev, change.OutcomeEstablish) }
			for _, who := range tc.writers {
				assert.Equal(t, http.StatusForbidden, changeOnStream(t, srv, pid, tc.at, who, approve), who)
			}
			assert.Equal(t, http.StatusOK, changeOnStream(t, srv, pid, tc.at, "u-other", approve))
		})
	}
}

// changeOnStream sends one change to the French of en.json on a stream, as who,
// and returns the status of the answer.
func changeOnStream(t *testing.T, srv *Server, pid, stream, who string, op func(ref change.Ref, rev string) change.Op) int {
	t.Helper()
	rows, err := srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: pid, Stream: stream, ItemName: "en.json"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	fr := model.EditionKey{Locale: "fr"}
	body, err := json.Marshal(change.Set{Ops: []change.Op{op(at("en.json", rows[0].ID, "fr"), model.EditionRevision(rows[0].Block, fr))}})
	require.NoError(t, err)
	c, rec := changesContext(t, pid, changeCaller{user: who, perms: platauth.PermAll, ws: "test-ws"}, body)
	atAddress(c, addressIn(t, srv, pid))
	values := c.PathValues()
	for i := range values {
		if values[i].Name == "stream" {
			values[i].Value = stream
		}
	}
	c.SetPathValues(values)
	require.NoError(t, srv.HandleApplyChanges(c))
	return rec.Code
}
