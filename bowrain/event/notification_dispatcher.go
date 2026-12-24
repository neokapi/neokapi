package event

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/bowrain/applink"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
)

// NotificationTarget resolves which user IDs should be notified for a project event.
// This is provided by the server, typically using workspace membership data.
type NotificationTarget func(ctx context.Context, projectID string, excludeActorID string) ([]string, error)

// NotificationSender sends real-time notifications to connected clients.
type NotificationSender interface {
	NotifyUser(userID string, notification *bstore.Notification)
}

// DigestEmailer sends email notifications.
type DigestEmailer interface {
	SendImmediate(ctx context.Context, userID string, notification *bstore.Notification) error
}

// TaskAssignmentEmailer sends the dedicated task-assignment email.
//
// Separate from DigestEmailer because it is a different message, not a
// different priority of the same one: SendImmediate renders the generic
// notification template from a title and a body, while an assignment has a task
// behind it, a description, an assigner, a queue to open. The dispatcher
// decides whether to send; the implementation resolves the recipient, the
// workspace, and the link.
type TaskAssignmentEmailer interface {
	SendTaskAssigned(ctx context.Context, userID string, task *bstore.Task, workspaceSlug string) error
}

// WorkspaceSlugResolver maps a workspace id to its slug.
//
// The two are not interchangeable: tasks are keyed
// by workspace id, notification preferences by slug (that is what the
// preferences API writes). A preference check that passed a task's WorkspaceID
// straight through would match no stored row and silently read as "default".
type WorkspaceSlugResolver func(ctx context.Context, workspaceID string) (string, error)

// ProjectRef is what a notification says about the project it concerns: the
// name a person knows it by, and the workspace its pages are under.
type ProjectRef struct {
	Name          string
	WorkspaceSlug string
}

// ProjectResolver reads the project an event names. Few events carry the
// workspace slug, and a link and a preference both need it.
type ProjectResolver func(ctx context.Context, projectID string) (ProjectRef, error)

// NotificationDispatcher bridges events to user-targeted notifications
// with preference-aware routing.
type NotificationDispatcher struct {
	bus         platev.EventBus
	store       *bstore.NotificationStore
	prefStore   *bstore.PreferenceStore
	digestStore *bstore.DigestStore
	sender      NotificationSender
	targetFn    NotificationTarget
	mailer      DigestEmailer
	taskMailer  TaskAssignmentEmailer
	slugFn      WorkspaceSlugResolver
	projectFn   ProjectResolver
	sub         *platev.Subscription
}

// NewNotificationDispatcher creates a dispatcher that listens to events and creates notifications.
func NewNotificationDispatcher(
	bus platev.EventBus,
	store *bstore.NotificationStore,
	prefStore *bstore.PreferenceStore,
	sender NotificationSender,
	targetFn NotificationTarget,
) *NotificationDispatcher {
	d := &NotificationDispatcher{
		bus:       bus,
		store:     store,
		prefStore: prefStore,
		sender:    sender,
		targetFn:  targetFn,
	}
	d.sub = bus.SubscribeGroup("notifications", d.handleEvent)
	return d
}

// Close unsubscribes from the event bus.
func (d *NotificationDispatcher) Close() {
	if d.sub != nil {
		d.bus.Unsubscribe(d.sub)
	}
}

// SetMailer sets the mailer for immediate email delivery of high-priority
// notifications. A mailer that can also send the dedicated task-assignment
// template is picked up here, so the two travel together and a test that
// supplies a bare DigestEmailer keeps working.
func (d *NotificationDispatcher) SetMailer(m DigestEmailer) {
	d.mailer = m
	if tm, ok := m.(TaskAssignmentEmailer); ok {
		d.taskMailer = tm
	}
}

// SetWorkspaceSlugResolver wires the id→slug lookup a task's notification needs
// to link the task, and the task-assignment email needs to read a preference.
// Without it, assignment email is off: mailing on a preference that could not
// be read would take the choice away from the person it belongs to.
func (d *NotificationDispatcher) SetWorkspaceSlugResolver(fn WorkspaceSlugResolver) {
	d.slugFn = fn
}

// SetProjectResolver wires the project lookup. Without it a project's
// notifications name no project, and link only when the event carries the
// workspace slug.
func (d *NotificationDispatcher) SetProjectResolver(fn ProjectResolver) {
	d.projectFn = fn
}

// projectOf reads the project a notification concerns. A read that fails is
// logged and leaves the notification without a name and a link: it is still
// worth sending.
func (d *NotificationDispatcher) projectOf(ctx context.Context, projectID, slug string) ProjectRef {
	ref := ProjectRef{WorkspaceSlug: slug}
	if d.projectFn == nil || projectID == "" {
		return ref
	}
	p, err := d.projectFn(ctx, projectID)
	if err != nil {
		slog.WarnContext(ctx, "notification dispatcher cannot read the project; the notification does not name it",
			"project", projectID, "error", err)
		return ref
	}
	if p.WorkspaceSlug == "" {
		p.WorkspaceSlug = slug
	}
	return p
}

// taskLink is where the task's work is done, or "" when its workspace cannot
// be read.
func (d *NotificationDispatcher) taskLink(ctx context.Context, task *bstore.Task) string {
	if d.slugFn == nil {
		return ""
	}
	slug, err := d.slugFn(ctx, task.WorkspaceID)
	if err != nil {
		slog.WarnContext(ctx, "notification dispatcher cannot read the task's workspace; the notification has no link",
			"task", task.ID, "workspace_id", task.WorkspaceID, "error", err)
		return ""
	}
	return TaskLink(slug, task)
}

// TaskLink is the page a task's work is done on, in the workspace with the
// slug.
func TaskLink(slug string, task *bstore.Task) string {
	switch {
	case task.Data["changeset_id"] != "":
		return applink.ChangeSet(slug, task.Data["changeset_id"])
	case task.ProjectID == "":
		return applink.Tasks(slug)
	case task.Data["proposal_id"] != "":
		return applink.SourceProposals(slug, task.ProjectID, task.Stream)
	case task.Type == bstore.TaskReview, task.Type == bstore.TaskReviewTerms, task.Type == bstore.TaskSourceReview:
		return applink.Review(slug, task.ProjectID, task.Stream)
	default:
		return applink.Languages(slug, task.ProjectID, task.Stream)
	}
}

// SetDigestStore sets the digest store for quiet hours lookups.
func (d *NotificationDispatcher) SetDigestStore(ds *bstore.DigestStore) {
	d.digestStore = ds
}

// isQuietHours checks whether the given user is currently in their quiet hours.
func (d *NotificationDispatcher) isQuietHours(ctx context.Context, userID, workspaceSlug string) bool {
	if d.digestStore == nil || workspaceSlug == "" {
		return false
	}
	ds, err := d.digestStore.GetSettings(ctx, userID, workspaceSlug)
	if err != nil {
		return false
	}
	return d.digestStore.IsInQuietHours(ds, time.Now().UTC())
}

// handleEvent turns one event into a notification per target user, and reports
// whether the inbox rows landed.
//
// Every delivery is keyed on the event, so the redelivery this error return
// enables, and the ones a deploy rollover produces anyway, writes one inbox
// row per user and sends one email. A row that was already there suppresses
// both the push and the mail: the person has been told, and being told twice
// about one thing is how an inbox stops being read.
func (d *NotificationDispatcher) handleEvent(ev platev.Event) error {
	// Auto-mute resolved issues.
	d.handleAutoMute(ev)

	n := d.mapEventToNotification(ev)
	if n == nil {
		return nil
	}
	n.SourceEventID = ev.ID

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	project := d.projectOf(ctx, ev.ProjectID, ev.Data["workspace_slug"])
	n.LinkURL = eventLink(ev, project.WorkspaceSlug)
	if project.Name != "" {
		n.Body = project.Name + ": " + n.Body
	}

	// Determine who to notify.
	var userIDs []string
	if d.targetFn != nil && ev.ProjectID != "" {
		var err error
		userIDs, err = d.targetFn(ctx, ev.ProjectID, ev.Actor)
		if err != nil {
			slog.Warn("notification dispatcher failed to resolve targets for project", "id", ev.ProjectID, "error", err)
			return err
		}
	}

	// Create a notification for each target user.
	var failed error
	for _, userID := range userIDs {
		notification := *n
		notification.UserID = userID

		// Check preferences if preference store is available.
		if d.prefStore != nil && notification.Category != "" {
			pref, err := d.prefStore.Get(ctx, userID, project.WorkspaceSlug, bstore.NotificationCategory(notification.Category))
			if err == nil && !pref.Web {
				continue // User opted out of web notifications for this category.
			}
		}

		created, err := d.store.Create(ctx, &notification)
		if err != nil {
			slog.Warn("notification dispatcher failed to persist notification for user", "id", userID, "error", err)
			failed = err
			continue
		}
		if !created {
			continue // This user has already been told about this event.
		}

		// During quiet hours, suppress push and email for non-urgent notifications.
		// High-priority notifications always deliver immediately.
		quiet := notification.Priority != "high" && d.isQuietHours(ctx, userID, project.WorkspaceSlug)

		// Send real-time via WebSocket.
		if d.sender != nil && !quiet {
			d.sender.NotifyUser(userID, &notification)
		}

		// Send immediate email for high-priority notifications.
		if d.mailer != nil && notification.Priority == "high" {
			if err := d.mailer.SendImmediate(ctx, userID, &notification); err != nil {
				slog.Warn("failed to send immediate email for user", "id", userID, "error", err)
			}
		}
	}
	return failed
}

func (d *NotificationDispatcher) mapEventToNotification(ev platev.Event) *bstore.Notification {
	// An overlay notifies no one: it is shown where it came
	// from only (#4487).
	if ev.OnOverlay() {
		return nil
	}
	n := &bstore.Notification{
		ProjectID: ev.ProjectID,
		ActorID:   ev.Actor,
		ActorName: ev.Data["actor_name"],
		Priority:  "normal",
	}

	switch ev.Type {
	// flow.failed is deliberately absent. It has a dedicated consumer,
	// server.subscribeJobFailures, because the recipients are not the ones this
	// function's caller resolves: it takes every member of ev.ProjectID, and a
	// failed job goes to the person who asked for the work, falling back to the
	// workspace's owners. Handling it here as well would summon the whole
	// project alongside them, twice.
	case platev.EventQualityGateFail:
		n.Type = bstore.NotificationGateFailed
		n.Title, n.Body = qualityGateFailText(ev.Data)
		n.Category = string(bstore.CategoryQuality)
		n.Priority = "high"
		n.GroupKey = platev.QualityGateGroupKey(ev)

	case platev.EventVoiceDrift:
		n.Type = bstore.NotificationVoiceDrift
		n.Title, n.Body = voiceDriftText(ev.Data)
		n.Category = string(bstore.CategoryQuality)

	case platev.EventExtractionCompleted:
		n.Type = bstore.NotificationExtractionDone
		n.Title = "Extraction completed"
		n.Body = "Names and terms were read from the content."
		n.Category = string(bstore.CategoryAutomation)

	case platev.EventStreamMerged:
		n.Type = bstore.NotificationStreamMerged
		n.Title = "Stream merged"
		n.Body = streamMergedText(ev.Data)
		n.Category = string(bstore.CategoryProject)

	case platev.EventPushCompleted:
		n.Type = bstore.NotificationContentAvailable
		n.Title = "New content"
		n.Body = "New content was pushed and is ready to translate."
		n.Category = string(bstore.CategoryTask)

	case platev.EventPushAutomationsCompleted:
		n.Type = bstore.NotificationContentReadyForWork
		n.Title = "Ready for review"
		n.Body = "The automatic drafts are done and the content is ready for review."
		n.Category = string(bstore.CategoryTask)

	case platev.EventVersionCreated:
		n.Type = bstore.NotificationVersionReady
		n.Title = "New version created"
		n.Body = "Version " + ev.Data["label"] + " was created."
		n.Category = string(bstore.CategoryProject)

	default:
		return nil
	}

	return n
}

// eventLink is the page that shows what an event is about, in the workspace
// with the slug.
func eventLink(ev platev.Event, slug string) string {
	stream := ev.Data["stream"]
	switch ev.Type {
	case platev.EventQualityGateFail:
		return applink.Languages(slug, ev.ProjectID, stream)
	case platev.EventVoiceDrift:
		return applink.Voice(slug)
	case platev.EventPushAutomationsCompleted:
		return applink.Review(slug, ev.ProjectID, stream)
	case platev.EventStreamMerged:
		// The merged content is on the parent.
		return applink.Project(slug, ev.ProjectID, ev.Data["parent"])
	default:
		return applink.Project(slug, ev.ProjectID, stream)
	}
}

// voiceDriftText is the title and body of a voice drift notification: the
// recent average score, and the average it fell from when the event carries
// both.
func voiceDriftText(data map[string]string) (title, body string) {
	title = "Voice scores dropped"
	if data["recent_avg"] == "" || data["baseline_avg"] == "" {
		return title, "Recent content follows the voice less closely than before."
	}
	return title, "The recent average is " + data["recent_avg"] + ", down from " + data["baseline_avg"] + "."
}

// streamMergedText names the stream that was merged, and into which.
func streamMergedText(data map[string]string) string {
	if data["parent"] == "" {
		return "The stream " + data["stream"] + " was merged."
	}
	return "The stream " + data["stream"] + " was merged into " + data["parent"] + "."
}

// handleAutoMute automatically marks related notifications as read when issues are resolved.
func (d *NotificationDispatcher) handleAutoMute(ev platev.Event) {
	if d.store == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	switch ev.Type {
	case platev.EventQualityGatePass:
		// A passing gate marks read the failure notifications for the same gate,
		// language, stream and project.
		if groupKey := platev.QualityGateGroupKey(ev); groupKey != "" {
			if err := d.store.MarkReadByGroupKey(ctx, groupKey); err != nil {
				slog.Warn("auto-mute failed for group key", "id", groupKey, "error", err)
			}
		}
	}
}

// DispatchMention creates and sends a mention notification.
func (d *NotificationDispatcher) DispatchMention(ctx context.Context, mentionedUserID, actorID, actorName, body, projectID, linkURL string) {
	if d.store == nil || mentionedUserID == "" || mentionedUserID == actorID {
		return
	}

	n := &bstore.Notification{
		UserID:    mentionedUserID,
		Type:      bstore.NotificationMention,
		Title:     actorName + " mentioned you",
		Body:      body,
		ProjectID: projectID,
		LinkURL:   linkURL,
		Category:  string(bstore.CategoryMention),
		ActorID:   actorID,
		ActorName: actorName,
		Priority:  "normal",
	}

	if _, err := d.store.Create(ctx, n); err != nil {
		slog.Warn("failed to create mention notification for user", "id", mentionedUserID, "error", err)
		return
	}

	if d.sender != nil {
		d.sender.NotifyUser(mentionedUserID, n)
	}
}

// DispatchDeadlineApproaching creates notifications for tasks approaching their deadline.
func (d *NotificationDispatcher) DispatchDeadlineApproaching(ctx context.Context, task *bstore.Task) {
	if d.store == nil || task.AssigneeID == "" {
		return
	}

	title, body := deadlineText(task, time.Now())
	n := &bstore.Notification{
		UserID:    task.AssigneeID,
		Type:      bstore.NotificationDeadlineApproaching,
		Title:     title,
		Body:      body,
		ProjectID: task.ProjectID,
		LinkURL:   d.taskLink(ctx, task),
		Category:  string(bstore.CategoryTask),
		TaskID:    task.ID,
		ActorID:   "system",
		Priority:  "high",
		// One deadline is told once. The checker's own memory of what it has
		// told is lost with the process and is not shared between instances.
		SourceEventID: deadlineKey(task),
	}

	created, err := d.store.Create(ctx, n)
	if err != nil {
		slog.Warn("failed to create deadline notification for user", "id", task.AssigneeID, "error", err)
		return
	}
	if !created {
		return
	}

	if d.sender != nil {
		d.sender.NotifyUser(task.AssigneeID, n)
	}

	// Deadline notifications are always high-priority, send immediate email.
	if d.mailer != nil {
		if err := d.mailer.SendImmediate(ctx, task.AssigneeID, n); err != nil {
			slog.Warn("failed to send deadline email for user", "id", task.AssigneeID, "error", err)
		}
	}
}

// deadlineKey names one deadline of one task. A task given a new due date has a
// new deadline to tell.
func deadlineKey(task *bstore.Task) string {
	key := "deadline:" + task.ID
	if task.DueAt != nil {
		key += ":" + strconv.FormatInt(task.DueAt.Unix(), 10)
	}
	return key
}

// deadlineText is the title and body of a deadline notification: the task, and
// when it is or was due.
func deadlineText(task *bstore.Task, now time.Time) (title, body string) {
	if task.DueAt == nil {
		return "Due soon: " + task.Title, "This task is due soon."
	}
	at := task.DueAt.UTC().Format("2 January at 15:04 UTC")
	if task.DueAt.Before(now) {
		return "Overdue: " + task.Title, "This task was due on " + at + "."
	}
	return "Due soon: " + task.Title, "This task is due on " + at + "."
}

// DispatchTaskNotification creates and sends a notification for a task event.
func (d *NotificationDispatcher) DispatchTaskNotification(ctx context.Context, task *bstore.Task, notifType bstore.NotificationType, title, body string) {
	if d.store == nil || task.AssigneeID == "" {
		return
	}

	n := &bstore.Notification{
		UserID:    task.AssigneeID,
		Type:      notifType,
		Title:     title,
		Body:      body,
		ProjectID: task.ProjectID,
		LinkURL:   d.taskLink(ctx, task),
		Category:  string(bstore.CategoryTask),
		TaskID:    task.ID,
		ActorID:   task.CreatedBy,
		Priority:  string(task.Priority),
	}

	if _, err := d.store.Create(ctx, n); err != nil {
		slog.Warn("failed to create task notification for user", "id", task.AssigneeID, "error", err)
		return
	}

	if d.sender != nil {
		d.sender.NotifyUser(task.AssigneeID, n)
	}

	d.mailTaskAssignment(ctx, task)
}

// mailTaskAssignment sends the assignment email, but only for a task marked
// high or urgent.
//
// Routine assignments stay in-app and on the badge. A queue that mails on every
// item teaches its readers to ignore it, and then the urgent one arrives looking
// like all the others. Mail is for the ones that cannot wait for someone to
// open the queue.
func (d *NotificationDispatcher) mailTaskAssignment(ctx context.Context, task *bstore.Task) {
	if d.taskMailer == nil || task == nil || task.AssigneeID == "" {
		return
	}
	if !taskWarrantsEmail(task) {
		return
	}
	if d.slugFn == nil {
		return
	}
	slug, err := d.slugFn(ctx, task.WorkspaceID)
	if err != nil || slug == "" {
		slog.Warn("task assignment email skipped: cannot resolve the workspace slug",
			"task", task.ID, "workspace_id", task.WorkspaceID, "error", err)
		return
	}
	if d.prefStore != nil {
		pref, err := d.prefStore.Get(ctx, task.AssigneeID, slug, bstore.CategoryTask)
		if err == nil && pref != nil && !pref.Email {
			return
		}
	}
	if err := d.taskMailer.SendTaskAssigned(ctx, task.AssigneeID, task, slug); err != nil {
		slog.Warn("task assignment email failed", "task", task.ID, "user_id", task.AssigneeID, "error", err)
	}
}

// taskWarrantsEmail decides whether one task assignment is worth a mail.
//
// High and urgent qualify. A change-set review task never does, whatever its
// priority: the change-set summons already sends that reviewer the dedicated
// review-request email, which says more about the change than a generic
// assignment can, and two messages about one change-set is one too many. The
// guard reads the change-set id the summons writes onto the task rather than the
// task's type, so a terms-review task opened by any other route still mails.
func taskWarrantsEmail(task *bstore.Task) bool {
	if task.Data["changeset_id"] != "" {
		return false
	}
	switch task.Priority {
	case bstore.TaskPriorityHigh, bstore.TaskPriorityUrgent:
		return true
	default:
		return false
	}
}

// DispatchToProject creates notifications for all target users of a project.
// This is the public API for components (like ProgressTracker) that need to
// send project-scoped notifications without accessing dispatcher internals.
// A prototype with no link opens the project.
func (d *NotificationDispatcher) DispatchToProject(ctx context.Context, projectID, excludeActorID string, prototype bstore.Notification) {
	if d.store == nil {
		return
	}

	var userIDs []string
	if d.targetFn != nil && projectID != "" {
		var err error
		userIDs, err = d.targetFn(ctx, projectID, excludeActorID)
		if err != nil {
			slog.Warn("failed to resolve targets for project", "id", projectID, "error", err)
			return
		}
	}

	if prototype.LinkURL == "" {
		prototype.LinkURL = applink.Project(d.projectOf(ctx, projectID, "").WorkspaceSlug, projectID, "")
	}
	d.DispatchToUsers(ctx, userIDs, prototype)
}

// DispatchToUsers creates and pushes one copy of a prototype notification per
// named user. A prototype with SourceEventID set reaches each user once: a user
// who already holds it is neither written to nor pushed. It is the project-free half of DispatchToProject: a workspace-scoped
// summons (a governed change-set waiting on its reviewers) has an explicit
// recipient list and no project to resolve members from, so it names the users
// directly rather than going through the project target function.
func (d *NotificationDispatcher) DispatchToUsers(ctx context.Context, userIDs []string, prototype bstore.Notification) {
	if d.store == nil {
		return
	}
	for _, userID := range userIDs {
		if userID == "" {
			continue
		}
		n := prototype
		n.UserID = userID
		created, err := d.store.Create(ctx, &n)
		if err != nil {
			slog.Warn("failed to create notification for user", "id", userID, "error", err)
			continue
		}
		if !created {
			continue // a prototype with SourceEventID that this user already holds
		}
		if d.sender != nil {
			d.sender.NotifyUser(userID, &n)
		}
	}
}

// DispatchOnce stores one notification and pushes it live, and reports whether
// the store took it as new. With SourceEventID set, the store refuses a second
// copy for the same user, so a caller that pushes, mails or counts only on
// created=true does each of those once across redeliveries and instances.
func (d *NotificationDispatcher) DispatchOnce(ctx context.Context, n bstore.Notification) (created bool, err error) {
	if d.store == nil || n.UserID == "" {
		return false, nil
	}
	created, err = d.store.Create(ctx, &n)
	if err != nil || !created {
		return false, err
	}
	if d.sender != nil {
		d.sender.NotifyUser(n.UserID, &n)
	}
	return true, nil
}

// qualityGateFailText is the title and body of a quality gate failure
// notification: which gate a language no longer meets, and by how much. An
// event that names no gate reads as a failure of an unnamed gate.
func qualityGateFailText(data map[string]string) (title, body string) {
	gate := data["gate_name"]
	if gate == "" || data["locale"] == "" {
		return "Quality gate failed", "A quality gate check failed."
	}
	language := LanguageName(data["locale"])
	title = "Quality gate failed: " + gate + " (" + language + ")"
	actual, required := data["actual"], data["required"]
	// blocks counts the blocks the gate found, with the verb that agrees.
	blocks := func(one, many string) string {
		if actual == "1" {
			return "1 block in " + language + " " + one
		}
		return actual + " blocks in " + language + " " + many
	}
	switch {
	case data["not_checked"] == "true" && gate == "translated":
		body = language + " has no content to ship."
	case data["not_checked"] == "true":
		body = blocks("has", "have") + " no " + gate + " result."
	case gate == "translated":
		body = actual + " of " + required + " blocks are translated into " + language + "."
	case gate == "checks":
		body = blocks("fails", "fail") + " the checks."
	case gate == "stale":
		body = blocks("holds", "hold") + " a decision on source that has changed."
	case gate == "rejected":
		body = blocks("was rejected and waits", "were rejected and wait") + " for a new draft."
	default:
		body = language + " does not meet the " + gate + " gate."
	}
	return title, body
}

// LanguageName is the name a notification calls a locale by, such as "French"
// for fr.
func LanguageName(id string) string { return locale.DisplayName(model.LocaleID(id)) }
