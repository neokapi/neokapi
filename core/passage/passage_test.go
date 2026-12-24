package passage

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testdata/passage.json is the shape every surface reads. It decodes with no
// unknown field and encodes to the same bytes, so a change to the shape is a
// change to that file.
func TestPassageGolden(t *testing.T) {
	golden, err := os.ReadFile("testdata/passage.json")
	require.NoError(t, err)
	dec := json.NewDecoder(bytes.NewReader(golden))
	dec.DisallowUnknownFields()
	var p Passage
	require.NoError(t, dec.Decode(&p))
	require.Len(t, p.Units, 3)

	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	require.NoError(t, enc.Encode(p))
	assert.Equal(t, string(golden), out.String())

	_, at, err := ParseLink(p.Link)
	require.NoError(t, err)
	assert.Equal(t, p.Ref, at, "the link names the place the passage is about")
	assert.Equal(t, "varsel", p.Words.Span.TextIn(p.Units[1].Edition.Runs))
}

// An omitted marks list asks for every kind and an empty one for none, so the
// two have to stay apart on the wire.
func TestRequestTellsNoMarksFromEveryMark(t *testing.T) {
	every, err := json.Marshal(Request{Ref: Address{}})
	require.NoError(t, err)
	assert.NotContains(t, string(every), "marks")
	none, err := json.Marshal(Request{Marks: []MarkKind{}})
	require.NoError(t, err)
	assert.Contains(t, string(none), `"marks":[]`)
	var back Request
	require.NoError(t, json.Unmarshal([]byte(`{"ref":{"doc":"a.md"},"marks":[]}`), &back))
	assert.NotNil(t, back.Marks)
}
