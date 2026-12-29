package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/host"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTermsWrite_AnAgentWritesNoProjectTerms: a person writes the terms of a
// project. An agent's import and expand end with an error before the store
// changes, and the error gives the ways that are open to it. A store of its own
// and a dry run are.
func TestTermsWrite_AnAgentWritesNoProjectTerms(t *testing.T) {
	root := t.TempDir()
	recipe := filepath.Join(root, "kapi.yaml")
	require.NoError(t, os.WriteFile(recipe, []byte("version: v1\nname: agent-import\n"), 0o644))
	words := filepath.Join(root, "words.csv")
	require.NoError(t, os.WriteFile(words, []byte("term,status\nclient,forbidden\n"), 0o644))
	t.Setenv(host.EnvDataDir, t.TempDir())
	a := &App{}
	t.Cleanup(a.Shutdown)
	importWords := []string{"import", words, "-s", "en", "--monolingual", "--header"}
	expand := []string{"expand", "--locale", "en"}
	in := func(args ...string) []string { return append(args, "-p", recipe) }
	forms := func() []string {
		t.Helper()
		db, err := a.ProjectDB(t.Context(), root)
		require.NoError(t, err)
		concepts, err := db.Terms().Concepts(t.Context())
		require.NoError(t, err)
		var texts []string
		for _, c := range concepts {
			for _, term := range c.Terms {
				texts = append(append(texts, term.Text), term.Forms...)
			}
		}
		return texts
	}

	t.Setenv(host.EnvActor, "agent")
	_, err := runTermsCmd(t, a, in(importWords...)...)
	require.ErrorIs(t, err, contextop.ErrRefused)
	require.ErrorContains(t, err, "kapi context note --term")
	require.ErrorContains(t, err, "run `kapi terms import "+words+"`")
	assert.Empty(t, forms())

	out, err := runTermsCmd(t, a, append(importWords, "--file", filepath.Join(root, "own.db"))...)
	require.NoError(t, err, out)
	assert.Contains(t, out, "(total: 1)", "a store of its own takes the import")

	t.Setenv(host.EnvActor, "person")
	out, err = runTermsCmd(t, a, in(importWords...)...)
	require.NoError(t, err, out)
	assert.Equal(t, []string{"client"}, forms())

	t.Setenv(host.EnvActor, "agent")
	_, err = runTermsCmd(t, a, in(expand...)...)
	require.ErrorIs(t, err, contextop.ErrRefused)
	assert.Equal(t, []string{"client"}, forms())
	out, err = runTermsCmd(t, a, in(append(expand, "--dry-run")...)...)
	require.NoError(t, err, out)
	assert.Contains(t, out, "+ clients")

	t.Setenv(host.EnvActor, "person")
	out, err = runTermsCmd(t, a, in(expand...)...)
	require.NoError(t, err, out)
	assert.Equal(t, []string{"client", "clients"}, forms())
}
