package host

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/rulesview"
)

// guests is the form of "client" that a rule asking for "guest" offers.
var guests = profile.FormOffer{Word: "client", Form: "clients", Replacement: "guests"}

// clientProject writes a project whose docs are about clients, and suggests a
// rule on the word, or on the words given, as an assistant does.
func clientProject(t *testing.T, app *App, name string, avoid ...string) (root string, suggested ContextOperation) {
	t.Helper()
	if len(avoid) == 0 {
		avoid = []string{"client"}
	}
	root = t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "docs"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "kapi.yaml"), []byte("version: v1\nid: "+projectIDFor(name)+"\nname: "+name+`
defaults:
  source_language: en
collections:
  - name: docs
    source_only: true
    content:
      - path: "docs/*.md"
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "docs/a.md"), []byte("Ask the client.\n\nTwo clients wait.\n"), 0o600))
	return root, suggestRule(t, app, root, "guest", avoid...)
}

func suggestRule(t *testing.T, app *App, root, term string, avoid ...string) ContextOperation {
	t.Helper()
	op, err := app.RecordContextObservation(t.Context(), ContextObserveRequest{
		Actor: agentIn("s1"), Project: recipeOf(root), Term: term, InsteadOf: avoid,
	})
	require.NoError(t, err)
	return op
}

// termForms are the forms of each term of the project, "exact" after those of a
// term whose list is complete.
func termForms(t *testing.T, app *App, root string) map[string]string {
	t.Helper()
	w, err := app.Projector(t.Context(), root)
	require.NoError(t, err)
	concepts, err := w.Terms().Concepts(t.Context())
	require.NoError(t, err)
	out := map[string]string{}
	for _, c := range concepts {
		for _, term := range c.Terms {
			forms := term.Forms
			if term.Exact {
				forms = append(forms, "exact")
			}
			out[term.Text] = strings.Join(forms, " ")
		}
	}
	return out
}

// failing are the words that the check says to write in place of those that fail.
func failing(report check.Report) []string {
	out := []string{}
	for _, d := range report.Findings {
		if d.Rule == "terms.vocabulary" && d.Fails {
			out = append(out, strings.Split(d.Suggestion, `"`)[1])
		}
	}
	return out
}

func TestDecideRules_OffersForms(t *testing.T) {
	app, _ := contextOpsApp(t)
	root, op := clientProject(t, app, "formoffer")
	view, err := app.DecideRules(t.Context(), RulesRequest{Project: recipeOf(root)})
	require.NoError(t, err)
	d := decisionFor(t, view, op.ID)
	require.NotNil(t, d.Also)
	assert.Equal(t, []profile.FormOffer{guests}, d.Also.Forms)
	assert.Equal(t, `If you keep it: "client" becomes a finding in 1 block. Applies to the whole project.`, d.Consequence)
	assert.Equal(t, d.Consequence, view.Consequence(d, -1, "", []profile.FormOffer{}).Consequence)

	var text bytes.Buffer
	require.NoError(t, view.FormatText(&text))
	assert.Contains(t, text.String(), "  Write guest, not client.\n  Also: clients → guests\n"+
		"  If you keep it: \"client\" or \"clients\" becomes a finding in 2 blocks. Applies to the whole project.\n")
	assert.Contains(t, text.String(), "--only-word keeps a rule without the forms")

	// A form that is a word of another suggestion is asked about there.
	suggestRule(t, app, root, "visitors", "clients")
	view, err = app.DecideRules(t.Context(), RulesRequest{Project: recipeOf(root)})
	require.NoError(t, err)
	assert.Nil(t, decisionFor(t, view, op.ID).Also)
}

// A person accepts only the forms they were shown. What an answer without them
// records is the rule on the word alone, with the offer still open.
func TestDecideRule_Forms(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answer  rulesview.FormAnswer
		terms   map[string]string
		failing []string
	}{
		{"an answer without the field", rulesview.FormAnswer{}, map[string]string{"client": "", "guest": ""}, []string{"guest"}},
		{"with the form that was shown", rulesview.FormAnswer{Forms: []profile.FormOffer{guests}}, map[string]string{"client": "clients", "guest": "guests"}, []string{"guest", "guests"}},
		{"with every form left out", rulesview.FormAnswer{Exact: true}, map[string]string{"client": "exact", "guest": ""}, []string{"guest"}},
		{"with a form of no word of the rule", rulesview.FormAnswer{Forms: []profile.FormOffer{{Word: "client", Form: "customers"}}}, map[string]string{"client": "", "guest": ""}, []string{"guest"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := contextOpsApp(t)
			root, op := clientProject(t, app, "formanswer")
			res, err := app.DecideRule(t.Context(), RuleDecideRequest{Actor: person, Project: recipeOf(root), ID: op.ID, Answer: RuleAnswerKeep, Forms: tc.answer})
			require.NoError(t, err)
			require.Len(t, res.Review.Kept, 1)
			assert.Equal(t, tc.terms, termForms(t, app, root))
			assert.Equal(t, tc.failing, failing(checkWith(t, app, root)))

			var text bytes.Buffer
			require.NoError(t, res.Review.FormatText(&text))
			assert.Equal(t, len(tc.answer.Forms) > 0 && tc.terms["client"] == "clients", strings.Contains(text.String(), "  Also: clients → guests\n"), text.String())
		})
	}
}

func TestDecideContextReview_Forms(t *testing.T) {
	keep := func(t *testing.T, change func(*ContextReviewRequest, ContextOperation)) (map[string]string, error) {
		t.Helper()
		app, _ := contextOpsApp(t)
		root, op := clientProject(t, app, "formreview")
		req := ContextReviewRequest{Actor: person, Project: recipeOf(root)}
		change(&req, op)
		_, err := app.DecideContextReview(t.Context(), req)
		return termForms(t, app, root), err
	}
	t.Run("a command that lists the forms keeps them", func(t *testing.T) {
		got, err := keep(t, func(r *ContextReviewRequest, op ContextOperation) { r.Keep, r.WithForms = []string{op.ID}, true })
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"client": "clients", "guest": "guests"}, got)
	})
	t.Run("with another word to write", func(t *testing.T) {
		got, err := keep(t, func(r *ContextReviewRequest, op ContextOperation) {
			r.Keep, r.WithForms, r.Replacement = []string{op.ID}, true, "visitor"
		})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"client": "clients", "visitor": "visitors"}, got)
	})
	t.Run("everything a session suggested", func(t *testing.T) {
		got, err := keep(t, func(r *ContextReviewRequest, _ ContextOperation) {
			r.Keep, r.Session, r.WithForms = []string{ContextReviewAll}, "s1", true
		})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"client": "clients", "guest": "guests"}, got)
	})
	t.Run("only the word", func(t *testing.T) {
		got, err := keep(t, func(r *ContextReviewRequest, op ContextOperation) { r.Keep, r.OnlyWord = []string{op.ID}, true })
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"client": "exact", "guest": ""}, got)
	})
	t.Run("a caller that lists no forms", func(t *testing.T) {
		got, err := keep(t, func(r *ContextReviewRequest, op ContextOperation) { r.Keep = []string{op.ID} })
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"client": "", "guest": ""}, got)
	})
	t.Run("one side of a disagreement", func(t *testing.T) {
		app, _ := contextOpsApp(t)
		root, _ := clientProject(t, app, "formchoice")
		other := suggestRule(t, app, root, "customer", "client")
		_, err := app.DecideContextReview(t.Context(), ContextReviewRequest{Actor: person, Project: recipeOf(root), Choose: other.ID, WithForms: true})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"client": "clients", "customer": "customers"}, termForms(t, app, root))
	})
}

func TestDecideContextReview_OnlyWordOfARule(t *testing.T) {
	app, _ := contextOpsApp(t)
	root, op := clientProject(t, app, "formrule")
	req := ContextReviewRequest{Actor: person, Project: recipeOf(root), Keep: []string{op.ID}, WithForms: true}
	_, err := app.DecideContextReview(t.Context(), req)
	require.NoError(t, err)
	req.WithForms, req.OnlyWord = false, true
	_, err = app.DecideContextReview(t.Context(), req)
	require.ErrorContains(t, err, "is a rule already")

	// Setting the rule aside takes its words out with their forms.
	_, err = app.DecideContextReview(t.Context(), ContextReviewRequest{Actor: person, Project: recipeOf(root), Drop: []string{op.ID}})
	require.NoError(t, err)
	assert.NotContains(t, termForms(t, app, root), "client")
	assert.Empty(t, failing(checkWith(t, app, root)))

	// The same suggestion offers them again.
	rule, _ := op.Rule()
	assert.Equal(t, optypes.SubjectTerm, op.Subject.Kind)
	assert.Empty(t, rule.WordForms, "a suggestion has no form that a person accepted")
}

// Whoever records a suggestion reads the other forms that the person is asked
// about. They are no part of the suggestion.
func TestWithAskedForms(t *testing.T) {
	app, _ := contextOpsApp(t)
	root, op := clientProject(t, app, "askedforms")
	asked := app.WithAskedForms(t.Context(), recipeOf(root), op)
	assert.Equal(t, []profile.FormOffer{guests}, asked.AlsoAsked)
	var text bytes.Buffer
	require.NoError(t, asked.FormatText(&text))
	assert.Contains(t, text.String(), "\n  The person is also asked about: clients → guests.\n")
	asked.Actor = person
	assert.Equal(t, "You are also asked about: clients → guests.", asked.askedLine())

	recorded, err := app.ContextSubject(t.Context(), recipeOf(root), op.ID)
	require.NoError(t, err)
	assert.Empty(t, recorded.Subject.Term.WordForms)

	// A form that is a word of a rule already is asked about there.
	suggestRule(t, app, root, "visitors", "clients")
	assert.Empty(t, app.WithAskedForms(t.Context(), recipeOf(root), op).AlsoAsked)
	name := suggestRule(t, app, root, "Quickcast", "Quick cast")
	assert.Empty(t, app.WithAskedForms(t.Context(), recipeOf(root), name).AlsoAsked)
}

// A note that lists the plural too, or the plural alone, asks the same question as
// one with the word.
func TestDecideRules_AWordAndItsPlural(t *testing.T) {
	for name, avoid := range map[string][]string{
		"both": {"client", "clients"}, "the plural first": {"clients", "client"}, "the plural alone": {"clients"},
	} {
		t.Run(name, func(t *testing.T) {
			app, _ := contextOpsApp(t)
			root, op := clientProject(t, app, "wordandplural", avoid...)
			assert.Equal(t, []string{"client"}, op.Subject.Term.AllForms())
			assert.Equal(t, []profile.FormOffer{guests}, op.Subject.Term.WordForms)
			assert.Empty(t, app.WithAskedForms(t.Context(), recipeOf(root), op).AlsoAsked, "the suggestion lists the plural itself")

			view, err := app.DecideRules(t.Context(), RulesRequest{Project: recipeOf(root)})
			require.NoError(t, err)
			d := decisionFor(t, view, op.ID)
			assert.Equal(t, "Write guest, not client.", d.Sentence)
			require.NotNil(t, d.Also)
			assert.Equal(t, []profile.FormOffer{guests}, d.Also.Forms)

			_, err = app.DecideContextReview(t.Context(), ContextReviewRequest{Actor: person, Project: recipeOf(root), Keep: []string{op.ID}, WithForms: true})
			require.NoError(t, err)
			assert.Equal(t, map[string]string{"client": "clients", "guest": "guests"}, termForms(t, app, root))
			assert.Equal(t, []string{"guest", "guests"}, failing(checkWith(t, app, root)))
		})
	}

	app, _ := contextOpsApp(t)
	root, op := clientProject(t, app, "pluralforplural")
	plural := suggestRule(t, app, root, "visitors", "clients")
	assert.Equal(t, []string{"clients"}, plural.Subject.Term.AllForms(), "a plural for a plural is right")
	assert.Equal(t, "guest", op.Subject.Term.Replacement)
}

// The log can have a suggestion of an earlier version or of another computer, with
// the word and its plural as two words.
func TestDecideRules_ARecordWithAWordAndItsPlural(t *testing.T) {
	record := func(t *testing.T, app *App, root string) string {
		t.Helper()
		s, err := app.contextOps(t.Context(), recipeOf(root))
		require.NoError(t, err)
		r, err := s.ledger.Append(t.Context(), s.stamp(contextop.Record{
			Actor: agentIn("s2"), Kind: contextop.KindObserve,
			Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{Term: "customer", Forms: []string{"customers"}, Replacement: "visitor"}},
		}, nil))
		require.NoError(t, err)
		return r.ID
	}
	customers := profile.FormOffer{Word: "customer", Form: "customers", Replacement: "visitors"}
	for name, tc := range map[string]struct {
		answer rulesview.FormAnswer
		forms  string
	}{
		"with the plural":    {rulesview.FormAnswer{Forms: []profile.FormOffer{customers}}, "customers"},
		"not mentioned":      {rulesview.FormAnswer{}, "customers"},
		"without the plural": {rulesview.FormAnswer{Exact: true}, "exact"},
	} {
		t.Run(name, func(t *testing.T) {
			app, _ := contextOpsApp(t)
			root, _ := clientProject(t, app, "olderrecord")
			require.NoError(t, os.WriteFile(filepath.Join(root, "docs/b.md"), []byte("Two customers and a customer.\n"), 0o600))
			id := record(t, app, root)

			view, err := app.DecideRules(t.Context(), RulesRequest{Project: recipeOf(root)})
			require.NoError(t, err)
			d := decisionFor(t, view, id)
			assert.Equal(t, "Write visitor, not customer.", d.Sentence)
			require.NotNil(t, d.Also)
			assert.Equal(t, []profile.FormOffer{customers}, d.Also.Forms)

			var use []string
			for _, f := range checkWith(t, app, root).Findings {
				if f.Suggested && strings.Contains(f.Suggestion, "visitor") {
					use = append(use, strings.Split(f.Suggestion, `"`)[1])
				}
			}
			assert.ElementsMatch(t, []string{"visitor", "visitors"}, use, "while the suggestion waits, the check reports each word with its own replacement")

			_, err = app.DecideRule(t.Context(), RuleDecideRequest{Actor: person, Project: recipeOf(root), ID: id, Answer: RuleAnswerKeep, Forms: tc.answer})
			require.NoError(t, err)
			got := termForms(t, app, root)
			assert.Equal(t, tc.forms, got["customer"])
			assert.NotContains(t, got, "customers", "the plural is no term of its own")
		})
	}
}
