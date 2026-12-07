package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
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
}

// pusher is the stamp the segments the member writes carry.
func (m LedgerMember) pusher() platstore.Pusher {
	return platstore.Pusher{UserID: m.UserID, Tool: m.Tool, TokenID: m.TokenID, Claim: m.Claim}
}

// ledgerMemberOf reads the request's principal as a ledger member: the
// member, the tool when a tool token authenticated it, the claim when a claim
// token did, and what the principal may do on the project.
func ledgerMemberOf(c *echo.Context) LedgerMember {
	a := requestActorOf(c)
	p, _ := principalOf(c)
	return LedgerMember{UserID: a.UserID, Permissions: p.Project, Reach: p.Coordinates, Tool: a.Tool, TokenID: a.TokenID, Claim: a.Claim}
}

// ErrOutsideReach reports a context operation that governs a point the
// member's grants do not reach, or that the member's permissions do not
// cover. The error is a *ReachError.
var ErrOutsideReach = errors.New("the operation governs a point outside the coordinates you hold")

// ReachError names the operation refused and why.
type ReachError struct {
	Kind  contextop.Kind
	ID    string
	Point platauth.CoordinateFilter
	Reach platauth.CoordinateReach
	// Permission is set when the member lacks the permission the kind needs,
	// rather than the reach.
	Permission platauth.Permission
	// Target is set when the operation acts on one the log does not hold, so
	// the point it governs cannot be read.
	Target string
	// Declared and Held are set when the operation declares a subject kind
	// other than the one the operation it acts on holds.
	Declared, Held contextop.SubjectKind
	// Why is set when what the operation is about cannot be read for any
	// other reason (contextop.UnreadableError).
	Why string
}

func (e *ReachError) Error() string {
	if e.Permission != 0 {
		return fmt.Sprintf("context operation %s (%s) needs the %s permission", workspace.ShortOpID(e.ID), e.Kind, e.Permission)
	}
	if e.Declared != "" {
		return fmt.Sprintf("context operation %s (%s) declares a %s subject, and the operation it acts on holds a %s subject",
			workspace.ShortOpID(e.ID), e.Kind, e.Declared, describeSubjectKind(e.Held))
	}
	if e.Target != "" {
		return fmt.Sprintf("context operation %s (%s) acts on operation %s, which the project's context does not hold",
			workspace.ShortOpID(e.ID), e.Kind, workspace.ShortOpID(e.Target))
	}
	if e.Why != "" {
		return fmt.Sprintf("context operation %s (%s) is refused: %s", workspace.ShortOpID(e.ID), e.Kind, e.Why)
	}
	return fmt.Sprintf("context operation %s (%s) governs %s, outside the coordinates you hold (%s)",
		workspace.ShortOpID(e.ID), e.Kind, describePoint(e.Point), describeReach(e.Reach))
}

// Is reports ErrOutsideReach.
func (e *ReachError) Is(target error) bool { return target == ErrOutsideReach }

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

// governingContext returns the context kind of an operation that
// establishes, changes or sets aside what governs content, by the kind
// registry (contextop.RuleOf). ok is false for any other operation.
func governingContext(op workspace.Op) (contextop.Kind, bool) {
	rule, err := contextop.RuleOf(op.Kind)
	if err != nil || !rule.Context() || !rule.Governs() {
		return "", false
	}
	return contextop.Kind(strings.TrimPrefix(op.Kind, contextop.OpKindPrefix)), true
}

// governingPermission is the permission keeping or dropping a suggestion
// about a subject of kind needs (termslog.SubjectPermission), and for a
// suggestion with no subject, what the registry says a keep of one needs. A
// subject kind the registry does not declare needs every governing
// permission at once.
func governingPermission(kind contextop.SubjectKind) platauth.Permission {
	if p, ok := termslog.SubjectPermission(kind); ok {
		return p
	}
	if kind == contextop.SubjectNone {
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

// subjectKindOf returns the subject kind a context operation decides about
// (contextop.SubjectOf). One whose subject cannot be read is refused with a
// *ReachError naming why.
func subjectKindOf(op workspace.Op, kind contextop.Kind, byID map[string]workspace.Op) (contextop.SubjectKind, error) {
	subject, err := contextop.SubjectOf(op, byID)
	if err != nil {
		return "", reachErrorOf(op, kind, err)
	}
	return subject, nil
}

// reachErrorOf renders a refusal of the kind registry as a *ReachError.
func reachErrorOf(op workspace.Op, kind contextop.Kind, err error) error {
	if u, ok := errors.AsType[*contextop.UnreadableError](err); ok {
		return &ReachError{Kind: kind, ID: op.ID, Target: u.Target, Declared: u.Declared, Held: u.Held, Why: u.Why}
	}
	return &ReachError{Kind: kind, ID: op.ID, Why: err.Error()}
}

// subjectOf reads the subject kind and the target a context operation's
// payload carries, for a reader that only counts what an operation is about.
func subjectOf(op workspace.Op) (kind contextop.SubjectKind, target string) {
	var body struct {
		Subject struct {
			Kind contextop.SubjectKind `json:"kind"`
		} `json:"subject"`
		Target string `json:"target"`
	}
	if len(op.Payload) > 0 {
		_ = json.Unmarshal(op.Payload, &body)
	}
	return body.Subject.Kind, body.Target
}

// checkReach refuses a context operation that governs a point outside the
// member's reach. An operation that acts on another (a keep, a drop) governs
// the point of the operation it names, looked up in byID, and its own
// coordinates when it carries any; a widening governs the point it widens to
// even when that is the whole project. Any other operation governs its own
// coordinates, and one with none governs the whole project, which only an
// unbounded reach covers.
func checkReach(ctx context.Context, member LedgerMember, op workspace.Op, byID map[string]workspace.Op) error {
	if err := checkPermission(member, op, byID); err != nil {
		return err
	}
	return checkPoints(ctx, member, op, byID)
}

// checkPermission refuses a governing context operation whose subject needs a
// permission the member lacks (termslog.OpPermission), and one whose subject
// cannot be read. It runs for every operation, whatever the member's reach.
func checkPermission(member LedgerMember, op workspace.Op, byID map[string]workspace.Op) error {
	kind, ok := governingContext(op)
	if !ok {
		return nil
	}
	need, err := termslog.OpPermission(op, byID)
	if err != nil {
		return reachErrorOf(op, kind, err)
	}
	if !member.Permissions.Has(need) {
		return &ReachError{Kind: kind, ID: op.ID, Permission: need}
	}
	return nil
}

// checkPoints refuses a governing context operation at a point outside the
// member's reach, as checkReach describes.
func checkPoints(ctx context.Context, member LedgerMember, op workspace.Op, byID map[string]workspace.Op) error {
	kind, ok := governingContext(op)
	if !ok {
		return nil
	}
	if kind == contextop.KindEstablish && followsFromLog(ctx, op, byID) {
		return nil
	}
	own, target := scopeOf(op)
	var points []map[string]string
	if target == "" || len(own) > 0 || kind == contextop.KindWiden {
		points = append(points, own)
	}
	if target != "" {
		t, ok := byID[target]
		if !ok {
			// An operation the log does not hold has no point to read, so
			// what acts on it is refused rather than let through.
			return &ReachError{Kind: kind, ID: op.ID, Reach: member.Reach, Target: target}
		}
		at, _ := scopeOf(t)
		points = append(points, at)
	}
	if len(points) == 0 {
		points = append(points, nil)
	}
	if member.Reach.Unconstrained() {
		return nil
	}
	for _, point := range points {
		if !member.Reach.Reaches(point) {
			return &ReachError{Kind: kind, ID: op.ID, Point: point, Reach: member.Reach}
		}
	}
	return nil
}

// scopeOf reads the coordinates and the target a context operation's payload
// carries.
func scopeOf(op workspace.Op) (coordinates map[string]string, target string) {
	var body struct {
		Scope struct {
			Coordinates map[string]string `json:"coordinates"`
		} `json:"scope"`
		Target string `json:"target"`
	}
	if len(op.Payload) > 0 {
		_ = json.Unmarshal(op.Payload, &body)
	}
	return body.Scope.Coordinates, body.Target
}

// followsFromLog reports whether an establish operation is one settling
// records over the operations byID holds. Settling (contextop.Ledger.Settle)
// runs over those whose id sorts below op's, under the policy in force, and
// op is accepted only when settling records an establishment with its content
// address and its payload byte for byte: target, evidence, scope and actor.
// Settling follows from the log rather than from anyone's reach, so such an
// establishment is accepted at any point. One that settling would not record,
// whatever address it claims, is checked as any decision is.
func followsFromLog(ctx context.Context, op workspace.Op, byID map[string]workspace.Op) bool {
	log := &settleLog{}
	for id, held := range byID {
		// Settling records an operation with an id above every one it
		// read, so only the operations below the establishment's id were
		// its evidence; a signal recorded after it changes nothing.
		if id < op.ID {
			log.ops = append(log.ops, held)
		}
	}
	slices.SortFunc(log.ops, func(a, b workspace.Op) int { return strings.Compare(a.ID, b.ID) })
	for i := range log.ops {
		log.ops[i].Seq = int64(i + 1)
	}
	if _, err := contextop.NewLedger(log, contextop.PersonDecides).Settle(ctx, contextop.Filter{}); err != nil {
		return false
	}
	for _, rec := range log.recorded {
		if rec.Address == op.Address && compactJSON(rec.Payload) == compactJSON(op.Payload) {
			return true
		}
	}
	return false
}

// settleLog is a log settling reads and records into without writing
// anything: what it records is kept apart, for followsFromLog to compare.
type settleLog struct {
	ops      []workspace.Op
	recorded []workspace.Op
}

func (l *settleLog) Select(_ context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	out := []workspace.Op{}
	for _, op := range l.ops {
		if op.Seq <= q.After ||
			(q.KindPrefix != "" && !strings.HasPrefix(op.Kind, q.KindPrefix)) ||
			(q.Project != "" && op.Project != q.Project) ||
			(q.Subject != "" && op.Subject != q.Subject) {
			continue
		}
		out = append(out, op)
	}
	return out, nil
}

func (l *settleLog) Record(_ context.Context, ops ...workspace.Op) ([]workspace.Op, error) {
	out := make([]workspace.Op, len(ops))
	for i, op := range ops {
		if op.ID == "" {
			op.ID = workspace.NewOpID(time.Now().UTC(), "")
		}
		l.recorded = append(l.recorded, op)
		out[i] = op
	}
	return out, nil
}

// describeSubjectKind names a subject kind for a refusal, and an unreadable
// one as such.
func describeSubjectKind(k contextop.SubjectKind) string {
	if k == "" {
		return "unreadable"
	}
	return string(k)
}

// checkPushContent holds each operation a push carries to the kind registry
// (contextop.RuleOf), whoever pushes it. A kind the registry does not list,
// one only the server records, and one whose subject cannot be read are
// refused. An operation needing a permission the member lacks
// (termslog.OpPermission) is refused, unless its kind lets a refused write
// stand as a suggestion and demotes reports that the review gate refuses it
// too: it is then accepted, and the verdict recorded with it folds it to a
// suggestion. Settings writes are decided name by name (checkPushSettings).
func checkPushContent(member LedgerMember, fresh []workspace.Op, byID map[string]workspace.Op, demotes func(workspace.Op, error) bool) error {
	for _, op := range fresh {
		rule, err := contextop.RuleOf(op.Kind)
		if err != nil {
			return &PushContentError{Op: op.ID, OpKind: op.Kind, Unknown: true}
		}
		if rule.System {
			return &PushContentError{Op: op.ID, OpKind: op.Kind, System: true}
		}
		if rule.Need == contextop.NeedSetting {
			continue
		}
		kind := contextop.Kind(strings.TrimPrefix(op.Kind, contextop.OpKindPrefix))
		need, err := termslog.OpPermission(op, byID)
		if err != nil {
			return reachErrorOf(op, kind, err)
		}
		if member.Permissions.Has(need) {
			continue
		}
		var refusal error = &PushContentError{Op: op.ID, OpKind: op.Kind, Permission: need}
		if rule.Context() {
			refusal = &ReachError{Kind: kind, ID: op.ID, Permission: need}
		}
		if rule.Suggests && demotes(op, refusal) {
			continue
		}
		return refusal
	}
	return nil
}

// checkPushSettings decides each setting a pushed settings write puts or
// removes by its rule in the registry (contextop.SettingRuleOf). A setting
// the venue changes only through its own routes (pinned collections) is
// refused with Routed set. Any other needs its rule's permission and, since a
// setting governs the project, a person: a tool's push is refused
// (contextop.PersonDecides). A setting has no suggestion form, so a refused
// write refuses the push.
func checkPushSettings(ctx context.Context, member LedgerMember, fresh []workspace.Op, blobs projector.LogReader) (*SettingPushError, error) {
	for _, op := range fresh {
		if op.Kind != projector.KindSettings {
			continue
		}
		names, err := projector.SettingNames(ctx, blobs, op)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			rule := contextop.SettingRuleOf(name)
			if rule.Routed {
				return &SettingPushError{Op: op.ID, Setting: name, Routed: true}, nil
			}
			need, ok := termslog.NeedPermission(rule.Need)
			if !ok {
				return &SettingPushError{Op: op.ID, Setting: name}, nil
			}
			if !member.Permissions.Has(need) {
				return &SettingPushError{Op: op.ID, Setting: name, Permission: need}, nil
			}
			if member.Tool != "" {
				actor := contextop.Actor{Kind: contextop.ActorTool, Name: member.Tool, OnBehalfOf: member.UserID}
				if contextop.PersonDecides(contextop.Transition{Actor: actor, Kind: contextop.KindEdit}) != nil {
					return &SettingPushError{Op: op.ID, Setting: name, Tool: member.Tool}, nil
				}
			}
		}
	}
	return nil, nil
}

// SettingPushError names a setting a push may not write, and why.
type SettingPushError struct {
	Op      string
	Setting string
	// Routed is set for a setting that changes only through the venue's own
	// routes.
	Routed bool
	// Permission is set when the member lacks the permission the setting
	// needs.
	Permission platauth.Permission
	// Tool is set when a tool pushed it.
	Tool string
}

func (e *SettingPushError) Error() string {
	id := workspace.ShortOpID(e.Op)
	switch {
	case e.Routed:
		return fmt.Sprintf("operation %s writes pinned collections, which change only through the pinned-collection routes", id)
	case e.Permission != 0:
		return fmt.Sprintf("operation %s writes the project setting %s, which needs the %s permission", id, e.Setting, e.Permission)
	case e.Tool != "":
		return fmt.Sprintf("operation %s writes the project setting %s, and tool %s may not: only a person changes a project setting", id, e.Setting, e.Tool)
	}
	return fmt.Sprintf("operation %s writes the project setting %s, which no member may push", id, e.Setting)
}

// Is reports ErrOutsideReach.
func (e *SettingPushError) Is(target error) bool { return target == ErrOutsideReach }

// deniedByPermission reports whether err refuses an operation only for want
// of a permission: a store write a pusher without PermManageTerms may not
// push, or a context operation whose subject needs a permission the pusher
// lacks. A refusal for reach, or for a target the log does not hold, is not
// one.
func deniedByPermission(err error) bool {
	if pc, ok := errors.AsType[*PushContentError](err); ok {
		return pc.Permission != 0
	}
	reach, ok := errors.AsType[*ReachError](err)
	return ok && reach.Permission != 0
}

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
