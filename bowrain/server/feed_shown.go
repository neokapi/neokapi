package server

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/labstack/echo/v5"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// An entry of the workspace feed shows what it tells of: the texts somebody
// worked on, as sentences, and the rules a change set changes. Both are read for
// a page at once.

// feedTexts is how many texts an entry about somebody's review or editing
// shows.
const feedTexts = 2

// feedTextLead is how long before the hour of an entry its first change can have
// been written: the change is stored before the event that files it.
const feedTextLead = 5 * time.Second

// withTextCounts adds how many texts each entry about review or editing is about.
// rows are the rows of the entries.
func (s *Server) withTextCounts(ctx context.Context, entries []FeedEntry, rows []bstore.Activity) error {
	var ids []string
	for i := range rows {
		if rows[i].Kind == bstore.FeedKindReviewSummary {
			ids = append(ids, rows[i].ID)
		}
	}
	counts, err := s.ActivityStore.RollupTextCounts(ctx, ids)
	if err != nil {
		return err
	}
	for i := range entries {
		entries[i].TextCount = counts[entries[i].ID]
	}
	return nil
}

// withFeedTexts adds the last texts of each entry about review or editing, as the
// work the entry tells of left them. rows are the rows of the entries. It takes
// two reads for a page of any size.
func (s *Server) withFeedTexts(ctx context.Context, entries []FeedEntry, rows []bstore.Activity) error {
	at := map[string]int{}
	for i := range rows {
		if rows[i].Kind == bstore.FeedKindReviewSummary {
			at[rows[i].ID] = i
		}
	}
	reader, ok := platstore.TouchedBlocks(s.ContentStore)
	if !ok || len(at) == 0 {
		return nil
	}
	filed, err := s.ActivityStore.RollupTexts(ctx, slices.Collect(maps.Keys(at)), feedTexts)
	if err != nil {
		return err
	}
	var refs []platstore.WorkedTextRef
	var of []int
	for i := range rows {
		a := &rows[i]
		for _, t := range filed[a.ID] {
			refs = append(refs, platstore.WorkedTextRef{
				ProjectID: a.ProjectID, Stream: a.Stream, BlockID: t.BlockID, Locale: t.Locale, Author: a.ActorID,
				Agent: a.ActorKind == bstore.ActorKindAgent,
				Since: a.CreatedAt.Truncate(time.Hour).Add(-feedTextLead), Until: t.At,
			})
			of = append(of, i)
		}
	}
	texts, err := reader.WorkedTexts(ctx, refs)
	if err != nil {
		return err
	}
	for _, t := range texts {
		i, ref := of[t.Ref], refs[t.Ref]
		edition, err := model.ParseEditionKey(ref.Locale)
		if err != nil {
			continue
		}
		entries[i].Texts = append(entries[i].Texts, FeedText{
			Place:  passage.At(t.ItemName, ref.BlockID, edition),
			Locale: rows[i].EntityID,
			Source: nonNilRuns(t.Source), Text: t.Text, Was: t.Was,
		})
	}
	return nil
}

// feedPushTexts is how many texts an entry about a push shows.
const feedPushTexts = 3

// withPushedTexts adds the first texts of each entry about a push, the ones it
// changed before the ones it added. sources is the source language of each project.
// It takes one read for a page of any size.
func (s *Server) withPushedTexts(ctx context.Context, entries []FeedEntry, rows []bstore.Activity, sources map[string]string) error {
	reader, ok := platstore.TouchedBlocks(s.ContentStore)
	if !ok {
		return nil
	}
	var pushes []platstore.PushRef
	var of []int
	for i := range rows {
		if a := &rows[i]; a.Kind == bstore.FeedKindPush && a.Data["correlation_id"] != "" {
			pushes, of = append(pushes, platstore.PushRef{ProjectID: a.ProjectID, Stream: a.Stream, CorrelationID: a.Data["correlation_id"]}), append(of, i)
		}
	}
	texts, err := reader.PushedTexts(ctx, pushes, feedPushTexts, nil)
	if err != nil {
		return err
	}
	for _, t := range texts {
		i := of[t.Ref]
		if shown, ok := pushedText(t, sources[rows[i].ProjectID]); ok {
			entries[i].Texts = append(entries[i].Texts, shown)
		}
	}
	return nil
}

// pushedText is a text of a push with its address. source is the source language.
// It answers false for a translation whose variant names no edition.
func pushedText(t platstore.WorkedText, source string) (FeedText, bool) {
	edition, err := model.ParseEditionKey(t.Locale)
	return FeedText{
		Place: passage.At(t.ItemName, t.Unit, edition), Locale: cmp.Or(t.Locale, source),
		Source: nonNilRuns(t.Source), Text: t.Text, Was: t.Was,
	}, err == nil
}

// feedChangeParts is how many operations of a change set an entry shows, and how
// many rules of the ones a push brought.
const feedChangeParts = 3

// withFeedChanges adds to each entry about a change set what that changes, for
// the change sets the caller may read. Several entries can be about one.
func (s *Server) withFeedChanges(c *echo.Context, view inView, entries []FeedEntry) error {
	about := map[string][]int{}
	for i := range entries {
		if e := &entries[i]; e.Kind == string(bstore.FeedKindChangeSet) && e.Link.ID != "" {
			about[e.Link.ID] = append(about[e.Link.ID], i)
		}
	}
	if len(about) == 0 || s.KnowledgeStore == nil || s.wsStores == nil {
		return nil
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	ids := slices.Sorted(maps.Keys(about))
	readable := func(string) bool { return true }
	if !view.all {
		sets := make([]*knowledge.ChangeSet, 0, len(ids))
		for _, id := range ids {
			cs, err := s.KnowledgeStore.GetChangeSet(ctx, wsID, id)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			sets = append(sets, cs)
		}
		var err error
		if readable, err = s.changeSetsIn(ctx, view, wsID, c.Param("ws"), sets); err != nil {
			return err
		}
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return !readable(id) })
	ops, err := s.KnowledgeStore.OpsOf(ctx, wsID, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if len(ops[id]) == 0 {
			continue
		}
		change := &FeedChange{More: len(ops[id]) > feedChangeParts}
		var shown []*knowledge.ChangeSetOp
		for _, op := range ops[id][:min(len(ops[id]), feedChangeParts)] {
			first, more := firstOfRelease(*op)
			change.Ops = append(change.Ops, FeedChangeOp{Op: first.Op, Payload: first.Payload})
			change.More = change.More || more
			shown = append(shown, &first)
		}
		if change.ConceptNames, err = s.changeConceptNames(ctx, c.Param("ws"), shown, view.has); err != nil {
			return err
		}
		for _, i := range about[id] {
			entries[i].Change = change
		}
	}
	return nil
}

// firstOfRelease is op with the first few of the rules a release of waiting
// changes holds, and whether it holds more. Any other operation is itself.
func firstOfRelease(op knowledge.ChangeSetOp) (knowledge.ChangeSetOp, bool) {
	if op.Op != knowledge.OpLogRelease {
		return op, false
	}
	var p knowledge.LogReleasePayload
	if json.Unmarshal(op.Payload, &p) != nil || len(p.Changes) <= feedChangeParts {
		return op, false
	}
	p.Changes, p.Ops = p.Changes[:feedChangeParts], []string{}
	raw, err := json.Marshal(p)
	if err != nil {
		return op, false
	}
	op.Payload = raw
	return op, true
}
