package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/id"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/host/screens/screentypes"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// GET /:ws/permissions says that a member's change to a voice is a suggestion
// where the change they send is one. A voice is the whole workspace's, so a
// limit to one brand in any project makes it one.
func TestVoicePermission_SaysWhatAWriteMeets(t *testing.T) {
	tests := map[string]struct {
		who        principalKind
		inA, inB   platauth.CoordinateFilter
		status     int
		suggestion bool
	}{
		"the owner":                               {who: pOwner, status: http.StatusCreated},
		"a member who manages voices everywhere":  {who: pAdmin, status: http.StatusCreated},
		"a member limited to one brand":           {who: pAdmin, inA: acmeRegion, inB: acmeRegion, status: http.StatusAccepted, suggestion: true},
		"a member limited to it in one project":   {who: pAdmin, inB: acmeRegion, status: http.StatusAccepted, suggestion: true},
		"a member who manages no voice":           {who: pTranslator, status: http.StatusAccepted, suggestion: true},
		"a tool with a token of the owner":        {who: pTool, status: http.StatusAccepted, suggestion: true},
		"a token that allows no change to voices": {who: pNarrowed, status: http.StatusAccepted, suggestion: true},
		"a viewer": {who: pViewer, status: http.StatusForbidden},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			env, f := writerEnv(t)
			env.manages(t, matrixAdmin, f.A, tt.inA)
			env.manages(t, matrixAdmin, f.B, tt.inB)

			var may WorkspacePermissionsResponse
			env.ask(t, tt.who, f, http.MethodGet, "/permissions", nil, &may)
			assert.Equal(t, tt.suggestion, may.SuggestsVoices)

			status, raw := env.send(t, tt.who, f, http.MethodPost, "/api/v1/test/voice-profiles", json.RawMessage(`{"name":"House","description":"Plain."}`))
			require.Equal(t, tt.status, status, string(raw))
		})
	}
}

// A member limited to one brand in another project of the workspace answers a
// suggested voice with a suggestion, from the list of them and from the questions
// about the context.
func TestVoiceSuggestions_AnAnswerLandsInTheWholeWorkspace(t *testing.T) {
	for _, way := range []string{"suggestions", "questions"} {
		for _, answer := range []string{ruleAnswerKeep, ruleAnswerDrop} {
			t.Run(way+"/"+answer, func(t *testing.T) {
				env, f := writerEnv(t)
				env.manages(t, matrixAdmin, f.A, nil)
				env.manages(t, matrixAdmin, f.B, acmeRegion)
				env.ask(t, pTranslator, f, http.MethodPost, "/voice-profiles", json.RawMessage(`{"name":"House","description":"Plain."}`), nil)

				question := func() *screentypes.RuleDecisionDTO {
					t.Helper()
					var asked screentypes.RulesDecideViewDTO
					env.ask(t, pOwner, f, http.MethodGet, "/"+f.A+"/rules/main/decide", nil, &asked)
					for _, d := range asked.Decisions {
						if d.Voice != nil {
							return &d
						}
					}
					return nil
				}
				asked := question()
				require.NotNil(t, asked)
				path := "/api/v1/test/" + f.A + "/rules/main/decide"
				var body any = ruleDecideRequest{ID: asked.ID, Answer: answer, Revision: asked.Voice.Revision}
				if way == "suggestions" {
					var listed VoiceSuggestionsResponse
					env.ask(t, pOwner, f, http.MethodGet, "/"+f.A+"/voice/suggestions", nil, &listed)
					require.Len(t, listed.Suggestions, 1)
					path = "/api/v1/test/" + f.A + "/voice/suggestions/" + listed.Suggestions[0].ID + "/" + answer
					body = voiceKeepRequest{Revision: asked.Voice.Revision}
				}

				status, raw := env.send(t, pAdmin, f, http.MethodPost, path, body)
				require.Less(t, status, 300, string(raw))
				require.NotNil(t, question(), "it waits for somebody who manages voices everywhere")

				status, raw = env.send(t, pOwner, f, http.MethodPost, path, body)
				require.Less(t, status, 300, string(raw))
				assert.Nil(t, question())
			})
		}
	}
}

// approvedScan is a finished context scan of the workspace, and the path that
// approves it.
func (env *matrixEnv) approvedScan(t *testing.T) string {
	t.Helper()
	wireContextScan(t, env.s)
	job := &jobs.ContextScanJob{ID: id.New(), WorkspaceID: "test-ws", WorkspaceSlug: "test", Status: jobs.ContextScanStatusCompleted, Request: json.RawMessage(`{"paste_text":"We write plainly."}`)}
	require.NoError(t, env.s.ContextScanStore.CreateContextScanJob(t.Context(), job))
	require.NoError(t, env.s.ContextScanStore.UpdateContextScanJobStatus(t.Context(), job.ID, jobs.ContextScanStatusCompleted, ""))
	return "/api/v1/test/context-scans/" + job.ID + "/approve"
}

// An approved scan writes a voice and terms, which are the whole workspace's. A
// member limited to one brand suggests both, and the answer says so.
func TestContextScanApprove_AMemberWithALimitSuggests(t *testing.T) {
	for name, tt := range map[string]struct {
		inA, inB  platauth.CoordinateFilter
		suggested bool
	}{
		"no limit":                    {},
		"a limit":                     {acmeRegion, acmeRegion, true},
		"a limit in one project only": {nil, acmeRegion, true},
	} {
		t.Run(name, func(t *testing.T) {
			env, f := writerEnv(t)
			env.manages(t, matrixAdmin, f.A, tt.inA)
			env.manages(t, matrixAdmin, f.B, tt.inB)

			status, raw := env.send(t, pAdmin, f, http.MethodPost, env.approvedScan(t), json.RawMessage(approvePayload))
			require.Equal(t, http.StatusOK, status, string(raw))
			var got ContextScanApproveResponse
			require.NoError(t, json.Unmarshal(raw, &got))
			held, err := env.s.voiceIn("test-ws").ListProfiles(t.Context(), "test-ws")
			require.NoError(t, err)
			tb, err := env.s.wsStores.getTerms(t.Context(), "test")
			require.NoError(t, err)
			stored, err := conceptsByTerm(t.Context(), tb)
			require.NoError(t, err)
			cart := stored[identityOf(termtypes.Term{Text: "cart", Locale: "en-US"})]

			if !tt.suggested {
				assert.Equal(t, voiceUpsertCreated, got.ProfileAction)
				assert.Equal(t, []int{2, 0}, []int{got.ConceptsCreated, got.ConceptsSuggested})
				assert.Len(t, held, 1)
				assert.NotEmpty(t, cart)
				return
			}
			assert.Equal(t, voiceUpsertSuggested, got.ProfileAction)
			assert.Nil(t, got.Profile)
			assert.Equal(t, []int{0, 2}, []int{got.ConceptsCreated, got.ConceptsSuggested})
			assert.Empty(t, got.ConceptIDs)
			assert.Empty(t, held)
			assert.Empty(t, cart)
			var voices VoiceSuggestionsResponse
			env.ask(t, pOwner, f, http.MethodGet, "/"+f.A+"/voice/suggestions", nil, &voices)
			assert.Len(t, voices.Suggestions, 1)
			var words TermsSuggestionsResponse
			env.ask(t, pOwner, f, http.MethodGet, "/"+f.A+"/terms/suggestions", nil, &words)
			concepts := 0
			for _, sg := range words.Suggestions {
				concepts += len(sg.Change.PutConcepts)
			}
			assert.Equal(t, 2, concepts)
		})
	}
}

// The first project of a workspace is created by the approval, which is judged
// in it too.
func TestContextScanApprove_JudgesTheProjectItCreates(t *testing.T) {
	env, _ := writerEnv(t)
	projects, err := env.cs.ListWorkspaceProjects(t.Context(), "test-ws")
	require.NoError(t, err)
	for _, p := range projects {
		require.NoError(t, env.cs.DeleteProject(t.Context(), p.ID))
	}
	status, raw := env.send(t, pOwner, nil, http.MethodPost, env.approvedScan(t), json.RawMessage(approvePayload))
	require.Equal(t, http.StatusOK, status, string(raw))
	var got ContextScanApproveResponse
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.NotNil(t, got.ProjectCreated)
	assert.Equal(t, voiceUpsertCreated, got.ProfileAction)
	assert.Equal(t, 2, got.ConceptsCreated)
}

// A voice is written only as somebody whose rights in every project of the
// workspace were read. One who lacks them in a project is a suggestion's author,
// and one of whom nothing is known there writes nothing.
func TestWriteVoiceProfile_RefusesAMemberNotResolvedEverywhere(t *testing.T) {
	env, f := writerEnv(t)
	at := principalsOf(t, env.s, matrixOwner, platauth.RoleOwner)
	here, err := at(f.A)
	require.NoError(t, err)
	everywhere, err := here.InProjects([]string{f.B}, at)
	require.NoError(t, err)

	for name, tt := range map[string]struct {
		p       principal.Principal
		refused bool
	}{"in one project": {here, true}, "in each": {everywhere, false}} {
		t.Run(name, func(t *testing.T) {
			profile := &coreprofile.VoiceProfile{Name: "House " + name, Scope: "test-ws"}
			_, err := env.s.writeVoiceProfile(principal.WithContext(t.Context(), tt.p), "test-ws",
				memberVoiceWrite(requestActor{UserID: matrixOwner}, nil, profile, "a test"))
			held, listErr := env.s.voiceIn("test-ws").ListProfiles(t.Context(), "test-ws")
			require.NoError(t, listErr)
			named := slices.ContainsFunc(held, func(p *coreprofile.VoiceProfile) bool { return p.Name == profile.Name })
			if tt.refused {
				require.ErrorIs(t, err, errNotEverywhere)
				assert.False(t, named)
				return
			}
			require.NoError(t, err)
			assert.True(t, named)
		})
	}
}
