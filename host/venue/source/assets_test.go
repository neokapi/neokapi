package source

import (
	"archive/zip"
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	bproject "github.com/neokapi/neokapi/host/venue/project"

	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/venue/connector"
)

// mediaFile is a Word file with a text and these media, by name and size.
func mediaFile(t *testing.T, text string, media map[string]int) string {
	t.Helper()
	parts := map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels":         `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml":   `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>` + text + `</w:t></w:r></w:p></w:body></w:document>`,
	}
	for name, size := range media {
		parts["word/media/"+name] = strings.Repeat(name, size/len(name)+1)[:size]
	}
	var file bytes.Buffer
	zw := zip.NewWriter(&file)
	for name, content := range parts {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		require.NoError(t, err)
		_, err = w.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return file.String()
}

var everyKind = map[string]int{"image1.PNG": 900, "image2.jpeg": 5000, "clip.mp4": 7000, "bell.wav": 300}

// pushedMedia pushes two files of a project with this recipe, and returns the result
// and the media the server got, as "file: medium".
func pushedMedia(t *testing.T, recipe string, item map[string]string) (*connector.PushResult, []string) {
	t.Helper()
	srv := newScopeServer(t, "proj1", []venue.TreeItem{})
	content := coreproj.ContentItem{Path: "docs/*.docx", Extras: map[string]yaml.Node{}}
	for key, value := range item {
		var node yaml.Node
		require.NoError(t, yaml.Unmarshal([]byte(value), &node))
		content.Extras[key] = *node.Content[0]
	}
	conn := fileConnector(t, srv, []coreproj.Collection{
		{Name: "docs", Content: []coreproj.ContentItem{content}},
		{Name: "press", Content: []coreproj.ContentItem{{Path: "press/*.docx"}}},
	}, map[string]string{
		"docs/guide.docx": mediaFile(t, "The pier", everyKind),
		"press/kit.docx":  mediaFile(t, "The boat", map[string]int{"logo.png": 800}),
	})
	if recipe != "" {
		var spec bproject.AssetsSpec
		require.NoError(t, yaml.Unmarshal([]byte(recipe), &spec))
		require.NoError(t, spec.Validate())
		conn.project.Recipe.Assets = &spec
	}
	res, err := conn.Push(t.Context(), connector.PushOptions{})
	require.NoError(t, err)
	var got []string
	for _, a := range srv.assets {
		got = append(got, a.ItemName+": "+a.Filename)
	}
	return res, got
}

// TestPush_KeepsMediaOut: a project says which media a push leaves out, and none of
// it reaches the server.
func TestPush_KeepsMediaOut(t *testing.T) {
	all := []string{"docs/guide.docx: image1.PNG", "docs/guide.docx: image2.jpeg", "docs/guide.docx: clip.mp4", "docs/guide.docx: bell.wav", "press/kit.docx: logo.png"}
	for name, tc := range map[string]struct {
		recipe   string
		item     map[string]string
		out      []int // of all
		tooLarge []string
	}{
		"nothing said":        {},
		"enabled":             {recipe: "enabled: true"},
		"disabled":            {recipe: "enabled: false", out: []int{0, 1, 2, 3, 4}},
		"a kind of file":      {recipe: `exclude: ["*.png"]`, out: []int{0, 4}},
		"two patterns":        {recipe: `exclude: ["*.mp4", "bell.*"]`, out: []int{2, 3}},
		"a place in a file":   {recipe: `exclude: ["word/media/image*"]`, out: []int{0, 1}},
		"a document":          {recipe: `exclude: ["guide.docx"]`, out: []int{0, 1, 2, 3}},
		"a folder":            {recipe: `exclude: ["press/**"]`, out: []int{4}},
		"another folder":      {recipe: `exclude: ["media/**"]`},
		"a size":              {recipe: "max_size: 1kB", out: []int{1, 2}, tooLarge: []string{"docs/guide.docx: image2.jpeg (5 kB)", "docs/guide.docx: clip.mp4 (7 kB)"}},
		"exactly that size":   {recipe: "max_size: 7000"},
		"out for two reasons": {recipe: "{exclude: ['*.mp4'], max_size: 5 KB}", out: []int{2}},
		"off for a file":      {item: map[string]string{"assets": "false"}, out: []int{0, 1, 2, 3}},
		"a size for a file":   {recipe: "max_size: 6kB", item: map[string]string{"asset_max_size": "850"}, out: []int{0, 1, 2}, tooLarge: []string{"docs/guide.docx: image1.PNG (1 kB)", "docs/guide.docx: image2.jpeg (5 kB)", "docs/guide.docx: clip.mp4 (7 kB)"}},
		"not on for a file":   {recipe: "enabled: false", item: map[string]string{"assets": "true"}, out: []int{0, 1, 2, 3, 4}},
		"no more for a file":  {recipe: "max_size: 6kB", item: map[string]string{"asset_max_size": "1GB"}, out: []int{2}, tooLarge: []string{"docs/guide.docx: clip.mp4 (7 kB)"}},
	} {
		t.Run(name, func(t *testing.T) {
			var want []string
			for i, medium := range all {
				if !slices.Contains(tc.out, i) {
					want = append(want, medium)
				}
			}
			res, got := pushedMedia(t, tc.recipe, tc.item)
			assert.ElementsMatch(t, want, got)
			assert.Equal(t, len(want), res.AssetsPushed)
			assert.Zero(t, res.AssetsFailed)
			assert.ElementsMatch(t, tc.tooLarge, res.AssetsTooLarge)
			assert.Equal(t, 2, res.BlocksPushed, "the texts go in any case")
		})
	}
}

// TestPush_TellsOnceThatMediaGoes: the first push of a checkout that sends media says
// which kinds. A push that sends none says nothing, and leaves it to the next.
func TestPush_TellsOnceThatMediaGoes(t *testing.T) {
	srv := newScopeServer(t, "proj1", []venue.TreeItem{})
	conn := fileConnector(t, srv, []coreproj.Collection{
		{Name: "docs", Content: []coreproj.ContentItem{{Path: "*.docx"}}},
	}, map[string]string{"plain.docx": mediaFile(t, "The plan", nil)})
	push := func(name, text string, media map[string]int) []string {
		t.Helper()
		writeFile(t, filepath.Join(conn.project.Root, name), []byte(mediaFile(t, text, media)))
		res, err := conn.Push(t.Context(), connector.PushOptions{})
		require.NoError(t, err)
		return res.AssetsFirst
	}
	assert.Empty(t, push("plain.docx", "Another plan", nil))
	assert.ElementsMatch(t, []string{"picture", "video", "sound", ""},
		push("guide.docx", "The pier", map[string]int{"a.png": 90, "b.jpg": 90, "clip.mp4": 90, "bell.wav": 90, "model.glb": 90}))
	assert.True(t, bproject.LoadSyncCache(conn.project.Layout).AssetsTold, "the next command of this checkout knows")
	assert.Empty(t, push("guide.docx", "The long pier", map[string]int{"c.png": 95}))
	require.Len(t, srv.assets, 6)
}

// TestPush_TellsNothingOfWhatFailed: media the server refused has not been sent.
func TestPush_TellsNothingOfWhatFailed(t *testing.T) {
	conn := &Connector{cache: &bproject.SyncCache{}}
	assert.Empty(t, conn.firstAssets(&assetPushResult{Failed: 2}))
	assert.False(t, conn.cache.AssetsTold)
}

// TestPush_StopsAtAnUnreadableSize: a limit nobody can read must not send what it was
// written to keep out.
func TestPush_StopsAtAnUnreadableSize(t *testing.T) {
	srv := newScopeServer(t, "proj1", []venue.TreeItem{})
	var small yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte("rather small"), &small))
	conn := fileConnector(t, srv, []coreproj.Collection{{Name: "docs", Content: []coreproj.ContentItem{
		{Path: "*.docx", Extras: map[string]yaml.Node{"asset_max_size": *small.Content[0]}},
	}}}, map[string]string{"guide.docx": mediaFile(t, "The pier", everyKind)})
	_, err := conn.Push(t.Context(), connector.PushOptions{})
	require.ErrorContains(t, err, `"rather small" is not a size`)
	assert.Empty(t, srv.assets)
	assert.Empty(t, srv.commits)
}
