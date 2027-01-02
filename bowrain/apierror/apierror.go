// Package apierror is the single definition of the Bowrain API error envelope.
//
// Every API error response is a JSON object of the form
//
//	{
//	  "error":     "<stable code or existing error string>",  // unchanged wire contract
//	  "message":   "<plain factual English sentence>",        // additive, for humans
//	  "reference": "<request id>",                            // additive, correlation
//	  ...structured detail fields (e.g. "current", "limit")   // unchanged wire contract
//	}
//
// The "error" field keeps its exact historical value for every existing error,
// because clients and tests parse it. "message" and "reference" are additive.
// "reference" reuses the per-request correlation ID minted by
// observe.RequestIDMiddleware. It is the X-Request-ID header value stamped on
// every log line and Sentry event for the request, so one quoted ID drills
// from a user report down to logs.
//
// Handlers in bowrain/server write the envelope through the package-level
// helper (server's apiErr); bowrain/billing's guards call Write directly. The
// server's central Echo HTTPErrorHandler is the backstop that stamps the same
// envelope onto echo.NewHTTPError returns and panics.
package apierror

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
)

// echoSentinels are the predefined errors Echo returns itself: the router's
// 404 and 405, the body limit's 413, and the rest of the set. They carry a
// status but are not *echo.HTTPError values.
var echoSentinels = []error{
	echo.ErrBadRequest,
	echo.ErrUnauthorized,
	echo.ErrForbidden,
	echo.ErrNotFound,
	echo.ErrMethodNotAllowed,
	echo.ErrRequestTimeout,
	echo.ErrStatusRequestEntityTooLarge,
	echo.ErrUnsupportedMediaType,
	echo.ErrTooManyRequests,
	echo.ErrInternalServerError,
	echo.ErrBadGateway,
	echo.ErrServiceUnavailable,
}

// StatusClientClosed is the status recorded for a request whose client ended it
// before the answer. net/http has no name for it, and no client reads it.
const StatusClientClosed = 499

// AsHTTPError returns the HTTP error err carries: the first *echo.HTTPError in
// its chain, or, for one of Echo's predefined errors such as echo.ErrNotFound,
// an *echo.HTTPError with that status and its standard status text as the
// message. It reports false for an error that carries no HTTP status.
func AsHTTPError(err error) (*echo.HTTPError, bool) {
	if he, ok := errors.AsType[*echo.HTTPError](err); ok {
		return he, true
	}
	for _, s := range echoSentinels {
		if errors.Is(err, s) {
			code := echo.StatusCode(s)
			return echo.NewHTTPError(code, http.StatusText(code)), true
		}
	}
	return nil, false
}

// Stable codes for a dependency the platform declined to call because its
// circuit breaker is open. They are distinct from a generic 5xx on purpose: the
// request did not fail, it was not attempted, and the work will succeed once
// the upstream returns, so the UI shows a wait, not a failure.
const (
	// CodeAIUnavailable is the AI/LLM provider being circuit-broken. Detail
	// fields: "dependency", "retry_after_seconds".
	CodeAIUnavailable = "ai_unavailable"
	// CodeDependencyUnavailable is any other circuit-broken upstream (a CMS
	// connector, the forge API, the mail relay). Same detail fields.
	CodeDependencyUnavailable = "dependency_unavailable"
	// CodePushInProgress is a write refused because a push is being applied to
	// its stream and did not end within the time a request waits. Nothing was
	// written. Retry-After says when to send the request again.
	CodePushInProgress = "push_in_progress"
	// CodeContextUnread is a request that depends on what applies to its content
	// (a voice, the terms, where the content is), or on the workspace's own AI
	// provider, when a part of that could not be read. The body contains the
	// part.
	CodeContextUnread = "context_unread"

	// CodeNothingImported is an import of terms that the server could not finish.
	// All of an import is stored or none of it, and none of this one was. The same
	// file can be sent again.
	CodeNothingImported = "nothing_imported"

	// CodeGovernanceMoved is a compare-and-swap failure on a stream's freshness
	// ref: the write asserted the governance component it last observed, and
	// that component had moved. Detail fields: "component", "expected",
	// "actual". Retrying the identical request cannot succeed. The caller has
	// to fetch what moved and decide what to do about it, which is why it is a
	// 409 with its own code rather than a generic rejection.
	CodeGovernanceMoved = "governance_moved"

	// CodeClientTooOld is a request to an endpoint this server retired with the
	// protocol it belonged to. Detail fields: "minimum_version", "install".
	// The route stays registered for exactly this answer: an unrouted path
	// returns the router's bare 404, which tells the operator of an old client
	// nothing about why a push that worked last week stopped. The endpoint a
	// caller reaches for identifies the protocol it speaks, so the server can
	// name the version that fixes it without the client sending one.
	CodeClientTooOld = "client_too_old"

	// CodeWorkspaceReadOnly is a write in a workspace whose trial or subscription
	// has ended (billing.WriteGate). Nothing was written, and a repeated request
	// gets the same answer until the owner subscribes. It is written with
	// WriteSentence, so it is in "code". Detail field: "reason", one
	// of billing.ReadOnlyReason. "joining" is true for a person who accepts an
	// invitation, and who cannot read the workspace yet.
	CodeWorkspaceReadOnly = "workspace_read_only"

	// CodeMemberLimit is a person too many for the plan of a workspace
	// (billing.MemberLimitError). It is written with WriteSentence, so it is in "code".
	// Detail fields: "plan" is the name of the plan, "max_members" its limit, and
	// "members" how many the workspace has. "from" is the time at which that plan
	// starts, when it is planned. "choosing" is true for an owner who wants the plan, and
	// "joining" for a person who accepts an invitation.
	CodeMemberLimit = "member_limit"
)

// RequestID returns the per-request correlation ID set by
// observe.RequestIDMiddleware, or "" when the middleware did not run (tests,
// non-HTTP contexts).
func RequestID(c *echo.Context) string {
	if v, ok := c.Get("request_id").(string); ok {
		return v
	}
	return ""
}

// Write writes the standard error envelope. code goes into "error" verbatim
// (the stable wire contract); the human sentence for "message" comes from
// MessageFor; "reference" is the request's correlation ID. Optional detail
// maps are merged in at the top level, so historical payloads such as
// {"error":"upgrade_required","minimum_plan":"team"} keep their fields
// byte-for-byte while gaining "message" and "reference".
func Write(c *echo.Context, status int, code string, details ...map[string]any) error {
	var detail map[string]any
	if len(details) > 0 {
		detail = details[0]
	}
	body := make(map[string]any, len(detail)+3)
	maps.Copy(body, detail)
	body["error"] = code
	body["message"] = MessageFor(code, detail)
	if ref := RequestID(c); ref != "" {
		body["reference"] = ref
	}
	return c.JSON(status, body)
}

// WriteSentence writes the envelope for a person: "error" and "message" are the
// sentence, and the stable code is in "code". The released phone app and other
// clients show "error" for a code that they do not have a text for.
func WriteSentence(c *echo.Context, status int, code string, detail map[string]any) error {
	body := make(map[string]any, len(detail)+4)
	maps.Copy(body, detail)
	sentence := MessageFor(code, detail)
	body["error"], body["message"], body["code"] = sentence, sentence, code
	if ref := RequestID(c); ref != "" {
		body["reference"] = ref
	}
	return c.JSON(status, body)
}

// lacksPermission is the sentence for a caller whose role does not hold the
// permission a request takes.
const lacksPermission = "Your role does not include this. Ask a workspace admin for access."

// messages maps a stable error code (or, for handlers whose historical
// "error" value is itself a sentence, that exact string) to the human
// sentence served in "message". Each code's message is defined once, here.
var messages = map[string]string{
	// Auth and onboarding.
	"not authenticated":                     "You are not signed in. Sign in and try again.",
	"signups are currently closed":          "New signups are currently closed on this server.",
	"invalid_grant":                         "The device code is invalid or has expired. Start the sign-in again.",
	"authorization_pending":                 "The sign-in has not been approved in the browser yet.",
	"slug is required":                      "A workspace URL (slug) is required.",
	"name is required":                      "A name is required.",
	"slug is already in use":                "That workspace URL is already taken. Choose a different one.",
	"slug is reserved from a recent rename": "That workspace URL was recently in use and is temporarily reserved. Choose a different one.",
	"that email is already in use":          "That email address is already in use by another account.",
	"user not found":                        "The user account could not be found.",

	// Permissions. A refusal that names what was refused (a language, an
	// action) is a sentence of its own and has no entry here.
	"insufficient permissions":           lacksPermission,
	"insufficient project permissions":   lacksPermission,
	"insufficient workspace permissions": lacksPermission,

	// Our own sign-in page.
	"sign_in_page_off":      "People sign in on another page here. Start the sign-in again.",
	"sign_in_ended":         "This sign-in has ended. Start it again.",
	"wrong_code":            "That code is not right. Check the newest email from us, or get a new code.",
	"code_expired":          "That code has expired. Get a new one.",
	"too_many_wrong_codes":  "There were too many wrong codes. Start the sign-in again.",
	"too_many_codes":        "There were too many codes for this address. Try again later.",
	"too_many_tries":        "There were too many tries. Try again later.",
	"code_not_sent":         "The code could not be sent. Try again.",
	"passkey_rejected":      "The passkey did not work. Get a code by email instead.",
	"invalid email address": "Enter an email address, such as ada@example.com.",

	// Step-up / passkeys.
	"elevation_required":                   "This action requires a recent security verification. Verify again to continue.",
	"wrong_email_code":                     "That code is not the one from the email. Enter it again.",
	"email_not_changed":                    "The sign-in service did not take the new address. Go on signing in with the old one.",
	"email_change_ended":                   "The code is no longer valid. Change your address again to get a new one.",
	"email_link_ended":                     "The link is no longer valid. Change your address again to get a new one.",
	"too_many_email_codes":                 "There were too many tries. Try again later.",
	"account_console_required":             "Passkeys for this account are managed in the identity provider's account console.",
	"passkey management is not configured": "Passkey management is not configured on this server.",

	// Claim.
	"claim_token is required":                       "A claim token is required.",
	"name and default_source_language are required": "A project name and a default source language are required.",
	"invalid claim token":                           "This claim is not valid. The project may have been claimed or deleted already.",
	"claim token expired":                           "This claim has expired.",
	"no personal workspace found":                   "You have no personal workspace to claim the project into.",
	"project_claim_failed":                          "The project could not be claimed just now. The claim still works, so try again.",
	"project_claimed_by_another":                    "Someone else has claimed this project. Ask them to add you to it.",

	// GitHub App setup.
	"the server has no GitHub App configured":         "This server has no GitHub App configured, so GitHub setup is unavailable.",
	"installation id must be numeric":                 "The GitHub installation id in the URL must be numeric.",
	"the installation does not cover that repository": "The GitHub App installation does not include that repository. Grant the app access to it on GitHub and try again.",
	"repository and project_id are required":          "A repository and a project are required.",
	"installation not found":                          "That GitHub installation is not connected to this workspace. Install the app from this workspace to connect it.",
	"the GitHub setup link is no longer valid":        "This GitHub setup link has expired. Start the install again from this workspace.",

	// The translated copy of an uploaded file. The screen that asks for it says
	// how many texts are meant.
	"nothing_translated":     "No translation of this document is ready to go out in that language yet.",
	"file_differs":           "This file does not have the same blocks as the document.",
	"file_unreadable":        "This file could not be read. Choose the file the document was uploaded from.",
	"file_unwritable":        "The translations could not be written into this file. Its structure does not allow them.",
	"file_only_read":         "Bowrain reads files of this kind and can't write them.",
	"file_in_other_language": "This file already has translations into another language.",

	// Workspace resolution. A lookup that could not be completed is not the
	// same as a workspace that is not there, and the sentence says so: the
	// client is told to retry rather than told its workspace is gone.
	"workspace_lookup_failed":    "The workspace could not be looked up just now. This is temporary, so try again.",
	"permissions_lookup_failed":  "Your permissions could not be read just now. This is temporary, so try again.",
	"stream_lookup_failed":       "The stream could not be read just now. This is temporary, so try again.",
	"source_owner_lookup_failed": "Where this source is edited could not be read just now. This is temporary, so try again.",
	"claim_lookup_failed":        "The claim token could not be checked just now. This is temporary, so try again.",
	// A stored grant that does not parse stays refused until someone repairs
	// it, so this sentence names who can, rather than suggesting a retry.
	"already_owner":                "This member is already an owner of the workspace.",
	"permissions_scope_unreadable": "Your stored access to this project can't be read. A workspace admin must repair your project membership before you can continue.",

	// Server components not configured.
	"auth not configured":          "Authentication is not configured on this server.",
	"store not configured":         "The server's data store is not configured.",
	"content store not configured": "The server's content store is not configured.",
	"voice not configured":         "Voice features are not configured on this server.",
	"voice profile not found":      "The voice profile could not be found.",
}

// MessageFor returns the human sentence for a stable error code. Codes whose
// sentence embeds detail values (limits, plans, reset times) are formatted
// here; everything else resolves through the messages table. Unknown codes
// fall back to the code string itself, so "message" is always present.
func MessageFor(code string, details map[string]any) string {
	switch code {
	case CodeContextUnread:
		part := "What applies to this content"
		if p, ok := details["part"].(string); ok && p != "" {
			part = strings.ToUpper(p[:1]) + p[1:]
		}
		return part + " could not be read just now. Try again."
	case "upgrade_required":
		if p, ok := details["minimum_plan"]; ok {
			return fmt.Sprintf("This workspace's plan does not include this feature; it requires the %v plan or higher.", p)
		}
		return "This workspace's plan does not include this feature."
	case CodeWorkspaceReadOnly:
		if details["joining"] == true {
			return readOnlyMessage(details)
		}
		return readOnlyMessage(details) + " You can still read and export everything."
	case CodeMemberLimit:
		return memberLimitMessage(details)
	case "credits_exhausted":
		text := "This workspace has no AI credits left."
		if at, ok := details["resets_at"]; ok {
			text += fmt.Sprintf(" The next ones come at %v.", at)
		}
		if can, _ := details["can_buy"].(bool); can {
			text += " The owner can get more on the Billing page."
		}
		return text
	case CodeAIUnavailable:
		if s, ok := details["retry_after_seconds"]; ok {
			return fmt.Sprintf("The AI service is temporarily unavailable. This work is queued and will be retried automatically in about %v seconds.", s)
		}
		return "The AI service is temporarily unavailable. This work is queued and will be retried automatically."
	case CodeDependencyUnavailable:
		if d, ok := details["dependency"]; ok {
			return fmt.Sprintf("The %v service is temporarily unavailable. This work is queued and will be retried automatically.", d)
		}
		return "An external service is temporarily unavailable. This work is queued and will be retried automatically."
	case CodeClientTooOld:
		if v, ok := details["minimum_version"]; ok {
			return fmt.Sprintf("This server needs kapi-bowrain %v or newer; the plugin sending this request is older. Install it with: %v",
				v, detailOr(details, "install", "kapi plugins install --channel beta bowrain"))
		}
		return "This server needs a newer kapi-bowrain plugin than the one sending this request."
	case "workspace_moved":
		return fmt.Sprintf("This workspace is now at %q. Put the new address in server.url of kapi.yaml.", detailOr(details, "address", ""))
	case "wordings_pending":
		return "The server is still reading the project's translations. Ask again in a moment."
	case CodeNothingImported:
		return "The import stopped because of an error on the server, and nothing of the file was imported. Import it again. If it stops again, quote the reference when you report it."
	case CodePushInProgress:
		return "A push is being applied to this stream. Nothing more was saved. Try again in a moment."
	case CodeGovernanceMoved:
		if component, ok := details["component"]; ok {
			return fmt.Sprintf("The project's %v moved on the server since this client last looked. Pull first, then send this again.", component)
		}
		return "Governance moved on the server since this client last looked. Pull first, then send this again."
	}
	if strings.HasPrefix(code, "rate limit exceeded") {
		// The throttles keep their historical "error" sentence, which clients
		// match by prefix; the counts it names vary with the route.
		if pm, ok := details["per_minute"]; ok {
			return fmt.Sprintf("This project has had too many pushes: at most %v a minute, after a burst of %v. Wait %v seconds and push again.",
				pm, detailOr(details, "burst", pm), detailOr(details, "retry_after_seconds", 60))
		}
		return fmt.Sprintf("Too many requests from this client. Wait %v seconds and try again.", detailOr(details, "retry_after_seconds", 60))
	}
	if m, ok := messages[code]; ok {
		return m
	}
	return code
}

// memberLimitMessage is why a person cannot be in a workspace, and what its owner can do.
func memberLimitMessage(details map[string]any) string {
	if details["joining"] == true {
		return "Nobody else can join this workspace now. Ask its owner about it."
	}
	plan := fmt.Sprintf("%v is for %v people", detailOr(details, "plan", "This plan"), details["max_members"])
	if details["max_members"] == 1 {
		plan = fmt.Sprintf("%v is for one person", detailOr(details, "plan", "This plan"))
	}
	if details["choosing"] == true {
		return fmt.Sprintf("%s, and this workspace has %v members. Remove members first.", plan, details["members"])
	}
	if from, ok := details["from"].(time.Time); ok {
		return fmt.Sprintf("%s, and this workspace moves to it on %s. Its owner can undo that on the Billing page, and then more people can join.", plan, from.Format("January 2, 2006"))
	}
	return plan + ". More people can join after the owner moves the workspace to a higher plan on the Billing page."
}

// readOnlyMessage is why a workspace is read-only, and what its owner can do.
func readOnlyMessage(details map[string]any) string {
	switch details["reason"] {
	case "trial_offered":
		return "The trial of this workspace has not started. The owner can start it under Settings, Billing."
	case "trial_ended":
		return "The trial of this workspace has ended. The owner can subscribe under Settings, Billing."
	case "subscription_ended":
		return "The subscription of this workspace has ended. The owner can subscribe again under Settings, Billing."
	case "payment_failed":
		return "The last payment for this workspace failed. The owner can pay the open invoice under Settings, Billing."
	default:
		return "This workspace has no subscription. The owner can subscribe under Settings, Billing."
	}
}

// detailOr returns details[key] when present, else the fallback.
func detailOr(details map[string]any, key string, fallback any) any {
	if v, ok := details[key]; ok {
		return v
	}
	return fallback
}
