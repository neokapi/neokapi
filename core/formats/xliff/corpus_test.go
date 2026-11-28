package xliff_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/formats/xliff"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The corpus tests write every XLIFF file under testdata/corpus through the
// reader's skeleton and hold the writer to two things. A document nothing
// edited is written as the bytes it was read from. A unit whose content was
// edited reads back as the content it was given, with every inline code where
// the edit left it. The files are documents other tools wrote; corpus.yaml
// names where each came from. A file added there must hold both.

// corpusFiles returns the documents under testdata/corpus, by file name.
func corpusFiles(t *testing.T) map[string]string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", "corpus", "*"))
	require.NoError(t, err)
	require.NotEmpty(t, paths, "no documents under testdata/corpus")
	files := make(map[string]string, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		files[filepath.Base(path)] = string(data)
	}
	return files
}

// corpusBlocks reads a document with the language of its translation
// attached, and returns its blocks in document order.
func corpusBlocks(t *testing.T, input string, locale model.LocaleID) []*model.Block {
	t.Helper()
	ctx := t.Context()
	reader := xliff.NewReader()
	doc := testutil.RawDocFromString(input, model.LocaleEnglish)
	doc.TargetLocale = locale
	require.NoError(t, reader.Open(ctx, doc))
	blocks := testutil.FilterBlocks(testutil.CollectParts(t, reader.Read(ctx)))
	require.NoError(t, reader.Close())
	return blocks
}

// corpusTarget returns the language of the translation a document holds, or
// "" when it holds none.
func corpusTarget(t *testing.T, input string) model.LocaleID {
	t.Helper()
	for _, b := range corpusBlocks(t, input, "") {
		if locales := b.TargetLocales(); len(locales) > 0 {
			return locales[0]
		}
	}
	return ""
}

// TestCorpusUneditedIsByteIdentical writes each document with no edit and no
// writer locale, as a conversion to its own format does.
func TestCorpusUneditedIsByteIdentical(t *testing.T) {
	t.Parallel()
	for name, input := range corpusFiles(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, input, snippetRoundtripWithSkeleton(t, input))
		})
	}
}

// corpusEdits are the edits the corpus tests make to a unit. None changes a
// code, so each must leave every code where it was.
var corpusEdits = []struct {
	name string
	edit func([]model.Run) []model.Run
}{
	{"every text run changed in place", func(runs []model.Run) []model.Run {
		out := slices.Clone(runs)
		for i, r := range out {
			if r.Text != nil {
				out[i] = model.TextR(strings.ToUpper(r.Text.Text))
			}
		}
		return out
	}},
	{"a text run before the first", func(runs []model.Run) []model.Run {
		return append([]model.Run{model.TextR(" ")}, runs...)
	}},
	{"a text run after the last", func(runs []model.Run) []model.Run {
		return append(slices.Clone(runs), model.TextR(" "))
	}},
	{"a text run split in two", func(runs []model.Run) []model.Run {
		at := slices.IndexFunc(runs, func(r model.Run) bool { return r.Text != nil && len([]rune(r.Text.Text)) > 1 })
		if at < 0 {
			return runs
		}
		text := []rune(runs[at].Text.Text)
		return slices.Concat(runs[:at:at],
			[]model.Run{model.TextR(string(text[:1])), model.TextR(string(text[1:]))}, runs[at+1:])
	}},
}

// TestCorpusEditsReadBackAsGiven edits the source of every unit, and in a
// second pass its translation, writes the document and reads it back. Every
// unit must read back as it was given, the edited ones and the others.
//
// A unit with a <seg-source> is left unedited: a source edit reaches its
// <source> and not its <seg-source> (#3900).
func TestCorpusEditsReadBackAsGiven(t *testing.T) {
	t.Parallel()
	for name, input := range corpusFiles(t) {
		locale := corpusTarget(t, input)
		for _, tc := range corpusEdits {
			t.Run(name+"/"+tc.name+"/source", func(t *testing.T) {
				t.Parallel()
				var given []string
				got := writeEdited(t, input, locale, func(b *model.Block) {
					runs := b.SourceRuns()
					if len(runs) > 0 && b.SourceSegmentation() == nil {
						runs = tc.edit(runs)
						b.SetSourceRuns(runs)
					}
					given = append(given, model.RunsEditText(runs))
				})
				var back []string
				for _, b := range corpusBlocks(t, got, locale) {
					back = append(back, model.RunsEditText(b.SourceRuns()))
				}
				assert.Equal(t, given, back)
			})
			if locale == "" {
				continue
			}
			t.Run(name+"/"+tc.name+"/target", func(t *testing.T) {
				t.Parallel()
				// A unit with no translation gets one from the writer, so only
				// the units that hold one are compared.
				var given []string
				var held []bool
				got := writeEdited(t, input, locale, func(b *model.Block) {
					held = append(held, b.HasTarget(locale))
					if !b.HasTarget(locale) {
						return
					}
					runs := b.TargetRuns(locale)
					if len(runs) > 0 && b.TargetSegmentation(locale) == nil {
						runs = tc.edit(runs)
						b.SetTargetRuns(locale, runs)
					}
					given = append(given, model.RunsEditText(runs))
				})
				var back []string
				blocks := corpusBlocks(t, got, locale)
				require.Len(t, blocks, len(held))
				for i, b := range blocks {
					if held[i] {
						back = append(back, model.RunsEditText(b.TargetRuns(locale)))
					}
				}
				assert.Equal(t, given, back)
			})
		}
	}
}
