package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/apierror"
	"github.com/neokapi/neokapi/bowrain/billing"
)

// roomFor returns a *billing.MemberLimitError when nobody else can join a workspace with
// its plan. A lower plan that is planned counts already, because nobody loses access when
// it starts. A workspace without a billing record has no limit.
func (s *Server) roomFor(ctx context.Context, wsID string) error {
	sub, err := s.billingRecord(ctx, wsID)
	if err != nil {
		return fmt.Errorf("read the workspace's plan: %w", err)
	}
	if sub == nil {
		return nil
	}
	limit := sub.MemberLimit()
	if limit == nil {
		return nil
	}
	members, err := s.AuthStore.ListMembers(ctx, wsID)
	if err != nil {
		return fmt.Errorf("count the members: %w", err)
	}
	if limit.Members = len(members); limit.Members < limit.Max {
		return nil
	}
	return limit
}

// holdRoom is roomFor for a person who joins now. The plan of the workspace stays as it
// is until the caller has added the person and calls joined, so two people do not take the
// last place, and nobody joins while the owner moves to a smaller plan.
func (s *Server) holdRoom(ctx context.Context, wsID string) (joined func(), err error) {
	if s.BillingStore == nil {
		return func() {}, nil
	}
	unlock, err := s.BillingStore.LockBilling(ctx, wsID)
	if err != nil {
		return nil, err
	}
	if err := s.roomFor(ctx, wsID); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// fits returns a *billing.MemberLimitError for a plan that has room for fewer people than
// the workspace has.
func (s *Server) fits(ctx context.Context, wsID string, plan billing.Plan) error {
	spec := plan.Spec()
	if spec.MaxMembers == billing.Unlimited || s.AuthStore == nil {
		return nil
	}
	members, err := s.AuthStore.ListMembers(ctx, wsID)
	if err != nil {
		return fmt.Errorf("count the members: %w", err)
	}
	if len(members) <= spec.MaxMembers {
		return nil
	}
	return &billing.MemberLimitError{Plan: plan, Max: spec.MaxMembers, Members: len(members), Choosing: true}
}

// fitsPlan is fits for a request: it writes the response, and the caller returns its
// error.
func (s *Server) fitsPlan(c *echo.Context, wsID string, plan billing.Plan) error {
	return limitWritten(c, s.fits(c.Request().Context(), wsID, plan))
}

// writeMemberLimit writes the response for a person too many. joining is true for a person
// who accepts an invitation.
func writeMemberLimit(c *echo.Context, limit *billing.MemberLimitError, joining bool) error {
	details := limit.Details()
	if joining {
		details["joining"] = true
	}
	return apierror.WriteSentence(c, http.StatusConflict, apierror.CodeMemberLimit, details)
}

// requireRoom writes the response for a workspace that nobody else can join, and the caller
// returns its error.
func (s *Server) requireRoom(c *echo.Context, wsID string) error {
	return limitWritten(c, s.roomFor(c.Request().Context(), wsID))
}

// limitWritten writes the response for the error of roomFor, holdRoom or fits, and returns
// nil when there is none.
func limitWritten(c *echo.Context, err error) error {
	if limit, ok := errors.AsType[*billing.MemberLimitError](err); ok {
		return answered(writeMemberLimit(c, limit, false))
	}
	if err != nil {
		return answered(serverErr(c, err))
	}
	return nil
}
