package safehttp

import (
	"context"
	"errors"
	"net/http"
	"testing"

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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
