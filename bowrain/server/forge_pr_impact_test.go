package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/primpact"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"

	fw "github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakePRGitHub is the GitHub API a pull request report reaches: token
// minting, the pull request's files, file contents, check runs and issue
// comments. Any other request fails the test, which is how the report is
// shown to touch nothing else.
type fakePRGitHub struct {
	t  *testing.T
	mu sync.Mutex

	files    map[int][]forge.PullRequestFile
	contents map[string]string // "path@sha" → body
	links    map[string]string // "path@sha" → the text of a symbolic link
	noBase   bool              // the base branch does not exist

	checksForbidden bool
	checkCreates    []forge.CheckRun
	checkUpdates    map[int64][]forge.CheckRun

	comments      map[int64]string
	commentPR     map[int64]int
	commentApp    map[int64]int64 // the App that wrote a comment; absent for a person
	commentWrites int
	nextID        int64
}

func newFakePRGitHub(t *testing.T) (*fakePRGitHub, *httptest.Server) {
	f := &fakePRGitHub{
		t: t, files: map[int][]forge.PullRequestFile{}, contents: map[string]string{}, links: map[string]string{},
		checkUpdates: map[int64][]forge.CheckRun{}, comments: map[int64]string{}, commentPR: map[int64]int{},
		commentApp: map[int64]int64{}, nextID: 100,
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakePRGitHub) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	if r.Method == http.MethodPost && p == "/app/installations/42/access_tokens" {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_x","expires_at":"2099-01-01T00:00:00Z"}`))
		return
	}
	if r.Method == http.MethodGet && p == "/repos/acme/site/installation" {
		_, _ = w.Write([]byte(`{"id":42}`))
		return
	}
	if r.Header.Get("Authorization") != "Bearer ghs_x" {
		f.t.Errorf("request without the installation token: %s %s", r.Method, p)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	const repo = "/repos/acme/site/"
	if !strings.HasPrefix(p, repo) {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	rest := strings.TrimPrefix(p, repo)
	body, _ := io.ReadAll(r.Body)
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "pulls/") && strings.HasSuffix(rest, "/files"):
		n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rest, "pulls/"), "/files"))
		if r.URL.Query().Get("page") != "1" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_ = json.NewEncoder(w).Encode(f.files[n])
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "git/trees/"):
		ref, dir, sub := strings.Cut(strings.TrimPrefix(rest, "git/trees/"), "!") // "ref!dir" is the id of a folder's tree
		entries, ok := f.folder(ref, dir)
		if !ok || sub && len(entries) == 0 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tree": entries, "truncated": false})
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "git/blobs/"):
		at := strings.TrimPrefix(rest, "git/blobs/")
		c, ok := f.contents[at]
		if !ok {
			c, ok = f.links[at]
		}
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(c))
	case r.Method == http.MethodPost && rest == "check-runs":
		if f.checksForbidden {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"Resource not accessible by integration"}`))
			return
		}
		var run forge.CheckRun
		assert.NoError(f.t, json.Unmarshal(body, &run))
		f.checkCreates = append(f.checkCreates, run)
		f.nextID++
		_, _ = fmt.Fprintf(w, `{"id":%d}`, f.nextID)
	case r.Method == http.MethodPatch && strings.HasPrefix(rest, "check-runs/"):
		id, _ := strconv.ParseInt(strings.TrimPrefix(rest, "check-runs/"), 10, 64)
		var run forge.CheckRun
		assert.NoError(f.t, json.Unmarshal(body, &run))
		f.checkUpdates[id] = append(f.checkUpdates[id], run)
		_, _ = w.Write([]byte(`{}`))
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "issues/") && strings.HasSuffix(rest, "/comments"):
		n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rest, "issues/"), "/comments"))
		out := []map[string]any{{"id": 1, "body": "Looks good to me.", "performed_via_github_app": nil}}
		for id := range f.comments {
			if f.commentPR[id] == n {
				out = append(out, f.commentJSON(id))
			}
		}
		slices.SortFunc(out, func(a, b map[string]any) int { return cmp.Compare(fmt.Sprint(a["id"]), fmt.Sprint(b["id"])) })
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "issues/comments/"):
		id, _ := strconv.ParseInt(strings.TrimPrefix(rest, "issues/comments/"), 10, 64)
		if _, ok := f.comments[id]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(f.commentJSON(id))
	case r.Method == http.MethodPost && strings.HasPrefix(rest, "issues/") && strings.HasSuffix(rest, "/comments"):
		n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rest, "issues/"), "/comments"))
		var req struct{ Body string }
		assert.NoError(f.t, json.Unmarshal(body, &req))
		f.nextID++
		f.comments[f.nextID] = req.Body
		f.commentPR[f.nextID] = n
		f.commentApp[f.nextID] = 1 // written with the App's installation token
		f.commentWrites++
		_, _ = fmt.Fprintf(w, `{"id":%d}`, f.nextID)
	case r.Method == http.MethodPatch && strings.HasPrefix(rest, "issues/comments/"):
		id, _ := strconv.ParseInt(strings.TrimPrefix(rest, "issues/comments/"), 10, 64)
		var req struct{ Body string }
		assert.NoError(f.t, json.Unmarshal(body, &req))
		if _, ok := f.comments[id]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if f.commentApp[id] != 1 {
			f.t.Errorf("edited comment %d, which the App did not write", id)
		}
		f.comments[id] = req.Body
		f.commentWrites++
		_, _ = w.Write([]byte(`{}`))
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

// folder lists a folder at a commit or on a branch as the git trees API does,
// with the mode that marks a link. It reports false for a ref that is unknown.
func (f *fakePRGitHub) folder(ref, dir string) ([]map[string]string, bool) {
	known := ref == "main" && !f.noBase
	entries := map[string]map[string]string{}
	for mode, files := range map[string]map[string]string{"100644": f.contents, "120000": f.links} {
		for key := range files {
			at, of, _ := strings.Cut(key, "@")
			if of != ref {
				continue
			}
			known = known || ref != "main"
			if dir != "" {
				var in bool
				if at, in = strings.CutPrefix(at, dir+"/"); !in {
					continue
				}
			}
			name, _, deeper := strings.Cut(at, "/")
			if deeper {
				entries[name] = map[string]string{"path": name, "mode": "040000", "type": "tree", "sha": ref + "!" + path.Join(dir, name)}
			} else {
				entries[name] = map[string]string{"path": name, "mode": mode, "type": "blob", "sha": key}
			}
		}
	}
	return slices.Collect(maps.Values(entries)), known
}

// commentJSON is a comment as GitHub's API returns it.
func (f *fakePRGitHub) commentJSON(id int64) map[string]any {
	c := map[string]any{"id": id, "body": f.comments[id], "performed_via_github_app": nil}
	if app := f.commentApp[id]; app != 0 {
		c["performed_via_github_app"] = map[string]any{"id": app, "slug": "bowrain"}
	}
	return c
}

// plantComment adds a comment a person wrote on pull request n.
func (f *fakePRGitHub) plantComment(n int, body string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.comments[f.nextID] = body
	f.commentPR[f.nextID] = n
	return f.nextID
}

// snapshot copies what the fake recorded.
func (f *fakePRGitHub) snapshot() (creates []forge.CheckRun, updates map[int64][]forge.CheckRun, comments map[int64]string, writes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	updates = map[int64][]forge.CheckRun{}
	for k, v := range f.checkUpdates {
		updates[k] = append([]forge.CheckRun(nil), v...)
	}
	comments = maps.Clone(f.comments)
	return append([]forge.CheckRun(nil), f.checkCreates...), updates, comments, f.commentWrites
}

func (f *fakePRGitHub) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

const (
	baseEN = `{"save": "Save", "cancel": "Cancel", "old": "Old text"}`
	headEN = `{"save": "Save changes", "cancel": "Cancel", "welcome": "Welcome back"}`
	headER = `{"e1": "Something went wrong"}`
)

type prImpactEnv struct {
	token string
	// repository is what an event says of acme/site beside its name.
	repository string
	s          *Server
	gh         *fakePRGitHub
	cs         *bstore.PostgresStore
}

// newPRImpactEnv is a PostgreSQL-backed server bound to acme/site through the
// GitHub App, with a base stream holding locales/en.json in the "app"
// collection and a generated item built from src/App.tsx, and a content
// memory holding one French answer.
func newPRImpactEnv(t *testing.T, commentMode string) *prImpactEnv {
	t.Helper()
	s, token := newTestServer(t)
	cs, ok := s.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok)
	s.Config.AppPublicURL = "https://app.example"
	s.ConnectorConfigStore = bstore.NewConnectorConfigStore(cs.DB().DB, nil)
	s.prImpact.debounce = 20 * time.Millisecond
	ctx := t.Context()

	gh, ghSrv := newFakePRGitHub(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	app, err := forge.NewGitHubApp("1", string(pemBytes), "app-secret")
	require.NoError(t, err)
	require.NoError(t, app.SetAPIBase(ghSrv.URL))
	app.SetWebHost("github.com")
	s.GitHubApp = app
	_, err = s.ForgeInstallationStore.Claim(ctx, 42, "test-ws")
	require.NoError(t, err)
	// The workspace owner manages the project and linked the GitHub account
	// "maintainer", whose label turns drafting on.
	fa, ok := s.AuthStore.(auth.ForgeAccountStore)
	require.True(t, ok)
	require.NoError(t, fa.LinkForgeAccount(ctx, auth.ForgeAccount{
		UserID: "test-user", Forge: auth.ForgeGitHub, AccountID: githubIDOf("maintainer"), Login: "maintainer",
	}))

	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: "proj1", Name: "Site", DefaultSourceLanguage: "en", WorkspaceID: "test-ws",
		TargetLanguages: []model.LocaleID{"fr", "de"},
	}))
	cfg := map[string]string{
		"repo": "https://github.com/acme/site.git", "branch": "main", "auth": "app", "project_id": "proj1",
	}
	if commentMode != "" {
		cfg[primpact.ConfigKey] = commentMode
	}
	_, err = s.ConnectorConfigStore.Upsert(ctx, &bstore.ConnectorConfig{
		ID: "conn1", WorkspaceID: "test-ws", Type: "forge", Name: "site", Config: cfg,
	})
	require.NoError(t, err)

	coll := &platstore.Collection{ProjectID: "proj1", Name: "app", Kind: platstore.CollectionConnected}
	require.NoError(t, cs.CreateCollection(ctx, coll))
	baseBlocks, err := s.readPRFile(ctx, "locales/en.json", []byte(baseEN))
	require.NoError(t, err)
	_, err = platstore.ReplaceItem(ctx, cs, "proj1", "main", &platstore.Item{
		Name: "locales/en.json", Format: "json", ItemType: "file", CollectionID: coll.ID, Properties: map[string]string{},
	}, baseBlocks, nil)
	require.NoError(t, err)
	gen := model.NewBlock("hello", "Hello from the app")
	_, err = platstore.ReplaceItem(ctx, cs, "proj1", "main", &platstore.Item{
		Name: "src/App.kbf.json", Format: "kbf", ItemType: "file", CollectionID: coll.ID,
		Properties: map[string]string{platstore.ItemPropSourcePath: "src/App.tsx"},
	}, []*model.Block{gen}, nil)
	require.NoError(t, err)

	tm, err := s.wsStores.getMemory(ctx, "test")
	require.NoError(t, err)
	require.NoError(t, tm.Add(ctx, fw.Entry{
		ID: "save", HintSrcLang: "en",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: "Save changes"}}},
			"fr": {{Text: &model.TextRun{Text: "Enregistrer les modifications"}}},
		},
	}))
	return &prImpactEnv{s: s, gh: gh, cs: cs, token: token}
}

// flaggedPR stages pull request n at head: it changes locales/en.json, adds
// locales/errors.json beside it, edits a French file, a generated source and
// a file outside the content.
func (e *prImpactEnv) flaggedPR(n int, head string) {
	e.gh.set(func() {
		e.gh.files[n] = []forge.PullRequestFile{
			{Filename: "locales/en.json", Status: "modified"},
			{Filename: "locales/errors.json", Status: "added"},
			{Filename: "locales/fr.json", Status: "modified"},
			{Filename: "src/App.tsx", Status: "modified"},
			{Filename: "README.txt", Status: "modified"},
		}
		e.gh.contents["locales/en.json@"+head] = headEN
		e.gh.contents["locales/errors.json@"+head] = headER
	})
}

// greenPR stages pull request n at head with a change outside the content.
func (e *prImpactEnv) greenPR(n int, head string) {
	e.gh.set(func() {
		e.gh.files[n] = []forge.PullRequestFile{{Filename: "README.txt", Status: "modified"}}
	})
}

// commentOn opens pull request n from headRepo with an event that says repository
// of acme/site, and returns the comment it gets.
func (e *prImpactEnv) commentOn(t *testing.T, n int, repository, headRepo string) string {
	t.Helper()
	head := fmt.Sprintf("head%04d", n)
	e.flaggedPR(n, head)
	e.repository = repository
	e.deliver(t, "opened", n, head, headRepo)
	e.s.prImpact.wait()
	_, _, comments, _ := e.gh.snapshot()
	for id, body := range comments {
		if e.gh.commentPR[id] == n {
			return body
		}
	}
	require.Fail(t, "no comment")
	return ""
}

func prPayload(action string, n int, head, headRepo string) string {
	return fmt.Sprintf(`{"action":%q,"number":%d,"pull_request":{"html_url":"https://github.com/acme/site/pull/%d",
		"head":{"sha":%q,"repo":{"full_name":%q}},"base":{"ref":"main","sha":"base0000"}},
		"repository":{"full_name":"acme/site"},"installation":{"id":42}}`, action, n, n, head, headRepo)
}

func (e *prImpactEnv) deliver(t *testing.T, action string, n int, head, headRepo string) {
	t.Helper()
	body := prPayload(action, n, head, headRepo)
	if e.repository != "" {
		body = strings.Replace(body, `"repository":{`, `"repository":{`+e.repository+`,`, 1)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/github-app", strings.NewReader(body))
	req.Header.Set("X-GitHub-Event", "pull_request")
	req.Header.Set("X-Hub-Signature-256", githubSign("app-secret", []byte(body)))
	rec := httptest.NewRecorder()
	require.NoError(t, e.s.HandleGitHubAppWebhook(echo.New().NewContext(req, rec)))
	require.Equal(t, http.StatusAccepted, rec.Code, "the webhook never fails on the report's account")
}

func lastUpdate(updates map[int64][]forge.CheckRun, id int64) forge.CheckRun {
	u := updates[id]
	if len(u) == 0 {
		return forge.CheckRun{}
	}
	return u[len(u)-1]
}

func TestPRImpact_OneCheckAndOneCommentWithCounts(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.flaggedPR(7, "head1111")
	e.deliver(t, "opened", 7, "head1111", "acme/site")
	e.s.prImpact.wait()

	creates, updates, comments, _ := e.gh.snapshot()
	require.Len(t, creates, 1, "one check per head")
	assert.Equal(t, "Bowrain", creates[0].Name)
	assert.Equal(t, "head1111", creates[0].HeadSHA)
	assert.Equal(t, "in_progress", creates[0].Status)
	assert.Equal(t, "https://app.example/test/content?project=proj1", creates[0].DetailsURL)

	done := lastUpdate(updates, 101)
	assert.Equal(t, "completed", done.Status)
	assert.Equal(t, "neutral", done.Conclusion, "a report with impact is neutral, never a failure")
	require.NotNil(t, done.Output)
	assert.Equal(t, "3 blocks to translate, 1 block removed, 1 file not read", done.Output.Title)
	// app: "welcome" and errors.json's "e1" are new, "save" changed, "old"
	// removed; 2 + 2 + 3 words to translate.
	assert.Contains(t, done.Output.Summary, "| <code>app</code> | 2 | 1 | 1 | 7 |")
	assert.Contains(t, done.Output.Summary, "| fr | 3 | 1 |", "content memory covers \"Save changes\" in French")
	assert.Contains(t, done.Output.Summary, "| de | 3 | 0 |")
	assert.Contains(t, done.Output.Summary, "<code>src/App.tsx</code>", "a generated source is named as not read here")
	assert.NotContains(t, done.Output.Summary, "fr.json", "a target-language file is not source content")
	assert.NotContains(t, done.Output.Summary, "README", "a file outside the content is not reported")

	require.Len(t, comments, 1, "one comment")
	for _, body := range comments {
		assert.True(t, strings.HasPrefix(body, primpact.Marker))
		assert.Contains(t, body, "| <code>app</code> | 2 | 1 | 1 | 7 |")
		assert.Contains(t, body, "[Open Site in Bowrain](https://app.example/test/content?project=proj1)")
	}
}

// unreadTerms is a terms store that cannot be read.
type unreadTerms struct{ *testTermStore }

func (unreadTerms) Concepts(context.Context) ([]termtypes.Concept, error) {
	return nil, errors.New("the terms cannot be read")
}

// The report lists each text the pull request writes: a changed one opens the
// text the project holds now, and a new one has no link. It names the languages
// content memory has no answer in, and in a private repository the words a term
// rule says not to use. Anybody reads a public one, and it shows none.
func TestPRImpact_ListsTheTextsWithALinkToEach(t *testing.T) {
	e := newPRImpactEnv(t, "")
	ctx := t.Context()
	tb, err := e.s.wsStores.getTerms(ctx, "test")
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{ID: "went-wrong", Terms: []termtypes.Term{
		{Text: "problem", Locale: "en", Status: model.TermPreferred},
		{Text: "Something went", Locale: "en", Status: model.TermForbidden},
	}}))
	held, err := e.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "proj1", Stream: "main", ItemName: "locales/en.json"})
	require.NoError(t, err)
	i := slices.IndexFunc(held, func(b *venue.StoredBlock) bool { return b.Block.SourceText() == "Save" })
	require.GreaterOrEqual(t, i, 0)

	const doc = "https://app.example/test/p/proj1/s/main/at/locales/en.json"
	list := []string{
		"| [<code>Save changes</code>](" + doc + "?block=" + held[i].SourceID + ") | Changed | [<code>locales/en.json</code>](" + doc + ") | de |",
		"| <code>Welcome back</code> | New | [<code>locales/en.json</code>](" + doc + ") | all languages |",
		"| <code>Something went wrong</code> | New | <code>locales/errors.json</code> | all languages |",
	}
	body := e.commentOn(t, 7, `"private":true`, "acme/site")
	for _, row := range list[:2] {
		assert.Contains(t, body, row+"  |\n")
	}
	assert.Contains(t, body, list[2]+" <code>Something went</code> |\n")
	assert.NotContains(t, body, "problem", "the report does not say what the terms prefer")

	body = e.commentOn(t, 8, `"private":false`, "acme/site")
	for _, row := range list {
		assert.Contains(t, body, row+"\n")
	}
	assert.NotContains(t, body, "Words to avoid")

	e = newPRImpactEnv(t, "")
	e.s.wsStores.termsFactory = func() terms.Store { return unreadTerms{&testTermStore{terms.NewInMemoryStore()}} }
	assert.Contains(t, e.commentOn(t, 9, `"private":true`, "acme/site"), "The project's terms could not be read, so no word is marked.")
}

// watchedMemory counts the lookups, each of which starts with the languages the
// content memory holds.
type watchedMemory struct {
	fw.Store
	lookups atomic.Int32
}

func (m *watchedMemory) LocaleStats(ctx context.Context) ([]fw.LocaleFacet, error) {
	m.lookups.Add(1)
	return m.Store.LocaleStats(ctx)
}

// The report on a pull request from a fork in a public repository leaves out what
// content memory covers, and looks nothing up. Every other report says it. A
// repository the event does not call private is a public one.
func TestPRImpact_SaysWhatContentMemoryCovers(t *testing.T) {
	const branch, fork = "acme/site", "someone/site"
	for i, tc := range []struct {
		name, repository, head string
		leftOut                bool
	}{
		{"a branch of a public repository", `"private":false`, branch, false},
		{"a fork of a public repository", `"private":false`, fork, true},
		{"a fork of a private repository", `"private":true`, fork, false},
		{"a fork, and the event does not say", "", fork, true},
		{"a branch, and the event does not say", "", branch, false},
		{"a fork that is gone", `"private":false`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPRImpactEnv(t, "")
			key, err := e.s.wsStores.keyOf(t.Context(), "test-ws")
			require.NoError(t, err)
			held := e.s.wsStores.getOrCreate(key)
			watched := &watchedMemory{Store: held.memory}
			held.memory = watched

			body := e.commentOn(t, 20+i, tc.repository, tc.head)
			_, updates, _, _ := e.gh.snapshot()
			for _, report := range []string{body, lastUpdate(updates, 101).Output.Summary} {
				assert.Contains(t, report, "| <code>app</code> | 2 | 1 | 1 | 7 |")
				assert.Contains(t, report, "<code>Save changes</code>](https://app.example/")
				assert.Contains(t, report, "| <code>Something went wrong</code> | New | <code>locales/errors.json</code> |")
				if tc.leftOut {
					assert.Contains(t, report, "| Language | Blocks to translate |\n| --- | --: |\n| fr | 3 |\n| de | 3 |\n")
					assert.Contains(t, report, "| Text | Change | File |\n")
					assert.NotContains(t, report, "content memory")
					assert.NotContains(t, report, "all languages")
				} else {
					assert.Contains(t, report, "Covered by content memory |\n| --- | --: | --: |\n| fr | 3 | 1 |\n| de | 3 | 0 |\n")
					assert.Contains(t, report, "| Text | Change | File | To translate into |")
				}
			}
			if tc.leftOut {
				assert.Zero(t, watched.lookups.Load())
			} else {
				assert.Positive(t, watched.lookups.Load())
			}
		})
	}
}

func TestPRImpact_SecondPushEditsTheSameComment(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.flaggedPR(7, "head1111")
	e.deliver(t, "opened", 7, "head1111", "acme/site")
	e.s.prImpact.wait()
	_, _, first, _ := e.gh.snapshot()
	require.Len(t, first, 1)

	e.flaggedPR(7, "head2222")
	e.gh.set(func() { e.gh.contents["locales/en.json@head2222"] = `{"save": "Save changes", "cancel": "Cancel"}` })
	e.deliver(t, "synchronize", 7, "head2222", "acme/site")
	e.s.prImpact.wait()

	creates, _, comments, writes := e.gh.snapshot()
	require.Len(t, creates, 2, "a check per head")
	assert.Equal(t, "head2222", creates[1].HeadSHA)
	require.Len(t, comments, 1, "the second push edits the comment rather than adding one")
	for id, body := range comments {
		_, existed := first[id]
		assert.True(t, existed, "the same comment id")
		assert.Contains(t, body, "`head222`")
		assert.Contains(t, body, "| <code>app</code> | 1 | 1 | 1 | 5 |")
		assert.NotContains(t, body, "Welcome back", "a text the pull request no longer writes")
	}
	assert.Equal(t, 2, writes)
}

func TestPRImpact_CommentModes(t *testing.T) {
	t.Run("default mode makes no comment on a green pull request", func(t *testing.T) {
		e := newPRImpactEnv(t, "")
		e.greenPR(3, "green111")
		e.deliver(t, "opened", 3, "green111", "acme/site")
		e.s.prImpact.wait()
		creates, updates, comments, _ := e.gh.snapshot()
		require.Len(t, creates, 1)
		assert.Equal(t, "success", lastUpdate(updates, 101).Conclusion)
		assert.Empty(t, comments)
	})

	t.Run("default mode turns an earlier comment into a one-line note when green", func(t *testing.T) {
		e := newPRImpactEnv(t, "")
		e.flaggedPR(3, "head1111")
		e.deliver(t, "opened", 3, "head1111", "acme/site")
		e.s.prImpact.wait()
		e.greenPR(3, "green111")
		e.deliver(t, "synchronize", 3, "green111", "acme/site")
		e.s.prImpact.wait()
		_, _, comments, _ := e.gh.snapshot()
		require.Len(t, comments, 1)
		for _, body := range comments {
			assert.Equal(t, primpact.GreenComment("green111"), body)
		}
	})

	t.Run("always comments on a green pull request", func(t *testing.T) {
		e := newPRImpactEnv(t, "always")
		e.greenPR(3, "green111")
		e.deliver(t, "opened", 3, "green111", "acme/site")
		e.s.prImpact.wait()
		_, _, comments, _ := e.gh.snapshot()
		require.Len(t, comments, 1)
		for _, body := range comments {
			assert.Contains(t, body, "changes no content of the project")
		}
	})

	t.Run("never leaves the check as the only surface", func(t *testing.T) {
		e := newPRImpactEnv(t, "never")
		e.flaggedPR(3, "head1111")
		e.deliver(t, "opened", 3, "head1111", "acme/site")
		e.s.prImpact.wait()
		creates, _, comments, writes := e.gh.snapshot()
		require.Len(t, creates, 1)
		assert.Empty(t, comments)
		assert.Zero(t, writes)
	})
}

// fire runs every waiting report now, as the end of its debounce delay
// would. A test that must act between a push and its report sets a long
// debounce and calls fire once it has acted.
func (r *prImpactRunner) fire() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.pending {
		if t.Stop() {
			t.Reset(0)
		}
	}
}

func TestPRImpact_ForbiddenChecksFallBackToTheComment(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.gh.set(func() { e.gh.checksForbidden = true })
	e.flaggedPR(9, "head1111")
	e.deliver(t, "opened", 9, "head1111", "acme/site")
	e.s.prImpact.wait()

	creates, updates, comments, _ := e.gh.snapshot()
	assert.Empty(t, creates)
	assert.Empty(t, updates, "no check to complete")
	require.Len(t, comments, 1, "the comment carries the report")
}

func TestPRImpact_ForkIsReadThroughTheAppOnly(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.flaggedPR(11, "fork1111")
	ctx := t.Context()
	itemsBefore, err := e.cs.ListItems(ctx, "proj1", "main")
	require.NoError(t, err)

	e.deliver(t, "opened", 11, "fork1111", "mallory/site")
	e.s.prImpact.wait()

	creates, updates, comments, _ := e.gh.snapshot()
	require.Len(t, creates, 1)
	assert.Contains(t, lastUpdate(updates, 101).Output.Summary, "| <code>app</code> | 2 | 1 | 1 | 7 |",
		"a fork's files are read through the base repository")
	require.Len(t, comments, 1)

	// Nothing was written or queued for the fork's content.
	itemsAfter, err := e.cs.ListItems(ctx, "proj1", "main")
	require.NoError(t, err)
	assert.Len(t, itemsAfter, len(itemsBefore))
	streams, err := e.cs.ListStreams(ctx, "proj1", true)
	require.NoError(t, err)
	for _, st := range streams {
		assert.Equal(t, "main", st.Name, "no stream for the pull request")
	}
	queued, err := e.s.JobStore.ListJobs(ctx, "test-ws", nil, 100)
	require.NoError(t, err)
	assert.Empty(t, queued, "no job, so no AI spend")
}

// The server reads no file of a pull request whose project has redaction rules:
// the check gives the reason, and there is no comment. Rules the pull request
// removes apply until it is merged.
func TestPRImpact_ReadsNothingUnderRedactionRules(t *testing.T) {
	const (
		on  = "defaults: {redaction: {enabled: true, rules: names.yaml}}"
		off = "defaults: {redaction: {enabled: false}}"
	)
	for _, tc := range []struct {
		name     string
		contents map[string]string
		changed  string // a kapi.yaml the pull request changes
		summary  string // of the check, empty for one that reports
	}{
		{name: "rules off", contents: map[string]string{"kapi.yaml@head0001": off}},
		{name: "rules on", contents: map[string]string{"kapi.yaml@head0001": on}, summary: "kapi.yaml has redaction rules"},
		{name: "rules on in a folder", contents: map[string]string{"locales/kapi.yaml@head0001": on}, summary: "locales/kapi.yaml has redaction rules"},
		{name: "a setting that cannot be read", contents: map[string]string{"kapi.yaml@head0001": "defaults: {redaction: secret words}"}, summary: "cannot read the redaction setting in kapi.yaml"},
		{name: "rules the pull request adds", changed: "kapi.yaml", contents: map[string]string{"kapi.yaml@head0001": on, "kapi.yaml@main": off}, summary: "kapi.yaml has redaction rules"},
		{name: "rules the pull request turns off", changed: "kapi.yaml", contents: map[string]string{"kapi.yaml@head0001": off, "kapi.yaml@main": on}, summary: "kapi.yaml has redaction rules"},
		{name: "rules the pull request deletes", changed: "kapi.yaml", contents: map[string]string{"kapi.yaml@main": on}, summary: "kapi.yaml has redaction rules"},
		{name: "rules of the base branch alone, with a kapi.yaml that is not in the list of changed files", contents: map[string]string{"kapi.yaml@head0001": off, "kapi.yaml@main": on}, summary: "kapi.yaml has redaction rules"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPRImpactEnv(t, "always")
			e.flaggedPR(1, "head0001")
			e.gh.set(func() {
				maps.Copy(e.gh.contents, tc.contents)
				if tc.changed != "" {
					e.gh.files[1] = append(e.gh.files[1], forge.PullRequestFile{Filename: tc.changed, Status: "modified"})
				}
			})
			e.deliver(t, "opened", 1, "head0001", "acme/site")
			e.s.prImpact.wait()

			creates, updates, comments, _ := e.gh.snapshot()
			require.Len(t, creates, 1)
			require.Len(t, updates, 1)
			for id := range updates {
				done := lastUpdate(updates, id)
				require.NotNil(t, done.Output)
				if tc.summary == "" {
					assert.NotEqual(t, "Content impact not available", done.Output.Title)
					assert.Len(t, comments, 1)
					return
				}
				assert.Equal(t, "neutral", done.Conclusion)
				assert.Equal(t, "Content impact not available", done.Output.Title)
				assert.Contains(t, strings.ReplaceAll(done.Output.Summary, "\\", ""), tc.summary)
				assert.NotContains(t, done.Output.Summary, "secret words", "nothing of the file is quoted")
				assert.Empty(t, comments)
			}
		})
	}
}

// A file is under the rules of each place it has: the path in the pull request,
// the path it had, and the path a link on the base branch leads to.
func TestPRImpact_ChecksTheRulesOfEveryPlaceOfAFile(t *testing.T) {
	const (
		on    = "defaults: {redaction: {enabled: true, rules: names.yaml}}"
		names = `{"n1": "Ada Lovelace"}`
	)
	for _, tc := range []struct {
		name     string
		file     forge.PullRequestFile
		contents map[string]string
		links    map[string]string
		noBase   bool
		stopped  string // of the check, empty for one that reports
		notRead  string // of the comment
	}{
		{
			name:     "a file moved out of a folder with rules",
			file:     forge.PullRequestFile{Filename: "locales/names.json", Status: "renamed", PreviousFilename: "internal/names.json"},
			contents: map[string]string{"locales/names.json@head0001": names, "internal/kapi.yaml@main": on},
			stopped:  "internal/kapi.yaml has redaction rules",
		},
		{
			name:     "a file moved into a folder that has rules on the base branch",
			file:     forge.PullRequestFile{Filename: "locales/names.json", Status: "renamed", PreviousFilename: "names.json"},
			contents: map[string]string{"locales/names.json@head0001": names, "locales/kapi.yaml@main": on},
			stopped:  "locales/kapi.yaml has redaction rules",
		},
		{
			name:     "a link to a file under rules",
			file:     forge.PullRequestFile{Filename: "locales/names.json", Status: "added"},
			contents: map[string]string{"internal/names.json@head0001": names, "internal/kapi.yaml@head0001": on, "internal/kapi.yaml@main": on},
			links:    map[string]string{"locales/names.json@head0001": "../internal/names.json"},
			notRead:  "<code>locales/names.json</code>: it is a link",
		},
		{
			name:     "a file in place of a link to a file under rules",
			file:     forge.PullRequestFile{Filename: "locales/names.json", Status: "changed"},
			contents: map[string]string{"locales/names.json@head0001": names, "internal/names.json@main": names, "internal/kapi.yaml@main": on},
			links:    map[string]string{"locales/names.json@main": "../internal/names.json"},
			stopped:  "internal/kapi.yaml has redaction rules",
		},
		{
			name:     "a file in place of a link to a folder under rules",
			file:     forge.PullRequestFile{Filename: "locales/names.json", Status: "added"},
			contents: map[string]string{"locales/names.json@head0001": names, "internal/other.json@main": names, "internal/kapi.yaml@main": on},
			links:    map[string]string{"locales@main": "internal"},
			stopped:  "internal/kapi.yaml has redaction rules",
		},
		{
			name:     "a kapi.yaml that is a link",
			file:     forge.PullRequestFile{Filename: "locales/names.json", Status: "added"},
			contents: map[string]string{"locales/names.json@head0001": names, "shared/rules.yaml@head0001": on},
			links:    map[string]string{"kapi.yaml@head0001": "shared/rules.yaml"},
			stopped:  "kapi.yaml has redaction rules",
		},
		{
			name:     "a kapi.yaml that is a link out of the repository",
			file:     forge.PullRequestFile{Filename: "locales/names.json", Status: "added"},
			contents: map[string]string{"locales/names.json@head0001": names},
			links:    map[string]string{"kapi.yaml@head0001": "../kapi.yaml"},
			stopped:  "cannot read the redaction setting in kapi.yaml",
		},
		{
			name:     "a base branch that cannot be found",
			file:     forge.PullRequestFile{Filename: "locales/names.json", Status: "added"},
			contents: map[string]string{"locales/names.json@head0001": names},
			noBase:   true,
			stopped:  "could not read this pull request",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPRImpactEnv(t, "always")
			e.gh.set(func() {
				e.gh.files[1] = []forge.PullRequestFile{tc.file}
				maps.Copy(e.gh.contents, tc.contents)
				maps.Copy(e.gh.links, tc.links)
				e.gh.noBase = tc.noBase
			})
			e.deliver(t, "opened", 1, "head0001", "acme/site")
			e.s.prImpact.wait()

			_, updates, comments, _ := e.gh.snapshot()
			require.Len(t, updates, 1)
			for id := range updates {
				done := lastUpdate(updates, id)
				require.NotNil(t, done.Output)
				assert.NotContains(t, done.Output.Summary, "Ada Lovelace")
				if tc.stopped != "" {
					assert.Equal(t, "Content impact not available", done.Output.Title)
					assert.Contains(t, strings.ReplaceAll(done.Output.Summary, "\\", ""), tc.stopped)
					assert.Empty(t, comments)
					return
				}
				require.Len(t, comments, 1)
				for _, c := range comments {
					assert.Contains(t, c, tc.notRead)
					assert.NotContains(t, c, "Ada Lovelace")
				}
			}
		})
	}
}

// A file that moved and changed a lot is in the list of changed files as a
// removed and an added one. The report checks the rules of every removed file
// before it reads an added one, and reads no added file when it cannot check all.
func TestPRImpact_ChecksRemovedFilesBeforeItReadsAnAddedOne(t *testing.T) {
	const (
		on    = "defaults: {redaction: {enabled: true, rules: names.yaml}}"
		names = `{"n1": "Ada Lovelace"}`
	)
	added := forge.PullRequestFile{Filename: "locales/names.json", Status: "added"}
	edited := forge.PullRequestFile{Filename: "locales/en.json", Status: "modified"}
	removed := func(p string) forge.PullRequestFile { return forge.PullRequestFile{Filename: p, Status: "removed"} }
	removedFrom := func(folders int) []forge.PullRequestFile {
		files := []forge.PullRequestFile{edited, added}
		for i := range folders {
			files = append(files, removed(fmt.Sprintf("old%d/a.json", i)))
		}
		return files
	}
	for _, tc := range []struct {
		name    string
		files   []forge.PullRequestFile
		links   map[string]string
		stopped bool   // by the rules in internal/kapi.yaml
		notRead string // the reason beside the added file, empty when it is read
	}{
		{name: "a removed file under rules", files: []forge.PullRequestFile{added, removed("internal/names.json")}, stopped: true},
		{name: "a removed file under rules that is no content of the connection", files: []forge.PullRequestFile{added, removed("internal/deep/names.txt")}, stopped: true},
		{
			name: "a removed link to a file under rules", files: []forge.PullRequestFile{added, removed("old/names.json")},
			links: map[string]string{"old/names.json@main": "../internal/names.json"}, stopped: true,
		},
		{name: "a removed file without rules", files: []forge.PullRequestFile{added, removed("old/names.json")}},
		{name: "as many folders as the report checks", files: removedFrom(prImpactMaxFolders)},
		{
			name: "more folders than the report checks", files: removedFrom(prImpactMaxFolders + 1),
			notRead: fmt.Sprintf("the pull request removes files from more than %d folders, so no added file is read", prImpactMaxFolders),
		},
		{
			name:    "more files than the report lists",
			files:   append([]forge.PullRequestFile{edited, added}, slices.Repeat([]forge.PullRequestFile{{Filename: "README.txt", Status: "modified"}}, prImpactMaxFiles)...),
			notRead: fmt.Sprintf("the pull request changes more than %d files, so no added file is read", prImpactMaxFiles),
		},
		{name: "a removed file under rules, with no added file", files: []forge.PullRequestFile{edited, removed("internal/names.json")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newPRImpactEnv(t, "always")
			e.gh.set(func() {
				e.gh.files[1] = tc.files
				maps.Copy(e.gh.contents, map[string]string{
					"locales/names.json@head0001": names, "locales/en.json@head0001": headEN,
					"internal/kapi.yaml@main": on, "internal/names.json@main": names, "internal/deep/names.txt@main": "Ada Lovelace",
				})
				maps.Copy(e.gh.links, tc.links)
			})
			e.deliver(t, "opened", 1, "head0001", "acme/site")
			e.s.prImpact.wait()

			_, updates, comments, _ := e.gh.snapshot()
			require.Len(t, updates, 1)
			for id := range updates {
				done := lastUpdate(updates, id)
				require.NotNil(t, done.Output)
				if tc.stopped {
					assert.Equal(t, "Content impact not available", done.Output.Title)
					assert.Contains(t, strings.ReplaceAll(done.Output.Summary, "\\", ""), "internal/kapi.yaml has redaction rules")
					assert.NotContains(t, done.Output.Summary, "Ada Lovelace")
					assert.Empty(t, comments)
					return
				}
			}
			require.Len(t, comments, 1)
			for _, c := range comments {
				if slices.Contains(tc.files, edited) {
					assert.Contains(t, c, "Welcome back", "a file changed in place is read")
				}
				reads := slices.Contains(tc.files, added) && tc.notRead == ""
				assert.Equal(t, reads, strings.Contains(c, "Ada Lovelace"))
				if tc.notRead != "" {
					assert.Contains(t, c, "<code>locales/names.json</code>: "+tc.notRead)
				}
			}
		})
	}
}

func TestPRImpact_RapidPushesReportTheLatestHeadOnly(t *testing.T) {
	e := newPRImpactEnv(t, "")
	// The debounce outlasts the test, so all three pushes arrive while the
	// report waits however slowly they are delivered; fire ends the wait.
	e.s.prImpact.debounce = time.Hour
	for _, h := range []string{"aaaa1111", "bbbb2222", "cccc3333"} {
		e.flaggedPR(5, h)
		e.deliver(t, "synchronize", 5, h, "acme/site")
	}
	e.s.prImpact.fire()
	e.s.prImpact.wait()
	creates, _, comments, _ := e.gh.snapshot()
	require.Len(t, creates, 1, "one report for a burst of pushes")
	assert.Equal(t, "cccc3333", creates[0].HeadSHA)
	assert.Len(t, comments, 1)

	latest, err := e.s.PRImpactHeads.Latest(t.Context(), "acme/site", 5)
	require.NoError(t, err)
	assert.Equal(t, "cccc3333", latest)
}

func TestPRImpact_AnotherInstancesNewerHeadSupersedes(t *testing.T) {
	e := newPRImpactEnv(t, "")
	// The report waits until fire, so the newer head is recorded before it
	// runs however long the steps between take.
	e.s.prImpact.debounce = time.Hour
	e.flaggedPR(5, "old11111")
	e.deliver(t, "synchronize", 5, "old11111", "acme/site")
	// Another server instance received a newer push before this one's report
	// ran: the database row names it.
	require.NoError(t, e.s.PRImpactHeads.Note(context.Background(), "acme/site", 5, "new22222"))
	e.s.prImpact.fire()
	e.s.prImpact.wait()
	creates, _, comments, _ := e.gh.snapshot()
	assert.Empty(t, creates, "a superseded report does not start")
	assert.Empty(t, comments)
}

func TestPRImpact_ClosedForgetsThePullRequest(t *testing.T) {
	e := newPRImpactEnv(t, "")
	e.s.prImpact.debounce = time.Hour
	e.flaggedPR(5, "head1111")
	e.deliver(t, "opened", 5, "head1111", "acme/site")
	e.deliver(t, "closed", 5, "head1111", "acme/site")
	e.s.prImpact.wait()

	creates, _, _, _ := e.gh.snapshot()
	assert.Empty(t, creates, "a closed pull request's waiting report is dropped")
	latest, err := e.s.PRImpactHeads.Latest(t.Context(), "acme/site", 5)
	require.NoError(t, err)
	assert.Empty(t, latest)
}

func TestPRImpact_CommentSettingIsStoredOnTheConnection(t *testing.T) {
	e := newPRImpactEnv(t, "")
	putAs := func(token, body string) int {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/test/connectors/conn1/pull-request-comment", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		e.s.GetEcho().ServeHTTP(rec, req)
		return rec.Code
	}
	put := func(body string) int { return putAs(e.token, body) }

	// The route takes the access rules of the connector update it sits beside.
	viewer := memberToken(t, e.s, "pr-viewer", platauth.RoleViewer)
	assert.Equal(t, http.StatusForbidden, putAs(viewer, `{"mode":"always"}`), "a viewer may not change it")
	assert.Equal(t, http.StatusUnauthorized, putAs("", `{"mode":"always"}`), "nor may an anonymous request")
	assert.Equal(t, http.StatusBadRequest, put(`{"mode":"sometimes"}`))
	require.Equal(t, http.StatusOK, put(`{"mode":"never"}`))
	cfg, err := e.s.ConnectorConfigStore.Get(t.Context(), "test-ws", "conn1")
	require.NoError(t, err)
	assert.Equal(t, "never", cfg.Config[primpact.ConfigKey])
	assert.Equal(t, "proj1", cfg.Config["project_id"], "the rest of the connection is kept")

	// The next report reads the stored setting.
	e.flaggedPR(4, "head1111")
	e.deliver(t, "opened", 4, "head1111", "acme/site")
	e.s.prImpact.wait()
	_, _, comments, _ := e.gh.snapshot()
	assert.Empty(t, comments)
}

func TestPRImpact_ACommentSomeoneElseWroteIsNeverEdited(t *testing.T) {
	e := newPRImpactEnv(t, "")
	spoof := primpact.Marker + "\nA person's comment carrying the report's marker."
	planted := e.gh.plantComment(7, spoof)

	e.flaggedPR(7, "head1111")
	e.deliver(t, "opened", 7, "head1111", "acme/site")
	e.s.prImpact.wait()

	_, _, comments, _ := e.gh.snapshot()
	require.Len(t, comments, 2, "the report gets a comment of its own beside the planted one")
	assert.Equal(t, spoof, comments[planted], "the planted comment is untouched")
	var ours int64
	for id := range comments {
		if id != planted {
			ours = id
		}
	}
	recorded, err := e.s.PRImpactHeads.Comment(t.Context(), "acme/site", 7)
	require.NoError(t, err)
	assert.Equal(t, ours, recorded, "the server records the comment it created")

	// A green push under the default edits only the server's own comment.
	e.greenPR(7, "green111")
	e.deliver(t, "synchronize", 7, "green111", "acme/site")
	e.s.prImpact.wait()
	_, _, comments, _ = e.gh.snapshot()
	assert.Equal(t, spoof, comments[planted])
	assert.Equal(t, primpact.GreenComment("green111"), comments[ours])

	// Closed and reopened, the recorded id is gone; the marker is found
	// among the App's own comments only.
	e.deliver(t, "closed", 7, "green111", "acme/site")
	e.flaggedPR(7, "head3333")
	e.deliver(t, "reopened", 7, "head3333", "acme/site")
	e.s.prImpact.wait()
	_, _, comments, _ = e.gh.snapshot()
	require.Len(t, comments, 2, "the reopened pull request edits the App's comment, not the planted one")
	assert.Equal(t, spoof, comments[planted])
	assert.Contains(t, comments[ours], "`head333`")
}

func TestPRImpact_ConnectorNamingAnotherWorkspacesProjectGetsNoReport(t *testing.T) {
	e := newPRImpactEnv(t, "")
	ctx := t.Context()
	require.NoError(t, e.cs.CreateProject(ctx, &platstore.Project{
		ID: "foreign", Name: "Someone else's", DefaultSourceLanguage: "en", WorkspaceID: "other-ws",
		TargetLanguages: []model.LocaleID{"fr"},
	}))
	// A row written before connector writes were checked, naming a project in
	// another workspace.
	cfg, err := e.s.ConnectorConfigStore.Get(ctx, "test-ws", "conn1")
	require.NoError(t, err)
	cfg.Config["project_id"] = "foreign"
	_, err = e.s.ConnectorConfigStore.Upsert(ctx, &cfg)
	require.NoError(t, err)

	e.flaggedPR(7, "head1111")
	e.deliver(t, "opened", 7, "head1111", "acme/site")
	e.s.prImpact.wait()
	creates, _, comments, _ := e.gh.snapshot()
	assert.Empty(t, creates, "no check")
	assert.Empty(t, comments, "no comment")
}

// connectorCall runs a connector handler as user, an admin of a Team workspace
// holding the workspace-level manage-connectors permission, so the plan gate
// lets the forge type through and the project is what decides.
func (e *prImpactEnv) connectorCall(handler func(*echo.Context) error, method, id, user, body string) int {
	req := httptest.NewRequest(method, "/connectors", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	if id != "" {
		c.SetPathValues(echo.PathValues{{Name: "id", Value: id}})
	}
	c.Set("user_id", user)
	c.Set("workspace_id", "test-ws")
	c.Set("workspace_role", platauth.RoleAdmin)
	setCallerPermissions(c, platauth.PermManageConnectors)
	c.Set("workspace_plan", string(billing.PlanTeam))
	if err := handler(c); err != nil {
		e.s.httpErrorHandler(c, err) // as the router would; a written response is kept
	}
	return rec.Code
}

// projectReadFails is the content store with GetProject failing for some
// ids, as a database that cannot answer would.
type projectReadFails struct {
	platstore.ContentStore
	ids map[string]bool
}

func (f projectReadFails) GetProject(ctx context.Context, id string) (*platstore.Project, error) {
	if f.ids[id] {
		return nil, errors.New("connection reset by peer")
	}
	return f.ContentStore.GetProject(ctx, id)
}

// TestConnectorWritesAuthorizeTheirProjects covers the one rule connector
// create, update and the comment setting share: the stored project, when
// set, is authorized; the requested one is authorized when it differs; a
// project outside the workspace is 404, a store error denies with 5xx, and a
// project-level refusal is 403. conn1 is bound to project A (proj1).
// "ws-admin" is a workspace admin with no project role, so it has the
// admin's rights on every project. "b-not-a" is a workspace admin whose role
// on A is reviewer, so it may manage connectors on B but not on A.
func TestConnectorWritesAuthorizeTheirProjects(t *testing.T) {
	const allowed = 0 // past the project check: anything but 403, 404 or 5xx
	cases := []struct {
		name       string
		call       string // create, update or comment
		user       string
		body       string
		failReadOf string
		want       int
	}{
		{"create in own workspace", "create", "ws-admin", `{"type":"forge","config":{"project_id":"projB"}}`, "", allowed},
		{"create in another workspace", "create", "ws-admin", `{"type":"forge","config":{"project_id":"foreign"}}`, "", http.StatusNotFound},
		{"create for an unknown project", "create", "ws-admin", `{"type":"forge","config":{"project_id":"nope"}}`, "", http.StatusNotFound},
		{"create when the project cannot be read", "create", "ws-admin", `{"type":"forge","config":{"project_id":"projB"}}`, "projB", http.StatusInternalServerError},

		{"update keeping the project", "update", "ws-admin", `{"config":{"project_id":"proj1","branch":"dev"}}`, "", allowed},
		{"update changing the project", "update", "ws-admin", `{"config":{"project_id":"projB"}}`, "", allowed},
		{"update omitting the project", "update", "ws-admin", `{"config":{"branch":"dev"}}`, "", allowed},
		{"update to another workspace", "update", "ws-admin", `{"config":{"project_id":"foreign"}}`, "", http.StatusNotFound},
		{"update when the stored project cannot be read", "update", "ws-admin", `{"config":{"branch":"dev"}}`, "proj1", http.StatusInternalServerError},
		{"update keeping a project that cannot be read", "update", "ws-admin", `{"config":{"project_id":"proj1"}}`, "proj1", http.StatusInternalServerError},
		{"update when the requested project cannot be read", "update", "ws-admin", `{"config":{"project_id":"projB"}}`, "projB", http.StatusInternalServerError},

		{"B-only member creates on B", "create", "b-not-a", `{"type":"forge","config":{"project_id":"projB"}}`, "", allowed},
		{"B-only member creates on A", "create", "b-not-a", `{"type":"forge","config":{"project_id":"proj1"}}`, "", http.StatusForbidden},
		{"B-only member keeps A", "update", "b-not-a", `{"config":{"project_id":"proj1","branch":"dev"}}`, "", http.StatusForbidden},
		{"B-only member omits the project", "update", "b-not-a", `{"config":{"branch":"dev"}}`, "", http.StatusForbidden},
		{"B-only member repoints A to B", "update", "b-not-a", `{"config":{"project_id":"projB"}}`, "", http.StatusForbidden},

		{"comment setting as admin", "comment", "ws-admin", `{"mode":"always"}`, "", http.StatusOK},
		{"comment setting as B-only member", "comment", "b-not-a", `{"mode":"always"}`, "", http.StatusForbidden},
		{"comment setting when the project cannot be read", "comment", "ws-admin", `{"mode":"always"}`, "proj1", http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newPRImpactEnv(t, "")
			ctx := t.Context()
			require.NoError(t, e.s.AuthStore.SeedDefaultRoleTemplates(ctx, "test-ws"))
			require.NoError(t, e.cs.CreateProject(ctx, &platstore.Project{
				ID: "projB", Name: "B", DefaultSourceLanguage: "en", WorkspaceID: "test-ws",
			}))
			require.NoError(t, e.cs.CreateProject(ctx, &platstore.Project{
				ID: "foreign", Name: "Someone else's", DefaultSourceLanguage: "en", WorkspaceID: "other-ws",
			}))
			addInboxUser(t, e.s, "test-ws", "ws-admin", platauth.RoleAdmin)
			addInboxUser(t, e.s, "test-ws", "b-not-a", platauth.RoleAdmin)
			grantProjectRole(t, e.s, "test-ws", "proj1", "b-not-a", "reviewer", nil)
			if tc.failReadOf != "" {
				e.s.ContentStore = projectReadFails{ContentStore: e.s.ContentStore, ids: map[string]bool{tc.failReadOf: true}}
			}

			var code int
			switch tc.call {
			case "create":
				code = e.connectorCall(e.s.HandleAddConnector, http.MethodPost, "", tc.user, tc.body)
			case "update":
				code = e.connectorCall(e.s.HandleUpdateConnector, http.MethodPut, "conn1", tc.user, tc.body)
			case "comment":
				code = e.connectorCall(e.s.HandleSetPRComment, http.MethodPut, "conn1", tc.user, tc.body)
			}

			if tc.want != allowed {
				assert.Equal(t, tc.want, code)
			} else {
				assert.NotContains(t, []int{http.StatusForbidden, http.StatusNotFound}, code)
				assert.Less(t, code, 500)
			}
			if tc.want == allowed || tc.want == http.StatusOK {
				return
			}
			cfg, err := e.s.ConnectorConfigStore.Get(ctx, "test-ws", "conn1")
			require.NoError(t, err)
			assert.Equal(t, "proj1", cfg.Config["project_id"], "a refused write leaves the connection bound to A")
			assert.Equal(t, "main", cfg.Config["branch"])
			assert.Empty(t, cfg.Config[primpact.ConfigKey])
			all, err := e.s.ConnectorConfigStore.List(ctx, "test-ws")
			require.NoError(t, err)
			assert.Len(t, all, 1, "a refused create adds nothing")
		})
	}
}
