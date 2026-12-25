package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// linkCatalog is a React catalog with two texts of the same words, neither
// with a name, that link to two pages.
const linkCatalog = `{
  "schemaVersion": "1.0",
  "kind": "kapi-bundle",
  "generator": {"id": "neokapi", "version": "1.0"},
  "project": {"id": "links", "sourceLocale": "en"},
  "documents": [
    {
      "id": "Links.tsx",
      "documentType": "jsx",
      "path": "Links.tsx",
      "blocks": [
        {
          "id": "Links.tsx:1:0", "hash": "linkOne0001", "translatable": true, "type": "jsx:element",
          "source": [
            {"pcOpen": {"id": "1", "type": "link:hyperlink", "data": "<a href=\"https://a.example/one\">", "attrs": {"href": "https://a.example/one"}}},
            {"text": "Read more"},
            {"pcClose": {"id": "1", "type": "link:hyperlink", "data": "</a>"}}
          ]
        },
        {
          "id": "Links.tsx:2:0", "hash": "linkTwo0002", "translatable": true, "type": "jsx:element",
          "source": [
            {"pcOpen": {"id": "1", "type": "link:hyperlink", "data": "<a href=\"https://a.example/two\">", "attrs": {"href": "https://a.example/two"}}},
            {"text": "Read more"},
            {"pcClose": {"id": "1", "type": "link:hyperlink", "data": "</a>"}}
          ]
        }
      ]
    }
  ]
}
`

// linkBlock is the server's block of the text of linkCatalog that links to
// page, translated as target.
func linkBlock(page, target string) apiclient.SyncBlock {
	runs := func(text string) []model.Run {
		return []model.Run{
			{PcOpen: &model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: `<a href="https://a.example/` + page + `">`, Attrs: map[string]string{"href": "https://a.example/" + page}}},
			model.TextR(text),
			{PcClose: &model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "</a>"}},
		}
	}
	b := &model.Block{ID: "row-" + page, Translatable: true, SourceLocale: "en"}
	b.SetSourceRuns(runs("Read more"))
	if target != "" {
		b.SetTargetEdition(model.EditionKey{Locale: "nb"}, model.Edition{Runs: runs(target)})
	}
	return apiclient.BlockToSyncBlock(b, "app/i18n/Links.kbf.json")
}

func linkProject(t *testing.T, target string, pages ...apiclient.RichPullResponse) *gateProject {
	t.Helper()
	p := newGateProject(t)
	require.NoError(t, os.WriteFile(filepath.Join(p.root, "app/i18n/Links.kbf.json"), []byte(linkCatalog), 0o644))
	p.conn.project.Recipe.Collections = []coreproj.Collection{
		{Path: "app/i18n/Links.kbf.json", Target: target, Format: &coreproj.FormatSpec{Name: "kbf"}},
	}
	p.feed = staleFeed(pages...)
	return p
}

// TestPull_TextsWithTheSameWordsAndOtherLinks pins that two texts with no name
// and the same words each get their own translation with their own link, at the
// pull that brings both and at one that brings one of them.
func TestPull_TextsWithTheSameWordsAndOtherLinks(t *testing.T) {
	link := func(page, text string) string { return "[" + text + "](https://a.example/" + page + ")" }
	t.Run("into another format", func(t *testing.T) {
		p := linkProject(t, "out/{lang}.md", pageOf(linkBlock("one", "Les om den første"), linkBlock("two", "Les om den andre")), pageOf(linkBlock("two", "Mer om den andre")))
		assert.Empty(t, pullNb(t, p).Held)
		assert.Equal(t, link("one", "Les om den første")+"\n\n"+link("two", "Les om den andre")+"\n", p.read(t, "out/nb.md"))
		assert.Empty(t, pullNb(t, p).Held)
		assert.Equal(t, link("one", "Les om den første")+"\n\n"+link("two", "Mer om den andre")+"\n", p.read(t, "out/nb.md"))
	})
	t.Run("into the source's format", func(t *testing.T) {
		p := linkProject(t, "app/i18n-{lang}/{filename}", pageOf(linkBlock("one", "Les om den første"), linkBlock("two", "Les om den andre")), pageOf(linkBlock("two", "Mer om den andre")))
		assert.Empty(t, pullNb(t, p).Held)
		assert.Contains(t, p.read(t, "app/i18n-nb/Links.kbf.json"), "Les om den første")
		assert.Contains(t, p.read(t, "app/i18n-nb/Links.kbf.json"), "Les om den andre")
		assert.Empty(t, pullNb(t, p).Held)
		assert.Contains(t, p.read(t, "app/i18n-nb/Links.kbf.json"), "Les om den første")
		assert.Contains(t, p.read(t, "app/i18n-nb/Links.kbf.json"), "Mer om den andre")
	})
	t.Run("the source changed a link the server does not know", func(t *testing.T) {
		for _, target := range []string{"out/{lang}.md", "app/i18n-{lang}/{filename}"} {
			p := linkProject(t, target, pageOf(linkBlock("one", "Les om den første"), linkBlock("three", "Les om den tredje")))
			res := pullNb(t, p)
			require.Len(t, res.Held, 1, target)
			assert.Equal(t, gateSource, res.Held[0].Rule)
		}
	})
	t.Run("the server has a translation of one of them", func(t *testing.T) {
		for _, target := range []string{"out/{lang}.md", "app/i18n-{lang}/{filename}"} {
			p := linkProject(t, target, pageOf(linkBlock("one", "Les om den første"), linkBlock("two", "")))
			assert.Empty(t, pullNb(t, p).Held, target)
		}
	})
}

// TestPull_ProjectionWithANameTwice pins that a name which stands twice in the
// source does not say which of the two texts a file means: the file stays as it
// is while one of the two translations is held.
func TestPull_ProjectionWithANameTwice(t *testing.T) {
	for _, target := range []string{"out/{lang}.properties", "out/{lang}.yaml", "out/{lang}.xlf"} {
		t.Run(filepath.Ext(target), func(t *testing.T) {
			done := doneBlock("Done", "Ferdig", "Done")
			p := projectionProject(t, target, pageOf(savedBlock(), done), pageOf(done), pageOf(doneBlock("Done", "Gjort", "Done")))
			require.NoError(t, os.WriteFile(filepath.Join(p.root, "msgs/en.json"), []byte(`{"saved": "Saved to {path}", "done": "Delete all", "done": "Done"}`), 0o644))
			file := "out/nb" + filepath.Ext(target)
			pull := func() *venueconn.PullResult {
				t.Helper()
				res, err := p.conn.Pull(context.Background(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}})
				require.NoError(t, err)
				return res
			}

			// Nothing stands there yet, so nothing can be lost.
			res := pull()
			require.Len(t, res.Held, 1, "the server has a translation of one of the two texts")
			assert.Equal(t, "done", res.Held[0].Block)
			assert.Equal(t, 1, res.FilesWritten)
			first := p.read(t, file)
			for _, text := range []string{"Lagret i {path}", "Delete all", "Ferdig"} {
				assert.Contains(t, first, text)
			}

			for range 2 {
				res = pull()
				assert.Zero(t, res.FilesWritten)
				assert.Equal(t, first, p.read(t, file))
				require.Len(t, res.Held, 1, "a translation is held once, however many texts have its name")
				assert.Equal(t, "done", res.Held[0].Block)
			}
		})
	}
}
