package connector

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/forge"
	"github.com/neokapi/neokapi/core/registry"
)

// fakeCommitter is a forge client that commits files.
type fakeCommitter struct {
	fakeForgeClient
	commit  string
	commits []forge.CommitRequest
}

func (f *fakeCommitter) CommitFiles(_ context.Context, req forge.CommitRequest) (string, error) {
	f.commits = append(f.commits, req)
	return f.commit, nil
}

func deliveryConnector(t *testing.T) (*ForgeConnector, *fakeCommitter) {
	t.Helper()
	c, err := NewForgeConnector(registry.NewFormatRegistry(), map[string]string{
		"repo": "https://github.com/acme/site.git", "token": "tok", "project_id": "proj-1",
		"pr_title": "Converged content", WorkspaceConfigKey: "ws",
	})
	require.NoError(t, err)
	fake := &fakeCommitter{commit: "c0ffee"}
	c.newClient = func(token string) forge.Client { fake.token = token; return fake }
	return c, fake
}

const base = "0123456789abcdef0123456789abcdef01234567"

// A delivery commits the files on the delivery branch over the commit they
// were made against and keeps the pull request open against the tracked
// branch.
func TestDeliverFiles(t *testing.T) {
	c, fake := deliveryConnector(t)
	res, err := c.DeliverFiles(t.Context(), FileDelivery{
		BaseSHA: base, Files: []forge.FileChange{{Path: "i18n/nb.json", Content: []byte("{}")}},
		Body: "What the loop brought home.",
	})
	require.NoError(t, err)
	assert.Equal(t, "c0ffee", res.Commit)
	assert.Equal(t, DeliveryUpdated, res.Outcome, "the fake finds the pull request open")
	require.NotNil(t, res.PR)
	assert.Equal(t, 1, res.PR.Number)
	require.Len(t, fake.commits, 1)
	assert.Equal(t, base, fake.commits[0].BaseSHA)
	assert.Equal(t, "main", fake.commits[0].TrackedBranch)
	assert.Equal(t, DefaultDeliveryBranch, fake.commits[0].HeadBranch)
	assert.Equal(t, "Converged content", fake.req.Title, "the connector's title when the delivery names none")
	assert.Equal(t, "main", fake.req.BaseBranch)
}

// Files that match the base leave the pull request alone.
func TestDeliverFiles_NothingChanged(t *testing.T) {
	c, fake := deliveryConnector(t)
	fake.commit = ""
	res, err := c.DeliverFiles(t.Context(), FileDelivery{
		BaseSHA: base, Files: []forge.FileChange{{Path: "a.json", Content: []byte("{}")}},
	})
	require.NoError(t, err)
	assert.Empty(t, res.Commit)
	assert.Equal(t, DeliveryUnchanged, res.Outcome)
	assert.Nil(t, res.PR)
	assert.Zero(t, fake.called)
}

// A delivery that names a path outside the repository, inside .git, twice,
// or with a mode git does not store for a file, is refused before the forge
// is called.
func TestDeliverFiles_Refusals(t *testing.T) {
	file := func(p string) []forge.FileChange { return []forge.FileChange{{Path: p, Content: []byte("x")}} }
	cases := map[string]FileDelivery{
		"short base":   {BaseSHA: "abc", Files: file("a")},
		"no files":     {BaseSHA: base},
		"parent":       {BaseSHA: base, Files: file("../etc/passwd")},
		"inner parent": {BaseSHA: base, Files: file("a/../../b")},
		"absolute":     {BaseSHA: base, Files: file("/etc/passwd")},
		"git dir":      {BaseSHA: base, Files: file(".git/config")},
		"nested git":   {BaseSHA: base, Files: file("sub/.GIT/hooks/pre-commit")},
		"unclean":      {BaseSHA: base, Files: file("a//b")},
		"backslash":    {BaseSHA: base, Files: file(`a\b`)},
		"twice":        {BaseSHA: base, Files: append(file("a"), file("a")...)},
		"symlink mode": {BaseSHA: base, Files: []forge.FileChange{{Path: "a", Mode: "120000"}}},
		"too many":     {BaseSHA: base, Files: make([]forge.FileChange, MaxDeliveredFiles+1)},
	}
	for name, d := range cases {
		c, fake := deliveryConnector(t)
		_, err := c.DeliverFiles(t.Context(), d)
		require.ErrorIs(t, err, ErrDeliveryRefused, name)
		assert.Empty(t, fake.commits, name)
		assert.False(t, strings.Contains(err.Error(), "tok"), name)
	}
}
