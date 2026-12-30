package mailer_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/neokapi/neokapi/bowrain/mailer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingSender captures outgoing emails for assertions.
type recordingSender struct {
	mu   sync.Mutex
	msgs []capturedMsg
}

type capturedMsg struct{ To, Subject, Body string }

func (r *recordingSender) Send(_ context.Context, to, subject, body string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, capturedMsg{To: to, Subject: subject, Body: body})
	return nil
}

func (r *recordingSender) last() capturedMsg {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.msgs) == 0 {
		return capturedMsg{}
	}
	return r.msgs[len(r.msgs)-1]
}

func TestMailerNew(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)
	assert.NotNil(t, m)
}

func TestSendInvite(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	data := mailer.InviteData{
		WorkspaceName: "Acme Corp",
		Role:          "member",
		JoinURL:       "https://app.bowrain.cloud/join/abc123",
	}

	err = m.SendInvite(t.Context(), "user@example.com", "en", data)
	require.NoError(t, err)

	msg := sender.last()
	assert.Equal(t, "user@example.com", msg.To)
	assert.Contains(t, msg.Subject, "Acme Corp")
	assert.Contains(t, msg.Subject, "invited")
	assert.Contains(t, msg.Body, "Acme Corp")
	assert.Contains(t, msg.Body, "member")
	assert.Contains(t, msg.Body, "https://app.bowrain.cloud/join/abc123")
	assert.Contains(t, msg.Body, "Accept Invitation")
}

func TestRenderInviteHTMLEscaping(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	// Workspace name with HTML-special characters.
	data := mailer.InviteData{
		WorkspaceName: `Acme & "Co" <Ltd>`,
		Role:          "admin",
		JoinURL:       "https://example.com/join/x?a=1&b=2",
	}

	html, err := m.RenderInvite("en", data)
	require.NoError(t, err)

	// HTML special characters should be escaped in the output.
	assert.Contains(t, html, "Acme &amp; &#34;Co&#34; &lt;Ltd&gt;")
	// URL ampersands should be encoded for safe HTML attributes.
	assert.True(t,
		strings.Contains(html, "a=1&amp;b=2") || strings.Contains(html, "a=1&b=2"),
		"URL should appear in rendered HTML",
	)
}

func TestRenderInviteContainsExpectedElements(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	html, err := m.RenderInvite("en", mailer.InviteData{
		WorkspaceName: "TestWS",
		Role:          "viewer",
		JoinURL:       "https://example.com/join/xyz",
	})
	require.NoError(t, err)

	// Verify structural elements expected from the template.
	assert.Contains(t, html, "Bowrain", "should contain brand name")
	assert.Contains(t, html, "Accept Invitation", "should contain CTA button text")
	assert.Contains(t, html, "TestWS", "should contain workspace name")
	assert.Contains(t, html, "viewer", "should contain role")
	assert.Contains(t, html, "https://example.com/join/xyz", "should contain join URL")
}

// ---------------------------------------------------------------------------
// Credits Warning
// ---------------------------------------------------------------------------

func TestSendCreditsLow(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	require.NoError(t, m.SendCreditsLow(t.Context(), "dana@example.com", "en", mailer.CreditsLowData{
		WorkspaceName: `Acme & "Co" <Ltd>`,
		UsedPercent:   "82",
		ResetDate:     "April 1, 2027",
		BillingURL:    "https://app.example.com/acme/settings/billing",
	}))

	msg := sender.last()
	assert.Equal(t, "dana@example.com", msg.To)
	assert.Equal(t, `Your AI credits are running low (Acme & "Co" <Ltd>)`, msg.Subject)
	assert.Contains(t, msg.Body, "Acme &amp; &#34;Co&#34; &lt;Ltd&gt;")
	assert.Contains(t, msg.Body, "April 1, 2027")
	assert.Contains(t, msg.Body, `href="https://app.example.com/acme/settings/billing"`)
	assert.Contains(t, msg.Body, "Open Billing")
	assert.Regexp(t, `82(<!-- -->)?%`, msg.Body)
}

func TestSendPlanEmails(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	data := mailer.PlanEmailData{
		WorkspaceName: `Acme & "Co" <Ltd>`,
		BillingURL:    "https://app.example.com/acme/settings/billing",
	}
	for heading, send := range map[string]func() error{
		"Your AI credits are used up": func() error {
			return m.SendCreditsUsedUp(t.Context(), "dana@example.com", "en", data)
		},
		"Your last payment did not go through": func() error {
			return m.SendPaymentDue(t.Context(), "dana@example.com", "en", data)
		},
		"Confirm your payment": func() error {
			return m.SendPaymentConfirm(t.Context(), "dana@example.com", "en", data)
		},
	} {
		require.NoError(t, send())
		msg := sender.last()
		assert.Equal(t, "dana@example.com", msg.To)
		assert.Equal(t, heading+` (Acme & "Co" <Ltd>)`, msg.Subject)
		assert.Contains(t, msg.Body, heading)
		assert.Contains(t, msg.Body, "Acme &amp; &#34;Co&#34; &lt;Ltd&gt;")
		assert.Contains(t, msg.Body, `href="https://app.example.com/acme/settings/billing"`)
	}
}

// purchase has a value for every field of an email about a purchase.
func purchase(kind string) mailer.PurchaseData {
	return mailer.PurchaseData{
		Kind: kind, WorkspaceName: `Acme & "Co" <Ltd>`, BoughtOn: "January 11, 2027", Seats: "3", Credits: "500,000",
		Amount: "$75", SeatPrice: "$20", TrialEnds: "January 24, 2027", WithdrawUntil: "January 25, 2027",
		WithdrawnAt: "January 14, 2027, 09:30 UTC", BillingURL: "https://app.example.com/acme/settings/billing",
	}
}

// The confirmation of a purchase has to have the price, the seller and the right to
// withdraw in its text.
func TestSendPurchase(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	for kind, want := range map[string]struct {
		subject string
		has     []string
		hasNot  []string
	}{
		"trial":       {"Your Team trial has started", []string{"January 24, 2027", "$20", "another 14 days"}, []string{"$75"}},
		"plan":        {"Your Team subscription has started", []string{"$75", "$20", "renews each month"}, []string{"January 24, 2027"}},
		"seats":       {"You added seats", []string{"$75", "$20", "added seats"}, []string{"January 24, 2027"}},
		"credit_pack": {"You bought AI credits", []string{"$75", "500,000", "do not expire"}, []string{"renews each month", "$20"}},
	} {
		t.Run(kind, func(t *testing.T) {
			require.NoError(t, m.SendPurchase(t.Context(), "dana@example.com", "en", purchase(kind)))
			msg := sender.last()
			assert.Equal(t, want.subject+` (Acme & "Co" <Ltd>)`, msg.Subject)
			for _, text := range append(want.has, "January 11, 2027", "January 25, 2027", "Acme &amp; &#34;Co&#34; &lt;Ltd&gt;",
				"Skissefabrikken AS", "933 568 326", "Jensmessveien 2B", "hello@bowrain.cloud", "I hereby withdraw",
				`href="https://app.example.com/acme/settings/billing"`) {
				assert.Contains(t, msg.Body, text)
			}
			for _, text := range want.hasNot {
				assert.NotContains(t, msg.Body, text)
			}
		})
	}
}

func TestSendWithdrawal(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	for kind, want := range map[string]string{
		"trial":       "read-only",
		"plan":        "read-only",
		"seats":       "The seats are removed",
		"credit_pack": "What was left of the credits is removed",
	} {
		t.Run(kind, func(t *testing.T) {
			require.NoError(t, m.SendWithdrawal(t.Context(), "dana@example.com", "en", purchase(kind)))
			msg := sender.last()
			assert.Equal(t, `We received your withdrawal (Acme & "Co" <Ltd>)`, msg.Subject)
			for _, text := range []string{want, "January 11, 2027", "January 14, 2027, 09:30 UTC", "Skissefabrikken AS"} {
				assert.Contains(t, msg.Body, text)
			}
			assert.Equal(t, kind != "trial", strings.Contains(msg.Body, "$75"))
		})
	}
}

// ---------------------------------------------------------------------------
// Welcome
// ---------------------------------------------------------------------------

func TestSendWelcome(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	err = m.SendWelcome(t.Context(), "new@example.com", "en", mailer.WelcomeData{
		WorkspaceName: "Acme Corp",
		WorkspaceURL:  "https://app.bowrain.cloud/acme",
	})
	require.NoError(t, err)

	msg := sender.last()
	assert.Equal(t, "new@example.com", msg.To)
	assert.Contains(t, msg.Subject, "Welcome to Bowrain")
	assert.Contains(t, msg.Subject, "Acme Corp")
	assert.Contains(t, msg.Body, "Acme Corp")
	assert.Contains(t, msg.Body, "https://app.bowrain.cloud/acme")
	assert.Contains(t, msg.Body, "Open your workspace", "should contain CTA button text")
}

// The greeting has one job beyond greeting: say what Bowrain is and what to do
// first. A render that drops either is a welcome that welcomes nobody anywhere,
// so both are asserted rather than left to the eye.
func TestRenderWelcomeCarriesTheOrientation(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	html, err := m.RenderWelcome("en", mailer.WelcomeData{
		WorkspaceName: "TestWS",
		WorkspaceURL:  "https://example.com/testws",
	})
	require.NoError(t, err)

	assert.Contains(t, html, "Bowrain", "should contain brand name")
	assert.Contains(t, html, "on the page it belongs to", "should say what Bowrain is")
	assert.Contains(t, html, "Three things to do first")
	assert.Contains(t, html, "Bring in your content")
	assert.Contains(t, html, "Answer a question in Review")
	assert.Contains(t, html, "Read it in its document")
	// The steps send the reader to places of the app by their names there.
	for _, place := range []string{"Home", "Review", "Content", "Context", "Settings"} {
		assert.Contains(t, html, place, "should name the place %s", place)
	}
	assert.Contains(t, html, "TestWS", "should contain workspace name")
	assert.Contains(t, html, "https://example.com/testws", "should contain workspace URL")

	// A greeting is not a sales call: no plan, no price, no upgrade path.
	// Asserted through a bool so a hit prints the word rather than the whole
	// rendered document.
	for _, pitch := range []string{"upgrade", "Upgrade", "pricing", "Pricing", "free trial", "Get started"} {
		assert.False(t, strings.Contains(html, pitch),
			"the welcome email carries no sales pitch, and this render contains %q", pitch)
	}
}

func TestRenderWelcomeHTMLEscaping(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	html, err := m.RenderWelcome("en", mailer.WelcomeData{
		WorkspaceName: `Acme & "Co" <Ltd>`,
		WorkspaceURL:  "https://example.com/ws?a=1&b=2",
	})
	require.NoError(t, err)

	assert.Contains(t, html, "Acme &amp; &#34;Co&#34; &lt;Ltd&gt;")
	assert.Contains(t, html, "a=1&amp;b=2")
}

// ---------------------------------------------------------------------------
// Digest (raw HTML passthrough)
// ---------------------------------------------------------------------------

func TestSendDigest(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	htmlBody := "<html><body><h1>Daily Digest</h1><p>3 new updates</p></body></html>"
	err = m.SendDigest(t.Context(), "user@example.com", "Your daily digest — 3 updates", htmlBody)
	require.NoError(t, err)

	msg := sender.last()
	assert.Equal(t, "user@example.com", msg.To)
	assert.Equal(t, "Your daily digest — 3 updates", msg.Subject)
	assert.Equal(t, htmlBody, msg.Body)
}

// ---------------------------------------------------------------------------
// Notification (immediate)
// ---------------------------------------------------------------------------

func TestSendNotification(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	data := mailer.NotificationData{
		Title:       "Quality gate failed",
		Body:        "3 terminology violations found in fr-FR",
		Category:    "Quality",
		Priority:    "high",
		ActionURL:   "https://app.bowrain.cloud/ws/acme/quality",
		ActionLabel: "Review Issues",
	}

	// SendNotification uses the notification.html template. If the template
	// hasn't been built (vp run build), we expect a template error. Skip in that case.
	err = m.SendNotification(t.Context(), "user@example.com", "en", data)
	if err != nil {
		t.Skipf("notification template not built: %v", err)
	}

	msg := sender.last()
	assert.Equal(t, "user@example.com", msg.To)
	assert.Contains(t, msg.Subject, "Quality gate failed")
	assert.Contains(t, msg.Body, "3 terminology violations found in fr-FR")
}

// ---------------------------------------------------------------------------
// Per-locale render coverage (dogfood l10n)
// ---------------------------------------------------------------------------

// TestRenderAllTemplatesAllLocales renders every template in every embedded
// locale (en + the localized variant sets produced by `make l10n`)
// and asserts the render succeeds with no unexecuted template tokens left
// in the body or subject. It deliberately does not assert any particular
// translation text: a source change whose seed hasn't caught up regenerates
// the variant with English fallback, which must never fail the build.
func TestRenderAllTemplatesAllLocales(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	// English is the source set. The other sets are the variants the dogfood
	// pipeline ships, whichever languages they are: a language added to the
	// recipe adds a set, and every set is rendered below.
	embedded := m.Locales()
	require.Contains(t, embedded, "en")

	sends := map[string]func(locale string) error{
		"invite": func(l string) error {
			return m.SendInvite(t.Context(), "to@example.com", l, mailer.InviteData{
				WorkspaceName: "Acme", Role: "member", JoinURL: "https://example.com/join/x",
			})
		},
		"credits-low": func(l string) error {
			return m.SendCreditsLow(t.Context(), "to@example.com", l, mailer.CreditsLowData{
				WorkspaceName: "Acme", UsedPercent: "80", ResetDate: "May 1, 2027",
				BillingURL: "https://example.com/acme/settings/billing",
			})
		},
		"credits-used-up": func(l string) error {
			return m.SendCreditsUsedUp(t.Context(), "to@example.com", l, mailer.PlanEmailData{
				WorkspaceName: "Acme", BillingURL: "https://example.com/acme/settings/billing",
			})
		},
		"payment-confirm": func(l string) error {
			return m.SendPaymentConfirm(t.Context(), "to@example.com", l, mailer.PlanEmailData{
				WorkspaceName: "Acme", BillingURL: "https://example.com/acme/settings/billing",
			})
		},
		"payment-due": func(l string) error {
			return m.SendPaymentDue(t.Context(), "to@example.com", l, mailer.PlanEmailData{
				WorkspaceName: "Acme", BillingURL: "https://example.com/acme/settings/billing",
			})
		},
		"trial-ending": func(l string) error {
			return m.SendTrialEnding(t.Context(), "to@example.com", l, mailer.TrialEndingData{
				WorkspaceName: "Acme", EndDate: "January 11, 2027", Price: "$20",
				BillingURL: "https://example.com/acme/settings/billing",
			})
		},
		"purchase-trial":       func(l string) error { return m.SendPurchase(t.Context(), "to@example.com", l, purchase("trial")) },
		"purchase-plan":        func(l string) error { return m.SendPurchase(t.Context(), "to@example.com", l, purchase("plan")) },
		"purchase-seats":       func(l string) error { return m.SendPurchase(t.Context(), "to@example.com", l, purchase("seats")) },
		"purchase-credit-pack": func(l string) error { return m.SendPurchase(t.Context(), "to@example.com", l, purchase("credit_pack")) },
		"withdrawal-trial":     func(l string) error { return m.SendWithdrawal(t.Context(), "to@example.com", l, purchase("trial")) },
		"withdrawal-plan":      func(l string) error { return m.SendWithdrawal(t.Context(), "to@example.com", l, purchase("plan")) },
		"withdrawal-seats":     func(l string) error { return m.SendWithdrawal(t.Context(), "to@example.com", l, purchase("seats")) },
		"withdrawal-credit-pack": func(l string) error {
			return m.SendWithdrawal(t.Context(), "to@example.com", l, purchase("credit_pack"))
		},
		"notification": func(l string) error {
			return m.SendNotification(t.Context(), "to@example.com", l, mailer.NotificationData{
				Title: "Check failed", Body: "Details", Category: "Quality",
				Priority: "high", ActionURL: "https://example.com/q", ActionLabel: "Review",
			})
		},
		"email-change-verify": func(l string) error {
			return m.SendEmailChangeVerify(t.Context(), "to@example.com", l, mailer.EmailChangeVerifyData{
				NewEmail: "new@example.com", ConfirmURL: "https://example.com/confirm",
				ExpiresIn: "24 hours",
			})
		},
		"email-changed": func(l string) error {
			return m.SendEmailChanged(t.Context(), "to@example.com", l, mailer.EmailChangedData{NewEmail: "n***@example.com"})
		},
		"review-request": func(l string) error {
			return m.SendReviewRequest(t.Context(), "to@example.com", l, mailer.ReviewRequestData{
				WorkspaceName: "Acme", ChangeSetName: "Governed concepts", AuthorName: "Dana",
				ChangeCount: "57 changes", ReviewURL: "https://example.com/acme/context/changes/x",
			})
		},
		"job-failed": func(l string) error {
			return m.SendJobFailed(t.Context(), "to@example.com", l, mailer.JobFailedData{
				WorkspaceName: "Acme", JobKind: "translation", Subject: "en.json → nb",
				Reason: "openai: API error 401: invalid api key",
				JobURL: "https://example.com/acme?project=p1",
			})
		},
		"job-failures": func(l string) error {
			return m.SendJobFailures(t.Context(), "to@example.com", l, mailer.JobFailuresData{
				WorkspaceName: "Acme", JobKind: "translation", Count: "37",
				Reason: "workspace AI quota exceeded",
				JobURL: "https://example.com/acme?project=p1",
			})
		},
		"task-assigned": func(l string) error {
			return m.SendTaskAssigned(t.Context(), "to@example.com", l, mailer.TaskAssignedData{
				WorkspaceName: "Acme", TaskTitle: "Fix terminology", TaskDescription: "Three terms",
				Priority: "urgent", AssignerName: "Dana", TaskURL: "https://example.com/acme/review",
			})
		},
		"welcome": func(l string) error {
			return m.SendWelcome(t.Context(), "to@example.com", l, mailer.WelcomeData{
				WorkspaceName: "Acme", WorkspaceURL: "https://example.com/acme",
			})
		},
	}

	// Every embedded set, then the fallbacks: "" is the empty-locale
	// (unknown-user) fallback and "zz" a language with no set. When nb is
	// embedded, "nb-NO" exercises BCP-47 normalization to its set.
	locales := append(slices.Clone(embedded), "", "zz")
	if slices.Contains(embedded, "nb") {
		locales = append(locales, "nb-NO")
	}
	for _, locale := range locales {
		for name, send := range sends {
			t.Run(name+"/"+locale, func(t *testing.T) {
				require.NoError(t, send(locale))
				msg := sender.last()
				assert.NotEmpty(t, msg.Subject)
				assert.NotEmpty(t, msg.Body)
				// Every Go template token must have been executed.
				assert.NotContains(t, msg.Subject, "{{")
				assert.NotContains(t, msg.Body, "{{.")
				// No KBF inline-markup tokens may leak from a stale catalog.
				assert.NotContains(t, msg.Body, "{=m")
			})
		}
	}
}

// The address of a link stays inside its href, and only a web address is one.
func TestLinkAddress(t *testing.T) {
	m, err := mailer.New(&recordingSender{})
	require.NoError(t, err)
	for address, want := range map[string]string{
		"https://bowrain.test/join/c0de":     "https://bowrain.test/join/c0de",
		"http://localhost:8080/a?b=1&c=2":    "http://localhost:8080/a?b=1&amp;c=2",
		`https://bowrain.test/a?b="c"&d=<e>`: "https://bowrain.test/a?b=&#34;c&#34;&amp;d=&lt;e&gt;",
		"mailto:ada@fernwell.test":           "",
		"ftp://bowrain.test/a":               "",
		"/join/c0de":                         "",
	} {
		html, err := m.RenderInvite("", mailer.InviteData{WorkspaceName: "Fernwell", JoinURL: address})
		require.NoError(t, err)
		assert.Contains(t, html, `href="`+want+`"`, address)
	}
}

// A notification whose address is no web address is sent without its button.
func TestNotificationWithoutAWebAddressHasNoButton(t *testing.T) {
	m, err := mailer.New(&recordingSender{})
	require.NoError(t, err)
	html, err := m.RenderNotification("", mailer.NotificationData{
		Title: "Quality gate failed", ActionURL: "ftp://bowrain.test/a", ActionLabel: "Review Issues",
	})
	require.NoError(t, err)
	assert.Contains(t, html, "Quality gate failed")
	assert.NotContains(t, html, "Review Issues")
}

// Every email a person can turn off holds the link to the page that does it.
func TestSwitchLink(t *testing.T) {
	m, err := mailer.New(&recordingSender{})
	require.NoError(t, err)
	const page = "https://bowrain.test/acme/user-settings?show=emails"
	for name, render := range map[string]func(locale string) (string, error){
		"review request": func(l string) (string, error) {
			return m.RenderReviewRequest(l, mailer.ReviewRequestData{SettingsURL: page})
		},
		"task": func(l string) (string, error) {
			return m.RenderTaskAssigned(l, mailer.TaskAssignedData{SettingsURL: page})
		},
		"one failed job": func(l string) (string, error) {
			return m.RenderJobFailed(l, mailer.JobFailedData{SettingsURL: page})
		},
		"failed jobs": func(l string) (string, error) {
			return m.RenderJobFailures(l, mailer.JobFailuresData{SettingsURL: page})
		},
		"notification": func(l string) (string, error) {
			return m.RenderNotification(l, mailer.NotificationData{SettingsURL: page, ActionURL: "https://bowrain.test/acme"})
		},
		"notification with no button": func(l string) (string, error) {
			return m.RenderNotification(l, mailer.NotificationData{SettingsURL: page})
		},
	} {
		html, err := render("en")
		require.NoError(t, err, name)
		assert.Contains(t, html, `href="`+page+`"`, name)
	}
}

func TestSendProjectClaim(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	require.NoError(t, m.SendProjectClaim(t.Context(), "ada@fernwell.test", "", mailer.ProjectClaimData{ClaimURL: "https://bowrain.test/claim/clm_1"}))

	msg := sender.last()
	assert.Equal(t, "Your project on Bowrain is ready", msg.Subject)
	assert.Contains(t, msg.Body, `href="https://bowrain.test/claim/clm_1"`)
	assert.Contains(t, msg.Body, "Open the project")
}
