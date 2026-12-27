package host

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestWritesInPlace covers which files a run writes in place when it names no
// output. `.kbf.json` is a compound suffix: path/filepath.Ext returns ".json"
// for such a path, so a test on its result matches no bundle, and each language
// lands in a new file instead of beside the source of each block.
func TestWritesInPlace(t *testing.T) {
	tests := []struct {
		name string
		path string
		want bool
	}{
		{"bundle", "i18n/en.kbf.json", true},
		{"uppercase suffix", "A.KBF.JSON", true},
		{"plain json is not a bundle", "messages.json", false},
		{"other format", "app.xliff", false},
		{"overlay sidecar is not a bundle", "app.overlays.json", false},
		{"retired bare extension", "app.kbf", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, writesInPlace(tt.path))
		})
	}
}
