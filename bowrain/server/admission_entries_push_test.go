package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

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
)

// pushCommitEntries are the push commit: its ledger part (S2), terms part
// (S3), and the governance writes its ledger part carries (S4, and S12 for
// one that changes a recipe setting). Each cell commits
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
			// A project in no workspace has no terms, so a claim token's
			// terms part is refused.
			Writes: "a concept created by the commit's terms part", Submit: commit | platauth.PermManageTerms, Govern: platauth.PermManageTerms,
			Reaches: []effectReach{reachOwn, reachOther, reachWorkspace}, Backends: pg,
			Drive: driveS3Terms,
		},
		{
			ID: "S4.governance", Routes: pushCommitRoutes,
			Writes: "a governance write in the ledger part", Submit: commit, Govern: platauth.PermManageProject,
			Claim:   true,
			Reaches: []effectReach{reachOwn, reachOther}, Backends: pg,
			Drive: driveS4Governance,
		},
		{
			ID: "S12.tighten", Routes: pushCommitRoutes,
			Writes: "a governance write that tightens a recipe setting", Submit: commit, Govern: platauth.PermManageProject,
			Claim:   true,
			Reaches: []effectReach{reachOwn}, Backends: pg,
			Drive: driveS12(false),
		},
		{
			ID: "S12.loosen", Routes: pushCommitRoutes,
			Writes: "a governance write that loosens a recipe setting", Submit: commit, Govern: platauth.PermManageProject,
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
		projector.TermsChange{PutConcepts: []termtypes.Concept{mxConcept(id, "edited")}}))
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
		projector.TermsChange{PutConcepts: []termtypes.Concept{mxConcept(id, "edited")}}))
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

// commitGovernance commits a governance write of g as one segment of the
// ledger part, to a project as a principal, with a verdict naming it beside
// it for a forged verdict. It returns the commit's status and the write's id.
func (env *matrixEnv) commitGovernance(t *testing.T, p principalKind, f *matrixFixture, projectID string, key workspace.ProjectKey, g projector.Governance) (int, string) {
	t.Helper()
	op := newOp(t)(projector.GovernanceWrite(key, time.Now(), projector.Origin{By: "push"}, g))
	ops := []workspace.Op{op}
	if p == pForgedVerdict {
		ops = append(ops, newOp(t)(workspace.GateVerdict(key, time.Now(), []string{op.ID})))
	}
	return env.commitOps(t, p, f, projectID, pushedWriter(p), ops...), op.ID
}

// governanceOutcome reads what became of a governance write a cell
// committed: in force when the projection follows it, a suggestion when the
// server's verdict names it.
func (env *matrixEnv) governanceOutcome(t *testing.T, f *matrixFixture, status int, projectID string, key workspace.ProjectKey, opID string, inForce bool) cellResult {
	t.Helper()
	switch {
	case routeOutcome(status) == outRefused && inForce:
		return env.result(t, f, outAdmitted, "the commit was refused and its governance write is in force")
	case routeOutcome(status) == outRefused:
		return env.result(t, f, outRefused)
	case inForce:
		return env.result(t, f, outAdmitted)
	case !env.judgedByVerdict(t, f, projectID, key, opID):
		return env.result(t, f, outSuggested, "governance write "+opID+" was accepted, is not in force, and no verdict names it")
	}
	return env.result(t, f, outSuggested)
}

// driveS4Governance commits a governance write to project A or B.
func driveS4Governance(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	pid, key := f.A, f.KeyA
	if c.Reach == reachOther {
		pid, key = f.B, f.KeyB
	}
	doc := governanceDoc(t, 10, "house")
	status, opID := env.commitGovernance(t, c.Principal, f, pid, key, projector.Governance{Document: doc})
	held, err := env.s.ContentStore.(platstore.GovernanceReader).GetProjectGovernance(t.Context(), pid, "main")
	require.NoError(t, err)
	inForce := held != nil && held.Digest == project.GovernanceDigest(doc)
	return env.governanceOutcome(t, f, status, pid, key, opID, inForce)
}

// driveS12 commits a governance write that tightens the project's converge
// policy, or, after the owner tightened it, one that loosens it again over
// the owner's write. Either is one governance write: whether it tightens or
// loosens makes no difference to who may make it.
func driveS12(loosen bool) func(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	return func(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
		f := env.fixture(t)
		doc := governanceDoc(t, 10, "house")
		want, base := platstore.ConvergePolicyManual, ""
		if loosen {
			status, id := env.commitGovernance(t, pAdmin, f, f.A, f.KeyA, projector.Governance{
				Document: doc, Settings: map[string]string{venue.SettingConvergePolicy: platstore.ConvergePolicyManual},
			})
			require.Less(t, status, 300)
			require.Equal(t, platstore.ConvergePolicyManual, env.convergePolicy(t, f.A), "the owner tightened it")
			want, base = platstore.ConvergePolicyOnPush, id
		}
		before := env.convergePolicy(t, f.A)
		status, opID := env.commitGovernance(t, c.Principal, f, f.A, f.KeyA, projector.Governance{
			Document: doc, Settings: map[string]string{venue.SettingConvergePolicy: want}, Base: base,
		})
		after := env.convergePolicy(t, f.A)
		return env.governanceOutcome(t, f, status, f.A, f.KeyA, opID, after == want && before != want)
	}
}

// convergePolicy reads a project's converge policy.
func (env *matrixEnv) convergePolicy(t *testing.T, projectID string) string {
	t.Helper()
	p, err := env.s.ContentStore.GetProject(context.WithoutCancel(t.Context()), projectID)
	require.NoError(t, err)
	return platstore.RecipeSettingsOf(p)[venue.SettingConvergePolicy]
}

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
	gate := func(wsID string) termslog.Principals { return principals.PusherPrincipals(wsID) }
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
			EventBus: env.s.EventBus,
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
