package formats

import (
	"io"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/registry"
)

// A format counts as read when a reader for it is made, and as written only
// when its writer gets an output: many passes make a writer to look at it.
func TestTheRegistryReportsTheFormatsInUse(t *testing.T) {
	reg := registry.NewFormatRegistry()
	RegisterAll(reg, RegisterOptions{})
	var mu sync.Mutex
	var read, written []registry.FormatID
	reg.SetOnUse(func(id registry.FormatID, write bool) {
		mu.Lock()
		defer mu.Unlock()
		if write {
			written = append(written, id)
		} else {
			read = append(read, id)
		}
	})

	for _, id := range reg.ReaderNames() {
		t.Run("read "+string(id), func(t *testing.T) {
			read = nil
			r, err := reg.InspectReader(id)
			require.NoError(t, err)
			require.NoError(t, r.Close())
			assert.Empty(t, read)

			r, err = reg.NewReader(id)
			require.NoError(t, err)
			require.NoError(t, r.Close())
			assert.Equal(t, []registry.FormatID{id}, read)
		})
	}
	for _, id := range reg.WriterNames() {
		t.Run("write "+string(id), func(t *testing.T) {
			written = nil
			w, err := reg.NewWriter(id)
			require.NoError(t, err)
			assert.Empty(t, written)
			require.NoError(t, w.SetOutputWriter(io.Discard))
			assert.Equal(t, []registry.FormatID{id}, written)
		})
	}
}
