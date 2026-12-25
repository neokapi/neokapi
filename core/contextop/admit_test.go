package contextop

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
)

const admitKey workspace.ProjectKey = "k1_admit"

// memTx is a log transaction over a slice: Put appends, and puts nothing
// when admission refuses.
type memTx struct {
	ops  []workspace.Op
	puts []Admission
}

func (m *memTx) Select(context.Context) ([]workspace.Op, error) { return slices.Clone(m.ops), nil }

func (m *memTx) Put(_ context.Context, a Admission) error {
	m.ops = append(m.ops, a.Ops...)
	if len(a.Demoted) > 0 || len(a.Reinstated) > 0 {
		opSeq = opSeq.Add(time.Second)
		v, err := workspace.GateVerdictOf(admitKey, opSeq, a.Demoted, a.Reinstated)
		if err != nil {
			return err
		}
		v.ID = workspace.NewOpID(opSeq, a.Latest)
		m.ops = append(m.ops, v)
	}
	m.puts = append(m.puts, a)
	return nil
}

// grants is an authority holding a fixed set of needs, at the project or in
// the whole workspace, over an optional set of reachable points.
type grants struct {
	writes    bool
	project   []Need
	workspace []Need
	// region, when set, is the one value of axis "region" the principal
	// reaches.
	region string
	asked  []Landing
}

func (g *grants) Writes() bool { return g.writes }

func (g *grants) Holds(n Need, at Landing) bool {
	g.asked = append(g.asked, at)
	if n == NeedNothing {
		return true
	}
	if at.Workspace {
		return slices.Contains(g.workspace, n)
	}
	return slices.Contains(g.project, n)
}

func (g *grants) Reaches(points []map[string]string, _ Landing) bool {
	if g.region == "" {
		return true
	}
	for _, p := range points {
		if p["region"] != g.region {
			return false
		}
	}
	return true
}

var (
	person = optypes.Actor{Kind: optypes.ActorPerson, Name: "ada"}
	tool   = optypes.Actor{Kind: optypes.ActorTool, Name: "ci"}
	agent  = optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s1"}
)

func manager() *grants {
	return &grants{writes: true, project: []Need{NeedTerms, NeedVoice, NeedMemory, NeedProject}, workspace: []Need{NeedTerms, NeedVoice, NeedMemory, NeedProject}}
}

func translator() *grants { return &grants{writes: true} }

var opSeq = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)

// storeOp is a store write of kind.
func storeOp(kind string) workspace.Op {
	opSeq = opSeq.Add(time.Second)
	return workspace.Op{ID: workspace.NewOpID(opSeq, ""), Project: admitKey, Kind: kind, Payload: []byte(`{}`), At: opSeq}
}

// contextOp is a context operation recorded from r.
func contextOp(t *testing.T, r Record) workspace.Op {
	t.Helper()
	opSeq = opSeq.Add(time.Second)
	r.Project, r.At = admitKey, opSeq
	op, err := encode(r)
	require.NoError(t, err)
	op.ID = workspace.NewOpID(opSeq, "")
	return op
}

func observeTerm(t *testing.T, by optypes.Actor, coords map[string]string) workspace.Op {
	return contextOp(t, Record{Actor: by, Kind: KindObserve, Subject: optypes.Subject{Kind: optypes.SubjectTerm, Text: "use colour"}, Scope: Scope{Level: LevelProject, Coordinates: coords}})
}

func keep(t *testing.T, by optypes.Actor, target workspace.Op) workspace.Op {
	return contextOp(t, Record{Actor: by, Kind: KindKeep, Target: target.ID})
}

func admit(t *testing.T, tx *memTx, by optypes.Actor, g Authority, ops ...workspace.Op) (Judged, error) {
	t.Helper()
	return Admit(t.Context(), tx, AdmitPrincipal{Actor: by, Authority: g}, AdmitProject{Key: admitKey, Pushed: true}, ops)
}

func TestAdmit_RefusesUnattributedAndViewers(t *testing.T) {
	op := storeOp("terms.write")
	for name, p := range map[string]AdmitPrincipal{
		"unattributed": {Actor: optypes.Actor{}, Authority: manager()},
		"viewer":       {Actor: person, Authority: &grants{}},
		"no authority": {Actor: person},
	} {
		t.Run(name, func(t *testing.T) {
			tx := &memTx{}
			_, err := Admit(t.Context(), tx, p, AdmitProject{Key: admitKey}, []workspace.Op{op})
			require.ErrorIs(t, err, ErrRefused)
			assert.Empty(t, tx.puts, "a refused append writes nothing")
		})
	}
}

func TestAdmit_RefusesUnknownSystemAndForeignOperations(t *testing.T) {
	verdict, err := workspace.GateVerdict(admitKey, opSeq, []string{"x"})
	require.NoError(t, err)
	verdict.ID = workspace.NewOpID(opSeq, "")
	foreign := storeOp("terms.write")
	foreign.Project = "k1_other"
	for name, tc := range map[string]struct {
		op     workspace.Op
		reason RefusalReason
	}{
		"unknown kind": {storeOp("nothing.write"), RefusedUnknownKind},
		"verdict":      {verdict, RefusedSystem},
		"foreign key":  {foreign, RefusedUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			tx := &memTx{}
			_, err := admit(t, tx, person, manager(), storeOp("terms.write"), tc.op)
			var ae *AdmitError
			require.ErrorAs(t, err, &ae)
			assert.Equal(t, tc.reason, ae.Reason)
			assert.Empty(t, tx.puts, "one refused operation refuses the whole append")
		})
	}
}

func TestAdmit_GovernedWritesItsAuthorMayNotMakeAreSuggestions(t *testing.T) {
	for name, tc := range map[string]struct {
		by   optypes.Actor
		g    Authority
		want Outcome
	}{
		"manager":    {person, manager(), Admitted},
		"translator": {person, translator(), Suggested},
		"tool":       {tool, manager(), Suggested},
		"agent":      {agent, manager(), Suggested},
	} {
		t.Run(name, func(t *testing.T) {
			tx := &memTx{}
			op := storeOp("terms.write")
			j, err := admit(t, tx, tc.by, tc.g, op)
			require.NoError(t, err)
			got, ok := j.Outcome(op.ID)
			require.True(t, ok)
			assert.Equal(t, tc.want, got)
			require.Len(t, tx.puts, 1)
			put := tx.puts[0]
			assert.Equal(t, []workspace.Op{op}, put.Ops)
			if tc.want == Admitted {
				assert.Equal(t, []string{op.ID}, put.Admitted)
				assert.Empty(t, put.Demoted)
			} else {
				assert.Equal(t, []string{op.ID}, put.Demoted)
				assert.Empty(t, put.Admitted)
			}
		})
	}
}

func TestAdmit_UngovernedWriteNeedsItsPermission(t *testing.T) {
	tx := &memTx{}
	j, err := admit(t, tx, person, manager(), storeOp("memory.write"))
	require.NoError(t, err)
	assert.Len(t, j.IDs(Admitted), 1)
	assert.Empty(t, tx.puts[0].Admitted, "an ungoverned write needs no admitted marker")

	_, err = admit(t, &memTx{}, person, translator(), storeOp("memory.write"))
	var ae *AdmitError
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, RefusedPermission, ae.Reason)
	assert.Equal(t, NeedTerms, ae.Need)
}

func TestAdmit_WorkspaceReachIsAskedOfTheWorkspace(t *testing.T) {
	g := &grants{writes: true, project: []Need{NeedVoice}}
	tx := &memTx{}
	op := storeOp("voice.write")
	j, err := admit(t, tx, person, g, op)
	require.NoError(t, err)
	got, _ := j.Outcome(op.ID)
	assert.Equal(t, Suggested, got, "voice on the project alone does not reach the workspace")
	assert.Contains(t, g.asked, Landing{Workspace: true})

	landed := Landing{Projects: []string{"p1", "p2"}}
	_, err = Admit(t.Context(), &memTx{}, AdmitPrincipal{Actor: person, Authority: g}, AdmitProject{
		Key: admitKey,
		Landing: func(context.Context, workspace.Op, KindRule, map[string]workspace.Op) (Landing, error) {
			return landed, nil
		},
	}, []workspace.Op{storeOp("terms.write")})
	require.NoError(t, err)
	assert.Contains(t, g.asked, landed, "a shared write is asked where the venue says it lands")
}

func TestAdmit_ContextDecisions(t *testing.T) {
	seen := observeTerm(t, agent, map[string]string{"region": "nordics"})
	t.Run("a person keeps", func(t *testing.T) {
		tx := &memTx{ops: []workspace.Op{seen}}
		k := keep(t, person, seen)
		j, err := admit(t, tx, person, manager(), k)
		require.NoError(t, err)
		got, _ := j.Outcome(k.ID)
		assert.Equal(t, Admitted, got)
	})
	t.Run("a payload naming an agent narrows the person who pushed it", func(t *testing.T) {
		tx := &memTx{ops: []workspace.Op{seen}}
		k := keep(t, agent, seen)
		j, err := admit(t, tx, person, manager(), k)
		require.NoError(t, err)
		got, _ := j.Outcome(k.ID)
		assert.Equal(t, Suggested, got)
	})
	t.Run("a payload naming a person never widens a tool", func(t *testing.T) {
		tx := &memTx{ops: []workspace.Op{seen}}
		k := keep(t, person, seen)
		j, err := admit(t, tx, tool, manager(), k)
		require.NoError(t, err)
		got, _ := j.Outcome(k.ID)
		assert.Equal(t, Suggested, got)
	})
	t.Run("a point outside the coordinates held", func(t *testing.T) {
		g := manager()
		g.region = "iberia"
		tx := &memTx{ops: []workspace.Op{seen}}
		k := keep(t, person, seen)
		j, err := admit(t, tx, person, g, k)
		require.NoError(t, err)
		got, _ := j.Outcome(k.ID)
		assert.Equal(t, Suggested, got)
	})
	t.Run("a keep of what the log does not hold", func(t *testing.T) {
		_, err := admit(t, &memTx{}, person, manager(), keep(t, person, observeTerm(t, agent, nil)))
		var ae *AdmitError
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, RefusedUnreadable, ae.Reason)
	})
	t.Run("an agent observes", func(t *testing.T) {
		tx := &memTx{}
		o := observeTerm(t, agent, nil)
		j, err := admit(t, tx, agent, translator(), o)
		require.NoError(t, err)
		got, _ := j.Outcome(o.ID)
		assert.Equal(t, Admitted, got, "an observation is a suggestion by its kind, and needs no marker")
		assert.Empty(t, tx.puts[0].Admitted)
		assert.Empty(t, tx.puts[0].Demoted)
	})
}

func TestAdmit_HeldOperations(t *testing.T) {
	op := storeOp("terms.write")
	tx := &memTx{ops: []workspace.Op{op}}
	j, err := admit(t, tx, person, manager(), op)
	require.NoError(t, err)
	assert.Equal(t, []string{op.ID}, j.Held)
	assert.Empty(t, j.Ops)

	changed := op
	changed.Payload = []byte(`{"other":true}`)
	_, err = admit(t, tx, person, manager(), changed)
	var ae *AdmitError
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, RefusedConflict, ae.Reason)
}

func TestAdmit_Settings(t *testing.T) {
	names := func(n ...string) func(context.Context, workspace.Op) ([]string, error) {
		return func(context.Context, workspace.Op) ([]string, error) { return n, nil }
	}
	run := func(t *testing.T, by optypes.Actor, g Authority, pushed bool, setting string) (Judged, error) {
		return Admit(t.Context(), &memTx{}, AdmitPrincipal{Actor: by, Authority: g},
			AdmitProject{Key: admitKey, Pushed: pushed, SettingNames: names(setting)}, []workspace.Op{storeOp("settings.write")})
	}
	t.Run("a pushed pinned collection", func(t *testing.T) {
		_, err := run(t, person, manager(), true, "pinned.reviews")
		var ae *AdmitError
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, RefusedRouted, ae.Reason)
	})
	t.Run("a routed pinned collection", func(t *testing.T) {
		j, err := run(t, person, translator(), false, "pinned.reviews")
		require.NoError(t, err)
		assert.Len(t, j.IDs(Admitted), 1)
	})
	t.Run("a project setting needs the project's permission", func(t *testing.T) {
		j, err := run(t, person, manager(), true, "converge_policy")
		require.NoError(t, err)
		assert.Len(t, j.IDs(Admitted), 1)
	})
	t.Run("a setting the registry gives no suggestion form", func(t *testing.T) {
		rule, err := RuleOf("settings.write")
		require.NoError(t, err)
		_, err = run(t, tool, manager(), true, "converge_policy")
		if rule.Suggests {
			require.NoError(t, err)
			return
		}
		require.ErrorIs(t, err, ErrRefused)
	})
	t.Run("no reader of setting names", func(t *testing.T) {
		_, err := Admit(t.Context(), &memTx{}, AdmitPrincipal{Actor: person, Authority: manager()},
			AdmitProject{Key: admitKey}, []workspace.Op{storeOp("settings.write")})
		require.ErrorIs(t, err, ErrRefused)
	})
}

// A judgement is upgraded, never downgraded: a held suggestion sent again by
// a principal who may make it takes effect, and a held operation that took
// effect stays in effect whoever sends it again.
func TestAdmit_AJudgementIsUpgradedNeverDowngraded(t *testing.T) {
	seen := observeTerm(t, agent, nil)
	t.Run("a tool pushes a person's keep, then the person pushes it", func(t *testing.T) {
		tx := &memTx{ops: []workspace.Op{seen}}
		k := keep(t, person, seen)
		j, err := admit(t, tx, tool, manager(), k)
		require.NoError(t, err)
		got, _ := j.Outcome(k.ID)
		require.Equal(t, Suggested, got)
		require.True(t, workspace.Demoted(tx.ops)[k.ID])

		j, err = admit(t, tx, person, manager(), k)
		require.NoError(t, err)
		assert.Equal(t, []string{k.ID}, j.Reinstated)
		assert.False(t, workspace.Demoted(tx.ops)[k.ID], "the person's push reinstates the keep")
		assert.Contains(t, tx.puts[len(tx.puts)-1].Reinstated, k.ID)
	})
	t.Run("a manager's keep pushed again by a tool", func(t *testing.T) {
		tx := &memTx{ops: []workspace.Op{seen}}
		k := keep(t, person, seen)
		_, err := admit(t, tx, person, manager(), k)
		require.NoError(t, err)
		j, err := admit(t, tx, tool, manager(), k)
		require.NoError(t, err)
		assert.Empty(t, j.Reinstated)
		assert.False(t, workspace.Demoted(tx.ops)[k.ID], "a weaker pusher never lowers a standing admission")
		assert.Empty(t, tx.puts[len(tx.puts)-1].Demoted)
	})
	t.Run("a suggestion pushed again by someone who may not make it", func(t *testing.T) {
		tx := &memTx{ops: []workspace.Op{seen}}
		k := keep(t, person, seen)
		_, err := admit(t, tx, tool, manager(), k)
		require.NoError(t, err)
		j, err := admit(t, tx, person, translator(), k)
		require.NoError(t, err)
		assert.Empty(t, j.Reinstated)
		assert.True(t, workspace.Demoted(tx.ops)[k.ID])
	})
	t.Run("other bytes under a held id", func(t *testing.T) {
		tx := &memTx{ops: []workspace.Op{seen}}
		k := keep(t, person, seen)
		_, err := admit(t, tx, tool, manager(), k)
		require.NoError(t, err)
		changed := k
		changed.Payload = []byte(`{"actor":{"kind":"person","name":"ada"},"target":"` + seen.ID + `","note":"other"}`)
		_, err = admit(t, tx, person, manager(), changed)
		var ae *AdmitError
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, RefusedConflict, ae.Reason)
	})
}
