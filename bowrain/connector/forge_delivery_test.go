package connector

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/bowrain/safehttp"
)

// openForge is a forge with one pull request from the delivery branch once
// something was delivered.
type openForge struct {
	open   bool
	bodies []string
}

func (f *openForge) EnsureDeliveryPR(_ context.Context, req forge.DeliveryRequest) (forge.PR, error) {
	opened := !f.open
	f.open = true
	f.bodies = append(f.bodies, req.Body)
	return forge.PR{Number: 1, URL: "https://example.com/pr/1", Opened: opened}, nil
}

// commitTo commits files to a branch of the host, from the tip of main when
// the branch is new.
func commitTo(t *testing.T, h *gitHost, branch string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "work")
	gitRun(t, h.bare, "clone", "-q", h.bare, dir)
	gitRun(t, dir, "checkout", "-q", "-B", branch)
	for path, body := range files {
		writeFile(t, dir, path, body)
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "work")
	gitRun(t, dir, "push", "-q", "--force", "origin", branch)
}

// on lists the files of a branch of the host, and is empty where the host has
// no such branch.
func on(t *testing.T, h *gitHost, branch string) []string {
	t.Helper()
	if gitRun(t, h.bare, "branch", "--list", branch) == "" {
		return nil
	}
	return strings.Fields(gitRun(t, h.bare, "ls-tree", "-r", "--name-only", branch))
}

// A delivery that writes nothing leaves the forge as it is. One that writes
// something replaces everything on the delivery branch, so the pull request an
// earlier delivery left open holds this delivery alone.
func TestForgeDelivery_WhatBecomesOfAnOpenPullRequest(t *testing.T) {
	h := gitHosts(t, "one")[0]
	checkoutRoot(t)
	commitTo(t, h, "main", map[string]string{"docs/guide.md": "# Hello\n", "locales/en.json": "{\"a\": \"Hello\"}\n"})
	// What a delivery built from stored texts left behind: a file of another
	// repository, and a page without its frame.
	commitTo(t, h, DefaultDeliveryBranch, map[string]string{"other/app.fr.xlf": "<xliff/>\n", "docs/guide.fr.md": "Bonjour"})
	before := gitRun(t, h.bare, "rev-parse", DefaultDeliveryBranch)

	c := forgeAt(t, "ws", h)
	client := &openForge{open: true}
	c.newClient = func(string) forge.Client { return client }
	fr := map[string]string{"Hello": "Bonjour"}
	guide := translated(t, c, "docs/guide.md", "docs/guide.fr.md", fr)
	elsewhere := guide
	elsewhere.Source, elsewhere.Path = "other/app.md", "other/app.fr.md"
	publish := func(t *testing.T, docs ...platconn.DocumentTranslation) platconn.PublishReport {
		t.Helper()
		report, err := c.Publish(t.Context(), docs, platconn.PublishOptions{Metadata: map[string]string{"pr_body": "## Report"}})
		require.NoError(t, err)
		return report
	}

	t.Run("with nothing to deliver it stays as it is", func(t *testing.T) {
		assert.Equal(t, platconn.PublishReport{
			Outcome: platconn.PublishUnchanged,
			LeftOut: []platconn.LeftOut{{Path: "other/app.fr.md", Reason: platconn.LeftOutNotHere}},
		}, publish(t, elsewhere))
		assert.Equal(t, platconn.PublishReport{Outcome: platconn.PublishUnchanged}, publish(t))
		assert.Equal(t, before, gitRun(t, h.bare, "rev-parse", DefaultDeliveryBranch))
		assert.Empty(t, client.bodies)
	})

	t.Run("the next delivery puts it right", func(t *testing.T) {
		report := publish(t, elsewhere, guide)
		assert.Equal(t, platconn.PublishUpdated, report.Outcome)
		assert.Equal(t, 1, report.Files)
		assert.Equal(t, []string{"README.md", "docs/guide.fr.md", "docs/guide.md", "locales/en.json"}, on(t, h, DefaultDeliveryBranch))
		assert.Equal(t, "# Bonjour\n", gitRun(t, h.bare, "show", DefaultDeliveryBranch+":docs/guide.fr.md"))
		require.Len(t, client.bodies, 1)
		assert.True(t, strings.HasPrefix(client.bodies[0], "## Report"))
		assert.Contains(t, client.bodies[0], "### Not in this delivery")
		assert.NotContains(t, client.bodies[0], "other/app", "a file of another repository is counted, not named")
	})
}

// A path the repository ignores takes no part in a delivery, and what was
// written there is gone from the checkout before the next fetch reads it.
func TestForgeDelivery_LeavesTheCheckoutAsTheBranchHasIt(t *testing.T) {
	h := gitHosts(t, "one")[0]
	checkoutRoot(t)
	commitTo(t, h, "main", map[string]string{".gitignore": "*.fr.md\n", "guide.md": "# Hello\n"})
	c := forgeAt(t, "ws", h)
	client := &openForge{}
	c.newClient = func(string) forge.Client { return client }
	guide := translated(t, c, "guide.md", "guide.fr.md", map[string]string{"Hello": "Bonjour"})
	writeFile(t, c.git.localPath, "left.md", "# Left by a server that stopped\n")

	report, err := c.Publish(t.Context(), []platconn.DocumentTranslation{guide}, platconn.PublishOptions{})
	require.NoError(t, err)
	assert.Equal(t, platconn.PublishReport{Outcome: platconn.PublishUnchanged}, report)
	assert.Empty(t, client.bodies)
	assert.Nil(t, on(t, h, DefaultDeliveryBranch))
	assert.Equal(t, "Words of one\nHello", words(t, c))
	assert.Empty(t, gitRun(t, c.git.localPath, "status", "--porcelain", "--ignored"))

	// One that fails half way leaves nothing either.
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "x.md"), []byte("outside\n"), 0o600))
	commitTo(t, h, "main", map[string]string{".gitignore": "", "a.md": "# Hello\n"})
	a := translated(t, c, "a.md", "a.fr.md", map[string]string{"Hello": "Bonjour"})
	out := guide
	out.Path = "../guide.fr.md"
	_, err = c.Publish(t.Context(), []platconn.DocumentTranslation{a, out}, platconn.PublishOptions{})
	require.Error(t, err)
	assert.Equal(t, "main\n", gitRun(t, c.git.localPath, "branch", "--show-current"))
	assert.Empty(t, gitRun(t, c.git.localPath, "status", "--porcelain", "--ignored"))
	assert.Nil(t, on(t, h, DefaultDeliveryBranch))
}

// git runs nothing in a checkout that the checkout itself asks for, neither for
// a fetch nor for a delivery.
func TestForgeDelivery_RunsNoProgramOfTheCheckout(t *testing.T) {
	h := gitHosts(t, "one")[0]
	checkoutRoot(t)
	commitTo(t, h, "main", map[string]string{"guide.md": "# Hello\n"})
	c := forgeAt(t, "ws", h)
	c.newClient = func(string) forge.Client { return &openForge{} }
	guide := translated(t, c, "guide.md", "guide.fr.md", map[string]string{"Hello": "Bonjour"})

	ran := filepath.Join(t.TempDir(), "ran")
	program := "#!/bin/sh\necho \"$0\" >> '" + ran + "'\n"
	git := filepath.Join(c.git.localPath, ".git")
	hooks := filepath.Join(git, "hooks")
	require.NoError(t, os.MkdirAll(hooks, 0o755))
	for _, name := range []string{"post-checkout", "post-merge", "pre-commit", "commit-msg", "post-commit", "pre-push", "reference-transaction", "post-index-change"} {
		require.NoError(t, os.WriteFile(filepath.Join(hooks, name), []byte(program), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(git, "monitor"), []byte(program), 0o755))
	gitRun(t, c.git.localPath, "config", "core.fsmonitor", filepath.Join(git, "monitor"))
	gitRun(t, c.git.localPath, "config", "core.hooksPath", hooks)
	gitRun(t, c.git.localPath, "status")
	require.FileExists(t, ran, "the programs run when git is left to itself")
	require.NoError(t, os.Remove(ran))

	commitTo(t, h, "main", map[string]string{"new.md": "# New\n"})
	report, err := c.Publish(t.Context(), []platconn.DocumentTranslation{guide}, platconn.PublishOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, report.Files)
	assert.Contains(t, words(t, c), "New")
	assert.NoFileExists(t, ran)
}

// The push target is checked before the delivery branch is made. An address
// refused by then leaves the checkout on the tracked branch as it was pulled,
// and the forge without a delivery.
func TestForgeDelivery_ARefusedPushTargetTouchesNothing(t *testing.T) {
	h := gitHosts(t, "one")[0]
	checkoutRoot(t)
	c := forgeAt(t, "ws", h)
	doc := readme(t, c)
	commitTo(t, h, "main", map[string]string{"new.md": "# New\n"})
	tip := gitRun(t, h.bare, "rev-parse", "main")

	// The host's name leads to a public address for the pull and to a private
	// one from then on.
	lookups := 0
	t.Cleanup(safehttp.InstallTestNetwork(safehttp.WithLookup(func(context.Context, string) ([]netip.Addr, error) {
		lookups++
		if lookups == 1 {
			return []netip.Addr{netip.MustParseAddr(publicGitAddr)}, nil
		}
		return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
	})))
	_, err := c.Publish(t.Context(), []platconn.DocumentTranslation{doc}, platconn.PublishOptions{})
	require.Error(t, err)
	assert.Equal(t, 2, lookups, "the pull went through and the push was refused: %v", err)

	dir := c.git.localPath
	assert.Equal(t, "main\n", gitRun(t, dir, "branch", "--show-current"))
	assert.Equal(t, tip, gitRun(t, dir, "rev-parse", "HEAD"), "the checkout holds what was pulled and no commit of its own")
	assert.Empty(t, gitRun(t, dir, "branch", "--list", DefaultDeliveryBranch))
	assert.False(t, delivered(t, h))
}
