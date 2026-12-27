package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	blockwire "github.com/neokapi/neokapi/bowrain/store/blockstore"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// redraftRequest names the block to draft again and the language: a decision
// (`document|unit|variant`, which names all three), or a block by its id in the
// project or its content key with the language, and the file when the content
// key alone is ambiguous.
type redraftRequest struct {
	Decision string `json:"decision,omitempty"`
	Block    string `json:"block,omitempty"`
	Document string `json:"document,omitempty"`
	Locale   string `json:"locale,omitempty"`
}

// RedraftResponse is the queued job.
type RedraftResponse struct {
	JobID    string `json:"job_id"`
	Status   string `json:"status"`
	Document string `json:"document"`
	Unit     string `json:"unit"`
	Locale   string `json:"locale"`
}

// HandleRedraft queues a translation job that drafts one block again into one
// language: POST /:ws/:id/context/redraft. The job runs on the worker like
// any translation job (jobs.TranslationJob.RedraftBlock): the draft is made
// with the block's prior version and the governance in force now, and lands
// in review like any draft. It needs the permission a translation run needs,
// for that language, the review permission besides when the translation is
// approved, and what the block's access state asks of an edit (accessPermits).
// The job records the state it was judged at, and the worker writes nothing
// to a block that has another one by then. The request is audited.
func (s *Server) HandleRedraft(c *echo.Context) error {
	var req redraftRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	document, unit, locale := req.Document, "", req.Locale
	var edition model.EditionKey
	if req.Decision != "" {
		raw := req.Decision
		if ref, err := contextnav.ParseRef(raw); err == nil && ref.Kind == contextnav.KindDecision {
			raw = ref.ID
		}
		d, u, variant, err := contextnav.ParseDecisionRefID(raw)
		if err != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
		}
		key, err := model.ParseEditionKey(variant)
		if err != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: fmt.Sprintf("read the decision's variant %q: %v", variant, err)})
		}
		document, unit, locale, edition = d, u, string(key.Locale), key
	} else if req.Block == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "name a decision, or a block with its locale"})
	}
	if locale == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "name the language to draft the block into"})
	}
	if err := s.requireLanguagePermission(c, platauth.PermTranslate, locale); err != nil {
		return err
	}
	if edition.Locale == "" {
		edition = model.Variant(model.LocaleID(locale))
	}
	if s.JobStore == nil || s.JobQueue == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "job system not configured"})
	}
	ctx := c.Request().Context()
	proj, err := s.requestProject(c)
	if err != nil {
		return err
	}
	if !slices.Contains(proj.TargetLanguages, model.LocaleID(locale)) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: locale + " is not one of the project's target languages"})
	}
	stream := streamParamWithProject(c, proj)
	// The worker makes no draft on a stream whose drafting is off.
	if off, err := jobs.DraftsNothing(ctx, s.ContentStore, proj.ID, stream); err != nil {
		return serverErr(c, err)
	} else if off {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "drafting is off for stream " + stream})
	}

	var stored []*venue.StoredBlock
	if unit == "" {
		stored, err = s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: stream, IDs: []string{req.Block}})
		if err != nil {
			return serverErr(c, err)
		}
		if len(stored) == 1 {
			document, unit = stored[0].ItemName, stored[0].SourceID
		}
	}
	if unit == "" {
		key := req.Block
		if ref, perr := contextnav.ParseRef(key); perr == nil && ref.Kind == contextnav.KindBlock {
			key = ref.ID
		}
		blocks, err := blockwire.Open(s.ContentStore, proj.ID, stream)
		if err != nil {
			return serverErr(c, err)
		}
		cat, ok := blocks.(blockstore.Catalog)
		if !ok {
			return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "this server cannot find a block by its content key"})
		}
		listed, _, err := cat.ListBlocks(ctx, blockstore.ListQuery{Hashes: []string{key}, Document: document, Limit: 2})
		if err != nil {
			return serverErr(c, err)
		}
		switch len(listed) {
		case 0:
			return c.JSON(http.StatusNotFound, ErrorResponse{Error: "no block with that content key in this project"})
		case 2:
			return c.JSON(http.StatusConflict, ErrorResponse{Error: "more than one file contains that content key: name the document"})
		}
		document, unit = listed[0].Block.Properties.File, listed[0].Block.ID
	}

	// The block's platform id, read from its file: one item's rows.
	if len(stored) == 0 {
		stored, err = s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: stream, ItemName: document})
		if err != nil {
			return serverErr(c, err)
		}
	}
	var row *venue.StoredBlock
	for _, sb := range stored {
		if sb != nil && sb.Block != nil && sb.SourceID == unit {
			row = sb
			break
		}
	}
	if row == nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "no block " + unit + " in " + document})
	}
	held, err := jobs.SourceHeld(c.Request().Context(), s.sourceRules(proj), proj, stream, row)
	if err != nil {
		return serverErr(c, err)
	}
	if held {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "the original is not ready to be translated"})
	}
	block := row.Block
	blockID := block.ID
	permitted, access, err := s.blockEditAllowed(c, proj.ID, stream, blockID, locale)
	if err != nil {
		return permissionsUnavailable(c, err)
	}
	if !permitted {
		if access == bstore.BlockAccessPublished {
			return deny(c, "drafting a published text again takes the manage project permission")
		}
		return deny(c, "drafting a restricted text again takes the review permission for "+locale)
	}
	// A re-draft's draft replaces the translation, so re-drafting an
	// approved one withdraws the approval: that takes the review permission
	// for the language, as a push withdrawing one does. The job records
	// whether the requester held it, and the worker lets the draft replace
	// an approved translation only when they did: the translation can be
	// approved after this check and before the job runs.
	cleared := allowsLanguage(c, platauth.PermReview, locale)
	if e, ok := block.Edition(edition); ok && e.Status == model.Status(model.TargetStatusEstablished) && !cleared {
		return deny(c, "re-drafting an approved translation takes the review permission for "+locale)
	}
	editionText, err := edition.MarshalText()
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	workspaceSlug := c.Param("ws")
	requester, _ := c.Get("user_id").(string)
	providerConfigID, model := s.draftProvider(ctx, proj.WorkspaceID, "")
	job := &jobs.TranslationJob{
		ID:               id.New(),
		WorkspaceSlug:    workspaceSlug,
		WorkspaceID:      proj.WorkspaceID,
		ProjectID:        proj.ID,
		ItemName:         document,
		Stream:           stream,
		TargetLocale:     locale,
		ProviderConfigID: providerConfigID,
		Model:            model,
		Status:           jobs.StatusQueued,
		CreatedBy:        requester,
		RedraftBlock:     blockID,
		RedraftEdition:   string(editionText),
		RedraftCleared:   cleared,
		RedraftAccess:    access,
	}
	if err := s.JobStore.CreateJob(ctx, job); err != nil {
		return serverErr(c, err)
	}
	if err := s.JobQueue.Enqueue(ctx, job.ID); err != nil {
		_ = s.JobStore.DeleteJob(ctx, job.ID)
		return serverErr(c, fmt.Errorf("enqueue failed: %w", err))
	}
	// The item and language owe a draft. The queued job drafts the block; the
	// mark starts no run, and the stream's next run reads it.
	if s.convergence != nil {
		s.convergence.markWork(context.WithoutCancel(ctx), proj.ID, stream,
			bstore.WorkMark{Item: document, Locale: locale, Kind: bstore.WorkDraft})
	}
	s.emitAudit(c, auditEvent{
		Type:         platev.EventBlockRedraftRequested,
		WorkspaceID:  proj.WorkspaceID,
		ProjectID:    proj.ID,
		ResourceType: "block",
		ResourceID:   blockID,
		Data: map[string]string{
			"job_id": job.ID, "item": document, "unit": unit, "locale": locale, "stream": stream,
		},
	})
	return c.JSON(http.StatusAccepted, RedraftResponse{
		JobID: job.ID, Status: string(job.Status), Document: document, Unit: unit, Locale: locale,
	})
}
