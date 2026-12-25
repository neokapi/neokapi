package server

import (
	"cmp"
	"context"
	"net/http"
	"slices"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// An entry about a decision on the terms or the voice says what it led to: how
// many translations were checked for it, how many of those were drafted again and
// how many wait for the reader's review. Each number has a list of its texts.

// FeedLedToResponse is a page of the texts behind a number of an entry (FeedEntry.
// LedTo). Total counts them all. The ones checked are listed up to a bound, and a
// page past it is empty.
type FeedLedToResponse struct {
	// LedTo is the entry's numbers now, which the list's own number is one of.
	LedTo bstore.LedTo  `json:"led_to"`
	Total int           `json:"total"`
	Items []FeedLedText `json:"items"`
}

// FeedLedText is a translation behind a number, with where it stands.
type FeedLedText struct {
	Project FeedProject `json:"project"`
	Stream  string      `json:"stream"`
	FeedText
}

// decisionOfEntry is the id of the decision an activity row records, or "" for a
// row that records none (bstore.Decision.ID).
func decisionOfEntry(a *bstore.Activity) string {
	switch a.Kind {
	case bstore.FeedKindContextChange:
		return cmp.Or(a.Data["changeset_id"], a.EventID)
	case bstore.FeedKindChangeSet:
		if a.Data["state"] == "merged" {
			return a.EntityID
		}
	}
	return ""
}

// ledToScope is the main stream of each project the caller may view, or of the
// one the request names, with the languages the queue shows them there.
func (s *Server) ledToScope(c *echo.Context) ([]*queueProject, []bstore.LedToScope, error) {
	projects, err := s.queueProjects(c, queueFilter{project: c.QueryParam("project_id")})
	if err != nil {
		return nil, nil, err
	}
	scope := make([]bstore.LedToScope, len(projects))
	for i, p := range projects {
		scope[i] = bstore.LedToScope{ProjectID: p.ID, Stream: p.stream, Reviews: p.locales}
	}
	return projects, scope, nil
}

// withLedTo adds what the decisions among the entries led to. rows are the rows of
// the entries.
func (s *Server) withLedTo(c *echo.Context, entries []FeedEntry, rows []bstore.Activity) error {
	at := map[string][]int{}
	for i := range rows {
		if id := decisionOfEntry(&rows[i]); id != "" {
			at[id] = append(at[id], i)
		}
	}
	if len(at) == 0 || s.ConvergenceRunStore == nil {
		return nil
	}
	_, scope, err := s.ledToScope(c)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(at))
	for id := range at {
		ids = append(ids, id)
	}
	led, err := s.ConvergenceRunStore.WhatDecisionsLedTo(c.Request().Context(), scope, ids)
	if err != nil {
		return err
	}
	for id, sum := range led {
		for _, i := range at[id] {
			entries[i].LedTo = &sum
		}
	}
	return nil
}

// HandleFeedLedTo lists the texts behind a number of an entry about a decision:
// GET /:ws/feed/:entry/led-to?show=checked, drafted or waiting, in the projects
// the caller may view or in ?project_id, paged with limit and offset.
func (s *Server) HandleFeedLedTo(c *echo.Context) error {
	show := cmp.Or(c.QueryParam("show"), bstore.LedToChecked)
	if !slices.Contains([]string{bstore.LedToChecked, bstore.LedToDrafted, bstore.LedToWaiting}, show) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "show is checked, drafted or waiting"})
	}
	view, err := s.listInView(c)
	if err != nil {
		return err
	}
	if view.projects != nil && len(view.projects) == 0 {
		return s.requirePermission(c, platauth.PermViewContent)
	}
	ctx := c.Request().Context()
	missing := func() error {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "no feed entry with that id"})
	}
	if s.ActivityStore == nil || s.ConvergenceRunStore == nil {
		return missing()
	}
	wsID, err := s.activityWorkspaceID(c)
	if err != nil {
		return serverErr(c, err)
	}
	entry, err := s.ActivityStore.Get(ctx, c.Param("entry"))
	if err != nil {
		return serverErr(c, err)
	}
	if entry == nil || entry.WorkspaceID != wsID {
		return missing()
	}
	// An entry about what the workspace shares is for who may view the workspace,
	// as in the feed.
	decision := decisionOfEntry(entry)
	if decision == "" || !view.has(entry.ProjectID) {
		return missing()
	}
	projects, scope, err := s.ledToScope(c)
	if err != nil {
		return serverErr(c, err)
	}
	led, err := s.ConvergenceRunStore.WhatDecisionsLedTo(ctx, scope, []string{decision})
	if err != nil {
		return serverErr(c, err)
	}
	limit, offset := pageParams(c, touchedDefaultLimit, touchedMaxLimit)
	refs, total, err := s.ConvergenceRunStore.TextsOfDecision(ctx, scope, decision, show, limit, offset)
	if err != nil {
		return serverErr(c, err)
	}
	names := map[string]string{}
	for _, p := range projects {
		names[p.ID] = p.Name
	}
	resp := FeedLedToResponse{LedTo: led[decision], Total: total, Items: []FeedLedText{}}
	for len(refs) > 0 {
		n := slices.IndexFunc(refs, func(r bstore.LedToText) bool { return r.ProjectID != refs[0].ProjectID })
		if n < 0 {
			n = len(refs)
		}
		texts, err := s.ledTexts(ctx, refs[:n], names[refs[0].ProjectID])
		if err != nil {
			return serverErr(c, err)
		}
		resp.Items = append(resp.Items, texts...)
		refs = refs[n:]
	}
	return c.JSON(http.StatusOK, resp)
}

// ledTexts reads the texts refs name, which are all in one project, as they are
// now. One the project no longer holds is left out.
func (s *Server) ledTexts(ctx context.Context, refs []bstore.LedToText, project string) ([]FeedLedText, error) {
	reader, ok := platstore.TouchedBlocks(s.ContentStore)
	if !ok {
		return nil, nil
	}
	projectID, stream := refs[0].ProjectID, refs[0].Stream
	ids := make([]string, len(refs))
	for i, r := range refs {
		ids[i] = r.BlockID
	}
	blocks, err := reader.TouchedBlocksByID(ctx, projectID, stream, ids)
	if err != nil {
		return nil, err
	}
	at, places := map[string]platstore.TouchedBlockRef{}, make([]platstore.TouchedBlockRef, len(blocks))
	for i, b := range blocks {
		places[i] = b.Ref()
		at[b.BlockID] = places[i]
	}
	texts, err := reader.TouchedBlockTexts(ctx, projectID, stream, places)
	if err != nil {
		return nil, err
	}
	out := make([]FeedLedText, 0, len(refs))
	for _, r := range refs {
		place, ok := at[r.BlockID]
		edition, err := model.ParseEditionKey(r.Locale)
		if !ok || err != nil {
			continue
		}
		text := texts[place]
		out = append(out, FeedLedText{
			Project: FeedProject{ID: projectID, Name: project}, Stream: stream,
			Place: passage.At(place.ItemName, r.BlockID, edition), Locale: r.Locale,
			Source: nonNilRuns(text.Source), Text: text.Targets[r.Locale],
		})
	}
	return out, nil
}
