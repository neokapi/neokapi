package event

import (
	"context"
	"html"
	"regexp"
	"testing"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/notified"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const linkOrigin = "https://app.example.test"

// linkedDispatcher is a dispatcher that can read the workspace acme and its
// project Website, and tells user-1 about every project event.
func linkedDispatcher(t *testing.T) (*NotificationDispatcher, *notified.Reader) {
	t.Helper()
	bus := NewChannelEventBus()
	t.Cleanup(bus.Close)
	notifStore, told := newTestNotifStore(t)
	d := NewNotificationDispatcher(bus, notifStore, nil,
		func(context.Context, string, string) ([]string, error) { return []string{"user-1"}, nil })
	t.Cleanup(d.Close)
	d.SetWorkspaceSlugResolver(func(context.Context, string) (string, error) { return "acme", nil })
	d.SetProjectResolver(func(context.Context, string) (ProjectRef, error) {
		return ProjectRef{Name: "Website", WorkspaceSlug: "acme"}, nil
	})
	return d, told
}

var hrefPattern = regexp.MustCompile(`href="([^"]*)"`)

// switchLink is the last link of every notification email: the page where a
// person turns such emails off, for the workspace that sent it.
const switchLink = linkOrigin + "/acme/user-settings?show=emails"

// mailedLinks renders the email of a notification and reads its addresses.
func mailedLinks(t *testing.T, n *bstore.Notification) (links []string, msg sentMsg) {
	t.Helper()
	m, sender := newTestMailer(t)
	users := newMockAuthStore()
	users.users["user-1"] = &platauth.User{ID: "user-1", Email: "ada@example.test"}
	require.NoError(t, NewMailerAdapter(m, users, linkOrigin).SendImmediate(t.Context(), "user-1", "acme", n))
	require.Equal(t, 1, sender.count())
	for _, h := range hrefPattern.FindAllStringSubmatch(sender.last().Body, -1) {
		// An address in an attribute writes "&" as "&amp;".
		links = append(links, html.UnescapeString(h[1]))
	}
	return links, sender.last()
}

// Every kind of notification opens the page it is about: the stored link is a
// path the app opens, and the button and the fallback link of its email are
// that path at the app's origin.
func TestNotificationsLinkWhatTheyAreAbout(t *testing.T) {
	d, told := linkedDispatcher(t)
	due := time.Now().Add(3 * time.Hour)
	event := func(typ platev.EventType, data map[string]string) func() {
		return func() {
			require.NoError(t, d.handleEvent(platev.Event{ID: string(typ), Type: typ, ProjectID: "p1", Actor: "system", Data: data}))
		}
	}
	task := func(typ bstore.TaskType, project string, data map[string]string) func() {
		return func() {
			d.DispatchTaskNotification(t.Context(), &bstore.Task{
				ID: "t-" + string(typ), WorkspaceID: "w1", ProjectID: project, Stream: "main", Type: typ, AssigneeID: "user-1", Data: data,
			}, bstore.NotificationTaskAssigned, "A task", "A body.")
		}
	}
	tests := []struct {
		name string
		send func()
		want string
	}{
		{"quality gate failure", event(platev.EventQualityGateFail, map[string]string{"stream": "spring", "gate_name": "translated", "locale": "fr"}), "/acme/content?project=p1&stream=spring&locale=fr"},
		{"voice drift", event(platev.EventVoiceDrift, nil), "/acme/context/voice/compliance"},
		{"pushed content", event(platev.EventPushCompleted, map[string]string{"stream": "pr/7"}), "/acme/content?project=p1&stream=pr%2F7"},
		{"content ready for review", event(platev.EventPushAutomationsCompleted, nil), "/acme/review?project=p1"},
		{"stream merged", event(platev.EventStreamMerged, map[string]string{"stream": "spring", "parent": "main"}), "/acme/content?project=p1"},
		{"version created", event(platev.EventVersionCreated, map[string]string{"label": "v1"}), "/acme/content?project=p1"},
		{"review task", task(bstore.TaskReview, "p1", nil), "/acme/review?project=p1"},
		{"translation task", task(bstore.TaskTranslate, "p1", map[string]string{"locale": "zh-Hant"}), "/acme/content?project=p1&locale=zh-Hant&show=untranslated"},
		{"source proposal task", task(bstore.TaskSourceReview, "p1", map[string]string{"proposal_id": "x"}), "/acme/review?project=p1&kind=source&item=source%3Ax"},
		{"context change task", task(bstore.TaskReviewTerms, "", map[string]string{"changeset_id": "cs1"}), "/acme/review?item=change%3Acs1"},
		{"workspace task", task(bstore.TaskReview, "", nil), "/acme/review"},
		{"deadline", func() {
			d.DispatchDeadlineApproaching(t.Context(), &bstore.Task{
				ID: "t1", WorkspaceID: "w1", ProjectID: "p1", Type: bstore.TaskTranslate, AssigneeID: "user-1", Title: "Pricing page", DueAt: &due,
			})
		}, "/acme/content?project=p1"},
		{"milestone", func() {
			d.DispatchToProject(t.Context(), "p1", "", bstore.Notification{Type: bstore.NotificationProgressMilestone, Title: "French reached 50%", ProjectID: "p1"})
		}, "/acme/content?project=p1"},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.send()
			require.Equal(t, i+1, told.Count())
			n := &told.All()[i]
			assert.Equal(t, tt.want, n.LinkURL)
			links, _ := mailedLinks(t, n)
			assert.Equal(t, []string{linkOrigin + tt.want, linkOrigin + tt.want, switchLink}, links, "the button, the fallback link and the switch")
		})
	}
}

// A link to another site is mailed as it is. A notification with no address to
// open is mailed without a button.
func TestMailedNotificationWithoutAPath(t *testing.T) {
	pull := "https://github.com/acme/web/pull/7"
	links, _ := mailedLinks(t, &bstore.Notification{Title: "Label refused", Body: "Why.", LinkURL: pull})
	assert.Equal(t, []string{pull, pull, switchLink}, links)

	links, msg := mailedLinks(t, &bstore.Notification{Title: "Something happened", Body: "This is what."})
	assert.Equal(t, []string{switchLink}, links)
	assert.Contains(t, msg.Subject, "Something happened")
	assert.Contains(t, msg.Body, "This is what.")
	assert.NotContains(t, msg.Body, "Button not working?")
}

// Every email holds the link that turns it off, so a server that does not know
// its own address sends none.
func TestNoEmailWithoutTheServersAddress(t *testing.T) {
	m, sender := newTestMailer(t)
	users := newMockAuthStore()
	users.users["user-1"] = &platauth.User{ID: "user-1", Email: "ada@example.test"}
	a := NewMailerAdapter(m, users, "")

	require.ErrorIs(t, a.SendImmediate(t.Context(), "user-1", "acme", &bstore.Notification{Title: "Quality gate failed"}), errNoAppOrigin)
	require.ErrorIs(t, a.SendTaskAssigned(t.Context(), "user-1", urgentTask(), "acme"), errNoAppOrigin)
	assert.Zero(t, sender.count())
}

// The checker forgets what it has told when the server restarts, and every
// instance runs one. A deadline is told once all the same, and a new due date
// is a new deadline.
func TestDeadlineIsToldOnce(t *testing.T) {
	d, told := linkedDispatcher(t)
	due := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	task := &bstore.Task{ID: "t1", WorkspaceID: "w1", ProjectID: "p1", AssigneeID: "user-1", Title: "Pricing page", DueAt: &due}

	d.DispatchDeadlineApproaching(t.Context(), task)
	d.DispatchDeadlineApproaching(t.Context(), task)
	assert.Equal(t, 1, told.Count())

	later := due.Add(24 * time.Hour)
	task.DueAt = &later
	d.DispatchDeadlineApproaching(t.Context(), task)
	assert.Equal(t, 2, told.Count())
}

func TestDeadlineText(t *testing.T) {
	due := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	task := &bstore.Task{Title: "Pricing page", DueAt: &due}

	title, body := deadlineText(task, due.Add(-time.Hour))
	assert.Equal(t, "Due soon: Pricing page", title)
	assert.Equal(t, "This task is due on 24 December at 15:00 UTC.", body)

	title, body = deadlineText(task, due.Add(time.Hour))
	assert.Equal(t, "Overdue: Pricing page", title)
	assert.Equal(t, "This task was due on 24 December at 15:00 UTC.", body)
}

func TestQualityGateFailText(t *testing.T) {
	tests := []struct{ gate, actual, required, notChecked, title, body string }{
		{"translated", "3", "5", "", "Quality gate failed: translated (French)", "3 of 5 blocks are translated into French."},
		{"checks", "1", "", "", "Quality gate failed: checks (French)", "1 block in French fails the checks."},
		{"checks", "2", "", "", "Quality gate failed: checks (French)", "2 blocks in French fail the checks."},
		{"rejected", "1", "", "", "Quality gate failed: rejected (French)", "1 block in French was rejected and has no new translation yet."},
		{"stale", "2", "", "", "Quality gate failed: stale (French)", "2 blocks in French hold a decision on source that has changed."},
		{"checks", "4", "", "true", "Quality gate failed: checks (French)", "4 blocks in French have no checks result."},
	}
	for _, tt := range tests {
		title, body := qualityGateFailText(map[string]string{
			"gate_name": tt.gate, "locale": "fr", "actual": tt.actual, "required": tt.required, "not_checked": tt.notChecked,
		})
		assert.Equal(t, tt.title, title)
		assert.Equal(t, tt.body, body)
	}
	title, body := qualityGateFailText(map[string]string{"gate_name": "checks", "locale": "qps", "actual": "2"})
	assert.Equal(t, "Quality gate failed: checks (Test language)", title)
	assert.Equal(t, "2 blocks in a test language fail the checks.", body)
}
