package host

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/kpz"
)

// A source extracted twice has a skeleton in each batch. The snapshot carries
// the newer one, whatever order the batch directories list in.
func TestSnapshotCarriesTheNewestSkeletonOfASource(t *testing.T) {
	root := t.TempDir()
	layout := project.LayoutAt(filepath.Join(root, "project"))
	layout.LocalDir = filepath.Join(root, "project", "state")

	write := func(batch, createdAt, hash, skeleton string) {
		dir, err := project.EnsureExtractionDir(layout, batch)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, project.SkeletonFilename(hash)), []byte(skeleton), 0o644))
		require.NoError(t, project.SaveExtractionManifest(layout, &project.ExtractionManifest{
			BatchID: batch, CreatedAt: createdAt,
			Pairs: []project.ExtractionPair{{TargetLocale: "fr", Files: []project.ExtractionFile{{
				Source: "doc.md", SourceHash: "sha256:" + hash, Format: "markdown", Skeleton: project.SkeletonFilename(hash),
			}}}},
		}))
	}
	// The older batch's id sorts first.
	write("0aaa", "2026-12-01T10:00:00Z", "old", "the page as it was")
	write("ffff", "2026-12-02T10:00:00Z", "new", "the page as it is")

	pkg := &kpz.Package{}
	require.NoError(t, collectProjectSources(pkg, layout, false))
	require.Len(t, pkg.Sources, 1)
	assert.Equal(t, "sha256:new", pkg.Sources[0].ContentHash)
	require.Len(t, pkg.Skeletons, 1)
	rc, err := pkg.Skeletons[0].Content.Open()
	require.NoError(t, err)
	defer rc.Close()
	got, err := io.ReadAll(rc)
	require.NoError(t, err)
	assert.Equal(t, "the page as it is", string(got))
}
