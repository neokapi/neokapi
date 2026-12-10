package client

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Frames written read back in order; a stream with no end frame, a frame cut
// short and an object over the limit are errors.
func TestContextObjectFrames(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, WriteContextObjectFrame(&buf, "log/w1/a.jsonl", []byte("one\n")))
	require.NoError(t, WriteContextObjectFrame(&buf, "blobs/b", []byte{}))
	whole := bytes.Clone(buf.Bytes())
	require.NoError(t, WriteContextObjectEnd(&buf))

	var names []string
	var data [][]byte
	require.NoError(t, ReadContextObjectFrames(bytes.NewReader(buf.Bytes()), 1<<20, func(name string, d []byte) error {
		names = append(names, name)
		data = append(data, d)
		return nil
	}))
	assert.Equal(t, []string{"log/w1/a.jsonl", "blobs/b"}, names)
	assert.Equal(t, [][]byte{[]byte("one\n"), {}}, data)

	none := func(string, []byte) error { return nil }
	require.ErrorContains(t, ReadContextObjectFrames(bytes.NewReader(whole), 1<<20, none), "before its end frame")
	require.ErrorContains(t, ReadContextObjectFrames(bytes.NewReader(whole[:len(whole)-3]), 1<<20, none), "cut short")
	require.ErrorContains(t, ReadContextObjectFrames(bytes.NewReader(buf.Bytes()), 2, none), "over the 2")
	require.Error(t, WriteContextObjectFrame(&buf, "", nil), "a frame needs a name")
}

// A read carries at most ContextObjectReadMax names and at most a query's
// worth of bytes, and every name lands in exactly one read.
func TestReadBatches(t *testing.T) {
	var names []string
	for i := range 450 {
		names = append(names, "blobs/"+strings.Repeat("a", 60)+string(rune('a'+i%26)))
	}
	batches := readBatches(names)
	total := 0
	for _, b := range batches {
		assert.LessOrEqual(t, len(b), ContextObjectReadMax)
		assert.LessOrEqual(t, len(strings.Join(b, ",")), contextObjectReadQuery)
		total += len(b)
	}
	assert.Equal(t, len(names), total)
	assert.Len(t, readBatches(names[:3]), 1)
	assert.Empty(t, readBatches(nil))
}
