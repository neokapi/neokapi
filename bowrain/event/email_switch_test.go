package event

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/notified"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// workspaceMailer records which person was emailed for which workspace.
type workspaceMailer struct {
	mu   sync.Mutex
	sent []string
}

func (m *workspaceMailer) record(userID, slug string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, userID+" in "+slug)
	return nil
}

func (m *workspaceMailer) SendImmediate(_ context.Context, userID, slug string, _ *bstore.Notification) error {
	return m.record(userID, slug)
}

func (m *workspaceMailer) SendTaskAssigned(_ context.Context, userID string, _ *bstore.Task, slug string) error {
	return m.record(userID, slug)
}

// Each email the dispatcher sends goes by the switch of its category in the
// workspace it is about. Switched off, the notification still reaches the app.
// server.TestJobFailureEmailHonoursThePreference and
// server.TestReviewRequestMailRespectsPreference cover the other two senders.
func TestEmailsObeyTheirSwitch(t *testing.T) {
	due := time.Now().Add(3 * time.Hour)
	emails := map[string]struct {
		category bstore.NotificationCategory
		send     func(d *NotificationDispatcher, workspace string)
	}{
		"a quality gate that fails": {bstore.CategoryQuality, func(d *NotificationDispatcher, ws string) {
			_ = d.handleEvent(platev.Event{ID: "gate-" + ws, Type: platev.EventQualityGateFail, ProjectID: "p1", Data: map[string]string{"workspace_id": "id-" + ws, "workspace_slug": ws}})
		}},
		"a task near its deadline": {bstore.CategoryTask, func(d *NotificationDispatcher, ws string) {
			d.DispatchDeadlineApproaching(t.Context(), &bstore.Task{ID: "due-" + ws, WorkspaceID: "id-" + ws, AssigneeID: "ada", Title: "Pricing page", DueAt: &due})
		}},
		"an urgent task": {bstore.CategoryTask, func(d *NotificationDispatcher, ws string) {
			d.DispatchTaskNotification(t.Context(), &bstore.Task{ID: "new-" + ws, WorkspaceID: "id-" + ws, AssigneeID: "ada", Priority: bstore.TaskPriorityUrgent},
				bstore.NotificationTaskAssigned, "Pricing page", "")
		}},
	}
	for name, email := range emails {
		t.Run(name, func(t *testing.T) {
			db := pgtest.NewTestDB(t)
			_, err := bstore.NewPostgresStoreFromDB(db)
			require.NoError(t, err)
			told, prefs := notified.In(t, db.DB), bstore.NewPreferenceStore(db.DB)
			bus := NewChannelEventBus()
			t.Cleanup(bus.Close)
			d := NewNotificationDispatcher(bus, bstore.NewNotificationStore(db.DB), prefs,
				func(context.Context, string, string) ([]string, error) { return []string{"ada"}, nil })
			t.Cleanup(d.Close)
			d.SetWorkspaceSlugResolver(func(_ context.Context, id string) (string, error) { return strings.TrimPrefix(id, "id-"), nil })
			for _, ws := range []string{"fernwell", "acme", "globex"} {
				storekeytest.Workspace(t, db, "id-"+ws, ws)
			}
			mails := &workspaceMailer{}
			d.SetMailer(mails)

			email.send(d, "fernwell")
			assert.Equal(t, []string{"ada in fernwell"}, mails.sent, "on until the person turns it off")

			for _, c := range []bstore.NotificationCategory{bstore.CategoryQuality, bstore.CategoryTask, bstore.CategoryAutomation} {
				require.NoError(t, prefs.Upsert(t.Context(), &bstore.NotificationPreference{
					UserID: "ada", WorkspaceID: "id-acme", Category: c, Web: true, Email: c != email.category,
				}))
			}
			email.send(d, "acme")
			assert.Equal(t, []string{"ada in fernwell"}, mails.sent, "off in this workspace")
			assert.Equal(t, 2, told.Count(), "the notification is in the app all the same")

			email.send(d, "globex")
			assert.Equal(t, []string{"ada in fernwell", "ada in globex"}, mails.sent, "the switch of one workspace changes no other")
		})
	}
}

// A preference that cannot be read may be a no, so the email is not sent.
func TestNoEmailWhenTheSwitchCannotBeRead(t *testing.T) {
	db := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	mails := &workspaceMailer{}
	d := &NotificationDispatcher{prefStore: bstore.NewPreferenceStore(db.DB), mailer: mails}
	n := &bstore.Notification{UserID: "ada", Category: string(bstore.CategoryQuality)}

	d.mailImmediate(t.Context(), "", "", n)
	assert.Empty(t, mails.sent, "a workspace that is not known")

	_, err = db.DB.ExecContext(t.Context(), `DROP TABLE notification_preferences`)
	require.NoError(t, err)
	d.mailImmediate(t.Context(), "id-acme", "acme", n)
	assert.Empty(t, mails.sent, "a store that does not answer")
}

// A category with no switch sends no email, so nobody gets one they cannot
// turn off.
func TestNoEmailWithoutASwitch(t *testing.T) {
	mails := &workspaceMailer{}
	d := &NotificationDispatcher{mailer: mails}
	for _, c := range []bstore.NotificationCategory{
		bstore.CategoryReview, bstore.CategoryMention, bstore.CategoryProject, bstore.CategorySystem,
	} {
		d.mailImmediate(t.Context(), "id-acme", "acme", &bstore.Notification{UserID: "ada", Category: string(c)})
	}
	assert.Empty(t, mails.sent)
}
