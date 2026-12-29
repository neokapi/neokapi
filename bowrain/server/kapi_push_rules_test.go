package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms"
)

// kapiCheckout is a checkout of a project in which kapi itself records what a
// person decides, so a push from it holds what a real one holds: the ledger of
// the decision, the write of its terms in the log, and the same terms as edits.
type kapiCheckout struct {
	app    *host.App
	recipe string
	root   string
	at     checkout
	sent   map[string]bool
	// writes changes what the pushed log says about the terms, for a client that
	// sends terms beside a rule that says something else.
	writes func(payload string) string
}

// person is the account the pusher's kapi names in what it records.
func (at checkout) person() string {
	return map[principalKind]string{pManager: matrixManager, pAdmin: matrixAdmin, pTranslator: matrixTranslator}[at.who]
}

const kapiVoice = `name: Harbour
description: Plain, exact writing.
tone:
  personality: [clear]
  formality: neutral
style:
  prohibited_patterns:
    - regex: '%s'
`

func openKapi(t *testing.T, at checkout) *kapiCheckout {
	t.Helper()
	devenvtest.AnotherDataRoot(t)
	root := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
		return path
	}
	write(".kapi/voice.yaml", fmt.Sprintf(kapiVoice, "mxnone"))
	recipe := write("kapi.yaml", fmt.Sprintf(`version: v1
id: %s
name: harbour
defaults:
  source_language: en
  target_languages: [nb]
  voice: Harbour
server:
  url: https://bowrain.example/test/harbour
collections:
  - name: docs
    content:
      - path: "docs/*.md"
`, at.key))
	a := &host.App{}
	a.ActAs(optypes.Actor{Kind: optypes.ActorPerson, Name: at.person()})
	a.InitRegistries()
	t.Cleanup(a.Shutdown)
	return &kapiCheckout{app: a, recipe: recipe, root: root, at: at, sent: map[string]bool{}}
}

// apply runs `kapi apply` with one entry for a term.
func (k *kapiCheckout) apply(t *testing.T, entry map[string]any) {
	t.Helper()
	entry["op"], entry["action"] = "term", "upsert"
	set, err := json.Marshal(map[string]any{"ops": []any{entry}})
	require.NoError(t, err)
	opts, err := json.Marshal(map[string]any{"project": k.recipe, "actor": change.Actor{Kind: change.ActorPerson, Name: k.at.person()}})
	require.NoError(t, err)
	raw, err := k.app.ApplyChangesJSON(t.Context(), "test", set, opts)
	require.NoError(t, err)
	var res change.Result
	require.NoError(t, json.Unmarshal(raw, &res), string(raw))
	require.Equal(t, change.SetApplied, res.Status, string(raw))
}

// editVoice runs `kapi voice edit`, and has the voice avoid pattern.
func (k *kapiCheckout) editVoice(t *testing.T, pattern string) {
	t.Helper()
	_, err := k.app.ImportProjectContext(t.Context(), k.recipe, host.ContextImportRequest{})
	require.NoError(t, err)
	editor := filepath.Join(t.TempDir(), "editor.sh")
	require.NoError(t, os.WriteFile(editor, []byte("#!/bin/sh\ncat > \"$1\" <<'KAPIEOF'\n"+fmt.Sprintf(kapiVoice, pattern)+"KAPIEOF\n"), 0o700))
	t.Setenv("VISUAL", editor)
	cmd := host.NewEnvCommand(t.Context(), "test")
	host.AddProjectFlag(cmd)
	host.AddResourceFlags(cmd)
	require.NoError(t, cmd.Flags().Set("project", k.recipe))
	edited, err := k.app.EditVoiceProfile(t.Context(), cmd, host.VoiceEditRequest{Profile: "Harbour"})
	require.NoError(t, err)
	require.True(t, edited.Changed)
}

// push sends what `kapi push` sends: the part of the context log the server
// does not hold, and the terms that differ from the workspace's, the governed
// ones as a proposal and the others as direct edits.
func (k *kapiCheckout) push(t *testing.T, env *matrixEnv, f *matrixFixture) {
	t.Helper()
	body := map[string]any{"context_key": string(k.at.key)}
	var objects []apiclient.ContextObjectWire
	for _, o := range contextPackage(t, k.app, k.recipe) {
		if !k.sent[o.Name] && strings.HasPrefix(o.Name, workspace.RemoteLogDir) {
			objects = append(objects, apiclient.ContextObjectWire{Name: o.Name, Data: k.pushed(t, o.Data)})
			k.sent[o.Name] = true
		}
	}
	if len(objects) > 0 {
		body["context_objects"] = objects
	}
	if edits := k.terms(t, env); !edits.Empty() && k.writes == nil {
		body["terms"] = edits
	}
	status, raw := env.send(t, k.at.who, f, http.MethodPost, "/api/v1/projects/"+k.at.project+"/sync/main/push/commit", body)
	require.Less(t, status, 300, "%s", raw)
	env.drainAsDeployed(t)
}

// waits runs `kapi pull` for the context, and returns the changes it lists as
// waiting for approval.
func (k *kapiCheckout) waits(t *testing.T, env *matrixEnv) (words []string) {
	t.Helper()
	host.RegisterContextRemote(project.ContextBackendVenue, func(context.Context, project.ContextBackend) (workspace.Remote, error) {
		return contextRemote(t, env.hs.URL, "test", k.at.project, env.bearer[k.at.who]), nil
	})
	t.Cleanup(func() { host.RegisterContextRemote(project.ContextBackendVenue, nil) })
	pulled, err := k.app.PullProjectContext(t.Context(), k.recipe)
	require.NoError(t, err)
	require.Positive(t, pulled.Merged)
	for _, w := range pulled.Waiting {
		words = append(words, w.Name)
	}
	return words
}

// pushed is a segment of the checkout's log with its terms as writes has them.
func (k *kapiCheckout) pushed(t *testing.T, segment []byte) []byte {
	t.Helper()
	if k.writes == nil {
		return segment
	}
	ops, err := workspace.DecodeSegment(segment, k.at.key)
	require.NoError(t, err)
	for i, op := range ops {
		if op.Kind == projector.KindTerms {
			ops[i].Payload = []byte(k.writes(string(op.Payload)))
		}
	}
	segment, err = workspace.EncodeSegment(ops)
	require.NoError(t, err)
	return segment
}

// terms are the edits of the checkout's terms, sorted into direct and proposed
// ones as the plugin sorts them.
func (k *kapiCheckout) terms(t *testing.T, env *matrixEnv) *apiclient.TermsEdits {
	t.Helper()
	w, err := k.app.Projector(t.Context(), k.root)
	require.NoError(t, err)
	local, err := w.Terms().Concepts(t.Context())
	require.NoError(t, err)
	edits, proposal := &apiclient.TermsEdits{}, &apiclient.TermsProposal{Name: "kapi push", Origin: knowledge.LegacyPushOrigin}
	propose := func(op knowledge.OpType, payload any) {
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		proposal.Ops = append(proposal.Ops, apiclient.ChangeSetOpInput{Op: string(op), Payload: raw})
	}
	for _, c := range local {
		held, _, ok := env.conceptRow(t, c.ID)
		if !ok {
			if terms.GovernedCreate(c.Terms) || c.DoNotTranslate {
				propose(knowledge.OpConceptCreate, knowledge.ConceptCreatePayload{Concept: c})
			} else {
				edits.Creates = append(edits.Creates, apiclient.CreateConceptParams{ID: c.ID, ProjectID: c.ProjectID, Domain: c.Domain, Definition: c.Definition, Terms: venue.TermInfos(c.Terms)})
			}
			continue
		}
		for _, term := range c.Terms {
			i := terms.TermIndex(&held, term.Text, term.Locale)
			if i < 0 {
				require.True(t, terms.IsGovernedTerm(term), "the test sends no direct edit of a concept the workspace has")
				propose(knowledge.OpTermAdd, knowledge.TermAddPayload{ConceptID: c.ID, Term: term})
				continue
			}
			if from := held.Terms[i].Status; terms.IsGovernedTransition(from, term.Status) {
				propose(knowledge.OpTermStatus, knowledge.TermStatusPayload{ConceptID: c.ID, Locale: term.Locale, Text: term.Text, From: from, To: term.Status})
			}
		}
	}
	if len(proposal.Ops) > 0 {
		edits.Proposal = proposal
	}
	return edits
}

// word is the status the workspace gives a term, empty where it has none.
func (env *matrixEnv) word(t *testing.T, text string) model.TermStatus {
	t.Helper()
	id := env.conceptIDWithTerm(t, text)
	if id == "" {
		return ""
	}
	c, _, ok := env.conceptRow(t, id)
	require.True(t, ok)
	return c.Terms[terms.TermIndex(&c, text, "en")].Status
}

// besideRules are the words of a waiting change that a page lists by themselves,
// since no rule of the change says all of what becomes of them.
func (env *matrixEnv) besideRules(t *testing.T, changeSetID string) (words []string) {
	t.Helper()
	ops, err := env.s.KnowledgeStore.ListOps(t.Context(), "test-ws", changeSetID)
	require.NoError(t, err)
	releases, err := knowledge.LogReleases(changeSetOpValues(ops))
	require.NoError(t, err)
	require.NotEmpty(t, releases)
	for _, r := range releases {
		for _, c := range r.Changes {
			if c.Kind == string(admission.RuleTerm) && !c.Stated {
				words = append(words, c.Text)
			}
		}
	}
	return words
}

// ruleAbout is the last rule about a word in the project's ledger.
func (env *matrixEnv) ruleAbout(t *testing.T, projectID, word string) contextop.Record {
	t.Helper()
	ledger, err := env.s.ContextLedger(t.Context(), projectID, LedgerMember{})
	require.NoError(t, err)
	records, err := ledger.Records(t.Context(), contextop.Filter{Subjects: true})
	require.NoError(t, err)
	var last contextop.Record
	for _, r := range records {
		if rule, ok := r.Rule(); ok && (rule.Replacement == word || rule.Term == word) {
			last = r
		}
	}
	return last
}

// What a person decides in a checkout takes effect as they decided it once
// another member approves it: they push, the other approves, and the merge puts
// it in force. The word has the standing the person gave it, whether or not the
// workspace knew it before.
func TestKapiPush_ARuleAnotherMemberApproves(t *testing.T) {
	for _, tt := range []struct {
		name string
		// before is a term the workspace has.
		before model.TermStatus
		entry  map[string]any
		want   model.TermStatus
		// avoids reports a rule that a check holds a text to, and use what the
		// check says to write.
		avoids bool
		use    string
		// beside are the words that the page lists beside the rule.
		beside []string
		// writes are the terms that the push sends beside the rule, where they are
		// not the ones kapi wrote for it.
		writes func(payload string) string
	}{
		{name: "approved", entry: map[string]any{"status": "approved"}, want: model.TermApproved},
		{name: "preferred", entry: map[string]any{"status": "preferred"}, want: model.TermPreferred},
		{name: "admitted", entry: map[string]any{"status": "admitted"}, want: model.TermAdmitted},
		{name: "forbidden", entry: map[string]any{"status": "forbidden", "replacement": "dock"}, want: model.TermForbidden, avoids: true, use: "dock"},
		{name: "deprecated", entry: map[string]any{"status": "deprecated", "replacement": "dock"}, want: model.TermDeprecated, avoids: true, use: "dock"},
		{name: "approved, known", before: model.TermApproved, entry: map[string]any{"status": "approved"}, want: model.TermApproved},
		{name: "forbidden, known", before: model.TermApproved, entry: map[string]any{"status": "forbidden", "replacement": "dock"}, want: model.TermForbidden, avoids: true, use: "dock", beside: []string{"dock", "quay"}},
		{
			name:  "forbidden, sent beside the word as approved",
			entry: map[string]any{"status": "forbidden"}, want: model.TermForbidden, avoids: true, beside: []string{"quay"},
			writes: func(payload string) string { return strings.ReplaceAll(payload, `"forbidden"`, `"approved"`) },
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env, f := writerEnv(t)
			k := openKapi(t, checkout{f.A, f.KeyA, pAdmin})
			k.writes = tt.writes
			word := "quay"
			if tt.before != "" {
				require.Less(t, env.commit(t, pOwner, f, f.B, map[string]any{"terms": apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{
					ID: "term:en:" + word, Terms: []apiclient.TermInfo{{Text: word, Locale: "en", Status: string(tt.before)}},
				}}}}), 300)
				require.Equal(t, tt.before, env.word(t, word))
			}
			tt.entry["term"] = word
			k.apply(t, tt.entry)
			k.push(t, env, f)
			if tt.writes != nil {
				require.Equal(t, model.TermApproved, env.word(t, word))
			}

			cs := env.waitingChange(t, k.at)
			assert.Equal(t, tt.beside, env.besideRules(t, cs.ID))
			status, res := env.approveAndMerge(t, pOwner, f, cs)
			require.Equal(t, http.StatusOK, status, "%+v", res)
			assert.Equal(t, tt.want, env.word(t, word))
			assert.Equal(t, optypes.StatusEstablished, env.ruleAbout(t, f.A, word).Status)
			use, avoided := env.judges(t, f.A, word)
			assert.Equal(t, tt.avoids, avoided)
			assert.Equal(t, tt.use, use)
		})
	}
}

// kapi records a word that a person decides as a rule and as a term. A reviewer
// who drops the rule takes the term out of review with it, wherever they drop it,
// so the approval of the rest does not put the word in force. What another member
// proposed about the same word stays in review.
func TestKapiPush_ADroppedRuleTakesItsTermAlong(t *testing.T) {
	const dropped, rest = "mxutilise", "mxcommence"
	drops := map[string]func(*testing.T, *matrixEnv, *matrixFixture, string){
		"on Decide": func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) {
			answerRule(t, env, f, pOwner, id, ruleAnswerDrop)
		},
		"on the deck": func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) { rejectCard(t, env, f, pOwner, id) },
		"in a checkout": func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) {
			pushAnswer(t, env, f, pOwner, contextop.KindDrop, id)
		},
	}
	decide := func(t *testing.T, env *matrixEnv, f *matrixFixture, who principalKind, uses ...string) *kapiCheckout {
		k := openKapi(t, checkout{f.A, f.KeyA, who})
		for i, word := range []string{dropped, rest}[:len(uses)] {
			k.apply(t, map[string]any{"term": word, "status": "forbidden", "replacement": uses[i]})
		}
		k.push(t, env, f)
		return k
	}
	for name, drop := range drops {
		for _, tt := range []struct {
			name string
			// before is what the workspace says about the dropped word.
			before model.TermStatus
			// use is what to write for the other word.
			use string
		}{
			{"a new word", "", "mxbegin"},
			{"a word the workspace has", model.TermApproved, "mxbegin"},
			{"a word with the replacement of another", "", "mxuse"},
		} {
			t.Run(name+", "+tt.name, func(t *testing.T) {
				env, f := writerEnv(t)
				if tt.before != "" {
					require.Less(t, env.commit(t, pOwner, f, f.B, map[string]any{"terms": apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{
						ID: "term:en:" + dropped, Terms: []apiclient.TermInfo{{Text: dropped, Locale: "en", Status: string(tt.before)}},
					}}}}), 300)
				}
				k := decide(t, env, f, pManager, "mxuse", tt.use)
				drop(t, env, f, env.ruleAbout(t, f.A, dropped).ID)

				cs := env.waitingChange(t, k.at)
				ops, err := env.s.KnowledgeStore.ListOps(t.Context(), "test-ws", cs.ID)
				require.NoError(t, err)
				for _, op := range ops {
					assert.NotContains(t, string(op.Payload), dropped)
				}
				status, res := env.approveAndMerge(t, pOwner, f, cs)
				require.Equal(t, http.StatusOK, status, "%+v", res)
				assert.Equal(t, tt.before, env.word(t, dropped))
				assert.Equal(t, optypes.StatusDropped, env.ruleAbout(t, f.A, dropped).Status)
				assert.Equal(t, model.TermForbidden, env.word(t, rest))
				assert.Nil(t, env.openChange(t, k.at))
				assert.Empty(t, k.waits(t, env), "nothing waits any more")
			})
		}
	}
	t.Run("another member's change", func(t *testing.T) {
		env, f := writerEnv(t)
		answered := decide(t, env, f, pManager, "mxuse")
		rule := env.ruleAbout(t, f.A, dropped).ID
		stays := decide(t, env, f, pAdmin, "mxuse")
		drops["in a checkout"](t, env, f, rule)
		assert.Nil(t, env.openChange(t, answered.at))
		assert.Equal(t, []string{dropped}, stays.waits(t, env))
		status, res := env.approveAndMerge(t, pOwner, f, env.waitingChange(t, stays.at))
		require.Equal(t, http.StatusOK, status, "%+v", res)
		assert.Equal(t, model.TermForbidden, env.word(t, dropped))
	})
}

// A push that changes a voice and a word: the voice is the member's own to
// change, and the word is in force once another member approves it. A check
// follows both.
func TestKapiPush_AVoiceAndAWord(t *testing.T) {
	env, f := writerEnv(t)
	k := openKapi(t, checkout{f.A, f.KeyA, pAdmin})
	k.editVoice(t, `\bleverage\b`)
	k.apply(t, map[string]any{"term": "quay", "status": "forbidden", "replacement": "dock"})
	k.push(t, env, f)

	voices, err := env.s.VoiceStore.ListProfiles(t.Context(), "test-ws")
	require.NoError(t, err)
	require.Len(t, voices, 1)
	finds := func() (out []string) {
		var res VoiceCheckResponse
		env.ask(t, pOwner, f, http.MethodPost, "/voice-profiles/"+voices[0].ID+"/check", VoiceCheckRequest{Text: "We leverage the quay.", Locale: "en"}, &res)
		for _, finding := range res.Findings {
			out = append(out, finding.OriginalText)
		}
		return out
	}
	assert.Equal(t, []string{"leverage"}, finds(), "the word waits")

	status, res := env.approveAndMerge(t, pOwner, f, env.waitingChange(t, k.at))
	require.Equal(t, http.StatusOK, status, "%+v", res)
	assert.ElementsMatch(t, []string{"leverage", "quay"}, finds())
}

// decidedMeanwhile has the owner put a rule in force on the web: they keep what an
// agent suggested.
func (env *matrixEnv) decidedMeanwhile(t *testing.T, f *matrixFixture, rule coreprofile.TermRule) {
	t.Helper()
	id := env.suggestedByAgent(t, f, rule)[0]
	env.ask(t, pOwner, f, http.MethodPost, "/"+f.A+"/rules/main/decide", ruleDecideRequest{ID: id, Answer: "keep"}, nil)
}

// refusedAs asks for something of a change-set that the server refuses, and
// returns the refusal.
func (env *matrixEnv) refusedAs(t *testing.T, f *matrixFixture, path string, body any, status int, code string) ErrorResponse {
	t.Helper()
	got, raw := env.send(t, pOwner, f, http.MethodPost, "/api/v1/test/changesets/"+path, body)
	require.Equal(t, status, got, "%s", raw)
	var refused ErrorResponse
	require.NoError(t, json.Unmarshal(raw, &refused))
	require.Equal(t, code, refused.Code, "%s", raw)
	return refused
}

// A merge writes what its approver was shown. When somebody edited the same word
// since, it is refused and writes nothing. The change then shows what it does now
// and waits for an approval of that, which a page from before cannot give.
func TestKapiPush_SomebodyEditsTheWordMeanwhile(t *testing.T) {
	for _, standing := range []model.TermStatus{model.TermApproved, model.TermPreferred} {
		t.Run(string(standing), func(t *testing.T) {
			env, f := writerEnv(t)
			k := openKapi(t, checkout{f.A, f.KeyA, pAdmin})
			k.apply(t, map[string]any{"term": "quay", "status": string(standing)})
			k.push(t, env, f)
			cs := env.waitingChange(t, k.at)
			before := env.shown(t, cs.ID)
			env.refusedAs(t, f, cs.ID+"/approve", map[string]any{}, http.StatusPreconditionRequired, deckCodeUpdateApp)
			env.ask(t, pOwner, f, http.MethodPost, "/changesets/"+cs.ID+"/approve", before, nil)

			env.decidedMeanwhile(t, f, coreprofile.TermRule{Term: "quay"})
			require.Equal(t, model.TermForbidden, env.word(t, "quay"))

			refused := env.refusedAs(t, f, cs.ID+"/merge", nil, http.StatusConflict, deckCodeStale)
			assert.Contains(t, refused.Error, `"quay" was edited since this change was approved`)
			assert.Equal(t, model.TermForbidden, env.word(t, "quay"))
			held, err := env.s.KnowledgeStore.GetChangeSet(t.Context(), "test-ws", cs.ID)
			require.NoError(t, err)
			assert.Equal(t, knowledge.ChangeSetInReview, held.Status)
			assert.Equal(t, []string{"quay"}, env.besideRules(t, cs.ID), "the rule does not say that the word is forbidden now")
			env.refusedAs(t, f, cs.ID+"/approve", before, http.StatusConflict, codeChangeSetEdited)

			status, res := env.approveAndMerge(t, pOwner, f, cs)
			require.Equal(t, http.StatusOK, status, "%+v", res)
			assert.Equal(t, standing, env.word(t, "quay"))
		})
	}
}

// Two members decide about one word, each in a checkout, and the change of the
// first is merged last. The word has the standing that the second gave it by
// then, whatever that is. So the merge writes nothing, and the change waits for an
// approval that sees the later decision. After it, the first member's stands.
func TestKapiPush_TwoMembersDecideAboutAWord(t *testing.T) {
	entry := func(status string) map[string]any { return map[string]any{"term": "quay", "status": status} }
	instead := func(status, use string) map[string]any {
		return map[string]any{"term": "quay", "status": status, "replacement": use}
	}
	for _, tt := range []struct {
		name string
		// known is the standing the workspace gives the word before.
		known         model.TermStatus
		first, second map[string]any
	}{
		{name: "approved, then retired", first: entry("approved"), second: entry("deprecated")},
		{name: "approved, then retired for another", first: entry("approved"), second: instead("deprecated", "dock")},
		{name: "preferred, then retired", first: entry("preferred"), second: entry("deprecated")},
		{name: "forbidden, then approved", first: instead("forbidden", "dock"), second: entry("approved")},
		{name: "a known word forbidden, then retired", known: model.TermApproved, first: entry("forbidden"), second: entry("deprecated")},
		{name: "a known word forbidden, then forbidden for another", known: model.TermApproved, first: instead("forbidden", "dock"), second: instead("forbidden", "pier")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env, f := writerEnv(t)
			if tt.known != "" {
				require.Less(t, env.commit(t, pOwner, f, f.B, map[string]any{"terms": apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{
					ID: "term:en:quay", Terms: []apiclient.TermInfo{{Text: "quay", Locale: "en", Status: string(tt.known)}},
				}}}}), 300)
			}
			decide := func(who principalKind, entry map[string]any) *knowledge.ChangeSet {
				k := openKapi(t, checkout{f.A, f.KeyA, who})
				k.apply(t, entry)
				k.push(t, env, f)
				return env.waitingChange(t, k.at)
			}
			first := decide(pAdmin, tt.first)
			env.ask(t, pOwner, f, http.MethodPost, "/changesets/"+first.ID+"/approve", env.shown(t, first.ID), nil)
			second := decide(pManager, tt.second)
			status, res := env.approveAndMerge(t, pAdmin, f, second)
			require.Equal(t, http.StatusOK, status, "%+v", res)
			stands := env.word(t, "quay")
			require.Equal(t, tt.second["status"], string(stands))

			refused := env.refusedAs(t, f, first.ID+"/merge", nil, http.StatusConflict, deckCodeStale)
			assert.Contains(t, refused.Error, `"quay"`)
			assert.Equal(t, stands, env.word(t, "quay"), "nothing is merged")
			held, err := env.s.KnowledgeStore.GetChangeSet(t.Context(), "test-ws", first.ID)
			require.NoError(t, err)
			assert.Equal(t, knowledge.ChangeSetInReview, held.Status)
			assert.Contains(t, env.besideRules(t, first.ID), "quay", "the change shows the later decision")

			status, res = env.approveAndMerge(t, pOwner, f, first)
			require.Equal(t, http.StatusOK, status, "%+v", res)
			assert.Equal(t, tt.first["status"], string(env.word(t, "quay")))
		})
	}
}

// A release says nothing about the definition of a concept. So a change that would
// write over one is not merged, and is back in review, where it can be rejected.
func TestKapiPush_AChangeThatWritesOverADefinition(t *testing.T) {
	env, f := writerEnv(t)
	k := openKapi(t, checkout{f.A, f.KeyA, pAdmin})
	k.apply(t, map[string]any{"term": "quay", "status": "preferred"})
	k.push(t, env, f)
	cs := env.waitingChange(t, k.at)
	require.Less(t, env.commit(t, pOwner, f, f.A, map[string]any{"terms": apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{{
		ID: "term:en:quay", Definition: "Where a ship lies.", Terms: []apiclient.TermInfo{{Text: "quay", Locale: "en", Status: "approved"}},
	}}}}), 300)

	path := "/changesets/" + cs.ID
	approve := func() { env.ask(t, pOwner, f, http.MethodPost, path+"/approve", env.shown(t, cs.ID), nil) }
	approve()
	env.refusedAs(t, f, cs.ID+"/merge", nil, http.StatusConflict, deckCodeStale)
	approve()
	refused := env.refusedAs(t, f, cs.ID+"/merge", nil, http.StatusConflict, "")
	assert.Contains(t, refused.Error, "send it again")
	c, _, ok := env.conceptRow(t, "term:en:quay")
	require.True(t, ok)
	assert.Equal(t, "Where a ship lies.", c.Definition)
	env.ask(t, pOwner, f, http.MethodPost, path+"/reject", nil, nil)
}

// earlier leaves a waiting change as an earlier server proposed it: the terms
// that its approval writes are not in the list.
func (env *matrixEnv) earlier(t *testing.T, cs *knowledge.ChangeSet) {
	t.Helper()
	ops, err := env.s.KnowledgeStore.ListOps(t.Context(), "test-ws", cs.ID)
	require.NoError(t, err)
	for _, op := range ops {
		releases, err := knowledge.LogReleases([]knowledge.ChangeSetOp{*op})
		require.NoError(t, err)
		for _, r := range releases {
			r.Digest, r.Terms = "from before", false
			r.Changes = slices.DeleteFunc(r.Changes, func(c knowledge.LogReleaseChange) bool { return c.Kind == string(admission.RuleTerm) })
			require.NoError(t, env.s.KnowledgeStore.(*knowledge.PostgresKnowledgeStore).RenewRelease(t.Context(), "test-ws", cs.ID, op.Seq, r))
		}
	}
}

// A change that waits while the server is updated merges after it, when its rule
// says all that the approval writes. Where an earlier answer that the server
// carries out meanwhile gave the word another standing, the change shows that and
// is approved again first.
func TestKapiPush_AChangeFromBeforeTheUpdate(t *testing.T) {
	for _, tt := range []struct {
		name string
		// pass is when the pass over the earlier answers runs, never for a change
		// that is merged first.
		pass string
		// answered has the pass put a rule in force that says to write the word
		// this change avoids.
		answered bool
	}{
		{name: "merged first", pass: "never"},
		{name: "approved after the pass", pass: "before the approval"},
		{name: "approved before the pass", pass: "after the approval"},
		{name: "the same word, approved after the pass", pass: "before the approval", answered: true},
		{name: "the same word, approved before the pass", pass: "after the approval", answered: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env, f := writerEnv(t)
			if tt.answered {
				env.keptBefore(t, f, platstore.Member(matrixAdmin), env.suggestedByAgent(t, f, coreprofile.TermRule{Replacement: "utilise"})[0])
			}
			// The checkout sends the keep of a rule without its term, and the
			// approval writes that.
			proposeKeeps(t, env, f, "utilise")
			cs := env.waitingChange(t, checkout{f.A, f.KeyA, pManager})
			env.earlier(t, cs)
			pass := func(when string) {
				if tt.pass != when {
					return
				}
				env.setUncarried(t, f.A)
				require.True(t, env.s.carryOutPastRules(t.Context(), env.cs))
				if tt.answered {
					require.Equal(t, model.TermPreferred, env.word(t, "utilise"))
				}
			}
			pass("before the approval")
			env.ask(t, pOwner, f, http.MethodPost, "/changesets/"+cs.ID+"/approve", env.shown(t, cs.ID), nil)
			pass("after the approval")
			if tt.answered {
				refused := env.refusedAs(t, f, cs.ID+"/merge", nil, http.StatusConflict, deckCodeStale)
				assert.Contains(t, refused.Error, `"utilise" was edited since this change was approved`)
				require.Equal(t, model.TermPreferred, env.word(t, "utilise"))
				status, res := env.approveAndMerge(t, pOwner, f, cs)
				require.Equal(t, http.StatusOK, status, "%+v", res)
			} else {
				status, raw := env.send(t, pOwner, f, http.MethodPost, "/api/v1/test/changesets/"+cs.ID+"/merge", nil)
				require.Equal(t, http.StatusOK, status, "%s", raw)
			}
			use, avoided := env.judges(t, f.A, "utilise")
			assert.True(t, avoided)
			assert.Equal(t, "use", use)
		})
	}
}
