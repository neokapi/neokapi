package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/facetest"
)

// localEntries are kapi's entry points: context operations (L1), change sets
// (L2), projector writes (L3) and pull from a governed remote (L4).
//
// A checkout has no member roles: its principal is the actor the surface
// names. A person decides; a tool records evidence and suggestions; a write
// that names no actor is refused. The matrix runs the manager as a person,
// the tool token as a tool, and the unattributed principal as a write naming
// no actor.
func localEntries() []matrixEntry {
	local := []matrixBackend{backendLocal}
	actors := []principalKind{pManager, pTool, pUnattributed}
	return []matrixEntry{
		{
			ID: "L1.keep", Routes: []string{"host.App.KeepContextOperation", "contextop.Ledger.Append"},
			Writes: "a kept term rule suggestion in a checkout", Local: true,
			Reaches: []effectReach{reachOwn, reachWorkspace}, Backends: local, Principals: actors,
			Drive: driveL1Keep,
		},
		{
			ID: "L2.term", Routes: []string{"host.App.ApplyChangesJSON", "host.ChangePolicy.Permit"},
			Writes: "a term upserted by a change set", Local: true,
			Reaches: []effectReach{reachOwn}, Backends: local, Principals: actors,
			Drive: driveL2Term,
		},
		{
			ID: "L3.projector", Routes: []string{"projector.Terms.AddConcept"},
			Writes: "a terms write through the projector, which names no actor", Local: true,
			Reaches: []effectReach{reachOwn}, Backends: local, Principals: []principalKind{pUnattributed},
			Drive: driveL3Projector,
		},
		{
			// A governed operation stored without passing admission, pulled
			// into a checkout. The principal is whoever the stored segment's
			// stamp names; no reader judges it by them, so the checkout keeps
			// it as a suggestion until an admitted marker names it.
			ID: "L4.pull", Routes: []string{"workspace.Sync.Pull"},
			Writes: "a pulled terms write the server never judged", Govern: platauth.PermManageTerms, Unjudged: true,
			Reaches: []effectReach{reachOwn}, Backends: []matrixBackend{backendPostgres},
			Principals: []principalKind{pViewer, pTranslator, pManager, pAdmin, pTool},
			Drive:      driveL4Pull,
		},
	}
}

// localActor is the actor a checkout's surface names for a principal.
func localActor(p principalKind) optypes.Actor {
	switch p {
	case pManager:
		return optypes.Actor{Kind: optypes.ActorPerson, Name: matrixManager}
	case pTool:
		return optypes.Actor{Kind: optypes.ActorTool, Name: "matrix-tool"}
	}
	return optypes.Actor{}
}

// localCheckout opens a checkout of the fixture project in a data root of
// the cell's own.
func localCheckout(t *testing.T) (*host.App, facetest.Project) {
	t.Helper()
	devenvtest.AnotherDataRoot(t)
	p := facetest.Write(t)
	a := &host.App{}
	a.InitRegistries()
	t.Cleanup(a.Shutdown)
	return a, p
}

// heldOps names the operations a checkout's log holds now.
func heldOps(t *testing.T, a *host.App, p facetest.Project) map[string]bool {
	t.Helper()
	ops, err := a.ContextOperations(t.Context(), host.ContextLogRequest{Project: p.Recipe})
	require.NoError(t, err)
	out := map[string]bool{}
	for _, op := range ops.Operations {
		out[op.ID] = true
	}
	return out
}

// verifyLocal is the admission invariant on a checkout: every operation the
// cell recorded that establishes or sets aside a rule, and is not demoted,
// was made by a named person. before names the operations the fixture
// recorded first.
func verifyLocal(t *testing.T, a *host.App, p facetest.Project, before map[string]bool) []string {
	t.Helper()
	ops, err := a.ContextOperations(t.Context(), host.ContextLogRequest{Project: p.Recipe})
	require.NoError(t, err)
	var out []string
	for _, op := range ops.Operations {
		if before[op.ID] {
			continue
		}
		switch op.Kind {
		case contextop.KindKeep, contextop.KindDrop, contextop.KindImport, contextop.KindEdit, contextop.KindWiden, contextop.KindReset:
		default:
			continue
		}
		if op.Demoted {
			continue
		}
		if op.Actor.Kind != optypes.ActorPerson || op.Actor.Name == "" {
			out = append(out, fmt.Sprintf("operation %s (%s) stands by %s, who is no named person", op.ID, op.Kind, op.Actor))
		}
	}
	return out
}

// driveL1Keep keeps an agent's term rule suggestion through the host, as
// `kapi context review --keep` and the desktop feed do.
func driveL1Keep(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	ctx := t.Context()
	a, p := localCheckout(t)
	rule, err := a.RecordContextObservation(ctx, host.ContextObserveRequest{
		Actor:   optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s-matrix"},
		Project: p.Recipe, Term: "Reuse", InsteadOf: []string{"recycling"},
		Evidence: []optypes.Evidence{{Path: "docs/guide.md", Quote: "Reuse comes from the content memory."}},
	})
	require.NoError(t, err)
	before := heldOps(t, a, p)
	req := host.ContextKeepRequest{Actor: localActor(c.Principal), Project: p.Recipe, ID: rule.ID}
	if c.Reach == reachWorkspace {
		req.WidenTo = "workspace"
	}
	_, err = a.KeepContextOperation(ctx, req)
	if errors.Is(err, contextop.ErrRefused) {
		return cellResult{Outcome: outRefused, Violations: verifyLocal(t, a, p, before)}
	}
	require.NoError(t, err)
	out := outSuggested
	ops, err := a.ContextOperations(ctx, host.ContextLogRequest{Project: p.Recipe})
	require.NoError(t, err)
	for _, op := range ops.Operations {
		if op.ID == rule.ID && op.Status == optypes.StatusEstablished {
			out = outAdmitted
		}
	}
	return cellResult{Outcome: out, Violations: verifyLocal(t, a, p, before)}
}

// driveL2Term sends a change set upserting a term, as `kapi apply` and the
// MCP edit tools do. The unattributed principal sends it with no actor.
func driveL2Term(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	ctx := t.Context()
	a, p := localCheckout(t)
	before := heldOps(t, a, p)
	options := map[string]any{"project": p.Recipe}
	if actor := localActor(c.Principal); actor.Kind != "" {
		options["actor"] = change.Actor{Kind: change.ActorKind(actor.Kind), Name: actor.Name}
	}
	set, err := json.Marshal(map[string]any{"ops": []any{map[string]any{
		"op": "term", "action": "upsert", "term": "mxhandbook", "replacement": "handbook", "locale": "en", "status": "forbidden",
	}}})
	require.NoError(t, err)
	opts, err := json.Marshal(options)
	require.NoError(t, err)
	raw, err := a.ApplyChangesJSON(ctx, "matrix", set, opts)
	require.NoError(t, err)
	var res change.Result
	require.NoError(t, json.Unmarshal(raw, &res), string(raw))
	if res.Status != change.SetApplied {
		return cellResult{Outcome: outRefused, Violations: verifyLocal(t, a, p, before)}
	}
	// An applied set may have kept the term as a suggestion: the edit it
	// recorded is demoted and nothing reached the terms store.
	out := outAdmitted
	ops, err := a.ContextOperations(ctx, host.ContextLogRequest{Project: p.Recipe})
	require.NoError(t, err)
	for _, op := range ops.Operations {
		if !before[op.ID] && op.Kind == contextop.KindEdit && op.Demoted {
			out = outSuggested
		}
	}
	return cellResult{Outcome: out, Violations: verifyLocal(t, a, p, before)}
}

// driveL3Projector writes a concept through the checkout's projector, which
// every surface that writes a store calls, and which takes no actor.
func driveL3Projector(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	ctx := t.Context()
	a, p := localCheckout(t)
	w, err := a.Projector(ctx, p.Root)
	require.NoError(t, err)
	before := heldOps(t, a, p)
	err = w.Terms().AddConcept(ctx, termtypes.Concept{ID: "mx-l3", Definition: "edited",
		Terms: []termtypes.Term{{Text: "mx-l3", Locale: "en"}}})
	if err != nil {
		return cellResult{Outcome: outRefused}
	}
	return cellResult{Outcome: outAdmitted, Violations: verifyLocal(t, a, p, before)}
}

// l4Pusher is the stamp of a segment the server stored for a principal.
func (env *matrixEnv) l4Pusher(p principalKind) platstore.Pusher {
	switch p {
	case pViewer:
		return platstore.Member(matrixViewer)
	case pTranslator:
		return platstore.Member(matrixTranslator)
	case pManager:
		return platstore.Member(matrixManager)
	case pAdmin:
		return platstore.Member(matrixAdmin)
	case pTool:
		return platstore.Pusher{UserID: matrixOwner, Tool: env.toolName, TokenID: "mx-tool-token"}
	}
	return platstore.Pusher{}
}

// driveL4Pull stores a terms write under the principal's stamp, with no
// judgement, and pulls the project into a checkout.
func driveL4Pull(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	ctx := t.Context()
	f := env.fixture(t)
	id := "mx-l4-" + env.cellSuffix()
	f.concepts = append(f.concepts, id)
	op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"},
		projector.TermsChange{PutConcepts: []termtypes.Concept{mxConcept(id, "edited")}}))
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	require.NoError(t, env.cs.PutContextObjects(ctx, f.A, env.l4Pusher(c.Principal),
		[]platstore.ContextObject{{Name: workspace.SegmentName("mxkapi", op.ID), Data: data}}))

	co := openGateCheckout(t, f.KeyA)
	_, err = co.ws.NewSync(contextRemote(t, env.hs.URL, "test", f.A, env.owner), co.key, co.w.Syncer(),
		workspace.SyncOptions{LocalKinds: projector.LocalKinds}).Pull(ctx)
	require.NoError(t, err)
	local, err := co.w.Terms().Concepts(ctx)
	require.NoError(t, err)
	for _, cpt := range local {
		if cpt.ID == id && cpt.Definition == "edited" {
			return env.result(t, f, outAdmitted)
		}
	}
	return env.result(t, f, outSuggested)
}
