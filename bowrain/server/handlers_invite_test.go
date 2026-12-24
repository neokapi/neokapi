package server

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/mailer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockEmailSender records sent emails for test assertions.
type mockEmailSender struct {
	mu   sync.Mutex
	sent []sentEmail
}

type sentEmail struct {
	To      string
	Subject string
	Body    string
}

func (m *mockEmailSender) Send(_ context.Context, to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, sentEmail{To: to, Subject: subject, Body: body})
	return nil
}

func (m *mockEmailSender) getSent() []sentEmail {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]sentEmail{}, m.sent...)
}

func TestSendInviteEmail(t *testing.T) {
	mock := &mockEmailSender{}
	m, err := mailer.New(mock)
	require.NoError(t, err)

	s := &Server{Mailer: m}

	inv := &platauth.Invite{
		Code:  "abc123def456",
		Email: "translator@example.com",
		Role:  platauth.RoleMember,
	}

	s.sendInviteEmail(t.Context(), inv, mailOrigin{"https://app.bowrain.dev"}, "Acme Inc.")

	require.Len(t, mock.getSent(), 1)
	email := mock.getSent()[0]
	assert.Equal(t, "translator@example.com", email.To)
	assert.Contains(t, email.Subject, "invited")
	assert.Contains(t, email.Subject, "Acme Inc.")
	assert.Contains(t, email.Body, "https://app.bowrain.dev/join/abc123def456")
	assert.Contains(t, email.Body, "Accept Invitation")
	assert.Contains(t, email.Body, "Acme Inc.")
	assert.Contains(t, email.Body, string(platauth.RoleMember))
}

// TestAcceptInviteResponseWire pins the field names the join confirmation
// reads. The response once carried only `status`, so the page rendered "You
// are now a undefined of undefined" and could not select the workspace it had
// just joined — both come off these keys.
func TestAcceptInviteResponseWire(t *testing.T) {
	body, err := json.Marshal(AcceptInviteResponse{
		Status:        "joined",
		WorkspaceID:   "ws-1",
		WorkspaceSlug: "acme",
		WorkspaceName: "Acme Inc.",
		Role:          string(platauth.RoleMember),
	})
	require.NoError(t, err)

	var got map[string]any
	require.NoError(t, json.Unmarshal(body, &got))

	assert.Equal(t, map[string]any{
		"status":         "joined",
		"workspace_id":   "ws-1",
		"workspace_slug": "acme",
		"workspace_name": "Acme Inc.",
		"role":           "member",
	}, got)
}
