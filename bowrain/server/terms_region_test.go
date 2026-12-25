package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// limitedTo gives the workspace admin the project-admin role in both projects,
// in one region of them.
func (p *proposedOn) limitedTo(t *testing.T, region platauth.CoordinateFilter) {
	t.Helper()
	for _, project := range []string{p.f.A, p.f.B} {
		p.manages(t, matrixAdmin, project, region)
	}
}

// decidersIn leaves no member besides the owner who decides a term outside the
// region: the admin as in limitedTo, and the manager of project A.
func (p *proposedOn) decidersIn(t *testing.T, region platauth.CoordinateFilter) {
	t.Helper()
	p.limitedTo(t, region)
	p.manages(t, matrixManager, p.f.A, region)
}

// answerByRoute keeps or drops the suggestion op of project A as who, on the
// route of the suggestions themselves.
func (p *proposedOn) answerByRoute(t *testing.T, who principalKind, op, answer string) (int, suggestedAnswer) {
	t.Helper()
	status, raw := p.send(t, who, p.f, http.MethodPost, "/api/v1/test/"+p.f.A+"/terms/suggestions/"+op+"/"+answer, nil)
	var out suggestedAnswer
	if len(raw) > 0 {
		require.NoError(t, json.Unmarshal(raw, &out), string(raw))
	}
	return status, out
}

// A member who manages the terms of one region changes a term there, and
// suggests a change to a term of another. It is the same on every way a change
// comes in.
func TestTermsWrite_ALimitToARegion(t *testing.T) {
	const changed = "a sentence that warns early"
	// Each way changes what the term alert says, as the workspace admin, and
	// returns what the answer says of a term outside their region.
	ways := map[string]func(t *testing.T, p *proposedOn, within bool){
		"the concept route": func(t *testing.T, p *proposedOn, within bool) {
			held, _, err := p.tb.GetConcept(t.Context(), p.cid)
			require.NoError(t, err)
			status, raw := p.send(t, pAdmin, p.f, http.MethodPatch, "/api/v1/test/concepts/"+p.cid,
				json.RawMessage(conceptSave(t, held, func(c *termtypes.Concept) { c.Definition = changed })))
			if within {
				assert.Equal(t, http.StatusOK, status, string(raw))
				return
			}
			assert.Equal(t, http.StatusAccepted, status, string(raw))
			assert.Contains(t, string(raw), string(optypes.StatusSuggested))
		},
		"a push": func(t *testing.T, p *proposedOn, within bool) {
			op := p.changeOf(t, changed)
			accepted, raw := p.pushOps(t, pAdmin, p.f, p.f.A, "mxregion", op)
			require.True(t, accepted, raw)
			status, body, _ := strings.Cut(raw, " ")
			if within {
				assert.Equal(t, "204", status, body)
				return
			}
			require.Equal(t, "200", status, body)
			var out ContextObjectsPushResponse
			require.NoError(t, json.Unmarshal([]byte(body), &out))
			assert.Equal(t, []string{"alert"}, out.OutsideRegion)
			assert.Empty(t, out.LeftToReview)
			assert.Nil(t, out.Terms)
		},
		"a push with content": func(t *testing.T, p *proposedOn, _ bool) {
			require.Less(t, p.commitOps(t, pAdmin, p.f, p.f.A, "mxregion", p.changeOf(t, changed)), 300)
		},
		"a change set": func(t *testing.T, p *proposedOn, within bool) {
			definition := changed
			var cs knowledge.ChangeSet
			p.ask(t, pAdmin, p.f, http.MethodPost, "/changesets", map[string]any{"name": "terms"}, &cs)
			p.ask(t, pAdmin, p.f, http.MethodPost, "/changesets/"+cs.ID+"/ops", map[string]any{
				"op": knowledge.OpConceptUpdate, "payload": knowledge.ConceptUpdatePayload{ConceptID: p.cid, Definition: &definition},
			}, nil)
			status, raw := p.send(t, pAdmin, p.f, http.MethodPost, "/api/v1/test/changesets/"+cs.ID+"/merge", nil)
			if within {
				require.Equal(t, http.StatusOK, status, string(raw))
				return
			}
			require.Equal(t, http.StatusForbidden, status, string(raw))
			var refused ErrorResponse
			require.NoError(t, json.Unmarshal(raw, &refused))
			assert.Equal(t, codeMergeSuggests, refused.Code)
			for _, project := range []string{p.f.A, p.f.B} {
				assert.NotContains(t, string(raw), project)
			}
			assert.Empty(t, suggestedIn(t, p.matrixEnv, p.f, pOwner, ""), "a merge that does not take effect records nothing")

			// It stays open for a member who decides its terms.
			p.ask(t, pAdmin, p.f, http.MethodGet, "/changesets/"+cs.ID, nil, &cs)
			assert.Equal(t, knowledge.ChangeSetDraft, cs.Status)
			p.ask(t, pOwner, p.f, http.MethodPost, "/changesets/"+cs.ID+"/merge", nil, nil)
			assert.Equal(t, changed, p.definition(t))
		},
	}
	for way, change := range ways {
		for name, tc := range map[string]struct {
			// here is the region of the member in project A, which the change
			// comes in through. In project B it is always acme.
			here, point platauth.CoordinateFilter
			within      bool
		}{
			"a term of the region":                    {acmeRegion, acmeRegion, true},
			"a term of another region":                {acmeRegion, globexRegion, false},
			"a term of the whole project":             {acmeRegion, nil, false},
			"no limit here, a term of the region":     {nil, acmeRegion, true},
			"no limit here, a term of another region": {nil, globexRegion, false},
		} {
			t.Run(way+"/"+name, func(t *testing.T) {
				p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
				p.scopeTo(t, tc.point)
				p.manages(t, matrixAdmin, p.f.A, tc.here)
				p.manages(t, matrixAdmin, p.f.B, acmeRegion)
				change(t, p, tc.within)
				if way == "a change set" {
					return
				}
				if tc.within {
					assert.Equal(t, changed, p.definition(t))
					assert.Empty(t, suggestedIn(t, p.matrixEnv, p.f, pOwner, ""))
					return
				}
				assert.Equal(t, "a sentence that warns", p.definition(t))
				waits := suggestedIn(t, p.matrixEnv, p.f, pOwner, "")
				require.Len(t, waits, 1, "nothing is lost")
				_, out := answerSuggested(t, p.matrixEnv, p.f, pOwner, waits[0], deckActionKeep)
				assert.Equal(t, deckOutcomeKept, out.Outcome)
				assert.Equal(t, changed, p.definition(t))
			})
		}
	}
}

// changeOf is a write of terms of project A that has the term alert say
// definition.
func (p *proposedOn) changeOf(t *testing.T, definition string) workspace.Op {
	t.Helper()
	held, _, err := p.tb.GetConcept(t.Context(), p.cid)
	require.NoError(t, err)
	next := held
	next.Definition = definition
	change, err := projector.TermsChange{PutConcepts: []termtypes.Concept{next}}.Over(map[string]termtypes.Concept{p.cid: held})
	require.NoError(t, err)
	return newOp(t)(projector.TermsWrite(p.f.KeyA, time.Now(), projector.Origin{By: "apply"}, change))
}

// A change that only a suggestion can come of replaces nothing, so nobody is
// asked about a version somebody saved meanwhile. Both routes of a push know
// what the member manages in the other project.
func TestTermsWrite_ASuggestionAsksForNoChoice(t *testing.T) {
	for route, push := range map[string]func(p *proposedOn, op workspace.Op) int{
		"a push": func(p *proposedOn, op workspace.Op) int {
			_, raw := p.pushOps(t, pAdmin, p.f, p.f.A, "mxregion", op)
			status, _ := strconv.Atoi(strings.Fields(raw)[0])
			return status
		},
		"a push with content": func(p *proposedOn, op workspace.Op) int {
			return p.commitOps(t, pAdmin, p.f, p.f.A, "mxregion", op)
		},
	} {
		t.Run(route, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			p.scopeTo(t, globexRegion)
			p.manages(t, matrixAdmin, p.f.A, nil)
			p.manages(t, matrixAdmin, p.f.B, acmeRegion)
			mine := p.changeOf(t, "a sentence that warns early")
			held, _, err := p.tb.GetConcept(t.Context(), p.cid)
			require.NoError(t, err)
			status, raw := p.send(t, pOwner, p.f, http.MethodPatch, "/api/v1/test/concepts/"+p.cid,
				json.RawMessage(conceptSave(t, held, func(c *termtypes.Concept) { c.Definition = "a loud sound" })))
			require.Equal(t, http.StatusOK, status, string(raw))

			require.Less(t, push(p, mine), 300)
			assert.Equal(t, "a loud sound", p.definition(t))
			assert.Len(t, suggestedIn(t, p.matrixEnv, p.f, pOwner, ""), 1)
		})
	}
}

// Creating a term and linking two ask for the region of each term they touch.
func TestTermsWrite_ANewTermAndALinkAskForTheRegion(t *testing.T) {
	for name, tc := range map[string]struct {
		// at is where the term alert is, and link whether the member links it
		// with a term of their region; otherwise they create a term, which is
		// one of the whole project.
		at     platauth.CoordinateFilter
		link   bool
		within bool
	}{
		"a link in the region":            {acmeRegion, true, true},
		"a link into another":             {globexRegion, true, false},
		"a new term of the whole project": {acmeRegion, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			p.scopeTo(t, tc.at)
			siren := addTerm(t, p.matrixEnv, p.f, pOwner, "", "mx siren", "a loud alert")
			(&proposedOn{matrixEnv: p.matrixEnv, f: p.f, tb: p.tb, cid: siren}).scopeTo(t, acmeRegion)
			p.limitedTo(t, acmeRegion)

			path, body := "/concepts", any(AddConceptRequest{ProjectID: p.f.A, Definition: "a bell", Terms: approvedTerms(map[string]string{"en": "mx bell"})})
			if tc.link {
				path, body = "/concepts/"+siren+"/relations", AddConceptRelationRequest{TargetID: p.cid, RelationType: graph.LabelRelated}
			}
			status, raw := p.send(t, pAdmin, p.f, http.MethodPost, "/api/v1/test"+path, body)
			require.Less(t, status, 300, string(raw))
			assert.Equal(t, !tc.within, status == http.StatusAccepted, "%d %s", status, raw)
			waits := suggestedIn(t, p.matrixEnv, p.f, pOwner, "")
			assert.Equal(t, !tc.within, len(waits) == 1)
		})
	}
}

// So does a term an assistant adds for the member, which is one of the whole
// workspace.
func TestTermsWrite_AnAssistantsTermAsksForTheRegion(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	add := func(term string) {
		t.Helper()
		require.True(t, callTool(t, p.mcpSession(t, pAdmin), "term_add", map[string]any{
			"workspace_id": "test-ws", "terms": []map[string]any{{"term": term, "locale": "en"}},
		}))
	}
	add("mx siren")
	require.Empty(t, suggestedIn(t, p.matrixEnv, p.f, pOwner, ""), "without a limit it takes effect")

	p.manages(t, matrixAdmin, p.f.B, acmeRegion)
	add("mx bell")
	_, held := p.conceptWithTerm(t, "mx bell")
	assert.False(t, held)
	assert.Len(t, suggestedIn(t, p.matrixEnv, p.f, pOwner, ""), 1)
}

// A term that is in effect stays in effect when the rights of the member who
// wrote it are limited later, also after the terms are read from the logs
// again.
func TestTermsWrite_ALaterLimitLeavesWhatIsInEffect(t *testing.T) {
	p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
	p.scopeTo(t, globexRegion)
	p.manages(t, matrixAdmin, p.f.A, nil)
	p.manages(t, matrixAdmin, p.f.B, nil)
	accepted, raw := p.pushOps(t, pAdmin, p.f, p.f.A, "mxregion", p.changeOf(t, "a sentence that warns early"))
	require.True(t, accepted, raw)
	require.Equal(t, "a sentence that warns early", p.definition(t))

	p.limitedTo(t, acmeRegion)
	require.NoError(t, p.s.materializeProjectTerms(t.Context(), p.f.A))
	addTerm(t, p.matrixEnv, p.f, pOwner, p.f.A, "mx quay", "a landing place")
	assert.Equal(t, "a sentence that warns early", p.definition(t))
	assert.Empty(t, suggestedIn(t, p.matrixEnv, p.f, pOwner, ""))
}

// A suggestion's own route asks for the region as its card does: an answer
// from another region stands as a suggestion, and the terms stay as they are.
// Within the region it takes effect.
func TestSuggestedTerm_TheRouteAsksForTheRegion(t *testing.T) {
	const before, after = "a sentence that warns", "a sentence that warns early"
	for answer, want := range map[string]string{"keep": after, "drop": before} {
		for name, point := range map[string]platauth.CoordinateFilter{"in the region": acmeRegion, "in another": globexRegion} {
			t.Run(answer+"/"+name, func(t *testing.T) {
				p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
				p.scopeTo(t, point)
				p.limitedTo(t, acmeRegion)
				op := p.warnsEarly(t, pTranslator)

				status, out := p.answerByRoute(t, pAdmin, op, answer)
				if name == "in the region" {
					assert.Equal(t, http.StatusNoContent, status)
					assert.Equal(t, want, p.definition(t))
					assert.Empty(t, suggestedIn(t, p.matrixEnv, p.f, pOwner, ""))
					return
				}
				assert.Equal(t, http.StatusAccepted, status)
				assert.Equal(t, string(optypes.StatusSuggested), out.Status)
				assert.Equal(t, before, p.definition(t))
				assert.Len(t, suggestedIn(t, p.matrixEnv, p.f, pOwner, ""), 1, "it still waits")
			})
		}
	}
}

// So does the answer to a suggestion that a change waits to settle: a drop
// from another region leaves both, and the project's log as the reviewer reads
// it.
func TestSuggestedTerm_ADropBesideAWaitingChangeAsksForTheRegion(t *testing.T) {
	for name, tc := range map[string]struct {
		point platauth.CoordinateFilter
		drops bool
	}{
		"in the region": {acmeRegion, true},
		"in another":    {globexRegion, false},
	} {
		t.Run(name, func(t *testing.T) {
			env, f, ks := changeSetEnv(t)
			held := banned("c-mx-region", "mx heldword")
			held.ScopeToPoint("", tc.point)
			op, waits := pushWaiting(t, env, f, pManager, held)
			env.manages(t, matrixAdmin, f.A, acmeRegion)

			status, raw := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/"+f.A+"/terms/suggestions/"+op+"/drop", nil)
			cs, _ := changeSet(t, ks, waits.ChangesetID)
			if tc.drops {
				assert.Equal(t, http.StatusNoContent, status, string(raw))
				assert.Equal(t, knowledge.ChangeSetAbandoned, cs.Status)
				return
			}
			assert.Equal(t, http.StatusAccepted, status, string(raw))
			assert.Equal(t, knowledge.ChangeSetInReview, cs.Status)
			assert.Contains(t, env.listed(t, f.A), op)
		})
	}
}

// listed are the ids of the open suggestions of terms in a project's log.
func (env *matrixEnv) listed(t *testing.T, projectID string) []string {
	t.Helper()
	ops, _, err := env.s.projectSuggestions(t.Context(), projectID)
	require.NoError(t, err)
	var out []string
	for _, op := range ops {
		out = append(out, op.ID)
	}
	return out
}
