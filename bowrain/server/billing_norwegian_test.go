package server

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
)

func TestInNorwegian(t *testing.T) {
	for _, c := range []struct {
		country, locale string
		want            bool
	}{
		{"NO", "", true},
		{"NO", "en", true},
		{"", "nb", true},
		{"SE", "nb-NO", true},
		{"", "nn", true},
		{"", "no", true},
		{"SE", "en-NO", false},
		{"SE", "sv", false},
		{"", "", false},
	} {
		assert.Equal(t, c.want, inNorwegian(c.country, c.locale), "%+v", c)
	}
}

func TestNorwegianForm(t *testing.T) {
	at := time.Date(2027, time.January, 2, 9, 5, 0, 0, time.UTC)
	assert.Equal(t, "2. januar 2027", norwegianForm.day(at))
	assert.Equal(t, "31. desember 2027", norwegianForm.day(time.Date(2027, time.December, 31, 23, 0, 0, 0, time.UTC)))
	assert.Equal(t, "2. januar 2027 kl. 09.05 UTC", norwegianForm.moment(at))
	assert.Equal(t, "1\u00a0000\u00a0000", norwegianForm.number(1_000_000))
	assert.Equal(t, "49\u00a0USD", norwegianForm.money(4900, "usd"))
	assert.Equal(t, "49\u00a0USD", norwegianForm.money(4900, ""))
	assert.Equal(t, "61,25\u00a0USD", norwegianForm.money(6125, "usd"))
	assert.Equal(t, "1\u00a0250,05\u00a0kr", norwegianForm.money(125005, "nok"))
	assert.Equal(t, "0,05\u00a0EUR", norwegianForm.money(5, "eur"))
}

// reads sets the language of the owner.
func (b buyer) reads(t *testing.T, locale string) {
	t.Helper()
	owner, err := (&ownerEmailResolver{authStore: b.AuthStore}).owner(t.Context(), b.w["id"].(string))
	require.NoError(t, err)
	owner.Locale = locale
	require.NoError(t, b.AuthStore.UpdateUser(t.Context(), owner))
}

// The emails about a purchase have the text in Norwegian for a customer with an address in
// Norway, and for a reader of Norwegian. Everybody else gets them without it.
func TestBillingEmailsInNorwegian(t *testing.T) {
	for name, c := range map[string]struct {
		country, locale string
		want            bool
	}{
		"an address in Norway":     {"NO", "", true},
		"a reader of Norwegian":    {"", "nb", true},
		"an address elsewhere":     {"SE", "sv", false},
		"an address not in Stripe": {"", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			b := newCustomer(t)
			b.live.SetCountry(c.country)
			b.openPayment(t)
			b.w = b.onboard(t, b.admin, "fernwell")
			b.reads(t, c.locale)
			// next returns the text of the only email about billing since the last call.
			next := func(subject string) string {
				t.Helper()
				sent := b.mails.messages()
				var bodies []string
				for _, m := range sent {
					if !strings.HasPrefix(m.subject, "Welcome") {
						assert.Contains(t, m.subject, subject)
						bodies = append(bodies, m.body)
					}
				}
				require.Len(t, bodies, 1, subject)
				b.mails.mu.Lock()
				b.mails.msgs = nil
				b.mails.mu.Unlock()
				assert.NotContains(t, bodies[0], "{{")
				return bodies[0]
			}
			check := func(body string, texts ...string) {
				t.Helper()
				_, section, ok := strings.Cut(body, "På norsk")
				assert.Equal(t, c.want, ok)
				if !c.want {
					assert.NotContains(t, body, `lang="nb"`)
					return
				}
				for _, text := range texts {
					assert.Contains(t, section, text)
				}
			}
			today := norwegianDay(time.Now())

			b.sub = b.startTrial(t, b.w)
			check(next("trial has started"), "prøveperiode", today, norwegianDay(time.Now().AddDate(0, 0, billing.DefaultTrialDays)), "49\u00a0USD")

			invoice := b.renew(t, 0)
			check(next("subscription has started"), "Du har startet abonnementet", norwegianMoney(b.paid(invoice), "usd"))

			check(b.remind(t, 5)[0].body, "løper fortsatt", "49\u00a0USD")
			next("subscription is running")

			b.pay(t, b.w, b.live, packForm)
			check(next("You bought AI credits"), "1\u00a0000\u00a0000", "15\u00a0USD")

			for _, p := range b.purchases(t) {
				b.withdraw(t, p)
				check(next("We received your withdrawal"), "Vi har mottatt meldingen din", "Du får tilbake", today+" kl. ")
			}
		})
	}
}
