package host

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/project"
)

const notInFilesLine = " translation(s) are ready and not in the language files."

// filesOfWithheld is the project of parkedReviewProject, in which a person has
// to approve two languages of four texts each.
type filesOfWithheld struct {
	t      *testing.T
	a      *App
	cmd    *EnvCommand
	recipe string
	dir    string
}

func newFilesOfWithheld(t *testing.T) *filesOfWithheld {
	a, cmd, recipe, dir := parkedReviewProject(t)
	return &filesOfWithheld{t: t, a: a, cmd: cmd, recipe: recipe, dir: dir}
}

// up runs `kapi up` and checks that the summary has the count of the result, or
// no line where nothing is missing from the files.
func (p *filesOfWithheld) up() ConvergeOutput {
	p.t.Helper()
	out, _ := runConverge(p.t, p.a, p.cmd, p.recipe)
	require.False(p.t, out.Converged, "a person has to approve")
	var text bytes.Buffer
	require.NoError(p.t, out.FormatText(&text))
	if out.NotInFiles == 0 {
		assert.NotContains(p.t, text.String(), notInFilesLine)
	} else {
		assert.Contains(p.t, text.String(), itoa(out.NotInFiles)+notInFilesLine)
	}
	return out
}

func (p *filesOfWithheld) merge() {
	p.t.Helper()
	cmd, _, stderr := mergeCommand(p.t, p.recipe)
	require.NoError(p.t, p.a.MergeFromProjectStore(cmd), stderr.String())
}

// edit changes the texts of a JSON file of the project.
func (p *filesOfWithheld) edit(rel string, change func(map[string]string)) {
	p.t.Helper()
	path := filepath.Join(p.dir, filepath.FromSlash(rel))
	data, err := os.ReadFile(path)
	require.NoError(p.t, err)
	texts := map[string]string{}
	require.NoError(p.t, json.Unmarshal(data, &texts))
	change(texts)
	data, err = json.MarshalIndent(texts, "", "  ")
	require.NoError(p.t, err)
	require.NoError(p.t, os.WriteFile(path, data, 0o644))
}

func (p *filesOfWithheld) texts(rel string) map[string]string {
	p.t.Helper()
	var out map[string]string
	p.edit(rel, func(texts map[string]string) { out = maps.Clone(texts) })
	return out
}

// The summary counts the translations that the language files do not have, and
// not all that wait for a person: `kapi merge` writes them to the files, where
// they go on waiting.
func TestConverge_CountsTheTranslationsThatTheFilesDoNotHave(t *testing.T) {
	const nb, nl = "site/locales/nb.json", "site/locales/nl.json"

	t.Run("before and after a merge", func(t *testing.T) {
		p := newFilesOfWithheld(t)
		for _, run := range []string{"first", "second"} {
			out := p.up()
			assert.Equal(t, 8, out.NotInFiles, "%s run: no language has a file", run)
			assert.Equal(t, 8, out.WaitingForReview, run)
		}
		p.merge()
		for range 2 {
			out := p.up()
			assert.Zero(t, out.NotInFiles, "the files have all of them")
			assert.Equal(t, 8, out.WaitingForReview, "a person still has to read them")
		}
	})

	t.Run("a text is missing from one file", func(t *testing.T) {
		p := newFilesOfWithheld(t)
		p.up()
		p.merge()
		p.edit(nb, func(texts map[string]string) { delete(texts, "cta") })
		assert.Equal(t, 1, p.up().NotInFiles)
		require.NotContains(t, p.texts(nb), "cta", "the run does not write it")
		p.merge()
		require.Contains(t, p.texts(nb), "cta")
		assert.Zero(t, p.up().NotInFiles)
	})

	t.Run("one language has a file", func(t *testing.T) {
		p := newFilesOfWithheld(t)
		p.up()
		p.merge()
		require.NoError(t, os.Remove(filepath.Join(p.dir, filepath.FromSlash(nl))))
		assert.Equal(t, 4, p.up().NotInFiles)
	})

	t.Run("an original changed", func(t *testing.T) {
		p := newFilesOfWithheld(t)
		p.up()
		p.merge()
		p.edit("src/en.json", func(texts map[string]string) { texts["cta"] = "Plan your crossing" })
		assert.Equal(t, 2, p.up().NotInFiles, "the new draft in each language")
		p.merge()
		assert.Zero(t, p.up().NotInFiles)
	})

	// The flow of the project drafts each text, so the draft is different from
	// the correction, and a merge leaves the correction in the file.
	t.Run("a translation was corrected", func(t *testing.T) {
		p := newFilesOfWithheld(t)
		p.up()
		p.merge()
		p.edit(nb, func(texts map[string]string) { texts["cta"] = "Planlegg en overfart" })
		assert.Zero(t, p.up().NotInFiles)
		p.merge()
		assert.Equal(t, "Planlegg en overfart", p.texts(nb)["cta"])
	})

	t.Run("a run that writes the files itself", func(t *testing.T) {
		p := newFilesOfWithheld(t)
		proj, err := project.Load(p.recipe)
		require.NoError(t, err)
		proj.Defaults.Materialize = ""
		require.NoError(t, project.Save(p.recipe, proj))
		for range 2 {
			assert.Zero(t, p.up().NotInFiles)
			assert.Len(t, p.texts(nb), 4)
		}
	})
}
