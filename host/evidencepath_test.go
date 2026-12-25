package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Evidence is recorded by its path in the project however the caller spelled
// it, and the rule sits at the point of that file.
func TestRecordContextObservation_NamesTheFileByItsPathInTheProject(t *testing.T) {
	const file = "app/strings.md"
	point := map[string]string{"product": "quickcast", "channel": "app"}
	tests := []struct {
		name string
		path func(t *testing.T, root string) string
	}{
		{"the path in the project", func(*testing.T, string) string { return file }},
		{"an absolute path", func(_ *testing.T, root string) string { return filepath.Join(root, "app", "strings.md") }},
		{"an absolute path through a link", func(t *testing.T, root string) string {
			link := filepath.Join(t.TempDir(), "site")
			require.NoError(t, os.Symlink(root, link))
			return filepath.Join(link, "app", "strings.md")
		}},
		{"a path typed in the file's folder", func(t *testing.T, root string) string {
			t.Chdir(filepath.Join(root, "app"))
			return "strings.md"
		}},
		{"a path typed in another folder", func(t *testing.T, root string) string {
			t.Chdir(filepath.Join(root, "docs"))
			return "../app/strings.md"
		}},
		{"the path in the project, from another folder", func(t *testing.T, root string) string {
			t.Chdir(filepath.Join(root, "docs"))
			return file
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, _ := contextOpsApp(t)
			root := channelProject(t, "evidence-path")
			seen := []optypes.Evidence{{Path: tt.path(t, root), Quote: "We utilise the widget."}}

			noted, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
				Actor: person, Project: recipeOf(root), Term: "use", InsteadOf: []string{"utilise"}, Evidence: seen,
			})
			require.NoError(t, err)
			require.Len(t, noted.Evidence, 1)
			assert.Equal(t, file, noted.Evidence[0].Path)
			assert.NotEmpty(t, noted.Evidence[0].Unit, "the block that holds the quote is found")
			assert.Equal(t, point, noted.Scope.Coordinates)

			corrected, err := app.RecordContextCorrection(t.Context(), ContextCorrectRequest{
				Actor: person, Project: recipeOf(root), From: "utilise", To: "use", Evidence: seen,
			})
			require.NoError(t, err)
			require.Len(t, corrected.Evidence, 1)
			assert.Equal(t, file, corrected.Evidence[0].Path)
			assert.Equal(t, point, corrected.Scope.Coordinates)
		})
	}
}

// A file outside the project is refused, and nothing is recorded.
func TestRecordContextObservation_RefusesAFileOutsideTheProject(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := channelProject(t, "evidence-outside")
	outside := filepath.Join(t.TempDir(), "notes.md")
	require.NoError(t, os.WriteFile(outside, []byte("We utilise the widget.\n"), 0o600))

	for _, path := range []string{outside, "../notes.md"} {
		seen := []optypes.Evidence{{Path: "app/strings.md"}, {Path: path}}
		_, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
			Actor: person, Project: recipeOf(root), Text: "the widget is new", Evidence: seen,
		})
		require.ErrorContains(t, err, path+" is outside this project")
		_, err = app.RecordContextCorrection(t.Context(), ContextCorrectRequest{
			Actor: person, Project: recipeOf(root), From: "utilise", To: "use", Evidence: seen,
		})
		require.ErrorContains(t, err, path+" is outside this project")
	}
	recorded, err := app.ContextOperations(t.Context(), ContextLogRequest{Project: recipeOf(root)})
	require.NoError(t, err)
	assert.Empty(t, recorded.Operations)
}

// The evidence of a change set is recorded with its term, by the same rule. A
// set that records nothing in the project's context keeps the path it gives.
func TestSetEvidenceInProject(t *testing.T) {
	root := channelProject(t, "evidence-set")
	outside := filepath.Join(t.TempDir(), "notes.md")
	term := []change.Op{{Kind: change.KindTerm, Body: &change.Term{Action: "upsert", Term: "use"}}}
	content := []change.Op{{Kind: change.KindSetContent, Body: &change.SetContent{}}}

	given := change.Set{Ops: term, Evidence: []change.Evidence{{Path: filepath.Join(root, "app", "strings.md")}}}
	set, err := setEvidenceInProject(recipeOf(root), given)
	require.NoError(t, err)
	assert.Equal(t, "app/strings.md", set.Evidence[0].Path)
	assert.True(t, filepath.IsAbs(given.Evidence[0].Path), "the caller's set is left as it is")

	_, err = setEvidenceInProject(recipeOf(root), change.Set{Ops: term, Evidence: []change.Evidence{{URL: "https://example.com/"}, {Path: outside}}})
	var refused *change.Error
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, change.CodeInvalid, refused.Code)
	assert.Equal(t, "/evidence/1/path", refused.Pointer)

	set, err = setEvidenceInProject(recipeOf(root), change.Set{Ops: content, Evidence: []change.Evidence{{Path: outside}}})
	require.NoError(t, err)
	assert.Equal(t, outside, set.Evidence[0].Path)
}

// Without a checkout there is nothing to compare an absolute path with.
func TestEvidencePath_WithoutACheckout(t *testing.T) {
	for path, want := range map[string]string{"app/strings.md": "app/strings.md", "./app/strings.md": "app/strings.md"} {
		rel, ok := evidencePath("", path)
		assert.True(t, ok, path)
		assert.Equal(t, want, rel)
	}
	for _, path := range []string{filepath.Join(t.TempDir(), "strings.md"), "../strings.md"} {
		_, ok := evidencePath("", path)
		assert.False(t, ok, path)
	}
}
