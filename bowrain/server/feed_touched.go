package server

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
)

// The bounds of a touched list. A push's blocks are paged in the database; a
// review roll-up lists at most feedDecisionLimit decisions; a context change
// searches each of its sampled terms for at most touchedTermHits blocks.
const (
	touchedDefaultLimit = 50
	touchedMaxLimit     = 100
	touchedTermHits     = 200
	// touchedTextRunes caps each text a touched block carries: its source and
	// each translation. A longer text is cut and ends in an ellipsis.
	touchedTextRunes = 120
)

// FeedTouchedResponse is a page of the nodes one feed entry affected, as
// navigation names them (core/contextnav.Item): blocks by content key,
// collections and terms. Total counts them all; Floor says the count is a
// lower bound, because a search stopped at its cap.
//
// A block item carries its source text (Item.Text) and its translations by
// language (Targets), each cut at TextCap characters, read for the whole page
// in one query.
type FeedTouchedResponse struct {
	Entry   string        `json:"entry"`
	Kind    string        `json:"kind"`
	Total   int           `json:"total"`
	Floor   bool          `json:"floor,omitempty"`
	Offset  int           `json:"offset,omitempty"`
	TextCap int           `json:"text_cap"`
	Items   []touchedItem `json:"items"`
	Notes   []string      `json:"notes"`
}

// touchedItem is a navigation item with a block's translations.
type touchedItem struct {
	contextnav.Item
	// Targets is a block's translation in each language it holds.
	Targets map[string]string `json:"targets,omitempty"`
	// Change is the text the push changed in the block, as the push left it, with
	// what it said before. A block the push added has none.
	Change *FeedText `json:"change,omitempty"`
}

// HandleFeedTouched lists what a feed entry affected:
// GET /:ws/:id/feed/:entry/touched, paged with limit and offset.
//
//   - A push lists the blocks it wrote, read from the change log and block
//     history rows its correlation id names.
//   - A review roll-up lists the blocks its decisions were made on.
//   - A context change lists, for a term rule, the collections the rule
//     re-governs (impact's resolution) and the blocks whose source holds the
//     term; for a voice profile, the collections whose point binds it.
//
// Every read is bounded, and the route writes nothing.
func (s *Server) HandleFeedTouched(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	ctx := c.Request().Context()
	if s.ActivityStore == nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "this server keeps no feed"})
	}
	proj, err := s.requestProject(c)
	if err != nil {
		return err
	}
	entry, err := s.ActivityStore.Get(ctx, c.Param("entry"))
	if err != nil {
		return serverErr(c, err)
	}
	if entry == nil || entry.ProjectID != proj.ID || entry.Kind == "" {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "no feed entry with that id in this project"})
	}
	limit, offset := pageParams(c, touchedDefaultLimit, touchedMaxLimit)
	stream := entry.Stream
	if stream == "" {
		stream = streamParamWithProject(c, proj)
	}
	resp := FeedTouchedResponse{Entry: entry.ID, Kind: string(entry.Kind), Offset: offset, TextCap: touchedTextRunes, Items: []touchedItem{}, Notes: []string{}}
	reader, ok := platstore.TouchedBlocks(s.ContentStore)
	if !ok {
		resp.Notes = append(resp.Notes, "This server cannot list the blocks a feed entry touched.")
		return c.JSON(http.StatusOK, resp)
	}

	switch entry.Kind {
	case bstore.FeedKindPush:
		correlation := entry.Data["correlation_id"]
		if correlation == "" {
			resp.Notes = append(resp.Notes, "The push records no correlation id, so the blocks it wrote cannot be named.")
			break
		}
		rows, total, err := reader.BlocksWrittenUnder(ctx, proj.ID, stream, correlation, limit, offset)
		if err != nil {
			return serverErr(c, err)
		}
		resp.Total = total
		resp.Items = asTouched(touchedItems(rows))
		push := platstore.PushRef{ProjectID: proj.ID, Stream: stream, CorrelationID: correlation}
		if err := withPushedChanges(ctx, reader, push, string(proj.DefaultSourceLanguage), rows, resp.Items); err != nil {
			return serverErr(c, err)
		}
	case bstore.FeedKindReviewSummary:
		items, err := s.reviewTouched(ctx, entry, proj.ID, stream, reader)
		if err != nil {
			return serverErr(c, err)
		}
		resp.Total, resp.Items = len(items), asTouched(pageOf(items, offset, limit))
	case bstore.FeedKindContextChange:
		items, floor, notes, err := s.contextTouched(c, platev.ParseContextChange(entry.Data))
		if err != nil {
			return navError(c, err)
		}
		resp.Total, resp.Floor, resp.Items = len(items), floor, asTouched(pageOf(items, offset, limit))
		resp.Notes = append(resp.Notes, notes...)
	default:
		resp.Notes = append(resp.Notes, "A "+string(entry.Kind)+" entry has no blocks, terms or collections of its own.")
	}
	if err := withTouchedTexts(ctx, reader, proj.ID, stream, resp.Items); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}

func asTouched(items []contextnav.Item) []touchedItem {
	out := make([]touchedItem, len(items))
	for i, it := range items {
		out[i] = touchedItem{Item: it}
	}
	return out
}

// withPushedChanges adds what the push changed in each of its blocks, items[i]
// being rows[i], in one query for the page.
func withPushedChanges(ctx context.Context, reader platstore.TouchedBlockReader, push platstore.PushRef, source string, rows []platstore.TouchedBlock, items []touchedItem) error {
	if len(rows) == 0 {
		return nil
	}
	ids, at := make([]string, len(rows)), make(map[platstore.TouchedBlockRef]int, len(rows))
	for i, r := range rows {
		ids[i], at[r.Ref()] = r.BlockID, i
	}
	texts, err := reader.PushedTexts(ctx, []platstore.PushRef{push}, len(ids), ids)
	if err != nil {
		return err
	}
	for _, t := range texts {
		i, ok := at[platstore.TouchedBlockRef{ItemName: t.ItemName, Unit: t.Unit}]
		if shown, named := pushedText(t, source); ok && named && t.Was != nil {
			items[i].Change = &shown
		}
	}
	return nil
}

// withTouchedTexts fills in each block item's source text and translations,
// for the page alone and in one query. A block is placed by its file and its
// unit, which every block item names (Document, Ref.Label).
func withTouchedTexts(ctx context.Context, reader platstore.TouchedBlockReader, projectID, stream string, items []touchedItem) error {
	var refs []platstore.TouchedBlockRef
	for _, it := range items {
		if it.Ref.Kind == contextnav.KindBlock && it.Document != "" && it.Ref.Label != "" {
			refs = append(refs, platstore.TouchedBlockRef{ItemName: it.Document, Unit: it.Ref.Label})
		}
	}
	if len(refs) == 0 {
		return nil
	}
	texts, err := reader.TouchedBlockTexts(ctx, projectID, stream, refs)
	if err != nil {
		return err
	}
	for i := range items {
		it := &items[i]
		if it.Ref.Kind != contextnav.KindBlock {
			continue
		}
		text, ok := texts[platstore.TouchedBlockRef{ItemName: it.Document, Unit: it.Ref.Label}]
		if !ok {
			continue
		}
		if src := touchedSnippet(model.RunsDisplayText(text.Source)); src != "" {
			it.Text = src
		}
		for loc, runs := range text.Targets {
			if t := touchedSnippet(model.RunsDisplayText(runs)); t != "" {
				if it.Targets == nil {
					it.Targets = map[string]string{}
				}
				it.Targets[loc] = t
			}
		}
	}
	return nil
}

// reviewTouched is the blocks a review roll-up's decisions were made on, one
// per block, in reading order.
func (s *Server) reviewTouched(ctx context.Context, entry *bstore.Activity, projectID, stream string, reader platstore.TouchedBlockReader) ([]contextnav.Item, error) {
	if s.AuditLogger == nil {
		return []contextnav.Item{}, nil
	}
	rows, err := s.AuditLogger.RollupEntries(ctx, entry.ID, feedDecisionLimit)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, r := range rows {
		if r.EventType == string(platev.EventReviewDecided) && r.ResourceType == "block" && !slices.Contains(ids, r.ResourceID) {
			ids = append(ids, r.ResourceID)
		}
	}
	blocks, err := reader.TouchedBlocksByID(ctx, projectID, stream, ids)
	if err != nil {
		return nil, err
	}
	return touchedItems(blocks), nil
}

// contextTouched resolves what a context change affects. A term rule's reach
// is impact's: the collections whose governing fingerprint the rule moves,
// over the navigation sources impact asks. Its blocks are the ones whose
// source holds the term, found by the block store's text search.
func (s *Server) contextTouched(c *echo.Context, change platev.ContextChange) ([]contextnav.Item, bool, []string, error) {
	ctx := c.Request().Context()
	items := []contextnav.Item{}
	notes := []string{}
	floor := false
	switch change.ItemKind {
	case platev.ContextItemTermRule, platev.ContextItemTerm:
	case platev.ContextItemVoiceProfile, platev.ContextItemVoiceRule:
		src, err := s.navSources(c)
		if err != nil {
			return nil, false, nil, err
		}
		voice := cmp.Or(change.Profile, change.ItemID)
		for _, p := range src.Placements {
			if voice != "" && p.Voice == voice {
				items = append(items, contextnav.Item{Ref: contextnav.Ref{Kind: contextnav.KindCollection, ID: p.Collection}, Point: p.Point()})
			}
		}
		if voice != "" {
			items = append([]contextnav.Item{{Ref: contextnav.Ref{Kind: contextnav.KindVoice, ID: voice}}}, items...)
		}
		return items, false, notes, nil
	default:
		if len(change.Samples) == 0 {
			notes = append(notes, "This context change has no term, rule or voice profile to follow.")
			return items, false, notes, nil
		}
	}

	src, err := s.impactSources(c)
	if err != nil {
		return nil, false, nil, err
	}
	seenCollection := map[string]bool{}
	seenBlock := map[string]bool{}
	var blocks []contextnav.Item
	for _, sample := range change.Samples {
		term := strings.TrimSpace(sample.Term)
		if term == "" {
			continue
		}
		if sample.Replacement != "" {
			ans, err := contextnav.Impact(ctx, src, contextnav.Change{Kind: contextnav.ChangeTermRule, Term: term, Replacement: sample.Replacement})
			if err != nil {
				return nil, false, nil, err
			}
			if !ans.Evaluated {
				notes = append(notes, ans.Unsupported)
			}
			for _, sc := range ans.Scopes {
				if sc.Changed && !seenCollection[sc.Collection] {
					seenCollection[sc.Collection] = true
					items = append(items, contextnav.Item{
						Ref:   contextnav.Ref{Kind: contextnav.KindCollection, ID: sc.Collection},
						Point: sc.After.Point, Weight: sc.Translatable,
					})
				}
			}
		}
		hits, err := blockstore.SearchText(ctx, src.Blocks, term, blockstore.TextSearchOptions{
			Locales: []string{blockstore.SourceLocale}, Limit: touchedTermHits,
		})
		if err != nil {
			return nil, false, nil, err
		}
		if len(hits) >= touchedTermHits {
			floor = true
		}
		needle := strings.ToLower(term)
		for _, h := range hits {
			// The search narrows and may overreach; the text decides.
			if h.Block == nil || seenBlock[h.Hash] || !strings.Contains(strings.ToLower(h.Text), needle) {
				continue
			}
			seenBlock[h.Hash] = true
			blocks = append(blocks, contextnav.Item{
				Ref:        contextnav.Ref{Kind: contextnav.KindBlock, ID: h.Hash, Label: h.Block.ID},
				Text:       touchedSnippet(h.Text),
				Document:   h.Block.Properties.File,
				Collection: h.Collection,
			})
		}
	}
	if floor {
		notes = append(notes, "A term matched more blocks than one search reads; the count is a lower bound.")
	}
	return append(items, blocks...), floor, notes, nil
}

// touchedItems names stored blocks as navigation does.
func touchedItems(rows []platstore.TouchedBlock) []contextnav.Item {
	out := make([]contextnav.Item, 0, len(rows))
	for _, r := range rows {
		out = append(out, contextnav.Item{
			Ref:        contextnav.Ref{Kind: contextnav.KindBlock, ID: r.ContentHash, Label: r.Ref().Unit},
			Document:   r.ItemName,
			Collection: r.Collection,
		})
	}
	return out
}

func pageOf[T any](all []T, offset, limit int) []T {
	if offset >= len(all) {
		return []T{}
	}
	return slices.Clone(all[offset:min(offset+limit, len(all))])
}

// touchedSnippet shortens a matched text for a list.
func touchedSnippet(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > touchedTextRunes {
		return strings.TrimSpace(string(r[:touchedTextRunes-1])) + "…"
	}
	return s
}
