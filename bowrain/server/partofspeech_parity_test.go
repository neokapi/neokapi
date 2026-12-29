package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/screens"
	"github.com/neokapi/neokapi/host/screens/screentypes"
	"github.com/neokapi/neokapi/terms/ktb"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The server has no parser, so a word rule with a part of speech gives the result of
// `kapi check` on a computer without the plugin: with the grammar rule of the pushed
// settings on, each use reports, and without it each use fails. The rules beside the open
// document have the part of speech in the same projects as the answer of `kapi context`.
func TestFaceParity_ServerAppliesThePartOfSpeechAsTheCheckout(t *testing.T) {
	const (
		grammar  = "  wording:\n    grammar: true\n"
		asVerb   = `use, not leverage as a verb`
		eachUse  = `use, not leverage`
		verb     = "We leverage the data."
		noun     = "This gives us leverage."
		document = "docs/guide.md"
	)
	concepts := []termtypes.Concept{{ID: "use", Terms: []termtypes.Term{
		{Text: "use", Locale: "en", Status: model.TermPreferred},
		{Text: "leverage", Locale: "en", Status: model.TermForbidden, PartOfSpeech: "verb"},
	}}}
	for _, tc := range []struct {
		name, settings string
		targets        []model.LocaleID
		fails          bool
		rule           string
	}{
		{name: "without the grammar rule", fails: true, rule: eachUse},
		{name: "with the grammar rule", settings: grammar, rule: asVerb},
		{name: "with the wording check off", settings: "  wording:\n    off: true\n    grammar: true\n", fails: true, rule: eachUse},
		{name: "with English among the target languages", settings: grammar + "  target_languages: [en-GB]\n", targets: []model.LocaleID{"en-GB"}, rule: eachUse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			devenvtest.DataRoot(t)
			t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
			t.Setenv("KAPI_PLUGINS_DIR", "")

			// The checkout, checked by kapi.
			root := t.TempDir()
			recipe := filepath.Join(root, project.RecipeFileName)
			require.NoError(t, os.WriteFile(recipe, []byte("version: v1\nname: wording\ndefaults:\n  source_language: en\n"+tc.settings+
				"collections:\n  - name: docs\n    content:\n      - path: \"docs/*.md\"\n"), 0o600))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "docs"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(root, document), []byte(verb+"\n\n"+noun+"\n"), 0o600))
			bundle, err := ktb.Marshal(ktb.FromConcepts(concepts))
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Join(root, ".kapi"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(root, ".kapi", "terms.json"), bundle, 0o600))

			a := &host.App{}
			a.ActAs(host.TestPerson)
			a.InitRegistries()
			t.Cleanup(a.Shutdown)
			_, err = a.ImportProjectContext(ctx, recipe, host.ContextImportRequest{})
			require.NoError(t, err)
			cmd := host.NewEnvCommand(ctx, "check")
			host.AddProjectFlag(cmd)
			require.NoError(t, cmd.Flags().Set("project", recipe))
			report, err := a.ComputeCheck(cmd, nil)
			require.NoError(t, err)

			type use struct {
				label string
				fails bool
			}
			var local []use
			for _, d := range report.Findings {
				if d.Check != "terms" {
					continue
				}
				local = append(local, use{fails: d.Fails, label: screens.ReaderLabel(screens.CheckedFinding{
					Check: d.Check, Message: d.Message, Term: d.Metadata["term"], Replacement: d.Metadata["replacement"], OriginalText: d.Location.Snippet,
				})})
			}
			require.Len(t, local, 2, "%+v", report.Findings)
			req := host.ContextPointRequest{Path: document}
			src, done := a.ContextSourcesAt(cmd, req)
			answer, err := host.ResolveContextAt(ctx, src, req)
			done()
			require.NoError(t, err)
			require.Len(t, answer.Rules, 1)

			// The same project on the server, with the settings that a push sends.
			srv, token := newTestServer(t)
			proj := &platstore.Project{
				Name: "wording", DefaultSourceLanguage: "en", TargetLanguages: tc.targets,
				WorkspaceID: "test-ws", Properties: map[string]string{},
			}
			require.NoError(t, srv.ContentStore.CreateProject(ctx, proj))
			loaded, err := project.Load(recipe)
			require.NoError(t, err)
			gov, digest, err := project.EncodeGovernance(loaded)
			require.NoError(t, err)
			require.NoError(t, srv.ContentStore.(platstore.PushApplyStore).ApplyPush(ctx, func(tx platstore.PushApplier) error {
				return tx.(platstore.GovernanceWriter).PutProjectGovernance(ctx, &platstore.ProjectGovernance{
					ProjectID: proj.ID, Stream: "main", Digest: digest, Document: gov,
				})
			}))
			require.NoError(t, srv.ContentStore.StoreItem(ctx, proj.ID, "main", &platstore.Item{
				ProjectID: proj.ID, Name: document, Format: "markdown", ItemType: "file",
			}))
			require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, proj.ID, "main", document,
				[]*model.Block{model.NewBlock("verb", verb), model.NewBlock("noun", noun)}))
			tb, err := srv.wsStores.getTerms(ctx, "test")
			require.NoError(t, err)
			for _, c := range concepts {
				require.NoError(t, tb.AddConcept(ctx, c))
			}

			r := httptest.NewRequest(http.MethodGet, "/api/v1/test/"+proj.ID+"/reader/main?item="+url.QueryEscape(document), nil)
			r.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			srv.GetEcho().ServeHTTP(rec, r)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var read screentypes.ReaderFileDTO
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &read))
			var server []use
			for _, b := range read.Blocks {
				for _, f := range b.Findings {
					server = append(server, use{label: f.Label, fails: f.Fails})
				}
			}
			assert.ElementsMatch(t, local, server)
			for _, u := range server {
				assert.Equal(t, tc.fails, u.fails, u.label)
			}
			assert.Equal(t, report.Verdict == check.VerdictFailed, read.Verdict == string(check.VerdictFailed))

			require.Len(t, read.Rules, 1, "%+v", read.Rules)
			assert.Equal(t, tc.rule, read.Rules[0].Rule)
			assert.Equal(t, tc.rule == asVerb, len(answer.Rules[0].NotAs) > 0, "%+v", answer.Rules[0])
		})
	}
}
