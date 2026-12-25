package host

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// venueGovernedProject writes a project whose context lives on a venue.
func venueGovernedProject(t *testing.T, name string) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "kapi.yaml"), []byte(`version: v1
id: `+projectIDFor(name)+`
name: `+name+`
defaults:
  source_language: en
server:
  url: https://bowrain.example/acme/p123
`), 0o600))
	return root
}

// A push writes the recipe's governance over the head it last agreed with
// the venue when the recipe changed since; agrees when the head the checkout
// holds is the recipe's; reports a recipe that is behind a newer head; and
// writes nothing for a project whose context is not on a venue.
func TestStageGovernanceWrite(t *testing.T) {
	app, _ := contextOpsApp(t)
	ctx := t.Context()
	venue := standInVenueRemote(t)
	root := venueGovernedProject(t, "govpush-stage")
	gov := func(policy string) projector.Governance {
		return projector.Governance{Document: json.RawMessage(`{"version":1,"recipe":{"name":"govpush-stage"}}`),
			Settings: map[string]string{"converge_policy": policy}}
	}
	p, err := app.Projector(ctx, root)
	require.NoError(t, err)
	ws, err := app.Workspace(ctx)
	require.NoError(t, err)
	// pulled records a governance write as a pull brings the venue's back.
	pulled := func(g projector.Governance) string {
		t.Helper()
		op, err := projector.GovernanceWrite(p.Key(), time.Now(), projector.Origin{By: "push"}, g)
		require.NoError(t, err)
		held, err := ws.Record(ctx, op)
		require.NoError(t, err)
		return held[0].ID
	}

	manual := gov("manual")
	st, err := app.StageGovernanceWrite(ctx, root, manual, GovernanceAgreement{}, nil)
	require.NoError(t, err)
	assert.Equal(t, GovernanceWritten, st.State, "a venue with no governance takes the recipe's")
	assert.Empty(t, st.Base)
	require.NotEmpty(t, st.Objects)
	// The write goes under the writer id this workspace holds on the
	// project's remote, the one its ledger pushes there use.
	writer, err := ws.WriterID(ctx, p.Key(), workspace.NewFileRemote(venue).Describe())
	require.NoError(t, err)
	segments := 0
	for _, obj := range st.Objects {
		if strings.HasPrefix(obj.Name, workspace.RemoteLogDir) {
			segments++
			assert.Equal(t, writer, workspace.SegmentWriter(obj.Name))
		}
	}
	assert.Equal(t, 1, segments)
	require.NotNil(t, st.Agreement)
	assert.Equal(t, manual.Digest(), st.Agreement.Digest)
	assert.Equal(t, st.Op, st.Agreement.Head)
	head, err := p.Governance(ctx)
	require.NoError(t, err)
	assert.Nil(t, head, "the write is staged and not recorded in the checkout's log")

	first := pulled(manual)
	agreed := GovernanceAgreement{Digest: manual.Digest(), Head: first}
	st, err = app.StageGovernanceWrite(ctx, root, manual, agreed, nil)
	require.NoError(t, err)
	assert.Equal(t, GovernanceAgreed, st.State)
	assert.Empty(t, st.Objects)

	t.Run("a recipe that changed writes over the head it agreed", func(t *testing.T) {
		st, err := app.StageGovernanceWrite(ctx, root, gov("on-push"), agreed, nil)
		require.NoError(t, err)
		assert.Equal(t, GovernanceWritten, st.State)
		assert.Equal(t, first, st.Base)
		ops, err := workspace.DecodeSegment(st.Objects[len(st.Objects)-1].Data, p.Key())
		require.NoError(t, err)
		require.Len(t, ops, 1)
		g, err := projector.GovernanceOf(ctx, ws, ops[0])
		require.NoError(t, err)
		assert.Equal(t, first, g.Base)
		assert.Equal(t, "on-push", g.Settings["converge_policy"])
	})

	newer := pulled(gov("on-push"))
	t.Run("a recipe that holds what it agreed is behind a newer head", func(t *testing.T) {
		st, err := app.StageGovernanceWrite(ctx, root, manual, agreed, nil)
		require.NoError(t, err)
		assert.Equal(t, GovernanceBehind, st.State)
		assert.Equal(t, newer, st.Head)
		assert.Empty(t, st.Objects, "nothing is written over the venue's change")
	})

	t.Run("a recipe that changed while the venue's did is a conflict", func(t *testing.T) {
		st, err := app.StageGovernanceWrite(ctx, root, gov("bogus"), agreed, nil)
		require.NoError(t, err)
		assert.Equal(t, GovernanceConflict, st.State)
		assert.Empty(t, st.Objects)
		assert.EqualError(t, st.Conflict, "kapi.yaml was changed here and on the server, and your kapi.yaml does not hold the server's change yet: "+
			"on the server server.converge is on-push. Run `kapi pull` for a change made in Bowrain, or edit kapi.yaml, then push again")
	})

	t.Run("a recipe that holds the venue's change writes its own over it", func(t *testing.T) {
		both := gov("on-push")
		both.Document = json.RawMessage(strings.Replace(string(both.Document), `"name":"govpush-stage"`, `"name":"renamed"`, 1))
		require.NotEqual(t, gov("on-push").Digest(), both.Digest())
		st, err := app.StageGovernanceWrite(ctx, root, both, agreed, nil)
		require.NoError(t, err)
		assert.Equal(t, GovernanceWritten, st.State)
		assert.Equal(t, newer, st.Base)
		assert.Nil(t, st.Conflict)
	})

	t.Run("a person can write theirs over the venue's", func(t *testing.T) {
		// Neither a head the checkout never took nor one that moved since is
		// written over by itself.
		for _, held := range []GovernanceAgreement{{}, agreed} {
			st, err := app.StageGovernanceWrite(ctx, root, manual, held, nil)
			require.NoError(t, err)
			assert.Equal(t, GovernanceBehind, st.State)
		}
		st, err := app.ReplaceGovernance(ctx, root, manual, nil)
		require.NoError(t, err)
		assert.Equal(t, GovernanceWritten, st.State)
		assert.Equal(t, newer, st.Base, "the write names the head it goes over, so the venue refuses it when its head has moved")
		require.Len(t, st.Replaced, 1)
		assert.Equal(t, "server.converge (the server has on-push)", st.Replaced[0].OnVenue())
		assert.Equal(t, manual.Digest(), st.Agreement.Digest)
	})

	t.Run("a venue that holds the recipe's governance is not written to", func(t *testing.T) {
		st, err := app.ReplaceGovernance(ctx, root, gov("on-push"), nil)
		require.NoError(t, err)
		assert.Equal(t, GovernanceAgreed, st.State)
		assert.Empty(t, st.Objects)
		assert.Empty(t, st.Replaced)
	})

	t.Run("a checkout that does not know what both held keeps the conflict", func(t *testing.T) {
		st, err := app.StageGovernanceWrite(ctx, root, gov("on-push-too"), GovernanceAgreement{Digest: "gone", Head: first}, nil)
		require.NoError(t, err)
		assert.Equal(t, GovernanceConflict, st.State)
		assert.Empty(t, st.Conflict.NotTaken)
	})

	t.Run("a head this checkout never agreed with is the venue's governance", func(t *testing.T) {
		st, err := app.StageGovernanceWrite(ctx, root, manual, GovernanceAgreement{}, nil)
		require.NoError(t, err)
		assert.Equal(t, GovernanceBehind, st.State)
		assert.Empty(t, st.Objects)
	})

	t.Run("a write before the checkout pulled its last one goes over that one", func(t *testing.T) {
		ours := GovernanceAgreement{Digest: gov("on-push").Digest(), Head: "zzzzzzzzzzzzzzzzzzzzzzzz"}
		st, err := app.StageGovernanceWrite(ctx, root, gov("manual-again"), ours, nil)
		require.NoError(t, err)
		assert.Equal(t, GovernanceWritten, st.State)
		assert.Equal(t, ours.Head, st.Base)
	})

	t.Run("a project whose context is not on a venue writes nothing", func(t *testing.T) {
		local := contextOpsProject(t, "govpush-local")
		st, err := app.StageGovernanceWrite(ctx, local, manual, GovernanceAgreement{}, nil)
		require.NoError(t, err)
		assert.Equal(t, GovernanceNone, st.State)
	})
}

// A project in no workspace on its server pushes its content alone: the
// server keeps no context for it, so neither the log nor the governance goes
// along, and neither stops the push.
func TestStagePush_AProjectInNoWorkspace(t *testing.T) {
	for _, address := range []string{"https://bowrain.example/projects/p123", "https://bowrain.example/p123"} {
		t.Run(address, func(t *testing.T) {
			app, _ := contextOpsApp(t)
			ctx := t.Context()
			root := venueGovernedProject(t, "unclaimed")
			recipe := filepath.Join(root, "kapi.yaml")
			data, err := os.ReadFile(recipe)
			require.NoError(t, err)
			data = []byte(strings.Replace(string(data), "https://bowrain.example/acme/p123", address, 1))
			require.NoError(t, os.WriteFile(recipe, data, 0o600))

			staged, err := app.StageVenueContextPush(ctx, root)
			require.NoError(t, err)
			assert.Nil(t, staged)

			gov := projector.Governance{Document: json.RawMessage(`{"version":1,"recipe":{"name":"unclaimed"}}`)}
			st, err := app.StageGovernanceWrite(ctx, root, gov, GovernanceAgreement{}, nil)
			require.NoError(t, err)
			assert.Equal(t, GovernanceNone, st.State)
			assert.Empty(t, st.Objects)
		})
	}
}

// The repository stands for the agreement a fresh clone lacks. A write names
// the commit whose recipe holds what it writes, and a head that names a
// commit in HEAD's history, whose recipe holds the head's governance, counts
// as agreed: the recipe changed since in this repository, so the push writes
// over the head.
func TestStageGovernanceWriteAgreesThroughGit(t *testing.T) {
	app, _ := contextOpsApp(t)
	ctx := t.Context()
	standInVenueRemote(t)
	root := venueGovernedProject(t, "govpush-git")
	recipe := filepath.Join(root, "kapi.yaml")
	base, err := os.ReadFile(recipe)
	require.NoError(t, err)
	gov := func(policy string) projector.Governance {
		return projector.Governance{Document: json.RawMessage(`{"version":1,"recipe":{"name":"govpush-git"}}`),
			Settings: map[string]string{"converge_policy": policy}}
	}
	// The recipe names its policy in a comment, which at reads back.
	setPolicy := func(policy string) {
		require.NoError(t, os.WriteFile(recipe, append(append([]byte{}, base...), []byte("# policy: "+policy+"\n")...), 0o600))
	}
	at := func(_ context.Context, data []byte, _ fs.FS) (string, error) {
		_, policy, ok := strings.Cut(string(data), "# policy: ")
		if !ok {
			return "", errors.New("no policy")
		}
		return gov(strings.TrimSpace(policy)).Digest(), nil
	}
	commit := func(msg string) string {
		git(t, root, "add", "kapi.yaml")
		git(t, root, "commit", "-q", "-m", msg)
		out, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}
	written := func(st GovernanceStage) projector.Governance {
		t.Helper()
		require.Equal(t, GovernanceWritten, st.State)
		p, err := app.Projector(ctx, root)
		require.NoError(t, err)
		ops, err := workspace.DecodeSegment(st.Objects[len(st.Objects)-1].Data, p.Key())
		require.NoError(t, err)
		require.Len(t, ops, 1)
		ws, err := app.Workspace(ctx)
		require.NoError(t, err)
		g, err := projector.GovernanceOf(ctx, ws, ops[0])
		require.NoError(t, err)
		return g
	}
	git(t, root, "init", "-q")
	setPolicy("manual")
	first := commit("manual")

	st, err := app.StageGovernanceWrite(ctx, root, gov("manual"), GovernanceAgreement{}, at)
	require.NoError(t, err)
	assert.Equal(t, first, written(st).Commit, "the recipe at HEAD holds what the write holds")
	assert.Equal(t, gov("manual").Digest(), st.Digest, "the commit is not part of the digest")

	setPolicy("on-push")
	st, err = app.StageGovernanceWrite(ctx, root, gov("on-push"), GovernanceAgreement{}, at)
	require.NoError(t, err)
	assert.Empty(t, written(st).Commit, "a recipe with changes not yet committed names no commit")

	p, err := app.Projector(ctx, root)
	require.NoError(t, err)
	ws, err := app.Workspace(ctx)
	require.NoError(t, err)
	pulled := func(g projector.Governance) string {
		t.Helper()
		op, err := projector.GovernanceWrite(p.Key(), time.Now(), projector.Origin{By: "push"}, g)
		require.NoError(t, err)
		held, err := ws.Record(ctx, op)
		require.NoError(t, err)
		return held[0].ID
	}
	headAt := gov("manual")
	headAt.Commit = first
	head := pulled(headAt)
	second := commit("on-push")

	t.Run("a head from a commit in the history counts as agreed", func(t *testing.T) {
		st, err := app.StageGovernanceWrite(ctx, root, gov("on-push"), GovernanceAgreement{}, at)
		require.NoError(t, err)
		g := written(st)
		assert.Equal(t, head, g.Base)
		assert.Equal(t, second, g.Commit)
	})

	t.Run("without the repository the head is the venue's governance", func(t *testing.T) {
		st, err := app.StageGovernanceWrite(ctx, root, gov("on-push"), GovernanceAgreement{}, nil)
		require.NoError(t, err)
		assert.Equal(t, GovernanceBehind, st.State)
	})

	t.Run("a head from a commit outside the history is the venue's governance", func(t *testing.T) {
		other := gov("established")
		other.Commit = strings.Repeat("e", 40)
		pulled(other)
		st, err := app.StageGovernanceWrite(ctx, root, gov("on-push"), GovernanceAgreement{}, at)
		require.NoError(t, err)
		assert.Equal(t, GovernanceBehind, st.State)
		assert.Equal(t, other.Commit, st.HeadCommit, "a clone that lacks the commit says which one")

		st, err = app.ReplaceGovernance(ctx, root, gov("on-push"), at)
		require.NoError(t, err)
		assert.Equal(t, second, written(st).Commit, "the write names its own commit, so the next clone agrees with it")
	})

	t.Run("a head whose commit's recipe holds other governance is the venue's", func(t *testing.T) {
		other := gov("established")
		other.Commit = first
		pulled(other)
		st, err := app.StageGovernanceWrite(ctx, root, gov("on-push"), GovernanceAgreement{}, at)
		require.NoError(t, err)
		assert.Equal(t, GovernanceBehind, st.State)
		assert.Empty(t, st.HeadCommit, "the clone has that commit")
	})
}
