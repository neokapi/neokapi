package host

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/channel"
	"github.com/neokapi/neokapi/core/version"
	"github.com/neokapi/neokapi/host/config"
)

// setUpdateChannelCase gives a test a configuration of its own and the version
// of the running build.
func setUpdateChannelCase(t *testing.T, build string) *App {
	t.Helper()
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv(channel.Env, "")
	saved := version.Version
	t.Cleanup(func() { version.Version = saved })
	version.Version = build
	return &App{Config: config.NewAppConfig()}
}

// The desktop apps read the channel through core/channel, so the setting has to
// reach them: a person who moved from a beta build to a stable one was offered
// beta versions until they deleted the file by hand.
func TestConfigSetUpdateChannelReachesTheDesktopApps(t *testing.T) {
	a := setUpdateChannelCase(t, "1.5.0-rc.3")
	channel.EnsurePinned()
	require.Equal(t, "beta", channel.Resolve(), "a beta build saves its channel")

	version.Version = "1.5.0"
	require.Equal(t, "beta", channel.Resolve(), "and keeps it after an update to a final version")

	_, err := a.ConfigSet("update.channel", "stable")
	require.NoError(t, err)
	assert.Equal(t, "stable", channel.Resolve(), "the channel of the desktop apps")
	assert.Equal(t, "stable", a.Config.UpdateChannel(), "the channel of the command line")
}

func TestConfigUnsetUpdateChannelRestoresTheChannelOfTheBuild(t *testing.T) {
	a := setUpdateChannelCase(t, "1.5.0")
	_, err := a.ConfigSet("update.channel", "beta")
	require.NoError(t, err)
	require.Equal(t, "beta", channel.Resolve())

	res, err := a.ConfigUnset("update.channel")
	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.Empty(t, channel.Persisted())
	assert.Equal(t, "stable", channel.Resolve())

	res, err = a.ConfigUnset("update.channel")
	require.NoError(t, err)
	assert.False(t, res.Changed, "nothing is left to remove")
}

// A channel saved by a beta build alone is removed too, although the settings
// file has no entry for it.
func TestConfigUnsetUpdateChannelRemovesAPinnedChannel(t *testing.T) {
	a := setUpdateChannelCase(t, "1.5.0")
	require.NoError(t, channel.Pin("beta"))

	res, err := a.ConfigUnset("update.channel")
	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.Equal(t, "stable", channel.Resolve())
}

func TestConfigSetUpdateChannelRejectsAnUnknownChannel(t *testing.T) {
	a := setUpdateChannelCase(t, "1.5.0")
	_, err := a.ConfigSet("update.channel", "nightly")
	require.ErrorContains(t, err, "use stable or beta")
	assert.Empty(t, channel.Persisted())
	values, err := config.GlobalConfigValues()
	require.NoError(t, err)
	assert.NotContains(t, values, "update.channel")
}

// `get` prints the channel kapi uses, also when a beta build saved it.
func TestConfigGetUpdateChannelPrintsTheChannelInUse(t *testing.T) {
	a := setUpdateChannelCase(t, "1.5.0")
	require.NoError(t, channel.Pin("beta"))
	res, err := a.ConfigGet("update.channel")
	require.NoError(t, err)
	assert.Equal(t, "beta", res.Entry.Value)
}
