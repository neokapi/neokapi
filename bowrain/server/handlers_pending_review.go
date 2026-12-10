package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// pendingReviewEntry is one queue entry: the (block, locale) pair awaiting a
// decision, carried with its full block payload so the session renders
// without a follow-up fetch per item.
type pendingReviewEntry struct {
	BlockID  string             `json:"block_id"`
	ItemName string             `json:"item_name"`
	Locale   string             `json:"locale"`
	Block    *BlockInfoResponse `json:"block,omitempty"`
	// CollectionID is the collection of the entry's item, "" for an item in no
	// collection. It comes from the same join the collection filter tests, so a
	// queue narrowed to a collection and a queue grouped by collection cannot
	// disagree about where a row belongs.
	CollectionID string `json:"collection_id"`
	// TermCompliance is this target's terminology verdict: "not_governed" where
	// no terms and no voice profile rule govern the locale, empty where they do
	// and the target has nothing to check. It is one of the two bars beyond the
	// rule-based checks that approve-passing applies, and approve-passing takes
	// neither a failure nor a missing result where a bar governs, so a queue
	// that bucketed on checks alone called blocks passing that the server
	// refuses.
	TermCompliance store.TermCompliance `json:"term_compliance,omitempty"`
	// VoiceBar is the voice bar this block is held to, present wherever a voice
	// profile governs the locale: the bar of the profile that produced the
	// block's score, or of the governing profile for a block nothing has scored.
	// VoiceScore is the latest persisted score, present only for a scored block.
	// A bar with no score is a governed block with no result, which
	// approve-passing does not take; neither field means no voice profile
	// governs the locale, and no voice bar applies.
	VoiceScore *int `json:"voice_score,omitempty"`
	VoiceBar   *int `json:"voice_bar,omitempty"`
	// PreReview is the pre-review an agent recorded on this translation, while
	// the translation stands at the revision it judged.
	PreReview *preReviewView `json:"pre_review,omitempty"`
	// Author is who wrote the translation, as a review deck card names it.
	Author contextDeckAuthor `json:"author"`
}

type pendingReviewResponse struct {
	Entries []pendingReviewEntry `json:"entries"`
	Total   int                  `json:"total"`
	// CoAuthoredCounts counts the queue under each co-authorship filter, over the
	// request's other filters. Only the first page (offset 0) carries it.
	CoAuthoredCounts *deckCoAuthoredCounts `json:"coauthored_counts,omitempty"`
	Limit            int                   `json:"limit"`
	Offset           int                   `json:"offset"`
	// Pinned is the block set a `pinned` request narrows the queue to.
	Pinned *pinnedReviewScope `json:"pinned,omitempty"`
}

// HandleListPendingReview pages the translation review queue. One indexed
// query answers what the review session once assembled client-side with a
// blocks fetch per item, minutes of "gathering" at dogfood scale, and only
// ever the first dashboard page of it.
//
// The optional `collection` query parameter narrows the queue to one
// collection's items, server-side. PRESENCE of the key is the filter, not its
// value: `?collection=` selects the items in no collection, the ungrouped
// bucket the dashboard rollups name, which is a scope of its own and not the
// absence of one. The filter runs on the server, so a collection larger than a
// page shows every entry its card counts.
//
// The optional `coauthored` parameter narrows the queue by co-authorship, as
// it narrows the review deck and the context deck: `agent` or `mine`
// (store.CoAuthoredFilter). CoAuthoredCounts counts the queue under each.
func (s *Server) HandleListPendingReview(c *echo.Context) error {
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	ctx := c.Request().Context()

	var locales []string
	if raw := strings.TrimSpace(c.QueryParam("locales")); raw != "" {
		for l := range strings.SplitSeq(raw, ",") {
			if l = strings.TrimSpace(l); l != "" {
				locales = append(locales, l)
			}
		}
	}
	limit, offset := pageParams(c, 200, 500)

	var collectionID *string
	if c.QueryParams().Has("collection") {
		scope := strings.TrimSpace(c.QueryParam("collection"))
		collectionID = &scope
	}

	// pinned narrows the queue to a pinned collection's blocks, as it
	// narrows the review deck (pinnedScopeOf).
	pin, handled, err := s.pinnedScopeOf(c)
	if handled || err != nil {
		return err
	}
	var contentKeys []string
	if pin != nil {
		contentKeys = pin.contentKeys()
	}

	author, ok := coAuthoredParam(c)
	if !ok {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: fmt.Sprintf("coauthored %q is neither agent nor mine", c.QueryParam("coauthored"))})
	}
	viewer, _ := c.Get("user_id").(string)

	exclude, err := sourceOnlyCollections(ctx, s.ContentStore, pid, streamParam(c))
	if err != nil {
		return serverErr(c, err)
	}
	pq := store.PendingReviewQuery{
		ProjectID:          pid,
		Stream:             streamParam(c),
		Locales:            locales,
		CollectionID:       collectionID,
		ExcludeCollections: exclude,
		ContentKeys:        contentKeys,
		Viewer:             viewer,
	}
	// The counts under each co-authorship filter, the other filters applied: a
	// count query each, with a one-row page, on the first page only, which
	// is where a client reads them.
	var coAuthoredCounts *deckCoAuthoredCounts
	if offset == 0 {
		if coAuthoredCounts, err = s.pendingCoAuthoredCounts(ctx, pq); err != nil {
			return serverErr(c, err)
		}
	}
	pq.CoAuthored, pq.Limit, pq.Offset = author, limit, offset
	refs, total, err := s.ContentStore.ListPendingReview(ctx, pq)
	if err != nil {
		return serverErr(c, err)
	}

	// Hydrate the page's distinct blocks in one fetch.
	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: err.Error()})
	}
	targetLocales := make([]string, len(proj.TargetLanguages))
	for i, l := range proj.TargetLanguages {
		targetLocales[i] = string(l)
	}
	ids := make([]string, 0, len(refs))
	seen := map[string]bool{}
	for _, r := range refs {
		if !seen[r.BlockID] {
			seen[r.BlockID] = true
			ids = append(ids, r.BlockID)
		}
	}
	byID := map[string]*BlockInfoResponse{}
	blockByID := map[string]*model.Block{}
	storedByID := map[string]*venue.StoredBlock{}
	var preReviews []store.PreReview
	if len(ids) > 0 {
		stored, err := s.ContentStore.GetBlocks(ctx, store.BlockQuery{
			ProjectID: pid,
			Stream:    streamParam(c),
			IDs:       ids,
		})
		if err != nil {
			return serverErr(c, err)
		}
		for _, sb := range stored {
			bi := storedBlockToInfoResponse(sb, targetLocales)
			byID[bi.ID] = &bi
			if sb.Block != nil {
				blockByID[sb.Block.ID] = sb.Block
				storedByID[sb.Block.ID] = sb
			}
		}
		// The queue is read whole without the advice an agent left on it, so
		// a failed read leaves the page without it.
		if preReviews, err = s.ContentStore.PreReviews(ctx, pid, streamParam(c), ids); err != nil {
			slog.WarnContext(ctx, "pending review: read pre-reviews failed", "project", pid, "error", err)
			preReviews = nil
		}
	}

	// The two bars beyond the rule-based checks that approve-passing applies are
	// resolved ONCE for the page. One is the terminology gate: one terms snapshot
	// and a voice profile per locale, then offline per block. The other is the
	// project's persisted voice scores: one read, latest per block and locale,
	// each paired with the bar of the profile that produced it. Both are the
	// helpers shipstate.go uses, so the queue's verdict is the predicate the bulk
	// pass applies.
	wsID, _ := c.Get("workspace_id").(string)
	gate := s.resolveTermGate(ctx, proj, streamParam(c), wsID)
	var wrote map[store.TargetRef]string
	if authors, ok := s.ContentStore.(store.TargetAuthorStore); ok && len(ids) > 0 {
		if wrote, err = authors.LastTargetAuthors(ctx, pid, streamParam(c), ids, uniqueLocales(refs)); err != nil {
			slog.WarnContext(ctx, "pending review: read target authors failed", "project", pid, "error", err)
		}
	}
	names := map[string]string{}
	scores := latestVoiceScores(ctx, s.projectVoice(ctx, pid), pid, streamParam(c))

	entries := make([]pendingReviewEntry, 0, len(refs))
	for _, r := range refs {
		entry := pendingReviewEntry{
			BlockID:      r.BlockID,
			ItemName:     r.ItemName,
			Locale:       r.Locale,
			Block:        byID[r.BlockID],
			CollectionID: r.CollectionID,
		}
		loc := model.LocaleID(r.Locale)
		entry.PreReview = preReviewViewOf(freshPreReview(preReviews, storedByID[r.BlockID], loc))
		if block := blockByID[r.BlockID]; block != nil {
			target, _ := block.TargetEdition(loc)
			entry.Author = s.translationAuthor(ctx, target.Origin, wrote[store.TargetRef{BlockID: r.BlockID, Locale: r.Locale}], names)
			// Not governed, not checked and compliant are different answers, and a
			// queue reporting compliance for either of the first two would claim
			// evidence nobody gathered.
			entry.TermCompliance = gate.compliance(ctx, block, loc)
			scored := scores[string(locale.Normalize(loc))]
			switch gate.voiceCompliance(ctx, block.ID, loc, scored) {
			case store.VoiceCompliancePassing, store.VoiceComplianceBelowBar:
				vs := scored[block.ID]
				score, bar := vs.score, vs.bar
				entry.VoiceScore, entry.VoiceBar = &score, &bar
			case store.VoiceComplianceUnchecked:
				bar := gate.profileFor(ctx, loc).ComplianceBar()
				entry.VoiceBar = &bar
			}
		}
		entries = append(entries, entry)
	}
	return c.JSON(http.StatusOK, pendingReviewResponse{Entries: entries, Total: total, CoAuthoredCounts: coAuthoredCounts, Limit: limit, Offset: offset, Pinned: pin})
}

// pendingCoAuthoredCounts counts the queue q selects under each co-authorship filter: a
// count query each, with a one-row page. Mine stays zero without a viewer.
func (s *Server) pendingCoAuthoredCounts(ctx context.Context, q store.PendingReviewQuery) (*deckCoAuthoredCounts, error) {
	var out deckCoAuthoredCounts
	q.Limit = 1
	for author, into := range map[store.CoAuthoredFilter]*int{
		store.CoAuthoredAny: &out.All, store.CoAuthoredAgent: &out.Agent, store.CoAuthoredMine: &out.Mine,
	} {
		if author == store.CoAuthoredMine && q.Viewer == "" {
			continue
		}
		q.CoAuthored = author
		_, n, err := s.ContentStore.ListPendingReview(ctx, q)
		if err != nil {
			return nil, err
		}
		*into = n
	}
	return &out, nil
}

// uniqueLocales lists the languages of refs, each once.
func uniqueLocales(refs []store.PendingReviewRef) []string {
	var out []string
	for _, r := range refs {
		if !slices.Contains(out, r.Locale) {
			out = append(out, r.Locale)
		}
	}
	return out
}
