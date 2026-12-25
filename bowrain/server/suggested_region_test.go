package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/terms/termtypes"
)

var globexRegion = platauth.CoordinateFilter{"brand": "globex"}

// entryOf is the entry of the queue that a write op would be.
func entryOf(op string) queueEntry {
	return queueEntry{ID: op, Term: &queueTerm{Item: contextop.ItemRef{Kind: contextop.ItemOp, ID: op}}}
}

// definition is what the concept says now.
func (p *proposedOn) definition(t *testing.T) string {
	t.Helper()
	cp, _, err := p.tb.GetConcept(t.Context(), p.cid)
	require.NoError(t, err)
	return cp.Definition
}

// warnsEarly suggests another definition for the concept as a translator, with
// what beside puts, and returns the write's id.
func (p *proposedOn) warnsEarly(t *testing.T, who principalKind, beside ...termtypes.Concept) string {
	t.Helper()
	cp, _, err := p.tb.GetConcept(t.Context(), p.cid)
	require.NoError(t, err)
	cp.Definition = "a sentence that warns early"
	return suggestWrite(t, p.matrixEnv, p.f, who, projector.TermsChange{PutConcepts: append([]termtypes.Concept{cp}, beside...)})
}

// The card of a suggestion that also touches a point outside the member's
// region offers them no answer, and the deck takes none. A member who decides
// at every point is offered it.
func TestSuggestedTerm_TheCardOffersWhatTheMemberDecides(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.scopeTo(t, acmeRegion)
	for _, project := range []string{p.f.A, p.f.B} {
		p.manages(t, matrixManager, project, acmeRegion)
	}
	dock := termtypes.Concept{ID: "mx-dock", ProjectID: p.f.A, Terms: enTerm("mx dock")}
	dock.ScopeToPoint("", globexRegion)
	op := p.warnsEarly(t, pTranslator, dock)
	logged := p.loggedOps(t, p.f)

	card, _ := suggestedCard(t, p.matrixEnv, p.f, pManager, entryOf(op))
	assert.Equal(t, []string{deckActionLater}, card.Actions)
	for _, action := range []string{deckActionKeep, deckActionReject} {
		refusedDecision(t, p.matrixEnv, p.f, pManager, answerTo(card, action), http.StatusForbidden, deckCodeNotOffered)
	}
	corrected := answerTo(card, deckActionKeep)
	corrected.Text = "alarm"
	refusedDecision(t, p.matrixEnv, p.f, pManager, corrected, http.StatusForbidden, deckCodeNotOffered)
	assert.Equal(t, logged, p.loggedOps(t, p.f), "a refused decision records nothing")

	_, out := answerSuggested(t, p.matrixEnv, p.f, pAdmin, entryOf(op), deckActionKeep)
	assert.Equal(t, deckOutcomeKept, out.Outcome)
	assert.Equal(t, "a sentence that warns early", p.definition(t))
	assert.Empty(t, suggestedIn(t, p.matrixEnv, p.f, pAdmin, ""))
}

// The answer to a card is refused when the term has moved since the card was
// read, and the fresh card offers what the member decides now.
func TestSuggestedTerm_MovedSinceTheCardWasRead(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.scopeTo(t, acmeRegion)
	for _, project := range []string{p.f.A, p.f.B} {
		p.manages(t, matrixManager, project, acmeRegion)
	}
	op := p.warnsEarly(t, pTranslator)
	card, _ := suggestedCard(t, p.matrixEnv, p.f, pManager, entryOf(op))
	require.Equal(t, []string{deckActionKeep, deckActionReject, deckActionLater}, card.Actions)

	p.scopeTo(t, globexRegion)
	fresh := refusedDecision(t, p.matrixEnv, p.f, pManager, answerTo(card, deckActionKeep), http.StatusConflict, deckCodeStale)
	assert.Equal(t, []string{deckActionLater}, fresh.Actions)
	refusedDecision(t, p.matrixEnv, p.f, pManager, answerTo(card, deckActionReject), http.StatusForbidden, deckCodeNotOffered)
	assert.Equal(t, "a sentence that warns", p.definition(t))
	assert.Len(t, suggestedIn(t, p.matrixEnv, p.f, pAdmin, ""), 1)
}

// Under a policy that asks a second person, the member who issued a tool's
// token reviews its term and does not decide it, wherever their own rights
// reach. A peer decides.
func TestSuggestedTerm_AToolsIssuerReviewsWhereverTheyReach(t *testing.T) {
	for name, tc := range map[string]struct {
		issuer string
		point  platauth.CoordinateFilter
		status int
		want   string
	}{
		"in their region":      {matrixManager, acmeRegion, http.StatusOK, `{"outcome":"self_reviewed"}`},
		"in another region":    {matrixManager, globexRegion, http.StatusOK, `{"outcome":"self_reviewed"}`},
		"who manages no terms": {matrixTranslator, acmeRegion, http.StatusAccepted, `"status":"suggested"`},
	} {
		t.Run(name, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDWarn, func(*matrixFixture) string { return "" })
			p.scopeTo(t, tc.point)
			for _, project := range []string{p.f.A, p.f.B} {
				p.manages(t, matrixManager, project, acmeRegion)
			}
			_, token, err := p.s.Services.Auth.CreateAPIToken(t.Context(), service.APITokenSpec{
				UserID: tc.issuer, WorkspaceID: "test-ws", Name: "issued", ToolName: p.toolName,
			})
			require.NoError(t, err)
			p.bearer[pTool] = token
			op := p.warnsEarly(t, pTool)

			status, raw := p.send(t, p.users[tc.issuer], p.f, http.MethodPost, "/api/v1/test/"+p.f.A+"/terms/suggestions/"+op+"/keep", nil)
			assert.Equal(t, tc.status, status)
			assert.Contains(t, string(raw), tc.want)
			assert.Equal(t, "a sentence that warns", p.definition(t), "a peer decides it")
			assert.Len(t, suggestedIn(t, p.matrixEnv, p.f, pAdmin, ""), 1)
			_, out := answerSuggested(t, p.matrixEnv, p.f, pAdmin, entryOf(op), deckActionKeep)
			assert.Equal(t, deckOutcomeKept, out.Outcome)
			assert.Equal(t, "a sentence that warns early", p.definition(t))
		})
	}
}
