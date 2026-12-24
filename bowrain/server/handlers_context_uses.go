package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/venue"
)

// Bounds on what one request may ask for, and on the walk that answers it. A
// wording is a term or a short phrase. The walk stops at whichever of its two
// bounds comes first, and the answer then says it is not complete.
const (
	usesMaxForms   = 20
	usesMaxFormLen = 200
	usesMaxBlocks  = 20000
	usesBudget     = 4 * time.Second
)

// contextUsesRequest is the body of POST /:ws/:id/context/uses. The wordings
// are content, so they are not in the address.
type contextUsesRequest struct {
	Forms         []string `json:"forms"`
	CaseSensitive bool     `json:"case_sensitive,omitempty"`
}

// wordings is the request's forms, trimmed, with blanks and repeats left out:
// the one list both the database and the matcher are given. A blank would have
// the database return every block.
func (r contextUsesRequest) wordings() ([]string, error) {
	var out []string
	for _, f := range r.Forms {
		f = strings.TrimSpace(f)
		switch {
		case f == "" || slices.Contains(out, f):
			continue
		case utf8.RuneCountInString(f) > usesMaxFormLen:
			return nil, fmt.Errorf("a wording has at most %d characters", usesMaxFormLen)
		case strings.ContainsRune(f, 0):
			return nil, errors.New("a wording is text, and holds no null character")
		}
		if out = append(out, f); len(out) > usesMaxForms {
			return nil, fmt.Errorf("a request names at most %d wordings", usesMaxForms)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("forms names the wordings to look for")
	}
	return out, nil
}

// contextUses is the blocks that write one of the wordings as whole words: how
// many, and the first of them by document, each addressed at the words.
type contextUses struct {
	rulesview.Reported
	// Complete says every block was looked at. Without it there are at least
	// as many as Blocks says.
	Complete bool `json:"complete"`

	re   *regexp.Regexp
	read int
}

// add looks at one block and keeps no more than its address.
func (u *contextUses) add(b *venue.StoredBlock) {
	u.read++
	text := b.SourceText()
	if !u.re.MatchString(text) {
		return
	}
	u.Blocks++
	last := len(u.Places) - 1
	if last+1 == rulesview.MaxPlaces && u.Places[last].Doc <= b.ItemName {
		return
	}
	at := rulesview.PlaceOf(rulesview.Block{Text: text, Doc: b.ItemName, Key: cmp.Or(b.SourceID, b.Block.ID)}, u.re)
	i, _ := slices.BinarySearchFunc(u.Places, at, func(have, at passage.Address) int {
		// A block goes after the ones of its document found before it.
		return cmp.Or(cmp.Compare(have.Doc, at.Doc), -1)
	})
	u.Places = slices.Insert(u.Places, i, at)
	u.Places = u.Places[:min(len(u.Places), rulesview.MaxPlaces)]
}

// HandleContextUses answers POST /:ws/:id/context/uses[?stream=] with the
// blocks of the project whose source writes one of the wordings (contextUses).
// A reviewer reads there what a proposed term is about before deciding it.
func (s *Server) HandleContextUses(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	var req contextUsesRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	forms, err := req.wordings()
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "content store not configured"})
	}
	ctx := c.Request().Context()
	proj, err := s.ContentStore.GetProject(ctx, projectParam(c))
	if err != nil || proj == nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: errNoProject.Error()})
	}
	translatable := true
	out, err := usesOf(ctx, s.ContentStore, platstore.BlockQuery{
		ProjectID: proj.ID, Stream: streamParamWithProject(c, proj), TextAny: forms, Translatable: &translatable,
	}, rulesview.FormMatcher(forms, req.CaseSensitive), usesMaxBlocks)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, out)
}

// errUsesDone ends the walk at the number of blocks it may look at.
var errUsesDone = errors.New("the walk looked at as many blocks as it may")

// usesOf walks the blocks scope selects for the ones re matches, for at most
// limit of them and usesBudget. The database hands over every block that holds
// a wording anywhere, inside a longer word too, so the walk is bounded in
// those, and no batch of them outlives its turn.
func usesOf(ctx context.Context, store platstore.ContentStore, scope platstore.BlockQuery, re *regexp.Regexp, limit int) (*contextUses, error) {
	out := &contextUses{re: re}
	ctx, cancel := context.WithTimeout(ctx, usesBudget)
	defer cancel()
	err := platstore.EachBlockBatch(ctx, store, scope, 0, func(blocks []*venue.StoredBlock) error {
		for _, b := range blocks {
			if out.read == limit {
				return errUsesDone
			}
			if b != nil && b.Block != nil {
				out.add(b)
			}
		}
		return nil
	})
	switch {
	case err == nil:
		out.Complete = true
	case errors.Is(err, errUsesDone):
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
	default:
		return nil, err
	}
	return out, nil
}
