package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
)

// A note that mentions a person by their account's email address tells that
// person, and links the block the note is on. A person who may not see the
// project's content is not told, because the notification quotes the note.
func TestNoteMentionTellsThePersonAndLinksTheBlock(t *testing.T) {
	h := newSrcSummonsHarness(t)
	outsider := &platauth.User{ID: "outsider", Email: "outsider@other.test"}
	h.authSt.users[outsider.ID], h.authSt.byEmail[outsider.Email] = outsider, outsider

	c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), httptest.NewRecorder())
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: srcWSSlug}})
	c.Set("user_id", "owner")
	c.Set("name", "Otto")
	ref := at("docs/pricing.json", "u-1", "")
	set := change.Set{Ops: []change.Op{addNote("docs/pricing.json", "u-1",
		"@translator@acme.test and @outsider@other.test, is this the right word?")}}
	res := &change.Result{Ops: []change.OpResult{{Status: change.OpApplied, At: &ref}}}

	h.srv.notifyNoteMentions(c, h.project(), "main", set, res)

	require.Equal(t, []string{"translator"}, h.notes.recipients())
	n := h.notes.sent[0]
	assert.Equal(t, "Otto mentioned you", n.Title)
	assert.Equal(t, "/"+srcWSSlug+"/p/"+srcProject+"/s/main/translate/docs/pricing.json?block=u-1", n.LinkURL)
}

// The rule editor offers "notify" with no way to name a person, so a rule that
// names nobody tells the project's members.
func TestNotifyActionWithoutAUserTellsTheProjectsMembers(t *testing.T) {
	h := newSrcSummonsHarness(t)
	require.NoError(t, h.cs.CreateProject(t.Context(), h.project()))
	bus := event.NewChannelEventBus()
	t.Cleanup(bus.Close)
	h.srv.NotificationDispatcher = event.NewNotificationDispatcher(bus, bstore.NewNotificationStore(h.cs.DB()), nil, h.notes, h.srv.resolveNotificationTargets)
	t.Cleanup(h.srv.NotificationDispatcher.Close)
	ev := platev.Event{ID: "e1", Type: platev.EventQualityGateFail, ProjectID: srcProject, Data: map[string]string{"stream": "main"}}

	h.srv.executeNotifyAction(t.Context(), event.AutomationAction{Type: "notify", Name: "Tell the team"}, ev)
	assert.ElementsMatch(t, []string{"editor", "stripped", "guest"}, h.notes.recipients())
	assert.Equal(t, "Tell the team", h.notes.sent[0].Title)
	assert.Equal(t, "/"+srcWSSlug+"/content?project="+srcProject, h.notes.sent[0].LinkURL)

	h.notes.sent = nil
	h.srv.executeNotifyAction(t.Context(), event.AutomationAction{
		Type: "notify", Config: map[string]string{"user_id": "owner", "title": "Look at this"},
	}, ev)
	assert.Equal(t, []string{"owner"}, h.notes.recipients(), "a rule that names a person tells only that person")
	assert.Equal(t, "Look at this", h.notes.sent[0].Title)

	h.notes.sent = nil
	h.srv.executeNotifyAction(t.Context(), event.AutomationAction{
		Type: "notify", Config: map[string]string{"user_id": "nobody-here"},
	}, ev)
	assert.ElementsMatch(t, []string{"editor", "stripped", "guest"}, h.notes.recipients(),
		"a rule that names someone who is no member tells the project's members")
}

// The decision on a change-set reads the review request in every reviewer's
// notifications, whoever of them made it.
func TestChangeSetDecisionReadsTheReviewRequests(t *testing.T) {
	h := newSrcSummonsHarness(t)
	store := bstore.NewNotificationStore(h.cs.DB())
	h.srv.NotificationStore = store
	for _, n := range []*bstore.Notification{
		{UserID: "owner", Type: bstore.NotificationReviewAssigned, Title: "Review A", GroupKey: changeSetGroupKey("cs1")},
		{UserID: "admin", Type: bstore.NotificationReviewAssigned, Title: "Review A", GroupKey: changeSetGroupKey("cs1")},
		{UserID: "admin", Type: bstore.NotificationReviewAssigned, Title: "Review B", GroupKey: changeSetGroupKey("cs2")},
	} {
		_, err := store.Create(t.Context(), n)
		require.NoError(t, err)
	}

	h.srv.closeChangeSetReviewTasks(t.Context(), srcWSID, "cs1", "owner")

	for user, want := range map[string]int{"owner": 0, "admin": 1} {
		unread, err := store.UnreadCount(t.Context(), user)
		require.NoError(t, err)
		assert.Equal(t, want, unread, user)
	}
}
