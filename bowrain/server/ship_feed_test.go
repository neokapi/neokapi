package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
)

// The public ship manifest needs no sign-in, so what these tests hold it to is
// what a stranger can make it say, and what they can make it keep.

// shipFeedServer is a test server with one project that publishes its manifest,
// its one text translated into Norwegian and German.
func shipFeedServer(t *testing.T) (*Server, *bstore.PostgresStore, *platstore.Project) {
	t.Helper()
	srv, _ := newTestServerWithWorkspace(t, platauth.WorkspaceTypeTeam)
	cs := srv.ContentStore.(*bstore.PostgresStore)
	srv.wsStores.pgDB = cs.DB() // the terms have a revision there, so the counts are kept
	proj := &platstore.Project{
		Name: "Feed", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb", "de"},
		WorkspaceID: "test-ws", Properties: map[string]string{ShipFeedProperty: "true"},
	}
	require.NoError(t, cs.CreateProject(t.Context(), proj))
	seedFeedStream(t, cs, proj.ID, "main")
	return srv, cs, proj
}

func seedFeedStream(t *testing.T, cs *bstore.PostgresStore, projectID, stream string) {
	t.Helper()
	require.NoError(t, cs.StoreItem(t.Context(), projectID, stream, &platstore.Item{Name: "en.json", Format: "json", ItemType: "file"}))
	b := &model.Block{ID: "greeting", Translatable: true}
	b.SetSourceText("Hello")
	b.SetTargetText("nb", "Hei")
	b.SetTargetText("de", "Hallo")
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), projectID, stream, "en.json", []*model.Block{b}))
}

// askFeed reads a project's manifest as anyone may, for a stream or, with "",
// for the project's default one.
func askFeed(t *testing.T, srv *Server, projectID, stream string) (int, map[string]shipManifestEntry) {
	t.Helper()
	path := "/api/v1/projects/" + projectID + "/ship.json"
	if stream != "" {
		path += "?stream=" + url.QueryEscape(stream)
	}
	rec := httptest.NewRecorder()
	srv.GetEcho().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	var out map[string]shipManifestEntry
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	}
	return rec.Code, out
}

// keptOf is how many dashboards the server holds and how many languages of a
// project the manifest keeps an entry of.
func keptOf(t *testing.T, srv *Server, cs *bstore.PostgresStore, projectID string) (dashboards, entries int) {
	t.Helper()
	srv.keptDashboards.mu.Lock()
	dashboards = len(srv.keptDashboards.sets)
	srv.keptDashboards.mu.Unlock()
	require.NoError(t, cs.DB().QueryRowContext(t.Context(),
		`SELECT count(*) FROM ship_feed WHERE project_id=$1`, projectID).Scan(&entries))
	return dashboards, entries
}

// Every project has main, also one made before streams had a row of their own.
func TestShipFeed_MainNeedsNoRow(t *testing.T) {
	srv, cs, proj := shipFeedServer(t)
	_, err := cs.DB().ExecContext(t.Context(), `DELETE FROM streams WHERE project_id=$1`, proj.ID)
	require.NoError(t, err)
	for _, stream := range []string{"", "main"} {
		code, feed := askFeed(t, srv, proj.ID, stream)
		require.Equal(t, http.StatusOK, code, "stream %q", stream)
		assert.True(t, feed["nb"].Shippable, "stream %q", stream)
	}
}

// Any other name is answered by its row: 404 where there is none, 503 where it
// could not be read.
func TestShipFeed_AnotherNameNeedsItsRow(t *testing.T) {
	srv, cs, proj := shipFeedServer(t)
	unread := &streamUnread{PostgresStore: cs}
	srv.ContentStore = unread
	code, _ := askFeed(t, srv, proj.ID, "feature")
	assert.Equal(t, http.StatusNotFound, code, "the project has no such stream")

	require.NoError(t, cs.CreateStream(t.Context(), &platstore.Stream{ProjectID: proj.ID, Name: "feature", Parent: "main"}))
	unread.unread = true
	rec := httptest.NewRecorder()
	srv.GetEcho().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"/api/v1/projects/"+proj.ID+"/ship.json?stream=feature", nil))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "whether it does is not known")
	assert.Contains(t, rec.Body.String(), codeStreamLookupFailed)

	unread.unread = false
	code, _ = askFeed(t, srv, proj.ID, "feature")
	assert.Equal(t, http.StatusOK, code)
}

// A default stream of another name is as good as main.
func TestShipFeed_TheDefaultStreamNeedsNoRow(t *testing.T) {
	srv, cs, proj := shipFeedServer(t)
	proj.DefaultStream = "develop"
	require.NoError(t, cs.UpdateProject(t.Context(), proj))
	seedFeedStream(t, cs, proj.ID, "develop")
	_, err := cs.DB().ExecContext(t.Context(), `DELETE FROM streams WHERE project_id=$1`, proj.ID)
	require.NoError(t, err)
	for _, stream := range []string{"", "develop"} {
		code, feed := askFeed(t, srv, proj.ID, stream)
		require.Equal(t, http.StatusOK, code, "stream %q", stream)
		assert.True(t, feed["nb"].Shippable, "stream %q", stream)
	}
}

// Asking for names nobody created leaves nothing behind.
func TestShipFeed_MadeUpNamesAreKeptNowhere(t *testing.T) {
	srv, cs, proj := shipFeedServer(t)
	code, _ := askFeed(t, srv, proj.ID, "")
	require.Equal(t, http.StatusOK, code)
	dashboards, entries := keptOf(t, srv, cs, proj.ID)
	require.Equal(t, 1, dashboards)
	require.Equal(t, 2, entries)

	for i := range 1000 {
		// The route takes a few reads a second from one address.
		rec := httptest.NewRecorder()
		c := srv.GetEcho().NewContext(httptest.NewRequestWithContext(t.Context(), http.MethodGet, fmt.Sprintf("/?stream=made-up-%d", i), nil), rec)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: proj.ID}})
		require.NoError(t, srv.HandlePublicShipManifest(c))
		require.Equal(t, http.StatusNotFound, rec.Code)
	}
	// Nor does the dashboard keep one, which answers a name as an empty stream.
	_, err := srv.shipDashboardStats(t.Context(), proj, "made-up", proj.WorkspaceID)
	require.NoError(t, err)

	afterDashboards, afterEntries := keptOf(t, srv, cs, proj.ID)
	assert.Equal(t, dashboards, afterDashboards)
	assert.Equal(t, entries, afterEntries)
}

// A stream takes what is kept of it along when it is deleted, and so does a
// project.
func TestShipFeed_GoesWithItsStreamAndItsProject(t *testing.T) {
	srv, cs, proj := shipFeedServer(t)
	require.NoError(t, cs.CreateStream(t.Context(), &platstore.Stream{ProjectID: proj.ID, Name: "feature", Parent: "main"}))
	for _, stream := range []string{"", "feature"} {
		code, _ := askFeed(t, srv, proj.ID, stream)
		require.Equal(t, http.StatusOK, code)
	}
	dashboards, entries := keptOf(t, srv, cs, proj.ID)
	require.Equal(t, 2, dashboards)
	require.Equal(t, 4, entries)

	srv.closeOverlay(t.Context(), proj.ID, "feature", "test")
	dashboards, entries = keptOf(t, srv, cs, proj.ID)
	assert.Equal(t, 1, dashboards)
	assert.Equal(t, 2, entries)

	require.NoError(t, cs.ArchiveProject(t.Context(), proj.ID))
	rec := httptest.NewRecorder()
	c := srv.GetEcho().NewContext(httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/", nil), rec)
	c.SetPathValues(echo.PathValues{{Name: "id", Value: proj.ID}})
	setCallerPermissions(c, platauth.PermAll)
	require.NoError(t, srv.HandlePermanentlyDeleteProject(c))
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	dashboards, entries = keptOf(t, srv, cs, proj.ID)
	assert.Zero(t, dashboards)
	assert.Zero(t, entries)
}

// shipStanding is a language's standing in the dashboard, derived from counts over
// ten texts.
func shipStanding(locale string, change func(*platstore.ShipStateInputs)) platstore.LocaleTranslationStats {
	in := platstore.ShipStateInputs{TotalBlocks: 10, TranslatedBlocks: 10}
	change(&in)
	ls := platstore.LocaleTranslationStats{
		Locale: locale, TotalBlocks: in.TotalBlocks, TranslatedBlocks: in.TranslatedBlocks, ApprovedBlocks: in.ApprovedBlocks,
		CheckPendingBlocks: in.NotJudgedBlocks, ComplianceBasis: platstore.ComplianceBasisChecksTerms,
	}
	ls.ShipState, ls.ShipGates = platstore.EvaluateShipState(in)
	return ls
}

// Each language is stated for itself. One that only waits for a pass keeps the
// entry the last pass left, and what is known to hold another back holds it
// back at once.
func TestShipFeed_ALanguageThatWaitsKeepsItsEntryAlone(t *testing.T) {
	srv, cs, proj := shipFeedServer(t)
	feed := func(languages ...platstore.LocaleTranslationStats) map[string]shipManifestEntry {
		t.Helper()
		got, err := srv.shipFeed(t.Context(), proj.ID, "main", &platstore.TranslationDashboardStats{LocaleStats: languages})
		require.NoError(t, err)
		return got
	}
	passed := func(*platstore.ShipStateInputs) {}
	approved := func(in *platstore.ShipStateInputs) { in.ApprovedBlocks = 10 }
	waiting := func(in *platstore.ShipStateInputs) { in.NotJudgedBlocks = 4 }

	// Nothing has ever been finished, so there is nothing to go on with.
	_, err := srv.shipFeed(t.Context(), proj.ID, "main", &platstore.TranslationDashboardStats{
		LocaleStats: []platstore.LocaleTranslationStats{shipStanding("nb", waiting), shipStanding("de", passed)}})
	require.ErrorIs(t, err, errShipFeedUnknown)

	got := feed(shipStanding("nb", passed), shipStanding("de", passed), shipStanding("fr", approved))
	assert.Equal(t, convergence.ShipStateTranslated, got["nb"].State)
	assert.Equal(t, convergence.ShipStateEstablished, got["fr"].State)

	got = feed(
		shipStanding("nb", waiting),
		shipStanding("de", func(in *platstore.ShipStateInputs) { in.NotJudgedBlocks, in.FailingChecks = 4, 1 }),
		shipStanding("fr", func(in *platstore.ShipStateInputs) { in.NotJudgedBlocks, in.ApprovedBlocks = 4, 9 }),
		shipStanding("sv", waiting),
	)
	assert.Equal(t, shipManifestEntry{Shippable: true, State: convergence.ShipStateTranslated}, got["nb"], "it only waits")
	assert.Equal(t, shipManifestEntry{State: convergence.ShipStateWithheld}, got["de"], "a check has failed")
	assert.Equal(t, shipManifestEntry{Shippable: true, State: convergence.ShipStateTranslated}, got["fr"],
		"an approval was withdrawn, so it is no longer an approved language")
	assert.Equal(t, shipManifestEntry{State: convergence.ShipStateWithheld}, got["sv"], "no pass has finished with it")

	for name, held := range map[string]func(*platstore.ShipStateInputs){
		"a text to translate":          func(in *platstore.ShipStateInputs) { in.NotJudgedBlocks, in.TranslatedBlocks = 4, 9 },
		"a source that has changed":    func(in *platstore.ShipStateInputs) { in.NotJudgedBlocks, in.StaleBlocks = 4, 1 },
		"a rejected translation":       func(in *platstore.ShipStateInputs) { in.NotJudgedBlocks, in.RejectedBlocks = 4, 1 },
		"a text the terms cannot read": func(in *platstore.ShipStateInputs) { in.NotJudgedBlocks, in.TermsNotCheckedBlocks = 4, 1 },
	} {
		feed(shipStanding("nb", passed))
		assert.False(t, feed(shipStanding("nb", held))["nb"].Shippable, name)
	}

	// The pass ends, the wait is over, and the next one starts from zero.
	feed(shipStanding("nb", passed))
	entries, err := cs.ShipFeed(t.Context(), proj.ID, "main")
	require.NoError(t, err)
	assert.Zero(t, entries["nb"].WaitingSince)
}

// A pass that has not ended in a day no longer hides behind the last answer.
func TestShipFeed_AWaitOfMoreThanADayWithholds(t *testing.T) {
	srv, cs, proj := shipFeedServer(t)
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelError})))
	t.Cleanup(func() { slog.SetDefault(was) })

	read := func(change func(*platstore.ShipStateInputs)) shipManifestEntry {
		t.Helper()
		got, err := srv.shipFeed(t.Context(), proj.ID, "main", &platstore.TranslationDashboardStats{
			LocaleStats: []platstore.LocaleTranslationStats{shipStanding("nb", change)}})
		require.NoError(t, err)
		return got["nb"]
	}
	waiting := func(in *platstore.ShipStateInputs) { in.NotJudgedBlocks = 4 }
	waitedFor := func(d time.Duration) {
		t.Helper()
		_, err := cs.DB().ExecContext(t.Context(), `UPDATE ship_feed SET waiting_since = $2 WHERE project_id = $1`, proj.ID, time.Now().Add(-d))
		require.NoError(t, err)
	}

	read(func(*platstore.ShipStateInputs) {})
	require.True(t, read(waiting).Shippable)
	waitedFor(shipFeedWait - time.Minute)
	assert.True(t, read(waiting).Shippable)
	assert.Empty(t, log.String())

	waitedFor(shipFeedWait + time.Minute)
	for range 3 {
		assert.Equal(t, shipManifestEntry{State: convergence.ShipStateWithheld}, read(waiting))
	}
	assert.Equal(t, 1, strings.Count(log.String(), "locale=nb"), "it is logged once: %s", log.String())

	assert.True(t, read(func(*platstore.ShipStateInputs) {}).Shippable, "the pass ends, and the language is back")
}

// A site shows the same words for a translation that is its source's text with
// the language as without it, so the manifest goes on offering the language. In
// the app the language is pending, and any other failure withholds it here too.
func TestShipFeed_ATranslationThatIsItsSourcesTextWithholdsNothing(t *testing.T) {
	srv, cs, proj := shipFeedServer(t)
	store := func(bye string) {
		t.Helper()
		var blocks []*model.Block
		for source, target := range map[string]string{"Hello {name}": "Hei {name}", "Status": "Status", "Bye {name}": bye} {
			b := &model.Block{ID: source, Translatable: true}
			b.SetSourceText(source)
			b.SetTargetText("nb", target)
			b.SetTargetText("de", target)
			blocks = append(blocks, b)
		}
		require.NoError(t, cs.StoreBlocksForItem(t.Context(), proj.ID, "main", "en.json", blocks))
	}

	store("Ha det, {name}")
	code, feed := askFeed(t, srv, proj.ID, "")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, shipManifestEntry{Shippable: true, State: convergence.ShipStateTranslated, NotGoverned: []string{"terms"}}, feed["nb"])
	stats, err := srv.shipDashboardStats(t.Context(), proj, "main", proj.WorkspaceID)
	require.NoError(t, err)
	assert.Equal(t, platstore.ShipStatePending, localeByCode(t, stats.LocaleStats, "nb").ShipState)

	store("Ha det")
	_, feed = askFeed(t, srv, proj.ID, "")
	assert.False(t, feed["nb"].Shippable, "a translation lost its placeholder")
}
