package server

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

// LedgerMember is who writes to a project's context ledger: the member, the
// permissions the request resolved for them, and the coordinates their grants
// reach.
type LedgerMember struct {
	UserID      string
	Permissions platauth.Permission
	Reach       platauth.CoordinateReach
	// Tool is set when the member writes through a tool token: the tool's
	// name, and TokenID the token's id. UserID is then the member who issued
	// the token.
	Tool    string
	TokenID string
	// Claim is set when a claim token authenticated the request: the
	// unclaimed project it claims. UserID is then empty.
	Claim string
	// Principal is the request's principal, when one was resolved. What the
	// member writes is judged by it (admission.Admit).
	Principal *principal.Principal
}

// without is the member narrowed to hold none of perm, on the project, in
// the workspace or on any other project: what it writes is then judged by
// admission as from a reader who may not make a decision perm governs, so a
// governed write stands as a suggestion. It only ever narrows.
func (m LedgerMember) without(perm platauth.Permission) LedgerMember {
	m.Permissions &^= perm
	if m.Principal != nil {
		p := m.Principal.Without(perm)
		m.Principal = &p
	}
	return m
}

// admissionPrincipal is the principal what the member writes to projectID is
// judged by: the request's own, or one holding the member's permissions on
// the project and in the workspace.
func (m LedgerMember) admissionPrincipal(projectID string) principal.Principal {
	if m.Principal != nil {
		return *m.Principal
	}
	p := principal.Principal{Kind: principal.Person, UserID: m.UserID, Tool: m.Tool, TokenID: m.TokenID,
		ProjectID: projectID, Project: m.Permissions, Workspace: m.Permissions, Coordinates: m.Reach}
	switch {
	case m.Claim != "":
		p = principal.ClaimOf(m.Claim)
	case m.Tool != "":
		p.Kind = principal.Tool
	}
	return p
}

// ledgerMemberOf reads the request's principal as a ledger member: the
// member, the tool when a tool token authenticated it, the claim when a claim
// token did, and what the principal may do on the project.
//
// On a server configured with no auth store the principal is
// unguardedPrincipal. On any other server a request that resolved none
// carries no principal and no permission, so admission refuses what it
// writes.
func (s *Server) ledgerMemberOf(c *echo.Context) LedgerMember {
	a := requestActorOf(c)
	p, ok := principalOf(c)
	if !ok && s.AuthStore == nil {
		p, ok = unguardedPrincipal(a, c.Param("id")), true
	}
	m := LedgerMember{UserID: a.UserID, Permissions: p.Project, Reach: p.Coordinates, Tool: a.Tool, TokenID: a.TokenID, Claim: a.Claim}
	if ok {
		m.Principal = &p
	}
	return m
}

// memberEverywhere is member, who sent the request, with what they hold on each
// project of the workspace. An answer to a suggested voice lands in all of them,
// and an answer to a suggestion that a change waits to settle decides that change
// too, wherever it applies. A non-nil error means the answer has been written.
func (s *Server) memberEverywhere(c *echo.Context, member LedgerMember) (LedgerMember, error) {
	if member.Principal == nil {
		return member, nil
	}
	p, err := s.withLogProjects(c, *member.Principal)
	if err != nil {
		return member, err
	}
	member.Principal = &p
	return member, nil
}

// ErrOutsideReach reports a context operation that governs a point the
// member's grants do not reach, or that the member's permissions do not
// cover.
var ErrOutsideReach = errors.New("the operation governs a point outside the coordinates you hold")

// describePoint renders a point as the scope grammar writes it.
func describePoint(p platauth.CoordinateFilter) string {
	if len(p) == 0 {
		return "the whole project"
	}
	return p.String()
}

// describeReach renders a reach as the scope grammar writes each filter.
func describeReach(r platauth.CoordinateReach) string {
	parts := make([]string, 0, len(r))
	for _, f := range r {
		parts = append(parts, f.String())
	}
	slices.Sort(parts)
	return strings.Join(parts, "; ")
}

// governingPermission is the permission keeping or dropping a suggestion
// about a subject of kind needs (termslog.SubjectPermission), and for a
// suggestion with no subject, what the registry says a keep of one needs. A
// subject kind the registry does not declare needs every governing
// permission at once.
func governingPermission(kind optypes.SubjectKind) platauth.Permission {
	if p, ok := termslog.SubjectPermission(kind); ok {
		return p
	}
	if kind == optypes.SubjectNone {
		if rule, err := contextop.RuleOf(contextop.OpKindPrefix + string(contextop.KindKeep)); err == nil {
			if p, ok := termslog.NeedPermission(rule.NoSubject); ok {
				return p
			}
		}
	}
	return governingPermissions
}

// governingPermissions is every permission a governing operation can need. A
// member holding all of them over an unbounded reach may record any decision.
const governingPermissions = platauth.PermManageTerms | platauth.PermManageVoice | platauth.PermManageMemory

// checkPushObjects refuses a blob or a checkpoint from a pusher without
// PermManageTerms, by the rule checkPushContent states.
func checkPushObjects(member LedgerMember, batch []platstore.ContextObject) error {
	if member.Permissions.Has(platauth.PermManageTerms) {
		return nil
	}
	for _, obj := range batch {
		if !strings.HasPrefix(obj.Name, workspace.RemoteLogDir) {
			return &PushContentError{Object: obj.Name}
		}
	}
	return nil
}

// PushContentError names an object or an operation a pusher may not push.
type PushContentError struct {
	Object string
	Op     string
	OpKind string
	// Permission is the permission the operation needs, for one the pusher
	// lacks it for.
	Permission platauth.Permission
	// Unknown is set for a kind the registry does not list, and System for
	// one only the server records.
	Unknown, System bool
}

func (e *PushContentError) Error() string {
	switch {
	case e.Object != "":
		return fmt.Sprintf("object %s needs the %s permission", e.Object, platauth.PermManageTerms)
	case e.Unknown:
		return fmt.Sprintf("operation %s has the kind %q, which is not one a project's context holds", workspace.ShortOpID(e.Op), e.OpKind)
	case e.System:
		return fmt.Sprintf("operation %s (%s) is one only the server records", workspace.ShortOpID(e.Op), e.OpKind)
	}
	return fmt.Sprintf("operation %s (%s) writes a store and needs the %s permission",
		workspace.ShortOpID(e.Op), e.OpKind, e.Permission)
}

// Is reports ErrOutsideReach.
func (e *PushContentError) Is(target error) bool { return target == ErrOutsideReach }
