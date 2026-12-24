package client

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A claim token is refused once the project is claimed. Every request made
// with one says so and names the commands that connect the checkout. A
// refused sign-in is a refusal like any other.
func TestDo_ARefusedClaimTokenSaysWhatToDo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid claim token"}`))
	}))
	defer srv.Close()

	_, err := NewClaimTokenClient(srv.URL, "p1", "clm_spent").GetProjectMetadata(t.Context())
	var claimed *ClaimRefusedError
	require.ErrorAs(t, err, &claimed)
	assert.Equal(t, srv.URL, claimed.ServerURL)
	assert.Contains(t, err.Error(), "kapi auth login --server "+srv.URL)
	assert.Contains(t, err.Error(), "kapi auth claim")
	assert.NotContains(t, err.Error(), "clm_spent")

	_, err = NewProjectBearerClient(srv.URL, "p1", "expired").GetProjectMetadata(t.Context())
	var refused *StatusError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, http.StatusUnauthorized, refused.StatusCode)
}
