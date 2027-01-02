// Package mailer renders email templates and dispatches transactional
// emails for Bowrain.
//
// Templates are pre-rendered from React Email source (bowrain/emails/) at
// build time (make email-build) and embedded into the binary via embed.FS.
// At send time, Go's text/template fills in the dynamic values.
//
// Localization: templates/*.html is the English (source-locale) set;
// templates/<locale>/*.html holds a localized variant set produced by the
// dogfood l10n pipeline (make l10n: neokapi-i18n extraction over
// bowrain/emails/src, recycling from content memory, per-locale re-render). Subjects
// live in subjects/<locale>.json (subjects/en.json is the source; the
// others are generated the same way). Every Send*/Render* method takes the
// recipient's locale; unknown locales, missing variant sets, and missing
// per-template files all fall back to English. A missing translation must
// never block a send (see CLAUDE.md "Target-language drift must never
// block the build").
//
// Usage:
//
//	sender := mailer.NewSMTPSender(mailer.SMTPConfig{
//	    Host:     "smtp.example.com",
//	    Port:     587,
//	    Username: "user@example.com",
//	    Password: "secret",
//	    UseTLS:   true,
//	})
//	m, err := mailer.New(sender)
//	if err != nil { ... }
//	err = m.SendInvite(ctx, "translator@example.com", "nb", mailer.InviteData{
//	    WorkspaceName: "Acme Inc.",
//	    Role:          "member",
//	    JoinURL:       "https://app.bowrain.cloud/join/abc123",
//	})
package mailer

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html"
	"io/fs"
	"maps"
	"net/url"
	"slices"
	"strings"
	"text/template"
)

//go:embed templates
var templateFS embed.FS

//go:embed subjects/*.json
var subjectFS embed.FS

// EmailSenderI dispatches a single email message. Implementations include
// SMTPSender (go-mail) and ResendSender (Resend REST API).
type EmailSenderI interface {
	Send(ctx context.Context, to, subject, htmlBody string) error
}

// Mailer renders email templates and sends them via a configured sender.
type Mailer struct {
	Sender EmailSenderI
	// templates maps locale → parsed HTML template set. The "en" set is
	// templates/*.html; other locales come from templates/<locale>/.
	templates map[string]*template.Template
	// subjects maps locale → template name → parsed subject template.
	subjects map[string]map[string]*template.Template
}

// sourceLocale is the authoring locale of the templates; every lookup
// falls back to it.
const sourceLocale = "en"

// New creates a Mailer backed by the given sender. It parses all embedded
// HTML template sets (English plus every templates/<locale>/ variant) and
// the per-locale subject catalogs; returns an error only if the embedded
// files are malformed.
func New(sender EmailSenderI) (*Mailer, error) {
	sets := map[string]*template.Template{}
	base, err := template.ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	sets[sourceLocale] = base

	entries, err := templateFS.ReadDir("templates")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		t, err := template.ParseFS(templateFS, "templates/"+e.Name()+"/*.html")
		if err != nil {
			return nil, fmt.Errorf("parse %s templates: %w", e.Name(), err)
		}
		sets[e.Name()] = t
	}

	subjects, err := loadSubjects(subjectFS)
	if err != nil {
		return nil, err
	}

	return &Mailer{Sender: sender, templates: sets, subjects: subjects}, nil
}

// loadSubjects parses every subjects/<locale>.json into per-string
// text/template values (subjects carry Go tokens like {{.WorkspaceName}}).
func loadSubjects(fsys fs.FS) (map[string]map[string]*template.Template, error) {
	out := map[string]map[string]*template.Template{}
	files, err := fs.Glob(fsys, "subjects/*.json")
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		locale := strings.TrimSuffix(strings.TrimPrefix(f, "subjects/"), ".json")
		raw, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, err
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("parse %s: %w", f, err)
		}
		set := map[string]*template.Template{}
		for name, text := range m {
			t, err := template.New(name).Parse(text)
			if err != nil {
				return nil, fmt.Errorf("parse subject %s (%s): %w", name, locale, err)
			}
			set[name] = t
		}
		out[locale] = set
	}
	if out[sourceLocale] == nil {
		return nil, fmt.Errorf("subjects/%s.json missing", sourceLocale)
	}
	return out, nil
}

// Locales lists the locales with an embedded template set, sorted (always
// includes "en").
func (m *Mailer) Locales() []string {
	return slices.Sorted(maps.Keys(m.templates))
}

// normalizeLocale lowercases a BCP-47 tag and reduces it to its primary
// subtag ("nb-NO" → "nb"); empty input maps to the source locale.
func normalizeLocale(locale string) string {
	base, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(locale)), "-")
	if base == "" {
		return sourceLocale
	}
	return base
}

// execute renders the named body template in the given locale, falling
// back to English when the locale has no variant set or the set lacks
// this template.
func (m *Mailer) execute(locale, name string, data any) (string, error) {
	locale = normalizeLocale(locale)
	set := m.templates[locale]
	if set == nil || set.Lookup(name) == nil {
		set = m.templates[sourceLocale]
	}
	var buf bytes.Buffer
	if err := set.ExecuteTemplate(&buf, name, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// subject renders the named subject line in the given locale (English
// fallback). data is the raw (unescaped) per-email data struct, because
// subjects are plain text, not HTML.
func (m *Mailer) subject(locale, name string, data any) (string, error) {
	locale = normalizeLocale(locale)
	t := m.subjects[locale][name]
	if t == nil {
		t = m.subjects[sourceLocale][name]
	}
	if t == nil {
		return "", fmt.Errorf("no subject %q", name)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// InviteData holds the dynamic values for the invite email.
type InviteData struct {
	// WorkspaceName is the human-readable workspace name.
	WorkspaceName string
	// Role is the role assigned to the invitee (e.g. "member", "admin").
	Role string
	// JoinURL is the full accept-invitation URL.
	JoinURL string
}

// SendInvite renders and sends an invitation email to the given address in
// the given locale (empty or unknown locale → English).
func (m *Mailer) SendInvite(ctx context.Context, to, locale string, data InviteData) error {
	body, err := m.renderInvite(locale, data)
	if err != nil {
		return err
	}
	subject, err := m.subject(locale, "invite", data)
	if err != nil {
		return err
	}
	return m.Sender.Send(ctx, to, subject, body)
}

// RenderInvite renders the invite email template to an HTML string.
// Exposed so callers can inspect the output in tests.
func (m *Mailer) RenderInvite(locale string, data InviteData) (string, error) {
	return m.renderInvite(locale, data)
}

func (m *Mailer) renderInvite(locale string, data InviteData) (string, error) {
	// All dynamic values are HTML-escaped before injection so that the
	// text/template engine outputs them verbatim and safely. This is
	// necessary because text/template (unlike html/template) performs no
	// automatic escaping.
	td := map[string]string{
		"WorkspaceName": html.EscapeString(data.WorkspaceName),
		"Role":          html.EscapeString(data.Role),
		"JoinURL":       escapeURL(data.JoinURL),
	}
	return m.execute(locale, "invite.html", td)
}

// CreditsLowData holds the dynamic values for the credits-low email.
type CreditsLowData struct {
	// WorkspaceName is the human-readable workspace name.
	WorkspaceName string
	// UsedPercent is the used part of the monthly credits in percent, without the
	// sign (e.g. "82").
	UsedPercent string
	// ResetDate is the day of the next credits, in the form of the reader's language.
	ResetDate string
	// BillingURL is the full URL of the workspace's Billing page.
	BillingURL string
}

// SendCreditsLow renders and sends a credits-low email to the given address.
func (m *Mailer) SendCreditsLow(ctx context.Context, to, locale string, data CreditsLowData) error {
	return m.sendAboutPlan(ctx, to, locale, "credits-low", data, map[string]string{
		"WorkspaceName": html.EscapeString(data.WorkspaceName),
		"UsedPercent":   html.EscapeString(data.UsedPercent),
		"ResetDate":     html.EscapeString(data.ResetDate),
		"BillingURL":    escapeURL(data.BillingURL),
	})
}

// PlanEmailData holds the dynamic values for an email about the plan that has no
// more than the workspace and its Billing page.
type PlanEmailData struct {
	// WorkspaceName is the human-readable workspace name.
	WorkspaceName string
	// BillingURL is the full URL of the workspace's Billing page.
	BillingURL string
}

func (d PlanEmailData) escaped() map[string]string {
	return map[string]string{
		"WorkspaceName": html.EscapeString(d.WorkspaceName),
		"BillingURL":    escapeURL(d.BillingURL),
	}
}

// SendCreditsUsedUp renders and sends a credits-used-up email to the given address.
func (m *Mailer) SendCreditsUsedUp(ctx context.Context, to, locale string, data PlanEmailData) error {
	return m.sendAboutPlan(ctx, to, locale, "credits-used-up", data, data.escaped())
}

// SendPaymentDue renders and sends the email about a failed payment to the given
// address.
func (m *Mailer) SendPaymentDue(ctx context.Context, to, locale string, data PlanEmailData) error {
	return m.sendAboutPlan(ctx, to, locale, "payment-due", data, data.escaped())
}

// SendPaymentConfirm renders and sends the email about a payment that waits for a
// confirmation at the bank to the given address.
func (m *Mailer) SendPaymentConfirm(ctx context.Context, to, locale string, data PlanEmailData) error {
	return m.sendAboutPlan(ctx, to, locale, "payment-confirm", data, data.escaped())
}

// sendAboutPlan sends the named template. data is for the subject, which is plain
// text, and escaped is the same for the HTML body.
func (m *Mailer) sendAboutPlan(ctx context.Context, to, locale, name string, data, escaped any) error {
	body, err := m.execute(locale, name+".html", escaped)
	if err != nil {
		return err
	}
	subject, err := m.subject(locale, name, data)
	if err != nil {
		return err
	}
	return m.Sender.Send(ctx, to, subject, body)
}

// TrialEndingData holds the dynamic values for the trial-ending email, which the
// owner of a workspace gets a few days before its trial ends.
type TrialEndingData struct {
	// WorkspaceName is the human-readable workspace name.
	WorkspaceName string
	// EndDate is the day the trial ends, in the form of the reader's language.
	EndDate string
	// Plan is the name of the plan that the owner can subscribe to.
	Plan string
	// Price is the price of that plan for a month without VAT, with the currency.
	Price string
	// NoMemberLimit is whether that plan is for any number of members.
	NoMemberLimit bool
	// BillingURL is the full URL of the workspace's Billing page.
	BillingURL string
}

// SendTrialEnding renders and sends a trial-ending email to the given address.
func (m *Mailer) SendTrialEnding(ctx context.Context, to, locale string, data TrialEndingData) error {
	return m.sendAboutPlan(ctx, to, locale, "trial-ending", data, map[string]any{
		"WorkspaceName": html.EscapeString(data.WorkspaceName),
		"EndDate":       html.EscapeString(data.EndDate),
		"Plan":          html.EscapeString(data.Plan),
		"Price":         html.EscapeString(data.Price),
		"NoMemberLimit": data.NoMemberLimit,
		"BillingURL":    escapeURL(data.BillingURL),
	})
}

// PurchaseData holds the dynamic values for the emails that confirm a purchase and a
// withdrawal. Each kind of purchase has a template of its own, which uses some of them.
type PurchaseData struct {
	// Kind is what was bought: trial, plan or credit_pack.
	Kind string
	// WorkspaceName is the human-readable workspace name.
	WorkspaceName string
	// BoughtOn is the day of the purchase, in the form of the reader's language.
	BoughtOn string
	// Credits is the number of credits in a pack.
	Credits string
	// Amount is what the customer paid, or gets back, with VAT and the currency. It is
	// empty when nothing was paid.
	Amount string
	// Plan is the name of the plan. A credit pack has none.
	Plan string
	// Price is the price of the plan for a month without VAT, with the currency.
	Price string
	// TrialEnds is the day of the first payment after a trial.
	TrialEnds string
	// WithdrawUntil is the last day for a withdrawal.
	WithdrawUntil string
	// WithdrawnAt is the day and the time of the withdrawal.
	WithdrawnAt string
	// BillingURL is the full URL of the workspace's Billing page.
	BillingURL string
	// Norwegian has the values for the section in Norwegian, with the days, the amounts and
	// the numbers in their Norwegian form. Without it, the email has no such section.
	Norwegian *PurchaseData
}

func (d PurchaseData) escaped() map[string]any {
	values := map[string]any{
		"WorkspaceName": html.EscapeString(d.WorkspaceName),
		"BoughtOn":      html.EscapeString(d.BoughtOn),
		"Credits":       html.EscapeString(d.Credits),
		"Amount":        html.EscapeString(d.Amount),
		"Plan":          html.EscapeString(d.Plan),
		"Price":         html.EscapeString(d.Price),
		"TrialEnds":     html.EscapeString(d.TrialEnds),
		"WithdrawUntil": html.EscapeString(d.WithdrawUntil),
		"WithdrawnAt":   html.EscapeString(d.WithdrawnAt),
		"BillingURL":    escapeURL(d.BillingURL),
	}
	if d.Norwegian != nil {
		values["Norwegian"] = d.Norwegian.escaped()
	}
	return values
}

// template returns the name of the template for the kind of the purchase.
func (d PurchaseData) template(name string) string {
	return name + "-" + strings.ReplaceAll(d.Kind, "_", "-")
}

// SendPurchase renders and sends the confirmation of a purchase to the given address.
func (m *Mailer) SendPurchase(ctx context.Context, to, locale string, data PurchaseData) error {
	return m.sendAboutPlan(ctx, to, locale, data.template("purchase"), data, data.escaped())
}

// SendWithdrawal renders and sends the confirmation of a withdrawal to the given address.
func (m *Mailer) SendWithdrawal(ctx context.Context, to, locale string, data PurchaseData) error {
	return m.sendAboutPlan(ctx, to, locale, data.template("withdrawal"), data, data.escaped())
}

// SubscriptionRunningData holds the dynamic values for the subscription-running email,
// which the owner of a paid workspace gets twice a year or more.
type SubscriptionRunningData struct {
	// WorkspaceName is the human-readable workspace name.
	WorkspaceName string
	// Plan is the name of the plan.
	Plan string
	// Price is the price of the plan for a month without VAT, with the currency.
	Price string
	// NextPayment is the day of the next payment, in the form of the reader's language.
	// When another plan starts on that day, its name and its price follow.
	NextPayment string
	// BillingURL is the full URL of the workspace's Billing page.
	BillingURL string
	// Norwegian has the values for the section in Norwegian, as in PurchaseData.
	Norwegian *SubscriptionRunningData
}

func (d SubscriptionRunningData) escaped() map[string]any {
	values := map[string]any{
		"WorkspaceName": html.EscapeString(d.WorkspaceName),
		"Plan":          html.EscapeString(d.Plan),
		"Price":         html.EscapeString(d.Price),
		"NextPayment":   html.EscapeString(d.NextPayment),
		"BillingURL":    escapeURL(d.BillingURL),
	}
	if d.Norwegian != nil {
		values["Norwegian"] = d.Norwegian.escaped()
	}
	return values
}

// SendSubscriptionRunning renders and sends the email that a subscription runs, and how to
// cancel it, to the given address.
func (m *Mailer) SendSubscriptionRunning(ctx context.Context, to, locale string, data SubscriptionRunningData) error {
	return m.sendAboutPlan(ctx, to, locale, "subscription-running", data, data.escaped())
}

// ReviewRequestData holds the dynamic values for the review-request email: the
// summons a governed change-set sends to the people who may approve it.
type ReviewRequestData struct {
	// WorkspaceName is the human-readable workspace name.
	WorkspaceName string
	// ChangeSetName is the change-set's name, as its author titled it.
	ChangeSetName string
	// AuthorName is the display name of whoever proposed the change-set.
	AuthorName string
	// ChangeCount is the formatted change count (e.g. "57 changes").
	ChangeCount string
	// ReviewURL is the full URL of the change-set's review page.
	ReviewURL string
	// SettingsURL is the full URL of the page where the reader turns this email
	// off.
	SettingsURL string
}

// SendReviewRequest renders and sends a review-request email for a submitted
// change-set. Recipients are the workspace members who may approve it; the
// author is never one of them (separation of duties).
func (m *Mailer) SendReviewRequest(ctx context.Context, to, locale string, data ReviewRequestData) error {
	body, err := m.renderReviewRequest(locale, data)
	if err != nil {
		return err
	}
	subject, err := m.subject(locale, "review-request", data)
	if err != nil {
		return err
	}
	return m.Sender.Send(ctx, to, subject, body)
}

// RenderReviewRequest renders the review-request email template to an HTML
// string (exposed for tests).
func (m *Mailer) RenderReviewRequest(locale string, data ReviewRequestData) (string, error) {
	return m.renderReviewRequest(locale, data)
}

func (m *Mailer) renderReviewRequest(locale string, data ReviewRequestData) (string, error) {
	td := map[string]string{
		"WorkspaceName": html.EscapeString(data.WorkspaceName),
		"ChangeSetName": html.EscapeString(data.ChangeSetName),
		"AuthorName":    html.EscapeString(data.AuthorName),
		"ChangeCount":   html.EscapeString(data.ChangeCount),
		"ReviewURL":     escapeURL(data.ReviewURL),
		"SettingsURL":   escapeURL(data.SettingsURL),
	}
	return m.execute(locale, "review-request.html", td)
}

// JobFailedData holds the dynamic values for the job-failure email. It is the
// one message about work that stopped, sent after retries rather than per
// attempt.
type JobFailedData struct {
	// WorkspaceName is the human-readable workspace name.
	WorkspaceName string
	// JobKind names the work in prose: "translation", "push", "term extraction".
	JobKind string
	// Subject is what the job was working on: an item and locale, or a project.
	Subject string
	// Reason is the one-line failure the worker recorded, already summarised.
	Reason string
	// JobURL is the full URL of the surface where the failure can be inspected.
	JobURL string
	// SettingsURL is the full URL of the page where the reader turns this email
	// off.
	SettingsURL string
}

// SendJobFailed renders and sends the job-failure email. Recipients are the
// person who asked for the work, or the workspace's owners when the platform
// started it itself.
func (m *Mailer) SendJobFailed(ctx context.Context, to, locale string, data JobFailedData) error {
	body, err := m.renderJobFailed(locale, data)
	if err != nil {
		return err
	}
	subject, err := m.subject(locale, "job-failed", data)
	if err != nil {
		return err
	}
	return m.Sender.Send(ctx, to, subject, body)
}

// RenderJobFailed renders the job-failure email template to an HTML string
// (exposed for tests).
func (m *Mailer) RenderJobFailed(locale string, data JobFailedData) (string, error) {
	return m.renderJobFailed(locale, data)
}

func (m *Mailer) renderJobFailed(locale string, data JobFailedData) (string, error) {
	td := map[string]string{
		"WorkspaceName": html.EscapeString(data.WorkspaceName),
		"JobKind":       html.EscapeString(data.JobKind),
		"Subject":       html.EscapeString(data.Subject),
		// The reason is upstream text: a provider's error body reaches this
		// field verbatim, so it must be escaped.
		"Reason":      html.EscapeString(data.Reason),
		"JobURL":      escapeURL(data.JobURL),
		"SettingsURL": escapeURL(data.SettingsURL),
	}
	return m.execute(locale, "job-failed.html", td)
}

// JobFailuresData holds the dynamic values for the grouped job-failure email:
// one message for many jobs in a workspace that stopped for the same reason.
type JobFailuresData struct {
	// WorkspaceName is the human-readable workspace name.
	WorkspaceName string
	// JobKind names the work in prose: "translation", "push", "term extraction".
	JobKind string
	// Count is how many jobs had failed for this reason when the mail was
	// written, as a decimal string.
	Count string
	// Reason is the one-line failure the jobs share, already summarised.
	Reason string
	// JobURL is the full URL of the surface where the failures can be inspected.
	JobURL string
	// SettingsURL is the full URL of the page where the reader turns this email
	// off.
	SettingsURL string
}

// SendJobFailures renders and sends the grouped job-failure email.
func (m *Mailer) SendJobFailures(ctx context.Context, to, locale string, data JobFailuresData) error {
	body, err := m.renderJobFailures(locale, data)
	if err != nil {
		return err
	}
	subject, err := m.subject(locale, "job-failures", data)
	if err != nil {
		return err
	}
	return m.Sender.Send(ctx, to, subject, body)
}

// RenderJobFailures renders the grouped job-failure email template to an HTML
// string (exposed for tests).
func (m *Mailer) RenderJobFailures(locale string, data JobFailuresData) (string, error) {
	return m.renderJobFailures(locale, data)
}

func (m *Mailer) renderJobFailures(locale string, data JobFailuresData) (string, error) {
	td := map[string]string{
		"WorkspaceName": html.EscapeString(data.WorkspaceName),
		"JobKind":       html.EscapeString(data.JobKind),
		"Count":         html.EscapeString(data.Count),
		"Reason":        html.EscapeString(data.Reason),
		"JobURL":        escapeURL(data.JobURL),
		"SettingsURL":   escapeURL(data.SettingsURL),
	}
	return m.execute(locale, "job-failures.html", td)
}

// TaskAssignedData holds the dynamic values for the task-assignment email, sent
// only for tasks marked high or urgent.
type TaskAssignedData struct {
	// WorkspaceName is the human-readable workspace name.
	WorkspaceName string
	// TaskTitle is the task's title as whoever opened it wrote it.
	TaskTitle string
	// TaskDescription is the task's description, or empty when it has none.
	TaskDescription string
	// Priority is the task's urgency in prose: "high" or "urgent".
	Priority string
	// AssignerName is the display name of whoever assigned the task.
	AssignerName string
	// TaskURL is the full URL of the page the task's work is done on.
	TaskURL string
	// SettingsURL is the full URL of the page where the reader turns this email
	// off.
	SettingsURL string
}

// SendTaskAssigned renders and sends the task-assignment email. Routine tasks
// never reach this: only high and urgent ones are mailed, so the queue's own
// badge keeps meaning something.
func (m *Mailer) SendTaskAssigned(ctx context.Context, to, locale string, data TaskAssignedData) error {
	body, err := m.renderTaskAssigned(locale, data)
	if err != nil {
		return err
	}
	subject, err := m.subject(locale, "task-assigned", data)
	if err != nil {
		return err
	}
	return m.Sender.Send(ctx, to, subject, body)
}

// RenderTaskAssigned renders the task-assignment email template to an HTML
// string (exposed for tests).
func (m *Mailer) RenderTaskAssigned(locale string, data TaskAssignedData) (string, error) {
	return m.renderTaskAssigned(locale, data)
}

func (m *Mailer) renderTaskAssigned(locale string, data TaskAssignedData) (string, error) {
	td := map[string]string{
		"WorkspaceName":   html.EscapeString(data.WorkspaceName),
		"TaskTitle":       html.EscapeString(data.TaskTitle),
		"TaskDescription": html.EscapeString(data.TaskDescription),
		"Priority":        html.EscapeString(data.Priority),
		"AssignerName":    html.EscapeString(data.AssignerName),
		"TaskURL":         escapeURL(data.TaskURL),
		"SettingsURL":     escapeURL(data.SettingsURL),
	}
	return m.execute(locale, "task-assigned.html", td)
}

// NotificationData holds the dynamic values for an immediate notification email.
type NotificationData struct {
	// Title is the notification headline.
	Title string
	// Body is the notification detail text.
	Body string
	// Category is the notification category label (e.g. "Quality", "Task").
	Category string
	// Priority is "high" or "normal".
	Priority string
	// ActionURL is the URL for the CTA button.
	ActionURL string
	// ActionLabel is the text for the CTA button.
	ActionLabel string
	// SettingsURL is the full URL of the page where the reader turns this email
	// off.
	SettingsURL string
}

// SendNotification renders and sends an immediate notification email.
func (m *Mailer) SendNotification(ctx context.Context, to, locale string, data NotificationData) error {
	body, err := m.renderNotification(locale, data)
	if err != nil {
		return err
	}
	subject, err := m.subject(locale, "notification", data)
	if err != nil {
		return err
	}
	return m.Sender.Send(ctx, to, subject, body)
}

// RenderNotification renders the notification email template to an HTML
// string (exposed for tests).
func (m *Mailer) RenderNotification(locale string, data NotificationData) (string, error) {
	return m.renderNotification(locale, data)
}

func (m *Mailer) renderNotification(locale string, data NotificationData) (string, error) {
	td := map[string]string{
		"Title":       html.EscapeString(data.Title),
		"Body":        html.EscapeString(data.Body),
		"Category":    html.EscapeString(data.Category),
		"Priority":    html.EscapeString(data.Priority),
		"ActionURL":   escapeURL(data.ActionURL),
		"ActionLabel": html.EscapeString(data.ActionLabel),
		"SettingsURL": escapeURL(data.SettingsURL),
	}
	if td["ActionURL"] == "" {
		return m.execute(locale, "notification-plain.html", td)
	}
	return m.execute(locale, "notification.html", td)
}

// WelcomeData holds the dynamic values for the welcome email: the one greeting
// a new account receives, when its first workspace is provisioned.
type WelcomeData struct {
	// WorkspaceName is the human-readable name of the workspace just created.
	WorkspaceName string
	// WorkspaceURL is the full URL of that workspace's home.
	WorkspaceURL string
}

// SendWelcome renders and sends the welcome email. It is sent once per account,
// at the moment the account's first workspace exists; a returning member and an
// invitee joining someone else's workspace never receive it.
func (m *Mailer) SendWelcome(ctx context.Context, to, locale string, data WelcomeData) error {
	body, err := m.renderWelcome(locale, data)
	if err != nil {
		return err
	}
	subject, err := m.subject(locale, "welcome", data)
	if err != nil {
		return err
	}
	return m.Sender.Send(ctx, to, subject, body)
}

// RenderWelcome renders the welcome email template to an HTML string (exposed
// for tests).
func (m *Mailer) RenderWelcome(locale string, data WelcomeData) (string, error) {
	return m.renderWelcome(locale, data)
}

func (m *Mailer) renderWelcome(locale string, data WelcomeData) (string, error) {
	td := map[string]string{
		"WorkspaceName": html.EscapeString(data.WorkspaceName),
		"WorkspaceURL":  escapeURL(data.WorkspaceURL),
	}
	return m.execute(locale, "welcome.html", td)
}

// SendDigest sends a pre-rendered digest email (HTML body built by
// DigestWorker). The digest body is assembled Go-side from range blocks,
// so it has no localized template variant yet; it ships in English.
func (m *Mailer) SendDigest(ctx context.Context, to, subject, htmlBody string) error {
	return m.Sender.Send(ctx, to, subject, htmlBody)
}

// ProjectClaimData holds the dynamic values for the email that gives a project
// made without an account to the person who opens its link. The address was
// typed by whoever made the project, so the email holds no text of theirs.
type ProjectClaimData struct {
	// ClaimURL is the full URL that makes the reader the project's owner.
	ClaimURL string
}

// SendProjectClaim renders and sends the project-claim email.
func (m *Mailer) SendProjectClaim(ctx context.Context, to, locale string, data ProjectClaimData) error {
	body, err := m.renderProjectClaim(locale, data)
	if err != nil {
		return err
	}
	subject, err := m.subject(locale, "project-claim", data)
	if err != nil {
		return err
	}
	return m.Sender.Send(ctx, to, subject, body)
}

// RenderProjectClaim renders the project-claim template to an HTML string
// (exposed for tests).
func (m *Mailer) RenderProjectClaim(locale string, data ProjectClaimData) (string, error) {
	return m.renderProjectClaim(locale, data)
}

func (m *Mailer) renderProjectClaim(locale string, data ProjectClaimData) (string, error) {
	return m.execute(locale, "project-claim.html", map[string]string{"ClaimURL": escapeURL(data.ClaimURL)})
}

// EmailChangeVerifyData holds the dynamic values for the email-change verify mail.
type EmailChangeVerifyData struct {
	// NewEmail is the proposed new address (and the recipient).
	NewEmail string
	// ConfirmURL is the full link the user clicks to finalize the change.
	ConfirmURL string
	// ExpiresIn is a human-readable validity window (e.g. "24 hours").
	ExpiresIn string
}

// SendEmailChangeVerify sends the verification email that confirms an
// email-change request. The email is delivered to the *new* address, so a
// successful click proves ownership.
func (m *Mailer) SendEmailChangeVerify(ctx context.Context, to, locale string, data EmailChangeVerifyData) error {
	body, err := m.renderEmailChangeVerify(locale, data)
	if err != nil {
		return err
	}
	subject, err := m.subject(locale, "email-change-verify", data)
	if err != nil {
		return err
	}
	return m.Sender.Send(ctx, to, subject, body)
}

// RenderEmailChangeVerify renders the email-change-verify template to an HTML
// string (exposed for tests).
func (m *Mailer) RenderEmailChangeVerify(locale string, data EmailChangeVerifyData) (string, error) {
	return m.renderEmailChangeVerify(locale, data)
}

func (m *Mailer) renderEmailChangeVerify(locale string, data EmailChangeVerifyData) (string, error) {
	td := map[string]string{
		"NewEmail":   html.EscapeString(data.NewEmail),
		"ConfirmURL": escapeURL(data.ConfirmURL),
		"ExpiresIn":  html.EscapeString(data.ExpiresIn),
	}
	return m.execute(locale, "email-change-verify.html", td)
}

// EmailChangedData holds the dynamic values for the notice about a changed address.
type EmailChangedData struct {
	// NewEmail is the address that the account has now, partly hidden.
	NewEmail string
}

// SendEmailChanged tells the former address of an account that it has another one now.
func (m *Mailer) SendEmailChanged(ctx context.Context, to, locale string, data EmailChangedData) error {
	body, err := m.RenderEmailChanged(locale, data)
	if err != nil {
		return err
	}
	subject, err := m.subject(locale, "email-changed", data)
	if err != nil {
		return err
	}
	return m.Sender.Send(ctx, to, subject, body)
}

// RenderEmailChanged renders the notice to an HTML string.
func (m *Mailer) RenderEmailChanged(locale string, data EmailChangedData) (string, error) {
	return m.execute(locale, "email-changed.html", map[string]string{"NewEmail": html.EscapeString(data.NewEmail)})
}

// escapeURL writes a web address as the href of a link needs it. An address
// that is not http or https gives an empty link.
func escapeURL(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return html.EscapeString(address)
}
