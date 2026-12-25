package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/labstack/echo/v5"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/storage"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
)

// fieldSaveRounds bounds how often a save is merged again because the record
// changed between its read and its write. Each round starts from the record a
// save that went through has just left.
const fieldSaveRounds = 20

func refuseBothChanged(c *echo.Context, noun string, fields []venue.FieldConflict, current any) error {
	return c.JSON(http.StatusConflict, venue.BothChanged{
		Code: venue.CodeBothChanged, Fields: fields, Current: current,
		Error: fmt.Sprintf("someone else changed the same part of this %s after you opened it", noun),
	})
}

// HandleUpdateConcept saves the fields of a concept that the request names
// (PATCH /:ws/concepts/:cid). Each change is made in the concept as it stands
// (venue.MergeConcept), so two people who change different fields both keep
// their work, and one who changes a field somebody else changed meanwhile is
// told what it holds now.
//
// What needs a decision stays with the change-set: a status that enters or
// leaves forbidden or preferred, the do-not-translate flag, where or when a term
// applies, and its competitor mark. The merged concept is judged, whichever
// changes led to it. The answer is the concept as saved.
func (s *Server) HandleUpdateConcept(c *echo.Context) error {
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	cid := c.Param("cid")
	var req venue.FieldSave
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	tb, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}

	for range fieldSaveRounds {
		held, rev, ok, err := tb.GetConceptAt(c.Request().Context(), cid)
		if err != nil {
			return serverErr(c, err)
		}
		if !ok || !termscope.VisibleTo(held, s.viewableProjects(c)) {
			return c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("concept %q not found", cid)})
		}
		out, err := s.requireConceptWrite(c, held)
		if err != nil {
			return err
		}
		next, merge, err := venue.MergeConcept(held, req.Changes)
		if err != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
		}
		if len(merge.Conflicts) > 0 {
			return refuseBothChanged(c, "concept", merge.Conflicts, conceptInfoAt(held, rev))
		}
		if terms.GovernedUpdate(held.Terms, next.Terms) {
			return conceptGovernedConflict(c, "a term status transition to/from forbidden or preferred")
		}
		if terms.RescopedUpdate(held.Terms, next.Terms) {
			return conceptGovernedConflict(c, "a change to where or when a term applies, or to its competitor mark")
		}
		if next.DoNotTranslate != held.DoNotTranslate {
			return conceptGovernedConflict(c, "setting or clearing a concept's do-not-translate flag")
		}
		if !merge.Changed {
			return c.JSON(http.StatusOK, conceptInfoAt(held, rev))
		}
		next.UpdatedAt = time.Now()

		// The store writes the merged concept only over the one it was merged
		// into, under the lock its other writers take.
		saved, err := tb.UpdateConcept(c.Request().Context(), next, "", rev)
		if errors.Is(err, storage.ErrStale) {
			continue
		}
		if err != nil {
			return refuseConceptWrite(c, err)
		}
		if out.Suggested() {
			return termsWritten(c, out, http.StatusOK, nil)
		}
		wsID, _ := c.Get("workspace_id").(string)
		actor, _ := c.Get("user_id").(string)
		s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
			conceptEvent(knowledge.EventConceptUpdated, wsID, cid, actor),
		})
		return c.JSON(http.StatusOK, conceptInfoAt(next, saved))
	}
	return refuseConceptWrite(c, sqlterms.ErrKeptChanging)
}

// HandleUpdateVoiceProfile saves the fields of a voice profile that the
// request names (PATCH /:ws/voice-profiles/:id), as HandleUpdateConcept saves
// those of a concept. A profile somebody renamed meanwhile is saved under the
// id it has now, and the answer names that id.
func (s *Server) HandleUpdateVoiceProfile(c *echo.Context) error {
	if err := s.requireVoiceWrite(c); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "voice not configured")
	}
	var req venue.FieldSave
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	ctx, id := c.Request().Context(), c.Param("id")

	for range fieldSaveRounds {
		held, rev, err := s.voiceProfileAt(ctx, c, id)
		if err != nil {
			return s.refuseVoiceWrite(c, err)
		}
		id = held.ID
		next, merge, err := venue.MergeVoice(*held, req.Changes)
		if err != nil {
			return apiErr(c, http.StatusBadRequest, err.Error())
		}
		if len(merge.Conflicts) > 0 {
			return refuseBothChanged(c, "voice profile", merge.Conflicts, &VoiceProfileResponse{VoiceProfile: withLists(held), Revision: rev})
		}
		if next.Name == "" {
			return apiErr(c, http.StatusBadRequest, "name is required")
		}
		if !validMinScore(next.MinScore) {
			return apiErr(c, http.StatusBadRequest, errMinScoreRange)
		}
		if !merge.Changed {
			return c.JSON(http.StatusOK, &VoiceProfileResponse{VoiceProfile: withLists(held), Revision: rev})
		}
		next.UpdatedAt = time.Now().UTC()
		res, err := s.writeVoiceProfile(ctx, held.Scope, memberVoiceUpdate(requestActorOf(c), held, &next, rev, "edited in Bowrain"))
		if errors.Is(err, storage.ErrStale) || errors.Is(err, bvoice.ErrProfileNotFound) {
			// Somebody saved, renamed or removed it since it was read.
			continue
		}
		if err != nil {
			return s.refuseVoiceWrite(c, err)
		}
		if res.Suggested {
			return voiceSuggested(c, res)
		}
		s.emitAudit(c, auditEvent{
			Type:         platev.EventVoiceProfileUpdated,
			ResourceType: "voice_profile",
			ResourceID:   res.Profile.ID,
			Data:         voiceProfileData(c, res.Profile.ID, map[string]string{"name": res.Profile.Name}),
			Before:       map[string]string{"version": strconv.Itoa(held.Version)},
			After:        map[string]string{"version": strconv.Itoa(res.Profile.Version)},
		})
		resp, err := s.withVoiceRevision(ctx, res.Profile)
		if err != nil {
			return serverErr(c, err)
		}
		return c.JSON(http.StatusOK, resp)
	}
	return s.refuseVoiceWrite(c, storage.ErrBusy)
}

// voiceProfileAt reads the profile id names in the request's workspace, under
// the id it was renamed to if it was, with a revision no newer than what it
// returns. A profile that is gone is errVoiceProfileGone.
func (s *Server) voiceProfileAt(ctx context.Context, c *echo.Context, id string) (*coreprofile.VoiceProfile, string, error) {
	store := s.requestVoice(c)
	revs, ok := store.(voiceRevisions)
	if !ok {
		return nil, "", errors.New("the voice store keeps no revisions")
	}
	read := func(id string) (*coreprofile.VoiceProfile, string, bool, error) {
		// A write that lands between the two reads leaves the revision behind
		// the profile, and the store refuses what is saved on it.
		at, err := revs.Revisions(ctx, []string{id})
		if err != nil {
			return nil, "", false, err
		}
		if at[id] == "" {
			return nil, "", false, nil
		}
		p, err := store.GetProfile(ctx, id)
		if errors.Is(err, bvoice.ErrProfileNotFound) {
			// It was removed after its revision was read.
			return nil, "", false, nil
		}
		if err != nil {
			return nil, "", false, err
		}
		return p, at[id], profileInRequestWorkspace(c, p), nil
	}
	p, rev, ok, err := read(id)
	if ok || err != nil {
		return p, rev, err
	}
	if renames, keeps := store.(voiceRenames); keeps {
		to, err := renames.RenamedTo(ctx, id)
		if err != nil {
			return nil, "", err
		}
		if to != "" {
			if p, rev, ok, err = read(to); ok || err != nil {
				return p, rev, err
			}
		}
	}
	return nil, "", errVoiceProfileGone
}
