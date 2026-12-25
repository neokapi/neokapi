//go:build !js

package host

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pluginreg "github.com/neokapi/neokapi/host/pluginhost/registry"
)

// The search lists what can be installed: a plugin this kapi or the registry
// has retired is refused by every install, so it is not listed, whatever the
// person searched for.
func TestSearchRegistryLeavesOutRetiredPlugins(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"schema":"v2","plugins":{
			"sat":{"description":"Split text into sentences","versions":{"1.0.0":{"channel":"stable","platforms":{"` + pluginreg.PlatformKey() + `":{"url":"https://example.com/a.tar.gz","sha256":"00"}}}}},
			"llm":{"description":"Run a text model","versions":{"0.1.0":{"platforms":{}}}},
			"old":{"description":"Split text in another way","deprecated":{"retired":true},"versions":{"1.0.0":{"platforms":{}}}},
			"soon":{"description":"Split text for now","deprecated":{"message":"goes away later"},"versions":{"1.0.0":{"platforms":{}}}}
		}}`))
	}))
	t.Cleanup(srv.Close)

	names := func(query string) []string {
		t.Helper()
		found, err := SearchRegistry(t.Context(), srv.URL, query, nil, true)
		require.NoError(t, err)
		out := make([]string, 0, len(found))
		for _, e := range found {
			out = append(out, e.Name)
		}
		return out
	}
	assert.Equal(t, []string{"sat", "soon"}, names(""))
	assert.Equal(t, []string{"sat", "soon"}, names("split"))
	assert.Empty(t, names("llm"))
}
