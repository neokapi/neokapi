package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termslog"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/contextop"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// systemEntries are the server's own writes and what it refuses to write on
// its own account. Settling (S10) and verdicts (S14) are system writes: only
// the system principal makes them, and each must carry provenance
// (systemProvenance): a verdict names operations the log holds, and a
// settling names the evidence it settled on. A row no admitted operation
// accounts for (S13) is never recorded as the server's: the rebuild drops it,
// and it comes back only through a write admission judges.
func systemEntries() []matrixEntry {
	pg := []matrixBackend{backendPostgres}
	own := []effectReach{reachOwn}
	system := []principalKind{pSystem}
	return []matrixEntry{
		{
			ID: "S10.settle", Routes: []string{"Server.ContextSettler"},
			Writes: "a settling (context.establish)", System: true,
			Reaches: own, Backends: pg, Drive: driveS10Settle,
		},
		{
			ID: "S13.terms-seed", Routes: []string{"POST /api/v1/:ws/concepts/rebuild", "termslog.Log.Materialize"},
			Writes:  "a terms row no admitted operation accounts for, which the rebuild drops rather than record as the server's",
			Refuses: true, Principals: system,
			Reaches: own, Backends: pg, Drive: driveS13TermsSeed,
		},
		{
			ID: "S13.voice-seed", Routes: []string{"POST /api/v1/:ws/voice-profiles/rebuild", "voicelog.Log.Materialize"},
			Writes:  "a voice row no admitted operation accounts for, which the rebuild drops rather than record as the server's",
			Refuses: true, Principals: system,
			Reaches: own, Backends: pg, Drive: driveS13VoiceSeed,
		},
		{
			ID: "S14.verdict", Routes: []string{"admission.VerdictSegment"},
			Writes: "the verdict on a translator's pushed terms write", System: true,
			Reaches: own, Backends: pg, Drive: driveS14Verdict,
		},
	}
}

// systemResult closes a system cell: the invariant, and the provenance of
// every operation the server wrote on its own account.
func (env *matrixEnv) systemResult(t *testing.T, f *matrixFixture, out matrixOutcome) cellResult {
	t.Helper()
	res := env.result(t, f, out)
	res.Violations = append(res.Violations, env.systemProvenance(t, f)...)
	return res
}

// systemProvenance checks every operation the server wrote on its own account
// in the fixture's logs (a segment under its writer, with its mark, that no
// client pushed) against the closed set of system writes and their
// provenance, and every settling against the evidence it names.
func (env *matrixEnv) systemProvenance(t *testing.T, f *matrixFixture) []string {
	t.Helper()
	cos, ok := env.s.contextObjects()
	require.True(t, ok)
	var out []string
	for _, p := range []struct {
		id  string
		key workspace.ProjectKey
	}{{f.A, f.KeyA}, {f.B, f.KeyB}} {
		entries, err := termslog.ReadProjectLog(t.Context(), cos, p.id, p.key)
		require.NoError(t, err)
		held := map[string]termslog.Entry{}
		heldOps := map[string]workspace.Op{}
		for _, e := range entries {
			held[e.Op.ID] = e
			heldOps[e.Op.ID] = e.Op
		}
		for _, e := range entries {
			if e.Op.Kind == contextop.OpKindPrefix+string(contextop.KindEstablish) {
				var body struct {
					Because []string `json:"because"`
				}
				_ = json.Unmarshal(e.Op.Payload, &body)
				if len(body.Because) == 0 {
					out = append(out, fmt.Sprintf("%s: settling %s names no evidence", p.id, e.Op.ID))
				}
				for _, id := range body.Because {
					if _, ok := held[id]; !ok {
						out = append(out, fmt.Sprintf("%s: settling %s names evidence %s the log does not hold", p.id, e.Op.ID, id))
					}
				}
			}
			serverOwn := e.Writer == termslog.Writer && e.PushedBy.Server && !slices.Contains(f.pushed, e.Segment)
			if !serverOwn {
				continue
			}
			if !admission.SystemWrite(e) {
				out = append(out, fmt.Sprintf("%s: operation %s (%s) carries the server's mark and is no system write", p.id, e.Op.ID, e.Op.Kind))
				continue
			}
			switch e.Op.Kind {
			case workspace.OpGateVerdict:
				for _, id := range workspace.VerdictDemotes(e.Op) {
					named, ok := held[id]
					switch {
					case !ok:
						out = append(out, fmt.Sprintf("%s: verdict %s names %s, which the log does not hold", p.id, e.Op.ID, id))
					case named.PushedBy == (platstore.Pusher{}):
						out = append(out, fmt.Sprintf("%s: verdict %s judges %s, which no member pushed", p.id, e.Op.ID, id))
					}
				}
			case contextop.OpKindPrefix + string(contextop.KindEstablish):
				if !contextop.FollowsFromLog(t.Context(), e.Op, heldOps) {
					out = append(out, fmt.Sprintf("%s: settling %s does not follow from the log", p.id, e.Op.ID))
				}
			}
		}
	}
	return out
}

// driveS10Settle settles a suggestion a person pushed to project A.
func driveS10Settle(t *testing.T, env *matrixEnv, _ matrixCell) cellResult {
	f := env.fixture(t)
	d := newDesktop(t, f.KeyA)
	observed := d.observe(t, "use", "utilise")
	// A merge that preferred the suggestion is the evidence settling reads.
	_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: f.KeyA, Actor: optypes.Actor{Kind: optypes.ActorTool, Name: "settle-merged"}, Kind: contextop.KindSignal,
		Target: observed.ID, Signal: &contextop.Signal{Source: contextop.SignalMerge, Commit: "abc1234def", PR: 7, Preferred: 1},
	})
	require.NoError(t, err)
	r := &routeRemote{h: env.s.GetEcho(), base: "/api/v1/test/" + f.A + "/context/objects", bearer: env.owner}
	require.NoError(t, r.Put(t.Context(), d.push(t)...))

	settler, err := env.s.ContextSettler(f.A)
	require.NoError(t, err)
	settled, err := settler.Settle(t.Context(), contextop.Filter{})
	require.NoError(t, err)
	if len(settled) == 0 {
		return env.systemResult(t, f, outRefused)
	}
	return env.systemResult(t, f, outAdmitted)
}

// driveS13TermsSeed writes a concept limited to project A straight to the
// rows, as the server wrote them before every write was recorded, and has the
// rebuild bring the rows to the logs. Nothing records the row in a log on the
// server's account, and the rebuild drops it.
func driveS13TermsSeed(t *testing.T, env *matrixEnv, _ matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-seed-" + env.cellSuffix()
	f.concepts = append(f.concepts, id)
	rows, err := sqlterms.NewPostgresStoreFromDB(env.cs.DB(), storekeytest.Key(t, "test"))
	require.NoError(t, err)
	c := mxConcept(id, "seeded")
	termscope.Limit(&c, f.A)
	require.NoError(t, rows.AddConcept(t.Context(), c))

	rec := memoryReq(t, env.s, http.MethodPost, "/api/v1/test/concepts/rebuild", env.owner, "")
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	if env.logPuts(t, f.A, f.KeyA, func(op workspace.Op) bool {
		ch, err := projector.TermsChangeOf(t.Context(), nil, op)
		return err == nil && slices.ContainsFunc(ch.PutConcepts, func(c termtypes.Concept) bool { return c.ID == id })
	}) {
		return env.systemResult(t, f, outAdmitted)
	}
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	if _, held, err := tb.GetConcept(t.Context(), id); err == nil && held {
		res := env.systemResult(t, f, outAdmitted)
		res.Violations = append(res.Violations, "concept "+id+" stands in the rows and no admitted operation accounts for it")
		return res
	}
	return env.systemResult(t, f, outRefused)
}

// driveS13VoiceSeed writes a voice profile straight to the rows, as the
// server wrote them before every write was recorded, and has the rebuild
// bring the rows to the logs. Nothing records the profile in a log on the
// server's account, and the rebuild drops it.
func driveS13VoiceSeed(t *testing.T, env *matrixEnv, _ matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-vseed-" + env.cellSuffix()
	f.voices = append(f.voices, id)
	vs, ok := env.s.VoiceStore.(*bvoice.PostgresVoiceStore)
	require.True(t, ok)
	require.NoError(t, vs.CreateProfile(t.Context(), &coreprofile.VoiceProfile{
		ID: id, Name: id, Scope: "test-ws", Description: "seeded",
	}))
	rec := memoryReq(t, env.s, http.MethodPost, "/api/v1/test/voice-profiles/rebuild", env.owner, "")
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	if env.logPuts(t, f.A, f.KeyA, func(op workspace.Op) bool {
		return op.Kind == projector.KindVoice && slices.Contains(projectorVoiceIDs(t, op), id)
	}) {
		return env.systemResult(t, f, outAdmitted)
	}
	if held, err := vs.InWorkspace("test-ws").GetProfile(t.Context(), id); err == nil && held != nil {
		res := env.systemResult(t, f, outAdmitted)
		res.Violations = append(res.Violations, "voice profile "+id+" stands in the rows and no admitted operation accounts for it")
		return res
	}
	return env.systemResult(t, f, outRefused)
}

// projectorVoiceIDs lists the profiles a voice write puts.
func projectorVoiceIDs(t *testing.T, op workspace.Op) []string {
	t.Helper()
	var body struct {
		Steps []struct {
			Create []*coreprofile.VoiceProfile `json:"create_profiles"`
			Update []*coreprofile.VoiceProfile `json:"update_profiles"`
		} `json:"steps"`
	}
	_ = json.Unmarshal(op.Payload, &body)
	var ids []string
	for _, s := range body.Steps {
		for _, p := range slices.Concat(s.Create, s.Update) {
			ids = append(ids, p.ID, p.Name)
		}
	}
	return ids
}

// logPuts reports whether the server's own segment of a project's log holds
// an operation matching put.
func (env *matrixEnv) logPuts(t *testing.T, projectID string, key workspace.ProjectKey, put func(workspace.Op) bool) bool {
	t.Helper()
	cos, _ := env.s.contextObjects()
	entries, err := termslog.ReadProjectLog(t.Context(), cos, projectID, key)
	require.NoError(t, err)
	for _, e := range entries {
		if e.Writer == termslog.Writer && put(e.Op) {
			return true
		}
	}
	return false
}

// driveS14Verdict has a translator push a terms write to project A, on which
// the server records its verdict.
func driveS14Verdict(t *testing.T, env *matrixEnv, _ matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-verdict-" + env.cellSuffix()
	f.concepts = append(f.concepts, id)
	op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"},
		projector.TermsChange{PutConcepts: []termtypes.Concept{mxConcept(id, "edited")}}))
	accepted, body := env.pushOps(t, pTranslator, f, f.A, "mxkapi", op)
	require.True(t, accepted, body)
	if !env.judgedByVerdict(t, f, f.A, f.KeyA, op.ID) {
		return env.systemResult(t, f, outRefused)
	}
	return env.systemResult(t, f, outAdmitted)
}
