package transfer

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/host/venue/source"
)

// A checkout that only pulled holds the recipe the venue's governance head
// holds. The pull records that head as agreed, so the recipe edited after it
// is sent as a governance write over the head, where before it read as behind
// a head the checkout never agreed with and sent nothing. A recipe that
// differs from the head at the pull records no agreement.
func TestAPullAgreesWithTheVenuesGovernance(t *testing.T) {
	devenvtest.DataRoot(t)
	ctx := t.Context()
	app := &host.App{}
	t.Cleanup(app.Shutdown)
	dir := t.TempDir()
	host.RegisterContextRemote(coreproj.ContextBackendVenue, func(context.Context, coreproj.ContextBackend) (workspace.Remote, error) {
		return workspace.NewFileRemote(dir), nil
	})
	t.Cleanup(func() { host.RegisterContextRemote(coreproj.ContextBackendVenue, nil) })

	proj, err := bproject.InitProject(ctx, t.TempDir(), &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en"},
		Server:   &bproject.ServerSpec{URL: "https://bowrain.example.com/team/p123", Converge: "manual"},
	})
	require.NoError(t, err)
	governance := func() projector.Governance {
		t.Helper()
		pushCtx, _, err := BuildPushContext(ctx, app, proj, false)
		require.NoError(t, err)
		return projector.Governance{Document: pushCtx.Governance, Settings: map[string]string(pushCtx.Settings)}
	}

	// The venue's head holds the recipe as it is, as a pull brings it back.
	p, err := app.Projector(ctx, proj.Root)
	require.NoError(t, err)
	ws, err := app.Workspace(ctx)
	require.NoError(t, err)
	op, err := projector.GovernanceWrite(p.Key(), time.Now(), projector.Origin{By: "push"}, governance())
	require.NoError(t, err)
	held, err := ws.Record(ctx, op)
	require.NoError(t, err)
	head := held[0].ID

	conn, err := source.NewLocalConnector(ctx, app, proj, nil)
	require.NoError(t, err)
	require.Empty(t, conn.GovernanceAgreement().Digest, "a checkout that only pulled agrees with nothing yet")
	require.NoError(t, AgreeGovernanceAfterPull(ctx, app, proj, conn))
	agreed := conn.GovernanceAgreement()
	assert.Equal(t, head, agreed.Head)
	assert.Equal(t, governance().Digest(), agreed.Digest)

	reopened, err := source.NewLocalConnector(ctx, app, proj, nil)
	require.NoError(t, err)
	assert.Equal(t, agreed, reopened.GovernanceAgreement(), "the agreement is saved with the sync state")

	proj.Recipe.Server.Converge = "on-push"
	stage, err := app.StageGovernanceWrite(ctx, proj.Root, governance(), host.GovernanceAgreement{}, nil)
	require.NoError(t, err)
	require.Equal(t, host.GovernanceBehind, stage.State, "without the agreement the edit reads as behind the head")
	stage, err = app.StageGovernanceWrite(ctx, proj.Root, governance(), reopened.GovernanceAgreement(), nil)
	require.NoError(t, err)
	assert.Equal(t, host.GovernanceWritten, stage.State, "the edited recipe is written over the head")
	assert.Equal(t, head, stage.Base)

	t.Run("a recipe that differs from the head at the pull agrees with nothing", func(t *testing.T) {
		recipe := &bproject.Recipe{
			Defaults: coreproj.Defaults{SourceLanguage: "en"},
			Server:   &bproject.ServerSpec{URL: "https://bowrain.example.com/team/p123", Converge: "on-push"},
		}
		recipe.ID, recipe.Name = proj.Recipe.ID, proj.Recipe.Name
		other, err := bproject.InitProject(ctx, t.TempDir(), recipe)
		require.NoError(t, err)
		po, err := app.Projector(ctx, other.Root)
		require.NoError(t, err)
		require.Equal(t, p.Key(), po.Key(), "the second checkout is of the same project")
		c, err := source.NewLocalConnector(ctx, app, other, nil)
		require.NoError(t, err)
		require.NoError(t, AgreeGovernanceAfterPull(ctx, app, other, c))
		assert.Empty(t, c.GovernanceAgreement().Digest)
	})
}
