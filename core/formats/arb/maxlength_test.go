package arb_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/arb"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// An "@<id>" object's x-maxLength attribute is a hard character limit on the
// message, as a whole number or a string holding one.
const maxLengthARB = `{
  "@@locale": "en",
  "saveButton": "Save",
  "@saveButton": {
    "description": "Toolbar button",
    "x-maxLength": 12
  },
  "title": "Plan a crossing",
  "@title": {
    "x-maxLength": "24"
  },
  "body": "No limit here",
  "@body": {
    "x-maxLength": "wide"
  },
  "footer": "Readings update every six minutes"
}
`

func maxLengths(blocks []*model.Block) map[string]int {
	out := map[string]int{}
	for _, b := range blocks {
		out[b.Name] = constraint.FromBlock(b).MaxChars
	}
	return out
}

var wantMaxLengths = map[string]int{"saveButton": 12, "title": 24, "body": 0, "footer": 0}

func TestMaxLength_ReadAsAHardLimit(t *testing.T) {
	t.Run("buffered", func(t *testing.T) {
		assert.Equal(t, wantMaxLengths, maxLengths(readBlocksWithConfig(t, []byte(maxLengthARB), nil)))
	})
	t.Run("streaming", func(t *testing.T) {
		blocks, out := streamingReadWrite(t, maxLengthARB)
		assert.Equal(t, wantMaxLengths, maxLengths(blocks))
		assert.Equal(t, maxLengthARB, out, "an unedited round trip is byte-identical")
	})
}

func TestMaxLength_SurvivesARoundTrip(t *testing.T) {
	r := arb.NewReader()
	doc := &model.RawDocument{URI: "mem", Encoding: "UTF-8", Reader: nopReadCloser([]byte(maxLengthARB))}
	require.NoError(t, r.Open(t.Context(), doc))
	parts := testutil.CollectParts(t, r.Read(t.Context()))
	require.NoError(t, r.Close())
	assert.Equal(t, maxLengthARB, string(writeParts(t, parts, "")))
}

// streamingReadWrite reads input from a file, so the two-pass streaming path
// runs, and writes it back through the skeleton store.
func streamingReadWrite(t *testing.T, input string) ([]*model.Block, string) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "app.arb")
	require.NoError(t, os.WriteFile(path, []byte(input), 0o644))
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()

	store, err := format.NewSkeletonStore()
	require.NoError(t, err)
	defer store.Close()
	reader := arb.NewReader()
	reader.SetSkeletonStore(store)
	require.NoError(t, reader.Open(ctx, &model.RawDocument{URI: path, SourceLocale: model.LocaleEnglish, Reader: f, ReaderAt: f}))
	parts := testutil.CollectParts(t, reader.Read(ctx))
	require.NoError(t, reader.Close())

	var blocks []*model.Block
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok {
			blocks = append(blocks, b)
		}
	}
	writer := arb.NewWriter()
	writer.SetSkeletonStore(store)
	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))
	require.NoError(t, writer.Write(ctx, testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())
	return blocks, buf.String()
}
