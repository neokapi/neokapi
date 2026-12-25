package xcstrings_test

import (
	"testing"

	xcstrings "github.com/neokapi/neokapi/core/formats/xcstrings"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readInlineXC reads inline .xcstrings bytes through a reader whose config has
// `cfg` applied (nil = defaults), returning all parts.
func readInlineXC(t *testing.T, data string, cfg map[string]any) []*model.Part {
	t.Helper()
	r := xcstrings.NewReader()
	if cfg != nil {
		require.NoError(t, r.Config().ApplyMap(cfg))
	}
	require.NoError(t, r.Open(t.Context(), &model.RawDocument{
		URI: "in.xcstrings", Encoding: "UTF-8", Reader: ioNopCloser([]byte(data)),
	}))
	defer r.Close()
	return testutil.CollectParts(t, r.Read(t.Context()))
}

// commentFallbackCatalog has strings with and without a comment, and with and
// without a value.
const commentFallbackCatalog = `{
  "sourceLanguage" : "en",
  "strings" : {
    "NoLoc" : {
      "comment" : "Shown on the splash screen"
    },
    "EmptyLoc" : {
      "comment" : "Accessibility label",
      "localizations" : {

      }
    },
    "Translated" : {
      "comment" : "Primary action",
      "localizations" : {
        "fr" : {
          "stringUnit" : {
            "state" : "translated",
            "value" : "OK"
          }
        }
      }
    },
    "NoComment" : {

    }
  },
  "version" : "1.0"
}
`

// TestCommentFallback_EveryStringCarriesItsComment verifies that a string is a
// text with its developer comment whether or not any language has a value for it,
// so none of them needs the fallback.
func TestCommentFallback_EveryStringCarriesItsComment(t *testing.T) {
	for _, surfaced := range []bool{true, false} {
		blocks := testutil.FilterBlocks(readInlineXC(t, commentFallbackCatalog, map[string]any{
			"extract_non_translatable_content": surfaced,
		}))
		comments := map[string]string{}
		for _, b := range blocks {
			assert.True(t, b.Translatable, b.Name)
			comments[b.Name] = ""
			for _, n := range b.Notes() {
				assert.Equal(t, "developer", n.From)
				comments[b.Name] += n.Text
			}
		}
		assert.Equal(t, map[string]string{
			"NoLoc/en": "Shown on the splash screen", "EmptyLoc/en": "Accessibility label", "Translated/en": "Primary action", "NoComment/en": "",
		}, comments)
	}
}

// TestCommentFallback_RoundTripByteExact verifies that the writer ignores a
// fallback block, and that a string without a value stays as it is written.
func TestCommentFallback_RoundTripByteExact(t *testing.T) {
	t.Run("original_bytes", func(t *testing.T) {
		parts := readInlineXC(t, commentFallbackCatalog, nil)
		out := writeParts(t, parts, "")
		assert.Equal(t, commentFallbackCatalog, string(out))
	})

	t.Run("skeleton_merge", func(t *testing.T) {
		out := skeletonRoundtripXC(t, commentFallbackCatalog)
		assert.Equal(t, commentFallbackCatalog, out)
	})

	t.Run("a fallback block", func(t *testing.T) {
		parts := readInlineXC(t, staleCommentCatalog, map[string]any{"extract_stale": false})
		assert.Equal(t, staleCommentCatalog, string(writeParts(t, parts, "")))
	})
}

const staleCommentCatalog = `{
  "sourceLanguage" : "en",
  "strings" : {
    "OldKey" : {
      "extractionState" : "stale",
      "comment" : "Deprecated; remove next release",
      "localizations" : {
        "fr" : {
          "stringUnit" : {
            "state" : "translated",
            "value" : "Vieux"
          }
        }
      }
    }
  },
  "version" : "1.0"
}
`

// TestCommentFallback_StaleSkipped verifies the stale path: when extract_stale is
// off the entry emits no translatable leaf, but its developer comment is still
// surfaced via a fallback block (carrying the stale extractionState) when
// surfacing is on, and nothing is emitted when surfacing is off.
func TestCommentFallback_StaleSkipped(t *testing.T) {
	t.Run("default_extracts_leaf_no_fallback", func(t *testing.T) {
		// extract_stale defaults true: the stale entry emits a normal leaf and
		// carries its comment there, so no fallback is produced.
		blocks := testutil.FilterBlocks(readInlineXC(t, staleCommentCatalog, nil))
		require.Len(t, blocks, 1)
		assert.True(t, blocks[0].Translatable)
		assert.Equal(t, "OldKey/en", blocks[0].Name)
	})

	t.Run("stale_off_surfaces_comment_fallback", func(t *testing.T) {
		blocks := testutil.FilterBlocks(readInlineXC(t, staleCommentCatalog, map[string]any{
			"extract_stale": false,
		}))
		require.Len(t, blocks, 1)
		b := blocks[0]
		assert.False(t, b.Translatable)
		assert.Equal(t, "OldKey", b.Name)
		assert.Equal(t, "stale", b.Properties["xcstrings.extractionState"])
		require.Len(t, b.Notes(), 1)
		assert.Equal(t, "Deprecated; remove next release", b.Notes()[0].Text)
	})

	t.Run("stale_off_surfacing_off_emits_nothing", func(t *testing.T) {
		blocks := testutil.FilterBlocks(readInlineXC(t, staleCommentCatalog, map[string]any{
			"extract_stale":                    false,
			"extract_non_translatable_content": false,
		}))
		assert.Empty(t, blocks, "stale-skipped entry with surfacing off must emit no block")
	})
}

// TestCommentFallback_ConfigToggles pins the config plumbing for the flag.
func TestCommentFallback_ConfigToggles(t *testing.T) {
	c := &xcstrings.Config{}
	c.Reset()
	assert.True(t, c.ExtractNonTranslatableContent(), "default must be on")

	require.NoError(t, c.ApplyMap(map[string]any{"extract_non_translatable_content": false}))
	assert.False(t, c.ExtractNonTranslatableContent())

	c.SetExtractNonTranslatableContent(true)
	assert.True(t, c.ExtractNonTranslatableContent())

	err := c.ApplyMap(map[string]any{"extract_non_translatable_content": "nope"})
	require.Error(t, err, "non-bool value must be rejected")
}
