package server

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/storage"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/bowrain/voicewrite"
	"github.com/neokapi/neokapi/core/contextop"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/profile/packs"
)

// Dropping a voice rule takes it out of its voice profile. It is the write that
// an edit of the profile on the web makes: checked against the revision that
// was read, and recorded in the log of every project of the workspace. Each
// checkout applies the record, and a push never writes a profile that the
// workspace has, so the rule does not come back.

// Why a card of a voice rule offers no drop (contextDeckCard.DropRefused).
const (
	// dropRefusedPack: kapi.yaml binds a starter pack. A checkout reads the
	// rules from the pack, so a change to the profile here would not reach it.
	dropRefusedPack = "starter_pack"
	// dropRefusedOverride: a channel or a persona of the voice sets the rule in
	// a style of its own, which is changed where the voice is edited.
	dropRefusedOverride = "override"
	// dropRefusedNoPermission: the reader may not change voices here, or the
	// request comes from a tool or with an API token.
	dropRefusedNoPermission = "no_permission"
	// dropRefusedElsewhere: the voice also applies where the reader does not
	// manage voices.
	dropRefusedElsewhere = "elsewhere"
)

const deckOutcomeRestored = "restored"

// The notes a write of the deck has in the log when the reviewer wrote none.
const (
	voiceDropNote = "removed in Bowrain's review"
	voiceUndoNote = "put back in Bowrain's review"
)

// errVoiceRuleMoved is a rule that somebody changed or removed after its card
// was dealt.
var errVoiceRuleMoved = errors.New("the voice rule changed since the card was dealt")

// voiceDropRefusal is why no reader can drop the rule of a card, or empty.
// profile is resolved, so the rules of a channel's or a persona's own style are
// the ones it shows (coreprofile.ResolveProfile). A rule that such a style has
// as well would stay in force there.
func voiceDropRefusal(card contextDeckCard, profile *coreprofile.VoiceProfile, packed map[string]bool) string {
	if packed[strings.ToLower(profile.Name)] {
		return dropRefusedPack
	}
	has := func(style *coreprofile.StyleRules) bool {
		if style == nil {
			return false
		}
		return slices.ContainsFunc(*voiceRules(style, card.Pattern.List), func(p coreprofile.Pattern) bool {
			id, _ := patternIdentity(card.Pattern.List, p)
			return id == card.Item.ID
		})
	}
	for _, o := range profile.Channels {
		if has(o.Style) {
			return dropRefusedOverride
		}
	}
	for _, o := range profile.Personas {
		if has(o.Style) {
			return dropRefusedOverride
		}
	}
	return ""
}

// packedVoices are the names, in lower case, of the voices for which kapi.yaml
// binds a starter pack.
func (s *Server) packedVoices(ctx context.Context, src deckSource) (map[string]bool, error) {
	unread := func(err error) error {
		return &jobs.ContextUnreadError{Part: "the voices in kapi.yaml", Project: src.project.Name, Err: err}
	}
	recipe, err := platstore.GovernanceProject(ctx, s.ContentStore, src.project.ID, reviewInboxStream)
	if err != nil {
		return nil, unread(err)
	}
	out := map[string]bool{}
	if recipe == nil {
		return out, nil
	}
	now, read := time.Now().UTC(), map[string]bool{}
	for _, col := range recipe.Collections {
		at, err := recipe.ResolveGovernanceAt(col.Name, now)
		if err != nil {
			return nil, unread(err)
		}
		if at == nil || at.Voice == nil || at.Voice.Pack == "" || read[at.Voice.Pack] {
			continue
		}
		read[at.Voice.Pack] = true
		pack, err := packs.Load(at.Voice.Pack)
		if err != nil {
			continue // this server has no pack of the name, so no rule here comes from it
		}
		out[strings.ToLower(pack.Name)] = true
	}
	return out, nil
}

// voiceDropRight is why the reader may drop no voice rule of the project, or
// empty for one who may. They may when their change to the profile takes effect
// at once, as it does on the web, and they signed in themselves.
func (rv deckReviewer) voiceDropRight(ctx context.Context, projectID string) (string, error) {
	if !rv.signedIn || rv.terms == nil || !rv.perms.Has(platauth.PermManageVoice) {
		return dropRefusedNoPermission, nil
	}
	p, err := rv.terms.everywhere(ctx, projectID)
	if err != nil {
		return "", err
	}
	if admission.SuggestsVoices(p) {
		return dropRefusedElsewhere, nil
	}
	return "", nil
}

// judgeDrop offers the drop of a voice rule, or states why there is none. right
// is the reader's (voiceDropRight).
func (card *contextDeckCard) judgeDrop(right string, bound bool) {
	if !bound {
		card.DropRefused = ""
		return
	}
	if card.DropRefused = cmp.Or(card.DropRefused, right); card.DropRefused != "" {
		return
	}
	at := slices.Index(card.Actions, deckActionLater)
	card.Actions = slices.Insert(card.Actions, at, deckActionReject)
}

// voiceRules is one of the two lists of pattern rules in a style.
func voiceRules(style *coreprofile.StyleRules, list string) *[]coreprofile.Pattern {
	if list == deckListRequired {
		return &style.RequiredPatterns
	}
	return &style.ProhibitedPatterns
}

// dropVoiceRule takes the card's rule out of its voice profile, as the card
// showed it.
func (s *Server) dropVoiceRule(c *echo.Context, src deckSource, rv deckReviewer, card contextDeckCard, req contextDeckDecideRequest) error {
	if err := s.holdRetire(c, src, rv, card); err != nil {
		return err
	}
	if err := s.requireVoiceWrite(c); err != nil {
		return err
	}
	var dropped coreprofile.Pattern
	res, err := s.changeVoiceProfile(c, card.Item.Profile, cmp.Or(req.Note, voiceDropNote), func(p *coreprofile.VoiceProfile) (bool, error) {
		rules := voiceRules(&p.Style, card.Pattern.List)
		kept := slices.DeleteFunc(slices.Clone(*rules), func(rule coreprofile.Pattern) bool {
			_, rev := patternIdentity(card.Pattern.List, rule)
			if rev == card.Revision {
				dropped = rule
			}
			return rev == card.Revision
		})
		if len(kept) == len(*rules) {
			return false, errVoiceRuleMoved
		}
		*rules = kept
		return true, nil
	})
	if errors.Is(err, errVoiceRuleMoved) || errors.Is(err, errVoiceProfileGone) {
		return s.refuseStaleCard(c, src, rv, card)
	}
	if err != nil {
		return s.refuseVoiceWrite(c, err)
	}
	if res.Suggested {
		return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: deckOutcomeSuggested})
	}
	s.emitVoiceRuleChange(c, src, card.Item, platev.ContextOpDrop, card.Pattern.List, dropped, req.Note)
	return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: deckOutcomeDropped, Undo: res.Op})
}

// contextDeckUndoRequest puts back what a decision took out.
type contextDeckUndoRequest struct {
	// Item is the item of the card the decision was about.
	Item contextop.ItemRef `json:"item"`
	// Undo is what the decision answered with (contextDeckDecideResponse.Undo).
	Undo string `json:"undo"`
}

// contextDeckUndoResponse is what an undo did: restored, or suggested when the
// member lost the right to manage voices while the request ran.
type contextDeckUndoResponse struct {
	Outcome string `json:"outcome"`
}

// HandleContextDeckUndo serves POST /:ws/:id/context/deck/undo: it puts a
// voice rule back that the member dropped, at its place and as it was. What
// changed in the profile since then stays. An undo that is sent again finds the
// rule and changes nothing.
func (s *Server) HandleContextDeckUndo(c *echo.Context) error {
	var req contextDeckUndoRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	src, rv, err := s.deckRequest(c)
	if errors.Is(err, errNoProject) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
	}
	if err != nil {
		return serverErr(c, err)
	}
	right, err := rv.voiceDropRight(c.Request().Context(), src.project.ID)
	if err != nil {
		return serverErr(c, err)
	}
	if right != "" {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "you may not change this voice", Code: deckCodeNotOffered})
	}
	was, err := src.droppedVoice(req)
	if err != nil {
		return serverErr(c, err)
	}
	if was == nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "there is no such drop to undo"})
	}
	if src.memberOf(req.Undo) != rv.userID {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "only the member who dropped the rule can undo it here", Code: deckCodeNotOffered})
	}
	if err := s.requireVoiceWrite(c); err != nil {
		return err
	}
	var list string
	var back coreprofile.Pattern
	res, err := s.changeVoiceProfile(c, req.Item.Profile, voiceUndoNote, func(p *coreprofile.VoiceProfile) (changed bool, err error) {
		for _, l := range []string{deckListProhibited, deckListRequired} {
			rules := voiceRules(&p.Style, l)
			next, rule, err := putBack(l, *voiceRules(&was.Style, l), *rules, req.Item.ID)
			if err != nil {
				return false, err
			}
			if len(next) != len(*rules) {
				*rules, list, back, changed = next, l, rule, true
			}
		}
		return changed, nil
	})
	if errors.Is(err, errVoiceRuleMoved) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "somebody wrote this rule again since it was dropped", Code: deckCodeStale})
	}
	if err != nil {
		return s.refuseVoiceWrite(c, err)
	}
	if res.Suggested {
		return c.JSON(http.StatusOK, contextDeckUndoResponse{Outcome: deckOutcomeSuggested})
	}
	if res.Op != "" {
		s.emitVoiceRuleChange(c, src, req.Item, platev.ContextOpAdd, list, back, "")
	}
	return c.JSON(http.StatusOK, contextDeckUndoResponse{Outcome: deckOutcomeRestored})
}

// droppedVoice is the voice profile as it was before the write that req undoes,
// or nil when the log has no such write of the item's profile, or the profile
// did not have the item's rule.
func (src deckSource) droppedVoice(req contextDeckUndoRequest) (*coreprofile.VoiceProfile, error) {
	if req.Undo == "" || req.Item.Kind != contextop.ItemVoiceRule {
		return nil, nil
	}
	for _, r := range src.records {
		if r.ID != req.Undo || r.Voice == nil || r.Voice.Profile != req.Item.Profile || r.Voice.Previous == "" {
			continue
		}
		was, err := coreprofile.LoadProfileYAML(strings.NewReader(r.Voice.Previous))
		if err != nil {
			return nil, err
		}
		for list, rules := range patternLists(was) {
			if slices.ContainsFunc(rules, func(p coreprofile.Pattern) bool { return isPattern(list, p, req.Item.ID) }) {
				return was, nil
			}
		}
	}
	return nil, nil
}

// isPattern reports whether a rule of the list has the id.
func isPattern(list string, p coreprofile.Pattern, id string) bool {
	got, _ := patternIdentity(list, p)
	return got == id
}

// putBack returns the rules of now with the rule id as was has it, and that
// rule. Its place is in front of the first rule after it in was that now has too,
// and otherwise at the end. A rule of that id in now which was does not have is
// one that somebody wrote since (errVoiceRuleMoved).
func putBack(list string, was, now []coreprofile.Pattern, id string) ([]coreprofile.Pattern, coreprofile.Pattern, error) {
	var back coreprofile.Pattern
	at := func(rules []coreprofile.Pattern, p coreprofile.Pattern) int {
		_, rev := patternIdentity(list, p)
		return slices.IndexFunc(rules, func(o coreprofile.Pattern) bool {
			_, held := patternIdentity(list, o)
			return held == rev
		})
	}
	for _, p := range now {
		if isPattern(list, p, id) && at(was, p) < 0 {
			return nil, back, errVoiceRuleMoved
		}
	}
	out := slices.Clone(now)
	for i, p := range was {
		if !isPattern(list, p, id) || at(out, p) >= 0 {
			continue
		}
		place := len(out)
		for _, next := range was[i+1:] {
			if j := at(out, next); j >= 0 {
				place = j
				break
			}
		}
		out, back = slices.Insert(out, place, p), p
	}
	return out, back, nil
}

// changeVoiceProfile makes one change to a voice profile of the workspace, in
// the name of the member of the request, and makes it again on what is there
// when somebody else saved the profile in between. change gets a copy whose
// lists are the stored ones, so it writes new lists. It reports whether it
// changed anything. The caller has admitted the write (requireVoiceWrite).
func (s *Server) changeVoiceProfile(c *echo.Context, id, note string, change func(p *coreprofile.VoiceProfile) (bool, error)) (voicewrite.Result, error) {
	ctx := c.Request().Context()
	for range fieldSaveRounds {
		held, rev, err := s.voiceProfileAt(ctx, c, id)
		if err != nil {
			return voicewrite.Result{}, err
		}
		id = held.ID
		next := *held
		changed, err := change(&next)
		if err != nil || !changed {
			return voicewrite.Result{Profile: held}, err
		}
		next.UpdatedAt = time.Now().UTC()
		res, err := s.writeVoiceProfile(ctx, held.Scope, memberVoiceUpdate(requestActorOf(c), held, &next, rev, note))
		if errors.Is(err, storage.ErrStale) || errors.Is(err, bvoice.ErrProfileNotFound) {
			continue
		}
		return res, err
	}
	return voicewrite.Result{}, storage.ErrBusy
}

// emitVoiceRuleChange publishes that the member of the request took a rule out
// of a voice or put it back. note is the reason they wrote.
func (s *Server) emitVoiceRuleChange(c *echo.Context, src deckSource, item contextop.ItemRef, op platev.ContextOperation, list string, rule coreprofile.Pattern, note string) {
	change := voiceRuleChange(c, op, item.ID)
	change.Profile, change.Note = item.Profile, note
	sample := platev.ContextSample{Kind: platev.ContextItemVoiceRule, Operation: op}
	if words := coreprofile.PatternWords(rule.Regex); list == deckListProhibited && len(words) > 0 {
		sample.Term = strings.Join(words, ", ")
	} else {
		sample.Text = cmp.Or(rule.Description, rule.Regex)
	}
	change.Samples = nil
	change.AddSample(sample)
	s.emitContextChange(c, platev.EventContextRecorded, src.project.ID, item.ID, change)
}
