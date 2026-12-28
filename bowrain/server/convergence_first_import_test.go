package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// repoConnector fetches the files a test put in a repository.
type repoConnector struct {
	recordingConnector
	mu    sync.Mutex
	files map[string]string // name → what its two sentences are about
	fail  error
}

func (c *repoConnector) Fetch(context.Context, platconn.FetchOptions) ([]*platconn.ContentItem, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail != nil {
		return nil, c.fail
	}
	var out []*platconn.ContentItem
	for name, word := range c.files {
		blocks := []*model.Block{
			model.NewBlock(name+".0", word+" sentence one"),
			model.NewBlock(name+".1", word+" sentence two"),
		}
		out = append(out, &platconn.ContentItem{Path: name, Format: "json", Blocks: blocks})
	}
	slices.SortFunc(out, func(a, b *platconn.ContentItem) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

func (c *repoConnector) put(name, word string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.files[name] = word
}

// repoHarness is the outage harness with a project whose content comes from a
// repository, on a server that acts on the events of its syncs.
type repoHarness struct {
	*outageHarness
	repo *repoConnector
	p    string
}

func newRepoHarness(t *testing.T, repoURL, policy string) *repoHarness {
	t.Helper()
	h := &repoHarness{outageHarness: newOutageHarness(t), repo: &repoConnector{
		id:    "site",
		files: map[string]string{"a.json": "Alder", "b.json": "Birch", "c.json": "Cedar"},
	}}
	ctx := t.Context()
	reg := platconn.NewRegistry()
	reg.Register("forge", venueconn.CategoryCode, func(map[string]string) (platconn.IntegrationConnector, error) {
		return h.repo, nil
	})
	h.s.Services = &service.Services{Connector: service.NewConnectorService(h.cs, reg)}
	h.s.ConnectorConfigStore = bstore.NewConnectorConfigStore(h.db.DB, connectorTestCipher(t))
	h.s.checkConnectorUse()
	h.s.subscribeConvergeOnPush()

	_, err := h.db.ExecContext(ctx, `INSERT INTO workspaces (id, name, slug) VALUES ('acme', 'acme', 'acme')`)
	require.NoError(t, err)
	proj := &platstore.Project{
		Name: "site", WorkspaceID: "acme", DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages: []model.LocaleID{model.LocaleFrench}, ConvergePolicy: policy,
	}
	require.NoError(t, h.cs.CreateProject(ctx, proj))
	require.NoError(t, EnsureDefaultCollection(ctx, h.cs, proj.ID))
	h.p = proj.ID
	cfg := map[string]string{"id": "site", "project_id": h.p, "repo": repoURL}
	_, err = h.s.Services.Connector.AddConnector("acme", "forge", cfg)
	require.NoError(t, err)
	_, err = h.s.ConnectorConfigStore.Upsert(ctx, &bstore.ConnectorConfig{ID: "site", WorkspaceID: "acme", Type: "forge", Config: cfg})
	require.NoError(t, err)
	return h
}

// sync runs what a commit to the repository starts.
func (h *repoHarness) sync() error {
	h.t.Helper()
	cfg := storedConnector(h.t, h.s, "acme", "site")
	return jobs.ForgeIngest(principal.WithContext(h.t.Context(), principal.SystemOf(h.p)), jobs.ForgeIngestDeps{
		Fetcher: h.s.Services.Connector, Recorder: h.s.ConnectorConfigStore, EventBus: h.s.EventBus, ContentStore: h.cs,
	}, jobs.ForgeIngestParams{
		WorkspaceID: "acme", ConnectorID: "site", ProjectID: h.p, Repo: "acme/site", Branch: "main",
		Source: "forge-webhook", SyncID: id.New(), FirstImport: cfg.ImportedAt.IsZero(),
	})
}

// quiet waits until the server has acted on every event and mark so far:
// another project's push, made after them, has converged, and no run of this
// project is open or due.
func (h *repoHarness) quiet() {
	h.t.Helper()
	p := h.projectIn("quiet-"+id.New(), "other")
	h.s.EventBus.Publish(pushOf(p, "a.json", "b.json"))
	require.Equal(h.t, bstore.ConvergenceRunConverged, h.awaitView(p).State)
	h.awaitSettled(p)
	proj, err := h.cs.GetProject(h.t.Context(), h.p)
	require.NoError(h.t, err)
	require.Eventually(h.t, func() bool {
		if proj.ConvergePolicy != platstore.ConvergePolicyManual { // the marks of a manual project wait
			unread, err := h.runs.HasUnreadWork(context.Background(), h.p, "main")
			if err != nil || unread {
				return false
			}
		}
		return !slices.ContainsFunc(h.runsOf(h.p), func(r *bstore.ConvergenceRun) bool { return r.State == bstore.ConvergenceRunRunning }) &&
			h.leaseOf(h.p, "main") == ""
	}, 30*time.Second, 50*time.Millisecond)
}

// waiting is how many files the project's page and the connector's status show
// as not translated.
func (h *repoHarness) waiting() int {
	h.t.Helper()
	code, body := h.call(http.MethodGet, h.s.HandleGetFirstImport, "")
	require.Equal(h.t, http.StatusOK, code)
	n := int(body["files"].(float64))
	assert.Equal(h.t, n, h.s.filesNotTranslated(h.t.Context(), storedConnector(h.t, h.s, "acme", "site")))
	return n
}

// call sends a request about the project as a person who may do everything.
func (h *repoHarness) call(method string, handler echo.HandlerFunc, body string) (int, map[string]any) {
	h.t.Helper()
	r := httptest.NewRequest(method, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: h.p}})
	c.Set("workspace_id", "acme")
	setCallerPermissions(c, platauth.PermAll)
	require.NoError(h.t, handler(c))
	var out map[string]any
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return rec.Code, out
}

// draftsOf counts the calls to the AI service with a word of the repository's
// files.
func (h *repoHarness) draftsOf(words ...string) int {
	n := 0
	for _, w := range words {
		n += theOutageFake.callsWith(w + " sentence one")
	}
	return n
}

// jobsOf counts the translation jobs of a file.
func (h *repoHarness) jobsOf(item string) int {
	h.t.Helper()
	var n int
	require.NoError(h.t, h.db.QueryRowContext(h.t.Context(),
		`SELECT COUNT(*) FROM translation_jobs WHERE project_id = $1 AND item_name = $2`, h.p, item).Scan(&n))
	return n
}

// The files of a first import wait for a person. A commit that arrives while
// they wait has its own file translated where the project starts runs by itself,
// and only there. Two people who press the button at once start one run, which
// translates each file that is left once.
func TestFirstImport_WaitsForAPerson(t *testing.T) {
	for _, tt := range []struct{ name, repo, policy string }{
		{"github, on each push", "https://github.com/acme/site.git", platstore.ConvergePolicyOnPush},
		{"github, runs started by a person", "https://github.com/acme/site.git", platstore.ConvergePolicyManual},
		{"gitlab, on each push", "https://gitlab.com/acme/site.git", platstore.ConvergePolicyOnPush},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newRepoHarness(t, tt.repo, tt.policy)
			onPush := tt.policy == platstore.ConvergePolicyOnPush
			require.NoError(t, h.sync())
			h.quiet()
			assert.Equal(t, 3, h.waiting())
			assert.Empty(t, h.runsOf(h.p), "the import starts no run")
			assert.Zero(t, h.draftsOf("Alder", "Birch", "Cedar"))

			// A commit that changes nothing, and one that changes b.json.
			require.NoError(t, h.sync())
			h.quiet()
			assert.Equal(t, 3, h.waiting())
			h.repo.put("b.json", "Beech")
			require.NoError(t, h.sync())
			h.quiet()
			assert.Zero(t, h.draftsOf("Alder", "Birch", "Cedar"))
			want := 3
			if onPush {
				want = 2
				assert.Positive(t, h.draftsOf("Beech"))
				assert.Equal(t, 2, h.frenchTargets(h.p, "Beech"))
			} else {
				assert.Zero(t, h.draftsOf("Beech"))
				assert.Empty(t, h.runsOf(h.p))
			}
			assert.Equal(t, want, h.waiting())

			// Two people press "Translate now".
			before := h.runCount(h.p)
			var wg sync.WaitGroup
			codes, runs := make([]int, 2), make([]any, 2)
			for i := range codes {
				wg.Go(func() {
					code, body := h.call(http.MethodPost, h.s.HandleTranslateFirstImport, "")
					codes[i] = code
					if run, ok := body["run"].(map[string]any); ok {
						runs[i] = run["id"]
					}
				})
			}
			wg.Wait()
			slices.Sort(codes)
			assert.Equal(t, []int{http.StatusOK, http.StatusCreated}, codes)
			assert.Equal(t, runs[0], runs[1], "both get the one run")
			run := h.await(runs[0].(string))
			assert.Equal(t, bstore.ConvergenceRunConverged, run.State, run.Error)
			h.awaitSettled(h.p)
			assert.Equal(t, before+1, h.runCount(h.p))
			assert.Zero(t, h.waiting())
			for _, word := range []string{"Alder", "Beech", "Cedar"} {
				assert.Equal(t, 2, h.frenchTargets(h.p, word), word)
			}
			for _, item := range []string{"a.json", "b.json", "c.json"} {
				assert.Equal(t, 1, h.jobsOf(item), "%s is translated once", item)
			}

			// From here on it is an ordinary project.
			h.repo.put("d.json", "Dogwood")
			require.NoError(t, h.sync())
			h.quiet()
			assert.Zero(t, h.waiting())
			if onPush {
				assert.Equal(t, 2, h.frenchTargets(h.p, "Dogwood"))
			}
		})
	}
}

// While a first import waits, a changed term, a changed voice, a new language
// and the pass over the whole stream start nothing for its files. A run that
// leaves them out ends with the reason.
func TestFirstImport_NothingElseStartsIt(t *testing.T) {
	h := newRepoHarness(t, "https://github.com/acme/site.git", platstore.ConvergePolicyOnPush)
	ctx := t.Context()
	require.NoError(t, h.sync())
	h.quiet()

	o := h.s.convergence
	for _, change := range []struct {
		name string
		make func()
	}{
		{"a changed term", func() {
			o.markReach(ctx, []reachedItems{{streamKey: streamKey{h.p, "main"}, items: []string{"a.json", "b.json"}}}, nil)
		}},
		{"a changed voice", func() { o.markWorkspaceStreams(ctx, "acme", "test") }},
		{"a new language", func() { h.s.EventBus.Publish(h.addGerman(h.p, "project")) }},
		{"a run that takes up what a person left", func() {
			_, _, err := o.StartRun(ctx, h.p, "main", "review", nil)
			require.NoError(t, err)
		}},
		{"a run a person started for one language", func() {
			_, _, err := o.startByPerson(ctx, h.p, "main", "manual", []string{"fr"})
			require.NoError(t, err)
		}},
	} {
		change.make()
		h.quiet()
		assert.Zero(t, h.draftsOf("Alder", "Birch", "Cedar"), change.name)
		assert.Equal(t, 3, h.waiting(), change.name)
	}
	latest := h.latestRun(h.p)
	assert.Equal(t, bstore.ConvergenceRunParked, latest.State)
	assert.Equal(t, StallFirstImport, latest.StallReason)
	assert.NotEmpty(t, latest.Error)

	// The request of `kapi up`, also of one in a pipeline, takes them in every
	// language, as "Run now" does.
	code, run := h.call(http.MethodPost, h.s.HandleStartConvergenceRun, `{"trigger":"cli","stream":"main","confirmed":true}`)
	require.Equal(t, http.StatusCreated, code)
	assert.Equal(t, bstore.ConvergenceRunConverged, h.await(run["id"].(string)).State)
	h.awaitSettled(h.p)
	assert.Zero(t, h.waiting())
	assert.Equal(t, 6, h.draftedIn(h.p, model.LocaleGerman))
	assert.Equal(t, 6, h.draftedIn(h.p, model.LocaleFrench))
}

// A repository that was imported before files could wait goes on as before: what
// arrives is translated at once.
func TestFirstImport_ConnectedBefore(t *testing.T) {
	h := newRepoHarness(t, "https://github.com/acme/site.git", platstore.ConvergePolicyOnPush)
	require.NoError(t, h.s.ConnectorConfigStore.SetImported(t.Context(), "acme", "site", time.Now()))
	require.NoError(t, h.sync())
	h.quiet()
	assert.Zero(t, h.waiting())
	for _, word := range []string{"Alder", "Birch", "Cedar"} {
		assert.Equal(t, 2, h.frenchTargets(h.p, word), word)
	}
}

// A person or a tool that fetches the repository first makes the same first
// import, and the next fetch is an ordinary one.
func TestFirstImport_ByAFetch(t *testing.T) {
	h := newRepoHarness(t, "https://github.com/acme/site.git", platstore.ConvergePolicyOnPush)
	fetch := func() {
		_, err := h.s.Services.Connector.Fetch(principal.WithContext(t.Context(), principal.SystemOf(h.p)), "acme", "site", h.p, platconn.FetchOptions{})
		require.NoError(t, err)
		h.quiet()
	}
	fetch()
	assert.Equal(t, 3, h.waiting())
	assert.Empty(t, h.runsOf(h.p))
	h.repo.put("d.json", "Dogwood")
	fetch()
	assert.Equal(t, 3, h.waiting())
	assert.Equal(t, 2, h.frenchTargets(h.p, "Dogwood"))
	assert.Zero(t, h.draftsOf("Alder", "Birch", "Cedar"))
}

// An import that fails before it read a file leaves none waiting, and shows the
// ones it stored once it has failed. The next attempt is still the first import.
func TestFirstImport_ThatFails(t *testing.T) {
	h := newRepoHarness(t, "https://github.com/acme/site.git", platstore.ConvergePolicyOnPush)
	h.repo.fail = errors.New("the repository cannot be read")
	require.Error(t, h.sync())
	assert.Zero(t, h.waiting())
	h.repo.fail = nil
	require.NoError(t, h.sync())
	h.quiet()
	assert.Equal(t, 3, h.waiting())
	assert.Empty(t, h.runsOf(h.p))
}
