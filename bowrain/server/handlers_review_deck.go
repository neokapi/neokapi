package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bwblockstore "github.com/neokapi/neokapi/bowrain/store/blockstore"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	coreobserve "github.com/neokapi/neokapi/core/observe"
	"github.com/neokapi/neokapi/core/passage"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/reviewdeck"
	"github.com/neokapi/neokapi/terms"
	"golang.org/x/sync/errgroup"
)

// The review deck: the translations waiting for review in one language,
// grouped by the attention each needs (reviewdeck.ClassifyDeckCard) and
// ordered fast, closer, then desk. Each card carries what a reviewer decides
// on and the revisions a decision binds to, so a client sends a change set
// straight from the card.
//
// A translation's group is computed once and kept (store.ReviewDeckFacts)
// until a row it was read from changes. A request classifies what is new in
// bounded batches, then reads, orders and counts the deck in SQL, and reads
// blocks whole only for the page it returns.

const (
	// deckClassifyBatch is how many translations one classification pass
	// reads whole.
	deckClassifyBatch = 200
	// deckClassifyBudget bounds the translations one request classifies. What
	// is left is counted as unclassified and classified by the next request.
	deckClassifyBudget = 2000
	// deckNoteLimit bounds the check notes one card carries.
	deckNoteLimit = 3
	// deckCopyLimit bounds the copies one page reads. A copy past it stays
	// in the deck and is dealt once the card's decision lands.
	deckCopyLimit = 500
)

// deckNote is one line about a card: a check finding, a term the source
// uses, the voice score, or the pre-review's reason.
type deckNote struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// deckCard is one translation waiting for review.
type deckCard struct {
	BlockID  string `json:"block_id"`
	ItemName string `json:"item_name"`
	// Place is where the text stands in its document, in a reader's words.
	Place passage.Place `json:"place"`
	// ContentKey names the block as navigation does: `block:<content_key>`
	// opens its page, its Why and its decisions (GET .../context/neighbours).
	ContentKey   string `json:"content_key"`
	CollectionID string `json:"collection_id"`
	Locale       string `json:"locale"`

	SourceRuns []model.Run `json:"source_runs"`
	TargetRuns []model.Run `json:"target_runs"`
	SourceText string      `json:"source_text"`
	TargetText string      `json:"target_text"`
	// TargetEditText is the translation in the placeholder form a set_content
	// text takes, each code an <x id="…"/>.
	TargetEditText string `json:"target_edit_text"`
	// SourceRevision is the revision a change set's basis names, and
	// TargetRevision the revision its if_match names.
	SourceRevision string `json:"source_revision"`
	TargetRevision string `json:"target_revision"`
	TargetStatus   string `json:"target_status,omitempty"`

	PreReview            *preReviewView       `json:"pre_review,omitempty"`
	FindingsCount        int                  `json:"findings_count"`
	FailingFindingsCount int                  `json:"failing_findings_count"`
	TermCompliance       store.TermCompliance `json:"term_compliance,omitempty"`
	VoiceScore           *int                 `json:"voice_score,omitempty"`
	VoiceBar             *int                 `json:"voice_bar,omitempty"`
	Notes                []deckNote           `json:"notes"`
	// OwnWork is a translation the caller wrote by hand: its last writer,
	// or a person credited with writing its wording in another file
	// (store.TargetCredit). Work they directed is not: they may review it
	// (a self-review in a team).
	OwnWork bool `json:"own_work"`
	// WrittenBy names the member the block history last records writing the
	// translation. CoAuthored says an agent or an AI model co-authored it,
	// as the translation's origin records it, and CoAuthor names that agent
	// or model when the origin does (git-style: the member is the author,
	// the agent a co-author). Mine says the caller directed that work.
	WrittenBy  string `json:"written_by,omitempty"`
	CoAuthored bool   `json:"co_authored,omitempty"`
	CoAuthor   string `json:"co_author,omitempty"`
	Mine       bool   `json:"mine,omitempty"`
	// SelfReview is the self-review of the translation at its current
	// wording: the member who directed the work checked it, and a peer's
	// approval decides it.
	SelfReview *deckSelfReview `json:"self_review,omitempty"`

	Group  reviewdeck.DeckGroup `json:"group"`
	Reason string               `json:"reason"`
	// ReasonCode names Reason for a client that words it itself.
	ReasonCode reviewdeck.DeckReason `json:"reason_code,omitempty"`
	// Copies are the other translations waiting with the same source and the
	// same translation. A decision on the card is meant for each of them,
	// so a client sends one change set with an operation per copy.
	Copies []deckCopy `json:"copies,omitempty"`
}

// deckCopy is a translation a card stands for, with the revisions a change
// set binds to.
type deckCopy struct {
	BlockID        string        `json:"block_id"`
	ItemName       string        `json:"item_name"`
	Place          passage.Place `json:"place"`
	CollectionID   string        `json:"collection_id"`
	SourceRevision string        `json:"source_revision"`
	TargetRevision string        `json:"target_revision"`
}

type deckCounts struct {
	deckWaiting
	// Total is the classified part of Waiting: the cards the deck can deal
	// now. The unclassified rest is grouped by a later request.
	Total int `json:"total"`
	// Agent, Person and Mine count the waiting translations by
	// co-authorship, with the request's other filters and without its
	// ?coauthored=, under the names the context deck's counts use.
	Agent  int `json:"agent"`
	Person int `json:"person"`
	Mine   int `json:"mine"`
}

// coAuthoredCounts counts a review queue by co-authorship, as the context
// deck's counts do (contextDeckCounts): Agent the translations an agent or
// an AI model co-authored, Person the rest, Mine the co-authored ones the
// caller pushed. Total is all of them.
type coAuthoredCounts struct {
	Total  int `json:"total"`
	Agent  int `json:"agent"`
	Person int `json:"person"`
	Mine   int `json:"mine"`
}

type reviewDeckResponse struct {
	Locale     string                `json:"locale"`
	Cards      []deckCard            `json:"cards"`
	Counts     deckCounts            `json:"counts"`
	NextCursor string                `json:"next_cursor"`
	Policy     reviewdeck.DeckPolicy `json:"policy"`
	// Pinned is the block set a `pinned` request narrows the deck to.
	Pinned *pinnedReviewScope `json:"pinned,omitempty"`
	// Held is set while the plan holds translations back until the
	// context is decided: the deck then deals only the exceptions (the
	// desk group), and Held counts the rest.
	Held *deckHeld `json:"held,omitempty"`
}

// encodeDeckCursor is the opaque form of a deck position.
func encodeDeckCursor(k store.ReviewDeckKey) string {
	raw, _ := json.Marshal([]any{k.Priority, k.GroupRank, k.ItemName, k.Position, k.BlockID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeDeckCursor(s string) (store.ReviewDeckKey, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return store.ReviewDeckKey{}, err
	}
	var parts []any
	if err := json.Unmarshal(raw, &parts); err != nil || len(parts) != 5 {
		return store.ReviewDeckKey{}, errors.New("malformed cursor")
	}
	prio, ok0 := parts[0].(float64)
	rank, ok1 := parts[1].(float64)
	item, ok2 := parts[2].(string)
	pos, ok3 := parts[3].(float64)
	bid, ok4 := parts[4].(string)
	if !ok0 || !ok1 || !ok2 || !ok3 || !ok4 {
		return store.ReviewDeckKey{}, errors.New("malformed cursor")
	}
	return store.ReviewDeckKey{Priority: int(prio), GroupRank: int(rank), ItemName: item, Position: int(pos), BlockID: bid}, nil
}

// deckPolicy is the policy the server's deck applies.
func (s *Server) deckPolicy() reviewdeck.DeckPolicy {
	return s.ReviewDeckPolicy.WithDefaults()
}

// deckPolicyKey names a policy in the facts computed under it.
//
// checks names the checks a translation is held to and the revision of what
// they determine, voice how its voice score is found, and original the rule for
// a translation whose original changed. Facts computed another way are not
// fresh, so a change to one of them changes the key, and every deck classifies
// its translations again.
func deckPolicyKey(p reviewdeck.DeckPolicy) string {
	return fmt.Sprintf("long=%d;fast=%d;checks=point-%s;voice=%d;original=1", p.LongSourceChars, p.FastMinScore, shipGateAlgorithm, store.ShipVoiceScoring)
}

// deckRank is a group's place in deck order. A card set aside
// (reviewdeck.DeckAside) ranks below 0, which keeps it out of the deck's
// pages and counts until its facts no longer hold.
func deckRank(g reviewdeck.DeckGroup) int { return slices.Index(reviewdeck.DeckGroups, g) }

// HandleGetReviewDeck answers the review deck for one language.
//
// GET /:ws/:id/review-deck/:ref?locale=nb&limit=50&cursor=&group=&collection=&rule=&pinned=&coauthored=
//
// pinned narrows the deck to a pinned collection's blocks (pinnedScopeOf).
// coauthored=agent narrows it to the translations an agent or an AI model
// wrote, and coauthored=mine to those of them the caller pushed.
func (s *Server) HandleGetReviewDeck(c *echo.Context) error {
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	decks, ok := store.ReviewDeckStores(s.ContentStore)
	if !ok {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "the review deck needs the PostgreSQL content store"})
	}
	loc := strings.TrimSpace(c.QueryParam("locale"))
	if loc == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "locale is required"})
	}
	if err := s.requireLanguagePermission(c, platauth.PermReview, loc); err != nil {
		return err
	}
	limit, _ := pageParams(c, 50, 200)
	rank := -1
	if g := strings.TrimSpace(c.QueryParam("group")); g != "" {
		if rank = deckRank(reviewdeck.DeckGroup(g)); rank < 0 {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "group is fast, closer or desk"})
		}
	}
	var after *store.ReviewDeckKey
	if raw := strings.TrimSpace(c.QueryParam("cursor")); raw != "" {
		key, err := decodeDeckCursor(raw)
		if err != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "cursor is not one this endpoint returned"})
		}
		after = &key
	}

	ctx := c.Request().Context()
	pid := projectParam(c)
	stream := streamParam(c)
	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}
	policy := s.deckPolicy()
	scope, pi, err := s.involvementScopeOf(ctx, proj, stream)
	if err != nil {
		return serverErr(c, err)
	}
	q := store.ReviewDeckQuery{ProjectID: pid, Stream: stream, Locale: loc, Policy: deckPolicyKey(policy)}
	scope.apply(&q)
	// What the caller self-reviewed waits for a peer, not for them.
	q.SelfReviewedBy, _ = c.Get("user_id").(string)
	if c.QueryParams().Has("collection") {
		scope := strings.TrimSpace(c.QueryParam("collection"))
		q.CollectionID = &scope
	}
	pin, handled, err := s.pinnedScopeOf(c)
	if handled || err != nil {
		return err
	}
	if pin != nil {
		q.ContentKeys = pin.contentKeys()
	}

	wsID, _ := c.Get("workspace_id").(string)
	if _, err := s.classifyDeck(ctx, wsID, decks, proj, q, policy, deckClassifyBudget); err != nil {
		return gateErr(c, err)
	}
	// rule narrows the classified deck to the translations with a finding of
	// one rule (the review plan's exceptions by rule), after classifying the
	// whole deck.
	q.Rule = strings.TrimSpace(c.QueryParam("rule"))
	switch co := c.QueryParam("coauthored"); co {
	case "":
	case store.CoAuthoredAgent, store.CoAuthoredMine:
		q.CoAuthored = co
		q.DirectedBy, _ = c.Get("user_id").(string)
	default:
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: fmt.Sprintf("coauthored %q is neither agent nor mine", co)})
	}
	// The counts, the counts by co-authorship and the page each read the
	// language's whole queue and none reads another's answer, so they run
	// side by side: the request waits for the slowest rather than the sum.
	directedBy, _ := c.Get("user_id").(string)
	var (
		counts deckSplit
		co     deckCoAuthoredSplits
		held   bool
		rows   []store.ReviewDeckRow
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var err error
		counts, err = countDeckSplit(gctx, decks, q, pi)
		return err
	})
	g.Go(func() error {
		var err error
		// The request's own co-authorship is the counts above, so only the
		// other values are counted here.
		co, err = deckCoAuthoredCounts(gctx, decks, q, pi, directedBy, q.CoAuthored)
		return err
	})
	g.Go(func() error {
		// While the plan holds translations back, the deck deals the desk
		// group alone, outside the collections under every: a request for
		// another group gets their cards only.
		var err error
		if held, err = s.translationsHeld(gctx, wsID, proj, pi); err != nil {
			return err
		}
		pq := q
		if held {
			pq.Hold = pi.storeHold()
		}
		rows, err = decks.ListReviewDeck(gctx, pq, rank, after, limit+1)
		return err
	})
	if err := g.Wait(); err != nil {
		return serverErr(c, err)
	}
	co[q.CoAuthored] = counts

	out := reviewDeckResponse{Locale: loc, Cards: []deckCard{}, Policy: policy, Pinned: pin}
	out.Counts.deckWaiting = counts.waiting(held)
	if held && (q.CollectionID == nil || pi.heldIn(*q.CollectionID)) {
		out.Held = &deckHeld{Count: out.Counts.Held, Reason: heldContext}
	}
	out.Counts.Total = out.Counts.Waiting - out.Counts.Unclassified
	out.Counts.Agent, out.Counts.Person, out.Counts.Mine = co.waiting(held, store.CoAuthoredAgent), co.person(held), co.waiting(held, store.CoAuthoredMine)
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		out.NextCursor = encodeDeckCursor(store.ReviewDeckKey{
			Priority: last.Priority, GroupRank: last.Facts.GroupRank, ItemName: last.ItemName, Position: last.Position, BlockID: last.BlockID,
		})
	}
	cards, err := s.deckPage(ctx, c, proj, stream, loc, rows)
	if err != nil {
		return gateErr(c, err)
	}
	if err := s.deckCopies(ctx, decks, proj, q, cards); err != nil {
		return serverErr(c, err)
	}
	out.Cards = cards
	return c.JSON(http.StatusOK, out)
}

// classifyDeck computes the facts of the deck's translations that have none,
// or whose facts no longer hold, at most budget in one call, and returns how
// many it classified. The translations to classify are listed once, because the
// listing reads every translation of the deck that waits. They are then
// classified deckClassifyBatch at a time, and only a batch's blocks are read
// whole. A deck request classifies deckClassifyBudget; the background sorter
// (deckSorter) classifies the rest.
func (s *Server) classifyDeck(ctx context.Context, wsID string, decks store.ReviewDeckStore, proj *store.Project, q store.ReviewDeckQuery, policy reviewdeck.DeckPolicy, budget int) (done int, err error) {
	// A trace leaves the workspace, so the span holds a count, and no text,
	// name or id.
	ctx, span := coreobserve.Start(ctx, "review.deck", "review deck: sort translations")
	defer func() {
		span.SetAttr("sorted", strconv.Itoa(done))
		span.End(err)
	}()
	entries, err := decks.UnclassifiedReview(ctx, q, budget)
	if err != nil || len(entries) == 0 {
		return 0, err
	}
	gate, err := s.resolveTermGate(ctx, proj, q.Stream, wsID, []model.LocaleID{model.LocaleID(q.Locale)})
	if err != nil {
		return 0, err
	}
	points := s.newPointChecks(ctx, proj, q.Stream)
	for batch := range slices.Chunk(entries, deckClassifyBatch) {
		if err := s.classifyDeckBatch(ctx, decks, proj, q, policy, gate, points, batch); err != nil {
			return done, err
		}
		done += len(batch)
	}
	return done, nil
}

// classifyDeckBatch computes and stores the facts of entries. Facts are stored
// with the dates and revisions their entry was listed with, so those of a
// translation that changed after the listing do not hold, and the next call
// classifies it again.
func (s *Server) classifyDeckBatch(ctx context.Context, decks store.ReviewDeckStore, proj *store.Project, q store.ReviewDeckQuery, policy reviewdeck.DeckPolicy, gate *termGate, points *derivePointChecks, entries []store.ReviewDeckEntry) error {
	targetLoc := model.LocaleID(q.Locale)
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		if !slices.Contains(ids, e.BlockID) {
			ids = append(ids, e.BlockID)
		}
	}
	byID, err := s.deckBlocks(ctx, proj.ID, q.Stream, ids)
	if err != nil {
		return err
	}
	preReviews, err := s.ContentStore.PreReviews(ctx, proj.ID, q.Stream, ids)
	if err != nil {
		slog.WarnContext(ctx, "review deck: read pre-reviews failed", "project", proj.ID, "error", err)
	}
	facts := make([]store.ReviewDeckFacts, 0, len(entries))
	for _, e := range entries {
		sb := byID[e.BlockID]
		if sb == nil {
			continue
		}
		// Facts are kept until the text or the policy changes, so none is
		// recorded from checks that could not be read.
		checks, err := points.resolve(ctx, e.ItemName, targetLoc)
		if err != nil {
			return fmt.Errorf("%w: %w", errRulesUnread, err)
		}
		facts = append(facts, deckFactsFor(ctx, sb, e, targetLoc, checks, gate, preReviews, policy, q.Policy))
	}
	if err := decks.RecordReviewDeckFacts(ctx, proj.ID, q.Stream, facts); err != nil {
		return err
	}
	// Classifying moves translations between the deck's groups, which
	// the plan's snapshot counts.
	s.touchPlanSnapshot(proj.ID)
	return nil
}

// deckBlocks reads the named blocks whole, keyed by id.
func (s *Server) deckBlocks(ctx context.Context, pid, stream string, ids []string) (map[string]*venue.StoredBlock, error) {
	out := make(map[string]*venue.StoredBlock, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	stored, err := s.ContentStore.GetBlocks(ctx, store.BlockQuery{ProjectID: pid, Stream: stream, IDs: ids})
	if err != nil {
		return nil, err
	}
	for _, sb := range stored {
		if sb.Block != nil {
			out[sb.Block.ID] = sb
		}
	}
	return out, nil
}

// placesOf says where each block stands in its document, by block id. A block
// whose heading cannot be read is still said to be in its cell.
func (s *Server) placesOf(ctx context.Context, pid, stream string, blocks map[string]*venue.StoredBlock) map[string]passage.Place {
	var above map[string]store.HeadingAbove
	if h, ok := s.ContentStore.(store.HeadingReader); ok {
		var err error
		if above, err = h.HeadingsAbove(ctx, pid, stream, slices.Collect(maps.Keys(blocks))); err != nil {
			slog.WarnContext(ctx, "read the headings above texts failed", "project", pid, "error", err)
		}
	}
	out := make(map[string]passage.Place, len(blocks))
	for id, sb := range blocks {
		out[id] = passage.PlaceOf(sb.Block, above[id].Runs, s.namesBlocksByKey(above[id].Format))
	}
	return out
}

// deckFactsFor computes one translation's facts and places it in its group:
// the checks at the item's point, the voice bar, the pre-review score, and what the ledger says about the source and
// an earlier rejection.
func deckFactsFor(
	ctx context.Context,
	sb *venue.StoredBlock,
	e store.ReviewDeckEntry,
	loc model.LocaleID,
	checks jobs.PointChecks,
	gate *termGate,
	preReviews []store.PreReview,
	policy reviewdeck.DeckPolicy,
	policyKey string,
) store.ReviewDeckFacts {
	b := sb.Block
	facts := reviewdeck.DeckFacts{SourceChars: utf8.RuneCountInString(model.RunsText(b.SourceRuns()))}
	out := store.ReviewDeckFacts{BlockID: e.BlockID, Locale: e.Locale, Basis: e.Basis, Policy: policyKey}

	// The checks at the item's point, as a derive holds the translation to
	// them (jobs.CheckAtPoint): a translation fails here when it fails there.
	var rules store.RuleTallies
	verdict := jobs.CheckAtPoint(ctx, b, checks)
	for _, f := range verdict.Findings {
		facts.Findings++
		if f.Fails && !f.Suggested {
			facts.FailingFindings++
		}
		family := f.Check
		if family == "" {
			family = f.Category
		}
		rules.Add(jobs.FindingRuleTally(family, f))
	}
	out.TermCompliance = verdict.Terms
	if verdict.TermRule.Count > 0 {
		facts.Findings++
		rules.Add(verdict.TermRule)
	}
	if verdict.Terms == store.TermComplianceViolation {
		facts.FailingFindings++
	}
	if verdict.Failing != "" && facts.FailingFindings == 0 {
		// A check that fails the translation without a finding of its own:
		// one that could not run, or the older-prompt check.
		facts.Findings++
		facts.FailingFindings++
	}
	out.VoiceScore, out.VoiceBar = gate.voiceShown(b, sb.ItemName, loc)
	if out.VoiceScore != nil && *out.VoiceScore < *out.VoiceBar {
		facts.Findings++
	}
	if pr := freshPreReview(preReviews, sb, loc); pr != nil {
		score := pr.Score
		facts.Score = &score
	}
	switch e.DecisionState {
	case venue.ReviewStateApproved:
		facts.Stale = e.DecisionBasis != "" && sb.SourceRevision != "" && e.DecisionBasis != sb.SourceRevision
	case venue.ReviewStateRejected:
		current := model.TargetRevision(b, loc)
		facts.Rejected = e.DecisionRevision == current
		facts.RejectedRedraft = e.DecisionRevision != "" && e.DecisionRevision != current
	}
	facts.OriginalChanged = venue.TranslationStale(b, model.Variant(loc),
		venue.UnitDecision{ReviewState: e.DecisionState, Basis: e.DecisionBasis, Revision: e.DecisionRevision}, sb.SourceRevision)
	group, reason := reviewdeck.ClassifyDeckCard(facts, policy)
	out.Group, out.GroupRank, out.Reason = string(group), deckRank(group), reason
	out.Findings, out.Failing = facts.Findings, facts.FailingFindings
	out.Rules = rules.Top(store.RuleTallyLimit)
	return out
}

// deckPage builds the cards of one page: the only blocks a deck request reads
// whole besides the ones it classifies.
func (s *Server) deckPage(ctx context.Context, c *echo.Context, proj *store.Project, stream, loc string, rows []store.ReviewDeckRow) ([]deckCard, error) {
	if len(rows) == 0 {
		return []deckCard{}, nil
	}
	targetLoc := model.LocaleID(loc)
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.BlockID)
	}
	byID, err := s.deckBlocks(ctx, proj.ID, stream, ids)
	if err != nil {
		return nil, err
	}
	places := s.placesOf(ctx, proj.ID, stream, byID)
	preReviews, err := s.ContentStore.PreReviews(ctx, proj.ID, stream, ids)
	if err != nil {
		slog.WarnContext(ctx, "review deck: read pre-reviews failed", "project", proj.ID, "error", err)
	}
	var wrote map[store.TargetRef]string
	var credits map[store.TargetRef]store.TargetCredit
	actor, _ := c.Get("user_id").(string)
	names := map[string]string{}
	if authors, ok := s.ContentStore.(store.TargetAuthorStore); ok {
		if wrote, err = authors.LastTargetAuthors(ctx, proj.ID, stream, ids, []string{loc}); err != nil {
			slog.WarnContext(ctx, "review deck: read target authors failed", "project", proj.ID, "error", err)
		}
		if credits, err = authors.TargetCredits(ctx, proj.ID, stream, ids, []string{loc}); err != nil {
			slog.WarnContext(ctx, "review deck: read credited writers failed", "project", proj.ID, "error", err)
		}
	}
	var selfReviews map[store.TargetRef]store.SelfReview
	var directed map[store.TargetRef]bool
	if authors, ok := s.ContentStore.(store.TargetAuthorStore); ok {
		if selfReviews, err = authors.SelfReviews(ctx, proj.ID, stream, ids, []string{loc}); err != nil {
			slog.WarnContext(ctx, "review deck: read self-reviews failed", "project", proj.ID, "error", err)
		}
		// Work the caller directed is theirs to review: alone, their
		// approval decides it; in a team it records their self-review.
		if directed, err = authors.DirectedTargets(ctx, proj.ID, stream, ids, []string{loc}); err != nil {
			slog.WarnContext(ctx, "review deck: read directed targets failed", "project", proj.ID, "error", err)
		}
	}
	tb := s.deckTerms(ctx, c.Param("ws"), proj.ID)
	// A card shows the score of the words it shows, against the voice in force
	// now. Its facts, which place it in a group, may have been computed under
	// an earlier voice (reviewDeckFresh).
	gate, err := s.resolveTermGate(ctx, proj, stream, proj.WorkspaceID, []model.LocaleID{targetLoc})
	if err != nil {
		return nil, err
	}

	cards := make([]deckCard, 0, len(rows))
	for _, r := range rows {
		sb := byID[r.BlockID]
		if sb == nil {
			continue
		}
		b := sb.Block
		r.Facts.VoiceScore, r.Facts.VoiceBar = gate.voiceShown(b, sb.ItemName, targetLoc)
		target, _ := b.TargetEdition(targetLoc)
		card := deckCard{
			BlockID:              b.ID,
			ContentKey:           bwblockstore.ContentKey(sb),
			ItemName:             r.ItemName,
			Place:                places[b.ID],
			CollectionID:         r.CollectionID,
			Locale:               r.Locale,
			SourceRuns:           nonNilRuns(b.SourceRuns()),
			TargetRuns:           nonNilRuns(target.Runs),
			SourceText:           model.RunsDisplayText(b.SourceRuns()),
			TargetText:           model.RunsDisplayText(target.Runs),
			TargetEditText:       model.RunsEditText(target.Runs),
			SourceRevision:       check.SourceRevision(b, proj.DefaultSourceLanguage),
			TargetRevision:       store.TargetRevision(sb, targetLoc),
			TargetStatus:         string(target.Status),
			FindingsCount:        r.Facts.Findings,
			FailingFindingsCount: r.Facts.Failing,
			TermCompliance:       r.Facts.TermCompliance,
			VoiceScore:           r.Facts.VoiceScore,
			VoiceBar:             r.Facts.VoiceBar,
			Notes:                []deckNote{},
			OwnWork:              ownWork(wrote, credits, directed, store.TargetRef{BlockID: r.BlockID, Locale: r.Locale}, actor),
			Group:                reviewdeck.DeckGroup(r.Facts.Group),
			Reason:               r.Facts.Reason,
			ReasonCode:           reviewdeck.DeckReasonOf(r.Facts.Reason),
		}
		writer := wrote[store.TargetRef{BlockID: r.BlockID, Locale: r.Locale}]
		if writer != "" {
			card.WrittenBy = s.memberAuthor(ctx, writer, names).Name
		}
		card.CoAuthor, card.CoAuthored = coAuthorOf(target.Origin)
		card.Mine = card.CoAuthored && (card.OwnWork || (actor != "" && writer == actor))
		if sr, ok := selfReviews[store.TargetRef{BlockID: r.BlockID, Locale: r.Locale}]; ok && sr.Text == model.RunsText(target.Runs) {
			card.SelfReview = &deckSelfReview{By: s.memberAuthor(ctx, sr.By, names).Name, At: sr.At}
		}
		card.Notes = s.deckNotes(ctx, b, r.ItemName, targetLoc, r.Facts, gate, proj, tb)
		if pr := freshPreReview(preReviews, sb, targetLoc); pr != nil {
			card.PreReview = preReviewViewOf(pr)
			if len(pr.Reasons) > 0 && card.Group != reviewdeck.DeckFast {
				card.Notes = append(card.Notes, deckNote{Kind: "pre_review", Text: pr.Reasons[0]})
			}
		}
		cards = append(cards, card)
	}
	return cards, nil
}

// deckCopies sets each card's copies, the other translations waiting with
// the same source and translation in every collection the deck reads.
func (s *Server) deckCopies(ctx context.Context, decks store.ReviewDeckStore, proj *store.Project, q store.ReviewDeckQuery, cards []deckCard) error {
	if len(cards) == 0 {
		return nil
	}
	ids := make([]string, 0, len(cards))
	for _, c := range cards {
		ids = append(ids, c.BlockID)
	}
	all := q
	all.CollectionID, all.ContentKeys = nil, nil
	copies, err := decks.ReviewDeckCopies(ctx, all, ids, deckCopyLimit)
	if err != nil || len(copies) == 0 {
		return err
	}
	var copyIDs []string
	for _, refs := range copies {
		for _, r := range refs {
			copyIDs = append(copyIDs, r.BlockID)
		}
	}
	byID, err := s.deckBlocks(ctx, proj.ID, q.Stream, copyIDs)
	if err != nil {
		return err
	}
	places := s.placesOf(ctx, proj.ID, q.Stream, byID)
	targetLoc := model.LocaleID(q.Locale)
	for i := range cards {
		for _, r := range copies[cards[i].BlockID] {
			sb := byID[r.BlockID]
			if sb == nil {
				continue
			}
			cards[i].Copies = append(cards[i].Copies, deckCopy{
				BlockID:        r.BlockID,
				ItemName:       r.ItemName,
				Place:          places[r.BlockID],
				CollectionID:   r.CollectionID,
				SourceRevision: check.SourceRevision(sb.Block, proj.DefaultSourceLanguage),
				TargetRevision: store.TargetRevision(sb, targetLoc),
			})
		}
	}
	return nil
}

func nonNilRuns(runs []model.Run) []model.Run {
	if runs == nil {
		return []model.Run{}
	}
	return runs
}

// deckNotes are the lines a page card carries: the check findings, the
// terminology and voice verdicts its facts hold, and a rule of the terms or the
// voice that the translation breaks and that only reports. The terms its source
// uses follow, with the renderings the terms store holds for the language.
func (s *Server) deckNotes(ctx context.Context, b *model.Block, item string, loc model.LocaleID, facts store.ReviewDeckFacts, gate *termGate, proj *store.Project, tb terms.Terminology) []deckNote {
	notes := []deckNote{}
	if facts.Findings > 0 {
		if issues, err := runChecksOnBlock(ctx, b, pointChecks{TargetLocale: loc}); err == nil {
			for _, issue := range issues {
				if len(notes) == deckNoteLimit {
					break
				}
				notes = append(notes, deckNote{Kind: "check", Text: issue.Message})
			}
		}
	}
	if facts.TermCompliance == store.TermComplianceViolation {
		notes = append(notes, deckNote{Kind: "term", Text: "uses a term the terms store rejects, or misses one it requires"})
	} else if facts.Findings > 0 {
		if _, rule := gate.termVerdict(ctx, b, item, loc); rule.Count > 0 && !rule.Fails {
			kind := "voice"
			if strings.HasPrefix(rule.Rule, "terms.") {
				kind = "term"
			}
			notes = append(notes, deckNote{Kind: kind, Text: rule.Message})
		}
	}
	if facts.VoiceScore != nil && facts.VoiceBar != nil && *facts.VoiceScore < *facts.VoiceBar {
		notes = append(notes, deckNote{Kind: "voice", Text: fmt.Sprintf("voice score %d, under the bar of %d", *facts.VoiceScore, *facts.VoiceBar)})
	}
	if tb == nil {
		return notes
	}
	matches, err := terms.LookupApplying(ctx, tb, coreprofile.SearchTextOf(b.SourceRuns()).Text, terms.LookupOptions{
		SourceLocale: proj.DefaultSourceLanguage, TargetLocale: loc, ProjectID: proj.ID,
	})
	if err != nil {
		return notes
	}
	for _, m := range matches {
		var renderings []string
		for _, t := range terms.Renderings(m.Concept, proj.DefaultSourceLanguage, loc) {
			renderings = append(renderings, fmt.Sprintf("%q", t.Text))
		}
		text := fmt.Sprintf("term %q", m.Term.Text)
		if len(renderings) > 0 {
			text += ": " + strings.Join(renderings, ", ")
		}
		notes = append(notes, deckNote{Kind: "term", Text: text})
	}
	return notes
}

// deckTerms is the terms that apply in the project when there are any, else
// nil.
func (s *Server) deckTerms(ctx context.Context, ws, projectID string) terms.Terminology {
	if s.wsStores == nil || ws == "" {
		return nil
	}
	tb, err := s.wsStores.getProjectTerms(ctx, ws, projectID)
	if err != nil || tb == nil {
		return nil
	}
	if n, err := tb.Count(ctx); err != nil || n == 0 {
		return nil
	}
	return tb
}

// deckSelfReview is who self-reviewed a translation, and when.
type deckSelfReview struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

// coAuthorOf reports whether an agent or an AI model wrote a translation, as
// its origin records it, and names it when the origin does. A translation a
// person, a content memory or a machine translation engine wrote has none.
func coAuthorOf(o model.Origin) (string, bool) {
	if o.Kind != model.OriginAgent && o.Kind != model.OriginAI {
		return "", false
	}
	if o.Engine != "" {
		return o.Engine, true
	}
	return o.Tool, true
}

// deckCoAuthoredSplits holds the deck's split counts with q's filters under
// each co-authorship value ("" for none).
type deckCoAuthoredSplits map[string]deckSplit

// deckCoAuthoredCounts counts the deck under each co-authorship value, with
// q's other filters, the values at once. Mine is left out without a caller,
// and the values in skip are left out for the caller to fill in.
func deckCoAuthoredCounts(ctx context.Context, decks store.ReviewDeckStore, q store.ReviewDeckQuery, pi projectInvolvement, caller string, skip ...string) (deckCoAuthoredSplits, error) {
	values := []string{"", store.CoAuthoredAgent, store.CoAuthoredMine}
	splits := make([]deckSplit, len(values))
	g, gctx := errgroup.WithContext(ctx)
	for i, v := range values {
		if (v == store.CoAuthoredMine && caller == "") || slices.Contains(skip, v) {
			continue
		}
		vq := q
		vq.CoAuthored, vq.DirectedBy = v, caller
		g.Go(func() error {
			var err error
			splits[i], err = countDeckSplit(gctx, decks, vq, pi)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	out := deckCoAuthoredSplits{}
	for i, v := range values {
		if (v == store.CoAuthoredMine && caller == "") || slices.Contains(skip, v) {
			continue
		}
		out[v] = splits[i]
	}
	return out, nil
}

// waiting is the deck's waiting count under one co-authorship value.
func (s deckCoAuthoredSplits) waiting(held bool, value string) int {
	split, ok := s[value]
	if !ok {
		return 0
	}
	return split.waiting(held).Waiting
}

// person is the waiting translations no agent or AI model co-authored.
func (s deckCoAuthoredSplits) person(held bool) int {
	return s.waiting(held, "") - s.waiting(held, store.CoAuthoredAgent)
}
