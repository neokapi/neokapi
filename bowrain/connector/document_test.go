package connector

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
)

// translated is the French translation of a document as a project holds it
// after a fetch of the file at source: each text by what identifies it, with
// the words of fr where it has some for it.
func translated(t *testing.T, c platconn.IntegrationConnector, source, path string, fr map[string]string) platconn.DocumentTranslation {
	t.Helper()
	items, err := c.Fetch(t.Context(), platconn.FetchOptions{Paths: []string{source}})
	require.NoError(t, err)
	require.Len(t, items, 1)
	doc := platconn.DocumentTranslation{
		Source: source, Path: path, Format: items[0].Format, Locale: "fr", SourceLocale: "en", Ordered: true,
	}
	for _, r := range reconcile.Blocks(source, source, items[0].Blocks, nil) {
		id := model.ComputeIdentity(r.Block)
		text := platconn.TranslatedText{
			Key: r.Key, ContentHash: id.ContentHash, ContextHash: id.ContextHash,
			Codes: edit.CodesOnly(r.Block.SourceRuns()), Name: r.Block.Name,
		}
		if words, ok := fr[r.Block.SourceText()]; ok {
			text.Translation, text.Current = []model.Run{model.TextR(words)}, true
		}
		doc.Texts = append(doc.Texts, text)
	}
	return doc
}

func writeFile(t *testing.T, root, path, body string) {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(path))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(body), 0o644))
}

func readFile(t *testing.T, root, path string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	require.NoError(t, err)
	return string(body)
}
