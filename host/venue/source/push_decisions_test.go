package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
)

// What the venue holds decides whether the record goes.
//
// A stream this checkout has not pushed to holds none of its decisions, and a
// venue can lose or remove some. The tree a push fetches carries the stream's
// ref, whose decisions component says what the venue holds. The push compares it
// with the record here and sends the record when the two differ.

// heldHere is the decisions component of the project's record as the venue
// holds it once it took the last push: the records that push sent, each under
// the key the venue files its unit by.
func heldHere(t *testing.T, srv *refServer) string {
	t.Helper()
	require.NotEmpty(t, srv.decisions, "a push sent the record")
	return venue.DecisionsComponent(srv.decisions)
}

// committedApproval scaffolds a project whose committed record holds one
// approval, pointed at srv.
func committedApproval(t *testing.T, srv *refServer) *Connector {
	t.Helper()
	conn := newRefConnector(t, srv.Server, "proj1")
	a := &host.App{}
	t.Cleanup(a.Shutdown)
	st, err := a.OpenProjectState(t.Context(), conn.project.Root)
	require.NoError(t, err)
	require.NoError(t, st.Put(t.Context(), approvedUnit("greeting", "fr")))
	require.NoError(t, st.Commit(t.Context()))
	return conn
}

func TestPush_SendsTheRecordUntilTheVenueHoldsIt(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 99, Context: "ctx-server", Decisions: "dec-server"})
	conn := committedApproval(t, srv)

	_, err := conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	require.Equal(t, 1, srv.decisionsSent, "the first push sends the committed record")

	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, srv.decisionsSent,
		"the venue holds none of these decisions, so the record goes again")

	// The venue now answers with exactly what this project holds.
	srv.published.Decisions = heldHere(t, srv)
	before := srv.decisionsSent
	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, before, srv.decisionsSent, "a record the venue holds is not sent again")
}

func TestPush_SendsTheRecordAgainWhenTheVenueLosesIt(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 99})
	conn := committedApproval(t, srv)

	_, err := conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	srv.published.Decisions = heldHere(t, srv)

	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	held := srv.decisionsSent

	// The venue's ledger is gone, which is what a data reset that keeps the
	// project id looks like from here.
	srv.published.Decisions = ""
	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Greater(t, srv.decisionsSent, held,
		"a venue that no longer holds the record is told again")
}

func TestPush_TellsEachStreamWhatItHolds(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
	conn := committedApproval(t, srv)

	_, err := conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	srv.published.Decisions = heldHere(t, srv)

	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	onMain := srv.decisionsSent

	// The same checkout, pushed to a stream that holds nothing.
	srv.byStream = map[string]ref.Ref{"feature": {}}
	conn.stream = "feature"
	conn.client.SetStream("feature")

	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Greater(t, srv.decisionsSent, onMain,
		"a stream holding none of these decisions is told, whatever another stream holds")
}

func TestPush_SendsTheRecordWhenItCannotAskWhatTheVenueHolds(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
	conn := committedApproval(t, srv)

	_, err := conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	srv.published.Decisions = heldHere(t, srv)

	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	quiet := srv.decisionsSent

	// No tree, so no answer about what the venue holds. The push says what it
	// has rather than assuming it has been heard.
	srv.treeUnavailable = true
	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Greater(t, srv.decisionsSent, quiet,
		"a push that cannot ask sends the record")
}

// A person approves a translation through the change service on a checkout
// where no flow has run, so no extraction has resolved the document. The
// ledger files the decision under the key the document's path derives to, and
// the push names its item by that document's path.
func TestPush_NamesTheItemOfADecisionNoRunResolved(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
	conn := checkoutOf(t, srv, "en-US", map[string]string{
		"locales/en.json": `{"greeting": "Hello there", "farewell": "Goodbye now"}` + "\n",
		"locales/fr.json": `{"greeting": "Bonjour", "farewell": "Au revoir"}` + "\n",
	}, coreproj.Collection{Name: "site", Path: "locales/en.json", Target: "locales/{lang}.json"})
	record := approveFrench(t, conn, "locales/en.json", "greeting")
	require.True(t, reconcile.IsDocumentKey(record.Scope), "the ledger files the decision under a document key")

	records, err := conn.projectDecisions(t.Context())
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, "locales/en.json", records[0].ItemName, "the record names the document's path")

	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	d := sentFor(t, srv, conn, "locales/en.json", "greeting")
	assert.Equal(t, venue.ReviewStateApproved, d.ReviewState)
}

// A paragraph added above an approved text gives the text another name. The
// push sends the approval under the name the text has now, with the time it
// was made, and a preview leaves the checkout's own record as it is.
func TestPush_SendsADecisionUnderTheNameItsTextHasNow(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
	conn := checkoutOf(t, srv, "en-US", map[string]string{
		"docs/harbor.md":    "Moor the boat.\n\nSign the list.\n",
		"i18n/fr/harbor.md": "Amarrez le bateau.\n\nSignez la liste.\n",
	}, coreproj.Collection{Name: "docs", Path: "docs/*.md", Target: "i18n/{lang}/*.md"})
	keys := keysOf(t, conn, "docs/harbor.md")
	record := approveFrench(t, conn, "docs/harbor.md", keys["Sign the list."])

	for name, body := range map[string]string{
		"docs/harbor.md":    "Wear a vest.\n\nMoor the boat.\n\nSign the list.\n",
		"i18n/fr/harbor.md": "Portez un gilet.\n\nAmarrez le bateau.\n\nSignez la liste.\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(conn.project.Root, filepath.FromSlash(name)), []byte(body), 0o644))
	}
	now := keysOf(t, conn, "docs/harbor.md")
	require.NotEqual(t, keys["Sign the list."], now["Sign the list."], "the text took another name")

	conn.preview = true
	_, err := conn.projectDecisions(t.Context())
	require.NoError(t, err)
	st, err := conn.workingStore(t.Context())
	require.NoError(t, err)
	held, err := st.All(t.Context())
	require.NoError(t, err)
	require.Len(t, held, 1)
	assert.Equal(t, keys["Sign the list."], held[0].Unit, "a preview records nothing")
	conn.preview = false

	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	d := sentFor(t, srv, conn, "docs/harbor.md", now["Sign the list."])
	assert.Equal(t, venue.ReviewStateApproved, d.ReviewState)
	assert.Equal(t, record.Decision.At, d.DecidedAt, "the approval keeps its time")
	assert.Len(t, srv.decisions, 1, "nothing is sent under the name the text had")
}

// keysOf is the key of each text of a document, as a push reads it.
func keysOf(t *testing.T, c *Connector, item string) map[string]string {
	t.Helper()
	scan, err := c.scanLocal(t.Context(), nil)
	require.NoError(t, err)
	out := map[string]string{}
	for _, b := range scan.blocks[item] {
		out[b.SourceText()] = change.BlockKey(b)
	}
	return out
}
