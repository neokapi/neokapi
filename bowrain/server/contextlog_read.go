package server

import (
	"context"
	"errors"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// The project's operation log, read: the segments the machines sharing the
// project pushed and the server's own ledger writer recorded, with the blobs
// they name. It is what the server reconstructs a project's context from
// (core/projector.ConceptsAsOf, VoiceProfilesAsOf), the folds a checkout
// reads its own log through. Reading writes nothing; the one writer of the log
// on the server stays contextLog.Record.

var _ projector.LogReader = (*contextLog)(nil)

// Blob implements projector.LogReader: the bytes a pushed operation names,
// kept as the object the context layout names for them
// (workspace.BlobObjectName). Bytes that are not the address's are refused.
func (l *contextLog) Blob(ctx context.Context, digest string) ([]byte, error) {
	obj, err := l.objects.GetContextObject(ctx, l.project, workspace.BlobObjectName(digest))
	if errors.Is(err, platstore.ErrNoContextObject) {
		return nil, fmt.Errorf("%w: %s", workspace.ErrNoBlob, digest)
	}
	if err != nil {
		return nil, err
	}
	if workspace.BlobAddress(obj.Data) != digest {
		return nil, fmt.Errorf("context log: blob %s does not hold the bytes its address names", digest)
	}
	return obj.Data, nil
}

// ProjectLog returns a project's operation log for reading, through the
// review gate (termslog.ReadGated), and the project key its operations are
// recorded under. A store write its pusher could not make is not in it, so no
// fold the server runs over it (the governing context, the decision context,
// impact, navigation) applies one. The key is empty when no push has bound the
// project's context to one: the server then holds no log.
func (s *Server) ProjectLog(ctx context.Context, projectID string) (projector.LogReader, workspace.ProjectKey, error) {
	objects, ok := s.contextObjects()
	if !ok {
		return nil, "", errors.New("context objects not configured")
	}
	key, err := objects.ContextKey(ctx, projectID)
	if err != nil {
		return nil, "", err
	}
	if key == "" {
		return &contextLog{objects: objects, cache: s.contextLogs.project(projectID), project: projectID, gate: s.projectGate(projectID), nameOf: s.displayName}, "", nil
	}
	gate, err := s.termsGate(ctx, projectID)
	if err != nil {
		return nil, "", err
	}
	rd, err := termslog.ReadGated(ctx, objects, gate, projectID, workspace.ProjectKey(key))
	if err != nil {
		return nil, "", err
	}
	return rd.Reader, workspace.ProjectKey(key), nil
}

// termsGate is the review gate of a project's workspace: each member's
// permissions on the project, and on the workspace for a widening.
func (s *Server) termsGate(ctx context.Context, projectID string) (*termslog.Gate, error) {
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if proj == nil {
		return &termslog.Gate{}, nil
	}
	if s.AuthStore == nil {
		// No members to resolve permissions for: the route decides.
		return &termslog.Gate{Unguarded: true}, nil
	}
	return &termslog.Gate{
		Project:   termslog.MemberPermissions(s.AuthStore, proj.WorkspaceID),
		Workspace: termslog.WorkspaceRolePermissions(s.AuthStore, proj.WorkspaceID),
	}, nil
}
