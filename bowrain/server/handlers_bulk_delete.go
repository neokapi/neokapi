package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	bmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/memory"
)

// Bulk deletes for the resource browser's multi-select. Selecting rows and
// deleting them is one request, not one per row.

// maxBulkDeleteIDs bounds a single bulk-delete batch.
const maxBulkDeleteIDs = 500

// BulkDeleteRequest is the body of a bulk-delete call.
type BulkDeleteRequest struct {
	IDs []string `json:"ids"`
	// Revisions names, by id, the revision of each record the caller read. A
	// record that has one is deleted only at that revision.
	Revisions map[string]string `json:"revisions,omitempty"`
}

// BulkDeleteResult is one id's outcome.
type BulkDeleteResult struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
	// AlreadyDeleted marks an id someone else had deleted before this call:
	// what the caller asked for is done, and it counts as deleted.
	AlreadyDeleted bool   `json:"already_deleted,omitempty"`
	Error          string `json:"error,omitempty"`
}

// BulkDeleteResponse reports every id's outcome plus the totals. The call
// succeeds as a whole even when individual ids fail — a caller reads Results to
// see which, and the surviving rows stay selected.
type BulkDeleteResponse struct {
	Results []BulkDeleteResult `json:"results"`
	Deleted int                `json:"deleted"`
	// AlreadyDeleted counts the deleted ids that someone else had deleted
	// first. They are included in Deleted.
	AlreadyDeleted int `json:"already_deleted,omitempty"`
	Failed         int `json:"failed"`
}

// bulkDeleteIDs binds and validates the id list, rejecting an empty or
// oversized batch.
func bulkDeleteIDs(c *echo.Context) ([]string, error) {
	req, err := bulkDeleteRequest(c)
	return req.IDs, err
}

// bulkDeleteRequest binds and validates the request, rejecting an empty or
// oversized batch.
func bulkDeleteRequest(c *echo.Context) (BulkDeleteRequest, error) {
	var req BulkDeleteRequest
	if err := c.Bind(&req); err != nil {
		_ = c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return req, errAnswered
	}
	if len(req.IDs) == 0 {
		_ = c.JSON(http.StatusBadRequest, ErrorResponse{Error: "ids is required"})
		return req, errAnswered
	}
	if len(req.IDs) > maxBulkDeleteIDs {
		_ = c.JSON(http.StatusBadRequest, ErrorResponse{Error: "too many ids in one batch"})
		return req, errAnswered
	}
	return req, nil
}

// HandleBulkDeleteMemoryEntries deletes several content-memory entries in one
// call: POST /api/v1/:ws/translation-memory/bulk-delete {"ids": [...]}.
//
// A repeated id is reported once. An id that fails to delete is reported as
// failed and the rest of the batch still goes through — a single missing entry
// must not strand the selection.
func (s *Server) HandleBulkDeleteMemoryEntries(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageMemory); err != nil {
		return err
	}
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	req, errResp := bulkDeleteRequest(c)
	if errResp != nil {
		return errResp
	}
	ids := req.IDs

	tm, err := s.wsStores.getMemory(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErr(c, err)
	}
	editable, ok := tm.(editableMemory)
	if !ok {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "this content memory cannot take a delete"})
	}

	ctx := c.Request().Context()
	resp := BulkDeleteResponse{Results: make([]BulkDeleteResult, 0, len(ids))}
	seen := make(map[string]struct{}, len(ids))
	at := s.principalByProject(c)
	for _, entryID := range ids {
		if _, dup := seen[entryID]; dup {
			continue
		}
		seen[entryID] = struct{}{}

		result := BulkDeleteResult{ID: entryID}
		// Each entry is deleted at the revision the caller read, so a
		// selection never removes text someone wrote after it was made.
		var delErr error
		if base := req.Revisions[entryID]; base == "" {
			delErr = errors.New("this version of the app cannot delete content-memory entries; update it, then delete again")
		} else if hidden, err := s.mayDeleteMemoryEntry(ctx, tm, at, entryID); err != nil {
			delErr = err
		} else if hidden {
			result.AlreadyDeleted = true
			resp.AlreadyDeleted++
		} else if delErr = editable.DeleteAt(ctx, entryID, base); errors.Is(delErr, storage.ErrStale) {
			delErr = errors.New("someone else saved this content-memory entry after you opened it; it was not deleted")
		} else if errors.Is(delErr, bmemory.ErrEntryNotFound) {
			// Someone else deleted it first: the entry is gone, as asked.
			delErr = nil
			result.AlreadyDeleted = true
			resp.AlreadyDeleted++
		}
		if delErr != nil {
			result.Error = delErr.Error()
			resp.Failed++
		} else {
			result.Deleted = true
			resp.Deleted++
		}
		resp.Results = append(resp.Results, result)
	}

	return c.JSON(http.StatusOK, resp)
}

// HandleBulkDeleteConcepts answers a bulk concept delete:
// POST /api/v1/:ws/concepts/bulk-delete {"ids": [...]}.
//
// Deleting a concept is a governed transition (AD-021), so the batch is refused
// with the same 409 and change-set hint the per-concept route returns. The
// route exists so a multi-select learns that in one round trip instead of one
// refusal per selected row.
func (s *Server) HandleBulkDeleteConcepts(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if _, errResp := bulkDeleteIDs(c); errResp != nil {
		return errResp
	}
	return conceptGovernedConflict(c, "deleting concepts")
}

// mayDeleteMemoryEntry judges deleting one entry of a batch as
// changeableMemoryEntry judges it for the route of one entry. hidden reports
// an entry of a project the caller may not view, which is answered as one that
// does not exist.
func (s *Server) mayDeleteMemoryEntry(
	ctx context.Context, tm memory.Store, at func(projectID string) (principal.Principal, error), entryID string,
) (hidden bool, err error) {
	entry, ok, err := tm.GetEntry(ctx, entryID)
	if err != nil || !ok || entry.ProjectID == "" {
		return false, err
	}
	p, err := at(entry.ProjectID)
	switch {
	case principal.Unresolved(err):
		return false, errors.New("your permissions could not be read; try again")
	case err != nil || !p.Project.Has(platauth.PermViewContent):
		return true, nil
	case !p.Project.Has(platauth.PermManageMemory):
		return false, errors.New("insufficient project permissions")
	}
	return false, nil
}
