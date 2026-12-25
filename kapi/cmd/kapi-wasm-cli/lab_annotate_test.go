//go:build js && wasm

package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
)

// entityRun is a character reference as the HTML reader keeps it.
func entityRun(id, data string) model.Run {
	return model.PhR(model.PlaceholderRun{ID: id, Type: "code:entity", Data: data})
}

// The lab's word-rule overlay finds a term beside a character reference the
// way `kapi check` does, and a term a reference spells an edge of carries the
// page's spelling.
func TestVoiceOverlayReadsCharacterReferences(t *testing.T) {
	cases := []struct {
		name    string
		runs    []model.Run
		spelled string
	}{
		{"before a reference", []model.Run{model.TextR("utilize"), entityRun("1", "&amp;"), model.TextR("more")}, ""},
		{"after a reference", []model.Run{model.TextR("word"), entityRun("1", "&nbsp;"), model.TextR("login")}, ""},
		{"between references", []model.Run{entityRun("1", "&amp;"), model.TextR("Acme"), entityRun("2", "&nbsp;")}, ""},
		{"a reference spells the last letter", []model.Run{model.TextR("logi"), entityRun("1", "&#110;")}, "login"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := model.RunsText(tc.runs)
			hits := profile.MatchTermRulesInRuns(profile.CarriedRuleSets(voiceProfile), source, tc.runs)
			ov := voiceOverlay(voiceProfile, tc.runs, source)
			if !assert.NotNil(t, ov) || !assert.Len(t, ov.Spans, len(hits)) || !assert.Len(t, hits, 1) {
				return
			}
			assert.Equal(t, hits[0].Term, ov.Spans[0].Props["term"])
			assert.Equal(t, model.RangeAnchorForBytes(tc.runs, hits[0].Start, hits[0].End), ov.Spans[0].Range)
			assert.Equal(t, tc.spelled, ov.Spans[0].Props["spelled"])
		})
	}
}

// A page's own words mark their uses as terms and their avoided forms as
// findings, beside the rules of the starter pack it names.
func TestAnnotatePageWords(t *testing.T) {
	opts := annotateOptions{
		Voice: true,
		Pack:  "technical-docs",
		Words: []annotateWord{{Use: []string{"partner", "partners"}, Avoid: []string{"seller", "sellers"}}},
	}
	voice, err := opts.voice()
	require.NoError(t, err)

	block := model.NewBlock("b1", "Two partners invite a seller, who can simply sign up.")
	parts := []*model.Part{{Type: model.PartBlock, Resource: block}}
	annotateParts(t.Context(), parts, opts, voice)

	require.Len(t, block.Overlays, 2)
	assert.Equal(t, model.OverlayTerm, block.Overlays[0].Type)
	require.Len(t, block.Overlays[0].Spans, 1)
	assert.Equal(t, "partner", block.Overlays[0].Spans[0].Props["term"])

	findings := block.Overlays[1].Spans
	require.Len(t, findings, 2)
	assert.Equal(t, "seller", findings[0].Props["term"])
	assert.Equal(t, "partner", findings[0].Props["replacement"])
	assert.Equal(t, "true", findings[0].Props["fails"])
	assert.Equal(t, "voice-pattern", findings[1].Props["category"])

	assert.NotContains(t, voiceProfile.CarriedTerms().Rules, profile.TermRule{Term: "seller"})
}

func TestAnnotateVoice(t *testing.T) {
	voice, err := annotateOptions{}.voice()
	require.NoError(t, err)
	assert.Same(t, voiceProfile, voice, "a page that names no rules keeps the demo voice")

	_, err = annotateOptions{Pack: "no-such-pack"}.voice()
	assert.Error(t, err)
}

// wordFixes reads the file at path with the page's words and returns how many
// uses of an avoided word it reports, the fixes it offers, and what it says of
// changing the file.
func wordFixes(t *testing.T, path string, words []annotateWord, fix bool) (findings int, fixes []json.RawMessage, writable any) {
	t.Helper()
	res := doInspectAnnotated(path, annotateOptions{Voice: true, Words: words, Fix: fix}).(map[string]any)
	require.Equal(t, true, res["ok"], res["error"])
	var tree editor.ContentTree
	require.NoError(t, json.Unmarshal([]byte(res["json"].(string)), &tree))
	var visit func(nodes []*editor.ContentNode)
	visit = func(nodes []*editor.ContentNode) {
		for _, n := range nodes {
			for _, ov := range n.Overlays {
				for _, span := range ov.Spans {
					if span.Props["category"] != "voice-vocabulary" {
						continue
					}
					findings++
					if f := span.Props["fix"]; f != "" {
						fixes = append(fixes, json.RawMessage(f))
					}
				}
			}
			visit(n.Children)
		}
	}
	visit(tree.Root)
	return findings, fixes, res["writable"]
}

// The fixes of a document go to the change service as they are, in one change
// set, and change the words they name and nothing else.
func TestAnnotateFixes(t *testing.T) {
	words := []annotateWord{{Use: []string{"partner", "partners"}, Avoid: []string{"seller", "sellers", "vendor"}}}
	cases := []struct {
		file, before, after string
		// findings counts the uses of an avoided word, and fixes those that
		// offer one.
		findings, fixes int
	}{
		{
			"guide.md",
			"# Sellers\n\nA **seller** pays `seller` fees.\nSee [the seller page](https://a.example/seller).\n\n* one  seller, no vendor\n",
			"# Partners\n\nA **partner** pays `seller` fees.\nSee [the partner page](https://a.example/seller).\n\n* one  partner, no vendor\n",
			6, 4,
		},
		{
			"page.html",
			"<p class='x'>A seller <!-- seller --> signs.</p>\n<p>One sel<b>ler</b> more &amp; a seller.</p>",
			"<p class='x'>A partner <!-- seller --> signs.</p>\n<p>One sel<b>ler</b> more &amp; a partner.</p>",
			3, 2,
		},
	}
	require.NoError(t, ensureApp())
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			// The change service edits the documents under the working directory.
			dir := t.TempDir()
			t.Chdir(dir)
			path := filepath.Join(dir, tc.file)
			require.NoError(t, os.WriteFile(path, []byte(tc.before), 0o644))

			_, none, unsaid := wordFixes(t, path, words, false)
			assert.Empty(t, none, "a page that asks for no fixes gets none")
			assert.Nil(t, unsaid)
			findings, fixes, _ := wordFixes(t, path, words, true)
			assert.Equal(t, tc.findings, findings)
			require.Len(t, fixes, tc.fixes)

			set, err := json.Marshal(map[string]any{"schema": "kapi.change/v1", "ops": fixes})
			require.NoError(t, err)
			out, err := serveChange(app.ApplyChangesJSON, set, nil)
			require.NoError(t, err)
			var result change.Result
			require.NoError(t, json.Unmarshal(out, &result))
			assert.Equal(t, change.SetApplied, result.Status, string(out))

			after, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tc.after, string(after))
		})
	}
}

// wordFile is a Word document with the paragraphs body holds.
func wordFile(t *testing.T, body string) []byte {
	t.Helper()
	return zipFile(t, [][2]string{
		{"[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`},
		{"_rels/.rels", `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`},
		{"word/document.xml", `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body + `</w:body></w:document>`},
	})
}

func zipFile(t *testing.T, parts [][2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, part := range parts {
		w, err := z.Create(part[0])
		require.NoError(t, err)
		_, err = w.Write([]byte(part[1]))
		require.NoError(t, err)
	}
	require.NoError(t, z.Close())
	return buf.Bytes()
}

// A file that reading and writing alone changes gets no fix, wherever its
// words are: writing a Word file with tracked changes accepts them all.
func TestAnnotateFixes_onlyInAFileThatComesBackAsItWas(t *testing.T) {
	words := []annotateWord{{Use: []string{"partner"}, Avoid: []string{"seller"}}}
	const plain = `<w:p><w:r><w:t>One seller.</w:t></w:r></w:p>`
	cases := []struct {
		name, file string
		data       []byte
		fixes      int
	}{
		{"a Word file", "a.docx", wordFile(t, plain), 1},
		{"tracked changes elsewhere in it", "a.docx", wordFile(t, plain+
			`<w:p><w:r><w:t>Kept </w:t></w:r><w:ins w:id="1" w:author="a"><w:r><w:t>new</w:t></w:r></w:ins><w:del w:id="2" w:author="a"><w:r><w:delText>old</w:delText></w:r></w:del></w:p>`), 0},
		{"a line ending kapi keeps", "a.txt", []byte("One seller.\r\n\r\nTwo.\r\n"), 1},
	}
	require.NoError(t, ensureApp())
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			path := filepath.Join(dir, tc.file)
			require.NoError(t, os.WriteFile(path, tc.data, 0o644))
			findings, fixes, writable := wordFixes(t, path, words, true)
			assert.Equal(t, 1, findings, "the finding is reported either way")
			assert.Len(t, fixes, tc.fixes)
			assert.Equal(t, tc.fixes > 0, writable)
		})
	}
}

func TestSameParts(t *testing.T) {
	a := wordFile(t, "<w:p/>")
	assert.True(t, sameParts(a, wordFile(t, "<w:p/>")))
	assert.False(t, sameParts(a, wordFile(t, "<w:p></w:p>")))
	assert.False(t, sameParts(a, []byte("a text")))
}
