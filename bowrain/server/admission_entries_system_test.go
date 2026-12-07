package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termslog"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/contextop"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

// systemEntries are the server's own writes: settling (S10), seeds (S13) and
// verdicts (S14). Only the system principal makes them, and each must carry
// provenance (systemProvenance): a verdict names operations the log holds, a
// settling names the evidence it settled on, and a seed names the row it
// reproduces.
func systemEntries() []matrixEntry {
	pg := []matrixBackend{backendPostgres}
	own := []effectReach{reachOwn}
	return []matrixEntry{
		{
			ID: "S10.settle", Routes: []string{"Server.ContextSettler"},
			Writes: "a settling (context.establish)", System: true,
			Reaches: own, Backends: pg, Drive: driveS10Settle,
		},
		{
			ID: "S13.terms-seed", Routes: []string{"termslog.AppendServerSegment"},
			Writes: "a terms row the logs did not hold, seeded into a project's log", System: true,
			Reaches: own, Backends: pg, Drive: driveS13TermsSeed,
		},
		{
			ID: "S13.voice-seed", Routes: []string{"voicelog.Log.Seed"},
			Writes: "a voice row the logs did not hold, seeded into a project's log", System: true,
			Reaches: own, Backends: pg, Drive: driveS13VoiceSeed,
		},
		{
			ID: "S14.verdict", Routes: []string{"termslog.RecordVerdicts"},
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
// in the fixture's logs (a segment under its writer, with no pusher, that no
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
		for _, e := range entries {
			held[e.Op.ID] = e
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
			serverOwn := e.Writer == termslog.Writer && e.PushedBy == (platstore.Pusher{}) && !slices.Contains(f.pushed, e.Segment)
			if !serverOwn {
				continue
			}
			if e.Op.Kind == workspace.OpGateVerdict {
				for _, id := range workspace.VerdictDemotes(e.Op) {
					named, ok := held[id]
					switch {
					case !ok:
						out = append(out, fmt.Sprintf("%s: verdict %s names %s, which the log does not hold", p.id, e.Op.ID, id))
					case named.PushedBy == (platstore.Pusher{}):
						out = append(out, fmt.Sprintf("%s: verdict %s judges %s, which no member pushed", p.id, e.Op.ID, id))
					}
				}
				continue
			}
			var body struct {
				Origin projector.Origin `json:"origin"`
			}
			_ = json.Unmarshal(e.Op.Payload, &body)
			if body.Origin.By != termslog.OriginSeed {
				out = append(out, fmt.Sprintf("%s: operation %s (%s, by %q) stands as the server's own and is no system write", p.id, e.Op.ID, e.Op.Kind, body.Origin.By))
				continue
			}
			// A seed is admitted only as the copy of a row it names, with the
			// row's digest; until seeds carry it, nothing ties one to a row.
			if body.Origin.Source == "" {
				out = append(out, fmt.Sprintf("%s: seed %s (%s) names no row and digest it reproduces", p.id, e.Op.ID, e.Op.Kind))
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
		Project: f.KeyA, Actor: contextop.Actor{Kind: contextop.ActorTool, Name: "settle-merged"}, Kind: contextop.KindSignal,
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
// rows, as the server wrote them before every write was recorded, and has
// the rebuild seed it into A's log.
func driveS13TermsSeed(t *testing.T, env *matrixEnv, _ matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-seed-" + env.cellSuffix()
	f.concepts = append(f.concepts, id)
	rows, err := sqlterms.NewPostgresStoreFromDB(env.cs.DB(), "test")
	require.NoError(t, err)
	c := mxConcept(id, "seeded")
	termscope.Limit(&c, f.A)
	require.NoError(t, rows.AddConcept(t.Context(), c))

	rec := memoryReq(t, env.s, http.MethodPost, "/api/v1/test/concepts/rebuild", env.owner, "")
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	if !env.logPuts(t, f.A, f.KeyA, func(op workspace.Op) bool {
		ch, err := projector.TermsChangeOf(t.Context(), nil, op)
		return err == nil && slices.ContainsFunc(ch.PutConcepts, func(c terms.Concept) bool { return c.ID == id })
	}) {
		return env.systemResult(t, f, outRefused)
	}
	return env.systemResult(t, f, outAdmitted)
}

// driveS13VoiceSeed puts a voice profile in voice_profiles_legacy and has the
// startup pass seed it into the bound projects' logs.
func driveS13VoiceSeed(t *testing.T, env *matrixEnv, _ matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-vseed-" + env.cellSuffix()
	f.voices = append(f.voices, id)
	vs, ok := env.s.VoiceStore.(*bvoice.PostgresVoiceStore)
	require.True(t, ok)
	now := time.Now().UTC()
	require.NoError(t, vs.CreateProfile(t.Context(), &coreprofile.VoiceProfile{
		ID: id, Name: id, Scope: "test-ws", Description: "seeded", Version: 1, CreatedAt: now, UpdatedAt: now,
	}))
	// The rows a server kept before profile ids were name slugs, which the
	// startup pass seeds into the bound projects' logs.
	db := env.cs.DB()
	_, err := db.ExecContext(t.Context(), `CREATE TABLE IF NOT EXISTS voice_profiles_legacy AS SELECT * FROM voice_profiles WHERE false`)
	require.NoError(t, err)
	const cols = `id, workspace_id, name, description, tone, style, examples, locales, channels, personas,
		autonomy, constraints, min_score, version, created_at, updated_at, created_by, updated_by`
	_, err = db.ExecContext(t.Context(), `INSERT INTO voice_profiles_legacy (`+cols+`) SELECT `+cols+` FROM voice_profiles WHERE id = $1`, id)
	require.NoError(t, err)
	_, err = db.ExecContext(t.Context(), `DELETE FROM voice_profiles WHERE id = $1`, id)
	require.NoError(t, err)
	env.s.seedLegacyVoice()
	if !env.logPuts(t, f.A, f.KeyA, func(op workspace.Op) bool {
		return op.Kind == projector.KindVoice && slices.Contains(projectorVoiceIDs(t, op), id)
	}) {
		return env.systemResult(t, f, outRefused)
	}
	return env.systemResult(t, f, outAdmitted)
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
		projector.TermsChange{PutConcepts: []terms.Concept{mxConcept(id, "edited")}}))
	accepted, body := env.pushOps(t, pTranslator, f, f.A, "mxkapi", op)
	require.True(t, accepted, body)
	if !env.judgedByVerdict(t, f, f.A, f.KeyA, op.ID) {
		return env.systemResult(t, f, outRefused)
	}
	return env.systemResult(t, f, outAdmitted)
}
