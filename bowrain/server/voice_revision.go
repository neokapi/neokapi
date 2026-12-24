package server

import (
	"context"
	"errors"
	"maps"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/storage"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/bowrain/voicewrite"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// VoiceProfileResponse is a voice profile as the API returns it: the profile
// and its revision, which an update names to say what it was based on.
type VoiceProfileResponse struct {
	*coreprofile.VoiceProfile
	Revision string `json:"revision,omitempty"`
}

// withLists returns p with an empty list in place of each list a voice file may
// leave out: the examples, and the personality of its tone and of the tones a
// channel or a persona brings. A client then reads a list wherever the profile
// has one. The profile p itself keeps what it holds.
func withLists(p *coreprofile.VoiceProfile) *coreprofile.VoiceProfile {
	if p == nil {
		return nil
	}
	tone := func(t *coreprofile.ToneProfile) *coreprofile.ToneProfile {
		if t == nil || t.Personality != nil {
			return t
		}
		out := *t
		out.Personality = []string{}
		return &out
	}
	out := *p
	out.Tone = *tone(&p.Tone)
	if out.Examples == nil {
		out.Examples = []coreprofile.VoiceExample{}
	}
	out.Channels = maps.Clone(p.Channels)
	for name, c := range out.Channels {
		c.Tone = tone(c.Tone)
		out.Channels[name] = c
	}
	out.Personas = maps.Clone(p.Personas)
	for name, c := range out.Personas {
		c.Tone = tone(c.Tone)
		out.Personas[name] = c
	}
	return &out
}

// voiceRevisions is a voice store that keeps a revision per profile.
type voiceRevisions interface {
	Revisions(ctx context.Context, ids []string) (map[string]string, error)
}

// withVoiceRevisions pairs each profile with its revision.
func (s *Server) withVoiceRevisions(ctx context.Context, profiles ...*coreprofile.VoiceProfile) ([]*VoiceProfileResponse, error) {
	out := make([]*VoiceProfileResponse, len(profiles))
	for i, p := range profiles {
		out[i] = &VoiceProfileResponse{VoiceProfile: withLists(p)}
	}
	// A profile id names a profile within its workspace, so the revisions
	// are read per workspace.
	byWorkspace := map[string][]string{}
	for _, p := range profiles {
		if p != nil {
			byWorkspace[p.Scope] = append(byWorkspace[p.Scope], p.ID)
		}
	}
	revs := map[string]map[string]string{}
	for ws, ids := range byWorkspace {
		store, ok := s.voiceIn(ws).(voiceRevisions)
		if !ok {
			return out, nil
		}
		got, err := store.Revisions(ctx, ids)
		if err != nil {
			return nil, err
		}
		revs[ws] = got
	}
	for _, r := range out {
		if r.VoiceProfile != nil {
			r.Revision = revs[r.Scope][r.ID]
		}
	}
	return out, nil
}

// withVoiceRevision is withVoiceRevisions for one profile.
func (s *Server) withVoiceRevision(ctx context.Context, p *coreprofile.VoiceProfile) (*VoiceProfileResponse, error) {
	if p == nil {
		return nil, nil
	}
	out, err := s.withVoiceRevisions(ctx, p)
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// errVoiceProfileGone is a write based on a profile that no longer exists.
var errVoiceProfileGone = errors.New("the voice profile was removed or renamed after it was read")

// staleVoiceProfile is an update refused because the profile changed after it
// was read; ID names the profile so the refusal can carry it as it stands.
type staleVoiceProfile struct{ ID string }

func (e *staleVoiceProfile) Error() string { return storage.ErrStale.Error() }
func (e *staleVoiceProfile) Unwrap() error { return storage.ErrStale }

// voiceStale names the profile a stale update was refused for.
func voiceStale(err error, id string) error {
	if errors.Is(err, storage.ErrStale) {
		return &staleVoiceProfile{ID: id}
	}
	return err
}

// voiceRenames is a voice store that keeps where a renamed profile went.
type voiceRenames interface {
	RenamedTo(ctx context.Context, id string) (string, error)
}

// refuseMovedOrGone answers a write addressed to a profile id that no longer
// stands. A profile renamed since the writer read it is still the profile the
// writer opened, so the write is refused as stale (409), with the profile as
// it now stands under its new id. A profile that is gone is refused as gone
// (404).
func (s *Server) refuseMovedOrGone(c *echo.Context, id string) error {
	ctx := c.Request().Context()
	store := s.requestVoice(c)
	if renames, ok := store.(voiceRenames); ok {
		to, err := renames.RenamedTo(ctx, id)
		if err != nil {
			return serverErr(c, err)
		}
		if to != "" {
			current, err := store.GetProfile(ctx, to)
			if err == nil && profileInRequestWorkspace(c, current) {
				resp, rerr := s.withVoiceRevision(ctx, current)
				if rerr != nil {
					return serverErr(c, rerr)
				}
				return refuseChanged(c, "voice_profile_changed", "voice profile", resp)
			}
		}
	}
	return refuseGone(c, "voice profile")
}

// refuseVoiceWrite answers a voice profile write the store refused, or
// reports any other error as the server's.
func (s *Server) refuseVoiceWrite(c *echo.Context, err error) error {
	if resp, ok := termsWriteRefused(c, err); ok {
		return resp
	}
	var stale *staleVoiceProfile
	switch {
	case errors.Is(err, voicewrite.ErrNoBase):
		return refuseUnversioned(c, "voice profiles")
	case errors.As(err, &stale):
		current, gerr := s.requestVoice(c).GetProfile(c.Request().Context(), stale.ID)
		if gerr != nil {
			return s.refuseMovedOrGone(c, stale.ID)
		}
		resp, rerr := s.withVoiceRevision(c.Request().Context(), current)
		if rerr != nil {
			return serverErr(c, rerr)
		}
		return refuseChanged(c, "voice_profile_changed", "voice profile", resp)
	case errors.Is(err, bvoice.ErrProfileNotFound), errors.Is(err, errVoiceProfileGone):
		return refuseGone(c, "voice profile")
	case errors.Is(err, bvoice.ErrProfileExists):
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "the workspace has a voice profile whose name spells the same id"})
	case errors.Is(err, bvoice.ErrNoSlug):
		return apiErr(c, http.StatusBadRequest, "a voice profile name needs a letter a to z or a digit")
	case errors.Is(err, storage.ErrBusy):
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "another save of this voice profile is still in progress; try again"})
	case err != nil:
		return serverErr(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}
