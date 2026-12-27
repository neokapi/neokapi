//go:build onnx

package parse

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/plugins/check/internal/ortenv"
)

// TestParseSmoke parses with the real model. It needs the onnxruntime library
// and the model, so it is skipped unless both variables are set:
//
//	KAPI_CHECK_ORT_LIB=/path/to/libonnxruntime.dylib \
//	KAPI_CHECK_MODELS_ROOT=/path/to/models/check \
//	CGO_LDFLAGS=-L/path/to/tokenizers \
//	GOWORK=off go test -tags onnx ./internal/parse/ -run ParseSmoke -v
func TestParseSmoke(t *testing.T) {
	if os.Getenv("KAPI_CHECK_ORT_LIB") == "" || os.Getenv("KAPI_CHECK_MODELS_ROOT") == "" {
		t.Skip("set KAPI_CHECK_ORT_LIB and KAPI_CHECK_MODELS_ROOT to parse with the real model")
	}
	e := NewEngine()
	defer func() { assert.NoError(t, e.Close()); assert.NoError(t, ortenv.Close()) }()
	const text = "The rule reads the text and decides. The change was made by the schedule."
	assert.False(t, e.Loaded(ModelName))
	words, err := e.Parse(text, ModelName)
	require.NoError(t, err)
	assert.True(t, e.Loaded(ModelName))
	var got []string
	for _, w := range words {
		head := "root"
		if w.Head >= 0 {
			head = text[words[w.Head].Start:words[w.Head].End]
		}
		got = append(got, fmt.Sprintf("%s/%s/%s<%s", text[w.Start:w.End], w.Lemma, w.Relation, head))
	}
	assert.Equal(t, strings.Fields(`The/the/det<rule rule/rule/nsubj<reads reads/read/root<root the/the/det<text
		text/text/obj<reads and/and/cc<decides decides/decide/conj<reads ././punct<reads
		The/the/det<change change/change/nsubj:pass<made was/be/aux:pass<made made/make/root<root by/by/case<schedule
		the/the/det<schedule schedule/schedule/obl:agent<made ././punct<made`), got)

	// Below the limit in bytes, and above the limit in tokens: the tokenizer
	// writes the Hebrew letter as three characters.
	long := "Key " + strings.Repeat("\uFB2C", 330) + "."
	require.Len(t, windows(long), 1)
	words, err = e.Parse("The rule reads. "+long+" The change was made.", ModelName)
	require.NoError(t, err)
	assert.Len(t, words, 9, "the sentences beside the long one")

	_, err = e.Parse(text, "no-such-model")
	require.Error(t, err)
}
