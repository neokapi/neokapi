package host

import (
	"encoding/json"
	"os"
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
	st, err := app.StageGovernanceWrite(ctx, root, manual, GovernanceAgreement{})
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
	st, err = app.StageGovernanceWrite(ctx, root, manual, agreed)
	require.NoError(t, err)
	assert.Equal(t, GovernanceAgreed, st.State)
	assert.Empty(t, st.Objects)

	t.Run("a recipe that changed writes over the head it agreed", func(t *testing.T) {
		st, err := app.StageGovernanceWrite(ctx, root, gov("on-push"), agreed)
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
		st, err := app.StageGovernanceWrite(ctx, root, manual, agreed)
		require.NoError(t, err)
		assert.Equal(t, GovernanceBehind, st.State)
		assert.Equal(t, newer, st.Head)
		assert.Empty(t, st.Objects, "nothing is written over the venue's change")
	})

	t.Run("a recipe that changed while the venue's did is a conflict", func(t *testing.T) {
		st, err := app.StageGovernanceWrite(ctx, root, gov("bogus"), agreed)
		require.NoError(t, err)
		assert.Equal(t, GovernanceConflict, st.State)
		assert.Empty(t, st.Objects)
	})

	t.Run("a head this checkout never agreed with is the venue's governance", func(t *testing.T) {
		st, err := app.StageGovernanceWrite(ctx, root, manual, GovernanceAgreement{})
		require.NoError(t, err)
		assert.Equal(t, GovernanceBehind, st.State)
		assert.Empty(t, st.Objects)
	})

	t.Run("a write before the checkout pulled its last one goes over that one", func(t *testing.T) {
		ours := GovernanceAgreement{Digest: gov("on-push").Digest(), Head: "zzzzzzzzzzzzzzzzzzzzzzzz"}
		st, err := app.StageGovernanceWrite(ctx, root, gov("manual-again"), ours)
		require.NoError(t, err)
		assert.Equal(t, GovernanceWritten, st.State)
		assert.Equal(t, ours.Head, st.Base)
	})

	t.Run("a project whose context is not on a venue writes nothing", func(t *testing.T) {
		local := contextOpsProject(t, "govpush-local")
		st, err := app.StageGovernanceWrite(ctx, local, manual, GovernanceAgreement{})
		require.NoError(t, err)
		assert.Equal(t, GovernanceNone, st.State)
	})
}
