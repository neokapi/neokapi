package apierror

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newCtx(t *testing.T, withRequestID bool) (*echo.Context, *httptest.ResponseRecorder) {
	t.Helper()
	e := echo.New()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/thing", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	if withRequestID {
		c.Set("request_id", "req-42")
	}
	return c, rec
}

func TestWrite_EnvelopeShape(t *testing.T) {
	c, rec := newCtx(t, true)

	err := Write(c, http.StatusForbidden, "upgrade_required", map[string]any{
		"minimum_plan": "team",
		"current":      2,
	})
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))

	// The historical wire contract is untouched: the stable code stays in
	// "error" and the structured detail fields stay at the top level.
	assert.Equal(t, "upgrade_required", body["error"])
	assert.Equal(t, "team", body["minimum_plan"])
	assert.Equal(t, float64(2), body["current"])

	// The additive fields.
	assert.Equal(t, "req-42", body["reference"])
	msg, _ := body["message"].(string)
	assert.Contains(t, msg, "requires the team plan")
	assert.False(t, strings.Contains(msg, "!"), "messages are plain factual sentences")
}

func TestWrite_NoDetailsNoRequestID(t *testing.T) {
	c, rec := newCtx(t, false)

	require.NoError(t, Write(c, http.StatusUnauthorized, "not authenticated"))

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "not authenticated", body["error"])
	assert.Equal(t, "You are not signed in. Sign in and try again.", body["message"])
	_, hasRef := body["reference"]
	assert.False(t, hasRef, "no reference key when the middleware did not run")
}

// A client that shows "error" shows a sentence, and one that has a text of its own
// finds the code.
func TestWriteSentence(t *testing.T) {
	c, rec := newCtx(t, true)

	require.NoError(t, WriteSentence(c, http.StatusForbidden, CodeWorkspaceReadOnly, map[string]any{
		"reason": "trial_ended", "code": "spoofed",
	}))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	sentence := "The trial of this workspace has ended. The owner can subscribe under Settings, Billing. You can still read and export everything."
	assert.JSONEq(t, `{"error":"`+sentence+`","message":"`+sentence+`","code":"workspace_read_only","reason":"trial_ended","reference":"req-42"}`, rec.Body.String())
}

func TestWrite_DetailKeysNeverOverrideEnvelope(t *testing.T) {
	c, rec := newCtx(t, true)

	require.NoError(t, Write(c, http.StatusBadRequest, "invalid_grant", map[string]any{
		"error":     "spoofed",
		"reference": "spoofed",
	}))

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "invalid_grant", body["error"])
	assert.Equal(t, "req-42", body["reference"])
}

func TestMessageFor(t *testing.T) {
	tests := []struct {
		name    string
		code    string
		details map[string]any
		want    string
	}{
		{
			name:    "parametrized upgrade_required",
			code:    "upgrade_required",
			details: map[string]any{"feature": "connectors-git", "minimum_plan": "team"},
			want:    "This workspace's plan does not include this feature; it requires the team plan or higher.",
		},
		{
			name:    "credits_exhausted with reset time",
			code:    "credits_exhausted",
			details: map[string]any{"resets_at": "2026-07-20T00:00:00Z"},
			want:    "This workspace has no AI credits left. The next ones come at 2026-07-20T00:00:00Z.",
		},
		{
			name:    "credits_exhausted without monthly credits, on a server that sells credits",
			code:    "credits_exhausted",
			details: map[string]any{"can_buy": true},
			want:    "This workspace has no AI credits left. The owner can get more on the Billing page.",
		},
		{
			name: "credits_exhausted without monthly credits, on a server that sells none",
			code: "credits_exhausted",
			want: "This workspace has no AI credits left.",
		},
		{
			name:    "credits_exhausted with reset time, on a server that sells credits",
			code:    "credits_exhausted",
			details: map[string]any{"resets_at": "2026-07-20T00:00:00Z", "can_buy": true},
			want:    "This workspace has no AI credits left. The next ones come at 2026-07-20T00:00:00Z. The owner can get more on the Billing page.",
		},
		{
			name:    "a plan for one person",
			code:    CodeMemberLimit,
			details: map[string]any{"plan": "Pro", "max_members": 1, "members": 1},
			want:    "Pro is for one person. More people can join after the owner moves the workspace to a higher plan on the Billing page.",
		},
		{
			name:    "a plan for some people, planned",
			code:    CodeMemberLimit,
			details: map[string]any{"plan": "Small", "max_members": 5, "members": 6, "from": time.Date(2027, 2, 1, 9, 0, 0, 0, time.UTC)},
			want:    "Small is for 5 people, and this workspace moves to it on February 1, 2027. Its owner can undo that on the Billing page, and then more people can join.",
		},
		{
			name:    "a plan that is too small",
			code:    CodeMemberLimit,
			details: map[string]any{"plan": "Pro", "max_members": 1, "members": 3, "choosing": true},
			want:    "Pro is for one person, and this workspace has 3 members. Remove members first.",
		},
		{
			name:    "an invitation to a full workspace",
			code:    CodeMemberLimit,
			details: map[string]any{"plan": "Pro", "max_members": 1, "members": 1, "joining": true},
			want:    "Nobody else can join this workspace now. Ask its owner about it.",
		},
		{
			name:    "a workspace whose trial has not started",
			code:    CodeWorkspaceReadOnly,
			details: map[string]any{"reason": "trial_offered"},
			want:    "The trial of this workspace has not started. The owner can start it under Settings, Billing. You can still read and export everything.",
		},
		{
			name:    "a workspace whose trial is over",
			code:    CodeWorkspaceReadOnly,
			details: map[string]any{"reason": "trial_ended"},
			want:    "The trial of this workspace has ended. The owner can subscribe under Settings, Billing. You can still read and export everything.",
		},
		{
			name: "a read-only workspace without a reason",
			code: CodeWorkspaceReadOnly,
			want: "This workspace has no subscription. The owner can subscribe under Settings, Billing. You can still read and export everything.",
		},
		{
			name: "mapped sentence string",
			code: "slug is already in use",
			want: "That workspace URL is already taken. Choose a different one.",
		},
		{
			name: "unknown code falls back to itself so message is always present",
			code: "some dynamic error text",
			want: "some dynamic error text",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, MessageFor(tt.code, tt.details))
		})
	}
}
