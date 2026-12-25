package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/governlog"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
)

// The recipe owns a project's target languages. A push puts the recipe's
// list in force, and turning a language on in the web is a governance write
// over the head: the project drafts the new list at once, the write carries
// no commit, and the pending recipe change brings kapi.yaml in line on the
// next pull. A member who may not manage the project changes nothing, and
// the last target language stays on.
func TestSetProjectLanguageWritesGovernance(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	env.s.RecipeChangeStore = env.cs
	f := env.fixture(t)
	ctx := t.Context()

	status, first := env.commitGovernance(t, pAdmin, f, f.A, f.KeyA, projector.Governance{
		Document: governanceDoc(t, 12, "house"),
		Settings: map[string]string{venue.SettingTargetLanguages: "fr"},
	})
	require.Equal(t, http.StatusAccepted, status)
	targets := func() []model.LocaleID {
		t.Helper()
		p, err := env.s.ContentStore.GetProject(ctx, f.A)
		require.NoError(t, err)
		return p.TargetLanguages
	}
	require.Equal(t, []model.LocaleID{"fr"}, targets(), "the push puts the recipe's list in force")

	toggle := func(p principalKind, body string) (int, reviewLanguagesResponse) {
		t.Helper()
		status, raw := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/review/languages/project", json.RawMessage(body))
		var out reviewLanguagesResponse
		if status == http.StatusOK {
			require.NoError(t, json.Unmarshal(raw, &out), string(raw))
		}
		return status, out
	}

	status, _ = toggle(pTranslator, `{"locale":"nb","enabled":true}`)
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, []model.LocaleID{"fr"}, targets())

	status, got := toggle(pAdmin, `{"locale":"nb","enabled":true}`)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, []string{"fr", "nb"}, got.Project, "the project drafts the new list at once")
	assert.Equal(t, []string{"fr", "nb"}, got.PendingProject, "kapi.yaml follows on the next pull")
	assert.Equal(t, []model.LocaleID{"fr", "nb"}, targets())

	objects, ok := env.s.contextObjects()
	require.True(t, ok)
	head, err := governlog.Head(ctx, objects, f.A, f.KeyA)
	require.NoError(t, err)
	require.NotNil(t, head)
	assert.Equal(t, first, head.Base, "the write goes over the head")
	assert.Empty(t, head.Commit, "a write made on the server names no commit")
	assert.Equal(t, "fr,nb", head.Settings[venue.SettingTargetLanguages])
	doc, err := project.DecodeGovernance(head.Document)
	require.NoError(t, err)
	assert.Equal(t, []model.LocaleID{"fr", "nb"}, doc.Defaults.TargetLanguages)

	status, _ = toggle(pAdmin, `{"locale":"fr","enabled":false}`)
	require.Equal(t, http.StatusOK, status)
	status, _ = toggle(pAdmin, `{"locale":"nb","enabled":false}`)
	assert.Equal(t, http.StatusBadRequest, status, "the last target language stays on")
	assert.Equal(t, []model.LocaleID{"nb"}, targets())
}

// The governance a target-language change writes is the governance of the
// recipe the pending change produces, byte for byte, so a checkout that pulls
// the change agrees with the head.
func TestWithTargetLanguagesIsTheRecipesGovernance(t *testing.T) {
	recipe := func(targets string) project.KapiProject {
		var p project.KapiProject
		require.NoError(t, yaml.Unmarshal([]byte(strings.Replace(governedPushRecipe, "target_languages: [fr]", "target_languages: "+targets, 1)), &p))
		require.NoError(t, p.Validate())
		return p
	}
	before := recipe("[fr]")
	doc, _, err := project.EncodeGovernance(&before)
	require.NoError(t, err)
	head := &projector.GovernanceHead{
		ID: "h1", Document: doc, Settings: map[string]string{venue.SettingConvergePolicy: "manual", venue.SettingTargetLanguages: "fr"},
	}

	g, err := withRecipeOwned(head, recipeOwnedChange{Targets: []string{"fr", "nb"}})
	require.NoError(t, err)
	after := recipe("[fr, nb]")
	want, _, err := project.EncodeGovernance(&after)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(g.Document))
	assert.Equal(t, project.GovernanceDigest(want), project.GovernanceDigest(g.Document))
	assert.Equal(t, map[string]string{venue.SettingConvergePolicy: "manual", venue.SettingTargetLanguages: "fr,nb"}, g.Settings)
	assert.Equal(t, "h1", g.Base)
	assert.Equal(t, "fr", head.Settings[venue.SettingTargetLanguages], "the head is left as it was")
}

// The project settings route changes recipe-owned settings the way the
// language toggle does. On a project whose recipe a push has put in force,
// target languages and the converge policy become a governance write over the
// head and pending recipe changes. On a project with no head the route writes
// the project's own values, as before. Codes are canonicalized either way. The
// route answers the policy in force and who holds it, on a change and a read.
func TestUpdateProjectWritesRecipeOwnedSettingsAsGovernance(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	env.s.RecipeChangeStore = env.cs
	f := env.fixture(t)
	ctx := t.Context()

	status, first := env.commitGovernance(t, pAdmin, f, f.A, f.KeyA, projector.Governance{
		Document: governanceDoc(t, 12, "house"),
		Settings: map[string]string{venue.SettingTargetLanguages: "fr", venue.SettingConvergePolicy: "on-push"},
	})
	require.Equal(t, http.StatusAccepted, status)

	put := func(projectID, body string) (int, string) {
		t.Helper()
		status, raw := env.send(t, pAdmin, f, http.MethodPut, "/api/v1/test/"+projectID, json.RawMessage(body))
		return status, string(raw)
	}
	project := func(id string) (targets []model.LocaleID, converge string) {
		t.Helper()
		p, err := env.s.ContentStore.GetProject(ctx, id)
		require.NoError(t, err)
		return p.TargetLanguages, p.ConvergePolicy
	}
	pending := func(id string) map[string]string {
		t.Helper()
		changes, err := env.cs.PendingRecipeChanges(ctx, id)
		require.NoError(t, err)
		out := map[string]string{}
		for _, ch := range changes {
			out[ch.Path] = string(ch.Value)
		}
		return out
	}
	// held is the policy an answer names, and who holds it.
	held := func(body string) [2]string {
		t.Helper()
		var info ProjectInfoResponse
		require.NoError(t, json.Unmarshal([]byte(body), &info), body)
		return [2]string{info.ConvergePolicy, info.SettingsOwner}
	}
	read := func(projectID, query string) string {
		t.Helper()
		status, raw := env.send(t, pAdmin, f, http.MethodGet, "/api/v1/test/"+projectID+query, nil)
		require.Equal(t, http.StatusOK, status, string(raw))
		return string(raw)
	}
	assert.Equal(t, [2]string{"on-push", "recipe"}, held(read(f.A, "")))
	assert.Equal(t, [2]string{"on-push", "workspace"}, held(read(f.B, "")))

	status, body := put(f.A, `{"target_languages":["fr","NB_no","fr"],"converge_policy":"manual"}`)
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, [2]string{"manual", "recipe"}, held(body))
	assert.Equal(t, [2]string{"manual", "recipe"}, held(read(f.A, "?view=summary")))
	targets, converge := project(f.A)
	assert.Equal(t, []model.LocaleID{"fr", "nb-NO"}, targets, "the project runs by the new list at once")
	assert.Equal(t, "manual", converge)

	objects, ok := env.s.contextObjects()
	require.True(t, ok)
	head, err := governlog.Head(ctx, objects, f.A, f.KeyA)
	require.NoError(t, err)
	require.NotNil(t, head)
	assert.Equal(t, first, head.Base, "the write goes over the head")
	assert.Equal(t, "fr,nb-NO", head.Settings[venue.SettingTargetLanguages])
	assert.Equal(t, "manual", head.Settings[venue.SettingConvergePolicy])
	assert.Equal(t, map[string]string{
		recipePathTargetLanguages: `["fr","nb-NO"]`,
		recipePathConverge:        `"manual"`,
	}, pending(f.A), "kapi.yaml follows on the next pull")

	status, _ = put(f.A, `{"target_languages":[]}`)
	assert.Equal(t, http.StatusBadRequest, status, "a governed project keeps a target language")
	status, _ = put(f.A, `{"target_languages":["en"]}`)
	assert.Equal(t, http.StatusBadRequest, status, "the source language is not a target")
	status, _ = put(f.A, `{"target_languages":["engish"]}`)
	assert.Equal(t, http.StatusBadRequest, status)
	targets, _ = project(f.A)
	assert.Equal(t, []model.LocaleID{"fr", "nb-NO"}, targets, "a refused change writes nothing")

	status, body = put(f.B, `{"target_languages":["DE"],"converge_policy":"manual"}`)
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, [2]string{"manual", "workspace"}, held(body))
	targets, converge = project(f.B)
	assert.Equal(t, []model.LocaleID{"de"}, targets, "a project with no head keeps its own list")
	assert.Equal(t, "manual", converge)
	assert.Empty(t, pending(f.B))
	headB, err := governlog.Head(ctx, objects, f.B, f.KeyB)
	require.NoError(t, err)
	assert.Nil(t, headB)
}

// A change made on the web waits for a pull with the languages the project had
// before, and it stops waiting once a push has written other languages: a pull
// that took it then would undo what that push decided.
func TestTargetLanguagesWaitForAPullUntilAPushSetsThem(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	env.s.RecipeChangeStore = env.cs
	f := env.fixture(t)
	ctx := t.Context()
	push := func(targets, base string) string {
		t.Helper()
		status, id := env.commitGovernance(t, pAdmin, f, f.A, f.KeyA, projector.Governance{
			Document: governanceDoc(t, 12, "house"), Base: base,
			Settings: map[string]string{venue.SettingTargetLanguages: targets},
		})
		require.Equal(t, http.StatusAccepted, status)
		return id
	}
	as := principal.WithContext(ctx, principal.Principal{
		Kind: principal.Person, UserID: matrixAdmin, WorkspaceID: "test-ws", ProjectID: f.A,
		Project: platauth.PermAll, Workspace: platauth.PermAll,
	})
	onWeb := func(targets ...string) {
		t.Helper()
		proj, err := env.s.ContentStore.GetProject(ctx, f.A)
		require.NoError(t, err)
		governed, err := env.s.mcpSetTargetLanguages(as, proj, targets)
		require.NoError(t, err)
		require.True(t, governed)
	}
	head := func() string {
		t.Helper()
		objects, ok := env.s.contextObjects()
		require.True(t, ok)
		h, err := governlog.Head(ctx, objects, f.A, f.KeyA)
		require.NoError(t, err)
		return h.ID
	}

	push("de", "")
	onWeb("de", "fr")
	onWeb("de", "fr", "nb")
	waiting, err := env.s.pendingRecipeChanges(ctx, f.A)
	require.NoError(t, err)
	require.Len(t, waiting, 1)
	assert.JSONEq(t, `["de","fr","nb"]`, string(waiting[0].Value))
	assert.JSONEq(t, `["de"]`, string(waiting[0].Was), "what the working tree still has")

	push("de,es", head())
	waiting, err = env.s.pendingRecipeChanges(ctx, f.A)
	require.NoError(t, err)
	assert.Empty(t, waiting, "the push decided the languages after the change")

	onWeb("es")
	waiting, err = env.s.pendingRecipeChanges(ctx, f.A)
	require.NoError(t, err)
	require.Len(t, waiting, 1)
	assert.JSONEq(t, `["de","es"]`, string(waiting[0].Was), "the next change starts from what the push set")
}

// The MCP update_project tool changes target languages through the same
// path, as the principal the call carries.
func TestMCPSetTargetLanguagesWritesGovernance(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	env.s.RecipeChangeStore = env.cs
	f := env.fixture(t)
	ctx := t.Context()

	status, _ := env.commitGovernance(t, pAdmin, f, f.A, f.KeyA, projector.Governance{
		Document: governanceDoc(t, 12, "house"),
		Settings: map[string]string{venue.SettingTargetLanguages: "fr"},
	})
	require.Equal(t, http.StatusAccepted, status)

	as := principal.WithContext(ctx, principal.Principal{
		Kind: principal.Person, UserID: matrixAdmin, WorkspaceID: "test-ws", ProjectID: f.A,
		Project: platauth.PermAll, Workspace: platauth.PermAll,
	})
	for _, id := range []string{f.A, f.B} {
		proj, err := env.s.ContentStore.GetProject(ctx, id)
		require.NoError(t, err)
		governed, err := env.s.mcpSetTargetLanguages(as, proj, []string{"fr", "nb"})
		require.NoError(t, err)
		assert.Equal(t, id == f.A, governed, "only the project with a head is governed")
	}

	p, err := env.s.ContentStore.GetProject(ctx, f.A)
	require.NoError(t, err)
	assert.Equal(t, []model.LocaleID{"fr", "nb"}, p.TargetLanguages)
	changes, err := env.cs.PendingRecipeChanges(ctx, f.A)
	require.NoError(t, err)
	require.Len(t, changes, 1)
	assert.Equal(t, recipePathTargetLanguages, changes[0].Path)
}

// Only a member who may manage the project changes a setting the recipe
// owns. A tool is refused on every surface, a member without the right is
// refused by the route, and a write admission keeps only as a suggestion
// changes nothing in force. None of them files a recipe change or moves the
// head.
func TestRecipeOwnedSettingsRefuseToolsAndSuggestions(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	env.s.RecipeChangeStore = env.cs
	f := env.fixture(t)
	ctx := t.Context()

	status, first := env.commitGovernance(t, pAdmin, f, f.A, f.KeyA, projector.Governance{
		Document: governanceDoc(t, 12, "house"),
		Settings: map[string]string{venue.SettingTargetLanguages: "fr", venue.SettingConvergePolicy: "on-push"},
	})
	require.Equal(t, http.StatusAccepted, status)
	objects, ok := env.s.contextObjects()
	require.True(t, ok)

	unchanged := func(t *testing.T) {
		t.Helper()
		p, err := env.s.ContentStore.GetProject(ctx, f.A)
		require.NoError(t, err)
		assert.Equal(t, []model.LocaleID{"fr"}, p.TargetLanguages)
		assert.Equal(t, "on-push", p.ConvergePolicy)
		changes, err := env.cs.PendingRecipeChanges(ctx, f.A)
		require.NoError(t, err)
		assert.Empty(t, changes, "no recipe change is filed")
		head, err := governlog.Head(ctx, objects, f.A, f.KeyA)
		require.NoError(t, err)
		require.NotNil(t, head)
		assert.Equal(t, first, head.ID, "the head stays where the push left it")
	}
	code := func(raw []byte) string {
		var out ErrorResponse
		_ = json.Unmarshal(raw, &out)
		return out.Code
	}

	t.Run("a tool on the settings route", func(t *testing.T) {
		for _, method := range []string{http.MethodPut, http.MethodPatch} {
			status, raw := env.send(t, pTool, f, method, "/api/v1/test/"+f.A, json.RawMessage(`{"target_languages":["fr","nb"],"converge_policy":"manual"}`))
			assert.Equal(t, http.StatusForbidden, status, string(raw))
			assert.Equal(t, toolTokenRefusedCode, code(raw))
		}
		unchanged(t)
		status, raw := env.send(t, pTool, f, http.MethodPut, "/api/v1/test/"+f.A, json.RawMessage(`{"name":"Renamed by a tool"}`))
		assert.Equal(t, http.StatusOK, status, "a tool still edits settings the recipe does not own: %s", raw)
	})

	t.Run("a tool on the language toggle", func(t *testing.T) {
		status, raw := env.send(t, pTool, f, http.MethodPost, "/api/v1/test/"+f.A+"/review/languages/project", json.RawMessage(`{"locale":"nb","enabled":true}`))
		assert.Equal(t, http.StatusForbidden, status, string(raw))
		assert.Equal(t, toolTokenRefusedCode, code(raw))
		unchanged(t)
	})

	t.Run("a tool through MCP update_project", func(t *testing.T) {
		as := principal.WithContext(ctx, principal.Principal{
			Kind: principal.Tool, UserID: matrixOwner, Tool: env.toolName, WorkspaceID: "test-ws", ProjectID: f.A,
			Project: platauth.PermAll, Workspace: platauth.PermAll,
		})
		proj, err := env.s.ContentStore.GetProject(ctx, f.A)
		require.NoError(t, err)
		governed, err := env.s.mcpSetTargetLanguages(as, proj, []string{"fr", "nb"})
		require.ErrorContains(t, err, toolTokenRefusedCode)
		assert.False(t, governed)
		unchanged(t)
	})

	t.Run("a member who may not manage the project", func(t *testing.T) {
		status, _ := env.send(t, pTranslator, f, http.MethodPut, "/api/v1/test/"+f.A, json.RawMessage(`{"target_languages":["fr","nb"]}`))
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = env.send(t, pTranslator, f, http.MethodPost, "/api/v1/test/"+f.A+"/review/languages/project", json.RawMessage(`{"locale":"nb","enabled":true}`))
		assert.Equal(t, http.StatusForbidden, status)
		unchanged(t)
	})

	t.Run("a write admission keeps as a suggestion", func(t *testing.T) {
		proj, err := env.s.ContentStore.GetProject(ctx, f.A)
		require.NoError(t, err)
		member := LedgerMember{UserID: matrixTranslator, Permissions: permTranslator}
		_, governed, err := env.s.editRecipeOwned(ctx, proj, member, matrixTranslator, "web", matrixTranslator, []string{"fr", "nb"}, nil)
		require.ErrorIs(t, err, errRecipeOwnedSuggested)
		assert.False(t, governed)
		unchanged(t)
	})
}

// A property the recipe owns is refused on a project whose recipe is in
// force, since the next push would write the recipe's value over it. A
// project with no head keeps taking it from the settings route.
func TestUpdateProjectRefusesRecipeOwnedPropertiesUnderGovernance(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	env.s.RecipeChangeStore = env.cs
	f := env.fixture(t)
	ctx := t.Context()

	status, _ := env.commitGovernance(t, pAdmin, f, f.A, f.KeyA, projector.Governance{
		Document: governanceDoc(t, 12, "house"),
		Settings: map[string]string{venue.SettingTargetLanguages: "fr", venue.SettingTranslateAfter: "written"},
	})
	require.Equal(t, http.StatusAccepted, status)

	property := func(id, key string) string {
		t.Helper()
		p, err := env.s.ContentStore.GetProject(ctx, id)
		require.NoError(t, err)
		return p.Properties[key]
	}
	before := property(f.A, platstore.TranslateAfterProperty)

	for _, body := range []string{
		`{"properties":{"translate_after":"none"}}`,
		`{"properties":{"frozen_languages":"de"}}`,
		`{"properties":{"term_rules":"[]"}}`,
		`{"name":"Renamed","properties":{"translate_after":"none"}}`,
	} {
		status, raw := env.send(t, pAdmin, f, http.MethodPut, "/api/v1/test/"+f.A, json.RawMessage(body))
		assert.Equal(t, http.StatusConflict, status, body)
		var out ErrorResponse
		require.NoError(t, json.Unmarshal(raw, &out))
		assert.Equal(t, recipeOwnedPropertyCode, out.Code)
		assert.Contains(t, out.Error, "kapi.yaml")
	}
	assert.Equal(t, before, property(f.A, platstore.TranslateAfterProperty), "a refused change writes nothing")
	assert.Empty(t, property(f.A, platstore.FrozenLanguagesProperty))
	p, err := env.s.ContentStore.GetProject(ctx, f.A)
	require.NoError(t, err)
	assert.NotEqual(t, "Renamed", p.Name, "the request is refused whole")

	status, raw := env.send(t, pAdmin, f, http.MethodPut, "/api/v1/test/"+f.A, json.RawMessage(`{"properties":{"team_note":"kept"}}`))
	require.Equal(t, http.StatusOK, status, "a property the recipe does not own passes: %s", raw)
	assert.Equal(t, "kept", property(f.A, "team_note"))

	status, raw = env.send(t, pAdmin, f, http.MethodPut, "/api/v1/test/"+f.B, json.RawMessage(`{"properties":{"translate_after":"none"}}`))
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.Equal(t, "none", property(f.B, platstore.TranslateAfterProperty), "a project with no head takes it")
}
