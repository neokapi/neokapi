package mcp

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/resilience"
)

// A caller reads a refusal in its own words, and a failure as a fixed sentence
// with the reference of its request.
func TestShown(t *testing.T) {
	const said = `ERROR: relation "ledger_secret" is locked`
	broken := errors.New(said)
	unknown := &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "unknown tool"}
	partway := func(err error) error {
		return &stoppedPartway{says: "the first 2 of 5 terms were added", next: "send the rest again", err: err}
	}
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"a refusal":                         {fmt.Errorf("add term: %w", refusal.New("text is required")), "text is required"},
		"a failure":                         {fmt.Errorf("add term: %w", broken), callFailed + " (reference r-1)"},
		"a row that is missing by surprise": {fmt.Errorf("get project: %w", sql.ErrNoRows), callFailed + " (reference r-1)"},
		"a protocol error":                  {unknown, unknown.Error()},
		"a failure partway":                 {partway(broken), "the first 2 of 5 terms were added; send the rest again (reference r-1)"},
		"a refusal partway":                 {partway(refusal.New("a term needs a language")), "the first 2 of 5 terms were added: a term needs a language"},
		"a stream that is being written":    {fmt.Errorf("write: %w", store.ErrStreamBusy), ""},
		"a service that does not answer":    {&resilience.UnavailableError{Dependency: "connector:figma", Kind: resilience.KindConnector, RetryAfter: 30 * time.Second}, "the figma service is not available right now; try again in 30 seconds (reference r-1)"},
	} {
		t.Run(name, func(t *testing.T) {
			got := shown(observe.WithRequestID(t.Context(), "r-1"), "term_add", tc.err)
			require.Error(t, got)
			assert.NotContains(t, got.Error(), "ledger_secret")
			if tc.want != "" {
				assert.Equal(t, tc.want, got.Error())
				return
			}
			assert.NotContains(t, got.Error(), callFailed, "says what is busy")
			assert.Contains(t, got.Error(), "again")
		})
	}
	require.NoError(t, shown(t.Context(), "term_add", nil))
}

// A client that reads 401 has its person sign in again, so only a token that
// does not stand is answered as an invalid one.
func TestTokenError(t *testing.T) {
	refused := tokenError(t.Context(), refusal.New("the token has expired"))
	require.ErrorIs(t, refused, auth.ErrInvalidToken)
	assert.Equal(t, "the token has expired", refused.Error())

	unread := tokenError(t.Context(), errors.New("connection refused"))
	require.NotErrorIs(t, unread, auth.ErrInvalidToken)
	assert.Equal(t, callFailed, unread.Error())
}
