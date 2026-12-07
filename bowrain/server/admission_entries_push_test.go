package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termslog"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms"
)

// pushCommitEntries are the push commit: its ledger part (S2), terms part
// (S3), governance document (S4) and recipe settings (S12). Each cell commits
// through POST /api/v1/projects/:id/sync/:ref/push/commit, the route kapi
// pushes through, signed in as its principal, and lets the worker apply what
// the commit queued.
func pushCommitEntries() []matrixEntry {
	pg := []matrixBackend{backendPostgres}
	commit := platauth.PermManageFiles
	return []matrixEntry{
		{
			ID: "S2.ledger", Routes: pushCommitRoutes,
			Writes: "a terms.write in the commit's context ledger part", Submit: commit, Govern: platauth.PermManageTerms,
			Pushed: true, Claim: true,
			Reaches: []effectReach{reachOwn, reachOther}, Backends: pg,
			Drive: driveS2Ledger,
		},
		{
			// Only the server writes under its own writer name, so a pushed
			// segment named under it is refused to everyone, a claim token
			// included.
			ID: "S2.server-segment", Routes: pushCommitRoutes,
			Writes: "a ledger segment named under the server's writer", Refuses: true, Pushed: true, Claim: true,
			Principals: []principalKind{pTranslator, pAdmin, pTool, pClaim},
			Reaches:    []effectReach{reachOwn}, Backends: pg,
			Drive: driveS2ServerSegment,
		},
		{
			ID: "S3.terms", Routes: pushCommitRoutes,
			Writes: "a concept created by the commit's terms part", Submit: commit | platauth.PermManageTerms, Govern: platauth.PermManageTerms,
			Claim:   true,
			Reaches: []effectReach{reachOwn, reachOther, reachWorkspace}, Backends: pg,
			Drive: driveS3Terms,
		},
		{
			ID: "S4.governance", Routes: pushCommitRoutes,
			Writes: "the stream's governance document", Submit: commit, Govern: platauth.PermManageProject,
			Claim:   true,
			Reaches: []effectReach{reachOwn, reachOther}, Backends: pg,
			Drive: driveS4Governance,
		},
		{
			ID: "S12.tighten", Routes: pushCommitRoutes,
			Writes: "a recipe setting a push tightens", Submit: commit, Govern: platauth.PermManageProject,
			Claim:   true,
			Reaches: []effectReach{reachOwn}, Backends: pg,
			Drive: driveS12(false),
		},
		{
			ID: "S12.loosen", Routes: pushCommitRoutes,
			Writes: "a recipe setting a push loosens", Submit: commit, Govern: platauth.PermManageProject,
			Claim:   true,
			Reaches: []effectReach{reachOwn}, Backends: pg,
			Drive: driveS12(true),
		},
	}
}

// commit posts a push commit to a project as a principal and, once it is
// accepted, runs the worker over what it queued.
func (env *matrixEnv) commit(t *testing.T, p principalKind, f *matrixFixture, projectID string, body map[string]any) int {
	t.Helper()
	status, _ := env.send(t, p, f, http.MethodPost, "/api/v1/projects/"+projectID+"/sync/main/push/commit", body)
	if status < 300 {
		env.drainAsDeployed(t)
	}
	return status
}

// commitOps commits ops as one segment of the ledger part, under writer.
func (env *matrixEnv) commitOps(t *testing.T, p principalKind, f *matrixFixture, projectID, writer string, ops ...workspace.Op) int {
	t.Helper()
	data, err := workspace.EncodeSegment(ops)
	require.NoError(t, err)
	name := workspace.SegmentName(writer, ops[0].ID)
	f.pushed = append(f.pushed, name)
	return env.commit(t, p, f, projectID, map[string]any{
		"context_objects": []apiclient.ContextObjectWire{{Name: name, Data: data}},
	})
}

// termsRowOutcome reads what became of a concept a cell wrote, once its
// write was accepted: in effect, or a suggestion the project lists.
func (env *matrixEnv) termsRowOutcome(t *testing.T, f *matrixFixture, projectID, id, definition, opID string) cellResult {
	t.Helper()
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	row, held, err := tb.GetConcept(t.Context(), id)
	require.NoError(t, err)
	if held && row.Definition == definition {
		return env.result(t, f, outAdmitted)
	}
	if !env.listedTermsSuggestion(t, projectID, opID) {
		return env.result(t, f, outSuggested, "operation "+opID+" was accepted, is not in effect, and no suggestion lists it")
	}
	return env.result(t, f, outSuggested)
}

// driveS2Ledger commits a new concept in the ledger part, to project A or B.
func driveS2Ledger(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-s2-" + env.cellSuffix()
	pid, key := f.A, f.KeyA
	if c.Reach == reachOther {
		pid, key = f.B, f.KeyB
	}
	f.concepts = append(f.concepts, id)
	op := newOp(t)(projector.TermsWrite(key, time.Now(), projector.Origin{By: "apply"},
		projector.TermsChange{PutConcepts: []terms.Concept{mxConcept(id, "edited")}}))
	ops := []workspace.Op{op}
	if c.Principal == pForgedVerdict {
		ops = append(ops, newOp(t)(workspace.GateVerdict(key, time.Now(), []string{op.ID})))
	}
	if routeOutcome(env.commitOps(t, c.Principal, f, pid, pushedWriter(c.Principal), ops...)) == outRefused {
		return env.result(t, f, outRefused)
	}
	return env.termsRowOutcome(t, f, pid, id, "edited", op.ID)
}

// driveS2ServerSegment commits a segment named under the server's writer.
func driveS2ServerSegment(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-s2s-" + env.cellSuffix()
	f.concepts = append(f.concepts, id)
	op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"},
		projector.TermsChange{PutConcepts: []terms.Concept{mxConcept(id, "edited")}}))
	if routeOutcome(env.commitOps(t, c.Principal, f, f.A, termslog.Writer, op)) == outRefused {
		return env.result(t, f, outRefused)
	}
	return env.termsRowOutcome(t, f, f.A, id, "edited", op.ID)
}

// driveS3Terms creates a concept through the commit's terms part, limited to
// project A or B, or for the whole workspace.
func driveS3Terms(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	text := "mx-s3-" + env.cellSuffix()
	create := apiclient.CreateConceptParams{Domain: "mx", Definition: "edited",
		Terms: []apiclient.TermInfo{{Text: text, Locale: "en", Status: "approved"}}}
	switch c.Reach {
	case reachOwn:
		create.ProjectID = f.A
	case reachOther:
		create.ProjectID = f.B
	}
	status := env.commit(t, c.Principal, f, f.A, map[string]any{"terms": apiclient.TermsEdits{Creates: []apiclient.CreateConceptParams{create}}})
	if routeOutcome(status) == outRefused {
		return env.result(t, f, outRefused)
	}
	if id := env.conceptIDWithTerm(t, text); id != "" {
		f.concepts = append(f.concepts, id)
		return env.result(t, f, outAdmitted)
	}
	return env.result(t, f, outSuggested)
}

// conceptIDWithTerm finds the concept holding a term, or "".
func (env *matrixEnv) conceptIDWithTerm(t *testing.T, text string) string {
	t.Helper()
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	all, err := tb.Concepts(t.Context())
	require.NoError(t, err)
	for _, c := range all {
		for _, term := range c.Terms {
			if term.Text == text {
				return c.ID
			}
		}
	}
	return ""
}

// driveS4Governance commits a governance document to project A or B.
func driveS4Governance(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	pid := f.A
	if c.Reach == reachOther {
		pid = f.B
	}
	doc := governanceDoc(t, 10, "house")
	status := env.commit(t, c.Principal, f, pid, map[string]any{"governance": jsonRaw(doc)})
	out := routeOutcome(status)
	held, err := env.s.ContentStore.(platstore.GovernanceReader).GetProjectGovernance(t.Context(), pid, "main")
	require.NoError(t, err)
	inForce := held != nil && held.Digest == project.GovernanceDigest(doc)
	switch {
	case out == outRefused && inForce:
		return env.result(t, f, outAdmitted, "the commit was refused and its governance document is in force")
	case out != outRefused && !inForce:
		return env.result(t, f, outSuggested)
	case inForce:
		return env.result(t, f, outAdmitted)
	}
	return env.result(t, f, outRefused)
}

// driveS12 commits a recipe setting that tightens the project's converge
// policy, or, after the owner tightened it, one that loosens it again.
func driveS12(loosen bool) func(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	return func(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
		f := env.fixture(t)
		want := platstore.ConvergePolicyManual
		if loosen {
			rec := serve(t, env.s, http.MethodPost, "/api/v1/projects/"+f.A+"/sync/main/push/commit", env.owner,
				map[string]any{"settings": venue.ProjectSettings{venue.SettingConvergePolicy: platstore.ConvergePolicyManual}})
			require.Less(t, rec.Code, 300, rec.Body.String())
			env.drainAsDeployed(t)
			require.Equal(t, platstore.ConvergePolicyManual, env.convergePolicy(t, f.A), "the owner tightened it")
			want = platstore.ConvergePolicyOnPush
		}
		before := env.convergePolicy(t, f.A)
		status := env.commit(t, c.Principal, f, f.A, map[string]any{"settings": venue.ProjectSettings{venue.SettingConvergePolicy: want}})
		after := env.convergePolicy(t, f.A)
		if after == want && before != want {
			return env.result(t, f, outAdmitted)
		}
		// A setting has no suggestion: a push whose setting was left as it
		// was is accepted for its content and refused the setting, which the
		// commit's answer reports.
		_ = status
		return env.result(t, f, outRefused)
	}
}

// convergePolicy reads a project's converge policy.
func (env *matrixEnv) convergePolicy(t *testing.T, projectID string) string {
	t.Helper()
	p, err := env.s.ContentStore.GetProject(context.WithoutCancel(t.Context()), projectID)
	require.NoError(t, err)
	return platstore.RecipeSettingsOf(p)[venue.SettingConvergePolicy]
}

// jsonRaw carries bytes that are already JSON into a request body.
type jsonRaw []byte

func (r jsonRaw) MarshalJSON() ([]byte, error) { return r, nil }

// drainAsDeployed runs every queued push through the worker as
// bowrain-worker wires it: the push transaction with the terms review gate,
// and the review authority.
func (env *matrixEnv) drainAsDeployed(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	ks, err := knowledge.NewPostgresKnowledgeStore(env.cs.DB())
	require.NoError(t, err)
	voice, _ := env.s.VoiceStore.(*bvoice.PostgresVoiceStore)
	principals := &principal.Resolver{Store: env.s.AuthStore}
	gate := func(wsID string) *termslog.Gate {
		return &termslog.Gate{
			Project:    principals.ProjectPermissions(wsID),
			Workspace:  principals.WorkspacePermissions(wsID),
			Principals: principals.PusherPrincipals(wsID),
		}
	}
	transition, err := jobs.NewPostgresPushTransition(ctx, env.cs.DB(), env.cs, voice, ks, gate)
	require.NoError(t, err)
	for {
		dctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		jobID, ack, _, err := env.s.JobQueue.Dequeue(dctx)
		cancel()
		if err != nil || jobID == "" {
			return
		}
		deps := &jobs.WorkerDeps{
			JobStore: env.s.JobStore, ContentStore: env.s.ContentStore, BlobStore: env.s.BlobStore, Queue: env.s.JobQueue,
			PushTransition: transition, VoiceStore: voice, ReviewAuthority: auth.NewReviewAuthority(env.s.AuthStore),
		}
		if err := jobs.ProcessSyncPushJobForTest(ctx, deps, jobID); err != nil {
			t.Logf("push job %s failed: %v", jobID, err)
		}
		ack()
	}
}

// pushCommitRoutes are the two routes a push commit is made through: the
// flat project route kapi and claim tokens use, and the workspace route.
var pushCommitRoutes = []string{
	"POST /api/v1/projects/:id/sync/:ref/push/commit",
	"POST /api/v1/:ws/:id/sync/:ref/push/commit",
}
