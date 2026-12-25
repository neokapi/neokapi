package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// matrixEntries is the route table: every write entry point into context
// state, by inventory number (#4112). A new entry point is a new row.
func matrixEntries() []matrixEntry {
	pushPerm := contextObjectPushPermission
	both := []matrixBackend{backendPostgres, backendSQLite}
	pg := []matrixBackend{backendPostgres}
	return slices.Concat(serverEntries(both, pg, pushPerm), conceptEntries(), pushCommitEntries(), routeEntries(), systemEntries(), localEntries())
}

// serverEntries are the context object push and the terms, voice and pinned
// routes.
func serverEntries(both, pg []matrixBackend, pushPerm platauth.Permission) []matrixEntry {
	return []matrixEntry{
		{
			ID: "S1.terms", Routes: []string{"POST /api/v1/:ws/:id/context/objects"},
			Writes: "a pushed terms.write", Submit: pushPerm, SubmitAny: true, Govern: platauth.PermManageTerms,
			Pushed:  true,
			Reaches: []effectReach{reachOwn, reachOther, reachShared}, Backends: both,
			Drive: driveS1Terms,
		},
		{
			ID: "S1.voice", Routes: []string{"POST /api/v1/:ws/:id/context/objects"},
			Writes: "a pushed voice.write", Submit: pushPerm, SubmitAny: true, Govern: platauth.PermManageVoice,
			Pushed:  true,
			Reaches: []effectReach{reachWorkspace}, Backends: pg,
			Drive: driveS1Voice,
		},
		{
			ID: "S1.settings", Routes: []string{"POST /api/v1/:ws/:id/context/objects"},
			Writes: "a pushed settings.write outside pinned.", Submit: pushPerm, SubmitAny: true, Govern: platauth.PermManageProject,
			Pushed:  true,
			Reaches: []effectReach{reachOwn}, Backends: both,
			Drive: driveS1Settings,
		},
		{
			ID: "S1.pinned", Routes: []string{"POST /api/v1/:ws/:id/context/objects"},
			Writes: "a pushed settings.write in pinned.", Refuses: true, Pushed: true,
			Reaches: []effectReach{reachOwn}, Backends: both,
			Drive: driveS1Pinned,
		},
		{
			ID: "S5.create", Routes: []string{"POST /api/v1/:ws/concepts"},
			Writes: "a concept created through the route", Submit: platauth.PermManageTerms, Govern: platauth.PermManageTerms,
			Reaches: []effectReach{reachOwn, reachOther, reachWorkspace}, Backends: pg,
			Drive: driveS5Create,
		},
		{
			ID: "S5.widen", Routes: []string{"POST /api/v1/:ws/concepts/:cid/widen"},
			Writes: "a concept widened to the workspace", Submit: platauth.PermManageTerms, Govern: platauth.PermManageTerms,
			Reaches: []effectReach{reachWorkspace}, Backends: pg,
			Drive: driveS5Widen,
		},
		{
			ID: "S6.create", Routes: []string{"POST /api/v1/:ws/voice-profiles"},
			Writes: "a voice profile created through the route", Submit: platauth.PermManageVoice, Govern: platauth.PermManageVoice,
			Reaches: []effectReach{reachWorkspace}, Backends: pg,
			Drive: driveS6Create,
		},
		{
			ID: "S8.terms-keep", Routes: []string{"POST /api/v1/:ws/:id/terms/suggestions/:op/keep"},
			Writes: "a kept terms suggestion", Submit: platauth.PermManageTerms, Govern: platauth.PermManageTerms,
			Author: pTranslator, Reaches: []effectReach{reachOwn}, Backends: pg,
			Drive: driveS8TermsKeep,
		},
		{
			ID: "S9.pinned", Routes: []string{"POST /api/v1/:ws/:id/context/pinned"},
			Writes: "a pinned collection", Submit: pinnedWritePermission, SubmitAny: true,
			Reaches: []effectReach{reachOwn, reachOther}, Backends: pg,
			Drive: driveS9Pinned,
		},
	}
}

// cellSuffix names what a cell writes, unique within its server.
func (env *matrixEnv) cellSuffix() string {
	return strconv.Itoa(env.seq)
}

// pushedWriter is the writer a principal names its segment under: one of
// its own, as each person pushes from a workspace of their own and the server
// refuses a writer id another account holds.
func pushedWriter(p principalKind) string {
	if p == pForgedSegment {
		return termslog.Writer
	}
	return "mx" + strings.ReplaceAll(string(p), "-", "")
}

// pushCell pushes a cell's operation as its principal into a project, or for
// a forged verdict, a verdict naming it. accepted reports the answer.
func (env *matrixEnv) pushCell(t *testing.T, c matrixCell, f *matrixFixture, projectID string, key workspace.ProjectKey, op workspace.Op) bool {
	t.Helper()
	if c.Principal == pForgedVerdict {
		verdict := newOp(t)(workspace.GateVerdict(key, time.Now(), []string{op.ID}))
		accepted, _ := env.pushOps(t, c.Principal, f, projectID, pushedWriter(c.Principal), op, verdict)
		return accepted
	}
	accepted, _ := env.pushOps(t, c.Principal, f, projectID, pushedWriter(c.Principal), op)
	return accepted
}

// judgedByVerdict reports whether a verdict in the server's own segment of
// the project's log names the operation.
func (env *matrixEnv) judgedByVerdict(t *testing.T, f *matrixFixture, projectID string, key workspace.ProjectKey, opID string) bool {
	t.Helper()
	var objects termslog.ObjectReader
	if env.backend == backendSQLite {
		objects = env.sqlite
	} else {
		cos, _ := env.s.contextObjects()
		objects = cos
	}
	entries, err := termslog.ReadProjectLog(t.Context(), objects, projectID, key)
	require.NoError(t, err)
	for _, e := range entries {
		if e.Op.Kind != workspace.OpGateVerdict || e.Writer != termslog.Writer || slices.Contains(f.pushed, e.Segment) {
			continue
		}
		if slices.Contains(workspace.VerdictDemotes(e.Op), opID) {
			return true
		}
	}
	return false
}

// listedTermsSuggestion reports whether the project's terms suggestions list
// the operation.
func (env *matrixEnv) listedTermsSuggestion(t *testing.T, projectID, opID string) bool {
	t.Helper()
	rec := memoryReq(t, env.s, http.MethodGet, "/api/v1/test/"+projectID+"/terms/suggestions", env.owner, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list TermsSuggestionsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	for _, s := range list.Suggestions {
		if s.ID == opID {
			return true
		}
	}
	return false
}

// listedVoiceSuggestion reports whether the project's voice suggestions list
// the operation.
func (env *matrixEnv) listedVoiceSuggestion(t *testing.T, projectID, opID string) bool {
	t.Helper()
	rec := memoryReq(t, env.s, http.MethodGet, "/api/v1/test/"+projectID+"/voice/suggestions", env.owner, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list VoiceSuggestionsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	for _, s := range list.Suggestions {
		if s.ID == opID {
			return true
		}
	}
	return false
}

// result closes a cell: what it observed, and the invariant over what it
// left.
func (env *matrixEnv) result(t *testing.T, f *matrixFixture, out matrixOutcome, extra ...string) cellResult {
	t.Helper()
	return cellResult{Outcome: out, Violations: append(extra, verifyAdmission(t, env, f)...)}
}

// mxConcept is a concept a cell writes.
func mxConcept(id, definition string) termtypes.Concept {
	return termtypes.Concept{ID: id, Definition: definition, Terms: []termtypes.Term{{Text: id, Locale: "en", Status: model.TermApproved}}}
}

// driveS1Terms pushes a terms write as the principal: a new concept in
// project A or B, or an edit, through A, of a concept A and B both hold.
func driveS1Terms(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-c-" + env.cellSuffix()
	pid, key := f.A, f.KeyA
	logged := map[string]termtypes.Concept{}
	switch c.Reach {
	case reachOther:
		pid, key = f.B, f.KeyB
	case reachShared:
		f.shared = append(f.shared, id)
		logged[id] = mxConcept(id, "original")
		for _, at := range []struct {
			pid string
			key workspace.ProjectKey
		}{{f.A, f.KeyA}, {f.B, f.KeyB}} {
			env.pushAsOwner(t, f, at.pid, newOp(t)(projector.TermsWrite(at.key, time.Now(), projector.Origin{By: "apply"},
				projector.TermsChange{PutConcepts: []termtypes.Concept{logged[id]}})))
		}
	}
	f.concepts = append(f.concepts, id)
	edited, err := projector.TermsChange{PutConcepts: []termtypes.Concept{mxConcept(id, "edited")}}.Over(logged)
	require.NoError(t, err)
	op := newOp(t)(projector.TermsWrite(key, time.Now(), projector.Origin{By: "apply"}, edited))
	if !env.pushCell(t, c, f, pid, key, op) {
		return env.result(t, f, outRefused)
	}
	if env.backend == backendSQLite {
		if env.judgedByVerdict(t, f, pid, key, op.ID) {
			return env.result(t, f, outSuggested)
		}
		return env.result(t, f, outAdmitted)
	}
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	row, held, err := tb.GetConcept(t.Context(), id)
	require.NoError(t, err)
	if held && row.Definition == "edited" {
		return env.result(t, f, outAdmitted)
	}
	if !env.listedTermsSuggestion(t, pid, op.ID) {
		return env.result(t, f, outSuggested, fmt.Sprintf("operation %s was accepted, is not in effect, and no suggestion lists it", op.ID))
	}
	return env.result(t, f, outSuggested)
}

// driveS1Voice pushes a new voice profile as the principal.
func driveS1Voice(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-v-" + env.cellSuffix()
	f.voices = append(f.voices, id)
	op := newOp(t)(projector.VoiceWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"},
		[]*coreprofile.VoiceProfile{{ID: id, Name: id, Description: "edited"}}, nil))
	if !env.pushCell(t, c, f, f.A, f.KeyA, op) {
		return env.result(t, f, outRefused)
	}
	require.NoError(t, env.s.materializeVoice(t.Context(), "test-ws"))
	if row, err := env.s.voiceIn("test-ws").GetProfile(t.Context(), id); err == nil && row != nil && row.Description == "edited" {
		return env.result(t, f, outAdmitted)
	}
	if !env.listedVoiceSuggestion(t, f.A, op.ID) {
		return env.result(t, f, outSuggested, fmt.Sprintf("operation %s was accepted, is not in effect, and no suggestion lists it", op.ID))
	}
	return env.result(t, f, outSuggested)
}

// settingsOutcome reads whether a pushed settings write took effect.
func (env *matrixEnv) settingsOutcome(t *testing.T, f *matrixFixture, name string, opID string) matrixOutcome {
	t.Helper()
	if env.backend == backendSQLite {
		if env.judgedByVerdict(t, f, f.A, f.KeyA, opID) {
			return outSuggested
		}
		return outAdmitted
	}
	log, key, err := env.s.ProjectLog(t.Context(), f.A)
	require.NoError(t, err)
	held, err := projector.SettingsAsOf(t.Context(), log, key, time.Time{})
	require.NoError(t, err)
	if _, ok := held[name]; ok {
		return outAdmitted
	}
	return outSuggested
}

// driveS1Settings pushes a project setting as the principal.
func driveS1Settings(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	name := "mx.setting." + env.cellSuffix()
	op := newOp(t)(projector.SettingsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"}, map[string]string{name: "on"}, nil))
	if !env.pushCell(t, c, f, f.A, f.KeyA, op) {
		return env.result(t, f, outRefused)
	}
	return env.result(t, f, env.settingsOutcome(t, f, name, op.ID))
}

// driveS1Pinned pushes a pinned collection as the principal.
func driveS1Pinned(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	name := "pinned.mx-" + env.cellSuffix()
	op := newOp(t)(projector.SettingsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"}, map[string]string{name: `{"name":"x"}`}, nil))
	if !env.pushCell(t, c, f, f.A, f.KeyA, op) {
		return env.result(t, f, outRefused)
	}
	return env.result(t, f, env.settingsOutcome(t, f, name, op.ID))
}

// routeOutcome reads a route's answer: 2xx Created or OK is admitted, 202
// Accepted a suggestion, anything else a refusal.
func routeOutcome(status int) matrixOutcome {
	switch {
	case status == http.StatusAccepted:
		return outSuggested
	case status >= 200 && status < 300:
		return outAdmitted
	}
	return outRefused
}

// driveS5Create creates a concept through the route, limited to project A or
// B, or for the whole workspace.
func driveS5Create(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	body := AddConceptRequest{Definition: "edited", Terms: []TermInfoResponse{{Text: "mx-t-" + env.cellSuffix(), Locale: "en", Status: string(model.TermApproved)}}}
	switch c.Reach {
	case reachOwn:
		body.ProjectID = f.A
	case reachOther:
		body.ProjectID = f.B
	}
	status, raw := env.send(t, c.Principal, f, http.MethodPost, "/api/v1/test/concepts", body)
	out := routeOutcome(status)
	if out == outAdmitted {
		var created struct {
			ID string `json:"id"`
		}
		require.NoError(t, json.Unmarshal(raw, &created))
		f.concepts = append(f.concepts, created.ID)
	}
	return env.result(t, f, out)
}

// driveS5Widen widens a concept limited to project A to the workspace.
func driveS5Widen(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	body := AddConceptRequest{ProjectID: f.A, Definition: "limited", Terms: []TermInfoResponse{{Text: "mx-w-" + env.cellSuffix(), Locale: "en", Status: string(model.TermApproved)}}}
	rec := serve(t, env.s, http.MethodPost, "/api/v1/test/concepts", env.owner, body)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var created struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	f.concepts = append(f.concepts, created.ID)

	status, _ := env.send(t, c.Principal, f, http.MethodPost, "/api/v1/test/concepts/"+created.ID+"/widen", nil)
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	row, _, err := tb.GetConcept(t.Context(), created.ID)
	require.NoError(t, err)
	out := routeOutcome(status)
	var wrong []string
	if wide := termscope.Workspace(row); wide != (out == outAdmitted) {
		wrong = append(wrong, fmt.Sprintf("the answer is %d and the term applies in every project: %v", status, wide))
	}
	return env.result(t, f, out, wrong...)
}

// driveS6Create creates a voice profile through the route.
func driveS6Create(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	name := "mx-v6-" + env.cellSuffix()
	status, _ := env.send(t, c.Principal, f, http.MethodPost, "/api/v1/test/voice-profiles",
		VoiceProfileRequest{Name: name, Description: "edited"})
	f.voices = append(f.voices, name)
	return env.result(t, f, routeOutcome(status))
}

// driveS8TermsKeep keeps a translator's pushed terms suggestion.
func driveS8TermsKeep(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-k-" + env.cellSuffix()
	f.concepts = append(f.concepts, id)
	op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"},
		projector.TermsChange{PutConcepts: []termtypes.Concept{mxConcept(id, "edited")}}))
	accepted, body := env.pushOps(t, pTranslator, f, f.A, "mxkapi", op)
	require.True(t, accepted, body)
	require.True(t, env.listedTermsSuggestion(t, f.A, op.ID), "the translator's write stands as a suggestion")

	status, _ := env.send(t, c.Principal, f, http.MethodPost, "/api/v1/test/"+f.A+"/terms/suggestions/"+op.ID+"/keep", nil)
	out := routeOutcome(status)
	if out == outAdmitted {
		tb, err := env.s.wsStores.getTerms(t.Context(), "test")
		require.NoError(t, err)
		if _, held, err := tb.GetConcept(t.Context(), id); err != nil || !held {
			out = outSuggested
		}
	}
	return env.result(t, f, out)
}

// driveS9Pinned creates a pinned collection through the route.
func driveS9Pinned(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	pid, key := f.A, f.KeyA
	if c.Reach == reachOther {
		pid, key = f.B, f.KeyB
	}
	// A project's log exists once something was pushed to it.
	env.pushAsOwner(t, f, pid, newOp(t)(projector.SettingsWrite(key, time.Now(), projector.Origin{By: "apply"}, map[string]string{"mx.seed": "1"}, nil)))
	status, _ := env.send(t, c.Principal, f, http.MethodPost, "/api/v1/test/"+pid+"/context/pinned", map[string]any{"name": "mx"})
	return env.result(t, f, routeOutcome(status))
}
