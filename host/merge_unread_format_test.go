package host

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/output"
)

// `kapi merge` writes the localized files for every declared source from the
// project store. A collection in a format no installed reader opens has nothing
// in the store and cannot be rewritten, so the merge leaves it out, names it,
// and writes the rest.

// declareLayout adds a translated okf_idml collection to the project, and when
// keepApp is false removes the readable JSON collection.
func declareLayout(t *testing.T, recipe, dir string, keepApp bool) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "pkg"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pkg", "doc.idml"), []byte("<doc>Hello</doc>\n"), 0o644))
	proj, err := project.Load(recipe)
	require.NoError(t, err)
	if !keepApp {
		proj.Collections = nil
	}
	proj.Collections = append(proj.Collections, project.Collection{
		Name: "layout",
		Content: []project.ContentItem{{
			Path: "pkg/doc.idml", Target: "pkg/doc.{lang}.idml",
			Format: &project.FormatSpec{Name: "okf_idml"},
		}},
	})
	require.NoError(t, project.Save(recipe, proj))
}

func mergeCommand(t *testing.T, recipe string) (*EnvCommand, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	cmd := NewEnvCommand(t.Context(), "merge")
	AddProjectFlag(cmd)
	cmd.Flags().String("output-format", "json", "")
	cmd.Flags().Bool("no-memory-update", false, "")
	require.NoError(t, cmd.Flags().Set("project", recipe))
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	return cmd, &stdout, &stderr
}

func TestMergeFromProjectStoreSkipsContentWithNoReader(t *testing.T) {
	a, recipe, dir := newMultiLocaleProject(t)
	declareLayout(t, recipe, dir, true)
	translateIntoStore(t, a, recipe, dir, model.LocaleID("nb"))

	cmd, stdout, stderr := mergeCommand(t, recipe)
	require.NoError(t, a.MergeFromProjectStore(cmd), "a missing plugin leaves the rest mergeable: %s", stderr.String())

	var out output.MergeStoreOutput
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &out), stdout.String())
	assert.Positive(t, out.Written, "the readable collection was written")
	_, err := os.Stat(filepath.Join(dir, "src", "nb.json"))
	require.NoError(t, err, "the readable translation is on disk")
	requireNoReader(t, out.Warnings, "pkg/doc.idml", "okf_idml", "okapi-bridge")
	assert.Contains(t, stderr.String(), `no reader for format "okf_idml"`)
}

func TestMergeFromProjectStoreOverOnlyUnreadableContentFails(t *testing.T) {
	a, recipe, dir := newMultiLocaleProject(t)
	declareLayout(t, recipe, dir, false)

	cmd, _, _ := mergeCommand(t, recipe)
	err := a.MergeFromProjectStore(cmd)
	require.Error(t, err, "a merge over nothing it can read never reports success")
	assert.Contains(t, err.Error(), "nothing was materialized")
	assert.Contains(t, err.Error(), "kapi plugins install okapi-bridge")
}

// A merge that writes nothing says what it compared and why: in a checkout
// that pulls from a server, the pull writes the translations; in a local
// checkout, the store holds none, or every target already holds them.
func TestMergeFromProjectStoreExplainsAnEmptyMerge(t *testing.T) {
	for _, tc := range []struct {
		name   string
		server bool
		stored bool
		want   string
	}{
		{name: "a checkout that pulls", server: true, want: output.MergeNotePulled},
		{name: "a local checkout with an empty store",
			want: "The project store contains no translation for nb, de. kapi up drafts them into the store, and kapi merge -i merges a file a translator returned."},
		{name: "a local checkout whose targets are current", stored: true,
			want: "Compared 1 target file(s) for nb with the project store. Each already contains the stored translation."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, recipe, dir := newMultiLocaleProject(t)
			if tc.server {
				f, err := os.OpenFile(recipe, os.O_APPEND|os.O_WRONLY, 0)
				require.NoError(t, err)
				_, err = f.WriteString("server:\n  url: https://server.invalid/ws/proj\n")
				require.NoError(t, err)
				require.NoError(t, f.Close())
			}
			if tc.stored {
				translateIntoStore(t, a, recipe, dir, "nb")
				cmd, _, stderr := mergeCommand(t, recipe)
				require.NoError(t, a.MergeFromProjectStore(cmd), stderr.String())
			}

			cmd, stdout, stderr := mergeCommand(t, recipe)
			require.NoError(t, a.MergeFromProjectStore(cmd), stderr.String())
			var out output.MergeStoreOutput
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &out), stdout.String())
			assert.Zero(t, out.Written)
			assert.Equal(t, tc.want, out.Note)
		})
	}
}

// Every collection that names no target leaves nothing to write, and the
// merge says so.
func TestEmptyMergeNoteNamesASourceOnlyProject(t *testing.T) {
	assert.Equal(t, "Every collection is source-only (it has no target:), so there is no target file to write.",
		emptyMergeNote(materializeScope{SourceOnly: 2}, false))
	assert.Contains(t, emptyMergeNote(materializeScope{WithoutEngine: 1}, false), "without the engine")
	assert.Equal(t, "The project store contains translations for nb, but none of the 3 file(s) kapi.yaml declares.",
		emptyMergeNote(materializeScope{Files: 3, Held: []model.LocaleID{"nb"}}, false))
}

// A locale held in the project store or read from a file reaches the note
// as plain text on one line.
func TestEmptyMergeNotePrintsLocalesAsPlainText(t *testing.T) {
	note := emptyMergeNote(materializeScope{Files: 1, Asked: []model.LocaleID{"nb\x1b[2J", "de\nx"}}, false)
	assert.NotContains(t, note, "\x1b")
	assert.NotContains(t, note, "\n")
	assert.Contains(t, note, "for nb [2J, de x.")
}
