package server

import (
	"context"
	"errors"
	"fmt"
	"sync"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/change"
)

// mcpChangeService builds the change service an agent's change sets on one
// stream go through, for the server MCP. The policy holds the agent to what
// the user it acts for may do on the project, and to the rules every surface
// holds an agent to. landed does what a change set that landed asks of the
// rest of the server.
func (s *Server) mcpChangeService(ctx context.Context, userID, tokenID, projectID, stream string) (*change.Service, func(context.Context, *change.Result), error) {
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	sender, err := s.userSender(ctx, userID, tokenID, proj)
	if err != nil {
		return nil, nil, err
	}
	slug, err := s.addressOf(ctx, proj.WorkspaceID)
	if err != nil {
		return nil, nil, err
	}
	sc := s.newStreamChange(ctx, nil, proj, stream, proj.WorkspaceID, slug, sender)
	return sc.service(), func(ctx context.Context, res *change.Result) { sc.landed(ctx, res) }, nil
}

// userSender is a user as a change set's sender off a request: the
// permissions the user holds on the project, resolved as a request to the
// project's workspace resolves them (resolveCaller) and narrowed by the API
// token tokenID when the user signed in with one. Someone who is no member of
// the workspace may do nothing.
//
// A membership or workspace read that fails is an error, as the workspace
// middleware answers it with 503.
func (s *Server) userSender(ctx context.Context, userID, tokenID string, proj *store.Project) (changeSender, error) {
	sender := changeSender{userID: userID, name: userID}
	if s.AuthStore == nil {
		// A deployment with no auth store holds nobody to permissions.
		sender.allows = func(platauth.Permission, string) bool { return true }
		return sender, nil
	}
	if u, err := s.AuthStore.GetUser(ctx, userID); err == nil && u != nil {
		if u.Name != "" {
			sender.name = u.Name
		} else if u.Email != "" {
			sender.name = u.Email
		}
	}
	who := caller{userID: userID, tokenID: tokenID, path: mcpPath}
	p, err := s.resolveCaller(ctx, who, proj.WorkspaceID, proj.ID)
	switch {
	case scopeUnreadable(ctx, err):
		return changeSender{}, refusal.New(scopeUnreadableMessage)
	case err != nil && !errors.Is(err, principal.ErrNoMember):
		return changeSender{}, fmt.Errorf("resolve the caller's permissions: %w", callerRefusal(ctx, err))
	}
	allows := principalAllows(p)
	sender.allows = allows
	if p.Suspended != 0 {
		var once sync.Once
		sender.allows = func(perm platauth.Permission, locale string) bool {
			if p.Suspended&perm != 0 {
				once.Do(func() { s.recordCallerSuspended(ctx, who, proj.WorkspaceID, proj.ID, perm) })
			}
			return allows(perm, locale)
		}
	}
	return sender, nil
}

// principalAllows is what p may send to a stream: the permission, and for a
// language-scoped one the language.
func principalAllows(p principal.Principal) func(perm platauth.Permission, locale string) bool {
	return func(perm platauth.Permission, locale string) bool {
		return p.Holds(principal.Need{Permission: perm}) &&
			(locale == "" || !perm.LanguageScoped() || p.ReachesLanguage(locale))
	}
}
