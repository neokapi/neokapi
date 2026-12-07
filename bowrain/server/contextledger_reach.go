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

// ledgerMemberOf reads the signed-in member of a request, the tool when a
// tool token authenticated it, and the claim when a claim token did.
func ledgerMemberOf(c *echo.Context) LedgerMember {
	a := requestActorOf(c)
	perms, _ := c.Get("project_permissions").(platauth.Permission)
	return LedgerMember{UserID: a.UserID, Permissions: perms, Reach: callerReach(c), Tool: a.Tool, TokenID: a.TokenID, Claim: a.Claim}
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

// governingKinds are the context operations that establish, change or set
// aside what governs content: what a person decides. The other kinds say what
// somebody saw (observe, correct, signal, check) or take back one's own
// suggestion (withdraw), and govern nothing.
var governingKinds = []contextop.Kind{
	contextop.KindKeep, contextop.KindDrop, contextop.KindImport, contextop.KindEdit,
	contextop.KindWiden, contextop.KindReset, contextop.KindEstablish,
}

// governingPermission is the permission a decision about a subject of kind
// needs, the one the server's routes for that store gate on: a note is voice
// guidance, a memory pair is content memory, and a term rule, or a subject
// that cannot be read, is terms.
func governingPermission(kind contextop.SubjectKind) platauth.Permission {
	switch kind {
	case contextop.SubjectNote:
		return platauth.PermManageVoice
	case contextop.SubjectMemory:
		return platauth.PermManageMemory
	}
	return platauth.PermManageTerms
}

// governingPermissions is every permission a governing operation can need. A
// member holding all of them over an unbounded reach may record any decision.
const governingPermissions = platauth.PermManageTerms | platauth.PermManageVoice | platauth.PermManageMemory

// maxTargetHops bounds how far subjectKindOf follows a chain of operations
// that act on others.
const maxTargetHops = 8

// subjectKindOf returns the subject kind a governing operation decides about.
// An operation that acts on another (a keep, a drop, a widening) decides
// about what its target holds, followed through any operation that itself
// acts on another; when it also declares a subject of its own, that kind must
// be the target's. An operation with no target (an import, an edit) decides
// about its own subject. A target the log does not hold refuses the
// operation, since what it decides about cannot be read.
func subjectKindOf(op workspace.Op, kind contextop.Kind, byID map[string]workspace.Op) (contextop.SubjectKind, error) {
	own, target := subjectOf(op)
	if target == "" {
		return own, nil
	}
	resolved := contextop.SubjectKind("")
	at := target
	for range maxTargetHops {
		t, ok := byID[at]
		if !ok {
			return "", &ReachError{Kind: kind, ID: op.ID, Target: at}
		}
		held, next := subjectOf(t)
		if held != "" || next == "" {
			resolved = held
			break
		}
		at = next
	}
	if own != "" && own != resolved {
		return "", &ReachError{Kind: kind, ID: op.ID, Declared: own, Held: resolved}
	}
	return resolved, nil
}

// subjectOf reads the subject kind and the target a context operation's
// payload carries.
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
// permission the member lacks (governingPermission of subjectKindOf). It
// runs for every operation, whatever the member's reach.
func checkPermission(member LedgerMember, op workspace.Op, byID map[string]workspace.Op) error {
	kind, ok := strings.CutPrefix(op.Kind, contextop.OpKindPrefix)
	if !ok || !slices.Contains(governingKinds, contextop.Kind(kind)) {
		return nil
	}
	subject, err := subjectKindOf(op, contextop.Kind(kind), byID)
	if err != nil {
		return err
	}
	if need := governingPermission(subject); !member.Permissions.Has(need) {
		return &ReachError{Kind: contextop.Kind(kind), ID: op.ID, Permission: need}
	}
	return nil
}

// checkPoints refuses a governing context operation at a point outside the
// member's reach, as checkReach describes.
func checkPoints(ctx context.Context, member LedgerMember, op workspace.Op, byID map[string]workspace.Op) error {
	kind, ok := strings.CutPrefix(op.Kind, contextop.OpKindPrefix)
	if !ok || !slices.Contains(governingKinds, contextop.Kind(kind)) {
		return nil
	}
	if contextop.Kind(kind) == contextop.KindEstablish && followsFromLog(ctx, op, byID) {
		return nil
	}
	own, target := scopeOf(op)
	var points []map[string]string
	if target == "" || len(own) > 0 || contextop.Kind(kind) == contextop.KindWiden {
		points = append(points, own)
	}
	if target != "" {
		t, ok := byID[target]
		if !ok {
			// An operation the log does not hold has no point to read, so
			// what acts on it is refused rather than let through.
			return &ReachError{Kind: contextop.Kind(kind), ID: op.ID, Reach: member.Reach, Target: target}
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
			return &ReachError{Kind: contextop.Kind(kind), ID: op.ID, Point: point, Reach: member.Reach}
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

// checkPushContent applies the rule for a pusher who lacks PermManageTerms
// (a voice or a memory custodian, a translator): such a member pushes
// segments alone, holding store writes the review gate decides (terms, voice
// profiles, widenings), observations, and context operations whose subject
// their permissions cover (governingPermission of subjectKindOf). A store
// write or a governed context operation outside their permissions is accepted
// when demotes reports that the gate refuses it too, and the verdict recorded
// with it then folds it to a suggestion. Blobs, checkpoints and the other
// store writes hold terms as well as anything else, so they need
// PermManageTerms. A member holding PermManageTerms is not limited by it.
func checkPushContent(member LedgerMember, fresh []workspace.Op, byID map[string]workspace.Op, demotes func(workspace.Op, error) bool) error {
	if member.Permissions.Has(platauth.PermManageTerms) {
		return nil
	}
	for _, op := range fresh {
		kind, ok := strings.CutPrefix(op.Kind, contextop.OpKindPrefix)
		if !ok {
			err := &PushContentError{Op: op.ID, OpKind: op.Kind}
			if foldGated(op.Kind) && demotes(op, err) {
				continue
			}
			return err
		}
		subject, err := subjectKindOf(op, contextop.Kind(kind), byID)
		if err != nil {
			return err
		}
		// An observation is a suggestion whoever records it, and evidence
		// for nothing.
		if contextop.Kind(kind) == contextop.KindObserve {
			continue
		}
		if need := governingPermission(subject); !member.Permissions.Has(need) {
			err := &ReachError{Kind: contextop.Kind(kind), ID: op.ID, Permission: need}
			if demotes(op, err) {
				continue
			}
			return err
		}
	}
	return nil
}

// foldGated reports whether an operation kind writes a store the review gate
// decides at fold time (termslog.Gate).
func foldGated(kind string) bool {
	return kind == projector.KindTerms || kind == projector.KindVoice || kind == projector.KindRules
}

// deniedByPermission reports whether err refuses an operation only for want
// of a permission: a store write a pusher without PermManageTerms may not
// push, or a context operation whose subject needs a permission the pusher
// lacks. A refusal for reach, or for a target the log does not hold, is not
// one.
func deniedByPermission(err error) bool {
	if _, ok := errors.AsType[*PushContentError](err); ok {
		return true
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

// PushContentError names an object or an operation a pusher without
// PermManageTerms may not push.
type PushContentError struct {
	Object string
	Op     string
	OpKind string
}

func (e *PushContentError) Error() string {
	if e.Object != "" {
		return fmt.Sprintf("object %s needs the %s permission", e.Object, platauth.PermManageTerms)
	}
	return fmt.Sprintf("operation %s (%s) writes a store and needs the %s permission",
		workspace.ShortOpID(e.Op), e.OpKind, platauth.PermManageTerms)
}

// Is reports ErrOutsideReach.
func (e *PushContentError) Is(target error) bool { return target == ErrOutsideReach }
