package vtt_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/vtt"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// The words of a `<lang>` tag carry its language, with or without a skeleton.
func TestReader_RecordsLanguageTags(t *testing.T) {
	const input = "WEBVTT\n\n00:01.000 --> 00:02.000\n" +
		"He said <lang fr-CA>mon <i>ami</i></lang> and <lang.loud de>Achtung</lang>.\n\n" +
		"00:02.000 --> 00:03.000\n<lang>None</lang>, <i>plain</i> and <lang fr>open.\n"
	want := [][]string{{"mon ami: fr-CA", "Achtung: de"}, nil}

	for name, skeleton := range map[string]bool{"with a skeleton": true, "without": false} {
		t.Run(name, func(t *testing.T) {
			reader := vtt.NewReader()
			if skeleton {
				store, err := format.NewSkeletonStore()
				require.NoError(t, err)
				defer store.Close()
				reader.SetSkeletonStore(store)
			}
			require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(input, model.LocaleEnglish)))
			defer reader.Close()
			blocks := testutil.FilterBlocks(testutil.CollectParts(t, reader.Read(t.Context())))
			require.Len(t, blocks, 2)
			assert.Equal(t, want, [][]string{testutil.SpanFacts(blocks[0]), testutil.SpanFacts(blocks[1])})
		})
	}
}
