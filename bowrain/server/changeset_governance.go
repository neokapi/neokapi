package server

import (
	"context"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
)

// This file holds the two rules that decide who may author and who may review a
// governed change-set. In the common one-person case an AI authors and pushes
// through CI, and the owner of the workspace reviews it. A change-set a person
// wrote still needs a second reviewer wherever one exists.
//
//   - authorIdentity separates the author of a change from the account that
//     carried it. A push mediated by the loop is authored by the machine.
//   - soloReviewOverride lets the owner review their own work when nobody
//     else in the workspace may review, and the record says so.

// ---------------------------------------------------------------------------
// Authorship
// ---------------------------------------------------------------------------

// authorIdentity is the identity that work created on this request is recorded
// against.
//
// For a session or a personal API token this is the user ID. For a tool
// token it is "tool/<name>": the tool, not the member who issued its token.
//
// Authorization is deliberately not routed through here: every permission check
// still reads user_id. A tool can do no more than its issuer can. The
// only thing that moves is the name on the work, and the consequence that
// matters is that the issuer is not the author, so the issuer can review it.
func authorIdentity(c *echo.Context) string {
	if machine, _ := c.Get("author_identity").(string); machine != "" {
		return machine
	}
	actor, _ := c.Get("user_id").(string)
	return actor
}

// onBehalfOf names the accountable person when the request's author is a
// machine, and is empty otherwise. It is what keeps a machine identity from
// being an anonymous one: every machine-authored record can be traced back to
// the human who minted the token.
func onBehalfOf(c *echo.Context) string {
	if machine, _ := c.Get("author_identity").(string); machine == "" {
		return ""
	}
	actor, _ := c.Get("user_id").(string)
	return actor
}

// ---------------------------------------------------------------------------
// The solo-reviewer override
// ---------------------------------------------------------------------------

// reviewPermission is the permission a workspace member must hold to review a
// governed change-set. It is the same gate HandleApproveChangeSet applies to
// the caller, so "eligible reviewer" means the same thing on both sides of the
// question.
const reviewPermission = platauth.PermManageVoice

// soloReviewOverride reports whether actor may review their own change-set
// because there is nobody else in the workspace who could.
//
// Both conditions must hold:
//
//   - actor is the workspace owner. A member who happens to be alone on a
//     permission list does not get to self-approve; the override is the owner's
//     to exercise, because the owner is who the workspace ultimately answers
//     for.
//   - no other member of the workspace holds the review permission. Once a
//     second eligible reviewer exists the override is gone entirely, and it
//     is checked on every attempt rather than cached.
//
// It fails closed. No auth store, an unreadable membership list, an unknown
// workspace: no override, and the ordinary separation-of-duties refusal stands.
// Deny rules are not consulted either. That can only overcount eligible
// reviewers, and an overcount withholds the override.
func (s *Server) soloReviewOverride(ctx context.Context, wsID, actor string, cs *knowledge.ChangeSet) bool {
	if s.AuthStore == nil || wsID == "" || actor == "" || cs == nil {
		return false
	}
	// Only ever relevant to a self-review. A machine-authored change-set never
	// reaches here: its author is "tool/<name>", which no user ID equals.
	if actor != cs.CreatedBy {
		return false
	}
	return s.soleReviewer(ctx, wsID, actor)
}

// soleReviewer reports whether actor owns the workspace and no other member
// holds the review permission, which is when the owner may review their own
// work. It fails closed, as soloReviewOverride describes.
func (s *Server) soleReviewer(ctx context.Context, wsID, actor string) bool {
	return auth.SoleReviewer(ctx, s.AuthStore, wsID, actor, reviewPermission)
}
