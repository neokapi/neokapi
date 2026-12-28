package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/core/contextop"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
)

const (
	// pFullToken is the API token of the workspace owner, with all their rights.
	pFullToken principalKind = "owner-token"

	ruleHype, ruleSynergy, ruleLeverage = `\b(powerful|blazing)\b`, `\bsynergy\b`, `\bleverage\b`
)

// harbour is a voice with three rules against words. The one in the middle has
// every field a rule can have.
func harbour() coreprofile.VoiceProfile {
	return coreprofile.VoiceProfile{
		Name: "Harbour",
		Style: coreprofile.StyleRules{
			ProhibitedPatterns: []coreprofile.Pattern{
				{Regex: ruleHype, Description: "Hype words."},
				{Regex: ruleSynergy, Description: "State what it does.", Fails: true, Scope: "prose", NotAfter: `of $`, Rate: &coreprofile.PatternRate{Max: 1, Per: 1000}},
				{Regex: ruleLeverage, Description: "Write use."},
			},
			RequiredPatterns: []coreprofile.Pattern{{Regex: `\.$`, Description: "End with a full stop."}},
		},
	}
}

// boundVoice stores a voice as the writer given and binds the docs collection of
// project A to it.
func boundVoice(t *testing.T, env *matrixEnv, f *matrixFixture, writer principalKind, p coreprofile.VoiceProfile) coreprofile.VoiceProfile {
	t.Helper()
	var voice coreprofile.VoiceProfile
	env.ask(t, writer, f, http.MethodPost, "/voice-profiles", p, &voice)
	require.NoError(t, env.cs.CreateCollection(t.Context(), &platstore.Collection{
		ProjectID: f.A, Name: "docs", Kind: platstore.CollectionUploaded, ItemLabel: "file", Stream: "main",
		ConnectorConfig: map[string]string{coreprofile.PropertyProfileID: voice.ID},
	}))
	return voice
}

func (env *matrixEnv) voiceCard(t *testing.T, f *matrixFixture, p principalKind, regex string) contextDeckCard {
	t.Helper()
	return deckCardWhere(t, deckAs(t, env, f, p), func(c contextDeckCard) bool { return c.Pattern != nil && c.Pattern.Regex == regex })
}

// prohibited are the regular expressions of the stored voice's rules against
// words, in order.
func (env *matrixEnv) prohibited(t *testing.T, id string) []string {
	t.Helper()
	p, err := env.s.voiceIn("test-ws").GetProfile(t.Context(), id)
	require.NoError(t, err)
	var out []string
	for _, r := range p.Style.ProhibitedPatterns {
		out = append(out, r.Regex)
	}
	return out
}

func (env *matrixEnv) dropCard(t *testing.T, f *matrixFixture, p principalKind, card contextDeckCard, note string) (int, contextDeckDecideResponse, string) {
	t.Helper()
	status, raw := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide",
		contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, Action: deckActionReject, Note: note})
	var res contextDeckDecideResponse
	if status == http.StatusOK {
		require.NoError(t, json.Unmarshal(raw, &res))
	}
	return status, res, string(raw)
}

func (env *matrixEnv) undoDrop(t *testing.T, f *matrixFixture, p principalKind, card contextDeckCard, undo string) (int, string) {
	t.Helper()
	status, raw := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/undo", contextDeckUndoRequest{Item: card.Item, Undo: undo})
	return status, string(raw)
}

// setProhibited saves the voice's rules against words as the owner does on the web.
func (env *matrixEnv) setProhibited(t *testing.T, f *matrixFixture, id string, rules ...coreprofile.Pattern) {
	t.Helper()
	held, err := env.s.voiceIn("test-ws").GetProfile(t.Context(), id)
	require.NoError(t, err)
	next := *held
	next.Style.ProhibitedPatterns = rules
	body, err := json.Marshal(VoiceProfileRequest{Name: next.Name, Style: next.Style, Channels: next.Channels, Personas: next.Personas})
	require.NoError(t, err)
	save, err := voiceSave(*held, string(body))
	require.NoError(t, err)
	env.ask(t, pOwner, f, http.MethodPatch, "/voice-profiles/"+id, json.RawMessage(save), nil)
}

// A member who manages voices drops a rule from Review and takes that back. The
// rule leaves the voice profile and returns to its place with every field. The
// log and the feed name the member and the reason, and the rule's author stays
// who they were.
func TestContextDeck_DropVoiceRuleAndUndo(t *testing.T) {
	env, f := writerEnv(t)
	var mu sync.Mutex
	var told []platev.ContextChange
	env.s.EventBus.Subscribe(platev.EventContextRecorded, func(ev platev.Event) {
		if ev.ProjectID == f.A && ev.Actor == matrixAdmin {
			mu.Lock()
			defer mu.Unlock()
			told = append(told, platev.ParseContextChange(ev.Data))
		}
	})
	last := func(n int) platev.ContextChange {
		t.Helper()
		require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(told) >= n }, 10*time.Second, 10*time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		require.Len(t, told, n)
		return told[n-1]
	}
	voice := boundVoice(t, env, f, pOwner, harbour())
	stored, err := env.s.voiceIn("test-ws").GetProfile(t.Context(), voice.ID)
	require.NoError(t, err)
	want := stored.Style

	card := env.voiceCard(t, f, pAdmin, ruleSynergy)
	require.Equal(t, []string{deckActionKeep, deckActionReject, deckActionLater}, card.Actions)
	assert.Empty(t, card.DropRefused)
	author := card.Author.Name
	require.NotEmpty(t, author)

	status, res, raw := env.dropCard(t, f, pAdmin, card, "We use the word in the partner pages.")
	require.Equal(t, http.StatusOK, status, raw)
	assert.Equal(t, deckOutcomeDropped, res.Outcome)
	require.NotEmpty(t, res.Undo)
	assert.Equal(t, []string{ruleHype, ruleLeverage}, env.prohibited(t, voice.ID))
	assert.False(t, slices.ContainsFunc(deckAs(t, env, f, pAdmin).Cards, func(c contextDeckCard) bool { return c.Item == card.Item }))

	op := ledgerVoiceEdits(t, env.s, f.A)[0]
	assert.Equal(t, res.Undo, op.ID)
	assert.Equal(t, "We use the word in the partner pages.", op.Note)
	assert.Equal(t, res.Undo, ledgerVoiceEdits(t, env.s, f.B)[0].ID, "the log of every project of the workspace has the write")
	drop := last(1)
	assert.Equal(t, card.Item.ID, drop.ItemID)
	assert.Equal(t, voice.ID, drop.Profile)
	assert.Equal(t, "We use the word in the partner pages.", drop.Note)
	assert.Equal(t, platev.ContextCounts{platev.ContextItemVoiceRule: {platev.ContextOpDrop: 1}}, drop.Counts)
	assert.Equal(t, []platev.ContextSample{{Kind: platev.ContextItemVoiceRule, Operation: platev.ContextOpDrop, Term: "synergy"}}, drop.Samples)

	status, raw = env.undoDrop(t, f, pOwner, card, res.Undo)
	assert.Equal(t, http.StatusForbidden, status, "somebody else's drop: %s", raw)
	status, raw = env.undoDrop(t, f, pAdmin, card, res.Undo)
	require.Equal(t, http.StatusOK, status, raw)
	assert.JSONEq(t, `{"outcome":"restored"}`, raw)
	held, err := env.s.voiceIn("test-ws").GetProfile(t.Context(), voice.ID)
	require.NoError(t, err)
	assert.Equal(t, want, held.Style, "the rule has its place and its fields again")
	back := last(2)
	assert.Equal(t, platev.ContextCounts{platev.ContextItemVoiceRule: {platev.ContextOpAdd: 1}}, back.Counts)

	edits := len(ledgerVoiceEdits(t, env.s, f.A))
	status, raw = env.undoDrop(t, f, pAdmin, card, res.Undo)
	require.Equal(t, http.StatusOK, status, raw)
	assert.JSONEq(t, `{"outcome":"restored"}`, raw)
	assert.Len(t, ledgerVoiceEdits(t, env.s, f.A), edits, "a second undo writes nothing")

	again := env.voiceCard(t, f, pAdmin, ruleSynergy)
	assert.Equal(t, card.Revision, again.Revision)
	assert.Equal(t, author, again.Author.Name, "who put it back did not write it")
	assert.Contains(t, again.Actions, deckActionKeep)
}

// What somebody saves between the card and the answer to it stays: a rule that
// changed is dealt again, and an undo leaves the later changes in place.
func TestContextDeck_DropVoiceRuleAfterAnEdit(t *testing.T) {
	env, f := writerEnv(t)
	voice := boundVoice(t, env, f, pOwner, harbour())
	rules := harbour().Style.ProhibitedPatterns
	card := env.voiceCard(t, f, pAdmin, ruleSynergy)

	reworded := rules[1]
	reworded.Description = "Write what the two teams do."
	env.setProhibited(t, f, voice.ID, rules[0], reworded, rules[2])
	status, _, raw := env.dropCard(t, f, pAdmin, card, "")
	require.Equal(t, http.StatusConflict, status, raw)
	var stale struct {
		Code string          `json:"code"`
		Card contextDeckCard `json:"card"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &stale))
	assert.Equal(t, deckCodeStale, stale.Code)
	assert.Equal(t, reworded.Description, stale.Card.Pattern.Description)
	assert.Contains(t, stale.Card.Actions, deckActionReject)
	assert.Equal(t, []string{ruleHype, ruleSynergy, ruleLeverage}, env.prohibited(t, voice.ID))

	status, res, raw := env.dropCard(t, f, pAdmin, stale.Card, "")
	require.Equal(t, http.StatusOK, status, raw)
	assert.Equal(t, voiceDropNote, ledgerVoiceEdits(t, env.s, f.A)[0].Note)
	status, _, raw = env.dropCard(t, f, pAdmin, stale.Card, "")
	require.Equal(t, http.StatusConflict, status, raw)
	assert.Contains(t, raw, deckCodeNotPending, "it is gone")

	// Meanwhile the owner removes the rule after it and adds one at the end.
	added := coreprofile.Pattern{Regex: `\butilize\b`}
	env.setProhibited(t, f, voice.ID, rules[0], added)
	status, raw = env.undoDrop(t, f, pAdmin, stale.Card, res.Undo)
	require.Equal(t, http.StatusOK, status, raw)
	assert.Equal(t, []string{ruleHype, added.Regex, ruleSynergy}, env.prohibited(t, voice.ID))

	// A rule that somebody writes again themselves is theirs to keep.
	status, res, raw = env.dropCard(t, f, pAdmin, env.voiceCard(t, f, pAdmin, ruleSynergy), "")
	require.Equal(t, http.StatusOK, status, raw)
	env.setProhibited(t, f, voice.ID, rules[0], added, coreprofile.Pattern{Regex: ruleSynergy, Description: "Mine."})
	status, raw = env.undoDrop(t, f, pAdmin, stale.Card, res.Undo)
	require.Equal(t, http.StatusConflict, status, raw)
	assert.Contains(t, raw, `"code":"stale"`)
	assert.Equal(t, []string{ruleHype, added.Regex, ruleSynergy}, env.prohibited(t, voice.ID))
}

// The card offers the drop to a person whose edit of the voice takes effect at
// once on the web, and states the reason to everybody else. The server rejects
// the drop and the undo of those.
func TestContextDeck_DropVoiceRuleRights(t *testing.T) {
	env, f := writerEnv(t)
	_, full, err := env.s.Services.Auth.CreateAPIToken(t.Context(), service.APITokenSpec{
		UserID: matrixOwner, WorkspaceID: "test-ws", Name: "everything", ScopesJSON: "",
	})
	require.NoError(t, err)
	env.bearer[pFullToken] = full
	voice := boundVoice(t, env, f, pOwner, harbour())
	dropped := env.voiceCard(t, f, pAdmin, ruleLeverage)
	status, res, raw := env.dropCard(t, f, pAdmin, dropped, "")
	require.Equal(t, http.StatusOK, status, raw)
	left := env.prohibited(t, voice.ID)

	for p, why := range map[principalKind]string{
		pViewer: dropRefusedNoPermission, pTranslator: dropRefusedNoPermission, pNarrowed: dropRefusedNoPermission,
		pTool: dropRefusedNoPermission, pFullToken: dropRefusedNoPermission,
		// The manager of project A translates in project B, where the voice
		// applies too.
		pManager: dropRefusedElsewhere,
	} {
		t.Run(string(p), func(t *testing.T) {
			card := deckCardWhere(t, contextDeckResponse{Cards: slices.Concat(deckAs(t, env, f, p).Cards, mineAs(t, env, f, p).Cards)},
				func(c contextDeckCard) bool { return c.Pattern != nil && c.Pattern.Regex == ruleSynergy })
			assert.NotContains(t, card.Actions, deckActionReject)
			assert.Equal(t, why, card.DropRefused)
			status, _, raw := env.dropCard(t, f, p, card, "")
			assert.Equal(t, http.StatusForbidden, status, raw)
			status, raw = env.undoDrop(t, f, p, dropped, res.Undo)
			assert.Equal(t, http.StatusForbidden, status, raw)
			assert.Equal(t, left, env.prohibited(t, voice.ID))
		})
	}
	t.Run("an undo of something else", func(t *testing.T) {
		status, raw := env.undoDrop(t, f, pAdmin, env.voiceCard(t, f, pAdmin, ruleSynergy), "no-such-operation")
		assert.Equal(t, http.StatusNotFound, status, raw)
	})
}

// A rule that a channel's style has as well, and every rule of a voice that
// kapi.yaml takes from a starter pack, stay: the card states which of the two it
// is.
func TestContextDeck_VoiceRulesNobodyDrops(t *testing.T) {
	t.Run("a channel's own style", func(t *testing.T) {
		env, f := writerEnv(t)
		p := harbour()
		p.Channels = map[string]coreprofile.ChannelOverride{"push": {Style: &coreprofile.StyleRules{
			ProhibitedPatterns: []coreprofile.Pattern{{Regex: ruleSynergy}},
		}}}
		voice := boundVoice(t, env, f, pOwner, p)
		card := env.voiceCard(t, f, pAdmin, ruleSynergy)
		assert.Equal(t, dropRefusedOverride, card.DropRefused)
		assert.Equal(t, []string{deckActionKeep, deckActionLater}, card.Actions)
		status, _, raw := env.dropCard(t, f, pAdmin, card, "")
		assert.Equal(t, http.StatusForbidden, status, raw)
		assert.Contains(t, env.prohibited(t, voice.ID), ruleSynergy)
		assert.Empty(t, env.voiceCard(t, f, pAdmin, ruleHype).DropRefused, "the channel does not have this one")
	})
	t.Run("a starter pack", func(t *testing.T) {
		for recipe, want := range map[string]string{
			"voice: {pack: technical-docs}": dropRefusedPack,
			"voice: {profile: house}":       "",
		} {
			env, f := writerEnv(t)
			p := harbour()
			p.Name = "Technical Documentation"
			boundVoice(t, env, f, pOwner, p)
			putRecipe(t, env, f.A, "version: v1\nname: docs\ndefaults:\n  source_language: en\n  "+recipe+
				"\ncollections:\n  - name: docs\n    content:\n      - path: docs/*.md\n")
			card := env.voiceCard(t, f, pAdmin, ruleSynergy)
			assert.Equal(t, want, card.DropRefused, recipe)
			assert.Equal(t, want == "", slices.Contains(card.Actions, deckActionReject), recipe)
		}
	})
}

// putRecipe puts a kapi.yaml in force in a project.
func putRecipe(t *testing.T, env *matrixEnv, projectID, recipe string) {
	t.Helper()
	var p project.KapiProject
	require.NoError(t, yaml.Unmarshal([]byte(recipe), &p))
	doc, digest, err := project.EncodeGovernance(&p)
	require.NoError(t, err)
	require.NoError(t, env.cs.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
		return tx.(platstore.GovernanceWriter).PutProjectGovernance(t.Context(), &platstore.ProjectGovernance{
			ProjectID: projectID, Stream: "main", Digest: digest, Document: doc,
		})
	}))
}

// Under separation of duties, one reviewer cannot take out a rule in force
// alone. The response has that one refusal and nothing after it.
func TestContextDeck_RetireNeedsASecondPerson(t *testing.T) {
	env, f := writerEnv(t)
	voice := boundVoice(t, env, f, pOwner, harbour())
	d, rule := recordRule(t, f.KeyA, "asgeir", "mx-bulwark")
	env.pushAsOwner(t, f, f.A, desktopOps(t, d, f.KeyA)...)
	answerRule(t, env, f, pAdmin, rule.ID, ruleAnswerKeep)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))

	held := func(raw string) {
		t.Helper()
		var one struct {
			Code string `json:"code"`
		}
		dec := json.NewDecoder(strings.NewReader(raw))
		require.NoError(t, dec.Decode(&one))
		assert.Equal(t, deckCodeRetireHeld, one.Code)
		assert.False(t, dec.More(), "one answer: %s", raw)
	}
	status, _, raw := env.dropCard(t, f, pAdmin, env.voiceCard(t, f, pAdmin, ruleSynergy), "")
	require.Equal(t, http.StatusConflict, status, raw)
	held(raw)
	assert.Contains(t, env.prohibited(t, voice.ID), ruleSynergy)

	status, _, raw = env.dropCard(t, f, pAdmin, env.ruleCard(t, f, pAdmin, rule.ID), "")
	require.Equal(t, http.StatusConflict, status, raw)
	held(raw)
	assert.Equal(t, "established", string(env.ruleStatus(t, f.A, rule.ID)))

	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDWarn))
	violations := make(chan platev.Event, 4)
	env.s.EventBus.Subscribe(platev.EventType("sod.violation"), func(ev platev.Event) { violations <- ev })
	card := env.voiceCard(t, f, pAdmin, ruleSynergy)
	status, _, raw = env.dropCard(t, f, pAdmin, card, "")
	require.Equal(t, http.StatusOK, status, raw)
	select {
	case ev := <-violations:
		assert.Equal(t, "context:"+card.Item.ID, ev.Data["resource"])
	case <-time.After(10 * time.Second):
		t.Error("the audit log has no record of a drop by one person")
	}
}

func TestVoiceEditHistory_WhoPutsARuleBack(t *testing.T) {
	rule := coreprofile.Pattern{Regex: ruleSynergy}
	_, rev := patternIdentity(deckListProhibited, rule)
	const with = "name: Docs\nstyle:\n  prohibited_patterns:\n    - regex: '\\bsynergy\\b'\n      description: \"\"\n"
	const without = "name: Docs\n"
	for _, tt := range []struct {
		name string
		by   []string // who added, removed and added the rule, in turn
		want int
	}{
		{"one member", []string{"ada", "bea", "bea"}, 0},
		{"two members", []string{"ada", "bea", "cy"}, 2},
		{"twice", []string{"ada", "bea", "bea", "cy", "cy"}, 0},
		{"after somebody else's", []string{"ada", "bea", "cy", "dee", "dee"}, 2},
		{"nobody known", []string{"ada", "", ""}, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var h voiceEditHistory
			for i := range tt.by {
				previous := without
				if i%2 == 1 {
					previous = with
				}
				h = append(h, voiceEditStep{rec: contextop.Record{
					ID: string(rune('a' + i)), At: time.Date(2026, 12, 1, i, 0, 0, 0, time.UTC),
					Voice: &contextop.VoiceEdit{Profile: "docs", Previous: previous},
				}})
			}
			var bulk []contextop.Record
			for _, s := range h {
				bulk = append(bulk, s.rec)
			}
			profile := &coreprofile.VoiceProfile{ID: "docs", Name: "Docs", Style: coreprofile.StyleRules{ProhibitedPatterns: []coreprofile.Pattern{rule}}}
			got := voiceEditSteps(bulk, profile).introduced(deckListProhibited, rev, func(op string) string { return tt.by[op[0]-'a'] })
			require.NotNil(t, got)
			assert.Equal(t, string(rune('a'+tt.want)), got.rec.ID)
		})
	}
}
