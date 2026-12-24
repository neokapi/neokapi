package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bconn "github.com/neokapi/neokapi/bowrain/connector"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// addForge connects a repository to a project over the API, as the web form
// does: without an id.
func (e *connectorEnv) addForge(t *testing.T, who, repo, project string) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(ConnectorAddRequest{Type: "forge", Config: map[string]string{
		"repo": repo, "token": "tok-" + repo, "project_id": project,
	}})
	require.NoError(t, err)
	return e.rest(t, who, http.MethodPost, "/connectors", string(body))
}

func newForgeEnv(t *testing.T) *connectorEnv {
	t.Helper()
	env := newConnectorEnv(t)
	bconn.RegisterForgeApp(env.srv.ConnectorReg, env.srv.FormatRegistry, nil, nil)
	return env
}

// Two projects that connect repositories of the same name keep a connector
// each.
func TestAddConnector_RepositoriesOfOneNameKeepTheirOwnConnectors(t *testing.T) {
	env := newForgeEnv(t)
	docs := mustCreateProject(t, env.srv, "Docs", env.wsID).ID

	repos := map[string]string{"https://github.com/a/docs.git": env.feeds, "https://github.com/b/docs.git": docs}
	ids := map[string]string{}
	for repo, project := range repos {
		code, answer := env.addForge(t, "owner", repo, project)
		require.Equal(t, http.StatusCreated, code, answer)
		ids[repo] = fmt.Sprint(answer["id"])
	}
	for repo, project := range repos {
		stored, err := env.srv.ConnectorConfigStore.Get(t.Context(), env.wsID, ids[repo])
		require.NoError(t, err)
		assert.Equal(t, repo, stored.Config["repo"])
		assert.Equal(t, project, stored.Config["project_id"])
		assert.Equal(t, "tok-"+repo, stored.Config["token"])
		assert.Equal(t, project, env.srv.Services.Connector.BoundProject(env.wsID, ids[repo]))
		assert.Regexp(t, "^forge-.{8,}$", ids[repo])
		assert.NotContains(t, ids[repo], "docs", "the id is no repository's name")
	}
	assert.Equal(t, "github.com/a/docs", storedConnector(t, env.srv, env.wsID, ids["https://github.com/a/docs.git"]).Name, "one without a name is called by its repository")
}

func storedConnector(t *testing.T, s *Server, wsID, id string) bstore.ConnectorConfig {
	t.Helper()
	cfg, err := s.ConnectorConfigStore.Get(t.Context(), wsID, id)
	require.NoError(t, err)
	return cfg
}

// The answer to an id in use is the same for a person who may not manage
// connectors on that connector's project.
func TestAddConnector_NeverReplacesOne(t *testing.T) {
	env := newConnectorEnv(t)
	before := storedConnector(t, env.srv, env.wsID, "bound")

	const body = `{"type":"counting","config":{"id":"bound"}}`
	code, forOwner := env.rest(t, "owner", http.MethodPost, "/connectors", body)
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, forOwner["error"], "a connector with this id exists already")
	code, forAdmin := env.rest(t, "admin", http.MethodPost, "/connectors", body)
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, forOwner["error"], forAdmin["error"])

	assert.Equal(t, before, storedConnector(t, env.srv, env.wsID, "bound"))
	assert.Equal(t, env.feeds, env.srv.Services.Connector.BoundProject(env.wsID, "bound"))
}

func TestAddConnector_TheSamePlaceTwice(t *testing.T) {
	const wsID = "ws-1"
	for name, tc := range map[string]struct{ first, again, other, says string }{
		"a site": {
			`{"type":"wordpress","config":{"url":"https://blog.example.com/","name":"Blog","password":"old"}}`,
			`{"type":"wordpress","config":{"url":"https://Blog.example.com:443","password":"new"}}`,
			`{"type":"wordpress","config":{"url":"https://blog.example.com/nb","password":"new"}}`,
			`blog.example.com is already connected to this workspace as "Blog". To connect it with other settings, remove that connector first`,
		},
		"a Figma file": {
			`{"type":"figma","config":{"file_key":"abc","token":"old","name":"Design"}}`,
			`{"type":"figma","config":{"file_key":"abc","token":"new"}}`,
			`{"type":"figma","config":{"file_key":"xyz","token":"new"}}`,
			`abc is already connected to this workspace as "Design". To connect it with other settings, remove that connector first`,
		},
		"HubSpot": {
			`{"type":"hubspot","config":{"api_key":"old"}}`,
			`{"type":"hubspot","config":{"api_key":"new"}}`,
			"",
			`HubSpot is already connected to this workspace. To connect it with other settings, remove that connector first`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newConnectorPersistenceServer(t, connectorTestCipher(t))
			c, rec := connCtx(t, http.MethodPost, tc.first, wsID, "")
			require.NoError(t, s.HandleAddConnector(c))
			require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

			c, rec = connCtx(t, http.MethodPost, tc.again, wsID, "")
			require.ErrorIs(t, s.HandleAddConnector(c), errAccessDenied)
			assert.Equal(t, http.StatusConflict, rec.Code)
			assert.Equal(t, tc.says, errorText(t, rec))
			all, err := s.ConnectorConfigStore.ListAll(t.Context())
			require.NoError(t, err)
			require.Len(t, all, 1)
			var secrets []string
			for _, key := range []string{"password", "token", "api_key"} {
				if v, ok := all[0].Config[key]; ok {
					secrets = append(secrets, v)
				}
			}
			assert.Equal(t, []string{"old"}, secrets)

			if tc.other != "" {
				c, rec = connCtx(t, http.MethodPost, tc.other, wsID, "")
				require.NoError(t, s.HandleAddConnector(c))
				assert.Equal(t, http.StatusCreated, rec.Code, "another place is another connector")
			}
			c, rec = connCtx(t, http.MethodPost, tc.again, "ws-2", "")
			require.NoError(t, s.HandleAddConnector(c))
			assert.Equal(t, http.StatusCreated, rec.Code, "another workspace has its own")
		})
	}
}

func errorText(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var answer ErrorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
	return answer.Error
}

// A repository belongs to one connector per project, and to one project where
// the GitHub App feeds it. The project is named to a person who may manage its
// connectors.
func TestAddConnector_ARepositoryOfAnotherProject(t *testing.T) {
	env := newForgeEnv(t)
	docs := mustCreateProject(t, env.srv, "Docs", env.wsID).ID
	const repo = "https://github.com/acme/site.git"
	code, answer := env.addForge(t, "owner", repo, env.feeds)
	require.Equal(t, http.StatusCreated, code, answer)

	code, answer = env.addForge(t, "owner", "https://GitHub.com/Acme/Site", env.feeds)
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, answer["error"], "github.com/acme/site is already connected to this project")
	code, answer = env.addForge(t, "owner", repo, docs)
	assert.Equal(t, http.StatusCreated, code, "a connector with a token has webhooks of its own")
	assert.NotEmpty(t, answer["id"])

	third := mustCreateProject(t, env.srv, "Third", env.wsID).ID
	const says = "github.com/acme/site is connected to %s, and the GitHub App feeds one project from a repository. Remove that connector first, then connect the repository here"
	for who, project := range map[string]string{"owner": `the project "Feeds"`, "admin": "another project of this workspace"} {
		// Both connectors track the repository, so leave the one of Feeds.
		if cfg, err := env.srv.repoConnector(t.Context(), env.wsID, repo, docs); assert.NoError(t, err) && cfg != nil {
			require.NoError(t, env.srv.ConnectorConfigStore.Delete(t.Context(), env.wsID, cfg.ID))
		}
		c, rec := connCtx(t, http.MethodPost, "", env.wsID, "")
		c.SetRequest(c.Request().WithContext(env.memberCtx(t, who)))
		_, err := env.srv.createConnector(c, env.wsID, "forge", map[string]string{"repo": repo, "auth": "app", "project_id": third})
		require.ErrorIs(t, err, errAccessDenied)
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.Equal(t, fmt.Sprintf(says, project), errorText(t, rec), who)
	}
}

// A change cannot move a connector to a place another one has. A connector that
// stays where it is can be changed, with its secret left blank.
func TestUpdateConnector_KeepsToAFreePlace(t *testing.T) {
	env := newForgeEnv(t)
	docs := mustCreateProject(t, env.srv, "Docs", env.wsID).ID
	const site, guide = "https://github.com/acme/site.git", "https://github.com/acme/guide.git"
	add := func(repo, project string) string {
		code, answer := env.addForge(t, "owner", repo, project)
		require.Equal(t, http.StatusCreated, code, answer)
		return answer["id"].(string)
	}
	add(site, env.feeds)
	id := add(guide, docs)
	before := storedConnector(t, env.srv, env.wsID, id)
	put := func(who, id string, config map[string]string) (int, any) {
		body, err := json.Marshal(ConnectorAddRequest{Config: config})
		require.NoError(t, err)
		code, answer := env.rest(t, who, http.MethodPut, "/connectors/"+id, string(body))
		return code, answer["error"]
	}

	code, says := put("owner", id, map[string]string{"repo": site, "project_id": env.feeds})
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "github.com/acme/site is already connected to this project. To connect it with other settings, remove that connector first", says)
	for who, project := range map[string]string{"owner": `the project "Feeds"`, "admin": "another project of this workspace"} {
		c, rec := connCtx(t, http.MethodPut, "", env.wsID, id)
		c.SetRequest(c.Request().WithContext(env.memberCtx(t, who)))
		_, err := env.srv.updateConnector(c, &bstore.ConnectorConfig{ID: id, WorkspaceID: env.wsID, Type: "forge", Config: map[string]string{
			"repo": site, "project_id": docs, "auth": "app",
		}})
		require.ErrorIs(t, err, errAccessDenied)
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.Contains(t, errorText(t, rec), "github.com/acme/site is connected to "+project+",")
	}
	assert.Equal(t, before, storedConnector(t, env.srv, env.wsID, id), "a refused change saves nothing")

	code, says = put("owner", id, map[string]string{"repo": guide, "project_id": docs, "name": "Guide", "token": ""})
	require.Equal(t, http.StatusOK, code, says)
	after := storedConnector(t, env.srv, env.wsID, id)
	assert.Equal(t, "Guide", after.Name)
	assert.Equal(t, "tok-"+guide, after.Config["token"])
	code, says = put("owner", id, map[string]string{"repo": site, "project_id": docs, "token": ""})
	assert.Equal(t, http.StatusOK, code, "one with a token has webhooks of its own: %v", says)
	assert.Equal(t, "github.com/acme/site", storedConnector(t, env.srv, env.wsID, id).Name)

	// Two that share a place since before can each be changed.
	twin := storedConnector(t, env.srv, env.wsID, id)
	twin.ID = "twin"
	_, err := env.srv.ConnectorConfigStore.Create(t.Context(), &twin)
	require.NoError(t, err)
	code, says = put("owner", "twin", map[string]string{"repo": site, "project_id": docs, "name": "Twin"})
	assert.Equal(t, http.StatusOK, code, says)
}

// Running the GitHub setup again keeps the connector, and what the request
// does not name.
func TestBindInstallationRepo_Twice(t *testing.T) {
	s := setupServerWithApp(t)
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), &platstore.Project{
		ID: "proj2", Name: "Handbook", DefaultSourceLanguage: "en", WorkspaceID: "ws1",
	}))
	ingested := make(chan platev.Event, 8)
	s.EventBus.Subscribe(platev.EventPushCompleted, func(ev platev.Event) { ingested <- ev })
	bind := func(body string) (int, map[string]string, string) {
		c, rec := setupCtx(t, http.MethodPost, body)
		if err := s.HandleBindInstallationRepo(c); err != nil {
			require.ErrorIs(t, err, errAccessDenied)
			return rec.Code, nil, errorText(t, rec)
		}
		var out map[string]string
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		select {
		case ev := <-ingested:
			assert.Equal(t, out["project_id"], ev.ProjectID, "each setup imports the repository")
		case <-time.After(5 * time.Second):
			t.Fatal("no import after a setup")
		}
		return rec.Code, out, ""
	}

	code, first, _ := bind(`{"repository": "acme/docs", "project_id": "proj1", "patterns": "docs/**/*.md", "name": "Guides"}`)
	require.Equal(t, http.StatusCreated, code)
	id := first["connector_id"]

	code, again, _ := bind(`{"repository": "acme/docs", "project_id": "proj1", "branch": "next"}`)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, id, again["connector_id"])
	assert.Equal(t, "next", again["branch"])
	cfg := storedConnector(t, s, "ws1", id)
	assert.Equal(t, "Guides", cfg.Name)
	assert.Equal(t, "docs/**/*.md", cfg.Config["patterns"])
	assert.Equal(t, "next", cfg.Config["branch"])

	code, _, says := bind(`{"repository": "acme/docs", "project_id": "proj2"}`)
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, says, `github.com/acme/docs is connected to the project "Site"`)
	assert.Equal(t, cfg, storedConnector(t, s, "ws1", id), "a refused setup changes nothing")

	// A connector without a project does not lead around that.
	_, err := s.ConnectorConfigStore.Create(t.Context(), &bstore.ConnectorConfig{ID: "idle", WorkspaceID: "ws1", Type: "forge", Config: map[string]string{
		"id": "idle", "repo": cfg.Config["repo"],
	}})
	require.NoError(t, err)
	code, _, says = bind(`{"repository": "acme/docs", "project_id": "proj2"}`)
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, says, `is connected to the project "Site"`)
	require.NoError(t, s.ConnectorConfigStore.Delete(t.Context(), "ws1", "idle"))

	// The next setup takes over a connector whose project is gone, or that
	// names none.
	for _, project := range []string{"gone", ""} {
		cfg.Config["project_id"] = project
		_, err := s.ConnectorConfigStore.Upsert(t.Context(), &cfg)
		require.NoError(t, err)
		code, moved, _ := bind(`{"repository": "acme/docs", "project_id": "proj2"}`)
		assert.Equal(t, http.StatusOK, code)
		assert.Equal(t, id, moved["connector_id"])
		assert.Equal(t, "proj2", storedConnector(t, s, "ws1", id).Config["project_id"])
	}
}

// A push reaches the App once, so it goes to the connector that acts as the
// App and not to one with a token, whatever their ids.
func TestForgeConfigByRepo_PrefersTheApp(t *testing.T) {
	s := setupServerWithApp(t)
	for id, auth := range map[string]string{"a": "", "b": "app", "c": ""} {
		_, err := s.ConnectorConfigStore.Create(t.Context(), &bstore.ConnectorConfig{ID: id, WorkspaceID: "ws1", Type: "forge", Config: map[string]string{
			"id": id, "repo": "https://github.com/acme/handbook.git", "auth": auth,
		}})
		require.NoError(t, err)
	}
	cfg, ok := s.forgeConfigByRepo(t.Context(), "Acme/Handbook")
	require.True(t, ok)
	assert.Equal(t, "b", cfg.ID)

	require.NoError(t, s.ConnectorConfigStore.Delete(t.Context(), "ws1", "b"))
	cfg, ok = s.forgeConfigByRepo(t.Context(), "acme/handbook")
	require.True(t, ok)
	assert.Equal(t, "a", cfg.ID)
	_, ok = s.forgeConfigByRepo(t.Context(), "acme/none")
	assert.False(t, ok)
}

// Connectors saved under the same id in two workspaces each get the webhooks
// signed with their own secret.
func TestForgeWebhook_TheSecretDecidesBetweenTwoWorkspaces(t *testing.T) {
	s, stub := newForgeTestServer(t, "conn1", "proj1", "s3cret")
	pushed := make(chan platev.Event, 1)
	s.EventBus.Subscribe(platev.EventPushCompleted, func(ev platev.Event) { pushed <- ev })
	other := &bstore.ConnectorConfig{ID: "conn1", WorkspaceID: "ws0", Type: "forge", Config: map[string]string{
		"id": "conn1", "repo": "https://github.com/other/site.git", "token": "tok", "webhook_secret": "theirs", "project_id": "proj0",
	}}
	_, err := s.ConnectorConfigStore.Upsert(t.Context(), other)
	require.NoError(t, err)

	const body = `{"ref":"refs/heads/main","repository":{"full_name":"acme/site"}}`
	post := func(secret string) int {
		return postForgeWebhook(s, "conn1", body, map[string]string{"X-Hub-Signature-256": githubSign(secret, []byte(body))}).Code
	}
	assert.Equal(t, http.StatusUnauthorized, post("neither"))
	assert.Equal(t, http.StatusAccepted, post("s3cret"))
	select {
	case ev := <-pushed:
		assert.Equal(t, "proj1", ev.ProjectID)
	case <-time.After(5 * time.Second):
		t.Fatal("no import after a webhook")
	}

	other.Config["webhook_secret"] = "s3cret"
	_, err = s.ConnectorConfigStore.Upsert(t.Context(), other)
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, post("s3cret"), "a shared secret decides nothing")
	assert.Equal(t, 1, stub.fetched)
}
