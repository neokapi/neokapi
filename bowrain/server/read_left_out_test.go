package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bconn "github.com/neokapi/neokapi/bowrain/connector"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// syncEnv is a project connected to a repository, here a folder, on a server
// with the platform's automation rules and the stores of the reading. Syncs run
// in the server process, as in a deployment without a job queue.
type syncEnv struct {
	*connectorEnv
	dir    string
	pushed chan platev.Event
	// last is the event of the last sync.
	last string
}

func newSyncEnv(t *testing.T) *syncEnv {
	t.Helper()
	env := &syncEnv{connectorEnv: newConnectorEnv(t), dir: t.TempDir(), pushed: make(chan platev.Event, 16)}
	srv, ctx := env.srv, t.Context()
	db := srv.ContentStore.(*bstore.PostgresStore).DB()
	js, err := jobs.NewExtractionJobStore(db)
	require.NoError(t, err)
	srv.ExtractionJobStore, srv.ExtractionQueue = js, jobs.NewChannelQueue(256)
	srv.QuotaStore, err = jobs.NewQuotaStore(db)
	require.NoError(t, err)
	srv.PlatformConfig = platformconfig.NewInMemoryService(platformconfig.Defaults{AIProvider: "openai"}, nil)
	srv.JobQueue = nil
	srv.AutomationRunStore = bstore.NewAutomationRunStore(db.DB)
	srv.runManager = srv.newRunManager()
	// In place of the engine the server started with, so each event has its
	// actions once.
	srv.AutomationEngine.Close()
	srv.AutomationEngine = event.NewAutomationEngine(srv.EventBus, srv.runManager.Execute)
	srv.AutomationEngine.ReplaceRules(builtInAutomationRules())
	t.Cleanup(srv.AutomationEngine.Close)
	sub := srv.EventBus.Subscribe(platev.EventPushCompleted, func(ev platev.Event) { env.pushed <- ev })
	t.Cleanup(func() { srv.EventBus.Unsubscribe(sub) })

	srv.ConnectorReg.Register("forge", venueconn.CategoryCode, func(cfg map[string]string) (platconn.IntegrationConnector, error) {
		return bconn.NewFileConnector(srv.FormatRegistry, cfg)
	})
	cfg := map[string]string{"id": "site", "path": env.dir, "project_id": env.pid, "repo": "https://github.com/acme/site.git"}
	_, err = srv.Services.Connector.AddConnector(env.wsID, "forge", cfg)
	require.NoError(t, err)
	_, err = srv.ConnectorConfigStore.Upsert(ctx, &bstore.ConnectorConfig{ID: "site", WorkspaceID: env.wsID, Type: "forge", Config: cfg})
	require.NoError(t, err)
	return env
}

func (e *syncEnv) write(t *testing.T, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(e.dir, name), []byte(content), 0o644))
}

// sync runs what a commit starts and returns the event it publishes.
func (e *syncEnv) sync(t *testing.T) platev.Event {
	t.Helper()
	e.srv.forgeIngest(t.Context(), storedConnector(t, e.srv, e.wsID, "site"), forge.PushEvent{RepoPath: "acme/site", Branch: "main"}, "forge-webhook")
	select {
	case ev := <-e.pushed:
		e.last = ev.ID
		return ev
	case <-time.After(30 * time.Second):
		t.Fatal("the sync published no event")
		return platev.Event{}
	}
}

// reading counts the files of the project by the state of their reading, once
// the actions of the last sync have ended.
func (e *syncEnv) reading(t *testing.T) map[string]int {
	t.Helper()
	db := e.srv.ContentStore.(*bstore.PostgresStore).DB()
	require.Eventually(t, func() bool {
		var steps, open int
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT
			(SELECT COUNT(*) FROM automation_steps s JOIN automation_runs r ON r.id = s.run_id WHERE r.trigger_id = $1),
			(SELECT COUNT(*) FROM automation_steps s WHERE s.status = 'running'
			  AND NOT EXISTS (SELECT 1 FROM extraction_jobs j WHERE j.step_id = s.id))`, e.last).Scan(&steps, &open))
		return steps > 0 && open == 0
	}, 30*time.Second, 20*time.Millisecond, "every step without a job ends")
	return e.files(t)
}

// files counts the files of the project by the state of their reading now.
func (e *syncEnv) files(t *testing.T) map[string]int {
	t.Helper()
	rows, err := e.srv.ContentStore.(*bstore.PostgresStore).DB().QueryContext(t.Context(), `SELECT status, COUNT(*) FROM extraction_jobs WHERE project_id = $1 GROUP BY status`, e.pid)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var n int
		require.NoError(t, rows.Scan(&status, &n))
		out[status] = n
	}
	require.NoError(t, rows.Err())
	return out
}

// shown is the number of files the connector's status shows as not read.
func (e *syncEnv) shown(t *testing.T) any {
	t.Helper()
	code, status := e.rest(t, "owner", http.MethodGet, "/connectors/site/status", "")
	require.Equal(t, http.StatusOK, code)
	return status["files_not_read"]
}

// A first import reads nothing: the status shows how many files wait, and a
// person starts them. After that a commit has its changed files read, and one
// that changes nothing, or is delivered again, starts nothing.
func TestSync_ReadsTheFilesThatChanged(t *testing.T) {
	env := newSyncEnv(t)
	env.write(t, "a.json", `{"greeting":"Hello from Acme"}`)
	env.write(t, "b.json", `{"greeting":"Hello from Globex"}`)

	env.sync(t)
	assert.Equal(t, map[string]int{"left_out": 2}, env.reading(t))
	assert.EqualValues(t, 2, env.shown(t))

	env.sync(t)
	assert.Equal(t, map[string]int{"left_out": 2}, env.reading(t), "a second delivery finds nothing new")

	env.write(t, "a.json", `{"greeting":"Hello again from Acme"}`)
	ev := env.sync(t)
	assert.Equal(t, "a.json", ev.Data["items"])
	assert.Equal(t, map[string]int{"left_out": 1, "queued": 1}, env.reading(t), "the changed file is read")
	assert.EqualValues(t, 1, env.shown(t))

	code, answer := env.rest(t, "owner", http.MethodPost, "/"+env.pid+"/extraction/read", `{"connector_id":"site","files":1}`)
	require.Equal(t, http.StatusAccepted, code, "%v", answer)
	assert.EqualValues(t, 1, answer["files"])
	assert.EqualValues(t, 0, answer["files_not_read"])
	assert.Equal(t, map[string]int{"queued": 2}, env.reading(t))
	assert.Nil(t, env.shown(t))
}

// The status shows the files a sync left out as soon as it shows the sync. It
// needs no automation for that, so a server that restarts after the sync loses
// none of them.
func TestSync_ShowsTheFilesLeftOutWithTheImport(t *testing.T) {
	env := newSyncEnv(t)
	env.srv.AutomationEngine.Close()
	env.write(t, "a.json", `{"greeting":"Hello from Acme"}`)
	env.write(t, "b.json", `{"greeting":"Hello from Globex"}`)

	env.sync(t)
	assert.False(t, storedConnector(t, env.srv, env.wsID, "site").ImportedAt.IsZero())
	assert.EqualValues(t, 2, env.shown(t))
}

// A fetch a person starts counts as an import once it is complete, so the next
// one has its changed files read. A fetch that finds no file imports nothing.
func TestFetch_CountsAsAnImport(t *testing.T) {
	env := newSyncEnv(t)
	fetch := func() {
		t.Helper()
		code, answer := env.rest(t, "owner", http.MethodPost, "/connectors/site/fetch", `{"project_id":"`+env.pid+`"}`)
		require.Equal(t, http.StatusOK, code, "%v", answer)
	}
	fetch()
	assert.True(t, storedConnector(t, env.srv, env.wsID, "site").ImportedAt.IsZero())

	env.write(t, "a.json", `{"greeting":"Hello"}`)
	fetch()
	assert.False(t, storedConnector(t, env.srv, env.wsID, "site").ImportedAt.IsZero())
	assert.Equal(t, map[string]int{"left_out": 1}, env.files(t))

	env.write(t, "b.json", `{"greeting":"Hello from Globex"}`)
	fetch()
	assert.Equal(t, map[string]int{"left_out": 1, "queued": 1}, env.files(t))
}

// A sync that changes more files than the limit leaves all of them out, and so
// does a fetch a person starts.
func TestSync_LeavesOutVeryManyFiles(t *testing.T) {
	for _, way := range []string{"a commit", "a fetch"} {
		t.Run(way, func(t *testing.T) {
			env := newSyncEnv(t)
			arrive := func() {
				t.Helper()
				if way == "a commit" {
					env.sync(t)
					return
				}
				code, answer := env.rest(t, "owner", http.MethodPost, "/connectors/site/fetch", `{"project_id":"`+env.pid+`"}`)
				require.Equal(t, http.StatusOK, code, "%v", answer)
			}
			require.NoError(t, env.srv.ConnectorConfigStore.SetImported(t.Context(), env.wsID, "site", time.Now()))
			for i := range jobs.SyncReadLimit + 1 {
				env.write(t, fmt.Sprintf("page-%02d.json", i), fmt.Sprintf(`{"title":"Page %d"}`, i))
			}
			arrive()
			assert.EqualValues(t, jobs.SyncReadLimit+1, env.shown(t))

			for i := range jobs.SyncReadLimit {
				env.write(t, fmt.Sprintf("page-%02d.json", i), fmt.Sprintf(`{"title":"Page %d of many"}`, i))
			}
			arrive()
			require.Eventually(t, func() bool { return env.shown(t) == float64(1) }, 30*time.Second, 20*time.Millisecond,
				"as many as the limit are read")
		})
	}
}

// What the project keeps from the AI stays kept: a sync of a project with
// redaction rules stores nothing and publishes nothing, so nothing is read. The
// texts of an earlier sync are read neither: nobody can start them until a sync
// succeeds.
func TestSync_ReadsNothingUnderRedactionRules(t *testing.T) {
	env := newSyncEnv(t)
	env.write(t, "a.json", `{"greeting":"Hello"}`)
	env.sync(t)
	require.Equal(t, map[string]int{"left_out": 1}, env.reading(t))

	env.write(t, "kapi.yaml", "defaults: {redaction: {enabled: true, rules: names.yaml}}")
	env.write(t, "a.json", `{"greeting":"Hello Ada"}`)
	env.write(t, "b.json", `{"greeting":"Hello Grace"}`)
	env.srv.forgeIngest(t.Context(), storedConnector(t, env.srv, env.wsID, "site"), forge.PushEvent{RepoPath: "acme/site", Branch: "main"}, "forge-webhook")
	require.Eventually(t, func() bool { return storedConnector(t, env.srv, env.wsID, "site").LastError != "" }, 30*time.Second, 20*time.Millisecond)
	assert.Empty(t, env.pushed)
	assert.Nil(t, env.shown(t))
	code, answer := env.rest(t, "owner", http.MethodPost, "/"+env.pid+"/extraction/read", `{"connector_id":"site","files":1}`)
	assert.Equal(t, http.StatusConflict, code, "%v", answer)
	assert.Equal(t, map[string]int{"left_out": 1}, env.reading(t))

	blocks, err := env.srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: env.pid, Stream: "main"})
	require.NoError(t, err)
	for _, b := range blocks {
		assert.NotContains(t, b.Block.SourceText(), "Ada")
		assert.NotContains(t, b.Block.SourceText(), "Grace")
	}
}

// A rule that drafts after a push does nothing after a sync: the project's
// setting for new content drafts then, and one text must not be paid twice. The
// step of the rule ends.
func TestSync_StartsNoTranslateRule(t *testing.T) {
	env := newSyncEnv(t)
	db := env.srv.ContentStore.(*bstore.PostgresStore).DB()
	js, err := jobs.NewJobStore(db)
	require.NoError(t, err)
	require.NoError(t, env.srv.ConnectorConfigStore.SetImported(t.Context(), env.wsID, "site", time.Now()))
	env.write(t, "a.json", `{"greeting":"Hello"}`)
	ev := env.sync(t)
	require.Equal(t, "a.json", ev.Data["items"])
	env.srv.JobStore, env.srv.JobQueue = js, jobs.NewChannelQueue(16)

	drafts := func(ev platev.Event) (n int) {
		t.Helper()
		ev.ID = id.New()
		require.NoError(t, env.srv.runManager.Execute(event.AutomationAction{Type: "auto_translate", Name: "draft"}, ev))
		env.srv.actions.Wait()
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM translation_jobs WHERE project_id = $1`, env.pid).Scan(&n))
		return n
	}
	assert.Zero(t, drafts(ev))
	var running int
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM automation_steps WHERE action_type = 'auto_translate' AND status = 'running'`).Scan(&running))
	assert.Zero(t, running)

	push := ev
	push.Data = map[string]string{"items": "a.json", "push_id": "push-1", "workspace_slug": ev.Data["workspace_slug"]}
	assert.Positive(t, drafts(push), "the same rule drafts after a push")
}

// Starting the reading uses the workspace's AI, so it takes the permission that
// starting a run takes, and starts nothing while no AI call could be made or the
// project does not read its content.
func TestReadLeftOut_StartsOnlyWhatMayRun(t *testing.T) {
	env := newSyncEnv(t)
	env.write(t, "a.json", `{"greeting":"Hello"}`)
	env.sync(t)
	require.Equal(t, map[string]int{"left_out": 1}, env.reading(t))
	start := func(who, body string) int {
		t.Helper()
		code, _ := env.rest(t, who, http.MethodPost, "/"+env.pid+"/extraction/read", body)
		return code
	}
	const body = `{"connector_id":"site","files":5}`

	assert.Equal(t, http.StatusForbidden, start("viewer", body))
	assert.Equal(t, http.StatusForbidden, start("read token", body))
	assert.NotEqual(t, http.StatusAccepted, start("outsider", body))
	assert.Equal(t, http.StatusBadRequest, start("owner", `{"connector_id":"site"}`))
	assert.Equal(t, http.StatusNotFound, start("owner", `{"connector_id":"bound","files":5}`), "a connector of another project")
	assert.Equal(t, http.StatusNotFound, start("owner", `{"connector_id":"none","files":5}`))

	ai := env.srv.PlatformConfig
	env.srv.PlatformConfig = platformconfig.NewInMemoryService(platformconfig.Defaults{}, nil)
	assert.Equal(t, http.StatusServiceUnavailable, start("owner", body))
	env.srv.PlatformConfig = ai

	billing := env.srv.BillingStore
	env.srv.BillingStore = zeroCreditBillingStore{}
	assert.Equal(t, http.StatusPaymentRequired, start("owner", body))
	env.srv.BillingStore = billing

	require.NoError(t, env.srv.QuotaStore.RecordUsage(t.Context(), jobs.AIUsageRecord{
		WorkspaceID: env.wsID, ProjectID: env.pid, Model: "test", Operation: "translate", TotalTokens: int(jobs.DefaultMonthlyQuota),
	}))
	assert.Equal(t, http.StatusTooManyRequests, start("owner", body))
	env.srv.latestProviderConfig = ownKey(aiprovider.PseudoAI) // a provider that costs nothing has no limit

	setExtraction := func(on bool) {
		t.Helper()
		code, answer := env.rest(t, "owner", http.MethodPut, "/"+env.pid+"/settings/extraction", fmt.Sprintf(`{"enabled":%t}`, on))
		require.Equal(t, http.StatusOK, code, "%v", answer)
	}
	setExtraction(false)
	assert.Equal(t, http.StatusConflict, start("owner", body))
	assert.Nil(t, env.shown(t), "a project that reads nothing shows no files that wait")
	setExtraction(true)
	assert.Equal(t, map[string]int{"left_out": 1}, env.reading(t))

	assert.Equal(t, http.StatusAccepted, start("developer", body))
	assert.Equal(t, map[string]int{"queued": 1}, env.reading(t))
}

// One request starts all of a first import: the translation of its files and
// their reading for names and terms. Home and the connector's status show
// the files until then, and Home only in a project that starts runs by itself.
func TestTranslateFirstImport_ReadsItsFilesToo(t *testing.T) {
	env := newSyncEnv(t)
	env.srv.convergence = newConvergenceOrchestrator(env.srv)
	env.write(t, "a.json", `{"greeting":"Hello from Acme"}`)
	env.write(t, "b.json", `{"greeting":"Hello from Globex"}`)
	env.sync(t)
	require.Equal(t, map[string]int{"left_out": 2}, env.reading(t))

	path := "/" + env.pid + "/convergence/first-import"
	shown := func() (translate, read any) {
		t.Helper()
		code, status := env.rest(t, "owner", http.MethodGet, "/connectors/site/status", "")
		require.Equal(t, http.StatusOK, code)
		return status["files_not_translated"], status["files_not_read"]
	}
	home := func(who string) []any {
		t.Helper()
		code, body := env.rest(t, who, http.MethodGet, "/drafting", "")
		require.Equal(t, http.StatusOK, code)
		return body["stopped"].([]any)
	}

	code, view := env.rest(t, "viewer", http.MethodGet, path, "")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, map[string]any{"files": 2.0, "files_to_read": 2.0}, view)
	translate, read := shown()
	assert.EqualValues(t, 2, translate)
	assert.EqualValues(t, 2, read)
	for who, may := range map[string]bool{"owner": true, "viewer": false} {
		stopped := home(who)
		require.Len(t, stopped, 1, who)
		entry := stopped[0].(map[string]any)
		assert.Equal(t, StallFirstImport, entry["reason"])
		assert.EqualValues(t, 2, entry["files"])
		assert.Positive(t, entry["languages"])
		assert.Equal(t, may, entry["may_translate"] == true, who)
	}
	proj, err := env.srv.ContentStore.GetProject(t.Context(), env.pid)
	require.NoError(t, err)
	proj.ConvergePolicy = platstore.ConvergePolicyManual
	require.NoError(t, env.srv.ContentStore.UpdateProject(t.Context(), proj))
	assert.Empty(t, home("owner"), "a person starts the runs of this project")
	translate, _ = shown()
	assert.EqualValues(t, 2, translate)

	for _, who := range []string{"viewer", "read token"} {
		code, _ = env.rest(t, who, http.MethodPost, path, "")
		assert.Equal(t, http.StatusForbidden, code, who)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		code, answer := env.rest(t, "outsider", method, path, "")
		assert.GreaterOrEqual(t, code, http.StatusBadRequest, "%s: %v", method, answer)
		assert.NotContains(t, answer, "files", method)
	}
	code, answer := env.rest(t, "developer", http.MethodPost, path, "")
	require.Equal(t, http.StatusCreated, code, "%v", answer)
	assert.EqualValues(t, 2, answer["files"])
	assert.EqualValues(t, 2, answer["files_read"])
	assert.NotEmpty(t, answer["run"])
	translate, read = shown()
	assert.Nil(t, translate)
	assert.Nil(t, read)
	assert.Equal(t, map[string]int{"queued": 2}, env.reading(t))

	code, answer = env.rest(t, "owner", http.MethodPost, path, "")
	assert.Equal(t, http.StatusOK, code, "%v", answer)
	assert.EqualValues(t, 0, answer["files"], "nothing waits any more")
}

// Where the AI cannot read the files, their translation starts all the same,
// from content memory, and the files stay on the connector's status.
func TestTranslateFirstImport_WithoutTheReading(t *testing.T) {
	env := newSyncEnv(t)
	env.srv.convergence = newConvergenceOrchestrator(env.srv)
	env.write(t, "a.json", `{"greeting":"Hello"}`)
	env.sync(t)
	env.srv.PlatformConfig = platformconfig.NewInMemoryService(platformconfig.Defaults{}, nil)
	path := "/" + env.pid + "/convergence/first-import"
	code, answer := env.rest(t, "owner", http.MethodGet, path, "")
	require.Equal(t, http.StatusOK, code, "%v", answer)
	assert.Equal(t, map[string]any{"files": 1.0, "files_to_read": 0.0}, answer)
	code, answer = env.rest(t, "owner", http.MethodPost, path, "")
	require.Equal(t, http.StatusCreated, code, "%v", answer)
	assert.EqualValues(t, 1, answer["files"])
	assert.EqualValues(t, 0, answer["files_read"])
	assert.EqualValues(t, 1, env.shown(t))
}
