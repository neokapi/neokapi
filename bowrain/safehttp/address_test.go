package safehttp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogAddress(t *testing.T) {
	for in, want := range map[string]string{
		"https://user:secret@example.com/a/b?token=secret#secret": "https://example.com/a/b",
		"https://example.com:8443/a%20b/?q=secret":                "https://example.com:8443/a%20b/",
		"https://example.com":                                     "https://example.com",
		"mailto:secret@example.com":                               "",
		"secret words":                                            "",
		"https://exa mple.com/?secret":                            "",
		"":                                                        "",
	} {
		assert.Equal(t, want, LogAddress(in), in)
	}
}

func TestWithoutAddress(t *testing.T) {
	cause := errors.New("connection refused")
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, cause })}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://example.com/hook/secret?token=secret", nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	if resp != nil {
		resp.Body.Close()
	}
	require.ErrorContains(t, err, "secret", "the client's own error names the address")

	bare := WithoutAddress(err)
	assert.Equal(t, "Post: connection refused", bare.Error())
	require.ErrorIs(t, bare, cause)

	assert.Equal(t, cause, WithoutAddress(cause))
	assert.NoError(t, WithoutAddress(nil))
}

// The text of these errors quotes the address, so the reason goes with it.
func TestWithoutAddress_OfAnAddressThatDoesNotParse(t *testing.T) {
	for _, address := range []string{
		"https://user:sec/ret@example.com", // a slash ends the host, so the port is the password's start
		"https://user:secret@example.com:sec",
		"https://user:sec%zzret@example.com",
		"https://us er:secret@example.com",
		"https://example.com/%zzsecret",
	} {
		_, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, nil)
		require.ErrorContains(t, err, "sec", address)
		bare := WithoutAddress(fmt.Errorf("fetch: %w", err))
		assert.Equal(t, "invalid address", bare.Error(), address)

		_, err = NewPolicy().CheckStaticURL(address)
		require.Error(t, err, address)
		assert.NotContains(t, err.Error(), "sec", address)
	}
}

func TestWithoutAddress_OfARedirect(t *testing.T) {
	get := func(location string) error {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
		}))
		defer srv.Close()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/?token=secret", nil)
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		require.ErrorContains(t, err, "secret", location)
		return WithoutAddress(err)
	}
	require.EqualError(t, get("https://user:secret@example.com:port/?token=secret"), "Get: the redirect goes to an invalid address")
	require.EqualError(t, get("secret:words"), `Get: unsupported protocol scheme "secret"`,
		"a scheme is named: it is the part before an address")
}

// A timeout is still one, so a job that met it is retried.
func TestWithoutAddress_KeepsATimeout(t *testing.T) {
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(stop)
	client := &http.Client{Timeout: 20 * time.Millisecond}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/?token=secret", nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	if resp != nil {
		resp.Body.Close()
	}
	bare := WithoutAddress(err)
	require.ErrorIs(t, bare, context.DeadlineExceeded)
	var netErr net.Error
	require.ErrorAs(t, bare, &netErr)
	assert.True(t, netErr.Timeout())
	assert.NotContains(t, bare.Error(), "secret")
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
