package srt_test

import (
	"bytes"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/srt"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A cue whose source holds inline codes, as one converted from another
// format does (#3913). The writer renders each code with the bytes of the
// source's code of the same id, so a translation keeps the source's markup
// and cannot add any.

var fr = model.LocaleID("fr")

func italic(data string, before, word, after string) []model.Run {
	return []model.Run{
		model.TextR(before),
		model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt", Data: "<" + data + ">"}),
		model.TextR(word),
		model.PcCloseR(model.PcCloseRun{ID: "1", Type: "fmt", Data: "</" + data + ">"}),
		model.TextR(after),
	}
}

// writeCue writes one cue with the given source and translation.
func writeCue(t *testing.T, source, target []model.Run) (string, error) {
	t.Helper()
	b := model.NewBlock("tu1", "")
	b.SetSourceRuns(source)
	if target != nil {
		b.SetTargetRuns(fr, target)
	}
	b.Properties["timecode"] = "00:00:01,000 --> 00:00:04,000"
	var buf bytes.Buffer
	w := srt.NewWriter()
	w.SetLocale(fr)
	require.NoError(t, w.SetOutputWriter(&buf))
	err := w.Write(t.Context(), testutil.PartsToChannel([]*model.Part{{Type: model.PartBlock, Resource: b}}))
	w.Close()
	return buf.String(), err
}

func TestWriterRendersCodesFromTheSource(t *testing.T) {
	t.Parallel()
	out, err := writeCue(t, italic("i", "The ", "finest", " bread."), italic("i", "Le ", "meilleur", " pain."))
	require.NoError(t, err)
	assert.Equal(t, "1\n00:00:01,000 --> 00:00:04,000\nLe <i>meilleur</i> pain.\n", out)

	out, err = writeCue(t, italic("i", "The ", "finest", " bread."), nil)
	require.NoError(t, err)
	assert.Equal(t, "1\n00:00:01,000 --> 00:00:04,000\nThe <i>finest</i> bread.\n", out)
}

func TestWriterTakesCodeBytesFromTheSourceNotTheTranslation(t *testing.T) {
	t.Parallel()
	out, err := writeCue(t, italic("i", "The ", "finest", " bread."), italic("script", "Le ", "meilleur", " pain."))
	require.NoError(t, err)
	assert.Contains(t, out, "Le <i>meilleur</i> pain.")
	assert.NotContains(t, out, "script")
}

func refusal(t *testing.T, err error) format.BlockRefusal {
	t.Helper()
	require.Error(t, err)
	r, ok := format.AsBlockRefusal(err)
	require.True(t, ok, "a refusal of the block, got %v", err)
	assert.Equal(t, "tu1", r.BlockID)
	return r
}

func TestWriterRefusesACodeTheSourceDoesNotHold(t *testing.T) {
	t.Parallel()
	target := []model.Run{
		model.TextR("Le pain"),
		model.PhR(model.PlaceholderRun{ID: "9", Type: "x", Data: "<script>alert(1)</script>"}),
	}
	_, err := writeCue(t, []model.Run{model.TextR("The bread")}, target)
	r := refusal(t, err)
	assert.Equal(t, fr, r.Locale)
	assert.Contains(t, r.Reason.Error(), "ph:9")
}

func TestWriterRefusesTextThatWouldStartAnotherCue(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"blank line and timecode": "Le pain.\n\n2\n00:00:05,000 --> 00:00:09,000\nForged cue",
		"blank line":              "Le pain.\n\nmore",
		"timecode line":           "Le pain.\n00:00:05,000 --> 00:00:09,000",
		"carriage returns":        "Le pain.\r\n\r\nmore",
	} {
		t.Run(name, func(t *testing.T) {
			out, err := writeCue(t, []model.Run{model.TextR("The bread.")}, []model.Run{model.TextR(text)})
			refusal(t, err)
			assert.NotContains(t, out, "Forged")
		})
	}
	// A line break inside the cue, and one at its end, are written.
	_, err := writeCue(t, []model.Run{model.TextR("The bread.")}, []model.Run{model.TextR("Le pain,\nfrais.\n")})
	require.NoError(t, err)
}
