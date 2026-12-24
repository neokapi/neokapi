package server

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/core/venue"
)

// The container of a block: what a reader meets the block inside. A string
// from a React component is read with the component's other strings, in JSX
// order; a paragraph of a document with the section it sits in, from its
// heading to the next; anything else with the blocks around it. Each unit
// carries its role (heading, paragraph, button, list item), so a client can
// lay the container out as it reads, and the revisions a decision binds to,
// so a reviewer can decide any waiting unit in place.

// containerUnit is one block of a container.
type containerUnit struct {
	BlockID  string `json:"block_id"`
	ItemName string `json:"item_name"`
	Key      string `json:"key"`
	// Role is heading, paragraph, list_item, button, label, link, caption,
	// cell, code or text.
	Role string `json:"role"`
	// Level is a heading's level, 1 to 6.
	Level      int         `json:"level,omitempty"`
	SourceRuns []model.Run `json:"source_runs"`
	TargetRuns []model.Run `json:"target_runs"`
	// TargetStatus is the translation's status; empty when there is none.
	TargetStatus string `json:"target_status,omitempty"`
	// Waiting is a translation waiting for review: present and not approved.
	Waiting        bool   `json:"waiting"`
	SourceRevision string `json:"source_revision"`
	TargetRevision string `json:"target_revision"`
	// MessageKey is the key a running component looks the string up by (the
	// block's hash property), so a live preview can render the translation
	// in place. Empty for a block no runtime addresses.
	MessageKey string `json:"message_key,omitempty"`
	// MessageText is the translation in the form the runtime's catalog holds
	// it, codes in their native syntax. It goes to a running component and is
	// never drawn by the client.
	MessageText string `json:"message_text,omitempty"`
	// Overlays are the term-check's spans over the source and the
	// translation (coretools.TermCheckOverlays): where each demanded term sits,
	// where the translation renders it, and whether it does. A client draws
	// them by anchor and matches no text of its own.
	Overlays []editor.OverlayView `json:"overlays,omitempty"`
}

// containerPreview is where a container can be seen running: the host its
// collection declares, and the component file the units were extracted from,
// which names the story that renders them.
type containerPreview struct {
	// Kind is the host kind, such as storybook.
	Kind string `json:"kind"`
	URL  string `json:"url"`
	// SourceFile is the component's source path.
	SourceFile string `json:"source_file"`
}

// reviewContainerResponse is the body of GET .../container.
type reviewContainerResponse struct {
	// Kind is component, section or window.
	Kind string `json:"kind"`
	// Title names the container: the component, the section's heading, or
	// the file.
	Title    string          `json:"title"`
	ItemName string          `json:"item_name"`
	Locale   string          `json:"locale"`
	Focus    string          `json:"focus"`
	Units    []containerUnit `json:"units"`
	// More reports blocks of the container past what the response holds.
	MoreBefore bool `json:"more_before"`
	MoreAfter  bool `json:"more_after"`
	// NextWaiting is the first translation waiting in the item after the
	// container, in document order: where a reviewer walking the document
	// goes next. Empty when none waits.
	NextWaiting string `json:"next_waiting,omitempty"`
	// CollectionID is the collection of the container's item.
	CollectionID string `json:"collection_id,omitempty"`
	// Preview is set for a component whose collection declares a preview
	// host.
	Preview *containerPreview `json:"preview,omitempty"`
}

// HandleGetReviewContainer answers GET /:ws/:id/blocks/:ref/:bid/container
// ?target_locale=nb with the block's container.
//
// The released mobile app reads it. It is the container of a passage
// (HandleReadPassage) over the translatable blocks, in the shape that app
// knows, and it goes when the app reads passages.
func (s *Server) HandleGetReviewContainer(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	loc := strings.TrimSpace(c.QueryParam("target_locale"))
	if loc == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "target_locale is required"})
	}
	ctx := c.Request().Context()
	pid := projectParam(c)
	stream := streamParam(c)
	sb, err := s.ContentStore.GetBlock(ctx, pid, stream, c.Param("bid"))
	if err != nil || sb == nil || sb.Block == nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "block not found"})
	}
	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}
	targetLoc := model.LocaleID(loc)

	src := &streamPassages{s: s, proj: proj, stream: stream, slug: c.Param("ws"), translatable: true, anyEdition: true}
	reader := &passage.Reader{Source: src, Host: src.host}
	if sb.ItemName == "" {
		reader = &passage.Reader{Source: loneBlock{sb: sb, src: src}}
	}
	p, err := reader.Read(ctx, passage.Request{
		Ref:   passage.Address{Ref: change.Ref{Doc: cmp.Or(sb.ItemName, sb.Block.ID), Block: sb.Block.ID, Edition: model.Variant(targetLoc)}},
		Marks: []passage.MarkKind{},
	})
	if err != nil {
		if ce, ok := errors.AsType[*change.Error](err); ok && ce.Code == change.CodeNotFound {
			return c.JSON(http.StatusNotFound, ErrorResponse{Error: "block not found"})
		}
		return serverErr(c, err)
	}

	out := reviewContainerResponse{
		Kind: string(p.Container.Kind), Title: p.Container.Title, ItemName: sb.ItemName, Locale: loc, Focus: sb.Block.ID,
		Units: make([]containerUnit, 0, len(p.Units)), MoreBefore: p.Container.MoreBefore, MoreAfter: p.Container.MoreAfter,
		CollectionID: p.Document.CollectionID,
	}
	if p.Container.Kind == passage.ContainerWindow {
		out.Title = sb.ItemName
	}
	if live := p.Ladder[0]; live.Reached && p.Container.Kind == passage.ContainerComponent {
		out.Preview = &containerPreview{Kind: live.Host, URL: live.URL, SourceFile: live.File}
	}
	gate, err := s.resolveTermGate(ctx, proj, stream, proj.WorkspaceID, []model.LocaleID{targetLoc})
	if err != nil {
		return gateErr(c, err)
	}
	termCheck := gate.termCheckConfig(targetLoc)
	for _, pu := range p.Units {
		row := src.rows[pu.ID]
		u := containerUnitOf(row, pu, targetLoc)
		if termCheck != nil {
			u.Overlays = editor.OverlayViewsOf(row.Block, coretools.TermCheckOverlays(termCheck, row.Block.SourceRuns(), u.TargetRuns))
		}
		out.Units = append(out.Units, u)
	}
	if decks, ok := store.ReviewDeckStores(s.ContentStore); ok && sb.ItemName != "" && len(out.Units) > 0 {
		q := store.ReviewDeckQuery{ProjectID: pid, Stream: stream, Locale: loc, Policy: deckPolicyKey(s.deckPolicy())}
		if next, err := decks.NextReviewInItem(ctx, q, sb.ItemName, out.Units[len(out.Units)-1].BlockID); err == nil {
			out.NextWaiting = next
		}
	}
	return c.JSON(http.StatusOK, out)
}

// loneBlock is a block the store holds in no item. No document is around it,
// so its container is the block.
type loneBlock struct {
	sb  *venue.StoredBlock
	src *streamPassages
}

func (l loneBlock) Stretch(_ context.Context, q passage.Query) (*passage.Stretch, error) {
	l.src.rows = map[string]*venue.StoredBlock{l.sb.Block.ID: l.sb}
	return &passage.Stretch{
		Document: passage.Document{Doc: q.Doc, Language: string(l.src.proj.DefaultSourceLanguage)},
		Blocks:   []passage.Block{{Block: l.sb.Block, ID: l.sb.Block.ID}},
	}, nil
}

// containerUnitOf is a unit of a passage in the shape of this route.
func containerUnitOf(sb *venue.StoredBlock, pu passage.Unit, loc model.LocaleID) containerUnit {
	b := sb.Block
	target, has := b.TargetEdition(loc)
	u := containerUnit{
		BlockID:        b.ID,
		ItemName:       sb.ItemName,
		Key:            b.Name,
		Role:           string(pu.Role),
		Level:          pu.Level,
		SourceRuns:     pu.Source.Runs,
		TargetRuns:     []model.Run{},
		SourceRevision: pu.Source.Rev,
		TargetRevision: store.TargetRevision(sb, loc),
	}
	if has && len(target.Runs) > 0 {
		u.TargetRuns = target.Runs
		u.TargetStatus = string(target.Status)
		u.Waiting = target.Status != model.Status(model.TargetStatusEstablished)
	}
	if pu.Live != nil {
		u.MessageKey, u.MessageText = pu.Live.Key, pu.Live.Text
	}
	return u
}
