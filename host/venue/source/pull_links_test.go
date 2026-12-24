package source

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// TestPull_NeverWritesALinkTheSourceDoesNotHave pulls the translation of a
// page whose link was corrected in the checkout after the server translated
// it, and of one whose link a person changed for the language. A pull writes
// no address the checkout's source does not hold, so it holds both back, and
// a file that has a link of its own keeps it.
func TestPull_NeverWritesALinkTheSourceDoesNotHave(t *testing.T) {
	const old, corrected, local = "https://a.example/one", "https://a.example/two", "https://a.example/nb/one"
	english := func(link string) string {
		return fmt.Sprintf("Read [the guide](%s) first.\n\nPlain words.\n", link)
	}
	norwegian := func(link string) string { return fmt.Sprintf("Les [guiden](%s) først.\n\nVanlige ord.\n", link) }
	for _, tc := range []struct {
		name string
		// source is the link of the page as the checkout holds it, served that
		// of the server's translation, and file that of the translation the
		// checkout holds, if any.
		source, served, file string
		want                 string
		rule                 string
	}{
		{name: "the source as it was", source: old, served: old, want: norwegian(old)},
		{name: "a corrected link", source: corrected, served: old, rule: gateSource,
			want: fmt.Sprintf("Read [the guide](%s) first.\n\nVanlige ord.\n", corrected)},
		{name: "a link for the language, in the file", source: old, served: local, file: local, rule: gateCodes, want: norwegian(local)},
		{name: "a link for the language, in no file", source: old, served: local, rule: gateCodes,
			want: fmt.Sprintf("Read [the guide](%s) first.\n\nVanlige ord.\n", old)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newGateProject(t, coreproj.Collection{Path: "docs/en/*.md", Target: "docs/{lang}/{filename}", Format: &coreproj.FormatSpec{Name: "markdown"}})
			write := func(name, body string) {
				path := filepath.Join(p.root, filepath.FromSlash(name))
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
			}
			write("docs/served.md", norwegian(tc.served))
			translated, err := p.conn.readBlocks(t.Context(), filepath.Join(p.root, "docs", "served.md"), "markdown")
			require.NoError(t, err)
			require.Len(t, translated, 2)
			write("docs/en/page.md", english(old))
			p.serve(t, "docs/en/page.md", "markdown", "nb", map[string][]model.Run{
				"Read the guide first.": translated[0].SourceRuns(),
				"Plain words.":          translated[1].SourceRuns(),
			})
			write("docs/en/page.md", english(tc.source))
			if tc.file != "" {
				write("docs/nb/page.md", norwegian(tc.file))
			}

			res, err := p.conn.Pull(t.Context(), venueconn.PullOptions{Locales: []model.LocaleID{"nb"}})
			require.NoError(t, err)
			assert.Equal(t, tc.want, p.read(t, "docs/nb/page.md"))
			if tc.rule == "" {
				assert.Empty(t, res.Held)
				return
			}
			require.Len(t, res.Held, 1)
			assert.Equal(t, tc.rule, res.Held[0].Rule)
		})
	}
}

// A Word file saved again can give its links other numbers. A translation the
// server made beside the earlier numbers is held, so no link of the file
// leads where another one did.
func TestPullGateFor_HoldsATranslationWithOtherLinkNumbers(t *testing.T) {
	link := func(number string) []model.Run {
		return []model.Run{
			model.TextR("Read "),
			{PcOpen: &model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: `<w:hyperlink r:id="` + number + `">`, Attrs: map[string]string{model.AttrHref: "https://a.example/one"}}},
			model.TextR("the guide"),
			{PcClose: &model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "</w:hyperlink>"}},
		}
	}
	local := model.NewBlock("b1", "")
	local.SetSourceRuns(link("rId7"))
	gate := newPullGateFor(nil, "nb")
	gate.served["read"] = link("rId1")
	runs, hold := gate.admit("read", local, link("rId1"))
	assert.Nil(t, runs)
	require.NotNil(t, hold)
	assert.Equal(t, gateSource, hold.Rule)
}
