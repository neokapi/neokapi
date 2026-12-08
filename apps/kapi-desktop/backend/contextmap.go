package backend

import (
	"context"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/core/contextnav"
)

// ContextMapRequest is a question the Explore map asks of the open project, in
// the shape `kapi context map` takes: the project on its points, one point
// laid out by document or kind, or a slice of the files grouped by an axis
// within filters.
type ContextMapRequest struct {
	// Point is the point to lay out, with Zoom; empty is the project default.
	Point string `json:"point,omitempty"`
	Zoom  bool   `json:"zoom,omitempty"`
	// By groups a zoomed point: document (the default) or kind.
	By string `json:"by,omitempty"`
	// GroupBy slices the files by an axis, or by collection or file.
	GroupBy string `json:"group_by,omitempty"`
	// Where keeps the files within each filter, written axis=value, or axis=
	// for the files on no value of the axis.
	Where []string `json:"where,omitempty"`
}

// ContextMap answers the Explore map for the project a tab has open, through
// the host's map summary: the same answer `kapi context map` and the MCP
// context_map tool give for the project.
func (a *App) ContextMap(tabID string, req ContextMapRequest) (*contextnav.MapSummary, error) {
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil, fmt.Errorf("project tab %q not found", tabID)
	}
	if op.Project == nil || op.Path == "" {
		return nil, errors.New("the tab has no project recipe on disk")
	}
	mr := contextnav.MapRequest{Point: req.Point, Zoom: req.Zoom, By: contextnav.MapBy(req.By), GroupBy: req.GroupBy}
	for _, w := range req.Where {
		f, err := contextnav.ParseAxisFilter(w)
		if err != nil {
			return nil, err
		}
		mr.Where = append(mr.Where, f)
	}
	ctx, cancel := context.WithTimeout(context.Background(), contextExplorerTimeout)
	defer cancel()
	cmd, err := a.contextCommand(ctx, op)
	if err != nil {
		return nil, err
	}
	return a.hostEngine().ContextMap(ctx, cmd, mr)
}
