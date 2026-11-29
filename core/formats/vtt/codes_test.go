package vtt_test

import (
	"bytes"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/vtt"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A cue's translation can hold inline codes when it comes from another
// format (#3913). The writer renders each code from its data, so the markup
// reaches the file.
func italicRuns(before, word, after string) []model.Run {
	return []model.Run{
		model.TextR(before),
		model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt", Data: "<i>"}),
		model.TextR(word),
		model.PcCloseR(model.PcCloseRun{ID: "1", Type: "fmt", Data: "</i>"}),
		model.PhR(model.PlaceholderRun{ID: "2", Type: "x", Data: "{name}"}),
		model.TextR(after),
	}
}

func TestWriterKeepsInlineCodesOfATarget(t *testing.T) {
	t.Parallel()
	const input = "WEBVTT\n\n00:00:01.000 --> 00:00:04.000\nThe finest bread.\n\n00:00:05.000 --> 00:00:08.000\nBaked daily.\n"
	const want = "WEBVTT\n\n00:00:01.000 --> 00:00:04.000\nLe <i>meilleur</i>{name} pain.\n\n00:00:05.000 --> 00:00:08.000\nBaked daily."
	fr := model.LocaleID("fr")

	for _, skeleton := range []bool{true, false} {
		ctx := t.Context()
		reader := vtt.NewReader()
		writer := vtt.NewWriter()
		if skeleton {
			store, err := format.NewSkeletonStore()
			require.NoError(t, err)
			defer store.Close()
			reader.SetSkeletonStore(store)
			writer.SetSkeletonStore(store)
		}
		require.NoError(t, reader.Open(ctx, testutil.RawDocFromString(input, model.LocaleEnglish)))
		parts := testutil.CollectParts(t, reader.Read(ctx))
		reader.Close()
		for _, p := range parts {
			if b, ok := p.Resource.(*model.Block); ok && b.SourceText() == "The finest bread." {
				b.SetTargetRuns(fr, italicRuns("Le ", "meilleur", " pain."))
			}
		}

		var buf bytes.Buffer
		writer.SetLocale(fr)
		require.NoError(t, writer.SetOutputWriter(&buf))
		require.NoError(t, writer.Write(ctx, testutil.PartsToChannel(parts)))
		writer.Close()
		assert.Contains(t, buf.String(), want, "skeleton=%v", skeleton)
	}
}
