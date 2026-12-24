package backend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/kapi-desktop/backend/sample"
)

// openKapimart opens a copy of the kapimart sample, on a data root of its own.
func openKapimart(t *testing.T) (*App, string, string) {
	t.Helper()
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("KAPI_DATA_DIR", t.TempDir())
	app := NewApp()
	t.Cleanup(func() { app.shutdownEngine() })
	dir := t.TempDir()
	require.NoError(t, sample.Scaffold("kapimart", dir))
	tab, err := app.OpenProject(filepath.Join(dir, "kapi.yaml"))
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	return app, tab.ID, dir
}

// passageAt sends a finding's place to the Passage binding, as the panel does.
func passageAt(t *testing.T, app *App, tabID, place string) passageAnswer {
	t.Helper()
	raw, err := app.Passage(tabID, `{"ref":`+place+`,"extent":"container","marks":["term","finding","voice"]}`)
	require.NoError(t, err)
	var got passageAnswer
	require.NoError(t, json.Unmarshal([]byte(raw), &got))
	return got
}

// TestPassage_OfAFinding: a finding of a run opens the passage it sits in, for
// one finding of each rule in each file and language. The words it is about are there, the text is at the revision the check
// read, and the passage carries the finding as a mark at the same place.
func TestPassage_OfAFinding(t *testing.T) {
	app, tabID, _ := openKapimart(t)
	summary, err := app.OverviewSummary(tabID)
	require.NoError(t, err)
	res, err := app.RunChecks(tabID, ProjectFilter{Languages: summary.TargetLanguages})
	require.NoError(t, err)

	placed, onTranslation := 0, 0
	read := map[string]bool{}
	for _, f := range res.Files {
		for _, df := range f.Findings {
			sort := strings.Join([]string{f.Path, df.Check, df.Category, df.Field, df.Locale}, "|")
			if df.Place == "" || read[sort] {
				continue
			}
			read[sort] = true
			placed++
			var at passage.Address
			require.NoError(t, json.Unmarshal([]byte(df.Place), &at))
			got := passageAt(t, app, tabID, df.Place)
			require.Nil(t, got.Error, "%s", df.Place)
			p := got.Passage
			assert.Empty(t, p.Unread, "every kind asked for was read")

			var unit passage.Unit
			for _, u := range p.Units {
				if u.Ref.Block == at.Block {
					unit = u
				}
			}
			require.Equal(t, at.Block, unit.Ref.Block, "the passage holds the block")
			if df.Field == "target" {
				onTranslation++
				require.NotNil(t, unit.Edition)
				assert.Equal(t, df.Rev, unit.Edition.Rev)
			} else {
				assert.Equal(t, df.Rev, unit.Source.Rev)
			}
			if at.Words != "" {
				require.NotNil(t, p.Words)
				assert.True(t, p.Words.Found, "%q", at.Words)
			}
			found := false
			for _, m := range p.Marks {
				if m.Ref.Block != at.Block {
					continue
				}
				// A term a translation misses is marked on the words that ask
				// for it, and names the rule rather than the sentence a check
				// prints.
				missed := df.Field == "target" && df.Check == "terms" && m.State == string(passage.TermMissed)
				found = found || missed || m.Title == df.Message
			}
			assert.True(t, found, "the passage marks %s: %s\n%+v", df.Place, df.Message, p.Marks)
		}
	}
	assert.Positive(t, placed, "the sample holds findings on blocks")
	assert.Positive(t, onTranslation, "and on a translation")
}

// TestPassage_OfAPlaceThatWent: a file edited after the run keeps the finding
// it was reported on. The passage says the block has gone.
func TestPassage_OfAPlaceThatWent(t *testing.T) {
	app, tabID, dir := openKapimart(t)
	res, err := app.RunChecks(tabID, ProjectFilter{})
	require.NoError(t, err)
	var place string
	for _, f := range res.Files {
		for _, df := range f.Findings {
			if place == "" {
				place = df.Place
			}
		}
	}
	require.NotEmpty(t, place)
	var at passage.Address
	require.NoError(t, json.Unmarshal([]byte(place), &at))
	require.NoError(t, os.Remove(filepath.Join(dir, filepath.FromSlash(at.Doc))))

	got := passageAt(t, app, tabID, place)
	assert.Nil(t, got.Passage)
	require.NotNil(t, got.Error)
	assert.Equal(t, change.CodeNotFound, got.Error.Code)
	assert.Equal(t, "doc", got.Error.Field)
}
