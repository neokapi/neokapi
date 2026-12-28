package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/connector"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeIngestFetcher stands in for the worker's connector fetcher.
type fakeIngestFetcher struct {
	mu       sync.Mutex
	calls    int
	err      error
	lastWS   string
	lastConn string
	lastProj string
	// changed are the files a sync finds changed, also when it fails.
	changed []string
	// noFiles makes a sync find no file.
	noFiles bool
}

func (f *fakeIngestFetcher) Sync(_ context.Context, ws, conn, proj string) (int, []string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastWS, f.lastConn, f.lastProj = ws, conn, proj
	read := max(1, len(f.changed))
	if f.noFiles {
		read = 0
	}
	return read, f.changed, f.err
}

func (f *fakeIngestFetcher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// recordingBus is a minimal platev.EventBus that records published events.
// (The real channel bus lives in bowrain/event, which imports this package —
// an internal-test import would cycle.)
type recordingBus struct {
	mu     sync.Mutex
	events []platev.Event
}

func (b *recordingBus) Publish(ev platev.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, ev)
}
func (b *recordingBus) Subscribe(platev.EventType, platev.EventHandler) *platev.Subscription {
	return nil
}
func (b *recordingBus) SubscribeAll(platev.EventHandler) *platev.Subscription           { return nil }
func (b *recordingBus) SubscribeGroup(string, platev.GroupHandler) *platev.Subscription { return nil }
func (b *recordingBus) Unsubscribe(*platev.Subscription)                                {}
func (b *recordingBus) Close()                                                          {}

func (b *recordingBus) published() []platev.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]platev.Event(nil), b.events...)
}

// filesLeftOut is the list of files left out in the data of a sync's event.
func filesLeftOut(t *testing.T, data map[string]string) []string {
	t.Helper()
	if data[DataFilesLeftOut] == "" {
		return nil
	}
	var names []string
	require.NoError(t, json.Unmarshal([]byte(data[DataFilesLeftOut]), &names))
	return names
}

// recordedLeftOut are the files recorded as left out for the connector conn1.
func recordedLeftOut(t *testing.T, js ExtractionJobStore) []string {
	t.Helper()
	rows, err := js.(*extractionJobStore).db.QueryContext(t.Context(),
		`SELECT item_name FROM extraction_jobs WHERE status = 'left_out' AND project_id = 'proj1' AND connector_id = 'conn1' ORDER BY item_name`)
	require.NoError(t, err)
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		names = append(names, name)
	}
	require.NoError(t, rows.Err())
	return names
}

// newIngestFixture wires WorkerDeps for the durable forge-ingest path against
// real Postgres stores (testcontainers), with the project proj1.
func newIngestFixture(t *testing.T, fetcher *fakeIngestFetcher) (*WorkerDeps, *bstore.ConnectorConfigStore, *recordingBus) {
	t.Helper()
	db := pgtest.NewTestDB(t)
	// The content store runs the baseline migrations that create
	// connector_configs (mirrors worker boot).
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	require.NoError(t, cs.CreateProject(t.Context(), &platstore.Project{
		ID: "proj1", Name: "Site", WorkspaceID: "ws1", DefaultSourceLanguage: "en",
	}))
	js, err := NewJobStore(db)
	require.NoError(t, err)
	es, err := NewExtractionJobStore(db)
	require.NoError(t, err)
	cfgs := bstore.NewConnectorConfigStore(db.DB, nil)
	bus := &recordingBus{}
	return &WorkerDeps{
		JobStore:           js,
		ContentStore:       cs,
		ExtractionJobStore: es,
		ConnectorFetcher:   fetcher,
		ConnectorConfigs:   cfgs,
		EventBus:           bus,
		MaxJobAttempts:     2,
	}, cfgs, bus
}

func seedIngestConnector(t *testing.T, cfgs *bstore.ConnectorConfigStore) {
	t.Helper()
	_, err := cfgs.Upsert(t.Context(), &bstore.ConnectorConfig{
		ID: "conn1", WorkspaceID: "ws1", Type: "forge", Name: "site",
		Config: map[string]string{
			"repo": "https://github.com/acme/site.git", "branch": "main",
			"project_id": "proj1", "token": "tok",
		},
	})
	require.NoError(t, err)
}

func TestForgeIngestJob_SuccessStampsAndPublishes(t *testing.T) {
	fetcher := &fakeIngestFetcher{}
	deps, cfgs, bus := newIngestFixture(t, fetcher)
	seedIngestConnector(t, cfgs)
	ctx := t.Context()

	job := NewForgeIngestJob("ws1", "conn1", "proj1", "forge-webhook")
	require.NoError(t, deps.JobStore.CreateJob(ctx, job))
	require.NoError(t, processJobWithDeps(ctx, deps, job.ID))

	got, err := deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, got.Status)

	require.Equal(t, 1, fetcher.callCount())
	assert.Equal(t, "ws1", fetcher.lastWS)
	assert.Equal(t, "conn1", fetcher.lastConn)
	assert.Equal(t, "proj1", fetcher.lastProj)

	// The successful ingest stamps last-sync (clearing any recorded error).
	cfg, err := cfgs.Get(ctx, "ws1", "conn1")
	require.NoError(t, err)
	assert.False(t, cfg.LastSyncAt.IsZero())
	assert.Empty(t, cfg.LastError)

	// EventPushCompleted goes out with the same payload the in-process path
	// always published — this is what starts the on-push convergence run.
	evs := bus.published()
	require.Len(t, evs, 1)
	assert.Equal(t, platev.EventPushCompleted, evs[0].Type)
	assert.Equal(t, "proj1", evs[0].ProjectID)
	assert.Equal(t, "forge-webhook", evs[0].Source)
	assert.Equal(t, "conn1", evs[0].Data["connector_id"])
	assert.Equal(t, "acme/site", evs[0].Data["repo"])
	assert.Equal(t, "main", evs[0].Data["branch"])
}

// The event of a sync has the sync's id and the files that changed, as the
// event of a push has, so the changed files are read for names and terms. A
// first import, and a sync that changes more than SyncReadLimit files, list
// them as left out and have no id, so nothing reads them. These files are
// recorded for the connector. The event of a first import is marked as one, so
// it starts no translation either.
func TestForgeIngestJob_ListsTheFilesThatChanged(t *testing.T) {
	files := func(n int) []string {
		names := make([]string, n)
		for i := range names {
			names[i] = fmt.Sprintf("docs/page-%03d.md", i)
		}
		return names
	}
	tests := []struct {
		name     string
		imported bool
		changed  []string
		leftOut  bool
	}{
		{"nothing changed", true, nil, false},
		{"one file", true, files(1), false},
		{"as many as the limit", true, files(SyncReadLimit), false},
		{"one more than the limit", true, files(SyncReadLimit + 1), true},
		{"a first import of one file", false, files(1), true},
		{"a first import that finds nothing", false, nil, false},
		{"a name with a comma", true, []string{"docs/hello, world.md"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps, cfgs, bus := newIngestFixture(t, &fakeIngestFetcher{changed: tt.changed})
			seedIngestConnector(t, cfgs)
			if tt.imported {
				require.NoError(t, cfgs.SetImported(t.Context(), "ws1", "conn1", time.Now()))
			}
			job := NewForgeIngestJob("ws1", "conn1", "proj1", "forge-webhook")
			require.NoError(t, deps.JobStore.CreateJob(t.Context(), job))
			require.NoError(t, processJobWithDeps(t.Context(), deps, job.ID))

			evs := bus.published()
			require.Len(t, evs, 1)
			data := evs[0].Data
			assert.Equal(t, "conn1", data["connector_id"])
			assert.Equal(t, !tt.imported && len(tt.changed) > 0, data[DataFirstImport] == "true")
			if len(tt.changed) == 0 {
				assert.NotContains(t, data, "files_count")
			} else {
				assert.Equal(t, strconv.Itoa(len(tt.changed)), data["files_count"])
				assert.Contains(t, data["items_sample"], tt.changed[0])
			}
			if tt.leftOut {
				assert.Equal(t, tt.changed, filesLeftOut(t, data))
				assert.Equal(t, tt.changed, recordedLeftOut(t, deps.ExtractionJobStore))
				assert.NotContains(t, data, "items")
				assert.NotContains(t, data, "push_id")
				return
			}
			assert.Empty(t, filesLeftOut(t, data))
			assert.Empty(t, recordedLeftOut(t, deps.ExtractionJobStore))
			if len(tt.changed) > 0 {
				assert.Equal(t, strings.Join(tt.changed, ","), data["items"])
				assert.Equal(t, job.ID, data["push_id"])
			}
		})
	}
}

// Only an import that completed counts: the files stored before a failure are
// announced, because the next attempt finds them unchanged, and that attempt is
// still the first import.
func TestForgeIngestJob_AnnouncesWhatItStoredBeforeAFailure(t *testing.T) {
	fetcher := &fakeIngestFetcher{changed: []string{"a.md"}, err: errors.New("store fetched item \"b.md\": connection reset")}
	deps, cfgs, bus := newIngestFixture(t, fetcher)
	seedIngestConnector(t, cfgs)
	job := NewForgeIngestJob("ws1", "conn1", "proj1", "forge-webhook")
	require.NoError(t, deps.JobStore.CreateJob(t.Context(), job))

	require.Error(t, processJobWithDeps(t.Context(), deps, job.ID))
	cfg, err := cfgs.Get(t.Context(), "ws1", "conn1")
	require.NoError(t, err)
	assert.True(t, cfg.ImportedAt.IsZero())

	fetcher.changed, fetcher.err = []string{"b.md"}, nil
	require.NoError(t, processJobWithDeps(t.Context(), deps, job.ID))
	cfg, err = cfgs.Get(t.Context(), "ws1", "conn1")
	require.NoError(t, err)
	assert.False(t, cfg.ImportedAt.IsZero())

	evs := bus.published()
	require.Len(t, evs, 2)
	assert.Equal(t, []string{"a.md"}, filesLeftOut(t, evs[0].Data))
	assert.Equal(t, []string{"b.md"}, filesLeftOut(t, evs[1].Data))
	assert.Equal(t, []string{"a.md", "b.md"}, recordedLeftOut(t, deps.ExtractionJobStore))
}

// outcomeRecorder is a ConnectorSyncRecorder that notes which files are
// recorded as left out at the time it records an outcome.
type outcomeRecorder struct {
	t       *testing.T
	js      ExtractionJobStore
	leftOut []string
	calls   int
}

func (r *outcomeRecorder) record() error {
	r.calls++
	r.leftOut = recordedLeftOut(r.t, r.js)
	return nil
}

func (r *outcomeRecorder) SetImported(context.Context, string, string, time.Time) error {
	return r.record()
}

func (r *outcomeRecorder) TouchLastSync(context.Context, string, string, time.Time) error {
	return r.record()
}

func (r *outcomeRecorder) SetLastError(context.Context, string, string, string) error {
	return r.record()
}

// stoppedFetcher is a sync that is stopped after it stored its files.
type stoppedFetcher struct {
	fakeIngestFetcher
	stop context.CancelFunc
}

func (f *stoppedFetcher) Sync(ctx context.Context, ws, conn, proj string) (int, []string, error) {
	f.stop()
	read, changed, _ := f.fakeIngestFetcher.Sync(ctx, ws, conn, proj)
	return read, changed, ctx.Err()
}

// The files a sync leaves out are recorded before the outcome of the sync, so a
// status that shows the outcome shows them too. No later sync finds them
// changed, so a sync that fails partway or is stopped records what it stored.
func TestForgeIngest_RecordsTheFilesLeftOutBeforeTheOutcome(t *testing.T) {
	files := []string{"a.md", "b.md"}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	tests := []struct {
		name    string
		fetcher ConnectorFetcher
		failed  bool
	}{
		{"it completes", &fakeIngestFetcher{changed: files}, false},
		{"it fails partway", &fakeIngestFetcher{changed: files, err: errors.New("connection reset")}, true},
		{"it is stopped", &stoppedFetcher{fakeIngestFetcher{changed: files}, stop}, true}, // last: it ends ctx
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps, _, bus := newIngestFixture(t, nil)
			outcome := &outcomeRecorder{t: t, js: deps.ExtractionJobStore}
			err := ForgeIngest(ctx, ForgeIngestDeps{
				Fetcher: tt.fetcher, Recorder: outcome, EventBus: bus,
				ContentStore: deps.ContentStore, ExtractionJobStore: deps.ExtractionJobStore,
			}, ForgeIngestParams{WorkspaceID: "ws1", ConnectorID: "conn1", ProjectID: "proj1", FirstImport: true})
			assert.Equal(t, tt.failed, err != nil, "%v", err)
			assert.Equal(t, 1, outcome.calls)
			assert.Equal(t, files, outcome.leftOut)
			assert.Len(t, bus.published(), 1)
		})
	}
}

// A project whose setting turns the reading off has no files that wait for it.
func TestForgeIngest_RecordsNoFilesOfAProjectThatReadsNone(t *testing.T) {
	deps, _, bus := newIngestFixture(t, nil)
	proj, err := deps.ContentStore.GetProject(t.Context(), "proj1")
	require.NoError(t, err)
	proj.Properties = map[string]string{"auto_extract": "false"}
	require.NoError(t, deps.ContentStore.UpdateProject(t.Context(), proj))
	require.NoError(t, ForgeIngest(t.Context(), ForgeIngestDeps{
		Fetcher: &fakeIngestFetcher{changed: []string{"a.md"}}, EventBus: bus,
		ContentStore: deps.ContentStore, ExtractionJobStore: deps.ExtractionJobStore,
	}, ForgeIngestParams{WorkspaceID: "ws1", ConnectorID: "conn1", ProjectID: "proj1", FirstImport: true}))
	assert.Empty(t, recordedLeftOut(t, deps.ExtractionJobStore))
	assert.Len(t, bus.published(), 1)
}

// A sync that finds no file imports nothing, for example with a wrong path in
// the settings, so the sync that finds the files is the first import.
func TestForgeIngestJob_WithoutFilesIsNoImport(t *testing.T) {
	deps, cfgs, _ := newIngestFixture(t, &fakeIngestFetcher{noFiles: true})
	seedIngestConnector(t, cfgs)
	job := NewForgeIngestJob("ws1", "conn1", "proj1", "forge-webhook")
	require.NoError(t, deps.JobStore.CreateJob(t.Context(), job))
	require.NoError(t, processJobWithDeps(t.Context(), deps, job.ID))
	cfg, err := cfgs.Get(t.Context(), "ws1", "conn1")
	require.NoError(t, err)
	assert.False(t, cfg.LastSyncAt.IsZero())
	assert.True(t, cfg.ImportedAt.IsZero())
}

func TestForgeIngestJob_FetchFailureRetriesThenFails(t *testing.T) {
	fetcher := &fakeIngestFetcher{err: errors.New("git clone: fatal: unable to access repo: exit status 128")}
	deps, cfgs, bus := newIngestFixture(t, fetcher)
	seedIngestConnector(t, cfgs)
	ctx := t.Context()

	job := NewForgeIngestJob("ws1", "conn1", "proj1", "forge-webhook")
	require.NoError(t, deps.JobStore.CreateJob(ctx, job))

	// Attempt 1: transient — the row goes back to 'queued' for redelivery.
	err := processJobWithDeps(ctx, deps, job.ID)
	var te *transientError
	require.ErrorAs(t, err, &te, "a fetch failure with budget left must signal a retry")
	got, gerr := deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, gerr)
	assert.Equal(t, StatusQueued, got.Status)

	// The failure lands on the connector row while retries run, so the status
	// path surfaces it instead of an endless "importing".
	cfg, cerr := cfgs.Get(ctx, "ws1", "conn1")
	require.NoError(t, cerr)
	assert.Contains(t, cfg.LastError, "exit status 128")

	// Attempt 2 (budget = 2): terminal failure.
	err = processJobWithDeps(ctx, deps, job.ID)
	require.Error(t, err)
	assert.NotErrorAs(t, err, &te, "an exhausted budget is terminal, not a retry")
	got, gerr = deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, gerr)
	assert.Equal(t, StatusFailed, got.Status)
	assert.Contains(t, got.Error, "exit status 128")

	assert.Empty(t, bus.published(), "a failed ingest must not announce a push")
	assert.Equal(t, 2, fetcher.callCount())
}

// A project with redaction rules stops the ingest at once. No retry can help,
// the reason is on the connector and on the job, and the people responsible for
// the workspace are told.
func TestForgeIngestJob_RedactionRulesStopItAtOnce(t *testing.T) {
	stopped := &connector.RedactedSourceError{Manifest: "kapi.yaml", At: "defaults.redaction"}
	fetcher := &fakeIngestFetcher{err: fmt.Errorf("fetch from conn1: %w", refusal.From(stopped))}
	deps, cfgs, bus := newIngestFixture(t, fetcher)
	seedIngestConnector(t, cfgs)
	ctx := t.Context()

	job := NewForgeIngestJob("ws1", "conn1", "proj1", "forge-webhook")
	require.NoError(t, deps.JobStore.CreateJob(ctx, job))
	require.NoError(t, processJobWithDeps(ctx, deps, job.ID), "a person's own setting is no fault of the server")
	assert.Equal(t, 1, fetcher.callCount())

	got, err := deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, got.Status)
	assert.Equal(t, stopped.Error(), got.Error)

	cfg, err := cfgs.Get(ctx, "ws1", "conn1")
	require.NoError(t, err)
	assert.Equal(t, stopped.Error(), cfg.LastError, "the reason alone, without the name of the operation")
	assert.True(t, cfg.LastSyncAt.IsZero())

	published := bus.published()
	require.Len(t, published, 1)
	assert.Equal(t, platev.EventFlowFailed, published[0].Type, "no push is announced")
	assert.Contains(t, published[0].Data["error"], "kapi.yaml has redaction rules")
}

func TestForgeIngestJob_ConnectorRemovedIsTerminal(t *testing.T) {
	fetcher := &fakeIngestFetcher{}
	deps, _, bus := newIngestFixture(t, fetcher)
	ctx := t.Context()

	job := NewForgeIngestJob("ws1", "gone", "proj1", "forge-webhook")
	require.NoError(t, deps.JobStore.CreateJob(ctx, job))
	require.NoError(t, processJobWithDeps(ctx, deps, job.ID),
		"a connector removed while queued is a clean drop, not an operational error")

	got, err := deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, got.Status)
	assert.Contains(t, got.Error, "no longer exists")
	assert.Zero(t, fetcher.callCount())

	// The row says failed, so the drop is announced — once, as a failure, and
	// never as a push. The worker loop's failure branch is bypassed on purpose,
	// so this is the only place the announcement can come from.
	published := bus.published()
	require.Len(t, published, 1)
	assert.Equal(t, platev.EventFlowFailed, published[0].Type)
}

func TestForgeIngestJob_MissingWiringFailsPermanently(t *testing.T) {
	deps, cfgs, _ := newIngestFixture(t, &fakeIngestFetcher{})
	deps.ConnectorFetcher = nil
	seedIngestConnector(t, cfgs)
	ctx := t.Context()

	job := NewForgeIngestJob("ws1", "conn1", "proj1", "forge-webhook")
	require.NoError(t, deps.JobStore.CreateJob(ctx, job))
	require.Error(t, processJobWithDeps(ctx, deps, job.ID))
	got, err := deps.JobStore.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, got.Status)
}
