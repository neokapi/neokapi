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

// See the SRT writer's tests of the same name (#3913).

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

func writeCue(t *testing.T, source, target []model.Run) (string, error) {
	t.Helper()
	b := model.NewBlock("tu1", "")
	b.SetSourceRuns(source)
	if target != nil {
		b.SetTargetRuns(fr, target)
	}
	b.SetTiming(&model.TimingAnnotation{StartMS: 1000, EndMS: 4000})
	var buf bytes.Buffer
	w := vtt.NewWriter()
	w.SetLocale(fr)
	require.NoError(t, w.SetOutputWriter(&buf))
	err := w.Write(t.Context(), testutil.PartsToChannel([]*model.Part{{Type: model.PartBlock, Resource: b}}))
	w.Close()
	return buf.String(), err
}

func refusal(t *testing.T, err error) format.BlockRefusal {
	t.Helper()
	require.Error(t, err)
	r, ok := format.AsBlockRefusal(err)
	require.True(t, ok, "a refusal of the block, got %v", err)
	assert.Equal(t, "tu1", r.BlockID)
	return r
}

func TestWriterRendersCodesFromTheSource(t *testing.T) {
	t.Parallel()
	out, err := writeCue(t, italic("i", "The ", "finest", " bread."), italic("script", "Le ", "meilleur", " pain."))
	require.NoError(t, err)
	assert.Contains(t, out, "\nLe <i>meilleur</i> pain.")
	assert.NotContains(t, out, "script")
}

func TestWriterRefusesACodeTheSourceDoesNotHold(t *testing.T) {
	t.Parallel()
	target := []model.Run{
		model.TextR("Le pain"),
		model.PcOpenR(model.PcOpenRun{ID: "7", Type: "fmt", Data: "<c.evil>"}),
	}
	_, err := writeCue(t, []model.Run{model.TextR("The bread")}, target)
	r := refusal(t, err)
	assert.Contains(t, r.Reason.Error(), "pc-open:7")
}

func TestWriterRefusesTextThatWouldEndTheCue(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"newline and timing": "Le pain.\n00:00:05.000 --> 00:00:09.000\nForged cue",
		"arrow":              "Le pain --> Forged",
		"blank line":         "Le pain.\n\nForged",
	} {
		t.Run(name, func(t *testing.T) {
			out, err := writeCue(t, []model.Run{model.TextR("The bread.")}, []model.Run{model.TextR(text)})
			refusal(t, err)
			assert.NotContains(t, out, "Forged")
		})
	}
	_, err := writeCue(t, []model.Run{model.TextR("The bread.")}, []model.Run{model.TextR("Le pain,\nfrais.")})
	require.NoError(t, err)
}
