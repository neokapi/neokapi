package event

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/mailer"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupByCategory(t *testing.T) {
	notifications := []bstore.Notification{
		{ID: "1", Category: "task", Title: "Task assigned"},
		{ID: "2", Category: "quality", Title: "Gate failed"},
		{ID: "3", Category: "task", Title: "Task overdue"},
		{ID: "4", Category: "mention", Title: "You were mentioned"},
	}

	groups := groupByCategory(notifications)

	assert.Len(t, groups, 3)
	assert.Equal(t, "task", groups[0].Category)
	assert.Len(t, groups[0].Items, 2)
	assert.Equal(t, "quality", groups[1].Category)
	assert.Len(t, groups[1].Items, 1)
	assert.Equal(t, "mention", groups[2].Category)
	assert.Len(t, groups[2].Items, 1)
}

func TestRenderDigest(t *testing.T) {
	w := &DigestWorker{frequency: bstore.DigestDaily}

	groups := []categoryGroup{
		{
			Category: "task",
			Items: []bstore.Notification{
				{Title: "Review assigned", Body: "Review 12 blocks in fr-FR", Priority: "normal"},
				{Title: "Task overdue", Body: "Translation task is overdue", Priority: "high"},
			},
		},
		{
			Category: "quality",
			Items: []bstore.Notification{
				{Title: "Quality gate failed", Body: "Terminology check failed", Priority: "high"},
			},
		},
	}

	subject, body := w.renderDigest(groups, "Fernwell", "https://bowrain.test/fernwell/user-settings?show=emails")

	assert.Equal(t, "Daily digest from Fernwell: 3 updates", subject)
	assert.Contains(t, body, `href="https://bowrain.test/fernwell/user-settings?show=emails"`)
	assert.Contains(t, body, "Tasks (2)")
	assert.Contains(t, body, "Quality (1)")
	assert.Contains(t, body, "Review assigned")
	assert.Contains(t, body, "border-left:3px solid #ef4444") // high priority styling
}

// A title and a text can hold what a person typed, so a tag, an ampersand and a
// quote have to read in the email as they were written.
func TestRenderDigestShowsTextAsWritten(t *testing.T) {
	groups := []categoryGroup{{
		Category: `<i>other</i>`,
		Items: []bstore.Notification{{
			Title: `Use <b>Sign in</b> & not "Login"`,
			Body:  `Fernwell's page says <a href="https://example.com">Login</a>`,
		}},
	}}

	for _, frequency := range []bstore.DigestFrequency{bstore.DigestDaily, bstore.DigestWeekly} {
		t.Run(string(frequency), func(t *testing.T) {
			w := &DigestWorker{frequency: frequency}
			subject, body := w.renderDigest(groups, `Fernwell & <b>Co</b>`, "")

			assert.Contains(t, body, `>Use &lt;b&gt;Sign in&lt;/b&gt; &amp; not &#34;Login&#34;</p>`)
			assert.Contains(t, body, `>Fernwell&#39;s page says &lt;a href=&#34;https://example.com&#34;&gt;Login&lt;/a&gt;</p>`)
			assert.Contains(t, body, `>&lt;i&gt;other&lt;/i&gt; (1)</h2>`)
			assert.Contains(t, body, ` digest from Fernwell &amp; &lt;b&gt;Co&lt;/b&gt;</h1>`)
			assert.Contains(t, subject, ` digest from Fernwell & <b>Co</b>: 1 update`)
		})
	}
}

// The title of a notification opens what the notification opens, at the app's
// origin. One that opens nothing is text.
func TestRenderDigestLinksEachNotification(t *testing.T) {
	groups := []categoryGroup{{Category: "mention", Items: []bstore.Notification{
		{Title: "Ada mentioned you", LinkURL: "/acme/p/p1/s/main/at/en.json?block=u-1&edition=nb"},
		{Title: "The label turned nothing on", LinkURL: "https://github.com/acme/web/pull/7"},
		{Title: "Nothing to open"},
	}}}
	w := &DigestWorker{frequency: bstore.DigestDaily, appOrigin: "https://app.example.test"}
	_, body := w.renderDigest(groups, "Acme", "")

	assert.Contains(t, body, `<a href="https://app.example.test/acme/p/p1/s/main/at/en.json?block=u-1&amp;edition=nb" style="color:#0f172a;">Ada mentioned you</a></p>`)
	assert.Contains(t, body, `<a href="https://github.com/acme/web/pull/7" style="color:#0f172a;">The label turned nothing on</a></p>`)
	assert.Contains(t, body, `>Nothing to open</p>`)
}

func TestDigestWorkerStartStop(t *testing.T) {
	w := NewDigestWorker(nil, nil, nil, nil, "", bstore.DigestDaily, time.Hour)
	w.Start()
	// Give it a moment to start the goroutine.
	time.Sleep(10 * time.Millisecond)
	w.Close()
	// Should not hang — the done channel should be closed.
}

func TestGroupByCategoryEmpty(t *testing.T) {
	groups := groupByCategory(nil)
	assert.Empty(t, groups)
}

func TestGroupByCategoryEmptyCategory(t *testing.T) {
	notifications := []bstore.Notification{
		{ID: "1", Category: "", Title: "No category"},
	}

	groups := groupByCategory(notifications)

	assert.Len(t, groups, 1)
	assert.Equal(t, "general", groups[0].Category)
}

func TestRenderWeeklyDigest(t *testing.T) {
	w := &DigestWorker{frequency: bstore.DigestWeekly}

	groups := []categoryGroup{
		{Category: "project", Items: []bstore.Notification{{Title: "Progress milestone", Body: "fr-FR reached 100%"}}},
	}

	subject, body := w.renderDigest(groups, "Fernwell", "https://bowrain.test/fernwell/user-settings?show=emails")

	assert.Equal(t, "Weekly digest from Fernwell: 1 update", subject)
	assert.Contains(t, body, "Weekly digest from Fernwell")
}

// digestMails records the emails of a digest worker.
type digestMails struct{ sent []string }

func (m *digestMails) Send(_ context.Context, to, subject, _ string) error {
	m.sent = append(m.sent, to+": "+subject)
	return nil
}

type digestFixture struct {
	worker  *DigestWorker
	mails   *digestMails
	now     time.Time
	tell    func(title, project, link string, at time.Time)
	choose  func(workspace string, f bstore.DigestFrequency)
	digests func() []string
	// closed is the project Ada may no longer read, and unread the error of the
	// read that says so.
	closed string
	unread error
}

// newDigestFixture is Ada with projects in Fernwell and in Acme, and a worker of
// one frequency. digests runs the worker as at the fixture's now.
func newDigestFixture(t *testing.T, frequency bstore.DigestFrequency, origin string) *digestFixture {
	t.Helper()
	db := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	_, err = db.ExecContext(t.Context(), `INSERT INTO projects (id, name, workspace_id) VALUES ('help', 'Help', 'id-fernwell'), ('shop', 'Shop', 'id-acme')`)
	require.NoError(t, err)
	told, settings := bstore.NewNotificationStore(db.DB), bstore.NewDigestStore(db.DB)
	mails := &digestMails{}
	m, err := mailer.New(mails)
	require.NoError(t, err)
	names := map[string]string{"id-fernwell": "Fernwell", "id-acme": "Acme"}
	for id, name := range names {
		storekeytest.Workspace(t, db, id, strings.ToLower(name))
	}
	f := &digestFixture{mails: mails, now: time.Now().UTC()}
	who := func(_ context.Context, userID, workspaceID string) (*DigestRecipient, error) {
		if userID != "ada" {
			return nil, nil
		}
		return &DigestRecipient{
			Email: "ada@fernwell.test", WorkspaceSlug: strings.ToLower(names[workspaceID]), WorkspaceName: names[workspaceID],
			MayRead: func(_ context.Context, n *bstore.Notification) (bool, error) {
				return n.ProjectID == "" || n.ProjectID != f.closed, f.unread
			},
		}, nil
	}
	f.worker = NewDigestWorker(told, settings, m, who, origin, frequency, time.Hour)
	f.tell = func(title, project, link string, at time.Time) {
		for _, user := range []string{"ada", "nils"} {
			_, err := told.Create(t.Context(), &bstore.Notification{UserID: user, Title: title, ProjectID: project, LinkURL: link, CreatedAt: at})
			require.NoError(t, err)
		}
	}
	f.choose = func(workspace string, frequency bstore.DigestFrequency) {
		for _, user := range []string{"ada", "nils"} {
			require.NoError(t, settings.UpsertSettings(t.Context(), &bstore.DigestSettings{UserID: user, WorkspaceID: "id-" + workspace, Frequency: frequency, Timezone: "UTC"}))
		}
	}
	f.digests = func() []string {
		mails.sent = nil
		users, err := settings.ListUsersWithFrequency(t.Context(), frequency)
		require.NoError(t, err)
		for _, ds := range users {
			switch err := f.worker.sendDigestForUser(t.Context(), ds, f.now); {
			case f.unread != nil && ds.UserID == "ada":
				require.ErrorIs(t, err, f.unread)
			case origin != "":
				require.NoError(t, err)
			}
		}
		return mails.sent
	}
	return f
}

func TestDigestHoldsOneWorkspace(t *testing.T) {
	f := newDigestFixture(t, bstore.DigestDaily, "https://bowrain.test")
	hour := f.now.Add(-time.Hour)
	f.tell("Gate failed", "help", "/fernwell/languages", hour)
	f.tell("A change to approve", "", "/fernwell/review?item=change:1", hour)
	f.tell("Another gate failed", "shop", "/acme/languages", hour)
	f.tell("Like the first", "", "/fernwell-2/review", hour)
	f.tell("From a project that is gone", "gone", "/fernwell/languages", hour)
	assert.Empty(t, f.digests(), "nobody chose a digest")

	f.choose("fernwell", bstore.DigestDaily)
	f.choose("acme", bstore.DigestDaily)
	assert.ElementsMatch(t, []string{
		"ada@fernwell.test: Daily digest from Fernwell: 2 updates",
		"ada@fernwell.test: Daily digest from Acme: 1 update",
	}, f.digests(), "one for each workspace, and none for a person who is in neither")
}

func TestDigestLeavesOutWhatThePersonMayNoLongerRead(t *testing.T) {
	f := newDigestFixture(t, bstore.DigestDaily, "https://bowrain.test")
	f.choose("fernwell", bstore.DigestDaily)
	f.closed = "help"
	f.tell("Dana mentioned you", "help", "/fernwell/p/help/s/main/at/en.json?block=u-1", f.now.Add(-time.Hour))
	assert.Empty(t, f.digests())

	f.tell("A change to approve", "", "/fernwell/review?item=change:1", f.now.Add(-time.Hour))
	f.unread = errors.New("the store does not answer")
	assert.Empty(t, f.digests(), "the digest waits until it is known what Ada may read")
	f.unread = nil
	assert.Equal(t, []string{"ada@fernwell.test: Daily digest from Fernwell: 1 update"}, f.digests())
}

func TestDigestGoesOutOncePerPeriod(t *testing.T) {
	const day = 24 * time.Hour
	for frequency, period := range map[bstore.DigestFrequency]time.Duration{bstore.DigestDaily: day, bstore.DigestWeekly: 7 * day} {
		t.Run(string(frequency), func(t *testing.T) {
			f := newDigestFixture(t, frequency, "https://bowrain.test")
			f.choose("fernwell", frequency)
			start := f.now
			f.tell("Older than one period", "help", "", start.Add(-period-time.Hour))
			f.tell("In the first period", "help", "", start.Add(-period+time.Hour))
			require.Len(t, f.digests(), 1)
			assert.Contains(t, f.mails.sent[0], ": 1 update")

			f.tell("New", "help", "", start.Add(time.Hour))
			f.now = start.Add(period - 2*time.Hour)
			assert.Empty(t, f.digests(), "not due yet")
			f.now = start.Add(period - time.Minute)
			require.Len(t, f.digests(), 1, "due at the look nearest to its time")
			assert.Contains(t, f.mails.sent[0], ": 1 update")

			f.now = start.Add(3 * period)
			assert.Empty(t, f.digests(), "nothing new")
		})
	}
}

// The last line of a digest links to the setting that turns it off, so a server
// that does not know its address sends none.
func TestNoDigestWithoutAnAddress(t *testing.T) {
	f := newDigestFixture(t, bstore.DigestDaily, "")
	f.choose("fernwell", bstore.DigestDaily)
	f.tell("New", "help", "", f.now.Add(-time.Hour))
	assert.Empty(t, f.digests())
	f.worker.appOrigin = "https://bowrain.test"
	assert.Len(t, f.digests(), 1, "what waited goes out once the address is set")
}
