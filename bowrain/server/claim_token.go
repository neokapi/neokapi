package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// errClaimRefused is a claim token that opens nothing. The error that wraps it
// says why, for the log: the answer to the client is one for all of them.
var errClaimRefused = errors.New("claim token refused")

// openClaim resolves the hash of a claim token to the project it opens. A claim
// token opens a project that is in no workspace. Once somebody claims the
// project it opens nothing, also while the claim has yet to spend it, and only
// the claim itself still reads it (HandleClaimProject).
//
// The error wraps errClaimRefused for a token that opens nothing. Any other says
// that this could not be read.
func (s *Server) openClaim(ctx context.Context, tokenHash string) (*platauth.UnclaimedProject, error) {
	unclaimed, err := s.AuthStore.GetUnclaimedByToken(ctx, tokenHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: unknown", errClaimRefused)
	}
	if err != nil {
		return nil, fmt.Errorf("read the claim token: %w", err)
	}
	if !time.Now().Before(unclaimed.ExpiresAt) {
		return nil, fmt.Errorf("%w: expired, project %s", errClaimRefused, unclaimed.ProjectID)
	}
	if s.ContentStore == nil {
		return nil, errors.New("read the project of a claim token: no content store")
	}
	p, err := s.ContentStore.GetProject(ctx, unclaimed.ProjectID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: project %s is deleted", errClaimRefused, unclaimed.ProjectID)
	}
	if err != nil {
		return nil, fmt.Errorf("read the project of a claim token: %w", err)
	}
	if p.WorkspaceID != "" {
		return nil, fmt.Errorf("%w: project %s is claimed", errClaimRefused, unclaimed.ProjectID)
	}
	return unclaimed, nil
}
