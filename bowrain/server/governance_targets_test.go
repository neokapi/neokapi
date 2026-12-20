package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/bowrain/governlog"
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

	g, err := withTargetLanguages(head, []string{"fr", "nb"})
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
