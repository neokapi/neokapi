package server

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/service"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// An owner decides their own item alone exactly when no other member may decide
// it. A member who manages voices alone holds up the rule of a voice, and one
// who manages terms alone a term in use. A term that would become the preferred
// one, and a rule about a term, need both permissions, so neither holds them up.
// The owner who decides alone is asked about nothing they put in force
// themselves. The policy is block: under off and warn an owner keeps what they
// wrote beside other members too.
func TestAlone_EachCardWaitsForWhoeverDecidesIt(t *testing.T) {
	const inUse, proposal, pattern, rule = "mx halyard", "mx capstan", `\bleverage\b`, "mx bulwark"
	voices, terms := permTranslator|platauth.PermManageVoice, permTranslator|platauth.PermManageTerms
	for _, tt := range []struct {
		name string
		// others is what the admin and the translator of the workspace may do. A
		// member without an entry is removed.
		others map[string]platauth.Permission
		// waits names the cards another member decides.
		waits []string
	}{
		{name: "nobody else"},
		{name: "one who translates", others: map[string]platauth.Permission{matrixTranslator: permTranslator}},
		{name: "one for voices", others: map[string]platauth.Permission{matrixAdmin: voices}, waits: []string{pattern}},
		{name: "one for terms", others: map[string]platauth.Permission{matrixTranslator: terms}, waits: []string{inUse}},
		{name: "one for each", others: map[string]platauth.Permission{matrixAdmin: voices, matrixTranslator: terms}, waits: []string{pattern, inUse}},
		{name: "one for both", others: map[string]platauth.Permission{matrixAdmin: voices | terms}, waits: []string{pattern, inUse, proposal, rule}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env, f := writerEnv(t)
			auth := env.s.AuthStore
			require.NoError(t, auth.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
			for _, m := range []struct {
				id   string
				role platauth.Role
			}{{matrixAdmin, platauth.RoleAdmin}, {matrixTranslator, platauth.RoleMember}, {matrixManager, platauth.RoleMember}, {matrixViewer, platauth.RoleViewer}} {
				if perms, stays := tt.others[m.id]; stays {
					require.NoError(t, auth.SetWorkspaceRoleOverride(t.Context(), "test-ws", m.role, perms))
					continue
				}
				require.NoError(t, auth.RemoveMember(t.Context(), "test-ws", m.id, platauth.WorkspaceRoles))
			}

			// All of it is the owner's work.
			for word, status := range map[string]model.TermStatus{inUse: model.TermAdmitted, proposal: model.TermProposed} {
				env.ask(t, pOwner, f, http.MethodPost, "/concepts", AddConceptRequest{ProjectID: f.A, Definition: "a rope", Terms: []TermInfoResponse{
					{Text: word, Locale: "en", Status: string(status)},
				}}, nil)
			}
			var voice coreprofile.VoiceProfile
			env.ask(t, pOwner, f, http.MethodPost, "/voice-profiles", coreprofile.VoiceProfile{
				Name:  "Harbour",
				Style: coreprofile.StyleRules{ProhibitedPatterns: []coreprofile.Pattern{{Regex: pattern}}},
			}, &voice)
			require.NoError(t, env.cs.CreateCollection(t.Context(), &platstore.Collection{
				ProjectID: f.A, Name: "docs", Kind: platstore.CollectionUploaded, ItemLabel: "file", Stream: "main",
				ConnectorConfig: map[string]string{coreprofile.PropertyProfileID: voice.ID},
			}))
			d, suggested := recordRule(t, f.KeyA, matrixOwner, rule)
			env.pushAsOwner(t, f, f.A, desktopOps(t, d, f.KeyA)...)

			cardsOf := func(who principalKind) map[string]contextDeckCard {
				cards := map[string]contextDeckCard{}
				for _, c := range slices.Concat(deckAs(t, env, f, who).Cards, mineAs(t, env, f, who).Cards) {
					switch {
					case c.Pattern != nil:
						cards[c.Pattern.Regex] = c
					case c.Item.ID == suggested.ID:
						cards[rule] = c
					case len(c.Terms) > 0:
						cards[c.Terms[0].Text] = c
					}
				}
				return cards
			}
			// decided sends the keep of whichever other member is offered one, and
			// reports whether one of them decided the item with it.
			decided := func(item string) bool {
				for id := range tt.others {
					card, dealt := cardsOf(env.users[id])[item]
					if !dealt || card.Suggests || !slices.Contains(card.Actions, deckActionKeep) {
						continue
					}
					status, raw := keepAs(t, env, f, env.users[id], card)
					assert.Equal(t, http.StatusOK, status, "%s is offered %s: %s", id, item, raw)
					return true
				}
				return false
			}
			for _, item := range []string{inUse, proposal, pattern, rule} {
				waits := slices.Contains(tt.waits, item)
				if !waits {
					assert.False(t, decided(item), "nobody else decides %s", item)
				}
				card, dealt := cardsOf(pOwner)[item]
				if !waits && (item == inUse || item == pattern) {
					assert.False(t, dealt, "%s is in force as the owner wrote it", item)
					continue
				}
				require.True(t, dealt, item)
				status, raw := keepAs(t, env, f, pOwner, card)
				if waits {
					assert.Equal(t, keepRefusedOwnWork, card.KeepRefused, item)
					assert.NotContains(t, card.Actions, deckActionKeep, item)
					assert.Equal(t, http.StatusForbidden, status, "%s: %s", item, raw)
					assert.True(t, decided(item), "another member decides %s", item)
					continue
				}
				assert.Equal(t, contextop.BasisSoloOwner, card.Basis, item)
				assert.Equal(t, http.StatusOK, status, "%s: %s", item, raw)
			}
			_, held := env.judges(t, f.A, rule)
			assert.True(t, held, "the rule is in force, whoever decided it")
		})
	}
}

// An owner decides a change of the terms by sending it, while nobody else may
// approve it: it is in force at once, approved as the owner's own.
func TestAlone_AChangeIsInForceWhenItIsSent(t *testing.T) {
	const word = "mx klaxon"
	ordinary := func(p *proposedOn) proposedEdit {
		return proposedEdit{knowledge.OpTermAdd, knowledge.TermAddPayload{
			ConceptID: p.cid, Term: termtypes.Term{Text: word, Locale: "en", Status: model.TermAdmitted},
		}}
	}
	for _, tt := range []struct {
		name string
		// edit is what the owner proposes, forbids(word) when nil.
		edit func(*proposedOn) proposedEdit
		// joined leaves another member who may approve it.
		joined bool
		// scopes and tool make the owner send it with an API token.
		scopes, tool string
		// also has another member write an edit of the same change.
		also  bool
		waits bool
	}{
		{name: "governed"},
		{name: "ordinary", edit: ordinary},
		{name: "with their own token", scopes: `["manage"]`},
		{name: "another member may approve it", joined: true, waits: true},
		{name: "another member wrote a part", also: true, waits: true},
		{name: "a tool sends it", scopes: `["*"]`, tool: "mx-tool", waits: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
			p.scopeTo(t, globexRegion)
			if !tt.joined {
				p.limitedTo(t, acmeRegion)
			}
			who := pOwner
			if tt.scopes != "" {
				_, token, err := p.s.Services.Auth.CreateAPIToken(t.Context(), service.APITokenSpec{
					UserID: matrixOwner, WorkspaceID: "test-ws", Name: "sends", ScopesJSON: tt.scopes, ToolName: tt.tool,
				})
				require.NoError(t, err)
				who, p.bearer[pTool] = pTool, token
			}
			edit := forbids(p.cid, word)
			if tt.edit != nil {
				edit = tt.edit(p)
			}
			var cs, sent knowledge.ChangeSet
			p.ask(t, who, p.f, http.MethodPost, "/changesets", map[string]any{"name": "terms"}, &cs)
			p.ask(t, who, p.f, http.MethodPost, "/changesets/"+cs.ID+"/ops", edit, nil)
			if tt.also {
				p.ask(t, pAdmin, p.f, http.MethodPost, "/changesets/"+cs.ID+"/ops", forbids(p.cid, "mx hooter"), nil)
			}
			p.ask(t, who, p.f, http.MethodPost, "/changesets/"+cs.ID+"/submit", nil, &sent)

			held := p.change(t, pOwner, cs.ID)
			assert.Equal(t, sent.Status, held.Status)
			if tt.waits {
				assert.Equal(t, knowledge.ChangeSetInReview, held.Status)
				assert.Empty(t, held.Reviews)
				assert.False(t, p.holds(t, word))
				return
			}
			assert.Equal(t, knowledge.ChangeSetMerged, held.Status)
			assert.True(t, p.holds(t, word))
			require.Len(t, held.Reviews, 1)
			assert.Equal(t, matrixOwner, held.Reviews[0].Reviewer)
			assert.Equal(t, knowledge.BasisSoloOwner, held.Reviews[0].Basis)
			assert.Nil(t, p.queuedChange(t, pOwner, cs.ID))

			// Somebody who may approve it joins later: what is in force stays.
			require.NoError(t, p.s.AuthStore.SetWorkspaceRoleOverride(t.Context(), "test-ws", platauth.RoleAdmin, platauth.PermAll))
			assert.True(t, p.holds(t, word))
			assert.Nil(t, p.queuedChange(t, pAdmin, cs.ID))
		})
	}
}

// A term in use that the owner turns down is retired at once when nobody else
// may approve that, and is proposed for retirement otherwise.
func TestAlone_ATermTurnedDownIsRetired(t *testing.T) {
	for _, joined := range []bool{false, true} {
		p := proposedTermIn(t, platauth.SoDOff, func(*matrixFixture) string { return "" })
		if !joined {
			p.decidersIn(t, acmeRegion)
		}
		agentsTerm(t, p.matrixEnv, p.f, "mx halyard")
		id := p.conceptIDWithTerm(t, "mx halyard")
		cards := slices.Concat(deckAs(t, p.matrixEnv, p.f, pOwner).Cards, mineAs(t, p.matrixEnv, p.f, pOwner).Cards)
		i := slices.IndexFunc(cards, func(c contextDeckCard) bool { return c.Item.ID == id })
		require.GreaterOrEqual(t, i, 0)

		status, raw := p.decideAs(t, pOwner, cards[i], deckActionReject, "", nil)
		require.Equal(t, http.StatusOK, status, raw)
		cp, _, err := p.tb.GetConcept(t.Context(), id)
		require.NoError(t, err)
		if joined {
			assert.Contains(t, raw, `"outcome":"proposed"`)
			assert.Equal(t, model.TermAdmitted, cp.Terms[0].Status)
			continue
		}
		assert.Contains(t, raw, `"outcome":"dropped"`)
		assert.Equal(t, model.TermDeprecated, cp.Terms[0].Status)
	}
}

// The answer to an owner's push names what took effect without another member's
// approval, and names nothing once a member joins who may approve it.
func TestAlone_ThePushSaysWhatTookEffect(t *testing.T) {
	env, f := writerEnv(t)
	push := func(word string, by optypes.Actor) ContextObjectsPushResponse {
		t.Helper()
		op := writtenTerm(t, f, by, projector.Origin{By: "import"}, termtypes.Term{Text: word, Locale: "en", Status: model.TermForbidden})
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		var out ContextObjectsPushResponse
		env.ask(t, pOwner, f, http.MethodPost, "/"+f.A+"/context/objects", apiclient.ContextObjectBatch{Objects: []apiclient.ContextObjectWire{
			{Name: workspace.SegmentName("mxowner", op.ID), Data: data},
		}}, &out)
		return out
	}
	owner := optypes.Actor{Kind: optypes.ActorPerson, Name: matrixOwner}

	joined := push("mx-boat", owner)
	assert.Empty(t, joined.InEffect)
	require.NotNil(t, joined.Terms)
	assert.Equal(t, []string{"mx-boat"}, joined.Terms.Waiting)

	for _, id := range []string{matrixAdmin, matrixManager} {
		require.NoError(t, env.s.AuthStore.RemoveMember(t.Context(), "test-ws", id, platauth.WorkspaceRoles))
	}
	alone := push("mx-ship", owner)
	assert.Equal(t, []string{"mx-ship"}, alone.InEffect)
	assert.NotContains(t, waitingIn(alone), "mx-ship")
	agents := push("mx-dory", optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s1"})
	assert.Empty(t, agents.InEffect)
	assert.Contains(t, waitingIn(agents), "mx-dory")
}

// waitingIn are the changes that the answer to a push says wait.
func waitingIn(out ContextObjectsPushResponse) []string {
	if out.Terms == nil {
		return nil
	}
	return out.Terms.Waiting
}

// What the owner put in force alone is no card to decide again, for them and for
// a member who joins later, until somebody changes it. An agent's work is.
func TestAlone_NobodyIsAskedAboutItAgain(t *testing.T) {
	const ordinary, pushed, sent, agents = "mx halyard", "mx boat", "mx klaxon", "mx dory"
	env, f := writerEnv(t)
	for _, id := range []string{matrixAdmin, matrixManager} {
		require.NoError(t, env.s.AuthStore.RemoveMember(t.Context(), "test-ws", id, platauth.WorkspaceRoles))
	}
	asked := func(who principalKind) []string { return askedAbout(t, env, f, who) }

	env.ask(t, pOwner, f, http.MethodPost, "/concepts", AddConceptRequest{ProjectID: f.A, Definition: "a rope", Terms: []TermInfoResponse{
		{Text: ordinary, Locale: "en", Status: string(model.TermAdmitted)},
	}}, nil)
	d, rule := recordRule(t, f.KeyA, matrixOwner, pushed)
	_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: f.KeyA, Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: matrixOwner}, Kind: contextop.KindKeep, Target: rule.ID,
	})
	require.NoError(t, err)
	carried := writtenTerm(t, f, optypes.Actor{Kind: optypes.ActorPerson, Name: matrixOwner}, projector.Origin{By: projector.OriginKeep, Cause: rule.ID},
		termtypes.Term{Text: pushed, Locale: "en", Status: model.TermForbidden, Note: "use: use"}, termtypes.Term{Text: "use", Locale: "en", Status: model.TermPreferred})
	env.pushAsOwner(t, f, f.A, append(desktopOps(t, d, f.KeyA), carried)...)
	require.NoError(t, env.s.materializeProjectTerms(t.Context(), f.A))
	_, holds := env.judges(t, f.A, pushed)
	require.True(t, holds)
	var cs knowledge.ChangeSet
	env.ask(t, pOwner, f, http.MethodPost, "/changesets", map[string]any{"name": "terms"}, &cs)
	env.ask(t, pOwner, f, http.MethodPost, "/changesets/"+cs.ID+"/ops", proposedEdit{knowledge.OpConceptCreate, knowledge.ConceptCreatePayload{
		Concept: termtypes.Concept{ID: workspace.NewOpID(time.Now(), ""), ProjectID: f.A, Terms: []termtypes.Term{{Text: sent, Locale: "en", Status: model.TermForbidden}}},
	}}, nil)
	env.ask(t, pOwner, f, http.MethodPost, "/changesets/"+cs.ID+"/submit", nil, nil)
	_, holds = env.judges(t, f.A, sent)
	require.True(t, holds)
	assert.Empty(t, asked(pOwner), "the owner decided each of them")

	agentsTerm(t, env, f, agents)
	assert.Equal(t, []string{agents}, asked(pOwner))

	// Somebody joins who may decide each of them.
	require.NoError(t, env.s.AuthStore.AddMember(t.Context(), "test-ws", matrixAdmin, platauth.RoleAdmin))
	assert.Equal(t, []string{agents, ordinary}, asked(pAdmin), "a term in use is a card as any colleague's, and a decision is none")

	env.editConcept(t, pOwner, f, sent, func(c *termtypes.Concept) { c.Definition = "what a ship sounds" })
	assert.Equal(t, []string{agents, ordinary, sent}, asked(pAdmin), "what somebody changes since is a card again")
}

// agentsTerm pushes to project A, as the owner, a term in use that an agent
// wrote in their checkout.
func agentsTerm(t *testing.T, env *matrixEnv, f *matrixFixture, word string) {
	t.Helper()
	env.pushAsOwner(t, f, f.A, writtenTerm(t, f, optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s1"}, projector.Origin{By: "import"},
		termtypes.Term{Text: word, Locale: "en", Status: model.TermAdmitted}))
	require.NoError(t, env.s.materializeProjectTerms(t.Context(), f.A))
}

// writtenTerm is the write, by actor in a checkout of project A, of a new concept
// that holds terms.
func writtenTerm(t *testing.T, f *matrixFixture, actor optypes.Actor, origin projector.Origin, terms ...termtypes.Term) workspace.Op {
	t.Helper()
	op, err := projector.TermsWrite(f.KeyA, time.Now(), origin, projector.TermsChange{PutConcepts: []termtypes.Concept{{
		ID: workspace.NewOpID(time.Now(), ""), Terms: terms,
	}}})
	require.NoError(t, err)
	op, err = projector.Attribute(op, actor)
	require.NoError(t, err)
	op.ID = workspace.NewOpID(time.Now(), "")
	return op
}

// askedAbout are the terms and the voice rules that who's deck has a card for,
// with the cards of their own work.
func askedAbout(t *testing.T, env *matrixEnv, f *matrixFixture, who principalKind) []string {
	t.Helper()
	var out []string
	for _, c := range slices.Concat(deckAs(t, env, f, who).Cards, mineAs(t, env, f, who).Cards) {
		switch {
		case c.Term != nil:
			out = append(out, c.Term.Term)
		case len(c.Terms) > 0:
			out = append(out, c.Terms[0].Text)
		case c.Pattern != nil:
			out = append(out, c.Pattern.Regex)
		default:
			out = append(out, c.Kind)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// onlyTheOwner leaves the owner of the workspace as the only member who decides
// anything.
func onlyTheOwner(t *testing.T, env *matrixEnv) {
	t.Helper()
	for _, id := range []string{matrixAdmin, matrixManager} {
		if _, err := env.s.AuthStore.GetMembership(t.Context(), "test-ws", id); err == nil {
			require.NoError(t, env.s.AuthStore.RemoveMember(t.Context(), "test-ws", id, platauth.WorkspaceRoles))
		}
	}
}

// A term that the owner decided alone is a card again once somebody else changed
// anything of it that a check or a reader goes by, also where its words stay.
func TestAlone_ACardAgainWhenSomebodyChangesIt(t *testing.T) {
	const word = "mx klaxon"
	agent := optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s1"}
	for _, tt := range []struct {
		name   string
		status model.TermStatus
		change func(*termtypes.Concept)
	}{
		{"a word in use gets an advisory mark", model.TermAdmitted, func(c *termtypes.Concept) { c.Advisory = true }},
		{"a word in use moves to one brand", model.TermAdmitted, func(c *termtypes.Concept) { c.ScopeToPoint("", map[string]string{"brand": "acme"}) }},
		{"a forbidden word gets a subject", model.TermForbidden, func(c *termtypes.Concept) { c.Domain = "signals" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env, f := writerEnv(t)
			onlyTheOwner(t, env)
			env.sendAlone(t, f, createOp(f, "c-klaxon", word, tt.status))
			require.Empty(t, askedAbout(t, env, f, pOwner))

			was := env.storedConcept(t, "c-klaxon")
			held := was
			held.Properties = maps.Clone(was.Properties)
			tt.change(&held)
			env.pushAsOwner(t, f, f.A, writtenOver(t, f.KeyA, agent, projector.Origin{By: "import"}, &was, held))
			now := env.storedConcept(t, "c-klaxon")
			require.True(t, sameConcept(admission.PlacedAs(now, held), held), "the change is in effect")
			assert.Equal(t, []string{word}, askedAbout(t, env, f, pOwner))
			require.NoError(t, env.s.AuthStore.AddMember(t.Context(), "test-ws", matrixAdmin, platauth.RoleAdmin))
			assert.Equal(t, []string{word}, askedAbout(t, env, f, pAdmin))

			require.NoError(t, env.s.AuthStore.RemoveMember(t.Context(), "test-ws", matrixAdmin, platauth.WorkspaceRoles))
			env.editConcept(t, pOwner, f, word, func(c *termtypes.Concept) { c.Definition = "what a ship sounds" })
			assert.Equal(t, []string{word}, askedAbout(t, env, f, pOwner), "an edit answers nothing about the change before it")
			status, raw := keepAs(t, env, f, pOwner, conceptCard(t, deckAs(t, env, f, pOwner), word))
			require.Equal(t, http.StatusOK, status, raw)
			env.editConcept(t, pOwner, f, word, func(c *termtypes.Concept) { c.Definition = "a horn" })
			assert.Empty(t, askedAbout(t, env, f, pOwner), "the owner kept it, and changed it alone since")
		})
	}
}

// A rule that the owner kept alone is a card again once a change of it takes
// effect, also one that a checkout recorded and sent before the keep. The keep is
// no answer to that change, which goes on waiting, wherever the owner keeps the
// rule.
func TestAlone_AChangeInForceSinceTheKeep(t *testing.T) {
	const word = "mx klaxon"
	type keepOf func(by string, says optypes.Subject) workspace.Op
	for name, ownerKeeps := range map[string]func(*testing.T, *matrixEnv, *matrixFixture, contextop.Record, keepOf){
		"kept in a checkout": func(t *testing.T, env *matrixEnv, f *matrixFixture, rule contextop.Record, keep keepOf) {
			carried := writtenTerm(t, f, optypes.Actor{Kind: optypes.ActorPerson, Name: matrixOwner}, projector.Origin{By: projector.OriginKeep, Cause: rule.ID},
				termtypes.Term{Text: word, Locale: "en", Status: model.TermForbidden, Note: "use: use"}, termtypes.Term{Text: "use", Locale: "en", Status: model.TermPreferred})
			env.pushAsOwner(t, f, f.A, keep(matrixOwner, optypes.Subject{}), carried)
		},
		"kept on Decide": func(t *testing.T, env *matrixEnv, f *matrixFixture, rule contextop.Record, _ keepOf) {
			answerRule(t, env, f, pOwner, rule.ID, ruleAnswerKeep)
		},
	} {
		t.Run(name, func(t *testing.T) {
			env, f := writerEnv(t)
			d, rule := recordRule(t, f.KeyA, matrixOwner, word)
			env.pushAsOwner(t, f, f.A, desktopOps(t, d, f.KeyA)...)
			keep := func(by string, says optypes.Subject) workspace.Op {
				kept, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
					Project: f.KeyA, Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: by}, Kind: contextop.KindKeep, Target: rule.ID, Subject: says,
				})
				require.NoError(t, err)
				ops := desktopOps(t, d, f.KeyA)
				i := slices.IndexFunc(ops, func(op workspace.Op) bool { return op.ID == kept.ID })
				return ops[i]
			}
			changed := keep(matrixAdmin, optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Term: word, Replacement: "horn"}})
			ok, raw := env.pushOps(t, pAdmin, f, f.A, "mxadmin", changed)
			require.True(t, ok, raw)

			onlyTheOwner(t, env)
			ownerKeeps(t, env, f, rule, keep)
			require.NoError(t, env.s.materializeProjectTerms(t.Context(), f.A))
			require.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule.ID))
			require.Equal(t, []string{word}, askedAbout(t, env, f, pOwner), "the colleague's change waits")

			approveWaiting(t, env.s, f.A)
			require.NoError(t, env.s.materializeProjectTerms(t.Context(), f.A))
			assert.Contains(t, askedAbout(t, env, f, pOwner), word, "the rule says what the colleague changed since")
		})
	}
}

// The owner keeps in kapi what waited on the server. Where the keep takes effect
// nobody is asked again, and the rule and the terms that carry it out never part.
func TestAlone_AKeepOfWhatWaited(t *testing.T) {
	const word = "mx klaxon"
	owner := optypes.Actor{Kind: optypes.ActorPerson, Name: matrixOwner}
	now := termtypes.Concept{ID: "c-klaxon", Terms: []termtypes.Term{{Text: word, Locale: "en", Status: model.TermForbidden}}}
	for name, tt := range map[string]struct {
		by optypes.Actor
		// withTerms reports that the terms of the rule wait too.
		withTerms, inForce bool
	}{
		"an agent's rule": {optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s1"}, false, true},
		"their own rule that waited for a colleague": {owner, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			env, f := writerEnv(t)
			d := newDesktop(t, f.KeyA)
			record := func(r contextop.Record) workspace.Op {
				r.Project = f.KeyA
				kept, err := contextop.NewLedger(d.ws, contextop.AdmissionDecides).Append(t.Context(), r)
				require.NoError(t, err)
				ops := desktopOps(t, d, f.KeyA)
				return ops[slices.IndexFunc(ops, func(op workspace.Op) bool { return op.ID == kept.ID })]
			}
			rule := record(contextop.Record{Actor: tt.by, Kind: contextop.KindEdit, Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Term: word}}})
			waits := []workspace.Op{rule}
			if tt.withTerms {
				waits = append(waits, writtenOver(t, f.KeyA, tt.by, projector.Origin{By: "apply"}, nil, now))
			}
			env.pushAsOwner(t, f, f.A, waits...)
			require.Equal(t, optypes.StatusSuggested, env.ruleStatus(t, f.A, rule.ID))

			onlyTheOwner(t, env)
			kept := record(contextop.Record{Actor: owner, Kind: contextop.KindKeep, Target: rule.ID})
			env.pushAsOwner(t, f, f.A, kept, writtenOver(t, f.KeyA, owner, projector.Origin{By: "apply", Cause: rule.ID}, nil, now))
			require.NoError(t, env.s.materializeProjectTerms(t.Context(), f.A))

			stands := env.ruleStatus(t, f.A, rule.ID) == optypes.StatusEstablished
			assert.Equal(t, tt.inForce, stands)
			assert.Equal(t, stands, env.conceptIDWithTerm(t, word) != "", "the terms say what the rule does")
			assert.Equal(t, !stands, slices.Contains(askedAbout(t, env, f, pOwner), word))
			if stands {
				return
			}
			status, raw := keepAs(t, env, f, pOwner, deckCardWhere(t, deckAs(t, env, f, pOwner), func(c contextDeckCard) bool { return c.Term != nil && c.Term.Term == word }))
			require.Equal(t, http.StatusOK, status, raw)
			assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule.ID))
			assert.NotEmpty(t, env.conceptIDWithTerm(t, word))
			assert.NotContains(t, askedAbout(t, env, f, pOwner), word)
		})
	}
}

// What another member changed and nobody reviewed is a card, however many edits
// the owner makes alone afterwards. A term reviewed before the owner's edits is
// none.
func TestAlone_EditsOverAColleaguesChange(t *testing.T) {
	const word = "mx klaxon"
	definition := func(says string) map[string]any {
		return map[string]any{"op": knowledge.OpConceptUpdate, "payload": knowledge.ConceptUpdatePayload{ConceptID: "c-klaxon", Definition: &says}}
	}
	alsoSays := func(text string) map[string]any {
		return map[string]any{"op": knowledge.OpTermAdd, "payload": knowledge.TermAddPayload{ConceptID: "c-klaxon", Term: termtypes.Term{Text: text, Locale: "en", Status: model.TermForbidden}}}
	}
	for _, reviewed := range []bool{true, false} {
		env, f := writerEnv(t)
		env.mergeOps(t, pOwner, pAdmin, f, createOp(f, "c-klaxon", word, model.TermForbidden))
		keep := func(who principalKind) {
			status, raw := keepAs(t, env, f, who, conceptCard(t, deckAs(t, env, f, who), word))
			require.Equal(t, http.StatusOK, status, raw)
		}
		keep(pAdmin)
		env.mergeOps(t, pAdmin, pOwner, f, definition("what a ship sounds"))
		if reviewed {
			keep(pOwner)
		}
		onlyTheOwner(t, env)
		env.sendAlone(t, f, alsoSays("mx siren"), alsoSays("mx whistle"))

		require.NoError(t, env.s.AuthStore.AddMember(t.Context(), "test-ws", matrixManager, platauth.RoleAdmin))
		if reviewed {
			assert.Empty(t, askedAbout(t, env, f, pManager))
		} else {
			assert.Equal(t, []string{word}, askedAbout(t, env, f, pManager), "nobody reviewed the colleague's definition")
		}
	}
}

// A voice rule that the owner wrote alone is a card again once a later write of
// the voice changes what the rule says.
func TestAlone_AVoiceRuleChangedSince(t *testing.T) {
	const pattern = `\bleverage\b`
	env, f := writerEnv(t)
	onlyTheOwner(t, env)
	require.NoError(t, env.cs.CreateCollection(t.Context(), &platstore.Collection{
		ProjectID: f.A, Name: "docs", Kind: platstore.CollectionUploaded, ItemLabel: "file", Stream: "main",
		ConnectorConfig: map[string]string{coreprofile.PropertyProfileID: "mx-harbour"},
	}))
	held := map[string]*coreprofile.VoiceProfile{}
	push := func(by optypes.Actor, rules ...coreprofile.Pattern) {
		t.Helper()
		voice := &coreprofile.VoiceProfile{ID: "mx-harbour", Name: "Harbour", Style: coreprofile.StyleRules{ProhibitedPatterns: rules}}
		op, writes, err := projector.VoiceWriteOver(f.KeyA, time.Now(), projector.Origin{By: "import"}, held, []*coreprofile.VoiceProfile{voice}, nil)
		require.NoError(t, err)
		require.True(t, writes)
		held[voice.ID] = voice
		op, err = projector.Attribute(op, by)
		require.NoError(t, err)
		op.ID = workspace.NewOpID(time.Now(), "")
		env.pushAsOwner(t, f, f.A, op)
		require.NoError(t, env.s.materializeVoice(t.Context(), "test-ws"))
	}
	push(optypes.Actor{Kind: optypes.ActorPerson, Name: matrixOwner}, coreprofile.Pattern{Regex: pattern})
	assert.Empty(t, askedAbout(t, env, f, pOwner))
	push(optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s1"}, coreprofile.Pattern{Regex: pattern, Fails: true})
	assert.Equal(t, []string{pattern}, askedAbout(t, env, f, pOwner), "an agent made the rule fail a check")
	push(optypes.Actor{Kind: optypes.ActorPerson, Name: matrixOwner}, coreprofile.Pattern{Regex: pattern, Description: "Say use."})
	assert.Empty(t, askedAbout(t, env, f, pOwner), "the owner wrote what it says now")

	stored := *held["mx-harbour"]
	stored.Style.ProhibitedPatterns = []coreprofile.Pattern{{Regex: pattern, Description: "Say apply."}}
	require.NoError(t, env.s.voiceIn("test-ws").(interface {
		PutDirect(ctx context.Context, p *coreprofile.VoiceProfile) error
	}).PutDirect(t.Context(), &stored))
	assert.Equal(t, []string{pattern}, askedAbout(t, env, f, pOwner), "the project's log does not say who changed it")
}

// A term that the workspace holds otherwise than the project's log last had it is
// a card, since nothing shows who changed it.
func TestAlone_ATermTheLogDoesNotExplain(t *testing.T) {
	const word = "mx klaxon"
	env, f := writerEnv(t)
	onlyTheOwner(t, env)
	env.sendAlone(t, f, map[string]any{"op": knowledge.OpConceptCreate, "payload": knowledge.ConceptCreatePayload{
		Concept: termtypes.Concept{ID: "c-klaxon", ProjectID: f.A, Terms: []termtypes.Term{{Text: word, Locale: "en", Status: model.TermForbidden}}},
	}})
	require.Empty(t, askedAbout(t, env, f, pOwner))

	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	cp, revision, held, err := tb.GetConceptAt(t.Context(), "c-klaxon")
	require.NoError(t, err)
	require.True(t, held)
	cp.Definition = "what a ship sounds"
	_, err = tb.(*sqlterms.PostgresStore).WithRecorder(nil).UpdateConcept(t.Context(), cp, "", revision)
	require.NoError(t, err)
	assert.Equal(t, []string{word}, askedAbout(t, env, f, pOwner))
}

// A suggestion that was kept as it is stays the work of whoever made it. One that
// was kept with a change says what whoever kept it decided.
func TestAlone_ASuggestionKeptWithAChange(t *testing.T) {
	const word = "mx klaxon"
	person := func(id string) optypes.Actor { return optypes.Actor{Kind: optypes.ActorPerson, Name: id} }
	advisory := func(c *termtypes.Concept) { c.Advisory = true }
	for _, tt := range []struct {
		name string
		// keeps is who keeps it in their checkout, nobody where the owner keeps it
		// in Bowrain.
		keeps  principalKind
		change func(*termtypes.Concept)
		asked  bool
	}{
		{name: "a colleague keeps it as it is", keeps: pAdmin},
		{name: "a colleague marks it advisory", keeps: pAdmin, change: advisory, asked: true},
		{name: "a colleague adds a validity", keeps: pAdmin, change: func(c *termtypes.Concept) {
			from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			c.Terms = slices.Clone(c.Terms)
			c.Terms[0].Validity = &graph.Validity{ValidFrom: &from}
		}, asked: true},
		{name: "a colleague moves it to one brand", keeps: pAdmin, change: func(c *termtypes.Concept) {
			c.ScopeToPoint("", map[string]string{"brand": "acme"})
		}, asked: true},
		{name: "the owner marks it advisory", keeps: pOwner, change: advisory},
		{name: "the owner keeps it in Bowrain"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env, f := writerEnv(t)
			_, token, err := env.s.Services.Auth.CreateAPIToken(t.Context(), service.APITokenSpec{
				UserID: matrixOwner, WorkspaceID: "test-ws", Name: "suggests", ScopesJSON: `["translate"]`,
			})
			require.NoError(t, err)
			env.bearer[pTool] = token
			c := termtypes.Concept{ID: workspace.NewOpID(time.Now(), ""), Terms: []termtypes.Term{{Text: word, Locale: "en", Status: model.TermAdmitted}}}
			suggestion := writtenOver(t, f.KeyA, person(matrixOwner), projector.Origin{By: "import"}, nil, c)
			ok, raw := env.pushOps(t, pTool, f, f.A, "mxsuggests", suggestion)
			require.True(t, ok, raw)
			if tt.keeps == "" {
				onlyTheOwner(t, env)
				env.ask(t, pOwner, f, http.MethodPost, "/"+f.A+"/terms/suggestions/"+suggestion.ID+"/keep", nil, nil)
			} else {
				if tt.change != nil {
					tt.change(&c)
				}
				ok, raw = env.pushOps(t, tt.keeps, f, f.A, "mxkeeps", writtenOver(t, f.KeyA, person(map[principalKind]string{pAdmin: matrixAdmin, pOwner: matrixOwner}[tt.keeps]), projector.Origin{By: projector.OriginKeep, Cause: suggestion.ID}, nil, c))
				require.True(t, ok, raw)
				require.NoError(t, env.s.materializeProjectTerms(t.Context(), f.A))
				onlyTheOwner(t, env)
			}
			now := env.storedConcept(t, c.ID)
			require.True(t, sameConcept(admission.PlacedAs(now, c), c), "the keep is in effect")
			if tt.asked {
				assert.Equal(t, []string{word}, askedAbout(t, env, f, pOwner))
			} else {
				assert.Empty(t, askedAbout(t, env, f, pOwner))
			}
		})
	}
}

// Two projects can hold a term in two versions. What the owner decides alone in
// one of them brings the other the version that stands, so what an agent wrote of
// it is a card there.
func TestAlone_ADecisionBringsAnotherVersion(t *testing.T) {
	const word = "mx klaxon"
	owner := optypes.Actor{Kind: optypes.ActorPerson, Name: matrixOwner}
	agent := optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s1"}
	alsoSays := termtypes.Term{Text: "mx siren", Locale: "en", Status: model.TermForbidden}
	decides := map[string]func(t *testing.T, env *matrixEnv, f *matrixFixture, was termtypes.Concept){
		"with a push": func(t *testing.T, env *matrixEnv, f *matrixFixture, was termtypes.Concept) {
			now := was
			now.Terms = append(slices.Clone(was.Terms), alsoSays)
			env.pushAsOwner(t, f, f.A, writtenOver(t, f.KeyA, owner, projector.Origin{By: "import"}, &was, now))
			require.NoError(t, env.s.materializeProjectTerms(t.Context(), f.A))
		},
		"with a change": func(t *testing.T, env *matrixEnv, f *matrixFixture, was termtypes.Concept) {
			env.sendAlone(t, f, map[string]any{"op": knowledge.OpTermAdd, "payload": knowledge.TermAddPayload{ConceptID: was.ID, Term: alsoSays}})
		},
		"with an edit": func(t *testing.T, env *matrixEnv, f *matrixFixture, was termtypes.Concept) {
			env.editConcept(t, pOwner, f, word, func(c *termtypes.Concept) {
				c.Terms = append(slices.Clone(c.Terms), termtypes.Term{Text: "mx siren", Locale: "en", Status: model.TermAdmitted})
			})
		},
	}
	for route, decide := range decides {
		for _, tt := range []struct {
			name string
			by   optypes.Actor
			says string
			asks []string
		}{
			{"the same version", owner, "", nil},
			{"what an agent wrote", agent, "what a ship sounds", []string{word}},
		} {
			t.Run(tt.name+" "+route, func(t *testing.T) {
				env, f := writerEnv(t)
				inB := *f
				inB.A, inB.KeyA = f.B, f.KeyB
				c := termtypes.Concept{ID: workspace.NewOpID(time.Now(), ""), Terms: []termtypes.Term{{Text: word, Locale: "en", Status: model.TermAdmitted}}}
				env.pushAsOwner(t, f, f.B, writtenOver(t, f.KeyB, owner, projector.Origin{By: "import"}, nil, c))
				require.NoError(t, env.s.materializeProjectTerms(t.Context(), f.B))
				status, raw := keepAs(t, env, &inB, pAdmin, conceptCard(t, deckAs(t, env, &inB, pAdmin), word))
				require.Equal(t, http.StatusOK, status, raw)

				c.Definition = tt.says
				env.pushAsOwner(t, f, f.A, writtenOver(t, f.KeyA, tt.by, projector.Origin{By: "import"}, nil, c))
				require.NoError(t, env.s.materializeProjectTerms(t.Context(), f.A))
				onlyTheOwner(t, env)
				decide(t, env, f, c)
				now := env.storedConcept(t, c.ID)
				require.Equal(t, tt.says, now.Definition)
				require.Len(t, now.Terms, 2)
				assert.Equal(t, tt.asks, askedAbout(t, env, &inB, pOwner))
			})
		}
	}
}

// The other forms of a word to avoid are part of the rule. The owner who changes
// them has decided about the rule, and is asked nothing more.
func TestAlone_TheFormsOfARule(t *testing.T) {
	const word = "mx klaxon"
	for name, change := range map[string]func(t *testing.T, env *matrixEnv, f *matrixFixture, was, now termtypes.Concept){
		"with a push": func(t *testing.T, env *matrixEnv, f *matrixFixture, was, now termtypes.Concept) {
			env.pushAsOwner(t, f, f.A, writtenOver(t, f.KeyA, optypes.Actor{Kind: optypes.ActorPerson, Name: matrixOwner}, projector.Origin{By: "import"}, &was, now))
			require.NoError(t, env.s.materializeProjectTerms(t.Context(), f.A))
		},
		"with a change": func(t *testing.T, env *matrixEnv, f *matrixFixture, was, now termtypes.Concept) {
			env.sendAlone(t, f, map[string]any{"op": knowledge.OpTermUpdate, "payload": knowledge.TermUpdatePayload{
				ConceptID: was.ID, Locale: "en", Text: word, Term: now.Terms[0],
			}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			env, f := writerEnv(t)
			onlyTheOwner(t, env)
			was := termtypes.Concept{ID: "c-klaxon", Terms: []termtypes.Term{{Text: word, Locale: "en", Status: model.TermForbidden, Forms: []string{"mx klaxons"}}}}
			env.pushAsOwner(t, f, f.A, writtenOver(t, f.KeyA, optypes.Actor{Kind: optypes.ActorPerson, Name: matrixOwner}, projector.Origin{By: "import"}, nil, was))
			require.NoError(t, env.s.materializeProjectTerms(t.Context(), f.A))
			require.Empty(t, askedAbout(t, env, f, pOwner))

			now := was
			now.Terms = slices.Clone(was.Terms)
			now.Terms[0].Forms = []string{"mx klaxons", "mx klaxoned"}
			change(t, env, f, was, now)
			assert.Equal(t, now.Terms[0].Forms, env.storedConcept(t, was.ID).Terms[0].Forms)
			assert.Empty(t, askedAbout(t, env, f, pOwner))
			open, err := env.s.KnowledgeStore.ListChangeSets(t.Context(), "test-ws", knowledge.ChangeSetInReview)
			require.NoError(t, err)
			assert.Empty(t, open)
		})
	}
}

// What an agent suggests can be decided by the owner's own change that says the
// same. The change that waited has nothing left to approve then, and is closed.
func TestAlone_AChangeThatLeavesAnotherNothing(t *testing.T) {
	env, f := writerEnv(t)
	onlyTheOwner(t, env)
	c := termtypes.Concept{ID: "c-klaxon", Terms: []termtypes.Term{{Text: "mx klaxon", Locale: "en", Status: model.TermAdmitted}}}
	owner := optypes.Actor{Kind: optypes.ActorPerson, Name: matrixOwner}
	env.pushAsOwner(t, f, f.A, writtenOver(t, f.KeyA, owner, projector.Origin{By: "import"}, nil, c))
	forbidden := func(texts ...string) termtypes.Concept {
		now := c
		now.Terms = nil
		for _, text := range texts {
			now.Terms = append(now.Terms, termtypes.Term{Text: text, Locale: "en", Status: model.TermForbidden})
		}
		return now
	}
	agent := optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: "s1"}
	open := func() (names []string) {
		t.Helper()
		list, err := env.s.KnowledgeStore.ListChangeSets(t.Context(), "test-ws", knowledge.ChangeSetInReview)
		require.NoError(t, err)
		for _, cs := range list {
			names = append(names, cs.Name)
		}
		return names
	}
	env.pushAsOwner(t, f, f.A, writtenOver(t, f.KeyA, agent, projector.Origin{By: "import"}, &c, forbidden("mx klaxon")))
	require.Len(t, open(), 1, "what the agent wrote waits")

	other := map[string]any{"op": knowledge.OpConceptCreate, "payload": knowledge.ConceptCreatePayload{
		Concept: termtypes.Concept{ID: "c-siren", ProjectID: f.A, Terms: []termtypes.Term{{Text: "mx siren", Locale: "en", Status: model.TermForbidden}}},
	}}
	env.sendAlone(t, f, other)
	assert.Len(t, open(), 1, "another change decides nothing about it")

	env.sendAlone(t, f, map[string]any{"op": knowledge.OpTermStatus, "payload": knowledge.TermStatusPayload{
		ConceptID: c.ID, Locale: "en", Text: "mx klaxon", From: model.TermAdmitted, To: model.TermForbidden,
	}})
	assert.Empty(t, open())
}

// writtenOver is the write, by actor in a checkout of project key, of now over
// was, which is nil for a concept the checkout did not hold.
func writtenOver(t *testing.T, key workspace.ProjectKey, actor optypes.Actor, origin projector.Origin, was *termtypes.Concept, now termtypes.Concept) workspace.Op {
	t.Helper()
	change := projector.TermsChange{PutConcepts: []termtypes.Concept{now}}
	if was != nil {
		var err error
		change, err = change.Over(map[string]termtypes.Concept{was.ID: *was})
		require.NoError(t, err)
	}
	// A clock can count nanoseconds, where a stored term keeps microseconds.
	op, err := projector.TermsWrite(key, time.Now().Truncate(time.Microsecond).Add(123*time.Nanosecond), origin, change)
	require.NoError(t, err)
	op, err = projector.Attribute(op, actor)
	require.NoError(t, err)
	op.ID = workspace.NewOpID(time.Now(), "")
	return op
}

// sendAlone sends ops as one change of the owner, who decides it by sending it.
func (env *matrixEnv) sendAlone(t *testing.T, f *matrixFixture, ops ...map[string]any) {
	t.Helper()
	var cs, sent knowledge.ChangeSet
	env.ask(t, pOwner, f, http.MethodPost, "/changesets", map[string]any{"name": "terms"}, &cs)
	for _, op := range ops {
		env.ask(t, pOwner, f, http.MethodPost, "/changesets/"+cs.ID+"/ops", op, nil)
	}
	env.ask(t, pOwner, f, http.MethodPost, "/changesets/"+cs.ID+"/submit", nil, &sent)
	require.Equal(t, knowledge.ChangeSetMerged, sent.Status)
}

func (env *matrixEnv) storedConcept(t *testing.T, id string) termtypes.Concept {
	t.Helper()
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	cp, held, err := tb.GetConcept(t.Context(), id)
	require.NoError(t, err)
	require.True(t, held)
	return cp
}
