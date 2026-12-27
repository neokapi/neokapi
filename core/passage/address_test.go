package passage

import (
	"encoding/json"
	"testing"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddressJSON(t *testing.T) {
	tests := []struct {
		name string
		json string
		want Address
	}{
		{"a document", `{"doc":"docs/guide.md"}`, Address{Doc: "docs/guide.md"}},
		{"a block", `{"doc":"docs/guide.md","block":"u-1"}`, At("docs/guide.md", "u-1", model.EditionKey{})},
		{"an edition", `{"doc":"docs/guide.md","block":"u-1","edition":"nb"}`, At("docs/guide.md", "u-1", model.Variant("nb"))},
		{
			"exact words", `{"doc":"docs/guide.md","block":"u-1","edition":"nb","words":"<vær> & \"vind\"","occurrence":2}`,
			Address{Doc: "docs/guide.md", Block: "u-1", Edition: model.Variant("nb"), Words: `<vær> & "vind"`, Occurrence: 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got Address
			require.NoError(t, json.Unmarshal([]byte(tt.json), &got))
			assert.Equal(t, tt.want, got)
			out, err := got.MarshalJSON()
			require.NoError(t, err)
			assert.Equal(t, tt.json, string(out), "an address writes what it read")
		})
	}
}

// An address with no words is the reference an operation takes, and the other
// way round.
func TestAddressAndRefShareOneJSON(t *testing.T) {
	ref := change.Ref{Doc: "app.json", Block: "home.title", Edition: model.EditionKey{Locale: "en", Channel: "short"}}
	b, err := json.Marshal(ref)
	require.NoError(t, err)
	var a Address
	require.NoError(t, json.Unmarshal(b, &a))
	assert.Equal(t, ref, a.Ref)
	b, err = json.Marshal(a)
	require.NoError(t, err)
	var back change.Ref
	require.NoError(t, json.Unmarshal(b, &back))
	assert.Equal(t, ref, back)
}

// A request is refused for what it does not say clearly. A misspelled field
// would otherwise answer another question than the one asked.
func TestRequestRefusesAnAddress(t *testing.T) {
	tests := []struct {
		name, json, says string
	}{
		{"an unknown field", `{"doc":"a.md","key":"u-1"}`, "key"},
		{"no document", `{"block":"u-1"}`, "name the document"},
		{"words with no block", `{"doc":"a.md","words":"hello"}`, "give the block that contains the words"},
		{"an occurrence of nothing", `{"doc":"a.md","block":"u-1","occurrence":2}`, "name the words"},
		{"a negative occurrence", `{"doc":"a.md","block":"u-1","words":"x","occurrence":-1}`, "counts from 1"},
		{"an edition that is no language", `{"doc":"a.md","block":"u-1","edition":"not a language"}`, "edition"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got Request
			require.ErrorContains(t, json.Unmarshal([]byte(`{"ref":`+tt.json+`}`), &got), tt.says)
		})
	}
	var got Request
	require.ErrorContains(t, json.Unmarshal([]byte(`{"ref":{"doc":"a.md"},"size":"document"}`), &got), "size")
	require.NoError(t, json.Unmarshal([]byte(`{"ref":{"doc":"a.md","block":"u-1"},"extent":"document","limit":5}`), &got))
	assert.Equal(t, Request{Ref: At("a.md", "u-1", model.EditionKey{}), Extent: ExtentDocument, Limit: 5}, got)
}

// An answer from a newer release may say more than this one knows.
func TestAnswerToleratesAnUnknownField(t *testing.T) {
	var p Passage
	require.NoError(t, json.Unmarshal([]byte(`{"schema":"kapi.passage/v1","ref":{"doc":"a.md","block":"u-1","later":true},"later":1,
		"marks":[{"kind":"note","id":"n1","ref":{"doc":"a.md","block":"u-1","later":true},"title":"Check the price"}]}`), &p))
	assert.Equal(t, "u-1", p.Ref.Block)
	assert.Equal(t, MarkNote, p.Marks[0].Kind)
}
