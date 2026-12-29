package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue"
)

// A server that is still reading the project's translations is asked again, and
// not for ever.
func TestNeverHad_AsksAgainWhileTheServerReads(t *testing.T) {
	for name, tc := range map[string]struct {
		pending, asked int
		fails          bool
	}{
		"it answers at last": {pending: maxPendingWordings, asked: maxPendingWordings + 1},
		"it never answers":   {pending: 100, asked: maxPendingWordings + 1, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			asked := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if asked++; asked <= tc.pending {
					w.WriteHeader(http.StatusServiceUnavailable)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": venue.CodeWordingsPending, "message": "The server is still reading."})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"never": []int{1}})
			}))
			t.Cleanup(srv.Close)
			never, known, err := NewProjectBearerClient(srv.URL, "p", "token").NeverHad(t.Context(), "nb", make([]venue.AskedWording, 2))
			assert.Equal(t, tc.asked, asked)
			if tc.fails {
				require.ErrorContains(t, err, "still reading")
				return
			}
			require.NoError(t, err)
			assert.True(t, known)
			assert.Equal(t, []bool{false, true}, never)
		})
	}
}

// The answer of a server without the request about one text covers the whole
// project, so the client does not use it.
func TestNeverHadHere_AnOlderServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"never": []int{1}})
	}))
	t.Cleanup(srv.Close)
	never, known, err := NewProjectBearerClient(srv.URL, "p", "token").NeverHadHere(t.Context(), "nb", make([]venue.AskedWording, 2))
	require.NoError(t, err)
	assert.False(t, known)
	assert.Empty(t, never)
}
