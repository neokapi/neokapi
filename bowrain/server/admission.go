package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/voicewrite"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// admitContext appends to a project's log through admission
// (admission.Admit), on one transaction of the content store: every write
// the server's routes make to a project's log goes through it.
func (s *Server) admitContext(ctx context.Context, projectID string, key workspace.ProjectKey, p principal.Principal, batch admission.Batch) (contextop.Judged, error) {
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return contextop.Judged{}, errNoContextTx
	}
	return admitOn(ctx, txs, projectID, key, p, batch)
}

// admitPush is admitContext for what a checkout pushed (admission.AdmitPush).
func (s *Server) admitPush(ctx context.Context, projectID string, key workspace.ProjectKey, p principal.Principal, batch admission.Batch) (judged contextop.Judged, answered []string, err error) {
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return contextop.Judged{}, nil, errNoContextTx
	}
	err = txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) (err error) {
		judged, answered, err = admission.AdmitPush(ctx, tx, p, admission.Project{ID: projectID, Key: key}, batch)
		return err
	})
	return judged, answered, err
}

// errNoContextTx refuses a write to a log whose store offers no transaction
// to judge it on.
var errNoContextTx = errors.New("the content store offers no context transaction to judge the write on")

// admitOn is admitContext on a given store.
func admitOn(ctx context.Context, txs platstore.ContextTxStore, projectID string, key workspace.ProjectKey, p principal.Principal, batch admission.Batch) (contextop.Judged, error) {
	var judged contextop.Judged
	err := txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		var err error
		judged, err = admission.Admit(ctx, tx, p, admission.Project{ID: projectID, Key: key}, batch)
		return err
	})
	return judged, err
}

// pushedOps decodes every operation the segments of a push carry, those the
// project holds included: admission reinstates a held suggestion its pusher
// may make (contextop.Admit).
func pushedOps(batch []platstore.ContextObject, key workspace.ProjectKey) ([]workspace.Op, error) {
	var out []workspace.Op
	for _, obj := range batch {
		if !strings.HasPrefix(obj.Name, workspace.RemoteLogDir) {
			continue
		}
		ops, err := workspace.DecodeSegment(obj.Data, key)
		if err != nil {
			return nil, &contextop.AdmitError{Reason: contextop.RefusedUnreadable, Err: fmt.Errorf("segment %s: %w", obj.Name, err)}
		}
		out = append(out, ops...)
	}
	return out, nil
}

// errDryRun rolls back a judgement made only to answer a request early.
var errDryRun = errors.New("admission judged the write and stored nothing")

// judgeContext judges a write as admitContext would, on a transaction it
// rolls back, so a request whose write is stored later (a push commit, by
// the worker) is answered now with what admission refuses.
func (s *Server) judgeContext(ctx context.Context, projectID string, key workspace.ProjectKey, p principal.Principal, batch admission.Batch) error {
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return errNoContextTx
	}
	err := txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		if _, err := admission.Admit(ctx, tx, p, admission.Project{ID: projectID, Key: key}, batch); err != nil {
			return err
		}
		return errDryRun
	})
	if errors.Is(err, errDryRun) {
		return nil
	}
	return err
}

// otherReviewers lists who reviews besides the owner of a workspace
// (admission.Others). A server with no auth store knows no member.
func (s *Server) otherReviewers() admission.Others {
	if s.AuthStore == nil {
		return nil
	}
	return admission.OthersIn(func(tx platstore.ContextTx) principal.MemberStore {
		members, ok := s.AuthStore.(*auth.PostgresAuthStore)
		if content, same := postgresContentStore(s.ContentStore); ok && same && tx != nil && members.DB() == content.DB() {
			return members.On(tx)
		}
		return s.AuthStore
	})
}

// people answers whether an id is an account (admission.People), as the
// server's readers resolve one (personName). A server with no auth store
// shows no recorded name as an account, so it answers Accounts, or that no
// name is one.
func (s *Server) people() admission.People {
	if s.AuthStore == nil {
		if s.Accounts != nil {
			return s.Accounts
		}
		return func(context.Context, string) (bool, error) { return false, nil }
	}
	return func(ctx context.Context, id string) (bool, error) {
		u, err := s.AuthStore.GetUser(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return u != nil, nil
	}
}

// errNoPrincipal refuses a write whose request resolved no principal on a
// server that resolves principals.
var errNoPrincipal = &contextop.AdmitError{Reason: contextop.RefusedUnattributed}

// errNotEverywhere refuses a write that lands in the whole workspace, by a
// principal whose rights in one of its projects were not read (withLogProjects).
// Judged without them, the write would be measured by the rights they hold where
// the request came in.
var errNotEverywhere = &contextop.AdmitError{Reason: contextop.RefusedUnattributed,
	Err: errors.New("what the member may do in each project of the workspace was not read; try again")}

// judgedEverywhere refuses p for a write that lands in all of projects unless p
// was resolved in each of them. A server without accounts resolves nobody, and
// judges a write by unguardedPrincipal.
func (s *Server) judgedEverywhere(p principal.Principal, projects []voicewrite.Project) error {
	if s.AuthStore == nil {
		return nil
	}
	for _, at := range projects {
		if !p.ResolvedIn(at.ID) {
			return errNotEverywhere
		}
	}
	return nil
}

// admissionPrincipal is the principal a request's writes to a project's log
// are judged by: the one the access middleware resolved. A server with an
// auth store that resolved none refuses the write (errNoPrincipal). Only a
// server configured with no auth store, which resolves nobody, judges such a
// request by unguardedPrincipal.
func (s *Server) admissionPrincipal(c *echo.Context, projectID string) (principal.Principal, error) {
	if p, ok := principalOf(c); ok {
		return p, nil
	}
	if s.AuthStore == nil {
		return unguardedPrincipal(requestActorOf(c), projectID), nil
	}
	return principal.Principal{}, errNoPrincipal
}

// unguardedPrincipal is the principal of a request on a server configured
// with no auth store, for development and tests: no member's permissions
// can be resolved, so the route that accepted the write is all the authority
// there is and the member holds every permission. A tool's write is still a
// tool's, and a claim token's a claim's. No server with an auth store calls
// it.
func unguardedPrincipal(a requestActor, projectID string) principal.Principal {
	if a.Claim != "" {
		return principal.ClaimOf(a.Claim)
	}
	out := principal.Principal{Kind: principal.Person, UserID: a.UserID, Tool: a.Tool, TokenID: a.TokenID,
		ProjectID: projectID, Project: platauth.PermAll, Workspace: platauth.PermAll}
	if a.isTool() {
		out.Kind = principal.Tool
	}
	return out
}

// admissionRefusal answers a write admission refused (*contextop.AdmitError),
// and reports false for any other error.
func admissionRefusal(c *echo.Context, err error) (error, bool) {
	status, resp, ok := admissionRefusalOf(err)
	if !ok {
		return nil, false
	}
	return c.JSON(status, resp), true
}

// admissionRefusalOf is the status and the body of admissionRefusal's answer.
func admissionRefusalOf(err error) (int, ErrorResponse, bool) {
	ae, ok := errors.AsType[*contextop.AdmitError](err)
	if !ok {
		return 0, ErrorResponse{}, false
	}
	status, code := http.StatusForbidden, contextOutsideReachCode
	switch ae.Reason {
	case contextop.RefusedBothChanged:
		if both, ok := errors.AsType[*admission.BothChangedError](err); ok {
			return http.StatusConflict, ErrorResponse{Error: both.Message(), Code: venue.CodeBothChanged}, true
		}
	case contextop.RefusedRouted:
		code = contextPinnedNamespaceCode
	case contextop.RefusedConflict:
		status, code = http.StatusConflict, contextOperationConflictCode
	case contextop.RefusedStale:
		status, code = http.StatusConflict, contextGovernanceMovedCode
	case contextop.RefusedOrder:
		status, code = http.StatusBadRequest, contextOperationOrderCode
	case contextop.RefusedNoWrite, contextop.RefusedUnattributed:
		code = contextNoWriteCode
	case contextop.RefusedActor:
		code = contextForeignActorCode
	}
	return status, ErrorResponse{Error: ae.Error(), Details: ae.Op, Code: code}, true
}

// contextOperationOrderCode answers, with status 400, a chained write whose
// id does not follow the head of its kind or runs ahead of the server's
// clock (contextop.RefusedOrder).
const contextOperationOrderCode = apiclient.ContextOperationOrderCode

// contextForeignActorCode answers, with status 403, a pushed operation
// recorded as another account's work (contextop.RefusedActor).
const contextForeignActorCode = apiclient.ContextForeignActorCode

// contextNoWriteCode answers a write by a principal that may not write to
// the project's context, or by none, with status 403.
const contextNoWriteCode = apiclient.ContextNoWriteCode
