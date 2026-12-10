package host

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// gitIn runs git in dir with no configuration of the machine's, as the
// author env names.
func gitIn(t *testing.T, dir string, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_COMMITTER_NAME=CI", "GIT_COMMITTER_EMAIL=ci@example.com")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

// importOp is the one import operation the log of a checkout records.
func importOp(t *testing.T, a *App, recipe string) contextop.ImportSource {
	t.Helper()
	ops := recordedOps(t, a, recipe)
	require.Len(t, ops, 1)
	require.Equal(t, contextop.KindImport, ops[0].Kind)
	require.NotNil(t, ops[0].Import)
	return *ops[0].Import
}

// A terms file an agent committed carries the commit's authorship on the
// import operation: the person who authored the commit, and the agent its
// trailer names. The person running the import stays its actor.
func TestImport_RecordsWhoWroteTheFileFromGit(t *testing.T) {
	_, err := exec.LookPath("git")
	require.NoError(t, err, "these tests read real git history, and every CI runner has git")
	c := newTwoCheckoutProject(t)
	ctx := context.Background()
	writeTermsSource(t, c.aRoot, map[string]string{"project": "prosjekt"})
	ada := []string{"GIT_AUTHOR_NAME=Ada", "GIT_AUTHOR_EMAIL=ada@example.com"}
	gitIn(t, c.aRoot, nil, "init", "-q")
	gitIn(t, c.aRoot, ada, "add", ".")
	gitIn(t, c.aRoot, ada, "commit", "-q", "-m",
		"Add terms\n\nCo-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>\nClaude-Session: https://claude.ai/code/session_x")

	_, err = c.a.ImportProjectContext(ctx, c.aRecipe, ContextImportRequest{})
	require.NoError(t, err)

	src := importOp(t, c.a, c.aRecipe)
	require.NotNil(t, src.WrittenBy, "a committed file carries its author")
	assert.Equal(t, "Claude", src.WrittenBy.Agent)
	assert.Equal(t, "https://claude.ai/code/session_x", src.WrittenBy.Session)
	assert.Equal(t, "ada@example.com", src.WrittenBy.Email)
	got, ok := src.AuthorshipOf("project")
	require.True(t, ok)
	assert.Equal(t, "Claude", got.Agent)

	// The terms write that read the file in names the import as its cause,
	// so a venue tells which import created each concept from the log.
	ops := recordedOps(t, c.a, c.aRecipe)
	pkg, _, err := c.a.ProjectContextPackage(ctx, c.aRecipe)
	require.NoError(t, err)
	var causes []string
	for _, doc := range pkg.Layout {
		if !strings.HasPrefix(doc.Path, workspace.RemoteLogDir) {
			continue
		}
		seg, err := workspace.DecodeSegment(doc.Data, "prj_twocheckoutsaaaaaaaaaaaaaaaaaaaa")
		require.NoError(t, err)
		for _, op := range seg {
			if op.Kind != projector.KindTerms {
				continue
			}
			origin, err := projector.OriginOf(op)
			require.NoError(t, err)
			assert.Equal(t, "import", origin.By)
			causes = append(causes, origin.Cause)
		}
	}
	require.NotEmpty(t, causes, "the import wrote terms")
	for _, cause := range causes {
		assert.Equal(t, ops[0].ID, cause)
	}
}

// A terms file outside git carries no authorship, and the importer is its
// author.
func TestImport_WithoutGitCarriesNoAuthorship(t *testing.T) {
	c := newTwoCheckoutProject(t)
	ctx := context.Background()
	writeTermsSource(t, c.aRoot, map[string]string{"project": "prosjekt"})

	_, err := c.a.ImportProjectContext(ctx, c.aRecipe, ContextImportRequest{})
	require.NoError(t, err)

	src := importOp(t, c.a, c.aRecipe)
	assert.Nil(t, src.WrittenBy)
	assert.Empty(t, src.Rows)
	_, ok := src.AuthorshipOf("project")
	assert.False(t, ok, "no history names an author, so the operation's actor is the author")
}

// A file read before its history named anyone gets its authorship once, on
// a later import of the same bytes: a record that says who wrote the file
// and reads nothing in. A file outside git, and one a record already speaks
// for, get none.
func TestImport_AttributesAnUnchangedFileOnce(t *testing.T) {
	_, err := exec.LookPath("git")
	require.NoError(t, err, "these tests read real git history, and every CI runner has git")
	c := newTwoCheckoutProject(t)
	ctx := context.Background()
	writeTermsSource(t, c.aRoot, map[string]string{"project": "prosjekt"})
	_, err = c.a.ImportProjectContext(ctx, c.aRecipe, ContextImportRequest{})
	require.NoError(t, err)
	require.Nil(t, importOp(t, c.a, c.aRecipe).WrittenBy, "read outside git")

	_, err = c.a.ImportProjectContext(ctx, c.aRecipe, ContextImportRequest{})
	require.NoError(t, err)
	require.Len(t, recordedOps(t, c.a, c.aRecipe), 1, "a file outside git gets no record")

	ada := []string{"GIT_AUTHOR_NAME=Ada", "GIT_AUTHOR_EMAIL=ada@example.com"}
	gitIn(t, c.aRoot, nil, "init", "-q")
	gitIn(t, c.aRoot, ada, "add", ".")
	gitIn(t, c.aRoot, ada, "commit", "-q", "-m",
		"Add terms\n\nCo-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>")
	for range 2 {
		res, err := c.a.ImportProjectContext(ctx, c.aRecipe, ContextImportRequest{})
		require.NoError(t, err)
		assert.Zero(t, res.Concepts, "the same bytes read nothing in")
	}

	ops := recordedOps(t, c.a, c.aRecipe)
	require.Len(t, ops, 2, "one record says who wrote the file, however often it is imported")
	var attribution *contextop.ImportSource
	for _, op := range ops {
		if op.Import != nil && op.Import.Attributes {
			attribution = op.Import
		}
	}
	require.NotNil(t, attribution)
	assert.Zero(t, attribution.Count)
	got, ok := attribution.AuthorshipOf("project")
	require.True(t, ok)
	assert.Equal(t, "Claude", got.Agent)
}
