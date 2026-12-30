package server

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/apierror"
	"github.com/neokapi/neokapi/bowrain/billing"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
)

// apiPrefix is what the path of every workspace route starts with. The lists below
// leave it out, as the routes that the agent tools and the gRPC methods declare do.
const apiPrefix = "/api/v1"

// readsWithPost are the routes that read. Each takes what it reads in a request
// body, and it creates and changes nothing in the workspace.
var readsWithPost = map[string]string{
	"POST /:ws/:id/sync/:ref/tree":     "what differs between a checkout and the stream, for a pull",
	"POST /:ws/:id/sync/:ref/wordings": "the wordings of texts, for a pull",

	"POST /projects/:id/sync/:ref/tree":     "what differs between a checkout and the stream, for a pull",
	"POST /projects/:id/sync/:ref/wordings": "the wordings of texts, for a pull",

	"POST /:ws/projects/:id/streams/:stream/changes/read":     "blocks by their ids",
	"POST /:ws/projects/:id/streams/:stream/changes/describe": "what a change set would change",
	"POST /:ws/projects/:id/streams/:stream/changes/history":  "the history of blocks",
	"POST /:ws/projects/:id/streams/:stream/documents/read":   "documents by their addresses",
	"POST /:ws/projects/:id/streams/:stream/passages/read":    "passages by their addresses",

	"POST /:ws/:id/items/:ref/translated":         "a download: the translation in the file of the request",
	"POST /:ws/:id/context/uses":                  "where the content has a wording",
	"POST /:ws/:id/rules/:ref/decide/consequence": "what a decision would change",
	"POST /:ws/:id/actions/:ref/qa-check":         "the checks of a file, without AI",
	"POST /:ws/:id/actions/:ref/qa-check-block":   "the checks of a block, without AI",
	"POST /:ws/:id/voice/:ref/drift-check":        "the trend of the voice scores",
	"POST /:ws/voice-profiles/:id/check":          "the checks of a text, without AI",
	"POST /:ws/voice-profiles/:id/evaluate-rule":  "what a rule would find",
	"POST /:ws/context-scans/check-draft":         "the checks of a draft, without AI",
	"POST /:ws/:id/presence":                      "who has a document open, which is not stored",
	"POST /:ws/billing/preview":                   "the price of a change of the plan",
}

// writesInReadOnly are the changes that a read-only workspace still accepts: a
// person can subscribe, hand the workspace over, leave it, delete it and take
// access away, and settings of their own stay theirs.
var writesInReadOnly = map[string]string{
	"POST /:ws/billing/checkout":        "subscribe",
	"POST /:ws/billing/payments":        "subscribe, and a new card",
	"POST /:ws/billing/payments/finish": "subscribe",
	"POST /:ws/billing/change":          "subscribe again, and change the plan",
	"POST /:ws/billing/cancel":          "cancel the subscription",
	"POST /:ws/billing/keep":            "withdraw a cancellation",
	"POST /:ws/billing/pay":             "pay an open invoice",
	"POST /:ws/billing/portal":          "the billing portal",
	"POST /:ws/billing/withdraw":        "withdraw from a purchase",

	"DELETE /:ws":                       "delete the workspace",
	"DELETE /:ws/members/:uid":          "remove a member, and leave",
	"POST /:ws/members/:uid/hand-over":  "hand the workspace over",
	"DELETE /:ws/invites/:id":           "take an invitation back",
	"DELETE /:ws/tokens/:id":            "take the access of a token away",
	"DELETE /:ws/connectors/:id":        "take the access of a connector away",
	"DELETE /:ws/providers/:id":         "delete a stored key of an AI provider",
	"POST /:ws/notifications/:nid/read": "a person's own notifications",
	"POST /:ws/notifications/read-all":  "a person's own notifications",
	"DELETE /:ws/notifications/:nid":    "a person's own notifications",
	"PUT /:ws/notification-preferences": "a person's own notifications",
	"PUT /:ws/digest-settings":          "a person's own notifications",

	"POST /:ws/projects/:id/recipe-changes/:changeID/applied": "kapi pull records that the checkout has a change of kapi.yaml",
}

// writesWithTooManyEditors are the changes that a workspace accepts beside
// writesInReadOnly while it has more editors than paid seats: who may do what in it. A
// person can take the rights of an editor away and give them to another one. takeSeats
// rejects a change after which there are more editors.
var writesWithTooManyEditors = map[string]string{
	"PUT /:ws/members/:uid/role":            "the role of a member",
	"PUT /:ws/:id/members/:uid":             "the role of a person in a project",
	"DELETE /:ws/:id/members/:uid":          "remove a person from a project",
	"POST /:ws/groups/:gid/members":         "a team can have fewer rights",
	"DELETE /:ws/groups/:gid/members/:uid":  "remove a person from a team",
	"POST /:ws/groups/:gid/bindings":        "the role of a team in a project",
	"DELETE /:ws/groups/:gid/bindings/:bid": "take a role from a team",
	"DELETE /:ws/groups/:gid":               "delete a team",
	"PUT /:ws/roles/:rid":                   "the permissions of a role",
	"DELETE /:ws/roles/:rid":                "delete a role",
	"PUT /:ws/role-overrides/:role":         "the permissions of a workspace role",
	"POST /:ws/deny-rules":                  "take permissions away",
	"DELETE /:ws/deny-rules/:rid":           "a rule for another person in place of it",
}

// getsWithAI are the GET routes that start AI work when the query parameter is
// true. Every other GET route reads.
var getsWithAI = map[string]string{
	"GET /:ws/:id/blocks/:ref/:bid/fix-candidates": "ai",
}

// opensInReadOnly reports whether a read-only workspace serves a route, given as
// the method and the path without apiPrefix. query is the query parameters of the
// request. A route that is on no list is served when it is a GET, so a new route
// that changes something is rejected until somebody puts it on a list.
func opensInReadOnly(route string, query func(name string) string) bool {
	method, _, _ := strings.Cut(route, " ")
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		param, starts := getsWithAI[route]
		if !starts {
			return true
		}
		on, err := strconv.ParseBool(query(param))
		return err != nil || !on
	}
	_, reads := readsWithPost[route]
	_, writes := writesInReadOnly[route]
	return reads || writes
}

// servedDespite reports whether a workspace that is read-only for a reason serves a route
// that is on none of the lists of opensInReadOnly.
func servedDespite(why *billing.ReadOnlyError, route string) bool {
	_, listed := writesWithTooManyEditors[route]
	return listed && why.Reason == billing.ReadOnlyTooManyEditors
}

// noQuery is the query of a call that is no HTTP request.
func noQuery(string) string { return "" }

// paymentOpen reports whether the server sells its plans to everybody: it has a Stripe
// key, and a person opened payment in the settings of the platform. For one workspace,
// the answer is paymentOpenFor.
func (s *Server) paymentOpen() bool {
	return s.StripeClient != nil && s.PlatformConfig != nil && s.PlatformConfig.Payment().Open
}

// sellsCredits reports whether the owner of the workspace with this billing record can
// buy a credit pack.
func (s *Server) sellsCredits(sub *billing.Subscription) bool {
	account := s.accountFor(sub)
	return s.paymentOpenFor(sub) && account != nil && account.creditPriceID != ""
}

// sellsCreditsHere is sellsCredits for the workspace of a request. A record that cannot
// be read is logged, and the response then offers no credits.
func (s *Server) sellsCreditsHere(c *echo.Context) bool {
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	sub, err := s.billingRecord(ctx, wsID)
	if err != nil {
		slog.WarnContext(ctx, "cannot read how a workspace pays", "workspace", wsID, "error", err)
		return false
	}
	return s.sellsCredits(sub)
}

// writeGate is the check whether a workspace may be changed, and nil on a server
// without billing.
func (s *Server) writeGate() *billing.WriteGate {
	store, ok := s.BillingStore.(billing.WriteGateStore)
	if !ok {
		return nil
	}
	return &billing.WriteGate{PaymentOpen: s.paymentOpen, Store: store, CountEditors: s.countOverSeats}
}

// readOnly returns why a workspace may not be changed, or nil when it may. A plan
// that cannot be read is logged and rejects nothing: the caller is work that the
// server starts by itself, and the worker checks again before it uses AI.
func (s *Server) readOnly(ctx context.Context, workspaceID string) *billing.ReadOnlyError {
	why, err := s.writeGate().Check(ctx, workspaceID)
	if err != nil {
		slog.WarnContext(ctx, "cannot read whether a workspace is read-only", "workspace", workspaceID, "error", err)
		return nil
	}
	return why
}

// automationMayRun is the check of the automation engine. An event of a read-only
// workspace runs no action, and none waits for a subscription.
func (s *Server) automationMayRun(ev platev.Event) bool {
	ctx := context.Background() // the event outlives the request that published it
	wsID := ev.WorkspaceID
	if wsID == "" && ev.ProjectID != "" && s.ContentStore != nil {
		if proj, err := s.ContentStore.GetProject(ctx, ev.ProjectID); err == nil && proj != nil {
			wsID = proj.WorkspaceID
		}
	}
	return s.readOnly(ctx, wsID) == nil
}

// WriteGateMiddleware rejects every change in a workspace that is read-only. It is
// the only check of the HTTP API for this: a route is rejected unless it reads or
// is on one of the lists of this file.
//
// The workspace is the one of the path, whose plan the request already read. For
// the routes beneath /projects it is the workspace of the project. A project that
// nobody has claimed is in no workspace, and its content can be pushed.
func (s *Server) WriteGateMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			gate := s.writeGate()
			if gate == nil {
				return next(c)
			}
			route := c.Request().Method + " " + strings.TrimPrefix(c.Path(), apiPrefix)
			if opensInReadOnly(route, c.QueryParam) {
				return next(c)
			}
			ctx := c.Request().Context()
			var why *billing.ReadOnlyError
			if plan, inPath := c.Get("workspace_plan").(string); inPath {
				wsID, _ := c.Get("workspace_id").(string)
				why = gate.CheckPlan(ctx, wsID, billing.Plan(plan))
			} else {
				p, _ := principalOf(c)
				var err error
				if why, err = gate.Check(ctx, p.WorkspaceID); err != nil {
					_ = permissionsUnavailable(c, err)
					return nil
				}
			}
			if why != nil && !servedDespite(why, route) {
				return rejectReadOnly(c, why)
			}
			return next(c)
		}
	}
}

// gateCall is WriteGateMiddleware for a call of the agent tools or of gRPC. route is
// the HTTP route that does the same. A call that no route matches changes something.
// The error is a *billing.ReadOnlyError for a workspace that is read-only, and
// otherwise a read that failed.
func (s *Server) gateCall(ctx context.Context, workspaceID, route string) error {
	if route != "" && opensInReadOnly(route, noQuery) {
		return nil
	}
	why, err := s.writeGate().Check(ctx, workspaceID)
	if err != nil {
		return err
	}
	if why != nil && !servedDespite(why, route) {
		return why
	}
	return nil
}

// rejectReadOnly answers a change in a workspace that is read-only.
func rejectReadOnly(c *echo.Context, why *billing.ReadOnlyError) error {
	return apierror.WriteSentence(c, http.StatusForbidden, apierror.CodeWorkspaceReadOnly, why.Details())
}
