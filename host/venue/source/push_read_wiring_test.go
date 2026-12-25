package source

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// kapimartTemplates is the kapimart sample's email templates. The HTML reader
// numbers its blocks differently with a skeleton wired: the comments and
// whitespace between the template sections, and the tables written without a
// tbody.
const kapimartTemplates = "../../../apps/kapi-desktop/backend/sample/kapimart/src/en/email-templates.html"

// jsxGuideMDX has a JSX element whose children are block-level markdown, which
// the MDX reader reads as markdown blocks only with a skeleton wired.
const jsxGuideMDX = `import { Callout } from "@site/components";

# Guide

<Callout type="note">

Keep the **recipe** beside the files it reads.

- Open the project folder.
- Check every file.

</Callout>
`

// TestPushReadsTheBlocksACheckReads: the blocks a push reads and sends, and
// the block index it sends beside them, are the blocks a check reports, by id
// and text. Pull writes with the skeleton wired and matches its blocks by
// name, so a push that read any other way would leave the venue holding blocks
// no pulled translation lands on.
func TestPushReadsTheBlocksACheckReads(t *testing.T) {
	templates, err := os.ReadFile(kapimartTemplates)
	require.NoError(t, err)

	srv := newScopeServer(t, "proj1", nil)
	conn := fileConnector(t, srv, []coreproj.Collection{
		{Name: "email", Content: []coreproj.ContentItem{{Path: "email/*.html"}}},
		{Name: "docs", Content: []coreproj.ContentItem{{Path: "docs/*.mdx"}}},
	}, map[string]string{
		"email/email-templates.html": string(templates),
		"docs/guide.mdx":             jsxGuideMDX,
	})

	checker := &host.App{}
	checker.InitRegistries()
	t.Cleanup(checker.Shutdown)

	files := map[string]string{"email/email-templates.html": "html", "docs/guide.mdx": "mdx"}
	checked := map[string][]*model.Block{}
	for rel, format := range files {
		abs := filepath.Join(conn.project.Root, filepath.FromSlash(rel))
		blocks, err := checker.ReadBlocksForCheck(t.Context(), abs, format, nil, "en")
		require.NoError(t, err)
		require.NotEmpty(t, blocks, rel)
		checked[rel] = blocks

		read, err := conn.readBlocks(t.Context(), abs, format)
		require.NoError(t, err)
		assert.Equal(t, idsAndTexts(checked[rel]), idsAndTexts(translatable(read)), "%s: the blocks push reads", rel)
	}

	_, err = conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	require.Len(t, srv.commits, 1)
	commit := srv.commits[0]

	var items []apiclient.ItemMeta
	require.NoError(t, json.Unmarshal(commit.Items, &items))
	indexed := map[string]map[string]string{}
	for _, it := range items {
		var index editor.BlockIndex
		require.NoError(t, json.Unmarshal([]byte(it.BlockIndex), &index), it.Name)
		ids := map[string]string{}
		for _, b := range index.Blocks {
			if b.Translatable {
				ids[b.ID] = b.Source
			}
		}
		indexed[it.Name] = ids
	}

	for rel := range files {
		var hashes []string
		for _, b := range checked[rel] {
			hashes = append(hashes, model.ComputeContentHash(b.SourceText()))
		}
		tree, ok := commit.Tree[rel]
		require.True(t, ok, "%s: in the declared tree", rel)
		assert.ElementsMatch(t, hashes, tree.Content, "%s: the block texts the push declares", rel)

		require.Contains(t, indexed, rel)
		want := map[string]string{}
		for _, b := range checked[rel] {
			want[b.ID] = b.SourceText()
		}
		assert.Equal(t, want, indexed[rel], "%s: the block index the push sends", rel)
	}
}

func translatable(blocks []*model.Block) []*model.Block {
	var out []*model.Block
	for _, b := range blocks {
		if b.Translatable {
			out = append(out, b)
		}
	}
	return out
}

func idsAndTexts(blocks []*model.Block) map[string]string {
	out := make(map[string]string, len(blocks))
	for _, b := range blocks {
		out[b.ID] = model.RunsEditText(b.SourceRuns())
	}
	return out
}

// A file that spells the project's language in another way holds translations
// into that language, and the push reads them under the project's name for it.
// The ones of another language keep the file's name.
func TestPushReadsTranslationsUnderTheProjectsLanguage(t *testing.T) {
	const po = "msgid \"\"\nmsgstr \"\"\n\"Language: LANG\\n\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n\nmsgid \"Save\"\nmsgstr \"Sichern\"\n"
	const xliff2 = `<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" version="2.0" srcLang="en" trgLang="LANG"><file id="f"><unit id="1"><segment><source>Save</source><target>Sichern</target></segment></unit></file></xliff>`
	files := map[string]string{}
	want := map[string]model.LocaleID{}
	for lang, held := range map[string]model.LocaleID{"de-DE": "de", "de": "de", "de-AT": "de-AT", "fr": "fr"} {
		files["po/"+lang+".po"], files["x/"+lang+".xlf"] = strings.Replace(po, "LANG", lang, 1), strings.Replace(xliff2, "LANG", lang, 1)
		want["po/"+lang+".po"], want["x/"+lang+".xlf"] = held, held
	}
	conn := fileConnector(t, newScopeServer(t, "proj1", nil), []coreproj.Collection{
		{Name: "po", Content: []coreproj.ContentItem{{Path: "po/*.po"}}},
		{Name: "x", Content: []coreproj.ContentItem{{Path: "x/*.xlf", Format: &coreproj.FormatSpec{Name: "xliff2"}}}},
	}, files)
	conn.project.Recipe.Defaults.TargetLanguages = []model.LocaleID{"nb", "de"}
	for rel, held := range want {
		formatName := "po"
		if strings.HasSuffix(rel, ".xlf") {
			formatName = "xliff2"
		}
		blocks, err := conn.readBlocks(t.Context(), filepath.Join(conn.project.Root, filepath.FromSlash(rel)), formatName)
		require.NoError(t, err)
		require.Len(t, translatable(blocks), 1, rel)
		assert.Equal(t, []model.LocaleID{held}, translatable(blocks)[0].TargetLocales(), rel)
		assert.Equal(t, "Sichern", translatable(blocks)[0].TargetText(held), rel)
	}
}

// TestPushReadsTheTranslationsOfAFileInPlace: a file that is its own target
// holds that language's translations when it names its source language or none.
// A target that repeats its source holds no translation, and a file that is
// the target of two languages is read as neither.
func TestPushReadsTheTranslationsOfAFileInPlace(t *testing.T) {
	bodies := map[string]string{
		"po":     "msgid \"\"\nmsgstr \"\"\n\"Language: LANG\\n\"\n\"Content-Type: text/plain; charset=UTF-8\\n\"\n\nmsgid \"Save\"\nmsgstr \"TEXT\"\n",
		"xliff2": `<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" version="2.0" srcLang="en" trgLang="LANG"><file id="f"><unit id="1"><segment><source>Save</source><target>TEXT</target></segment></unit></file></xliff>`,
		"xliff":  `<xliff xmlns="urn:oasis:names:tc:xliff:document:1.2" version="1.2"><file original="a" source-language="en" target-language="LANG" datatype="plaintext"><body><trans-unit id="1"><source>Save</source><target>TEXT</target></trans-unit></body></file></xliff>`,
	}
	for name, body := range bodies {
		for _, tc := range []struct {
			title, source, language, text string
			targets, want                 []model.LocaleID
		}{
			{"names its source language", "en", "en", "Sichern", []model.LocaleID{"de"}, []model.LocaleID{"de"}},
			{"names the source language of the project", "nb", "nb", "Sichern", []model.LocaleID{"de"}, []model.LocaleID{"de"}},
			{"names none", "en", "", "Sichern", []model.LocaleID{"de"}, []model.LocaleID{"de"}},
			{"names another", "en", "fr", "Enregistrer", []model.LocaleID{"de"}, []model.LocaleID{"fr"}},
			{"repeats its source", "en", "en", "Save", []model.LocaleID{"de"}, nil},
			{"is the target of two languages", "en", "en", "Sichern", []model.LocaleID{"de", "nb"}, nil},
		} {
			t.Run(name+" "+tc.title, func(t *testing.T) {
				conn := fileConnector(t, newScopeServer(t, "proj1", nil), []coreproj.Collection{
					{Name: "app", Content: []coreproj.ContentItem{{Path: "app.txt", Target: "app.txt", Format: &coreproj.FormatSpec{Name: name}}}},
				}, map[string]string{"app.txt": strings.NewReplacer("LANG", tc.language, "TEXT", tc.text).Replace(body)})
				conn.project.Recipe.Defaults.SourceLanguage = model.LocaleID(tc.source)
				conn.project.Recipe.Defaults.TargetLanguages = tc.targets
				blocks, err := conn.readBlocks(t.Context(), filepath.Join(conn.project.Root, "app.txt"), name)
				require.NoError(t, err)
				require.Len(t, translatable(blocks), 1)
				got := slices.DeleteFunc(translatable(blocks)[0].TargetLocales(), func(l model.LocaleID) bool { return l == model.LocaleID(tc.source) })
				assert.ElementsMatch(t, tc.want, got)
			})
		}
	}
}
