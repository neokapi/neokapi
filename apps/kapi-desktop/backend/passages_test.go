package backend

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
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
	app := newTestApp(t)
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

// pictureBody is a paragraph with a picture in it, which the relationship r1 names.
const pictureBody = `<w:p><w:r><w:t xml:space="preserve">See </w:t></w:r><w:r><w:drawing><wp:inline xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing">` +
	`<wp:extent cx="952500" cy="476250"/><wp:docPr id="1" name="" descr="The pier"/><a:graphic xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:graphicData>` +
	`<pic:pic xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:blipFill><a:blip xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" r:embed="r1"/></pic:blipFill></pic:pic>` +
	`</a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`

// TestDocumentPicture: the page of a document gets its pictures out of the file,
// by the ids a passage gives them, and nothing else.
func TestDocumentPicture(t *testing.T) {
	var pier bytes.Buffer
	require.NoError(t, png.Encode(&pier, image.NewGray(image.Rect(0, 0, 4, 2))))
	app := newTestApp(t)
	tab, root := changeProject(t, app, map[string]string{"guide.docx": wordFile(t, pictureBody,
		[2]string{"word/_rels/document.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/pier.png"/></Relationships>`},
		[2]string{"word/media/pier.png", pier.String()},
		[2]string{"word/media/page.png", "<!doctype html><script>alert(1)</script>"},
	)}, []string{"guide.docx"}, "")
	require.NoError(t, os.WriteFile(filepath.Join(root, "beside.png"), pier.Bytes(), 0o600))

	raw, err := app.Passage(tab, `{"ref":{"doc":"guide.docx"},"extent":"document"}`)
	require.NoError(t, err)
	var got passageAnswer
	require.NoError(t, json.Unmarshal([]byte(raw), &got))
	var shown []passage.Picture
	for _, u := range got.Passage.Units {
		shown = append(shown, u.Pictures...)
	}
	require.Len(t, shown, 1)
	assert.Equal(t, "The pier", shown[0].Text)

	read := func(doc, id string) (a pictureAnswer) {
		raw, err := app.DocumentPicture(tab, doc, id)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal([]byte(raw), &a))
		return a
	}
	assert.Equal(t, pictureAnswer{URL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(pier.Bytes())}, read("guide.docx", shown[0].ID))
	for id, why := range map[string]change.Code{
		"word/media/page.png": change.CodeUnsupported,
		"word/document.xml":   change.CodeUnsupported,
		"word/media/none.png": change.CodeNotFound,
		"beside.png":          change.CodeNotFound,
		"../beside.png":       change.CodeNotFound,
		"":                    change.CodeNotFound,
	} {
		a := read("guide.docx", id)
		require.NotNil(t, a.Error, id)
		assert.Equal(t, why, a.Error.Code, id)
		assert.Empty(t, a.URL, id)
	}
	assert.NotNil(t, read("beside.png", "").Error, "a file that is no document of the project")
}
