package event

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/applink"
	"github.com/neokapi/neokapi/bowrain/mailer"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// DigestRecipient is who a digest goes to, and the workspace it is from.
type DigestRecipient struct {
	Email         string
	WorkspaceSlug string // the workspace's address now
	WorkspaceName string
	// MayRead answers whether the person may read now what a notification is
	// about. It was written for somebody who could then, and its title, its text
	// and its link can name the content. An error is a read that failed: the
	// digest waits for the worker's next look.
	MayRead func(ctx context.Context, n *bstore.Notification) (bool, error)
}

// DigestRecipientResolver reads who gets the digest of the workspace with the
// id. It answers nil for a person who is not in the workspace.
type DigestRecipientResolver func(ctx context.Context, userID, workspaceID string) (*DigestRecipient, error)

// DigestWorker periodically assembles and sends notification digest emails.
type DigestWorker struct {
	notifStore  *bstore.NotificationStore
	digestStore *bstore.DigestStore
	mailer      *mailer.Mailer
	recipient   DigestRecipientResolver
	appOrigin   string
	frequency   bstore.DigestFrequency
	interval    time.Duration
	stop        chan struct{}
	done        chan struct{}
}

// NewDigestWorker creates a digest worker for the given frequency, which looks
// every interval for the digests that are due. appOrigin is the address of the
// app. The last line of a digest links to the setting that turns it off, so
// without an address the worker sends none.
func NewDigestWorker(
	notifStore *bstore.NotificationStore,
	digestStore *bstore.DigestStore,
	m *mailer.Mailer,
	recipient DigestRecipientResolver,
	appOrigin string,
	frequency bstore.DigestFrequency,
	interval time.Duration,
) *DigestWorker {
	return &DigestWorker{
		notifStore:  notifStore,
		digestStore: digestStore,
		mailer:      m,
		recipient:   recipient,
		appOrigin:   strings.TrimSuffix(appOrigin, "/"),
		frequency:   frequency,
		interval:    interval,
		stop:        make(chan struct{}),
		done:        make(chan struct{}),
	}
}

// Start begins the periodic digest loop. Call Close to stop.
func (w *DigestWorker) Start() {
	go w.loop()
}

// Close stops the digest worker and waits for it to finish.
func (w *DigestWorker) Close() {
	close(w.stop)
	<-w.done
}

func (w *DigestWorker) loop() {
	defer close(w.done)

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-w.stop:
			return
		case <-ticker.C:
			w.tick()
		}
	}
}

func (w *DigestWorker) tick() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	users, err := w.digestStore.ListUsersWithFrequency(ctx, w.frequency)
	if err != nil {
		slog.Warn("digest worker failed to list users", "frequency", w.frequency, "error", err)
		return
	}

	now := time.Now().UTC()
	for _, ds := range users {
		if err := w.sendDigestForUser(ctx, ds, now); err != nil {
			slog.Warn("digest worker failed for user", "frequency", w.frequency, "user_id", ds.UserID, "error", err)
		}
	}
}

// period is the time from one digest to the next.
func (w *DigestWorker) period() time.Duration {
	if w.frequency == bstore.DigestWeekly {
		return 7 * 24 * time.Hour
	}
	return 24 * time.Hour
}

// sendDigestForUser sends the digest of one workspace to one person when it is
// due and there is something unread that no digest held.
func (w *DigestWorker) sendDigestForUser(ctx context.Context, ds bstore.DigestSettings, now time.Time) error {
	if w.digestStore.IsInQuietHours(&ds, now) {
		return nil
	}

	state, err := w.digestStore.GetState(ctx, ds.UserID, ds.WorkspaceID, string(w.frequency))
	if err != nil {
		return fmt.Errorf("get digest state: %w", err)
	}
	since := state.LastSentAt
	if since.IsZero() {
		since = now.Add(-w.period())
	}
	// The worker looks once per interval, so a digest goes out at the look
	// nearest to its time.
	if now.Sub(since) < w.period()-w.interval/2 {
		return nil
	}

	to, err := w.recipient(ctx, ds.UserID, ds.WorkspaceID)
	if err != nil {
		return fmt.Errorf("read who the digest goes to: %w", err)
	}
	if to == nil || to.Email == "" {
		return nil
	}
	notifications, err := w.notifStore.ListUnreadIn(ctx, ds.UserID, ds.WorkspaceID, since)
	if err != nil {
		return fmt.Errorf("list unread: %w", err)
	}
	kept := make([]bstore.Notification, 0, len(notifications))
	for _, n := range notifications {
		may, err := to.MayRead(ctx, &n)
		if err != nil {
			return fmt.Errorf("read what the person may read: %w", err)
		}
		if may {
			kept = append(kept, n)
		}
	}
	notifications = kept
	if len(notifications) == 0 {
		return nil
	}
	if w.appOrigin == "" {
		return errNoAppOrigin
	}

	settings := applink.Absolute(w.appOrigin, applink.EmailSettings(to.WorkspaceSlug))
	subject, body := w.renderDigest(groupByCategory(notifications), to.WorkspaceName, settings)
	if err := w.mailer.SendDigest(ctx, to.Email, subject, body); err != nil {
		return fmt.Errorf("send digest email: %w", err)
	}
	return w.digestStore.UpdateState(ctx, ds.UserID, ds.WorkspaceID, string(w.frequency), now)
}

// categoryGroup holds notifications for a single category.
type categoryGroup struct {
	Category string
	Items    []bstore.Notification
}

func groupByCategory(notifications []bstore.Notification) []categoryGroup {
	var order []string
	groups := make(map[string][]bstore.Notification, 8)
	for _, n := range notifications {
		cat := n.Category
		if cat == "" {
			cat = "general"
		}
		if _, ok := groups[cat]; !ok {
			order = append(order, cat)
		}
		groups[cat] = append(groups[cat], n)
	}

	result := make([]categoryGroup, 0, len(order))
	for _, cat := range order {
		result = append(result, categoryGroup{Category: cat, Items: groups[cat]})
	}
	return result
}

// renderDigest writes the digest's subject and its HTML. A name, a title or a
// text is what a person or a document wrote, so each is escaped and reads as
// typed. The title of a notification opens its link. settingsURL is the page
// that turns the digest off.
func (w *DigestWorker) renderDigest(groups []categoryGroup, workspace, settingsURL string) (subject, body string) {
	var total int
	for _, g := range groups {
		total += len(g.Items)
	}
	updates := fmt.Sprintf("%d updates", total)
	if total == 1 {
		updates = "1 update"
	}
	title := "Daily digest"
	if w.frequency == bstore.DigestWeekly {
		title = "Weekly digest"
	}
	subject = title + " from " + workspace + ": " + updates

	// Build a simple, clean HTML digest.
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html><head><meta charset="UTF-8"></head>`)
	b.WriteString(`<body style="font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;background:#f8fafc;padding:20px;">`)
	b.WriteString(`<div style="max-width:600px;margin:0 auto;background:#fff;border-radius:8px;border:1px solid #e2e8f0;overflow:hidden;">`)

	// Header
	b.WriteString(`<div style="background:#0f172a;color:#fff;padding:24px 32px;">`)
	b.WriteString(fmt.Sprintf(`<h1 style="margin:0;font-size:20px;font-weight:600;">%s from %s</h1>`, title, html.EscapeString(workspace)))
	b.WriteString(fmt.Sprintf(`<p style="margin:4px 0 0;color:#94a3b8;font-size:14px;">%s you have not read</p>`, updates))
	b.WriteString(`</div>`)

	// Body
	b.WriteString(`<div style="padding:24px 32px;">`)

	categoryLabels := map[string]string{
		"task":       "Tasks",
		"review":     "Reviews",
		"quality":    "Quality",
		"automation": "Automation",
		"mention":    "Mentions",
		"project":    "Project",
		"system":     "System",
		"general":    "General",
	}

	for _, g := range groups {
		label := categoryLabels[g.Category]
		if label == "" {
			label = g.Category
		}

		b.WriteString(fmt.Sprintf(`<div style="margin-bottom:20px;">
			<h2 style="font-size:14px;font-weight:600;color:#64748b;text-transform:uppercase;letter-spacing:0.05em;margin:0 0 12px;border-bottom:1px solid #f1f5f9;padding-bottom:8px;">%s (%d)</h2>`, html.EscapeString(label), len(g.Items)))

		for _, n := range g.Items {
			priorityStyle := ""
			if n.Priority == "high" {
				priorityStyle = "border-left:3px solid #ef4444;padding-left:12px;"
			}
			title := html.EscapeString(n.Title)
			if link := applink.Absolute(w.appOrigin, n.LinkURL); link != "" {
				title = fmt.Sprintf(`<a href="%s" style="color:#0f172a;">%s</a>`, html.EscapeString(link), title)
			}
			b.WriteString(fmt.Sprintf(`<div style="margin-bottom:12px;%s">
				<p style="margin:0;font-size:14px;font-weight:500;color:#0f172a;">%s</p>
				<p style="margin:2px 0 0;font-size:13px;color:#64748b;">%s</p>
			</div>`, priorityStyle, title, html.EscapeString(n.Body)))
		}

		b.WriteString(`</div>`)
	}

	b.WriteString(`</div>`)

	// Footer
	b.WriteString(`<div style="padding:16px 32px;background:#f8fafc;border-top:1px solid #e2e8f0;text-align:center;">`)
	b.WriteString(fmt.Sprintf(`<a href="%s" style="font-size:12px;color:#64748b;">Change or turn off this digest</a>`, html.EscapeString(settingsURL)))
	b.WriteString(`</div>`)

	b.WriteString(`</div></body></html>`)

	return subject, b.String()
}
