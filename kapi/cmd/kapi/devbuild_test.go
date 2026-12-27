package main

import (
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/dataroot"
	"github.com/neokapi/neokapi/core/devenvtest"
)

// A development build in a project, on a machine whose workspace is a
// person's, runs no command that concerns the project. Each command's own run
// is replaced by one that records that it was reached, so the test covers
// every command in the tree and not only those that report an error of their
// own.
func TestADevelopmentBuildRunsNoProjectCommandInAPersonsWorkspace(t *testing.T) {
	stateNoticeFixture(t)
	data := devenvtest.PersonsWorkspace(t)
	before := dataRootFiles(t, data)
	rootAsInvoked(t)

	var project []*cobra.Command
	walkCommands(rootCmd, func(c *cobra.Command) {
		if uses, _ := cli.ProjectDeclaration(c); uses && c.Runnable() {
			project = append(project, c)
		}
	})
	require.NotEmpty(t, project)

	var names []string
	for _, c := range project {
		names = append(names, c.CommandPath())
		reached := false
		run, runE, argsFn := c.Run, c.RunE, c.Args
		c.Run, c.RunE, c.Args = func(*cobra.Command, []string) { reached = true }, nil, cobra.ArbitraryArgs
		_, err := runKapi(t, strings.Fields(c.CommandPath())[1:]...)
		c.Run, c.RunE, c.Args = run, runE, argsFn
		require.ErrorIsf(t, err, dataroot.ErrDevBuild, "%s", c.CommandPath())
		assert.Falsef(t, reached, "%s started", c.CommandPath())
	}
	sort.Strings(names)
	t.Logf("commands that stopped: %s", strings.Join(names, ", "))
	assert.Equal(t, before, dataRootFiles(t, data))
}

// The commands that concern no project go on, and so does one that takes a
// project and finds none.
func TestADevelopmentBuildRunsTheOtherCommands(t *testing.T) {
	stateNoticeFixture(t)
	data := devenvtest.PersonsWorkspace(t)
	before := dataRootFiles(t, data)

	for _, args := range [][]string{{"version"}, {"--help"}, {"status", "--help"}, {"formats", "--no-such-flag"}} {
		_, err := runKapi(t, args...)
		require.NotErrorIsf(t, err, dataroot.ErrDevBuild, "kapi %s", strings.Join(args, " "))
	}

	t.Chdir(t.TempDir())
	_, err := runKapi(t, "ls")
	require.NotErrorIs(t, err, dataroot.ErrDevBuild, "kapi ls outside a project")
	assert.Equal(t, before, dataRootFiles(t, data))
}

// The setting lets a development build use the project, and so does a data
// root of its own.
func TestADevelopmentBuildGoesOnWhenAllowed(t *testing.T) {
	stateNoticeFixture(t)
	devenvtest.PersonsWorkspace(t)
	_, err := runKapi(t, "ls")
	require.ErrorIs(t, err, dataroot.ErrDevBuild)

	t.Setenv(dataroot.EnvAllowDevBuild, "1")
	_, err = runKapi(t, "ls")
	require.NotErrorIs(t, err, dataroot.ErrDevBuild)

	t.Setenv(dataroot.EnvAllowDevBuild, "")
	t.Setenv(dataroot.EnvDir, t.TempDir())
	_, err = runKapi(t, "ls")
	require.NoError(t, err)
}
