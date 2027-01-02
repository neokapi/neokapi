package mailer_test

import (
	"bytes"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/mailer"
)

var (
	endOfText = regexp.MustCompile(`</(p|h2|h3)>`)
	markup    = regexp.MustCompile(`<!--.*?-->|<[^>]+>`)
)

// norwegianSection returns the markup of the section in Norwegian, which is the last one
// before the footer, or "" without one.
func norwegianSection(body string) string {
	_, after, ok := strings.Cut(body, `lang="nb"`)
	if !ok {
		return ""
	}
	section, _, _ := strings.Cut("<"+after, "© Bowrain")
	return section
}

// linesOf returns the paragraphs and the headings of a piece of markup, as a reader has them.
func linesOf(markupText string) []string {
	var out []string
	for line := range strings.Lines(markup.ReplaceAllString(endOfText.ReplaceAllString(markupText, "\n"), "")) {
		if line = strings.TrimSpace(html.UnescapeString(line)); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// The section in Norwegian is a legal text. testdata/norwegian has the expected wording of
// each email, with the fields of its data.
func TestNorwegianSection(t *testing.T) {
	sender := &recordingSender{}
	m, err := mailer.New(sender)
	require.NoError(t, err)

	inNorwegian := func(kind string) mailer.PurchaseData {
		d := purchase(kind)
		d.BoughtOn, d.TrialEnds, d.WithdrawUntil = "11. januar 2027", "24. januar 2027", "25. januar 2027"
		d.Credits, d.Amount, d.Price, d.WithdrawnAt = "1 000 000", "75 USD", "49 USD", "14. januar 2027 kl. 09.30 UTC"
		return d
	}
	running := mailer.SubscriptionRunningData{
		WorkspaceName: `Acme & "Co" <Ltd>`, Plan: "Team", Price: "$49", NextPayment: "July 11, 2027",
		BillingURL: "https://app.example.com/acme/settings/billing",
	}
	runningInNorwegian := running
	runningInNorwegian.Price, runningInNorwegian.NextPayment = "49 USD", "11. juli 2027"

	type email struct {
		norwegian any
		send      func(with bool) error
	}
	emails := map[string]email{
		"subscription-running": {runningInNorwegian, func(with bool) error {
			d := running
			if with {
				d.Norwegian = &runningInNorwegian
			}
			return m.SendSubscriptionRunning(t.Context(), "dana@example.com", "en", d)
		}},
	}
	for _, kind := range []string{"trial", "plan", "credit_pack"} {
		values := inNorwegian(kind)
		data := func(with bool) mailer.PurchaseData {
			d := purchase(kind)
			if with {
				d.Norwegian = &values
			}
			return d
		}
		name := strings.ReplaceAll(kind, "_", "-")
		emails["purchase-"+name] = email{values, func(with bool) error {
			return m.SendPurchase(t.Context(), "dana@example.com", "en", data(with))
		}}
		emails["withdrawal-"+name] = email{values, func(with bool) error {
			return m.SendWithdrawal(t.Context(), "dana@example.com", "en", data(with))
		}}
	}

	for name, e := range emails {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, e.send(false))
			plain := sender.last().Body
			assert.Empty(t, norwegianSection(plain))
			assert.NotContains(t, plain, "norsk")

			require.NoError(t, e.send(true))
			body := sender.last().Body
			section := norwegianSection(body)
			assert.Contains(t, section, `translate="no"`)

			text, err := os.ReadFile(filepath.Join("testdata", "norwegian", name+".txt"))
			require.NoError(t, err)
			var want bytes.Buffer
			require.NoError(t, template.Must(template.New(name).Parse(string(text))).Execute(&want, e.norwegian))
			assert.Equal(t, strings.Split(strings.TrimSpace(want.String()), "\n"), linesOf(section))

			assert.NotContains(t, body, "<Ltd>", "a name is escaped in both languages")
			if strings.Contains(string(text), "{{.WorkspaceName}}") {
				assert.Contains(t, section, "Acme &amp; &#34;Co&#34; &lt;Ltd&gt;")
			}

			before, _, _ := strings.Cut(body, "På norsk")
			assert.Subset(t, linesOf(before), linesOf(strings.Split(plain, "© Bowrain")[0]), "the text in English stays")
		})
	}
}
