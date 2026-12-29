package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/core/version"
)

// rulesInForce stands for the rules that something in a workspace was counted
// by. Two of them are equal when no rule changed between them. The rules that
// kapi.yaml sets are in the project, whose store finds out whether it changed.
type rulesInForce struct {
	// Release is the build that counted. Another one may count differently.
	Release string `json:"release"`
	// Day is the day of the count: a term, and a rule of the governance
	// document, can hold from one date to another.
	Day string `json:"day"`
	// Terms is the revision of the workspace's terms.
	Terms string `json:"terms"`
	// Voices is a digest of the workspace's voice profiles, and Voice the one
	// the workspace is written in by default.
	Voices string `json:"voices"`
	Voice  string `json:"voice"`
}

// digestedVoices is a voice store that finds out whether a profile changed
// (the PostgreSQL store).
type digestedVoices interface {
	ProfilesDigest(ctx context.Context) (string, error)
}

// rulesHaveMarks reports whether the terms and the voices of a workspace find out
// whether they changed, as the PostgreSQL stores do. Without that, rulesInForce
// misses a change.
func (s *Server) rulesHaveMarks(wsID string) bool {
	if s.wsStores != nil && s.wsStores.pgDB == nil {
		return false
	}
	if s.VoiceStore == nil || wsID == "" {
		return true
	}
	_, ok := voicescope.InWorkspace(s.VoiceStore, wsID).(digestedVoices)
	return ok
}

// rulesInForce reads what stands for the rules of a workspace now, in one
// statement for each part.
func (s *Server) rulesInForce(ctx context.Context, wsID string) (rulesInForce, error) {
	r := rulesInForce{
		Release: version.Version + " " + version.Commit,
		Day:     time.Now().UTC().Format(time.DateOnly),
	}
	if s.wsStores != nil {
		tb, err := s.workspaceTermsByID(ctx, wsID)
		if err != nil {
			return r, err
		}
		if revised, ok := tb.(revisionedTerms); ok {
			if r.Terms, err = revised.Revision(ctx); err != nil {
				return r, err
			}
		}
	}
	if s.VoiceStore != nil {
		// A project nobody has claimed yet holds no profile.
		if voices, ok := voicescope.InWorkspace(s.VoiceStore, wsID).(digestedVoices); ok {
			var err error
			if r.Voices, err = voices.ProfilesDigest(ctx); err != nil {
				return r, err
			}
		}
	}
	if wd := s.editorVoiceContext().WorkspaceDefault; wd != nil {
		var err error
		if r.Voice, err = wd.WorkspaceVoiceProfileID(ctx, wsID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return r, fmt.Errorf("read the voice bound at the workspace: %w", err)
		}
	}
	return r, nil
}
